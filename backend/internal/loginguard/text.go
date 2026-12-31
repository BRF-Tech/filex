package loginguard

import (
	"math"
	"strconv"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// The sentences a caller reads. They come from the server catalogue
// (srvtext, `server.login.*`) in the reader's language — never an
// `if lang == "tr"` pair — and an unknown identifier reads exactly what a real
// one does.

// wait renders a duration the way a person reads it: whole seconds under a
// minute, whole minutes (rounded UP — never promise a door opens sooner than it
// does) from a minute on.
func wait(lang string, d time.Duration) string {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		secs = 1
	}
	if secs < 60 {
		return srvtext.Plural(lang, "server.login.wait_seconds", secs, nil)
	}
	mins := (secs + 59) / 60
	return srvtext.Plural(lang, "server.login.wait_minutes", mins, nil)
}

// RetryAfterSeconds is the Retry-After header's value: whole seconds, at least 1.
func RetryAfterSeconds(d time.Duration) int {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		return 1
	}
	return secs
}

// Message is what to tell the caller about a failed attempt: how many tries are
// left and at which failure the lock falls — or, when this failure locked, when
// it opens.
func (o Outcome) Message(lang string) string { return o.said(lang, "server.login.failed") }

// CodeMessage is Message for an attempt whose password was right and whose
// second-factor code was not. A code works once, so a person who signs in on a
// second device within its 30 seconds gets here with the code on their screen:
// "Wrong credentials" would send them looking for a wrong password.
func (o Outcome) CodeMessage(lang string) string { return o.said(lang, "server.login.code_failed") }

func (o Outcome) said(lang, failed string) string {
	if o.Unlimited {
		return srvtext.Text(lang, failed, nil)
	}
	if o.Locked {
		return lockedText(lang, o.Scope, o.RetryAfter)
	}
	key := failed + "_remaining"
	if o.Scope == model.LoginThrottleIP {
		key = failed + "_remaining_ip"
	}
	return srvtext.Plural(lang, key, o.Remaining, srvtext.Vars{"limit": strconv.Itoa(o.Limit)})
}

// Message is what to tell a caller whose attempt was refused because a lock is
// in force, or because its turn did not come (Busy).
func (v Verdict) Message(lang string) string {
	if v.Busy {
		return srvtext.Text(lang, "server.login.busy", nil)
	}
	return lockedText(lang, v.Scope, v.RetryAfter)
}

// Countdown is the lock's sentence in lang with its `{wait}` left for the
// reader's clock: the sign-in form counts the lock down second by second
// (a sentence worded once would say "1 minute" for a whole minute), and
// fills `{wait}` with what is left - the words stay the server's (0.54 audit
// A8; the form used to keep its own copy of them).
func Countdown(lang, scope string) string {
	key := "server.login.locked"
	if scope == model.LoginThrottleIP {
		key = "server.login.locked_ip"
	}
	return srvtext.Template(lang, key)
}

func lockedText(lang, scope string, d time.Duration) string {
	key := "server.login.locked"
	if scope == model.LoginThrottleIP {
		key = "server.login.locked_ip"
	}
	return srvtext.Text(lang, key, srvtext.Vars{"wait": wait(lang, d)})
}
