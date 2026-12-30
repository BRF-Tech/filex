package filesync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/regfile"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// LocalOp is one thing a person does in the window while the server is away
// (`filex sync do`). Paths are relative to the pair, in the server's names:
// what the window shows.
type LocalOp struct {
	// Op is "mkdir", "add", "move", "remove" or "dismiss".
	Op string `json:"op"`
	// Path is the item; for mkdir and add, the one to be made.
	Path string `json:"path"`
	// To is where a move ends, name included.
	To string `json:"to,omitempty"`
	// Local is the file or folder of this computer that add copies in.
	Local string `json:"local,omitempty"`
	// Free lets add take the next free name instead of refusing a taken one.
	Free bool `json:"free,omitempty"`
	// Seq is the problem to dismiss; 0 = all of the pair's.
	Seq int64 `json:"seq,omitempty"`
}

// LocalOpDone is what a LocalOp did.
type LocalOpDone struct {
	// Path is where the item is now, in the server's names.
	Path string `json:"path,omitempty"`
	// Local is the item on this disk. For "remove" it is what the caller is to
	// put into the computer's trash: that is a matter of the desktop, and
	// nothing was changed here.
	Local string `json:"local,omitempty"`
}

// The codes a LocalOp is refused with.
const (
	OpNameTaken   = "name_taken"
	OpNameInvalid = "name_invalid"
	OpNotHere     = "not_here"
	OpEncrypted   = "encrypted"
	OpReadOnly    = "read_only"
	OpOutsidePair = "outside_pair"
	OpSyncRunning = "sync_running"
	OpDiskFull    = "disk_full"
	OpInUse       = "in_use"
	OpRefused     = "server_refused"
	OpFailed      = "failed"
)

// LocalOpError is a LocalOp that was not done. Nothing was changed.
type LocalOpError struct {
	Code string
	Err  error
}

func (e *LocalOpError) Error() string {
	if e.Err == nil {
		return e.Code
	}
	return e.Code + ": " + e.Err.Error()
}
func (e *LocalOpError) Unwrap() error { return e.Err }

func refuse(code string, format string, a ...any) error {
	return &LocalOpError{Code: code, Err: fmt.Errorf(format, a...)}
}

// diskErr gives an error of this disk its code.
func diskErr(err error) error {
	var known *LocalOpError
	switch {
	case err == nil, errors.As(err, &known):
		return err
	case isDiskFull(err):
		return &LocalOpError{Code: OpDiskFull, Err: err}
	case isInUse(err):
		return &LocalOpError{Code: OpInUse, Err: err}
	case isNameTooLong(err):
		return &LocalOpError{Code: OpNameInvalid, Err: err}
	}
	return &LocalOpError{Code: OpFailed, Err: err}
}

// opStep is a test hook, run at the points a stop can fall between.
var opStep = func(string) {}

type localOps struct {
	s     *Store
	p     Pair
	goos  string
	names *nameMap
	st    *opsState
}

// Do carries out op in p's folder and writes down what the server is to be
// told. goos "" is this computer.
func (s *Store) Do(ctx context.Context, p Pair, op LocalOp, goos string) (LocalOpDone, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	o := &localOps{s: s, p: p, goos: goos}
	if err := checkPlace(p); err != nil {
		return LocalOpDone{}, diskErr(err)
	}
	if p.OnDemand {
		// ⚠ That folder holds one folder per storage. What is put beside them
		// never reaches the server.
		storage, _, _ := strings.Cut(p.Remote, "://")
		o.p.Local = filepath.Join(p.Local, localname.Safe(storage, goos))
	}
	if s.LoadAccess(p.ID).Refused {
		return LocalOpDone{}, refuse(OpRefused, "the server refused this folder")
	}
	if op.Op == "add" {
		// The copy is made before the pair is held: it takes as long as it takes.
		tmp, err := o.stage(ctx, op.Local)
		if err != nil {
			return LocalOpDone{}, diskErr(err)
		}
		defer os.RemoveAll(tmp)
		op.Local = tmp
	}
	release, err := o.hold(ctx)
	if err != nil {
		return LocalOpDone{}, err
	}
	defer release()
	done, err := o.do(op)
	return done, diskErr(err)
}

func (o *localOps) hold(ctx context.Context) (func(), error) {
	// ⚠ A filex older than this one holds the pair and knows nothing of the
	// work lock: it would walk the folder while a file is renamed in it.
	if lk, err := o.s.LockPair(o.p.ID); err == nil {
		lk.Release()
	} else {
		var busy *BusyError
		if !errors.As(err, &busy) {
			return nil, diskErr(err)
		}
		if !busy.Holder.Shares && !o.p.OnDemand {
			return nil, refuse(OpSyncRunning, "an older filex is syncing this folder")
		}
	}
	release, err := o.s.lockWork(ctx, o.p.ID, workWait)
	if errors.Is(err, ErrPairBusy) {
		return nil, refuse(OpSyncRunning, "the folder is being synced right now")
	}
	if err != nil {
		return nil, diskErr(err)
	}
	if o.st, err = o.s.loadOps(o.p); err == nil {
		err = o.s.settleDisk(o.p, o.st)
	}
	if err != nil {
		release()
		return nil, diskErr(err)
	}
	saved, _ := o.s.LoadNames(o.p.ID)
	o.names = newNameMap(saved)
	return release, nil
}

func (o *localOps) do(op LocalOp) (LocalOpDone, error) {
	if op.Op == "dismiss" {
		kept := o.st.Problems[:0]
		for _, p := range o.st.Problems {
			if op.Seq != 0 && p.Seq != op.Seq {
				kept = append(kept, p)
			}
		}
		o.st.Problems = kept
		return LocalOpDone{}, o.s.saveOps(o.p, o.st)
	}
	if o.p.File {
		if op.Op != "remove" || op.Path != "" {
			return LocalOpDone{}, refuse(OpOutsidePair, "only this one file is kept here")
		}
		if _, err := os.Lstat(o.p.Local); err != nil {
			return LocalOpDone{}, &LocalOpError{Code: OpNotHere, Err: err}
		}
		return LocalOpDone{Local: o.p.Local}, nil
	}
	if !cleanRel(op.Path) {
		return LocalOpDone{}, refuse(OpOutsidePair, "%q is not in the folder", op.Path)
	}
	switch op.Op {
	case "mkdir":
		dest, err := o.target(op.Path, false, "")
		if err != nil {
			return LocalOpDone{}, err
		}
		abs, err := localPathOf(o.p.Local, dest.here)
		if err != nil {
			return LocalOpDone{}, err
		}
		return LocalOpDone{Path: dest.there, Local: abs}, os.Mkdir(abs, 0o755)
	case "add":
		dest, err := o.target(op.Path, op.Free, "")
		if err != nil {
			return LocalOpDone{}, err
		}
		abs, err := localPathOf(o.p.Local, dest.here)
		if err != nil {
			return LocalOpDone{}, err
		}
		return LocalOpDone{Path: dest.there, Local: abs}, os.Rename(op.Local, abs)
	case "move":
		return o.move(op)
	case "remove":
		item, _, err := o.item(op.Path)
		if err != nil {
			return LocalOpDone{}, err
		}
		abs, err := localPathOf(o.p.Local, item)
		return LocalOpDone{Path: op.Path, Local: abs}, err
	}
	return LocalOpDone{}, refuse(OpFailed, "unknown operation %q", op.Op)
}

func cleanRel(rel string) bool {
	if rel == "" {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// item finds the item there (server name) on this disk and refuses what must
// not be touched without the server: a name without its content, anything
// encrypted, a folder that is only read.
func (o *localOps) item(there string) (string, os.FileInfo, error) {
	here := translate(o.names.toLocal, there)
	ok, err := exactly(o.p.Local, here)
	if err != nil {
		return "", nil, err
	}
	if !ok || IgnoredName(path.Base(here)) {
		return "", nil, refuse(OpNotHere, "%s is not on this computer", there)
	}
	abs, err := localPathOf(o.p.Local, here)
	if err != nil {
		return "", nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() && !o.p.OnDemand {
		return "", nil, refuse(OpNotHere, "%s is not a file sync carries", there)
	}
	if o.p.OnDemand && !info.IsDir() && nameOnly(info) {
		return "", nil, refuse(OpNotHere, "only the name of %s is on this computer", there)
	}
	if err := o.open(parentDir(there), parentDir(here)); err != nil {
		return "", nil, err
	}
	if isKeyFile(here) {
		return "", nil, refuse(OpEncrypted, "%s is the key of an encrypted folder", there)
	}
	// ⚠ Not walked in a Files On-Demand folder: that asks the server for every
	// folder not opened yet. Encrypted folders are not shown in one.
	if info.IsDir() && !o.p.OnDemand {
		sealed, err := holdsKey(abs)
		if err != nil {
			return "", nil, err
		}
		if sealed || o.sealedBefore(here) {
			return "", nil, refuse(OpEncrypted, "%s is encrypted, or holds an encrypted folder", there)
		}
	}
	return here, info, nil
}

// open refuses a folder nothing may be done in without the server.
func (o *localOps) open(there, here string) error {
	for p := here; ; p = parentDir(p) {
		abs := o.p.Local
		if p != "" {
			a, err := localPathOf(o.p.Local, p)
			if err != nil {
				return err
			}
			abs = a
		}
		if _, err := os.Lstat(filepath.Join(abs, syspath.E2EKeyFile)); err == nil {
			return refuse(OpEncrypted, "%s is in an encrypted folder", there)
		}
		if p == "" {
			break
		}
	}
	if o.sealedAbove(here) {
		return refuse(OpEncrypted, "%s is in an encrypted folder", there)
	}
	if !o.s.LoadAccess(o.p.ID).CanWrite(there) {
		return refuse(OpReadOnly, "%s may only be read", there)
	}
	return nil
}

// sealedAbove and sealedBefore ask the last agreed state as well: a key file
// deleted here does not make its folder an ordinary one.
func (o *localOps) sealedAbove(here string) bool {
	base := o.rows()
	for p := here; ; p = parentDir(p) {
		if _, ok := base[joinRel(p, syspath.E2EKeyFile)]; ok {
			return true
		}
		if p == "" {
			return false
		}
	}
}

func (o *localOps) sealedBefore(here string) bool {
	for rel := range o.rows() {
		if at(rel, here) && isKeyFile(rel) {
			return true
		}
	}
	return false
}

func holdsKey(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && isKeyFile(d.Name()) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found, err
}

type spot struct{ there, here string }

// target is where a new item called there (server name) goes. self, when
// given, is the item being moved: its own name is not taken by itself.
func (o *localOps) target(there string, free bool, self string) (spot, error) {
	if !cleanRel(there) {
		return spot{}, refuse(OpOutsidePair, "%q is not in the folder", there)
	}
	dir, name := parentDir(there), path.Base(there)
	hereDir := translate(o.names.toLocal, dir)
	if dir != "" {
		ok, err := exactly(o.p.Local, hereDir)
		if err != nil {
			return spot{}, err
		}
		if !ok {
			return spot{}, refuse(OpNotHere, "the folder %s is not on this computer", dir)
		}
	}
	if err := o.open(dir, hereDir); err != nil {
		return spot{}, err
	}
	hereName := name
	if self != "" && name == path.Base(o.names.remoteRel(self)) {
		hereName = path.Base(self) // moved, not renamed: the name it has here
	} else if localname.Problem(name, o.goos) != "" {
		return spot{}, refuse(OpNameInvalid, "this computer has no file called %q", name)
	}
	if err := leafname.Check(name); err != nil {
		return spot{}, &LocalOpError{Code: OpNameInvalid, Err: err}
	}
	if IgnoredName(name) || isKeyFile(name) {
		return spot{}, refuse(OpNameInvalid, "%q is a name of filex's own or the system's", name)
	}
	for n := 1; n <= maxSideNames; n++ {
		t, h := name, hereName
		if n > 1 {
			t = localname.Numbered(name, n, o.goos)
			h = t
		}
		got, err := nameHere(o.p.Local, hereDir, h, o.goos)
		if err != nil {
			return spot{}, err
		}
		_, paired := o.names.toLocal[joinRel(dir, t)]
		if (got == "" || joinRel(hereDir, got) == self) && (!paired || joinRel(dir, t) == o.names.remoteRel(self)) {
			return spot{there: joinRel(dir, t), here: joinRel(hereDir, h)}, nil
		}
		if !free {
			break
		}
	}
	return spot{}, refuse(OpNameTaken, "%s is taken", there)
}

// rows is the last agreed state as the moves not sent yet leave it.
func (o *localOps) rows() Baseline {
	base, _, err := o.s.LoadBaseline(o.p.ID)
	if err != nil {
		return Baseline{}
	}
	return afterMoves(base, o.st.Intents)
}

func afterMoves(base Baseline, intents []Intent) Baseline {
	for _, in := range intents {
		moveRows(base, in.FromHere, in.ToHere, nil, nil, nil)
	}
	return base
}

func (o *localOps) move(op LocalOp) (LocalOpDone, error) {
	from, info, err := o.item(op.Path)
	if err != nil {
		return LocalOpDone{}, err
	}
	if !cleanRel(op.To) {
		return LocalOpDone{}, refuse(OpOutsidePair, "%q is not in the folder", op.To)
	}
	fromAbs, err := localPathOf(o.p.Local, from)
	if err != nil {
		return LocalOpDone{}, err
	}
	if op.To == op.Path {
		return LocalOpDone{Path: op.Path, Local: fromAbs}, nil
	}
	if at(op.To, op.Path) {
		return LocalOpDone{}, refuse(OpNameInvalid, "a folder cannot be moved into itself")
	}
	for _, in := range o.st.Intents {
		if in.Here != nil && (at(from, in.Here.FromHere) || at(in.Here.FromHere, from)) {
			return LocalOpDone{}, refuse(OpInUse, "%s is still to get the name the server gave it", op.Path)
		}
	}
	to, err := o.target(op.To, false, from)
	if err != nil {
		return LocalOpDone{}, err
	}
	toAbs, err := localPathOf(o.p.Local, to.here)
	if err != nil {
		return LocalOpDone{}, err
	}
	done := LocalOpDone{Path: to.there, Local: toAbs}
	if o.p.OnDemand {
		// Windows tells the running filex of the rename, which queues it
		// (ondemand.Provider.Renamed). With nobody to tell, it would be lost.
		lk, err := o.s.LockPair(o.p.ID)
		if err == nil {
			lk.Release()
			return LocalOpDone{}, refuse(OpFailed, "the folder is not connected: filex is not running for it")
		}
		return done, os.Rename(fromAbs, toAbs)
	}

	rows := o.rows()
	known, replaces := false, false
	for rel := range rows {
		known = known || at(rel, from)
		replaces = replaces || at(rel, to.here) && !at(rel, from)
	}
	in := Intent{Seq: o.st.seq(), From: op.Path, To: to.there, FromHere: from, ToHere: to.here,
		Dir: info.IsDir(), State: intentPlanned, Replaces: replaces, Added: time.Now().UTC().Truncate(time.Millisecond),
		Inner: innerNames(o.names, op.Path, from)}
	before := append([]Intent(nil), o.st.Intents...)
	o.st.Gen++
	// Written even when the server knows nothing of the item: the pairings of
	// its names (names/<pair-id>.json) have to follow it either way.
	o.st.Intents = append(o.st.Intents, in)
	opStep("before intent")
	if err := o.s.saveOps(o.p, o.st); err != nil {
		return LocalOpDone{}, err
	}
	opStep("before disk")
	if err := os.Rename(fromAbs, toAbs); err != nil {
		o.st.Intents = before
		if serr := o.s.saveOps(o.p, o.st); serr != nil {
			err = errors.Join(err, serr)
		}
		return LocalOpDone{}, err
	}
	opStep("after disk")
	if !known {
		if err := o.s.moveNames(o.p.ID, in); err != nil {
			return LocalOpDone{}, err
		}
		o.st.Intents = before
		return done, o.s.saveOps(o.p, o.st)
	}
	return done, o.s.settleDisk(o.p, o.st)
}

func innerNames(nm *nameMap, there, here string) map[string]string {
	var out map[string]string
	for l, r := range nm.toRemote {
		if l != here && at(l, here) && at(r, there) {
			if out == nil {
				out = map[string]string{}
			}
			out[l[len(here)+1:]] = r[len(there)+1:]
		}
	}
	return out
}

func (s *Store) moveNames(pairID string, in Intent) error {
	names, err := s.LoadNames(pairID)
	if err != nil {
		return err
	}
	if len(names) == 0 && path.Base(in.To) == path.Base(in.ToHere) {
		return nil
	}
	return s.SaveNames(pairID, moveNames(names, in.From, in.To, in.FromHere, in.ToHere))
}

// settleDisk finishes what a stop left between the record and the disk. The
// caller holds the work lock.
//
// A planned move whose new name is on the disk was made; one whose new name is
// not was never made, and is forgotten. Two moves in a row of one item are one.
//
// A name the server decided on is given here as soon as it can be: a file a
// program has open keeps the old one until it is closed.
func (s *Store) settleDisk(p Pair, st *opsState) error {
	if len(st.Intents) == 0 {
		return nil
	}
	if _, err := os.Lstat(p.Local); err != nil {
		return nil // a drive that is not plugged in says nothing about them
	}
	changed := false
	kept := st.Intents[:0:0]
	for _, in := range st.Intents {
		if in.State == intentPlanned {
			changed = true
			made, err := exactly(p.Local, in.ToHere)
			if err != nil {
				return err
			}
			if !made {
				continue
			}
			if err := s.moveNames(p.ID, in); err != nil {
				return err
			}
			opStep("before done")
			in.State = intentDone
		}
		if in.Here != nil && s.moveHere(p, *in.Here) == nil {
			changed = true
			if in.Here.Problem != nil {
				st.problem(*in.Here.Problem)
			}
			in.Here = nil
			if in.State == intentThere {
				continue
			}
		}
		if n := len(kept) - 1; n >= 0 && in.State == intentDone && kept[n].State == intentDone &&
			kept[n].Here == nil && in.Here == nil && kept[n].To == in.From && kept[n].ToHere == in.FromHere {
			changed = true
			one := kept[n]
			one.To, one.ToHere, one.Replaces, one.Inner = in.To, in.ToHere, in.Replaces, in.Inner
			kept = kept[:n]
			if one.From != one.To {
				kept = append(kept, one)
			}
			continue
		}
		kept = append(kept, in)
	}
	st.Intents = kept
	if !changed {
		return nil
	}
	return s.saveOps(p, st)
}

// stage copies src (a file or a folder of this computer) to a name beside the
// pair's own files that no pass looks at, so that it appears whole or not at all.
func (o *localOps) stage(ctx context.Context, src string) (string, error) {
	if !filepath.IsAbs(src) {
		return "", refuse(OpFailed, "%q is not a full path", src)
	}
	info, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if info.IsDir() && within(o.p.Local, src) {
		return "", refuse(OpNameInvalid, "a folder cannot be copied into itself")
	}
	if !info.IsDir() {
		f, err := os.CreateTemp(o.p.Local, ".filex-part-*")
		if err != nil {
			return "", err
		}
		f.Close()
		if err := copyFile(ctx, src, f.Name(), info); err != nil {
			os.Remove(f.Name())
			return "", err
		}
		return f.Name(), nil
	}
	tmp, err := os.MkdirTemp(o.p.Local, ".filex-part-*")
	if err != nil {
		return "", err
	}
	_ = os.Chmod(tmp, 0o755)
	err = filepath.WalkDir(src, func(at string, d fs.DirEntry, err error) error {
		if err != nil || at == src {
			return err
		}
		if isKeyFile(d.Name()) {
			return refuse(OpEncrypted, "%s is an encrypted folder", filepath.Dir(at))
		}
		if at == tmp || IgnoredName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, at)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Mkdir(filepath.Join(tmp, rel), 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil // links and devices are not synced either
		}
		return copyFile(ctx, at, filepath.Join(tmp, rel), info)
	})
	if err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return tmp, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func copyFile(ctx context.Context, src, dest string, info os.FileInfo) error {
	in, err := regfile.OpenShared(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, ctxReader{ctx, in})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	_ = os.Chmod(dest, 0o644)
	return os.Chtimes(dest, info.ModTime(), info.ModTime())
}

// ── what waits ────────────────────────────────────────────────────────────

// PendingItem is one thing done here the server does not have yet, or, with
// Problem and Seq, one that ended otherwise than it was meant.
type PendingItem struct {
	Pair string `json:"pair"`
	Path string `json:"path"` // server name, relative to the pair
	// Kind is "new", "changed", "move" or "remove"; "" for a problem that is
	// over.
	Kind string `json:"kind,omitempty"`
	From string `json:"from,omitempty"`
	Name string `json:"name,omitempty"`
	Dir  bool   `json:"dir,omitempty"`
	// Since is RFC 3339, "" when nobody knows.
	Since string `json:"since,omitempty"`
	// Problem is a Problem* code, nil for none.
	Problem *string `json:"problem"`
	// Seq names the problem for "dismiss".
	Seq int64 `json:"seq,omitempty"`
}

// Pending lists what waits in one pair, asking nobody but this disk. A pair
// whose first sync has not ended has no list: everything in it would be on it.
func (s *Store) Pending(ctx context.Context, p Pair, goos string) ([]PendingItem, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if p.OnDemand {
		return nil, nil // the caller has its queue (ondemand.OpenQueue)
	}
	base, had, err := s.LoadBaseline(p.ID)
	if err != nil || !had {
		return nil, err
	}
	// Read as it is while a pass works: the list is asked for again after it.
	release, lerr := s.lockWork(ctx, p.ID, 300*time.Millisecond)
	if lerr != nil && !errors.Is(lerr, ErrPairBusy) {
		return nil, lerr
	}
	st, err := s.loadOps(p)
	if lerr == nil {
		defer release()
		if err == nil && !p.File {
			err = s.settleDisk(p, st)
		}
	}
	if err != nil {
		return nil, err
	}
	saved, _ := s.LoadNames(p.ID)
	names := newNameMap(saved)
	out := st.told(p)
	stamp := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	moved := map[string]int{}
	for i, in := range st.Intents {
		it := PendingItem{Pair: p.ID, Path: in.To, Kind: "move", From: in.From, Dir: in.Dir, Since: stamp(in.Added)}
		for _, later := range st.Intents[i+1:] {
			it.Path = rebase(it.Path, later.From, later.To)
		}
		if in.Code != "" {
			code := in.Code
			it.Problem = &code
		}
		// Moved twice is one line: from where it was to where it is.
		if at, seen := moved[it.Path]; seen {
			if out[at].Problem == nil {
				out[at].Problem = it.Problem
			}
			continue
		}
		moved[it.Path] = len(out)
		out = append(out, it)
	}

	local := Snapshot{}
	if p.File {
		base = Baseline{path.Base(filepath.ToSlash(p.Local)): base[path.Base(filepath.ToSlash(p.Local))]}
		if info, err := os.Lstat(p.Local); err == nil && info.Mode().IsRegular() {
			n := filepath.Base(p.Local)
			local[n] = Node{Rel: n, Size: info.Size(), ModMillis: info.ModTime().UnixMilli()}
		}
	} else {
		if _, err := os.Lstat(p.Local); err != nil {
			return out, nil // guardMissingMirror's to say
		}
		if local, _, err = WalkLocal(p.Local); err != nil {
			return nil, err
		}
	}
	into := map[string]bool{}
	for _, in := range st.Intents {
		for d := parentDir(in.ToHere); d != ""; d = parentDir(d) {
			into[d] = true
		}
	}
	return append(out, unsent(p, afterMoves(base, st.Intents), local, names, into)...), nil
}

// unsent is what a pass would carry to the server, by this side alone. inside
// are the folders that something already listed is in.
func unsent(p Pair, base Baseline, local Snapshot, names *nameMap, inside map[string]bool) []PendingItem {
	there := func(rel string) string {
		if p.File {
			return ""
		}
		return names.remoteRel(rel)
	}
	var out []PendingItem
	add := func(it PendingItem, rel string) {
		it.Pair, it.Path = p.ID, there(rel)
		out = append(out, it)
		for d := parentDir(rel); d != ""; d = parentDir(d) {
			inside[d] = true
		}
	}
	var dirs, gone []string
	for rel, n := range local {
		row, known := base[rel]
		switch {
		case n.IsDir:
			if !known {
				dirs = append(dirs, rel)
			}
		case !known || row.IsDir:
			add(PendingItem{Kind: "new", Since: time.UnixMilli(n.ModMillis).UTC().Format(time.RFC3339)}, rel)
		case row.Local != n.Signature():
			add(PendingItem{Kind: "changed", Since: time.UnixMilli(n.ModMillis).UTC().Format(time.RFC3339)}, rel)
		}
	}
	// A new folder is said by what is in it, an empty one by itself.
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, rel := range dirs {
		if !inside[rel] {
			add(PendingItem{Kind: "new", Dir: true}, rel)
		}
	}
	// A deleted folder is said once, not with everything that was in it.
	for rel := range base {
		if _, here := local[rel]; !here {
			gone = append(gone, rel)
		}
	}
	sort.Strings(gone)
	for _, rel := range gone {
		if up := parentDir(rel); up != "" {
			_, hereUp := local[up]
			_, knownUp := base[up]
			if !hereUp && knownUp {
				continue
			}
		}
		add(PendingItem{Kind: "remove", Dir: base[rel].IsDir}, rel)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
