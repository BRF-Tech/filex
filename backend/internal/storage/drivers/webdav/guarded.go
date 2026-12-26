package webdav

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/brf-tech/filex/backend/internal/netguard"
	"github.com/brf-tech/filex/backend/internal/storage/stall"
)

// NewGuarded is a driver for an address a PERSON gave, not an administrator:
// an import's source (internal/importer).
//
// A storage's address is the administrator's, so the ordinary driver goes
// wherever it says, through the environment's proxy, and follows redirects. An
// address anybody with an account may type is a request filex makes from
// inside the network on their word. So this one
//
//   - resolves, checks and dials one address (netguard.Policy.DialContext):
//     a name that answered a public address when it was checked and a private
//     one when it was used has nothing to win;
//   - uses no proxy, which would do the resolving somewhere else;
//   - follows no redirect: the answer that asks for one is an error.
//     A redirect would otherwise carry the credential along, and choose a
//     target after the check.
func NewGuarded(ctx context.Context, cfg map[string]any, p netguard.Policy) (*Driver, error) {
	d := &Driver{}
	if err := d.Init(ctx, cfg); err != nil {
		return nil, err
	}
	t := d.transport()
	t.Proxy = nil
	t.DialContext = stall.GuardWrites(
		p.DialContext(&net.Dialer{Timeout: d.policy.AttemptTimeout, KeepAlive: 30 * time.Second}), d.policy.SendStall())
	t.MaxResponseHeaderBytes = 64 << 10
	d.maxAnswer = guardedMaxAnswer
	d.client = &http.Client{
		Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return d, nil
}

// guardedMaxAnswer is the longest listing a guarded driver reads, which is
// some thirty thousand entries in one folder. The answer and what is read from
// it are in memory at once.
const guardedMaxAnswer = 16 << 20

// ErrAnswerTooLarge is a listing longer than a guarded driver reads.
var ErrAnswerTooLarge = errors.New("webdav: the server's answer is larger than filex reads")

// CloseIdle lets go of the driver's idle connections.
func (d *Driver) CloseIdle() { d.client.CloseIdleConnections() }

// answerError is a status the server answered a request with, kept as a
// number: 401 and 403 mean something to a caller that 500 does not.
type answerError struct {
	op   string
	code int
}

func (e *answerError) Error() string { return fmt.Sprintf("webdav: %s http %d", e.op, e.code) }

// HTTPStatusCode is the number (as statusError's).
func (e *answerError) HTTPStatusCode() int { return e.code }
