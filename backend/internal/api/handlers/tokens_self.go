package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	apitoken "github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// SelfTokens is the self-service API-token surface at /api/tokens. Any
// authenticated user (including non-admin user/viewer accounts) may mint
// tokens bound to THEMSELVES — capped so a token can never exceed the creator's
// account-role ceiling nor their own file grants. Admins get the richer
// /api/admin/ai-tokens surface; this is the safe capped subset for everyone.
type SelfTokens struct {
	store db.Store
	acl   *acl.Resolver
	// auth is the shared credential resolver, held only so revoking a token
	// reaches the SFTP/FTPS sessions that token already opened.
	auth *protocolauth.Resolver
}

// NewSelfTokens constructs the self-service token handler.
func NewSelfTokens(store db.Store, resolver *acl.Resolver, pauth *protocolauth.Resolver) *SelfTokens {
	return &SelfTokens{store: store, acl: resolver, auth: pauth}
}

// List returns the caller's own tokens (never any secret).
func (h *SelfTokens) List(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	tokens, err := h.store.ListAPITokensByUser(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "List", err)
		return
	}
	// A filex-watch key (model.APIToken.DoorOnly) is the storage page's, not
	// one of the person's own keys: it is listed and revoked on that storage's
	// card and on the API / MCP page, where every key is.
	kept := tokens[:0]
	for _, t := range tokens {
		if !t.DoorOnly() {
			kept = append(kept, t)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokenList(kept)})
}

type selfTokenCreateReq struct {
	Label         string   `json:"label"`
	Scopes        string   `json:"scopes,omitempty"`
	Usernames     []string `json:"usernames,omitempty"`
	ExpiresInDays int      `json:"expires_in_days,omitempty"`
	// ForDevice says the app that asks makes this key for itself (a folder it
	// keeps in step), not for the person: signing the device out ends it too.
	// Only a phone's or computer's own key can say so; from any other caller,
	// and from the API keys screen of the desktop app, the key is the person's.
	ForDevice bool `json:"for_device,omitempty"`
}

// Create mints a token bound to the caller with capped scopes.
func (h *SelfTokens) Create(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req selfTokenCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	scopes, err := h.cappedScopes(r.Context(), u, req.Scopes)
	if err != nil {
		var unknown *apitoken.UnknownScopeError
		var conflict *apitoken.ConflictingLevelsError
		if errors.Is(err, apitoken.ErrScopesRequired) || errors.As(err, &unknown) || errors.As(err, &conflict) {
			writeScopeRefusal(w, r, err)
			return
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	// A token caller mints nothing wider than itself (token_ceiling.go).
	ceiling := ceilingOf(r)
	if ceiling != nil {
		if why := ceiling.allowsToken(scopes); why != "" {
			refuseWider(w, why)
			return
		}
	}
	usernames, uerr := normalizeUsernames(req.Usernames)
	if uerr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": uerr.Error()})
		return
	}
	plain, gerr := generateToken()
	if gerr != nil {
		writeInternal(w, r, "Create", gerr)
		return
	}
	row := &model.APIToken{
		UserID:    u.ID, // force self — ignore any client-supplied id
		Label:     strings.TrimSpace(req.Label),
		TokenHash: apitoken.HashToken(plain),
		Scopes:    scopes,
		Usernames: usernames,
		// Always a person's credential: this surface is reached by a signed-in
		// human minting something for their own CLI / WebDAV / SFTP / S3
		// client. Not client-settable — a caller who could ask for "app" here
		// would be choosing which surfaces to hide from themselves, and an
		// integration's token is issued at /api/admin/ai-tokens instead.
		Kind: model.TokenKindUser,
	}
	if req.ExpiresInDays > 0 {
		exp := time.Now().AddDate(0, 0, req.ExpiresInDays)
		row.ExpiresAt = &exp
	}
	// …nor longer-lived: a token minted by an expiring one expires with it.
	if ceiling != nil && ceiling.tok.ExpiresAt != nil && (row.ExpiresAt == nil || row.ExpiresAt.After(*ceiling.tok.ExpiresAt)) {
		exp := *ceiling.tok.ExpiresAt
		row.ExpiresAt = &exp
	}
	if req.ForDevice && ceiling != nil {
		row.DeviceTokenID = ceiling.tok.DeviceKey()
	}
	// The sign-in that asks must still stand as the key is written: a password
	// change or a "Disconnect" in between ended it (auth.MintKey).
	created, cerr := auth.MintKey(r.Context(), h.store, row, stillSignedIn(r, h.store))
	if refuseSignInEnded(w, cerr) {
		return
	}
	if cerr != nil {
		writeInternal(w, r, "Create", cerr)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": plain, // shown ONCE
		"row":   created.WithPermissions(),
	})
}

// stillSignedIn asks, as a credential is written, whether the sign-in that
// asked for it still stands (auth.WhileSignedIn): the key it came with, or an
// account that signs in as it did when the request was let in.
func stillSignedIn(r *http.Request, store db.Store) func(context.Context, *model.User) (bool, error) {
	tok, stamp := auth.TokenFrom(r.Context()), auth.SignInStamp(auth.UserFrom(r.Context()))
	return func(ctx context.Context, now *model.User) (bool, error) {
		if tok == nil {
			return auth.SignInStamp(now) == stamp, nil
		}
		_, err := store.GetAPITokenByID(ctx, tok.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
}

// refuseSignInEnded answers a credential that was not made because the sign-in
// asking for it ended meanwhile, and reports whether that is what err says.
func refuseSignInEnded(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, auth.ErrSignInEnded) {
		return false
	}
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	return true
}

// Update edits one of the caller's own tokens (label / usernames, and the
// levels of its permissions - `permissions`, package tokenperm; ownership
// enforced — the credential, its verbs and its `root:` stay immutable here).
//
//	PATCH /api/tokens/{id}
func (h *SelfTokens) Update(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	if !h.ownsToken(r.Context(), u.ID, id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "token not found"})
		return
	}
	var body updateTokenBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	var label, usernames *string
	if body.Label != nil {
		l := strings.TrimSpace(*body.Label)
		label = &l
	}
	if body.Usernames != nil {
		un, uerr := normalizeUsernames(*body.Usernames)
		if uerr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": uerr.Error()})
			return
		}
		usernames = &un
	}
	levels, lerr := parseLevelChanges(body.Permissions)
	if lerr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": lerr.Error()})
		return
	}
	// A token caller raises none of its owner's tokens above itself - itself
	// included: a `comments:read` token cannot PATCH its own id to `rw`
	// (token_ceiling.go).
	if c := ceilingOf(r); c != nil {
		if why := c.allowsLevels(levels); why != "" {
			refuseWider(w, why)
			return
		}
	}
	// Kind stays admin-only (/api/admin/ai-tokens): letting a token promote
	// itself out of "app" would make the gate above a suggestion. body.Kind is
	// simply ignored here — the shared updateTokenBody carries it for the
	// admin surface.
	if err := h.store.UpdateAPITokenMeta(r.Context(), id, label, usernames, nil); err != nil {
		writeInternal(w, r, "Update", err)
		return
	}
	if err := setTokenLevels(r, h.store, id, levels); err != nil {
		writeInternal(w, r, "Update", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ownsToken reports whether token id belongs to user uid.
func (h *SelfTokens) ownsToken(ctx context.Context, uid, id int64) bool {
	mine, err := h.store.ListAPITokensByUser(ctx, uid)
	if err != nil {
		return false
	}
	for _, t := range mine {
		if t.ID == id {
			return true
		}
	}
	return false
}

// Delete revokes one of the caller's own tokens (ownership enforced). A phone's
// or computer's sign-in (Settings, Devices, "Disconnect") takes the keys that
// app made for the folders it keeps with it (auth.EndKey).
func (h *SelfTokens) Delete(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	// Ownership: the token must belong to the caller.
	mine, err := h.store.ListAPITokensByUser(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "Delete", err)
		return
	}
	var tok *model.APIToken
	for _, t := range mine {
		if t.ID == id {
			tok = t
			break
		}
	}
	if tok == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "token not found"})
		return
	}
	ended, err := auth.EndKey(r.Context(), h.store, tok)
	if err != nil {
		writeInternal(w, r, "Delete", err)
		return
	}
	// ⚠ Deleting the row stops the NEXT login. The protocols that authenticate
	// once and stay open — SFTP, FTPS — keep serving files on the session this
	// token already opened, so they are cut here too.
	for _, id := range ended {
		protocolauth.KickCredential(h.auth, protocolauth.KickToken, id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// AuditActionTokenRevokedSelf is the row a key writes when the app holding
// it signs out and takes the key with it (RevokeSelf).
const AuditActionTokenRevokedSelf = "auth.token_revoked_self"

// RevokeSelf revokes the token the request is authenticated with:
//
//	DELETE /api/auth/token   (Authorization: Bearer <that token>)
//	→ 200 {"ok": true, "id": <its id>}
//
// "Sign out" in the desktop and phone apps. Forgetting the key on the device
// alone left it live on the server: a reinstall of the phone app left three
// (task #454), each listed until somebody deleted it by hand. The app does not
// know its key's id, and needs none: the key it calls with is the one that
// ends.
//
// A browser session has no key to end here: 400 `token_required` (a session
// signs out with POST /api/auth/logout). An app token never reaches this
// handler - the credential group turns it away (403 `app_token`): an
// integration's key is the administrator's to retire, and a shared proxy key
// must not end itself for every visitor of the host. Only `read` is asked:
// a key's own end narrows access, so every key that can sign in at all may
// do it. Once it answers, the key opens nothing more - not the next request,
// nor an SFTP/FTPS session it already holds open. The keys the app made for the
// folders it keeps end with its own (auth.EndKey).
func (h *SelfTokens) RevokeSelf(w http.ResponseWriter, r *http.Request) {
	tok := auth.TokenFrom(r.Context())
	if tok == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":  "this request carries no API token to revoke; a browser session signs out with POST /api/auth/logout",
			"reason": "token_required",
		})
		return
	}
	ended, err := auth.EndKey(r.Context(), h.store, tok)
	if err != nil {
		writeInternal(w, r, "RevokeSelf", err)
		return
	}
	for _, id := range ended {
		protocolauth.KickCredential(h.auth, protocolauth.KickToken, id)
	}
	uid := tok.UserID
	_ = h.store.InsertAuditEntry(r.Context(), &model.AuditEntry{
		UserID: &uid, Action: AuditActionTokenRevokedSelf, TargetType: "user", TargetID: strconv.FormatInt(uid, 10),
		Metadata: map[string]any{"token_id": tok.ID, "label": tok.Label, "source": tok.Source}, IP: clientIP(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": tok.ID})
}

// cappedScopes validates the requested scopes against the caller's ceiling and
// returns the final, explicit scope string to persist.
//
// Hard rules (defense against privilege escalation):
//   - `admin` scope is NEVER allowed here.
//   - the list must name at least one verb — apitoken.ParseIssued, the rule
//     every door shares. ⚠ It used to FILL a default when nothing was
//     ticked, a second copy of a guard the admin door did not have; an empty
//     list is now refused on every door, in words (writeScopeRefusal).
//   - `write`/`delete` are rejected for viewer accounts (read-only).
//   - each `root:<adapter>://<rel>` scope must be within the caller's own
//     grants (≥viewer, or ≥editor when the token also carries write/delete).
//
// A permission at a level (`comments:rw`, package tokenperm) is not capped by
// the role here: the account's own `comments.write` is asked each time a
// comment is added, so a key never does more than its account may at that
// moment.
func (h *SelfTokens) cappedScopes(ctx context.Context, u *model.User, raw string) (string, error) {
	verbs, roots, perms, err := apitoken.ParseIssued(raw)
	if err != nil {
		return "", err
	}
	for _, p := range verbs {
		switch p {
		case apitoken.ScopeAdmin:
			return "", errors.New("admin scope is not allowed for self-service tokens")
		case apitoken.ScopeWrite, apitoken.ScopeDelete:
			if u.IsViewer() {
				return "", errors.New("viewer accounts can only mint read-only tokens")
			}
		}
	}
	// A root scope may not exceed the caller's own effective access there.
	need := acl.LevelViewer
	for _, v := range verbs {
		if v == apitoken.ScopeWrite || v == apitoken.ScopeDelete {
			need = acl.LevelEditor
		}
	}
	for _, rs := range roots {
		val := strings.TrimPrefix(rs, apitoken.ScopeRootPrefix)
		adapter, rel := splitAdapterPath(val)
		if adapter == "" {
			return "", errors.New("root scope must be <adapter>://<path>")
		}
		if h.acl != nil && !u.IsAdmin() {
			st, err := h.store.GetStorageByName(ctx, adapter)
			// Looked up by name across the install: another tenant's storage is
			// as unknown here as one that does not exist.
			if scope, confined := confinedScope(ctx); err == nil && st != nil && confined && !scope.CanAccessStorage(st.ID) {
				st = nil
			}
			if err != nil || st == nil {
				return "", errors.New("root scope names an unknown storage")
			}
			set, err := h.acl.LoadSet(ctx, u, st)
			if err != nil || set == nil || set.Effective(acl.CleanRel(rel)) < need {
				return "", errors.New("root scope exceeds your own access to " + val)
			}
		}
	}
	return apitoken.JoinScopes(verbs, roots, perms), nil
}
