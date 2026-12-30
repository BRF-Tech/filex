// Package handlers — file_activity.go
//
// The File activity page (GitHub #191; task #519): the file activity log
// (internal/activity), read-only.
//
//	GET /api/admin/file-activity      one page, newest first, with the filters'
//	                                  options and the writer's counters
//	GET /api/admin/file-activity.csv  every row of the same filter, streamed
//
// Filters: from, to (RFC 3339), user (part of the address), user_id,
// storage_id, path (part of the path or the destination), action and
// protocol (comma lists), result, tenant_id (the platform operator only),
// page, page_size.
//
// ⚠⚠ A tenant administrator reads their tenant's rows and nothing else, and
// the tenant is a condition of the query (activity.Query.TenantID): pages are
// full and the total counts the tenant's rows. The platform operator reads
// every row and may narrow to one tenant. There is no endpoint that changes or
// deletes a row.
package handlers

import (
	"context"
	"encoding/csv"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// FileActivity serves the File activity page.
type FileActivity struct {
	Store db.Store
	// Rec reads the log. nil: an empty log (a router built without one).
	Rec *activity.Recorder
	// DemoMode hides the visitors' addresses, as the Audit page does.
	DemoMode bool
}

// csvMaxRows bounds one export. A log of more rows than this is exported a
// period at a time (the from/to filters).
const csvMaxRows = 1_000_000

// activityRow is one row as the page reads it: the row, and what it says in
// the reader's language.
type activityRow struct {
	activity.Entry
	UserName      string `json:"user_name,omitempty"`
	StorageName   string `json:"storage_name,omitempty"`
	ActionLabel   string `json:"action_label"`
	ProtocolLabel string `json:"protocol_label"`
	ClientLabel   string `json:"client_label,omitempty"`
	ResultLabel   string `json:"result_label"`
}

type activityOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type activityIDOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// rec is the log the page reads: the one the router was given, else the one
// Record writes to (a test that starts its own).
func (h *FileActivity) rec() *activity.Recorder {
	if h.Rec != nil {
		return h.Rec
	}
	return activity.Default()
}

// query is the request's filter, with the caller's tenant in it.
func (h *FileActivity) query(r *http.Request) activity.Query {
	q := r.URL.Query()
	out := activity.Query{
		User:      q.Get("user"),
		Path:      q.Get("path"),
		Actions:   splitList(q.Get("action")),
		Protocols: splitList(q.Get("protocol")),
		Clients:   splitList(q.Get("client")),
		Result:    q.Get("result"),
	}
	parseTime := func(v string) *time.Time {
		if v == "" {
			return nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return &t
		}
		return nil
	}
	out.From, out.To = parseTime(q.Get("from")), parseTime(q.Get("to"))
	parseID := func(v string) *int64 {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return &n
		}
		return nil
	}
	out.UserID = parseID(q.Get("user_id"))
	out.StorageID = parseID(q.Get("storage_id"))
	if t := auditTenant(r.Context()); t != nil {
		// A tenant administrator: their tenant, whatever the request says.
		out.TenantID = t
	} else {
		out.TenantID = parseID(q.Get("tenant_id"))
	}
	return out
}

// List → GET /api/admin/file-activity.
func (h *FileActivity) List(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := h.query(r)
	page := max(queryInt(r, "page"), 1)
	size := queryInt(r, "page_size")
	if size <= 0 || size > 500 {
		size = 50
	}
	q.Limit, q.Offset = size, (page-1)*size
	rows, total, err := h.rec().List(ctx, q)
	if err != nil {
		writeInternal(w, r, "file activity", err)
		return
	}
	lang := readerLang(r)
	storages := h.storageNames(ctx, r)
	items := h.decorate(ctx, lang, rows, storages)

	opts := make([]activityIDOption, 0, len(storages))
	for id, name := range storages {
		opts = append(opts, activityIDOption{ID: id, Name: name})
	}
	sort.Slice(opts, func(i, j int) bool { return strings.ToLower(opts[i].Name) < strings.ToLower(opts[j].Name) })

	body := map[string]any{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": size,
		"actions":   activityOptions(lang, "action", activity.Actions),
		"protocols": activityOptions(lang, "protocol", activity.Protocols),
		"clients":   activityOptions(lang, "client", activity.Clients),
		"results":   activityOptions(lang, "result", []string{activity.ResultOK, activity.ResultError}),
		"storages":  opts,
		// The writer's counters since the server started: rows lost because
		// it fell behind are counted, never hidden (also on /metrics).
		"stats": h.rec().Stats(),
	}
	if s, ok := tenant.FromContext(ctx); ok && s != nil && s.IsSupertenant {
		body["tenants"] = h.tenantOptions(ctx)
	}
	writeJSON(w, http.StatusOK, body)
}

// CSV → GET /api/admin/file-activity.csv: the rows of the filter, newest
// first, written as they are read.
func (h *FileActivity) CSV(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := h.query(r)
	storages := h.storageNames(ctx, r)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="file-activity-`+time.Now().UTC().Format("20060102-150405")+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "time", "tenant_id", "user", "credential", "ip", "protocol", "action",
		"storage", "path", "destination", "size_before", "size_after", "version", "result", "client"})
	n := 0
	err := h.rec().Each(ctx, q, csvMaxRows, func(e activity.Entry) error {
		if h.DemoMode {
			e.IP = maskAddress(e.IP)
		}
		rec := []string{
			strconv.FormatInt(e.ID, 10), e.At.UTC().Format(time.RFC3339), intOrEmpty(e.TenantID),
			csvCell(e.User), csvCell(e.Credential), e.IP, e.Protocol, e.Action,
			csvCell(storageLabel(storages, e.StorageID)), csvCell(e.Path), csvCell(e.DestPath),
			intOrEmpty(e.SizeBefore), intOrEmpty(e.SizeAfter), csvCell(e.Version), e.Result, e.Client,
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
		n++
		if n%500 == 0 {
			cw.Flush()
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		return cw.Error()
	})
	cw.Flush()
	if err != nil {
		// The header is out; a broken export ends short, and says so in the
		// log rather than in a body that is already a CSV.
		slog.Warn("file activity: export ended early", slog.Int("rows", n), slog.String("err", err.Error()))
	}
}

// csvCell keeps a value a spreadsheet would run as a formula (=, +, -, @ at
// the start) a value: it is prefixed with an apostrophe.
func csvCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func intOrEmpty(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

func storageLabel(names map[int64]string, id *int64) string {
	if id == nil {
		return ""
	}
	if n, ok := names[*id]; ok {
		return n
	}
	return strconv.FormatInt(*id, 10)
}

// storageNames is every storage the caller's tenant reaches, by id.
func (h *FileActivity) storageNames(ctx context.Context, r *http.Request) map[int64]string {
	out := map[int64]string{}
	if h.Store == nil {
		return out
	}
	list, err := h.Store.ListStorages(ctx)
	if err != nil {
		return out
	}
	for _, s := range list {
		if s != nil && ownsStorageQuiet(r, s.ID) {
			out[s.ID] = s.Name
		}
	}
	return out
}

func (h *FileActivity) tenantOptions(ctx context.Context) []activityIDOption {
	out := []activityIDOption{}
	if h.Store == nil {
		return out
	}
	list, err := h.Store.ListProviders(ctx)
	if err != nil {
		return out
	}
	for _, p := range list {
		if p != nil {
			out = append(out, activityIDOption{ID: p.ID, Name: p.Name})
		}
	}
	return out
}

// decorate says each row in the reader's language, names the person and the
// storage, and hides the addresses on a demo.
func (h *FileActivity) decorate(ctx context.Context, lang string, rows []activity.Entry, storages map[int64]string) []activityRow {
	ids := make([]int64, 0, len(rows))
	for _, e := range rows {
		if e.UserID != nil {
			ids = append(ids, *e.UserID)
		}
	}
	names := map[int64]string{}
	if h.Store != nil {
		names = personNames(ctx, h.Store, ids)
	}
	out := make([]activityRow, 0, len(rows))
	for _, e := range rows {
		if h.DemoMode {
			e.IP = maskAddress(e.IP)
		}
		row := activityRow{
			Entry:         e,
			ActionLabel:   activityWord(lang, "action", e.Action),
			ProtocolLabel: activityWord(lang, "protocol", e.Protocol),
			ClientLabel:   activityWord(lang, "client", e.Client),
			ResultLabel:   activityWord(lang, "result", e.Result),
		}
		if e.UserID != nil {
			row.UserName = names[*e.UserID]
		}
		if e.StorageID != nil {
			row.StorageName = storages[*e.StorageID]
		}
		out = append(out, row)
	}
	return out
}

// activityWord is a stored value in words (server.activity.<kind>.<value>),
// or the value itself when the catalogue has none.
func activityWord(lang, kind, value string) string {
	key := "server.activity." + kind + "." + value
	if value == "" || !srvtext.Has(key) {
		return value
	}
	return srvtext.Text(lang, key, nil)
}

func activityOptions(lang, kind string, values []string) []activityOption {
	out := make([]activityOption, 0, len(values))
	for _, v := range values {
		out = append(out, activityOption{Value: v, Label: activityWord(lang, kind, v)})
	}
	return out
}
