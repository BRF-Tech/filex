package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brf-tech/filex/backend/internal/auth"
)

// The MCP tools of the explorer's operations (ai_doors.go): copy, apps, the
// operations queue, trash, version history, archives, links. Each runs the
// same aiOps method its REST twin under /api/ai runs (routes.go), and answers
// what that route answers.

// mcpDoorOut is what a door tool answers: the HTTP status of its REST twin and
// that route's JSON answer.
//
// ⚠ Result is `any` holding a json.RawMessage, as adminOut's is: the SDK
// derives the output schema from this type and a json.RawMessage field reads
// as "null or an array", so every object answer would be refused as invalid
// output although the operation had run (ai_admin.go adminOut, 2026-10-01).
type mcpDoorOut struct {
	Status int `json:"status"`
	Result any `json:"result" jsonschema:"the tool's JSON answer, an object"`
}

// doorWordCode matches a handler's one-word error ("permission_denied",
// "not_found", "app_plugins_disabled"): that word IS its code.
var doorWordCode = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// doorErrorText is a refused door's error text, in the AI surface's form: the
// code first (`READ_ONLY: …`, `PERMISSION_DENIED: …`), as toolErr leads with
// it, then the message and the HTTP status of the REST twin. The code is the
// answer's `code`, or its `error` when that is one word.
func doorErrorText(ans doorAnswer) string {
	var m map[string]any
	if json.Unmarshal(ans.body, &m) != nil {
		return fmt.Sprintf("%s (HTTP %d)", strings.TrimSpace(string(ans.body)), ans.status)
	}
	str := func(k string) string { s, _ := m[k].(string); return s }
	code, errText, message := str("code"), str("error"), str("message")
	msg := errText
	if code == "" && doorWordCode.MatchString(errText) {
		code, msg = errText, ""
	}
	if message != "" {
		if msg != "" {
			msg += ": "
		}
		msg += message
	}
	text := strings.ToUpper(code)
	switch {
	case text == "" && msg == "":
		text = strings.TrimSpace(string(ans.body))
	case text == "":
		text = msg
	case msg != "":
		text += ": " + msg
	}
	return fmt.Sprintf("%s (HTTP %d)", text, ans.status)
}

// regDoorTool registers one door tool. A tool that changes something
// (mcpWriteTwin names its REST twin) opens the audit recorder before the
// handler runs, so what the handler says about the write lands in the ONE row
// written after it succeeds - the row its REST twin's AuditMiddleware writes.
// id names the twin route's {id} (op_cancel), nil elsewhere.
func regDoorTool[In any](srv *mcp.Server, ops *aiOps, name, desc string, call func(context.Context, In) (doorAnswer, error), id func(In) string) {
	_, writes := mcpWriteTwin[name]
	addTool(srv, name, desc,
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, mcpDoorOut, error) {
			var detail *auth.AuditDetail
			if writes {
				ctx, detail = auth.WithAuditDetail(ctx)
			}
			ans, err := call(ctx, in)
			if err != nil {
				return toolErr[mcpDoorOut](err)
			}
			body := json.RawMessage(ans.body)
			if len(ans.body) == 0 {
				body = json.RawMessage("null")
			}
			out := mcpDoorOut{Status: ans.status, Result: body}
			if ans.status >= 400 {
				return &mcp.CallToolResult{
					IsError: true,
					Content: []mcp.Content{&mcp.TextContent{Text: doorErrorText(ans)}},
				}, out, nil
			}
			if writes {
				rowID := ""
				if id != nil {
					rowID = id(in)
				}
				mcpAuditRow(ctx, ops.store, name, rowID, detail)
			}
			return nil, out, nil
		})
}

// ── inputs ───────────────────────────────────────────────────────────────────

type mcpCopyIn struct {
	Src string `json:"src" jsonschema:"what to copy, as adapter://folder/name (main://in/a.pdf)"`
	Dst string `json:"dst" jsonschema:"where the copy lands, its name included (main://out/a.pdf, not main://out); another storage is allowed"`
}

type mcpAppRunIn struct {
	Plugin string         `json:"plugin" jsonschema:"the app's name: plugin in app_actions"`
	Action string         `json:"action" jsonschema:"the action's id: id in app_actions"`
	Paths  []string       `json:"paths" jsonschema:"files the action runs on, as adapter://folder/name, all on one storage"`
	Params map[string]any `json:"params,omitempty" jsonschema:"the action's parameters. Omit it to get the action's form (surface) when it has one - its fields are what params takes; pass {} for an action without a form"`
}

type mcpConvertIn struct {
	Path   string `json:"path" jsonschema:"the file to convert, as adapter://folder/name (main://in/letter.docx)"`
	Target string `json:"target" jsonschema:"the format to make, as an extension: pdf, docx, xlsx, png, …; what is possible depends on the file"`
}

type mcpOpsListIn struct {
	Status string `json:"status,omitempty" jsonschema:"only this state: pending, running, paused, ok, partial, failed or cancelled; left out = every state"`
}

type mcpOpIDIn struct {
	ID int64 `json:"id" jsonschema:"op.id from the tool that queued it, or id in ops_list"`
}

type mcpTrashListIn struct {
	Storage string `json:"storage,omitempty" jsonschema:"only this storage's trash, by its adapter name (main); left out = every storage you can reach"`
	Limit   int    `json:"limit,omitempty" jsonschema:"entries per page: default 50, 1 to 500 (anything else = 50)"`
	Offset  int    `json:"offset,omitempty" jsonschema:"entries to skip, default 0; total says how many there are"`
}

type mcpTrashRestoreIn struct {
	NodeIDs []int64 `json:"node_ids" jsonschema:"ids of the entries to bring back: id in trash_list, at most 1000"`
}

type mcpFileIn struct {
	Path string `json:"path" jsonschema:"the file, as adapter://folder/name (main://reports/q1.pdf)"`
}

type mcpVersionRestoreIn struct {
	Path            string `json:"path" jsonschema:"the file, as adapter://folder/name (main://reports/q1.pdf)"`
	VersionID       int64  `json:"version_id" jsonschema:"the version to bring back: id in file_versions"`
	SnapshotCurrent bool   `json:"snapshot_current,omitempty" jsonschema:"keep the current content as a version first (default false); only matters on a server that does not keep one by itself"`
}

type mcpArchiveCreateIn struct {
	Sources      []string `json:"sources" jsonschema:"files and folders to pack, as adapter://folder/name; folders recurse, several storages are allowed"`
	Dest         string   `json:"dest" jsonschema:"the archive to create, name included (main://out/reports.7z); it must not exist yet"`
	Format       string   `json:"format,omitempty" jsonschema:"zip, 7z, tar, tar.gz, tar.bz2 or tar.xz (default: from dest's extension, else the server's default); the administrator may allow fewer"`
	Password     string   `json:"password,omitempty" jsonschema:"protect a zip or 7z with this password; kept in memory only, never logged"`
	EncryptNames bool     `json:"encrypt_filenames,omitempty" jsonschema:"7z with a password: hide the names inside too (default false)"`
	Compression  *int     `json:"compression,omitempty" jsonschema:"0 (fastest) to 9 (smallest); left out = the format's usual level"`
}

type mcpArchiveExtractIn struct {
	Path     string   `json:"path" jsonschema:"the archive, as adapter://folder/name (main://in/photos.7z)"`
	Dest     string   `json:"dest,omitempty" jsonschema:"folder to extract into, on the archive's storage; left out = the archive's own folder"`
	Members  []string `json:"members,omitempty" jsonschema:"only these entries, by their names inside the archive; left out = all"`
	Password string   `json:"password,omitempty" jsonschema:"the archive's password, if it has one; never logged"`
}

type mcpShareListIn struct {
	Active bool `json:"active,omitempty" jsonschema:"only links that still work, not stopped and not expired (default false)"`
	Limit  int  `json:"limit,omitempty" jsonschema:"links per page: default 50, 1 to 500 (anything else = 50)"`
	Offset int  `json:"offset,omitempty" jsonschema:"links to skip, default 0"`
}

type mcpFileRequestIn struct {
	Path          string         `json:"path" jsonschema:"the FOLDER the uploads land in, as adapter://folder (main://inbox)"`
	MaxUploads    int            `json:"max_uploads,omitempty" jsonschema:"close the link after this many uploads; 0 or left out = no limit"`
	DropSettings  map[string]any `json:"drop_settings,omitempty" jsonschema:"limits for the uploads: max_files (default 20), max_file_size_mb (default 500), allowed_ext (list, e.g. [pdf, docx]; default any), ask_name (visitors give their name; true when drop_settings is left out)"`
	ExpiresInDays int            `json:"expires_in_days,omitempty" jsonschema:"days the link lives; 0, left out or too many = as long as the server allows"`
	Pin           bool           `json:"pin,omitempty" jsonschema:"protect the link with a generated PIN, answered once (default false)"`
}

// opsFollow is said in every tool that queues a job, so an agent learns how to
// follow one from the catalogue. Short: the catalogue is in the context of
// every agent, and op_get says what each status means.
const opsFollow = " Queued: answers 202 {op: {id, …}} at once; follow it with op_get, stop it with op_cancel."

// registerDoorTools wires the door tools onto srv. Registered for every
// server, like the file tools; withdrawUngrantedFileTools takes away the ones
// whose verb the token lacks (fileToolVerb).
func registerDoorTools(srv *mcp.Server, ops *aiOps) {
	regDoorTool(srv, ops, "file_copy",
		"Copy a file or folder to dst, within a storage or to another one; the original stays (file_move moves it). Never overwrites: a taken name lands beside it (rapor-copy.txt), so read the finished operation for the name. Needs edit rights on the source and files.create in the destination folder. An encrypted file does not leave its encrypted folder (E2E_BOUNDARY)."+opsFollow,
		func(ctx context.Context, in mcpCopyIn) (doorAnswer, error) { return ops.Copy(ctx, in.Src, in.Dst) }, nil)

	regDoorTool(srv, ops, "app_actions",
		"List what the installed apps (Convert, e-signature, …) offer for one file or folder, as the explorer's right-click menu does for you: {path, actions: [{plugin, id, label, view, output_mode, min_role, …}]}. Changes nothing; an empty list means no app applies. Start one with app_run; an action with `view` has a form, which app_run without params answers first.",
		func(ctx context.Context, in mcpPathIn) (doorAnswer, error) { return ops.AppActions(ctx, in.Path) }, nil)

	regDoorTool(srv, ops, "app_run",
		"Run an app action on files (plugin and action from app_actions), with the explorer's rules: the account's plugins.run, your rights on each file, the app's own permissions, what an administrator restricted. What it changes is up to the app. Without params an action that has a form answers the form ({surface: …}) and runs nothing; call again with params holding the fields' values. With params (an empty object for an action without a form) the job is queued. An action an app starts itself (the second half of its own flow) cannot be run from here."+opsFollow,
		func(ctx context.Context, in mcpAppRunIn) (doorAnswer, error) {
			return ops.AppRun(ctx, in.Plugin, in.Action, in.Paths, in.Params)
		}, nil)

	regDoorTool(srv, ops, "file_convert",
		"Convert a file to another format with the Convert app. The original stays; the result lands beside it under a free name. Needs the app installed by an administrator (else NOT_FOUND) and the account's plugins.run. app_actions says whether Convert applies to a file."+opsFollow,
		func(ctx context.Context, in mcpConvertIn) (doorAnswer, error) {
			return ops.Convert(ctx, in.Path, in.Target)
		}, nil)

	regDoorTool(srv, ops, "ops_list",
		"List the operations you queued - copies, app and archive jobs, trash restores: {ops: [{id, kind, status, total, done, failed, error, …}]}. The ones still under way come first, then the newest; at most 200, no paging, and an ended one is listed for 30 days. An administrator's unconfined key sees everybody's. To follow one use op_get.",
		func(ctx context.Context, in mcpOpsListIn) (doorAnswer, error) { return ops.OpsList(ctx, in.Status) }, nil)

	regDoorTool(srv, ops, "op_get",
		"Get the state of one queued operation: {id, kind, status, total, done, failed, error, …}. It is over when status is ok, partial (some items failed), failed or cancelled; until then (pending, running, paused, …) ask again. An operation that is not yours answers NOT FOUND, like one that never existed. For all of yours use ops_list.",
		func(ctx context.Context, in mcpOpIDIn) (doorAnswer, error) { return ops.OpGet(ctx, in.ID) }, nil)

	regDoorTool(srv, ops, "op_cancel",
		"Stop one of your pending or running operations. A part of it may be done by then: op_get says how it ended. FINISHED: it had already ended, nothing changes; NOT_CANCELLABLE: it is one that finishes what it starts (a rename, a restore, a permanent delete).",
		func(ctx context.Context, in mcpOpIDIn) (doorAnswer, error) { return ops.OpCancel(ctx, in.ID) },
		func(in mcpOpIDIn) string { return fmt.Sprint(in.ID) })

	regDoorTool(srv, ops, "trash_list",
		"List what you can bring back from the trash with trash_restore: {entries: [{id, path (where it was), name, size, deleted_at, deleted_by_self, …}], total, total_bytes, storages: [{storage_name, count, bytes, newest_deleted_at}], summary, limit, offset}. total, total_bytes and storages count every entry, not the page; summary says it in your language. Only entries you could see where they were, inside your root.",
		func(ctx context.Context, in mcpTrashListIn) (doorAnswer, error) {
			return ops.TrashList(ctx, in.Storage, in.Limit, in.Offset)
		}, nil)

	regDoorTool(srv, ops, "trash_restore",
		"Bring trash entries back to where they were. Every entry is checked first (files.create where it came from, app locks) and nothing is queued unless all pass. Overwrites nothing: when the place is taken meanwhile that entry stays in the trash and the operation says so. Answers 202 {ops: […], done, summary}, one queued operation per storage; follow each with op_get, whose summary says how it ended. For an older content of a file that still exists use file_version_restore.",
		func(ctx context.Context, in mcpTrashRestoreIn) (doorAnswer, error) {
			return ops.TrashRestore(ctx, in.NodeIDs)
		}, nil)

	regDoorTool(srv, ops, "file_versions",
		"List a file's earlier versions, newest first, no paging: {versions: [{id, size, created_at, …}], node}. A version is kept when a file is overwritten, and by file_snapshot. Seeing the file is enough. Bring one back with file_version_restore; a deleted file is in trash_list.",
		func(ctx context.Context, in mcpFileIn) (doorAnswer, error) { return ops.Versions(ctx, in.Path) }, nil)

	regDoorTool(srv, ops, "file_version_restore",
		"Replace a file's content with one of its earlier versions. The content it replaces is kept as a version first (unless the server has that switched off), so it can be undone the same way. Needs files.modify. A file an app has locked answers LOCKED. For a deleted file use trash_restore.",
		func(ctx context.Context, in mcpVersionRestoreIn) (doorAnswer, error) {
			return ops.VersionRestore(ctx, in.Path, in.VersionID, in.SnapshotCurrent)
		}, nil)

	regDoorTool(srv, ops, "file_snapshot",
		"Keep a file's current content as a version now, without changing the file: before a risky change made outside this surface. Not needed before file_write, which normally keeps one by itself. Needs files.modify. Every call adds a version, and beyond the server's limit the oldest go; a folder has no versions and answers version: null.",
		func(ctx context.Context, in mcpFileIn) (doorAnswer, error) { return ops.Snapshot(ctx, in.Path) }, nil)

	regDoorTool(srv, ops, "archive_create",
		"Pack files and folders into a NEW archive on the server: zip, 7z or the TAR family, optionally with a password (zip, 7z). A dest that exists is refused (TARGET_EXISTS). file_zip is the simpler tool for a small plain .zip: it answers when the file is there, and replaces an existing one. Needs files.download on every source and files.create at dest. The bytes never travel over MCP; share dest to hand it out. An encrypted file does not leave its encrypted folder inside an archive (E2E_BOUNDARY), and none is made in one (E2E_PLAINTEXT_REFUSED)."+opsFollow,
		func(ctx context.Context, in mcpArchiveCreateIn) (doorAnswer, error) {
			return ops.ArchiveCreate(ctx, aiArchiveCreate{
				Sources: in.Sources, Dest: in.Dest, Format: in.Format, Password: in.Password,
				EncryptNames: in.EncryptNames, Compression: in.Compression,
			})
		}, nil)

	regDoorTool(srv, ops, "archive_extract",
		"Extract an archive that is already in storage (zip, 7z, rar, tar, tar.gz, tar.bz2, tar.xz, …), all of it or the entries in members, with its password if it has one (else PASSWORD_REQUIRED). REPLACES files of the same name (kept as versions, as by file_write). file_unzip is the simpler tool for a small .zip without a password. Needs files.create where it lands. When entries are skipped (a name that is not allowed, no permission) the operation ends partial. An encrypted archive cannot be opened (E2E_ENCRYPTED); nothing is extracted into an encrypted folder (E2E_PLAINTEXT_REFUSED)."+opsFollow,
		func(ctx context.Context, in mcpArchiveExtractIn) (doorAnswer, error) {
			return ops.ArchiveExtract(ctx, aiArchiveExtract{
				Path: in.Path, Dest: in.Dest, Members: in.Members, Password: in.Password,
			})
		}, nil)

	regDoorTool(srv, ops, "share_list",
		"List the public links and file requests YOU made, newest first, stopped and expired ones included unless active is true: {items: [{url, node_path, share: {token, kind (download | drop), expires_at, download_count, …}}], total}. Stop one with file_unshare {token}. Only links inside your root. Who has access through an account is in file_permissions.",
		func(ctx context.Context, in mcpShareListIn) (doorAnswer, error) {
			return ops.SharesList(ctx, in.Active, in.Limit, in.Offset)
		}, nil)

	regDoorTool(srv, ops, "file_request_create",
		"Make a file request: a public UPLOAD link into one folder, for people without an account to send files in (to hand files OUT use file_share). Each call makes another link; share_list shows it, file_unshare stops it. Needs edit rights on the folder and the account's share.upload_links; a file, a storage's root and an encrypted folder (E2E_ENCRYPTED) are refused. The server caps how long it lives, as for file_share: read expires_at. Answers {share: {url, token, …}}, with the PIN once.",
		func(ctx context.Context, in mcpFileRequestIn) (doorAnswer, error) {
			req := aiFileRequest{Path: in.Path, MaxUploads: in.MaxUploads, ExpiresInDays: in.ExpiresInDays, Pin: in.Pin}
			if len(in.DropSettings) > 0 {
				b, err := json.Marshal(in.DropSettings)
				if err != nil {
					return doorAnswer{}, err
				}
				req.DropSettings = b
			}
			return ops.FileRequest(ctx, req)
		}, nil)

	registerPeopleTools(srv, ops)
	registerRuleTools(srv, ops)
}
