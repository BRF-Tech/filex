package server

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/identitystore"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// TestGeneratePassword preserves the legacy lightweight check.
func TestGeneratePassword(t *testing.T) {
	pw, err := generatePassword(16)
	require.NoError(t, err)
	require.Len(t, pw, 16)
	assert.False(t, strings.ContainsAny(pw, " \t\n\r"))
}

// TestGeneratePassword_DiversityAcrossSamples — entropy heuristic. Generate
// many passwords and verify the corpus contains at least one digit + one
// letter, which is what we promise on the boot banner.
func TestGeneratePassword_DiversityAcrossSamples(t *testing.T) {
	const N = 50
	letters := false
	digits := false
	for i := 0; i < N; i++ {
		pw, err := generatePassword(16)
		require.NoError(t, err)
		require.Len(t, pw, 16)
		for _, c := range pw {
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
				letters = true
			}
			if c >= '0' && c <= '9' {
				digits = true
			}
		}
	}
	assert.True(t, letters, "across %d samples should hit a letter", N)
	assert.True(t, digits, "across %d samples should hit a digit", N)
}

// TestRandomHex sanity.
func TestRandomHex(t *testing.T) {
	a, _ := RandomHex(8)
	b, _ := RandomHex(8)
	assert.NotEqual(t, a, b)
	assert.Len(t, a, 16)
}

// TestFirstRun_BootstrapsAdmin — fresh DB → admin user created, file
// written, settings row recorded.
func TestFirstRun_BootstrapsAdmin(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	dataDir := t.TempDir()

	creds, err := FirstRun(context.Background(), store, dataDir, "", "")
	require.NoError(t, err)
	require.NotEmpty(t, creds.AdminEmail)
	require.NotEmpty(t, creds.AdminPassword)
	require.NotEmpty(t, creds.WroteFile)

	// Generated password is 16 chars.
	assert.GreaterOrEqual(t, len(creds.AdminPassword), 16)
	assert.Equal(t, filepath.Join(dataDir, ".first-run.txt"), creds.WroteFile)

	// File exists.
	_, err = os.Stat(creds.WroteFile)
	require.NoError(t, err)

	// Admin user is reachable via the store.
	cnt, err := store.CountUsers(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 1, cnt)

	user, err := store.GetUserByEmail(context.Background(), creds.AdminEmail)
	require.NoError(t, err)
	assert.Equal(t, model.RoleAdmin, user.Role)

	// Bcrypt hash should compare clean against the plaintext we got back.
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(creds.AdminPassword)))

	// Settings row recorded.
	v, err := store.GetSetting(context.Background(), "first_run_at")
	require.NoError(t, err)
	assert.NotEmpty(t, v)
}

// TestFirstRun_AdminHasNoTimezone — the first account of a fresh instance has
// not chosen a clock, so it must not be handed one. It was created with "UTC",
// which the web app honours: a brand-new install drew every date in UTC while
// an embed of the same explorer drew the browser's clock (2026-09-14).
func TestFirstRun_AdminHasNoTimezone(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	creds, err := FirstRun(context.Background(), store, t.TempDir(), "", "")
	require.NoError(t, err)
	user, err := store.GetUserByEmail(context.Background(), creds.AdminEmail)
	require.NoError(t, err)
	assert.Equal(t, "", user.Timezone, "the literal, so a constant set back to UTC cannot pass")
}

// TestFirstRun_NoOpWhenUsersPresent — already-bootstrapped DB → no-op.
func TestFirstRun_NoOpWhenUsersPresent(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	dataDir := t.TempDir()

	// Pre-seed an admin so FirstRun finds CountUsers > 0.
	hash, _ := local.HashPassword("seeded")
	_, err := store.CreateUser(context.Background(), "boss@test", hash, model.RoleAdmin, "en", "UTC")
	require.NoError(t, err)

	creds, err := FirstRun(context.Background(), store, dataDir, "", "")
	require.NoError(t, err)
	assert.Empty(t, creds.AdminEmail, "no creds returned when users already exist")
	assert.Empty(t, creds.AdminPassword)
	assert.Empty(t, creds.WroteFile)

	// File MUST NOT have been written.
	_, err = os.Stat(filepath.Join(dataDir, ".first-run.txt"))
	assert.True(t, os.IsNotExist(err), "first-run.txt should not exist on second-run")
}

// TestFirstRun_ASeedOnAnInstalledDatabaseIsReportedNotApplied - GitHub #147.
// FILEX_ADMIN_EMAIL / FILEX_ADMIN_PASSWORD are a first-boot seed: with users
// present they change nothing. FirstRun returned the same empty result as when
// nothing was supplied, so the skip was silent and the values' password met
// "Wrong credentials". It now reports a seed the database does not hold, and
// stays quiet when a restart passes the values the database already has.
func TestFirstRun_ASeedOnAnInstalledDatabaseIsReportedNotApplied(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, email, password string
		ignored               bool
	}{
		{"nothing supplied", "", "", false},
		{"the same e-mail and password again", "boss@example.com", "seeded-pw", false},
		{"the same e-mail, no password", "boss@example.com", "", false},
		{"another password for that account", "boss@example.com", "changed-in-values", true},
		{"an e-mail with no account", "admin@example.com", "change-me-admin", true},
		{"an e-mail with no account, no password", "admin@example.com", "", true},
		{"a password only, and no admin@local account", "", "change-me-admin", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store := testutil.NewTestDB(t)
			hash, err := local.HashPassword("seeded-pw")
			require.NoError(t, err)
			_, err = store.CreateUser(ctx, "boss@example.com", hash, model.RoleAdmin, "en", model.TimezoneUnset)
			require.NoError(t, err)
			dataDir := t.TempDir()

			creds, err := FirstRun(ctx, store, dataDir, tc.email, tc.password)
			require.NoError(t, err)
			assert.Equal(t, tc.ignored, creds.SeedIgnored)
			assert.Empty(t, creds.AdminEmail, "no bootstrap: the banner prints no first-run block")
			assert.False(t, creds.Preset)

			// Nothing was applied: still one account, its password unchanged.
			cnt, err := store.CountUsers(ctx)
			require.NoError(t, err)
			assert.EqualValues(t, 1, cnt)
			user, err := store.GetUserByEmail(ctx, "boss@example.com")
			require.NoError(t, err)
			require.NoError(t, bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte("seeded-pw")))
			_, err = os.Stat(filepath.Join(dataDir, ".first-run.txt"))
			assert.True(t, os.IsNotExist(err))
		})
	}
}

// TestFirstRun_TheIssue147Install - the first start had no admin block, so
// admin@local came up with a random password; the block filled in afterwards
// is reported on every later start until the database holds it.
func TestFirstRun_TheIssue147Install(t *testing.T) {
	ctx := context.Background()
	_, store := testutil.NewTestDB(t)
	first, err := FirstRun(ctx, store, t.TempDir(), "", "")
	require.NoError(t, err)
	require.Equal(t, "admin@local", first.AdminEmail)
	assert.False(t, first.SeedIgnored, "a bootstrap applies the seed, it does not ignore it")

	later, err := FirstRun(ctx, store, t.TempDir(), "admin@example.com", "change-me-admin")
	require.NoError(t, err)
	assert.True(t, later.SeedIgnored, "the values name an account that does not exist")
	// When the database was set up comes with it: the reporter's database
	// turned out to be older than the install.
	setUp, err := store.GetSetting(ctx, "first_run_at")
	require.NoError(t, err)
	require.NotEmpty(t, setUp)
	assert.Equal(t, setUp, later.DatabaseSetUpAt)
	_, err = time.Parse(time.RFC3339, later.DatabaseSetUpAt)
	assert.NoError(t, err)

	later, err = FirstRun(ctx, store, t.TempDir(), "", "change-me-admin")
	require.NoError(t, err)
	assert.True(t, later.SeedIgnored, "a password only: not the one admin@local has")

	later, err = FirstRun(ctx, store, t.TempDir(), "", first.AdminPassword)
	require.NoError(t, err)
	assert.False(t, later.SeedIgnored, "the password admin@local really has")
	assert.Empty(t, later.DatabaseSetUpAt, "only told with a seed that was ignored")
}

// TestFirstRun_AMixedCaseSeedEmailSignsIn - sign-in lowercases what is typed
// and looks the e-mail up exactly, and every other door that creates an
// account stores it lower case. FirstRun kept FILEX_ADMIN_EMAIL as written, so
// an administrator seeded as "Boss@Example.COM" was never found by its e-mail:
// "Wrong credentials" with the right password.
func TestFirstRun_AMixedCaseSeedEmailSignsIn(t *testing.T) {
	ctx := context.Background()
	_, store := testutil.NewTestDB(t)
	creds, err := FirstRun(ctx, store, t.TempDir(), " Boss@Example.COM ", "s3cret-preset-pw")
	require.NoError(t, err)
	assert.Equal(t, "boss@example.com", creds.AdminEmail)

	u, err := identity.Resolve(ctx, store, "Boss@Example.COM")
	require.NoError(t, err, "sign-in finds the administrator by the e-mail as the operator wrote it")
	assert.Equal(t, model.RoleAdmin, u.Role)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte("s3cret-preset-pw")))

	again, err := FirstRun(ctx, store, t.TempDir(), "Boss@Example.COM", "s3cret-preset-pw")
	require.NoError(t, err)
	assert.False(t, again.SeedIgnored, "a restart with the same values holds")

	// An administrator seeded with its capitals kept, as FirstRun used to:
	// the same values still name it, so no warning at every start.
	_, older := testutil.NewTestDB(t)
	hash, err := local.HashPassword("s3cret-preset-pw")
	require.NoError(t, err)
	_, err = older.CreateUser(ctx, "Boss@Example.COM", hash, model.RoleAdmin, "en", model.TimezoneUnset)
	require.NoError(t, err)
	kept, err := FirstRun(ctx, older, t.TempDir(), "Boss@Example.COM", "s3cret-preset-pw")
	require.NoError(t, err)
	assert.False(t, kept.SeedIgnored)
}

// TestWarnSeedIgnored_OneWarningLineWithoutTheValues - what Start logs for
// SeedIgnored: one WARN line naming the variables and the command that sets
// the password, never the values themselves; nothing at all otherwise.
func TestWarnSeedIgnored_OneWarningLineWithoutTheValues(t *testing.T) {
	ctx := context.Background()
	_, store := testutil.NewTestDB(t)
	_, err := FirstRun(ctx, store, t.TempDir(), "", "")
	require.NoError(t, err)
	fr, err := FirstRun(ctx, store, t.TempDir(), "admin@example.com", "change-me-admin")
	require.NoError(t, err)
	require.True(t, fr.SeedIgnored)

	var buf bytes.Buffer
	warnSeedIgnored(slog.New(slog.NewTextHandler(&buf, nil)), fr)
	out := buf.String()
	assert.Equal(t, 1, strings.Count(out, "\n"), "one line: %q", out)
	assert.Contains(t, out, "level=WARN")
	assert.Contains(t, out, "FILEX_ADMIN_EMAIL / FILEX_ADMIN_PASSWORD ignored")
	assert.Contains(t, out, "only while the database has no users")
	assert.Contains(t, out, "filex admin random-password --email <email>")
	assert.Contains(t, out, "database_set_up_at="+fr.DatabaseSetUpAt, "when the database was set up")
	assert.NotContains(t, out, "change-me-admin", "the password is never logged")
	assert.NotContains(t, out, "admin@example.com", "nor the e-mail")

	buf.Reset()
	warnSeedIgnored(slog.New(slog.NewTextHandler(&buf, nil)), FirstRunCredentials{})
	assert.Empty(t, buf.String(), "no seed ignored, no line")
}

// TestFirstRun_PresetAdminFromEnv — supplying admin email+password (from
// FILEX_ADMIN_*) uses them verbatim, marks Preset, and does NOT spill the
// creds to a file.
func TestFirstRun_PresetAdminFromEnv(t *testing.T) {
	_, store := testutil.NewTestDB(t)
	dataDir := t.TempDir()

	creds, err := FirstRun(context.Background(), store, dataDir, "boss@example.com", "s3cret-preset-pw")
	require.NoError(t, err)
	assert.Equal(t, "boss@example.com", creds.AdminEmail)
	assert.True(t, creds.Preset)
	assert.Empty(t, creds.AdminPassword, "preset password is not echoed back")
	assert.Empty(t, creds.WroteFile, "preset admin writes no file")

	_, err = os.Stat(filepath.Join(dataDir, ".first-run.txt"))
	assert.True(t, os.IsNotExist(err), "preset admin should not write first-run.txt")

	user, err := store.GetUserByEmail(context.Background(), "boss@example.com")
	require.NoError(t, err)
	assert.Equal(t, model.RoleAdmin, user.Role)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte("s3cret-preset-pw")))
}

// TestFirstRun_TheFirstAdministratorIsAdmin — the owner's decision
// (2026-09-22): a new install's first administrator is "admin", not "admin2".
// "admin" is reserved so nobody ELSE takes it; the account first run creates is
// the one it is reserved for. Every screen names it "admin" (the Owner
// column's lookup, model.PersonLabel), and a later admin@… account still gets
// "admin2". The store is wrapped the way server.go wraps it — identitystore
// names every account as it is created, which is how "admin2" came about.
func TestFirstRun_TheFirstAdministratorIsAdmin(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ email, password string }{
		{"", ""},                                 // admin@local, a generated password
		{"boss@example.com", "s3cret-preset-pw"}, // FILEX_ADMIN_EMAIL / FILEX_ADMIN_PASSWORD
	} {
		_, raw := testutil.NewTestDB(t)
		store := identitystore.New(raw)
		creds, err := FirstRun(ctx, store, t.TempDir(), tc.email, tc.password)
		require.NoError(t, err)

		admin, err := store.GetUserByEmail(ctx, creds.AdminEmail)
		require.NoError(t, err)
		assert.Equal(t, "admin", admin.Username, "first administrator (%s)", creds.AdminEmail)
		assert.Equal(t, "admin", admin.Label(), "every screen names it by the one rule")
		names, err := store.GetUserDisplayNames(ctx, []int64{admin.ID})
		require.NoError(t, err)
		assert.Equal(t, "admin", names[admin.ID], "the Owner column's lookup")

		later, err := store.CreateUser(ctx, "admin@elsewhere.example", "", model.RoleAdmin, "en", model.TimezoneUnset)
		require.NoError(t, err)
		assert.Equal(t, "admin2", later.Username, "a later admin@ account keeps the reservation's suffix")
	}
}
