// Package handlers — storages_admin.go
//
// Extra admin actions on storages beyond plain CRUD:
//
//	POST /api/admin/storages/test            — try a connection without saving
//	POST /api/admin/storages/discover        — list the folders under a root, to mount several at once
//	GET  /api/admin/storages/{id}/sync-runs  — recent runs for one storage
//	GET  /api/admin/storages/{id}/drift      — recent sync conflicts
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plugin"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// StoragesAdmin holds extra admin actions on storages.
type StoragesAdmin struct {
	Store db.Store
	// Plugins is set when the plugin subsystem is on; Test then probes a
	// plugin driver's real capabilities instead of only listing its root.
	Plugins *plugin.Manager
}

// NewStoragesAdmin constructs the handler.
func NewStoragesAdmin(store db.Store) *StoragesAdmin {
	return &StoragesAdmin{Store: store}
}

type storageTestReq struct {
	Driver string                 `json:"driver"`
	Config map[string]interface{} `json:"config"`
	// ID names the saved storage a form is editing: credentials it sends back
	// masked ("***", as the form was shown them) are that storage's - while
	// the driver and the address stay its own (storage.KeepSecrets).
	ID int64 `json:"id,omitempty"`
}

// withSaved fills the masked credentials of req.Config from the saved
// storage req.ID names. ok=false: the answer was written (the storage is not
// the caller's, or a credential would go to a new address). Without an id a
// mask is dropped, as on a create.
//
// ⚠ And the one place Test and Discover ask where a caller may look: on a
// multi-tenant install a tenant's administrator only at a storage of their
// own, where it is saved (keepStorageLocation).
func (h *StoragesAdmin) withSaved(w http.ResponseWriter, r *http.Request, req *storageTestReq) bool {
	raw, err := json.Marshal(req.Config)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return false
	}
	var saved *model.Storage
	prevDriver, prev := "", json.RawMessage(nil)
	if req.ID > 0 {
		if !ownsStorage(w, r, req.ID, "") {
			return false
		}
		st, err := h.Store.GetStorage(r.Context(), req.ID)
		if err != nil || st == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return false
		}
		saved, prevDriver, prev = st, st.Driver, st.ConfigJSON
	}
	raw, ok := keepStorageLocation(w, r, req.Driver, raw, saved)
	if !ok {
		return false
	}
	kept, err := storage.KeepSecrets(req.Driver, raw, prevDriver, prev)
	if err != nil {
		refuseStorageConfig(w, r, err)
		return false
	}
	cfg := map[string]any{}
	if err := json.Unmarshal(kept, &cfg); err == nil {
		req.Config = cfg
	}
	return true
}

// ProbeTimeout bounds one "Test connection" attempt.
//
// ⚠ This is NOT a driver setting, and lowering the drivers' own retry budgets
// would be the wrong fix. The S3 driver retries six times with a backoff capped
// at ten seconds (see s3.newRetryer) precisely so a *sync run* rides out an
// object store's transient 503 instead of dying on one listing page — measured
// against Hetzner Object Storage, twelve times in a month. That budget is right
// for a background worker and wrong for a person waiting on a button: with an
// endpoint that refuses the connection outright, the six attempts ran to
// completion and this endpoint answered in 23.6s and 29.7s on two consecutive
// measured calls. Cypress spec 43-storages-crud spends its whole duration here.
//
// So the retry budget stays and the PROBE gets a deadline. Every driver honours
// the context — the AWS SDK abandons its remaining attempts, and a hung SFTP or
// WebDAV dial is bounded by the same line — and a local-path probe, which
// answered in 6ms, never comes near it. Ten seconds is far more than a healthy
// remote store needs to list one prefix and short enough that the answer arrives
// while the operator is still looking at the form.
const ProbeTimeout = 10 * time.Second

// Test connects to the given driver+config without saving and lists the root.
func (h *StoragesAdmin) Test(w http.ResponseWriter, r *http.Request) {
	var req storageTestReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	drv, err := storage.Get(req.Driver)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown driver"})
		return
	}
	if !h.withSaved(w, r, &req) {
		return
	}
	// A configuration that was never saved - credentials included - is
	// looked at once and let go: the connection it opened, or the instance a
	// storage plugin made from it, does not outlive the answer. Off the
	// request's path: a driver whose connection hangs must not hold the
	// answer back.
	defer func() { go storage.CloseDriver(drv) }()
	ctx, cancel := context.WithTimeout(r.Context(), ProbeTimeout)
	defer cancel()
	if err := drv.Init(ctx, req.Config); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": probeError(ctx, err),
		})
		return
	}
	objects, err := drv.List(ctx, "")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": probeError(ctx, err),
		})
		return
	}
	preview := objects
	if len(preview) > 10 {
		preview = preview[:10]
	}
	resp := map[string]any{
		"ok":             true,
		"sample_listing": preview,
		"object_count":   len(objects),
	}

	// ⚠ For a PLUGIN driver, "it listed the root" is a weak test. The whole
	// point of a plugin is that somebody else wrote the write path, the
	// ranged read and the delete — so Test runs the same conformance probes
	// the save gate does, and reports which capability failed. A listing that
	// succeeds while write silently drops bytes is exactly the case this
	// button exists to catch.
	if h.Plugins != nil && strings.HasPrefix(req.Driver, plugin.DriverPrefix) {
		if caps, known := h.Plugins.CapabilitiesFor(req.Driver); known {
			rep := plugin.VerifyStorage(ctx, drv, caps)
			resp["conformance"] = rep
			if !rep.Verified {
				resp["ok"] = false
				resp["error"] = rep.FailureError().Error()
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// DiscoveredFolder is one folder directly under a probed root, with the root
// value a storage mounted on it would carry.
type DiscoveredFolder struct {
	Name string `json:"name"`
	Root string `json:"root"`
}

// Discover lists the folders directly under the given driver+config's root
// without saving anything, so the operator can mount several of them as
// separate storages in one go.
//
// Issue #31: a bucket holding N top-level folders meant filling in the storage
// form N times, once per folder, because the bucket ROOT is never mounted
// (storage.ErrRootPathForbidden — filex would otherwise take ownership of
// everything at the root of a shared namespace). This is how "the whole
// bucket" is offered instead: the same credentials once, every folder listed,
// each one ticked becomes its own storage with its own sidebar entry. The
// probe itself may look at the root — looking is not mounting — and the rows
// the caller then creates go through Create and its root guard like any other.
//
//	POST /api/admin/storages/discover  {driver, config}
//	→ {ok, root_key, folders:[{name, root}]}
//
// The platform operator's on a multi-tenant install, like the storages made
// from its answer.
//
// Folders whose name starts with "." (filex's own `.filex-trash`, a `.git`,
// an editor's scratch) are left out: they are nobody's document root.
func (h *StoragesAdmin) Discover(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, "looking for folders to make storages of") {
		return
	}
	var req storageTestReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	desc, ok := storage.DescriptorFor(req.Driver)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown driver"})
		return
	}
	rootField, hasRoot := desc.RootField()
	if !hasRoot {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "this driver has no root folder to look under"})
		return
	}
	drv, err := storage.Get(req.Driver)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown driver"})
		return
	}
	defer func() { go storage.CloseDriver(drv) }() // as in Test: nothing it opened outlives the answer
	if req.Config == nil {
		req.Config = map[string]any{}
	}
	if !h.withSaved(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), ProbeTimeout)
	defer cancel()
	if err := drv.Init(ctx, req.Config); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": probeError(ctx, err)})
		return
	}
	objects, err := drv.List(ctx, "")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": probeError(ctx, err)})
		return
	}
	current := storage.ConfigString(req.Config, rootField.Key, rootField.Aliases...)
	folders := make([]DiscoveredFolder, 0, len(objects))
	for _, o := range objects {
		if o.Kind != storage.KindDirectory || o.Name == "" || strings.HasPrefix(o.Name, ".") {
			continue
		}
		folders = append(folders, DiscoveredFolder{Name: o.Name, Root: childRoot(current, o.Name)})
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].Name < folders[j].Name })
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"root_key": rootField.Key,
		"folders":  folders,
	})
}

// childRoot spells the root a storage mounted on `name` under `current`
// carries. A Windows path keeps its backslashes; everything else — S3 prefixes,
// POSIX paths, SFTP/WebDAV roots — joins with "/". An empty current root (the
// bucket root, which a probe may look at) yields the bare folder name.
func childRoot(current, name string) string {
	cur := strings.TrimRight(strings.TrimSpace(current), `/\`)
	if cur == "" {
		return name
	}
	sep := "/"
	if strings.Contains(cur, `\`) && !strings.Contains(cur, "/") {
		sep = `\`
	}
	return cur + sep + name
}

// probeError names a probe that ran out of time as such.
//
// Without it the caller is shown the driver's own last error, which for the S3
// SDK is a paragraph about attempt counts and a dial failure — technically the
// truth, and no help at all in deciding whether the endpoint is wrong or merely
// slow. The driver's message is kept either way; the deadline just gets said out
// loud in front of it.
func probeError(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("timed out after %s - the endpoint did not answer: %v", ProbeTimeout, err)
	}
	return err.Error()
}

// SyncRuns returns the recent sync_runs for a single storage.
func (h *StoragesAdmin) SyncRuns(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	// ⚠ Not a 404. An id that names nothing answers 200 with an empty list
	// here, so refusing a foreign id with a 404 would say "this one exists" —
	// the opposite of the rule. The empty list is also the honest answer: this
	// tenant has no sync runs for that storage.
	if !ownsStorageQuiet(r, id) {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []any{}, "total": 0})
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	runs, total, err := h.Store.ListSyncRunsAcrossAll(r.Context(), id, "", limit, 0)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// Each run's peak memory (#353), read apart from the common run columns
	// (db.SyncRunMemorySQL). Best effort: the list stands without it.
	if len(runs) > 0 {
		ids := make([]int64, len(runs))
		for i, run := range runs {
			ids[i] = run.ID
		}
		if peaks, err := h.Store.SyncRunPeaks(r.Context(), ids); err == nil {
			for _, run := range runs {
				run.PeakMemBytes = peaks[run.ID]
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": runs,
		"total":   total,
	})
}

// Drift returns recent unresolved sync conflicts for a storage.
func (h *StoragesAdmin) Drift(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	// Same reasoning as SyncRuns above: an unknown id answers 200 with an
	// empty list, so the refusal has to look like that and not like a 404.
	if !ownsStorageQuiet(r, id) {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []any{}})
		return
	}
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 1000 {
			limit = n
		}
	}
	conflicts, err := h.Store.ListSyncConflictsByStorage(r.Context(), id, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": conflicts})
}
