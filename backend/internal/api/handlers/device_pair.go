package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
)

// DevicePair connects a phone from a QR code: the person is signed in in a
// browser, the phone's camera reads the code there, and the phone gets a key
// of its own. No address and no code is typed.
//
//	browser → POST /api/auth/device/start             a code (QR), good for two
//	                                                  minutes and one phone
//	phone   → POST /api/auth/device/claim             {ticket, challenge, name}
//	                                                  → the server, the account, a number
//	browser → GET  /api/auth/device/{id}              the phone's name, three numbers
//	browser → POST /api/auth/device/{id}/allow        the person picks the phone's own
//	phone   → POST /api/auth/device/exchange          {claim, verifier} → the key to be
//	phone   → POST /api/auth/device/confirm           {claim, verifier} → it is a key now
//
// Why each piece exists:
//
//   - What the QR carries is a ticket, never a key. A ticket names nobody and
//     opens nothing: it lets one phone ask.
//   - ⚠⚠ The browser's Allow. A QR on a screen can be photographed by whoever
//     stands behind the person, and that phone could be first. So a claimed
//     ticket is still nothing until the person, at the browser that showed it,
//     allows the phone they see named there by picking, out of three numbers,
//     the one their own phone shows. Picked, not compared: a person who only
//     presses the button lets a stranger in, and one who guesses is wrong two
//     times in three. One wrong pick ends the pairing. The phone asks its own
//     question too (which server, which account), because the opposite trick
//     exists as well: a code somebody else made, to get a person's photos into
//     that somebody's account.
//   - The key goes to the holder of the verifier whose S256 the claim gave
//     (PKCE, RFC 7636), as in the desktop's pairing (desktop_auth.go): whoever
//     read the ticket, the claim's answer or the browser's screen cannot
//     collect it.
//   - A pairing lives as long as the session that started it: signed out there,
//     or the password changed, and nothing is handed over any more.
//   - ⚠ The key is made at the confirmation, not when it is handed over. The
//     answer that carries it can be lost on the way; the phone then asks again
//     and is given the same one. A phone that never confirms leaves nothing
//     behind: what it was given is not a key, and the browser does not say
//     "connected".
//   - The key IS the desktop pairing's: made by the same code, with the same
//     scopes and permission (access.desktop), so a phone connected here can do
//     what one that signed in through its browser can, never more, and is
//     listed and revoked in the same place.
//
// However the person signed in (a password with two-factor, SSO, a passkey) is
// the browser's business: the session already went through it, and an API token
// is turned away (browserCaller).
//
// In memory and per process, like the desktop's grants: on several replicas
// without sticky sessions a pairing can miss, and the person shows a new code.
type DevicePair struct {
	desktop *DesktopAuth
	// Origin is the address of this filex for an answer to the signed-in
	// person who asked (tenanturl.Resolver.ForCaller): the QR names it.
	Origin func(*http.Request) string
	// Realm is the address a request belongs to whoever sends it
	// (tenanturl.Resolver.FromRequest). A code shown at one tenant's address
	// is unknown at another's.
	Realm func(*http.Request) string
	// Branding names the instance on the phone's question.
	Branding *BrandingSource

	mu sync.Mutex
	// by the SHA-256 of what the caller holds, so a lookup's timing says
	// nothing about a live one.
	byID     map[string]*devicePairing
	byTicket map[[32]byte]*devicePairing
	byClaim  map[[32]byte]*devicePairing
	// now replaces time.Now in tests.
	now func() time.Time
}

type deviceState string

const (
	deviceWaiting   deviceState = "waiting"   // the QR is on the screen, no phone yet
	deviceClaimed   deviceState = "claimed"   // a phone asks; the browser has to answer
	deviceAllowed   deviceState = "allowed"   // allowed; the phone collects and confirms
	deviceConnected deviceState = "connected" // the phone confirmed; the key exists
	deviceRefused   deviceState = "refused"   // Cancel, on either side, or a wrong proof
	deviceExpired   deviceState = "expired"
)

type devicePairing struct {
	id        string
	realm     string
	userID    int64
	email     string
	scopes    string
	state     deviceState
	ticket    [32]byte
	claim     [32]byte
	challenge string
	name      string
	// session is the browser session that started it, "" where the server signs
	// people in without one (a header proxy); stamp is their auth.SignInStamp
	// then. Either gone, and the pairing is over (signedIn).
	session string
	stamp   string
	// check is the number the phone shows, one of choices: the browser is given
	// the three and never told which.
	check   string
	choices []string
	// wrong: the person picked another number.
	wrong bool
	// plain is what the phone was given and has not confirmed: no key yet.
	plain string
	// minting: the key is being made; neither side ends the pairing now.
	minting bool
	tokenID int64
	expires time.Time
}

const (
	// deviceTicketTTL is how long a QR can be claimed. The browser draws a new
	// one when it ends.
	deviceTicketTTL = 2 * time.Minute
	// deviceAnswerTTL is how long the two questions, on the phone and in the
	// browser, may take together once a phone claimed the code.
	deviceAnswerTTL = 5 * time.Minute
	// deviceConfirmTTL is how long a phone that was given its key has to confirm
	// it, and may ask for it again.
	deviceConfirmTTL = 2 * time.Minute
	// deviceKeep is how long an ended pairing is remembered, so the browser and
	// a second phone are told what became of it.
	deviceKeep = 10 * time.Minute
	// deviceMaxPerUser bounds one person's codes: a new one ends their oldest.
	deviceMaxPerUser = 5

	auditDeviceAllowed = "auth.device_allowed"
)

// NewDevicePair builds the handler on the desktop pairing's rules and limiter.
func NewDevicePair(desktop *DesktopAuth) *DevicePair {
	return &DevicePair{
		desktop: desktop,
		byID:    map[string]*devicePairing{}, byTicket: map[[32]byte]*devicePairing{}, byClaim: map[[32]byte]*devicePairing{},
		now: time.Now,
	}
}

func (h *DevicePair) realmOf(r *http.Request) string {
	if h.Realm == nil {
		return ""
	}
	return h.Realm(r)
}

func (h *DevicePair) dropLocked(p *devicePairing) {
	delete(h.byID, p.id)
	delete(h.byTicket, p.ticket)
	delete(h.byClaim, p.claim)
}

// sweepLocked forgets what ended a while ago.
func (h *DevicePair) sweepLocked(now time.Time) {
	for _, p := range h.byID {
		if now.After(p.expires.Add(deviceKeep)) {
			h.dropLocked(p)
		}
	}
}

// stateLocked is p's state now: an unfinished one whose time is up has expired.
func (p *devicePairing) stateLocked(now time.Time) deviceState {
	switch p.state {
	case deviceWaiting, deviceClaimed, deviceAllowed:
		if now.After(p.expires) {
			return deviceExpired
		}
	}
	return p.state
}

// Start makes a code for the signed-in person (POST /api/auth/device/start).
//
//	→ {id, link, qr_svg, address, loopback, expires_in}
//
// link is what the QR holds, `filex://connect?server=…&ticket=…`: a phone's own
// camera app opens the filex app with it. loopback says the address in it is
// this computer's own (localhost), which no phone reaches.
func (h *DevicePair) Start(w http.ResponseWriter, r *http.Request) {
	u := browserCaller(w, r)
	if u == nil {
		return
	}
	scopes, err := desktopScopes(u)
	if err != nil {
		writeInternal(w, r, "device start", err)
		return
	}
	id, err := randHex(16)
	if err != nil {
		writeInternal(w, r, "device start", err)
		return
	}
	ticket, err := randToken32()
	if err != nil {
		writeInternal(w, r, "device start", err)
		return
	}
	session, err := h.sessionOf(r, u.ID)
	if err != nil {
		// Not started unbound: it would outlive the sign-in that asked for it.
		writeInternal(w, r, "device start", err)
		return
	}
	now := h.now()
	p := &devicePairing{
		id: id, realm: h.realmOf(r), userID: u.ID, email: u.Email, scopes: scopes,
		session: session, stamp: auth.SignInStamp(u),
		state: deviceWaiting, ticket: sha256.Sum256([]byte(ticket)), expires: now.Add(deviceTicketTTL),
	}
	h.mu.Lock()
	h.sweepLocked(now)
	h.makeRoomLocked(u.ID)
	if len(h.byID) >= maxDesktopPending {
		h.mu.Unlock()
		writeError(w, r, http.StatusServiceUnavailable, "connect_rate_limited", nil)
		return
	}
	h.byID[p.id] = p
	h.byTicket[p.ticket] = p
	h.mu.Unlock()

	address := ""
	if h.Origin != nil {
		address = h.Origin(r)
	}
	link := "filex://connect?" + url.Values{"server": {address}, "ticket": {ticket}}.Encode()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"id": p.id, "link": link, "qr_svg": renderQRSVG(link), "address": address,
		"loopback": loopbackAddress(address), "expires_in": int(deviceTicketTTL / time.Second),
	})
}

// sessionOf is the browser session that signed this request in, "" for a caller
// a header proxy signed in: a cookie that is over or somebody else's is not the
// request's. An error when that could not be read.
func (h *DevicePair) sessionOf(r *http.Request, userID int64) (string, error) {
	raw := sessionTokenOf(r)
	if raw == "" {
		return "", nil
	}
	s, err := h.desktop.store.GetSessionByToken(r.Context(), raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if err != nil || s == nil || s.UserID != userID {
		return "", nil
	}
	return raw, nil
}

// signedInLocked reports whether the sign-in that started p still stands, and
// ends p when it does not: signed out in that browser, or the password changed
// since. The lock is let go while the store is asked, so the caller looks at
// p's state after it; false also for one forgotten meanwhile (newer codes of
// the same person made it leave).
func (h *DevicePair) signedInLocked(r *http.Request, p *devicePairing) bool {
	switch p.stateLocked(h.now()) {
	case deviceWaiting, deviceClaimed, deviceAllowed:
	default:
		return true // over already: its own answer says so
	}
	if p.minting {
		return true
	}
	session, stamp, userID, grant := p.session, p.stamp, p.userID, p.grant()
	h.mu.Unlock()
	// A phone that hangs up in the middle does not end the pairing by it.
	ctx := context.WithoutCancel(r.Context())
	u, err := h.desktop.store.GetUser(ctx, userID)
	ok := err == nil && u != nil && auth.SignInStamp(u) == stamp
	if ok && session != "" {
		s, serr := h.desktop.store.GetSessionByToken(ctx, session)
		ok = serr == nil && s != nil && s.UserID == userID
	}
	if !ok {
		h.desktop.refusedExchange(r, grant, "session")
	}
	h.mu.Lock()
	if h.byID[p.id] != p {
		ok = false
	}
	if !ok {
		p.refuse(h.now())
	}
	return ok
}

// deviceNumbers is three different two-digit numbers and the one of them the
// phone shows.
func deviceNumbers() (check string, choices []string, err error) {
	pick := func(n int64) (int64, error) {
		v, err := rand.Int(rand.Reader, big.NewInt(n))
		if err != nil {
			return 0, err
		}
		return v.Int64(), nil
	}
	for len(choices) < 3 {
		v, err := pick(90)
		if err != nil {
			return "", nil, err
		}
		if n := strconv.FormatInt(10+v, 10); !slices.Contains(choices, n) {
			choices = append(choices, n)
		}
	}
	i, err := pick(3)
	if err != nil {
		return "", nil, err
	}
	return choices[i], choices, nil
}

// makeRoomLocked ends the person's oldest codes above the limit.
func (h *DevicePair) makeRoomLocked(userID int64) {
	for {
		n := 0
		var oldest *devicePairing
		for _, p := range h.byID {
			if p.userID != userID {
				continue
			}
			n++
			if oldest == nil || p.expires.Before(oldest.expires) {
				oldest = p
			}
		}
		if n < deviceMaxPerUser {
			return
		}
		h.dropLocked(oldest)
	}
}

// loopbackAddress reports whether address names the machine it is read on.
func loopbackAddress(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// randToken32 is 32 random bytes, base64url: 43 characters, which keeps the
// QR small enough to be read off a laptop's screen.
func randToken32() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

type deviceClaimReq struct {
	Ticket    string `json:"ticket"`
	Challenge string `json:"challenge"`
	Name      string `json:"name"`
}

// Claim is the phone's first request (POST /api/auth/device/claim), before any
// session exists: the ticket is what lets it ask, once.
//
//	{ticket, challenge, name} → {claim, email, name, instance, check, expires_in}
//
// A ticket already claimed is `409 device_code_used`; an unknown or expired one
// `410 device_code_expired`. Never a 404: that is what a filex without this
// route answers, and the phone tells the two apart by it.
func (h *DevicePair) Claim(w http.ResponseWriter, r *http.Request) {
	if !h.desktop.limiter.allow(r) {
		w.Header().Set("Retry-After", "60")
		writeError(w, r, http.StatusTooManyRequests, "connect_rate_limited", nil)
		return
	}
	var req deviceClaimReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "connect_request_invalid", nil)
		return
	}
	if !oauthChallengeValid(req.Challenge) {
		// Before the ticket is looked at: a broken request does not spend it.
		writeError(w, r, http.StatusBadRequest, "connect_request_invalid", nil, "reason", "challenge")
		return
	}
	claim, err := randToken32()
	if err != nil {
		writeInternal(w, r, "device claim", err)
		return
	}
	check, choices, err := deviceNumbers()
	if err != nil {
		writeInternal(w, r, "device claim", err)
		return
	}
	realm := h.realmOf(r)
	now := h.now()
	h.mu.Lock()
	p := h.byTicket[sha256.Sum256([]byte(req.Ticket))]
	if p != nil && (p.realm != realm || (p.state == deviceWaiting && !h.signedInLocked(r, p))) {
		p = nil
	}
	if p == nil || (p.state == deviceWaiting && now.After(p.expires)) {
		h.mu.Unlock()
		writeError(w, r, http.StatusGone, "device_code_expired", nil)
		return
	}
	if p.state != deviceWaiting {
		h.mu.Unlock()
		writeError(w, r, http.StatusConflict, "device_code_used", nil)
		return
	}
	p.state = deviceClaimed
	p.claim = sha256.Sum256([]byte(claim))
	p.challenge = req.Challenge
	p.name = deviceName(req.Name)
	p.check, p.choices = check, choices
	p.expires = now.Add(deviceAnswerTTL)
	h.byClaim[p.claim] = p
	out := map[string]any{
		"claim": claim, "email": p.email, "name": p.name, "check": p.check,
		"expires_in": int(deviceAnswerTTL / time.Second),
	}
	h.mu.Unlock()

	if h.Branding != nil {
		out["instance"] = h.Branding.ForRequest(r).Name
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// deviceName is the phone's own name for itself, cleaned as the desktop's
// label is.
func deviceName(raw string) string {
	if n := clipRunes(plainName(raw), connectLabelMax); n != "" {
		return n
	}
	return "filex app"
}

// ownLocked is the caller's own pairing named in the address, nil for anybody
// else's and for one another of the person's sessions started.
func (h *DevicePair) ownLocked(r *http.Request, userID int64) *devicePairing {
	p := h.byID[chi.URLParam(r, "id")]
	if p == nil || p.userID != userID ||
		(p.session != "" && subtle.ConstantTimeCompare([]byte(p.session), []byte(sessionTokenOf(r))) != 1) {
		return nil
	}
	return p
}

func (p *devicePairing) view(now time.Time) map[string]any {
	st := p.stateLocked(now)
	out := map[string]any{"id": p.id, "state": st}
	switch st {
	case deviceWaiting, deviceClaimed, deviceAllowed:
		out["expires_in"] = int(p.expires.Sub(now)/time.Second) + 1
	}
	if p.name != "" {
		out["name"] = p.name
	}
	if st == deviceClaimed {
		out["choices"] = p.choices
	}
	if p.wrong {
		out["reason"] = "wrong_number"
	}
	if p.tokenID != 0 {
		out["token_id"] = p.tokenID
	}
	return out
}

// answer runs one of the browser's requests about its own pairing and writes
// the state after it; `410 device_code_expired` for one this person has not.
func (h *DevicePair) answer(w http.ResponseWriter, r *http.Request, u *model.User, change func(p *devicePairing, now time.Time)) {
	now := h.now()
	h.mu.Lock()
	p := h.ownLocked(r, u.ID)
	if p == nil {
		h.mu.Unlock()
		writeError(w, r, http.StatusGone, "device_code_expired", nil)
		return
	}
	if change != nil {
		change(p, now)
	}
	out := p.view(now)
	h.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// Status is what the browser asks while the code is on the screen
// (GET /api/auth/device/{id}).
func (h *DevicePair) Status(w http.ResponseWriter, r *http.Request) {
	if u := browserCaller(w, r); u != nil {
		h.answer(w, r, u, nil)
	}
}

// Allow is the person's answer in the browser (POST /api/auth/device/{id}/allow,
// {check}): check is the number the person picked out of the three, the one
// their phone shows. Any other ends the pairing: it is not asked twice.
func (h *DevicePair) Allow(w http.ResponseWriter, r *http.Request) {
	u := browserCaller(w, r)
	if u == nil {
		return
	}
	var req struct {
		Check string `json:"check"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "connect_request_invalid", nil)
		return
	}
	allowed := ""
	var wrong *desktopPending
	h.answer(w, r, u, func(p *devicePairing, now time.Time) {
		if p.stateLocked(now) != deviceClaimed {
			return
		}
		if subtle.ConstantTimeCompare([]byte(req.Check), []byte(p.check)) != 1 {
			p.refuse(now)
			p.wrong = true
			wrong = p.grant()
			return
		}
		p.state = deviceAllowed
		allowed = p.name
	})
	if wrong != nil {
		h.desktop.refusedExchange(r, wrong, "number")
	}
	if allowed == "" {
		return
	}
	uid := u.ID
	_ = h.desktop.store.InsertAuditEntry(r.Context(), &model.AuditEntry{
		UserID: &uid, Action: auditDeviceAllowed, TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10),
		Metadata: map[string]any{"name": allowed}, IP: clientIP(r),
	})
}

// Cancel ends a pairing from the browser (DELETE /api/auth/device/{id}): the
// person did not allow the phone, or closed the page. A key already handed over
// is revoked where every key is (DELETE /api/tokens/{id}).
func (h *DevicePair) Cancel(w http.ResponseWriter, r *http.Request) {
	u := browserCaller(w, r)
	if u == nil {
		return
	}
	h.answer(w, r, u, func(p *devicePairing, now time.Time) { p.refuse(now) })
}

// refuse ends an unfinished pairing. One whose key is being made has finished:
// the key is ended where every key is.
func (p *devicePairing) refuse(now time.Time) {
	if p.minting {
		return
	}
	switch p.stateLocked(now) {
	case deviceWaiting, deviceClaimed, deviceAllowed:
		p.state, p.plain = deviceRefused, ""
	}
}

type deviceExchangeReq struct {
	Claim    string `json:"claim"`
	Verifier string `json:"verifier"`
}

// proved reads the phone's {claim, verifier} and finds its pairing, locked:
// the caller unlocks. nil (and unlocked) when a refusal was written. A verifier
// that is not the claim's ends the pairing, so it cannot be tried again.
func (h *DevicePair) proved(w http.ResponseWriter, r *http.Request) *devicePairing {
	var req deviceExchangeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "connect_request_invalid", nil)
		return nil
	}
	realm := h.realmOf(r)
	sum := sha256.Sum256([]byte(req.Verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	h.mu.Lock()
	p := h.byClaim[sha256.Sum256([]byte(req.Claim))]
	if p == nil || p.realm != realm {
		h.mu.Unlock()
		// The phone asks every couple of seconds while the person looks for the
		// button, so only a claim nobody holds counts against the network.
		if !h.desktop.limiter.allow(r) {
			w.Header().Set("Retry-After", "60")
			writeError(w, r, http.StatusTooManyRequests, "connect_rate_limited", nil)
			return nil
		}
		writeError(w, r, http.StatusGone, "device_code_expired", nil)
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(p.challenge)) != 1 {
		p.refuse(h.now())
		grant := p.grant()
		h.mu.Unlock()
		h.desktop.refusedExchange(r, grant, "code_or_verifier")
		writeError(w, r, http.StatusForbidden, "device_refused", nil)
		return nil
	}
	return p
}

// grant is the pairing as the desktop's code mints it.
func (p *devicePairing) grant() *desktopPending {
	return &desktopPending{userID: p.userID, email: p.email, label: p.name, scopes: p.scopes, source: model.TokenSourceDesktop, stamp: p.stamp}
}

// over answers the phone about a pairing that ended.
func (h *DevicePair) over(w http.ResponseWriter, r *http.Request, st deviceState) {
	if st == deviceRefused {
		writeError(w, r, http.StatusForbidden, "device_refused", nil)
		return
	}
	writeError(w, r, http.StatusGone, "device_code_expired", nil)
}

// Exchange is where the phone collects its key (POST /api/auth/device/exchange).
// Until the browser allows it the answer is `202 {state: "claimed"}` and the
// phone asks again; then `{token, email}`, the same one each time until the
// phone confirms it. Nothing is a key before that (Confirm).
func (h *DevicePair) Exchange(w http.ResponseWriter, r *http.Request) {
	p := h.proved(w, r)
	if p == nil {
		return
	}
	h.signedInLocked(r, p)
	now := h.now()
	st := p.stateLocked(now)
	if st == deviceClaimed || p.minting {
		h.mu.Unlock()
		writeJSON(w, http.StatusAccepted, map[string]any{"state": st})
		return
	}
	if st != deviceAllowed {
		h.mu.Unlock()
		h.over(w, r, st)
		return
	}
	if p.plain == "" {
		plain, err := generateToken()
		if err != nil {
			h.mu.Unlock()
			writeInternal(w, r, "device exchange", err)
			return
		}
		p.plain = plain
		if by := now.Add(deviceConfirmTTL); p.expires.Before(by) {
			p.expires = by
		}
	}
	out := map[string]any{"token": p.plain, "email": p.email}
	h.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// Confirm is the phone saying it has its key (POST /api/auth/device/confirm,
// {claim, verifier}): the key is made now, and the browser says "connected".
// `{ok: true}`, also when asked again; `202` while it is being made.
func (h *DevicePair) Confirm(w http.ResponseWriter, r *http.Request) {
	p := h.proved(w, r)
	if p == nil {
		return
	}
	h.signedInLocked(r, p)
	st := p.stateLocked(h.now())
	switch {
	case st == deviceConnected:
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	case p.minting:
		h.mu.Unlock()
		writeJSON(w, http.StatusAccepted, map[string]any{"state": st})
		return
	case st != deviceAllowed && st != deviceClaimed:
		h.mu.Unlock()
		h.over(w, r, st)
		return
	case p.plain == "":
		// Nothing was handed over yet.
		h.mu.Unlock()
		writeError(w, r, http.StatusBadRequest, "connect_request_invalid", nil)
		return
	}
	p.minting = true
	grant, plain := p.grant(), p.plain
	h.mu.Unlock()

	// Finished also when the phone hangs up meanwhile: it asks again.
	row, ok := h.desktop.issue(w, r.WithContext(context.WithoutCancel(r.Context())), grant, plain)
	h.mu.Lock()
	p.minting, p.plain = false, ""
	if ok {
		p.state, p.tokenID = deviceConnected, row.ID
	} else {
		p.state = deviceRefused
	}
	h.mu.Unlock()
	if ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// Leave is the phone's "no" (POST /api/auth/device/leave, {claim, verifier}):
// the browser stops asking about it.
func (h *DevicePair) Leave(w http.ResponseWriter, r *http.Request) {
	p := h.proved(w, r)
	if p == nil {
		return
	}
	p.refuse(h.now())
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
