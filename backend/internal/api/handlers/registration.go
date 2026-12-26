package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/authsetup"
	"github.com/brf-tech/filex/backend/internal/captcha"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/mailer"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/templates"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
)

// Registration is open registration (task #400, GitHub discussion #148): a
// person creates their own local account on the sign-in page.
//
//	POST /api/auth/register         {email, password, display_name?, locale?, captcha…}
//	POST /api/auth/register/verify  {token, password}
//
// Closed unless an administrator opens it (Admin → Settings → New accounts,
// auth.RegistrationSetting). The account it makes:
//
//   - waits for its address to be confirmed (model.DisabledEmailUnconfirmed)
//     when that is asked for AND mail works - without verified SMTP no link
//     could reach anyone, and the step is skipped;
//   - then, or else, waits for an administrator (model.DisabledPendingApproval)
//     when new accounts are approved, which is the default;
//   - starts with what every account filex opens by itself starts with
//     (auth.StartNewAccount, the New accounts setting).
//
// ⚠ A multi-tenant install never opens it: a stranger's account would land
// in the platform's own tenant, which reaches every storage, or in a tenant
// whose administrator never chose to take strangers; the setting is the
// platform's and there is no per-tenant one.
type Registration struct {
	Store db.Store
	// Live is the running sign-in providers: sign-up needs filex's own
	// password sign-in (`local`). Nil: LocalAuth decides.
	Live      *authsetup.Live
	LocalAuth auth.LoginDriver
	// MultiTenant closes sign-up (see above).
	MultiTenant bool
	// Captcha is the bot check (form `register`). Nil: none.
	Captcha *Captcha
	// Mailer and Templates send the confirmation link; Tenants says the
	// address it points at.
	Mailer    *mailer.Service
	Templates *templates.Renderer
	Tenants   tenanturl.Resolver
	// DirectoryFor names the LDAP directory that owns an address: its people
	// arrive by signing in there, not by sign-up (Users.DirectoryFor).
	DirectoryFor func(email string, tenant int64) (name, label string, ok bool)

	// now is the clock (tests); nil = time.Now.
	now func() time.Time
	// limiter: per network, registrationBurst sign-ups, then one every
	// registrationRefill.
	limiter oauthLimiter
	// tries: per account, the passwords sent with its confirmation link.
	tries oauthLimiter
}

const (
	registrationBurst  = 5
	registrationRefill = 10 * time.Minute
	// reasonRegistrationClosed: sign-up is not open at this address.
	reasonRegistrationClosed = "registration_closed"
	// reasonVerifyInvalid: the confirmation link is malformed, forged,
	// expired, or its account is no longer waiting for it.
	reasonVerifyInvalid = "verify_invalid"
	// The states a sign-up answers with.
	signupVerifyEmail     = "verify_email"
	signupPendingApproval = "pending_approval"
	signupActive          = "active"
	// The audit rows (server.audit.verb.signup / signup_confirmed).
	auditSignup          = "auth.signup"
	auditSignupConfirmed = "auth.signup_confirmed"
)

// NewRegistration builds the sign-up handler with its own limiter.
func NewRegistration(store db.Store) *Registration {
	return &Registration{Store: store, limiter: oauthLimiter{burst: registrationBurst, refill: registrationRefill},
		tries: oauthLimiter{burst: 10, refill: time.Minute}}
}

func (h *Registration) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// localLogin reports whether filex's own password sign-in is running.
func (h *Registration) localLogin() bool {
	if h.Live != nil {
		if s := h.Live.Current(); s != nil {
			return s.LocalLogin()
		}
		return false
	}
	return available(h.LocalAuth)
}

// Open reports whether the sign-in page at this address offers sign-up: the
// setting is on, filex's own password sign-in is running, and the install is
// single-tenant. /api/capabilities `registration.open` says it to the page;
// Register refuses on the same answer.
func (h *Registration) Open(r *http.Request) bool {
	if h == nil || h.Store == nil || h.MultiTenant || !h.localLogin() {
		return false
	}
	return auth.RegistrationSetting.Resolve(r.Context(), h.Store)
}

type registerReq struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	// Locale is the language the sign-in page was drawn in: the new
	// account's language, and the confirmation mail's.
	Locale string `json:"locale"`
	captcha.Fields
}

// maxDisplayNameBytes caps the name a sign-up gives itself.
const maxDisplayNameBytes = 200

// Register answers POST /api/auth/register.
//
//	200 {status: verify_email | pending_approval | active, email}
//	400/409 {error, message, field}   the address or the password (account_rules.go)
//	403 {error, reason: registration_closed}
//	429 {error, message}              too many sign-ups from this network
func (h *Registration) Register(w http.ResponseWriter, r *http.Request) {
	if !h.Open(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "registration closed", "reason": reasonRegistrationClosed})
		return
	}
	var req registerReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	email := identity.NormalizeAddress(req.Email)
	// What anybody may be told, before anything is counted: a malformed
	// address, a short password.
	if p := emailFormatProblem(email); p != nil {
		p.write(w, r)
		return
	}
	if p := passwordProblem(req.Password); p != nil {
		p.write(w, r)
		return
	}
	// ⚠ Counted from here: whether an address is taken is an answer, and so
	// is every mail a sign-up sends.
	if !h.limiter.allow(r) {
		w.Header().Set("Retry-After", strconv.Itoa(int(registrationRefill.Seconds())))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "too many sign-ups", "message": srvtext.Text(requestLang(r, req.Locale), "server.register.rate_limited", nil),
		})
		return
	}
	if !h.Captcha.Gate(w, r, captcha.FormRegister, req.Fields) {
		return
	}
	ctx := r.Context()
	if p := emailProblem(ctx, h.Store, email, 0); p != nil {
		p.write(w, r)
		return
	}
	if h.DirectoryFor != nil {
		if name, label, ok := h.DirectoryFor(email, 0); ok {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "directory_email", "directory": name, "label": label, "field": "email",
				"message": srvtext.Text(requestLang(r, req.Locale), "server.account.directory_email", srvtext.Vars{"email": email, "directory": label}),
			})
			return
		}
	}
	hash, err := local.HashPassword(req.Password)
	if err != nil {
		writeInternal(w, r, "Register", err)
		return
	}
	// The language the person read the form in; else the instance's.
	lang := srvtext.Pick(req.Locale)
	u, err := h.Store.CreateUser(ctx, email, hash, model.RoleUser, lang, model.TimezoneUnset)
	if err != nil {
		if isUniqueViolation(err) {
			emailTaken(email).write(w, r)
			return
		}
		writeInternal(w, r, "Register", err)
		return
	}
	verify := auth.RegistrationVerifySetting.Resolve(ctx, h.Store) && h.Mailer.Ready(ctx)
	approval := auth.RegistrationApprovalSetting.Resolve(ctx, h.Store)
	status := signupActive
	switch {
	case verify:
		status = signupVerifyEmail
	case approval:
		status = signupPendingApproval
	}
	// Whoever signs up picks the address: until the mailed link confirms it,
	// or an administrator does, no outside identity is given the account by it
	// (auth.AccountByAddress). An administrator letting the account in says
	// who may come in, not whose the address is.
	err = h.Store.SetUserEmailUnconfirmed(ctx, u.ID)
	u.EmailUnconfirmed = true
	reason := ""
	if status != signupActive {
		reason = model.DisabledPendingApproval
		if verify {
			reason = model.DisabledEmailUnconfirmed
		}
		if err == nil {
			err = h.Store.SetUserDisabledReason(ctx, u.ID, reason)
		}
	}
	if err != nil {
		// Not held: delete it rather than leave an open account nobody
		// confirmed or approved.
		if derr := h.Store.DeleteUser(ctx, u.ID); derr != nil {
			slog.Error("register: an account a sign-up made could not be switched off NOR deleted",
				slog.Int64("user_id", u.ID), slog.String("err", err.Error()), slog.String("delete_err", derr.Error()))
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "the account could not be opened"})
		return
	}
	if reason != "" {
		u.Enabled, u.DisabledReason = false, reason
	}
	if name := strings.TrimSpace(req.DisplayName); name != "" {
		if len(name) > maxDisplayNameBytes {
			name = strings.ToValidUTF8(name[:maxDisplayNameBytes], "")
		}
		if err := h.Store.UpdateUserDisplayName(ctx, u.ID, name); err == nil {
			u.DisplayName = name
		}
	}
	// What a new account starts with: the same as an SSO first sign-in's.
	u = auth.StartNewAccount(ctx, h.Store, "register", u, nil)
	if verify && !h.mailLink(r, u, lang, approval) {
		// The link did not go: an administrator decides instead, so the
		// account neither opens unconfirmed nor waits for a mail that never
		// comes.
		if err := h.Store.SetUserDisabledReason(ctx, u.ID, model.DisabledPendingApproval); err == nil {
			status = signupPendingApproval
		}
	}
	h.audit(ctx, r, auditSignup, u, status)
	slog.Info("register: an account was made by sign-up", slog.Int64("user_id", u.ID), slog.String("status", status))
	writeJSON(w, http.StatusOK, map[string]string{"status": status, "email": u.Email})
}

// mailLink sends the confirmation link, in the new account's language.
func (h *Registration) mailLink(r *http.Request, u *model.User, lang string, approval bool) bool {
	ctx := r.Context()
	token, err := auth.SignupToken(ctx, h.Store, u, h.clock())
	if err != nil {
		slog.Error("register: could not make the confirmation link", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
		return false
	}
	link := h.Tenants.FromRequest(r) + "/drive/register#verify=" + token
	if err := sendTemplateMail(ctx, orDefaultTemplates(h.Templates), h.Mailer, u.Email,
		templates.Target{TenantID: userTenant(u), Lang: lang}, "mail.account_verify", map[string]any{
			"account": map[string]any{"email": u.Email},
			"link":    map[string]any{"url": link},
			"verify":  map[string]any{"days": int(auth.SignupTokenTTL / (24 * time.Hour)), "approval": approval},
		}); err != nil {
		slog.Warn("register: the confirmation link could not be mailed; the account waits for an administrator instead",
			slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
		return false
	}
	return true
}

// Verify answers POST /api/auth/register/verify {token, password}: the link
// the sign-up mailed, and the password chosen at the sign-up. The account
// opens, or waits for an administrator when new
// accounts are approved (the setting in force now).
//
//	200 {status: pending_approval | active}
//	400 {error, reason: verify_invalid | password_required}
//	403 {error, reason: password_wrong}
//	429 {error, reason: rate_limited}
//
// ⚠⚠ The link alone is not enough: it proves the mailbox, and anybody may
// sign up with somebody else's address. That person, opening the link, would
// hand a stranger's account their address. The password is what the one who
// signed up knows.
func (h *Registration) Verify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	ctx := r.Context()
	u, err := auth.CheckSignupToken(ctx, h.Store, req.Token, h.clock())
	if err != nil {
		if !errors.Is(err, auth.ErrSignupToken) {
			slog.Warn("register: checking a confirmation link failed", slog.String("err", err.Error()))
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "this link is not valid", "reason": reasonVerifyInvalid})
		return
	}
	if req.Password == "" {
		refuseEmailRequest(w, r, http.StatusBadRequest, reasonPasswordRequired, "password")
		return
	}
	if !h.tries.allowKey(strconv.FormatInt(u.ID, 10)) {
		refuseEmailRequest(w, r, http.StatusTooManyRequests, reasonRateLimited, "")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(req.Password)) != nil {
		refuseEmailRequest(w, r, http.StatusForbidden, reasonPasswordWrong, "password")
		return
	}
	// The mailbox has answered: the address is theirs. Asked of the address the
	// link was made for, so one written since stays unconfirmed.
	if ok, err := h.Store.ConfirmUserEmail(ctx, u.ID, u.Email); err != nil || !ok {
		if err != nil {
			writeInternal(w, r, "Verify", err)
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "this link is not valid", "reason": reasonVerifyInvalid})
		return
	}
	status := signupActive
	if auth.RegistrationApprovalSetting.Resolve(ctx, h.Store) {
		status = signupPendingApproval
		err = h.Store.SetUserDisabledReason(ctx, u.ID, model.DisabledPendingApproval)
	} else {
		err = h.Store.SetUserEnabled(ctx, u.ID, true)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "the account could not be updated"})
		return
	}
	h.audit(ctx, r, auditSignupConfirmed, u, status)
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

// audit writes a sign-up's row: nobody is signed in, so the middleware
// writes none.
func (h *Registration) audit(ctx context.Context, r *http.Request, action string, u *model.User, status string) {
	uid := u.ID
	if err := h.Store.InsertAuditEntry(ctx, &model.AuditEntry{
		UserID: &uid, Action: action, TargetType: "user", TargetID: strconv.FormatInt(u.ID, 10),
		Metadata: map[string]any{"email": u.Email, "status": status}, IP: clientIP(r),
	}); err != nil {
		slog.Warn("register: could not write the audit row", slog.String("action", action), slog.String("err", err.Error()))
	}
}
