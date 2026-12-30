// Package activity is the file activity log (GitHub #191; task #519): one row
// per logical file operation - a file created, changed, deleted or put in the
// trash, renamed, moved or copied, a folder made, a download, a permission
// given or taken away, a version restored - on every protocol, with who, from
// where, through which credential and with what result.
//
// It is not the audit log. audit_log is the administrative trail (users,
// settings, sign-ins, links); this is what happened to files, and there is
// far more of it. Rows are written off the request path: Record puts the row
// on a bounded queue and returns, and one goroutine writes the queue in
// batches (recorder.go). A full queue drops the row and counts it - the
// counter is on /metrics and on the File activity page - rather than slow a
// download down.
//
// ⚠ One row per OPERATION, not per I/O call. An SFTP client reads a file in
// thousands of ReadAt calls, a video player asks for a hundred ranges, a NFS
// client re-reads blocks: each surface records the operation once, where it
// knows the operation is one (a handle closed, a request without a Range or
// with one from the first byte).
//
// Nothing here updates or deletes a row, and no endpoint does either.
package activity

import (
	"context"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/quotastore"
)

// What happened. The values are stored and filtered by; the panel says them
// in words (srvtext "server.activity.action.*").
const (
	ActionCreate         = "create"
	ActionModify         = "modify"
	ActionDelete         = "delete"
	ActionTrash          = "trash"
	ActionRename         = "rename"
	ActionMove           = "move"
	ActionCopy           = "copy"
	ActionMkdir          = "mkdir"
	ActionDownload       = "download"
	ActionPermissionSet  = "permission_set"
	ActionPermissionDrop = "permission_revoke"
	ActionVersionRestore = "version_restore"
)

// Actions is every action, in the order the panel's filter offers them.
var Actions = []string{
	ActionCreate, ActionModify, ActionDelete, ActionTrash, ActionRename, ActionMove,
	ActionCopy, ActionMkdir, ActionDownload, ActionPermissionSet, ActionPermissionDrop,
	ActionVersionRestore,
}

// Through what. "web" is the explorer and the apps in a browser (and the
// desktop app, which speaks the same API with a session); "api" an API key on
// the REST API; "mcp" an agent through MCP; "share" a public link.
const (
	ProtocolWeb    = "web"
	ProtocolAPI    = "api"
	ProtocolMCP    = "mcp"
	ProtocolWebDAV = "webdav"
	ProtocolS3     = "s3"
	ProtocolSFTP   = "sftp"
	ProtocolFTPS   = "ftps"
	ProtocolNFS    = "nfs"
	ProtocolShare  = "share"
	ProtocolOffice = "office"
	ProtocolPlugin = "plugin"
	ProtocolSystem = "system"
)

// Protocols is every protocol, in the order the panel's filter offers them.
var Protocols = []string{
	ProtocolWeb, ProtocolAPI, ProtocolMCP, ProtocolWebDAV, ProtocolS3, ProtocolSFTP,
	ProtocolFTPS, ProtocolNFS, ProtocolShare, ProtocolOffice, ProtocolPlugin, ProtocolSystem,
}

// Results. A row is written for what was done; "error" is a download that
// broke off before its last byte.
const (
	ResultOK    = "ok"
	ResultError = "error"
)

// Entry is one row of the log.
type Entry struct {
	ID         int64          `json:"id"`
	At         time.Time      `json:"at"`
	TenantID   *int64         `json:"tenant_id,omitempty"`
	StorageID  *int64         `json:"storage_id,omitempty"`
	UserID     *int64         `json:"user_id,omitempty"`
	User       string         `json:"user,omitempty"`
	Credential string         `json:"credential,omitempty"`
	IP         string         `json:"ip,omitempty"`
	Protocol   string         `json:"protocol"`
	Client     string         `json:"client,omitempty"`
	Action     string         `json:"action"`
	Path       string         `json:"path"`
	DestPath   string         `json:"dest_path,omitempty"`
	SizeBefore *int64         `json:"size_before,omitempty"`
	SizeAfter  *int64         `json:"size_after,omitempty"`
	Version    string         `json:"version,omitempty"`
	Result     string         `json:"result"`
	Detail     map[string]any `json:"detail,omitempty"`

	// TenantOf is the account whose tenant a row nobody signed in wrote
	// belongs to: a public link's download is its maker's tenant's. Not stored.
	TenantOf int64 `json:"-"`
}

// Source is who is asking and how, as far as the surface knows it before any
// file is touched: the address, the protocol, the credential. The HTTP
// router, the WebDAV and S3 handlers and the SFTP, FTPS and NFS sessions put
// it on the context; the ops queue keeps it on the row (pending_ops
// .source_json) and puts it back for the worker.
type Source struct {
	IP         string `json:"ip,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	Credential string `json:"credential,omitempty"`
	// Client is the program (ClientOf).
	Client string `json:"client,omitempty"`
	// TenantOf is the account whose tenant the rows belong to when nobody is
	// signed in: a public link's maker (Entry.TenantOf).
	TenantOf int64 `json:"tenant_of,omitempty"`
	// Rule and RuleRun say that a rule asked (internal/rules), for which of
	// its runs, RuleStep with which of its actions, and RuleName what the rule
	// is called. The change it makes starts no rule (history), its rows name
	// the rule, and a server that takes over a run finds the job the last one
	// opened by them (ops.FindRuleOp).
	Rule     int64  `json:"rule,omitempty"`
	RuleRun  int64  `json:"rule_run,omitempty"`
	RuleStep int    `json:"rule_step,omitempty"`
	RuleName string `json:"rule_name,omitempty"`
}

type sourceKey struct{}

// WithSource puts s on ctx. Fields s leaves empty keep what an outer
// WithSource said, so a handler can name the protocol without losing the
// address the router found.
func WithSource(ctx context.Context, s Source) context.Context {
	prev := SourceFrom(ctx)
	if s.IP == "" {
		s.IP = prev.IP
	}
	if s.Protocol == "" {
		s.Protocol = prev.Protocol
	}
	if s.Credential == "" {
		s.Credential = prev.Credential
	}
	if s.Client == "" {
		s.Client = prev.Client
	}
	if s.TenantOf == 0 {
		s.TenantOf = prev.TenantOf
	}
	if s.Rule == 0 {
		s.Rule, s.RuleRun, s.RuleStep, s.RuleName = prev.Rule, prev.RuleRun, prev.RuleStep, prev.RuleName
	}
	return context.WithValue(ctx, sourceKey{}, s)
}

// SourceFrom is what WithSource put on ctx, or the zero Source.
func SourceFrom(ctx context.Context) Source {
	if ctx == nil {
		return Source{}
	}
	s, _ := ctx.Value(sourceKey{}).(Source)
	return s
}

// Capture is the source a row written now would carry: what WithSource said,
// completed from the request's credential and address. The ops queue keeps it
// for the worker that runs the operation later.
func Capture(ctx context.Context) Source {
	s := SourceFrom(ctx)
	if s.IP == "" {
		s.IP = clientip.FromContext(ctx)
	}
	if s.Credential == "" {
		s.Credential = credentialOf(ctx)
	}
	if s.Protocol == "" {
		switch {
		case auth.TokenFrom(ctx) != nil:
			s.Protocol = ProtocolAPI
		case auth.UserFrom(ctx) != nil:
			s.Protocol = ProtocolWeb
		}
	}
	return s
}

// credentialOf names the API key a request authenticated with: its label,
// and the identity it acts under when the key names one of its own (a key
// without usernames acts under its label, which says nothing twice).
func credentialOf(ctx context.Context) string {
	t := auth.TokenFrom(ctx)
	if t == nil {
		return ""
	}
	c := "token:" + t.Label
	if u := auth.TokenUserFrom(ctx); u != "" && u != strings.TrimSpace(t.Label) {
		c += " (" + u + ")"
	}
	return c
}

// ProtocolOf is the protocol of a write the write hook announced with origin
// (writehook.Origin*), for a context that did not say it itself.
func ProtocolOf(ctx context.Context, origin string) string {
	if p := SourceFrom(ctx).Protocol; p != "" {
		return p
	}
	switch origin {
	case "dav":
		return ProtocolWebDAV
	case "s3":
		return ProtocolS3
	case "sftp":
		return ProtocolSFTP
	case "ftp":
		return ProtocolFTPS
	case "nfs":
		return ProtocolNFS
	case "onlyoffice":
		return ProtocolOffice
	case "plugin":
		return ProtocolPlugin
	case "ai", "sharex":
		return ProtocolAPI
	}
	if auth.TokenFrom(ctx) != nil {
		return ProtocolAPI
	}
	if auth.UserFrom(ctx) != nil || quotastore.ExplicitActorFrom(ctx) > 0 {
		return ProtocolWeb
	}
	return ProtocolSystem
}

// Record writes e to the log, off the request path: it fills in what e leaves
// out from ctx (the time, the account, the credential, the address, the
// protocol) and queues the row. It never blocks and never fails the caller;
// with no recorder running (a tool, a test that does not ask) it does
// nothing.
func Record(ctx context.Context, e Entry) {
	r := current.Load()
	if r == nil {
		return
	}
	fill(ctx, &e)
	r.enqueue(e)
}

func fill(ctx context.Context, e *Entry) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if e.UserID == nil {
		if u := auth.UserFrom(ctx); u != nil && u.ID > 0 {
			id := u.ID
			e.UserID = &id
			if e.User == "" {
				e.User = u.Email
			}
		} else if id := quotastore.ExplicitActorFrom(ctx); id > 0 {
			e.UserID = &id
		}
	}
	src := SourceFrom(ctx)
	if e.IP == "" {
		e.IP = src.IP
		if e.IP == "" {
			e.IP = clientip.FromContext(ctx)
		}
	}
	if e.Credential == "" {
		e.Credential = src.Credential
		if e.Credential == "" {
			e.Credential = credentialOf(ctx)
		}
	}
	if e.Protocol == "" {
		e.Protocol = ProtocolOf(ctx, "")
	}
	if e.Client == "" {
		e.Client = src.Client
	}
	if e.TenantOf == 0 {
		e.TenantOf = src.TenantOf
	}
	if src.Rule > 0 {
		detail := map[string]any{"rule": src.RuleName, "rule_id": src.Rule}
		for k, v := range e.Detail {
			detail[k] = v
		}
		e.Detail = detail
	}
	if e.Result == "" {
		e.Result = ResultOK
	}
	e.Path = cleanPath(e.Path)
	if e.DestPath != "" {
		e.DestPath = cleanPath(e.DestPath)
	}
}

// cleanPath is the storage-relative path as the panel shows it: one leading
// slash, no trailing one.
func cleanPath(p string) string {
	p = strings.TrimRight(strings.TrimSpace(p), "/")
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// Int64 is a pointer to v, for Entry's optional numbers.
func Int64(v int64) *int64 { return &v }
