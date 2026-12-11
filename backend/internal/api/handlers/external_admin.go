// Package handlers — external_admin.go
//
// Admin CRUD for external services (OnlyOffice, Drawio, Mermaid, …).
//
//	GET    /api/admin/external
//	PATCH  /api/admin/external/{name}
//	POST   /api/admin/external/{name}/test
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/external"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/onlyoffice"
	"github.com/brf-tech/filex/backend/internal/publicaddr"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// redactedSecret is what List puts in place of a stored secret. PATCH ignores
// it on the way back in: the admin UI re-sends whatever it was shown, and
// storing this string would replace a working JWT secret with six characters of
// asterisk — a failure that only shows up the next time somebody opens a
// document, which is precisely the class of bug issue #17 was.
const redactedSecret = "***"

// externalIsInstanceWide is the refusal a tenant admin reads. There is ONE
// document server, ONE converter, and one shared JWT secret behind them, so
// this surface decides where every tenant's documents are sent and what
// credential is used to sign the handoff. Repointing it at another host is
// enough to read and rewrite every tenant's office documents in transit, and
// the Test button will dial whatever address it is given.
const externalIsInstanceWide = "external services apply to the whole instance and are managed by the platform operator"

// The vantage point of the server-side probe, and the names of the two legs it
// does not cover. Callers (admin UI, MCP) key off these strings, so they are
// constants rather than inline literals.
const (
	checkedFromServer   = "filex-server"
	legBrowserToService = "browser-to-service"
	legServiceToFilex   = "service-to-filex"
)

// ExternalAdmin handles /api/admin/external.
type ExternalAdmin struct {
	Store db.Store
	Caps  *capability.Service
	// Live is the runtime resolver every consumer reads through. Invalidated
	// on write so an operator's change takes effect on the next request.
	Live *external.Resolver
	// EnvManaged names the services pinned by env/YAML. Those rows are
	// re-asserted from the environment at every boot, so a change made here
	// applies live but does not survive a restart — and the API says so.
	EnvManaged map[string]bool
	// PublicURL is the address filex hands to the document server for the
	// document fetch and the save callback. It is the third address in the
	// three-address problem (see internal/external/advisory.go) and the one
	// nothing used to check, so it travels with every List and Test response.
	PublicURL string
	// PublicURLSet is false when nobody chose PublicURL and it defaulted to
	// http://localhost:5212. Worth saying out loud: an operator who never set
	// it does not know a default is in play.
	PublicURLSet bool
	// Address, when wired, is the install's public address read at the moment
	// of asking (internal/publicaddr) - a value saved on the panel included -
	// and replaces PublicURL / PublicURLSet.
	Address *publicaddr.Address
	// AppUIOrigin is FILEX_APP_UI_ORIGIN and OfficeFrameOrigin
	// FILEX_ONLYOFFICE_FRAME_ORIGIN. With either the editor's api.js runs in a
	// frame on another origin; with neither, in filex's own page - which the
	// ONLYOFFICE card says (external.CodeEditorSameOrigin, task #92).
	AppUIOrigin       string
	OfficeFrameOrigin string
	// ReversePath measures the third leg — the document server's route BACK to
	// filex — by asking it to download a one-shot URL of ours, through the same
	// signed fetch endpoint a document uses, and watching for the request. It
	// also asks whether the document server enforces JWT. A nil target means
	// the configuration in force. Nil when OnlyOffice is not wired, and only
	// meaningful for that service: nothing else calls filex back.
	ReversePath func(ctx context.Context, t *onlyoffice.Target) onlyoffice.ReverseResult
}

// AttachPublicURL wires the process's public URL into the advisories. Kept out
// of NewExternalAdmin so the two call sites (routes.go and the MCP admin
// surface) cannot silently disagree about the constructor signature.
func (h *ExternalAdmin) AttachPublicURL(publicURL string, set bool) {
	h.PublicURL = publicURL
	h.PublicURLSet = set
}

// AttachAddress wires the install's public address (internal/publicaddr), so
// a value saved on the panel reaches the advisories at once.
func (h *ExternalAdmin) AttachAddress(a *publicaddr.Address) { h.Address = a }

// publicURL is the address in force and whether somebody named it.
func (h *ExternalAdmin) publicURL() (string, bool) {
	if h.Address != nil {
		return h.Address.URL(), h.Address.Declared()
	}
	return h.PublicURL, h.PublicURLSet
}

// publicURLText is the address in force, for the answers that show it.
func (h *ExternalAdmin) publicURLText() string {
	u, _ := h.publicURL()
	return u
}

// AttachAppUIOrigin wires FILEX_APP_UI_ORIGIN into the advisories, beside the
// public URL and for the same two call sites.
func (h *ExternalAdmin) AttachAppUIOrigin(origin string) {
	h.AppUIOrigin = origin
}

// AttachOfficeFrameOrigin wires FILEX_ONLYOFFICE_FRAME_ORIGIN into the same
// advisories.
func (h *ExternalAdmin) AttachOfficeFrameOrigin(origin string) {
	h.OfficeFrameOrigin = origin
}

// advisories runs the shape checks for one row. The DNS note is only worth a
// lookup when an operator is waiting (Test); List passes nil so opening the
// admin page never blocks on a resolver.
func (h *ExternalAdmin) advisories(ctx context.Context, name, url, callbackURL string, lookup external.LookupFunc) []external.Advisory {
	publicURL, set := h.publicURL()
	return external.Advise(external.AdvisoryInput{
		Service: name, ServiceURL: url,
		PublicURL: publicURL, PublicURLSet: set,
		CallbackURL: callbackURL, Lookup: lookup,
		AppUIOrigin: h.AppUIOrigin, OfficeFrameOrigin: h.OfficeFrameOrigin,
	})
}

// NewExternalAdmin constructs the handler.
func NewExternalAdmin(store db.Store, caps *capability.Service, live *external.Resolver, envManaged map[string]bool) *ExternalAdmin {
	return &ExternalAdmin{Store: store, Caps: caps, Live: live, EnvManaged: envManaged}
}

// List returns every configured external service.
func (h *ExternalAdmin) List(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, externalIsInstanceWide) {
		return
	}
	rows, err := h.Store.ListExternalServices(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		secret := row.SecretEnc
		if secret != "" || h.Live.EnvSecret(row.Name) != "" {
			secret = redactedSecret
		}
		entry := map[string]any{
			// Historical PascalCase wire shape — web/src/api/external.ts reads
			// both cases, but existing installs' admin bundles read only these.
			"Name":        row.Name,
			"Enabled":     row.Enabled,
			"URL":         row.URL,
			"SecretEnc":   secret,
			"OptionsJSON": row.OptionsJSON,
			// The address the service comes back to, lifted out of the options
			// blob so a client never has to parse it.
			"callback_url": external.CallbackURLFromOptions(row.OptionsJSON),
			// Where filex itself reaches the service (GitHub #143), and the
			// address its own requests go to: the internal one when set, else
			// the URL - the server's answer, so the page keeps no copy.
			"internal_url": external.InternalURLFromOptions(row.OptionsJSON),
			"server_url":   external.ServerAddress(row.URL, row.OptionsJSON),
			"LastCheck":    row.LastCheck,
			"LastState":    row.LastState,
			"env_managed":  h.EnvManaged[row.Name],
			// The secret in force is the environment's (FILEX_ONLYOFFICE_JWT):
			// read from the configuration, never stored, and not changed here
			// (external/secret.go). secret_env_var names the variable.
			"secret_env_managed": h.Live.SecretFromEnv(row.Name, row.SecretEnc),
			// ⚠ Advisories ride on List, not only on Test. The whole defect
			// was a badge that looked settled without anyone pressing
			// anything; an operator must be able to see a browser-unreachable
			// address the moment the page paints.
			"advisories": h.advisories(r.Context(), row.Name, row.URL, external.CallbackURLFromOptions(row.OptionsJSON), nil),
		}
		if h.Live.SecretFromEnv(row.Name, row.SecretEnc) {
			entry["secret_env_var"] = external.EnvSecretVar[row.Name]
		}
		if row.Name == external.OnlyOffice {
			for k, v := range h.editorLangFields(row.OptionsJSON) {
				entry[k] = v
			}
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":    out,
		"public_url": h.publicURLText(),
	})
}

type extPatchReq struct {
	Enabled     *bool   `json:"enabled,omitempty"`
	URL         *string `json:"url,omitempty"`
	Secret      *string `json:"secret,omitempty"`       // plaintext from the page; stored sealed (external.Secrets)
	OptionsJSON *string `json:"options_json,omitempty"` // raw JSON blob
	// CallbackURL is the address the SERVICE reaches filex at. Sent as its own
	// field rather than as a hand-assembled options blob so a client cannot
	// wipe the row's other options by writing only this one.
	CallbackURL *string `json:"callback_url,omitempty"`
	// InternalURL is the address FILEX reaches the service at, when it is not
	// URL (GitHub #143). "" clears it. Its own field, like CallbackURL.
	InternalURL *string `json:"internal_url,omitempty"`
	// EditorLang is ONLYOFFICE's editor language: "auto" (each person's own
	// filex language) or one of the languages List offers (editor_languages).
	// Its own field for the same reason as CallbackURL. ONLYOFFICE only.
	EditorLang *string `json:"editor_lang,omitempty"`
}

// editorLangFields is what the ONLYOFFICE row of List says about the editor's
// language: the setting in force (anything stored that ONLYOFFICE does not
// offer reads as "auto", as the editor treats it), the languages it may be
// set to - the server's list, names included, so the page has no copy - and
// whether FILEX_ONLYOFFICE_LANG pins it.
func (h *ExternalAdmin) editorLangFields(optionsJSON string) map[string]any {
	lang, ok := onlyoffice.NormalizeEditorLang(external.EditorLangFromOptions(optionsJSON))
	if !ok {
		lang = onlyoffice.EditorLangAuto
	}
	return map[string]any{
		"editor_lang":             lang,
		"editor_languages":        onlyoffice.EditorLanguages(),
		"editor_lang_env_managed": h.EnvManaged[external.EnvPinEditorLang],
	}
}

// Update upserts a row and re-runs the health probe.
func (h *ExternalAdmin) Update(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, externalIsInstanceWide) {
		return
	}
	name := chi.URLParam(r, "name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name required"})
		return
	}
	var req extPatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	cur, _ := h.Store.GetExternalService(r.Context(), name)
	enabled := true
	url := ""
	secret := ""
	options := "{}"
	if cur != nil {
		enabled = cur.Enabled
		url = cur.URL
		secret = cur.SecretEnc
		options = cur.OptionsJSON
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if req.URL != nil {
		url = *req.URL
	}
	if req.OptionsJSON != nil {
		options = *req.OptionsJSON
	}
	// ⚠ An address the service can be reached at, or none. "bu-bir-adres-
	// degil" was stored and then probed (release-candidate sweep, 2026-09-22,
	// QA #38); the admin page checks the same rule (web lib/formCheck
	// isHttpUrl) before it sends anything.
	if !httpAddress(url) || (req.CallbackURL != nil && !httpAddress(*req.CallbackURL)) ||
		(req.InternalURL != nil && !httpAddress(*req.InternalURL)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "url_invalid",
			"message": srvtext.Text(langOf(r), "server.external.url_invalid", nil),
		})
		return
	}
	if req.CallbackURL != nil {
		merged, err := external.WithCallbackURL(options, *req.CallbackURL)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		options = merged
	}
	if req.InternalURL != nil {
		merged, err := external.WithInternalURL(options, *req.InternalURL)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		options = merged
	}
	// ONLYOFFICE's editor language: "auto" or a language ONLYOFFICE offers,
	// written the way its list writes it. Anything else is refused rather than
	// stored to be read as "auto" later: the administrator would be shown the
	// language they typed while every editor ignored it.
	if req.EditorLang != nil {
		lang, ok := onlyoffice.NormalizeEditorLang(*req.EditorLang)
		if !ok || name != external.OnlyOffice {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "editor_lang_invalid",
				"message": srvtext.Text(langOf(r), "server.external.editor_lang_invalid", nil),
			})
			return
		}
		merged, err := external.WithEditorLang(options, lang)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		options = merged
		auth.AddAuditDetail(r.Context(), "editor_lang", lang)
	}
	if req.Secret != nil && *req.Secret != redactedSecret {
		// The environment's secret is not changed here: it is read from the
		// configuration and never stored (external/secret.go).
		stored := ""
		if cur != nil {
			stored = cur.SecretEnc
		}
		if h.Live.SecretFromEnv(name, stored) {
			writeError(w, r, http.StatusConflict, "external_secret_env_managed", apierr.Params{"env": external.EnvSecretVar[name]})
			return
		}
		// Stored sealed with the instance's key, bound to this row, like
		// every secret filex reads back; "" clears it. Without
		// FILEX_SECRET_KEY a new secret is refused, never kept in the clear.
		sealed, err := h.Live.Secrets().Seal(name, *req.Secret)
		if errors.Is(err, external.ErrNoSecretKey) {
			writeError(w, r, http.StatusConflict, "external_no_secret_key", nil)
			return
		}
		if err != nil {
			writeInternal(w, r, "external.seal", err)
			return
		}
		secret = sealed
	}
	if err := h.Store.UpsertExternalService(r.Context(), name, enabled, url, secret, options, nowOrZero(), "unknown"); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// Invalidate the capability cache so the new URL is probed on next call.
	if h.Caps != nil {
		h.Caps.Invalidate()
	}
	// ⚠ And the runtime resolver, which is the half that used to be missing:
	// before this, the row was saved and reported back correctly while every
	// consumer kept using the boot-time value, so the UI showed a green Test
	// next to a feature that answered "not configured" (issue #17).
	h.Live.Invalidate()
	resp := map[string]any{"ok": true, "env_managed": h.EnvManaged[name]}
	if h.EnvManaged[name] {
		note := envPinnedNote(name)
		resp["note"] = note
		resp["env_var"] = externalEnvVar[name]
		// The audit row says it too: the environment named this service, and
		// the change made here is the one that stands.
		auth.AddAuditDetail(r.Context(), "env_managed", true)
		auth.AddAuditDetail(r.Context(), "note", note)
	}
	// The editor language has a variable of its own, seeding it the same way.
	if req.EditorLang != nil && h.EnvManaged[external.EnvPinEditorLang] {
		resp["editor_lang_env_managed"] = true
		auth.AddAuditDetail(r.Context(), "editor_lang_env_managed", true)
	}
	auth.AddAuditDetail(r.Context(), "enabled", enabled)
	writeJSON(w, http.StatusOK, resp)
}

// externalEnvVar names the environment variable that pins each service
// (config.go; the config file's external_services.<name>.url does the same).
var externalEnvVar = map[string]string{
	external.OnlyOffice: "FILEX_ONLYOFFICE_URL",
	external.Drawio:     "FILEX_DRAWIO_URL",
}

// envPinnedNote is what the PATCH answer and the audit row say about an edit
// to a service the environment names (task #258: a SEED since 0.57, no
// longer written back at every start): the change stands, and `filex settings
// reseed --external` is how the environment's value is written again. The
// External services card says the same (external.envManagedHint).
func envPinnedNote(name string) string {
	v := externalEnvVar[name]
	if v == "" {
		v = "an environment variable"
	}
	return "Applied, and it stands across restarts: " + v + " only gave this service its first value. " +
		"To write the environment's value again, run filex settings reseed --external and restart filex."
}

// Test runs an immediate health probe and returns the state.
func (h *ExternalAdmin) Test(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, externalIsInstanceWide) {
		return
	}
	name := chi.URLParam(r, "name")
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name required"})
		return
	}
	if h.Caps == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "capability service unavailable"})
		return
	}
	// The values in the admin page's form, when it sent them. "Test now" used
	// to probe the SAVED row while the box held another address, so an
	// operator who typed a new URL and pressed Test was told about the old
	// one (issue #80). The form's values are tested as they are, and nothing
	// is saved: a Test must not switch every open editor over to an address
	// that has not been checked yet. An empty body tests the saved row, as
	// before.
	var draft extPatchReq
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&draft); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
			return
		}
	}
	var (
		vals    testValues
		unsaved bool
	)
	if cur, err := h.Store.GetExternalService(r.Context(), name); err == nil && cur != nil {
		vals, unsaved = testValuesOf(cur, h.Live, draft)
	}
	if unsaved && (!httpAddress(vals.url) || !httpAddress(vals.callback) || !httpAddress(vals.internal)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "url_invalid",
			"message": srvtext.Text(langOf(r), "server.external.url_invalid", nil),
		})
		return
	}
	var state *model.ExternalServiceState
	if unsaved {
		// Probed, not stored: the row's verdict stays about the row.
		state = h.Caps.ProbeExternalValues(name, vals.enabled, vals.url, vals.internal, vals.secret)
	} else {
		var err error
		state, err = h.Caps.ProbeExternal(r.Context(), name)
		if err != nil {
			// "no rows in result set" → unknown service, not a probe
			// failure. Surface that as 404 so callers (and Cypress) can
			// distinguish "service down" from "you misspelled the name".
			if strings.Contains(err.Error(), "no rows in result set") || strings.Contains(err.Error(), "not found") {
				writeJSON(w, http.StatusNotFound, map[string]string{
					"error": "unknown external service: " + name,
					"name":  name,
				})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":           false,
				"reachable":    false,
				"error":        err.Error(),
				"name":         name,
				"checked_from": checkedFromServer,
				"public_url":   h.publicURLText(),
			})
			return
		}
	}
	// ⚠ Say WHAT was verified, and by whom. This probe left the filex
	// process and nothing else: it says nothing about the browser that loads
	// the editor, and nothing about the document server's route back to
	// filex. A green light standing for three questions is exactly what sent
	// issue #17 round a second time.
	callbackURL := vals.callback
	adv := h.advisories(r.Context(), name, state.URL, callbackURL, external.SystemLookup(r.Context(), 2*time.Second))
	// The third leg, measured rather than disclaimed — when there is something
	// to measure. A service with no URL or no secret cannot be asked anything,
	// and a failed ask is reported as unchecked, never as a broken route.
	reverse := onlyoffice.ReverseResult{}
	if name == external.OnlyOffice && h.ReversePath != nil && state.State == "ok" {
		var target *onlyoffice.Target
		if unsaved {
			// The probe is signed with the form's secret and verified against
			// it, since that is what is being tested.
			target = &onlyoffice.Target{
				DocumentServerURL: vals.url, Secret: vals.secret, CallbackURL: vals.callback, Draft: true,
				// The questions go where filex reaches the document server -
				// the form's internal address (GitHub #143): its URL is the
				// browser's.
				InternalURL: vals.internal,
			}
		}
		reverse = h.ReversePath(r.Context(), target)
	}
	// A document server that took a request with no token does not enforce
	// JWT: it refuses filex's editor token, filters private addresses, and its
	// save callbacks arrive unsigned, which filex refuses (issue #80). That is
	// a warning on the card, translated by code like every other advisory.
	if reverse.JWTEnforced != nil && !*reverse.JWTEnforced {
		adv = append(adv, external.JWTNotEnforced(state.URL))
	}
	notChecked := []string{legBrowserToService}
	if !reverse.Checked {
		notChecked = append(notChecked, legServiceToFilex)
	}
	resp := map[string]any{
		"ok":        true,
		"name":      name,
		"reachable": state.State == "ok",
		"url":       state.URL,
		"state":     state.State,
		// detail is what the probe saw when the answer was not healthy — a
		// status code, a timeout, a connection error (issue #17). "Not
		// reachable" alone sent an operator to the network over a 502.
		"detail": state.Detail,
		// checked_from is the vantage point of THIS result. The admin page
		// runs its own probe from the browser and reports the two separately.
		"checked_from": checkedFromServer,
		// not_checked names the legs this response does not settle. The
		// browser leg is answered by the admin page. The callback leg is
		// answered right below — but only when the document server took the
		// question, so it stays on this list whenever it did not.
		"not_checked": notChecked,
		// service_to_filex is the leg the document server has to walk. checked
		// false means the question could not be put, which is not the same as
		// a broken route and must not be rendered as one.
		"service_to_filex": reverse,
		"public_url":       h.publicURLText(),
		// The address the document server was sent to, so the admin page can
		// show what it measured rather than what it assumed.
		"callback_url": callbackURL,
		// And where the server's own leg went (GitHub #143): the internal
		// address when one is set, else the URL.
		"internal_url": strings.TrimRight(strings.TrimSpace(vals.internal), "/"),
		"server_url":   serverURLOf(state.URL, vals.internal),
		"advisories":   adv,
		// complete is false whenever anything is unsettled or wrong. It is
		// deliberately NOT "the probe succeeded": that is the conflation this
		// change exists to remove.
		"server_reachable": state.State == "ok",
		"has_warnings":     external.HasWarning(adv),
		// unsaved: this result is about the values the request carried, which
		// differ from the saved row. Nothing was stored.
		"unsaved": unsaved,
	}
	// ⚠ Say WHAT is missing. "unconfigured" on a service that has a URL means
	// the other half of its configuration is absent, and the operator is
	// looking at a Document Server they know is up — leaving them to guess is
	// how issue #17 read from the outside.
	if state.State == "unconfigured" && state.URL != "" {
		resp["error"] = "the URL is set but the JWT secret is not; OnlyOffice signs every editor session with it"
	}
	writeJSON(w, http.StatusOK, resp)
}

// testValues is what a Test probes: the saved row, with the form's values
// over it.
type testValues struct {
	enabled  bool
	url      string
	secret   string
	callback string
	internal string
}

// serverURLOf is where the server's own requests go: the internal address
// when one is set, else the URL (external.ServerAddress, for values that are
// not a row's).
func serverURLOf(url, internal string) string {
	if in := strings.TrimRight(strings.TrimSpace(internal), "/"); in != "" {
		return in
	}
	return strings.TrimRight(strings.TrimSpace(url), "/")
}

// testValuesOf lays a Test's body over the saved row. unsaved reports whether
// anything differs from the row. A secret that is empty (the form keeps the
// stored one) or the "***" placeholder List returns is not a change. The
// saved secret is the one in force: the row's, opened (a sealed value is not
// the secret), else the environment's.
func testValuesOf(cur *db.ExternalService, live *external.Resolver, d extPatchReq) (testValues, bool) {
	saved := testValues{
		enabled:  cur.Enabled,
		url:      cur.URL,
		secret:   live.SecretInForce(cur.Name, cur.SecretEnc),
		callback: external.CallbackURLFromOptions(cur.OptionsJSON),
		internal: external.InternalURLFromOptions(cur.OptionsJSON),
	}
	v := saved
	if d.Enabled != nil {
		v.enabled = *d.Enabled
	}
	if d.URL != nil {
		v.url = *d.URL
	}
	if d.Secret != nil && *d.Secret != "" && *d.Secret != redactedSecret {
		v.secret = *d.Secret
	}
	if d.CallbackURL != nil {
		v.callback = *d.CallbackURL
	}
	if d.InternalURL != nil {
		v.internal = strings.TrimRight(strings.TrimSpace(*d.InternalURL), "/")
	}
	return v, v != saved
}

func nowOrZero() time.Time { return time.Now() }

// httpAddress: empty (no address), or an absolute http(s) URL with a host.
func httpAddress(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	u, err := neturl.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// _ keeps db pkg import alive even if linter complains (we use db.Store).
var _ db.Store = nil
