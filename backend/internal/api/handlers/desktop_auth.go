package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/returnto"
	"github.com/brf-tech/filex/backend/internal/tokenperm"
)

// DesktopAuth authorizes the desktop app through the BROWSER instead of a
// native form - and, in the same flow, any other app that connects to a
// person's filex with "Allow" (the redirect delivery, task #370).
//
// Why not a native login form: it can only ever do username+password. An
// install that authenticates with Keycloak/OIDC — passkeys, MFA, corporate SSO
// — cannot be signed into that way at all. The browser already knows how to do
// all of it (and usually already has the session), so the app sends the
// user there and waits to be handed a credential.
//
// The flow, and why each piece exists:
//
//	app      → picks verifier + state, opens the browser at
//	           <server>/admin/login?desktop_state=…&desktop_challenge=sha256(verifier)
//	           (`connect_state` / `connect_challenge` are the same two, by
//	           names that are not the desktop's)
//	browser  → user signs in HOWEVER this server does it (local, OIDC, passkey)
//	SPA      → POST /api/auth/desktop/complete   (session-authenticated)
//	           server parks the grant behind a ONE-TIME code
//	SPA      → navigates to filex://auth?state=…&code=…
//	app      → POST /api/auth/desktop/exchange {state, code, verifier}
//	           server checks sha256(verifier) == challenge, mints the token
//	           and returns it
//
// Two ways the code goes back to the app:
//
//   - the deep link (`filex://auth`, the desktop app). The page completes as
//     soon as a session exists: the link lands on the person's own machine;
//   - a redirect (`redirect_uri`, any other app: a webmail plugin, a
//     dashboard). The person ALLOWS it first, on the same screen (the SPA asks
//     /api/auth/connect/check, then sends `allow: true`): without that step a
//     link sent to anybody signed in would hand their account to whoever
//     wrote it. The address is https (http only for this machine), without a
//     fragment, and on the trusted return addresses when that list holds
//     anything (package returnto); the code goes there as `?code&state`, and
//     the exchange must name the same address.
//
// ⚠⚠ The token is minted at the EXCHANGE, never at the browser half: a code
// nobody collects leaves nothing behind. (Until 0.63 the desktop's token was
// minted at /complete, and a pairing abandoned before the exchange left a
// live token in the database.)
//
// The deep link and the redirect carry only a one-time code, never the token:
// a custom-scheme URL is handed around by the OS and lands in shell histories
// and logs, a redirect in browser history. The verifier never leaves the app,
// so a code someone else captures is worthless to them (PKCE, RFC 7636).
type DesktopAuth struct {
	store db.Store
	// ACL answers the permission each kind of grant needs: access.desktop
	// for the desktop app, access.api for an app connected by redirect (the
	// one an API key needs). Nil: no per-user permissions (a harness).
	ACL *acl.Resolver
	// ReturnOrigins is the trusted return addresses in force: with one, an
	// app may only send people back to an address on it. Nil or empty: to
	// any https address.
	ReturnOrigins *returnto.Origins
	// Notify tells the person about the key issue made; nil: nobody is told.
	Notify notify.Service
	// Origin is this filex's address for the link in that notice's email
	// (tenanturl.Resolver.FromRequest: whoever collects a key is not signed
	// in, so never the address they came to).
	Origin func(*http.Request) string

	mu      sync.Mutex
	pending map[string]*desktopPending
	// limiter keeps a network from trying codes at the anonymous exchange.
	limiter oauthLimiter
}

// desktopPending is one grant waiting for its exchange.
type desktopPending struct {
	challenge string
	code      string
	// What the exchange mints, decided when the person was signed in.
	userID int64
	email  string
	label  string
	scopes string
	source string
	// stamp is the account's auth.SignInStamp when the person allowed it: a
	// grant from before a password change or a two-factor reset mints nothing
	// (issue).
	stamp string
	// redirect is the address the code was sent to; "" for the deep link.
	redirect string
	expires  time.Time
}

const (
	// desktopTTL bounds how long a half-finished desktop authorization can
	// sit around. Long enough to sign in through an IdP with MFA, short
	// enough that an abandoned attempt is not a standing request.
	desktopTTL = 10 * time.Minute
	// connectTTL bounds a redirect grant: the browser is on its way to the
	// app's address with the code, which exchanges it at once.
	connectTTL = 5 * time.Minute
	// maxDesktopPending bounds the grants in flight held in memory.
	maxDesktopPending = 20000
	// connectNameMax and connectLabelMax: an app's own name as the consent
	// step and the API keys list show it.
	connectNameMax  = 60
	connectLabelMax = 80

	auditConnectAllowed = "auth.connect_allowed"
	auditTokenIssued    = "auth.connect_token_issued"
	auditExchangeFailed = "auth.connect_exchange_refused"
)

func NewDesktopAuth(store db.Store) *DesktopAuth {
	return &DesktopAuth{store: store, pending: map[string]*desktopPending{}}
}

func randHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// sweep drops expired entries. Called on every write so an idle server does not
// accumulate abandoned attempts.
func (h *DesktopAuth) sweep(now time.Time) {
	for k, v := range h.pending {
		if now.After(v.expires) {
			delete(h.pending, k)
		}
	}
}

type desktopCompleteReq struct {
	State     string `json:"state"`
	Challenge string `json:"challenge"`
	Label     string `json:"label"`
	// The redirect delivery (connect): the app's address to send the code
	// to, the app's own name, the verbs it asks for, and the person's
	// answer to the consent step.
	RedirectURI string `json:"redirect_uri"`
	Name        string `json:"name"`
	Scope       string `json:"scope"`
	Allow       bool   `json:"allow"`
}

// browserCaller is the signed-in person of a browser half, or a refusal
// written: a browser SESSION and nothing else.
//
// ⚠⚠ The routes sit in the group that also accepts API tokens (routes.go),
// and until this check any token could call /complete and walk away with a
// brand-new read,write,delete token for its owner — no `root:` confinement,
// whatever scopes the calling token had. Measured with a read-only
// integration token: 200, and a full token parked for collection. Now that
// the minted token is a PERSON's (kind `user`), the same hole would also let
// an embed's shared proxy token turn itself into a personal credential,
// which is exactly what RequirePersonalCaller exists to prevent. A token of
// either kind is refused, and nothing is parked.
func browserCaller(w http.ResponseWriter, r *http.Request) *model.User {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return nil
	}
	if auth.TokenFrom(r.Context()) != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "desktop sign-in is completed in a signed-in browser, not with an API token: " +
				"open the address the desktop app shows and sign in there",
			// Machine-readable, like `app_token` on the credential surfaces.
			"reason": "session_required",
		})
		return nil
	}
	return u
}

// Complete is called BY THE SPA once the browser session is authenticated, so
// it runs with whatever identity the server established — password, OIDC, it
// does not matter here. It parks the grant behind a one-time code; the token
// itself is minted when the app exchanges the code (Exchange).
//
//	POST /api/auth/desktop/complete  (and /api/auth/connect/complete)
//	  {state, challenge, label}                                   the deep link
//	  {state, challenge, redirect_uri, name, scope, allow: true}  a redirect
//	→ {code, email[, redirect]}
func (h *DesktopAuth) Complete(w http.ResponseWriter, r *http.Request) {
	u := browserCaller(w, r)
	if u == nil {
		return
	}
	var req desktopCompleteReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	req.State = strings.TrimSpace(req.State)
	req.Challenge = strings.TrimSpace(req.Challenge)
	if req.State == "" || req.Challenge == "" || len(req.State) > 512 || len(req.Challenge) > 512 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "state and challenge required"})
		return
	}
	if req.RedirectURI != "" {
		h.completeRedirect(w, r, u, req)
		return
	}
	if h.ACL != nil && !requirePerm(w, r, h.ACL, perm.AccessDesktop) {
		return
	}
	label := desktopLabel(req.Label)
	// The desktop app IS the user's client, and the sync engine has to read
	// and write — as far as the account's role allows (desktopScopes).
	// Revocation is per-token from the server's token screen, which is what
	// makes handing one out safe.
	scopes, serr := desktopScopes(u)
	if serr != nil {
		writeInternal(w, r, "Complete", serr)
		return
	}
	code, err := h.park(req.State, &desktopPending{
		challenge: req.Challenge, userID: u.ID, email: u.Email, label: label, scopes: scopes,
		// Using this token is access.desktop, not access.api (package perm).
		source: model.TokenSourceDesktop, stamp: auth.SignInStamp(u),
	}, desktopTTL)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": code, "email": u.Email})
}

// connectGrant is what a redirect grant would give, before anything is parked.
type connectGrant struct {
	address returnto.Address
	name    string
	label   string
	scopes  string
	verbs   []string
	comment bool
}

// grantOf checks a redirect request: its address (its shape, then its origin
// on the trusted return addresses), the app's name, and the verbs it may hold
// for this person. False when a refusal was written.
//
// ⚠⚠ An empty list connects no app (0.63, task #370: secure by default): the
// consent page is never drawn for it, the refusal says who turns it on and
// where. Until then any https address could be connected back to, and a link
// anybody wrote was one click of Allow away from a person's key.
func (h *DesktopAuth) grantOf(w http.ResponseWriter, r *http.Request, u *model.User, redirect, name, scope string) (*connectGrant, bool) {
	a, err := h.ReturnOrigins.Target(redirect)
	if err != nil {
		reason := returnto.ReasonOf(err)
		slog.Info("connect: the app's return address is refused",
			slog.String("reason", reason), slog.Int64("user_id", u.ID))
		host := ""
		if p, perr := returnto.Parse(redirect); perr == nil {
			host = p.Host
		}
		switch reason {
		case returnto.ReasonNoList:
			writeError(w, r, http.StatusForbidden, "connect_not_enabled", apierr.Params{"host": host}, "reason", reason)
			return nil, false
		case returnto.ReasonNotListed:
			writeError(w, r, http.StatusBadRequest, "connect_redirect_not_listed", apierr.Params{"host": host}, "reason", reason)
			return nil, false
		}
		writeError(w, r, http.StatusBadRequest, "connect_redirect_invalid", nil, "reason", reason)
		return nil, false
	}
	verbs, comment := connectVerbs(u, scope)
	scopes, err := connectScopes(verbs, comment)
	if err != nil {
		writeInternal(w, r, "grantOf", err)
		return nil, false
	}
	clean := connectName(name)
	label := a.Host
	if clean != "" {
		label = clean + " (" + a.Host + ")"
	}
	return &connectGrant{address: a, name: clean, label: clipRunes(label, connectLabelMax), scopes: scopes, verbs: verbs, comment: comment}, true
}

// Check is the consent step's question (POST /api/auth/connect/check): what
// connecting this app would give, and where the two answers lead - without
// parking anything. The page draws the consent from it (the app's name, the
// host it goes back to, the account, what the token may do) and Cancel goes
// to `deny_url`, an address this server accepted.
//
//	{state, redirect_uri, name, scope} → {host, origin, name, email, scope, verbs, comments, deny_url}
func (h *DesktopAuth) Check(w http.ResponseWriter, r *http.Request) {
	u := browserCaller(w, r)
	if u == nil {
		return
	}
	if h.ACL != nil && !requirePerm(w, r, h.ACL, perm.AccessAPI) {
		return
	}
	var req desktopCompleteReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	req.State = strings.TrimSpace(req.State)
	if req.State == "" || len(req.State) > 512 || req.RedirectURI == "" {
		writeError(w, r, http.StatusBadRequest, "connect_request_invalid", nil)
		return
	}
	g, ok := h.grantOf(w, r, u, req.RedirectURI, req.Name, req.Scope)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host": g.address.Host, "origin": g.address.Origin, "name": g.name, "email": u.Email,
		"scope": g.scopes, "verbs": g.verbs, "comments": g.comment,
		"deny_url": returnto.With(g.address.Raw, url.Values{"error": {"access_denied"}, "state": {req.State}}),
	})
}

// completeRedirect is Complete for a redirect: the person allowed it, the
// address and the verbs are checked again, and the code goes to the address.
func (h *DesktopAuth) completeRedirect(w http.ResponseWriter, r *http.Request, u *model.User, req desktopCompleteReq) {
	if h.ACL != nil && !requirePerm(w, r, h.ACL, perm.AccessAPI) {
		return
	}
	if !req.Allow {
		// ⚠ The consent step is the whole safety of this kind: refused, and
		// nothing parked, unless the page says the person allowed it.
		writeError(w, r, http.StatusBadRequest, "connect_consent_required", nil)
		return
	}
	if !oauthChallengeValid(req.Challenge) {
		writeError(w, r, http.StatusBadRequest, "connect_request_invalid", nil, "reason", "challenge")
		return
	}
	g, ok := h.grantOf(w, r, u, req.RedirectURI, req.Name, req.Scope)
	if !ok {
		return
	}
	code, err := h.park(req.State, &desktopPending{
		challenge: req.Challenge, userID: u.ID, email: u.Email, label: g.label, scopes: g.scopes,
		source: model.TokenSourceConnect, stamp: auth.SignInStamp(u), redirect: g.address.Raw,
	}, connectTTL)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	uid := u.ID
	_ = h.store.InsertAuditEntry(r.Context(), &model.AuditEntry{
		UserID: &uid, Action: auditConnectAllowed, TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10),
		Metadata: map[string]any{"name": g.name, "host": g.address.Host, "origin": g.address.Origin, "scope": g.scopes},
		IP:       clientIP(r),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"code": code, "email": u.Email,
		"redirect": returnto.With(g.address.Raw, url.Values{"code": {code}, "state": {req.State}}),
	})
}

// park keeps a grant behind a new one-time code, under its state.
func (h *DesktopAuth) park(state string, p *desktopPending, ttl time.Duration) (string, error) {
	code, err := randHex(32)
	if err != nil {
		return "", err
	}
	p.code = code
	p.expires = time.Now().Add(ttl)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pending == nil {
		h.pending = map[string]*desktopPending{}
	}
	h.sweep(time.Now())
	if _, again := h.pending[state]; !again && len(h.pending) >= maxDesktopPending {
		return "", errTooManyGrants
	}
	h.pending[state] = p
	return code, nil
}

type grantError string

func (e grantError) Error() string { return string(e) }

const errTooManyGrants = grantError("too many sign-ins waiting for their app; try again in a few minutes")

// desktopScopes is what a paired desktop may do: what its owner does in a
// browser. read, write and delete for an account that may change files;
// read and write for a viewer.
//
// ⚠ Why a viewer's desktop carries `write` (the maintainer, 2026-09-28): the verbs of a
// token gate the ROUTE, the account's role gates the FILES. Changing the
// account itself — profile, password, two-factor — asks `write` (routes.go,
// accountWrite), so a `read` desktop answered 403 there while the same viewer
// changed them freely in the browser. A viewer's role is still capped at
// viewer level on every storage (acl.RoleCeiling), so `write` opens no file
// change: every route that writes a file, a link or a grant asks that level
// and refuses. `delete` stays out — it opens nothing for a viewer either, and
// what is not needed is not handed out.
//
// ⚠ This is the one token a viewer holds with `write`: /api/tokens still
// mints only `read` for a viewer (SelfTokens.cappedScopes), and a token cannot
// mint wider than itself anyway (token_ceiling.go).
//
// An explicit list through the one issuance rule every door shares
// (apitoken.ParseIssued): never empty, and never `admin` — a desktop pairing is
// not where an administrator hands out administration.
//
// ⚠ Comments at `rw`, for every role (the maintainer, 2026-10-06, task #157):
// the desktop is the person's own app, the browser's twin, and in the browser
// the person comments (as far as the account's own comments.write allows).
// It is the ONE door that hands out `comments:rw` without being asked. The
// catalogue's default stays `read` (package tokenperm, its guard test), and so
// does every API key and agent token, which hold what their minter chose;
// migration 00091 gives the pairings made before this the same level.
func desktopScopes(u *model.User) (string, error) {
	want := []string{apitoken.ScopeRead, apitoken.ScopeWrite, apitoken.ScopeDelete}
	if u.IsViewer() {
		want = []string{apitoken.ScopeRead, apitoken.ScopeWrite}
	}
	want = append(want, tokenperm.Comments+":"+string(tokenperm.ReadWrite))
	verbs, roots, perms, err := apitoken.ParseIssued(strings.Join(want, ","))
	if err != nil {
		return "", err
	}
	return apitoken.JoinScopes(verbs, roots, perms), nil
}

// connectVerbs is what an app connected by redirect may do, out of what it
// asked (`scope`: read, write, delete and comments, separated by commas or
// spaces): the rule /api/tokens keeps for an API key the person mints
// (SelfTokens.cappedScopes), trimmed instead of refused. Never `admin`, no
// folder confinement; a viewer's is read only; `read` always, the one verb
// every other needs; comments only when asked, at `rw`, and not for a
// viewer. Anything else asked is left out.
func connectVerbs(u *model.User, scope string) ([]string, bool) {
	asked := map[string]bool{}
	for _, f := range strings.FieldsFunc(strings.ToLower(scope), func(r rune) bool { return r == ',' || r == ' ' || r == '+' }) {
		asked[strings.TrimSpace(f)] = true
	}
	verbs := []string{apitoken.ScopeRead}
	comment := asked[tokenperm.Comments] || asked[tokenperm.Comments+":"+string(tokenperm.ReadWrite)]
	if u.IsViewer() {
		return verbs, false
	}
	if asked[apitoken.ScopeWrite] {
		verbs = append(verbs, apitoken.ScopeWrite)
	}
	if asked[apitoken.ScopeDelete] {
		verbs = append(verbs, apitoken.ScopeDelete)
	}
	return verbs, comment
}

// connectScopes writes the verbs through the one issuance rule every door
// shares (apitoken.ParseIssued).
func connectScopes(verbs []string, comment bool) (string, error) {
	want := append([]string(nil), verbs...)
	if comment {
		want = append(want, tokenperm.Comments+":"+string(tokenperm.ReadWrite))
	}
	v, roots, perms, err := apitoken.ParseIssued(strings.Join(want, ","))
	if err != nil {
		return "", err
	}
	return apitoken.JoinScopes(v, roots, perms), nil
}

// connectName is the app's name as a person reads it (plainName), at most
// connectNameMax characters.
func connectName(raw string) string {
	return clipRunes(plainName(raw), connectNameMax)
}

// desktopLabel is the name a deep-link pairing's key is listed under on the
// API keys page: the client's own name - the app puts `client` on the sign-in
// address and the page hands it over as `label` (web lib/desktopHandoff.ts) -
// read as an app's name is (plainName), at most connectLabelMax characters.
// Nothing usable: "filex desktop".
//
// ⚠ Cleaned HERE, not only in the page: the label is the caller's text, and
// every pairing was listed as "filex desktop - <navigator.platform>" - a
// phone read "filex desktop - Linux armv81" (task #454) - because the page
// named it and the server took the name as it came.
func desktopLabel(raw string) string {
	if l := clipRunes(plainName(raw), connectLabelMax); l != "" {
		return l
	}
	return "filex desktop"
}

// plainName is a name as a person reads it: no control or format characters
// (a right-to-left override would turn the label around), spaces collapsed.
func plainName(raw string) string {
	var b strings.Builder
	space := false
	for _, r := range raw {
		switch {
		case unicode.IsSpace(r):
			space = true
			continue
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == utf8.RuneError:
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// clipRunes cuts s to n characters.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n]))
}

type desktopExchangeReq struct {
	State    string `json:"state"`
	Code     string `json:"code"`
	Verifier string `json:"verifier"`
	// RedirectURI is the address the code was sent to: the same one, for a
	// grant delivered by redirect; none for the deep link.
	RedirectURI string `json:"redirect_uri"`
}

// Exchange trades the one-time code for the token, minting it now.
// Unauthenticated on purpose — the app has no session yet; possession of the
// verifier IS the proof.
//
//	POST /api/auth/desktop/exchange
//	  {state, code, verifier[, redirect_uri]} → {token, email}
func (h *DesktopAuth) Exchange(w http.ResponseWriter, r *http.Request) {
	h.exchange(w, r, false)
}

// ConnectExchange is Exchange at the app connection's door
// (POST /api/auth/connect/exchange). With no trusted return address no app
// connects (0.63, task #370: secure by default), so the door says so before it
// reads anything: `403 connect_not_enabled`. An app that probes the door with
// an empty request learns that an administrator has not turned connecting on,
// and can say so on its own screen instead of sending the person to a page
// that only refuses. The desktop app's door is Exchange, and needs no list.
func (h *DesktopAuth) ConnectExchange(w http.ResponseWriter, r *http.Request) {
	h.exchange(w, r, true)
}

func (h *DesktopAuth) exchange(w http.ResponseWriter, r *http.Request, connect bool) {
	if !h.limiter.allow(r) {
		w.Header().Set("Retry-After", "60")
		writeError(w, r, http.StatusTooManyRequests, "connect_rate_limited", nil)
		return
	}
	if connect && len(h.ReturnOrigins.List()) == 0 {
		writeErrorSaid(w, r, http.StatusForbidden, "connect_not_enabled", "connect_not_enabled_any", nil, "reason", returnto.ReasonNoList)
		return
	}
	var req desktopExchangeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}

	h.mu.Lock()
	h.sweep(time.Now())
	p := h.pending[req.State]
	// One-time: remove it whatever the outcome, so a stolen code cannot be
	// replayed and a wrong verifier cannot be brute-forced by repeating.
	delete(h.pending, req.State)
	h.mu.Unlock()

	if p == nil || time.Now().After(p.expires) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown or expired authorization"})
		return
	}
	sum := sha256.Sum256([]byte(req.Verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	// Constant-time on both: neither the code nor the challenge should leak
	// through timing.
	okCode := subtle.ConstantTimeCompare([]byte(req.Code), []byte(p.code)) == 1
	okChal := subtle.ConstantTimeCompare([]byte(want), []byte(p.challenge)) == 1
	// The address the code went to: the grant's own, and none for the deep
	// link (a deep-link code is not taken through the redirect door's rule).
	okDest := req.RedirectURI == p.redirect
	if !okCode || !okChal || !okDest {
		h.refusedExchange(r, p, map[bool]string{true: "redirect_uri", false: "code_or_verifier"}[okCode && okChal])
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "code or verifier mismatch"})
		return
	}
	plain, err := generateToken()
	if err != nil {
		writeInternal(w, r, "exchange", err)
		return
	}
	if _, ok := h.issue(w, r, p, plain); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": plain, "email": p.email})
}

// issue makes plain a grant's key, once whoever collects it has proved itself: the
// account and its permission are looked at again now. False when a refusal was
// written. Shared by the desktop's exchange and the phone's (device_pair.go).
func (h *DesktopAuth) issue(w http.ResponseWriter, r *http.Request, p *desktopPending, plain string) (*model.APIToken, bool) {
	ctx := r.Context()
	u, err := h.store.GetUser(ctx, p.userID)
	if err != nil || u == nil || auth.SignInStamp(u) != p.stamp || auth.AccountBlock(ctx, h.store, u) != "" || !h.mayHold(ctx, u, p) {
		// The person signed in a minute ago; an administrator may have closed
		// the account or taken the permission since, or the password changed
		// and with it every device was signed out. Nothing is minted.
		h.refusedExchange(r, p, "account")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this account may not hold this credential"})
		return nil, false
	}
	row, err := auth.MintKey(ctx, h.store, &model.APIToken{
		UserID:    p.userID,
		Label:     p.label,
		TokenHash: apitoken.HashToken(plain),
		Scopes:    p.scopes,
		// ⚠ A PERSON's credential. Left empty, the kind fell to `app` (migration
		// 00030's default, model.NormalizeTokenKind), and the desktop window —
		// one person's own client — answered 403 `app_token` on its API keys,
		// S3 keys, SSH keys and NFS panels, while the explorer hid Recent,
		// Starred and Shared with me. Pairings made before this keep `app`
		// until they are made again (docs/DESKTOP.md).
		Kind:   model.TokenKindUser,
		Source: p.source,
	}, func(_ context.Context, u *model.User) (bool, error) {
		// Once more, with the account held: the password may have changed
		// since the look above.
		return auth.SignInStamp(u) == p.stamp, nil
	})
	if errors.Is(err, auth.ErrSignInEnded) {
		h.refusedExchange(r, p, "account")
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this account may not hold this credential"})
		return nil, false
	}
	if err != nil {
		writeInternal(w, r, "exchange", err)
		return nil, false
	}
	meta := map[string]any{"source": p.source, "label": p.label, "scope": p.scopes}
	if row != nil {
		meta["token_id"] = row.ID
	}
	if p.redirect != "" {
		if a, perr := returnto.Parse(p.redirect); perr == nil {
			meta["host"] = a.Host
		}
	}
	uid := p.userID
	_ = h.store.InsertAuditEntry(ctx, &model.AuditEntry{
		UserID: &uid, Action: auditTokenIssued, TargetType: "user", TargetID: strconv.FormatInt(p.userID, 10),
		Metadata: meta, IP: clientIP(r),
	})
	h.tellConnected(r, u, p, row)
	return row, true
}

// tellConnected tells the person that their account was joined: a phone or a
// computer that signed in, or an app they allowed. They may not be the one who
// did it. Facts only; the words are said to each reader in their own language
// (notify say.go).
func (h *DesktopAuth) tellConnected(r *http.Request, u *model.User, p *desktopPending, row *model.APIToken) {
	if h.Notify == nil {
		return
	}
	at := time.Now()
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	uid := u.ID
	ev := notify.Event{
		Event:    notify.EventDeviceConnected,
		Severity: notify.SeverityInfo,
		Meta: map[string]any{
			"source": p.source, "device": p.label, "ip": clientIP(r),
			// The email carries no time of its own, so the sentence says it, on
			// the person's clock.
			"when": at.In(loc).Format("2006-01-02 15:04 (UTC-07:00)"),
		},
		TS:     at,
		UserID: &uid,
		Mail:   &notify.Mail{},
	}
	if row != nil {
		ev.Meta["token_id"] = row.ID
	}
	// Where it is disconnected: an app's key is not under Devices.
	where := "devices"
	if p.source != model.TokenSourceDesktop {
		where = "api-keys"
	}
	ev.Target = notify.SettingsTarget(where)
	link := "/drive/home?settings=" + where
	if h.Origin != nil {
		if base := h.Origin(r); base != "" {
			ev.Mail.Link = base + link
		}
	}
	// The key exists by now: an app that hangs up is no reason not to say so.
	if _, err := h.Notify.Send(context.WithoutCancel(r.Context()), ev); err != nil {
		slog.Warn("auth: the notice of a new device was not written", slog.Int64("user_id", uid), slog.String("err", err.Error()))
	}
}

// mayHold reports whether the person may still hold the kind of credential
// the grant mints: access.desktop for the desktop's, access.api for an app's.
func (h *DesktopAuth) mayHold(ctx context.Context, u *model.User, p *desktopPending) bool {
	if h.ACL == nil {
		return true
	}
	need := perm.AccessAPI
	if p.source == model.TokenSourceDesktop {
		need = perm.AccessDesktop
	}
	return callerCan(auth.WithUser(ctx, u), h.ACL, need)
}

// refusedExchange records a known grant whose exchange was refused: the code
// is spent, and the person can see that somebody tried it.
func (h *DesktopAuth) refusedExchange(r *http.Request, p *desktopPending, reason string) {
	slog.Info("auth: an app's code exchange was refused; the grant is spent",
		slog.String("reason", reason), slog.String("source", p.source), slog.Int64("user_id", p.userID))
	uid := p.userID
	_ = h.store.InsertAuditEntry(r.Context(), &model.AuditEntry{
		UserID: &uid, Action: auditExchangeFailed, TargetType: "user", TargetID: strconv.FormatInt(p.userID, 10),
		Metadata: map[string]any{"source": p.source, "reason": reason, "label": p.label}, IP: clientIP(r),
	})
}
