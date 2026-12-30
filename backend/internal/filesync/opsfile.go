package filesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/localname"
)

// ── what a person did in the window while the server was away ────────────
//
// A file added, changed or deleted here needs no record: the next pass sees
// the difference and carries it. A rename or a move does. On the disk alone it
// looks like "this one was deleted, that one is new", and the server's file
// would go to the trash with its versions, share links, tags and comments
// while the same bytes went up again under the other name. So `filex sync do`
// (localops.go) writes the INTENT down, in intents/<pair-id>.json, and the
// next pass has the server move its file before anything is compared
// (sendmoves.go).
//
// The file is written before the disk is touched and again after, and once
// more before and after the server is asked. Whatever a stop leaves behind,
// the next reader can tell how far it got (settleDisk, moveOne).

// Intent is one move or rename waiting for the server. Every path is relative
// to the pair: From and To in the server's names, FromHere and ToHere in this
// computer's (localnames.go), as the tree was when it was made. They are
// carried out in order: a later one may start from where an earlier one ends.
type Intent struct {
	Seq      int64  `json:"seq"`
	From     string `json:"from"`
	To       string `json:"to"`
	FromHere string `json:"from_here"`
	ToHere   string `json:"to_here"`
	Dir      bool   `json:"dir,omitempty"`
	State    string `json:"state"`
	// Replaces: a synced item had the new name and was deleted here first, so
	// the server's is deleted with it - if it is still the one that was synced.
	Replaces bool `json:"replaces,omitempty"`
	// ID is the server's record of the item, written down before the server is
	// asked: whatever has it afterwards is this item, whatever its name.
	ID int64 `json:"id,omitempty"`
	// Sig is what the server said of the item then.
	Sig string `json:"sig,omitempty"`
	// Inner are the items inside a moved folder that are called otherwise here
	// than on the server: path here → path there, relative to the folder.
	Inner map[string]string `json:"inner,omitempty"`
	// Here is a rename still to be made on this disk because the server
	// decided otherwise: its name was taken there, or it refused.
	Here  *hereMove `json:"here,omitempty"`
	Added time.Time `json:"added"`
	Tries int       `json:"tries,omitempty"`
	// Code says why it still waits (a Problem* code), LastErr in whose words.
	Code    string `json:"code,omitempty"`
	LastErr string `json:"last_err,omitempty"`
}

// hereMove is one rename on this disk, with the server names it pairs.
type hereMove struct {
	From, To         string // server
	FromHere, ToHere string
	Problem          *OpProblem `json:",omitempty"`
	Undo             bool       `json:",omitempty"` // of a move the server refused
}

const (
	// intentPlanned: written, the disk not known to have changed yet.
	intentPlanned = "planned"
	// intentDone: done on this disk, the server not asked yet.
	intentDone = "done"
	// intentSending: the server has been asked, or was about to be.
	intentSending = "sending"
	// intentThere: over on the server. Here is left.
	intentThere = "there"
)

// Why something done here did not end as it was meant (OpProblem.Code,
// PendingItem.Problem).
const (
	// ProblemNameTaken: the name was taken on the server; the item has the
	// next free one on both sides.
	ProblemNameTaken = "name_taken_there"
	// ProblemGone: what was renamed here had been deleted, or moved, there.
	ProblemGone = "gone_there"
	// ProblemRefused: the server did not allow it; the old name is back.
	ProblemRefused = "refused_there"
	// ProblemFolderBack: it was moved into a folder that had been deleted
	// there; the folder was made again.
	ProblemFolderBack = "folder_made_again"
	// ProblemBusy: the server has the item locked, or could not do it now.
	ProblemBusy = "busy_there"
	// ProblemInUse: a program here has the file open, so its name could not
	// be put right yet.
	ProblemInUse = "in_use"
	// ProblemBothKept: changed on both sides; Name is the server's version.
	ProblemBothKept = "both_kept"
	// ProblemCameBack: deleted here, and changed there since: it is back.
	ProblemCameBack = "came_back"
	// ProblemKeptEdit: deleted there, and changed here since: it was sent again.
	ProblemKeptEdit = "kept_edit"
	// ProblemDeleteRefused: the server did not allow the deletion: it is back.
	ProblemDeleteRefused = "delete_refused"
	// ProblemNameUndone: the name was taken on the server, and the item has its
	// old one again (Files On-Demand).
	ProblemNameUndone = "name_taken_undone"
)

// OpProblem is something a person did here that ended otherwise, kept until it
// is dismissed.
type OpProblem struct {
	Seq  int64     `json:"seq"`
	Path string    `json:"path"`           // where the item is now, in the server's names
	From string    `json:"from,omitempty"` // where it was
	Name string    `json:"name,omitempty"` // the name it was to have, or the other copy's
	Code string    `json:"code"`
	At   time.Time `json:"at"`
}

// maxProblems is how many are kept; the oldest go first.
const maxProblems = 200

// opsState is intents/<pair-id>.json.
type opsState struct {
	// Remote and Account say whose this is: pair ids are given again, and what
	// one account did must never reach another one's server.
	Remote  string `json:"remote"`
	Account string `json:"account,omitempty"`
	// Gen counts what was done here. A pass that let go of the pair's folder
	// (awayFromDisk) compares it to know that its picture is old.
	Gen      int64       `json:"gen"`
	Next     int64       `json:"next"`
	Intents  []Intent    `json:"intents,omitempty"`
	Problems []OpProblem `json:"problems,omitempty"`
	// Away: the server could not be reached since the last pass that worked.
	// What that pass settles is then said in Problems.
	Away bool `json:"away,omitempty"`
}

func (s *Store) opsPath(id string) string { return s.path("intents", id+".json") }

// loadOps reads a pair's intents. A file of another pair that had this id is
// not read. One that cannot be understood is set aside: what it held is then
// carried like a rename made in a file manager, and no file is lost by it.
func (s *Store) loadOps(p Pair) (*opsState, error) {
	fresh := &opsState{Remote: p.Remote, Account: p.Account}
	raw, err := os.ReadFile(s.opsPath(p.ID))
	if errors.Is(err, os.ErrNotExist) {
		return fresh, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read what waits to be sent: %w", err)
	}
	var st opsState
	if json.Unmarshal(raw, &st) != nil {
		if err := os.Rename(s.opsPath(p.ID), s.opsPath(p.ID)+".unreadable"); err != nil {
			return nil, fmt.Errorf("what waits to be sent cannot be read: %w", err)
		}
		return fresh, nil
	}
	if st.Remote != p.Remote || st.Account != p.Account {
		return fresh, nil
	}
	return &st, nil
}

// saveOps writes a pair's intents. ⚠ Flushed to the disk before the rename: a
// power cut must not leave the folder changed and the record of it empty.
func (s *Store) saveOps(p Pair, st *opsState) error {
	st.Remote, st.Account = p.Remote, p.Account
	if n := len(st.Problems) - maxProblems; n > 0 {
		st.Problems = append([]OpProblem(nil), st.Problems[n:]...)
	}
	raw, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		return err
	}
	dest := s.opsPath(p.ID)
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dest)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

func (st *opsState) seq() int64 {
	st.Next++
	return st.Next
}

func (st *opsState) problem(p OpProblem) {
	p.Seq = st.seq()
	st.Problems = append(st.Problems, p)
}

// NoteProblem adds p to what a person is told about the pair.
func (s *Store) NoteProblem(ctx context.Context, pair Pair, p OpProblem) error {
	release, err := s.lockWork(ctx, pair.ID, workWait)
	if err != nil {
		return err
	}
	defer release()
	st, err := s.loadOps(pair)
	if err != nil {
		return err
	}
	st.problem(p)
	return s.saveOps(pair, st)
}

// Problems are the pair's, as the list of what waits says them.
func (s *Store) Problems(p Pair) ([]PendingItem, error) {
	st, err := s.loadOps(p)
	if err != nil {
		return nil, err
	}
	return st.told(p), nil
}

func (st *opsState) told(p Pair) []PendingItem {
	var out []PendingItem
	for _, pr := range st.Problems {
		code := pr.Code
		out = append(out, PendingItem{Pair: p.ID, Path: pr.Path, From: pr.From, Name: pr.Name, Since: pr.At.UTC().Format(time.RFC3339), Problem: &code, Seq: pr.Seq})
	}
	return out
}

// WaitingMoves are the moves of the pair the server has not made yet.
func (s *Store) WaitingMoves(p Pair) ([]Intent, error) {
	st, err := s.loadOps(p)
	if err != nil {
		return nil, err
	}
	return st.Intents, nil
}

// Touches reports whether rel, here or on the server, is a place of the move
// or lies in one.
func (in Intent) Touches(rel string) bool {
	return at(rel, in.From) || at(rel, in.To) || at(rel, in.FromHere) || at(rel, in.ToHere)
}

// ── the work lock ─────────────────────────────────────────────────────────
//
// The pair lock (lock.go) says which process syncs a pair, and a watcher keeps
// it for as long as it runs, so `filex sync do` can never have it. This second,
// short one says who is working in the pair's folder at the moment: a pass
// from its local walk to its last action, or one thing a person did in the
// window. Without it a walk could miss a file that is renamed under it on both
// its names, and a missing file reads as "deleted here".
//
// A pass lets go of it while it waits for the server's listing
// (awayFromDisk): with a server that does not answer that is where it spends
// its time, and a person must not wait for it.

// workWait is how long `filex sync do` waits for a pass, and passWait how long
// a pass waits for a `do`.
var (
	workWait = 5 * time.Second
	passWait = time.Minute
)

func (s *Store) lockWork(ctx context.Context, id string, wait time.Duration) (func(), error) {
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return nil, fmt.Errorf("pair id %q cannot name a lock file", id)
	}
	file := s.path("locks", id+".work.lock")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	for end := time.Now().Add(wait); ; {
		release, _, err := HoldFile(file)
		if err == nil || !errors.Is(err, ErrPairBusy) {
			return release, err
		}
		if time.Now().After(end) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// ── paths ─────────────────────────────────────────────────────────────────

// at reports whether rel is root or below it.
func at(rel, root string) bool { return rel == root || strings.HasPrefix(rel, root+"/") }

// rebase moves rel from below from to below to; any other rel stays.
func rebase(rel, from, to string) string {
	if at(rel, from) {
		return to + rel[len(from):]
	}
	return rel
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// exactly reports whether the pair's folder has rel under this very spelling:
// on a disk that folds names, `A.txt` is not `a.txt` here.
func exactly(root, rel string) (bool, error) {
	abs, err := localPathOf(root, rel)
	if err != nil {
		return false, err
	}
	if _, err := os.Lstat(abs); err != nil {
		if errors.Is(err, os.ErrNotExist) || isMissingDir(err) {
			return false, nil
		}
		return false, err
	}
	entries, err := os.ReadDir(filepath.Dir(abs))
	if err != nil {
		return false, err
	}
	for _, d := range entries {
		if d.Name() == path.Base(rel) {
			return true, nil
		}
	}
	return false, nil
}

// nameHere is the entry of the folder dir (here) that is name to this file
// system, "" for none.
func nameHere(root, dir, name, goos string) (string, error) {
	abs := root
	if dir != "" {
		p, err := localPathOf(root, dir)
		if err != nil {
			return "", err
		}
		abs = p
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", err
	}
	want := localname.Key(name, goos)
	for _, d := range entries {
		if localname.Key(d.Name(), goos) == want {
			return d.Name(), nil
		}
	}
	return "", nil
}

// moveNames carries a pair's name pairings along with a move: every item at or
// below from is at or below to afterwards, on both sides. Saying it twice does
// no harm.
func moveNames(names map[string]string, from, to, fromHere, toHere string) map[string]string {
	out := make(map[string]string, len(names)+1)
	for r, l := range names {
		if r != from && at(r, from) && at(l, fromHere) {
			r, l = rebase(r, from, to), rebase(l, fromHere, toHere)
		} else if r == from && l == fromHere {
			continue
		}
		out[r] = l
	}
	if path.Base(to) != path.Base(toHere) {
		out[to] = toHere
	} else if out[to] != "" {
		delete(out, to)
	}
	return out
}

// moveRows carries the baseline along with a move, with what the server says
// of each item now. pre and post are the server's items below the moved one
// (its own at ""), before and after.
//
// A row whose server side was the one agreed on, before the move, is agreed on
// after it: some storages date a moved file anew. One that had changed there
// keeps its old row, so the next comparison sees the change.
func moveRows(rows Baseline, fromHere, toHere string, inner map[string]string, pre, post map[string]string) {
	moved := Baseline{}
	for rel, row := range rows {
		if at(rel, fromHere) {
			moved[rel] = row
			delete(rows, rel)
		}
	}
	if len(moved) == 0 {
		return // told twice
	}
	for rel := range rows {
		if at(rel, toHere) {
			delete(rows, rel)
		}
	}
	for rel, row := range moved {
		below := strings.TrimPrefix(rel[len(fromHere):], "/")
		there := translate(inner, below)
		was, had := pre[there]
		now, has := post[there]
		if had && has && !row.IsDir {
			switch {
			case was == row.Remote:
				row.Remote = now
			case now == row.Remote:
				row.Remote = "changed:" + row.Remote
			}
		}
		rows[rebase(rel, fromHere, toHere)] = row
	}
}
