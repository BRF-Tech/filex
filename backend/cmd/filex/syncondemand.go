package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/cloudfiles"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/ondemand"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/version"
)

// ── Files On-Demand (Windows): on-demand pairs ───────────────────────────
//
// An on-demand pair is the account's filex folder shown in File Explorer as
// a cloud folder: every server file is there as a placeholder that
// downloads when it is opened (internal/ondemand answers Windows, internal/
// cloudfiles talks to it). `filex sync add --on-demand` makes one and
// registers the folder with Explorer; `filex sync run` hosts it: it keeps the
// connection Windows calls back on open, carries what happens in Explorer to
// the server and the server's changes to the placeholders. The live loop
// schedules its passes like any pair's (server change stream, change log,
// interval); the host (onDemandHost) owns the connection.
//
// ⚠ Nothing of this process may read a folder of the root Windows has not
// listed yet: from this process that makes Windows ask this provider for
// the listing, so a walk would list the whole server. Hence no fsnotify
// watch, no local fingerprint and no engine pass for these pairs: one
// recursive change notification on the root (cloudfiles.WatchTree) and the
// provider's own walks, which stop at unlisted folders.
//
// Design: docs/handovers/2026-12-09-files-on-demand-design.md.

// onDemandEnv switches the CLI's way in on until the desktop app's switch
// is the way in (decision 5 of the design).
const onDemandEnv = "FILEX_ONDEMAND"

func onDemandEnabled() bool { return os.Getenv(onDemandEnv) == "1" }

// odCopy is the copy of filex this engine belongs to (Pair.OnDemandBy): the
// desktop app names itself in FILEX_COPY; anything else is the command line.
func odCopy() string {
	switch c := os.Getenv("FILEX_COPY"); c {
	case "msstore", "nsis":
		return c
	}
	return "cli"
}

// errOtherCopy: another copy of filex on this computer registered the
// folder with Explorer and serves it; this one leaves it alone.
type errOtherCopy struct{ by string }

func (e errOtherCopy) Error() string {
	return "another copy of filex on this computer (" + e.by + ") shows this folder in File Explorer"
}

// onDemandProvider is the name in every sync root id this program registers.
const onDemandProvider = "filex"

// odRemote is ondemand.Remote over the REST client.
type odRemote struct{ c *cliclient.Client }

// odErr sorts a client error into what the on-demand engine acts on.
func odErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, cliclient.ErrPreconditionFailed):
		return fmt.Errorf("%w (%v)", ondemand.ErrChanged, err)
	case errors.Is(err, cliclient.ErrTargetExists):
		return fmt.Errorf("%w (%v)", ondemand.ErrTaken, err)
	}
	var oe *cliclient.OpError
	if errors.As(err, &oe) {
		switch oe.Op.ErrorCode {
		case "name_taken":
			return fmt.Errorf("%w (%v)", ondemand.ErrTaken, err)
		case opDenied:
			return fmt.Errorf("%w (%v)", ondemand.ErrRefused, err)
		}
	}
	var ae *cliclient.APIError
	if errors.As(err, &ae) {
		if ae.Code == "NAME_TAKEN" {
			return fmt.Errorf("%w (%v)", ondemand.ErrTaken, err)
		}
		switch ae.Status {
		case http.StatusNotFound:
			return fmt.Errorf("%w (%v)", ondemand.ErrNotFound, err)
		case http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge:
			return fmt.Errorf("%w (%v)", ondemand.ErrRefused, err)
		}
	}
	return err
}

func (a odRemote) List(ctx context.Context, remote string) (*ondemand.Listing, error) {
	res, err := a.c.List(ctx, remote)
	if err != nil {
		return nil, odErr(err)
	}
	if remote == "" {
		// The account's storages: folders nobody changes from here.
		l := &ondemand.Listing{ReadOnly: true}
		for _, s := range res.Storages {
			l.Entries = append(l.Entries, ondemand.Entry{Name: s, Dir: true})
		}
		return l, nil
	}
	l := &ondemand.Listing{ReadOnly: res.ReadOnly, Entries: make([]ondemand.Entry, 0, len(res.Files))}
	inE2E := res.E2ERoot != ""
	for _, f := range res.Files {
		e := ondemand.Entry{Name: f.Basename, Dir: f.Type == "dir", Size: f.Size, MTime: f.LastModified, E2E: inE2E || f.E2E}
		if f.ID != 0 {
			e.ID = strconv.FormatInt(f.ID, 10)
		}
		l.Entries = append(l.Entries, e)
	}
	return l, nil
}

// Stat answers from the parent's listing, like cliclient.StatPath, but
// keeps the listing's own figures (an unknown time stays 0).
func (a odRemote) Stat(ctx context.Context, remote string) (*ondemand.Entry, error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	l, err := a.List(ctx, rp.Dir().String())
	if err != nil {
		return nil, err
	}
	for _, e := range l.Entries {
		if e.Name == rp.Base() {
			e := e
			return &e, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", remote, ondemand.ErrNotFound)
}

func (a odRemote) ReadRange(ctx context.Context, remote string, off, length int64) ([]byte, error) {
	b, err := a.c.ReadRange(ctx, remote, off, length)
	return b, odErr(err)
}

func (a odRemote) Upload(ctx context.Context, localPath, remote, expect string) (*ondemand.Entry, error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	raw, err := a.c.UploadTo(ctx, localPath, rp.Dir(), rp.Base(), expect)
	if err != nil {
		return nil, odErr(err)
	}
	if f := listedIn(raw, rp.Base()); f != nil {
		return &ondemand.Entry{Name: f.Basename, Size: f.Size, MTime: f.LastModified}, nil
	}
	return a.Stat(ctx, remote)
}

func (a odRemote) Mkdir(ctx context.Context, remote string) error {
	_, err := a.c.Mkdir(ctx, remote)
	return odErr(err)
}

func (a odRemote) Move(ctx context.Context, from, to string) error {
	_, err := a.c.Move(ctx, from, to)
	return odErr(err)
}

func (a odRemote) Remove(ctx context.Context, remote string) error {
	_, err := a.c.Remove(ctx, remote)
	return odErr(err)
}

func (a odRemote) ConflictKept(ctx context.Context, remote, name string, theirsIsCopy bool) {
	a.c.ConflictKept(ctx, remote, name, theirsIsCopy)
}

// odRootID is the Explorer registration id of an on-demand pair.
func odRootID(p filesync.Pair) (string, error) {
	sid, err := cloudfiles.UserSID()
	if err != nil {
		return "", err
	}
	return odRootIDFor(sid, p)
}

// odRootIDFor names the registration after the pair and its folder. Pair
// ids are numbered per sync store (pair-1, pair-2, ...), and two stores of
// one Windows account (FILEX_SYNC_DIR, a second account's CLI) had the same
// id for different folders: the second folder was taken for registered and
// never connected (Windows lab e2e, #432). The folder's path, hashed so the
// id names no person, tells them apart; the same pair in the same folder
// keeps its id whichever copy of filex reads it (the ownership rule).
func odRootIDFor(sid string, p filesync.Pair) (string, error) {
	// Windows paths: one case, one separator, no trailing one (the tests
	// run on Linux too, where filepath would not know the backslash).
	key := strings.TrimRight(strings.ToLower(strings.ReplaceAll(p.Local, "/", `\`)), `\`)
	sum := sha256.Sum256([]byte(key))
	return cloudfiles.RootID(onDemandProvider, sid, p.ID+"-"+hex.EncodeToString(sum[:4]))
}

// odDisplayName is the folder's name in Explorer's navigation pane. It is
// stored where every user of the computer can read it, so it names the
// server, never the person (no e-mail address).
func odDisplayName(p filesync.Pair) string {
	host := p.Account
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	if host == "" {
		return "filex"
	}
	return "filex (" + host + ")"
}

// odRegister registers p's folder with Explorer unless it is already.
func odRegister(p filesync.Pair) (string, error) {
	id, err := odRootID(p)
	if err != nil {
		return "", err
	}
	if !odRegisterAgain(cloudfiles.Registration(id)) {
		return id, nil
	}
	icon := ""
	if exe, err := os.Executable(); err == nil {
		icon = exe + ",0"
	}
	return id, cloudfiles.Register(cloudfiles.SyncRoot{ID: id, Path: p.Local, DisplayName: odDisplayName(p),
		Icon: icon, Version: version.Version, Identity: []byte(p.ID), AutoDehydrate: odAutoDehydrate()})
}

// odAutoDehydrate is the hydration policy roots are registered with:
// Windows may free the space of in-sync, unpinned files without the engine
// (Storage Sense, as for OneDrive, and another program's
// CfDehydratePlaceholder, 20-35 ms). Without it Windows marks such a file
// unpinned and waits, with no limit, for the engine to free it, which it
// does on its next pass (Explorer's "Free up space" takes that way in both
// modes): lab run 48262352009, #432. Whether Storage Sense may free files
// on its own is the maintainer's call; until then it is on.
// FILEX_ONDEMAND_AUTODEHYDRATE=0 registers without it: the Windows lab runs
// both (packaging/windows-lab/e2e.ps1), like FILEX_ONDEMAND_POPULATE.
func odAutoDehydrate() bool { return os.Getenv("FILEX_ONDEMAND_AUTODEHYDRATE") != "0" }

// odRegisterAgain says whether a root must be registered (again): not
// registered, unreadable, or registered by an older filex with another
// policy.
func odRegisterAgain(info cloudfiles.RootInfo, found bool, err error) bool {
	return err != nil || !found || info.AutoDehydrate != odAutoDehydrate()
}

// odCheckFolder says whether folder can be an on-demand root here.
func odCheckFolder(folder string) error {
	if err := cloudfiles.Supported(); err != nil {
		return err
	}
	fs, err := cloudfiles.FileSystem(folder)
	if err != nil {
		return err
	}
	if !strings.EqualFold(fs, "NTFS") {
		return fmt.Errorf("%s is on %s; Files On-Demand works on NTFS only", folder, fs)
	}
	return nil
}

func odQueuePath(st *filesync.Store, id string) string {
	return filepath.Join(st.Dir, "ondemand", id+".queue.json")
}

// onDemandHost owns the connections of the on-demand pairs one `sync run`
// hosts.
type onDemandHost struct {
	st    *filesync.Store
	api   *cliclient.Client
	rep   *syncReporter
	locks *pairLocks
	// homes names the accounts' own folders (synchomenames.go); nil: by uid.
	homes *homeNamer
	// noteLocal, set by the live loop, is told when something changed under
	// a root (one pass follows, debounced by the loop).
	noteLocal func(pairID, dir string)

	mu        sync.Mutex
	roots     map[string]*odRoot
	otherSaid map[string]bool // pairs already reported as another copy's
	all       []filesync.Pair // every pair, for the kept folders inside a root
}

type odRoot struct {
	pair   filesync.Pair
	prov   *ondemand.Provider
	conn   *cloudfiles.Conn
	stop   context.CancelFunc
	counts map[string]int // events of the pass running now
	mu     sync.Mutex
}

func newOnDemandHost(st *filesync.Store, api *cliclient.Client, rep *syncReporter, locks *pairLocks) *onDemandHost {
	return &onDemandHost{st: st, api: api, rep: rep, locks: locks, roots: map[string]*odRoot{}, otherSaid: map[string]bool{}}
}

// setAll records every pair (kept folders inside a root are skipped).
func (h *onDemandHost) setAll(pairs []filesync.Pair) {
	h.mu.Lock()
	h.all = append([]filesync.Pair(nil), pairs...)
	h.mu.Unlock()
}

func (h *onDemandHost) skipFor(id string) func(string) bool {
	return func(path string) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, q := range h.all {
			if q.ID != id && !q.OnDemand && filesync.Within(path, q.Local) {
				return true
			}
		}
		return false
	}
}

// apply connects the on-demand pairs in wanted - paused ones too: opening
// a file still downloads it while sync is paused - and disconnects the rest.
func (h *onDemandHost) apply(wanted []filesync.Pair) {
	keep := map[string]bool{}
	for _, p := range wanted {
		if !p.OnDemand {
			continue
		}
		keep[p.ID] = true
		if _, err := h.ensure(p); err != nil {
			h.report(p.ID, err)
		}
	}
	h.mu.Lock()
	var gone []string
	for id := range h.roots {
		if !keep[id] {
			gone = append(gone, id)
		}
	}
	h.mu.Unlock()
	for _, id := range gone {
		h.close(id)
	}
}

func (h *onDemandHost) report(pairID string, err error) {
	if errors.Is(err, filesync.ErrPairBusy) {
		h.rep.lockBusy(false, pairID, err)
		return
	}
	var other errOtherCopy
	if errors.As(err, &other) {
		// Said once, not on every pass.
		h.mu.Lock()
		said := h.otherSaid[pairID]
		h.otherSaid[pairID] = true
		h.mu.Unlock()
		if !said {
			h.rep.onDemand(pairID, ondemand.Event{Code: "ondemand.other_copy", Params: map[string]any{"by": other.by}})
		}
		return
	}
	h.rep.onDemand(pairID, ondemand.Event{Code: "ondemand.unavailable", Params: map[string]any{"error": err.Error()}})
}

// owned says whether this copy serves p's folder: the pair names no owner
// or this copy, or its owner's registration is gone (its uninstaller
// removed it), and then this copy takes the folder over.
func (h *onDemandHost) owned(p filesync.Pair) (filesync.Pair, error) {
	me := odCopy()
	if p.OnDemandBy == me {
		return p, nil
	}
	if p.OnDemandBy != "" {
		if ok, err := odRootRegistered(p); err != nil {
			return p, err
		} else if ok {
			return p, errOtherCopy{by: p.OnDemandBy}
		}
	}
	return h.st.SetOnDemandBy(p.ID, me)
}

// odRootRegistered says whether p's folder is registered with Explorer (a
// variable for the tests).
var odRootRegistered = func(p filesync.Pair) (bool, error) {
	id, err := odRootID(p)
	if err != nil {
		return false, err
	}
	return cloudfiles.Registered(id)
}

// ensure connects p if it is not yet (or its folder changed).
func (h *onDemandHost) ensure(p filesync.Pair) (*odRoot, error) {
	h.mu.Lock()
	r := h.roots[p.ID]
	h.mu.Unlock()
	if r != nil && r.pair.Local == p.Local && r.pair.Remote == p.Remote {
		r.pair = p
		return r, nil
	}
	if r != nil {
		h.close(p.ID)
	}
	p, err := h.owned(p)
	if err != nil {
		return nil, err
	}
	if err := h.locks.hold(p.ID); err != nil {
		return nil, err
	}
	r, err = h.connect(p)
	if err != nil {
		h.locks.unhold(p.ID)
		return nil, err
	}
	h.mu.Lock()
	h.roots[p.ID] = r
	delete(h.otherSaid, p.ID)
	h.mu.Unlock()
	h.rep.onDemand(p.ID, ondemand.Event{Code: "ondemand.connected", Path: p.Local})
	return r, nil
}

func (h *onDemandHost) connect(p filesync.Pair) (*odRoot, error) {
	if err := odCheckFolder(p.Local); err != nil {
		return nil, err
	}
	q, err := ondemand.OpenQueue(odQueuePath(h.st, p.ID))
	if err != nil {
		return nil, err
	}
	rp, err := cliclient.ParseRemotePath(p.Remote)
	if err != nil {
		return nil, err
	}
	r := &odRoot{pair: p}
	r.prov = &ondemand.Provider{Root: p.Local, Storages: []string{rp.Adapter}, R: odRemote{h.api}, P: ondemand.System{},
		Queue: q, Skip: h.skipFor(p.ID), HomeNames: h.homes.cached, Report: func(e ondemand.Event) {
			r.mu.Lock()
			if r.counts != nil {
				r.counts[e.Code]++
			}
			r.mu.Unlock()
			h.rep.onDemand(p.ID, e)
			if pr, ok := odProblem(p, e); ok {
				if err := h.st.NoteProblem(context.Background(), p, pr); err != nil {
					h.rep.local(p.ID, err, 0)
				}
			}
		}}
	if _, err := odRegister(p); err != nil {
		return nil, err
	}
	populate := cloudfiles.PopulateOne
	if v := os.Getenv("FILEX_ONDEMAND_POPULATE"); v != "" {
		if m, err := cloudfiles.ParsePopulate(v); err == nil {
			populate = m
		}
	}
	r.conn, err = cloudfiles.Connect(p.Local, r.prov, cloudfiles.ConnectOptions{Populate: populate})
	if err != nil {
		return nil, err
	}
	if h.noteLocal != nil {
		ctx, stop := context.WithCancel(context.Background())
		r.stop = stop
		skip := h.skipFor(p.ID)
		go func() {
			err := cloudfiles.WatchTree(ctx, p.Local, func(path string) {
				if filesync.IgnoredName(filepath.Base(path)) || skip(path) {
					return
				}
				// "Free up space" at once, paused or not: another program
				// may be waiting for it (#432).
				r.prov.FreeUnpinned(path)
				h.noteLocal(p.ID, "")
			})
			if err != nil && ctx.Err() == nil {
				h.rep.local(p.ID, err, 0)
			}
		}()
	}
	return r, nil
}

// odProblem is what the list of what waits says of a rename, move or deletion
// the server refused: it is undone here.
func odProblem(p filesync.Pair, e ondemand.Event) (filesync.OpProblem, bool) {
	if e.Code != "ondemand.op_dropped" || !errors.Is(e.Err, ondemand.ErrRefused) {
		return filesync.OpProblem{}, false
	}
	from, _ := e.Params["from"].(string)
	to, _ := e.Params["to"].(string)
	rel, ok := filesync.BelowRemote(p.Remote, from)
	if !ok {
		return filesync.OpProblem{}, false
	}
	pr := filesync.OpProblem{Path: rel, Code: filesync.ProblemDeleteRefused, At: time.Now().UTC()}
	if e.Params["kind"] == "move" {
		pr.Code, pr.Name = filesync.ProblemRefused, path.Base(to)
		if errors.Is(e.Err, ondemand.ErrTaken) {
			pr.Code = filesync.ProblemNameUndone
		}
	}
	return pr, true
}

// pass is one pass of an on-demand pair (runPass's): dirs are server
// folders relative to the storage, nil for a full pass, empty for "only
// what changed here".
func (h *onDemandHost) pass(ctx context.Context, p filesync.Pair, dirs []string) (filesync.Result, error) {
	started := time.Now()
	h.homes.get(ctx) // fresh names for the placeholders this pass makes
	r, err := h.ensure(p)
	if err != nil {
		return filesync.Result{}, err
	}
	r.mu.Lock()
	r.counts = map[string]int{}
	r.mu.Unlock()
	remote := make([]string, 0, len(dirs))
	for _, d := range dirs {
		remote = append(remote, strings.TrimSuffix(p.Remote, "/")+"/"+strings.TrimPrefix(d, "/"))
		if d == "" {
			remote[len(remote)-1] = p.Remote
		}
	}
	err = r.prov.Tick(ctx, remote, dirs == nil)
	if r.prov.Unsettled() && h.noteLocal != nil {
		// A file written a moment ago was left for later; nothing else
		// may wake the loop for it.
		id := p.ID
		time.AfterFunc(ondemand.Settle+500*time.Millisecond, func() { h.noteLocal(id, "") })
	}
	r.mu.Lock()
	c := r.counts
	r.counts = nil
	r.mu.Unlock()
	res := filesync.Result{Full: dirs == nil, Duration: time.Since(started),
		Uploaded:     c["ondemand.uploaded"],
		Downloaded:   c["ondemand.kept"],
		DeletedLocal: c["ondemand.removed_here"],
		Conflicts:    c["ondemand.conflict"],
	}
	res.Applied = res.Uploaded + res.Downloaded + res.DeletedLocal + res.Conflicts + c["ondemand.op_done"] + c["ondemand.added"] + c["ondemand.updated"]
	res.Planned = res.Applied
	if n := c["ondemand.op_failed"]; n > 0 && err == nil {
		res.Errors = append(res.Errors, fmt.Sprintf("%d change(s) made here wait for the server", n))
	}
	return res, err
}

func (h *onDemandHost) close(id string) {
	h.mu.Lock()
	r := h.roots[id]
	delete(h.roots, id)
	h.mu.Unlock()
	if r == nil {
		return
	}
	if r.stop != nil {
		r.stop()
	}
	if r.conn != nil {
		_ = r.conn.Close()
	}
	h.locks.unhold(id)
}

func (h *onDemandHost) closeAll() {
	h.mu.Lock()
	var ids []string
	for id := range h.roots {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	for _, id := range ids {
		h.close(id)
	}
}

// odRelease takes an on-demand folder out of Explorer, leaving ordinary
// files: what is here (downloaded, or edited and not uploaded) becomes an
// ordinary file again, a placeholder whose bytes are only on the server is
// deleted (nothing of it is on this computer), and the registration goes.
// The caller holds the pair's lock, so no provider of this computer is
// connected: nothing deleted here reaches the server. With dryRun it only
// says what it would do.
func odRelease(p filesync.Pair, dryRun bool, say func(what, path string)) error {
	if err := cloudfiles.Release(p.Local, dryRun, say); err != nil {
		return err
	}
	id, err := odRootID(p)
	if err != nil {
		return err
	}
	say("unregister", id)
	if dryRun {
		return nil
	}
	// A removal that stopped after this point is finished by running it
	// again: Release finds nothing left to turn into ordinary files, and
	// Unregister takes a registration that is already gone for done (#432).
	return cloudfiles.Unregister(id)
}

// odStatus is one line of `filex sync on-demand status --json`.
type odStatus struct {
	Pair       string `json:"pair"`
	Local      string `json:"local"`
	Remote     string `json:"remote"`
	Registered bool   `json:"registered"`
	// RootID is the registration's id (HKLM\...\SyncRootManager\<id>).
	RootID  string `json:"root_id,omitempty"`
	Waiting int    `json:"waiting"` // changes made here not yet on the server
	Error   string `json:"error,omitempty"`
}

func odStatusOf(st *filesync.Store, p filesync.Pair) odStatus {
	s := odStatus{Pair: p.ID, Local: p.Local, Remote: p.Remote}
	id, err := odRootID(p)
	s.RootID = id
	if err != nil {
		s.Error = err.Error()
	} else if ok, err := cloudfiles.Registered(id); err != nil {
		s.Error = err.Error()
	} else {
		s.Registered = ok
	}
	if q, err := ondemand.OpenQueue(odQueuePath(st, p.ID)); err == nil {
		s.Waiting = q.Len()
	}
	return s
}

func printJSON(w interface{ Write([]byte) (int, error) }, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// odStreamCodes maps the on-demand engine's event codes to the stream's.
// Several engine failures are one stream code (ondemand.failed, the step in
// params); "" is bookkeeping a reader has no use for (a placeholder made, an
// operation queued), left out of both the stream and the plain lines.
var odStreamCodes = map[string]string{
	"ondemand.connected":         "ondemand.connected",
	"ondemand.unavailable":       "ondemand.unavailable",
	"ondemand.uploaded":          "ondemand.uploaded",
	"ondemand.kept":              "ondemand.kept",
	"ondemand.freed":             "ondemand.freed",
	"ondemand.removed_here":      "ondemand.removed_here",
	"ondemand.kept_edit":         "ondemand.kept_edit",
	"ondemand.kept_folder":       "ondemand.kept_folder",
	"ondemand.conflict":          "ondemand.conflict",
	"ondemand.changed_on_server": "ondemand.changed_on_server",
	"ondemand.name_skipped":      "ondemand.name_skipped",
	"ondemand.storage_adopted":   "ondemand.storage_adopted",
	"ondemand.beside_storages":   "ondemand.beside_storages",
	"ondemand.other_copy":        "ondemand.other_copy",
	"ondemand.fetching":          "ondemand.fetching",
	"ondemand.fetched":           "ondemand.fetched",
	"ondemand.op_done":           "ondemand.server_done",
	"ondemand.op_dropped":        "ondemand.server_refused",
	"ondemand.op_failed":         "ondemand.server_retry",
	"ondemand.op_queued":         "",
	"ondemand.added":             "",
	"ondemand.updated":           "",
}

// odErrorCodes are the stream codes that are errors (event "error").
var odErrorCodes = map[string]bool{
	"ondemand.unavailable": true, "ondemand.failed": true,
	"ondemand.server_retry": true, "ondemand.server_refused": true,
}

// onDemand reports one event of an on-demand pair.
func (r *syncReporter) onDemand(pairID string, e ondemand.Event) {
	code, known := odStreamCodes[e.Code]
	if !known {
		code = "ondemand.failed" // every *_failed of the engine
	}
	if code == "" {
		return
	}
	params := map[string]any{}
	for k, v := range e.Params {
		params[k] = v
	}
	if code == "ondemand.failed" {
		params["step"] = strings.TrimPrefix(e.Code, "ondemand.")
	}
	vars := srvtext.Vars{}
	if e.Path != "" {
		params["path"] = e.Path
		vars["name"] = filepath.Base(e.Path)
	}
	errText := ""
	for _, k := range []string{"error", "reason"} {
		if s, ok := e.Params[k].(string); ok && s != "" {
			errText = s
			break
		}
	}
	vars["error"] = errText
	event := "ondemand"
	if odErrorCodes[code] {
		event = "error"
	}
	plain := pairID + ": " + code
	if e.Path != "" {
		plain += " " + e.Path
	}
	if errText != "" {
		plain += ": " + errText
	}
	r.emit(odErrorCodes[code], plain, syncEvent{Event: event, Pair: pairID, Code: code, Params: params, vars: vars})
}

// addOnDemand is `filex sync add --on-demand`: the pair, and the folder
// registered with Explorer. A folder that cannot be registered is no pair.
func addOnDemand(cmd *cobra.Command, st *filesync.Store, p filesync.Pair) error {
	if !onDemandEnabled() {
		return fmt.Errorf("Files On-Demand is in preview: set %s=1 to use it from the command line", onDemandEnv)
	}
	abs, err := filepath.Abs(p.Local)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return err
	}
	p.Local = abs
	p.OnDemandBy = odCopy()
	if err := odCheckFolder(abs); err != nil {
		return err
	}
	// ⚠ Held until the folder is registered: a watcher that is running for
	// another folder reads the new pair at once and registers it too, and
	// Windows refuses one of two registrations made at the same time.
	p, lk, err := st.AddPairHeld(p)
	if err != nil {
		return err
	}
	defer lk.Release()
	if _, err := odRegister(p); err != nil {
		_ = st.RemovePair(p.ID)
		return fmt.Errorf("register %s with File Explorer: %w", p.Local, err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  <->  %s  (on demand)\n", p.ID, p.Local, p.Remote)
	fmt.Fprintln(cmd.OutOrStdout(), "Run `filex sync run --watch 30s` to show it in File Explorer; files download when they are opened.")
	return nil
}

// removeOnDemand takes an on-demand folder out of Explorer and forgets the
// pair (`sync remove` and `sync on-demand unregister`). It holds the pair's
// lock meanwhile: a `sync run` connected to the folder would carry the
// removal of the placeholders to the server.
func removeOnDemand(cmd *cobra.Command, st *filesync.Store, p filesync.Pair, dryRun bool) error {
	lk, err := st.LockPair(p.ID)
	if err != nil {
		return fmt.Errorf("%s is in use (the desktop app or a `filex sync run` hosts it): stop it first: %w", p.ID, err)
	}
	defer lk.Release()
	out := cmd.OutOrStdout()
	n := map[string]int{}
	say := func(what, path string) {
		n[what]++
		if dryRun {
			fmt.Fprintf(out, "  would %-13s %s\n", what, path)
		}
	}
	if err := odRelease(p, dryRun, say); err != nil {
		return err
	}
	if dryRun {
		fmt.Fprintf(out, "%s: %d file(s) here stay as ordinary files, %d only on the server go from this computer (the server keeps them)\n",
			p.ID, n["revert"]+n["keep-unsynced"], n["delete"])
		return nil
	}
	if n["keep-unsynced"] > 0 {
		fmt.Fprintf(out, "%s: %d file(s) changed here had not reached the server; they stay here as ordinary files\n", p.ID, n["keep-unsynced"])
	}
	if err := st.RemovePair(p.ID); err != nil {
		return err
	}
	_ = os.Remove(odQueuePath(st, p.ID))
	fmt.Fprintf(out, "%s removed from File Explorer. The files that were on this computer stay in %s.\n", p.ID, p.Local)
	return nil
}

// syncPinCmd is `filex sync pin` (keep) and `filex sync unpin` (free up
// space): what Explorer's "Always keep on this device" and "Free up space"
// do. The running `sync run` downloads or frees the files.
func syncPinCmd(pin bool) *cobra.Command {
	use, short, state := "pin <path>", "Always keep a file or folder of an on-demand folder on this device", cloudfiles.PinPinned
	if !pin {
		use, short, state = "unpin <path>", "Free up the space of a file or folder of an on-demand folder (it stays on the server)", cloudfiles.PinUnpinned
	}
	return quiet(&cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			path, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			pairs, err := st.LoadPairs()
			if err != nil {
				return err
			}
			for _, p := range pairs {
				if p.OnDemand && filesync.Within(path, p.Local) {
					if err := cloudfiles.SetPin(path, state, true); err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "%s: done; `filex sync run` brings or frees the files\n", path)
					return nil
				}
			}
			return fmt.Errorf("%s is not inside an on-demand folder (`filex sync list`)", path)
		},
	})
}

// syncOnDemandCmd is `filex sync on-demand status|unregister`.
func syncOnDemandCmd() *cobra.Command {
	c := &cobra.Command{Use: "on-demand", Short: "Files On-Demand folders (Windows): status, removal from File Explorer"}
	var asJSON bool
	status := &cobra.Command{
		Use:   "status",
		Short: "Show every on-demand folder: registered with Explorer, changes waiting for the server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			pairs, err := st.LoadPairs()
			if err != nil {
				return err
			}
			list := []odStatus{}
			for _, p := range pairs {
				if p.OnDemand {
					list = append(list, odStatusOf(st, p))
				}
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), list)
			}
			if len(list) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No on-demand folders.")
				return nil
			}
			for _, s := range list {
				state := "registered"
				if !s.Registered {
					state = "NOT registered (the next `filex sync run` registers it)"
				}
				if s.Error != "" {
					state = s.Error
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  %s  %s, %d change(s) waiting for the server\n", s.Pair, s.Local, s.Remote, state, s.Waiting)
			}
			return nil
		},
	}
	status.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	var all, dryRun bool
	var by string
	unregister := &cobra.Command{
		Use:   "unregister <pair-id> | --all",
		Short: "Remove on-demand folders from File Explorer: files here stay as ordinary files, files only on the server go from this computer",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return errors.New("give one pair id, or --all")
			}
			st, err := syncStore()
			if err != nil {
				return err
			}
			pairs, err := st.LoadPairs()
			if err != nil {
				return err
			}
			done := 0
			for _, p := range pairs {
				if !p.OnDemand || (!all && p.ID != args[0]) {
					continue
				}
				if by != "" && p.OnDemandBy != by {
					continue // another copy's folder: its own uninstaller or engine looks after it
				}
				if err := removeOnDemand(cmd, st, p, dryRun); err != nil {
					return err
				}
				done++
			}
			if done == 0 && !all {
				return fmt.Errorf("no on-demand pair %s", args[0])
			}
			return nil
		},
	}
	unregister.Flags().BoolVar(&all, "all", false, "every on-demand folder")
	unregister.Flags().StringVar(&by, "by", "", "only the folders this copy of filex registered (msstore, nsis, cli): what an uninstaller passes")
	unregister.Flags().BoolVar(&dryRun, "dry-run", false, "only say what would happen")
	c.AddCommand(quiet(status), quiet(unregister))
	return quiet(c)
}
