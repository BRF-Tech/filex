package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2epolicy"
	"github.com/brf-tech/filex/backend/internal/filebody"
	"github.com/brf-tech/filex/backend/internal/listorder"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/nodefilter"
	"github.com/brf-tech/filex/backend/internal/search"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
	"github.com/brf-tech/filex/backend/internal/thumb"
	"github.com/brf-tech/filex/backend/internal/tokenperm"
	"github.com/brf-tech/filex/backend/internal/version"
)

// AIMCP exposes filex as a Model Context Protocol server over streamable
// HTTP (JSON-RPC). The same aiOps core that backs the REST handler powers
// each MCP tool, so AI agents can drive filex directly while work.example.com's
// FilexClient uses the REST surface.
//
// Transport: streamable HTTP in stateless + JSON-response mode (one
// JSON-RPC request → one JSON response), which is what laravel/mcp's HTTP
// client speaks. Mounted at POST/GET /api/ai/mcp behind
// auth.APITokenMiddleware + RequireScope("mcp").
//
// Auth model: the route's middleware has already validated the AI token and
// stashed the principal on the request context by the time getServer runs.
// getServer reads that principal and builds a per-request server whose tools
// close over an aiOps bound to the store + resolver. If the principal is
// absent (should never happen behind the middleware) getServer returns nil
// and the SDK serves 400.
type AIMCP struct {
	store     db.Store
	resolver  func(int64) (storage.Driver, error)
	admin     *AIAdmin
	share     *share.Service
	publicURL string
	tenants   tenanturl.Resolver
	acl       *acl.Resolver
	thumbs    *thumb.Pipeline
	staged    *StagedUpload
	e2e       *e2epolicy.Service
	// plainMarks: aiOps.plainMarks, for every ops core built below.
	plainMarks PlainMarker
	// index is held rather than pushed into the core once, because a fresh
	// aiOps is built per tool call below.
	index   *search.Index
	body    *filebody.Resolver
	tickets *uploadTicketStore
	// doors: the explorer's handlers the copy, app, operations, trash,
	// versions, archive and link tools run (ai_doors.go).
	doors   *AIDoors
	handler http.Handler
}

// AttachPlainMarks wires the `plaintext` an entry says (nil = none says it).
func (h *AIMCP) AttachPlainMarks(m PlainMarker) { h.plainMarks = m }

// AttachDoors wires the explorer's handlers the door tools run in process.
func (h *AIMCP) AttachDoors(d *AIDoors) { h.doors = d }

// AttachACL wires the RBAC resolver so every per-request MCP tool op is gated
// by the bound user's grants + role ceiling (same enforcement as the REST AI).
func (h *AIMCP) AttachACL(r *acl.Resolver) { h.acl = r }

// AttachThumbs wires the thumbnail pipeline so MCP tool writes dispatch
// generation like manager uploads (nil = thumbnails skipped).
func (h *AIMCP) AttachThumbs(p *thumb.Pipeline) { h.thumbs = p }

// AttachSearchIndex wires the search index; every aiOps this handler builds
// per tool call gets it.
func (h *AIMCP) AttachSearchIndex(idx *search.Index) { h.index = idx }

// AttachStaged routes MCP tool writes above the chunk threshold through the
// staging area, so an agent gets the same acknowledge-then-transfer behaviour
// as the browser and the CLI (nil = synchronous writes).
func (h *AIMCP) AttachStaged(s *StagedUpload) { h.staged = s }

// AttachBody wires the byte-source resolver so MCP reads serve a file that is
// still being transferred out of staging.
func (h *AIMCP) AttachBody(b *filebody.Resolver) { h.body = b }

// AttachTickets wires the shared upload-ticket store so the MCP surface can
// mint credential-free upload URLs for large local files.
func (h *AIMCP) AttachTickets(s *uploadTicketStore) { h.tickets = s }

// AttachTenants wires the shared origin resolver (internal/tenanturl). The
// per-call ops core below is rebuilt for every request, so the resolver is
// held here and stamped onto each one.
func (h *AIMCP) AttachTenants(rv tenanturl.Resolver) { h.tenants = rv }

// NewAIMCP builds the MCP HTTP handler. `admin` powers the admin_* tools,
// which are only registered for tokens carrying the `admin` scope; pass nil
// to disable the admin tool surface entirely. shareSvc + publicURL power the
// file_share / file_unshare tools.
func NewAIMCP(store db.Store, resolver func(int64) (storage.Driver, error), admin *AIAdmin, shareSvc *share.Service, publicURL string) *AIMCP {
	h := &AIMCP{
		store: store, resolver: resolver, admin: admin, share: shareSvc,
		publicURL: publicURL,
		tenants:   tenanturl.New(store, publicURL, false),
	}
	h.handler = mcp.NewStreamableHTTPHandler(h.getServer, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The SDK's DNS-rebinding guard refuses a request that arrives on a
		// loopback connection for a host name that is not a loopback one
		// (403 "invalid Host header") - which is every request through a
		// reverse proxy on the same machine (Caddy or nginx in front of
		// 127.0.0.1:5212), so MCP did not work behind one. The guard is for a
		// local server a web page could reach with no credential once it
		// rebinds a name to 127.0.0.1; this endpoint answers nobody without an
		// API key in a header (auth.APITokenMiddleware, the only route to this
		// handler: /api/ai/mcp; the assistant calls the tools in memory),
		// which such a page cannot send, and no cookie is read here.
		// TestMCPBehindALoopbackProxy holds both halves.
		DisableLocalhostProtection: true,
	})
	return h
}

// ServeHTTP delegates to the SDK's streamable handler. The client's address
// is resolved here, once, and carried on the context: a tool call has no
// *http.Request of its own, and the audit rows its writes leave name the
// address like every other door's (mcpAuditWrite, AIAdmin.auditInvoke).
func (h *AIMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := clientip.WithIP(r.Context(), clientip.FromRequest(r))
	// The file activity log says "mcp" for what a tool call does.
	ctx = activity.WithSource(ctx, activity.Source{Protocol: activity.ProtocolMCP})
	// …and the origin a door tool's handler reads (the host a link is minted
	// on, the language a job's label is in): ai_doors.go withDoorOrigin.
	r = r.WithContext(withDoorOrigin(ctx, r))
	h.handler.ServeHTTP(w, r)
}

// getServer constructs a fresh MCP server per request, with tools bound to
// the AI token's principal. Returning nil yields a 400 from the SDK.
func (h *AIMCP) getServer(r *http.Request) *mcp.Server {
	if auth.UserFrom(r.Context()) == nil {
		return nil
	}
	srv, _ := h.fileServer()
	// The file tools need the verbs their /api/ai twins need; a tool the token
	// cannot use is not offered at all, like an admin_* tool to a non-admin.
	withdrawUngrantedFileTools(srv, auth.TokenFrom(r.Context()))

	// Admin tools are gated by the `admin` token scope (on top of the route's
	// `mcp` scope) and by the token not being confined to a folder — the same
	// rule as the /api/ai/admin routes, from the same place
	// (auth.TokenMayAdminister). A token that fails it never sees admin_* in
	// tools/list, and so cannot call one.
	if tok := auth.TokenFrom(r.Context()); h.admin != nil && auth.TokenMayAdminister(tok) {
		principal := h.admin.elevatedPrincipal(auth.UserFrom(r.Context()))
		registerAdminTools(srv, h.admin, principal)
	}
	return srv
}

// opsFor is the ops core every file tool of one server runs: the store, the
// storages, the shares, and everything this handler was wired with.
func (h *AIMCP) opsFor() *aiOps {
	ops := newAIOps(h.store, h.resolver, h.share, h.publicURL)
	ops.attachSearchIndex(h.index)
	ops.tenants = h.tenants
	ops.acl = h.acl
	ops.e2e = h.e2e
	ops.plainMarks = h.plainMarks
	ops.thumbs = h.thumbs
	ops.staged = h.staged
	ops.body = h.body
	ops.tickets = h.tickets
	ops.doors = h.doors
	return ops
}

// fileServer is a server with every file tool on it (no admin tools), and
// the ops core they run: what getServer serves an agent, and what the
// explorer's assistant calls in process as the person who asked
// (assistant_tools.go). Who the tools act for is the context of the
// connection, never this server.
func (h *AIMCP) fileServer() (*mcp.Server, *aiOps) {
	ops := h.opsFor()
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "filex",
		Title:   "filex file manager",
		Version: version.String(),
	}, nil)
	registerFilexTools(srv, ops, h.searchIndex())
	srv.AddReceivingMiddleware(dropRetiredArguments)
	return srv, ops
}

// plaintextTools are the tools that took allow_plaintext before 0.75.
var plaintextTools = map[string]bool{
	"file_write": true, "file_upload_ticket": true, "file_zip": true,
	"file_unzip": true, "archive_create": true, "archive_extract": true,
}

// dropRetiredArguments takes allow_plaintext off a call of a tool that used to
// have it, as the REST twins ignore the field. A tool answers an argument it
// does not know with a validation error, and an agent that still sends this one
// would not learn from it what is wrong with the path; without it the call is
// carried out, or refused with E2E_PLAINTEXT_REFUSED, like any other.
func dropRetiredArguments(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || call.Params == nil || !plaintextTools[call.Params.Name] {
			return next(ctx, method, req)
		}
		var args map[string]json.RawMessage
		if json.Unmarshal(call.Params.Arguments, &args) == nil {
			if _, sent := args["allow_plaintext"]; sent {
				delete(args, "allow_plaintext")
				raw, err := json.Marshal(args)
				if err != nil {
					return nil, err
				}
				call.Params.Arguments = raw
			}
		}
		return next(ctx, method, req)
	}
}

// fileToolVerb is the token verb each file tool needs: the verb its REST twin
// under /api/ai asks (routes.go). "" = discovery, which needs none, like
// GET /api/ai/root.
//
// ⚠⚠ The route that serves these tools asks only `mcp`; the verb of each
// operation is asked here, so a `read,mcp` token is read-only on MCP exactly
// as on /api/ai. A new file tool needs a row: ai_mcp_verbs_internal_test lists
// what registerFilexTools offers and goes red for a tool without one.
var fileToolVerb = map[string]string{
	"file_root":          "",
	"file_list":          auth.VerbRead,
	"file_info":          auth.VerbRead,
	"file_read":          auth.VerbRead,
	"file_search":        auth.VerbRead,
	"file_tags":          auth.VerbRead, // setting tags also asks `write` (aiOps.Tags)
	"file_write":         auth.VerbWrite,
	"file_upload_ticket": auth.VerbWrite,
	"file_mkdir":         auth.VerbWrite,
	"file_move":          auth.VerbWrite,
	"file_share":         auth.VerbWrite,
	"file_unshare":       auth.VerbWrite,
	"file_zip":           auth.VerbWrite,
	"file_unzip":         auth.VerbWrite,
	"file_delete":        auth.VerbDelete,

	// The explorer's operations (ai_doors.go, registerDoorTools).
	"file_copy":            auth.VerbWrite,
	"app_actions":          auth.VerbRead,
	"app_run":              auth.VerbWrite,
	"file_convert":         auth.VerbWrite,
	"ops_list":             auth.VerbRead,
	"op_get":               auth.VerbRead,
	"op_cancel":            auth.VerbWrite,
	"trash_list":           auth.VerbRead,
	"trash_restore":        auth.VerbWrite,
	"file_versions":        auth.VerbRead,
	"file_version_restore": auth.VerbWrite,
	"file_snapshot":        auth.VerbWrite,
	"archive_create":       auth.VerbWrite,
	"archive_extract":      auth.VerbWrite,
	"share_list":           auth.VerbRead,
	"file_request_create":  auth.VerbWrite,
	// Rules (ai_doors_rules.go). One that deletes asks `delete` as well, in
	// the handler (mayDelete).
	"rules_list":   auth.VerbRead,
	"rule_runs":    auth.VerbRead,
	"rule_preview": auth.VerbRead,
	"rule_save":    auth.VerbWrite,
	"rule_state":   auth.VerbWrite,
	"rule_delete":  auth.VerbWrite,

	// The bell, stars, comments and item permissions (ai_doors_people.go).
	// Marking one's own notices read is bookkeeping (`read`, as the bell's
	// route); a star and a grant change something (`write`). A comment asks
	// `read` and the token's `comments` permission (fileToolPerm) - as
	// /api/files/comments does; `write` does not stand in for it (#157).
	"notifications_list":     auth.VerbRead,
	"notification_read":      auth.VerbRead,
	"file_star":              auth.VerbWrite,
	"file_comments":          auth.VerbRead,
	"file_comment_add":       auth.VerbRead,
	"file_comment_delete":    auth.VerbRead,
	"file_permissions":       auth.VerbRead,
	"file_permission_users":  auth.VerbRead,
	"file_permission_set":    auth.VerbWrite,
	"file_permission_revoke": auth.VerbWrite,
}

// fileToolPerm is, for the tools that also ask a permission with a level
// (package tokenperm), that need: the one the handler they run asks
// (handlers/comments.go). It decides only whether tools/list offers the tool;
// the handler refuses a call on its own either way.
var fileToolPerm = map[string]tokenperm.Need{
	"file_comments":       auth.CommentsRead,
	"file_comment_add":    auth.CommentsWrite,
	"file_comment_delete": auth.CommentsWrite,
}

// fileToolOffered reports whether a token may be offered the file tool name:
// it holds the tool's verb and, for a tool in fileToolPerm, its permission.
func fileToolOffered(tok *model.APIToken, name string) bool {
	if verb := fileToolVerb[name]; verb != "" && !tok.HasScope(verb) {
		return false
	}
	if need, ok := fileToolPerm[name]; ok && !auth.TokenHolds(tok, need) {
		return false
	}
	return true
}

// withdrawUngrantedFileTools removes every file tool tok may not be offered
// (fileToolOffered). The MCP route is token-only, so tok is never nil behind
// it; a nil tok (a server built by hand) withdraws everything that needs a
// verb.
func withdrawUngrantedFileTools(srv *mcp.Server, tok *model.APIToken) {
	var drop []string
	for name := range fileToolVerb {
		if !fileToolOffered(tok, name) {
			drop = append(drop, name)
		}
	}
	if len(drop) > 0 {
		srv.RemoveTools(drop...)
	}
}

// ───── tool input/output types ─────

type mcpListIn struct {
	Path string `json:"path,omitempty" jsonschema:"folder to list, as adapter://folder (main://reports); empty = the root of the first storage"`
	Sort string `json:"sort,omitempty" jsonschema:"name (default), modified, size or type; a leading - reverses it (-modified = newest first). Folders always come before files."`
}
type mcpEntriesOut struct {
	Entries []aiEntry `json:"entries"`
}

// mcpRootIn is the (empty) input for file_root.
type mcpRootIn struct{}

type mcpReadIn struct {
	Path string `json:"path" jsonschema:"the file, as adapter://folder/name (main://notes/todo.md)"`
}
type mcpReadOut struct {
	Path     string `json:"path"`
	Mime     string `json:"mime"`
	Encoding string `json:"encoding"` // "utf-8" | "base64"
	Content  string `json:"content"`
}

type mcpWriteIn struct {
	Path          string `json:"path" jsonschema:"where the file goes, name included: adapter://folder/name (main://notes/todo.md)"`
	Content       string `json:"content,omitempty" jsonschema:"the whole new content as UTF-8 text; left out with no content_base64 = an empty file"`
	ContentBase64 string `json:"content_base64,omitempty" jsonschema:"the whole new content as standard base64, for binary; used instead of content when both are given"`
}
type mcpEntryOut struct {
	Entry *aiEntry `json:"entry"`
}

type mcpUploadTicketIn struct {
	Path             string `json:"path" jsonschema:"where the upload lands, file name included (main://video/talk.mp4); a FILE path, not a folder"`
	ExpiresInSeconds int    `json:"expires_in_seconds,omitempty" jsonschema:"how long the URL stays valid (default 1800, at most 86400; more counts as 86400)"`
	MaxBytes         int64  `json:"max_bytes,omitempty" jsonschema:"largest upload the URL takes, in bytes; default and most 536870912 (512 MiB)"`
}
type mcpUploadTicketOut struct {
	URL        string `json:"url"`
	Path       string `json:"path"`
	MaxBytes   int64  `json:"max_bytes"`
	ExpiresAt  string `json:"expires_at"`
	Curl       string `json:"curl"`
	PowerShell string `json:"powershell"`
	Next       string `json:"next"`
}

type mcpPathIn struct {
	Path string `json:"path" jsonschema:"the file or folder, as adapter://folder/name (main://reports/q1.pdf)"`
}
type mcpOKOut struct {
	OK bool `json:"ok"`
}

type mcpMkdirIn struct {
	Path string `json:"path" jsonschema:"the folder to create, its own name included (main://reports/2026)"`
}

type mcpMoveIn struct {
	Src string `json:"src" jsonschema:"what to move, as adapter://folder/name (main://in/a.pdf)"`
	Dst string `json:"dst" jsonschema:"where it lands, its new name included (main://done/a.pdf, not main://done); another storage is allowed"`
}

type mcpSearchIn struct {
	Path  string `json:"path,omitempty" jsonschema:"storage or folder to search in (main:// or main://reports); empty = the first storage"`
	Query string `json:"query" jsonschema:"words to find, e.g. invoice 2026 tag:paid"`
	// Content is a *bool so an omitted argument defaults to TRUE (the
	// frozen v0.2 contract) while an explicit false still turns it off.
	Content *bool `json:"content,omitempty" jsonschema:"also match inside file contents and return snippets (default true); false = names only"`
	// The narrowing (filex 0.54): the same parameters /api/files/search
	// takes, applied before the result count is cut.
	Type           string `json:"type,omitempty" jsonschema:"only this kind: file, dir, document, spreadsheet, presentation, pdf, image, video, audio, archive, code, text or other"`
	Mime           string `json:"mime,omitempty" jsonschema:"only mime types starting with this (image/, application/pdf)"`
	ModifiedAfter  string `json:"modified_after,omitempty" jsonschema:"modified at or after: RFC 3339, YYYY-MM-DD or unix milliseconds"`
	ModifiedBefore string `json:"modified_before,omitempty" jsonschema:"modified at or before: RFC 3339, YYYY-MM-DD or unix milliseconds"`
	MinSize        string `json:"min_size,omitempty" jsonschema:"at least this many bytes, digits only; folders never match a size bound"`
	MaxSize        string `json:"max_size,omitempty" jsonschema:"at most this many bytes, digits only"`
	Under          string `json:"under,omitempty" jsonschema:"only inside this folder (main://reports, or a path within the storage)"`
	NotUnder       string `json:"not_under,omitempty" jsonschema:"only outside this folder, written like under"`
	Owner          string `json:"owner,omitempty" jsonschema:"me, system (nobody put it there through filex) or an account id"`
	Hidden         string `json:"hidden,omitempty" jsonschema:"false drops names starting with a dot; default keeps them"`
}

// filterValues is the input's narrowing as the parameters nodefilter.Parse
// reads.
func (in mcpSearchIn) filterValues() url.Values {
	v := url.Values{}
	set := func(k, x string) {
		if strings.TrimSpace(x) != "" {
			v.Set(k, x)
		}
	}
	set("type", in.Type)
	set("mime", in.Mime)
	set("modified_after", in.ModifiedAfter)
	set("modified_before", in.ModifiedBefore)
	set("min_size", in.MinSize)
	set("max_size", in.MaxSize)
	set("under", in.Under)
	set("not_under", in.NotUnder)
	set("owner", in.Owner)
	set("hidden", in.Hidden)
	return v
}

// mcpTagsIn is the file_tags input. `Set` is a pointer so "not given" (read)
// and "given, empty" (clear every tag you can see) are different calls.
type mcpTagsIn struct {
	Path string     `json:"path" jsonschema:"the file or folder, as adapter://folder/name (main://reports/q1.pdf)"`
	Set  *[]tagItem `json:"set,omitempty" jsonschema:"omit to only read. The complete new list, e.g. [{name: paid, kind: team}]; [] clears every tag you can see. Names keep their capitals; matching ignores case (Turkish I/ı/İ/i count as one letter)."`
}

// mcpSearchEntry is one file_search hit: the classic entry plus the v0.2
// content-search fields.
type mcpSearchEntry struct {
	aiEntry
	// Snippet is a short plain-text fragment around a content match with
	// matched terms wrapped in « » (empty for name-only hits, never HTML).
	Snippet string `json:"snippet,omitempty"`
	// Matched reports which side(s) hit: "name" | "content" | "both".
	Matched string `json:"matched,omitempty"`
}

type mcpSearchOut struct {
	Entries []mcpSearchEntry `json:"entries"`
}

type mcpShareIn struct {
	Path           string `json:"path" jsonschema:"the file or folder to share, as adapter://folder/name (main://reports/q1.pdf)"`
	Pin            bool   `json:"pin,omitempty" jsonschema:"protect the link with a generated PIN, answered once (default false)"`
	ExpiresInDays  int    `json:"expires_in_days,omitempty" jsonschema:"days the link lives; 0, left out or too many = as long as the server allows"`
	MaxDownloads   int    `json:"max_downloads,omitempty" jsonschema:"stop after this many downloads; 0 or left out = no limit"`
	NotifyDownload bool   `json:"notify_download,omitempty" jsonschema:"notify you when the link is first downloaded (default false)"`
}

type mcpUnshareIn struct {
	Token string `json:"token" jsonschema:"the link's token (not its URL), from file_share, file_request_create or share_list"`
}

type mcpZipIn struct {
	Sources []string `json:"sources" jsonschema:"files and folders to pack, as adapter://folder/name, all on dest's storage"`
	Dest    string   `json:"dest" jsonschema:"the .zip to write, name included (main://out/reports.zip)"`
}

type mcpUnzipIn struct {
	Src     string `json:"src" jsonschema:"the .zip to extract, as adapter://folder/name (main://in/photos.zip)"`
	DestDir string `json:"dest_dir" jsonschema:"folder to extract into, on src's storage (main://photos)"`
}
type mcpUnzipOut struct {
	Extracted int `json:"extracted"` // number of files written
	// Refused: members the pre-write snapshot guard turned away (transient,
	// system-caused) rather than skipped for a permanent reason such as a
	// zip-slip entry or a kind conflict.
	Refused int `json:"refused,omitempty"`
	// Skipped: the members left out, one by one (name and reason:
	// unsafe_path, name_not_allowed, name_too_long, encrypted_folder,
	// no_permission, blocked_file_type), at
	// most 100;
	// SkippedMore counts the rest (task #238).
	Skipped     []skippedMember `json:"skipped,omitempty"`
	SkippedMore int             `json:"skipped_more,omitempty"`
}

// searchIndex digs the shared Bleve index out of the admin surface — AIMCP's
// constructor (frozen in routes.go for this wave) doesn't carry the index
// directly, and the admin wrapper is built unconditionally with the same
// *search.Index instance the whole server uses. nil = name-only search.
func (h *AIMCP) searchIndex() *search.Index {
	if h.admin == nil || h.admin.searchAdm == nil {
		return nil
	}
	return h.admin.searchAdm.Index
}

// registerFilexTools wires every MCP tool onto srv, bound to ops. idx (may
// be nil) powers file_search's content mode.
func registerFilexTools(srv *mcp.Server, ops *aiOps, idx *search.Index) {
	addTool(srv, "file_root", "Report what this key can reach: the folder it is confined to, if any, and the names of the storages (adapters) it can address. Call it FIRST, before you know any path; it changes nothing. A confined key addresses files with bare relative paths, which resolve UNDER its root, or with full adapter://root/... paths. Never guess an adapter name.",
		func(ctx context.Context, _ *mcp.CallToolRequest, _ mcpRootIn) (*mcp.CallToolResult, aiRootInfo, error) {
			return nil, ops.RootInfo(ctx), nil
		})

	addTool(srv, "file_list", "List one folder: every file and folder directly in it that you may see, in one answer (no paging, not recursive). To find something by name or content use file_search; for one path you already have, file_info. An entry with encrypted: true is end-to-end encrypted (inside the folder e2e_root names, or a single .fxe file): filex holds no key, so its content cannot be read here. plaintext: true on such an entry means it was stored in that folder unencrypted.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpListIn) (*mcp.CallToolResult, mcpEntriesOut, error) {
			order, ok := listorder.Parse(in.Sort, listorder.Default)
			if !ok {
				return toolErr[mcpEntriesOut](fmt.Errorf("bad sort %q: use name, modified, size or type, optionally with a leading -", in.Sort))
			}
			entries, err := ops.ListSorted(ctx, in.Path, order)
			if err != nil {
				return toolErr[mcpEntriesOut](err)
			}
			return nil, mcpEntriesOut{Entries: entries}, nil
		})

	addTool(srv, "file_info", "Get the metadata of one file or folder by its exact path: type, size, mime, modified time and, when known, SHA-256. Read-only; for the content use file_read, for a folder's entries file_list. Use it to check that a path exists or an upload arrived: one that is not there, or that you may not see, is a not-found error, and a storage's root is refused. Without sha256, sha256_state says why: none (never recorded) or outdated (changed outside filex since). encrypted and e2e_root are as in file_list.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPathIn) (*mcp.CallToolResult, mcpEntryOut, error) {
			e, err := ops.Info(ctx, in.Path)
			if err != nil {
				return toolErr[mcpEntryOut](err)
			}
			return nil, mcpEntryOut{Entry: e}, nil
		})

	addTool(srv, "file_read", "Read a file's whole content: UTF-8 text when the bytes are valid UTF-8, otherwise base64 (encoding says which). Needs files.download on it. A folder is refused (file_list), and so is a file above 8 MiB, of which no part can be read here: hand it to a person with file_share, or download it over the REST API. An end-to-end encrypted file is refused with E2E_ENCRYPTED: filex holds no key; the person decrypts it in the filex web UI or with `filex decrypt`.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpReadIn) (*mcp.CallToolResult, mcpReadOut, error) {
			data, mime, err := ops.ReadBytes(ctx, in.Path)
			if err != nil {
				return toolErr[mcpReadOut](err)
			}
			out := mcpReadOut{Path: in.Path, Mime: mime}
			if utf8.Valid(data) {
				out.Encoding = "utf-8"
				out.Content = string(data)
			} else {
				out.Encoding = "base64"
				out.Content = base64.StdEncoding.EncodeToString(data)
			}
			return nil, out, nil
		})

	addTool(srv, "file_write", "Create a file, or REPLACE the whole content of an existing one (there is no append), with content you produce here: text in `content`, small binary as base64 in `content_base64`. The content it replaces is kept as a version (file_versions) unless the server has that switched off. Needs files.create for a new file, files.modify for an existing one; a path that is a folder is refused. The bytes travel inside this call: a file that is already on a disk, or anything over ~1 MB, goes with file_upload_ticket. Inside an end-to-end encrypted folder it is refused (E2E_PLAINTEXT_REFUSED), because filex would store the bytes unencrypted: the person uploads there in the web UI.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpWriteIn) (*mcp.CallToolResult, mcpEntryOut, error) {
			var data []byte
			if in.ContentBase64 != "" {
				b, derr := base64.StdEncoding.DecodeString(in.ContentBase64)
				if derr != nil {
					return toolErr[mcpEntryOut](errors.New("bad base64: " + derr.Error()))
				}
				data = b
			} else {
				data = []byte(in.Content)
			}
			e, err := ops.Write(ctx, in.Path, data)
			if err != nil {
				return toolErr[mcpEntryOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_write")
			return nil, mcpEntryOut{Entry: e}, nil
		})

	addTool(srv, "file_upload_ticket", "Upload a file from a LOCAL disk, up to 512 MiB, without its bytes passing through this conversation. The call itself uploads nothing: it answers a URL and the exact `curl -T <local-file> <url>` line (and a `powershell` one) to run on the machine that HOLDS the file; if you cannot run commands, hand the line to the user. The URL fixes the destination, takes exactly one upload and needs NO key, so whoever holds it can use it until it expires. The upload replaces an existing file as file_write does and needs the same rights. Check the result with file_info. For content you generate, use file_write.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpUploadTicketIn) (*mcp.CallToolResult, mcpUploadTicketOut, error) {
			info, err := ops.CreateUploadTicket(ctx, uploadTicketRequest{
				Path:             in.Path,
				ExpiresInSeconds: in.ExpiresInSeconds,
				MaxBytes:         in.MaxBytes,
			})
			if err != nil {
				return toolErr[mcpUploadTicketOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_upload_ticket")
			return nil, mcpUploadTicketOut{
				URL:        info.URL,
				Path:       info.Path,
				MaxBytes:   info.MaxBytes,
				ExpiresAt:  info.ExpiresAt,
				Curl:       info.Curl,
				PowerShell: info.PowerShell,
				Next:       info.Next,
			}, nil
		})

	addTool(srv, "file_delete", "Delete a file, or a folder with everything in it. It goes to the trash, where trash_list shows it and trash_restore brings it back; only on a storage that cannot keep a trash is it gone for good. Needs files.delete on the item and, for a folder, on everything inside it: if one thing in it may not be deleted, nothing is.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpPathIn) (*mcp.CallToolResult, mcpOKOut, error) {
			if err := ops.Delete(ctx, in.Path); err != nil {
				return toolErr[mcpOKOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_delete")
			return nil, mcpOKOut{OK: true}, nil
		})

	// ⚠⚠ "Never overwrites" is here, in the text the model actually reads,
	// and not only in docs/MCP.md. An agent that believes a move replaces
	// the destination reports the path it asked for, and after a
	// de-collision that path holds somebody else's file — it would tell its
	// user the file is somewhere it is not. The stale "within the same
	// storage" this line used to say was the same kind of lie in the other
	// direction: cross-storage moves have worked since v0.27.0.
	addTool(srv, "file_move", "Move or rename a file or folder, within a storage or across two (the bytes are copied and verified, then the source is removed). Never overwrites: if dst is taken the item lands on a free name beside it (rapor-copy.txt), so use the returned entry.path - it may differ from what you asked for. A new name needs files.rename, another folder files.move; to keep the original use file_copy. Moving an item onto its own path does nothing. A folder moved across storages that holds links filex cannot follow is copied WITHOUT them and its source is KEPT: then entry.source_kept is true and entry.left_behind names each one - a success, do not retry.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpMoveIn) (*mcp.CallToolResult, mcpEntryOut, error) {
			e, err := ops.Move(ctx, in.Src, in.Dst)
			if err != nil {
				return toolErr[mcpEntryOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_move")
			return nil, mcpEntryOut{Entry: e}, nil
		})

	addTool(srv, "file_mkdir", "Create an empty folder and answer its entry. A folder that already exists is left as it is and the call succeeds, so repeating it is safe; a FILE of that name is an error. Missing folders above it are made too, except on a WebDAV storage, where the parent has to exist. Needs files.create in the folder that gains it. To put a folder you already have somewhere else use file_copy or file_move.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpMkdirIn) (*mcp.CallToolResult, mcpEntryOut, error) {
			e, err := ops.Mkdir(ctx, in.Path)
			if err != nil {
				return toolErr[mcpEntryOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_mkdir")
			return nil, mcpEntryOut{Entry: e}, nil
		})

	addTool(srv, "file_search", "Find files and folders by name AND (by default) by the text inside them, in one storage per call. To see what is in a folder use file_list. Forgiving: `.`, `-`, `_` and a space are interchangeable (`invoice 2026` finds `invoice_2026.pdf`), every word must match, one typo is tolerated. `tag:<name>` / `-tag:<name>` in the query keep or drop files with that tag, yours or your team's; a tag that does not exist finds nothing. Best match first: exact name, prefix, name, path, fuzzy, then content only, with a plain-text snippet that marks matches « ». No paging, and a long result is cut (a few hundred): narrow it with the filters.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchIn) (*mcp.CallToolResult, mcpSearchOut, error) {
			withContent := in.Content == nil || *in.Content
			entries, err := mcpSearch(ctx, ops, idx, in.Path, in.Query, withContent, in.filterValues())
			if err != nil {
				return toolErr[mcpSearchOut](err)
			}
			return nil, mcpSearchOut{Entries: entries}, nil
		})

	addTool(srv, "file_tags", "Read the tags of a file or folder or, with `set`, replace them. Without `set` nothing changes. With `set` the tags you can see become exactly that list and one you leave out is removed, so read first. Each tag is `personal` (only you see it) or `team` (everyone in your tenant who can see the file); there is no default kind. Setting needs a key with write, and changing a team tag edit permission (can_edit_team). Other people's personal tags and other tenants' tags are never shown or touched. For a plain bookmark use file_star.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpTagsIn) (*mcp.CallToolResult, aiTagsResult, error) {
			res, err := ops.Tags(ctx, in.Path, in.Set)
			if err != nil {
				return toolErr[aiTagsResult](err)
			}
			if in.Set != nil {
				mcpAuditWrite(ctx, ops.store, "file_tags")
			}
			return nil, *res, nil
		})

	addTool(srv, "file_share", "Make a public download link: whoever has the URL gets the file, or the folder as a ZIP, without an account. To let people send files IN use file_request_create; to let a colleague in, file_permission_set. Each call makes another link: share_list shows yours, file_unshare stops one. Needs edit rights and files.download on the item and the account's share.links; not for a storage's root. The server caps how long a link lives (7 days unless an administrator changed it): read expires_at. Answers url, token, the PIN (once) and download_command, ready curl and PowerShell lines to pass on as they are. An end-to-end encrypted folder and anything inside it is never shared (E2E_ENCRYPTED); a single encrypted file (.fxe) is, and its recipient needs the file's password.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpShareIn) (*mcp.CallToolResult, aiShareResult, error) {
			res, err := ops.CreateShare(ctx, in.Path, in.Pin, in.ExpiresInDays, in.MaxDownloads, in.NotifyDownload)
			if err != nil {
				return toolErr[aiShareResult](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_share")
			return nil, *res, nil
		})

	addTool(srv, "file_unshare", "Stop a public link, made by file_share or file_request_create, by its token. It stops working at once and cannot be switched on again - make a new one; the shared files, and what was uploaded through it, stay. You can stop your own links, an administrator anybody's. An unknown token is an error (share not found); stopping a stopped link again succeeds. share_list has the tokens. To take a person's access away use file_permission_revoke.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpUnshareIn) (*mcp.CallToolResult, mcpOKOut, error) {
			if err := ops.RevokeShare(ctx, in.Token); err != nil {
				return toolErr[mcpOKOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_unshare")
			return nil, mcpOKOut{OK: true}, nil
		})

	addTool(srv, "file_zip", "Pack files and folders (recursively) into a .zip on the server and answer when it is there. REPLACES an existing file at dest (kept as a version, as by file_write). Use archive_create for 7z or TAR, a password, sources from several storages, a big job, or to refuse a taken dest. Needs files.download on every source and file_write's rights at dest; what you may not download inside a folder is left out. The bytes never travel over MCP: to hand the zip out call file_share on dest, do NOT file_read it. Files inside an end-to-end encrypted folder cannot be packed outside it (E2E_BOUNDARY); the whole folder can, with its key file.",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpZipIn) (*mcp.CallToolResult, mcpEntryOut, error) {
			e, err := ops.Zip(ctx, in.Sources, in.Dest)
			if err != nil {
				return toolErr[mcpEntryOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_zip")
			return nil, mcpEntryOut{Entry: e}, nil
		})

	addTool(srv, "file_unzip", "Extract a .zip that is already in storage into dest_dir on the server and answer when it is done. REPLACES files of the same name (kept as versions, as by file_write). Use archive_extract for another format, a password, only some entries, or a big job. Needs files.create in dest_dir. Entries that would land outside dest_dir or are not allowed there are left out; skipped says which and why. Into an end-to-end encrypted folder it is refused (E2E_PLAINTEXT_REFUSED).",
		func(ctx context.Context, _ *mcp.CallToolRequest, in mcpUnzipIn) (*mcp.CallToolResult, mcpUnzipOut, error) {
			n, refused, skips, err := ops.Unzip(ctx, in.Src, in.DestDir)
			if err != nil {
				return toolErr[mcpUnzipOut](err)
			}
			mcpAuditWrite(ctx, ops.store, "file_unzip")
			return nil, mcpUnzipOut{Extracted: n, Refused: refused, Skipped: skips.List, SkippedMore: skips.More}, nil
		})

	registerDoorTools(srv, ops)
}

// mcpWriteTwin maps every file tool that CHANGES something to the /api/ai
// route that does the same thing over REST. The tool's audit row is the one
// that route writes - the same action name, the same target type - so a write
// reads the same in the audit log whichever door the agent used; only `via`
// says which (auth.ViaMCP here, auth.ViaAPI there).
//
// ⚠⚠ A write tool missing here leaves no audit row at all: the MCP
// transport itself is not audited (auth.shouldAudit), since one POST carries a
// read or a write alike. ai_mcp_audit_internal_test goes red for a tool of
// fileToolVerb that needs a write verb and has no twin.
var mcpWriteTwin = map[string]string{
	"file_write":         "/api/ai/upload",
	"file_upload_ticket": "/api/ai/upload/ticket",
	"file_mkdir":         "/api/ai/mkdir",
	"file_move":          "/api/ai/move",
	"file_delete":        "/api/ai/delete",
	"file_tags":          "/api/ai/tags", // only with `set`; reading tags is a read
	"file_share":         "/api/ai/share",
	"file_unshare":       "/api/ai/unshare",
	"file_zip":           "/api/ai/zip",
	"file_unzip":         "/api/ai/unzip",

	"file_copy":            "/api/ai/copy",
	"app_run":              "/api/ai/apps/run", // app_plugin.action_run once queued
	"file_convert":         "/api/ai/convert",  // app_plugin.action_run once queued
	"op_cancel":            "/api/ai/ops/{id}/cancel",
	"trash_restore":        "/api/ai/trash/restore",
	"file_version_restore": "/api/ai/versions/restore",
	"file_snapshot":        "/api/ai/versions/snapshot",
	"archive_create":       "/api/ai/archive/create",
	"archive_extract":      "/api/ai/archive/extract",
	"file_request_create":  "/api/ai/share/request",
	"rule_save":            "/api/ai/rules",
	"rule_state":           "/api/ai/rules/{id}/state",
	"rule_delete":          "/api/ai/rules/{id}/delete",

	"file_star":              "/api/ai/star",
	"file_comment_add":       "/api/ai/comments",
	"file_comment_delete":    "/api/ai/comments/{id}/delete",
	"file_permission_set":    "/api/ai/permissions",
	"file_permission_revoke": "/api/ai/permissions/{id}/revoke",
}

// mcpAuditWrite writes the audit row of one successful write tool call.
//
// Exactly what the REST twin's row holds: the action and target type
// auth.ActionForPath names for it, the token's user, the client's address,
// `token_id` / `token_username` - and `via: mcp`. No path is added: the REST
// row carries none either, so neither door can put a name outside a confined
// token's root into a log the administrator reads as that token's work.
// Best-effort, like the middleware: a failed insert never fails the tool.
func mcpAuditWrite(ctx context.Context, store db.Store, tool string) {
	mcpAuditRow(ctx, store, tool, "", nil)
}

// mcpAuditRow is the row the /api/ai group's AuditMiddleware writes for the
// tool's REST twin, written for the tool: the action its route maps to (id
// fills a `{id}` in the twin, as chi would), renamed and detailed by the
// handler when it said more (SetAuditAction, SetAuditTarget, AddAuditDetail -
// the explorer's handlers the door tools run do, ai_doors.go), and stamped
// `via: mcp`. detail may be nil.
func mcpAuditRow(ctx context.Context, store db.Store, tool, id string, detail *auth.AuditDetail) {
	twin, ok := mcpWriteTwin[tool]
	if !ok || store == nil {
		return
	}
	twin = strings.Replace(twin, "{id}", id, 1)
	action, targetType, targetID := auth.ActionForPath(http.MethodPost, twin, id, "")
	if a, tt := detail.Action(); a != "" {
		action, targetType = auth.DoorAction(a, false), tt
	}
	if action == "" {
		return
	}
	entry := &model.AuditEntry{
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		IP:         clientip.FromContext(ctx),
		CreatedAt:  time.Now(),
	}
	if u := auth.UserFrom(ctx); u != nil && u.ID > 0 {
		uid := u.ID
		entry.UserID = &uid
	}
	via := auth.ViaMCP
	base := map[string]interface{}{}
	// A tool the explorer's assistant ran for its person (assistant_tools.go)
	// says so, and which provider and model asked for it.
	if call := assistantCallFrom(ctx); call != nil {
		via = auth.ViaAssistant
		base["ai_provider"], base["ai_model"] = call.provider, call.model
	}
	base["via"] = via
	entry.Metadata = detail.Into(base)
	entry.TargetID, entry.Metadata = detail.ApplyTarget(entry.TargetID, entry.Metadata)
	entry.Metadata = auth.StampTokenDoor(ctx, entry.Metadata, via)
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := store.InsertAuditEntry(wctx, entry); err != nil {
		slog.Warn("mcp: audit insert failed", slog.String("tool", tool), slog.String("err", err.Error()))
	}
}

// mcpSearch backs the file_search tool. Name-only mode (content=false, or
// no live Bleve index) reuses aiOps.Search's SQL LIKE path unchanged; the
// content mode consults the index with scope=all and re-applies the SAME
// access filters aiOps.Search enforces — storage scoping via resolveStorage,
// the token's confinement root, and the bound user's RBAC grants — so a
// snippet can never leak text the caller couldn't reach by browsing.
func mcpSearch(ctx context.Context, ops *aiOps, idx *search.Index, p, query string, withContent bool, filters nodefilter.Values) ([]mcpSearchEntry, error) {
	s, _, err := ops.resolveStorage(ctx, p)
	if err != nil {
		return nil, err
	}
	crit, err := nodefilter.Parse(filters)
	if err != nil {
		return nil, err
	}
	parsed := search.ParseQuery(query)
	tagFilter, err := aiTagFilter(ctx, ops, s.Name, parsed)
	if err != nil {
		return nil, err
	}
	// The narrowing rides with the tag filter: the index asks it about every
	// candidate, the name search about every row (visibleEntries).
	tagFilter.index = newNarrowing(ctx, ops.store, ops.acl, crit).into(tagFilter.index)
	nameEntries, err := aiNameSearch(ctx, ops, p, parsed, tagFilter)
	if err != nil {
		return nil, err
	}

	out := make([]mcpSearchEntry, 0, len(nameEntries))
	if !withContent || idx == nil || !idx.Enabled() {
		for _, e := range nameEntries {
			out = append(out, mcpSearchEntry{aiEntry: e, Matched: search.MatchedName})
		}
		return out, nil
	}

	root, confined := confine.RootFromToken(ctx)
	set, err := ops.hitSet(ctx, s)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	roots := newE2eRoots(ops.store)
	for _, hit := range idx.SafeSearchFiltered(ctx, parsed.Text, 200, search.ScopeAll, tagFilter.index) {
		n, gerr := ops.store.GetNode(ctx, hit.NodeID)
		if gerr != nil || n == nil || n.DeletedAt != nil || n.StorageID != s.ID {
			continue
		}
		// The index holds filex's own rows too (version snapshots, the
		// desktop's open-with working copies) and encrypted folders' key
		// files; they are never a result.
		if syspath.Hidden(n.Path) || syspath.Unlisted(n.Name) {
			continue
		}
		if confined && !root.Within(s.Name, n.Path) {
			continue
		}
		if set != nil && !set.CanSee(n.Path) {
			continue
		}
		// A folder hit kept only on the way to a grant says the size and date
		// of what the caller can open below it (openable_sizes.go, GitHub
		// #149), as the name hits above do.
		scopeNodes(ctx, ops.acl, oneSet(set), []*model.Node{n})
		e := aiEntry{
			Path: joinAdapterPath(s.Name, n.Path),
			Name: n.Name,
			Type: aiTypeOfNode(n.Type),
			Size: nodeBytes(n),
			Mime: n.Mime,
		}
		if n.BackendMtime != nil {
			e.LastModified = n.BackendMtime.UnixMilli()
		}
		markE2e(ctx, roots, s, n.Path, &e)
		e.Plaintext = ops.plaintextAmong(ctx, []*model.Node{n})[n.ID]
		out = append(out, mcpSearchEntry{aiEntry: e, Snippet: hit.Snippet, Matched: hit.Matched})
		seen[e.Path] = true
	}
	// Merge SQL LIKE name hits the index missed (e.g. rows written moments
	// ago that Bleve hasn't flushed) so content mode stays a superset of
	// the pre-v0.2 behavior.
	for _, e := range nameEntries {
		if !seen[e.Path] {
			out = append(out, mcpSearchEntry{aiEntry: e, Matched: search.MatchedName})
		}
	}
	return out, nil
}

// toolErr packs an error into an MCP tool error result (IsError=true) rather
// than a protocol error, so the model sees a readable message and can retry.
// A refusal with a wire code (aiErrCode) leads with it, `E2E_ENCRYPTED: …` or
// `NO_FREE_NAME: …`: the same word its /api/ai twin answers in `code`, for an
// agent to match on.
func toolErr[T any](err error) (*mcp.CallToolResult, T, error) {
	var zero T
	text := aiErrText(err)
	if code := aiErrCode(err); code != "" {
		text = code + ": " + text
	} else if code, params := apierr.CodeOf(err); code != "" {
		// A coded failure (internal/apierr) reads as its REST twin's
		// envelope does: the code, then the server's sentence.
		if said := apierr.Text("", code, params); said != "" {
			text = strings.ToUpper(code) + ": " + said
		}
	}
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}, zero, nil
}

// compile-time guard: AIMCP is an http.Handler.
var _ http.Handler = (*AIMCP)(nil)

// aiTagFilterSet is a resolved `tag:` filter in the two shapes the AI
// surface needs it: the filter itself (node IDs to keep and to drop), for the
// index and for the database rows alike, and the tagged nodes a bare `tag:x`
// lists.
type aiTagFilterSet struct {
	index *search.Filter
	// tagged is every node carrying the inclusive tags; nil when no
	// inclusive tag was given.
	tagged []*model.Node
}

// aiTagFilter resolves the parsed tags against the database.
func aiTagFilter(ctx context.Context, ops *aiOps, storageName string, parsed search.Parsed) (aiTagFilterSet, error) {
	f, tagged, err := resolveTagFilter(ctx, ops.store, parsed)
	if err != nil {
		return aiTagFilterSet{}, err
	}
	return aiTagFilterSet{index: f, tagged: tagged}, nil
}

// aiNameSearch is the name half of every AI-surface search: GET
// /api/ai/search and the MCP file_search tool both go through it.
//
// It exists so the two cannot drift. They used to call aiOps.Search
// directly with the raw query, which meant `invoice 2026` found nothing
// and `tag:source` was read as a filename — the same product answering
// the same question differently depending on which door an agent came
// through.
//
// aiOps.Search fetches the plan's candidate rows — every word of the query
// is a condition in the database query — and the whole query is re-checked
// here by the scorer: the same two steps the index-less HTTP path takes. The
// tag filter is applied to the rows by node, include and exclude alike, the
// way tagFilterAccepts applies it on the HTTP fallback.
//
// ⚠ A bare `tag:x` is a listing, not a search: the tagged nodes ARE the
// answer, as on /api/files/search and the toolbar. It used to be the first
// 200 rows of the storage by name, filtered by the tag afterwards, so a
// tagged file that sorted past row 200 was never found. And a `-tag:x` was
// never applied here at all: entries carried no node id to test.
func aiNameSearch(ctx context.Context, ops *aiOps, p string, parsed search.Parsed, tags aiTagFilterSet) ([]aiEntry, error) {
	if parsed.Text == "" {
		return ops.Listed(ctx, p, tags.tagged, tags.index)
	}
	plan := search.PlanFallback(parsed.Text)
	entries, err := ops.Search(ctx, p, plan, tags.index)
	if err != nil {
		return nil, err
	}
	kept := entries[:0]
	for _, e := range entries {
		if plan.Accepts(e.Name, e.Path) {
			kept = append(kept, e)
		}
	}
	return kept, nil
}
