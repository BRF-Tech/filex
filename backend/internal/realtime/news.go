package realtime

import (
	"encoding/json"
	"time"
)

// ── News that carries nothing but its kind ──────────────────────────────
//
// `access.changed`, `bell.changed` and `apps.changed` are one shape: a frame
// that names nothing and tells a client to ask again with its own credential,
//
//	{"type":"<kind>"}                  (the account was named)
//	{"type":"<kind>","scope":"all"}    (everybody it can concern was told)
//
// "all" tells the client to spread its question over a moment instead of
// every open page asking at once. What arrives while the short timer of the
// first one runs is merged into it: a burst is one frame per socket.
//
// ⚠ Who may hear it is the caller's decision, and it is the one that matters:
// a frame says, by its timing alone, that something happened. A tenant's
// change goes to that tenant (addTenant), never to everybody.

// newsDelayDefault is how long a burst is gathered before its frame goes out.
const newsDelayDefault = 250 * time.Millisecond

// newsPending is who has been told since the last frame.
type newsPending struct {
	everywhere bool
	tenants    map[int64]struct{}
	users      map[int64]struct{}
	timer      *time.Timer
}

type wireNews struct {
	Type  string `json:"type"`
	Scope string `json:"scope,omitempty"`
}

// addUsers names accounts; an id <= 0 is nobody.
func (p *newsPending) addUsers(ids []int64) {
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if p.users == nil {
			p.users = make(map[int64]struct{}, len(ids))
		}
		p.users[id] = struct{}{}
	}
}

// addTenant names a tenant by its provider id; an id <= 0 is no tenant.
func (p *newsPending) addTenant(providerID int64) {
	if providerID <= 0 {
		return
	}
	if p.tenants == nil {
		p.tenants = make(map[int64]struct{}, 1)
	}
	p.tenants[providerID] = struct{}{}
}

// arm starts the gathering timer when something is pending and none is
// running. Caller holds Hub.mu.
func (p *newsPending) arm(delay time.Duration, flush func()) {
	if p.timer != nil || (!p.everywhere && len(p.tenants) == 0 && len(p.users) == 0) {
		return
	}
	p.timer = time.AfterFunc(delay, flush)
}

// take empties p and answers what it held. Caller holds Hub.mu.
func (p *newsPending) take() newsPending {
	got := *p
	*p = newsPending{}
	return got
}

// reaches reports whether c was told with everybody (or its whole tenant),
// and whether its account was named.
func (p *newsPending) reaches(c *Client) (all, named bool) {
	_, tenantTold := p.tenants[c.Tenant]
	_, named = p.users[c.UserID]
	return p.everywhere || (c.Tenant > 0 && tenantTold), named
}

// newsFrames are the two frames of a kind.
func newsFrames(kind string) (all, one []byte) {
	all, _ = json.Marshal(wireNews{Type: kind, Scope: "all"})
	one, _ = json.Marshal(wireNews{Type: kind})
	return all, one
}
