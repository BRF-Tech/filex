// Package handlers: quota_breakdown.go
//
// What fills a quota, and the uploads holding space in it (GitHub #212):
//
//	GET    /api/admin/quota/breakdown      ?tenant=
//	GET    /api/admin/quota/uploads        ?tenant=&limit=&offset=&sort=&dir=
//	DELETE /api/admin/quota/uploads/{id}
//
// and the same three under /api/ai/admin/quota, which the MCP tools
// admin_quota_breakdown, admin_uploads_list and admin_upload_cancel call.
//
// WHOSE: a tenant's administrator sees their own tenant and nothing else; the
// platform operator sees the whole server, or one tenant with ?tenant=<id>.
// Another tenant's id, or an upload of theirs, is 404 like one that does not
// exist (handlers/tenantown.go).
package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/memcache"
	"github.com/brf-tech/filex/backend/internal/metrics"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/staging"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// quotaBreakdownTTL is how long a breakdown is served again. It reads every
// file row of its scope, and it is a screen's figure: a write is held to the
// live totals (quota.Service).
const quotaBreakdownTTL = 30 * time.Second

// versionUsageTTL is the same for the version history, which grows with every
// save rather than with every file, and which no quota is held to.
const versionUsageTTL = 5 * time.Minute

type measuredBreakdown struct {
	*model.QuotaBreakdown
	at time.Time
}

type breakdownCaches struct {
	parts    *memcache.Cache[int64, measuredBreakdown]
	versions *memcache.Cache[int64, *model.VersionUsage]
}

func newBreakdownCaches() breakdownCaches {
	return breakdownCaches{
		parts:    memcache.New[int64, measuredBreakdown](memcache.Options{TTL: quotaBreakdownTTL}),
		versions: memcache.New[int64, *model.VersionUsage](memcache.Options{TTL: versionUsageTTL}),
	}
}

// AttachUploads wires the staged uploads: when an idle one is removed, how
// often that is looked at, and their cancel.
func (h *Quota) AttachUploads(u *StagedUpload, sweepEvery time.Duration) {
	if sweepEvery <= 0 {
		sweepEvery = time.Hour
	}
	h.Uploads, h.SweepEvery = u, sweepEvery
}

// breakdownScope is whose figures a request asks for: a tenant, or nil for the
// whole server. It writes the refusal itself.
func (h *Quota) breakdownScope(w http.ResponseWriter, r *http.Request) (*model.Provider, bool) {
	asked := strings.TrimSpace(r.URL.Query().Get("tenant"))
	var id int64
	if scope, confined := confinedScope(r.Context()); confined {
		id = scope.ProviderID
		if asked != "" && asked != strconv.FormatInt(id, 10) {
			return nil, notFound(w, "tenant")
		}
	} else {
		if asked == "" {
			return nil, true
		}
		if _, multi := tenant.FromContext(r.Context()); !multi {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "not_multi_tenant", "message": "a single-tenant install has one tenant, its own"})
			return nil, false
		}
		id, _ = strconv.ParseInt(asked, 10, 64)
	}
	// ⚠ An account whose tenant cannot be told has the scope that reaches
	// nothing (tenant.DenyAll), with no id: refused, never the whole server.
	if id <= 0 {
		return nil, notFound(w, "tenant")
	}
	p, err := h.Store.GetProvider(r.Context(), id)
	if err != nil || p == nil {
		return nil, notFound(w, "tenant")
	}
	return p, true
}

func providerIDOf(p *model.Provider) int64 {
	if p == nil {
		return 0
	}
	return p.ID
}

// Breakdown answers what the scope's quota figure is made of.
func (h *Quota) Breakdown(w http.ResponseWriter, r *http.Request) {
	p, ok := h.breakdownScope(w, r)
	if !ok {
		return
	}
	id := providerIDOf(p)
	parts, ok := h.breakdown.parts.Get(id)
	if !ok {
		at := time.Now().UTC()
		b, err := h.Store.QuotaBreakdown(r.Context(), id)
		if err != nil {
			writeInternal(w, r, "quota breakdown", err)
			return
		}
		parts = measuredBreakdown{QuotaBreakdown: b, at: at}
		h.breakdown.parts.Put(id, parts)
	}
	versions, ok := h.breakdown.versions.Get(id)
	if !ok {
		var err error
		if versions, err = h.Store.VersionUsage(r.Context(), id); err != nil {
			writeInternal(w, r, "quota breakdown: versions", err)
			return
		}
		h.breakdown.versions.Put(id, versions)
	}
	out := map[string]any{
		"scope":       "server",
		"used_bytes":  parts.UsedBytes,
		"live_bytes":  parts.LiveBytes,
		"trash_bytes": parts.TrashBytes,
		// used_bytes = live_bytes + trash_bytes + unmatched_bytes.
		"unmatched_bytes": parts.UnmatchedBytes,
		"pending_bytes":   parts.PendingBytes,
		"counted_bytes":   parts.UsedBytes + parts.PendingBytes,
		"version_bytes":   versions.Bytes,
		"version_count":   versions.Count,
		// The part of them whose files are gone from the storage itself.
		"gone_version_bytes": versions.GoneBytes,
		"gone_version_count": versions.GoneCount,
		"measured_at":        parts.at,
	}
	if p == nil {
		out["unowned_bytes"] = parts.UnownedBytes
	} else {
		out["scope"] = "tenant"
		out["tenant"] = map[string]any{"id": p.ID, "name": p.Name}
		out["quota_bytes"] = p.QuotaBytes
		out["shared_storage_bytes"] = parts.SharedStorageBytes
	}
	writeJSON(w, http.StatusOK, out)
}

// openUploadRow is one row of the list, with when the sweeper takes it.
type openUploadRow struct {
	*model.OpenUpload
	// CleanupAt is null while the upload is being stored: it is not swept.
	CleanupAt *time.Time `json:"cleanup_at"`
}

// UploadsList lists the scope's uploads that hold space on the server.
func (h *Quota) UploadsList(w http.ResponseWriter, r *http.Request) {
	p, ok := h.breakdownScope(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := model.OpenUploadFilter{
		ProviderID: providerIDOf(p),
		Limit:      queryInt(r, "limit"), Offset: max(0, queryInt(r, "offset")),
		Sort: q.Get("sort"), Desc: q.Get("dir") == "desc",
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	list, total, err := h.Store.ListOpenUploads(r.Context(), f)
	if err != nil {
		writeInternal(w, r, "open uploads", err)
		return
	}
	rows := make([]openUploadRow, 0, len(list))
	for _, u := range list {
		row := openUploadRow{OpenUpload: u}
		// The uploader is the tenant's, the storage may have moved to another
		// one since: its name and folders are not this administrator's to read.
		if !ownsStorageQuiet(r, u.StorageID) {
			u.StorageName, u.Path = "", ""
		}
		if h.Uploads != nil && u.State != model.StagedUploadCommitting {
			at := h.Uploads.idleDeadline(u.LastActivityAt)
			row.CleanupAt = &at
		}
		rows = append(rows, row)
	}
	out := map[string]any{"uploads": rows, "total": total, "limit": f.Limit, "offset": f.Offset}
	if h.Uploads != nil {
		out["idle_ttl_seconds"] = int64(h.Uploads.TTL / time.Second)
		out["sweep_interval_seconds"] = int64(h.SweepEvery / time.Second)
	}
	writeJSON(w, http.StatusOK, out)
}

// UploadCancel ends an upload that is still arriving, whoever began it. What
// arrived is removed, and the space it reserved is free with the answer.
func (h *Quota) UploadCancel(w http.ResponseWriter, r *http.Request) {
	if h.Uploads == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "staged uploads are not configured"})
		return
	}
	if !h.Uploads.enabled(w) {
		return
	}
	row := h.Uploads.cancelOpen(w, r, chi.URLParam(r, "id"), func(row *model.StagedUpload) bool {
		return ownsUser(w, r, h.Store, row.UserID, "upload")
	})
	if row == nil {
		return
	}
	h.breakdown.parts.Purge()
	h.tenants.Purge()

	path := "/" + strings.TrimPrefix(row.StorageKey, "/")
	owner := ""
	if u, err := h.Store.GetUser(r.Context(), row.UserID); err == nil {
		owner = u.Label()
	}
	ctx := r.Context()
	name := path
	if ownsStorageQuiet(r, row.StorageID) {
		auth.AddAuditDetail(ctx, "path", path)
		auth.AddAuditDetail(ctx, "storage_id", row.StorageID)
	} else {
		name = ""
	}
	auth.SetAuditTarget(ctx, row.ID, name)
	auth.AddAuditDetail(ctx, "owner_id", row.UserID)
	auth.AddAuditDetail(ctx, "owner", owner)
	auth.AddAuditDetail(ctx, "total_bytes", row.TotalSize)
	auth.AddAuditDetail(ctx, "received_bytes", row.ReceivedBytes)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": row.ID, "released_bytes": row.TotalSize})
}

// cancelWait is how long a cancel waits for whatever holds the upload. A part
// being placed lets go in a moment; what holds it longer is a commit reading
// the whole file for its checksum, and that is not cancelled.
const cancelWait = 10 * time.Second

// cancelOpen drops an upload that is not a file yet, for an administrator:
// may says whether the caller reaches it (and writes the refusal). nil: the
// answer is written.
//
// ⚠⚠ The row goes first, by a statement that takes it only while it is still
// arriving (CancelStagedUpload). The bytes go after it: a commit on another
// instance that got there first keeps every byte it is reading.
func (h *StagedUpload) cancelOpen(w http.ResponseWriter, r *http.Request, id string, may func(*model.StagedUpload) bool) *model.StagedUpload {
	ctx := r.Context()
	read := func() *model.StagedUpload {
		if !staging.ValidID(id) {
			notFound(w, "upload")
			return nil
		}
		row, err := h.Store.GetStagedUpload(ctx, id)
		if err != nil || row == nil {
			notFound(w, "upload")
			return nil
		}
		if !may(row) {
			return nil
		}
		switch {
		case row.State == model.StagedUploadCommitting:
			writeError(w, r, http.StatusConflict, "upload_being_stored", nil)
			return nil
		case row.State != model.StagedUploadStaging || row.NodeID != nil:
			writeError(w, r, http.StatusConflict, "upload_already_file", nil)
			return nil
		}
		return row
	}
	if read() == nil {
		return nil
	}
	h.transfers.end(ctx, id)
	wait, stop := context.WithTimeout(ctx, cancelWait)
	defer stop()
	unlock, err := h.sessions.LockCtx(wait, id)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			writeError(w, r, http.StatusConflict, "upload_being_stored", nil)
		}
		return nil
	}
	defer unlock()
	row := read()
	if row == nil {
		return nil
	}
	gone, err := h.Store.CancelStagedUpload(ctx, id)
	if err != nil {
		writeInternal(w, r, "cancel upload", err, slog.String("id", id))
		return nil
	}
	if !gone {
		// Committed on another instance, or ended by its owner, since the read.
		if read() != nil {
			writeError(w, r, http.StatusConflict, "upload_being_stored", nil)
		}
		return nil
	}
	if err := h.Area.Remove(id); err != nil {
		// The reservation is gone with the row; the sweeper takes a directory
		// no row stands for.
		slog.Warn("staged upload: remove staging", slog.String("id", id), slog.String("err", err.Error()))
	}
	metrics.StagedAborted.Inc()
	metrics.StagedInFlight.Dec()
	metrics.StagedBytes.Sub(float64(row.ReceivedBytes))
	slog.Info("staged upload cancelled by an administrator",
		slog.String("id", id), slog.Int64("owner", row.UserID), slog.Int64("by", currentUserID(ctx)))
	return row
}
