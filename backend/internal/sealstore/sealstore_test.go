package sealstore_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/sealstore"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func box(t *testing.T, key string) *secretbox.Box {
	t.Helper()
	b, err := secretbox.New(key)
	require.NoError(t, err)
	return b
}

// With the instance's key every secret filex reads back goes into the
// database sealed and comes out as itself: a tenant's OIDC client secret, a
// webhook's secret, the settings this package owns, a two-factor secret. A
// secret a page seals for itself, written through the general settings API,
// is sealed the way that page seals it. The recovery codes are kept as their
// digests. Without the key everything is stored as before and works as
// before - except the recovery codes, which are digests either way.
func TestStore_SealsWhatItReadsBack(t *testing.T) {
	ctx := context.Background()
	for _, key := range []string{"unit-test-key", ""} {
		t.Run("key "+map[bool]string{true: "set", false: "unset"}[key != ""], func(t *testing.T) {
			_, raw := dbtest.NewTestDB(t)
			b := box(t, key)
			s := sealstore.New(raw, b)
			sealedIf := func(v string) {
				t.Helper()
				require.Equal(t, key != "", strings.HasPrefix(v, "enc:v1:"), "%q", v)
			}

			p, err := s.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true, OIDCClientSecret: "oidc-cs"})
			require.NoError(t, err)
			require.Equal(t, "oidc-cs", p.OIDCClientSecret)
			rp, err := raw.GetProvider(ctx, p.ID)
			require.NoError(t, err)
			sealedIf(rp.OIDCClientSecret)
			p.OIDCClientSecret = "oidc-cs-2"
			require.NoError(t, s.UpdateProvider(ctx, p))
			require.Equal(t, "oidc-cs-2", p.OIDCClientSecret, "the caller's value is not changed")
			for _, get := range []func() (*model.Provider, error){
				func() (*model.Provider, error) { return s.GetProvider(ctx, p.ID) },
				func() (*model.Provider, error) { return s.GetProviderBySlug(ctx, "acme") },
			} {
				got, err := get()
				require.NoError(t, err)
				require.Equal(t, "oidc-cs-2", got.OIDCClientSecret)
			}
			ps, err := s.ListProviders(ctx)
			require.NoError(t, err)
			found := false
			for _, x := range ps {
				if x.ID == p.ID {
					found = x.OIDCClientSecret == "oidc-cs-2"
				}
			}
			require.True(t, found)

			hook, err := s.CreateWebhookTarget(ctx, &model.WebhookTarget{Name: "h", URL: "https://hooks.example/x", Secret: "hook-secret", Enabled: true})
			require.NoError(t, err)
			require.Equal(t, "hook-secret", hook.Secret)
			rh, err := raw.GetWebhookTarget(ctx, hook.ID)
			require.NoError(t, err)
			sealedIf(rh.Secret)
			hs, err := s.ListWebhookTargets(ctx)
			require.NoError(t, err)
			require.Equal(t, "hook-secret", hs[0].Secret)

			require.NoError(t, s.UpsertSetting(ctx, "smtp.password", "mail-pw"))
			rv, err := raw.GetSetting(ctx, "smtp.password")
			require.NoError(t, err)
			sealedIf(rv)
			v, err := s.GetSetting(ctx, "smtp.password")
			require.NoError(t, err)
			require.Equal(t, "mail-pw", v)
			all, err := s.ListSettings(ctx)
			require.NoError(t, err)
			require.Equal(t, "mail-pw", all["smtp.password"])

			// A page's own secret through the general settings API: sealed the
			// way the page seals it, and left sealed for its own reader.
			require.NoError(t, s.UpsertSetting(ctx, "captcha.secret", "cap"))
			require.NoError(t, s.UpsertSetting(ctx, "aisearch.secret", "ai-key"))
			aiV, err := s.GetSetting(ctx, "aisearch.secret")
			require.NoError(t, err)
			sealedIf(aiV)
			require.NoError(t, s.UpsertSetting(ctx, "auth.oidc.client_secret", "page-cs"))
			capV, err := s.GetSetting(ctx, "captcha.secret")
			require.NoError(t, err)
			sealedIf(capV)
			pcs, err := s.GetSetting(ctx, "auth.oidc.client_secret")
			require.NoError(t, err)
			sealedIf(pcs)
			if key != "" {
				got, err := b.OpenFor(capV, "settings:captcha.secret")
				require.NoError(t, err)
				require.Equal(t, "cap", got)
				got, err = b.Open(pcs)
				require.NoError(t, err)
				require.Equal(t, "page-cs", got)
			}
			// Not a secret: as it is.
			require.NoError(t, s.UpsertSetting(ctx, "auth.oidc.issuer", "https://idp.example"))
			iss, err := raw.GetSetting(ctx, "auth.oidc.issuer")
			require.NoError(t, err)
			require.Equal(t, "https://idp.example", iss)

			// Two-factor sign-in, through the wrappers above this one.
			above := quotastore.New(s)
			u, err := above.CreateUser(ctx, "u@example.com", "hash", "user", "en", "UTC")
			require.NoError(t, err)
			require.NoError(t, above.SetTotpPendingSecret(ctx, u.ID, "JBSWY3DPEHPK3PXP", []string{"AAAAA-BBBBB"}))
			require.NoError(t, above.ActivateTotp(ctx, u.ID))
			ru, err := raw.GetUser(ctx, u.ID)
			require.NoError(t, err)
			sealedIf(ru.TOTPSecret)
			require.Equal(t, "JBSWY3DPEHPK3PXP", sealstore.OpenTOTP(above, ru.TOTPSecret))
			require.Len(t, ru.TOTPRecoveryCodes, 1)
			require.Equal(t, sealstore.RecoveryCodeDigest("AAAAA-BBBBB"), ru.TOTPRecoveryCodes[0])
			require.NotContains(t, ru.TOTPRecoveryCodes[0], "AAAAA")
		})
	}
}

// A sealed value the instance cannot open (no key, another key) is no
// secret: never the sealed text itself.
func TestStore_AnUnopenableSecretIsNone(t *testing.T) {
	ctx := context.Background()
	_, raw := dbtest.NewTestDB(t)
	keyed := sealstore.New(raw, box(t, "unit-test-key"))
	require.NoError(t, keyed.UpsertSetting(ctx, "smtp.password", "mail-pw"))
	for _, other := range []*secretbox.Box{box(t, ""), box(t, "another-key")} {
		v, err := sealstore.New(raw, other).GetSetting(ctx, "smtp.password")
		require.NoError(t, err)
		require.Empty(t, v)
	}
	require.Equal(t, "plain", sealstore.OpenTOTP(raw, "plain"), "in the clear: as it is, with no Store in the chain")
	require.Empty(t, sealstore.OpenTOTP(raw, "enc:v1:abc"), "sealed with no Store to open it: none")
}
