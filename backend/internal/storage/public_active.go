package storage

// Pages and scripts of a public storage on the dedicated S3 address (PR #187;
// the maintainer's decision of 2026-12-17, task #506).
//
// Every object filex serves carries the inert policy when its type is one a
// browser would run as a page (httpx.ProtectServedFile): an S3 address opened
// in a browser must never become a page of filex. A public storage used as a
// site's asset origin (lesson HTML, SCORM packages, scripts embedded in
// another site) needs its pages to run, and on the dedicated S3 host
// (FILEX_S3_DOMAIN) they are not filex's pages: that host answers the S3
// gateway and nothing else. This switch lets them run there, for one public
// storage, when its administrator turns it on.
//
// ⚠⚠ It takes a protection away, so it is off unless turned on, and the form
// draws the one warning under it (SecurityOffNote). Whoever may write into the
// storage then publishes pages that run on the S3 address. When that address
// is on the same site as filex (s3.example.com beside files.example.com), such
// a page can set cookies filex receives and send requests the browser treats
// as same-site. Everywhere else the policy stays: /s3 on filex's own address,
// a private storage, and every storage with the switch off.
//
// It lives in the storage's config map beside the scan settings (scan_exclude,
// catalogue_repair), and like them it is the storage's, not the driver's: Init
// never reads it. Only the S3 gateway does, and only for a public storage.

import (
	"encoding/json"
	"fmt"
)

// PublicActiveContentKey is the config key of the switch.
const PublicActiveContentKey = "public_active_content"

// PublicActiveContentIn reports whether a storage's config turns the switch
// on: only the JSON value true does. Anything else - absent, false, a string,
// a config that does not parse - is off, so a doubtful row stays inert.
func PublicActiveContentIn(raw []byte) bool { return switchIn(raw, PublicActiveContentKey) }

// ValidatePublicActiveContent refuses a value of the switch other than true or
// false, before it is stored: "yes" or 1 would read as off, and the person who
// typed it would believe it was on.
func ValidatePublicActiveContent(cfg map[string]any) error {
	v, ok := cfg[PublicActiveContentKey]
	if !ok || v == nil {
		return nil
	}
	if _, isBool := v.(bool); !isBool {
		return fmt.Errorf("%s must be true or false", PublicActiveContentKey)
	}
	return nil
}

// WithoutPublicActiveContent returns raw without the switch, and whether it
// had one. A config without it comes back as it went in, byte for byte; one
// with it is written again without it (keys in Go's order). A config that does
// not parse comes back unchanged: the validators refuse it with their reason.
func WithoutPublicActiveContent(raw json.RawMessage) (json.RawMessage, bool) {
	return withoutKeys(raw, PublicActiveContentKey)
}

func withoutKeys(raw json.RawMessage, keys ...string) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return raw, false
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return raw, false
	}
	had := false
	for _, k := range keys {
		if _, ok := cfg[k]; ok {
			delete(cfg, k)
			had = true
		}
	}
	if !had {
		return raw, false
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		return raw, false
	}
	return out, true
}

// WithoutServingSwitches returns raw without the switches that neither the
// driver nor the scan reads: a save that changes only those must not cut a
// running scan off.
func WithoutServingSwitches(raw json.RawMessage) json.RawMessage {
	out, _ := withoutKeys(raw, PublicActiveContentKey, ProtocolVersionsKey)
	return out
}
