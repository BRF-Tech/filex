// Package handlers - trash_strays.go
//
// Endpoints (task #586):
//
//	GET  /api/admin/trash/strays?storage_id=N[&after=…]   (admin) files in a storage's trash without an entry
//	POST /api/admin/trash/strays/restore                  (admin) {storage_id, keys, dest}: put them into a folder
//	POST /api/admin/trash/strays/delete                   (admin) {storage_id, keys}: delete them for good
//
// A stray is a file under `.filex-trash/` no row of the catalogue stands for
// (trash.Service.Strays). Nobody knows whose it was or where it lay, so the
// trash listing, which every account reads, says nothing of it: the list is an
// administrator's, of the storages their tenant has. Nothing here runs on its
// own, and each file is judged again right before it is touched.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

// maxStrayBatch is how many files one request restores or deletes. Each is a
// few questions and a move: the page sends a large selection in parts.
const maxStrayBatch = 200

// strayLook is how long one look may take; it then answers what it found and
// where to go on. Inside every timeout a proxy usually has.
const strayLook = 40 * time.Second

type strayReq struct {
	StorageID int64    `json:"storage_id"`
	Keys      []string `json:"keys"`
	// Dest is the folder a restore puts them into, `storage://path`.
	Dest string `json:"dest"`
	// OverrideReason is why a delete takes what the protection period still
	// holds (protected.go).
	OverrideReason string `json:"override_reason"`
	over           bool
}

// strayFailure is one file a restore or a delete did not do: an error code and
// its sentence in the reader's language (apierr).
type strayFailure struct {
	Key     string `json:"key"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

// strayAnswer is what a restore or a delete did, 200 whatever the mix.
type strayAnswer struct {
	Done     int            `json:"done"`
	Failed   int            `json:"failed"`
	Failures []strayFailure `json:"failures"`
	// CanOverride: the protection period held some of them, and the caller may
	// delete them all the same with a reason (protected.go).
	CanOverride bool `json:"can_override,omitempty"`
	// keys are the ones done.
	keys []string
}

func (a *strayAnswer) did(key string) {
	a.Done++
	a.keys = append(a.keys, key)
}

// audit names the place on the request's audit row, and lists what was done
// and what was not, apart.
func (a *strayAnswer) audit(r *http.Request, storageID int64, place string) {
	auth.SetAuditTarget(r.Context(), strconv.FormatInt(storageID, 10), place)
	auth.AddAuditDetail(r.Context(), "done", slices.Clone(a.keys))
	left := make([]string, 0, len(a.Failures))
	for _, f := range a.Failures {
		left = append(left, f.Key)
	}
	auth.AddAuditDetail(r.Context(), "not_done", left)
}

func (a *strayAnswer) fail(r *http.Request, key, code string) { a.failWith(r, key, code, nil) }

func (a *strayAnswer) failWith(r *http.Request, key, code string, params apierr.Params) {
	a.Failed++
	a.Failures = append(a.Failures, strayFailure{Key: key, Error: code, Message: apierr.Text(langOf(r), code, params)})
}

// failErr is fail for what the trash service or the storage answered; what is
// not a refusal goes to the log.
func (a *strayAnswer) failErr(r *http.Request, storageID int64, key string, err error) {
	switch {
	case errors.Is(err, trash.ErrNotStray):
		a.fail(r, key, "stray_gone")
	case errors.Is(err, errKeyFilePlace):
		a.fail(r, key, "stray_key_file")
	case errors.Is(err, ops.ErrNoFreeName), errors.Is(err, storage.ErrTakenMeanwhile), errors.Is(err, storage.ErrOtherSpelling):
		a.fail(r, key, "name_taken")
	default:
		slog.Warn("trash: a file without an entry", slog.Int64("storage", storageID), slog.String("key", key), slog.String("err", err.Error()))
		a.fail(r, key, "internal_error")
	}
}

// errKeyFilePlace refuses an encrypted folder's key file a folder that holds
// anything readable: the whole folder would read as encrypted from then on,
// with every plain file in it.
var errKeyFilePlace = errors.New("trash: a key file only goes where nothing is readable")

// StraysList answers one look at a storage's trash: `{entries: [{key, path,
// name, size, deleted_at}], next, partial, recent, links, storage_id}`.
func (h *Trash) StraysList(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("storage_id"), 10, 64)
	if h.strayStorage(w, r, id) == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), strayLook)
	defer cancel()
	list, err := h.Service.Strays(ctx, id, r.URL.Query().Get("after"))
	if strayPlaceRefused(w, r, err) {
		return
	}
	if err != nil {
		writeInternal(w, r, "StraysList", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		StorageID int64 `json:"storage_id"`
		trash.StrayList
	}{id, list})
}

// StraysDelete deletes the named files for good.
func (h *Trash) StraysDelete(w http.ResponseWriter, r *http.Request) {
	req, st, ok := h.strayRequest(w, r)
	if !ok {
		return
	}
	// Finished even if the client leaves (detachedMutation), like a purge.
	ctx, cancel := detachedMutation(r.Context())
	defer cancel()
	ans := strayAnswer{Failures: []strayFailure{}}
	wait := r.Context()
	for i, key := range req.Keys {
		// Under the row gate, as a restore: no row changes between the last
		// question about them and the delete.
		release, err := rowgate.HoldCtx(wait, st.ID)
		if err != nil {
			// The client left before anything was deleted.
			for _, left := range req.Keys[i:] {
				ans.failErr(r, st.ID, left, err)
			}
			break
		}
		wait = ctx
		if !req.over {
			if e, err := h.Service.Stray(ctx, st.ID, key); err == nil && e.DeletedAt != nil {
				if until, ahead := protectedUntil(ctx, h.Store, *e.DeletedAt); ahead {
					release()
					ans.CanOverride = canOverride(r)
					ans.failWith(r, key, "protected", apierr.Params{"until": until.UTC().Format("2006-01-02")})
					continue
				}
			}
		}
		err = h.Service.PurgeStray(ctx, st.ID, key)
		release()
		if err != nil {
			ans.failErr(r, st.ID, key, err)
			continue
		}
		ans.did(key)
	}
	h.Service.TidyStrays(ctx, st.ID, ans.keys)
	ans.audit(r, st.ID, st.Name)
	writeJSON(w, http.StatusOK, ans)
}

// StraysRestore puts the named files into the folder dest of the same storage.
// A file that was in a deleted folder keeps the way to it (`Acme/sub/a.txt`),
// and one whose name is taken gets the next free one: what is there is never
// replaced.
//
// The file is new to the catalogue: whose it was, its shares, versions and
// comments went with its row. It is scanned like an upload, and nobody is
// notified of a "new file".
func (h *Trash) StraysRestore(w http.ResponseWriter, r *http.Request) {
	req, st, ok := h.strayRequest(w, r)
	if !ok {
		return
	}
	adapter, rel := splitAdapterPath(req.Dest)
	dest := strings.Trim(path.Clean("/"+rel), "/")
	drv, err := h.Service.Resolver(st.ID)
	if err != nil {
		writeInternal(w, r, "StraysRestore", err)
		return
	}
	if gate(w, r, h.ACL, st.ID, writegate.Names(dest)) {
		return
	}
	if adapter != st.Name || !h.folderThere(r.Context(), drv, st.ID, dest) {
		writeError(w, r, http.StatusNotFound, "stray_folder_missing", nil, "code", "FOLDER_MISSING")
		return
	}
	if v := aclCanID(r.Context(), h.ACL, h.Store, st.ID, dest, perm.FilesCreate); !v.ok {
		if !v.WritePerm(w, r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		}
		return
	}
	ctx, cancel := detachedMutation(r.Context())
	defer cancel()
	sy := protocolsync.New(h.Store, h.Index, nil, "").WithResolver(h.Service.Resolver)
	ask := askStorage(ctx, h.Service.Resolver, st.ID).Remembered()
	ans := strayAnswer{Failures: []strayFailure{}}
	wait := r.Context()
	// An encrypted folder's key file goes first: its folder is empty then, and
	// what follows it lands in an encrypted one.
	keys := slices.Clone(req.Keys)
	slices.SortStableFunc(keys, func(a, b string) int { return keyFileFirst(a) - keyFileFirst(b) })
	for i, key := range keys {
		e, err := h.Service.Stray(ctx, st.ID, key)
		if err != nil {
			ans.failErr(r, st.ID, key, err)
			continue
		}
		want := path.Join(dest, e.Path)
		// The names on the way were nobody's choice: each file is judged at the
		// place it would take, and a refusal is that file's.
		j := &judged{}
		if gate(j, r, h.ACL, st.ID, writegate.Writes(want)) {
			ans.refused(r, key, j)
			continue
		}
		if _, enc, err := encryptedRootAt(ctx, h.Store, ask, st.ID, path.Dir(want)); err != nil {
			ans.fail(r, key, "encryption_unknown")
			continue
		} else if enc && keyFileFirst(want) == 0 {
			// A second key inside an encrypted folder: what is below it would
			// answer to two.
			ans.fail(r, key, "stray_key_file")
			continue
		} else if enc && !h.encryptedStray(ctx, drv, key) {
			ans.fail(r, key, "plaintext_into_encrypted")
			continue
		}
		release, err := rowgate.HoldCtx(wait, st.ID)
		if err != nil {
			// The client left before anything moved.
			for _, left := range keys[i:] {
				ans.failErr(r, st.ID, left, err)
			}
			break
		}
		wait = ctx
		err = h.takeStray(ctx, sy, drv, st, key, want)
		release()
		if err != nil {
			ans.failErr(r, st.ID, key, err)
			continue
		}
		ans.did(key)
		if keyFileFirst(key) == 0 {
			// Its folder is an encrypted one now; what was remembered is not so.
			ask = askStorage(ctx, h.Service.Resolver, st.ID).Remembered()
		}
	}
	h.Service.TidyStrays(ctx, st.ID, ans.keys)
	ans.audit(r, st.ID, joinAdapterPath(st.Name, dest))
	writeJSON(w, http.StatusOK, ans)
}

// takeStray moves one file to want, or to the next free name beside it, and
// catalogues it. Under the storage's row gate.
func (h *Trash) takeStray(ctx context.Context, sy *protocolsync.Syncer, drv storage.Driver, st *model.Storage, key, want string) error {
	if keyFileFirst(want) == 0 {
		if plain, err := holdsPlain(ctx, drv, path.Dir(want)); err != nil {
			return err
		} else if plain {
			return errKeyFilePlace
		}
	}
	dst, err := ops.UniqueDestNumbered(ctx, drv, want, func(rel string) bool {
		n, err := h.Store.GetNodeByPath(ctx, st.ID, pathkey.Hash(st.ID, rel))
		return err == nil && n != nil
	})
	if err != nil {
		return err
	}
	if err := h.Service.TakeStray(ctx, st.ID, key, dst); err != nil {
		return err
	}
	var size int64
	kind := mime.TypeByExtension(path.Ext(dst))
	if o, err := drv.Stat(ctx, dst); err == nil {
		size = o.Size
		if o.Mime != "" {
			kind = o.Mime
		}
	}
	// A row that could not be written is the next scan's: the file is there.
	sy.WriteWithoutNotification(ctx, st, dst, size, kind)
	return nil
}

// keyFileFirst sorts an encrypted folder's key file (0) before the rest (1).
// By any case: a storage that does not tell case apart reads it as one.
func keyFileFirst(p string) int {
	if strings.EqualFold(strings.TrimSpace(path.Base(p)), syspath.E2EKeyFile) {
		return 0
	}
	return 1
}

// maxKeyFileLook is how many files holdsPlain reads the head of: a folder with
// more is not judged, and takes no key file.
const maxKeyFileLook = 1000

// holdsPlain reports whether dir holds anything an encrypted folder would not:
// a file that is not ciphertext, a link, another encrypted folder. An empty
// folder, one that is not there, and one whose files were put back before
// their key file hold nothing of the kind.
func holdsPlain(ctx context.Context, drv storage.Driver, dir string) (bool, error) {
	if dir = strings.Trim(path.Clean("/"+dir), "/"); dir == "" {
		return true, nil // the storage's root holds the trash at least
	}
	left := maxKeyFileLook
	return plainBelow(ctx, drv, dir, 0, &left)
}

func plainBelow(ctx context.Context, drv storage.Driver, dir string, depth int, left *int) (bool, error) {
	if depth > storage.MaxWalkDepth {
		return true, nil
	}
	in, err := drv.List(ctx, dir)
	if err != nil && !storage.Gone(err) {
		return false, err
	}
	for _, o := range in {
		name := path.Base(strings.Trim(o.Name, "/"))
		at := path.Join(dir, name)
		plain := false
		switch {
		case o.Kind == storage.KindFile && name == syspath.KeepMarker:
			continue
		case storage.LinkObject(o) || keyFileFirst(name) == 0:
			return true, nil
		case o.Kind == storage.KindDirectory:
			plain, err = plainBelow(ctx, drv, at, depth+1, left)
		default:
			if *left--; *left < 0 {
				return true, nil
			}
			plain, err = plainFile(ctx, drv, at)
		}
		if plain || err != nil {
			return plain, err
		}
	}
	return false, nil
}

// plainFile: the file does not belong in an encrypted folder.
func plainFile(ctx context.Context, drv storage.Driver, p string) (bool, error) {
	rc, err := drv.Read(ctx, p)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	head, _, err := peekHead(rc)
	return err == nil && !belongsInEncrypted(p, head), err
}

// encryptedStray: the file is ciphertext, or belongs to an encrypted folder.
func (h *Trash) encryptedStray(ctx context.Context, drv storage.Driver, key string) bool {
	plain, err := plainFile(ctx, drv, key)
	return err == nil && !plain
}

// refused is fail with what gate wrote.
func (a *strayAnswer) refused(r *http.Request, key string, j *judged) {
	var body struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(j.body.Bytes(), &body) != nil || body.Message == "" {
		a.fail(r, key, "internal_error")
		return
	}
	a.Failed++
	a.Failures = append(a.Failures, strayFailure{Key: key, Error: body.Error, Message: body.Message})
}

// folderThere: dest is the storage's root, or a folder the catalogue or the
// storage knows.
func (h *Trash) folderThere(ctx context.Context, drv storage.Driver, storageID int64, dest string) bool {
	if dest == "" {
		return true
	}
	if n, err := h.Store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, dest)); err == nil && n != nil {
		return n.Type == model.NodeTypeDirectory
	}
	if o, err := drv.Stat(ctx, dest); err == nil {
		return o.Kind == storage.KindDirectory
	}
	in, err := drv.List(ctx, dest)
	return err == nil && len(in) > 0
}

// strayStorage is the storage a request names, judged for the caller. nil: a
// refusal was written. An embedded client's root is refused altogether: a
// stray has no place to be judged inside it by.
func (h *Trash) strayStorage(w http.ResponseWriter, r *http.Request, id int64) *model.Storage {
	if h.Service == nil || h.Service.Resolver == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "trash service unavailable"})
		return nil
	}
	if _, rooted := confine.CallerRoot(r.Context()); rooted {
		confine.Refuse(w)
		return nil
	}
	if id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing storage_id"})
		return nil
	}
	if !ownsStorage(w, r, id, "storage") {
		return nil
	}
	st, err := h.Store.GetStorage(r.Context(), id)
	if err != nil || st == nil {
		notFound(w, "storage")
		return nil
	}
	return st
}

// strayRequest reads and judges a restore's or a delete's body.
func (h *Trash) strayRequest(w http.ResponseWriter, r *http.Request) (strayReq, *model.Storage, bool) {
	var req strayReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return req, nil, false
	}
	over, ok := override(w, r, req.OverrideReason)
	if !ok {
		return req, nil, false
	}
	req.over = over
	st := h.strayStorage(w, r, req.StorageID)
	if st == nil {
		return req, nil, false
	}
	if len(req.Keys) == 0 || len(req.Keys) > maxStrayBatch {
		writeError(w, r, http.StatusBadRequest, "stray_batch", apierr.Params{"max": strconv.Itoa(maxStrayBatch)}, "max", maxStrayBatch)
		return req, nil, false
	}
	if st.ReadOnly {
		writeError(w, r, http.StatusForbidden, "read_only", apierr.Params{"storage": st.Name}, "code", "READ_ONLY")
		return req, nil, false
	}
	if err := h.Service.StrayPlace(r.Context(), st.ID); err != nil {
		if !strayPlaceRefused(w, r, err) {
			writeInternal(w, r, "Strays", err)
		}
		return req, nil, false
	}
	return req, st, true
}

// strayPlaceRefused writes the refusal of a storage whose trash is not its own
// alone. ⚠ It does not say whose else: that may be another tenant's.
func strayPlaceRefused(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, trash.ErrSharedTrash) {
		return false
	}
	writeError(w, r, http.StatusConflict, "stray_shared", nil, "code", "SHARED_TRASH")
	return true
}
