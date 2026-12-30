package mountctl

import (
	"crypto/sha256"
	"encoding/hex"
)

// SessionMark tells one session or API key from another without giving it
// away: `filex client logout` finds the drives that run on the session it is
// about to end by it. "" for none.
func SessionMark(token string) string {
	if token == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("filex mount session\x00" + token))
	return hex.EncodeToString(sum[:8])
}
