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
	return fmt.Sprintf("%d.%d.%s", u.ID, exp, signupMAC(key, u.ID, u.Email, exp)), nil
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
	raw, err := store.GetSetting(ctx, SignupSecretKey)
	if err != nil || raw == "" {
		return nil, ErrSignupToken
	}
	key, err := hex.DecodeString(raw)
	if err != nil {
		return nil, ErrSignupToken
	}
	u, err := store.GetUser(ctx, id)
	if err != nil || u == nil || u.Enabled || u.DisabledReason != model.DisabledEmailUnconfirmed {
		return nil, ErrSignupToken
	}
	if !hmac.Equal([]byte(signupMAC(key, u.ID, u.Email, exp)), []byte(parts[2])) {
		return nil, ErrSignupToken
	}
	return u, nil
}

func signupMAC(key []byte, id int64, email string, exp int64) string {
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s|%d|%s|%d", signupPurpose, id, strings.ToLower(email), exp)
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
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
