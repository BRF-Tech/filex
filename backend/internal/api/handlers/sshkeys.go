// Package handlers — sshkeys.go
//
//	GET    /api/auth/ssh-keys            — list the caller's own keys
//	POST   /api/auth/ssh-keys            — register one (authorized_keys line)
//	POST   /api/auth/ssh-keys/{id}/state — enable / disable without deleting
//	DELETE /api/auth/ssh-keys/{id}       — remove permanently
//
// ⚠ This screen is a PREREQUISITE for the SFTP endpoint, not a follow-up:
// `ssh-copy-id` cannot work against filex. It appends to
// `~/.ssh/authorized_keys` over a shell, and filex has no shell — so without a
// place to paste a key, public-key authentication is unreachable and everybody
// falls back to sending their account password to a file server.
package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/sftpsrv"
)

// SSHKeys is the self-service SSH key handler.
//
// It also reports the FTPS endpoint, because the two are one screen for the
// user: "how do I reach this server from a program that is not a browser?".
// Splitting the facts across two endpoints would mean the guide had to make
// two calls to answer one question.
type SSHKeys struct {
	Store db.Store
	// Auth is the shared credential resolver. Held only so revoking a key can
	// reach an SFTP session that key already opened — without it, deleting a
	// key means "cannot log in again", not "is logged out".
	Auth *protocolauth.Resolver
	// Enabled mirrors the FILEX_SFTP kill switch, so the UI can say the
	// endpoint is off instead of collecting keys for a port that is closed.
	Enabled bool
	// Addr and Host are what a client needs to connect, echoed back so the
	// instructions name this deployment rather than a placeholder.
	Host string
	Port int
	// FTPS is the other non-HTTP endpoint's shape.
	FTPS FTPSFacts
	// Origin, when wired, answers the install's address for this request at
	// the moment of asking (the address saved on the admin panel included,
	// or - nobody named one - the address the caller reached filex at); Host
	// and FTPS.Host are then its host name.
	Origin func(r *http.Request) string
}

// FTPSFacts is what an FTP client needs to be told, computed on the server.
type FTPSFacts struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	// ⚠ The passive range matters as much as the port: a firewall that blocks
	// it makes every transfer HANG with no error on either side, which is the
	// classic FTP failure and impossible to guess at from the client end.
	PasvMin int `json:"pasv_min"`
	PasvMax int `json:"pasv_max"`
	// SelfSigned is true when no certificate was configured, so the guide can
	// say the channel is encrypted but unverified rather than letting somebody
	// discover it from a client warning.
	SelfSigned bool `json:"self_signed"`
	// AllowPlain is true when the operator permits plain FTP here, so the guide
	// does not say a client without TLS is refused.
	AllowPlain bool `json:"allow_plain"`
}

// NewSSHKeys constructs the handler.
func NewSSHKeys(store db.Store, res *protocolauth.Resolver, enabled bool, host string, port int, ftps FTPSFacts) *SSHKeys {
	return &SSHKeys{Store: store, Auth: res, Enabled: enabled, Host: host, Port: port, FTPS: ftps}
}

func (h *SSHKeys) connection(r *http.Request) map[string]any {
	host, ftps := h.Host, h.FTPS
	if h.Origin != nil {
		host = hostnameOf(h.Origin(r))
		ftps.Host = host
	}
	return map[string]any{
		"enabled": h.Enabled,
		"host":    host,
		"port":    h.Port,
		"ftps":    ftps,
	}
}

// hostnameOf is the host name of an absolute address, "" for none.
func hostnameOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Hostname()
}

// List returns the caller's own keys.
func (h *SSHKeys) List(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	keys, err := h.Store.ListSSHPublicKeys(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "List", err)
		return
	}
	out := h.connection(r)
	out["keys"] = keys
	// The login name a client must use. It is the username when the account has
	// one, because an `@` in an SSH login has to be quoted in every client's
	// config file.
	login := u.Username
	if login == "" {
		login = u.Email
	}
	// On a multi-tenant install a tenant's account writes its realm in front
	// (`acme/alex`): SSH never tells the server which address the client
	// dialled, so the realm is the only way SFTP can tell two tenants' `alex`
	// apart. FTPS accepts the same spelling. (docs/PROTOCOLS.md)
	if realm := callerRealm(r, h.Store); realm != "" {
		login = realm + "/" + login
	}
	out["login"] = login
	writeJSON(w, http.StatusOK, out)
}

type sshKeyReq struct {
	// Key is one authorized_keys line: `<type> <base64> [comment]`.
	Key string `json:"key"`
	// Name overrides the comment from the key.
	Name string `json:"name"`
}

// Create registers a key.
func (h *SSHKeys) Create(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	// An SSH key signs in as the person with everything they can do — it
	// carries no scopes, folder or expiry to inherit — so a narrower token
	// cannot add one (token_ceiling.go).
	if c := ceilingOf(r); c != nil && c.narrowerThanOwner(u) {
		refuseWider(w, "an SSH key signs in with everything the account can do")
		return
	}
	var req sshKeyReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	fingerprint, normalized, comment, err := sftpsrv.ParseAuthorizedKey(req.Key)
	if err != nil {
		// The parser's own words: "not a valid public key" and "no
		// authorized_keys options" are different mistakes with different fixes.
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = comment
	}
	var created *model.SSHPublicKey
	err = auth.WhileSignedIn(r.Context(), h.Store, u.ID, stillSignedIn(r, h.Store), func(ctx context.Context) (err error) {
		created, err = h.Store.CreateSSHPublicKey(ctx, &model.SSHPublicKey{
			UserID: u.ID, Name: name, Fingerprint: fingerprint, PublicKey: normalized,
		})
		return err
	})
	if refuseSignInEnded(w, err) {
		return
	}
	if err != nil {
		// ⚠ The fingerprint is unique across the install, so this also fires
		// when SOMEBODY ELSE registered the same key. The message must not say
		// which — that would confirm another account holds it.
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "that key cannot be registered; it may already be in use",
		})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"key": created})
}

// SetState disables or re-enables a key without deleting it.
func (h *SSHKeys) SetState(w http.ResponseWriter, r *http.Request) {
	_, k, ok := h.ownedKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Disabled bool `json:"disabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if err := h.Store.SetSSHPublicKeyDisabled(r.Context(), k.ID, req.Disabled); err != nil {
		writeInternal(w, r, "SetState", err)
		return
	}
	if req.Disabled {
		protocolauth.KickCredential(h.Auth, protocolauth.KickSSHKey, k.ID)
	}
	updated, _ := h.Store.GetSSHPublicKeyByID(r.Context(), k.ID)
	writeJSON(w, http.StatusOK, map[string]any{"key": updated})
}

// Delete removes a key.
func (h *SSHKeys) Delete(w http.ResponseWriter, r *http.Request) {
	u, k, ok := h.ownedKey(w, r)
	if !ok {
		return
	}
	if err := h.Store.DeleteSSHPublicKey(r.Context(), k.ID, u.ID); err != nil {
		writeInternal(w, r, "Delete", err)
		return
	}
	protocolauth.KickCredential(h.Auth, protocolauth.KickSSHKey, k.ID)
	w.WriteHeader(http.StatusNoContent)
}

// ownedKey resolves {id} and confirms the caller owns it.
//
// ⚠ 404, not 403, for somebody else's key — the same rule the access-key
// surface follows, for the same reason: distinguishing them turns the endpoint
// into a way to enumerate other accounts' credentials.
func (h *SSHKeys) ownedKey(w http.ResponseWriter, r *http.Request) (*model.User, *model.SSHPublicKey, bool) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return nil, nil, false
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return nil, nil, false
	}
	k, err := h.Store.GetSSHPublicKeyByID(r.Context(), id)
	if err != nil || k == nil || k.UserID != u.ID {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such key"})
		return nil, nil, false
	}
	return u, k, true
}
