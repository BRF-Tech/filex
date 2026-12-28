package loginguard

import (
	"context"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/waitline"
)

// busyRetryAfter is what a caller whose turn did not come is told to wait.
const busyRetryAfter = 3 * time.Second

// Try is one attempt that was let in to be judged. It holds a place in its
// account's and its address's limit until it is answered: Failed, Succeeded
// or Release, whichever comes first. A door defers Release right after Begin,
// so no way out of it (an error, a second step asked for, a panic) keeps the
// place. Every method is safe on a nil Try.
type Try struct {
	g    *Guard
	a    Attempt
	slot *waitline.Slot[counterKey]
}

// Begin decides, BEFORE any password is compared, whether an attempt may go
// on, and reserves its place. ⚠ Every door asks this and not Check: Check only
// looks for a lock in force, and attempts that arrive together all pass it
// before the first of them is counted.
//
// The wrong attempts counted plus the attempts still being compared never pass
// the limit. The next one waits for one of them to be answered (waitline: a
// bounded time, a bounded line, first come first), so people signing in at the
// same moment from one address get in one after the other. A lock that falls
// meanwhile refuses the ones waiting; one whose turn does not come, or whose
// caller goes away, is answered Busy. Neither is counted.
//
// An allow-listed address, and a guard that is switched off, reserve nothing.
//
// known may be nil. See waitline.Line.Enter: it is asked about an attempt that
// would have to wait, and true lets it go on at once. Only for a secret nobody
// guesses, such as an API token; NEVER for "this password was right a moment
// ago", which would tell a right guess from a wrong one without counting it.
//
// The Try is nil exactly when the Verdict is Blocked.
func (g *Guard) Begin(ctx context.Context, a Attempt, known func() bool) (*Try, Verdict) {
	t := &Try{g: g, a: a}
	cfg := g.Config(ctx)
	if !cfg.Enabled {
		return t, Verdict{Disabled: true}
	}
	if cfg.Allow.ContainsString(a.IP) {
		return t, Verdict{Allowlisted: true}
	}
	keys := g.keysOf(ctx, a)
	if g.MaxWait > 0 {
		g.mu.Lock()
		g.line.MaxWait = g.MaxWait
		g.mu.Unlock()
	}
	// Written under g.mu, read once the line has answered.
	var v Verdict
	slot, res := g.line.Enter(ctx, &g.mu, keys, func(held func(counterKey) int) waitline.Decision {
		// The settings are in memory by now (Config above), so this takes no
		// other lock; a change saved during the wait is in force for it.
		cfg := g.Config(ctx)
		if !cfg.Enabled {
			v = Verdict{Disabled: true}
			return waitline.Admit
		}
		now := g.now()
		if v = g.lockedNow(keys, now); v.Blocked {
			return waitline.Refuse
		}
		for _, k := range keys {
			// Nothing in progress: go on, as one attempt after another always
			// has, also where the limit was lowered under what is counted.
			if n := held(k); n > 0 && g.failsNow(cfg, k, now)+n >= limitFor(k.scope, cfg) {
				v = Verdict{Blocked: true, Busy: true, Scope: k.scope, RetryAfter: busyRetryAfter}
				return waitline.Wait
			}
		}
		return waitline.Admit
	}, known)
	switch res {
	case waitline.Admitted:
		t.slot = slot
		return t, Verdict{Disabled: v.Disabled}
	case waitline.Refused:
		return nil, v
	}
	return nil, Verdict{Blocked: true, Busy: true, Scope: v.Scope, RetryAfter: busyRetryAfter}
}

// keysOf is the counters an attempt counts against.
func (g *Guard) keysOf(ctx context.Context, a Attempt) []counterKey {
	keys := []counterKey{{model.LoginThrottleIP, addrSubject(a.IP)}}
	if !g.accountExempt(ctx, a) {
		keys = append(keys, counterKey{model.LoginThrottleAccount, a.subject()})
	}
	return keys
}

// lockedNow is the verdict of the locks in force on keys, the longest one
// first. Caller holds g.mu.
func (g *Guard) lockedNow(keys []counterKey, now time.Time) Verdict {
	var v Verdict
	for _, k := range keys {
		if row := g.counters[k]; row.Locked(now) {
			if d := row.LockedUntil.Sub(now); d > v.RetryAfter {
				v.Blocked, v.Scope, v.RetryAfter = true, k.scope, d
			}
		}
	}
	return v
}

// failsNow is the wrong attempts that count against k at now: none once the
// window has passed (bump forgets them then). Caller holds g.mu.
func (g *Guard) failsNow(cfg Config, k counterKey, now time.Time) int {
	row := g.counters[k]
	if row == nil || now.Sub(row.WindowStart) > cfg.Window {
		return 0
	}
	return row.Fails
}

// Failed records the attempt as a wrong one (Guard.Failed) and gives its place
// back in the same step, so the next in line is decided with it counted.
func (t *Try) Failed(ctx context.Context, reason string) Outcome {
	if t == nil {
		return Outcome{Unlimited: true}
	}
	defer t.Release()
	return t.g.failed(ctx, t.a, reason, t.slot)
}

// Succeeded records the attempt as a right one (Guard.Succeeded) and gives its
// place back. ⚠ Ask it BEFORE a session is handed out: Blocked means a lock
// has fallen since Begin, and the attempt is refused whatever it carried.
func (t *Try) Succeeded(ctx context.Context) Verdict {
	if t == nil {
		return Verdict{}
	}
	defer t.Release()
	return t.g.Succeeded(ctx, t.a)
}

// Locked reports a lock that has fallen since Begin, for an answer that would
// tell a right password from a wrong one before the sign-in is complete.
func (t *Try) Locked(ctx context.Context) Verdict {
	if t == nil {
		return Verdict{}
	}
	return t.g.Check(ctx, t.a)
}

// Release gives the place back without counting anything. After Failed,
// Succeeded or another Release it does nothing.
func (t *Try) Release() {
	if t != nil {
		t.slot.Release()
	}
}

// InProgress is how many attempts are being compared and how many wait for
// their turn, now.
func (g *Guard) InProgress() (judged, waiting int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.line.Open(), g.line.Waiting()
}
