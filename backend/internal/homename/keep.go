package homename

import (
	"strings"

	"github.com/brf-tech/filex/backend/internal/localname"
)

// Keep chooses the leaf of a mirror of its own for the own folder at remote
// (the desktop's Keep on this computer on the folder itself): Choose, with
// shared meaning another own folder in the same server folder wants the same
// name. free is the caller's judgement of a leaf beside the mirror (Choose).
// An empty answer keeps the uid.
func (n Names) Keep(remote, goos string, free func(string) bool) string {
	wire := Wire(remote)
	i := strings.LastIndexByte(wire, '/') + 1
	uid, label := wire[i:], n.Label(wire)
	if !IsUID(uid) || label == "" {
		return ""
	}
	key := func(s string) string { return localname.Key(s, goos) }
	name := key(Local(label, goos))
	shared := false
	for other, owner := range n {
		leaf, sibling := strings.CutPrefix(other, wire[:i])
		if sibling && other != wire && IsUID(leaf) && key(Local(owner, goos)) == name {
			shared = true
			break
		}
	}
	return Choose(label, uid, goos, shared, free)
}
