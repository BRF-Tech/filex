// Package handlers - totp_code.go
//
// The authenticator's 6-digit code (RFC 6238: SHA1, 30-second steps), each
// good once per account (section 5.2).
package handlers

import (
	"context"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/sealstore"
)

const totpPeriod = 30 // seconds

// totpStep is the step whose code was typed: the one at is in, or the one
// after or before it, for a clock that is a little off.
func totpStep(secret, code string, at time.Time) (int64, bool) {
	code = strings.TrimSpace(code)
	if secret == "" || code == "" {
		return 0, false
	}
	now := at.Unix() / totpPeriod
	for _, step := range []int64{now, now + 1, now - 1} {
		ok, err := hotp.ValidateCustom(code, uint64(step), secret,
			hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err != nil {
			return 0, false
		}
		if ok {
			return step, true
		}
	}
	return 0, false
}

// spendTOTP uses up the authenticator code typed for account id, stored being
// the secret it is checked against; false when it is wrong or was used before.
func spendTOTP(ctx context.Context, store db.Store, id int64, stored, typed string) (bool, error) {
	step, ok := totpStep(sealstore.OpenTOTP(store, stored), typed, time.Now())
	if !ok {
		return false, nil
	}
	return store.UseTotpStep(ctx, id, step)
}
