package webpush

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// An iPhone or iPad app is reached through Apple, and Apple takes a push for
// an app only from the holder of the app's key. So a filex server hands the
// push to a relay that holds it (docs/NOTIFICATIONS.md, Push on the phone
// apps): the device token and the payload, already encrypted for the app
// (RFC 8291). The relay sees neither what is told nor by whom.
//
// ⚠ The token travels in the body, never in the address: addresses are what
// access logs keep.

// The environments a device token belongs to (Apple's, one per build kind).
const (
	APNsProduction = "production"
	APNsSandbox    = "sandbox"
)

// apnsPrefix starts an APNs device's address as filex stores it.
const apnsPrefix = "apns:"

// APNsMaxPayload is the most plaintext a push to the app carries. Apple takes
// 4096 bytes of JSON, which hold the relay's envelope (under 100 bytes) and
// the encrypted body in base64url, a third longer than it is.
const APNsMaxPayload = (4096-100)/4*3 - headerSize - 1 - 16

// maxCollapseID is the longest collapse id Apple takes, in bytes.
const maxCollapseID = 64

// ErrDeviceToken is an APNs device token or environment that is none.
var ErrDeviceToken = errors.New("webpush: not an APNs device token")

// APNsAddress is a device's address as filex keeps it, from the token and the
// environment the app gave.
func APNsAddress(token, environment string) (string, error) {
	token = strings.ToLower(strings.TrimSpace(token))
	if environment != APNsProduction && environment != APNsSandbox {
		return "", fmt.Errorf("%w: environment is not production or sandbox", ErrDeviceToken)
	}
	// 32 bytes today; Apple says not to count on the length.
	if len(token) < 64 || len(token) > 200 || len(token)%2 != 0 || strings.Trim(token, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%w: not hexadecimal", ErrDeviceToken)
	}
	return apnsPrefix + environment + ":" + token, nil
}

// splitAPNs is APNsAddress read back.
func splitAPNs(address string) (token, environment string, ok bool) {
	rest, ok := strings.CutPrefix(address, apnsPrefix)
	if !ok {
		return "", "", false
	}
	environment, token, ok = strings.Cut(rest, ":")
	return token, environment, ok
}

// Relay hands pushes to the APNs relay.
type Relay struct {
	// Client is the HTTP client. NewRelay sets one.
	Client *http.Client
	push   string
}

// NewRelay is the relay at addr (FILEX_APNS_RELAY_URL).
//
// ⚠ The operator's address, not a person's: it may be on a private network
// and is reached the way every service of the operator's is, a proxy
// included. A redirect is not followed - it would carry the device token to
// an address nobody configured.
func NewRelay(addr string) (*Relay, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(addr), "/"))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("not an http or https address")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("an address with credentials, a query or a fragment in it")
	}
	return &Relay{
		Client: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		push: u.String() + "/v1/push",
	}, nil
}

// UsableRelay reports whether addr is a relay's address.
func UsableRelay(addr string) bool {
	_, err := NewRelay(addr)
	return err == nil
}

// Send encrypts payload for the app's keys and hands it to the relay.
// collapse replaces an earlier push of the same id on the device ("" for
// none). Result.Gone: the token is dead. Result.RetryAfter: the relay said to
// wait, and nothing was sent.
func (r *Relay) Send(ctx context.Context, sub Subscription, payload []byte, collapse string) (Result, error) {
	token, environment, ok := splitAPNs(sub.Endpoint)
	if !ok {
		return Result{}, ErrDeviceToken
	}
	if len(payload) > APNsMaxPayload {
		return Result{}, ErrTooLarge
	}
	sealed, err := Encrypt(payload, sub.P256dh, sub.Auth)
	if err != nil {
		return Result{}, err
	}
	msg := map[string]string{
		"device_token": token,
		"environment":  environment,
		"payload":      b64.EncodeToString(sealed),
	}
	if collapse != "" && len(collapse) <= maxCollapseID {
		msg["collapse_id"] = collapse
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.push, bytes.NewReader(body))
	if err != nil {
		return Result{}, fmt.Errorf("webpush: relay: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.Client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("webpush: relay: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	res := Result{Status: resp.StatusCode, Gone: resp.StatusCode == http.StatusGone}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return res, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		res.RetryAfter = retryAfter(resp.Header.Get("Retry-After"))
	}
	return res, fmt.Errorf("webpush: the relay answered %d", resp.StatusCode)
}

// retryAfter reads a Retry-After in seconds, held between a second and a
// quarter of an hour; a minute when it says nothing readable.
func retryAfter(v string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return time.Minute
	}
	return min(max(time.Duration(n)*time.Second, time.Second), 15*time.Minute)
}
