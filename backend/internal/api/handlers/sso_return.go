package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	authoidc "github.com/brf-tech/filex/backend/internal/auth/drivers/oidc"
	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/returnto"
)

// ── Where an SSO sign-in ends (task #372, #371) ─────────────────────────────
//
//	GET /api/auth/oidc/start?return_to=<address>[&silent=1]
//
// By default an SSO sign-in ends in filex's panel. `return_to` names another
// end, of two kinds:
//
//   - an absolute address outside filex whose origin is on the trusted return
//     addresses (package returnto; Admin > Identity providers). A browser
//     that has a filex session already goes there at once, without the
//     identity provider (303). Any other goes through the identity provider
//     and, once the session cookie is set, to the address (the 200 page that
//     carries the cookie past a CDN, writeOIDCBounce). A round that opens no
//     session - the identity provider refused, `silent=1` found nobody signed
//     in there, the account may not sign in - goes to the address with
//     `filex_sso=failed`: a chain that passes through filex never stops in it;
//   - filex's own "signed in, close this window" page (ssoDonePath), the end
//     of the sign-in a framed sign-in page opens in a window of its own
//     (#371). It needs no list: it is this address.
//
// Anything else is refused - with a log line and an audit row when it was an
// address (shape, origin, an empty list) - and the round ends where it always
// did. Our own panel has sent `return_to=/admin/` (or a page of its own) on
// every start since before this existed; those are left alone in silence.
//
// ⚠⚠ The address is bound to the round on the SERVER, by the state the
// identity provider round was started with (authoidc.Start.OnState), and
// found again at the callback by this browser's state cookie
// (authoidc.StateFromRequest) - never read from the callback's query, which
// anybody can write. One use, the round's lifetime (ssoReturnTTL).
//
// ⚠ `silent=1` asks the identity provider for no form (`prompt=none`). It is
// what a chain that runs before the person sees anything wants: an identity
// provider session signs them in, none answers at once.

const (
	ssoDonePath  = "/api/auth/oidc/done"
	ssoReturnTTL = 10 * time.Minute
	// maxSSOReturns bounds the rounds in flight held in memory: a start costs
	// a stranger nothing, so the book refuses new ones (the round then ends in
	// filex) rather than grow.
	maxSSOReturns = 20000
	// auditReturnRefused is the audit row of a refused return address.
	auditReturnRefused = "auth.return_refused"
)

// ssoReturn is where one round ends.
type ssoReturn struct {
	// target is the address the browser goes to: an accepted absolute
	// address (external) or the close page's path on this address.
	target   string
	origin   string
	external bool
	silent   bool
	expires  time.Time
}

// ssoReturnBook holds the rounds in flight, keyed by the hash of their state.
type ssoReturnBook struct {
	mu sync.Mutex
	m  map[string]*ssoReturn
}

func stateKey(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

func (b *ssoReturnBook) put(state string, ret *ssoReturn) bool {
	if state == "" || ret == nil {
		return false
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]*ssoReturn{}
	}
	for k, v := range b.m {
		if now.After(v.expires) {
			delete(b.m, k)
		}
	}
	if len(b.m) >= maxSSOReturns {
		return false
	}
	cp := *ret
	cp.expires = now.Add(ssoReturnTTL)
	b.m[stateKey(state)] = &cp
	return true
}

// take spends the round's record: it is answered once.
func (b *ssoReturnBook) take(state string) *ssoReturn {
	if state == "" {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	k := stateKey(state)
	ret := b.m[k]
	delete(b.m, k)
	if ret == nil || time.Now().After(ret.expires) {
		return nil
	}
	return ret
}

func (h *Auth) returnBook() *ssoReturnBook {
	h.returnsOnce.Do(func() { h.returns = &ssoReturnBook{} })
	return h.returns
}

// ssoReturnOf reads `return_to` and `silent` of a start: nil when the round
// ends in filex as it always did (no return_to, ours, or a refused one).
func (h *Auth) ssoReturnOf(r *http.Request) *ssoReturn {
	q := r.URL.Query()
	silent := q.Get("silent") == "1" || strings.EqualFold(q.Get("silent"), "true")
	raw := q.Get("return_to")
	if raw == "" {
		return nil
	}
	if raw == basepath.Path(r.Context(), ssoDonePath) {
		return &ssoReturn{target: raw, silent: silent}
	}
	// A path on this address that is not the close page: what the panel has
	// always sent and filex never read. Not a refusal.
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.HasPrefix(raw, "/\\") {
		return nil
	}
	a, err := h.ReturnOrigins.Target(raw)
	if err != nil {
		h.auditReturnRefused(r, raw, returnto.ReasonOf(err))
		return nil
	}
	return &ssoReturn{target: a.Raw, origin: a.Origin, external: true, silent: silent}
}

// auditReturnRefused says why a return address was turned away: a log line
// always, an audit row while this network has not sent too many (the start
// is anonymous, so a stranger could otherwise fill the audit log).
func (h *Auth) auditReturnRefused(r *http.Request, raw, reason string) {
	shown := raw
	if len(shown) > 256 {
		shown = strings.ToValidUTF8(shown[:256], "") + "..."
	}
	origin := ""
	if a, err := returnto.Parse(raw); err == nil {
		origin = a.Origin
	}
	slog.Warn("sso start: the return address is refused; the sign-in ends in filex",
		slog.String("reason", reason), slog.String("return_to", shown), slog.String("origin", origin),
		slog.String("ip", clientIP(r)))
	if h.Store == nil || !h.returnLimiter.allow(r) {
		return
	}
	meta := map[string]any{"reason": reason, "return_to": shown, "host": requestHost(r)}
	if origin != "" {
		meta["origin"] = origin
	}
	if err := h.Store.InsertAuditEntry(r.Context(), &model.AuditEntry{
		Action: auditReturnRefused, TargetType: "login", Metadata: meta, IP: clientIP(r),
	}); err != nil {
		slog.Warn("sso start: could not write the audit row of a refused return address", slog.String("err", err.Error()))
	}
}

// sessionUser is the account of the browser session this request carries,
// when that session could be used right now - the cookie alone, never a
// header credential: nil otherwise.
func (h *Auth) sessionUser(r *http.Request) *model.User {
	if h.Store == nil {
		return nil
	}
	c, err := r.Cookie(authlocal.SessionCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	ctx := r.Context()
	s, err := h.Store.GetSessionByToken(ctx, c.Value)
	if err != nil || s == nil || !s.ExpiresAt.After(time.Now()) {
		return nil
	}
	u, err := h.Store.GetUser(ctx, s.UserID)
	if err != nil || u == nil {
		return nil
	}
	if auth.LoginBlockReason(ctx, h.Store, h.MultiTenant, u) != "" || auth.TwoFactorPending(ctx, h.Store, u) {
		return nil
	}
	return u
}

// startWithReturn runs the round of a start that names where it ends: at
// once when the browser is signed in already, else through the identity
// provider with the return bound to the round's state. It reports whether it
// answered the request.
func (h *Auth) startWithReturn(w http.ResponseWriter, r *http.Request, ret *ssoReturn) bool {
	if u := h.sessionUser(r); u != nil {
		// Nothing to sign in: no cookie is written, so a plain redirect
		// carries the browser on.
		slog.Debug("sso start: the browser is signed in already; on to the return address",
			slog.Int64("user_id", u.ID), slog.String("origin", ret.origin))
		http.Redirect(w, r, ret.target, http.StatusSeeOther)
		return true
	}
	book := h.returnBook()
	kept := true
	r = r.WithContext(authoidc.WithStart(r.Context(), authoidc.Start{
		Silent:  ret.silent,
		OnState: func(state string) { kept = book.put(state, ret) },
	}))
	if err := h.OIDCAuth.StartFlow(w, r); err != nil {
		slog.Warn("sso start failed", slog.String("err", err.Error()), slog.String("reason", auth.SSOReason(err)))
		if ret.external {
			http.Redirect(w, r, returnto.Failed(ret.target), http.StatusSeeOther)
			return true
		}
		reason := auth.SSOReason(err)
		http.Redirect(w, r, h.redirectBase(r)+oidcFailedPage(reason), http.StatusFound)
		return true
	}
	if !kept {
		slog.Warn("sso start: too many sign-ins in flight to keep this one's return address; it ends in filex")
	}
	return true
}

// failReturn ends a round whose return is outside filex at that address,
// marked failed; false when the round has no such return.
func failReturn(w http.ResponseWriter, r *http.Request, ret *ssoReturn) bool {
	if ret == nil || !ret.external {
		return false
	}
	http.Redirect(w, r, returnto.Failed(ret.target), http.StatusSeeOther)
	return true
}

// ssoDoneTmpl is the close page: it tells the page that opened the window
// (its opener, else any page of this address listening on the channel) that
// the sign-in is done, and closes itself. Nothing travels in the message but
// that: the session is the cookie.
var ssoDoneTmpl = template.Must(template.New("ssodone").Parse(
	`<!doctype html><html lang="{{.Lang}}" dir="{{.Dir}}"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width, initial-scale=1">` +
		`<meta name="referrer" content="no-referrer"><title>{{.Title}}</title>` +
		`<style>body{font:15px/1.5 system-ui,sans-serif;margin:0;display:flex;min-height:100vh;align-items:center;justify-content:center;background:#fafafa;color:#18181b}` +
		`@media (prefers-color-scheme:dark){body{background:#09090b;color:#e4e4e7}}main{max-width:28rem;padding:1.5rem;text-align:center}h1{font-size:1.1rem;margin:0 0 .5rem}</style></head>` +
		`<body><main><h1>{{.Title}}</h1><p>{{.Body}}</p></main>` +
		`<script>(function(){var m={type:"filex-sso",ok:true};` +
		`try{var c=new BroadcastChannel("filex-sso");c.postMessage(m);c.close()}catch(e){}` +
		`try{if(window.opener&&window.opener!==window){window.opener.postMessage(m,location.origin)}}catch(e){}` +
		`setTimeout(function(){try{window.close()}catch(e){}},200)})()</script>` +
		`</body></html>`))

// OIDCDone is the close page (GET /api/auth/oidc/done): where the sign-in a
// framed sign-in page opened in its own window ends.
func (h *Auth) OIDCDone(w http.ResponseWriter, r *http.Request) {
	lang := publicLocale(r, "")
	t := publicT(lang)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = ssoDoneTmpl.Execute(w, map[string]string{
		"Lang": lang, "Dir": pageDir(lang), "Title": t["sso_done_title"], "Body": t["sso_done_body"],
	})
}
