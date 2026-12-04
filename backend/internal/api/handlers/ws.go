package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/publicaddr"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
)

// WS is the live-collaboration WebSocket handler. It upgrades GET /api/ws to a
// WebSocket, then relays the connected user's intents (subscribe to a folder,
// focus a file, ping) into the realtime Hub and streams the Hub's change +
// presence frames back to the browser.
//
// The route MUST be mounted in the AUTHENTICATED group so auth.UserFrom(ctx)
// resolves the caller (the browser's session cookie authenticates the upgrade;
// it is same-origin, so no bearer token is involved for the native panel).
type WS struct {
	Store     db.Store
	ACL       *acl.Resolver
	Hub       *realtime.Hub
	Tickets   *realtime.TicketStore // ticket auth for embedded/cross-origin clients
	PublicURL string                // used to advertise the wss:// URL in ticket responses
	// Tenants resolves which origin the advertised wss:// URL is built on.
	// In multi-tenant mode a tenant's browser must be told to open ITS OWN
	// host — the operator's would fail the origin check and, on a separate
	// certificate, not connect at all.
	Tenants tenanturl.Resolver
	// PublicURLSet reports whether PublicURL was chosen by the operator. False
	// means it is the built-in guess, and wsURL then takes the origin from the
	// request instead of announcing an address nothing is listening on.
	PublicURLSet bool
	// MultiTenant mirrors the config switch, and it is needed here for the same
	// reason auth.TenantResolver takes it: a TICKETED upgrade authenticates
	// after every middleware has run, so this handler is the only place that
	// can attach the ticket user's tenant scope — and it must attach one ONLY
	// when the resolver would have. auth.ScopeForUser fails closed
	// (tenant.DenyAll) for a user with no provider, which is the normal shape
	// on a single-tenant install; attaching that unconditionally would take
	// every embedded client on every single-tenant install off the air.
	MultiTenant bool
	// Lazy, when wired, is told about every accepted recursive watch: a
	// desktop sync pair on a lazily catalogued storage needs its whole subtree
	// in the catalogue, because the upload precondition it sends is judged
	// against catalogue rows (docs/LAZY-CATALOGUE.md). nil changes nothing.
	Lazy LazyCatalogue
}

// AttachLazy wires the lazy catalogue.
func (h *WS) AttachLazy(l LazyCatalogue) { h.Lazy = l }

// AttachPublicURLConfigured records whether PublicURL was chosen rather than
// defaulted. ⚠ Kept out of NewWS deliberately: every test constructs a WS with
// an explicit URL, and a constructor that guessed at this would have them all
// disagree with the running server about the one thing being fixed.
//
// It describes the handler's own resolver (a WS built on its own, in a test):
// the router wires the shared one instead (AttachTenants), whose address
// (internal/publicaddr) knows whether anybody named it, a value saved on the
// panel included.
func (h *WS) AttachPublicURLConfigured(set bool) {
	h.PublicURLSet = set
	h.Tenants.Address = publicaddr.Static(h.Tenants.Fallback(), set)
}

// AttachTenants wires the shared per-request origin resolver (internal/tenanturl).
func (h *WS) AttachTenants(rv tenanturl.Resolver) { h.Tenants = rv }

// AttachMultiTenant records whether the instance runs in multi-tenant mode.
// Kept out of NewWS for the same reason as AttachPublicURLConfigured: the
// existing tests construct a WS directly and must keep the single-tenant
// (zero-value) behaviour without knowing this exists.
func (h *WS) AttachMultiTenant(on bool) { h.MultiTenant = on }

// NewWS constructs the WebSocket handler. A nil hub makes Handle reply 503 so
// the route can be registered unconditionally.
func NewWS(store db.Store, resolver *acl.Resolver, hub *realtime.Hub, tickets *realtime.TicketStore, publicURL string) *WS {
	set := publicURL != "" && publicURL != "http://localhost:5212"
	rv := tenanturl.New(store, publicURL, false)
	rv.Address = publicaddr.Static(publicURL, set)
	rv.Signed = signedIn
	rv.RequestOrigin = publicaddr.RequestOrigin
	return &WS{
		Store: store, ACL: resolver, Hub: hub, Tickets: tickets, PublicURL: publicURL,
		Tenants: rv,
		// A caller that names an origin has chosen one. Only the built-in
		// guess counts as unconfigured — the string is repeated here rather
		// than imported from internal/config, which would make the handler
		// package depend on the loader it is called by.
		//
		// ⚠ Defaulting this the other way round is a trap I walked into: every
		// existing test passes an explicit URL and none of them knew to say so,
		// so four of them started taking the origin from the request instead.
		// The server still calls AttachPublicURLConfigured with the real
		// answer, which stays authoritative.
		PublicURLSet: set,
	}
}

// signedIn is tenanturl.Resolver.Signed for a resolver a handler builds on
// its own: a person is on the request's context.
func signedIn(r *http.Request) bool { return r != nil && auth.UserFrom(r.Context()) != nil }

// wsTicketTTL is how long a minted ticket stays valid — long enough for the
// browser to open the socket, short enough to be near-useless if leaked.
const wsTicketTTL = 60 * time.Second

// Ticket mints a short-lived, single-use WebSocket auth ticket for the caller,
// bound to their identity + confinement. Embedded consumers fetch this through
// the host's HTTP proxy (which injects the real token) and then open
// `wss://.../api/ws?ticket=<t>` directly — the durable token never reaches the
// browser. Same-origin callers (the native panel) can use it too.
//
//	POST /api/files/ws-ticket  →  {"ticket": "...", "ws_url": "wss://host/api/ws"}
func (h *WS) Ticket(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFrom(r.Context())
	if user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if h.Hub == nil || h.Tickets == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "realtime unavailable"})
		return
	}
	root, hasRoot, err := confine.FromRequest(r)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	// Presence identity: a native session shows the user's own name. An API
	// token (embedded host proxies, MCP) shows its resolved token USERNAME
	// (X-Filex-Token-User → the token's allow-list, default = first entry /
	// label) — every end user behind a shared proxy token maps to the same
	// filex account, so the account name ("admin") would be misleading. A
	// trusted host proxy can additionally stamp the REAL end user via
	// X-Filex-Presence-Name/-Key; the display then combines both:
	// "Ada (work)". (Honored only on a SHARED PROXY token — one with a
	// username allow-list; proxies strip these from client requests, so end
	// users can't spoof them. A personal token's stamp is not read.)
	name, avatar, presenceKey := presenceOf(r, user)
	t := realtime.Ticket{UserID: user.ID, Name: name, Avatar: avatar, PresenceKey: presenceKey}
	if hasRoot {
		t.ConfineAdapter = root.Adapter
		t.ConfineRel = root.Rel
	}
	tok, err := h.Tickets.Mint(t, wsTicketTTL)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "mint failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ticket": tok, "ws_url": h.wsURL(r)})
}

// wsURL derives the public wss:// URL for /api/ws from the origin this request
// belongs to (the tenant's host in multi-tenant mode, the install's public
// address otherwise). wsURL is the address the browser is told to open the
// socket on.
//
// ⚠⚠ When nobody named the public address, it comes from THIS REQUEST rather
// than from the default guess (tenanturl.Resolver.ForCaller). filex assumes
// `http://localhost:5212`, so an instance on any other port handed every
// browser `ws://localhost:5212/api/ws` — refused, and RealtimeClient falls
// back to 12-second polling silently. The symptom is "live updates do not
// arrive" while the server is perfectly fine.
//
// ⚠ Safe to take from the request here: this response goes back to the very
// client that sent it, so a forged Host header can only mislead the sender
// about its own socket. X-Forwarded-Proto and X-Forwarded-Host are believed
// only from a trusted proxy (internal/publicaddr.RequestOrigin). A link mailed
// to somebody else goes through the configured origin and is NOT changed by
// this.
func (h *WS) wsURL(r *http.Request) string { return h.socketURL(r, "/api/ws") }

// socketURL is the address of a socket under this server at path - the
// realtime one, or the co-editing relay's (/api/coedit/ws) - worked out the
// way wsURL says.
func (h *WS) socketURL(r *http.Request, socketPath string) string {
	base := h.Tenants.ForCaller(r)
	switch {
	case strings.HasPrefix(base, "https://"):
		return "wss://" + strings.TrimPrefix(base, "https://") + socketPath
	case strings.HasPrefix(base, "http://"):
		return "ws://" + strings.TrimPrefix(base, "http://") + socketPath
	default:
		return base + socketPath
	}
}

// wsClientMsg is the client → server wire message. `file` is a pointer so
// `{"type":"focus","file":null}` (clear focus) is distinguishable from absent.
type wsClientMsg struct {
	Type string  `json:"type"`           // subscribe | focus | ping | watch
	Path string  `json:"path,omitempty"` // "<adapter>://<dir>" for subscribe
	File *string `json:"file,omitempty"` // file name for focus (null clears)
	// Paths is the full set of roots for `watch` (recursive, presence-less —
	// see realtime/watch.go). It REPLACES the previous set; [] clears it.
	Paths []string `json:"paths,omitempty"`
}

// wsMaxWatchRoots caps one connection's watch set. The desktop app watches
// one root per paired folder; a thousand is far past any real account and
// still a bounded amount of per-event work for the hub.
const wsMaxWatchRoots = 1000

var wsPongFrame = []byte(`{"type":"pong"}`)

// Handle upgrades the request and runs the per-connection read loop + write
// pump until the socket closes.
func (h *WS) Handle(w http.ResponseWriter, r *http.Request) {
	if h.Hub == nil {
		http.Error(w, "realtime unavailable", http.StatusServiceUnavailable)
		return
	}

	// Identity comes from EITHER a single-use ticket (embedded/cross-origin
	// clients that can't send a cookie or Authorization header) OR the session
	// cookie (native same-origin panel).
	var (
		userID     int64
		name       string
		avatar     string
		ticketed   bool
		ticket     realtime.Ticket
		ticketUser *model.User
	)
	if tok := r.URL.Query().Get("ticket"); tok != "" && h.Tickets != nil {
		t, ok := h.Tickets.Consume(tok)
		if !ok {
			http.Error(w, "invalid or expired ticket", http.StatusUnauthorized)
			return
		}
		ticketed, ticket = true, t
		userID, name, avatar = t.UserID, t.Name, t.Avatar
		// The ticket was minted by a signed-in caller up to a minute ago; the
		// account may have been switched off, or its tenant suspended, since,
		// and a ticket is a credential like the session it came from
		// (GHSA-58wc-42xh-89v8).
		if u, err := h.Store.GetUser(r.Context(), t.UserID); err == nil && u != nil {
			if auth.RefuseBlockedAccount(w, r, h.Store, u) {
				return
			}
			ticketUser = u
		}
	} else {
		user := auth.UserFrom(r.Context())
		if user == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		userID, name, avatar = user.ID, wsDisplayName(user), user.AvatarURL
		// ⚠ The token door confines like the ticket door. A `root:` token
		// (and a trusted proxy's X-Filex-Root) authenticates here directly,
		// outside /api/files and its confine middleware; the ticket carries
		// the root (Ticket), this door read none and joined any folder's room
		// the account could read - its change frames and its presence roster
		// (GHSA-8gvc-6w52-6c7j).
		root, hasRoot, cerr := confine.FromRequest(r)
		if cerr != nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if hasRoot {
			ticket.ConfineAdapter, ticket.ConfineRel = root.Adapter, root.Rel
		}
	}

	// Ticketed connections are cross-origin by design (embedded webcomponent →
	// fm.example.com) and already authenticated by the one-shot ticket, so skip the
	// same-origin (CSRF) check. Cookie connections keep it — behind a reverse
	// proxy the Host header must be preserved for that to pass.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: ticketed})
	if err != nil {
		// Accept already wrote the HTTP error (e.g. 403 origin / 501 no hijacker).
		slog.Debug("ws accept failed", slog.String("err", err.Error()))
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 * 1024)

	// connCtx drives the connection lifecycle (read loop + write pump); baseCtx
	// carries the auth/tenant values off the request WITHOUT its cancellation,
	// so per-message DB/ACL lookups stay valid for the life of the socket.
	connCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	baseCtx := context.WithoutCancel(r.Context())

	// A ticketed connection carries no session, so RBAC on subscribe (which
	// reads auth.UserFrom) would see no user and forbid everything. Load the
	// ticket's user into the context so subscribes are authorized as that user.
	if ticketed {
		if u := ticketUser; u != nil {
			baseCtx = auth.WithUser(baseCtx, u)
			// …and the TENANT the same user belongs to. Restoring only the user
			// closed the RBAC half of the identity and left the tenancy half
			// open: resolveSubscribe enumerates ListEnabledStorages, and on an
			// unscoped context tenantstore hands back every storage on the
			// instance — so a ticketed client could join ANY tenant's room and
			// receive its change frames and its presence roster (other
			// customers' display names, e-mail local-parts and avatars). The
			// cookie door never had this, because the middleware chain had
			// already attached the scope; the asymmetry between the two doors
			// is what hid it.
			//
			// Gated on the mode because ScopeForUser fails closed: on a
			// single-tenant install, where accounts normally carry no provider,
			// it answers tenant.DenyAll and every embedded client would go
			// dark. Off ⇒ nothing attached ⇒ byte-identical to before.
			if h.MultiTenant {
				baseCtx = tenant.WithScope(baseCtx, auth.ScopeForUser(baseCtx, h.Store, u))
			}
		}
	}

	client := realtime.NewClient(userID, name, 32)
	client.Avatar = avatar
	// #196 - the tenant whose access.changed news this socket hears: the
	// scope the cookie door's middleware attached, or the one restored above
	// for a ticket. The platform's own accounts and a single-tenant install
	// stay 0 (they hear only what is named or meant for everybody).
	if sc, ok := tenant.FromContext(baseCtx); ok && sc != nil && !sc.IsSupertenant && sc.ProviderID > 0 {
		client.Tenant = sc.ProviderID
	}
	if ticketed {
		client.PresenceKey = ticket.PresenceKey
	}
	// The root: the ticket's, or the one the token door read above.
	if ticket.ConfineAdapter != "" {
		client.Confined = true
		client.ConfineAdapter = ticket.ConfineAdapter
		client.ConfineRel = ticket.ConfineRel
	}
	h.Hub.Connect(client)
	defer h.Hub.Unsubscribe(client)

	go h.writePump(connCtx, cancel, conn, client)
	// The socket outlives the request that opened it: its account is asked
	// again while it stays open, whichever door opened it.
	go h.holdAccount(connCtx, cancel, conn, userID)

	for {
		typ, data, err := conn.Read(connCtx)
		if err != nil {
			break
		}
		if typ != websocket.MessageText {
			continue
		}
		h.handleClientMessage(baseCtx, client, data)
	}
	cancel()
}

// wsRecheckEvery (nanoseconds) is how often an open realtime socket asks again
// whether its account may still act: the upper bound on how long the socket of
// an account that was switched off, or whose tenant was suspended, stays open.
// The protocols' live sessions are asked as often
// (protocolauth.DefaultRevalidate). Atomic so a test can shorten it while an
// earlier test's socket is still winding down.
var wsRecheckEvery atomic.Int64

func init() { wsRecheckEvery.Store(int64(30 * time.Second)) }

// holdAccount closes the socket once its account may no longer act
// (auth.AccountBlock: switched off, or its tenant suspended), with close code
// 1008 and the reason code the sign-in page knows (`account_disabled`,
// `tenant_suspended`). Opening it again is refused at the door (the session
// chain, the token middleware, the ticket's RefuseBlockedAccount).
//
// ⚠ An account and its credentials were refused at every door, but a socket
// opened before the switch went on carrying the account's change frames and
// presence until it dropped by itself. A read that fails is not a verdict: the
// socket stays and the next tick asks again.
func (h *WS) holdAccount(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, userID int64) {
	if h.Store == nil || userID <= 0 {
		return
	}
	t := time.NewTicker(time.Duration(wsRecheckEvery.Load()))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		u, err := h.Store.GetUser(ctx, userID)
		if err != nil || u == nil {
			continue
		}
		if why := auth.AccountBlock(ctx, h.Store, u); why != "" {
			slog.Info("realtime socket closed: its account may no longer act",
				slog.Int64("user_id", userID), slog.String("reason", why))
			_ = conn.Close(websocket.StatusPolicyViolation, why)
			cancel()
			return
		}
	}
}

// writePump drains the client's outbound queue to the socket. It exits (and
// cancels the connection) on the first write error or when connCtx is done, so
// the read loop unblocks too.
func (h *WS) writePump(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, client *realtime.Client) {
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-client.Send:
			if !ok {
				return
			}
			wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Write(wctx, websocket.MessageText, frame)
			wcancel()
			if err != nil {
				return
			}
		}
	}
}

// handleClientMessage parses and dispatches one client frame.
func (h *WS) handleClientMessage(ctx context.Context, client *realtime.Client, data []byte) {
	var msg wsClientMsg
	if err := json.Unmarshal(data, &msg); err != nil {
		return
	}
	switch msg.Type {
	case "subscribe":
		h.handleSubscribe(ctx, client, msg.Path)
	case "focus":
		file := ""
		if msg.File != nil {
			file = strings.TrimSpace(*msg.File)
		}
		h.Hub.SetFocus(client, file)
	case "ping":
		select {
		case client.Send <- wsPongFrame:
		default:
		}
	case "watch":
		h.handleWatch(ctx, client, msg.Paths)
	}
}

// wsWatchError is one refused root in a `watching` acknowledgement.
type wsWatchError struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// handleWatch validates every requested root exactly the way a room subscribe
// is validated (confine, then RBAC ≥viewer), registers the accepted ones and
// ACKNOWLEDGES — always, even when every root was refused.
//
// ⚠ The acknowledgement is not politeness, it is the capability probe. An
// older server has no "watch" case and silently ignores the message, so a
// client that never hears `watching` back knows it is talking to a server
// without the change stream and stays on its interval poll. Without an ack
// the two situations — "nothing has changed" and "nothing will ever be
// announced" — would look identical from the client's side.
func (h *WS) handleWatch(ctx context.Context, client *realtime.Client, paths []string) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	accepted := make([]string, 0, len(paths))
	roots := make([]realtime.WatchRoot, 0, len(paths))
	errs := []wsWatchError{}
	seen := map[string]bool{}
	for _, raw := range paths {
		if seen[raw] {
			continue
		}
		seen[raw] = true
		if len(roots) >= wsMaxWatchRoots {
			errs = append(errs, wsWatchError{Path: raw, Error: "too_many"})
			continue
		}
		storageID, cleanDir, reason := h.resolveRoom(cctx, client, raw)
		if reason != "" {
			errs = append(errs, wsWatchError{Path: raw, Error: reason})
			continue
		}
		roots = append(roots, realtime.WatchRoot{StorageID: storageID, Dir: cleanDir, Display: raw})
		accepted = append(accepted, raw)
	}
	h.Hub.Watch(client, roots)
	if h.Lazy != nil {
		for _, root := range roots {
			h.Lazy.CatalogueSubtree(root.StorageID, root.Dir)
		}
	}
	frame, err := json.Marshal(map[string]any{"type": "watching", "roots": accepted, "errors": errs})
	if err != nil {
		return
	}
	select {
	case client.Send <- frame:
	default:
	}
}

// handleSubscribe resolves the requested path to a (storage, dir), RBAC-checks
// the user may READ it, and joins the corresponding room. On denial it sends an
// error frame and leaves the connection open so the client can try elsewhere.
func (h *WS) handleSubscribe(ctx context.Context, client *realtime.Client, rawPath string) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	storageID, cleanDir, reason := h.resolveRoom(cctx, client, rawPath)
	if reason != "" {
		h.sendError(client, rawPath, reason)
		return
	}
	// Echo the client's OWN path (rawPath), not the absolute one, so its frame
	// path-matching lines up; the room itself is keyed by the absolute cleanDir.
	h.Hub.Subscribe(client, storageID, cleanDir, rawPath)
}

// resolveRoom is the one authorisation path for every kind of subscription —
// a room (subscribe) and a recursive watch alike: it resolves the requested
// folder, applies the ticket's confinement and checks RBAC ≥viewer. A non-empty
// reason ("not_found" / "forbidden") means refused.
//
// ⚠ One function on purpose. The watch is the newer door onto the same
// change stream, and two copies of this check would drift the way the ticketed
// and cookie doors once did (see the tenant note in Handle).
func (h *WS) resolveRoom(cctx context.Context, client *realtime.Client, rawPath string) (storageID int64, cleanDir, reason string) {
	// Confined (embedded) clients may spell a folder two ways. The webcomponent
	// itself is confine-AWARE — the backend returns storage-absolute dirnames
	// under X-Filex-Root, so it subscribes with the ABSOLUTE path
	// ("s3-test://projeler/5"): use it as-is so the room matches what mutation
	// handlers emit. Hand-rolled integrators may instead send a confine-RELATIVE
	// path ("s3-test://" for their root): only a path that does NOT already fall
	// inside the confine gets ConfineRel prepended. (v0.1.78 prepended
	// unconditionally, which shoved absolute subscribes into a doubled
	// "projeler/5/projeler/5" room — presence looked fine between embedded
	// viewers, but real changes never arrived and native viewers were invisible.)
	// Frames still echo the client's own path (Hub stamps c.path).
	resolvePath := rawPath
	if client.Confined && client.ConfineRel != "" {
		if pathHasDotDot(rawPath) {
			return 0, "", "forbidden"
		}
		_, rel := splitAdapterPath(rawPath)
		rel = strings.Trim(path.Clean("/"+rel), "/")
		if rel != client.ConfineRel && !strings.HasPrefix(rel, client.ConfineRel+"/") {
			resolvePath = client.ConfineAdapter + "://" + path.Join(client.ConfineRel, rel)
		}
	}

	storageID, storageName, rel, cleanDir, ok := h.resolveSubscribe(cctx, resolvePath)
	if !ok {
		return 0, "", "not_found"
	}
	// Ticket confinement: a confined (embedded) client may only watch rooms
	// within its ticket's root — a hard boundary on top of RBAC.
	if !client.AllowsPath(storageName, strings.Trim(cleanDir, "/")) {
		return 0, "", "forbidden"
	}
	// RBAC: viewing a folder's live feed requires ≥viewer on it. A nil resolver
	// (ACL unwired, e.g. tests) allows. This is the security boundary — a user
	// can only subscribe to folders they may read.
	if !aclAllowName(cctx, h.ACL, h.Store, storageName, rel, acl.LevelViewer) {
		return 0, "", "forbidden"
	}
	return storageID, cleanDir, ""
}

// resolveSubscribe maps "<adapter>://<dir>" (or a bare dir against the first
// storage) to (storageID, storageName, trimmedRel, cleanDir). It does NOT
// require the folder to be indexed — an empty/uncached folder still has a room.
func (h *WS) resolveSubscribe(ctx context.Context, rawPath string) (storageID int64, storageName, rel, cleanDir string, ok bool) {
	adapter, rel := splitAdapterPath(rawPath)
	storages, err := h.Store.ListEnabledStorages(ctx)
	if err != nil || len(storages) == 0 {
		return 0, "", "", "", false
	}
	if adapter == "" {
		adapter = storages[0].Name
	}
	var st *model.Storage
	for _, s := range storages {
		if s.Name == adapter {
			st = s
			break
		}
	}
	if st == nil {
		return 0, "", "", "", false
	}
	if pathHasDotDot(rel) {
		return 0, "", "", "", false
	}
	cleanDir = normalizeDBPath(rel)
	return st.ID, st.Name, rel, cleanDir, true
}

// sendError enqueues a non-fatal error frame for the client.
func (h *WS) sendError(client *realtime.Client, path, reason string) {
	frame, err := json.Marshal(map[string]string{"type": "error", "path": path, "error": reason})
	if err != nil {
		return
	}
	select {
	case client.Send <- frame:
	default:
	}
}

// sanitizePresenceName cleans a proxy-supplied presence display name: control
// characters stripped, whitespace collapsed, capped at 48 runes. HTTP header
// values are latin-1 territory, so proxies send non-ASCII names (Ayşe, Zoë)
// RFC 2047-encoded (`=?utf-8?B?...?=`) — decode that first; plain values pass
// through untouched.
func sanitizePresenceName(v string) string {
	if dec, err := new(mime.WordDecoder).DecodeHeader(v); err == nil {
		v = dec
	}
	v = strings.Join(strings.Fields(v), " ")
	v = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v)
	if runes := []rune(v); len(runes) > 48 {
		v = string(runes[:48])
	}
	return strings.TrimSpace(v)
}

// sanitizePresenceAvatar cleans a proxy-supplied presence picture for an end
// user the host re-identified. Same three shapes the profile accepts, same
// cap — a header is the least trustworthy input we have, and the value is
// broadcast to everyone in the room.
func sanitizePresenceAvatar(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || validateImageRef("presence avatar", v, avatarMaxBytes) != nil {
		return ""
	}
	return v
}

// sanitizePresenceKey restricts a proxy-supplied presence key to a safe
// identifier alphabet, capped at 64 bytes. Anything else is dropped entirely
// (a malformed key must not silently merge distinct users).
func sanitizePresenceKey(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 64 {
		return ""
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.' || r == ':':
		default:
			return ""
		}
	}
	return v
}

// wsClientLabel shortens an API token's label down to the client NAME, for the
// parenthesised half of a presence entry.
//
// Labels are minted for the server's token screen, where detail is the point —
// the desktop app asks for "filex desktop — Win32" so its owner can tell two
// registrations apart. Next to a folder that detail is noise, so everything
// from the first dash separator on is dropped. Capped like every other presence
// string, because the label is user-supplied.
//
// Since 0.50 the desktop app writes "filex desktop - Win32"; the ones before
// it wrote an em dash, and their tokens live on. The long dashes are built
// from their code points: characters to recognise, not text to show (the
// no-long-dash check reads every Go string).
func wsClientLabel(label string) string {
	s := strings.Join(strings.Fields(label), " ")
	em, en := string(rune(0x2014)), string(rune(0x2013))
	for _, sep := range []string{" " + em + " ", " " + en + " ", " - ", em, en} {
		if i := strings.Index(s, sep); i > 0 {
			s = s[:i]
			break
		}
	}
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > 32 {
		s = strings.TrimSpace(string(runes[:32]))
	}
	return s
}

// wsDisplayName is the name the presence strip shows for a person: the one
// every screen names them by (model.PersonLabel — display name, else
// username, else e-mail). It had a rule of its own (display name, else the
// e-mail's local part), so a co-viewer read "admin" beside an Owner column
// that said "admin2" (QA, 2026-09-21). "user" only for an account with none.
func wsDisplayName(u *model.User) string {
	if n := u.Label(); n != "" {
		return n
	}
	return "user"
}

// presenceOf is who a request's connection is, as presence and editing
// together show it: the display name, the picture, and the key that tells
// apart two end users behind one shared proxy token (empty for a native
// session). ONE function for the realtime ticket and the co-editing relay
// (handlers/coedit.go), so the two never disagree on who somebody is.
func presenceOf(r *http.Request, user *model.User) (name, avatar, presenceKey string) {
	name = wsDisplayName(user)
	// ⭐ The picture follows the ACCOUNT, not the client: a session, the
	// desktop app and every API key minted under the same user all resolve to
	// the same avatar, so setting it once in the profile puts the same face on
	// every filex surface that account opens.
	avatar = user.AvatarURL
	presenceKey = ""
	if tok := auth.TokenFrom(r.Context()); tok != nil {
		uname := auth.TokenUserFrom(r.Context())
		if uname == "" {
			uname = tok.DefaultUsername()
		}
		// The parenthesised half of a presence entry: WHICH consumer of the token
		// this connection is.
		qualifier := uname
		// ⚠ A token with NO username allow-list is not a shared proxy — it is one
		// person's own client (the desktop app, a CLI, a personal script), and
		// that person is the account owner, so their real name is neither
		// misleading nor unavailable. DefaultUsername() falls back to the token's
		// LABEL for such tokens, so replacing the name with it put
		// "filex desktop — Win32" in the presence bar of the owner's OWN folder.
		// Their name leads and the client goes in parentheses instead —
		// "Ada (filex desktop)", the same shape the proxy branch produces.
		//
		// sharedProxy: the token is a host proxy's, serving many end users
		// under one account (a username allow-list) — the one identity type
		// that has somebody else to name. Only its X-Filex-Presence-* stamp is
		// read: a personal token (the desktop app, a CLI, a script) IS its
		// owner, and a stamp from it would put another person's name and face
		// on the owner's own connection.
		sharedProxy := len(tok.UsernameList()) > 0
		if !sharedProxy {
			qualifier = wsClientLabel(tok.Label)
			if qualifier != "" {
				name += " (" + qualifier + ")"
			}
		} else if uname != "" {
			// A shared proxy token is not a person: the entry says "work", so
			// the account owner's face would be a lie on somebody else's row.
			name = uname
			avatar = ""
		}
		if v := sanitizePresenceName(r.Header.Get("X-Filex-Presence-Name")); sharedProxy && v != "" {
			if qualifier != "" {
				name = v + " (" + qualifier + ")"
			} else {
				name = v
			}
			// ⚠ A trusted proxy just told us this connection is a DIFFERENT
			// human from the account holder. Their own picture is the only one
			// that may be drawn here — the header below, when the host sends
			// one — never the token owner's.
			avatar = sanitizePresenceAvatar(r.Header.Get("X-Filex-Presence-Avatar"))
		}
		if sharedProxy {
			presenceKey = sanitizePresenceKey(r.Header.Get("X-Filex-Presence-Key"))
		}
		if presenceKey == "" {
			// Default token connections to their own (token, username) identity:
			// without this a keyless token viewer collides with the token
			// OWNER's cookie session (same user id) — self-exclusion would hide
			// it and the merged entry's name would be nondeterministic. The
			// username is part of the key so "work" and "fishapp" viewers of one
			// token stay distinct people.
			presenceKey = "tok-" + strconv.FormatInt(tok.ID, 10)
			if uname != "" {
				presenceKey += "-" + uname
			}
		}
	}
	return name, avatar, presenceKey
}
