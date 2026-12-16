// Package homename gives an account's own folder a name people read on this
// computer (GitHub #163).
//
// The server stores each account's own folder (task #400, the New accounts
// setting) under the account's uid - `<storage>/<parent>/<uid>` - and keeps
// it so: a username can change or be given to another account, and two
// tenants can hold the same one. The explorer shows the folder by a name
// people read and every request keeps the stored path; a synced copy, until
// 0.68.2, carried the uid onto the disk.
//
// The copies on this computer (the sync engine's mirror, Files On-Demand's
// placeholders) now take the owner's name instead. Nothing changes on the
// server: the local name is paired with the server's uid by the engine's own
// name layer (filesync localnames.go, names/<pair-id>.json) or by the
// placeholder's identity (ondemand), the same way a server name this computer
// cannot hold (`rapor:2024.txt`) is. The rules, in one place for both:
//
//   - The name is the one the server tells for the folder: the caller's own
//     (capabilities home_folder, named by /api/auth/me) and the folders of
//     others the caller can see (capabilities home_folders). Both are the
//     owner's label (model.PersonLabel: display name, else username, else
//     address) - the one name every filex screen gives a person, and the only
//     one the server tells about another account. A server that tells
//     nothing (older than #400's names, or no own folders at all) leaves
//     every folder under its uid, as before.
//   - Given ONCE, when the folder first comes to this computer, and kept: the
//     pairing is saved and wins over the label on every later pass. A label
//     that changes later (a new display name, a renamed account, an account
//     deleted) renames nothing here; the folder keeps the name it was given.
//   - Only for a folder new to this computer. A folder already here under its
//     uid (a mirror made before 0.68.2) stays so: renaming it on the disk
//     cannot be made safe (an open file, a crash between the folder and the
//     engine's record would read as a delete), so it is not done.
//   - Two owners with one name in a folder, or a real item of that name
//     beside it, give it a mark: `Ali (1a2b3c4d)`, the uid's first eight
//     characters. When even that is taken, the uid stays.
package homename

import (
	"strings"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/localname"
)

// Names maps the wire path (`<storage>://<rel>`) of an account's own folder
// to its owner's label. The zero value knows no folder.
type Names map[string]string

// New builds Names from what the server told: own is the caller's own folder
// (capabilities home_folder, "" when none), ownLabel the caller's label, and
// others the folders of other accounts the caller sees (capabilities
// home_folders). Empty labels are left out.
func New(own, ownLabel string, others map[string]string) Names {
	n := Names{}
	for w, l := range others {
		if k := Wire(w); k != "" && strings.TrimSpace(l) != "" {
			n[k] = strings.TrimSpace(l)
		}
	}
	if k := Wire(own); k != "" && strings.TrimSpace(ownLabel) != "" {
		n[k] = strings.TrimSpace(ownLabel)
	}
	return n
}

// Wire is the comparable form of a wire path: `<storage>://<rel>` with the
// rel's leading and trailing slashes trimmed; "" for anything else.
func Wire(remote string) string {
	i := strings.Index(remote, "://")
	if i <= 0 {
		return ""
	}
	return remote[:i] + "://" + strings.Trim(remote[i+3:], "/")
}

// Label is the owner's label of the own folder at the wire path remote, ""
// when it is not one the server named.
func (n Names) Label(remote string) string {
	if len(n) == 0 {
		return ""
	}
	return n[Wire(remote)]
}

// Local is the name an own folder labelled label is given on goos: the label
// made a name goos holds (a separator or a control character becomes `_`,
// then Windows' rules and the length limit). "" when nothing readable is left.
func Local(label, goos string) string {
	l := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || leafname.IsControl(r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(label))
	if l == "" {
		return ""
	}
	l = localname.Alias(l, goos)
	if leafname.Check(l) != nil || localname.Problem(l, goos) != "" {
		return ""
	}
	return l
}

// Marked is Local with the first eight characters of the uid in brackets,
// the name for one of two owners with one name in a folder ("" when Local is).
func Marked(label, uid, goos string) string {
	l := Local(label, goos)
	if l == "" {
		return ""
	}
	mark := uid
	if len(mark) > 8 {
		mark = mark[:8]
	}
	m := localname.Safe(localname.Tailed(l, " ("+mark+")", goos), goos)
	if leafname.Check(m) != nil || localname.Problem(m, goos) != "" {
		return ""
	}
	return m
}

// Choose is THE choice of the local name of an own folder new to a place on
// this computer: the sync engine's mirror (filesync localnames.go), a Files
// On-Demand folder (ondemand provider.go) and a mirror of its own, made by
// keeping the folder itself (Names.Keep). "" keeps the uid.
//
// The owner's name, unless another own folder beside it wants the same name
// (shared) or free refuses it; then that name marked with the uid's first
// eight characters, unless free refuses that too. free is the caller's
// judgement of a candidate in its place: no server item has or will want it,
// and it is free there or held by a folder this folder may take over (a
// folder left by an earlier pairing of it, which is compared, not copied).
func Choose(label, uid, goos string, shared bool, free func(string) bool) string {
	if n := Local(label, goos); n != "" && !shared && free(n) {
		return n
	}
	if n := Marked(label, uid, goos); n != "" && free(n) {
		return n
	}
	return ""
}

// IsUID reports whether name has the shape of an account's uid (a UUID:
// 8-4-4-4-12 hexadecimal digits), the name an own folder is stored under.
func IsUID(name string) bool {
	if len(name) != 36 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}
