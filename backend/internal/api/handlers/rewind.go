package handlers

// Going back to an earlier moment (GitHub #213), /api/admin/rewinds:
// internal/rewind does the work, this is who may ask and how it is told.
//
//   - An administrator of the install takes any storage back; a tenant's only
//     one that is the tenant's and no other's (ownsAlone): in a shared one
//     nobody can tell from a path whose file it is.
//   - An API key only looks: it asks for a preview and reads it. What changes
//     files, or what will be changed, takes a person's session.
//   - A credential confined to a folder has no business here.

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/rewind"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tenant"
	"github.com/brf-tech/filex/backend/internal/writegate"
)

const (
	rewindAccountsMax = 200 // chosen in one rewind
	rewindPageMax     = 500
	rewindIDsMax      = 5000 // changed by name in one request
	timelineDays      = 14
	timelineDaysMax   = 40
)

// Rewinds is the surface.
type Rewinds struct {
	Store   db.Store
	Service *rewind.Service
}

// RewindRefuses is rewind.Service.Refuses: the rule of the endpoints, for the
// account behind a job, as its row says now.
func RewindRefuses(store db.Store, multiTenant bool) func(ctx context.Context, userID, storageID int64) string {
	return func(ctx context.Context, userID, storageID int64) string {
		u, err := store.GetUser(ctx, userID)
		if err != nil || u == nil || !u.Enabled || !u.IsAdmin() {
			return "rewind_forbidden"
		}
		if multiTenant {
			ctx = tenant.WithScope(ctx, auth.ScopeForUser(ctx, store, u))
		}
		return rewindRefusal(ctx, store, storageID)
	}
}

func rewindRefusal(ctx context.Context, store db.Store, storageID int64) string {
	switch ownsAlone(ctx, store, storageID) {
	case ownedAlone:
		return ""
	case ownedTogether:
		return "rewind_shared_storage"
	case ownedElsewhere:
		return "rewind_not_found"
	}
	return "rewind_forbidden"
}

func rewindStatus(code string) int {
	switch code {
	case "rewind_not_found", "rewind_storage_not_found":
		return http.StatusNotFound
	case "rewind_forbidden", "rewind_shared_storage", "rewind_session_only":
		return http.StatusForbidden
	}
	return http.StatusConflict
}

func refuseRewind(w http.ResponseWriter, r *http.Request, code string) {
	writeError(w, r, rewindStatus(code), code, nil)
}

// mayLook lets everybody in but a confined credential; mayAct a session only.
func (h *Rewinds) mayLook(w http.ResponseWriter, r *http.Request) bool {
	if _, confined := callerRoot(r.Context()); confined {
		refuseRewind(w, r, "rewind_forbidden")
		return false
	}
	if h.Service == nil {
		writeError(w, r, http.StatusServiceUnavailable, "rewind_unavailable", nil)
		return false
	}
	return true
}

func (h *Rewinds) mayAct(w http.ResponseWriter, r *http.Request) bool {
	if !h.mayLook(w, r) {
		return false
	}
	if auth.TokenFrom(r.Context()) != nil {
		refuseRewind(w, r, "rewind_session_only")
		return false
	}
	return true
}

// storage is the storage id the caller may take back; nil once refused. One of
// another tenant is not found.
func (h *Rewinds) storage(w http.ResponseWriter, r *http.Request, id int64) *model.Storage {
	code := rewindRefusal(r.Context(), h.Store, id)
	if code == "rewind_not_found" {
		code = "rewind_storage_not_found"
	}
	if code != "" {
		refuseRewind(w, r, code)
		return nil
	}
	st, err := h.Store.GetStorage(r.Context(), id)
	if err != nil || st == nil {
		refuseRewind(w, r, "rewind_storage_not_found")
		return nil
	}
	return st
}

// one is the rewind the request names; nil once refused.
func (h *Rewinds) one(w http.ResponseWriter, r *http.Request) *model.Rewind {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	x, err := h.Store.GetRewind(r.Context(), id)
	if err != nil {
		writeInternal(w, r, "rewind", err)
		return nil
	}
	if x == nil {
		refuseRewind(w, r, "rewind_not_found")
		return nil
	}
	if code := rewindRefusal(r.Context(), h.Store, x.StorageID); code != "" {
		refuseRewind(w, r, code)
		return nil
	}
	return x
}

type rewindPerson struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type rewindView struct {
	ID               int64            `json:"id"`
	StorageID        int64            `json:"storage_id"`
	StorageName      string           `json:"storage_name"`
	Path             string           `json:"path"`
	At               string           `json:"at"`
	AccountIDs       []int64          `json:"account_ids"`
	NewFiles         string           `json:"new_files"`
	NewFilesFolder   *string          `json:"new_files_folder"`
	State            string           `json:"state"`
	CreatedBy        rewindPerson     `json:"created_by"`
	CreatedAt        string           `json:"created_at"`
	ReadyAt          *string          `json:"ready_at"`
	StartedAt        *string          `json:"started_at"`
	FinishedAt       *string          `json:"finished_at"`
	Error            *string          `json:"error"`
	RecordSince      *string          `json:"record_since"`
	Counts           map[string]int64 `json:"counts"`
	SelectedCount    int64            `json:"selected_count"`
	SelectedCounts   map[string]int64 `json:"selected_counts"`
	SelectedNewFiles map[string]int64 `json:"selected_new_files"`
	BytesNeeded      int64            `json:"bytes_needed"`
	BytesFree        *int64           `json:"bytes_free"`
	Progress         rewindProgress   `json:"progress"`
	OpID             int64            `json:"op_id"`
}

type rewindProgress struct {
	Done    int64 `json:"done"`
	Failed  int64 `json:"failed"`
	Skipped int64 `json:"skipped"`
	Total   int64 `json:"total"`
}

func rfc(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano) }

func rfcPtr(ms *int64) *string {
	if ms == nil {
		return nil
	}
	s := rfc(*ms)
	return &s
}

func textPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func only(from map[string]int64, keys ...string) map[string]int64 {
	out := make(map[string]int64, len(keys))
	for _, k := range keys {
		out[k] = from[k]
	}
	return out
}

func (h *Rewinds) views(r *http.Request, all []*model.Rewind) ([]rewindView, error) {
	ctx := r.Context()
	ids := make([]int64, 0, len(all))
	for _, x := range all {
		ids = append(ids, x.CreatedBy)
	}
	people := personNames(ctx, h.Store, ids)
	storages := map[int64]string{}
	out := make([]rewindView, 0, len(all))
	for _, x := range all {
		sum, err := h.Service.Shown(ctx, x)
		if err != nil {
			return nil, err
		}
		if _, ok := storages[x.StorageID]; !ok {
			if st, err := h.Store.GetStorage(ctx, x.StorageID); err == nil && st != nil {
				storages[x.StorageID] = st.Name
			}
		}
		v := rewindView{
			ID: x.ID, StorageID: x.StorageID, StorageName: storages[x.StorageID], Path: x.Path, At: rfc(x.AtMs),
			AccountIDs: append([]int64{}, x.AccountIDs...), NewFiles: x.NewFiles, NewFilesFolder: textPtr(x.NewFolder), State: x.State,
			CreatedBy: rewindPerson{ID: x.CreatedBy, Name: people[x.CreatedBy]}, CreatedAt: rfc(x.CreatedMs),
			ReadyAt: rfcPtr(x.ReadyMs), StartedAt: rfcPtr(x.StartedMs), FinishedAt: rfcPtr(x.FinishedMs), RecordSince: rfcPtr(x.RecordSince),
			Counts: only(sum.Counts, model.RewindItemRestore, model.RewindItemFromTrash, model.RewindItemCreated,
				model.RewindItemUncertain, model.RewindItemImpossible, model.RewindItemSkipped, model.RewindItemConflict),
			SelectedCount: sum.Selected,
			SelectedCounts: only(sum.SelectedBy, model.RewindItemRestore, model.RewindItemFromTrash, model.RewindItemCreated,
				model.RewindItemUncertain, model.RewindItemConflict),
			SelectedNewFiles: only(sum.SelectedNew, model.RewindToTrash, model.RewindToFolder, model.RewindKeep),
			BytesNeeded:      sum.BytesNeeded, BytesFree: x.BytesFree,
			Progress: rewindProgress{Done: sum.Done, Failed: sum.Failed, Skipped: sum.Left, Total: sum.Total},
			OpID:     x.OpID,
		}
		if x.Error != "" {
			v.Error = textPtr(apierr.Text(readerLang(r), x.Error, nil))
		}
		out = append(out, v)
	}
	return out, nil
}

func (h *Rewinds) write(w http.ResponseWriter, r *http.Request, id int64) {
	x, err := h.Store.GetRewind(r.Context(), id)
	if err == nil && x == nil {
		refuseRewind(w, r, "rewind_not_found")
		return
	}
	var vs []rewindView
	if err == nil {
		vs, err = h.views(r, []*model.Rewind{x})
	}
	if err != nil {
		writeInternal(w, r, "rewind", err)
		return
	}
	writeJSON(w, http.StatusOK, vs[0])
}

// Create → POST /api/admin/rewinds: a preview, worked out in the background.
func (h *Rewinds) Create(w http.ResponseWriter, r *http.Request) {
	if !h.mayLook(w, r) {
		return
	}
	var req struct {
		StorageID      int64   `json:"storage_id"`
		Path           string  `json:"path"`
		At             string  `json:"at"`
		AccountIDs     []int64 `json:"account_ids"`
		NewFiles       string  `json:"new_files"`
		NewFilesFolder string  `json:"new_files_folder"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	st := h.storage(w, r, req.StorageID)
	if st == nil {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, req.At)
	if err != nil || at.After(time.Now()) || at.Unix() <= 0 {
		writeError(w, r, http.StatusBadRequest, "rewind_moment_invalid", nil)
		return
	}
	x := &model.Rewind{StorageID: st.ID, Path: rewind.Clean(req.Path), AtMs: at.UnixMilli(), NewFiles: req.NewFiles,
		NewFolder: rewind.Clean(req.NewFilesFolder)}
	if x.NewFiles == "" {
		x.NewFiles = model.RewindToTrash
	}
	if syspath.Hidden(x.Path) || len(x.Path) > 2000 {
		writeError(w, r, http.StatusBadRequest, "rewind_path_invalid", nil)
		return
	}
	for _, id := range req.AccountIDs {
		if id > 0 && !slices.Contains(x.AccountIDs, id) {
			x.AccountIDs = append(x.AccountIDs, id)
		}
	}
	// ⚠ Not cut short, and a list of nobody is not a list of everybody.
	if len(x.AccountIDs) > rewindAccountsMax || (len(req.AccountIDs) > 0 && len(x.AccountIDs) == 0) {
		writeError(w, r, http.StatusBadRequest, "rewind_accounts_invalid", nil)
		return
	}
	if !h.newFiles(w, r, x.NewFiles, x) {
		return
	}
	if u := auth.UserFrom(r.Context()); u != nil {
		x.CreatedBy = u.ID
	}
	if err := h.Service.Preview(r.Context(), x); err != nil {
		h.fail(w, r, err)
		return
	}
	h.audited(r, x, st.Name)
	writeJSON(w, http.StatusAccepted, map[string]int64{"id": x.ID})
}

// newFiles refuses a choice for the new files that cannot be done.
func (h *Rewinds) newFiles(w http.ResponseWriter, r *http.Request, to string, x *model.Rewind) bool {
	switch to {
	case model.RewindToTrash, model.RewindKeep:
		return true
	case model.RewindToFolder:
	default:
		writeError(w, r, http.StatusBadRequest, "rewind_new_files_invalid", nil)
		return false
	}
	if x.NewFolder == "" {
		writeError(w, r, http.StatusBadRequest, "rewind_folder_required", nil)
		return false
	}
	var locks writegate.Locks
	if h.Service.ACL != nil {
		locks = h.Service.ACL.Locks(r.Context(), x.StorageID)
	}
	if syspath.Hidden(x.NewFolder) || len(x.NewFolder) > 1000 || writegate.Check(locks, 0, writegate.Writes(x.NewFolder)) != nil {
		writeError(w, r, http.StatusBadRequest, "rewind_folder_invalid", nil)
		return false
	}
	return true
}

func (h *Rewinds) audited(r *http.Request, x *model.Rewind, storage string) {
	ctx := r.Context()
	auth.SetAuditTarget(ctx, strconv.FormatInt(x.ID, 10), storage+":/"+strings.TrimPrefix(x.Path, "/"))
	auth.AddAuditDetail(ctx, "at", rfc(x.AtMs))
	if len(x.AccountIDs) > 0 {
		auth.AddAuditDetail(ctx, "account_ids", x.AccountIDs)
	}
}

func (h *Rewinds) fail(w http.ResponseWriter, r *http.Request, err error) {
	if code, _ := apierr.CodeOf(err); code != "" {
		refuseRewind(w, r, code)
		return
	}
	writeInternal(w, r, "rewind", err)
}

func pageOf(r *http.Request, usual int) (after int64, limit int) {
	after, _ = strconv.ParseInt(r.URL.Query().Get("cursor"), 10, 64)
	limit = queryInt(r, "limit")
	if limit <= 0 {
		limit = usual
	}
	return after, min(limit, rewindPageMax)
}

func cursorOf(id int64, more bool) *string {
	if !more {
		return nil
	}
	s := strconv.FormatInt(id, 10)
	return &s
}

// List → GET /api/admin/rewinds, the newest first.
func (h *Rewinds) List(w http.ResponseWriter, r *http.Request) {
	if !h.mayLook(w, r) {
		return
	}
	var in []int64 // nil: every storage
	if scope, confined := confinedScope(r.Context()); confined {
		in = []int64{}
		for _, id := range scope.StorageIDs {
			if rewindRefusal(r.Context(), h.Store, id) == "" {
				in = append(in, id)
			}
		}
	}
	before, limit := pageOf(r, 20)
	limit = min(limit, 100)
	all, err := h.Store.ListRewinds(r.Context(), in, before, limit+1)
	if err != nil {
		writeInternal(w, r, "rewinds", err)
		return
	}
	more := len(all) > limit
	all = all[:min(len(all), limit)]
	vs, err := h.views(r, all)
	if err != nil {
		writeInternal(w, r, "rewinds", err)
		return
	}
	var next *string
	if more {
		next = cursorOf(all[len(all)-1].ID, true)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": vs, "next_cursor": next})
}

// Get → GET /api/admin/rewinds/{id}.
func (h *Rewinds) Get(w http.ResponseWriter, r *http.Request) {
	if !h.mayLook(w, r) {
		return
	}
	if x := h.one(w, r); x != nil {
		h.write(w, r, x.ID)
	}
}

type rewindItemView struct {
	ID            int64          `json:"id"`
	NodeID        *int64         `json:"node_id"`
	Path          string         `json:"path"`
	Kind          string         `json:"kind"`
	Status        string         `json:"status"`
	Reason        string         `json:"reason"`
	ReasonText    string         `json:"reason_text"`
	VersionAt     *string        `json:"version_at"`
	SizeNow       int64          `json:"size_now"`
	SizeThen      *int64         `json:"size_then"`
	ChangedBy     []rewindPerson `json:"changed_by"`
	LastChangedAt *string        `json:"last_changed_at"`
	MovedFrom     *string        `json:"moved_from"`
	Selected      bool           `json:"selected"`
	NewFiles      *string        `json:"new_files"`
	Result        *string        `json:"result"`
	ResultText    *string        `json:"result_text"`
}

// rewindReason is a reason code in words.
func rewindReason(lang, code string) string {
	if code == "" {
		return ""
	}
	return srvtext.Text(lang, "server.rewind.reason."+code, nil)
}

// rewindOthers says which accounts besides the chosen ones changed the file, and
// when it was changed last on the reader's clock.
func rewindOthers(r *http.Request, lang string, x *model.Rewind, i *model.RewindItem, people map[int64]string) string {
	var names []string
	others := 0
	for _, id := range i.ChangedBy {
		if slices.Contains(x.AccountIDs, id) {
			continue
		}
		if others++; people[id] != "" {
			names = append(names, people[id])
		}
	}
	vars := map[string]string{"names": strings.Join(names, ", "), "when": rewindClock(r, time.UnixMilli(i.LastMs))}
	switch {
	case others == 0 || len(names) < others:
		return rewindReason(lang, i.Reason)
	case others > 3:
		vars["count"] = strconv.Itoa(others)
		return srvtext.Text(lang, "server.rewind.reason.more_accounts", vars)
	}
	return srvtext.Text(lang, "server.rewind.reason.other_accounts", vars)
}

// rewindClock is a moment in the zone the page was set to (?tz=), else on the
// reader's own clock.
func rewindClock(r *http.Request, t time.Time) string {
	if name := r.URL.Query().Get("tz"); name != "" && name != "Local" {
		if loc, err := time.LoadLocation(name); err == nil {
			return t.In(loc).Format("2006-01-02 15:04")
		}
	}
	return readerClock(r, t)
}

func (h *Rewinds) itemViews(r *http.Request, x *model.Rewind, items []*model.RewindItem) []rewindItemView {
	ctx, lang := r.Context(), readerLang(r)
	var ids []int64
	for _, i := range items {
		ids = append(ids, i.ChangedBy...)
	}
	people := personNames(ctx, h.Store, ids)
	out := make([]rewindItemView, 0, len(items))
	for _, i := range items {
		v := rewindItemView{ID: i.ID, Path: i.Path, Kind: i.Kind, Status: i.Status, Reason: i.Reason, ReasonText: rewindReason(lang, i.Reason),
			VersionAt: rfcPtr(i.VersionMs), SizeNow: i.SizeNow, SizeThen: i.SizeThen, ChangedBy: []rewindPerson{},
			MovedFrom: textPtr(i.MovedFrom), Selected: i.Selected, NewFiles: textPtr(i.NewFiles), Result: textPtr(i.Result),
			ResultText: textPtr(rewindReason(lang, i.ResultReason))}
		if i.SeenPath != "" || i.Kind == "folder" && i.Status == model.RewindItemSkipped {
			node := i.NodeID
			v.NodeID = &node // it still has a row
		}
		if i.Reason == "other_account" {
			v.ReasonText = rewindOthers(r, lang, x, i, people)
		}
		if i.LastMs > 0 {
			v.LastChangedAt = rfcPtr(&i.LastMs)
		}
		for _, id := range i.ChangedBy {
			v.ChangedBy = append(v.ChangedBy, rewindPerson{ID: id, Name: people[id]})
		}
		out = append(out, v)
	}
	return out
}

var (
	rewindStatuses = []string{model.RewindItemRestore, model.RewindItemFromTrash, model.RewindItemCreated, model.RewindItemUncertain,
		model.RewindItemImpossible, model.RewindItemSkipped, model.RewindItemConflict}
	rewindResults = []string{model.RewindItemPending, model.RewindItemStarted, model.RewindItemDone, model.RewindItemLeft, model.RewindItemFailed}
)

// Items → GET /api/admin/rewinds/{id}/items.
func (h *Rewinds) Items(w http.ResponseWriter, r *http.Request) {
	if !h.mayLook(w, r) {
		return
	}
	x := h.one(w, r)
	if x == nil {
		return
	}
	p := r.URL.Query()
	q := model.RewindItemQuery{Status: p.Get("status"), Result: p.Get("result"), Q: p.Get("q")}
	if q.Status != "" && !slices.Contains(rewindStatuses, q.Status) || q.Result != "" && !slices.Contains(rewindResults, q.Result) {
		writeError(w, r, http.StatusBadRequest, "rewind_filter_invalid", nil)
		return
	}
	if s := p.Get("selected"); s != "" {
		b, err := strconv.ParseBool(s)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "rewind_filter_invalid", nil)
			return
		}
		q.Selected = &b
	}
	var limit int
	q.After, limit = pageOf(r, 100)
	q.Limit = limit + 1
	items, err := h.Store.ListRewindItems(r.Context(), x.ID, q)
	if err != nil {
		writeInternal(w, r, "rewind items", err)
		return
	}
	more := len(items) > limit
	items = items[:min(len(items), limit)]
	var next *string
	if more {
		next = cursorOf(items[len(items)-1].ID, true)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": h.itemViews(r, x, items), "next_cursor": next})
}

// Change → PATCH /api/admin/rewinds/{id}/items: selects files, and says where
// new ones go.
func (h *Rewinds) Change(w http.ResponseWriter, r *http.Request) {
	if !h.mayAct(w, r) {
		return
	}
	x := h.one(w, r)
	if x == nil {
		return
	}
	var req struct {
		IDs    *[]int64 `json:"ids"`
		Filter *struct {
			Status string `json:"status"`
			Q      string `json:"q"`
		} `json:"filter"`
		Selected *bool  `json:"selected"`
		NewFiles string `json:"new_files"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	// ⚠ Exactly one of the two: a request that names neither is not one about
	// every file.
	if (req.IDs == nil) == (req.Filter == nil) || (req.Selected == nil && req.NewFiles == "") ||
		(req.IDs != nil && len(*req.IDs) > rewindIDsMax) ||
		(req.Filter != nil && req.Filter.Status != "" && !slices.Contains(rewindStatuses, req.Filter.Status)) {
		writeError(w, r, http.StatusBadRequest, "rewind_filter_invalid", nil)
		return
	}
	if x.State != model.RewindReady {
		refuseRewind(w, r, "rewind_state")
		return
	}
	if req.NewFiles != "" && !h.newFiles(w, r, req.NewFiles, x) {
		return
	}
	var q model.RewindItemQuery
	if req.IDs != nil {
		q.IDs = append([]int64{}, *req.IDs...)
	} else {
		q.Status, q.Q = req.Filter.Status, req.Filter.Q
	}
	n, err := h.Store.ChangeRewindItems(r.Context(), x.ID, q, req.Selected, req.NewFiles)
	if err != nil {
		writeInternal(w, r, "rewind items", err)
		return
	}
	auth.AddAuditDetail(r.Context(), "changed", n)
	writeJSON(w, http.StatusOK, map[string]int64{"changed": n})
}

func (h *Rewinds) act(do func(ctx context.Context, x *model.Rewind) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.mayAct(w, r) {
			return
		}
		x := h.one(w, r)
		if x == nil {
			return
		}
		if err := do(r.Context(), x); err != nil {
			h.fail(w, r, err)
			return
		}
		name := ""
		if st, err := h.Store.GetStorage(r.Context(), x.StorageID); err == nil && st != nil {
			name = st.Name
		}
		h.audited(r, x, name)
		h.write(w, r, x.ID)
	}
}

// Start → POST /api/admin/rewinds/{id}/start.
func (h *Rewinds) Start(w http.ResponseWriter, r *http.Request) {
	h.act(func(ctx context.Context, x *model.Rewind) error { return h.Service.Start(ctx, x) })(w, r)
}

// Stop → POST /api/admin/rewinds/{id}/stop.
func (h *Rewinds) Stop(w http.ResponseWriter, r *http.Request) {
	h.act(func(ctx context.Context, x *model.Rewind) error { return h.Service.Stop(ctx, x) })(w, r)
}

// Resume → POST /api/admin/rewinds/{id}/resume.
func (h *Rewinds) Resume(w http.ResponseWriter, r *http.Request) {
	h.act(func(ctx context.Context, x *model.Rewind) error { return h.Service.Resume(ctx, x) })(w, r)
}

// Delete → DELETE /api/admin/rewinds/{id}, a preview nobody started.
func (h *Rewinds) Delete(w http.ResponseWriter, r *http.Request) {
	if !h.mayAct(w, r) {
		return
	}
	x := h.one(w, r)
	if x == nil {
		return
	}
	if err := h.Service.Drop(r.Context(), x); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Report → GET /api/admin/rewinds/{id}/report.csv: every file, read a page at a
// time.
func (h *Rewinds) Report(w http.ResponseWriter, r *http.Request) {
	if !h.mayLook(w, r) {
		return
	}
	x := h.one(w, r)
	if x == nil {
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="rewind-`+strconv.FormatInt(x.ID, 10)+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"path", "kind", "status", "reason", "selected", "version_at", "size_now", "size_then", "changed_by",
		"last_changed_at", "moved_from", "new_files", "result", "result_reason"})
	text := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for after := int64(0); ; {
		items, err := h.Store.ListRewindItems(r.Context(), x.ID, model.RewindItemQuery{After: after, Limit: rewindPageMax})
		if err != nil {
			slog.Warn("rewind: the report ended early", slog.Int64("rewind", x.ID), slog.String("err", err.Error()))
			break
		}
		if len(items) == 0 {
			break
		}
		after = items[len(items)-1].ID
		for _, v := range h.itemViews(r, x, items) {
			names := make([]string, 0, len(v.ChangedBy))
			for _, p := range v.ChangedBy {
				names = append(names, p.Name)
			}
			_ = cw.Write([]string{csvCell(v.Path), v.Kind, v.Status, csvCell(v.ReasonText), strconv.FormatBool(v.Selected), text(v.VersionAt),
				strconv.FormatInt(v.SizeNow, 10), intOrEmpty(v.SizeThen), csvCell(strings.Join(names, ", ")), text(v.LastChangedAt),
				csvCell(text(v.MovedFrom)), text(v.NewFiles), text(v.Result), text(v.ResultText)})
		}
		if cw.Flush(); cw.Error() != nil {
			return
		}
	}
	cw.Flush()
}

// place is the storage and folder a question is about; nil once refused.
func (h *Rewinds) place(w http.ResponseWriter, r *http.Request) (*model.Storage, string) {
	if !h.mayLook(w, r) {
		return nil, ""
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("storage_id"), 10, 64)
	return h.storage(w, r, id), rewind.Clean(r.URL.Query().Get("path"))
}

func queryTime(r *http.Request, key string, usual time.Time) (time.Time, bool) {
	s := r.URL.Query().Get(key)
	if s == "" {
		return usual, true
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// Timeline → GET /api/admin/rewinds/timeline: what happened, by the hour.
func (h *Rewinds) Timeline(w http.ResponseWriter, r *http.Request) {
	st, dir := h.place(w, r)
	if st == nil {
		return
	}
	to, ok := queryTime(r, "to", time.Now())
	from, ok2 := queryTime(r, "from", to.Add(-timelineDays*24*time.Hour))
	if !ok || !ok2 || !from.Before(to) {
		writeError(w, r, http.StatusBadRequest, "rewind_moment_invalid", nil)
		return
	}
	if oldest := to.Add(-timelineDaysMax * 24 * time.Hour); from.Before(oldest) {
		from = oldest
	}
	ctx := r.Context()
	hours, err := h.Store.ListRewindHours(ctx, st.ID, dir, from.UnixMilli(), to.UnixMilli())
	var gaps [][2]int64
	if err == nil {
		gaps, err = h.Store.RewindGaps(ctx, st.ID, from.UnixMilli())
	}
	if err != nil {
		writeInternal(w, r, "rewind timeline", err)
		return
	}
	type gap struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	type hour struct {
		At       string `json:"at"`
		Modified int64  `json:"modified"`
		Deleted  int64  `json:"deleted"`
		Created  int64  `json:"created"`
		Renamed  int64  `json:"renamed"`
	}
	gs, hs := make([]gap, 0, len(gaps)), make([]hour, 0, len(hours))
	for _, g := range gaps {
		if g[0] <= to.UnixMilli() {
			gs = append(gs, gap{From: rfc(max(g[0], from.UnixMilli())), To: rfc(g[1])})
		}
	}
	for _, x := range hours {
		hs = append(hs, hour{At: rfc(x.AtMs), Modified: x.Modified, Deleted: x.Deleted, Created: x.Created, Renamed: x.Renamed})
	}
	writeJSON(w, http.StatusOK, map[string]any{"record_since": rfcPtr(h.Service.RecordSince(ctx)), "gaps": gs, "hours": hs})
}

// Accounts → GET /api/admin/rewinds/accounts: who changed something since.
func (h *Rewinds) Accounts(w http.ResponseWriter, r *http.Request) {
	st, dir := h.place(w, r)
	if st == nil {
		return
	}
	at, ok := queryTime(r, "at", time.Time{})
	if !ok || at.IsZero() {
		writeError(w, r, http.StatusBadRequest, "rewind_moment_invalid", nil)
		return
	}
	ctx := r.Context()
	all, err := h.Store.ListRewindAccounts(ctx, st.ID, dir, at.UnixMilli(), 500)
	if err != nil {
		writeInternal(w, r, "rewind accounts", err)
		return
	}
	type account struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Email   string `json:"email"`
		Changes int64  `json:"changes"`
		LastAt  string `json:"last_at"`
	}
	ids := make([]int64, len(all))
	for i, a := range all {
		ids[i] = a.UserID
	}
	people := personNames(ctx, h.Store, ids)
	scope, confined := confinedScope(ctx)
	out := make([]account, 0, len(all))
	for _, a := range all {
		v := account{ID: a.UserID, Name: people[a.UserID], Changes: a.Changes, LastAt: rfc(a.LastMs)}
		u, err := h.Store.GetUser(ctx, a.UserID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			writeInternal(w, r, "rewind accounts", err)
			return
		}
		// The address of somebody outside the tenant (the operator's people)
		// is not the tenant's to read.
		if err == nil && u != nil && (!confined || (u.ProviderID != nil && *u.ProviderID == scope.ProviderID)) {
			v.Email = u.Email
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}
