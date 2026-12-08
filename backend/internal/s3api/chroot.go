package s3api

import (
	"strings"

	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
)

// Chroot confinement: a key minted with chroot=true is rooted at its prefix,
// mount-style. The client addresses objects relative to the root — writing
// `a/b.bin` lands it at `<root>/a/b.bin` in the storage — and never sees the
// prefix in anything the endpoint answers. This is what lets an application
// that treats its bucket as its whole namespace live one-prefix-per-tenant
// inside a shared bucket, unchanged.
//
// The translation is safe by construction: chrootJoin is concatenation, never
// path cleaning, so a `..` or empty segment the client wrote survives in the
// joined key and the endpoint's ordinary validation refuses it before use
// (names.go). The ordinary confinement filter, still in force downstream,
// agrees with every key the translation produces.

// chrootOf reports the caller's chroot root, or nil when the key has none.
//
// ⚠ It does not compare the bucket the request names with the key's. A
// confined key reaches no bucket but its own (visible, resolveBucket: every
// other answers NoSuchBucket), so any bucket it can reach IS the one it is
// rooted in - however the request spells it. It used to compare the spelling
// with the key's bucket NAME, and storageref.Resolve also takes a storage's
// uid: `PUT /<uid>/a.txt` skipped the join and was served as a filter key, so
// the same key wrote `a.txt` at the root's own level under one spelling and
// `<root>/a.txt` under the other, and a client that knew the folder could
// address it by its full path (task #423, review of PR #156).
func chrootOf(p *protocolauth.Principal) *confine.Root {
	if p == nil {
		return nil
	}
	c := p.Confine
	if c == nil || !c.Chroot || c.Rel == "" {
		return nil
	}
	return c
}

// chrootJoin maps a client key onto the storage key it names. The empty key
// is the root itself — bucket-level operations answer it untouched upstream.
func chrootJoin(c *confine.Root, key string) string {
	if key == "" {
		return c.Rel
	}
	return c.Rel + "/" + key
}

// chrootStrip maps a storage key back to what the client calls it. Anything
// not under the root cannot have come from this caller's listing — but rather
// than assume, answer it stripped only when it is genuinely inside.
func chrootStrip(c *confine.Root, key string) string {
	if key == c.Rel {
		return ""
	}
	if rest, ok := strings.CutPrefix(key, c.Rel+"/"); ok {
		return rest
	}
	return key
}
