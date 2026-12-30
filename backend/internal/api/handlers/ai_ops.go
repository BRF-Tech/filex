package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e" /* wiring:e2 */
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filesum"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/listorder"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/rowgate"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// aiOps is the storage-facing core shared by the AI REST handler and the
// MCP server. It owns no HTTP concerns — every method takes/returns plain
// Go values so the REST layer and the MCP tool layer stay thin adapters.
//
// Paths use the same `adapter://relative/path` wire form as the rest of
// filex (adapter == storage name). An empty/relative path defaults to the
// first enabled storage at its root.
type aiOps struct {
	store     db.Store
	resolver  func(int64) (storage.Driver, error)
	share     *share.Service  // optional — nil disables file_share/unshare
	publicURL string          // base for /s/<token> links
	acl       *acl.Resolver   // RBAC — nil disables per-user grant enforcement
	thumbs    *thumb.Pipeline // optional — nil skips thumbnail dispatch (manager-upload parity)
	origin    string          // writehook origin stamp — "ai" by default, "sharex" for the ShareX wrapper
	// staged, when wired, takes writes above the chunk threshold into filex's
	// staging area and lets the ops worker move them to the driver. nil keeps
	// the synchronous write, so an instance without staging is unaffected.
	staged *StagedUpload
	// body resolves where a file's bytes are: the driver, or filex's staging
	// area while a staged upload is still transferring. Nil-safe.
	body *filebody.Resolver
	// tickets, when wired, lets this surface mint credential-free upload URLs
	// for files too large to travel inside a tool call (see upload_ticket.go).
	tickets *uploadTicketStore
	// tenants resolves which origin a minted /s/ or /u/ URL is built on.
	// ⚠ This surface has no *http.Request to ask — an MCP tool call, a queue
	// worker and an async op all reach it through a context — so the tenant
	// comes from the DATA: the storage the target lives on.
	tenants tenanturl.Resolver
	// index is the same Bleve index the manager writes to. Optional: nil
	// leaves search falling back to SQL LIKE, exactly as it does for a
	// manager upload on an instance with no index wired.
	index *search.Index
	// e2e is who may encrypt (e2e_policy_gate.go): WriteStream, Zip and Unzip
	// ask it before they create a key file or a `.fxe`. nil = not wired.
	e2e *e2epolicy.Service
	// plainMarks knows which files of encrypted folders are not encrypted. nil
	// = no entry says so.
	plainMarks PlainMarker
	// doors are the explorer's own handlers the copy, app, operations, trash,
	// versions, archive and link tools run through (ai_doors.go). nil = those
	// tools answer 503.
	doors *AIDoors
}

// attachBody wires the byte-source resolver so the AI/REST read and zip
// surfaces serve a file that is still being transferred.
func (a *aiOps) attachBody(b *filebody.Resolver) { a.body = b }

// attachSearchIndex wires the search index. ⚠ Without it an agent-written file
// is not searchable until the periodic storage sync walks the folder, which is
// a mechanism for discovering changes filex did NOT make.
func (a *aiOps) attachSearchIndex(idx *search.Index) { a.index = idx }

// sync returns the shared catalogue bookkeeper — the same
// internal/protocolsync Syncer that WebDAV, S3, SFTP, FTPS and NFS write
// through. It upserts the row, indexes it, cuts a thumbnail, fires the write
// hook and tells the realtime hub, in that one place.
//
// ⚠ Built per call rather than held: origin is mutated after construction (the
// ShareX wrapper stamps its own), and index/thumbs are attached later still. It
// is a four-field struct — the allocation is noise next to the DB round trips
// it is about to make.
//
// Going through it rather than keeping a private copy is the point. The
// hand-rolled version that used to live here indexed nothing, dropped nothing
// from the index on delete, and moved a folder without its children. All three
// were already solved in that package.
func (a *aiOps) sync() *protocolsync.Syncer {
	return protocolsync.New(a.store, a.index, a.thumbs, a.origin).WithResolver(a.resolver)
}

// allow reports whether the bound user has at least `need` on rel within s.
// The AI surface bypasses confine.Middleware and manager gating, so every op
// routes through resolveStorage / these asserts. nil resolver (unwired) allows.
// gate is writegate.Check for the AI surface: names, then the storage's
// live app locks. Asked BEFORE allow, whose level check reads a lock's
// viewer cap as a plain "access denied" — an agent is told who froze the
// document instead (aiStatus maps it to 423).
//
// Every target is judged as a write from a surface with no key
// (syspath.Keyless): on top of filex's own names, an encrypted folder's key
// file is never written, renamed, moved or deleted from here.
func (a *aiOps) gate(ctx context.Context, s *model.Storage, targets ...writegate.Target) error {
	for i := range targets {
		targets[i] = keyless(targets[i])
	}
	return writegate.Check(a.lockView(ctx, s), 0, targets...)
}

// keyless claims syspath.Keyless for a target that claims nothing else.
func keyless(t writegate.Target) writegate.Target {
	if t.Verb == syspath.Change {
		return t.As(syspath.Keyless)
	}
	return t
}

func (a *aiOps) lockView(ctx context.Context, s *model.Storage) writegate.Locks {
	if a.acl == nil || s == nil {
		return nil
	}
	return a.acl.Locks(ctx, s.ID)
}

// can is allow for an action with a per-user permission: the level
// acl.NeedLevel(p) on rel AND p itself. It returns nil or the refusal, which
// names the permission so the agent (and whoever reads its log) learns what
// was missing rather than a bare "insufficient permission".
func (a *aiOps) can(ctx context.Context, s *model.Storage, rel string, p perm.Perm) error {
	if a.acl == nil {
		return nil
	}
	set, err := a.acl.LoadSet(ctx, auth.UserFrom(ctx), s)
	if err != nil || set == nil {
		return errAIForbidden
	}
	if set.Can(rel, p) {
		return nil
	}
	if ext := set.BlockedExtension(rel); ext != "" && set.Effective(rel) >= acl.NeedLevel(p) {
		return denied(errAIForbidden, "access denied: files of type .%s are blocked for your account", ext)
	}
	if set.Effective(rel) >= acl.NeedLevel(p) && !set.AllowsAt(rel, p) {
		return denied(errAIForbidden, "access denied: your account lacks the %s permission", p)
	}
	return errAIForbidden
}

// newLeafErr is the one name rule (leafname, task #238) for a write that
// CREATES rel; a write over a file that is there keeps the name it has.
func newLeafErr(need perm.Perm, rel string) error {
	if need != perm.FilesCreate {
		return nil
	}
	return leafname.Check(path.Base(rel))
}

// writeNeed is the permission a write to rel needs: files.modify when a file
// is already there, files.create when it is not.
func (a *aiOps) writeNeed(ctx context.Context, s *model.Storage, rel string) perm.Perm {
	need, _ := a.statNeed(ctx, s, rel)
	return need
}

// statNeed is writeNeed with the stat's failure kept: nil when the answer was
// a file or a clean "not found", otherwise what the storage said - for a
// caller that must not read a storage that is down as "nothing there"
// (the upload ticket's mint, task #382). The permission is writeNeed's either
// way.
func (a *aiOps) statNeed(ctx context.Context, s *model.Storage, rel string) (perm.Perm, error) {
	drv, err := a.resolver(s.ID)
	if err != nil {
		return perm.FilesCreate, nil
	}
	if _, serr := drv.Stat(ctx, rel); serr != nil {
		if errors.Is(serr, storage.ErrNotFound) {
			return perm.FilesCreate, nil
		}
		return perm.FilesCreate, serr
	}
	return perm.FilesModify, nil
}

func (a *aiOps) allow(ctx context.Context, s *model.Storage, rel string, need acl.Level) bool {
	if a.acl == nil {
		return true
	}
	set, err := a.acl.LoadSet(ctx, auth.UserFrom(ctx), s)
	if err != nil || set == nil {
		return false
	}
	return set.Effective(rel) >= need
}

func newAIOps(store db.Store, resolver func(int64) (storage.Driver, error), shareSvc *share.Service, publicURL string) *aiOps {
	return &aiOps{
		store: store, resolver: resolver, share: shareSvc, publicURL: publicURL,
		origin:  writehook.OriginAI,
		tenants: tenanturl.New(store, publicURL, false),
	}
}

// bytesOf is a size an entry carries.
func bytesOf(n int64) *int64 { return &n }

// nodeBytes is a catalogue row's size as an entry carries it: none when the
// caller may not be told it (model.Node.SizeWithheld).
func nodeBytes(n *model.Node) *int64 {
	if n.SizeWithheld {
		return nil
	}
	return bytesOf(n.Size)
}

// valueOr0 is a size to sort by: an absent one sorts as 0.
func valueOr0(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}

// aiEntry is the JSON-shaped directory/file row returned to AI callers.
type aiEntry struct {
	// SHA256 is the digest of the file's bytes as they lie on the storage;
	// SHA256State says why there is none (model.DigestNone, model.DigestOutdated).
	SHA256       string `json:"sha256,omitempty"`
	SHA256State  string `json:"sha256_state,omitempty"`
	Path         string `json:"path"`           // adapter://rel
	Name         string `json:"name"`           // basename
	Type         string `json:"type"`           // "file" | "dir"
	Size         *int64 `json:"size,omitempty"` // absent when the caller may not be told it (nodeBytes)
	Mime         string `json:"mime,omitempty"`
	LastModified int64  `json:"last_modified,omitempty"` // unix millis
	// LeftBehind and SourceKept are set by a cross-storage move of a folder
	// that held entries the transfer would not carry (ops.Skipped: links the
	// source driver could not follow, a folder link back into the tree, a
	// folder too deep). The copy at Path is complete WITHOUT them and the
	// source was not deleted — a move deletes only what it carried. An agent
	// that reads only `path` would tell its user the folder moved; these say
	// it was copied and what stayed.
	LeftBehind []aiLeftBehind `json:"left_behind,omitempty"`
	SourceKept bool           `json:"source_kept,omitempty"`
	// Encrypted says the content is end-to-end encrypted and filex holds no
	// key for it: a file inside an encrypted folder, a single encrypted file
	// (`.fxe`), or an encrypted folder itself. file_read and
	// /api/ai/download refuse such a file with E2E_ENCRYPTED rather than
	// hand out ciphertext an agent would take for a broken document.
	Encrypted bool `json:"encrypted,omitempty"`
	// E2eRoot is the encrypted folder the entry sits in (or is), in the
	// adapter://path form every other path here has. Empty for a `.fxe`
	// outside any encrypted folder: such a file carries its own key slots.
	E2eRoot string `json:"e2e_root,omitempty"`
	// Plaintext marks a file that lies in an encrypted folder and is NOT
	// encrypted: something wrote it past the browser (e2eRoots.plaintextAmong).
	// Encrypted still says where it lies, and a read is refused as before.
	Plaintext bool `json:"plaintext,omitempty"`
	// Unavailable marks an entry the storage could not answer for (issue
	// #104), with what it answered: listed so an agent knows it is there, and
	// refused (409 ENTRY_UNAVAILABLE) whatever it is asked to do with it.
	Unavailable       bool   `json:"unavailable,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

// aiParent is the folder that holds rel ("" for the storage root).
func aiParent(rel string) string {
	dir := path.Dir(strings.Trim(rel, "/"))
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

// aiLeftBehind is one ops.Skipped, with the path spelled the way every other
// path in an agent's answer is (adapter-qualified).
type aiLeftBehind struct {
	Path   string `json:"path"`
	Reason string `json:"reason"` // broken | outside_root | unresolved | cycle | too_deep | link
}

// aiTypeOf is the ONE place the `type` field's two words are spelled.
//
// ⚠ It exists because the spelling is a wire contract an agent matches on, and
// it used to be open-coded at each producer — which is how `Move` and
// `moveAcross` came to hard-code `"file"` for everything, answering
// `"type":"file"` for a folder they had just moved. The model then reasons
// about a file: it calls file_read on a directory and gets "is a directory"
// back from an answer filex itself had told it to trust. A second spelling
// ("directory", "folder") would break the same clients just as quietly, so
// every producer routes through here.
func aiTypeOf(k storage.ObjectKind) string {
	if k == storage.KindDirectory {
		return "dir"
	}
	return "file"
}

// aiTypeOfNode is aiTypeOf for a catalogue row, whose kind is a model.NodeType
// rather than a driver's ObjectKind. Same two words, deliberately from the same
// four lines: the search producers here and in ai_mcp.go each carried their own
// copy of this mapping, which is exactly how one of them would come to disagree
// with the other about what a folder is called.
func aiTypeOfNode(t model.NodeType) string {
	if t == model.NodeTypeDirectory {
		return "dir"
	}
	return "file"
}

// errAINoStorage is returned when no storage is configured / resolvable.
var errAINoStorage = errors.New("no storage configured")

// errAIUnknownStorage is a storage name the caller has no storage for.
var errAIUnknownStorage = errors.New("unknown storage")

// errAISnapshotRefused means the pre-write guard refused a write: for a single
// write, that one write; for a batch (Unzip), every member of it, so NOTHING
// landed.
//
// It exists so aiStatus can answer 503 before mapDriverErr gets to
// substring-match the error TEXT -- a guard error containing "not found"
// became a 404 and one containing "exists" became a 409, and an agent reads
// either as a permanent fault rather than the transient, system-caused
// refusal it actually is.
var errAISnapshotRefused = errors.New("could not preserve one or more existing files; nothing was written")

// errAIForbidden is returned when the bound user lacks the required grant level
// for a mutating AI op (read denials surface from resolveStorage instead).
var errAIForbidden = errors.New("access denied: insufficient permission")

// deniedErr carries a caller-facing message while still matching a sentinel via
// errors.Is, so aiStatus can map denials to 403. Without it a confinement or
// permission refusal falls through to mapDriverErr's 500 default — and a 5xx
// tells automation "server glitch, retry" when the refusal is in fact permanent.
type deniedErr struct {
	error
	sentinel error
}

func (e deniedErr) Unwrap() error { return e.sentinel }

// denied wraps msg so that errors.Is(err, sentinel) holds.
func denied(sentinel error, format string, args ...any) error {
	return deniedErr{error: fmt.Errorf(format, args...), sentinel: sentinel}
}

// resolveStorage maps an adapter://path to (storage, relativePath). When the
// path carries no adapter prefix the first enabled storage is used.
func (a *aiOps) resolveStorage(ctx context.Context, p string) (*model.Storage, string, error) {
	// Honor a token's `root:` confinement ceiling. The AI surface bypasses
	// confine.Middleware, so enforce it here — the single chokepoint every op
	// routes through.
	if root, ok := confine.RootFromToken(ctx); ok {
		// A confined caller treats its root as "/": an adapter-less (bare) path
		// is interpreted relative to the root, so mkdir("sub") lands INSIDE the
		// root — not the storage root. Fully-qualified adapter://… paths are
		// validated as-is. (Empty path → the root itself.)
		if !strings.Contains(p, "://") {
			// ⚠ Slashes only, never spaces: `report.txt ` and ` notes.txt`
			// are names of their own, and trimming them addressed the twin
			// without the space (task #238).
			rel := strings.Trim(p, "/")
			base := root.Adapter + "://" + root.Rel
			if root.Rel == "" {
				base = root.Adapter + "://"
			}
			if rel == "" {
				p = base
			} else {
				p = strings.TrimRight(base, "/") + "/" + rel
			}
		}
		np, err := root.EnforcePath(p)
		if err != nil {
			q := root.Adapter + "://" + root.Rel
			return nil, "", denied(confine.ErrOutOfRoot, "%q is outside your confined root %s - use a bare relative path (e.g. \"sub/file.txt\") or a path under %s (call file_root to see your root)", p, q, q)
		}
		p = np
	}
	storages, err := a.store.ListEnabledStorages(ctx)
	if err != nil {
		return nil, "", err
	}
	if len(storages) == 0 {
		return nil, "", errAINoStorage
	}
	adapter, rel := splitAdapterPath(p)
	if adapter == "" {
		adapter = storages[0].Name
	}
	for _, s := range storages {
		if s.Name == adapter {
			if pathHasDotDot(rel) {
				return nil, "", errors.New("bad path")
			}
			clean := strings.Trim(rel, "/")
			// filex's own directories are not files an agent works on, by any
			// verb: not the trash, not the version history, not the desktop's
			// open-with working copies (an agent that "tidied up" `.filex-open`
			// would delete a document somebody has open). Every AI and MCP op
			// comes through here, so this one line closes all of them, and the
			// answer is the not-found an absent path gets.
			if syspath.Hidden(clean) {
				return nil, "", fmt.Errorf("%w: %s", storage.ErrNotFound, joinAdapterPath(s.Name, clean))
			}
			// RBAC read floor: the bound user needs ≥viewer on the path. This is
			// the single chokepoint for the AI surface (it bypasses the /api/files
			// confine + ACL gating), so reads are denied here and writes assert
			// ≥editor in their own methods.
			if !a.allow(ctx, s, clean, acl.LevelViewer) {
				return nil, "", denied(errAIForbidden, "access denied: no permission for %s", joinAdapterPath(s.Name, clean))
			}
			// An entry the storage could not answer for, or anything inside
			// one (issue #104): no verb works on it, from here as from the
			// explorer. 409 ENTRY_UNAVAILABLE (writeAIError).
			if err := unavailableIn(ctx, a.store, s, clean); err != nil {
				return nil, "", err
			}
			return s, clean, nil
		}
	}
	return nil, "", fmt.Errorf("%w: %s", errAIUnknownStorage, adapter)
}

// aiRootInfo describes a token's effective access scope — its confinement root
// (if any) and the storage adapters it can address. The AI surface exposes it
// (GET /api/ai/root + the file_root MCP tool) so a confined agent learns where
// it is instead of guessing adapter names and paths.
type aiRootInfo struct {
	Confined bool     `json:"confined"`
	Root     string   `json:"root,omitempty"` // qualified adapter://rel
	Adapter  string   `json:"adapter,omitempty"`
	Storages []string `json:"storages"` // addressable adapter names
	Hint     string   `json:"hint"`
}

// RootInfo reports the caller's confinement root + reachable storages.
func (a *aiOps) RootInfo(ctx context.Context) aiRootInfo {
	info := aiRootInfo{Storages: []string{}}
	if storages, err := a.store.ListEnabledStorages(ctx); err == nil {
		user := auth.UserFrom(ctx)
		for _, s := range storages {
			// RBAC: only advertise storages the bound user can see.
			if a.acl != nil {
				if set, _ := a.acl.LoadSet(ctx, user, s); set == nil || !set.StorageVisible() {
					continue
				}
			}
			info.Storages = append(info.Storages, s.Name)
		}
	}
	if root, ok := confine.RootFromToken(ctx); ok {
		info.Confined = true
		info.Adapter = root.Adapter
		info.Root = root.Adapter + "://" + root.Rel
		info.Storages = []string{root.Adapter}
		info.Hint = "You are confined to " + info.Root + ". Use bare relative paths (e.g. \"sub/file.txt\") - they resolve UNDER this root - or full \"" + info.Root + "/...\" paths. Anything outside is rejected; an empty path = your root."
	} else {
		first := ""
		if len(info.Storages) > 0 {
			first = info.Storages[0]
		}
		info.Hint = "Full access. Address files as \"<adapter>://<path>\" using a storage listed above; an empty path uses the first storage (" + first + ")."
	}
	// Conversion is a server-side job: the Convert app's action, queued like a
	// copy (the iframe converter is gone since 0.48). Since 0.50 it has a tool
	// of its own and a REST twin (ai_doors.go); saying "UI only" sent agents to
	// a person for a job the token could start itself (task #116), and saying
	// "no MCP tool" after 0.50 would be the same lie the other way round.
	info.Hint += " File conversion is a server-side job of the Convert app, when an administrator has installed it: call file_convert {path, target} (REST: POST /api/ai/convert) - it answers 202 with the operation - and follow it with op_get {id} (GET /api/ai/ops/{id}). Other apps' actions: app_actions {path} lists what applies to a file, app_run starts one."
	return info
}

// List returns the directory entries under `p`. Driver-direct (not cache)
// so freshly-written files show immediately. In the server's one order
// (listorder.Default: folders first, then by name) - the driver's own order
// differed from the explorer's and the CLI's (filex 0.54, audit Y3).
func (a *aiOps) List(ctx context.Context, p string) ([]aiEntry, error) {
	return a.ListSorted(ctx, p, listorder.Default)
}

// ListSorted is List in the given order.
func (a *aiOps) ListSorted(ctx context.Context, p string, order listorder.Order) ([]aiEntry, error) {
	entries, err := a.listUnsorted(ctx, p)
	if err != nil {
		return nil, err
	}
	sortAIEntries(entries, order)
	return entries, nil
}

// sortAIEntries orders entries by the server's one rule (listorder).
func sortAIEntries(entries []aiEntry, order listorder.Order) {
	fields := func(e aiEntry) listorder.Fields {
		return listorder.Fields{Name: e.Name, Path: e.Path, Dir: e.Type == "dir", Size: valueOr0(e.Size), Modified: e.LastModified}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return listorder.Less(fields(entries[i]), fields(entries[j]), order)
	})
}

func (a *aiOps) listUnsorted(ctx context.Context, p string) ([]aiEntry, error) {
	s, rel, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	drv, err := a.resolver(s.ID)
	if err != nil {
		return nil, err
	}
	objs, err := drv.List(ctx, rel)
	if err != nil {
		return nil, err
	}
	out := make([]aiEntry, 0, len(objs))
	roots := newE2eRoots(a.store)
	if e2eMarkerAmong(objs) {
		// A folder encrypted seconds ago: its marker is in this listing but
		// not yet in the catalogue the rows below are judged against.
		roots.rootIs(s.ID, s.Name, rel)
	}
	for _, o := range objs {
		// ⚠ syspath.Unlisted, the one list. The hand-written check here did
		// not know `.versions` or `.filex-open`, so `file_list` on a storage
		// root handed an agent both; and it did not know an encrypted folder's
		// key file, which an agent could then delete (task #113).
		if syspath.Unlisted(o.Name) {
			continue
		}
		objRel := o.Path
		if objRel == "" {
			objRel = path.Join(rel, o.Name)
		}
		e := aiEntry{
			Path: joinAdapterPath(s.Name, objRel),
			Name: o.Name,
			Type: aiTypeOf(o.Kind),
			Size: bytesOf(o.Size),
			Mime: o.Mime,
		}
		if !o.Mtime.IsZero() {
			e.LastModified = o.Mtime.UnixMilli()
		}
		if why := o.Unanswered(); why != "" {
			e.Unavailable, e.UnavailableReason = true, why
		}
		markE2e(ctx, roots, s, objRel, &e)
		out = append(out, e)
	}
	return a.withUnavailable(ctx, s, rel, out), nil
}

// plaintextAmong is the ids of the rows an entry says `plaintext` for: the
// explorer's rule, vaults left out as there.
func (a *aiOps) plaintextAmong(ctx context.Context, rows []*model.Node) map[int64]bool {
	return newE2eRoots(a.store).withVaults(a.acl).plaintextAmong(ctx, a.plainMarks, rows)
}

// withUnavailable flags, in a driver listing of rel, the entries the catalogue
// knows to be unencrypted in an encrypted folder (plaintextAmong) and those it
// marks unavailable (issue #104), and adds the ones the listing does not hold -
// the usual case: the storage did not list the entry, which is why the sync
// asked about it and got no answer. Without this an agent would never hear of
// an entry the explorer shows with a warning.
func (a *aiOps) withUnavailable(ctx context.Context, s *model.Storage, rel string, out []aiEntry) []aiEntry {
	var parent *int64
	if rel != "" {
		n, err := a.store.GetNodeByPath(ctx, s.ID, pathkey.Hash(s.ID, rel))
		if err != nil || n == nil {
			return out
		}
		parent = &n.ID
	}
	rows, err := a.store.ListNodesByParent(ctx, s.ID, parent)
	if err != nil {
		return out
	}
	at := map[string]int{}
	for i, e := range out {
		at[e.Name] = i
	}
	plain := a.plaintextAmong(ctx, rows)
	for _, n := range rows {
		if i, ok := at[n.Name]; ok && plain[n.ID] {
			out[i].Plaintext = true
		}
	}
	for _, n := range rows {
		if !n.Unavailable || syspath.IsName(n.Name) || !a.allow(ctx, s, n.Path, acl.LevelViewer) {
			continue
		}
		if i, ok := at[n.Name]; ok {
			out[i].Unavailable, out[i].UnavailableReason = true, n.UnavailableReason
			continue
		}
		out = append(out, aiEntry{
			Path:              joinAdapterPath(s.Name, strings.Trim(n.Path, "/")),
			Name:              n.Name,
			Type:              aiTypeOfNode(n.Type),
			Size:              nodeBytes(n),
			Mime:              n.Mime,
			Unavailable:       true,
			UnavailableReason: n.UnavailableReason,
		})
	}
	return out
}

// Info stats a single path and returns its metadata.
func (a *aiOps) Info(ctx context.Context, p string) (*aiEntry, error) {
	s, rel, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		return nil, errors.New("path required")
	}
	drv, err := a.resolver(s.ID)
	if err != nil {
		return nil, err
	}
	var node *model.Node
	if a.store != nil {
		node, _ = a.store.GetNodeByPath(ctx, s.ID, pathkey.Hash(s.ID, rel))
	}
	source, err := a.body.Resolve(ctx, drv, s.ID, rel, node)
	if err != nil {
		return nil, err
	}
	o, err := source.Stat(ctx)
	if err != nil {
		return nil, err
	}
	e := &aiEntry{
		Path: joinAdapterPath(s.Name, rel),
		Name: path.Base(rel),
		Type: aiTypeOf(o.Kind),
		Size: bytesOf(o.Size),
		Mime: o.Mime,
	}
	if !o.Mtime.IsZero() {
		e.LastModified = o.Mtime.UnixMilli()
	}
	if e.Type == "file" {
		switch {
		case node == nil:
			e.SHA256State = model.DigestNone
		case node.MatchesContent(o.Size, o.Etag, o.Mtime):
			e.SHA256, e.SHA256State = node.SHA256, node.SHA256State
		case node.SHA256 != "" || node.SHA256State == model.DigestOutdated:
			// The file is not the one its row describes any more.
			e.SHA256State = model.DigestOutdated
		default:
			e.SHA256State = model.DigestNone
		}
	}
	markE2e(ctx, newE2eRoots(a.store), s, rel, e)
	e.Plaintext = node != nil && a.plaintextAmong(ctx, []*model.Node{node})[node.ID]
	return e, nil
}

// Read streams the bytes of a file. The caller closes the returned reader.
// Also returns the resolved mime + size for header population.
func (a *aiOps) Read(ctx context.Context, p string) (io.ReadCloser, string, int64, error) {
	s, rel, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, "", 0, err
	}
	if rel == "" {
		return nil, "", 0, errors.New("path required")
	}
	if err := a.can(ctx, s, rel, perm.FilesDownload); err != nil {
		return nil, "", 0, err
	}
	// Ciphertext is refused, not served: this surface holds no key, and the
	// bytes under the file's own mime type read as a broken document (task
	// #113: an encrypted PDF came back as `application/pdf`, base64).
	if err := a.encryptedRefusal(ctx, s, rel); err != nil {
		return nil, "", 0, err
	}
	drv, err := a.resolver(s.ID)
	if err != nil {
		return nil, "", 0, err
	}
	src, err := a.body.Resolve(ctx, drv, s.ID, rel, nil)
	if err != nil {
		return nil, "", 0, err
	}
	st, err := src.Stat(ctx)
	if err != nil {
		return nil, "", 0, err
	}
	if st.Kind == storage.KindDirectory {
		return nil, "", 0, errors.New("is a directory")
	}
	mime := mimeByExt(rel)
	if mime == "" {
		mime = st.Mime
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	rc, err := src.Open(ctx)
	if err != nil {
		return nil, "", 0, err
	}
	return rc, mime, st.Size, nil
}

// ReadBytes is a convenience for MCP (returns the full file content). A
// hard cap protects against streaming a multi-GB blob into a JSON-RPC
// response — callers above that limit should use the REST download stream.
const aiMaxReadBytes = 8 << 20 // 8 MiB

func (a *aiOps) ReadBytes(ctx context.Context, p string) ([]byte, string, error) {
	rc, mime, size, err := a.Read(ctx, p)
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	if size > aiMaxReadBytes {
		return nil, "", fmt.Errorf("file too large for inline read (%d bytes > %d); use the download endpoint", size, aiMaxReadBytes)
	}
	b, err := io.ReadAll(io.LimitReader(rc, aiMaxReadBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(b)) > aiMaxReadBytes {
		return nil, "", fmt.Errorf("file too large for inline read (> %d bytes); use the download endpoint", aiMaxReadBytes)
	}
	return b, mime, nil
}

// Write creates or overwrites a file with the given bytes and mirrors the
// result into the DB cache so it lists immediately. Returns the new entry.
//
// It is WriteStream over a byte slice — kept because most agent writes really
// are small in-memory payloads (a JSON blob, a note), and a caller with bytes
// in hand should not have to build a reader.
func (a *aiOps) Write(ctx context.Context, p string, data []byte) (*aiEntry, error) {
	return a.WriteStream(ctx, p, bytes.NewReader(data), int64(len(data)))
}

// WriteStream creates or overwrites a file from a stream of exactly size bytes.
//
// Above the staging threshold the bytes go into filex's own staging area and
// the driver write is handed to the ops worker, so the caller's request returns
// as soon as filex holds the data instead of waiting out a slow backend. Below
// it — and on any instance without staging configured — this is the same
// synchronous write it always was.
//
// ⚠ src is read at most once. On the staged path the body is consumed into
// staging, so a failure there must NOT fall back to the synchronous write:
// the reader is already drained and the file would land truncated.
func (a *aiOps) WriteStream(ctx context.Context, p string, src io.Reader, size int64) (*aiEntry, error) {
	return a.WriteStreamOn(ctx, 0, p, src, size)
}

// WriteStreamOn is WriteStream to a destination pinned to one storage by id
// (an upload ticket): p's adapter is only how that storage reads now, and when
// it resolves to any other storage the answer is errTicketStorageMoved, before
// a byte of src is read. storageID 0 pins nothing.
func (a *aiOps) WriteStreamOn(ctx context.Context, storageID int64, p string, src io.Reader, size int64) (*aiEntry, error) {
	s, rel, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	if storageID != 0 && s.ID != storageID {
		return nil, errTicketStorageMoved
	}
	if rel == "" {
		return nil, errors.New("path required")
	}
	if s.ReadOnly {
		return nil, storage.ErrReadOnly
	}
	if err := a.gate(ctx, s, writegate.Writes(rel)); err != nil {
		return nil, err
	}
	need := a.writeNeed(ctx, s, rel)
	if err := a.can(ctx, s, rel, need); err != nil {
		return nil, err
	}
	if err := newLeafErr(need, rel); err != nil {
		return nil, err
	}
	// A new key file or `.fxe` is a new encryption (e2e_policy_gate.go): one
	// question for every surface this funnel serves — /api/ai/upload, the MCP
	// file_write tool, /api/sharex/upload and /u/{ticket}. Whether the write
	// creates it is the rule's own look (a FILE there), not need's: a folder
	// with the name makes need files.modify.
	if err := a.checkE2E(ctx, s, rel); err != nil {
		return nil, err
	}
	// Never into an encrypted folder: the bytes would land there unencrypted
	// (plaintextRefusal). Asked before a
	// byte of src is read, so the upload ticket keeps its body for a retry.
	if err := a.plaintextRefusal(ctx, s, aiParent(rel)); err != nil {
		return nil, err
	}
	// The per-file limit and the account's ceiling, before a byte of src is
	// read: one question for every surface this funnel serves, billed to
	// quotastore.OwnerFrom (an upload ticket's minter, else the caller).
	if err := checkWriteQuota(ctx, a.store, s.ID, size, catalogedFileSize(ctx, a.store, s.ID, rel)); err != nil {
		return nil, err
	}
	name := path.Base(rel)
	if name == "" || name == "." || name == "/" {
		return nil, errors.New("bad filename")
	}
	drv, err := a.resolver(s.ID)
	if err != nil {
		return nil, err
	}
	wr, ok := drv.(storage.Writer)
	if !ok {
		return nil, storage.ErrUnsupported
	}
	// A caller that passes a FOLDER as `path` used to get a file written at
	// that exact key, leaving `X` and `X/…` side by side on an object store.
	// See storage.ErrKindConflict for what that did to the DR mirror.
	if err := storage.EnsureFileTarget(ctx, drv, rel); err != nil {
		return nil, err
	}

	if a.staged.ShouldStage(size) {
		node, serr := a.staged.IngestStream(ctx, s.ID, rel, src, size, currentUserID(ctx), "")
		switch {
		case serr == nil:
			e := &aiEntry{
				Path:         joinAdapterPath(s.Name, rel),
				Name:         name,
				Type:         "file",
				Size:         bytesOf(size),
				Mime:         node.Mime,
				LastModified: time.Now().UnixMilli(),
				SHA256:       node.SHA256,
			}
			markE2e(ctx, newE2eRoots(a.store), s, rel, e)
			return e, nil
		case !errors.Is(serr, ErrStagingUnavailable):
			return nil, serr
		}
		// ErrStagingUnavailable is refused before a byte of src is read, so the
		// synchronous path below still sees the whole body.
	}

	// What the uploader declared about its bytes, compared before the file they
	// would replace is touched (the staged branch above does it on its own).
	src, release, err := filesum.Check(filesum.DeclaredIn(ctx), src, size)
	if err != nil {
		return nil, err
	}
	defer release()

	// Sniff the head, then hand the driver the ORIGINAL reader when it can
	// rewind. Wrapping a seekable body in io.MultiReader destroys the Seeker,
	// which is what once put every upload on the chunked path with no
	// Content-Length (a production report, 2026-08-05).
	var sniff [512]byte
	n, _ := io.ReadFull(src, sniff[:])
	mime := ""
	if n > 0 {
		mime = storage.RefineOfficeMime(http.DetectContentType(sniff[:n]), name)
	}
	body := io.Reader(io.MultiReader(bytes.NewReader(sniff[:n]), src))
	if sk, ok := src.(io.Seeker); ok && n > 0 {
		if _, serr := sk.Seek(0, io.SeekStart); serr == nil {
			body = src
		}
	}

	// The last moment at which the bytes we are about to replace still exist --
	// see writehook/overwrite.go. Only on this synchronous fallthrough: the
	// staged branch above already ran the same guard inside IngestStream,
	// before it published a node, and nothing between there and here changes
	// the catalogued file.
	//
	// This one call covers five surfaces, because WriteStream is the funnel
	// they all reach: POST /api/ai/upload (multipart and JSON), the MCP
	// file_write tool, POST /api/sharex/upload, and the ticketed
	// PUT|POST /u/{ticket}.
	done, err := writehook.Overwrite(ctx, s.ID, rel)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", errAISnapshotRefused, err)
	}
	defer done()

	ctx, err = filesum.Write(ctx, wr, rel, body, size)
	if err != nil {
		return nil, err
	}

	a.cacheUpsertFile(ctx, s, rel, size, mime)

	e := &aiEntry{
		Path:         joinAdapterPath(s.Name, rel),
		Name:         name,
		Type:         "file",
		Size:         bytesOf(size),
		Mime:         mime,
		LastModified: time.Now().UnixMilli(),
		SHA256:       db.WrittenDigest(ctx, rel, size),
	}
	markE2e(ctx, newE2eRoots(a.store), s, rel, e)
	return e, nil
}

// deniedAt is ref in the agent's words; s is the storage it is on.
func deniedAt(s *model.Storage, ref refusal) error {
	if ref.ownRoot {
		return badInput(errOwnRoot)
	}
	return denied(errAIForbidden, "access denied: your account lacks the %s permission on %s", ref.v.p, joinAdapterPath(s.Name, ref.at))
}

// Delete soft-deletes a file or folder (rename into .filex-trash, flip the
// cache row's deleted_at) mirroring the SFC's vfDelete contract — so AI deletes
// land in the same trash the UI restores from.
//
// Object stores (S3) have no real object at a folder prefix, so a plain
// Move/Copy of the folder path 404s ("CopyObject 404"). For folders we walk the
// prefix and trash each file individually, preserving sub-structure.
func (a *aiOps) Delete(ctx context.Context, p string) error {
	s, rel, err := a.resolveStorage(ctx, p)
	if err != nil {
		return err
	}
	if rel == "" {
		return errors.New("path required")
	}
	if s.ReadOnly {
		return storage.ErrReadOnly
	}
	if err := a.gate(ctx, s, writegate.Writes(rel)); err != nil {
		return err
	}
	if err := a.can(ctx, s, rel, perm.FilesDelete); err != nil {
		return err
	}
	// …and of what is in a folder, which goes along (landing_rule.go).
	if ref, err := removalRefusal(ctx, a.acl, a.store, a.resolver, s.ID, rel); err != nil {
		return err
	} else if ref.refused {
		return deniedAt(s, ref)
	}
	drv, err := a.resolver(s.ID)
	if err != nil {
		return err
	}
	base := path.Base(rel)
	// Finished even if the caller leaves half-way through a folder
	// (detachedMutation), once the row gate below is held: it is waited for
	// on the caller's own context (waitCtx).
	waitCtx := ctx
	ctx, cancel := detachedMutation(ctx)
	defer cancel()

	// trash.Put is the shared implementation behind every delete surface: it
	// renames the object into `.filex-trash/`, walks the prefix per-object when
	// an object store has nothing at the folder path, and falls back to
	// Copy+Delete on drivers without Move. It never destroys data — when it
	// cannot preserve the bytes it says so, and only then do we hard delete.
	//
	// The hook now follows what actually happened. It used to be decided ahead
	// of time, so a driver with Delete but no Move permanently erased a
	// folder's contents while still reporting OnFileTrashed and retagging the
	// row into the trash — the UI offered a Restore for bytes long gone.
	//
	// ⚠ The bytes and the rows go under the storage's row gate
	// (internal/rowgate, issue #201), held until every branch below has
	// written its rows: a storage scan between the two would see a live row
	// whose bytes had left, confirm it gone and drop it - and with it the
	// trash entry the person could restore from. A folder on an object store
	// goes object by object: it fences its prefix instead (storage.FenceAt).
	named, gerr := writehook.Names(waitCtx, writehook.NameWait, s.ID, rel)
	if gerr != nil {
		return gerr
	}
	defer named()
	release, gerr := rowgate.HoldCtx(waitCtx, s.ID, storage.FenceAt(ctx, drv, rel)...)
	if gerr != nil {
		return gerr
	}
	defer release()
	out, terr := a.sync().PutInTrash(ctx, s, drv, rel)
	a.sync().Left(ctx, s, out.Left)
	switch {
	case terr == nil && out.Trashed:
		a.trashRetagCache(ctx, s, rel, out.Key)
		/* bag:b3 event */
		writehook.OnFileTrashed(ctx, s.ID, normalizeDBPath(rel), base, normalizeDBPath(out.Key), a.origin)
		a.emitDeleted(s, rel)
		return nil

	case terr == nil && out.Missing:
		// Nothing was there to keep (an empty folder marker, or a stale cache
		// row). Drop the row rather than parking an unrestorable trash entry.
		a.dropCacheRow(ctx, s, rel)
		/* bag:b3 event */
		writehook.OnFileDeleted(ctx, s.ID, normalizeDBPath(rel), base, a.origin)
		a.emitDeleted(s, rel)
		return nil

	case errors.Is(terr, trash.ErrUnsupported):
		deleter, ok := drv.(storage.Deleter)
		if !ok {
			return storage.ErrUnsupported
		}
		if err := deleter.Delete(ctx, rel); err != nil && !storage.Gone(err) {
			return err
		}
		a.dropCacheRow(ctx, s, rel)
		/* bag:b3 event */
		writehook.OnFileDeleted(ctx, s.ID, normalizeDBPath(rel), base, a.origin)
		a.emitDeleted(s, rel)
		return nil

	default:
		return terr
	}
}

// emitDeleted tells the folder an item was removed from it. Name is carried
// because the hub uses it to clear the presence focus of anyone who was
// previewing the file that just stopped existing.
func (a *aiOps) emitDeleted(s *model.Storage, rel string) {
	clean := normalizeDBPath(rel)
	emitFolderChange(s.ID, path.Dir(clean), realtime.ChangeEvent{
		Action: "delete", Name: path.Base(clean),
	})
}

// dropCacheRow removes the node row for rel outright, and its cached
// descendants when it is a folder. Used when the bytes are gone for good, so
// the trash listing never offers a Restore that cannot work.
//
// ⚠ It goes through the shared Syncer for the search index. The version that
// lived here hard-deleted the row and left the Bleve document behind, so a
// file an agent deleted stayed findable by search — for good, since nothing
// ever revisits an index entry for a path that no longer exists.
func (a *aiOps) dropCacheRow(ctx context.Context, s *model.Storage, rel string) {
	a.sync().DeleteRows(ctx, s, rel)
}

// listAllFiles recursively returns every FILE object path under root, stepping
// over filex's own directories exactly as the transfer engine does
// (syspath.IsDirName — ops.skipName). Empty when root is a file or has no
// children.
func (a *aiOps) listAllFiles(ctx context.Context, drv storage.Driver, root string) ([]string, error) {
	var out []string
	var walk func(dir string) error
	walk = func(dir string) error {
		objs, err := drv.List(ctx, dir)
		if err != nil {
			return err
		}
		for _, o := range objs {
			if syspath.IsDirName(o.Name) {
				continue
			}
			switch o.Kind {
			case storage.KindDirectory:
				if err := walk(o.Path); err != nil {
					return err
				}
			case storage.KindFile:
				out = append(out, o.Path)
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return nil, err
	}
	return out, nil
}

// trashRetagCache soft-deletes the cache node at rel and retags it to its trash
// location so Restore can find it and a fresh write at the original path works.
//
// ⚠ Same story as dropCacheRow: the version that lived here retagged the row
// and left the search index alone, so a trashed file kept turning up in search
// results pointing at a path with nothing behind it. Going through the shared
// Syncer also drags a trashed folder's whole cached subtree out of the index,
// which the local version never attempted.
func (a *aiOps) trashRetagCache(ctx context.Context, s *model.Storage, rel, trashRel string) {
	a.sync().TrashRows(ctx, s, rel, trashRel)
}

// Move renames/moves src to dst — within one storage, or between two (the
// bytes then travel, see moveAcross).
//
// ⚠⚠ Nothing is overwritten. When dst is already taken the item lands on a free
// name beside it (`rapor-copy.txt`), exactly as a paste in the UI and the
// queued worker do; the destination may end up holding both files. The returned
// entry names where the file REALLY is, which is the path a caller must use —
// not the one it asked for.
func (a *aiOps) Move(ctx context.Context, src, dst string) (out *aiEntry, err error) {
	sSrc, relSrc, err := a.resolveStorage(ctx, src)
	if err != nil {
		return nil, err
	}
	sDst, relDst, err := a.resolveStorage(ctx, dst)
	if err != nil {
		return nil, err
	}
	// Whichever return below answers, the entry says what file_info would
	// say about where the item now is. The request's ctx, not the detached
	// one: that is cancelled by the time this runs.
	reqCtx := ctx
	defer func() {
		if err == nil && out != nil {
			_, rel := splitAdapterPath(out.Path)
			a.statInto(reqCtx, sDst, rel, out)
			markE2e(reqCtx, newE2eRoots(a.store), sDst, rel, out)
		}
	}()
	if relSrc == "" || relDst == "" {
		return nil, errors.New("src and dst required")
	}
	// A rename gives a new name: the one name rule (leafname, task #238). A
	// move that keeps the name keeps whatever name it has.
	if path.Base(relDst) != path.Base(relSrc) {
		if err := leafname.Check(path.Base(relDst)); err != nil {
			return nil, err
		}
	}
	if sSrc.ReadOnly {
		return nil, storage.ErrReadOnly
	}
	// The source leaves (a frozen document, or the folder around it, does not
	// move) and the destination the caller named is judged as asked — the
	// de-collided sibling picked below is a new name.
	if err := a.gate(ctx, sSrc, writegate.Writes(relSrc)); err != nil {
		return nil, err
	}
	if err := a.gate(ctx, sDst, writegate.Writes(relDst)); err != nil {
		return nil, err
	}
	// A new name in the same folder is files.rename, another folder (or
	// storage) files.move, both at once needs both — at both ends.
	//
	// ⚠ And in the folder the item lands in, as both of the explorer's doors
	// ask it: `?action=rename` judges the folder it renames in and the queued
	// move (/api/files/move, /api/files/ops) the destination folder. Asking
	// only the destination PATH let a grant on exactly that path (grants are
	// path prefixes, and one may name a single file) add an entry to a folder
	// the caller may only view.
	needs := perm.RelocateNeeds(sSrc.ID, relSrc, sDst.ID, relDst)
	for _, p := range needs {
		if err := a.can(ctx, sSrc, relSrc, p); err != nil {
			return nil, err
		}
		if err := a.can(ctx, sDst, relDst, p); err != nil {
			return nil, err
		}
		if err := a.can(ctx, sDst, aiParent(relDst), p); err != nil {
			return nil, err
		}
	}
	// What the caller may not download where it is does not move, or get a
	// new name, to where they could (downloadLift: the rule the explorer's
	// move, rename and copy ask). A folder is asked file by file.
	_, noLift, lerr := downloadLift(ctx, a.acl, a.store, a.resolver, sSrc.ID, relSrc, sDst.ID, relDst)
	if lerr != nil {
		return nil, lerr
	}
	if !noLift {
		return nil, liftDenied(sSrc, relSrc, sDst, relDst)
	}
	// A folder is asked at every file's own place as well (landing_rule.go).
	ref, lerr := landingRefusal(ctx, a.acl, a.store, a.resolver, sSrc.ID, relSrc, sDst.ID, relDst, false, needs...)
	if lerr != nil {
		return nil, lerr
	}
	if ref.refused {
		on := sDst
		if ref.storageID == sSrc.ID {
			on = sSrc
		}
		return nil, deniedAt(on, ref)
	}
	/* wiring:e2 — the AI/MCP surface obeys the same encryption boundary as
	 * the web UI. `dst` here is a full path (move is also rename), so the
	 * destination DIRECTORY is what the guard is asked about. */
	if lk, ok := a.store.(e2e.NodeByPathLookup); ok {
		dstDir := path.Dir(relDst)
		if dstDir == "." {
			dstDir = ""
		}
		if err := guardTransfer(ctx, lk, askStorages(ctx, a.resolver), sSrc.ID, []string{relSrc}, sDst.ID, dstDir); err != nil {
			return nil, err
		}
	}
	// Who may encrypt (e2e_policy_gate.go): a move onto a key file's or a
	// `.fxe`'s name is a new encryption unless it carries what is encrypted
	// already (e2epolicy.RelocationEncrypts). Asked of the name the caller
	// chose: a taken one only lands the file beside it as `…-copy`, which
	// keeps a `.fxe`'s extension.
	srcDrv, derr := a.resolver(sSrc.ID)
	if derr != nil {
		srcDrv = nil
	}
	if err := checkE2ERename(ctx, a.e2e, srcDrv, auth.UserFrom(ctx), sDst, relSrc, relDst, sSrc.ID == sDst.ID); err != nil {
		return nil, err
	}

	// Finished even if the caller leaves half-way through a folder, on either
	// arm (detachedMutation). The row gate is waited for on the caller's own
	// context (waitCtx): a caller gone before the gate is held moves nothing.
	waitCtx := ctx
	ctx, cancel := detachedMutation(ctx)
	defer cancel()

	if sSrc.ID != sDst.ID {
		// Two storages have no rename between them, so the bytes travel — the
		// same engine the queue uses for a cross-depo paste, deliberately not a
		// second copy of it (ops.Transfer).
		return a.moveAcross(waitCtx, ctx, sSrc, relSrc, sDst, relDst)
	}
	drv, err := a.resolver(sSrc.ID)
	if err != nil {
		return nil, err
	}
	mv, ok := drv.(storage.Mover)
	if !ok {
		return nil, storage.ErrUnsupported
	}
	// ⭐ Ask WHAT this is before it moves, because the answer has to say.
	// Both returns below used to hard-code `Type: "file"`, so moving a folder
	// answered `"type":"file"` — and an agent believes the surface: it reads
	// "file", calls file_read on it and is told "is a directory" by the same
	// server that had just described it as a file.
	//
	// ⚠ It has to happen HERE, before the rename: afterwards `relSrc` no
	// longer exists. Best effort by design — a driver that cannot Stat is not
	// a failed move, it just falls back to what this always said.
	kind := "file"
	if st, serr := drv.Stat(ctx, relSrc); serr == nil {
		kind = aiTypeOf(st.Kind)
	}
	// ⚠⚠ De-collide BEFORE the driver is asked. `mv.Move` onto an occupied path
	// REPLACES what is there — a local rename does it, and so does an object
	// store's copy-then-delete — and the displaced file is not even in the
	// trash, because nothing trashed it. Measured on this surface 2026-09-20:
	// `file_move` of `a.txt` into a folder already holding an `a.txt` answered
	// `ok`, and the file that had been there was gone. `ops.MoveDest` is the one
	// rule every other move in the product already obeys (the queued worker and
	// the manager's synchronous `?action=move` both call it): a free name beside
	// the target — `a-copy.txt` — and `relSrc` itself when the move would put
	// the item back where it already is.
	//
	// ⭐ From here on NOTHING may speak the path the caller asked for. The entry,
	// the cache rows and the `file.moved` event all carry `relDst` as resolved,
	// because a de-collided move that reports the requested name would send the
	// agent — and the person reading its answer — to a path holding somebody
	// else's bytes. That is a worse bug than the overwrite it replaces.
	//
	// The name is held from here until the rows have followed (ops.PickName).
	want := relDst
	relDst, named, err := ops.PickName(waitCtx, sDst.ID, relSrc, func(taken ops.Taken) (string, error) {
		return ops.MoveDest(ctx, drv, relSrc, want, eitherTaken(taken, liveRowTaken(ctx, a.store, sDst.ID)))
	})
	if err != nil {
		return nil, err
	}
	defer named()
	if relDst == relSrc {
		// Moving something onto itself. The manager's move skips the item for
		// the same reason: there is no rename to make, and announcing a
		// `file.moved` from a path to that same path would have every listener
		// re-home a row that never left.
		return &aiEntry{
			Path: joinAdapterPath(sDst.Name, relDst),
			Name: path.Base(relDst),
			Type: kind,
		}, nil
	}
	// ⚠ The grant check at the top of Move asked about the path the CALLER
	// named, and the de-collision has just retargeted the write to a sibling.
	// Grants are path PREFIXES and a prefix may be a single file (acl.Set's
	// effective()), so "editor on docs/a.txt" says nothing about
	// docs/a-copy.txt. Re-assert here, or de-colliding would quietly convert a
	// refused overwrite into a write nobody authorised.
	for _, p := range needs {
		if err := a.can(ctx, sDst, relDst, p); err != nil {
			return nil, err
		}
	}
	// The bytes, then the rows, under the storage's row gate
	// (internal/rowgate, issue #201) - the explorer's move does the same
	// (vfMove): a storage scan never sees the item at its new name while its
	// rows still sit at the old one. The name picked above is asked again
	// once the gate is held: one taken while the move waited is refused, not
	// replaced (storage.ErrTakenMeanwhile, sec055). A folder on an object
	// store fences its old and new prefixes instead of holding the storage's
	// gate while it moves (storage.FenceAt, rowgate.FencedChangeCtx).
	if err := rowgate.FencedChangeCtx(waitCtx, sSrc.ID, storage.FenceAt(ctx, drv, relSrc, relDst),
		func() error {
			if err := storage.StillFree(ctx, drv, relDst, relSrc); err != nil {
				return err
			}
			return mv.Move(ctx, relSrc, relDst)
		},
		func() { a.cacheMove(ctx, sSrc, relSrc, relDst) },
	); err != nil {
		return nil, err
	}
	/* bag:b3 event */
	writehook.OnFileMoved(ctx, sSrc.ID, normalizeDBPath(relSrc), normalizeDBPath(relDst), path.Base(relDst), a.origin)
	return &aiEntry{
		Path: joinAdapterPath(sDst.Name, relDst),
		Name: path.Base(relDst),
		Type: kind,
	}, nil
}

// moveAcross carries src to another storage and then removes the original.
//
// The order is the point: the source is deleted only after every file has been
// written AND stat-verified on the far side (ops.Transfer's contract), so a
// transfer that fails leaves the original where it was. Like the queue's
// cross-storage move — and unlike a same-storage delete — the source does NOT
// go through the trash: moving between depolar is done to free the first one.
//
// The source storage's row gate (sec055): the copy does not start while a
// judgement holds it, waited for on wait - the caller's own context, so a
// caller gone in the meantime copies and deletes nothing (rowgate.Await).
// Once the copy has started the move is finished: the delete waits for the
// gate on ctx, the detached context the move runs on (rowgate.MoveCtx).
func (a *aiOps) moveAcross(wait, ctx context.Context, sSrc *model.Storage, relSrc string, sDst *model.Storage, relDst string) (*aiEntry, error) {
	if sDst.ReadOnly {
		return nil, storage.ErrReadOnly
	}
	srcDrv, err := a.resolver(sSrc.ID)
	if err != nil {
		return nil, err
	}
	dstDrv, err := a.resolver(sDst.ID)
	if err != nil {
		return nil, err
	}
	del, ok := srcDrv.(storage.Deleter)
	if !ok {
		return nil, fmt.Errorf("%s cannot delete, so a move out of it would leave a duplicate: copy instead", sSrc.Name)
	}
	// ⭐ Same reason as the same-storage arm: read the kind off the source
	// while it still exists, so the entry says "dir" for the tree it just
	// carried instead of the flat `"file"` this used to answer. `ops.Transfer`
	// branches on the very same Stat internally but keeps the answer to itself.
	kind := "file"
	if st, serr := srcDrv.Stat(ctx, relSrc); serr == nil {
		kind = aiTypeOf(st.Kind)
	}

	// ⚠⚠ De-collide against the DESTINATION driver before a single byte travels.
	// `ops.Transfer` writes exactly where it is told: a file already sitting at
	// `relDst` is overwritten by the arriving bytes, and then the source is
	// deleted — two files in, one file out, with no trash copy of the loser.
	// Same measurement as the same-storage arm (2026-09-20). The queued
	// cross-depo transfer has resolved through `UniqueDest` since the day it was
	// written (ops/cross.go `crossTransfer`); this surface simply never got the
	// rule, so the same gesture destroyed data through MCP and preserved it
	// through the UI.
	//
	// ⭐ `UniqueDest`, not `MoveDest`: a self-move is impossible between two
	// storages, so only a name clash can arise — which is exactly the half of
	// the rule `UniqueDest` implements (an empty `src`).
	//
	// ⭐ Everything downstream reads this resolved `relDst`: the per-file/dir
	// hooks below (Transfer hands them the paths it actually wrote, rooted
	// here), and the returned entry. An answer naming the requested path would
	// point the agent at the resident file it just refused to overwrite.
	//
	// The name is held from here until everything has arrived (ops.PickName).
	want := relDst
	relDst, named, err := ops.PickName(wait, sDst.ID, "", func(taken ops.Taken) (string, error) {
		return ops.UniqueDest(ctx, dstDrv, want, taken, liveRowTaken(ctx, a.store, sDst.ID))
	})
	if err != nil {
		return nil, err
	}
	defer named()
	// ⚠ Same reason as the same-storage arm: Move's grant check named the
	// path the CALLER asked for, and a file-scoped grant does not extend to
	// the sibling we just picked. Refused here, before a byte travels.
	// Move judged the caller's name (rename or not); here the question is
	// only whether this sibling may be written, and another storage is a move.
	if err := a.can(ctx, sDst, relDst, perm.FilesMove); err != nil {
		return nil, err
	}

	if err := rowgate.Await(wait, sSrc.ID); err != nil {
		return nil, err
	}
	hooks := ops.TransferHooks{
		Quota: moveQuota(ctx, a.store, sSrc.ID, sDst.ID),
		OnDir: func(_, dst string) { a.cacheUpsertDir(ctx, sDst, dst) },
		OnFile: func(_, dst string, size int64, sum string) {
			a.cacheUpsertFile(db.WithWrittenDigest(ctx, dst, size, sum), sDst, dst, size, "")
		},
	}
	skipped, err := ops.Transfer(ctx, srcDrv, dstDrv, relSrc, relDst, hooks)
	if err != nil {
		return nil, err
	}
	if len(skipped) > 0 {
		// ⚠⚠ The queue's rule (ops/cross.go crossTransfer), for the same
		// reason: the delete below is one call on the whole tree, a skipped
		// entry was not carried, and a SkipTooDeep folder is real data. The
		// source stays; the answer says so instead of failing, because the
		// copy DID happen — an agent told "error" would retry and mint a
		// second copy beside the first.
		left := make([]aiLeftBehind, 0, len(skipped))
		for _, sk := range skipped {
			left = append(left, aiLeftBehind{Path: joinAdapterPath(sSrc.Name, sk.Path), Reason: sk.Reason})
		}
		return &aiEntry{
			Path:       joinAdapterPath(sDst.Name, relDst),
			Name:       path.Base(relDst),
			Type:       kind,
			LeftBehind: left,
			SourceKept: true,
		}, nil
	}

	// Cache rows for the source side go before the bytes: a row pointing at a
	// path that is about to disappear is what makes a listing show a file that
	// is not there.
	//
	// Both steps under the source storage's row gate (internal/rowgate, issue
	// #201): a storage scan between them would find bytes with no rows and
	// catalogue them again, as new files about to vanish. Released by defer,
	// so nothing that panics in between (the rows, the driver) can leave it
	// held: a held gate keeps every later scan of the storage waiting, and
	// every later change behind that scan.
	//
	// Everything has arrived: its name is let go before the source's is
	// asked for, so two moves between two storages never wait for each other.
	named()
	derr := func() error {
		named, gerr := writehook.Names(ctx, writehook.TurnWait, sSrc.ID, relSrc)
		if gerr != nil {
			return gerr
		}
		defer named()
		release, gerr := rowgate.HoldCtx(ctx, sSrc.ID, storage.FenceAt(ctx, srcDrv, relSrc)...)
		if gerr != nil {
			return gerr
		}
		defer release()
		// The rows only: the grants go once the bytes are gone (GrantsLeave
		// below), and stay if the delete fails and the source with it.
		sy := a.sync()
		if files, lerr := a.listAllFiles(ctx, srcDrv, relSrc); lerr == nil {
			for _, f := range files {
				sy.DeleteRowsKeepGrants(ctx, sSrc, f)
			}
		}
		sy.DeleteRowsKeepGrants(ctx, sSrc, relSrc)
		return del.Delete(ctx, relSrc)
	}()
	if derr != nil {
		return nil, fmt.Errorf("copied to %s, but deleting the source failed: %w", sDst.Name, derr)
	}
	// The grants on the source go with it, as the queue's move does
	// (ops.MovedAwaySync, task #403): left on the path, they reach whatever
	// takes the old name next.
	a.sync().GrantsLeave(ctx, sSrc, relSrc, sDst.ID, relDst)
	// The apps' per-file records go with the item to where it landed, as the
	// queue's move carries them (task #425).
	a.sync().AppStateLeave(ctx, sSrc, relSrc, sDst.ID, relDst)
	/* bag:b3 event — written on the far side, gone on this one */
	writehook.OnFileDeleted(ctx, sSrc.ID, normalizeDBPath(relSrc), path.Base(relSrc), a.origin)
	return &aiEntry{
		Path: joinAdapterPath(sDst.Name, relDst),
		Name: path.Base(relDst),
		Type: kind,
	}, nil
}

// statInto fills in what a Stat of rel says - size, media type, modification
// time - so a move's answer describes the item where it now is, as file_info
// would (task #119: `file_move` and POST /api/ai/move answered `size: 0` for
// every file, measured with a 5-byte one). The type stays the one read off the
// source before the move. Best effort: a driver that cannot Stat leaves the
// entry as it was, and the move it describes has happened either way.
func (a *aiOps) statInto(ctx context.Context, s *model.Storage, rel string, e *aiEntry) {
	drv, err := a.resolver(s.ID)
	if err != nil {
		return
	}
	o, err := drv.Stat(ctx, rel)
	if err != nil {
		return
	}
	e.Size = bytesOf(o.Size)
	if o.Mime != "" {
		e.Mime = o.Mime
	}
	if !o.Mtime.IsZero() {
		e.LastModified = o.Mtime.UnixMilli()
	}
}

// Mkdir creates a directory at `p` and mirrors it into the cache.
func (a *aiOps) Mkdir(ctx context.Context, p string) (*aiEntry, error) {
	s, rel, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		return nil, errors.New("path required")
	}
	if s.ReadOnly {
		return nil, storage.ErrReadOnly
	}
	if err := a.gate(ctx, s, writegate.Writes(rel)); err != nil {
		return nil, err
	}
	// files.create in the folder that gains the entry, as the explorer's
	// `?action=newfolder` asks it (resolveAdapterDir), and on the new path.
	// The new path alone let a grant on exactly that path create a folder
	// inside one the caller may only view.
	if err := a.can(ctx, s, rel, perm.FilesCreate); err != nil {
		return nil, err
	}
	if err := a.can(ctx, s, aiParent(rel), perm.FilesCreate); err != nil {
		return nil, err
	}
	if err := leafname.Check(path.Base(rel)); err != nil {
		return nil, err
	}
	drv, err := a.resolver(s.ID)
	if err != nil {
		return nil, err
	}
	mk, ok := drv.(storage.Mkdirer)
	if !ok {
		return nil, storage.ErrUnsupported
	}
	// The same collision from the other side: a folder opened on top of an
	// existing file name.
	if err := storage.EnsureDirTarget(ctx, drv, rel); err != nil {
		return nil, err
	}
	if err := mk.Mkdir(ctx, rel); err != nil {
		return nil, err
	}
	a.sync().FolderMade(ctx, s, rel)
	e := &aiEntry{
		Path: joinAdapterPath(s.Name, rel),
		Name: path.Base(rel),
		Type: "dir",
	}
	markE2e(ctx, newE2eRoots(a.store), s, rel, e)
	return e, nil
}

// Search runs the index-less name search of one storage (or all when the
// path has no adapter and multiple storages exist): the plan's candidate
// rows that pass the tag filter, confined to what the token and the user may
// see. The rest of the query is re-checked by the caller (aiNameSearch).
func (a *aiOps) Search(ctx context.Context, p string, plan search.Fallback, tags *search.Filter) ([]aiEntry, error) {
	s, _, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	rows, err := plan.Candidates(ctx, a.store, s.ID, 200)
	if err != nil {
		return nil, err
	}
	return a.visibleEntries(ctx, s, rows, tags)
}

// Listed is Search for a bare `tag:x`: the given (tagged) nodes that live in
// the storage p names, through the same filters.
func (a *aiOps) Listed(ctx context.Context, p string, nodes []*model.Node, tags *search.Filter) ([]aiEntry, error) {
	s, _, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	rows := make([]*model.Node, 0, len(nodes))
	for _, n := range nodes {
		if n != nil && n.StorageID == s.ID {
			rows = append(rows, n)
		}
	}
	return a.visibleEntries(ctx, s, rows, tags)
}

// visibleEntries turns rows of storage s into entries, dropping what is not a
// result (deleted, filex's own directories, outside the tag filter) and what
// the caller may not see (outside the token's root, the user's RBAC grants).
// When the grants cannot be read there is no answer (hitSet).
func (a *aiOps) visibleEntries(ctx context.Context, s *model.Storage, rows []*model.Node, tags *search.Filter) ([]aiEntry, error) {
	root, confined := confine.RootFromToken(ctx)
	set, err := a.hitSet(ctx, s)
	if err != nil {
		return nil, err
	}
	// A folder kept below only on the way to a grant says the size and date
	// of what the caller can open below it, not its own (openable_sizes.go,
	// GitHub #149).
	scopeNodes(ctx, a.acl, oneSet(set), rows)
	out := make([]aiEntry, 0, len(rows))
	roots := newE2eRoots(a.store)
	plain := a.plaintextAmong(ctx, rows)
	for _, n := range rows {
		if n.DeletedAt != nil {
			continue
		}
		if syspath.Hidden(n.Path) || syspath.Unlisted(n.Name) {
			continue // filex's own directories and an encrypted folder's key file hold no search results
		}
		if !tagFilterAccepts(tags, n.ID) {
			continue
		}
		if !tags.AcceptsNode(n) {
			continue // outside the search's narrowing (kind, size, date, folder, owner)
		}
		if confined && !root.Within(s.Name, n.Path) {
			continue // outside the token's confinement root
		}
		if set != nil && !set.CanSee(n.Path) {
			continue // outside the user's RBAC grants
		}
		e := aiEntry{
			Path:              joinAdapterPath(s.Name, n.Path),
			Name:              n.Name,
			Type:              aiTypeOfNode(n.Type),
			Size:              nodeBytes(n),
			Mime:              n.Mime,
			Unavailable:       n.Unavailable,
			UnavailableReason: n.UnavailableReason,
			Plaintext:         plain[n.ID],
		}
		if n.BackendMtime != nil {
			e.LastModified = n.BackendMtime.UnixMilli()
		}
		markE2e(ctx, roots, s, n.Path, &e)
		out = append(out, e)
	}
	return out, nil
}

// hitSet is what the caller may see of a search's hits in s. nil without an
// error only where no rights are kept at all (no resolver).
func (a *aiOps) hitSet(ctx context.Context, s *model.Storage) (*acl.Set, error) {
	if a.acl == nil {
		return nil, nil
	}
	return a.acl.LoadSet(ctx, auth.UserFrom(ctx), s)
}

// aiShareResult is the AI-surface share payload: a public link (+ optional PIN
// shown once) for a file or folder.
type aiShareResult struct {
	URL          string     `json:"url"`
	Token        string     `json:"token"`
	Path         string     `json:"path"`
	HasPin       bool       `json:"has_pin"`
	Pin          string     `json:"pin,omitempty"` // present ONLY when generated now
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	MaxDownloads *int       `json:"max_downloads,omitempty"`
	// NotifyDownload: the first download will be told to the link's creator.
	NotifyDownload bool `json:"notify_download,omitempty"`
	// Encrypted: the link hands out a single encrypted file (`.fxe`) as it
	// is. Its recipient needs the file's password to open it (the web UI or
	// `filex decrypt`); say so when you pass the link on. An encrypted FOLDER
	// and anything inside one is never linked (publicLinkRefusal).
	Encrypted bool `json:"encrypted,omitempty"`
	// DownloadCommand is the one line that fetches the link's file from a
	// terminal (curl and PowerShell), built by the server that knows its
	// rules - a folder's archive, the PIN, an S3 redirect (share_command.go).
	// An agent hands it on as it is instead of assembling its own.
	DownloadCommand *shareDownloadCommand `json:"download_command,omitempty"`
}

// CreateShare mints a public share link for a file/folder. Honors the token's
// confinement root (the path is validated via resolveStorage). pin=true
// generates a random unlock PIN (returned ONCE); expiresInDays / maxDownloads
// are optional (0 = none); notifyDownload tells the caller of the link's first
// download. The target must be indexed (write or list it first).
func (a *aiOps) CreateShare(ctx context.Context, p string, pin bool, expiresInDays, maxDownloads int, notifyDownload bool) (*aiShareResult, error) {
	if a.share == nil {
		return nil, errors.New("sharing is not enabled on this server")
	}
	s, rel, err := a.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		// A call to fix, not to retry: a plain error here fell through to
		// mapDriverErr's 500. A whole storage goes to people and groups by a
		// grant (#117), never to a link (public_link_rule.go errRootLink).
		return nil, badInput("share target path required (cannot share a storage root)")
	}
	node, err := a.store.GetNodeByPath(ctx, s.ID, pathkey.Hash(s.ID, rel))
	if err != nil || node == nil {
		return nil, fmt.Errorf("not indexed yet: %s - write or list it first so filex caches the entry", joinAdapterPath(s.Name, rel))
	}
	// The same rule the web explorer's share door asks (public_link_rule.go):
	// never filex's own names, edit rights on the file and the share.links
	// permission — resolveStorage above asks only whether the caller may SEE
	// it, which let an agent mint a public link where its owner could not.
	if err := publicLinkRefusal(ctx, a.acl, a.store, s.ID, node.Path, perm.ShareLinks); err != nil {
		var lr *linkRefusal
		if errors.As(err, &lr) && lr.v.ByPerm() {
			// The permission that refused: share.links, or files.download
			// on the item a download link would hand out.
			return nil, denied(errAIForbidden, "access denied: your account lacks the %s permission", lr.v.p)
		}
		if errors.Is(err, errLinkNeedsEdit) {
			return nil, denied(errAIForbidden, "access denied: a public link to %s needs edit permission on it", joinAdapterPath(s.Name, rel))
		}
		return nil, err
	}
	pinVal, pinGen := "", ""
	if pin {
		pinVal = randomPIN(8)
		pinGen = pinVal
	}
	var userID *int64
	if u := auth.UserFrom(ctx); u != nil {
		uid := u.ID
		userID = &uid
	}
	opts := share.CreateOpts{NodeID: node.ID, PIN: pinVal, CreatedBy: userID, CreatedVia: auth.TokenUserFrom(ctx), NotifyDownload: notifyDownload}
	if expiresInDays > 0 {
		t := time.Now().AddDate(0, 0, expiresInDays)
		opts.ExpiresAt = &t
	}
	if maxDownloads > 0 {
		opts.MaxDownloads = &maxDownloads
	}
	// Permission-rule settings (link_policy.go), as on the explorer's door.
	if gen := applyLinkPolicy(&opts, linkSettings(ctx, a.acl), time.Now()); gen != "" {
		pinGen = gen
	}
	sh, err := a.share.Create(ctx, opts)
	if err != nil {
		return nil, err
	}
	// ForStorageCaller: the link goes back to the caller in the answer (the
	// AI and MCP tools, ShareX, an uploader's reply), so while nobody named
	// the install's address it is the address that caller reached filex at
	// - when the door marked it (tenanturl.Resolver.WithCaller).
	url := a.tenants.ForStorageCaller(ctx, s.ID) + "/s/" + sh.Token
	encrypted, _ := newE2eRoots(a.store).mark(ctx, s.ID, s.Name, node.Path, node.Type == model.NodeTypeDirectory)
	return &aiShareResult{
		URL:          url,
		Token:        sh.Token,
		Path:         joinAdapterPath(s.Name, node.Path),
		HasPin:       sh.PinHash != "",
		Pin:          pinGen,
		ExpiresAt:    sh.ExpiresAt,
		MaxDownloads: sh.MaxDownloads,

		NotifyDownload: sh.NotifyDownload,

		Encrypted: encrypted,
		// opts.PIN: the PIN this call generated or the permission rule
		// forced - the creator's own answer, the one time it is said.
		DownloadCommand: downloadCommandFor(url, opts.PIN, node.Name, node.Type == model.NodeTypeDirectory),
	}, nil
}

// RevokeShare revokes a share by its token, under the rule the explorer's
// DELETE /api/files/share/{id} asks (shareRevokeRefusal): inside the caller's
// tenant and token root, and the caller's own link unless it is an admin's.
func (a *aiOps) RevokeShare(ctx context.Context, token string) error {
	if a.share == nil {
		return errors.New("sharing is not enabled on this server")
	}
	sh, err := a.store.GetShareByToken(ctx, token)
	if err != nil || sh == nil {
		return denied(storage.ErrNotFound, "share not found")
	}
	switch err := shareRevokeRefusal(ctx, a.store, sh); {
	case errors.Is(err, errShareHidden):
		// The answer a token that never existed gets, word for word.
		return denied(storage.ErrNotFound, "share not found")
	case err != nil:
		return denied(errAIForbidden, "%s", err.Error())
	}
	return a.store.RevokeShare(ctx, sh.ID)
}

// ───── server-side zip / unzip ─────
//
// Both operations are SERVER-SIDE: the archive is assembled / extracted into
// the configured storage and only metadata (the dest entry / a file count)
// crosses the AI surface. Large archives never travel as a base64 blob over
// MCP — to hand a zip to someone, call CreateShare on the result.

// Zip packs one or more source paths (files or folders) into a new zip at dest.
// Every source AND the dest pass resolveStorage, so a confined token's root
// ceiling is enforced on each path. Folders are walked recursively via the
// driver's List/Read. All sources must live on the same storage as dest.
func (a *aiOps) Zip(ctx context.Context, sources []string, dest string) (*aiEntry, error) {
	if len(sources) == 0 {
		return nil, errors.New("at least one source path required")
	}
	sDest, relDest, err := a.resolveStorage(ctx, dest)
	if err != nil {
		return nil, err
	}
	if relDest == "" {
		return nil, errors.New("dest path required")
	}
	if sDest.ReadOnly {
		return nil, storage.ErrReadOnly
	}
	if err := a.gate(ctx, sDest, writegate.Writes(relDest)); err != nil {
		return nil, err
	}
	destNeed := a.writeNeed(ctx, sDest, relDest)
	if err := a.can(ctx, sDest, relDest, destNeed); err != nil {
		return nil, err
	}
	// An archive written where there was no file, under a key file's or a
	// `.fxe`'s name, is a new encryption by name (e2e_policy_gate.go) — a
	// folder with the name included, which destNeed reads as files.modify.
	if err := a.checkE2E(ctx, sDest, relDest); err != nil {
		return nil, err
	}
	// The archive is a new plaintext file where it lands: never in an
	// encrypted folder, as any other write from here.
	destDir := aiParent(relDest)
	if err := a.plaintextRefusal(ctx, sDest, destDir); err != nil {
		return nil, err
	}
	drvDest, err := a.resolver(sDest.ID)
	if err != nil {
		return nil, err
	}
	wr, ok := drvDest.(storage.Writer)
	if !ok {
		return nil, storage.ErrUnsupported
	}

	// Every source is judged before a byte is packed: what the explorer's
	// archive/create asks (packSourceRefusal: files.download, never filex's
	// own names), and the encryption boundary a copy to destDir would cross
	// (e2e.GuardTransfer: an encrypted file does not leave its folder inside
	// a zip either; the encrypted folder itself may, its key file goes with
	// it).
	srcRels := make([]string, 0, len(sources))
	for _, src := range sources {
		sSrc, relSrc, rerr := a.resolveStorage(ctx, src)
		if rerr != nil {
			return nil, rerr
		}
		if relSrc == "" {
			return nil, errors.New("source path required (cannot zip a storage root)")
		}
		if sSrc.ID != sDest.ID {
			return nil, errors.New("zip sources must be on the same storage as dest")
		}
		if perr := packSourceRefusal(ctx, a.acl, a.store, sSrc.ID, relSrc); perr != nil {
			var pr *packRefusal
			if !errors.As(perr, &pr) {
				return nil, perr
			}
			if pr.v.ByPerm() {
				return nil, denied(errAIForbidden, "access denied: your account lacks the %s permission (packing %s takes its bytes)", perm.FilesDownload, src)
			}
			return nil, denied(errAIForbidden, "access denied: no permission to download %s", src)
		}
		srcRels = append(srcRels, relSrc)
	}
	if lk, ok := a.store.(e2e.NodeByPathLookup); ok {
		if gerr := guardTransfer(ctx, lk, askStorages(ctx, a.resolver), sDest.ID, srcRels, sDest.ID, destDir); gerr != nil {
			return nil, gerr
		}
	}

	// archive/zip writes forward-only, so build into a tmp file then stream
	// the finished archive back into storage (archive.go Add pattern).
	tmp, err := os.CreateTemp("", "filex-ai-zip-*.zip")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	defer tmp.Close()

	zw := zip.NewWriter(tmp)
	namer := newMemberNamer()
	// Every file packed from inside a source folder answers the rule a
	// download of that file answers (memberRule), not only the folder.
	rule := newMemberRule(a.acl, a.store)
	for _, relSrc := range srcRels {
		// Every source is on sDest's storage (checked above).
		if aerr := a.zipAdd(ctx, zw, drvDest, sDest.ID, relSrc, path.Base(relSrc), namer, rule); aerr != nil {
			_ = zw.Close()
			return nil, aerr
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		return nil, err
	}
	stat, err := tmp.Stat()
	if err != nil {
		return nil, err
	}
	size := stat.Size()
	if err := storage.EnsureFileTarget(ctx, drvDest, relDest); err != nil {
		return nil, err
	}
	// The last moment at which the bytes this archive is about to replace still
	// exist -- see writehook/overwrite.go. Wrapped like WriteStream above so
	// aiStatus answers 503 rather than letting mapDriverErr substring-match
	// the text into a 404/409.
	done, err := writehook.Overwrite(ctx, sDest.ID, relDest)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", errAISnapshotRefused, err)
	}
	defer done()
	ctx, err = filesum.Write(ctx, wr, relDest, tmp, size)
	if err != nil {
		return nil, err
	}
	mime := mimeByExt(relDest)
	if mime == "" {
		mime = "application/zip"
	}
	a.cacheUpsertFile(ctx, sDest, relDest, size, mime)
	e := &aiEntry{
		Path:         joinAdapterPath(sDest.Name, relDest),
		Name:         path.Base(relDest),
		Type:         "file",
		Size:         bytesOf(size),
		Mime:         mime,
		LastModified: time.Now().UnixMilli(),
	}
	markE2e(ctx, newE2eRoots(a.store), sDest, relDest, e)
	return e, nil
}

// zipAdd writes rel (a file or directory) into zw under the zip-internal path
// `base`. Directories recurse via the driver's List. `base` is composed from
// already-cleaned basenames, so it is zip-slip-safe by construction; the file
// branch still routes through sanitizeZipPath (memberNamer) as defense in
// depth. `namer` names the members: the same name twice keeps the first, so
// colliding sources don't error. A file rule refuses (memberRule: files.download on that file) is left out,
// as the explorer's folder archive leaves it out - before it is named, so it
// takes no name from a file that is packed.
func (a *aiOps) zipAdd(ctx context.Context, zw *zip.Writer, drv storage.Driver, storageID int64, rel, base string, namer *memberNamer, rule *memberRule) error {
	st, err := drv.Stat(ctx, rel)
	if err != nil {
		return err
	}
	if st.Kind == storage.KindDirectory {
		objs, lerr := drv.List(ctx, rel)
		if lerr != nil {
			return lerr
		}
		if len(objs) == 0 {
			// Preserve the empty directory as a zip dir entry.
			if marker := strings.Trim(base, "/"); marker != "" {
				_, _ = zw.Create(strings.Map(leafname.SavedRune, marker) + "/")
			}
			return nil
		}
		for _, o := range objs {
			// syspath.IsName — the same members the share ZIP leaves out
			// (sharezip.CollectFiles). This copy of the list did not know
			// `.versions` or `.filex-open`, so zipping a storage root packed
			// old versions and the desktop's working copies.
			if syspath.IsName(o.Name) {
				continue
			}
			childRel := o.Path
			if childRel == "" {
				childRel = path.Join(rel, o.Name)
			}
			if aerr := a.zipAdd(ctx, zw, drv, storageID, childRel, path.Join(base, o.Name), namer, rule); aerr != nil {
				return aerr
			}
		}
		return nil
	}
	if !rule.allows(ctx, storageID, rel) {
		return nil
	}
	// The same name twice keeps the first, as it always did; two names that
	// become one once saved are numbered (memberNamer).
	safe, dup, err := namer.name(base)
	if err != nil {
		return err
	}
	if dup {
		return nil
	}
	src, err := a.body.Resolve(ctx, drv, storageID, rel, nil)
	if err != nil {
		return err
	}
	rc, err := src.Open(ctx)
	if err != nil {
		return err
	}
	defer rc.Close()
	fw, err := zw.Create(safe)
	if err != nil {
		return err
	}
	if _, err := io.Copy(fw, rc); err != nil {
		return err
	}
	return nil
}

// Unzip extracts the zip at src into destDir. Both pass resolveStorage (the
// confinement ceiling is enforced up front), and every member is zip-slip
// sanitized + re-checked to stay under destDir. Returns the count of files
// written. src and destDir must be on the same storage.
// The returned refused count is how many members the pre-write snapshot guard
// turned away, as distinct from a member skipped for a permanent reason
// (zip-slip, kind conflict). When every member was refused and nothing landed,
// the error is errAISnapshotRefused.
func (a *aiOps) Unzip(ctx context.Context, src, destDir string) (int, int, memberSkips, error) {
	// Declared before the first early return so every one of them can name it;
	// it stays 0 until the member loop below actually runs.
	refused := 0
	// skips: the members left out for their names (archive_skips.go).
	var skips memberSkips
	sSrc, relSrc, err := a.resolveStorage(ctx, src)
	if err != nil {
		return 0, refused, skips, err
	}
	if relSrc == "" {
		return 0, refused, skips, errors.New("src path required")
	}
	sDst, relDst, err := a.resolveStorage(ctx, destDir)
	if err != nil {
		return 0, refused, skips, err
	}
	if sSrc.ID != sDst.ID {
		return 0, refused, skips, errors.New("unzip dest must be on the same storage as src")
	}
	if sDst.ReadOnly {
		return 0, refused, skips, storage.ErrReadOnly
	}
	if err := a.can(ctx, sDst, relDst, perm.FilesCreate); err != nil {
		return 0, refused, skips, err
	}
	// An archive that is ciphertext cannot be opened here (no key): the rule
	// file_read asks. Where the members land is judged below, member by
	// member, before any of them is written.
	if err := a.encryptedRefusal(ctx, sSrc, relSrc); err != nil {
		return 0, refused, skips, err
	}
	drv, err := a.resolver(sSrc.ID)
	if err != nil {
		return 0, refused, skips, err
	}
	wr, ok := drv.(storage.Writer)
	if !ok {
		return 0, refused, skips, storage.ErrUnsupported
	}

	// archive/zip needs a ReaderAt+Seeker — materialize to a tmp file first.
	srcBody, err := a.body.Resolve(ctx, drv, sSrc.ID, relSrc, nil)
	if err != nil {
		return 0, refused, skips, err
	}
	rc, err := srcBody.Open(ctx)
	if err != nil {
		return 0, refused, skips, err
	}
	tmp, err := os.CreateTemp("", "filex-ai-unzip-*.zip")
	if err != nil {
		_ = rc.Close()
		return 0, refused, skips, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_, cerr := io.Copy(tmp, rc)
	_ = rc.Close()
	_ = tmp.Close()
	if cerr != nil {
		return 0, refused, skips, cerr
	}

	zr, err := zip.OpenReader(tmpName)
	if err != nil {
		return 0, refused, skips, fmt.Errorf("not a zip: %w", err)
	}
	defer zr.Close()

	dest := strings.Trim(relDst, "/")
	// A member name in a DOS code page is read decoded (zip_names.go).
	names := zipNamesFor(ctx)
	// The members land as plaintext: never in an encrypted folder
	// (plaintextRefusal, the rule file_write asks). Judged
	// per member, because one can land in an encrypted folder that sits
	// UNDER an ordinary destination (`kasa/` in the archive, `<dest>/kasa`
	// encrypted on the storage), and before anything is written, so a
	// refusal leaves nothing half-extracted.
	ask := askStorage(ctx, a.resolver, sDst.ID).Remembered()
	judged := map[string]bool{}
	for _, f := range zr.File {
		safeRel, serr := sanitizeZipPath(names.name(f))
		if serr != nil {
			continue
		}
		dir := aiParent(strings.Trim(path.Join(dest, safeRel), "/"))
		if judged[dir] {
			continue
		}
		judged[dir] = true
		if err := a.plaintextRefusalAsking(ctx, ask, sDst, dir); err != nil {
			return 0, refused, skips, err
		}
	}
	// An archive the caller may not download stays that way in its members:
	// one landing where download is allowed would hand out its contents
	// (protoperm.DownloadLifted, the rule a copy and a move ask). Judged
	// before anything is written, so a refusal leaves nothing half-extracted.
	if err := a.unzipLiftRefusal(ctx, sSrc, relSrc, sDst, dest, zr.File, names); err != nil {
		return 0, refused, skips, err
	}
	mkdirer, _ := drv.(storage.Mkdirer)
	locks := a.lockView(ctx, sDst)
	// refuses leaves out a member the caller may not write where it lands,
	// asked of each one (memberRefusal, the explorer's extraction's rule): the
	// destination folder was asked once, above.
	type refusal = func(*acl.Set, string, func() bool) string
	refuses := func(string, string, refusal) bool { return false }
	if a.acl != nil {
		set, serr := callerSetOn(ctx, a.acl, a.store, sDst.ID)
		if serr != nil {
			return 0, refused, skips, serr
		}
		refuses = func(member, target string, why refusal) bool {
			reason := why(set, target, func() bool { return storage.Exists(ctx, drv, target) })
			if reason == "" {
				return false
			}
			slog.Warn("ai unzip: skipped a member the account may not write", slog.String("why", reason))
			skips.add(member, reason)
			return true
		}
	}
	count := 0
	for _, f := range zr.File {
		member := names.name(f)
		safeRel, serr := sanitizeZipPath(member)
		if serr != nil {
			slog.Warn("ai unzip: skipped zip-slip entry", slog.String("name", member), slog.String("err", serr.Error()))
			skips.add(member, skipUnsafePath)
			continue
		}
		// The one name rule every door asks (leafname, task #238), as the
		// explorer's extraction asks it (landing.target).
		if lerr := leafname.CheckPath(safeRel); lerr != nil {
			slog.Warn("ai unzip: skipped a member for its name", slog.String("why", lerr.Error()))
			skips.add(member, skipNameNotAllowed)
			continue
		}
		target := strings.Trim(path.Join(dest, safeRel), "/")
		// resolveStorage refused a reserved DESTINATION; a member under one of
		// filex's own names inside an ordinary destination is skipped here,
		// and so is one that would land on a document an app has frozen
		// (counted as refused: it is not the archive's fault, and nothing
		// about retrying changes it while the freeze lasts). Judged as every
		// write from here is (keyless): a member named like an encrypted
		// folder's key file is skipped, so an archive cannot plant one.
		if gerr := writegate.Check(locks, 0, keyless(writegate.Writes(target))); gerr != nil {
			slog.Warn("ai unzip: skipped member", slog.String("name", f.Name), slog.String("why", gerr.Error()))
			if errors.Is(gerr, writegate.ErrLocked) {
				refused++
			}
			continue
		}
		// Defense in depth: the joined target must stay under destDir (which is
		// itself within the confinement root, validated above).
		if dest != "" && !strings.HasPrefix(target+"/", dest+"/") {
			slog.Warn("ai unzip: target escapes dest after join", slog.String("target", target))
			continue
		}
		if strings.HasSuffix(member, "/") {
			if mkdirer != nil {
				if refuses(member, target, folderRefusal) {
					continue
				}
				if kerr := storage.EnsureDirTarget(ctx, drv, target); kerr != nil {
					slog.Warn("ai unzip: skipped folder colliding with a file",
						slog.String("target", target), slog.String("err", kerr.Error()))
					continue
				}
				_ = mkdirer.Mkdir(ctx, target)
				a.cacheUpsertDir(ctx, sDst, target)
			}
			continue
		}
		// An archive carrying both `X` and `X/y` would reproduce the very
		// collision this guard exists to stop — skip the member, keep the rest.
		if kerr := storage.EnsureFileTarget(ctx, drv, target); kerr != nil {
			if reason := reasonOfWrite(kerr); reason != "" {
				skips.add(member, reason)
			}
			slog.Warn("ai unzip: skipped member colliding with what is there",
				slog.String("target", target), slog.String("err", kerr.Error()))
			continue
		}
		if refuses(member, target, memberRefusal) {
			continue
		}
		// A member that would CREATE an encrypted folder's key file or a
		// `.fxe` is skipped like one of filex's own names
		// (e2e_policy_gate.go); replacing one that is there is not a new
		// encryption.
		// Neither line names the member: its name can say as much as its
		// contents. An undecided rule was logged where it was asked
		// (e2epolicy.DoorError).
		if eerr := checkE2EWrite(ctx, a.e2e, drv, auth.UserFrom(ctx), sDst, target); eerr != nil {
			if !isE2EUndecided(eerr) {
				slog.Warn("ai unzip: skipped a member the encryption rule refused", slog.String("why", eerr.Error()))
			}
			continue
		}
		// The last moment at which the bytes this member is about to replace
		// still exist -- see writehook/overwrite.go. Counted in `refused`,
		// never folded into the permanent skips above: those are user-caused
		// and retrying changes nothing, this one is transient.
		done, kerr := writehook.Overwrite(ctx, sDst.ID, target)
		if kerr != nil {
			slog.Warn("ai unzip: skipped member refused: snapshot",
				slog.String("target", target), slog.String("err", kerr.Error()))
			refused++
			continue
		}
		frc, oerr := f.Open()
		if oerr != nil {
			done()
			slog.Warn("ai unzip: member open", slog.String("name", f.Name), slog.String("err", oerr.Error()))
			continue
		}
		// This member's context, not the archive's: it carries its checksum.
		mctx, werr := filesum.Write(ctx, wr, target, frc, int64(f.UncompressedSize64))
		_ = frc.Close()
		if werr != nil {
			done()
			if reason := reasonOfWrite(werr); reason != "" {
				skips.add(member, reason)
			}
			slog.Warn("ai unzip: write", slog.String("target", target), slog.String("err", werr.Error()))
			continue
		}
		a.cacheUpsertFile(mctx, sDst, target, int64(f.UncompressedSize64), mimeByExt(target))
		done()
		count++
	}
	if count == 0 && refused > 0 {
		// Fail-closed at the batch level, mirroring every single-write guard
		// site: nothing landed, and it was refused rather than absent.
		return 0, refused, skips, errAISnapshotRefused
	}
	return count, refused, skips, nil
}

// unzipLiftRefusal is the download rule for an extraction (Unzip): the
// archive at src is the source of every member, and each member lands at its
// own path under dest on the same storage - under the name the extraction
// gives it (names: a code-page name decoded, zip_names.go). nil when the
// caller may download the archive, or when no member would land where they
// may download.
func (a *aiOps) unzipLiftRefusal(ctx context.Context, sSrc *model.Storage, src string, sDst *model.Storage, dest string, files []*zip.File, names zipNames) error {
	if a.acl == nil {
		return nil
	}
	set, err := callerSetOn(ctx, a.acl, a.store, sSrc.ID)
	if err != nil {
		return err
	}
	if protoperm.CanRead(set, src) {
		return nil
	}
	for _, f := range files {
		safeRel, serr := sanitizeZipPath(names.name(f))
		if serr != nil {
			continue
		}
		target := strings.Trim(path.Join(dest, safeRel), "/")
		if protoperm.DownloadLifted(set, src, set, target) {
			return liftDenied(sSrc, src, sDst, target)
		}
	}
	return nil
}

// liftDenied is the agent surface's refusal when the download rule says no
// (downloadLift): it names the permission and both ends, as the explorer's
// refusal names the permission and the rule.
func liftDenied(sSrc *model.Storage, src string, sDst *model.Storage, dst string) error {
	return denied(errAIForbidden, "access denied: your account lacks the %s permission on %s, and this would put it where it has it (%s)",
		perm.FilesDownload, joinAdapterPath(sSrc.Name, src), joinAdapterPath(sDst.Name, dst))
}

// ───── catalogue helpers ─────
//
// These used to be headed "cache mirror helpers (best-effort; sync reconciles
// later)", and that heading was the bug. The periodic sync exists to DISCOVER
// changes filex did not make — an object dropped in a bucket with `aws s3 cp`,
// a file written on the mount by another process. A write filex performed
// itself needs no discovery, and leaning on the sync for it meant an
// agent-written file was unsearchable and invisible to every open explorer for
// up to the poll interval (900 s by default).

// cacheUpsertFile records a file the AI surface just wrote: row, search index,
// thumbnail, write hook and a change frame for the folder — all of it through
// the shared Syncer.
func (a *aiOps) cacheUpsertFile(ctx context.Context, s *model.Storage, rel string, size int64, mime string) {
	if a.sync().Write(ctx, s, rel, size, mime) {
		return
	}
	// The row could not be written, but the bytes ARE on the storage, so the
	// file event is still true. Emit it with a transient node — the write hook
	// skips the AV enqueue for id-less rows. (The Syncer has already emitted
	// the change frame; it does that on every path for this exact reason.)
	clean := normalizeDBPath(rel)
	/* bag:b3 event + koru:k2 av — single post-write gate.
	   writehook.Created because the row lookup that would have answered
	   "did this path exist" is the very thing that just failed; claiming an
	   edit we cannot see is worse than the pre-file.updated behaviour. */
	writehook.OnFileWritten(ctx, s.ID, &model.Node{
		StorageID: s.ID,
		Name:      path.Base(clean),
		Path:      clean,
		Type:      model.NodeTypeFile,
		Size:      size,
		Mime:      mime,
	}, a.origin, writehook.Created)
}

// dispatchThumb fires async thumbnail generation for a freshly written file —
// the same behaviour manager uploads get in upload.go. AI-surface writes
// (upload, write, unzip) previously skipped this entirely, so agent-uploaded
// images showed the broken-image placeholder in grid view (issue #3). Nil
// pipeline (tests / thumbs disabled) and nil node are no-ops; generation is
// not part of the write SLA.
func (a *aiOps) dispatchThumb(node *model.Node) {
	if a.thumbs == nil || node == nil {
		return
	}
	go func(n *model.Node) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Warn("ai: thumbnail panic", slog.Any("recover", rec))
			}
		}()
		tctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := a.thumbs.GenerateThumb(tctx, n); err != nil && err != thumb.ErrSkipped {
			slog.Warn("ai: thumbnail dispatch",
				slog.Int64("node", n.ID),
				slog.String("err", err.Error()))
		}
	}(node)
}

// cacheUpsertDir records a directory the AI surface just created, and any
// parents of it that had no row yet.
//
// ⚠ The old version gave up when a parent had no row (walkParent returned an
// error), so a mkdir two levels deep into an uncatalogued folder recorded
// nothing at all. EnsureDirChain creates the chain instead — the same thing the
// browser upload path does, for the same reason.
func (a *aiOps) cacheUpsertDir(ctx context.Context, s *model.Storage, rel string) {
	a.sync().Mkdir(ctx, s, rel)
}

// cacheMove re-homes the moved item — and, when it is a folder, every cached
// descendant — then tells both the folder it left and the folder it arrived in.
func (a *aiOps) cacheMove(ctx context.Context, s *model.Storage, srcRel, dstRel string) {
	// MoveRows, not Move: aiOps.Move fires its own OnFileMoved with its own
	// origin, and Syncer.Move would fire a second one.
	if !a.sync().MoveRows(ctx, s, srcRel, dstRel) {
		a.adoptMoved(ctx, s, dstRel)
	}
	srcDir := path.Dir(normalizeDBPath(srcRel))
	dstDir := path.Dir(normalizeDBPath(dstRel))
	// ⚠ Outside any success check. The bytes have moved either way, so both
	// listings are already wrong; a missing source row is a bookkeeping miss,
	// not a reason to also leave two open explorers stale.
	ev := realtime.ChangeEvent{
		Action:  "move",
		Name:    path.Base(normalizeDBPath(srcRel)),
		NewName: path.Base(normalizeDBPath(dstRel)),
	}
	emitFolderChange(s.ID, srcDir, ev)
	if dstDir != srcDir {
		emitFolderChange(s.ID, dstDir, ev)
	}
}

// adoptMoved records the destination of a move whose SOURCE had no catalogue
// row — a file that reached the storage some other way and that filex has
// therefore never seen.
//
// ⚠ Without this the change frame above is honest but useless: it tells the
// destination folder to reload, the reload reads the catalogue, and the
// catalogue still has nothing, so the file stays invisible. Announcing a
// folder is only half the job when the row is missing too.
//
// WriteRows, not Write: this is still ONE move. aiOps.Move fires OnFileMoved
// for it, and Write would add an OnFileWritten and a second change frame for
// the same event.
//
// The driver is asked for the size and mime rather than guessing: a row
// claiming "file, 0 bytes" would put a wrong size in the listing and in the
// quota. A driver that cannot answer leaves things exactly as they were.
func (a *aiOps) adoptMoved(ctx context.Context, s *model.Storage, dstRel string) {
	if a.resolver == nil {
		return
	}
	drv, err := a.resolver(s.ID)
	if err != nil {
		return
	}
	obj, err := drv.Stat(ctx, strings.TrimPrefix(normalizeDBPath(dstRel), "/"))
	if err != nil {
		return
	}
	if obj.Kind == storage.KindDirectory {
		a.sync().Mkdir(ctx, s, dstRel)
		return
	}
	mime := obj.Mime
	if mime == "" {
		mime = mimeByExt(dstRel)
	}
	a.sync().WriteRows(ctx, s, dstRel, obj.Size, mime)
}

// walkParent resolves the parent dir of rel to a *int64 node id (nil at
// root) using ListNodesByParent. Mirrors manager.walkDirID.
func (a *aiOps) walkParent(ctx context.Context, storageID int64, rel string) (*int64, error) {
	dir := path.Dir(strings.Trim(rel, "/"))
	if dir == "." || dir == "/" || dir == "" {
		return nil, nil
	}
	var parentPtr *int64
	for _, segment := range strings.Split(dir, "/") {
		if segment == "" {
			continue
		}
		nodes, err := a.store.ListNodesByParent(ctx, storageID, parentPtr)
		if err != nil {
			return nil, err
		}
		matched := false
		for _, n := range nodes {
			if n.Name == segment && n.Type == model.NodeTypeDirectory {
				id := n.ID
				parentPtr = &id
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("parent dir not found: %s", segment)
		}
	}
	return parentPtr, nil
}
