package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/archivecli"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
	"github.com/brf-tech/filex/backend/internal/zipstream"
)

// Archive handles zip-listing, zip-extract, and zip-create operations.
//
// All zip ops materialize the source archive to a tmp file (since
// archive/zip needs an io.ReaderAt + Seeker), then stream extracts back
// to storage.
type Archive struct {
	Store           db.Store
	StorageResolver func(int64) (storage.Driver, error)
	ACL             *acl.Resolver
	// Body resolves where a member's bytes are: the driver, or filex's
	// staging area while a staged upload is still transferring. Nil-safe.
	Body *filebody.Resolver
	// Index and Thumbs feed the shared catalogue bookkeeper below. Both
	// optional.
	Index  *search.Index
	Thumbs *thumb.Pipeline
	// Tickets holds the minted "download this selection as one archive"
	// authorizations (archive_download.go). Nil disables that endpoint pair
	// rather than crashing it.
	Tickets *archiveTicketStore
	// Engine supplies optional 7-Zip/RAR processing and the live archive
	// policy. Nil keeps the historical built-in ZIP-only behaviour.
	Engine *archivecli.Service
	// Ops moves expensive archive creation out of the request. Nil retains the
	// synchronous path for lightweight embedders and focused handler tests.
	Ops *ops.Service
	// Files streams the one file a `"mode":"file"` link names (the browser's
	// drag-out link, download_link.go). Nil answers that mode with 503.
	Files FileLinkStreamer
	// MultiTenant decides whether a link's redeem is held to the tenant host
	// it was minted on and to its owner's tenant scope.
	MultiTenant bool
	// E2EPolicy is who may encrypt (e2e_policy_gate.go): extraction skips a
	// member that would create a key file or a `.fxe`, and add and create
	// refuse a new archive under such a name. nil = not wired.
	E2EPolicy *e2epolicy.Service
}

// AttachSearchIndex / AttachThumbs wire the two optional halves of the
// bookkeeper.
func (a *Archive) AttachSearchIndex(i *search.Index) { a.Index = i }

// AttachThumbs wires thumbnail generation for extracted members.
func (a *Archive) AttachThumbs(p *thumb.Pipeline) { a.Thumbs = p }

// sync returns the shared catalogue bookkeeper (internal/protocolsync) — row,
// search index, thumbnail, write hook and realtime change frame in one call.
//
// ⚠ Extract and Add wrote bytes to the driver and then did NOTHING ELSE: no
// node row, no index document, no event, no frame. The file existed on the
// storage and was invisible to every read path in filex until the next
// periodic sync walked the folder — which on an `ondemand` storage is never.
// Origin is "manager" because these two endpoints are the browser file
// manager's own Extract/Compress, reached from the SPA under a user session;
// they are not a new protocol.
func (a *Archive) sync() *protocolsync.Syncer {
	return protocolsync.New(a.Store, a.Index, a.Thumbs, writehook.OriginManager).WithResolver(a.StorageResolver)
}

// storageRow fetches the storage record the bookkeeper needs. A miss returns
// nil and every caller degrades to "bytes written, catalogue not updated" —
// which is exactly the old behaviour, so a lookup failure cannot make things
// worse than they were.
func (a *Archive) storageRow(ctx context.Context, id int64) *model.Storage {
	st, err := a.Store.GetStorage(ctx, id)
	if err != nil {
		return nil
	}
	return st
}

// AttachBody wires the byte-source resolver so a file that is still being
// transferred can be zipped/extracted like any other.
func (a *Archive) AttachBody(b *filebody.Resolver) { a.Body = b }

// AttachArchiveEngine wires optional external archive providers.
func (a *Archive) AttachArchiveEngine(engine *archivecli.Service) { a.Engine = engine }

// AttachOps wires the shared long-running file-operation queue.
func (a *Archive) AttachOps(service *ops.Service) { a.Ops = service }

// NewArchive constructs an Archive handler.
func NewArchive(store db.Store, resolver func(int64) (storage.Driver, error)) *Archive {
	return &Archive{Store: store, StorageResolver: resolver}
}

// AttachACL wires the RBAC resolver: list needs ≥viewer on the archive,
// extract/add need ≥editor on the write target (+ ≥viewer on sources read).
func (a *Archive) AttachACL(r *acl.Resolver) { a.ACL = r }

// archiveRequest is the union body for /api/files/archive/{list,extract,add}.
type archiveRequest struct {
	StorageID int64      `json:"storage_id"`
	Path      string     `json:"path"`
	Members   []string   `json:"members,omitempty"`
	DestDir   string     `json:"dest,omitempty"`
	Files     []addEntry `json:"files,omitempty"`
	Password  string     `json:"password,omitempty"`
	// keyless: the request came through an AI door (ai_doors.go), which
	// holds no encryption key - landing.target skips an encrypted folder's
	// key file then. Set from the request's context, never from the body.
	keyless bool
}

// addEntry is one source for /archive/add.
//
// Source is the path inside the storage to read from; Name is the
// destination path inside the zip.
type addEntry struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// archiveListEntry is the wire format for /archive/list responses.
type archiveListEntry struct {
	Name  string    `json:"name"`
	Size  int64     `json:"size"`
	Mtime time.Time `json:"mtime"`
	IsDir bool      `json:"is_dir"`
}

// archiveOutOfRoot answers 403 when one of rels on storageID lies outside a
// `root:` caller's folder, and reports whether it did - the archive routes'
// own line behind confine.Middleware.
//
// ⚠⚠ The middleware learned the archive routes' keys only on 2026-10-01: it
// rewrote `path` and nothing else here, so a `root:` token packed files from
// outside its folder into an archive inside it (`sources` of create, and
// `files[].source` of add) and extracted outside it (`dest`). Every path an
// archive route reads is asked here as well, so a key the middleware does not
// know is not a way out again (lesson #543).
func archiveOutOfRoot(w http.ResponseWriter, r *http.Request, store db.Store, storageID int64, rels ...string) bool {
	for _, rel := range rels {
		if !rootAllows(r.Context(), store, storageID, strings.Trim(rel, "/")) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": confine.ErrOutOfRoot.Error()})
			return true
		}
	}
	return false
}

// List enumerates archive members.
func (a *Archive) List(w http.ResponseWriter, r *http.Request) {
	var req archiveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing path"})
		return
	}
	storageID, rel, err := a.resolveStorage(r.Context(), req.StorageID, req.Path)
	if err != nil {
		writeArchiveStorageRefusal(w, err)
		return
	}
	req.StorageID = storageID
	req.Path = rel
	if archiveOutOfRoot(w, r, a.Store, storageID, rel) {
		return
	}
	if !aclAllowID(r.Context(), a.ACL, a.Store, storageID, rel, acl.LevelViewer) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		return
	}
	if refuseUnavailableID(w, r, a.Store, storageID, rel) {
		return
	}
	tmp, err := a.fetchToTemp(r, req.StorageID, req.Path)
	if err != nil {
		writeInternal(w, r, "List", err)
		return
	}
	defer os.Remove(tmp)
	if a.Engine != nil && needsArchiveEngine(req.Path, req.Password) {
		entries, err := a.Engine.ListAs(r.Context(), tmp, req.Path, req.Password)
		if err != nil {
			writeArchiveProviderError(w, err)
			return
		}
		if req.Password == "" && archiveEntriesEncrypted(entries) {
			writeArchiveProviderError(w, archivecli.ErrPasswordRequired)
			return
		}
		if req.Password != "" {
			if err := a.Engine.TestAs(r.Context(), tmp, req.Path, req.Password); err != nil {
				writeArchiveProviderError(w, err)
				return
			}
		}
		policy := a.Engine.Policy(r.Context())
		if len(entries) > policy.MaxEntries {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "archive contains too many entries", "max": policy.MaxEntries})
			return
		}
		var total int64
		for _, entry := range entries {
			total += entry.Size
		}
		if total > policy.MaxExpandedBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "archive expands beyond the configured limit", "max_bytes": policy.MaxExpandedBytes})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
		return
	}

	zr, err := zip.OpenReader(tmp)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "not a zip: " + err.Error()})
		return
	}
	defer zr.Close()
	if zipHasEncryptedMembers(zr.File) {
		writeArchiveProviderError(w, archivecli.ErrPasswordRequired)
		return
	}

	out := make([]archiveListEntry, 0, len(zr.File))
	// A name in a DOS code page is listed decoded (zip_names.go); the
	// extraction decodes it the same way, so the name a person selects is
	// the name that is extracted.
	names := zipNamesFor(r.Context())
	for _, f := range zr.File {
		name := names.name(f)
		out = append(out, archiveListEntry{
			Name:  name,
			Size:  int64(f.UncompressedSize64),
			Mtime: f.Modified,
			IsDir: strings.HasSuffix(name, "/"),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}

// Extract pulls members out of an archive into the destination directory.
//
// DestDir is interpreted on the SAME storage as the source. Members
// defaults to "all" when empty.
func (a *Archive) Extract(w http.ResponseWriter, r *http.Request) {
	var req archiveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing path"})
		return
	}
	req.keyless = keylessDoor(r.Context())
	storageID, rel, err := a.resolveStorage(r.Context(), req.StorageID, req.Path)
	if err != nil {
		writeArchiveStorageRefusal(w, err)
		return
	}
	req.StorageID = storageID
	req.Path = rel
	if req.DestDir != "" {
		destStorageID, destRel, err := a.resolveStorage(r.Context(), storageID, req.DestDir)
		if err != nil || destStorageID != storageID {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "archive destination must be on the same storage"})
			return
		}
		req.DestDir = destRel
	}
	drv, err := a.StorageResolver(req.StorageID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad storage"})
		return
	}
	writer, ok := drv.(storage.Writer)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "storage not writable"})
		return
	}
	dest := req.DestDir
	if dest == "" {
		dest = path.Dir(req.Path)
	}
	dest = "/" + strings.TrimLeft(path.Clean("/"+dest), "/")
	req.DestDir = dest
	// The archive is read from its path and the members land under dest: both
	// inside a `root:` caller's folder.
	if archiveOutOfRoot(w, r, a.Store, req.StorageID, req.Path, dest) {
		return
	}

	// The archive is read and the destination gains files: both named, not
	// changed. Each member is judged where it lands, below.
	if gate(w, r, a.ACL, req.StorageID, writegate.Names(req.Path), writegate.Names(dest)) {
		return
	}
	// Authorization stays at submission time. The worker restores the actor on
	// its context, and each member is asked where it lands as that person
	// (landing.refuses): what an archive holds is not known here.
	// RBAC: reading the archive needs ≥viewer; extracting adds files to dest →
	// files.create there (≥editor).
	if !aclAllowID(r.Context(), a.ACL, a.Store, req.StorageID, strings.Trim(req.Path, "/"), acl.LevelViewer) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		return
	}
	// Neither the archive nor the folder it unpacks into may be an entry the
	// storage could not answer for (issue #104).
	if refuseUnavailableID(w, r, a.Store, req.StorageID, strings.Trim(req.Path, "/")) ||
		refuseUnavailableID(w, r, a.Store, req.StorageID, strings.Trim(dest, "/")) {
		return
	}
	if v := aclCanID(r.Context(), a.ACL, a.Store, req.StorageID, strings.Trim(dest, "/"), perm.FilesCreate); !v.ok {
		if !v.WritePerm(w, r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		}
		return
	}
	// What is inside an archive the caller may not download does not come out
	// where they could (downloadLift): refused here when the destination
	// folder itself allows it, and asked again of every member where it lands
	// (landing.withholds), for a rule that names some names only.
	if refuseDownloadLift(w, r, a.ACL, a.Store, nil, req.StorageID, req.Path, req.StorageID, dest) {
		return
	}

	tmp, err := a.fetchToTemp(r, req.StorageID, req.Path)
	if err != nil {
		writeInternal(w, r, "Extract", err)
		return
	}
	plan, err := a.inspectArchive(r.Context(), tmp, req)
	if err != nil {
		_ = os.Remove(tmp)
		writeArchiveProviderError(w, err)
		return
	}

	if a.Ops != nil {
		jobReq := req
		jobTmp := tmp
		var actor *model.User
		if current := auth.UserFrom(r.Context()); current != nil {
			copy := *current
			actor = &copy
		}
		op, err := a.Ops.SubmitJobWithCleanup(r.Context(), ops.OpArchiveExtract, req.StorageID,
			[]string{req.Path}, dest, max(1, plan.files),
			func(ctx context.Context, progress func(done int)) error {
				if actor != nil {
					ctx = auth.WithUser(ctx, actor)
				}
				res, err := a.extractArchive(ctx, jobReq, drv, writer, jobTmp, plan.external, progress)
				if err != nil {
					return err
				}
				// Members left out for their names: the job finished, and
				// says which (archiveSkipsError - the op row ends partial).
				if skips := skipsFromResult(res); skips.count() > 0 {
					return &archiveSkipsError{skips: skips}
				}
				return nil
			}, func() { _ = os.Remove(jobTmp) })
		if err != nil {
			_ = os.Remove(tmp)
			writeInternal(w, r, "Extract", err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"op": op})
		return
	}

	defer os.Remove(tmp)
	result, err := a.extractArchive(r.Context(), req, drv, writer, tmp, plan.external, func(int) {})
	if err != nil {
		writeArchiveProviderError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type archiveExtractPlan struct {
	external bool
	files    int
}

// inspectArchive deliberately runs before an extraction job is accepted. It
// provides the total for honest progress and, crucially, reports encrypted
// archives while the initiating request is still alive so the client can ask
// for a password and retry instead of queuing a doomed background operation.
func (a *Archive) inspectArchive(ctx context.Context, archivePath string, req archiveRequest) (archiveExtractPlan, error) {
	wanted := make(map[string]bool, len(req.Members))
	for _, member := range req.Members {
		wanted[member] = true
	}
	count := func(name string, isDir bool) bool {
		if isDir {
			return false
		}
		return len(wanted) == 0 || wanted[name] || wanted[strings.TrimSuffix(name, "/")]
	}
	checkExternal := func() (archiveExtractPlan, error) {
		if a.Engine == nil {
			return archiveExtractPlan{}, archivecli.ErrUnavailable
		}
		entries, err := a.Engine.ListAs(ctx, archivePath, req.Path, req.Password)
		if err != nil {
			return archiveExtractPlan{}, err
		}
		if req.Password == "" && archiveEntriesEncrypted(entries) {
			return archiveExtractPlan{}, archivecli.ErrPasswordRequired
		}
		if req.Password != "" {
			if err := a.Engine.TestAs(ctx, archivePath, req.Path, req.Password); err != nil {
				return archiveExtractPlan{}, err
			}
		}
		if err := archivecli.Preflight(entries, a.Engine.Policy(ctx)); err != nil {
			return archiveExtractPlan{}, err
		}
		files := 0
		for _, entry := range entries {
			if count(entry.Name, entry.IsDir) {
				files++
			}
		}
		return archiveExtractPlan{external: true, files: files}, nil
	}

	if needsArchiveEngine(req.Path, req.Password) {
		return checkExternal()
	}
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return archiveExtractPlan{}, fmt.Errorf("%w: not a zip: %v", archivecli.ErrUnsupported, err)
	}
	defer zr.Close()
	if zipHasEncryptedMembers(zr.File) {
		if req.Password == "" {
			return archiveExtractPlan{}, archivecli.ErrPasswordRequired
		}
		return checkExternal()
	}
	var expanded uint64
	files := 0
	names := zipNamesFor(ctx)
	for _, file := range zr.File {
		name := names.name(file)
		if _, err := sanitizeZipPath(name); err != nil {
			return archiveExtractPlan{}, fmt.Errorf("%w: archive contains an unsafe member path", archivecli.ErrUnsupported)
		}
		mode := file.Mode()
		if mode&os.ModeSymlink != 0 || (!mode.IsRegular() && !mode.IsDir()) {
			return archiveExtractPlan{}, fmt.Errorf("%w: archive contains a link or special entry", archivecli.ErrUnsupported)
		}
		if file.UncompressedSize64 > ^uint64(0)-expanded {
			return archiveExtractPlan{}, fmt.Errorf("%w: extraction limit exceeded", archivecli.ErrLimits)
		}
		expanded += file.UncompressedSize64
		if count(name, strings.HasSuffix(name, "/")) {
			files++
		}
	}
	if a.Engine != nil {
		policy := a.Engine.Policy(ctx)
		if len(zr.File) > policy.MaxEntries || expanded > uint64(policy.MaxExpandedBytes) {
			return archiveExtractPlan{}, fmt.Errorf("%w: extraction limit exceeded", archivecli.ErrLimits)
		}
	}
	return archiveExtractPlan{files: files}, nil
}

func archiveEntriesEncrypted(entries []archivecli.Entry) bool {
	for _, entry := range entries {
		if entry.Encrypted {
			return true
		}
	}
	return false
}

func (a *Archive) extractArchive(ctx context.Context, req archiveRequest, drv storage.Driver, writer storage.Writer, archivePath string, external bool, progress func(int)) (map[string]any, error) {
	if external {
		return a.extractExternal(ctx, req, drv, writer, archivePath, progress)
	}
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("not a zip: %w", err)
	}
	defer zr.Close()
	wanted := map[string]bool{}
	for _, member := range req.Members {
		wanted[member] = true
	}
	land := a.newLanding(ctx, req, drv, writer, progress)
	names := zipNamesFor(ctx)
	for _, file := range zr.File {
		if err := ctx.Err(); err != nil {
			return land.result(), err
		}
		name := names.name(file)
		if len(wanted) > 0 && !wanted[name] && !wanted[strings.TrimSuffix(name, "/")] {
			continue
		}
		if strings.HasSuffix(name, "/") {
			land.dir(name)
			continue
		}
		if err := land.file(name, int64(file.UncompressedSize64), file.Open); err != nil {
			return land.result(), err
		}
	}
	return land.finish()
}

// landing is where every extracted member arrives, whichever reader produced
// it — archive/zip here, or the private workspace that 7-Zip and the TAR
// reader fill (archive_external.go). ⚠ One place on purpose: #48's workspace
// path first carried its own copy of this loop without the write gate, and a
// .7z replaced a document under signature and planted `.versions/…` (the
// break test TestLocks_SevenZipExtractionHonoursAFreezeAndTheReservedNames).
type landing struct {
	a        *Archive
	ctx      context.Context
	req      archiveRequest
	drv      storage.Driver
	writer   storage.Writer
	mkdirer  storage.Mkdirer
	st       *model.Storage
	sy       *protocolsync.Syncer
	locks    writegate.Locks
	progress func(int)
	keys     []string
	// parents: create each file's folder first. The workspace path lists
	// files only (a folder is implied by its members); a ZIP names its own.
	parents bool
	// refused counts members the pre-write snapshot guard turned away, kept
	// distinct from every other skip. The other skips are permanent and
	// user-caused -- a zip-slip entry, a kind conflict -- and retrying changes
	// nothing. A guard refusal is transient and system-caused (the object
	// store is unreachable, say). Folding the two together would answer
	// 200 {"count":0,"keys":[]} for a wholesale outage, with nothing telling
	// the caller anything had gone wrong at all.
	refused int
	// locked counts members that would have landed on a document an app has
	// frozen (writegate) — skipped, and said, rather than written over it.
	locked int
	// skips are the members left out for their NAME (task #238): a path
	// that leaves the destination, one no door may create (leafname: `...`,
	// a NUL, a control character), one longer than the storage holds. Listed
	// one by one in the answer (archive_skips.go).
	skips memberSkips
	// withheld counts members of an archive the caller may not download that
	// would have landed where they could (withholds) — skipped, and said.
	withheld int
	// set is the caller's on the storage, for withholds and refuses; noSet
	// is true when it could not be loaded, and then every member stays out.
	set   *acl.Set
	noSet bool
	// ask looks on the storage for a key file the catalogue has not met.
	ask askMarker
}

func (a *Archive) newLanding(ctx context.Context, req archiveRequest, drv storage.Driver, writer storage.Writer, progress func(int)) *landing {
	l := &landing{
		a: a, ctx: ctx, req: req, drv: drv, writer: writer,
		st: a.storageRow(ctx, req.StorageID), sy: a.sync(),
		progress: progress, keys: make([]string, 0),
	}
	l.ask = askStorage(ctx, func(int64) (storage.Driver, error) { return drv, nil }, req.StorageID).Remembered()
	l.mkdirer, _ = drv.(storage.Mkdirer)
	if a.ACL != nil {
		l.locks = a.ACL.Locks(ctx, req.StorageID)
		set, err := callerSetOn(ctx, a.ACL, a.Store, req.StorageID)
		l.set, l.noSet = set, err != nil
	}
	return l
}

// withholds reports whether a member landing at target would put what is
// inside an archive the caller may not download where they could download it
// (protoperm.DownloadLifted, the rule copies and moves ask). Judged as the
// person who asked, in the request and in the queued job alike.
func (l *landing) withholds(target string) bool {
	if l.a.ACL == nil {
		return false
	}
	return l.noSet || protoperm.DownloadLifted(l.set, l.req.Path, l.set, target)
}

// refuses asks whether the person who asked may write member name at target,
// and leaves it out with the reason when not (memberRefusal). Asked of every
// member where it lands, in the request and in the queued job alike: the
// folder unpacked into was asked once, and says nothing of a file already
// there, of a subfolder the role keeps closed or of a file type it blocks.
func (l *landing) refuses(name, target string, refusal func(*acl.Set, string, func() bool) string) bool {
	if l.a.ACL == nil {
		return false
	}
	reason := skipNoPermission
	if !l.noSet {
		reason = refusal(l.set, target, func() bool { return storage.Exists(l.ctx, l.drv, target) })
	}
	if reason == "" {
		return false
	}
	slog.Warn("archive: skipped a member the account may not write", slog.String("why", reason))
	l.skips.add(name, reason)
	return true
}

// target judges where member name would land, or says why it does not.
func (l *landing) target(name string) (string, bool) {
	safeRel, err := sanitizeZipPath(name)
	if err != nil {
		slog.Warn("archive: skipped zip-slip entry", slog.String("name", name), slog.String("err", err.Error()))
		l.skips.add(name, skipUnsafePath)
		return "", false
	}
	// Every name on the way through the one name rule every door asks
	// (leafname, task #238): an archive is a door too, and `...` or a NUL in
	// a member name must not make a file no other request can open.
	if err := leafname.CheckPath(safeRel); err != nil {
		slog.Warn("archive: skipped a member for its name", slog.String("why", err.Error()))
		l.skips.add(name, skipNameNotAllowed)
		return "", false
	}
	target := path.Join(l.req.DestDir, safeRel)
	// A member under one of filex's own names (`.versions/…`, `.thumbs/`,
	// a `.keepdir`) is skipped like a zip-slip entry: the destination is
	// fine, this one member is not — and extracting it would put files
	// where nobody can ever see them. So is a member that would land on a
	// document an app has frozen (measured before writegate: an archive
	// holding `Sozlesmeler/NDA.docx` replaced the document under
	// signature).
	// Through an AI door (ai_doors.go) the extraction holds no key either:
	// an encrypted folder's key file is one of the names skipped, as the AI
	// surface's own file_unzip skips it.
	t := writegate.Writes(target)
	if l.req.keyless {
		t = keyless(t)
	}
	if gerr := writegate.Check(l.locks, 0, t); gerr != nil {
		slog.Warn("archive: skipped member", slog.String("name", name), slog.String("why", gerr.Error()))
		if errors.Is(gerr, writegate.ErrLocked) {
			l.locked++
		}
		return "", false
	}
	// Defense in depth: ensure the joined target stays under dest.
	if !strings.HasPrefix(target+"/", strings.TrimRight(l.req.DestDir, "/")+"/") {
		slog.Warn("archive: target escapes dest after join", slog.String("target", target))
		return "", false
	}
	return target, true
}

// inEncrypted is the encrypted folder what lands at target lands in, "" and
// false when it is none.
func (l *landing) inEncrypted(target string) (string, bool, error) {
	return encryptedRootAt(l.ctx, l.a.Store, l.ask, l.req.StorageID, path.Dir(target))
}

// unknown leaves a member out because nobody could say whether it would land
// in an encrypted folder. Counted with the refusals trying again may mend.
func (l *landing) unknown(err error) {
	slog.Warn("archive: skipped a member: encrypted folder lookup", slog.String("err", err.Error()))
	l.refused++
}

// skipEncrypted leaves a member out for the encrypted folder root it would
// land in. That the folder is encrypted is said only to somebody who may see
// it.
func (l *landing) skipEncrypted(name, root string) {
	reason := skipNotExtracted
	if aclAllowID(l.ctx, l.a.ACL, l.a.Store, l.req.StorageID, root, acl.LevelViewer) {
		reason = skipEncryptedFolder
	}
	l.skips.add(name, reason)
}

// dirBelongs reports whether the member folder target may be made. In a folder
// whose names are encrypted a readable one is left out and said. A vault's
// folders are made for the files in them (file, below), never on their own.
func (l *landing) dirBelongs(name, target string) bool {
	root, enc, err := l.inEncrypted(target)
	if err != nil {
		l.unknown(err)
		return false
	}
	if !enc {
		return true
	}
	below := strings.Split(strings.Trim(strings.TrimPrefix(strings.Trim(target, "/"), root), "/"), "/")
	key := readSmall(l.ctx, l.drv, strings.Trim(path.Join(root, e2e.MarkerName), "/"))
	if _, isVault, _ := e2e.ParseVaultKeyFile(key); isVault {
		if below[0] != "v" {
			l.skipEncrypted(name, root)
		}
		return false
	}
	if len(key) > 0 && !e2e.NamesEncrypted(key) {
		return true
	}
	for _, seg := range below {
		if !e2e.LooksEncryptedName(seg) {
			l.skipEncrypted(name, root)
			return false
		}
	}
	return true
}

func (l *landing) dir(name string) {
	target, ok := l.target(name)
	if !ok || l.mkdirer == nil {
		return
	}
	if l.refuses(name, target, folderRefusal) {
		return
	}
	if !l.dirBelongs(name, target) {
		return
	}
	if kerr := storage.EnsureDirTarget(l.ctx, l.drv, target); kerr != nil {
		slog.Warn("archive: skipped folder colliding with a file",
			slog.String("target", target), slog.String("err", kerr.Error()))
		return
	}
	_ = l.mkdirer.Mkdir(l.ctx, target)
	if l.st != nil {
		l.sy.Mkdir(l.ctx, l.st, target)
	}
}

// file lands one regular member. Only a cancellation is returned as an
// error; every other failure skips the member and the rest carry on.
func (l *landing) file(name string, size int64, open func() (io.ReadCloser, error)) error {
	target, ok := l.target(name)
	if !ok {
		return nil
	}
	// Not the member's name in the line: its name can say as much as its
	// contents.
	if l.withholds(target) {
		slog.Warn("archive: skipped a member the download rule keeps in the archive")
		l.withheld++
		return nil
	}
	// An archive carrying both `X` and `X/y` would recreate the collision
	// this guard exists to stop — skip the member, extract the rest.
	if kerr := storage.EnsureFileTarget(l.ctx, l.drv, target); kerr != nil {
		if reason := reasonOfWrite(kerr); reason != "" {
			l.skips.add(name, reason)
		}
		slog.Warn("archive: skipped member colliding with what is there",
			slog.String("target", target), slog.String("err", kerr.Error()))
		return nil
	}
	existed := storage.Exists(l.ctx, l.drv, target)
	if l.refuses(name, target, memberRefusal) {
		return nil
	}
	// A member that would CREATE an encrypted folder's key file or a `.fxe`
	// is skipped like one of filex's own names (e2e_policy_gate.go). The
	// worker restored the person who asked on ctx, so it is judged as theirs,
	// in the request and in the queued job alike.
	// Neither line names the member: its name can say as much as its contents.
	// An undecided rule was logged where it was asked (e2epolicy.DoorError).
	if eerr := checkE2EWrite(l.ctx, l.a.E2EPolicy, l.drv, auth.UserFrom(l.ctx), l.st, target); eerr != nil {
		if !isE2EUndecided(eerr) {
			slog.Warn("archive: skipped a member the encryption rule refused", slog.String("why", eerr.Error()))
		}
		return nil
	}
	if existed && path.Base(target) == e2e.MarkerName {
		l.keyFileThere(name, target, open)
		return nil
	}
	// ⚠ Where the MEMBER lands, not only the folder unpacked into: an archive
	// holding `Secret/a.txt` meets an encrypted `Secret` that is already there.
	encRoot, encrypted, err := l.inEncrypted(target)
	if err != nil {
		l.unknown(err)
		return nil
	}
	// Another folder's key file: encrypted folders do not nest
	// (e2e.ErrNestedEncrypted), so it stays out and is said.
	if encrypted && path.Base(target) == e2e.MarkerName && strings.Trim(path.Dir("/"+strings.Trim(target, "/")), "/") != encRoot {
		l.skipEncrypted(name, encRoot)
		return nil
	}
	if encrypted {
		rc, err := open()
		if err != nil {
			slog.Warn("archive: member open", slog.String("err", err.Error()))
			return nil
		}
		head, whole, err := peekHead(rc)
		_ = whole.Close()
		if err != nil {
			slog.Warn("archive: member read", slog.String("err", err.Error()))
			return nil
		}
		if !belongsInEncrypted(target, nil) {
			err := e2e.ErrNotSealed
			if belongsInEncrypted(target, head) {
				if rc, err = open(); err == nil {
					err = e2e.CheckSealed(rc)
					_ = rc.Close()
				}
			}
			if errors.Is(err, e2e.ErrNotSealed) {
				l.skipEncrypted(name, encRoot)
				return nil
			}
			if err != nil {
				slog.Warn("archive: member read", slog.String("err", err.Error()))
				return nil
			}
		}
	}
	if (l.parents || encrypted) && l.mkdirer != nil {
		parent := path.Dir(target)
		_ = l.mkdirer.Mkdir(l.ctx, parent)
		if l.st != nil {
			l.sy.Mkdir(l.ctx, l.st, parent)
		}
	}
	// The last moment at which the bytes this member is about to replace
	// still exist -- see writehook/overwrite.go. Counted in `refused`, not
	// folded into the permanent skips above.
	done, kerr := writehook.Overwrite(l.ctx, l.req.StorageID, target)
	defer done()
	if kerr != nil {
		slog.Warn("archive: skipped member refused: snapshot",
			slog.String("target", target), slog.String("err", kerr.Error()))
		l.refused++
		return nil
	}
	rc, err := open()
	if err != nil {
		slog.Warn("archive: member open", slog.String("name", name), slog.String("err", err.Error()))
		return nil
	}
	// This member's own context, for its row: it carries its checksum.
	wctx, err := filesum.Write(l.ctx, l.writer, target, &contextReader{ctx: l.ctx, reader: rc}, size)
	_ = rc.Close()
	if err != nil {
		if l.ctx.Err() != nil {
			removeIncomplete(l.ctx, l.drv, target, existed)
			return l.ctx.Err()
		}
		if reason := reasonOfWrite(err); reason != "" {
			l.skips.add(name, reason)
		}
		slog.Warn("archive: extract write", slog.String("target", target), slog.String("err", err.Error()))
		return nil
	}
	if l.st != nil {
		l.sy.WriteWithoutNotification(wctx, l.st, target, size, mimeByExt(target))
	}
	l.keys = append(l.keys, target)
	l.progress(len(l.keys))
	return nil
}

// keyFileThere is a member that is the key file of a folder that has one. It
// never replaces it: the folder may have been made anew since the archive, and
// with the old key file back nothing in it would open again. The same bytes
// are not worth a word; others are said.
func (l *landing) keyFileThere(name, target string, open func() (io.ReadCloser, error)) {
	const most = 1 << 20 // readSmall's
	if rc, err := open(); err == nil {
		theirs, rerr := io.ReadAll(io.LimitReader(rc, most+1))
		_ = rc.Close()
		ours := readSmall(l.ctx, l.drv, target)
		if rerr == nil && len(ours) > 0 && bytes.Equal(theirs, ours) {
			return
		}
	}
	l.skipEncrypted(name, strings.Trim(path.Dir("/"+strings.Trim(target, "/")), "/"))
}

func (l *landing) result() map[string]any {
	return l.skips.fields(map[string]any{"keys": l.keys, "count": len(l.keys), "refused": l.refused, "locked": l.locked, "withheld": l.withheld})
}

// errArchiveSnapshotRefused: nothing landed, and it was REFUSED rather than
// merely absent from the archive — fail-closed at the batch level, mirroring
// every single-write guard site. Answered 503 SNAPSHOT_FAILED: a 200 here
// would read as "there was nothing to extract" when the truth is "the write
// layer refused everything".
var errArchiveSnapshotRefused = errors.New("could not preserve one or more existing files; nothing was written")

func (l *landing) finish() (map[string]any, error) {
	if len(l.keys) == 0 && l.refused > 0 {
		return nil, errArchiveSnapshotRefused
	}
	l.a.emitArchiveExtracted(l.ctx, l.req.StorageID, l.req.Path, l.req.DestDir, len(l.keys))
	return l.result(), nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func removeIncomplete(ctx context.Context, drv storage.Driver, target string, existed bool) {
	if existed {
		return
	}
	if deleter, ok := drv.(storage.Deleter); ok {
		_ = deleter.Delete(context.WithoutCancel(ctx), target)
	}
}

func zipHasEncryptedMembers(files []*zip.File) bool {
	for _, file := range files {
		if file.Flags&0x1 != 0 {
			return true
		}
	}
	return false
}

// Add packs members into a (new or existing) zip archive on the same storage.
//
// If the destination zip exists, we download it, append the new entries,
// then re-upload. Names are zip-slip protected on the read side.
func (a *Archive) Add(w http.ResponseWriter, r *http.Request) {
	var req archiveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	if req.Path == "" || len(req.Files) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing path or files"})
		return
	}
	storageID, rel, err := a.resolveStorage(r.Context(), req.StorageID, req.Path)
	if err != nil {
		writeArchiveStorageRefusal(w, err)
		return
	}
	req.StorageID = storageID
	req.Path = rel
	// Source paths in `Files[].Source` may also carry adapter prefixes —
	// strip them and assume same storage as the target archive.
	for i := range req.Files {
		_, srcRel := splitAdapterPath(req.Files[i].Source)
		if pathHasDotDot(srcRel) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad path"})
			return
		}
		if srcRel != "" {
			req.Files[i].Source = srcRel
		}
	}
	if archiveOutOfRoot(w, r, a.Store, req.StorageID, req.Path) {
		return
	}
	for _, f := range req.Files {
		if archiveOutOfRoot(w, r, a.Store, req.StorageID, f.Source) {
			return
		}
	}
	if gate(w, r, a.ACL, req.StorageID, writegate.Writes(req.Path)) {
		return
	}
	for _, f := range req.Files {
		if gate(w, r, a.ACL, req.StorageID, writegate.Names(f.Source)) {
			return
		}
	}
	// RBAC: writing the archive needs ≥editor on the target. Each source's
	// bytes go into the archive, so each asks what packing asks
	// (packSourceRefusal: files.download on it), as archive/create does.
	if !aclAllowID(r.Context(), a.ACL, a.Store, req.StorageID, strings.Trim(req.Path, "/"), acl.LevelEditor) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		return
	}
	for _, f := range req.Files {
		if refusePackSource(w, r, a.ACL, a.Store, req.StorageID, strings.Trim(f.Source, "/"), f.Source) {
			return
		}
		if refuseUnavailableID(w, r, a.Store, req.StorageID, strings.Trim(f.Source, "/")) {
			return
		}
	}
	if refuseUnavailableID(w, r, a.Store, req.StorageID, strings.Trim(req.Path, "/")) {
		return
	}
	drv, err := a.StorageResolver(req.StorageID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad storage"})
		return
	}
	writer, ok := drv.(storage.Writer)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "storage not writable"})
		return
	}

	// Try to fetch the existing zip — non-fatal if missing (we just create one).
	var existingMembers []*zip.File
	var existingTmp string
	if tmp, err := a.fetchToTemp(r, req.StorageID, req.Path); err == nil {
		existingTmp = tmp
		zr, zerr := zip.OpenReader(tmp)
		if zerr == nil {
			existingMembers = append(existingMembers, zr.File...)
			defer zr.Close()
		} else {
			slog.Warn("archive: existing zip unreadable, overwriting", slog.String("err", zerr.Error()))
		}
	}
	if existingTmp != "" {
		defer os.Remove(existingTmp)
	}
	// Adding to a zip that is there changes it; writing a new one adds a file.
	addNeed := perm.FilesCreate
	if existingTmp != "" {
		addNeed = perm.FilesModify
	}
	if v := aclCanID(r.Context(), a.ACL, a.Store, req.StorageID, strings.Trim(req.Path, "/"), addNeed); !v.ok {
		if !v.WritePerm(w, r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission"})
		}
		return
	}
	// A new archive under a key file's or a `.fxe`'s name is a new encryption
	// by name (e2e_policy_gate.go); adding to one that is there is not.
	// "There" is the rule's own look — a FILE at the path — not addNeed's
	// "an archive could be read": on some storages a folder reads (a WebDAV
	// server listing a collection on GET).
	if refuseE2EWriteAt(w, r, a.E2EPolicy, drv, a.Store, req.StorageID, req.Path) {
		return
	}

	// The archive is rebuilt here, in plaintext.
	if refusePlaintextInto(w, r, a.Store, askStorage(r.Context(), a.StorageResolver, req.StorageID), req.StorageID, path.Dir(req.Path)) {
		return
	}

	// New tmp file we'll stream the rebuilt archive into.
	tmp, err := os.CreateTemp("", "filex-zip-add-*.zip")
	if err != nil {
		writeInternal(w, r, "Add", err)
		return
	}
	tmpName := tmp.Name()
	// Remove registered BEFORE Close so the defers unwind Close-then-Remove:
	// closed, then deleted, never the reverse. Every early return below
	// (zw.Close, tmp.Seek, EnsureFileTarget, BeforeOverwrite, writer.Write)
	// used to leak this fd -- only the success path closed it. The former
	// trailing `_ = tmp.Close()` is redundant with this and has been dropped.
	defer os.Remove(tmpName)
	defer tmp.Close()

	zw := zip.NewWriter(tmp)
	addedNames := map[string]bool{}
	// The same name given twice is written twice, as it always was; two
	// names that become one saved name are numbered (memberNamer).
	namer := newMemberNamer()
	for _, e := range req.Files {
		safe, _, err := namer.name(e.Name)
		if err != nil {
			continue
		}
		src, err := a.Body.Resolve(r.Context(), drv, req.StorageID, e.Source, nil)
		if err != nil {
			slog.Warn("archive: source resolve", slog.String("source", e.Source), slog.String("err", err.Error()))
			continue
		}
		rc, err := src.Open(r.Context())
		if err != nil {
			slog.Warn("archive: source read", slog.String("source", e.Source), slog.String("err", err.Error()))
			continue
		}
		fw, err := zw.Create(safe)
		if err != nil {
			_ = rc.Close()
			continue
		}
		if _, err := io.Copy(fw, rc); err != nil {
			_ = rc.Close()
			slog.Warn("archive: copy member", slog.String("err", err.Error()))
			continue
		}
		_ = rc.Close()
		addedNames[safe] = true
	}
	for _, f := range existingMembers {
		if addedNames[f.Name] {
			continue // overwrite by name
		}
		fw, err := zw.CreateRaw(&f.FileHeader)
		if err != nil {
			continue
		}
		rc, err := f.OpenRaw()
		if err != nil {
			continue
		}
		_, _ = io.Copy(fw, rc)
	}
	if err := zw.Close(); err != nil {
		writeInternal(w, r, "Add", err)
		return
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		writeInternal(w, r, "Add", err)
		return
	}
	stat, _ := tmp.Stat()
	// Writing the archive onto an existing folder name would leave `X` and
	// `X/…` side by side on an object store (storage.ErrKindConflict).
	if err := storage.EnsureFileTarget(r.Context(), drv, req.Path); err != nil {
		writeDriverErr(w, r, "", err)
		return
	}
	// The last moment at which the bytes this archive is about to replace
	// still exist -- see writehook/overwrite.go.
	done, err := writehook.Overwrite(r.Context(), req.StorageID, req.Path)
	defer done()
	if err != nil {
		writeSnapshotFailed(w, r, "archive add: snapshot", err,
			slog.Int64("storage", req.StorageID), slog.String("path", req.Path))
		return
	}
	// Asked again: packing took its time, and the folder may be encrypted by now.
	if refusePlaintextInto(w, r, a.Store, askStorage(r.Context(), a.StorageResolver, req.StorageID), req.StorageID, path.Dir(req.Path)) {
		return
	}
	wctx, err := filesum.Write(r.Context(), writer, req.Path, tmp, stat.Size())
	if err != nil {
		writeInternal(w, r, "Add", err)
		return
	}
	if st := a.storageRow(r.Context(), req.StorageID); st != nil {
		a.sync().Write(wctx, st, req.Path, stat.Size(), "application/zip")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": req.Path,
		"size": stat.Size(),
	})
}

// errArchiveNoStorage is resolveStorage's answer to an explicit storage id the
// caller's tenant does not have.
var errArchiveNoStorage = errors.New("storage not found")

// writeArchiveStorageRefusal answers a request resolveStorage refused: the 404
// ownsStorage writes for a storage that is not the tenant's, 400 for a path
// that names no storage.
func writeArchiveStorageRefusal(w http.ResponseWriter, err error) {
	if errors.Is(err, errArchiveNoStorage) {
		notFound(w, "storage")
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

// accountReaches reports whether the account ctx runs for still has storageID
// in its tenant. A queued job has no request scope behind it, and a storage can
// change tenants while the job waits (ops.SetTenantGuard asks the same of the
// job's own storages). An install without tenants, or a job without an account,
// is not asked.
func (a *Archive) accountReaches(ctx context.Context, storageID int64) bool {
	if !a.MultiTenant {
		return true
	}
	u := auth.UserFrom(ctx)
	return u == nil || db.AccountReaches(ctx, a.Store, u, storageID)
}

// resolveStorage takes the SFC's `path` (which may be either a bare
// relative path or `<adapter>://<rel>`) plus an optional `storage_id`
// and returns the resolved (storage_id, relative_path) pair.
//
// Order of precedence:
//  1. Explicit `storage_id` in the body (legacy embed.js).
//  2. `<adapter>://` prefix on `path`.
//  3. Fall back to storages[0].
//
// Every storage it returns is one the caller's tenant may reach. A path is
// looked up among the tenant's own storages (tenantstore); an explicit id is
// asked here, in the one place every archive door gets its storage from, so a
// door cannot forget to. Both an id of another tenant and an id that names
// nothing are errArchiveNoStorage for a confined caller.
func (a *Archive) resolveStorage(ctx context.Context, explicitID int64, fullPath string) (int64, string, error) {
	adapter, rel := splitAdapterPath(fullPath)
	// The read side's path guard, as every other door asks it (task #238):
	// the ACL cleans `/` only, while a Windows host's local driver also
	// splits on `\`, so `ok\..\denied` was judged as one name and landed in
	// `denied/`.
	if pathHasDotDot(rel) {
		return 0, "", errors.New("bad path")
	}
	if explicitID > 0 {
		if scope, confined := confinedScope(ctx); confined && !scope.CanAccessStorage(explicitID) {
			return 0, "", errArchiveNoStorage
		}
		return explicitID, strings.Trim(rel, "/"), nil
	}
	storages, err := a.Store.ListEnabledStorages(ctx)
	if err != nil {
		return 0, "", err
	}
	if len(storages) == 0 {
		return 0, "", errors.New("no storages configured")
	}
	if adapter == "" {
		adapter = storages[0].Name
	}
	for _, s := range storages {
		if s.Name == adapter {
			return s.ID, strings.Trim(rel, "/"), nil
		}
	}
	return 0, "", fmt.Errorf("unknown adapter: %s", adapter)
}

// fetchToTemp pulls a remote object into a local tmp file and returns the path.
func (a *Archive) fetchToTemp(r *http.Request, storageID int64, p string) (string, error) {
	drv, err := a.StorageResolver(storageID)
	if err != nil {
		return "", err
	}
	src, err := a.Body.Resolve(r.Context(), drv, storageID, p, nil)
	if err != nil {
		return "", err
	}
	rc, err := src.Open(r.Context())
	if err != nil {
		return "", err
	}
	defer rc.Close()
	tmp, err := os.CreateTemp("", "filex-arc-*.zip")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, rc); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	tmp.Close()
	return tmp.Name(), nil
}

// sanitizeZipPath enforces zip-slip protection. The rule itself is
// archivecli.CleanMemberPath, so the ZIP reader here and the TAR reader there
// clean a member name exactly the same way.
//
// Rules:
//   - Replace backslashes (Windows-authored zips) with forward slashes
//   - Reject absolute paths (drive letters, leading "/")
//   - Reject any path that resolves to "..", "." escapes, or that contains
//     a literal ".." component
//   - Strip leading "./"
//
// Returns the cleaned RELATIVE path or an error.
func sanitizeZipPath(name string) (string, error) {
	return archivecli.CleanMemberPath(name)
}

// memberNamer names the members of an archive filex WRITES - archive create,
// archive add, the agent's zip - which someone unpacks on their own disk:
//
//   - the saved form: a bidi control or a control character becomes `_`
//     (leafname.SavedRune, the rule zipstream.EntryName and a download's file
//     name follow, task #238). Never for a member read OUT of an archive: that
//     lands in filex under the name it has, through the name rule;
//   - numbered " (2)" when two DIFFERENT names become one saved name
//     (`a` TAB `b.txt` and `a_b.txt`), with zipstream.Dedupe, the numbering
//     the selection download already uses - the owner's decision for 0.57,
//     instead of refusing the whole archive;
//   - the SAME name given again answers the name it got the first time, and
//     says so (dup): each door keeps its own rule for a real duplicate.
type memberNamer struct {
	used  map[string]bool
	byRaw map[string]string
}

func newMemberNamer() *memberNamer {
	return &memberNamer{used: map[string]bool{}, byRaw: map[string]string{}}
}

func (m *memberNamer) name(raw string) (name string, dup bool, err error) {
	clean, err := sanitizeZipPath(raw)
	if err != nil {
		return "", false, err
	}
	if prev, ok := m.byRaw[clean]; ok {
		return prev, true, nil
	}
	name = zipstream.Dedupe(m.used, strings.Map(leafname.SavedRune, clean))
	m.byRaw[clean] = name
	return name, false, nil
}
