// Package dav exposes filex storages as a WebDAV server under /dav.
//
// Layout: /dav/<storage-name>/<path> — the first path segment selects a
// configured storage; the (virtual) root collection lists every storage the
// authenticated caller may see. The heavy lifting is done by
// golang.org/x/net/webdav; this package contributes:
//
//   - HTTP Basic authentication (username = account e-mail OR the account's
//     username, whichever the client typed; the password is tried first
//     against the account password, then as an API token), see authenticate().
//   - A composite webdav.FileSystem bridging storage.Driver + its optional
//     capability sub-interfaces (fs.go / file.go).
//   - Authorization: storage read_only flag, ACL/RBAC via internal/acl, and
//     API-token verb scopes — enforced BOTH in a pre-gate here (so read-only /
//     forbidden writes deterministically return 403; x/net/webdav maps
//     filesystem errors to 404/405, never 403) AND inside the FileSystem
//     (defense in depth).
//   - Class-2 locking (internal/davlock) so Windows drive mapping can write.
//   - Best-effort DB node-cache + search-index + thumbnail sync after
//     mutations (dbsync.go) — a sync failure never breaks the WebDAV reply.
//
// Kill switch: FILEX_DAV=0 (config.DAV.Enabled) — the handler then answers
// 404 for the whole subtree.
package dav

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/davlock"
	"github.com/brf-tech/filex/backend/internal/davlogin"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/httpx"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/protocolauth"
	"github.com/brf-tech/filex/backend/internal/protocolsync"
	"github.com/brf-tech/filex/backend/internal/protoperm"
	"github.com/brf-tech/filex/backend/internal/quota"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/space"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/versioning"
	"github.com/brf-tech/filex/backend/internal/writegate"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// Prefix is the URL prefix the handler is mounted at.
const Prefix = "/dav"

// Config wires the handler to the server's shared services.
type Config struct {
	// Enabled — FILEX_DAV kill switch. When false ServeHTTP answers 404.
	Enabled bool
	Store   db.Store
	// Resolver returns the live storage.Driver for a storage id (the same
	// resolver the API handlers use).
	Resolver func(int64) (storage.Driver, error)
	// ACL resolves per-user grants (RBAC). Required.
	ACL *acl.Resolver
	// E2EPolicy is who may encrypt (internal/e2epolicy): a write that CREATES
	// an encrypted folder's key file or a `.fxe` asks it
	// (protoperm.EncryptionAllowed). The router's own, handed over like ACL.
	// nil: NewHandler builds one over Store (protoperm.EncryptionPolicy), so a
	// lost wiring line never switches the rule off.
	E2EPolicy *e2epolicy.Service
	// Index — optional search index; mutated nodes are (re/de)indexed.
	Index *search.Index
	// Thumbs — optional thumbnail pipeline; written files get async thumbs.
	Thumbs *thumb.Pipeline
	// Body resolves where a file's bytes are: the storage driver, or filex's
	// staging area while a staged upload is still transferring. Nil-safe —
	// unwired means driver-only, which is what /dav did before staging.
	Body *filebody.Resolver
	// Quota enforces the account's storage ceiling. Nil disables the check,
	// which is right for a test and wrong for the server — see preGate.
	Quota *quota.Service
	// Space answers the RFC 4331 quota properties (internal/space, quota.go),
	// shared with every other surface. nil: NewHandler builds one over
	// Resolver and Quota.
	Space *space.Service
	// Versions and Untrash (a node out of a storage's trash, back to where it
	// was) put a document back whose save was refused (refusedsave.go). nil:
	// that way back is not taken.
	Versions *versioning.Service
	Untrash  func(ctx context.Context, storageID, nodeID int64) error
	// MultiTenant mirrors config.MultiTenant for the login policy check.
	MultiTenant bool
	// Auth is the shared protocol credential resolver. Nil builds a private
	// one, which is correct for a test but wrong for the server: a resolver
	// per protocol is a credential cache per protocol, and therefore a
	// different answer per protocol to how long a revoked password keeps
	// working.
	Auth *protocolauth.Resolver
	// Locks is the table of who is editing a file, shared with the API that
	// a mounted drive takes its locks from. Nil builds one over Store.
	Locks *filelock.Service
	// LockDir is where filex kept the WebDAV locks before they were in the
	// database: the live ones there are carried over. Empty: nothing to carry.
	LockDir string
	// Realm for WWW-Authenticate (default "filex").
	Realm string
}

// Handler is the /dav HTTP handler.
type Handler struct {
	cfg   Config
	locks *davlock.System
	auth  *protocolauth.Resolver
	// sync is the shared post-write bookkeeping (node cache, search index,
	// thumbnails, write hooks). Shared with every other protocol server so a
	// fix lands once — see internal/protocolsync.
	sync *protocolsync.Syncer
	// traces are what each person did to a file's name (refusedsave.go).
	traces *saveTraces
}

// NewHandler builds the /dav handler. The lock system is shared across all
// requests (class-2 locks demand server-side state).
func NewHandler(cfg Config) *Handler {
	if cfg.Realm == "" {
		cfg.Realm = "filex"
	}
	// Who may encrypt: the router's rule, or one built over this handler's
	// own store — never none (protoperm.EncryptionPolicy).
	cfg.E2EPolicy = protoperm.EncryptionPolicy(cfg.E2EPolicy, cfg.Store, cfg.ACL, cfg.MultiTenant)
	cfg.Space = space.Ensure(cfg.Space, cfg.Resolver, cfg.Quota)
	// A `root:`-scoped token is honored here since 0.65 (GitHub #151): every
	// grant set /dav asks comes from Principal.ACL, which bounds it to the
	// token's folder, and every storage it resolves by name asks
	// Principal.ReachesStorage. Before 0.65 /dav refused such a token, because
	// it had no place to enforce one. See authenticate.
	pa := cfg.Auth
	if pa == nil {
		pa = protocolauth.New(cfg.Store, cfg.ACL, cfg.MultiTenant)
	}
	if cfg.Locks == nil {
		cfg.Locks = filelock.New(cfg.Store)
	}
	if cfg.LockDir != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		cfg.Locks.ImportFile(ctx, time.Now(), filepath.Join(cfg.LockDir, "dav-locks.json"), cfg.storagesNamed)
		cancel()
	}
	return &Handler{
		cfg:   cfg,
		locks: davlock.New(cfg.Locks),
		auth:  pa,

		traces: newSaveTraces(),

		sync: protocolsync.New(cfg.Store, cfg.Index, cfg.Thumbs, writehook.OriginDAV).WithResolver(cfg.Resolver),
	}
}

// storagesNamed answers every storage a first path segment may mean, whoever
// asks.
func (c Config) storagesNamed(ctx context.Context, name string) ([]int64, error) {
	all, err := c.Store.ListStorages(ctx)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, st := range all {
		if st.Name == name || (name != "" && strings.EqualFold(st.UID, name)) {
			ids = append(ids, st.ID)
		}
	}
	return ids, nil
}

// principal is the resolved caller for one request. It is protocolauth's
// Principal under a local name, so the rest of this package reads unchanged
// while identity, tenant scope, confinement and the ACL all arrive from the
// one door every protocol shares.
type principal struct{ *protocolauth.Principal }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.cfg.Enabled {
		http.NotFound(w, r)
		return
	}

	p, err := h.authenticate(r)
	if err != nil {
		// Too many wrong passwords: 429 says so, with when to come back. Every
		// other failure stays the one indistinguishable 401.
		if t, ok := protocolauth.AsThrottled(err); ok {
			secs := loginguard.RetryAfterSeconds(t.Verdict.RetryAfter)
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			lang := srvtext.Pick(srvtext.FromAcceptLanguage(r.Header.Get("Accept-Language")))
			http.Error(w, t.Verdict.Message(lang), http.StatusTooManyRequests)
			return
		}
		// Nobody could judge it: a 401 has a client ask for another password,
		// or forget the one it kept, when that one is right.
		if b, ok := protocolauth.AsBusy(err); ok {
			w.Header().Set("Retry-After", strconv.Itoa(loginguard.RetryAfterSeconds(b.Verdict.RetryAfter)))
			lang := srvtext.Pick(srvtext.FromAcceptLanguage(r.Header.Get("Accept-Language")))
			http.Error(w, b.Verdict.Message(lang), http.StatusServiceUnavailable)
			return
		}
		if errors.Is(err, protocolauth.ErrUnavailable) {
			http.Error(w, unavailText, http.StatusServiceUnavailable)
			return
		}
		davlogin.Refuse(w, r, h.cfg.Realm, "authentication required")
		return
	}

	// Stamp the account AND the tenant scope in one call. /dav authenticates
	// itself, so it never ran auth.Middleware: without the user a PUT produced
	// a node owned by nobody (bytes uncounted, file event actorless), and
	// without the scope the root collection listed every tenant's storages — a
	// tenant admin who mapped /dav got all ten tenants of a multi-tenant deployment read-write (H4,
	// 2026-08-05). Both halves come from protocolauth now, so a protocol
	// cannot attach one and forget the other.
	r = r.WithContext(p.WithContext(r.Context()))
	// The file activity log's source for what this request does, and - for a
	// GET of the whole file - the mark that the file it opens is a download
	// (readFile.Close). A ranged GET is a player or a resumed transfer asking
	// for a piece: not a download of its own.
	r = r.WithContext(activity.WithSource(r.Context(), activity.Source{
		IP: clientip.FromRequest(r), Protocol: activity.ProtocolWebDAV, Credential: davCredential(p),
	}))
	if r.Method == http.MethodGet {
		if rg := strings.TrimSpace(r.Header.Get("Range")); rg == "" || rg == "bytes=0-" {
			r = r.WithContext(context.WithValue(r.Context(), downloadKey{}, true))
		}
	}
	// A MOVE or COPY onto a file the library replaces by trashing it first:
	// that file is being replaced, not deleted, and a new copy moved onto a
	// document's name this way is the document's next save
	// (protocolsync.Replacing, GitHub #197).
	if r.Method == "MOVE" || r.Method == "COPY" {
		r = r.WithContext(protocolsync.Replacing(r.Context()))
	}

	r = r.WithContext(withSaveLock(r.Context(), r.Header.Get("If")))
	if status, msg := h.preGate(r, p); status != 0 {
		if status < http.StatusBadRequest {
			w.WriteHeader(status)
			return
		}
		// What a refused step of a save leaves behind (refusedsave.go).
		h.stepRefused(p, r, status, msg)
		http.Error(w, msg, status)
		return
	}
	given := r

	// Under a base path (FILEX_BASE_PATH) the library has to see the path the
	// CLIENT used: it writes it into every PROPFIND href and reads it back out
	// of a MOVE/COPY Destination. The base was taken off for the router, so it
	// goes back on here, for the library only — splitDavPath above and below
	// keeps reading base-less paths.
	base, asked := basepath.From(r.Context()), r.URL.Path
	if base != "" {
		u := *r.URL
		u.Path = base + u.Path
		if u.RawPath != "" {
			u.RawPath = base + u.RawPath
		}
		r = r.WithContext(r.Context())
		r.URL = &u
	}
	r = noteQuotaAsked(r)
	ctx, note := withRefusalNote(r.Context(), failureID(r))
	r = r.WithContext(ctx)
	dfs := newFS(h, p)
	dfs.replaces = r.Method == "MOVE" || r.Method == "COPY"
	dfs.describes = r.Method == "PROPFIND"
	defer dfs.endTurn()
	if r.Method == "PROPFIND" && strings.TrimSpace(r.Header.Get("Depth")) != "0" && dfs.unreadable(ctx, asked) {
		http.Error(w, unreadableText, http.StatusForbidden)
		return
	}
	dh := &davlock.Handler{
		Prefix:     base + Prefix,
		FileSystem: dfs,
		Locks:      h.locks,
		Place:      dfs.place,
		Holder:     lockHolder(p.User),
		Exists:     dfs.exists,
		// 503, not the library's 500 (refusal.go).
		Unavailable: func(context.Context) { note.set(refusedUnavailable) },
		Logger: func(req *http.Request, err error) {
			if err != nil {
				slog.Debug("webdav", slog.String("method", req.Method),
					slog.String("path", req.URL.Path), slog.String("err", err.Error()))
			}
		},
	}
	rw := &refusalWriter{ResponseWriter: servedFile(w, r), note: note}
	dh.ServeHTTP(rw, r)
	if rw.status >= http.StatusBadRequest {
		dfs.endTurn()
		_, why := note.answer()
		h.stepRefused(p, given, rw.status, why)
	} else if r.Method == "UNLOCK" {
		if name, rel, ok := splitDavPath(asked); ok && name != "" && rel != "" {
			if st, _, err := h.findStorage(ctx, p, name); err == nil && st != nil {
				h.noteUnlocked(p, st, rel)
			}
		}
	}
}

// lockHolder is the caller as a lock names them.
func lockHolder(u *model.User) filelock.Holder {
	h := filelock.Holder{Client: filelock.ClientWebDAV}
	if u != nil {
		h.UserID, h.Name = u.ID, filelock.NameOf(u)
	}
	return h
}

// servedFile is the writer a request's answer goes through. A GET or a HEAD
// of a file is answered with the file's bytes, and the library picks their
// Content-Type itself (http.ServeContent: the name's extension, else the
// first bytes): a /dav address opened in a browser is a page of filex's
// origin, so that answer carries the headers every file body filex serves
// carries, and an active kind (HTML, SVG, XML) renders as an inert document
// (httpx.ProtectServedResponse). The type the library chose is kept, so a
// WebDAV client sees what it always saw. Every other method answers with
// the library's own XML or with nothing, and passes through.
func servedFile(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return httpx.ProtectServedResponse(w)
	}
	return w
}

// ───────────────────────────── authentication ─────────────────────────────

// authenticate resolves HTTP Basic credentials to a principal. The username
// field carries the account e-mail OR the account's username — identity.Resolve
// decides which, so this surface accepts exactly what the login form does. The
// password is tried in order:
//
//  1. account password (bcrypt against users.password_hash); accounts with
//     TOTP enabled are refused here — Basic auth cannot carry a second
//     factor, so those accounts must mint an API token instead.
//  2. API token (sha256 lookup in api_tokens); the token must belong to the
//     user with that e-mail. A token carrying a `root:` confinement scope is
//     honored (since 0.65): the client reaches that storage and, in it, the
//     folder and the folders on the way to it - Principal.ACL bounds every
//     grant set this handler asks, Principal.ReachesStorage every storage it
//     resolves.
//
// The error is protocolauth.ErrUnauthorized for every ordinary refusal and a
// *protocolauth.ThrottledError when a sign-in limit lock is what refused it,
// and protocolauth.ErrUnavailable when nobody could judge it: the database did
// not answer, or too many sign-ins were being compared (*protocolauth.BusyError).
func (h *Handler) authenticate(r *http.Request) (*principal, error) {
	ident, secret, ok := r.BasicAuth()
	if !ok || secret == "" || strings.TrimSpace(ident) == "" {
		return nil, protocolauth.ErrUnauthorized
	}
	// The address is the one every surface shares (internal/clientip), and it
	// is what the sign-in limit counts by: the peer's, or the forwarded one
	// only when the peer is a trusted proxy.
	ctx := protocolauth.WithSource(r.Context(), loginguard.ProtoDAV, clientip.FromRequest(r))
	// The address the client reached names the tenant on a multi-tenant
	// install — the same Host the web page resolves (docs/PROTOCOLS.md): a
	// drive mapped to a tenant's own address needs no realm in the user name,
	// and `beta/alex` there is refused.
	ctx = auth.WithRequestLoginHost(ctx, r)
	p, err := h.auth.AnyFor(ctx, protocolauth.ConfineHonor, ident, secret)
	if err != nil {
		return nil, err
	}
	// access.webdav (package perm). WebDAV re-authenticates every request,
	// so taking it away ends the mapped drive at its next request.
	if p, err = h.auth.Admit(r.Context(), p, perm.AccessWebDAV, "webdav"); err != nil {
		return nil, err
	}
	return &principal{Principal: p}, nil
}

// ───────────────────────────── authorization ──────────────────────────────

// methodScope maps an HTTP/WebDAV method to the API-token verb scope it
// needs and whether it mutates. Unknown methods report ok=false and are
// rejected with 405 before reaching the library.
func methodScope(m string) (scope string, write bool, ok bool) {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions, "PROPFIND":
		return apitoken.ScopeRead, false, true
	case http.MethodDelete:
		return apitoken.ScopeDelete, true, true
	case http.MethodPut, "MKCOL", "COPY", "MOVE", "LOCK", "UNLOCK", "PROPPATCH":
		return apitoken.ScopeWrite, true, true
	}
	return "", false, false
}

// splitDavPath splits a /dav URL path into (storage-name, storage-relative
// path), the way the FileSystem will (splitStoragePath); ok=false only for
// paths outside the prefix.
func splitDavPath(p string) (name, rel string, ok bool) {
	if p != Prefix && !strings.HasPrefix(p, Prefix+"/") {
		return "", "", false
	}
	name, rel = splitStoragePath(strings.TrimPrefix(p, Prefix))
	return name, rel, true
}

// splitStoragePath is the ONE way a path under /dav becomes (storage, rel):
// the WHOLE path is cleaned, and only then is the first segment taken as the
// storage. Empty name means the /dav root collection.
//
// ⚠⚠ The pre-gate (preGate, via splitDavPath) and the FileSystem (davFS.split)
// both call it, and must: they used to clean differently - the gate split
// off the storage first and cleaned the rest, the FileSystem cleaned first -
// so a `..` that climbed above the storage segment had the gate judge one
// storage and path while the FileSystem acted on another, and what only the
// gate asks (files.download, a folder's app lock, the snapshot before an
// overwrite) was asked about the wrong file (task #238).
func splitStoragePath(p string) (name, rel string) {
	rest := strings.Trim(path.Clean("/"+p), "/")
	if rest == "" || rest == "." {
		return "", ""
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return rest[:i], rest[i+1:]
	}
	return rest, ""
}

// preGate applies the deterministic authorization layer BEFORE the webdav
// library: token verb scopes, read-only storages, missing driver write
// capabilities and ACL levels on the target (and MOVE/COPY destination).
// Returns (0, "") to continue, or an HTTP status + message to short-circuit.
//
// Read-side visibility (RBAC CanSee) is intentionally NOT gated here — the
// FileSystem answers os.ErrNotExist for invisible paths so unauthorized
// callers see the same 404 an absent file yields (privacy: no exists-oracle).
func (h *Handler) preGate(r *http.Request, p *principal) (int, string) {
	scope, write, known := methodScope(r.Method)
	if !known {
		return http.StatusMethodNotAllowed, "method not allowed"
	}
	if !p.HasScope(scope) {
		return http.StatusForbidden, "token scope does not allow " + r.Method
	}
	name, rel, ok := splitDavPath(r.URL.Path)
	if !ok {
		return http.StatusNotFound, "outside /dav"
	}
	if !write {
		// A GET of a file's bytes is a download (internal/perm
		// files.download). Only refused where the path is VISIBLE — an
		// invisible one must keep answering the library's 404, or the refusal
		// becomes an existence oracle.
		if r.Method == http.MethodGet && name != "" && rel != "" {
			if status, msg := h.gateDownload(r.Context(), p, name, rel); status != 0 {
				return status, msg
			}
		}
		return 0, ""
	}
	if name == "" {
		// Mutating the virtual root (PUT /dav, MKCOL /dav/x as a storage…)
		// is meaningless — storages are created in the admin panel.
		return http.StatusMethodNotAllowed, "the /dav root is read-only"
	}
	ctx := r.Context()
	// The FileSystem's own question (findStorage). Asked with less here, the
	// pre-gate was an oracle even though the data path is closed: a read-only
	// storage the caller may not see answered 403 "read-only" where one that
	// does not exist answers 404.
	st, _, err := h.findStorage(ctx, p, name)
	if err != nil {
		return http.StatusServiceUnavailable, unavailText
	}
	if st == nil {
		return http.StatusNotFound, "storage not found"
	}
	// A request that gives an entry its name asks the one rule every door
	// asks of a new name (internal/leafname): no backslash, no NUL, no control
	// character, not only dots. Here, where the answer can be a 400 that says
	// why - past this point x/net/webdav would turn the refusal into a 404 or
	// a 405. MKCOL always makes a new entry; PUT and LOCK make one only when
	// nothing is there.
	switch r.Method {
	case "MKCOL", http.MethodPut, "LOCK":
		if err := h.newNameRefused(ctx, st, rel, r.Method != "MKCOL"); err != nil {
			return http.StatusBadRequest, err.Error()
		}
	}
	// The folder a key is limited to is that key's root: not deleted, renamed
	// or moved, as a storage's root is not (the bound set refuses it too;
	// here the answer can say why).
	if (r.Method == http.MethodDelete || r.Method == "MOVE") && p.IsConfineRoot(st.Name, rel) {
		return http.StatusForbidden, confineRootRefusal
	}
	if status, msg := h.gateWrite(ctx, p, st, rel, r.Method, false); status != 0 {
		return status, msg
	}
	if r.Method == http.MethodDelete {
		if status, msg := h.gateRemoved(ctx, p, st, rel); status != 0 {
			return status, msg
		}
	}

	// ⚠⚠ The quota, which /dav did not enforce at all until 2026-08-16. Every
	// write surface asks it before the bytes land: the manager and the staged
	// upload, S3, SFTP, FTPS, NFS, and since 0.54 the agent API's write funnel
	// (/api/ai/upload, MCP file_write, ShareX, /u/{ticket}) and the text
	// editor, which until then held only the per-file limit. A user at their
	// limit could keep writing indefinitely by mapping a drive — and because
	// syncWrite counts the bytes afterwards, the number in the admin panel just
	// kept climbing past the ceiling.
	//
	// Checked HERE, from Content-Length, rather than at Close: this is before
	// the client has uploaded anything, and it is the only place that can
	// answer 507 Insufficient Storage (RFC 4331 §5) — x/net/webdav turns a
	// Close error into 405, which tells a client to stop trying the METHOD.
	// A PUT with no Content-Length still gets caught at Close; see writeFile.
	if r.Method == http.MethodPut && r.ContentLength > 0 && h.cfg.Quota != nil {
		if u := auth.UserFrom(ctx); u != nil {
			if err := h.cfg.Quota.CheckFileOn(ctx, u.ID, st.ID, r.ContentLength, r.ContentLength); err != nil {
				return quotaAnswer(err)
			}
		}
	}
	if status, msg := h.plaintextRefused(r, st, rel); status != 0 {
		return status, msg
	}
	if status, msg := h.noRoomForNew(r, st, rel); status != 0 {
		return status, msg
	}
	switch r.Method {
	case http.MethodPut, http.MethodDelete, "PROPPATCH":
		if status, msg := h.afterRefusedSave(r, p, st, rel, nil, ""); status != 0 {
			return status, msg
		}
	}

	// MOVE/COPY also mutate the Destination.
	if r.Method == "MOVE" || r.Method == "COPY" {
		if du, err := url.Parse(r.Header.Get("Destination")); err != nil || du.Path == "" {
			return 0, "" // let the library produce its 400
		}
		dpath, inBase := destinationPath(r)
		dname, drel, ok := splitDavPath(dpath)
		if !inBase || !ok || dname == "" {
			return http.StatusBadGateway, "destination outside /dav"
		}
		// RFC 4918 §9.8.5: a destination that IS the source is 403. Compared
		// as the FileSystem will read them: x/net/webdav compares the paths
		// as written, so `./a.txt` or `a//a.txt` passed as another file and
		// the copy removed the destination - the source - before reading it.
		if dname == name && drel == rel {
			return http.StatusForbidden, "the destination is the source"
		}
		if r.Method == "MOVE" && dname != name {
			// Rename cannot span drivers; COPY can (it streams through the
			// composite FileSystem), MOVE would need copy+delete orchestration.
			return http.StatusBadGateway, "cross-storage MOVE is not supported (use COPY + DELETE)"
		}
		dst := st
		if dname != name {
			if dst, _, err = h.findStorage(ctx, p, dname); err != nil {
				return http.StatusServiceUnavailable, unavailText
			}
			if dst == nil {
				return http.StatusConflict, "destination storage not found"
			}
		}
		if status, msg := h.afterRefusedSave(r, p, st, rel, dst, drel); status != 0 {
			return status, msg
		}
		// Nor is anything moved or copied onto it: with Overwrite: T the
		// library would delete it first.
		if p.IsConfineRoot(dst.Name, drel) {
			return http.StatusForbidden, confineRootRefusal
		}
		// The destination's name is the name the MOVE gives or the COPY
		// makes: the same rule, and the same exception for a file already
		// there, which the request replaces under the name it has.
		if err := h.newNameRefused(ctx, dst, drel, true); err != nil {
			return http.StatusBadRequest, err.Error()
		}
		if status, msg := h.gateWrite(ctx, p, dst, drel, r.Method, true); status != 0 {
			return status, msg
		}
		if status, msg := h.plaintextCarried(ctx, st, rel, dst, drel); status != 0 {
			return status, msg
		}
		if r.Method == "COPY" {
			// Who may encrypt (internal/e2epolicy): a COPY that makes a new
			// encrypted item where it lands is asked as that encryption
			// (operator decision 2026-10-03): a `.fxe` or a key file copied to
			// a name that is free, a plain file copied onto either name, a
			// folder that holds either anywhere below it
			// (protoperm.CopyEncryptionAllowed). Here, once per COPY, with the
			// source in hand: gateWrite sees only the destination.
			srcDrv, err := h.cfg.Resolver(st.ID)
			if err != nil {
				return http.StatusInternalServerError, "storage driver unavailable"
			}
			dstDrv, err := h.cfg.Resolver(dst.ID)
			if err != nil {
				return http.StatusInternalServerError, "storage driver unavailable"
			}
			if status, msg := davEncryption(protoperm.CopyEncryptionAllowed(ctx, h.cfg.E2EPolicy, srcDrv, st.ID, rel, dstDrv, dst, drel)); status != 0 {
				return status, msg
			}
		}
		if r.Method == "MOVE" {
			// A new name in the same folder is files.rename, another folder
			// files.move, both at once needs both — at both ends. The
			// FileSystem's Rename asks again; this is where the refusal can
			// name the permission.
			set, err := p.ACL(ctx, st)
			if err != nil {
				return http.StatusServiceUnavailable, unavailText
			}
			for _, need := range perm.RelocateNeeds(st.ID, rel, st.ID, drel) {
				for _, at := range []string{rel, drel} {
					if status, msg := lacksAt(ctx, set, at, need); status != 0 {
						return status, msg
					}
				}
			}
			// Who may encrypt (internal/e2epolicy): a MOVE onto a key file's
			// or a `.fxe`'s name is asked as a PUT of the file there would be:
			// onto a file there it replaces it (Overwrite: T), onto nothing or
			// a folder it creates one. Free are only a folder, a `.fxe` that
			// stays a `.fxe` and a key file that stays its own folder's
			// (protoperm.RenameEncryptionAllowed). Here in the pre-gate, as
			// gateWrite asks a COPY: the FileSystem's Rename cannot answer
			// with a status of its own.
			drv, err := h.cfg.Resolver(st.ID)
			if err != nil {
				return http.StatusInternalServerError, "storage driver unavailable"
			}
			if status, msg := davEncryption(protoperm.RenameEncryptionAllowed(ctx, h.cfg.E2EPolicy, drv, st, rel, drel)); status != 0 {
				return status, msg
			}
		}
		// Either one puts the source's bytes at the destination: not where
		// they would become downloadable while they are not where they are.
		if status, msg := h.gateCarried(ctx, p, r.Method, st, rel, dst, drel, r.Header.Get("Overwrite") != "F"); status != 0 {
			return status, msg
		}
	}
	return 0, ""
}

// destinationPath is the path a MOVE's or a COPY's Destination names, without
// the base path; false when it names none under it.
func destinationPath(r *http.Request) (string, bool) {
	du, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || du.Path == "" {
		return "", false
	}
	return basepath.Strip(basepath.From(r.Context()), du.Path)
}

// noRoomForNew refuses to make an empty file for an account with no room for a
// single byte: an empty PUT, or a LOCK on a free name. It is how a program on
// Windows opens a new file, and the one answer about the quota it is told; the
// PUT of the content is refused after the program has closed the file. What is
// there already is opened, and emptied, all the same.
func (h *Handler) noRoomForNew(r *http.Request, st *model.Storage, rel string) (int, string) {
	if h.cfg.Quota == nil || (r.Method != "LOCK" && (r.Method != http.MethodPut || r.ContentLength != 0)) {
		return 0, ""
	}
	u := auth.UserFrom(r.Context())
	if u == nil {
		return 0, ""
	}
	full := h.cfg.Quota.CheckWriteOn(r.Context(), u.ID, st.ID, 1)
	if full == nil {
		return 0, ""
	}
	if drv, err := h.cfg.Resolver(st.ID); err != nil || storage.Exists(r.Context(), drv, rel) {
		return 0, ""
	}
	return quotaAnswer(full)
}

// quotaAnswer is what the pre-gate answers for the quota's refusal: 507
// (RFC 4331 §5), and 413 for one file over the account's own limit.
func quotaAnswer(err error) (int, string) {
	switch {
	case errors.Is(err, quota.ErrFileTooLarge):
		return http.StatusRequestEntityTooLarge, overLimitText
	case errors.Is(err, quota.ErrTenantQuotaExceeded):
		return http.StatusInsufficientStorage, "tenant storage quota exceeded"
	}
	return http.StatusInsufficientStorage, "quota exceeded"
}

// findStorage is the storage name refers to and what the caller may do on it,
// asked by the pre-gate and by the FileSystem: protocolauth's FindStorage,
// where nil is "none for this caller" and an error a question the catalogue
// did not answer.
func (h *Handler) findStorage(ctx context.Context, p *principal, name string) (*model.Storage, *acl.Set, error) {
	return p.FindStorage(ctx, h.cfg.Store, name, nil)
}

// newNameRefused is the name rule (internal/leafname) for rel's last
// segment, the name a request gives. replaces says the request may land on
// an entry already there (a PUT, a LOCK, a MOVE's or a COPY's destination):
// then an entry that already has the name keeps it - whatever made it, a tab
// or a backslash planted on the disk included - and stays readable,
// deletable and writable (the owner's rule for 0.57: only a NEW name is
// refused). A MKCOL always makes a new entry.
func (h *Handler) newNameRefused(ctx context.Context, st *model.Storage, rel string, replaces bool) error {
	if rel == "" {
		return nil
	}
	err := leafname.Check(path.Base(rel))
	if err == nil || !replaces {
		return err
	}
	if drv, derr := h.cfg.Resolver(st.ID); derr == nil {
		if _, serr := drv.Stat(ctx, rel); serr == nil {
			return nil
		}
	}
	return err
}

// gateCarried refuses a COPY or a MOVE that would put bytes the caller
// may not download where they could: files.download refused on the source -
// on a folder, on any file below it - and allowed at the same place under the
// destination (protoperm.TreeDownloadLifted). Without it a role's part that
// refuses files.download on a path or a name is undone by copying the file,
// or renaming it, to a path the part does not name.
//
// It refuses as well a folder that would put a file where the caller may not
// write one (protoperm.TreeLandingRefused); the two paths themselves are the
// pre-gate's. A COPY is refused whole here, before its first file, rather than
// at the file the FileSystem would stop at.
func (h *Handler) gateCarried(ctx context.Context, p *principal, method string, st *model.Storage, rel string, dst *model.Storage, drel string, replaces bool) (int, string) {
	srcSet, err := p.ACL(ctx, st)
	if err != nil || srcSet == nil {
		return http.StatusServiceUnavailable, unavailText
	}
	dstSet := srcSet
	if dst.ID != st.ID {
		if dstSet, err = p.ACL(ctx, dst); err != nil || dstSet == nil {
			return http.StatusServiceUnavailable, unavailText
		}
	}
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		return http.StatusInternalServerError, "storage driver unavailable"
	}
	_, lifted, err := protoperm.TreeDownloadLifted(ctx, drv, srcSet, rel, dstSet, drel)
	if err != nil {
		return http.StatusInternalServerError, "could not list the source folder"
	}
	if lifted {
		return http.StatusForbidden, lacksPermission(perm.FilesDownload)
	}
	copied, needs := method == "COPY", []perm.Perm{perm.FilesCreate}
	if !copied {
		needs = perm.RelocateNeeds(st.ID, rel, dst.ID, drel)
	}
	kept, err := protoperm.TreeLandingRefused(ctx, drv, srcSet, rel, dstSet, drel, copied, needs...)
	if err != nil {
		return http.StatusInternalServerError, "could not list the source folder"
	}
	if kept.Refused() {
		return lacksAt(ctx, kept.Set, kept.At, kept.Lacks)
	}
	if !replaces {
		return 0, ""
	}
	// Overwrite: T deletes the folder that has the name, and what is in it.
	return h.gateRemoved(ctx, p, dst, drel)
}

// gateRemoved refuses to delete the folder rel for an account that may not
// delete something in it (protoperm.TreeRefused); rel itself is gateWrite's.
func (h *Handler) gateRemoved(ctx context.Context, p *principal, st *model.Storage, rel string) (int, string) {
	set, err := p.ACL(ctx, st)
	if err != nil || set == nil {
		return http.StatusServiceUnavailable, unavailText
	}
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		return http.StatusInternalServerError, "storage driver unavailable"
	}
	kept, err := protoperm.TreeRefused(ctx, drv, set, rel, perm.FilesDelete)
	if err != nil {
		return http.StatusInternalServerError, "could not list the folder"
	}
	if kept.Refused() {
		return lacksAt(ctx, kept.Set, kept.At, kept.Lacks)
	}
	return 0, ""
}

// confineRootRefusal answers a DELETE or a MOVE of the folder a key is limited
// to, or a MOVE or COPY onto it.
const confineRootRefusal = "this key is limited to this folder: the folder itself cannot be deleted, moved or replaced"

// lacksPermission is the refusal sentence for a per-user permission p.
func lacksPermission(p perm.Perm) string {
	return "permission denied: your account lacks the " + string(p) + " permission"
}

// lacksAt refuses action need on rel to an account that may not take it: 403
// that names the permission, or the file type a permission rule blocks
// (acl.Set.BlockedExtension).
//
// ⚠ The blocked type is asked here, before the library runs, and not by the
// FileSystem alone (canWrite). The library answered a LOCK with 200 and the
// PUT after it with 404, so a program on Windows opened the file and never
// heard that it was not saved; and it had put a MOVE's destination in the
// trash by the time Rename refused the name (task #632).
func lacksAt(ctx context.Context, set *acl.Set, rel string, need perm.Perm) (int, string) {
	if set.Can(rel, need) {
		return 0, ""
	}
	if set.AllowsAt(rel, need) {
		if ext := set.BlockedExtension(rel); ext != "" {
			return http.StatusForbidden, srvtext.Text(langFrom(ctx), "server.perm.blocked_extension", srvtext.Vars{"ext": ext})
		}
	}
	return http.StatusForbidden, lacksPermission(need)
}

// langFrom is the language a refusal is said in: the account's.
func langFrom(ctx context.Context) string {
	if u := auth.UserFrom(ctx); u != nil {
		return srvtext.Pick(u.Locale)
	}
	return srvtext.Pick()
}

// gateWrite enforces the write-side policy on one (storage, rel) target:
// read-only flag → 403, missing driver capability → 403, ACL level below
// editor → 403.
func (h *Handler) gateWrite(ctx context.Context, p *principal, st *model.Storage, rel, method string, dest bool) (int, string) {
	if st.ReadOnly {
		return http.StatusForbidden, "storage is read-only"
	}
	drv, err := h.cfg.Resolver(st.ID)
	if err != nil {
		return http.StatusInternalServerError, "storage driver unavailable"
	}
	caps := storage.ComputeCapabilities(drv)
	switch method {
	case http.MethodPut:
		if !caps.Write {
			return http.StatusForbidden, "storage does not support writes"
		}
	case "MKCOL":
		if !caps.Mkdir {
			return http.StatusForbidden, "storage does not support mkdir"
		}
	case http.MethodDelete:
		if !caps.Delete {
			return http.StatusForbidden, "storage does not support delete"
		}
	case "MOVE":
		if !caps.Move {
			return http.StatusForbidden, "storage does not support move"
		}
	case "COPY":
		if !caps.Write {
			return http.StatusForbidden, "storage does not support writes"
		}
	}
	set, err := p.ACL(ctx, st)
	if err != nil {
		return http.StatusServiceUnavailable, unavailText
	}
	// writegate — filex's own names and app locks, the question every write
	// door asks — before the level check, which would read a lock's viewer cap
	// as a plain 403. A COPY only reads its source; everything else changes
	// the path it names (a DELETE or MOVE of a folder takes what is in it).
	//
	// ⚠ Measured before this line: with the signing app's freeze on
	// imza/NDA.docx, `DELETE /dav/depo/imza` answered 204 and the document
	// under signature went to the trash (Word or Explorer on a mapped drive
	// does exactly that). A lock is read with the set, per request, so a
	// freeze taken a second ago counts.
	target := writegate.Writes(rel).As(syspath.Mounted)
	if method == "COPY" && !dest {
		target = writegate.Names(rel).As(syspath.Mounted)
	}
	if err := writegate.Check(set, 0, target); err != nil {
		var le *writegate.LockedError
		if errors.As(err, &le) {
			return http.StatusLocked, "locked by app " + le.Lock.PluginName + ": " + le.Rel
		}
		return http.StatusForbidden, err.Error()
	}
	if set.Effective(rel) < acl.LevelEditor {
		return http.StatusForbidden, "insufficient permissions"
	}
	if need := davPerm(ctx, drv, method, rel, dest); need != "" {
		if status, msg := lacksAt(ctx, set, rel, need); status != 0 {
			return status, msg
		}
	}
	// Who may encrypt (internal/e2epolicy): a request that CREATES an
	// encrypted folder's key file or a `.fxe` needs the policy and
	// files.encrypt. A COPY is asked by preGate, with its source in hand (a
	// copied folder is judged by what it holds); a MOVE too, and only when it
	// is not free (a folder, a `.fxe` that stays a `.fxe`, a key file that
	// stays its own folder's).
	// Whether it creates is protoperm.EncryptionAllowed's to say, not davPerm's:
	// a folder with the name reads as "something to replace" there, and a COPY
	// onto it moves the folder to the trash and creates the file.
	//
	// ⚠ Here, in the pre-gate, and only here. x/net/webdav answers a refused
	// OpenFile with 404, which a client reads as "no such folder"; and under
	// the approval policy the question spends the approval, so the
	// FileSystem's OpenFile after this pre-gate would ask a second time and
	// refuse its own write. A rule that could not be decided is the server's
	// failure (500), not a refusal.
	if davWritesFile(method, dest) {
		return davEncryption(protoperm.EncryptionAllowed(ctx, h.cfg.E2EPolicy, drv, st, rel))
	}
	return 0, ""
}

// davEncryption is what the pre-gate answers for the rule's verdict on a
// write: 403 for its no, 500 for a rule that could not be decided, and
// (0, "") to go on.
func davEncryption(a protoperm.EncryptionAnswer) (int, string) {
	switch a {
	case protoperm.EncryptionRefused:
		return http.StatusForbidden, "creating an encrypted folder or file is not allowed here"
	case protoperm.EncryptionUndecided:
		return http.StatusInternalServerError, protoperm.ErrEncryptionUndecided.Error()
	}
	return 0, ""
}

// davWritesFile reports whether method puts a FILE at its target, which
// creates it when no file is there, and gateWrite asks the rule for it: a PUT
// and a LOCK (x/net/webdav creates an empty file for a lock on nothing, and
// the PUT after it is then an overwrite). Not MKCOL, whose target is a folder,
// not PROPPATCH, which never creates, and not a COPY's destination, which
// preGate asks with the source in hand (protoperm.CopyEncryptionAllowed).
func davWritesFile(method string, dest bool) bool {
	switch method {
	case http.MethodPut, "LOCK":
		return !dest
	}
	return false
}

// davPerm is the per-user permission (internal/perm) a mutating method needs
// on rel — the source, or with dest the destination of a COPY/MOVE. "" means
// the ≥editor level alone decides, as it always did (the source of a COPY,
// which only reads it; UNLOCK, which releases what LOCK took).
func davPerm(ctx context.Context, drv storage.Driver, method, rel string, dest bool) perm.Perm {
	exists := func() bool {
		_, err := drv.Stat(ctx, rel)
		return err == nil
	}
	switch method {
	case http.MethodPut, "LOCK", "PROPPATCH":
		// LOCK and PROPPATCH are how Office and Finder begin a save; the
		// save is a change to a file that is there, or the addition of one.
		if exists() {
			return perm.FilesModify
		}
		return perm.FilesCreate
	case "MKCOL":
		return perm.FilesCreate
	case http.MethodDelete:
		return perm.FilesDelete
	case "MOVE":
		// Whether a MOVE is a rename (same folder), a move or both depends
		// on the two paths together: preGate asks once it has both, and the
		// FileSystem's Rename checks replacing what is at the destination.
		return ""
	case "COPY":
		if !dest {
			return ""
		}
		if exists() {
			return perm.FilesModify
		}
		return perm.FilesCreate
	}
	return ""
}

// gateDownload refuses a GET of a visible file the caller may not download.
func (h *Handler) gateDownload(ctx context.Context, p *principal, name, rel string) (int, string) {
	st, set, err := h.findStorage(ctx, p, name)
	if err != nil {
		// Only this gate asks for files.download: a question it cannot ask is
		// not a yes.
		return http.StatusServiceUnavailable, unavailText
	}
	if st == nil {
		return 0, "" // the FileSystem answers 404
	}
	if set.Effective(rel) >= acl.LevelViewer && !set.AllowsAt(rel, perm.FilesDownload) {
		return http.StatusForbidden, lacksPermission(perm.FilesDownload)
	}
	return 0, ""
}
