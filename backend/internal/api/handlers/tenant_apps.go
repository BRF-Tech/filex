// Package handlers: tenant_apps.go
//
// An app in one tenant (docs/MULTI-TENANCY.md → Apps in a tenant,
// internal/wasmplugin tenant.go). The tenant's own doors, for the tenant's
// administrator (or the platform operator with `?tenant=<id>`, TenantSelf):
//
//	GET  /api/admin/tenant/apps                       the apps, and whether each runs here
//	GET  /api/admin/tenant/apps/{app}                 one app with the tenant's settings
//	PUT  /api/admin/tenant/apps/{app}/settings        {values: {key: value | null}}
//	PUT  /api/admin/tenant/apps/{app}/enabled         {enabled}
//	GET  /api/admin/tenant/apps/{app}/setup/view      the app's setup, for this tenant
//	POST /api/admin/tenant/apps/{app}/setup/view      one event of it
//
// and the platform operator's, beside the app's other ones:
//
//	GET  /api/admin/app-plugins/{id}/tenants          every tenant: allowed, on, own settings
//	PUT  /api/admin/app-plugins/{id}/tenants/{tenant} {allowed}
//	PUT  /api/admin/app-plugins/{id}/setting-locks    {keys}: the settings no tenant changes
package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// TenantApps handles /api/admin/tenant/apps.
type TenantApps struct {
	// Self decides whose tenant a request is (TenantSelf.target).
	Self *TenantSelf
	// Registry is nil when the app runtime is off: no apps.
	Registry *wasmplugin.Registry
}

// target is the tenant and, for a door that names one, the app. It writes the
// refusal and answers nil when there is one.
func (h *TenantApps) target(w http.ResponseWriter, r *http.Request) *model.Provider {
	p, _ := h.Self.target(w, r)
	if p == nil {
		return nil
	}
	if h.Registry == nil {
		writeError(w, r, http.StatusNotFound, "app_plugins_disabled", nil)
		return nil
	}
	return p
}

// fail answers a refusal of the registry.
func (h *TenantApps) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ie *wasmplugin.InstallError
	if errors.As(err, &ie) {
		switch ie.Code {
		case wasmplugin.ErrCodeNotFound:
			writeErrorSaid(w, r, http.StatusNotFound, "not_found", "app_missing", nil)
			return
		case wasmplugin.ErrCodeTenantBlocked, wasmplugin.ErrCodeSettingLocked, wasmplugin.ErrCodeNotTenantSetting:
			writeError(w, r, http.StatusForbidden, ie.Code, nil, "detail", ie.Message)
			return
		}
	}
	writeAppFailure(w, langOf(r), err)
}

// List answers the tenant's apps.
func (h *TenantApps) List(w http.ResponseWriter, r *http.Request) {
	p, _ := h.Self.target(w, r)
	if p == nil {
		return
	}
	apps := []wasmplugin.TenantApp{}
	if h.Registry != nil {
		var err error
		if apps, err = h.Registry.TenantApps(r.Context(), p.ID); err != nil {
			writeInternal(w, r, "tenant apps", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": apps})
}

// Get answers one app with the tenant's settings.
func (h *TenantApps) Get(w http.ResponseWriter, r *http.Request) {
	p := h.target(w, r)
	if p == nil {
		return
	}
	h.answer(w, r, p)
}

func (h *TenantApps) answer(w http.ResponseWriter, r *http.Request, p *model.Provider) {
	ans, err := h.Registry.TenantApp(r.Context(), p.ID, chi.URLParam(r, "app"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ans)
}

// audit names the app and the tenant on the request's audit row.
func (h *TenantApps) audit(r *http.Request, p *model.Provider) {
	app := chi.URLParam(r, "app")
	auth.SetAuditTarget(r.Context(), app, app)
	auth.AddAuditDetail(r.Context(), "tenant", p.ID)
}

// PutSettings changes the tenant's own values.
func (h *TenantApps) PutSettings(w http.ResponseWriter, r *http.Request) {
	p := h.target(w, r)
	if p == nil {
		return
	}
	var req struct {
		Values map[string]*string `json:"values"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	// The keys, never a value: one of them may be a password.
	h.audit(r, p)
	keys := make([]string, 0, len(req.Values))
	for k := range req.Values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	auth.AddAuditDetail(r.Context(), "settings", keys)
	if err := h.Registry.PutTenantSettings(r.Context(), p.ID, chi.URLParam(r, "app"), req.Values); err != nil {
		if writeSettingInvalid(w, r, err) {
			return
		}
		h.fail(w, r, err)
		return
	}
	h.answer(w, r, p)
}

// writeSettingInvalid answers a value its manifest field does not accept
// (wrong type, not one of the options, outside min/max, a required one left
// empty): nothing was stored, and the field is named with the reason in the
// administrator's language. False when err is something else.
func writeSettingInvalid(w http.ResponseWriter, r *http.Request, err error) bool {
	var se *wasmplugin.SettingError
	if !errors.As(err, &se) {
		return false
	}
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"error":   "setting_invalid",
		"field":   se.Key,
		"reason":  se.Code,
		"message": se.Say(langOf(r)),
	})
	return true
}

// PutEnabled is the tenant's own switch: who may use an app, so a signed-in
// administrator's.
func (h *TenantApps) PutEnabled(w http.ResponseWriter, r *http.Request) {
	p := h.target(w, r)
	if p == nil || !requireSession(w, r, "switching an app on or off") {
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil || req.Enabled == nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	h.audit(r, p)
	auth.AddAuditDetail(r.Context(), "enabled", *req.Enabled)
	if err := h.Registry.SetTenantEnabled(r.Context(), p.ID, chi.URLParam(r, "app"), *req.Enabled); err != nil {
		h.fail(w, r, err)
		return
	}
	h.answer(w, r, p)
}

// SetupView answers GET (the app's setup opened for this tenant) and POST
// (one event of it).
func (h *TenantApps) SetupView(w http.ResponseWriter, r *http.Request) {
	p := h.target(w, r)
	if p == nil {
		return
	}
	req, ok := readSetupViewReq(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost {
		h.audit(r, p)
	}
	s, setup, err := h.Registry.TenantSetupView(r.Context(), p.ID, chi.URLParam(r, "app"), auth.UserFrom(r.Context()), langOf(r),
		wire.ViewEventInput{Event: req.Event, ActionID: req.ActionID, State: req.State, Data: req.Data})
	if err != nil {
		var ce *wasmplugin.CallError
		switch {
		case errors.Is(err, wasmplugin.ErrNoSetup):
			writeError(w, r, http.StatusNotFound, "setup_not_needed", nil)
		case errors.As(err, &ce):
			writeAppCallFailure(w, r, err)
		default:
			h.fail(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"surface": s, "setup": setup})
}

// readSetupViewReq reads one event of an app's setup view: "open" for a GET.
func readSetupViewReq(w http.ResponseWriter, r *http.Request) (setupViewReq, bool) {
	req := setupViewReq{Event: "open"}
	if r.Method == http.MethodPost {
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
			writeError(w, r, http.StatusBadRequest, "bad_json", nil)
			return req, false
		}
		if req.Event == "" {
			req.Event = "open"
		}
	}
	return req, true
}

// ── The platform operator's doors ──────────────────────────────────────────

// Tenants answers how an app stands in every tenant.
func (h *AppPluginsAdmin) Tenants(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) {
		return
	}
	p, ok := h.plugin(w, r)
	if !ok {
		return
	}
	h.answerTenants(w, r, p)
}

func (h *AppPluginsAdmin) answerTenants(w http.ResponseWriter, r *http.Request, p *wasmplugin.Installed) {
	ans, err := h.Registry.AppTenants(r.Context(), p.Row.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ans)
}

// PutTenant says whether an app may run in a tenant.
func (h *AppPluginsAdmin) PutTenant(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) || !requireSession(w, r, "letting an app run in a tenant") {
		return
	}
	p, ok := h.plugin(w, r)
	if !ok {
		return
	}
	tenant, err := parseInt64(chi.URLParam(r, "tenant"))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_id", nil)
		return
	}
	var req struct {
		Allowed *bool `json:"allowed"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil || req.Allowed == nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(p.Row.ID, 10), p.Row.Name)
	auth.AddAuditDetail(r.Context(), "tenant", tenant)
	auth.AddAuditDetail(r.Context(), "allowed", *req.Allowed)
	if err := h.Registry.SetTenantAllowed(r.Context(), p.Row.ID, tenant, *req.Allowed); err != nil {
		if errors.Is(err, wasmplugin.ErrNoSuchTenant) {
			writeError(w, r, http.StatusNotFound, "tenant_missing", nil)
			return
		}
		h.fail(w, r, err)
		return
	}
	h.answerTenants(w, r, p)
}

// PutSettingLocks replaces the settings no tenant may have its own value of.
func (h *AppPluginsAdmin) PutSettingLocks(w http.ResponseWriter, r *http.Request) {
	if !h.gate(w, r) || !requireSession(w, r, "locking an app's settings") {
		return
	}
	p, ok := h.plugin(w, r)
	if !ok {
		return
	}
	var req struct {
		Keys *[]string `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil || req.Keys == nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(p.Row.ID, 10), p.Row.Name)
	auth.AddAuditDetail(r.Context(), "locked", *req.Keys)
	if err := h.Registry.PutSettingLocks(r.Context(), p.Row.ID, *req.Keys); err != nil {
		var ie *wasmplugin.InstallError
		if errors.As(err, &ie) && ie.Code == wasmplugin.ErrCodeNotTenantSetting {
			writeError(w, r, http.StatusBadRequest, ie.Code, nil, "detail", ie.Message)
			return
		}
		h.fail(w, r, err)
		return
	}
	h.answerTenants(w, r, p)
}
