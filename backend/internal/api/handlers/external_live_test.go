package handlers_test

// Issue #17 — "external services test fine and then do not work".
//
// The reporter configured OnlyOffice, drawio and the converter from the admin
// UI (their document server lives in a separate compose file, so there is no
// other way), watched the Test button answer 200 for each, saw
// GET /api/admin/external come back with exactly what they had saved — and then
// got "OnlyOffice is not configured" the moment they opened a .ods.
//
// Both halves were true at once because they came from different places: the
// admin API and the capability probe read the `external_services` TABLE, while
// the OnlyOffice service was constructed once at boot from env/YAML and the
// converter URL was baked into the AI handlers the same way. Nothing an
// operator did in the UI could reach the running process.
//
// This file measures the property that fixes it: a service configured through
// the admin API works on the very next request, with no restart.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/external"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/onlyoffice"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// extHarness is the small surface these tests need: an authenticated client and
// the store behind it.
type extHarness struct {
	srv    *httptest.Server
	client *http.Client
	Store  db.Store
}

func (h *extHarness) Get(t *testing.T, path string) *http.Response {
	t.Helper()
	resp, err := h.client.Get(h.srv.URL + path)
	require.NoError(t, err)
	return resp
}

func (h *extHarness) Patch(t *testing.T, path string, body map[string]any) *http.Response {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPatch, h.srv.URL+path, bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	require.NoError(t, err)
	return resp
}

// liveExternalServer mirrors how internal/server.New wires OnlyOffice: the
// service is built unconditionally and resolves its URL + secret from the
// external-services table on every call.
func liveExternalServer(t *testing.T, cfgMutate func(*config.Config)) (*extHarness, int64) {
	t.Helper()
	var nodeID int64
	srv, client, store := testutil.NewTestServerWith(t, func(c *config.Config) {
		// The instance's key, which a service's secret is stored sealed with
		// (external/secret.go): an install that connects ONLYOFFICE has one.
		// A test of the install without it clears it in cfgMutate.
		c.SecretKey = extTestSecretKey
		if cfgMutate != nil {
			cfgMutate(c)
		}
	}, func(d *api.Deps) {
		// Mirrors server.New: the resolver opens the sealed secrets.
		secrets, err := external.NewSecrets(d.Cfg.SecretKey)
		require.NoError(t, err)
		d.External = external.New(d.Store).UseSecrets(secrets)
		oo := onlyoffice.New(d.Store, nil, d.Cfg.ExternalServices.OnlyOffice.URL,
			d.Cfg.ExternalServices.OnlyOffice.JWTSecret, d.Cfg.PublicURL, 0)
		oo.Live = func(ctx context.Context) (string, string) {
			st := d.External.Get(ctx, external.OnlyOffice)
			if !st.Enabled {
				return "", ""
			}
			return st.URL, st.Secret
		}
		// Mirrors server.New. Without it the harness would prove the callback
		// address works while the product ignores it.
		oo.LiveCallbackURL = func(ctx context.Context) string {
			return d.External.Get(ctx, external.OnlyOffice).CallbackURL
		}
		oo.LiveInternalURL = func(ctx context.Context) string {
			return d.External.Get(ctx, external.OnlyOffice).InternalURL
		}
		// The editor's language, as server.New wires it (onlyoffice/lang.go).
		oo.LiveEditorLang = func(ctx context.Context) string {
			return d.External.Get(ctx, external.OnlyOffice).EditorLang
		}
		oo.DefaultLocale = d.Cfg.DefaultLocale
		d.OnlyOffice = oo
	})
	ctx := context.Background()
	st, err := store.CreateStorage(ctx, &model.Storage{
		Name: "s3", Driver: "s3", MountPath: "s3", Enabled: true, ConfigJSON: []byte(`{}`),
	})
	require.NoError(t, err)
	n, err := store.CreateNode(ctx, &model.Node{
		StorageID: st.ID, Name: "book.ods", Path: "/book.ods",
		PathHash: pathkey.Hash(st.ID, "/book.ods"), Type: model.NodeTypeFile, Size: 10,
	})
	require.NoError(t, err)
	nodeID = n.ID
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	return &extHarness{srv: srv, client: client, Store: store}, nodeID
}

// extTestSecretKey is the FILEX_SECRET_KEY of liveExternalServer.
const extTestSecretKey = "external-services-test-key"

// extSecrets opens what liveExternalServer stored.
func extSecrets(t *testing.T) *external.Secrets {
	t.Helper()
	s, err := external.NewSecrets(extTestSecretKey)
	require.NoError(t, err)
	return s
}

// hs256Signed reports whether the JWT tok is signed with secret.
func hs256Signed(tok, secret string) bool {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	return hmac.Equal([]byte(base64.RawURLEncoding.EncodeToString(mac.Sum(nil))), []byte(parts[2]))
}

// The secret saved on External services is stored sealed with the
// instance's key and bound to its row: the database holds no secret that
// works, and the editor's descriptor is still signed with the secret itself.
// A row written before 0.68 (the secret in the clear, or a backup of then)
// keeps working as it is.
func TestExternalAdmin_TheSecretIsStoredSealed(t *testing.T) {
	h, nodeID := liveExternalServer(t, nil)
	ctx := context.Background()

	resp := h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": "https://docs.example", "secret": "s3cr3t",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()
	row, err := h.Store.GetExternalService(ctx, "onlyoffice")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(row.SecretEnc, "enc:v1:"), "stored sealed: %q", row.SecretEnc)
	require.NotContains(t, row.SecretEnc, "s3cr3t")
	got, err := extSecrets(t).Open("onlyoffice", row.SecretEnc)
	require.NoError(t, err)
	require.Equal(t, "s3cr3t", got)
	require.True(t, hs256Signed(configToken(t, h, nodeID), "s3cr3t"), "the descriptor is signed with the secret itself")

	// Bound to its row: the sealed value copied onto another service does
	// not open there.
	_, err = extSecrets(t).Open("drawio", row.SecretEnc)
	require.Error(t, err)

	// The redaction sent back keeps the sealed value as it is.
	resp = h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{"url": "https://docs.example", "secret": "***"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()
	again, err := h.Store.GetExternalService(ctx, "onlyoffice")
	require.NoError(t, err)
	require.Equal(t, row.SecretEnc, again.SecretEnc)

	// A row of before 0.68: the secret in the clear works as it is.
	require.NoError(t, h.Store.UpsertExternalService(ctx, "onlyoffice", true, "https://docs.example", "legacy-plain", "{}", time.Time{}, "unknown"))
	require.True(t, hs256Signed(configToken(t, h, nodeID), "legacy-plain"), "a secret stored in the clear is read as it is")

	// The start seals it in place, once; the next start leaves it.
	done, err := external.TidyStoredSecrets(ctx, h.Store, extSecrets(t), nil)
	require.NoError(t, err)
	require.Equal(t, []string{"onlyoffice"}, done.Sealed)
	sealed, err := h.Store.GetExternalService(ctx, "onlyoffice")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(sealed.SecretEnc, "enc:v1:"))
	done, err = external.TidyStoredSecrets(ctx, h.Store, extSecrets(t), nil)
	require.NoError(t, err)
	require.Empty(t, done.Sealed)
	again, err = h.Store.GetExternalService(ctx, "onlyoffice")
	require.NoError(t, err)
	require.Equal(t, sealed.SecretEnc, again.SecretEnc, "a sealed row is not sealed again")
	require.True(t, hs256Signed(configToken(t, h, nodeID), "legacy-plain"))

	// Clearing it stores nothing.
	resp = h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{"secret": ""})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()
	cleared, err := h.Store.GetExternalService(ctx, "onlyoffice")
	require.NoError(t, err)
	require.Empty(t, cleared.SecretEnc)
}

// Without FILEX_SECRET_KEY a new secret is refused - never kept in the clear
// - and said so in the reader's language; a secret stored before keeps
// working, and so does a save that does not touch it.
func TestExternalAdmin_WithoutTheKeyANewSecretIsRefused(t *testing.T) {
	h, nodeID := liveExternalServer(t, func(c *config.Config) { c.SecretKey = "" })
	ctx := context.Background()

	raw, _ := json.Marshal(map[string]any{"enabled": true, "url": "https://docs.example", "secret": "s3cr3t"})
	req, err := http.NewRequest(http.MethodPatch, h.srv.URL+"/api/admin/external/onlyoffice", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "tr")
	resp, err := h.client.Do(req)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	resp.Body.Close()
	require.Equal(t, http.StatusConflict, resp.StatusCode, "%v", out)
	require.Equal(t, "external_no_secret_key", out["error"], "%v", out)
	require.Contains(t, out["message"], "FILEX_SECRET_KEY", "%v", out)
	row, err := h.Store.GetExternalService(ctx, "onlyoffice")
	if err == nil && row != nil {
		require.NotContains(t, row.SecretEnc, "s3cr3t", "nothing stored in the clear")
	}

	// A secret stored before 0.68 keeps working, and a save of the address
	// alone keeps it.
	require.NoError(t, h.Store.UpsertExternalService(ctx, "onlyoffice", true, "https://docs.example", "legacy-plain", "{}", time.Time{}, "unknown"))
	resp = h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{"url": "https://docs2.example"})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp.Body.Close()
	require.True(t, hs256Signed(configToken(t, h, nodeID), "legacy-plain"))
	done, err := external.TidyStoredSecrets(ctx, h.Store, nil, nil)
	require.NoError(t, err)
	require.Empty(t, done.Sealed, "nothing to seal it with")
	require.Empty(t, done.Cleared)
}

// patchAs sends a PATCH in the reader's language and answers the status
// and the body.
func (h *extHarness) patchAs(t *testing.T, lang, path string, body map[string]any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPatch, h.srv.URL+path, bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", lang)
	resp, err := h.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// onlyOfficeEntry is the ONLYOFFICE row of GET /api/admin/external.
func onlyOfficeEntry(t *testing.T, h *extHarness) map[string]any {
	t.Helper()
	resp := h.Get(t, "/api/admin/external")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out struct {
		Entries []map[string]any `json:"entries"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	resp.Body.Close()
	for _, e := range out.Entries {
		if e["Name"] == "onlyoffice" {
			return e
		}
	}
	t.Fatal("no onlyoffice row")
	return nil
}

// FILEX_ONLYOFFICE_JWT is read from the environment while filex runs and is
// never written to the database - with FILEX_SECRET_KEY and without it, so a
// quick install with no key (the root compose file, the Helm chart) gets a
// working ONLYOFFICE. The page shows the secret as set and coming from the
// environment, and does not take another one; capabilities count it. A
// stored copy of it (what a release before 0.68 wrote) is removed at the
// start, and the service keeps running with the same secret. A secret the
// page stored before stands over it until it is cleared.
func TestExternalAdmin_TheEnvironmentsSecretIsReadNotStored(t *testing.T) {
	for _, key := range []string{extTestSecretKey, ""} {
		t.Run("key "+map[bool]string{true: "set", false: "unset"}[key != ""], func(t *testing.T) {
			h, nodeID := liveExternalServer(t, func(c *config.Config) {
				c.SecretKey = key
				c.ExternalServices.OnlyOffice.JWTSecret = "env-s3cret"
			})
			ctx := context.Background()
			ds := docServerStub(t)
			status, out := h.patchAs(t, "en", "/api/admin/external/onlyoffice", map[string]any{"enabled": true, "url": ds})
			require.Equal(t, http.StatusOK, status, "%v", out)

			row, err := h.Store.GetExternalService(ctx, "onlyoffice")
			require.NoError(t, err)
			require.Empty(t, row.SecretEnc, "never stored")
			require.True(t, hs256Signed(configToken(t, h, nodeID), "env-s3cret"), "the editor is signed with the environment's secret")

			e := onlyOfficeEntry(t, h)
			require.Equal(t, "***", e["SecretEnc"], "shown as set")
			require.Equal(t, true, e["secret_env_managed"])
			require.Equal(t, "FILEX_ONLYOFFICE_JWT", e["secret_env_var"])

			// Capabilities count it: configured, and office thumbnails on.
			resp := h.Get(t, "/api/files/capabilities")
			var caps struct {
				External map[string]struct {
					State string `json:"state"`
				} `json:"external"`
				Thumbs struct {
					Office bool `json:"office"`
				} `json:"thumbs"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&caps))
			resp.Body.Close()
			require.NotEqual(t, "unconfigured", caps.External["onlyoffice"].State)
			require.True(t, caps.Thumbs.Office)

			// Not changed here: another secret, or none, is refused with the
			// variable named; the redaction sent back is not a change.
			for _, secret := range []string{"other", ""} {
				status, out = h.patchAs(t, "en", "/api/admin/external/onlyoffice", map[string]any{"secret": secret})
				require.Equal(t, http.StatusConflict, status, "%q: %v", secret, out)
				require.Equal(t, "external_secret_env_managed", out["error"], "%v", out)
				require.Contains(t, out["message"], "FILEX_ONLYOFFICE_JWT")
				require.Contains(t, out["message"], "does not store it")
			}
			status, _ = h.patchAs(t, "en", "/api/admin/external/onlyoffice", map[string]any{"secret": "***", "url": ds})
			require.Equal(t, http.StatusOK, status)
			row, err = h.Store.GetExternalService(ctx, "onlyoffice")
			require.NoError(t, err)
			require.Empty(t, row.SecretEnc)

			// A copy left by a release before 0.68 goes at the start.
			require.NoError(t, h.Store.UpsertExternalService(ctx, "onlyoffice", true, ds, "env-s3cret", "{}", time.Time{}, "ok"))
			secrets, err := external.NewSecrets(key)
			require.NoError(t, err)
			done, err := external.TidyStoredSecrets(ctx, h.Store, secrets, map[string]string{"onlyoffice": "env-s3cret"})
			require.NoError(t, err)
			require.Equal(t, []string{"onlyoffice"}, done.Cleared)
			row, err = h.Store.GetExternalService(ctx, "onlyoffice")
			require.NoError(t, err)
			require.Empty(t, row.SecretEnc)
			require.True(t, hs256Signed(configToken(t, h, nodeID), "env-s3cret"))

			// A secret the page stored before stands over the environment's
			// and stays the page's; cleared there, the environment's is back.
			require.NoError(t, h.Store.UpsertExternalService(ctx, "onlyoffice", true, ds, "panel-secret", "{}", time.Time{}, "ok"))
			// A save of the address alone: the running configuration is read
			// again (the resolver caches it for a second), the secret kept.
			status, _ = h.patchAs(t, "en", "/api/admin/external/onlyoffice", map[string]any{"url": ds})
			require.Equal(t, http.StatusOK, status)
			require.True(t, hs256Signed(configToken(t, h, nodeID), "panel-secret"))
			e = onlyOfficeEntry(t, h)
			require.Equal(t, false, e["secret_env_managed"])
			status, out = h.patchAs(t, "en", "/api/admin/external/onlyoffice", map[string]any{"secret": ""})
			require.Equal(t, http.StatusOK, status, "%v", out)
			require.True(t, hs256Signed(configToken(t, h, nodeID), "env-s3cret"))
			require.Equal(t, true, onlyOfficeEntry(t, h)["secret_env_managed"])
		})
	}
}

// The regression itself: save in the admin API, open a document, no restart.
func TestOnlyOffice_ConfiguredThroughTheAdminAPIWorksWithoutARestart(t *testing.T) {
	h, nodeID := liveExternalServer(t, nil)

	// Boot state: env carries nothing, so the editor is genuinely unavailable.
	resp := h.Get(t, "/api/files/onlyoffice/config?id="+itoa(nodeID)+"&mode=edit")
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

	// What the operator does in Ayarlar → Dış servisler.
	resp = h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": "https://docs.example", "secret": "s3cr3t",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// ⚠ The assertion the old code could not pass: same process, next request.
	resp = h.Get(t, "/api/files/onlyoffice/config?id="+itoa(nodeID)+"&mode=edit")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out struct {
		DocumentServerURL string         `json:"documentServerUrl"`
		Config            map[string]any `json:"config"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	resp.Body.Close()
	require.Equal(t, "https://docs.example", out.DocumentServerURL)
	require.NotEmpty(t, out.Config["token"], "the descriptor is signed with the secret we just saved")

	// And turning it off is live in the same way.
	resp = h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{"enabled": false})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp = h.Get(t, "/api/files/onlyoffice/config?id="+itoa(nodeID)+"&mode=edit")
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
}

// ⚠ GET redacts the secret to "***". The admin UI re-sends what it was shown,
// so storing that string verbatim would replace a working JWT secret with six
// characters of asterisk — and the only symptom would be the document server
// rejecting every descriptor, days later.
func TestExternalAdmin_PatchIgnoresTheRedactedSecretPlaceholder(t *testing.T) {
	h, nodeID := liveExternalServer(t, nil)

	h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": "https://docs.example", "secret": "s3cr3t",
	})
	require.True(t, hs256Signed(configToken(t, h, nodeID), "s3cr3t"),
		"the descriptor is signed with the secret just saved")

	// A save that only changed the URL, with the redaction echoed back.
	resp := h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": "https://docs.example", "secret": "***",
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	// The signature is checked, not the whole token: the descriptor's fetch
	// address expires to the second, so two descriptors asked for on either
	// side of a second differ (the 0.73.0 gate, task #535).
	tok := configToken(t, h, nodeID)
	require.True(t, hs256Signed(tok, "s3cr3t"), "the descriptor is still signed with the real secret")
	require.False(t, hs256Signed(tok, "***"), "the redaction was not stored as the secret")
}

// An env-pinned service is re-asserted from the environment at every boot, so a
// UI edit applies now and is reverted on restart. The API says so rather than
// letting the operator find out afterwards.
func TestExternalAdmin_ReportsWhichServicesTheEnvironmentPins(t *testing.T) {
	h, _ := liveExternalServer(t, func(c *config.Config) {
		c.ExternalServices.Drawio.URL = "https://draw.env"
	})
	ctx := context.Background()
	require.NoError(t, h.Store.UpsertExternalService(ctx, "drawio", true,
		"https://draw.env", "", "{}", time.Time{}, "ok"))
	require.NoError(t, h.Store.UpsertExternalService(ctx, "onlyoffice", true,
		"https://docs.ui", "s", "{}", time.Time{}, "ok"))

	resp := h.Get(t, "/api/admin/external")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out struct {
		Entries []map[string]any `json:"entries"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	resp.Body.Close()

	byName := map[string]map[string]any{}
	for _, e := range out.Entries {
		byName[e["Name"].(string)] = e
	}
	require.Equal(t, true, byName["drawio"]["env_managed"])
	require.Equal(t, false, byName["onlyoffice"]["env_managed"])
	require.Equal(t, "***", byName["onlyoffice"]["SecretEnc"], "secrets are never returned")
}

func configToken(t *testing.T, h *extHarness, nodeID int64) string {
	t.Helper()
	resp := h.Get(t, "/api/files/onlyoffice/config?id="+itoa(nodeID)+"&mode=edit")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out struct {
		Config map[string]any `json:"config"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	resp.Body.Close()
	tok, _ := out.Config["token"].(string)
	require.NotEmpty(t, tok)
	return tok
}

// ─────────────────────────────────────────────────────────────────────────────
// Issue #17, second round. The fix above made the Test button tell the truth
// about the thing it measured. It still measured only ONE of the three
// addresses that have to work, and its green badge was read as an answer to
// all three: the reporter typed his container name `http://onlyoffice`, filex
// reached it, Test went green, and his browser could not resolve that name at
// all. These tests pin the response shape that stops a reader assuming more
// than was checked.
// ─────────────────────────────────────────────────────────────────────────────

// docServerStub is a document server as far as the health probe is concerned.
func docServerStub(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func (h *extHarness) Post(t *testing.T, path string) map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, h.srv.URL+path, nil)
	require.NoError(t, err)
	resp, err := h.client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out
}

func advisoryCodes(v any) map[string]string {
	out := map[string]string{}
	list, _ := v.([]any)
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		code, _ := m["code"].(string)
		sev, _ := m["severity"].(string)
		out[code] = sev
	}
	return out
}

// The Test result must name its vantage point and the legs it did not cover.
func TestExternalAdmin_TestSaysWhereItProbedFromAndWhatItDidNotCheck(t *testing.T) {
	h, _ := liveExternalServer(t, func(c *config.Config) {
		c.PublicURL = "https://files.example.com"
		c.PublicURLSet = true
	})
	ds := docServerStub(t)
	require.Equal(t, http.StatusOK, h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": ds, "secret": "s3cr3t",
	}).StatusCode)

	out := h.Post(t, "/api/admin/external/onlyoffice/test")
	require.Equal(t, true, out["server_reachable"], "the stub answers /healthcheck")
	require.Equal(t, "filex-server", out["checked_from"],
		"the response must say which machine did the probing")
	require.Equal(t, "https://files.example.com", out["public_url"],
		"the third address is reported: nothing else shows it to the operator")

	legs, _ := out["not_checked"].([]any)
	require.ElementsMatch(t, []any{"browser-to-service", "service-to-filex"}, legs,
		"a green probe must not stand for the legs it never made")
}

// The reporter's shape, and the pair that proves the warning is not noise.
func TestExternalAdmin_WarnsWhenTheAddressCannotWorkInABrowser(t *testing.T) {
	t.Run("published install, loopback document server", func(t *testing.T) {
		h, _ := liveExternalServer(t, func(c *config.Config) {
			c.PublicURL = "https://files.example.com"
			c.PublicURLSet = true
		})
		// httptest listens on 127.0.0.1, so filex reaches it and the browser
		// of anybody who opens files.example.com cannot. Green AND wrong.
		ds := docServerStub(t)
		h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
			"enabled": true, "url": ds, "secret": "s3cr3t",
		})
		out := h.Post(t, "/api/admin/external/onlyoffice/test")
		require.Equal(t, true, out["server_reachable"])
		require.Equal(t, true, out["has_warnings"],
			"reachable from the server is not the same as configured")
		require.Equal(t, "warning", advisoryCodes(out["advisories"])["browser_loopback_host"])
	})

	t.Run("container name", func(t *testing.T) {
		h, _ := liveExternalServer(t, func(c *config.Config) {
			c.PublicURL = "https://files.example.com"
			c.PublicURLSet = true
		})
		h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
			"enabled": true, "url": "http://onlyoffice", "secret": "s3cr3t",
		})
		out := h.Post(t, "/api/admin/external/onlyoffice/test")
		require.Equal(t, "warning", advisoryCodes(out["advisories"])["browser_bare_host"])
	})

	// ⚠ The red proof on the other side: a warning that fires on a working
	// setup is worse than none. Everything on loopback is the developer
	// running filex and the document server on one machine, and it works.
	t.Run("everything on loopback stays quiet", func(t *testing.T) {
		h, _ := liveExternalServer(t, func(c *config.Config) {
			c.PublicURL = "http://localhost:5212"
			c.PublicURLSet = true
		})
		ds := docServerStub(t)
		h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
			"enabled": true, "url": ds, "secret": "s3cr3t",
		})
		out := h.Post(t, "/api/admin/external/onlyoffice/test")
		require.Equal(t, true, out["server_reachable"])
		require.Equal(t, false, out["has_warnings"],
			"filex is reached over localhost, so the browser IS on this host")
	})
}

// ⚠ The badge has to be honest before anyone presses anything. The whole
// defect was a control that read as verified without being asked.
func TestExternalAdmin_ListCarriesAdvisoriesWithoutPressingTest(t *testing.T) {
	h, _ := liveExternalServer(t, func(c *config.Config) {
		c.PublicURL = "https://files.example.com"
		c.PublicURLSet = true
	})
	ctx := context.Background()
	require.NoError(t, h.Store.UpsertExternalService(ctx, "onlyoffice", true,
		"http://onlyoffice", "s3cr3t", "{}", time.Time{}, "ok"))

	resp := h.Get(t, "/api/admin/external")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var out struct {
		Entries   []map[string]any `json:"entries"`
		PublicURL string           `json:"public_url"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	resp.Body.Close()
	require.Equal(t, "https://files.example.com", out.PublicURL)
	for _, e := range out.Entries {
		if e["Name"] == "onlyoffice" {
			require.Equal(t, "warning", advisoryCodes(e["advisories"])["browser_bare_host"])
			return
		}
	}
	t.Fatal("onlyoffice row missing from the list response")
}

// convertingDocServerStub is a document server that answers the conversion
// endpoint and actually downloads the URL it is handed — which is what makes
// the third leg measurable at all. It records the URL so a test can prove
// WHICH address filex handed out.
func convertingDocServerStub(t *testing.T, fetched *string) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/ConvertService.ashx") {
			w.WriteHeader(http.StatusOK) // /healthcheck and friends
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		url, _ := req["url"].(string)
		if fetched != nil {
			*fetched = url
		}
		if resp, err := http.Get(url); err == nil { //nolint:noctx // test stand-in
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"endConvert": true, "fileUrl": "http://example/out.docx"})
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// The third leg stops being a disclaimer: when the document server can be
// asked, the Test result says whether its request reached filex.
func TestExternalAdmin_TestMeasuresTheDocumentServersRouteBack(t *testing.T) {
	h, _ := liveExternalServer(t, func(c *config.Config) {
		c.PublicURL = "https://files.example.com"
		c.PublicURLSet = true
	})
	var handed string
	ds := convertingDocServerStub(t, &handed)
	require.Equal(t, http.StatusOK, h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": ds, "secret": "s3cr3t",
	}).StatusCode)

	out := h.Post(t, "/api/admin/external/onlyoffice/test")

	leg, _ := out["service_to_filex"].(map[string]any)
	require.NotNil(t, leg, "the third leg must be reported")
	require.Equal(t, true, leg["checked"], "the document server answered, so the question WAS put")
	// The public URL is https://files.example.com, which does not exist: the
	// document server could not fetch it, and that is the real verdict rather
	// than a shrug.
	require.Equal(t, false, leg["ok"])
	require.Contains(t, leg["url"], "files.example.com")
	require.Contains(t, handed, "files.example.com")

	legs, _ := out["not_checked"].([]any)
	require.ElementsMatch(t, []any{"browser-to-service"}, legs,
		"a leg that WAS measured must not still be listed as unchecked")
}

// And the field that makes the broken case fixable: the document server is
// sent to the callback address, not to the browser-facing one.
func TestExternalAdmin_CallbackURLIsWhereTheDocumentServerIsSent(t *testing.T) {
	h, _ := liveExternalServer(t, func(c *config.Config) {
		c.PublicURL = "https://files.example.com"
		c.PublicURLSet = true
	})
	var handed string
	ds := convertingDocServerStub(t, &handed)
	require.Equal(t, http.StatusOK, h.Patch(t, "/api/admin/external/onlyoffice", map[string]any{
		"enabled": true, "url": ds, "secret": "s3cr3t",
		"callback_url": h.srv.URL,
	}).StatusCode)

	out := h.Post(t, "/api/admin/external/onlyoffice/test")
	require.Equal(t, h.srv.URL, out["callback_url"], "the saved address must come back on Test")

	leg, _ := out["service_to_filex"].(map[string]any)
	require.Equal(t, true, leg["checked"])
	require.Equal(t, true, leg["ok"], "the document server reached filex at the callback address: %v", leg["detail"])
	require.Contains(t, handed, h.srv.URL)
	require.NotContains(t, handed, "files.example.com")
}
