package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/mailer"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/templates"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
)

// EmailChanges is how the address of an account changes at its person's own
// wish (docs/SSO.md, "Changing an email address"). An outside identity finds
// an account by its address, and shares and invitations name people by it, so
// an address is written only once somebody vouches for it:
//
//	PATCH  /api/auth/profile {email, current_password}   asks for it; the
//	       account keeps its address (email_change in the answer)
//	POST   /api/auth/profile/email/verify    mails the link again, or the link
//	       that confirms the address the account already has
//	POST   /api/auth/profile/email/confirm {token}   the mailed link
//	DELETE /api/auth/profile/email           takes the request back
//
// Without a working mail server the request waits for an administrator
// (Users.Update, confirm_email). What an administrator writes is written, their
// own address too: signed in, and with their password (proveAccount).
//
// ⚠⚠ A link proves the mailbox, not the account. The address on a request is
// whatever the person typed, so the link may well land with somebody else,
// who opens it. It is therefore worth something only in a session of the
// account it belongs to; anywhere else nothing changes.
type EmailChanges struct {
	Store     db.Store
	Mailer    *mailer.Service
	Templates *templates.Renderer
	Tenants   tenanturl.Resolver

	// now is the clock (tests); nil = time.Now.
	now func() time.Time
	// background runs the mail of a refused sign-in (NotifyOwner) beside it;
	// nil = its own goroutine. A test runs it in place.
	background func(func())
	// limiter: per account, emailChangeBurst requests, then one every
	// emailChangeRefill.
	limiter oauthLimiter
	// tries: guesses at an account's own password by somebody already signed
	// in to it, here and in AuthSelf.ChangePassword together.
	tries oauthLimiter
}

const (
	emailChangeBurst  = 5
	emailChangeRefill = 10 * time.Minute
	// ownerNoticeEvery is how often refused sign-ins mail an account's address
	// again.
	ownerNoticeEvery = time.Hour
	// emailNoticeTimeout bounds the mail of a refused sign-in.
	emailNoticeTimeout = time.Minute

	passwordTriesBurst  = 10
	passwordTriesRefill = time.Minute

	reasonSessionRequired  = "session_required"
	reasonPasswordRequired = "password_required"
	reasonPasswordWrong    = "password_wrong"
	// reasonOtherAccount: the link belongs to another account than the one
	// signed in.
	reasonOtherAccount    = "other_account"
	reasonMailUnavailable = "mail_unavailable"
	reasonRateLimited     = "rate_limited"
)

// NewEmailChanges builds the handler with its own limiter.
func NewEmailChanges(store db.Store) *EmailChanges {
	return &EmailChanges{Store: store,
		limiter: oauthLimiter{burst: emailChangeBurst, refill: emailChangeRefill},
		tries:   oauthLimiter{burst: passwordTriesBurst, refill: passwordTriesRefill}}
}

func (h *EmailChanges) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// refuse answers {error, reason, message, field?} in the reader's language.
func refuseEmailRequest(w http.ResponseWriter, r *http.Request, status int, reason, field string) {
	body := map[string]string{"error": reason, "reason": reason, "message": srvtext.Text(langOf(r), "server.email_change."+reason, nil)}
	if field != "" {
		body["field"] = field
	}
	writeJSON(w, status, body)
}

// proveAccount asks for the account's own password, as every other change to
// how an account is signed in to does (the password, two-step sign-in). An
// account with none here signs in elsewhere: its person must be signed in to
// a browser session, not hold a key.
//
// ⚠ password_required names no field: an app from before 0.75 keeps the
// message of a field it does not know to itself, and shows one without a
// field. The browser goes by the reason.
func (h *EmailChanges) proveAccount(w http.ResponseWriter, r *http.Request, u *model.User, password string) bool {
	reason, err := h.unproven(r, u, password)
	if err != nil {
		writeInternal(w, r, "EmailChange", err)
		return false
	}
	switch reason {
	case "":
		return true
	case reasonPasswordWrong:
		refuseEmailRequest(w, r, http.StatusForbidden, reason, "current_password")
	case reasonRateLimited:
		w.Header().Set("Retry-After", strconv.Itoa(int(passwordTriesRefill.Seconds())))
		refuseEmailRequest(w, r, http.StatusTooManyRequests, reason, "")
	default:
		refuseEmailRequest(w, r, http.StatusForbidden, reason, "")
	}
	return false
}

// unproven is why the request does not prove that it is u's own person, ""
// when it does: the account's password, or for an account with none here a
// browser session. Two-step sign-in asks by it too (two_factor.go). Each look
// at a password spends one of the account's tries.
func (h *EmailChanges) unproven(r *http.Request, u *model.User, password string) (string, error) {
	cur, err := h.Store.GetUser(r.Context(), u.ID)
	if err != nil {
		return "", err
	}
	switch {
	case cur.PasswordHash == "" && auth.TokenFrom(r.Context()) != nil:
		return reasonSessionRequired, nil
	case cur.PasswordHash == "":
		return "", nil
	case password == "":
		return reasonPasswordRequired, nil
	case !h.tries.allowKey(strconv.FormatInt(u.ID, 10)):
		return reasonRateLimited, nil
	case bcrypt.CompareHashAndPassword([]byte(cur.PasswordHash), []byte(password)) != nil:
		return reasonPasswordWrong, nil
	}
	return "", nil
}

// session is sessionOnly in the reader's language.
func (h *EmailChanges) session(w http.ResponseWriter, r *http.Request) bool {
	if auth.TokenFrom(r.Context()) == nil {
		return true
	}
	refuseEmailRequest(w, r, http.StatusForbidden, reasonSessionRequired, "")
	return false
}

// mayTry spends one guess at the account's own password. Asked before the
// password is looked at, so a right one past the limit is not told either.
func (h *EmailChanges) mayTry(w http.ResponseWriter, r *http.Request, u *model.User) bool {
	if h.tries.allowKey(strconv.FormatInt(u.ID, 10)) {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(passwordTriesRefill.Seconds())))
	refuseEmailRequest(w, r, http.StatusTooManyRequests, reasonRateLimited, "")
	return false
}

func (h *EmailChanges) allow(w http.ResponseWriter, r *http.Request, u *model.User) bool {
	if h.limiter.allowKey(strconv.FormatInt(u.ID, 10)) {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(emailChangeRefill.Seconds())))
	refuseEmailRequest(w, r, http.StatusTooManyRequests, reasonRateLimited, "")
	return false
}

// request records that the account asks for email and mails the link; tell
// also tells the address it has. Asked only after the address rules
// (emailProblem) and proveAccount.
func (h *EmailChanges) request(r *http.Request, u *model.User, email string, tell bool) (*model.EmailChange, error) {
	ctx := r.Context()
	c, err := auth.NewEmailChange(u.ID, email, h.Mailer.Ready(ctx), h.clock())
	if err != nil {
		return nil, err
	}
	if err := h.Store.PutEmailChange(ctx, c); err != nil {
		return nil, err
	}
	if c.Mailed && !h.mailLink(ctx, u, c, h.Tenants.FromRequest(r)) {
		// The link did not go: an administrator decides instead.
		c.Mailed, c.ExpiresAt = false, nil
		if err := h.Store.PutEmailChange(ctx, c); err != nil {
			return nil, err
		}
	}
	if tell {
		h.tellOldAddress(ctx, u, false, h.Tenants.FromRequest(r))
	}
	return &c, nil
}

// mailLink sends the link to the address asked for, in the person's language.
func (h *EmailChanges) mailLink(ctx context.Context, u *model.User, c model.EmailChange, base string) bool {
	token, err := auth.EmailChangeToken(ctx, h.Store, c)
	if err == nil {
		err = sendTemplateMail(ctx, orDefaultTemplates(h.Templates), h.Mailer, c.Email,
			templates.Target{TenantID: userTenant(u), Lang: srvtext.Pick(u.Locale)}, "mail.email_change", map[string]any{
				"account": map[string]any{"email": u.Email},
				"change":  map[string]any{"email": c.Email, "same": c.Email == u.Email, "hours": int(auth.EmailChangeTTL / time.Hour)},
				"link":    map[string]any{"url": base + "/drive/confirm-email#confirm=" + token},
			})
	}
	if err != nil {
		slog.Warn("email change: the link could not be mailed", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
		return false
	}
	return true
}

// tellOldAddress tells the address the account has (or had) that it is being
// changed (or was). ⚠ Not one nobody confirmed: it may be somebody else's.
func (h *EmailChanges) tellOldAddress(ctx context.Context, u *model.User, done bool, base string) {
	if u.Email == "" || u.EmailUnconfirmed || !h.Mailer.Ready(ctx) {
		return
	}
	if err := sendTemplateMail(ctx, orDefaultTemplates(h.Templates), h.Mailer, u.Email,
		templates.Target{TenantID: userTenant(u), Lang: srvtext.Pick(u.Locale)}, "mail.email_changed", map[string]any{
			"account": map[string]any{"email": u.Email},
			"change":  map[string]any{"done": done},
			"link":    map[string]any{"url": base + "/drive/"},
		}); err != nil {
		slog.Warn("email change: the earlier address could not be told", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
	}
}

// written says an administrator, or the link, wrote a new address: before is
// the account as it was.
func (h *EmailChanges) written(r *http.Request, before *model.User) {
	if h == nil {
		return
	}
	h.tellOldAddress(r.Context(), before, true, h.Tenants.FromRequest(r))
}

// Verify answers POST /api/auth/profile/email/verify: it mails the link of the
// request again, or, for an account whose own address nobody confirmed
// (model.User.EmailUnconfirmed), the link that confirms it. The earlier link
// stops working.
//
//	200 {email_change}
//	409 {reason: nothing_to_confirm | mail_unavailable}
//	429 {reason: rate_limited}
func (h *EmailChanges) Verify(w http.ResponseWriter, r *http.Request) {
	u, ok := h.person(w, r)
	if !ok {
		return
	}
	c, err := h.Store.GetEmailChange(r.Context(), u.ID)
	if err != nil {
		writeInternal(w, r, "EmailVerify", err)
		return
	}
	email := ""
	switch {
	case c != nil:
		email = c.Email
	case u.EmailUnconfirmed && u.Email != "":
		email = u.Email
	default:
		refuseEmailRequest(w, r, http.StatusConflict, "nothing_to_confirm", "")
		return
	}
	if !h.Mailer.Ready(r.Context()) {
		refuseEmailRequest(w, r, http.StatusConflict, reasonMailUnavailable, "")
		return
	}
	if !h.allow(w, r, u) {
		return
	}
	if p := emailProblem(r.Context(), h.Store, email, u.ID); p != nil {
		p.write(w, r)
		return
	}
	c, err = h.request(r, u, email, false)
	if err != nil {
		writeInternal(w, r, "EmailVerify", err)
		return
	}
	auth.AddAuditDetail(r.Context(), "email_to", email)
	writeJSON(w, http.StatusOK, map[string]any{"email_change": c})
}

// Cancel answers DELETE /api/auth/profile/email: the account keeps its
// address, and the mailed link stops working.
func (h *EmailChanges) Cancel(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	if err := h.Store.DropEmailChange(r.Context(), u.ID); err != nil {
		writeInternal(w, r, "EmailCancel", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// Confirm answers POST /api/auth/profile/email/confirm {token}: the mailed
// link, opened in a session of the account that asked. It signs nobody in.
//
//	200 {email}
//	400 {reason: verify_invalid}     malformed, forged, expired, replaced, cancelled, used
//	403 {reason: other_account}      another account is signed in
//	403 {error: session_required}    an API key
//	409 {error: email_taken}         another account confirmed the address first
func (h *EmailChanges) Confirm(w http.ResponseWriter, r *http.Request) {
	u, ok := h.person(w, r)
	if !ok {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	ctx := r.Context()
	c, err := auth.CheckEmailChangeToken(ctx, h.Store, req.Token, h.clock())
	if err != nil {
		if !errors.Is(err, auth.ErrEmailChangeToken) {
			writeInternal(w, r, "EmailConfirm", err)
			return
		}
		refuseEmailRequest(w, r, http.StatusBadRequest, reasonVerifyInvalid, "")
		return
	}
	// ⚠⚠ See the type's comment: the person who reads the mail and the person
	// whose account asked must be one.
	if c.UserID != u.ID {
		refuseEmailRequest(w, r, http.StatusForbidden, reasonOtherAccount, "")
		return
	}
	switch applied, p, err := h.apply(ctx, u, *c); {
	case err != nil:
		writeInternal(w, r, "EmailConfirm", err)
	case p != nil:
		p.write(w, r)
	case !applied:
		refuseEmailRequest(w, r, http.StatusBadRequest, reasonVerifyInvalid, "")
	default:
		auth.AddAuditDetail(ctx, "email_from", u.Email)
		auth.AddAuditDetail(ctx, "email_to", c.Email)
		if c.Email != u.Email {
			h.written(r, u)
		}
		writeJSON(w, http.StatusOK, map[string]string{"email": c.Email})
	}
}

// apply writes the address of a request that was confirmed, unless somebody
// else has it by now: then the request is over.
func (h *EmailChanges) apply(ctx context.Context, u *model.User, c model.EmailChange) (bool, *accountProblem, error) {
	p := emailProblem(ctx, h.Store, c.Email, u.ID)
	if p == nil {
		ok, err := h.Store.ApplyEmailChange(ctx, c)
		if err == nil || !isUniqueViolation(err) {
			return ok, nil, err
		}
		p = emailTaken(c.Email)
	}
	if p.code == "email_taken" {
		if err := h.Store.DropEmailChange(ctx, u.ID); err != nil {
			return false, nil, err
		}
	}
	return false, p, nil
}

// person is the caller, signed in to a browser session, as the account is now.
func (h *EmailChanges) person(w http.ResponseWriter, r *http.Request) (*model.User, bool) {
	me := auth.UserFrom(r.Context())
	if me == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return nil, false
	}
	if !h.session(w, r) {
		return nil, false
	}
	u, err := h.Store.GetUser(r.Context(), me.ID)
	if err != nil {
		writeInternal(w, r, "EmailChange", err)
		return nil, false
	}
	return u, true
}

// NotifyOwner is the auth.AddressOwnerNotice: a sign-in was refused because
// nobody confirmed the account's address, so the address gets the link that
// confirms it. The person signs in to the account the way they always have and
// opens it; the refused sign-in then works. At most once an hour for an
// account, and never over a change its person asked for.
func (h *EmailChanges) NotifyOwner(ctx context.Context, u *model.User) {
	if u == nil || !u.EmailUnconfirmed || !u.Enabled || u.Email == "" {
		return
	}
	run := h.background
	if run == nil {
		run = func(f func()) { go f() }
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), emailNoticeTimeout)
	run(func() {
		defer cancel()
		if !h.Mailer.Ready(ctx) {
			return
		}
		cur, err := h.Store.GetEmailChange(ctx, u.ID)
		if err != nil || (cur != nil && !cur.Expired(h.clock()) &&
			(cur.Email != u.Email || h.clock().Sub(cur.CreatedAt) < ownerNoticeEvery)) {
			return
		}
		c, err := auth.NewEmailChange(u.ID, u.Email, true, h.clock())
		if err == nil {
			err = h.Store.PutEmailChange(ctx, c)
		}
		if err != nil {
			slog.Warn("email change: could not prepare the link of a refused sign-in", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
			return
		}
		h.mailLink(ctx, u, c, h.Tenants.ForProvider(ctx, userTenant(u)))
	})
}

// withEmailChanges is withEmailChange for a list.
func withEmailChanges(ctx context.Context, store db.Store, users []*model.User) {
	changes, err := store.ListEmailChanges(ctx)
	if err != nil {
		slog.Warn("email change: could not read the requests", slog.String("err", err.Error()))
		return
	}
	now := time.Now()
	of := make(map[int64]*model.EmailChange, len(changes))
	for _, c := range changes {
		if !c.Expired(now) {
			of[c.UserID] = c
		}
	}
	for _, u := range users {
		if u != nil {
			u.EmailChange = of[u.ID]
		}
	}
}

// withEmailChange is the account as its person or an administrator is shown
// it: with the address it is changing to, when that still stands.
func withEmailChange(ctx context.Context, store db.Store, u *model.User) *model.User {
	if u == nil {
		return nil
	}
	c, err := store.GetEmailChange(ctx, u.ID)
	if err != nil {
		slog.Warn("email change: could not read an account's request", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
		return u
	}
	if c == nil || c.Expired(time.Now()) {
		return u
	}
	out := *u
	out.EmailChange = c
	return &out
}
