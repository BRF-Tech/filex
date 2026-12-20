package handlers

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/model"
)

// The download rows of the file activity log (internal/activity, GitHub
// #191) for the HTTP surfaces: the explorer's download and its one-file link,
// the agent API's download, a ZIP, a public link.
//
// ⚠ One row per download, not per request. A video player or a resuming
// client asks for many ranges of one file; a download is the request that
// reads the file from its first byte - no Range, or one that starts at 0 (the
// desktop client asks `bytes=0-`). Previews (inline) are not downloads and are
// not recorded here.

// wholeRead says whether r reads a file from its first byte.
func wholeRead(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	rg := strings.TrimSpace(r.Header.Get("Range"))
	return rg == "" || strings.HasPrefix(rg, "bytes=0-")
}

// activityWriter counts what a download handed over: the status it answered
// and the bytes of its body.
type activityWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (a *activityWriter) WriteHeader(code int) {
	if a.status == 0 {
		a.status = code
	}
	a.ResponseWriter.WriteHeader(code)
}

func (a *activityWriter) Write(b []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	n, err := a.ResponseWriter.Write(b)
	a.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the real writer (flush, deadlines).
func (a *activityWriter) Unwrap() http.ResponseWriter { return a.ResponseWriter }

// served is the download's row once it is over: nothing when it was refused
// or never started, "error" when fewer bytes went out than the file has (the
// client went away, the storage failed half-way).
func (a *activityWriter) served(ctx context.Context, e activity.Entry, size int64) {
	if a.status == 0 || a.status >= 400 {
		return
	}
	e.Action = activity.ActionDownload
	if size > 0 {
		e.SizeAfter = activity.Int64(size)
		if a.bytes < size {
			e.Result = activity.ResultError
			e.Detail = map[string]any{"bytes_sent": a.bytes}
		}
	}
	// The request's context may be cancelled by now (the client left); the
	// row is about that request all the same.
	activity.Record(context.WithoutCancel(ctx), e)
}

// trackDownload wraps w for a download of storageID's rel when r reads the
// whole file, and returns the writer to serve through and the func to call
// once the body is out. For any other request it returns w and a no-op.
func trackDownload(w http.ResponseWriter, r *http.Request, storageID int64, rel string, size func() int64) (http.ResponseWriter, func()) {
	if !wholeRead(r) {
		return w, func() {}
	}
	aw := &activityWriter{ResponseWriter: w}
	return aw, func() {
		aw.served(r.Context(), activity.Entry{StorageID: activity.Int64(storageID), Path: rel}, size())
	}
}

// recordArchiveDownload is the row of a ZIP of a selection or a folder: one
// download, at the folder the items share, naming the archive and how many
// items it held.
func recordArchiveDownload(ctx context.Context, name string, members []archiveMember, skipped int, err error) {
	if len(members) == 0 {
		return
	}
	paths := make([]string, 0, len(members))
	var bytes int64
	for _, m := range members {
		if m.StorageID == members[0].StorageID {
			paths = append(paths, m.Path)
		}
		bytes += m.Size
	}
	e := activity.Entry{
		StorageID: activity.Int64(members[0].StorageID),
		Action:    activity.ActionDownload,
		Path:      sharedFolder(paths),
		SizeAfter: activity.Int64(bytes),
		Detail:    map[string]any{"archive": name, "items": len(members)},
	}
	if skipped > 0 {
		e.Detail["skipped"] = skipped
	}
	if err != nil {
		e.Result = activity.ResultError
	}
	activity.Record(context.WithoutCancel(ctx), e)
}

// sharedFolder is the deepest folder every path is in ("/" at worst); a
// single path is itself.
func sharedFolder(paths []string) string {
	if len(paths) == 0 {
		return "/"
	}
	if len(paths) == 1 {
		return paths[0]
	}
	split := func(p string) []string { return strings.Split(strings.Trim(p, "/"), "/") }
	common := split(paths[0])
	common = common[:len(common)-1]
	for _, p := range paths[1:] {
		parts := split(p)
		parts = parts[:len(parts)-1]
		n := 0
		for n < len(common) && n < len(parts) && common[n] == parts[n] {
			n++
		}
		common = common[:n]
	}
	return "/" + strings.Join(common, "/")
}

// shareActivity is the source of what a public link hands over: protocol
// "share", the link as the credential, and its maker's tenant for a visitor
// nobody signed in as. The link's token never goes into a row (a live link in
// a table is a live link for everyone who reads it); its number does.
func shareActivity(ctx context.Context, sh *model.Share) context.Context {
	if sh == nil {
		return ctx
	}
	src := activity.Source{Protocol: activity.ProtocolShare, Credential: "share:" + strconv.FormatInt(sh.ID, 10)}
	if sh.CreatedBy != nil {
		src.TenantOf = *sh.CreatedBy
	}
	return activity.WithSource(ctx, src)
}

// recordShareZip is the row of a public folder link's ZIP.
func recordShareZip(ctx context.Context, storageID int64, root, name string, err error) {
	e := activity.Entry{
		StorageID: activity.Int64(storageID),
		Action:    activity.ActionDownload,
		Path:      root,
		Detail:    map[string]any{"archive": name},
	}
	if err != nil {
		e.Result = activity.ResultError
	}
	activity.Record(context.WithoutCancel(ctx), e)
}

// recordGrant is the file activity log's row of a permission given, changed
// or taken away on a file or folder: who it is for (a person or a group) and
// the level, in the row's detail.
func recordGrant(ctx context.Context, g *model.FileGrant, revoke bool) {
	if g == nil {
		return
	}
	e := activity.Entry{
		StorageID: activity.Int64(g.StorageID),
		Action:    activity.ActionPermissionSet,
		Path:      g.PathPrefix,
		Detail:    map[string]any{},
	}
	if revoke {
		e.Action = activity.ActionPermissionDrop
	}
	if g.GroupID > 0 {
		e.Detail["group_id"] = g.GroupID
	} else if g.UserID > 0 {
		e.Detail["user_id"] = g.UserID
	}
	if g.Level != "" && !revoke {
		e.Detail["level"] = g.Level
	}
	activity.Record(ctx, e)
}
