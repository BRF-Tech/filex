package external_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/external"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func mustSecrets(t *testing.T, key string) *external.Secrets {
	t.Helper()
	s, err := external.NewSecrets(key)
	require.NoError(t, err)
	return s
}

// A service's secret is stored sealed with the instance's key and bound to
// its row; a value stored in the clear (before 0.68, or a backup of then) is
// read as it is; nothing is ever sealed without a key, and a sealed value
// does not open without the key, under another key or on another row.
func TestSecrets_SealOpenAndTheRowsTheyBelongTo(t *testing.T) {
	s := mustSecrets(t, "instance-key")

	sealed, err := s.Seal(external.OnlyOffice, "s3cr3t")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(sealed, "enc:v1:"), sealed)
	require.NotContains(t, sealed, "s3cr3t")
	again, err := s.Seal(external.OnlyOffice, "s3cr3t")
	require.NoError(t, err)
	require.NotEqual(t, sealed, again, "a fresh nonce each time: the column does not say two secrets are the same")

	got, err := s.Open(external.OnlyOffice, sealed)
	require.NoError(t, err)
	require.Equal(t, "s3cr3t", got)
	require.True(t, s.Holds(external.OnlyOffice, sealed, "s3cr3t"))
	require.False(t, s.Holds(external.OnlyOffice, sealed, "other"))

	_, err = s.Open(external.Drawio, sealed)
	require.Error(t, err, "bound to its row")
	_, err = mustSecrets(t, "another-key").Open(external.OnlyOffice, sealed)
	require.Error(t, err, "another key does not open it")
	_, err = mustSecrets(t, "").Open(external.OnlyOffice, sealed)
	require.True(t, errors.Is(err, external.ErrNoSecretKey), "%v", err)
	var none *external.Secrets
	_, err = none.Open(external.OnlyOffice, sealed)
	require.True(t, errors.Is(err, external.ErrNoSecretKey), "%v", err)

	// In the clear: read as it is, by any Secrets, nil included.
	for _, r := range []*external.Secrets{s, mustSecrets(t, ""), none} {
		got, err := r.Open(external.OnlyOffice, "legacy-plain")
		require.NoError(t, err)
		require.Equal(t, "legacy-plain", got)
		require.True(t, r.Holds(external.OnlyOffice, "legacy-plain", "legacy-plain"))
	}

	// No secret is none, sealed or not, key or not.
	for _, r := range []*external.Secrets{s, mustSecrets(t, ""), none} {
		v, err := r.Seal(external.OnlyOffice, "")
		require.NoError(t, err)
		require.Empty(t, v)
	}

	// Without a key nothing is sealed - and nothing is handed back to store.
	for _, r := range []*external.Secrets{mustSecrets(t, ""), none} {
		v, err := r.Seal(external.OnlyOffice, "s3cr3t")
		require.True(t, errors.Is(err, external.ErrNoSecretKey), "%v", err)
		require.Empty(t, v)
		require.False(t, r.Enabled())
	}
	require.True(t, s.Enabled())
}

// The resolver every consumer reads through opens the sealed secret, reads
// one in the clear as it is, and a secret it cannot open is no secret: the
// service is not signed with the sealed text.
func TestGet_OpensTheSealedSecret(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	s := mustSecrets(t, "instance-key")
	sealed, err := s.Seal(external.OnlyOffice, "s3cr3t")
	require.NoError(t, err)
	require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", sealed, "{}", time.Time{}, "ok"))

	require.Equal(t, "s3cr3t", external.New(store).UseSecrets(s).Get(ctx, external.OnlyOffice).Secret)
	require.Empty(t, external.New(store).Get(ctx, external.OnlyOffice).Secret, "no key: no secret")
	require.Empty(t, external.New(store).UseSecrets(mustSecrets(t, "another-key")).Get(ctx, external.OnlyOffice).Secret, "another key: no secret")

	require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", "legacy-plain", "{}", time.Time{}, "ok"))
	require.Equal(t, "legacy-plain", external.New(store).UseSecrets(s).Get(ctx, external.OnlyOffice).Secret)
}

// The environment's secret (FILEX_ONLYOFFICE_JWT) is read while filex runs
// and never needs a row of its own: a row with no secret runs with it, a
// stored secret of the page's stands over it, and only a row that stores
// none of its own (or a copy of it) counts as "from the environment".
func TestGet_TheEnvironmentsSecretIsReadNotStored(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	env := map[string]string{external.OnlyOffice: "env-s3cret"}
	require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", "", "{}", time.Time{}, "ok"))
	for _, key := range []string{"instance-key", ""} {
		r := external.New(store).UseSecrets(mustSecrets(t, key)).UseEnvSecrets(env)
		require.Equal(t, "env-s3cret", r.Get(ctx, external.OnlyOffice).Secret, "key %q: no stored secret runs with the environment's", key)
		require.True(t, r.SecretFromEnv(external.OnlyOffice, ""))
		require.True(t, r.SecretFromEnv(external.OnlyOffice, "env-s3cret"), "a stored copy of it is the environment's too")
		require.False(t, r.SecretFromEnv(external.OnlyOffice, "panel-secret"))
		require.False(t, r.SecretFromEnv(external.Drawio, ""), "the environment gives draw.io none")
		require.Equal(t, "panel-secret", r.SecretInForce(external.OnlyOffice, "panel-secret"), "a stored secret of the page's stands")
	}

	s := mustSecrets(t, "instance-key")
	sealed, err := s.Seal(external.OnlyOffice, "panel-secret")
	require.NoError(t, err)
	require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", sealed, "{}", time.Time{}, "ok"))
	r := external.New(store).UseSecrets(s).UseEnvSecrets(env)
	require.Equal(t, "panel-secret", r.Get(ctx, external.OnlyOffice).Secret)
	require.False(t, r.SecretFromEnv(external.OnlyOffice, sealed))
	// One it cannot open counts as none: the environment's runs, never the
	// sealed text.
	other := external.New(store).UseSecrets(mustSecrets(t, "another-key")).UseEnvSecrets(env)
	require.Equal(t, "env-s3cret", other.Get(ctx, external.OnlyOffice).Secret)

	require.Equal(t, map[string]string{}, external.EnvSecrets(config.Config{}))
	var cfg config.Config
	cfg.ExternalServices.OnlyOffice.JWTSecret = "env-s3cret"
	require.Equal(t, env, external.EnvSecrets(cfg))
}

// At every start no secret is left in the clear that need not be: a stored
// copy of the environment's secret is removed (keyed or not), any other
// secret in the clear is sealed when the key is there and left working when
// it is not; the rest of the row stays as it was, and a second start changes
// nothing.
func TestTidyStoredSecrets(t *testing.T) {
	ctx := context.Background()
	checked := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	env := map[string]string{external.OnlyOffice: "env-s3cret"}
	opts := `{"callback_url":"http://filex:8080"}`
	row := func(t *testing.T, store interface {
		GetExternalService(context.Context, string) (*db.ExternalService, error)
	}) *db.ExternalService {
		t.Helper()
		r, err := store.GetExternalService(ctx, external.OnlyOffice)
		require.NoError(t, err)
		return r
	}

	for _, key := range []string{"instance-key", ""} {
		t.Run("a copy of the environment's, key "+key, func(t *testing.T) {
			_, store := dbtest.NewTestDB(t)
			require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", "env-s3cret", opts, checked, "ok"))
			require.NoError(t, store.UpsertExternalService(ctx, external.Drawio, true, "https://draw.example", "", "{}", time.Time{}, "ok"))
			before := row(t, store)
			require.Equal(t, "env-s3cret", before.SecretEnc, "what a release before 0.68 left")
			done, err := external.TidyStoredSecrets(ctx, store, mustSecrets(t, key), env)
			require.NoError(t, err)
			require.Equal(t, []string{external.OnlyOffice}, done.Cleared)
			require.Empty(t, done.Sealed)
			after := row(t, store)
			require.Empty(t, after.SecretEnc, "the copy is gone")
			require.Equal(t, "https://docs.example", after.URL)
			require.True(t, after.Enabled)
			require.JSONEq(t, opts, after.OptionsJSON)
			require.Equal(t, "ok", after.LastState)
			require.True(t, after.LastCheck.Equal(checked), "%v", after.LastCheck)
			r := external.New(store).UseSecrets(mustSecrets(t, key)).UseEnvSecrets(env)
			require.Equal(t, "env-s3cret", r.Get(ctx, external.OnlyOffice).Secret, "nothing changes for the running service")
			again, err := external.TidyStoredSecrets(ctx, store, mustSecrets(t, key), env)
			require.NoError(t, err)
			require.Empty(t, again.Cleared)
			require.Empty(t, again.Sealed)
		})
	}

	t.Run("the page's, with the key: sealed", func(t *testing.T) {
		_, store := dbtest.NewTestDB(t)
		require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", "panel-secret", opts, checked, "ok"))
		s := mustSecrets(t, "instance-key")
		done, err := external.TidyStoredSecrets(ctx, store, s, env)
		require.NoError(t, err)
		require.Equal(t, []string{external.OnlyOffice}, done.Sealed)
		require.Empty(t, done.Cleared)
		after := row(t, store)
		require.True(t, strings.HasPrefix(after.SecretEnc, "enc:v1:"))
		got, err := s.Open(external.OnlyOffice, after.SecretEnc)
		require.NoError(t, err)
		require.Equal(t, "panel-secret", got, "the page's secret stands over the environment's")
		require.JSONEq(t, opts, after.OptionsJSON)
		again, err := external.TidyStoredSecrets(ctx, store, s, env)
		require.NoError(t, err)
		require.Empty(t, again.Sealed)
		require.Equal(t, after.SecretEnc, row(t, store).SecretEnc, "a sealed row is not sealed again")
	})

	t.Run("the page's, without the key: left working", func(t *testing.T) {
		_, store := dbtest.NewTestDB(t)
		require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", "panel-secret", opts, checked, "ok"))
		done, err := external.TidyStoredSecrets(ctx, store, mustSecrets(t, ""), nil)
		require.NoError(t, err)
		require.Empty(t, done.Sealed)
		require.Empty(t, done.Cleared)
		require.Equal(t, "panel-secret", row(t, store).SecretEnc)
		require.Equal(t, "panel-secret", external.New(store).Get(ctx, external.OnlyOffice).Secret)
	})

	t.Run("a sealed copy of the environment's goes too", func(t *testing.T) {
		_, store := dbtest.NewTestDB(t)
		s := mustSecrets(t, "instance-key")
		sealed, err := s.Seal(external.OnlyOffice, "env-s3cret")
		require.NoError(t, err)
		require.NoError(t, store.UpsertExternalService(ctx, external.OnlyOffice, true, "https://docs.example", sealed, opts, checked, "ok"))
		done, err := external.TidyStoredSecrets(ctx, store, s, env)
		require.NoError(t, err)
		require.Equal(t, []string{external.OnlyOffice}, done.Cleared)
		require.Empty(t, row(t, store).SecretEnc)
	})
}
