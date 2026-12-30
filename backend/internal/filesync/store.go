package filesync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LegacyTrashDays is how long the LOCAL SYNC TRASH an older filex left behind
// keeps what it holds before the engine sweeps it (SweepLegacyTrash).
//
// ⚠⚠ Since 0.57 (task #259) sync keeps no local trash. A file deleted on the
// server is deleted here directly: the copy that matters is the one in the
// SERVER's trash, where every deletion lands and from where it is restored
// (a file deleted here goes to the server's trash the same way). The local
// trash was a second copy of every deleted file, moved out of the sync folder
// into a hidden folder in the person's profile - copied and removed when the
// sync folder was on another drive - and that is the behaviour an
// antivirus's ransomware heuristics are written to catch: Bitdefender
// stopped filex.exe in the middle of a sync and quarantined the user's files
// (a folder deleted on the server, the deletion reaching a Windows client).
// What an older version already put there keeps the promise it was put there
// under - 30 days - and is then swept like before.
const LegacyTrashDays = 30

// Store holds the on-disk state for every pair: the baseline that makes change
// detection possible, and the hold that waits for a person's decision.
//
// Layout under Dir:
//
//	pairs.json                     the configured pairs
//	baseline/<pair-id>.json        last agreed state
//	held/<pair-id>.json            a hold: local items kept for a decision (hold.go)
//	trash/<pair-id>/<stamp>/...    an older filex's local trash, swept after LegacyTrashDays
type Store struct{ Dir string }

// DefaultStoreDir is $FILEX_SYNC_DIR when set, otherwise ~/.filex/sync (beside
// the CLI's own config, which honours $FILEX_CLI_CONFIG the same way).
//
// ⚠ The override is not a convenience. This directory holds the pairs and the
// per-pair baselines (and, from an older filex, a local trash with real copies
// of deleted files). The desktop app's PORTABLE build runs from a USB stick on
// a machine that is not the user's, and everything it keeps has to live in its
// own folder so that deleting that folder leaves nothing behind. Without this,
// a portable copy would seed somebody else's home directory with another
// person's state.
func DefaultStoreDir() (string, error) {
	if dir := os.Getenv("FILEX_SYNC_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".filex", "sync"), nil
}

func (s *Store) path(parts ...string) string {
	return filepath.Join(append([]string{s.Dir}, parts...)...)
}

// ─────────────────────────── pairs ───────────────────────────

// LoadPairs reads the configured folder pairs. A missing file is not an error:
// it means nothing has been paired yet.
func (s *Store) LoadPairs() ([]Pair, error) {
	raw, err := os.ReadFile(s.path("pairs.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pairs []Pair
	if err := json.Unmarshal(raw, &pairs); err != nil {
		return nil, fmt.Errorf("read pairs.json: %w", err)
	}
	// The hold is folded in from its own file (see holdFile); what pairs.json
	// says about it is ignored. An unreadable hold file reads as holding.
	for i := range pairs {
		h, err := s.loadHold(pairs[i].ID)
		pairs[i].HoldNew = h.Holding || err != nil
		pairs[i].Held = len(h.Items)
	}
	return pairs, nil
}

func (s *Store) SavePairs(pairs []Pair) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	// Never the hold: it lives in held/<pair-id>.json (see holdFile).
	out := make([]Pair, len(pairs))
	for i, p := range pairs {
		p.HoldNew, p.Held = false, 0
		out[i] = p
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path("pairs.json"), raw)
}

// AddPair validates and stores a new mapping.
//
// ⚠ Overlapping local roots are refused. Two pairs sharing a directory each
// see the other's writes as user edits and push them back and forth forever.
func (s *Store) AddPair(p Pair) (Pair, error) { return s.addPair(p, nil) }

// AddPairHeld is AddPair for a pair that is not ready yet: its lock is taken
// before it is written, so a watcher that reads it at once waits until the
// caller has finished and released the lock.
func (s *Store) AddPairHeld(p Pair) (Pair, *PairLock, error) {
	var lk *PairLock
	p, err := s.addPair(p, func(id string) (err error) {
		lk, err = s.LockPair(id)
		return err
	})
	if err != nil {
		lk.Release()
		return p, nil, err
	}
	return p, lk, nil
}

func (s *Store) addPair(p Pair, before func(id string) error) (Pair, error) {
	abs, err := filepath.Abs(p.Local)
	if err != nil {
		return p, err
	}
	p.Local = abs
	if !strings.Contains(p.Remote, "://") {
		return p, fmt.Errorf("remote must look like adapter://path, got %q", p.Remote)
	}
	// ⚠ A `..` segment is refused rather than cleaned. The remote is a WIRE
	// path that callers derive local directory names from — the desktop app
	// mirrors `adapter://a/b` at `<root>/adapter/a/b` — and the listing it
	// comes from is the server's answer, not the user's typing. A remote of
	// `docs://../../Documents` would name a folder outside the mirror root,
	// where a first run (which merges both sides) would happily upload
	// whatever it found. Nothing legitimate needs it: the server resolves
	// paths from its storage root, so `..` cannot address anything real.
	for _, seg := range strings.Split(p.Remote[strings.Index(p.Remote, "://")+3:], "/") {
		if seg == ".." {
			return p, fmt.Errorf("remote path may not contain a %q segment: %q", "..", p.Remote)
		}
	}
	if p.OnDemand {
		if p.File {
			return p, errors.New("an on-demand pair is a folder")
		}
		if rel := strings.Trim(p.Remote[strings.Index(p.Remote, "://")+3:], "/"); rel != "" {
			return p, fmt.Errorf("an on-demand pair shows a whole storage (adapter://), not %q", p.Remote)
		}
	}
	if p.File {
		rel := strings.Trim(p.Remote[strings.Index(p.Remote, "://")+3:], "/")
		if rel == "" {
			return p, fmt.Errorf("a file pair needs a file path, not a storage root")
		}
		// The engine keys both sides by ONE basename; a rename across the
		// pair would silently sync the wrong entry.
		if base := rel[strings.LastIndex(rel, "/")+1:]; base != filepath.Base(p.Local) {
			return p, fmt.Errorf("a file pair keeps its name: local %q vs remote %q", filepath.Base(p.Local), base)
		}
	}

	if err := checkPlace(p); err != nil {
		return p, err
	}
	pairs, err := s.LoadPairs()
	if err != nil {
		return p, err
	}
	for _, ex := range pairs {
		if ex.OnDemand && !p.OnDemand && within(p.Local, ex.Local) {
			return p, fmt.Errorf("%w: %s (pair %s) - mark the folder \"Always keep on this device\" there instead", ErrInsideOnDemand, ex.Local, ex.ID)
		}
		if overlaps(ex.Local, p.Local) && !(p.OnDemand && !ex.OnDemand && within(ex.Local, p.Local)) {
			return p, fmt.Errorf("folder overlaps the existing pair %s (%s)", ex.ID, ex.Local)
		}
		if ex.Remote == p.Remote {
			return p, fmt.Errorf("%s is already synced to %s", p.Remote, ex.Local)
		}
	}
	if p.ID == "" {
		p.ID = newPairID(pairs)
	}
	if before != nil {
		if err := before(p.ID); err != nil {
			return p, err
		}
	}
	return p, s.SavePairs(append(pairs, p))
}

// MovePairLocal repoints a pair at a new local path, keeping its identity —
// and, crucially, its BASELINE: baselines store relative paths only, so a
// mirror that physically moved keeps its whole history and the next run is an
// ordinary incremental pass. The alternative (remove + re-add) throws the
// baseline away, and the first-run merge that follows conflicts every file
// whose two sides carry different mtimes — which is every file this machine
// ever uploaded.
func (s *Store) MovePairLocal(id, newLocal string) (Pair, error) {
	return s.movePairLocal(id, newLocal, false)
}

// MovePairNotFilex is MovePairLocal with the person's word for the new folder
// (NotFilex). The word for the old one does not go along.
func (s *Store) MovePairNotFilex(id, newLocal string) (Pair, error) {
	return s.movePairLocal(id, newLocal, true)
}

func (s *Store) movePairLocal(id, newLocal string, notFilex bool) (Pair, error) {
	abs, err := filepath.Abs(newLocal)
	if err != nil {
		return Pair{}, err
	}
	// The new path must already hold the content. Repointing a pair at a
	// path that is not there is the one thing this command must never do:
	// the next run would create it empty, and an empty mirror under a
	// surviving baseline reads as "every file deleted here" — which the
	// planner dutifully carries to the server.
	info, err := os.Stat(abs)
	if err != nil {
		return Pair{}, fmt.Errorf("new path %s: %w (move the folder there first; the pair keeps pointing at its current location)", abs, err)
	}
	pairs, err := s.LoadPairs()
	if err != nil {
		return Pair{}, err
	}
	idx := -1
	for i, p := range pairs {
		if p.ID == id {
			idx = i
			continue
		}
		if p.OnDemand && within(abs, p.Local) {
			return Pair{}, fmt.Errorf("%w: %s (pair %s)", ErrInsideOnDemand, p.Local, p.ID)
		}
		if overlaps(p.Local, abs) {
			return Pair{}, fmt.Errorf("new path overlaps the existing pair %s (%s)", p.ID, p.Local)
		}
	}
	if idx < 0 {
		return Pair{}, fmt.Errorf("no such pair: %s", id)
	}
	if pairs[idx].OnDemand {
		return Pair{}, errors.New("an on-demand folder cannot be moved yet: remove it from Explorer (filex sync on-demand unregister), move the folder, add it again")
	}
	if pairs[idx].File && filepath.Base(abs) != filepath.Base(pairs[idx].Local) {
		return Pair{}, fmt.Errorf("a file pair keeps its name: %q vs %q",
			filepath.Base(pairs[idx].Local), filepath.Base(abs))
	}
	if pairs[idx].File && !info.Mode().IsRegular() {
		return Pair{}, fmt.Errorf("%s is a file pair but %s is not a regular file", id, abs)
	}
	if !pairs[idx].File && !info.IsDir() {
		return Pair{}, fmt.Errorf("%s is a folder pair but %s is not a folder", id, abs)
	}
	moved := pairs[idx]
	moved.Local, moved.Allowed = abs, ""
	if notFilex {
		moved, err = NotFilex(moved)
	} else {
		err = checkPlace(moved)
	}
	if err != nil {
		return Pair{}, err
	}
	pairs[idx] = moved
	return pairs[idx], s.SavePairs(pairs)
}

// SetOnDemandBy records which copy of filex registered an on-demand pair's
// folder with Explorer (Pair.OnDemandBy).
func (s *Store) SetOnDemandBy(id, by string) (Pair, error) {
	pairs, err := s.LoadPairs()
	if err != nil {
		return Pair{}, err
	}
	for i := range pairs {
		if pairs[i].ID != id {
			continue
		}
		if !pairs[i].OnDemand {
			return Pair{}, fmt.Errorf("%s is not an on-demand pair", id)
		}
		pairs[i].OnDemandBy = by
		return pairs[i], s.SavePairs(pairs)
	}
	return Pair{}, fmt.Errorf("no such pair: %s", id)
}

// RemovePair forgets a mapping. Files on either side are left exactly where
// they are — unpairing is not deleting, and a user who wanted the files gone
// would have deleted them.
func (s *Store) RemovePair(id string) error {
	pairs, err := s.LoadPairs()
	if err != nil {
		return err
	}
	out := pairs[:0]
	found := false
	for _, p := range pairs {
		if p.ID == id {
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return fmt.Errorf("no such pair: %s", id)
	}
	if err := s.SavePairs(out); err != nil {
		return err
	}
	// The baseline only appears once a pair's first run has COMPLETED. A pair
	// removed before that — typically a large first sync the user cancels by
	// unpairing — has no file here, and that must not read as failure: the
	// pair is already gone from pairs.json by this line, and callers treat an
	// error as "the remove failed" and skip their own follow-up.
	if err := os.Remove(s.path("baseline", id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(s.path("held", id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, kept := range []string{"names", "intents", "access"} {
		if err := os.Remove(s.path(kept, id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ─────────────────────────── held items ───────────────────────────
//
// A hold (see hold.go) lives in held/<pair-id>.json and NOWHERE else.
//
// ⚠ Not in pairs.json. The watcher is a long-running process and pairs.json
// is written by other processes while it runs — the desktop app adding,
// pausing and removing pairs, `filex sync confirm`. A watcher that rewrote
// pairs.json to record a hold (load, change one pair, save) could put back a
// pair that had just been removed, or drop one that had just been added, and
// on Windows a sharing violation on the rename failed the write outright.
// LoadPairs folds the hold into Pair.HoldNew / Pair.Held so every reader —
// `sync list --json`, the desktop app — still sees it on the pair; SavePairs
// never writes them.

// holdFile is held/<pair-id>.json.
type holdFile struct {
	Holding bool              `json:"hold_new"`
	Items   map[string]string `json:"held"` // rel → local signature when held ("dir" for a folder)
}

// loadHold reads a pair's hold. No file is "not holding".
func (s *Store) loadHold(pairID string) (holdFile, error) {
	h := holdFile{Items: map[string]string{}}
	raw, err := os.ReadFile(s.path("held", pairID+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return h, fmt.Errorf("read held items of %s: %w", pairID, err)
	}
	if _, ok := probe["hold_new"]; !ok {
		// The first shape of this file (never released): a bare rel →
		// signature map, written only while the pair held.
		if err := json.Unmarshal(raw, &h.Items); err != nil {
			return holdFile{Items: map[string]string{}}, fmt.Errorf("read held items of %s: %w", pairID, err)
		}
		h.Holding = true
		return h, nil
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return holdFile{Items: map[string]string{}}, fmt.Errorf("read held items of %s: %w", pairID, err)
	}
	if h.Items == nil {
		h.Items = map[string]string{}
	}
	return h, nil
}

// saveHold writes a pair's hold; a hold that has ended leaves no file.
func (s *Store) saveHold(pairID string, h holdFile) error {
	if !h.Holding {
		err := os.Remove(s.path("held", pairID+".json"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(s.path("held"), 0o700); err != nil {
		return err
	}
	if h.Items == nil {
		h.Items = map[string]string{}
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return writeAtomic(s.path("held", pairID+".json"), raw)
}

// Holding reports whether the pair is holding its unknown local items for a
// decision.
//
// ⚠ An unreadable hold file reads as HOLDING. The hold exists to stop a stale
// mirror being uploaded over a cleaned-up server; failing open would do exactly
// that. `filex sync confirm` or `discard` rewrite the file either way.
func (s *Store) Holding(pairID string) (bool, error) {
	h, err := s.loadHold(pairID)
	if err != nil {
		return true, err
	}
	return h.Holding, nil
}

// LoadHeld returns the items the pair holds for a decision, keyed by
// pair-relative path, with the local signature each had then ("dir" for a
// folder). Nothing held is an empty map.
func (s *Store) LoadHeld(pairID string) (map[string]string, error) {
	h, err := s.loadHold(pairID)
	return h.Items, err
}

// recordHold stores what a pass held. triggered means this pass starts the
// hold (a first run); otherwise the hold is only refreshed while it is still
// on — a confirm or discard made while the pass was busy wins. replace swaps
// the whole list (a full pass saw everything); otherwise the items are added
// to it (a targeted pass saw one folder, a conflict turned out to differ).
func (s *Store) recordHold(pairID string, triggered, replace bool, held map[string]string) error {
	h, err := s.loadHold(pairID)
	if err != nil && !triggered {
		return err
	}
	if !triggered && !h.Holding {
		return nil
	}
	if replace || triggered || h.Items == nil {
		h.Items = map[string]string{}
	}
	for rel, sig := range held {
		h.Items[rel] = sig
	}
	h.Holding = true
	return s.saveHold(pairID, h)
}

// ConfirmHeld ends a hold so the next run sends the held items to the
// server. It returns how many the pair held.
func (s *Store) ConfirmHeld(pairID string) (int, error) {
	h, err := s.loadHold(pairID)
	if err != nil {
		return 0, err
	}
	return len(h.Items), s.saveHold(pairID, holdFile{})
}

// ErrInsideOnDemand is a kept folder asked for inside a Files On-Demand
// folder: there, keeping is "Always keep on this device".
var ErrInsideOnDemand = errors.New("the folder is inside a Files On-Demand folder")

// Within reports whether inner is outer or below it (names compared
// without case, as overlaps does).
func Within(inner, outer string) bool { return within(inner, outer) }

func within(inner, outer string) bool {
	inner, outer = filepath.Clean(inner), filepath.Clean(outer)
	if strings.EqualFold(inner, outer) {
		return true
	}
	return len(inner) > len(outer) && strings.EqualFold(inner[:len(outer)+1], outer+string(os.PathSeparator))
}

func overlaps(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if strings.EqualFold(a, b) {
		return true
	}
	sep := string(os.PathSeparator)
	return strings.HasPrefix(b, a+sep) || strings.HasPrefix(a, b+sep)
}

func newPairID(existing []Pair) string {
	used := map[string]bool{}
	for _, p := range existing {
		used[p.ID] = true
	}
	for i := 1; ; i++ {
		id := fmt.Sprintf("pair-%d", i)
		if !used[id] {
			return id
		}
	}
}

// ─────────────────────────── baseline ───────────────────────────

// LoadBaseline returns the state carried from the previous run. The bool
// reports whether a baseline existed at all: the first run of a pair must not
// delete anything, and this is how the engine knows.
func (s *Store) LoadBaseline(pairID string) (Baseline, bool, error) {
	raw, err := os.ReadFile(s.path("baseline", pairID+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return Baseline{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var b Baseline
	if err := json.Unmarshal(raw, &b); err != nil {
		// A corrupt baseline must not be treated as "everything was deleted".
		// Falling back to a first run costs one extra merge pass and cannot
		// destroy anything.
		return Baseline{}, false, nil
	}
	return b, true, nil
}

// HasBaseline reports whether the pair has a baseline file at all - whether
// its first run got anywhere. A stat, not a read: the sync window asks it of
// every pair on every lap while the window is closed (`sync run --window`,
// a first sync is not held to it), and a baseline can be megabytes.
func (s *Store) HasBaseline(pairID string) bool {
	_, err := os.Stat(s.path("baseline", pairID+".json"))
	return err == nil
}

func (s *Store) SaveBaseline(pairID string, b Baseline) error {
	if err := os.MkdirAll(s.path("baseline"), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return writeAtomic(s.path("baseline", pairID+".json"), raw)
}

// ─────────────────────────── names ───────────────────────────

// LoadNames returns the pair's name pairings: server path → path here, for
// the items synced to this computer under another name (localnames.go). No
// file, or one that cannot be read, is no pairings: the next pass maps every
// item again, and gives it the name it gave it before.
func (s *Store) LoadNames(pairID string) (map[string]string, error) {
	raw, err := os.ReadFile(s.path("names", pairID+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return map[string]string{}, err
	}
	var f struct {
		Names map[string]string `json:"names"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.Names == nil {
		return map[string]string{}, nil
	}
	return f.Names, nil
}

// SaveNames writes the pair's name pairings (names/<pair-id>.json).
func (s *Store) SaveNames(pairID string, names map[string]string) error {
	if err := os.MkdirAll(s.path("names"), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(struct {
		Names map[string]string `json:"names"`
	}{names})
	if err != nil {
		return err
	}
	return writeAtomic(s.path("names", pairID+".json"), raw)
}

// ─────────────────────────── deleting here ───────────────────────────

// RemoveLocal deletes a synced file or folder from this computer (task #259:
// directly, not into a local trash - see LegacyTrashDays). The caller has
// already checked it is what the plan saw (stillAsPlanned) or what the person
// decided about (DiscardHeld).
//
// A FOLDER is deleted only when nothing in it is the person's: its synced
// entries went first (the planner orders deletes deepest first, and
// stillAsPlanned refuses a folder that still holds one), and what may be left
// is what sync never carries. Of that, only filex's own and the system's
// leftovers - partial downloads, .DS_Store, Thumbs.db, desktop.ini, a keep
// marker - and symbolic links (the link goes, never what it points to) are
// deleted with it. Anything else - a folder sync ignores by name, a file it
// could not read - was never on the server, so nothing anywhere else holds a
// copy of it: the folder is left where it is and the action reports
// ErrLocalChanged, which keeps both sides as they are.
//
// A file marked read-only is deleted all the same (Windows refuses to delete
// one that a move used to carry): it was in sync, and the server's trash
// holds it.
func RemoveLocal(p string) error {
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil // already gone
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return removeFile(p)
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return err
	}
	for _, d := range entries {
		if !leftoverOnly(d) {
			return fmt.Errorf("%w: %s holds %q, which sync does not carry", ErrLocalChanged, filepath.Base(p), d.Name())
		}
	}
	return os.RemoveAll(p)
}

// leftoverOnly reports whether a folder entry may be deleted with its folder:
// a symbolic link, or a file sync ignores as filex's or the system's own.
func leftoverOnly(d os.DirEntry) bool {
	if d.Type()&os.ModeSymlink != 0 {
		return true
	}
	if d.IsDir() {
		return false
	}
	_, v := localEntry(d.Name(), d)
	return v == entryIgnore
}

// removeFile deletes one file, clearing a read-only mark first if that is what
// stands in the way.
func removeFile(p string) error {
	err := os.Remove(p)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if chErr := os.Chmod(p, 0o600); chErr == nil {
		if err2 := os.Remove(p); err2 == nil || errors.Is(err2, os.ErrNotExist) {
			return nil
		}
	}
	return err
}

// SweepLegacyTrash drops what an older filex put in this pair's local sync
// trash once it is older than days (LegacyTrashDays). Returns how many runs'
// worth were removed. It never adds anything: since 0.57 nothing is put
// there.
func (s *Store) SweepLegacyTrash(pairID string, days int, now time.Time) (int, error) {
	dir := s.path("trash", pairID)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := now.UTC().AddDate(0, 0, -days)
	removed := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		stamp, err := time.Parse("20060102-150405", e.Name())
		if err != nil {
			continue // not ours; leave it alone
		}
		if stamp.Before(cutoff) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return removed, err
			}
			removed++
		}
	}
	return removed, nil
}

// ─────────────────────────── helpers ───────────────────────────

// writeAtomic writes via a temporary file and renames, so a crash mid-write
// cannot leave a half-written baseline that the next run would read as "these
// files were deleted".
func writeAtomic(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, dest)
}
