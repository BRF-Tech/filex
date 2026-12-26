package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/model"
)

// ── The link a sign-up mails (open registration) ──────────────────────────
//
// A sign-up whose address is to be confirmed opens the account switched off
// (model.DisabledEmailUnconfirmed) and mails a link carrying a token:
//
//	<user id>.<expiry, unix seconds>.<HMAC-SHA256 over purpose|id|address|expiry>
//
// Nothing is stored per token: the account's own state is the record. The
// token is spent by what it does - the account leaves email_unconfirmed, and a
// token for an account in any other state is refused - and it dies with a
// change of the account's address. The key is generated on first use and kept
// in a settings row whose name ends in "secret", so the settings API masks it
// (handlers isSecretSettingKey).

// SignupSecretKey is the settings row holding the key the tokens are signed
// with.
const SignupSecretKey = "accounts.registration.secret"

// SignupTokenTTL is how long the link of a sign-up works.
const SignupTokenTTL = 7 * 24 * time.Hour

const signupPurpose = "filex-signup-verify-v1"

// ErrSignupToken is every refusal of a token: malformed, forged, expired,
// for an account that no longer exists or is no longer waiting for it. One
// error on purpose: the page says the same thing for each.
var ErrSignupToken = errors.New("auth: the sign-up link is not valid")

// SignupToken makes the link token of a sign-up's account.
func SignupToken(ctx context.Context, store dbsetting.Store, u *model.User, now time.Time) (string, error) {
	key, err := signupKey(ctx, store)
	if err != nil {
		return "", err
	}
	exp := now.Add(SignupTokenTTL).Unix()
	return fmt.Sprintf("%d.%d.%s", u.ID, exp, linkMAC(key, signupPurpose, u.ID, u.Email, strconv.FormatInt(exp, 10))), nil
}

// signupTokenStore is what checking a token reads.
type signupTokenStore interface {
	dbsetting.Getter
	GetUser(ctx context.Context, id int64) (*model.User, error)
}

// CheckSignupToken returns the account a token confirms the address of: one
// switched off as email_unconfirmed, with the address the token was made for,
// before the token's expiry. ErrSignupToken otherwise.
func CheckSignupToken(ctx context.Context, store signupTokenStore, token string, now time.Time) (*model.User, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, ErrSignupToken
	}
	id, err1 := strconv.ParseInt(parts[0], 10, 64)
	exp, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || id <= 0 || now.Unix() > exp {
		return nil, ErrSignupToken
	}
	key := linkKey(ctx, store)
	if key == nil {
		return nil, ErrSignupToken
	}
	u, err := store.GetUser(ctx, id)
	if err != nil || u == nil || u.Enabled || u.DisabledReason != model.DisabledEmailUnconfirmed {
		return nil, ErrSignupToken
	}
	if !hmac.Equal([]byte(linkMAC(key, signupPurpose, u.ID, u.Email, parts[1])), []byte(parts[2])) {
		return nil, ErrSignupToken
	}
	return u, nil
}

// linkMAC signs a mailed link: what it is for, the account, the address, and
// what limits it (an expiry, or the request it belongs to).
func linkMAC(key []byte, purpose string, id int64, email, limit string) string {
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s|%d|%s|%s", purpose, id, strings.ToLower(email), limit)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// linkKey reads the key for a check, which never makes one: nil without one.
func linkKey(ctx context.Context, store dbsetting.Getter) []byte {
	raw, err := store.GetSetting(ctx, SignupSecretKey)
	if err != nil || raw == "" {
		return nil
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		return nil
	}
	return key
}

// ── The link an address change mails ──────────────────────────────────────
//
//	<user id>.<nonce>.<HMAC-SHA256 over purpose|id|address|nonce>
//
// The request (model.EmailChange) is the record: it holds the nonce and the
// expiry, never the link, and the link is worth nothing once the request is
// replaced, cancelled, done, or ended by a new password or by the account
// being switched off. Same key, another purpose: neither link passes for the
// other.
//
// ⚠⚠ The link proves the MAILBOX, not the account. Whoever writes somebody
// else's address on their account has the link sent to that person, who may
// well open it. handlers.EmailChanges.Confirm therefore also asks for a
// session of the account the link belongs to, and a sign-up's link for the
// account's password.

const emailChangePurpose = "filex-email-change-v1"

// EmailChangeTTL is how long the link of an address change works.
const EmailChangeTTL = 24 * time.Hour

// ErrEmailChangeToken is every refusal of such a link (ErrSignupToken's rule).
var ErrEmailChangeToken = errors.New("auth: the address link is not valid")

// NewEmailChange is the request of an account for an address; mailed: a link
// goes to it, else an administrator decides.
func NewEmailChange(userID int64, email string, mailed bool, now time.Time) (model.EmailChange, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return model.EmailChange{}, err
	}
	c := model.EmailChange{UserID: userID, Email: email, Nonce: hex.EncodeToString(raw), Mailed: mailed, CreatedAt: now.UTC()}
	if mailed {
		exp := now.Add(EmailChangeTTL).UTC()
		c.ExpiresAt = &exp
	}
	return c, nil
}

// EmailChangeToken makes the link token of a request.
func EmailChangeToken(ctx context.Context, store dbsetting.Store, c model.EmailChange) (string, error) {
	key, err := signupKey(ctx, store)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d.%s.%s", c.UserID, c.Nonce, linkMAC(key, emailChangePurpose, c.UserID, c.Email, c.Nonce)), nil
}

// CheckEmailChangeToken returns the request a link belongs to, which still
// stands and has not expired. ErrEmailChangeToken otherwise.
func CheckEmailChangeToken(ctx context.Context, store interface {
	dbsetting.Getter
	GetEmailChange(ctx context.Context, userID int64) (*model.EmailChange, error)
}, token string, now time.Time) (*model.EmailChange, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, ErrEmailChangeToken
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		return nil, ErrEmailChangeToken
	}
	key := linkKey(ctx, store)
	if key == nil {
		return nil, ErrEmailChangeToken
	}
	c, err := store.GetEmailChange(ctx, id)
	if err != nil {
		return nil, err
	}
	if c == nil || !c.Mailed || c.Expired(now) ||
		!hmac.Equal([]byte(linkMAC(key, emailChangePurpose, c.UserID, c.Email, c.Nonce)), []byte(parts[2])) {
		return nil, ErrEmailChangeToken
	}
	return c, nil
}

// signupKey reads the key, making it on first use. The row read back after
// the write is the key: two first sign-ups at once agree on whichever landed.
func signupKey(ctx context.Context, store dbsetting.Store) ([]byte, error) {
	if raw, err := store.GetSetting(ctx, SignupSecretKey); err == nil && raw != "" {
		if key, derr := hex.DecodeString(raw); derr == nil && len(key) >= 32 {
			return key, nil
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := store.UpsertSetting(ctx, SignupSecretKey, hex.EncodeToString(key)); err != nil {
		return nil, err
	}
	raw, err := store.GetSetting(ctx, SignupSecretKey)
	if err != nil {
		return nil, err
	}
	return hex.DecodeString(raw)
}
