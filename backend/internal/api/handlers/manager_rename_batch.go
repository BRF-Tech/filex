package handlers

// Many items given new names at once (the explorer's bulk rename):
//
//	POST /api/files/manager?action=rename-preview   what every item would be called, and why one cannot be
//	POST /api/files/manager?action=rename-batch     the same, carried out as one job of the operations queue
//	POST /api/files/manager?action=rename-undo      a finished job's names put back, as another job
//
// The names are made HERE (internal/bulkname), and the preview and the rename
// make them with the same function: what a person saw is what is queued. The
// rename says which preview it is about (`plan`), and one whose answer has
// changed since is refused rather than carried out.
//
// ⚠ Every question vfRename asks about one item is asked about each of these,
// by the same functions (judge). A refusal names its item and stops the whole
// batch: nothing is renamed while one of the names cannot be given.
//
// ⚠ Inside an encrypted folder nothing is renamed in bulk. Its names may be
// ciphertext the server cannot read, and a rule applied to ciphertext makes
// names nobody's key opens. The explorer does not offer the verb there; this
// is the answer for a client that asks anyway.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/bulkname"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

// vfRenameBatchBody is the body of rename-preview and rename-batch.
type vfRenameBatchBody struct {
	// Items in the order they are numbered.
	Items []vfPathHolder `json:"items"`
	Rule  bulkname.Rule  `json:"rule"`
	// TZ is the IANA zone the dates are written in (the clock on the person's
	// screen); the account's zone, then UTC, without it.
	TZ string `json:"tz,omitempty"`
	// Plan is the preview this rename was confirmed on (rename-batch).
	Plan string `json:"plan,omitempty"`
}

// vfRenameUndoBody is the body of rename-undo: the job whose names go back.
type vfRenameUndoBody struct {
	Op int64 `json:"op"`
}

// renameRow is one item of a preview.
type renameRow struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	NewName string `json:"new_name"`
	Dir     bool   `json:"dir,omitempty"`
	// Changed is false for an item the rule leaves as it is; it is not part
	// of the rename.
	Changed bool `json:"changed"`
	// Problem says why the item cannot have the new name: a code, and the
	// sentence in the reader's language.
	Problem     string `json:"problem,omitempty"`
	ProblemText string `json:"problem_text,omitempty"`

	src, dst string
	// node is the item's catalogue row, 0 for none; was, of an undo, the row
	// that was renamed.
	node, was int64
}

func (row *renameRow) refuse(lang, code string, vars srvtext.Vars) {
	key, ok := renameProblemWords[code]
	if !ok || row.Problem != "" {
		return
	}
	row.Problem, row.ProblemText = code, srvtext.Text(lang, key, vars)
}

// The problems this file words itself. The others keep the code and the
// sentence of the refusal a single rename gets (refusalCatcher).
var renameProblemWords = map[string]string{
	"taken":     "server.rename.problem.taken",
	"duplicate": "server.rename.problem.duplicate",
	"missing":   "server.rename.problem.missing",
	"replaced":  "server.rename.problem.replaced",
	"blank":     "server.rename.problem.blank",
	"nested":    "server.rename.problem.nested",
	"encrypted": "server.rename.problem.encrypted",
	"encrypts":  "server.rename.problem.encrypts",
	"no_date":   "server.rename.problem.no_date",
	"forbidden": "server.rename.problem.forbidden",
	"unchecked": "server.rename.problem.unchecked",
}

// renamePreview is the answer of rename-preview, and of a rename-batch refused
// for what it found.
type renamePreview struct {
	Items    []renameRow `json:"items"`
	Changed  int         `json:"changed"`
	Problems int         `json:"problems"`
	Plan     string      `json:"plan"`
}

func (h *Manager) vfRenamePreview(w http.ResponseWriter, r *http.Request) {
	_, _, preview, ok := h.previewRename(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (h *Manager) vfRenameBatch(w http.ResponseWriter, r *http.Request) {
	if h.Ops == nil {
		writeError(w, r, http.StatusNotImplemented, "rename_batch_off", nil)
		return
	}
	body, st, preview, ok := h.previewRename(w, r)
	if !ok {
		return
	}
	switch {
	case preview.Problems > 0:
		writeError(w, r, http.StatusConflict, "rename_conflicts", nil, "preview", preview)
		return
	case body.Plan != preview.Plan:
		writeError(w, r, http.StatusConflict, "rename_plan_changed", nil, "preview", preview)
		return
	case preview.Changed == 0:
		writeError(w, r, http.StatusBadRequest, "rename_nothing", nil)
		return
	}
	pairs := make([]ops.RenamePair, 0, preview.Changed)
	for _, row := range preview.Items {
		if row.Changed {
			pairs = append(pairs, ops.RenamePair{From: row.src, To: row.dst, Node: row.node})
		}
	}
	h.queueRenames(w, r, st, pairs)
}

// vfRenameUndo queues the inverse of a bulk rename the caller made. The names
// come from the job's row, and everything is asked again: the person may have
// lost the folder, an item may be gone, an old name may be somebody else's.
func (h *Manager) vfRenameUndo(w http.ResponseWriter, r *http.Request) {
	var body vfRenameUndoBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if h.Ops == nil {
		writeError(w, r, http.StatusNotImplemented, "rename_batch_off", nil)
		return
	}
	op, err := h.Ops.Get(r.Context(), body.Op)
	u := auth.UserFrom(r.Context())
	// Somebody else's job, one outside the caller's tenant or folder, and one
	// that never was are the same answer.
	if err != nil || op == nil || op.Kind != ops.OpRenameBatch ||
		u == nil || op.ActorID == nil || *op.ActorID != u.ID ||
		!opsViewer(r).Sees(op) || !opInCallerRoot(r.Context(), h.Store, op) {
		writeError(w, r, http.StatusNotFound, "rename_undo_gone", nil)
		return
	}
	if op.Status != ops.StatusOK {
		writeError(w, r, http.StatusConflict, "rename_undo_gone", nil)
		return
	}
	st := h.enabledStorage(r.Context(), func(s *model.Storage) bool { return s.ID == op.StorageID })
	if st == nil {
		writeError(w, r, http.StatusNotFound, "rename_undo_gone", nil)
		return
	}
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusForbidden)
		return
	}
	made := op.Renames()
	rows := make([]renameRow, len(made))
	pairs := make([]ops.RenamePair, len(made))
	for i, p := range made {
		pairs[i] = ops.RenamePair{From: p.To, To: p.From, Node: p.Node}
		rows[i] = renameRow{
			Path: joinAdapterPath(st.Name, p.To), Name: path.Base(p.To), NewName: path.Base(p.From),
			Changed: true, src: p.To, dst: p.From, was: p.Node,
		}
	}
	if !h.judgeRenames(w, r, st, rows) {
		return
	}
	preview := previewOf(rows)
	if preview.Problems > 0 {
		writeError(w, r, http.StatusConflict, "rename_undo_blocked", nil, "preview", preview)
		return
	}
	h.queueRenames(w, r, st, pairs)
}

func (h *Manager) queueRenames(w http.ResponseWriter, r *http.Request, st *model.Storage, pairs []ops.RenamePair) {
	op, err := h.Ops.SubmitRenameBatch(r.Context(), st.ID, pairs)
	switch {
	case errors.Is(err, ops.ErrRenameBatchTooLarge):
		writeTooManyRenames(w, r)
	case answerGate(w, r, err):
	case err != nil:
		writeInternal(w, r, "rename-batch", err)
	default:
		writeJSON(w, http.StatusAccepted, map[string]any{"op": op})
	}
}

func writeTooManyRenames(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusRequestEntityTooLarge, "rename_too_many",
		apierr.Params{"max": srvtext.Number(langOf(r), ops.MaxRenameBatch)})
}

// enabledStorage is the first storage the caller's request can reach (the
// store's listing is the tenant's) that is the one asked for.
func (h *Manager) enabledStorage(ctx context.Context, is func(*model.Storage) bool) *model.Storage {
	list, err := h.Store.ListEnabledStorages(ctx)
	if err != nil {
		return nil
	}
	for _, s := range list {
		if is(s) {
			return s
		}
	}
	return nil
}

// maxRenameBody is the most a rename-preview or rename-batch request holds:
// ops.MaxRenameBatch paths of the length a file system takes (4 KiB).
const maxRenameBody = ops.MaxRenameBatch * 4 << 10

// previewRename reads a rename-preview or rename-batch request and works its
// answer out. ok false: it answered.
func (h *Manager) previewRename(w http.ResponseWriter, r *http.Request) (body vfRenameBatchBody, st *model.Storage, out renamePreview, ok bool) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRenameBody)).Decode(&body); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeTooManyRenames(w, r)
			return body, nil, out, false
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return body, nil, out, false
	}
	if len(body.Items) == 0 {
		writeError(w, r, http.StatusBadRequest, "rename_nothing", nil)
		return body, nil, out, false
	}
	if len(body.Items) > ops.MaxRenameBatch {
		writeTooManyRenames(w, r)
		return body, nil, out, false
	}
	if err := body.Rule.Check(); err != nil {
		writeError(w, r, http.StatusBadRequest, "rename_rule", nil)
		return body, nil, out, false
	}
	rows := make([]renameRow, len(body.Items))
	seen := map[string]bool{}
	name := ""
	for i, it := range body.Items {
		wire := confinedPath(r.Context(), it.Path)
		adapter, rel := splitAdapterPath(wire)
		if i == 0 {
			name = adapter
		}
		if adapter != name {
			writeError(w, r, http.StatusBadRequest, "rename_storages", nil)
			return body, nil, out, false
		}
		rel = strings.Trim(path.Clean("/"+rel), "/")
		if rel == "" || pathHasDotDot(it.Path) || seen[rel] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad item path"})
			return body, nil, out, false
		}
		seen[rel] = true
		rows[i] = renameRow{Path: it.Path, Name: path.Base(rel), src: rel}
	}
	st = h.enabledStorage(r.Context(), func(s *model.Storage) bool { return name == "" || s.Name == name })
	if st == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown adapter: " + name})
		return body, nil, out, false
	}
	if st.ReadOnly {
		writeReadOnly(w, r, http.StatusForbidden)
		return body, nil, out, false
	}
	// ⚠ What an item is (its kind, its date) is told only of an item the
	// caller may rename: the date is in the new name, and the preview would
	// say it of a file they were never shown.
	j, ok := h.renameJudge(w, r, st)
	if !ok {
		return body, nil, out, false
	}
	items := make([]bulkname.Item, len(rows))
	eachRow(rows, func(i int) {
		row := &rows[i]
		// Until it is known to be there and theirs to rename, no name is made
		// of it.
		items[i] = bulkname.Item{Name: row.Name, Skip: true}
		if !j.mayRename(row, row.src) {
			return
		}
		dir, modified, there := j.look(row)
		if !there {
			row.refuse(j.lang, "missing", nil)
			return
		}
		row.Dir = dir
		items[i] = bulkname.Item{Name: row.Name, Dir: dir, Modified: modified}
	})
	named, err := body.Rule.Apply(items, time.Now(), renameZone(r, body.TZ))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "rename_rule", nil)
		return body, nil, out, false
	}
	for i := range rows {
		row := &rows[i]
		if row.Problem != "" {
			row.NewName, row.Changed = row.Name, true
			continue
		}
		row.NewName = named[i].Name
		switch err := named[i].Err; {
		case errors.Is(err, bulkname.ErrTooLong):
			row.Changed = true
			j.caught(row, func(w http.ResponseWriter) bool { return writeNameRefusal(w, r, storage.ErrNameTooLong) })
			continue
		case err != nil:
			row.Changed = true
			row.refuse(j.lang, "no_date", nil)
			continue
		}
		row.Changed = row.NewName != row.Name
		// ⚠ Only a name is joined to the folder: of none (and of "..") the
		// path would be the folder's own, and two such items would be told
		// that they get the same name. judgeOne says what is wrong with it.
		if row.Changed && leafname.Check(row.NewName) == nil {
			row.dst = path.Join(path.Dir(row.src), row.NewName)
		}
	}
	j.judge(rows)
	return body, st, previewOf(rows), true
}

// renameZone is the zone a rename's dates are written in: the one the client
// says is on its screen, else the account's, else UTC.
func renameZone(r *http.Request, tz string) *time.Location {
	names := []string{tz}
	if u := auth.UserFrom(r.Context()); u != nil {
		names = append(names, u.Timezone)
	}
	for _, n := range names {
		if n == "" || n == "Local" {
			continue
		}
		if loc, err := time.LoadLocation(n); err == nil {
			return loc
		}
	}
	return time.UTC
}

func previewOf(rows []renameRow) renamePreview {
	out := renamePreview{Items: rows}
	sum := sha256.New()
	for _, row := range rows {
		if row.Problem != "" {
			out.Problems++
		}
		if row.Changed {
			out.Changed++
			// NUL cannot be in a name.
			_, _ = sum.Write([]byte(row.src + "\x00" + row.dst + "\x00"))
		}
	}
	out.Plan = hex.EncodeToString(sum.Sum(nil))[:32]
	return out
}

// renameJudge holds what the questions about every item share: the caller's
// permission set and the storage's locks are read once, not once an item.
type renameJudge struct {
	h     *Manager
	r     *http.Request
	st    *model.Storage
	drv   storage.Driver
	set   *acl.Set
	locks writegate.Locks
	lang  string
}

func (h *Manager) renameJudge(w http.ResponseWriter, r *http.Request, st *model.Storage) (*renameJudge, bool) {
	drv, err := h.StorageResolver(st.ID)
	if err != nil {
		writeInternal(w, r, "no driver", err)
		return nil, false
	}
	if _, ok := drv.(storage.Mover); !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "driver does not support move"})
		return nil, false
	}
	j := &renameJudge{h: h, r: r, st: st, drv: drv, locks: liveLocks(r, h.ACL, st.ID), lang: langOf(r)}
	if h.ACL != nil {
		set, err := h.ACL.LoadSet(r.Context(), auth.UserFrom(r.Context()), st)
		if err != nil || set == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
			return nil, false
		}
		j.set = set
	}
	return j, true
}

// judgeRenames is every question about rows whose new names are known. ok
// false: it answered the request.
func (h *Manager) judgeRenames(w http.ResponseWriter, r *http.Request, st *model.Storage, rows []renameRow) bool {
	j, ok := h.renameJudge(w, r, st)
	if !ok {
		return false
	}
	eachRow(rows, func(i int) {
		row := &rows[i]
		if !j.mayRename(row, row.src) {
			return
		}
		dir, _, there := j.look(row)
		switch {
		case !there:
			row.refuse(j.lang, "missing", nil)
		case row.was != 0 && row.node != 0 && row.node != row.was:
			// Something else was put at the name since.
			row.refuse(j.lang, "replaced", nil)
		}
		row.Dir = dir
	})
	j.judge(rows)
	return true
}

// mayRename is Manager.require(files.rename) at rel with the set in hand,
// after the write gate: filex's own names, app locks, vaults. A refusal is
// kept on row.
func (j *renameJudge) mayRename(row *renameRow, rel string) bool {
	return j.caught(row, func(w http.ResponseWriter) bool {
		if !rootAllowsIn(j.r.Context(), j.st, rel) {
			refuseOutsideRoot(w, j.r)
			return true
		}
		if refuseUnavailable(w, j.r, j.h.Store, j.st, rel) {
			return true
		}
		if j.set != nil && !requireCan(w, j.r, j.set, rel, perm.FilesRename, "insufficient permission") {
			return true
		}
		return answerGate(w, j.r, writegate.Check(j.locks, 0, writegate.Writes(rel)))
	})
}

// caught runs one of the door's own refusals with a writer that keeps the
// answer, and puts its code and sentence on row. It reports whether the
// question was passed.
func (j *renameJudge) caught(row *renameRow, refused func(http.ResponseWriter) bool) bool {
	var c refusalCatcher
	if !refused(&c) {
		return true
	}
	code, text := c.said()
	if code == "" || text == "" {
		row.refuse(j.lang, "forbidden", nil)
		return false
	}
	if row.Problem == "" {
		row.Problem, row.ProblemText = code, text
	}
	return false
}

// look is what is at the item's path: the catalogue's row (kept in row.node),
// or the storage's word for an item no scan has seen.
func (j *renameJudge) look(row *renameRow) (dir bool, modified time.Time, there bool) {
	ctx, rel := j.r.Context(), row.src
	if n, err := j.h.Store.GetNodeByPath(ctx, j.st.ID, pathkey.Hash(j.st.ID, normalizeDBPath(rel))); err == nil && n != nil {
		if n.BackendMtime != nil {
			modified = *n.BackendMtime
		}
		row.node = n.ID
		return n.Type == model.NodeTypeDirectory, modified, true
	}
	obj, err := j.drv.Stat(ctx, rel)
	if err != nil {
		return false, modified, false
	}
	return obj.Kind == storage.KindDirectory, obj.Mtime, true
}

// judge asks, of every row that changes, what vfRename asks of its one item,
// and what only a batch can get wrong: two items with one name, and a folder
// renamed together with something inside it.
func (j *renameJudge) judge(rows []renameRow) {
	ctx := j.r.Context()
	roots := j.h.e2eRoots()
	sources := map[string]bool{} // in lower case
	exact := map[string]bool{}
	first := map[string]int{}
	for i := range rows {
		row := &rows[i]
		if !row.Changed {
			continue
		}
		sources[strings.ToLower(row.src)] = true
		exact[row.src] = true
		// Only for the message: the memo of roots is not for goroutines.
		if roots.find(ctx, j.st.ID, row.src).ok || syspath.IsKeyFile(row.src) {
			row.refuse(j.lang, "encrypted", nil)
		}
		if row.dst == "" {
			continue
		}
		// ⚠ Two names that differ only in case are one name on a disk that
		// ignores it. Unless the two items already live beside each other
		// that way: then this disk does not.
		key := strings.ToLower(row.dst)
		if k, ok := first[key]; ok && (rows[k].dst == row.dst || !strings.EqualFold(rows[k].src, row.src)) {
			vars := srvtext.Vars{"name": row.NewName}
			rows[k].refuse(j.lang, "duplicate", vars)
			row.refuse(j.lang, "duplicate", vars)
		} else if !ok {
			first[key] = i
		}
	}
	for i := range rows {
		row := &rows[i]
		if !row.Changed {
			continue
		}
		for dir := path.Dir(row.src); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if sources[strings.ToLower(dir)] {
				row.refuse(j.lang, "nested", nil)
				break
			}
		}
	}
	eachRow(rows, func(i int) {
		row := &rows[i]
		if !row.Changed || row.Problem != "" {
			return
		}
		j.judgeOne(ctx, row, exact, sources)
	})
}

func (j *renameJudge) judgeOne(ctx context.Context, row *renameRow, exact, sources map[string]bool) {
	if strings.TrimSpace(row.NewName) == "" {
		row.refuse(j.lang, "blank", nil)
		return
	}
	if !j.caught(row, func(w http.ResponseWriter) bool {
		return writeNameRefusal(w, j.r, leafname.Check(row.NewName))
	}) {
		return
	}
	if !j.mayRename(row, row.dst) {
		return
	}
	// A new name must not make downloadable what is not where it is
	// (downloadLift).
	if j.set != nil {
		_, lifted, err := protoperm.TreeDownloadLifted(ctx, j.drv, j.set, acl.CleanRel(row.src), j.set, acl.CleanRel(row.dst))
		if err != nil {
			row.refuse(j.lang, "unchecked", nil)
			return
		}
		if lifted {
			row.refuse(j.lang, "forbidden", nil)
			return
		}
		// Nor put what is inside a folder where the account may not write it,
		// nor take from its place what may not leave it.
		kept, err := protoperm.TreeLandingRefused(ctx, j.drv, j.set, acl.CleanRel(row.src), j.set, acl.CleanRel(row.dst), false, perm.FilesRename)
		if err != nil {
			row.refuse(j.lang, "unchecked", nil)
			return
		}
		if kept.Refused() {
			row.refuse(j.lang, "forbidden", nil)
			return
		}
	}
	// A name that makes a file an encrypted one is the policy's to allow, and
	// may use an approval up: that is one item's rename, not a rule's.
	if e2epolicy.RelocationEncrypts(ctx, nil, row.src, row.dst, true) {
		row.refuse(j.lang, "encrypts", nil)
		return
	}
	// A name another of the items gives up is free by the time it is needed;
	// the job orders its steps for that (ops/rename_batch.go) and asks again.
	if exact[row.dst] {
		return
	}
	// The same name in another case: one file on a disk that ignores case,
	// where it is given up too, and two on a disk that does not, where the
	// other one may be nobody's in this batch. The catalogue knows which.
	if sources[strings.ToLower(row.dst)] {
		n, err := j.h.Store.GetNodeByPath(ctx, j.st.ID, pathkey.Hash(j.st.ID, normalizeDBPath(row.dst)))
		if err == nil && n != nil {
			row.refuse(j.lang, "taken", srvtext.Vars{"name": row.NewName})
		}
		return
	}
	taken, err := destinationTaken(ctx, j.h.Store, j.drv, j.st.ID, row.src, row.dst)
	switch {
	case storage.IsNameTooLong(err):
		j.caught(row, func(w http.ResponseWriter) bool { return writeNameRefusal(w, j.r, err) })
	case err != nil:
		row.refuse(j.lang, "unchecked", nil)
	case taken:
		row.refuse(j.lang, "taken", srvtext.Vars{"name": row.NewName})
	}
}

// renameLookers is how many items are looked at together: on an object store
// each is a request of its own.
const renameLookers = 16

// eachRow runs do for every row, several at a time. do touches its own row
// only.
func eachRow(rows []renameRow, do func(i int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, renameLookers)
	for i := range rows {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			do(i)
		}()
	}
	wg.Wait()
}

// refusalCatcher is a ResponseWriter that keeps a refusal instead of sending
// it.
type refusalCatcher struct {
	header http.Header
	body   bytes.Buffer
}

func (c *refusalCatcher) Header() http.Header {
	if c.header == nil {
		c.header = http.Header{}
	}
	return c.header
}
func (c *refusalCatcher) WriteHeader(int)             {}
func (c *refusalCatcher) Write(b []byte) (int, error) { return c.body.Write(b) }

// said is the refusal's code, in lower case, and its sentence.
func (c *refusalCatcher) said() (code, text string) {
	var b struct {
		Error   string `json:"error"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(c.body.Bytes(), &b) != nil {
		return "", ""
	}
	if code = b.Code; code == "" {
		code = b.Error
	}
	return strings.ToLower(code), b.Message
}
