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

// chrootOf reports the caller's chroot root when it applies to the bucket the
// request addresses, or nil. A confinement on another bucket does not bear on
// this one — the ordinary filter still does, unchanged.
func chrootOf(p *protocolauth.Principal, bucket string) *confine.Root {
	c := p.Confine
	if c == nil || !c.Chroot || c.Rel == "" || c.Adapter != bucket {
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
