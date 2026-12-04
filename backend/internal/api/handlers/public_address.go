package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/publicaddr"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// PublicAddress serves the install's public address on the admin panel
// (Admin → Settings → General, task #408): the address every link filex hands
// out is built on (internal/publicaddr).
//
//	GET /api/admin/public-address               → publicAddressView
//	PUT /api/admin/public-address {"url": "…"}  → publicAddressView ("" clears)
//
// FILEX_PUBLIC_URL and `public_url` in config.yaml win over the panel: while
// one of them names the address, the GET says which and a PUT is refused
// (409). The instance's: a tenant's administrator is refused both.
type PublicAddress struct {
	Address *publicaddr.Address
}

// NewPublicAddress builds the handler.
func NewPublicAddress(a *publicaddr.Address) *PublicAddress {
	return &PublicAddress{Address: a}
}

// AuditPublicAddress is the audit action of a change on the panel.
const (
	AuditPublicAddress       = "public_address.update"
	auditPublicAddressTarget = "public_address"
	publicAddressIsInstances = "the public address"
)

// publicAddressView is the setting as the panel draws it.
type publicAddressView struct {
	// URL is the address links are built on now: the configured one, or the
	// built-in guess while nobody named one.
	URL string `json:"url"`
	// Set: somebody named it (Source says who). False: URL is the guess, and
	// the panel keeps its "public address not set" banner.
	Set bool `json:"set"`
	// Source: "env" (FILEX_PUBLIC_URL), "config" (`public_url` in
	// config.yaml), "panel", or "" while nobody named one.
	Source string `json:"source"`
	// Pinned: the environment or the file names it, so the panel shows it
	// read-only.
	Pinned bool `json:"pinned"`
	// Stored is the panel's own value ("" for none), also while a pinned
	// address overrides it.
	Stored string `json:"stored"`
	// Guess is the address an install nobody configured uses.
	Guess string `json:"guess"`
	// BasePath is the path filex is served under ("" at the root): a saved
	// address carries exactly it.
	BasePath string `json:"base_path"`
	// Suggestion is the address this administrator reached filex at, offered
	// to be saved with one click - "" when it is the address already in
	// force, when it is not an address the panel would take, or while the
	// address is pinned. ⚠ Never saved by itself: a request's Host header is
	// its sender's word.
	Suggestion string `json:"suggestion"`
	// EnvVar and ConfigKey name the two places that pin it.
	EnvVar    string `json:"env_var"`
	ConfigKey string `json:"config_key"`
}

func (h *PublicAddress) view(r *http.Request) publicAddressView {
	a := h.Address
	_, src := a.Configured()
	v := publicAddressView{
		URL:       a.URL(),
		Set:       src != publicaddr.SourceNone,
		Source:    string(src),
		Pinned:    a.Pinned(),
		Stored:    a.Stored(),
		Guess:     a.Guess(),
		BasePath:  a.BasePath(),
		EnvVar:    "FILEX_PUBLIC_URL",
		ConfigKey: "public_url",
	}
	if !v.Pinned {
		if s, err := a.Check(publicaddr.RequestOrigin(r)); err == nil && (s != v.URL || !v.Set) {
			v.Suggestion = s
		}
	}
	return v
}

// Get answers the setting.
func (h *PublicAddress) Get(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, publicAddressIsInstances) {
		return
	}
	writeJSON(w, http.StatusOK, h.view(r))
}

// Put checks and stores the panel's value ("" clears it) and applies it at
// once; the audit row holds the address before and after.
func (h *PublicAddress) Put(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, publicAddressIsInstances) {
		return
	}
	var req struct {
		URL *string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.URL == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `send {"url": "https://files.example.com"}, or "" to clear it`})
		return
	}
	lang := requestLang(r)
	before := h.Address.Stored()
	stored, err := h.Address.Save(r.Context(), *req.URL)
	if err != nil {
		var ce *publicaddr.CheckError
		switch {
		case errors.Is(err, publicaddr.ErrPinned):
			_, src := h.Address.Configured()
			writeJSON(w, http.StatusConflict, map[string]string{
				"error":   "public_address_pinned",
				"source":  string(src),
				"message": srvtext.Text(lang, "server.public_address.pinned", srvtext.Vars{"name": pinnedBy(src)}),
			})
		case errors.As(err, &ce):
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error":   ce.Msg,
				"code":    ce.Code,
				"field":   "url",
				"message": publicAddressRefusal(lang, ce),
			})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}
	ctx := r.Context()
	auth.SetAuditAction(ctx, AuditPublicAddress, auditPublicAddressTarget)
	auth.AddAuditDetail(ctx, "before", before)
	auth.AddAuditDetail(ctx, "after", stored)
	auth.AddAuditDetail(ctx, "in_force", h.Address.URL())
	writeJSON(w, http.StatusOK, h.view(r))
}

// pinnedBy names what pins the address, as the panel prints it.
func pinnedBy(src publicaddr.Source) string {
	if src == publicaddr.SourceEnv {
		return "FILEX_PUBLIC_URL"
	}
	return "public_url (config.yaml)"
}

// publicAddressRefusal is the sentence the panel shows under the field, in
// the reader's language.
func publicAddressRefusal(lang string, ce *publicaddr.CheckError) string {
	switch ce.Code {
	case publicaddr.CodeNotURL:
		return srvtext.Text(lang, "server.public_address.not_url", srvtext.Vars{"entry": ce.Entry})
	case publicaddr.CodeScheme:
		return srvtext.Text(lang, "server.public_address.scheme", nil)
	case publicaddr.CodeUserinfo:
		return srvtext.Text(lang, "server.public_address.userinfo", nil)
	case publicaddr.CodeQuery:
		return srvtext.Text(lang, "server.public_address.query", nil)
	case publicaddr.CodeFragment:
		return srvtext.Text(lang, "server.public_address.fragment", nil)
	case publicaddr.CodeHost:
		return srvtext.Text(lang, "server.public_address.host", srvtext.Vars{"entry": ce.Entry})
	case publicaddr.CodeTaken:
		return srvtext.Text(lang, "server.public_address.taken", srvtext.Vars{"entry": ce.Entry})
	case publicaddr.CodePath:
		switch {
		case ce.Path != "" && ce.Base == "":
			return srvtext.Text(lang, "server.public_address.path_root", srvtext.Vars{"path": ce.Path})
		case ce.Path != "":
			return srvtext.Text(lang, "server.public_address.path_base", srvtext.Vars{"path": ce.Path, "base": ce.Base})
		}
		return srvtext.Text(lang, "server.public_address.path_invalid", srvtext.Vars{"entry": ce.Entry})
	}
	return ce.Msg
}

// refusePublicAddressSetting keeps the generic settings API from writing the
// panel's row past the checks, the audit row and the live value: the address
// has its own door.
func refusePublicAddressSetting(w http.ResponseWriter, key string) bool {
	if key != publicaddr.SettingKey {
		return false
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{
		"error":   "public_address_setting",
		"message": "the public address is changed with PUT /api/admin/public-address (Admin → Settings → General), which checks it, applies it at once and records the change",
	})
	return true
}
