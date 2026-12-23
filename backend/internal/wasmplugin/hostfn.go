package wasmplugin

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	extism "github.com/extism/go-sdk"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Host functions ─────────────────────────────────────────────────────
//
// Every function the guest can import lives in the `extism:host/user`
// namespace and follows one convention: one Extism memory pointer in (a JSON
// document, or a framed byte block for the two chunk functions), one pointer
// out (JSON, or a framed block). A failure is returned IN BAND as
// {"error":{"code","message"}} — never as a trap — so a plugin can tell
// "permission denied" from "file not found" and say something useful.
//
// Each function is wrapped by withScope(perm): it refuses without a call
// scope on the context (a describe call has none) and without the named
// permission in the plugin's GRANT — the list the admin approved at install,
// not whatever the manifest says today.
//
// Framed byte blocks (file_read result, file_write input):
//
//	file_read  in : {"handle":N,"max":M}           out: [status u8][bytes…]  status 0=data 1=eof 2=error(json follows)
//	file_write in : [handle u64 LE][bytes…]        out: {"written":N} | {"error":…}

const hostNamespace = "extism:host/user"

// hostFunctions builds the per-plugin function table. It is the same table
// for every plugin; the scope on the context is what differs per call.
func hostFunctions() []HostFunc {
	fns := []HostFunc{
		// ⚠ file_open / file_read / file_close check `files:read` THEMSELVES
		// (needRead): an asset_fetch download is the app's own file and is
		// read through the same calls without that permission.
		jsonFn("file_open", "", hfFileOpen),
		rawFn("file_read", "", hfFileRead),
		jsonFn("file_create", PermFilesWrite, hfFileCreate),
		rawFn("file_write", PermFilesWrite, hfFileWrite),
		jsonFn("file_close", "", hfFileClose),
		jsonFn("job_progress", "", hfJobProgress),
		jsonFn("settings_get", PermSettings, hfSettingsGet),
		jsonFn("state_get", PermState, hfStateGet),
		jsonFn("state_set", PermState, hfStateSet),
		jsonFn("state_list", PermState, hfStateList),
		jsonFn("file_lock", PermFilesLock, hfFileLock),
		jsonFn("file_unlock", PermFilesLock, hfFileUnlock),
		jsonFn("engine_available", "", hfEngineAvailable),
		jsonFn("engine_run", "", hfEngineRun),
		jsonFn("users_lookup", PermUsersLookup, hfUsersLookup),
		jsonFn("notify_send", PermNotifySend, hfNotifySend),
		jsonFn("mail_send", PermMailSend, hfMailSend),
		jsonFn("http_request", "", hfHTTPRequest),
		jsonFn("asset_fetch", "", hfAssetFetch),
		// share_* is the name from v3 on: an app's public page IS a share,
		// so it carries the share machinery (one revoke list, one expiry
		// policy, one PIN implementation). public_page_* stays registered
		// because modules built against v1/v2 import it by that name.
		jsonFn("share_create", PermPublicPages, hfShareCreate),
		jsonFn("share_revoke", PermPublicPages, hfShareRevoke),
		jsonFn("share_state", PermPublicPages, hfShareState),
		jsonFn("share_pin", PermPublicPages, hfSharePIN),
		jsonFn("public_page_create", PermPublicPages, hfShareCreate),
		jsonFn("public_page_revoke", PermPublicPages, hfShareRevoke),
		jsonFn("public_page_state", PermPublicPages, hfShareState),
		jsonFn("host_sign_info", PermSign, hfSignInfo),
		jsonFn("cert_issue", PermSign, hfCertIssue),
		jsonFn("host_sign", PermSign, hfHostSign),
		jsonFn("key_destroy", PermSign, hfKeyDestroy),
		// The app's own data and the shortener's one question (data.go).
		jsonFn("data_get", PermData, hfDataGet),
		jsonFn("data_put", PermData, hfDataPut),
		jsonFn("data_delete", PermData, hfDataDelete),
		jsonFn("data_list", PermData, hfDataList),
		jsonFn("data_incr", PermData, hfDataIncr),
		jsonFn("link_live", PermLinkShortener, hfLinkLive),
		// Streaming media (media.go). file_read_at checks `files:read`
		// itself, like file_read: a thumbnail's input and an asset are read
		// without it.
		jsonFn("media_capabilities", PermMediaStream, hfMediaCapabilities),
		jsonFn("media_probe", PermMediaStream, hfMediaProbe),
		jsonFn("media_stream_open", PermMediaStream, hfMediaStreamOpen),
		jsonFn("media_stream_state", PermMediaStream, hfMediaStreamState),
		jsonFn("media_stream_close", PermMediaStream, hfMediaStreamClose),
		rawFn("file_read_at", "", hfFileReadAt),
		// How folders look (folder_looks.go, GitHub #157).
		jsonFn("folder_look_get", PermFoldersLook, hfFolderLookGet),
		jsonFn("folder_look_set", PermFoldersLook, hfFolderLookSet),
	}
	return fns
}

type jsonHandler func(ctx context.Context, s *Scope, in json.RawMessage) (any, error)
type rawHandler func(ctx context.Context, s *Scope, in []byte) ([]byte, error)

// jsonFn wraps a JSON-in/JSON-out handler.
func jsonFn(name string, perm Permission, h jsonHandler) HostFunc {
	fn := extism.NewHostFunctionWithStack(name,
		func(ctx context.Context, p *extism.CurrentPlugin, stack []uint64) {
			in, err := p.ReadBytes(stack[0])
			if err != nil {
				stack[0] = writeJSON(p, errEnvelope(hostErr(wire.ErrInvalid, "unreadable input")))
				return
			}
			s := scopeFrom(ctx)
			if s == nil {
				stack[0] = writeJSON(p, errEnvelope(hostErr(wire.ErrPermissionDenied, "no call scope")))
				return
			}
			if s.thumb && !thumbHostFns[name] {
				stack[0] = writeJSON(p, errEnvelope(hostErr(wire.ErrPermissionDenied, thumbDenied)))
				return
			}
			if s.route && !routeHostFns[name] {
				stack[0] = writeJSON(p, errEnvelope(hostErr(wire.ErrPermissionDenied, routeDenied)))
				return
			}
			if s.share != nil && !shareHostFns[name] {
				stack[0] = writeJSON(p, errEnvelope(hostErr(wire.ErrPermissionDenied, shareDenied)))
				return
			}
			if perm != "" && !s.plugin.Grants.Has(perm) {
				stack[0] = writeJSON(p, errEnvelope(hostErr(wire.ErrPermissionDenied, "plugin was not granted "+string(perm))))
				return
			}
			out, err := h(ctx, s, in)
			if err != nil {
				stack[0] = writeJSON(p, errEnvelope(guestError(err, s.share != nil)))
				return
			}
			// The host's own times in the answer (a lock's end, a link's
			// expiry) on the apps' clock - the real one unless FILEX_APP_CLOCK
			// moved it (appclock.go).
			stack[0] = writeJSON(p, s.reg.appClock().reply(out))
		},
		[]extism.ValueType{extism.ValueTypePTR}, []extism.ValueType{extism.ValueTypePTR})
	fn.SetNamespace(hostNamespace)
	return fn
}

// rawFn wraps a framed-bytes handler.
func rawFn(name string, perm Permission, h rawHandler) HostFunc {
	fn := extism.NewHostFunctionWithStack(name,
		func(ctx context.Context, p *extism.CurrentPlugin, stack []uint64) {
			in, err := p.ReadBytes(stack[0])
			if err != nil {
				stack[0] = writeFrame(p, 2, errJSON(hostErr(wire.ErrInvalid, "unreadable input")))
				return
			}
			s := scopeFrom(ctx)
			if s == nil {
				stack[0] = writeFrame(p, 2, errJSON(hostErr(wire.ErrPermissionDenied, "no call scope")))
				return
			}
			if s.thumb && !thumbHostFns[name] {
				stack[0] = writeFrame(p, 2, errJSON(hostErr(wire.ErrPermissionDenied, thumbDenied)))
				return
			}
			if s.route && !routeHostFns[name] {
				stack[0] = writeFrame(p, 2, errJSON(hostErr(wire.ErrPermissionDenied, routeDenied)))
				return
			}
			if s.share != nil && !shareHostFns[name] {
				stack[0] = writeFrame(p, 2, errJSON(hostErr(wire.ErrPermissionDenied, shareDenied)))
				return
			}
			if perm != "" && !s.plugin.Grants.Has(perm) {
				stack[0] = writeFrame(p, 2, errJSON(hostErr(wire.ErrPermissionDenied, "plugin was not granted "+string(perm))))
				return
			}
			out, err := h(ctx, s, in)
			if err != nil {
				stack[0] = writeFrame(p, 2, errJSON(guestError(err, s.share != nil)))
				return
			}
			off, werr := p.WriteBytes(out)
			if werr != nil {
				stack[0] = 0
				return
			}
			stack[0] = off
		},
		[]extism.ValueType{extism.ValueTypePTR}, []extism.ValueType{extism.ValueTypePTR})
	fn.SetNamespace(hostNamespace)
	return fn
}

func writeJSON(p *extism.CurrentPlugin, v any) uint64 {
	b, err := json.Marshal(v)
	if err != nil {
		b = errJSON(hostErr(wire.ErrInternal, "marshal"))
	}
	off, err := p.WriteBytes(b)
	if err != nil {
		return 0
	}
	return off
}

func writeFrame(p *extism.CurrentPlugin, status byte, body []byte) uint64 {
	out := make([]byte, 1+len(body))
	out[0] = status
	copy(out[1:], body)
	off, err := p.WriteBytes(out)
	if err != nil {
		return 0
	}
	return off
}

// guestError is a host function's failure as the app is told it, with the
// server's own absolute paths taken out ("<server path>" in their place):
// where a storage, the spool or a temporary file lives is the server's. An
// operating system error ("open /srv/…: permission denied") is answered
// `internal` or `unavailable`, and those are scrubbed in every scope; on a
// share link every message is, since the app may relay it to a visitor
// nobody signed in. The words of a refusal (`invalid`, `not_found`,
// `permission_denied`) name what the app asked for and stay as they are.
func guestError(err error, share bool) error {
	he := asHostError(err)
	switch {
	case share:
	case he.Code == wire.ErrInvalid, he.Code == wire.ErrNotFound, he.Code == wire.ErrPermissionDenied:
		return he
	}
	msg := scrubServerPaths(he.Message)
	if msg == he.Message {
		return he
	}
	return &hostError{Code: he.Code, Message: msg}
}

// serverPathRe is an absolute path of two segments or more - `/a/b`, `C:\a\b`
// - at the start of a message or after a space, a quote, a bracket or `=`.
// A ref (`main://docs/a.txt`) and a URL start after `:` and are not one.
var serverPathRe = regexp.MustCompile(`(^|[\s"'(\[=])((?:[A-Za-z]:)?[\\/](?:[^\s"'<>|*?:;,()\[\]\\/]+[\\/])+[^\s"'<>|*?:;,()\[\]\\/]*)`)

// scrubServerPaths replaces every absolute path in text with <server path>.
func scrubServerPaths(text string) string {
	return serverPathRe.ReplaceAllString(text, "${1}<server path>")
}

func errEnvelope(err error) map[string]any {
	he := asHostError(err)
	return map[string]any{"error": wire.HostError{Code: he.Code, Message: he.Message}}
}

func errJSON(err error) []byte {
	b, _ := json.Marshal(errEnvelope(err))
	return b
}

// ── files ──────────────────────────────────────────────────────────────

func hfFileOpen(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	// An asset is the app's own file; a thumbnail call's input is the one
	// file it was handed to draw (thumbnails.go): neither needs files:read.
	if f, ok := s.file(req.Ref); !ok || !(f.Asset || s.thumb) {
		if err := needRead(s); err != nil {
			return nil, err
		}
	}
	h, size, err := s.openRead(ctx, req.Ref)
	if err != nil {
		return nil, err
	}
	return map[string]any{"handle": h, "size": size}, nil
}

// needRead is the `files:read` check file_open used to get from its table
// entry. A handle can only be one file_open returned, so read and close are
// checked against the file the handle was opened on.
func needRead(s *Scope) error {
	if !s.plugin.Grants.Has(PermFilesRead) {
		return hostErr(wire.ErrPermissionDenied, "plugin was not granted "+string(PermFilesRead))
	}
	return nil
}

// handleIsAsset reports whether a handle reads an asset_fetch download.
func (s *Scope) handleIsAsset(id uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.handles[id]
	return h != nil && h.f != nil && h.f.Asset
}

func hfFileRead(_ context.Context, s *Scope, in []byte) ([]byte, error) {
	var req struct {
		Handle uint64 `json:"handle"`
		Max    int    `json:"max"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if !s.thumb && !s.handleIsAsset(req.Handle) {
		if err := needRead(s); err != nil {
			return nil, err
		}
	}
	b, eof, err := s.read(req.Handle, req.Max)
	if err != nil {
		return nil, err
	}
	if eof {
		return []byte{1}, nil
	}
	out := make([]byte, 1+len(b))
	out[0] = 0
	copy(out[1:], b)
	return out, nil
}

func hfFileCreate(_ context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	h, ref, err := s.create(req.Name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"handle": h, "ref": ref}, nil
}

func hfFileWrite(_ context.Context, s *Scope, in []byte) ([]byte, error) {
	if len(in) < 8 {
		return nil, hostErr(wire.ErrInvalid, "short frame")
	}
	h := binary.LittleEndian.Uint64(in[:8])
	body := in[8:]
	if len(body) > maxChunk {
		return nil, hostErr(wire.ErrTooLarge, "chunk over 1 MiB")
	}
	if err := s.write(h, body); err != nil {
		return nil, err
	}
	return []byte(fmt.Sprintf(`{"written":%d}`, len(body))), nil
}

func hfFileClose(_ context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Handle uint64 `json:"handle"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if err := s.closeHandle(req.Handle); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// ── progress ───────────────────────────────────────────────────────────

func hfJobProgress(_ context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Done    int64  `json:"done"`
		Total   int64  `json:"total"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	s.mu.Lock()
	fn := s.progress
	s.mu.Unlock()
	if fn != nil {
		fn(req.Done, req.Total, clip(strings.TrimSpace(req.Message), 200))
	}
	return map[string]any{"ok": true}, nil
}

// ── settings ───────────────────────────────────────────────────────────

func hfSettingsGet(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	tenants, err := s.callTenants(ctx)
	if err != nil {
		return nil, hostErr(wire.ErrUnavailable, "settings: "+err.Error())
	}
	vals, err := s.reg.openSettings(ctx, s.plugin, settingsTenant(tenants))
	if err != nil {
		return nil, hostErr(wire.ErrUnavailable, "settings: "+err.Error())
	}
	v, ok := vals[req.Key]
	return map[string]any{"value": v, "found": ok}, nil
}

// ── per-file state ─────────────────────────────────────────────────────
//
// A record names its file by the file's PATH (stateKeyRel), and goes where the
// file goes (task #425, db app_state_move_sql.go): a rename or a move inside
// one storage or to another rewrites it, a delete into the trash carries it to
// the trash key and the restore brings it back, a delete for good removes it.
// So a new file made under a name another one left never answers with that
// one's records.

func stateKey(s *Scope, ref string) (string, error) {
	h, _, err := stateKeyRel(s, ref)
	return h, err
}

// stateKeyRel is stateKey plus the path it hashed, which a write stores so
// a listing can name the file later.
func stateKeyRel(s *Scope, ref string) (string, string, error) {
	f, ok := s.file(ref)
	if !ok || f.Rel == "" {
		return "", "", hostErr(wire.ErrNotFound, "state is kept per storage file; ref is not one")
	}
	rel := strings.TrimPrefix(f.Rel, "/")
	return pathkey.Hash(s.storageID, "/"+rel), rel, nil
}

func hfStateGet(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Ref string `json:"ref"`
		Key string `json:"key"`
	}
	if err := json.Unmarshal(in, &req); err != nil || req.Key == "" {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	ph, err := stateKey(s, req.Ref)
	if err != nil {
		return nil, err
	}
	v, found, err := s.reg.opts.Store.GetAppPluginState(ctx, s.plugin.Row.ID, s.storageID, ph, req.Key)
	if err != nil {
		return nil, hostErr(wire.ErrUnavailable, "state: "+err.Error())
	}
	return map[string]any{"value": v, "found": found}, nil
}

func hfStateSet(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Ref   string  `json:"ref"`
		Key   string  `json:"key"`
		Value *string `json:"value"`
	}
	if err := json.Unmarshal(in, &req); err != nil || req.Key == "" {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if !s.writable && s.page == nil {
		return nil, hostErr(wire.ErrPermissionDenied, "this call may not write state")
	}
	// `@me` is how a listing SHOWS a personal key to its person
	// (wire.PersonalState); a key stored under that name would be shown to
	// everybody as theirs.
	if strings.HasSuffix(req.Key, wire.PersonalStateSuffix) {
		return nil, hostErr(wire.ErrInvalid, "a personal key is written as <key>@<user id> (wire.PersonalState), never @me")
	}
	ph, rel, err := stateKeyRel(s, req.Ref)
	if err != nil {
		return nil, err
	}
	if req.Value == nil {
		if err := s.reg.opts.Store.DeleteAppPluginState(ctx, s.plugin.Row.ID, s.storageID, ph, req.Key); err != nil {
			return nil, hostErr(wire.ErrUnavailable, "state: "+err.Error())
		}
		return map[string]any{"ok": true}, nil
	}
	if len(*req.Value) > maxStateBytes {
		return nil, hostErr(wire.ErrTooLarge, "state value over 64 KiB")
	}
	if err := s.reg.opts.Store.SetAppPluginState(ctx, s.plugin.Row.ID, s.storageID, ph, rel, req.Key, *req.Value); err != nil {
		return nil, hostErr(wire.ErrUnavailable, "state: "+err.Error())
	}
	return map[string]any{"ok": true}, nil
}

const maxStateBytes = 64 << 10

// state_list answers "which files do I keep this key on?" — the plugin's own
// state joined back to the files it belongs to.
//
// It exists because a home screen cannot be written without it: an app that
// records "this document is waiting for a signature" on each file had no way
// to find those files again, so its own list was empty until somebody
// navigated to one. A deleted file drops out by itself (the join is to live
// node rows; a record in the trash is skipped here, for an item the catalogue
// had no row for), the answer is this plugin's state and nothing else, and every
// row is filtered through the ASKING PERSON's permission — a listing is not
// a way around the ACL — and through the root of a `root:` token the call was
// made with (mayList).
const maxStateListLimit = 500

func hfStateList(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Key   string `json:"key"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if req.Limit <= 0 || req.Limit > maxStateListLimit {
		req.Limit = 100
	}
	// ⚠ The limit is how many files the caller is TOLD about, so it is counted
	// after mayList narrows the rows: the store is read a page at a time, in
	// its one fixed order, until that many have passed or the rows run out.
	// Read with the limit itself, a caller whose files sorted after the ones
	// it may not see was told about none of them (0.52.0). stateListScanRows
	// bounds the reading, so a narrow caller in a large store costs at most
	// that many rows.
	key := strings.TrimSpace(req.Key)
	items := make([]map[string]any, 0, req.Limit)
	for offset := 0; len(items) < req.Limit && offset < stateListScanRows; {
		rows, err := s.reg.opts.Store.ListAppPluginStateFiles(ctx, s.plugin.Row.ID, key, stateListPage, offset)
		if err != nil {
			return nil, hostErr(wire.ErrUnavailable, "state: "+err.Error())
		}
		for _, f := range rows {
			rel := strings.TrimPrefix(f.Path, "/")
			// A record in the trash went there with its item (task #425);
			// with no catalogue row to say it is deleted, the join keeps it.
			if syspath.InTrash(rel) {
				continue
			}
			if !s.mayList(ctx, f.StorageID, f.StorageName, rel) {
				continue
			}
			items = append(items, map[string]any{
				"path":  f.StorageName + "://" + rel,
				"name":  f.Name,
				"key":   f.Key,
				"value": f.Value,
			})
			if len(items) == req.Limit {
				break
			}
		}
		if len(rows) < stateListPage {
			break
		}
		offset += len(rows)
	}
	return map[string]any{"items": items}, nil
}

// stateListPage is how many state rows state_list reads at a time, and
// stateListScanRows how many it reads at most for one call.
const (
	stateListPage     = maxStateListLimit
	stateListScanRows = 10 * stateListPage
)

// mayList answers whether this call may be told about a state row's file.
//
// A PERSON's listing is narrowed by that person's ACL: an app may keep state
// on a document the asker was never given, and a listing is not a way around
// the ACL. That is the rule, and it is unchanged.
//
// ⚠⚠ The hourly WAKE-UP has no person — the host started it on its own clock
// — so there is no ACL to narrow it BY, and running it through one anyway
// answers "nobody may see anything": acl.CanSee refuses a nil user, which is
// the right answer to "may this stranger?" and the wrong answer to "may the
// app read its own bookkeeping?". So a system call lists the app's own rows,
// which are the app's, and nothing else: the rows are already filtered to
// THIS plugin by ListAppPluginStateFiles.
//
// ⚠ Deliberately keyed on the system MARKER and never on "the actor is nil".
// A public page call is actor-less too, and that one is a visitor who found a
// link — for them the nil-user refusal is exactly right, and they keep it.
//
// ⚠⚠ A call made with a `root:` token is told only about rows inside that
// root, before any of the above: the person behind a project's token may
// well see the whole storage (the documented embed binds one service account
// to many project tokens), and the token may not (filex #154).
func (s *Scope) mayList(ctx context.Context, storageID int64, storageName, rel string) bool {
	if !s.inRoot(storageName, rel) {
		return false
	}
	if s.system {
		// The files of a tenant the app is off for are not told to its
		// wake-up: it would remind, mail and schedule for a tenant that
		// switched it off.
		return !s.waking || !s.offOnStorage(ctx, storageID)
	}
	return s.reg.visible == nil || s.reg.visible(ctx, s.actor, storageID, rel)
}

// ── file_lock / file_unlock ─────────────────────────────────────────────
//
// A lock freezes one storage file for everyone — administrators included —
// until the plugin lifts it or ttl_days pass: the ACL caps every caller at
// viewer on that path and folder moves/renames/deletes that would carry it
// along are refused with 423. The plugin's own outputs still land: the ops
// worker writes through the sink, and a job of the LOCKING plugin passes the
// submit-time ACL as if the lock were not there. Locks are taken from action
// jobs only (like state writes); a view that wants one asks for a job.

const (
	lockMaxDays     = 365
	lockDefaultDays = 30
)

// targetRel resolves the file a lock, an unlock or a notice names: a ref of
// this call, or an adapter-qualified path on the call's storage.
//
// ⚠⚠ A `path` is a string the app chose, and the scope's promise is that an
// app reaches the files it was HANDED, never ones it names (scope.go) — the
// person's ACL and a confined token's root were checked against those, not
// against whatever the app spells. So a path is accepted only when it names
// one of this call's inputs or a file this app already keeps state on (a
// file some earlier call was handed and the app recorded), and a refusal is
// one sentence whether or not the file exists.
func (s *Scope) targetRel(ctx context.Context, ref, qualified string) (string, error) {
	rel, byPath, err := s.targetRelRaw(ref, qualified)
	if err != nil || !byPath {
		return rel, err
	}
	if !s.handedPath(ctx, rel) {
		return "", errPathNotHanded
	}
	return rel, nil
}

// errPathNotHanded is the one answer for a path the call may not name —
// whether or not the file exists, whether or not somebody locked it.
var errPathNotHanded = hostErr(wire.ErrPermissionDenied, "path is not a file this call was handed: name an input by ref, or a file this app keeps state on")

// handedPath reports whether rel is one of this call's inputs or a file this
// app keeps state on (on the call's storage) - inside the root of a `root:`
// token the call was made with. The app keeps state on files all over the
// storage, handed to it by people with no root; a token's job may name only
// those in its own folder (filex #154).
func (s *Scope) handedPath(ctx context.Context, rel string) bool {
	if !s.inOwnRoot(rel) {
		return false
	}
	return s.hasInput(rel) || s.reg.keepsStateOn(ctx, s.plugin, s.storageID, rel)
}

// keepsStateOn reports whether app p keeps any state key on the file. A
// record in the trash (task #425: it went there with its item) is not a file
// the app may name.
func (r *Registry) keepsStateOn(ctx context.Context, p *Installed, storageID int64, rel string) bool {
	if p == nil || p.Row == nil || storageID <= 0 || syspath.InTrash(rel) {
		return false
	}
	h := pathkey.Hash(storageID, "/"+strings.Trim(rel, "/"))
	keys, err := r.opts.Store.ListAppPluginStateKeys(ctx, storageID, []string{h})
	if err != nil {
		return false
	}
	for _, k := range keys[h] {
		if strings.HasPrefix(k, p.Row.Name+":") {
			return true
		}
	}
	return false
}

// targetRelRaw is targetRel without the confinement: the path it names and
// whether it came from `path` rather than a ref.
func (s *Scope) targetRelRaw(ref, qualified string) (string, bool, error) {
	if ref != "" {
		f, ok := s.file(ref)
		if !ok || f.Rel == "" {
			return "", false, hostErr(wire.ErrNotFound, "ref is not a storage file")
		}
		return strings.TrimPrefix(f.Rel, "/"), false, nil
	}
	rel, err := s.pathRel(qualified)
	return rel, err == nil, err
}

// pathRel reads an adapter-qualified (or bare) path on the call's storage.
func (s *Scope) pathRel(qualified string) (string, error) {
	qualified = strings.TrimSpace(qualified)
	if qualified == "" {
		return "", hostErr(wire.ErrInvalid, "ref or path is required")
	}
	if i := strings.Index(qualified, "://"); i >= 0 {
		if s.storageName == "" || qualified[:i] != s.storageName {
			return "", hostErr(wire.ErrPermissionDenied, "path is on another storage than this call")
		}
		qualified = qualified[i+3:]
	}
	rel := strings.Trim(cleanRel(qualified), "/")
	if rel == "" || rel == "." {
		return "", hostErr(wire.ErrInvalid, "path names the storage root")
	}
	return rel, nil
}

func cleanRel(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	out := make([]string, 0, 8)
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "", ".":
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, seg)
		}
	}
	return strings.Join(out, "/")
}

func hfFileLock(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Ref     string `json:"ref"`
		Path    string `json:"path"`
		TTLDays int    `json:"ttl_days"`
		Reason  string `json:"reason"`
		// ReasonKey names one of the manifest's `messages`, so filex can say
		// the reason in each reader's language (LockReason); ReasonArgs fill
		// its {placeholders}.
		ReasonKey  string            `json:"reason_key"`
		ReasonArgs map[string]string `json:"reason_args"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if !s.writable {
		return nil, hostErr(wire.ErrPermissionDenied, "locks are taken from action jobs only")
	}
	if req.ReasonKey != "" {
		stored, err := lockMessage(s.plugin, req.ReasonKey, req.ReasonArgs)
		if err != nil {
			return nil, err
		}
		req.Reason = stored
	}
	if req.TTLDays < lockUntilLifted || req.TTLDays > lockMaxDays {
		return nil, hostErr(wire.ErrInvalid, fmt.Sprintf("ttl_days must be %d (until lifted) or 0..%d", lockUntilLifted, lockMaxDays))
	}
	// A lock on one of this job's OWN outputs is promised, like a share of
	// one (public_promised.go): the file has no path yet, and the lock is
	// taken the moment runJob commits it — or never, if the job fails.
	//
	// ⚠⚠ Why (2026-09-22, the owner): "lock the signed file when every
	// signature is in". The signed document is the job's output — a new file
	// beside the original — and a lock taken after the job ended would be a
	// second job, with a window in between where anybody could change it.
	if req.Ref != "" {
		if f, ok := s.file(req.Ref); ok && f.Output && f.Rel == "" {
			l := &model.AppPluginLock{StorageID: s.storageID, PluginID: s.plugin.Row.ID, PluginName: s.plugin.Row.Name,
				Reason: clip(strings.TrimSpace(req.Reason), 190), Until: lockUntil(req.TTLDays)}
			if s.actor != nil && s.actor.ID > 0 {
				id := s.actor.ID
				l.CreatedBy = &id
			}
			s.promiseLock(req.Ref, l)
			s.plugin.log("info", "lock promised for "+req.Ref+", taken when the job writes it")
			return map[string]any{"ok": true, "until": l.Until, "promised": true}, nil
		}
	}
	rel, err := s.targetRel(ctx, req.Ref, req.Path)
	if err != nil {
		return nil, err
	}
	// ⚠⚠ A lock freezes the file for EVERYONE, owner and administrators
	// included, and makes every folder above it immovable — a write in all
	// but name, so the person must hold editor on it (this app's own lock
	// waived), whatever ACL the job was submitted under. A job with nobody
	// behind it (the wake-up's) may lock only the files it was handed, which
	// the scheduler binds to the app's own state.
	if !s.mayFreeze(ctx, rel) {
		return nil, hostErr(wire.ErrPermissionDenied, "a lock needs editor on the file for the person this job runs for: "+rel)
	}
	// Files only. A folder lock would read differently on each write door
	// (the browser upload asks the ACL about the FOLDER, the staged one about
	// the file it is creating), and half a promise is worse than none: say so
	// here instead of freezing a folder on one path and not the other.
	if s.drv != nil {
		obj, serr := s.drv.Stat(ctx, rel)
		if serr != nil {
			return nil, hostErr(wire.ErrNotFound, "lock: "+rel)
		}
		if obj.Kind == storage.KindDirectory {
			return nil, hostErr(wire.ErrInvalid, "locks are for files, not folders")
		}
	}
	ph := pathkey.Hash(s.storageID, "/"+rel)
	if cur, err := s.reg.opts.Store.GetAppPluginLock(ctx, s.storageID, ph); err == nil && cur != nil && cur.Live(time.Now()) && cur.PluginID != s.plugin.Row.ID {
		return nil, hostErr(wire.ErrBusy, "already locked by app "+cur.PluginName)
	}
	until := lockUntil(req.TTLDays)
	l := &model.AppPluginLock{
		StorageID: s.storageID, PathHash: ph, Rel: rel, PluginID: s.plugin.Row.ID, PluginName: s.plugin.Row.Name,
		Reason: clip(strings.TrimSpace(req.Reason), 190), Until: until,
	}
	if s.actor != nil && s.actor.ID > 0 {
		id := s.actor.ID
		l.CreatedBy = &id
	}
	if err := s.reg.opts.Store.PutAppPluginLock(ctx, l); err != nil {
		return nil, hostErr(wire.ErrUnavailable, "lock: "+err.Error())
	}
	s.plugin.log("info", "locked "+rel+" "+lockWords(until))
	return map[string]any{"ok": true, "until": until}, nil
}

// lockMsgPrefix marks a lock reason stored as a manifest message: the row
// keeps `msg:<key>` (and its arguments as JSON after a space), and the words
// are made from the app's manifest each time a person reads them, in that
// person's language (Registry.LockReason). The column is 190 bytes: a reason
// in every language would not fit, a key and a few arguments do.
const lockMsgPrefix = "msg:"

// lockMessage checks a message reason and gives the value to store.
func lockMessage(p *Installed, key string, args map[string]string) (string, error) {
	if _, ok := p.Manifest.Messages[key]; !ok {
		return "", hostErr(wire.ErrInvalid, "reason_key: the manifest declares no message "+key)
	}
	if len(args) > 8 {
		return "", hostErr(wire.ErrInvalid, "reason_args: at most 8")
	}
	stored := lockMsgPrefix + key
	if len(args) > 0 {
		b, _ := json.Marshal(args)
		stored += " " + string(b)
	}
	if len(stored) > 190 {
		return "", hostErr(wire.ErrTooLarge, "reason_key and reason_args take more than 190 bytes")
	}
	return stored, nil
}

// lockUntilLifted is ttl_days' "no end": the lock holds until the app lifts
// it or an administrator does (Admin → Apps → Locks, audited). An app asks
// for it when a file must stay as it is for good — the signing app's
// "lock the signed file when every signature is in".
const lockUntilLifted = -1

// lockUntil is the end of a lock asked for ttlDays: nil for until-lifted,
// the default for 0.
func lockUntil(ttlDays int) *time.Time {
	if ttlDays == lockUntilLifted {
		return nil
	}
	if ttlDays == 0 {
		ttlDays = lockDefaultDays
	}
	t := time.Now().Add(time.Duration(ttlDays) * 24 * time.Hour)
	return &t
}

func lockWords(until *time.Time) string {
	if until == nil {
		return "until it is lifted"
	}
	return "until " + until.Format(time.RFC3339)
}

func hfFileUnlock(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Ref  string `json:"ref"`
		Path string `json:"path"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if !s.writable {
		return nil, hostErr(wire.ErrPermissionDenied, "locks are lifted from action jobs only")
	}
	rel, byPath, err := s.targetRelRaw(req.Ref, req.Path)
	if err != nil {
		return nil, err
	}
	// Outside a `root:` token's root not even the app's own lock is lifted by
	// path, and it is refused before the lock is looked up: the same answer
	// whether or not there is one (filex #154).
	if byPath && !s.inOwnRoot(rel) {
		return nil, errPathNotHanded
	}
	ph := pathkey.Hash(s.storageID, "/"+rel)
	cur, err := s.reg.opts.Store.GetAppPluginLock(ctx, s.storageID, ph)
	if err != nil {
		return nil, hostErr(wire.ErrUnavailable, "lock: "+err.Error())
	}
	// An app may always lift its OWN lock by path — that tells it nothing it
	// did not know. Any other path answers exactly as targetRel would, so
	// "no lock here" and "another app's lock here" cannot be told apart.
	mine := cur != nil && cur.PluginID == s.plugin.Row.ID
	if byPath && !mine && !s.handedPath(ctx, rel) {
		return nil, errPathNotHanded
	}
	if cur == nil {
		return map[string]any{"ok": true, "was_locked": false}, nil
	}
	if !mine {
		return nil, hostErr(wire.ErrPermissionDenied, "locked by app "+cur.PluginName+", not by this one")
	}
	if err := s.reg.opts.Store.DeleteAppPluginLock(ctx, s.storageID, ph); err != nil {
		return nil, hostErr(wire.ErrUnavailable, "lock: "+err.Error())
	}
	s.plugin.log("info", "unlocked "+rel)
	return map[string]any{"ok": true, "was_locked": true}, nil
}

// ── engines ────────────────────────────────────────────────────────────

func hfEngineAvailable(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req struct {
		Engine string `json:"engine"`
	}
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	ok := s.plugin.Grants.HasEngine(req.Engine) && s.reg.engines.available(ctx, req.Engine)
	return map[string]any{"available": ok}, nil
}

func hfEngineRun(ctx context.Context, s *Scope, in json.RawMessage) (any, error) {
	var req engineRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, hostErr(wire.ErrInvalid, "bad json")
	}
	if !s.plugin.Grants.HasEngine(req.Engine) {
		return nil, hostErr(wire.ErrPermissionDenied, "plugin was not granted engines:"+req.Engine)
	}
	if !s.writable {
		return nil, hostErr(wire.ErrPermissionDenied, "engines run in action jobs only")
	}
	return s.reg.engines.run(ctx, s, &req)
}
