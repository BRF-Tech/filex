package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// seedFromEnvLogged runs seedFromEnv with the default logger captured, as a
// start does, and answers the lines that name FILEX_DEFAULT_STORAGE_*.
func seedFromEnvLogged(t *testing.T, ctx context.Context, store db.Store, cfg config.Config) []string {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	seedFromEnv(ctx, store, cfg)
	slog.SetDefault(prev)
	var out []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "FILEX_DEFAULT_STORAGE_") {
			out = append(out, line)
		}
	}
	return out
}

// TestSeedFromEnv_AStorageSeedOnAnInstalledDatabaseIsReportedNotApplied -
// GitHub #147 (task #402). FILEX_DEFAULT_STORAGE_* are a first-boot seed: with
// a storage present they create nothing. A Helm install with `storage.type:
// s3` and the bundled versitygw ran on an S3 storage without the endpoint and
// the keys the chart passed ("s3 endpoint AWS S3 (auto) ... no EC2 IMDS role
// found"): its database was kept from an earlier install, and the skip was
// silent. A start now says it on one WARN line, without the values and with
// when the database was set up, whenever no storage is the one the values
// name; a restart with the values the storage holds stays quiet.
//
// Break: drop the check in seedDefaultStorage (return on existing storages as
// before) - every "ignored" case logs nothing.
func TestSeedFromEnv_AStorageSeedOnAnInstalledDatabaseIsReportedNotApplied(t *testing.T) {
	const setUpAt = "2026-11-20T08:00:00Z"
	s3Stored := `{"bucket":"team-bucket","prefix":"team-files","endpoint":"http://filex-versitygw:7070","region":"us-east-1","access_key":"team-access-key","secret_key":"team-secret-key","path_style":true}`
	s3Seed := config.SeedStorage{
		Driver: "s3", Name: "Files", MountPath: "/",
		Bucket: "team-bucket", Prefix: "team-files", Endpoint: "http://filex-versitygw:7070",
		Region: "us-east-1", AccessKey: "team-access-key", SecretKey: "team-secret-key", PathStyle: true,
	}
	with := func(f func(*config.SeedStorage)) config.SeedStorage {
		s := s3Seed
		f(&s)
		return s
	}
	localStored := `{"path":"/srv/team-files"}`
	sftpStored := `{"host":"nas.example.com","port":22,"user":"filex","password":"nas-pass","root":"/srv/share"}`

	for _, tc := range []struct {
		name               string
		storedName, driver string
		stored             string
		seed               config.SeedStorage
		ignored            bool
	}{
		{"s3: the same values again", "Files", "s3", s3Stored, s3Seed, false},
		{"s3: the same values, the region and mount set on the page", "Files", "s3",
			`{"bucket":"team-bucket","prefix":"team-files","endpoint":"http://filex-versitygw:7070","region":"eu-central-1","access_key":"team-access-key","secret_key":"team-secret-key","path_style":false}`,
			with(func(s *config.SeedStorage) { s.MountPath = "/team" }), false},
		{"s3: the issue's database, an AWS storage with no endpoint and no keys", "Files", "s3",
			`{"bucket":"team-bucket","prefix":"team-files","endpoint":"","region":"auto","access_key":"","secret_key":"","path_style":true}`,
			s3Seed, true},
		{"s3: another endpoint", "Files", "s3", s3Stored,
			with(func(s *config.SeedStorage) { s.Endpoint = "http://minio.example.com:9000" }), true},
		{"s3: another bucket", "Files", "s3", s3Stored,
			with(func(s *config.SeedStorage) { s.Bucket = "other-bucket" }), true},
		{"s3: another prefix", "Files", "s3", s3Stored,
			with(func(s *config.SeedStorage) { s.Prefix = "other-files" }), true},
		{"s3: another access key", "Files", "s3", s3Stored,
			with(func(s *config.SeedStorage) { s.AccessKey = "other-access-key" }), true},
		{"s3: another secret key", "Files", "s3", s3Stored,
			with(func(s *config.SeedStorage) { s.SecretKey = "other-secret-key" }), true},
		{"s3: another name", "Team drive", "s3", s3Stored, s3Seed, true},
		{"s3: values that name no storage (no bucket)", "Files", "s3", s3Stored,
			with(func(s *config.SeedStorage) { s.Bucket = "" }), true},
		{"another driver", "Files", "local", localStored, s3Seed, true},

		{"local: the same path again", "Files", "local", localStored,
			config.SeedStorage{Driver: "local", Name: "Files", Path: "/srv/team-files"}, false},
		{"local: no name given, the storage renamed on its page", "Photos", "local", localStored,
			config.SeedStorage{Driver: "local", Path: "/srv/team-files"}, false},
		{"local: another path", "Files", "local", localStored,
			config.SeedStorage{Driver: "local", Path: "/srv/other"}, true},

		{"raw config: the same fields, in another order", "NAS", "sftp", sftpStored,
			config.SeedStorage{Driver: "sftp", Name: "NAS", Config: `{"root":"/srv/share","user":"filex","port":22,"host":"nas.example.com","password":"nas-pass"}`}, false},
		{"raw config: another host", "NAS", "sftp", sftpStored,
			config.SeedStorage{Driver: "sftp", Name: "NAS", Config: `{"host":"nas2.example.com","port":22,"user":"filex","password":"nas-pass","root":"/srv/share"}`}, true},
		{"raw config: another port", "NAS", "sftp", sftpStored,
			config.SeedStorage{Driver: "sftp", Name: "NAS", Config: `{"host":"nas.example.com","port":2222,"user":"filex","password":"nas-pass","root":"/srv/share"}`}, true},
		{"raw config: another password", "NAS", "sftp", sftpStored,
			config.SeedStorage{Driver: "sftp", Name: "NAS", Config: `{"host":"nas.example.com","port":22,"user":"filex","password":"changed-pass","root":"/srv/share"}`}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			_, store := testutil.NewTestDB(t)
			require.NoError(t, store.UpsertSetting(ctx, "first_run_at", setUpAt))
			before, err := store.CreateStorage(ctx, &model.Storage{
				Name: tc.storedName, Driver: tc.driver, MountPath: "/",
				ConfigJSON: json.RawMessage(tc.stored),
				SyncMode:   model.SyncModePoll, SyncIntervalS: 900, Enabled: true,
			})
			require.NoError(t, err)

			cfg := config.Default()
			cfg.Seed.Storage = tc.seed
			lines := seedFromEnvLogged(t, ctx, store, cfg)

			// Nothing was applied either way: the one storage, as it was.
			sts, err := store.ListStorages(ctx)
			require.NoError(t, err)
			require.Len(t, sts, 1)
			assert.Equal(t, before.Name, sts[0].Name)
			assert.JSONEq(t, tc.stored, string(sts[0].ConfigJSON))

			if !tc.ignored {
				assert.Empty(t, lines, "values the storage holds: a restart says nothing")
				return
			}
			require.Len(t, lines, 1, "one line")
			line := lines[0]
			assert.Contains(t, line, "level=WARN")
			assert.Contains(t, line, "FILEX_DEFAULT_STORAGE_* ignored")
			assert.Contains(t, line, "only while the database has no storages")
			assert.Contains(t, line, "Admin → Storages")
			assert.Contains(t, line, "database_set_up_at="+setUpAt, "when the database was set up")
			for _, v := range []string{
				"team-bucket", "team-files", "versitygw", "minio.example.com", "other-",
				"team-access-key", "team-secret-key", "/srv/", "nas.example.com", "nas2.example.com",
				"nas-pass", "changed-pass", "Team drive", "Photos",
			} {
				assert.NotContains(t, line, v, "no value is logged")
			}
		})
	}
}

// TestSeedFromEnv_AStorageSeedOnAFreshDatabaseIsAppliedQuietly - the seed's
// own start: no storage yet, so it is created and nothing is reported; nor is
// anything said when no FILEX_DEFAULT_STORAGE_DRIVER is set, storages or not.
func TestSeedFromEnv_AStorageSeedOnAFreshDatabaseIsAppliedQuietly(t *testing.T) {
	ctx := context.Background()
	_, store := testutil.NewTestDB(t)
	require.NoError(t, store.UpsertSetting(ctx, "first_run_at", "2026-11-20T08:00:00Z"))

	cfg := config.Default()
	cfg.Seed.Storage = config.SeedStorage{
		Driver: "s3", Name: "Files", Bucket: "team-bucket", Prefix: "team-files",
		Endpoint: "http://filex-versitygw:7070", Region: "us-east-1",
		AccessKey: "team-access-key", SecretKey: "team-secret-key", PathStyle: true,
	}
	assert.Empty(t, seedFromEnvLogged(t, ctx, store, cfg), "the seed was applied")
	sts, err := store.ListStorages(ctx)
	require.NoError(t, err)
	require.Len(t, sts, 1)

	assert.Empty(t, seedFromEnvLogged(t, ctx, store, cfg), "and the next start finds it")

	cfg.Seed.Storage = config.SeedStorage{}
	assert.Empty(t, seedFromEnvLogged(t, ctx, store, cfg), "no seed, nothing to report")
}
