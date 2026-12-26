package handlers

// Downloading a SELECTION as one archive.
//
// # The gap this closes
//
// filex could hand you one file (`?q=download`, one body, one tab) and it could
// hand you one shared folder (`serveFolderZip`, behind a public link). It could
// not hand you the four files and two folders you had just selected. The client
// papered over it by hiding Download whenever more than one row was selected,
// because the only thing it could have done was call window.open() five times,
// and the fifth one is where the popup blocker steps in.
//
// What did NOT exist, and is the reason this is a new endpoint rather than an
// unhide:
//
//   - `sharezip` is the cache for a folder SHARE's archive. It is keyed by node
//     id and swept when the share dies. A selection has no node and no share.
//   - `ops.Zip` writes a .zip INTO the user's storage. That is a mutation, it
//     needs the write scope, it costs quota, and a read-only viewer cannot do
//     it. "Download these" must not leave a file behind.
//
// # Why a ticket instead of one request
//
// A download has to be a NAVIGATION. Fetching an archive with fetch() and
// handing the browser a Blob buffers the whole thing in the tab's memory, which
// is the one thing a 4 GB selection cannot survive; only a navigation streams
// to disk. But a navigation is a GET, a GET carries its arguments in the URL,
// and a selection of 300 paths does not fit in a URL. It also cannot carry an
// Authorization header, which is how the embedded hosts (work.example.com, fishapp)
// authenticate.
//
// So the operation is split, the same way upload tickets split theirs (see
// upload_ticket.go):
//
//	POST /api/files/archive/download {"paths":[…]}   ← authenticated
//	  ← {"url":"/z/<ticket>", "name":"Belgeler.zip", "files":12, …}
//	GET  /z/<ticket>                                  ← navigation, streams
//
// A drag-zip hover is the exception: it authorizes and pins only the roots,
// then runs the same selection walk at drop, while the login is still live.
// For an explicit Download the mint is where the selection is decided. Every path is resolved, checked
// against the caller's tenancy and files.download, and every folder is WALKED
// SERVER-SIDE with the same files.download decision asked of each file in it
// (memberRule). What the ticket carries is the finished member list — the
// client's list is an opening request, never the answer. The redeem needs no
// credential because it is not a credential for filex: it is unguessable, it
// lives for minutes, it is consumed on use, and the only thing it can do is
// produce that one archive. It still asks the rule again, as the minting
// account, of every member it streams: a rule can change in those minutes.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/httpx"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/sharezip"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/zipstream"
)

const (
	// archiveTicketTTL is how long a minted archive URL stays redeemable.
	// Long enough for a slow click and a re-try, short enough that a URL
	// caught in a proxy log or a browser history is worthless by the time
	// anyone reads it.
	archiveTicketTTL = 10 * time.Minute
	// archiveTicketClaimTTL bounds an in-flight redeem. A transfer that dies
	// releases its claim so the same URL can be retried — a 3 GB archive
	// dropping at 90% must not force the user back to the selection.
	archiveTicketClaimTTL = 6 * time.Hour
	// archiveMaxMembers caps how many files one archive may name. This is a
	// bound on the TICKET (a resolved member list held in memory), not on the
	// bytes: 20k members is a couple of megabytes of bookkeeping, and a
	// selection larger than that is a folder, which the user can select
	// directly and which costs one member here.
	archiveMaxMembers = 20000
	// incompleteArchiveNote is the member zipstream adds when something had to
	// be left out. Named so it sorts to the top of most listings and reads as
	// a warning rather than as one of the user's own files.
	incompleteArchiveNote = "_FILEX-INCOMPLETE.txt"
)

// archiveMember is one resolved file, ready to be read. Resolution — which
// storage, which driver path, whether the caller may read it — has already
// happened by the time one of these exists.
type archiveMember struct {
	StorageID int64
	// Path is the driver path (no adapter prefix).
	Path string
	// Name is the entry name inside the archive.
	Name  string
	Size  int64
	Mtime time.Time
	// Dir is a folder that holds nothing (archiveDownloadRequest.EmptyFolders).
	Dir bool
}

// archiveWalk is what one walk of a selection was asked for and what it found
// beside the members.
type archiveWalk struct {
	emptyFolders bool
	// withheld counts the files the caller sees and may not download.
	withheld int
}

// archiveSignature is sharezip.Signature of the members as they are named in
// the archive; a folder that holds nothing is its name with a slash.
func archiveSignature(members []archiveMember) string {
	files := make([]sharezip.File, 0, len(members))
	for _, m := range members {
		f := sharezip.File{Rel: m.Name, Size: m.Size, Mtime: m.Mtime}
		if m.Dir {
			f = sharezip.File{Rel: m.Name + "/", Mtime: time.Unix(0, 0)}
		}
		files = append(files, f)
	}
	return sharezip.Signature(files)
}

// archiveTicket is one minted, not-yet-redeemed archive.
type archiveTicket struct {
	// Name is the filename offered to the browser.
	Name    string
	Members []archiveMember
	Bytes   int64
	// Owner is who minted it, and TokenID the API token it was minted with
	// (0 for a session). The redeem acts as them again (ticketOwner) and asks
	// memberRule of every member before its bytes go out.
	Owner     *model.User
	TokenID   int64
	ExpiresAt time.Time
	claimedAt time.Time
	// File, when set, makes this a ONE-FILE link (`"mode":"file"`): the
	// redeem streams that file's own bytes instead of an archive, and — unlike
	// an archive — re-checks the owner's reach at the redeem. download_link.go.
	File *fileLink
	Drag *dragArchive
}

func (t *archiveTicket) expired(now time.Time) bool { return now.After(t.ExpiresAt) }

// archiveTicketStore holds live archive tickets in memory.
//
// ⚠ In memory, therefore per-process. A restart costs a re-mint (one POST, and
// the client already knows how to make it); a multi-replica deployment behind a
// round-robin needs sticky sessions for the redeem, exactly as it already does
// for upload tickets and staged uploads. Persisting them would mean a schema
// for something whose whole life is ten minutes.
type archiveTicketStore struct {
	mu sync.Mutex
	m  map[string]*archiveTicket
}

// NewArchiveTicketStore builds the in-memory store.
func NewArchiveTicketStore() *archiveTicketStore {
	return &archiveTicketStore{m: map[string]*archiveTicket{}}
}

func (s *archiveTicketStore) mint(t *archiveTicket) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(time.Now())
	s.m[tok] = t
	return tok, nil
}

// claim marks a ticket in flight. The three refusals are kept apart because
// they mean different things to the person looking at the browser: "that link
// was never real", "you waited too long", "it is already downloading".
func (s *archiveTicketStore) claim(tok string) (*archiveTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	// Not pruning first, for the same reason upload tickets do not: sweeping
	// here would delete the lapsed ticket before the lookup and report
	// "never existed" for something that merely aged out.
	t := s.m[tok]
	if t == nil {
		return nil, errTicketUnknown
	}
	if t.expired(now) {
		delete(s.m, tok)
		return nil, errTicketExpired
	}
	if !t.claimedAt.IsZero() && now.Sub(t.claimedAt) < archiveTicketClaimTTL {
		return nil, errTicketInFlight
	}
	t.claimedAt = now
	return t, nil
}

func (s *archiveTicketStore) consume(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, tok)
}

func (s *archiveTicketStore) release(tok string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.m[tok]; t != nil {
		t.claimedAt = time.Time{}
	}
}

func (s *archiveTicketStore) prune(now time.Time) {
	for k, v := range s.m {
		if v.expired(now) {
			delete(s.m, k)
		}
	}
}

// AttachDownloadTickets wires the ticket store. Without it the mint endpoint
// answers 503 rather than panicking — a handler assembled without its store is
// a wiring bug, and a nil map write is a worse way to find out.
func (a *Archive) AttachDownloadTickets(s *archiveTicketStore) { a.Tickets = s }

// archiveDownloadRequest is the body of POST /api/files/archive/download.
type archiveDownloadRequest struct {
	// Paths are `<adapter>://<rel>` (or bare relative, resolved against the
	// first storage) — the same wire form every other selection verb takes.
	Paths []string `json:"paths"`
	// Name overrides the archive filename. Optional; the server names the
	// archive when this is empty, and sanitizes it when it is not.
	Name string `json:"name,omitempty"`
	// Mode is "zip" (default), "drag-zip" (walk at drop), or "file"
	// (exactly one file, served as itself — the browser's drag-out link,
	// download_link.go).
	Mode string `json:"mode,omitempty"`
	// ExpiresInSeconds shortens a "file" link's life. It can only shorten it:
	// the ceiling is fileLinkTTL.
	ExpiresInSeconds int `json:"expires_in_seconds,omitempty"`
	// EmptyFolders (mode "zip") puts a folder that holds nothing into the
	// archive as an entry of its own. A selection of empty folders is then an
	// archive and not a 409: the caller asked for the folders themselves.
	EmptyFolders bool `json:"empty_folders,omitempty"`
}

// archiveDownloadInfo is what a successful mint returns.
type archiveDownloadInfo struct {
	URL       string `json:"url"`
	Ticket    string `json:"ticket"`
	Name      string `json:"name"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	ExpiresAt string `json:"expires_at"`
	// Mode echoes what was minted, "zip", "drag-zip" or "file". A client asking for a
	// file link reads it to tell a server that knows the mode from an older
	// one that ignored the field and minted a zip.
	Mode string `json:"mode"`
	// TTLSeconds is the link's life from now, so a client can keep one without
	// trusting its own clock against expires_at.
	TTLSeconds int `json:"ttl_seconds"`
	// Signature names what a "zip" holds (archiveSignature): a client that has
	// a copy of the folder compares instead of downloading it again.
	Signature string `json:"signature,omitempty"`
	// Withheld is how many files a "zip" leaves out because the caller sees
	// them and may not download them.
	Withheld int `json:"withheld,omitempty"`
}

// DownloadTicket resolves a selection into an archive and returns the URL that
// streams it.
//
// Refusals, and why each is its own answer rather than a shared 400:
//
//	403  one of the named paths is not readable by this caller
//	404  the storage is not this tenant's
//	409  the selection resolved to no readable file at all
//	413  more members than archiveMaxMembers
//
// The 409 matters: a selection of three empty folders is not an error the user
// made, but an empty ZIP arriving as a "successful" download is the kind of
// thing people file bugs about six months later. Say so at the click.
func (a *Archive) DownloadTicket(w http.ResponseWriter, r *http.Request) {
	if a.Tickets == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "archive downloads unavailable"})
		return
	}
	var req archiveDownloadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	switch req.Mode {
	case "", "zip", "drag-zip":
	case "file":
		a.mintFileLink(w, r, req)
		return
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown mode: " + req.Mode})
		return
	}
	if len(req.Paths) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing paths"})
		return
	}

	if req.Mode == "drag-zip" {
		a.mintDragArchive(w, r, req)
		return
	}
	ctx := r.Context()
	walk := &archiveWalk{emptyFolders: req.EmptyFolders}
	members := a.archiveSelection(w, r, req.Paths, nil, walk)
	if members == nil {
		return
	}
	var total int64
	files := 0
	for _, m := range members {
		total += m.Size
		if !m.Dir {
			files++
		}
	}
	name := ArchiveName(req.Paths, req.Name)
	var tokenID int64
	if t := auth.TokenFrom(ctx); t != nil {
		tokenID = t.ID
	}
	tok, err := a.Tickets.mint(&archiveTicket{
		Name:      name,
		Members:   members,
		Bytes:     total,
		Owner:     auth.UserFrom(ctx),
		TokenID:   tokenID,
		ExpiresAt: time.Now().Add(archiveTicketTTL),
	})
	if err != nil {
		writeInternal(w, r, "DownloadTicket", err)
		return
	}
	writeJSON(w, http.StatusOK, archiveDownloadInfo{
		URL:        "/z/" + tok,
		Ticket:     tok,
		Name:       name,
		Files:      files,
		Bytes:      total,
		Signature:  archiveSignature(members),
		Withheld:   walk.withheld,
		ExpiresAt:  time.Now().Add(archiveTicketTTL).UTC().Format(time.RFC3339),
		Mode:       "zip",
		TTLSeconds: int(archiveTicketTTL / time.Second),
	})
}

func (a *Archive) allowArchiveSource(w http.ResponseWriter, r *http.Request, storageID int64, rel, raw string) bool {
	ctx := r.Context()
	// Tenancy BEFORE the ACL, for the reason ops.Submit spells out: the
	// ACL is tenant-blind and answers "editor" for a plain user on an
	// rbac_enabled=false storage, so asking it first would let a member of
	// one customer name another customer's storage id.
	if !ownsStorage(w, r, storageID, "storage") {
		return false
	}
	// ⚠ The token's `root:` confinement. confine.Middleware rewrites the
	// path fields of a body it knows (`path`, `source`, `items`…) and
	// `paths` is not one of them, so without this a token confined to one
	// folder could archive — and download — any file its account reads.
	if !rootAllows(ctx, a.Store, storageID, rel) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": confine.ErrOutOfRoot.Error()})
		return false
	}
	if v := aclCanID(ctx, a.ACL, a.Store, storageID, rel, perm.FilesDownload); !v.ok {
		if !v.WritePerm(w, r) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "insufficient permission: " + raw})
		}
		return false
	}
	// Not skipped like a path that is gone: the person can see it in
	// the listing, with its warning, and is told why (issue #104).
	if refuseUnavailableID(w, r, a.Store, storageID, rel) {
		return false
	}
	return true
}

// archiveSelection is the one walk for both an explicit download and a drop.
func (a *Archive) archiveSelection(w http.ResponseWriter, r *http.Request, paths []string, drag *dragArchive, walk *archiveWalk) []archiveMember {
	ctx := r.Context()
	var members []archiveMember

	// One rule for every member, loading the caller's set once per storage:
	// a folder walk asks it of every file, and a freshly loaded set per file
	// would turn a listing walk into a query storm.
	rule := newMemberRule(a.ACL, a.Store)

	for i, raw := range paths {
		storageID, rel, err := a.resolveStorage(ctx, 0, raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return nil
		}
		if drag != nil && (storageID != drag.storageIDs[i] || !rootAllowsNamed(ctx, rootStorageName(ctx, a.Store, storageID), rel) || sealedFor(ctx, rel)) {
			http.Error(w, "this download link is no longer valid", http.StatusForbidden)
			return nil
		}
		if !a.allowArchiveSource(w, r, storageID, rel, raw) {
			return nil
		}
		drv, err := a.StorageResolver(storageID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad storage"})
			return nil
		}
		st, err := drv.Stat(ctx, rel)
		if err != nil {
			// A path that is already gone is skipped, not fatal: the user
			// selected five things and one of them was renamed by somebody
			// else two seconds ago. Refusing the whole download for that is
			// worse than handing over the other four.
			slog.Info("archive download: source skipped at mint",
				slog.String("path", raw), slog.String("err", err.Error()))
			continue
		}
		if st.Kind == storage.KindDirectory {
			found, err := a.expandDir(ctx, drv, storageID, rel, rule, walk)
			if err != nil {
				writeServerFault(w, r, http.StatusBadGateway, "internal_error", "", "archive download: list a folder", err,
					slog.Int64("storage", storageID), slog.String("path", rel))
				return nil
			}
			members = append(members, found...)
		} else {
			members = append(members, archiveMember{
				StorageID: storageID, Path: rel, Name: path.Base(rel),
				Size: st.Size, Mtime: st.Mtime,
			})
		}
		if len(members) > archiveMaxMembers {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"error": "too many files for one archive",
				"max":   archiveMaxMembers,
			})
			return nil
		}
	}
	if len(members) == 0 {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "nothing to download: the selection contains no readable file",
		})
		return nil
	}

	return members
}

// expandDir walks a selected folder and returns every file under it the caller
// may download, named relative to the folder's PARENT so the archive unpacks
// as `<folder>/…` rather than dumping the contents at the top level.
//
// ⚠ The per-file rule is the whole point of doing this server-side. A folder
// the caller may download can hold a file a role keeps from them, or a
// subtree they were never granted; a client-side expansion would have asked
// for those paths by name and an endpoint that trusted the list would have
// served them. memberRule asks each file what a download of that one file
// asks - not only "may they see it".
func (a *Archive) expandDir(ctx context.Context, drv storage.Driver, storageID int64, rel string, rule *memberRule, walk *archiveWalk) ([]archiveMember, error) {
	files, empty, err := sharezip.CollectTree(ctx, drv, rel)
	if err != nil {
		return nil, err
	}
	base := path.Base(strings.Trim(rel, "/"))
	if base == "" || base == "." || base == "/" {
		base = ""
	}
	out := make([]archiveMember, 0, len(files))
	for _, f := range files {
		if !rule.allows(ctx, storageID, f.Path) {
			if rule.withholds(ctx, storageID, f.Path) {
				walk.withheld++
			}
			continue
		}
		name := f.Rel
		if base != "" {
			name = base + "/" + f.Rel
		}
		out = append(out, archiveMember{
			StorageID: storageID, Path: f.Path, Name: name,
			Size: f.Size, Mtime: f.Mtime,
		})
	}
	if !walk.emptyFolders {
		return out, nil
	}
	for _, d := range empty {
		name := strings.Trim(base+"/"+d.Rel, "/")
		if name != "" && rule.allows(ctx, storageID, d.Path) {
			out = append(out, archiveMember{StorageID: storageID, Path: d.Path, Name: name, Dir: true})
		}
	}
	return out, nil
}

// DownloadArchive streams a minted archive. Public route (`GET /z/{ticket}`) —
// the ticket is the authority, see the package comment.
func (a *Archive) DownloadArchive(w http.ResponseWriter, r *http.Request) {
	if a.Tickets == nil {
		http.Error(w, "archive downloads unavailable", http.StatusServiceUnavailable)
		return
	}
	tok := chi.URLParam(r, "ticket")
	t, err := a.Tickets.claim(tok)
	if err != nil {
		switch {
		case errors.Is(err, errTicketExpired):
			http.Error(w, "this download link has expired - select the files again", http.StatusGone)
		case errors.Is(err, errTicketInFlight):
			http.Error(w, "this download is already running", http.StatusConflict)
		default:
			http.Error(w, "unknown download link", http.StatusNotFound)
		}
		return
	}
	if t.Drag != nil {
		// A speculative drag ticket is single-attempt, even on a failed walk.
		a.Tickets.consume(tok)
		if t.Drag.hostProvider != a.hostProvider(r) || (t.Drag.session != nil && !t.Drag.session(r.Context())) {
			http.Error(w, "this download link is no longer valid", http.StatusForbidden)
			return
		}
	}
	if t.File != nil {
		a.redeemFileLink(w, r, tok, t)
		return
	}
	// The members were decided at the mint, as their owner; the redeem asks
	// again as the same owner, of every member, before its bytes go out
	// (memberRule). An owner who may no longer sign in, or a token that is
	// gone, ends the link as it ends a one-file link.
	r, ok := a.redeemAsOwner(w, r, tok, t)
	if !ok {
		return
	}
	if t.Drag != nil {
		t.Members = a.archiveSelection(w, r, t.Drag.paths, t.Drag, &archiveWalk{})
		if t.Members == nil {
			return
		}
	}
	rule := newMemberRule(a.ACL, a.Store)

	// ⚠ No Content-Length, and there must never be one. The size of a
	// deflated archive is not known until its last member is written; the
	// sum of the members' sizes is the UNCOMPRESSED input, and declaring it
	// would make Go truncate the body at that count. This repo has already
	// shipped that bug once with a length taken from the catalogue — the
	// failure surfaced inside the recipient's program as a nameless
	// "Download failed". Chunked is the honest answer.
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", httpx.ContentDisposition("attachment", t.Name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	members := make([]zipstream.Member, 0, len(t.Members))
	for _, m := range t.Members {
		m := m
		members = append(members, zipstream.Member{
			Name:  m.Name,
			Size:  m.Size,
			Mtime: m.Mtime,
			Dir:   m.Dir,
			Open: func(c context.Context) (io.ReadCloser, error) {
				// Refused now: left out, and named in the archive's
				// incomplete note - a name its owner could see at the mint.
				if !rule.allows(c, m.StorageID, m.Path) {
					return nil, errMemberRefused
				}
				drv, err := a.StorageResolver(m.StorageID)
				if err != nil {
					return nil, err
				}
				// filebody, not drv.Read: a file whose newer bytes are still
				// in staging must archive as the version the user committed,
				// which is the same rule the folder-share archive follows.
				src, err := a.Body.Resolve(c, drv, m.StorageID, m.Path, nil)
				if err != nil {
					return nil, err
				}
				return src.Open(c)
			},
		})
	}

	skips, err := zipstream.Write(r.Context(), w, members, zipstream.Options{
		Flush:    flusher(w),
		Manifest: incompleteArchiveNote,
	})
	for _, s := range skips {
		slog.Warn("archive download: member left out",
			slog.String("entry", s.Name), slog.Bool("partial", s.Partial),
			slog.String("err", s.Err.Error()))
	}
	recordArchiveDownload(r.Context(), t.Name, t.Members, len(skips), err)
	if err != nil {
		// The body is already part-written, so there is no status left to
		// send: the client sees a short archive, which is the signal. Release
		// the claim so a retry of the same URL works.
		a.Tickets.release(tok)
		slog.Warn("archive download: stream ended early",
			slog.String("name", t.Name), slog.String("err", err.Error()))
		return
	}
	a.Tickets.consume(tok)
}

// errMemberRefused is a ticket member the rule refuses at the redeem: the
// owner's files.download on it was taken away after the mint.
var errMemberRefused = errors.New("not downloadable for this account any more")

// redeemAsOwner is r as the archive ticket's owner (ticketOwner + asOwner), or
// false with the refusal written and the ticket consumed. Unwired (no ACL: a
// handler built by hand in a test) it is r itself, as nothing is enforced.
func (a *Archive) redeemAsOwner(w http.ResponseWriter, r *http.Request, tok string, t *archiveTicket) (*http.Request, bool) {
	if a.ACL == nil && t.Drag == nil {
		return r, true
	}
	var ownerID int64
	if t.Owner != nil {
		ownerID = t.Owner.ID
	}
	owner, token, reason := a.ticketOwner(r.Context(), ownerID, t.TokenID)
	if reason != "" {
		a.Tickets.consume(tok)
		http.Error(w, "this download link is no longer valid", http.StatusForbidden)
		return nil, false
	}
	return a.asOwner(r, owner, token), true
}

// flusher returns a "push what you have to the client" func for w, or nil when
// the writer cannot flush.
//
// Without it a slow storage looks like a hung download: Go buffers the first
// few KB and the browser shows nothing at all until either the buffer fills or
// the whole archive is done. Flushing per member is what turns that into a
// download whose byte count climbs.
func flusher(w http.ResponseWriter) func() {
	rc := http.NewResponseController(w)
	if err := rc.Flush(); err != nil {
		return nil
	}
	return func() { _ = rc.Flush() }
}

// ArchiveName picks the filename for an archive of `paths`.
//
// The rule, in order:
//
//   - an explicit name from the caller, sanitized;
//   - one source → that source's own basename, so downloading the folder
//     "Faturalar" gives you "Faturalar.zip";
//   - many sources sharing a parent → the parent's basename, because that is
//     the folder the person was standing in;
//   - anything else → "filex-N-items".
//
// A name that says something is not decoration. "download.zip" in a downloads
// folder next to four other "download (3).zip" is a file nobody can identify a
// week later.
func ArchiveName(paths []string, override string) string {
	if n := sanitizeArchiveName(override); n != "" {
		return n + ".zip"
	}
	if len(paths) == 1 {
		_, rel := splitAdapterPath(paths[0])
		if b := sanitizeArchiveName(path.Base(strings.Trim(rel, "/"))); b != "" {
			return b + ".zip"
		}
	}
	if len(paths) > 1 {
		parent := ""
		same := true
		for i, p := range paths {
			_, rel := splitAdapterPath(p)
			d := path.Dir(strings.Trim(rel, "/"))
			if d == "." || d == "/" {
				d = ""
			}
			if i == 0 {
				parent = d
				continue
			}
			if d != parent {
				same = false
				break
			}
		}
		if same && parent != "" {
			if b := sanitizeArchiveName(path.Base(parent)); b != "" {
				return b + ".zip"
			}
		}
	}
	return fmt.Sprintf("filex-%d-items.zip", len(paths))
}

// sanitizeArchiveName strips what does not belong in a filename. It keeps
// non-ASCII letters: the header builder (httpx.ContentDisposition) already
// carries them correctly in `filename*`, so there is no reason to turn
// "Faturalar (Eylül)" into "Faturalar (Eyl_l)".
func sanitizeArchiveName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, ".zip")
	s = strings.Map(func(rn rune) rune {
		switch rn {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\r', '\n', 0:
			return -1
		}
		if rn < 0x20 {
			return -1
		}
		return rn
	}, s)
	s = strings.Trim(strings.TrimSpace(s), ".")
	if len(s) > 120 {
		// At a rune boundary: `s[:120]` cut a two-byte letter in half, and
		// the archive was offered as `a____.zip` (filename* ended in a
		// dangling %C5, task #238).
		cut := 120
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = strings.TrimSpace(s[:cut])
	}
	return s
}
