package filesync

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/brf-tech/filex/backend/internal/readableplace"
)

// checkPlace refuses a pair whose folder is on a drive of filex or in an open
// vault, or has one inside it (readableplace): syncing it would put what an
// encrypted folder holds on the server as plain text.
//
// ⚠ Asked when a pair is made or moved, when a pass starts, and again before
// each plan is carried out: a drive can be attached over or into a folder at
// any time. A refused pass reads, writes and records nothing, so what the
// drive hid is not taken for deleted.
//
// A variable for the tests; CheckPlace is it for other packages.
var checkPlace = func(p Pair) error {
	allowed := strings.Fields(p.Allowed)
	if p.File {
		return readableplace.CheckFile(p.Local, allowed...)
	}
	return readableplace.Check(p.Local, allowed...)
}

// CheckPlace is nil, or the *readableplace.Error a pass of p would end with.
func CheckPlace(p Pair) error { return checkPlace(p) }

// NotFilex is p with the person's word that its folder is on no filex drive
// and in no open vault: a Samba or WebDAV share of this computer, or a place
// the system does not describe. The word holds for this folder and for what is
// attached there now (Pair.Allowed).
//
// ⚠ What is known to be filex's is refused all the same.
func NotFilex(p Pair) (Pair, error) {
	abs, err := filepath.Abs(p.Local)
	if err != nil {
		return p, err
	}
	p.Local, p.Allowed = abs, ""
	for {
		err := checkPlace(p)
		var e *readableplace.Error
		if err == nil || !errors.As(err, &e) || e.Certain() || e.Key == "" || strings.Contains(p.Allowed, e.Key) {
			return p, err
		}
		p.Allowed = strings.TrimSpace(p.Allowed + " " + e.Key)
	}
}

// AllowPlace is NotFilex for a pair that is there.
func (s *Store) AllowPlace(id string) (Pair, error) {
	pairs, err := s.LoadPairs()
	if err != nil {
		return Pair{}, err
	}
	for i := range pairs {
		if pairs[i].ID != id {
			continue
		}
		p, err := NotFilex(pairs[i])
		if err != nil {
			return Pair{}, err
		}
		pairs[i] = p
		return p, s.SavePairs(pairs)
	}
	return Pair{}, fmt.Errorf("no such pair: %s", id)
}
