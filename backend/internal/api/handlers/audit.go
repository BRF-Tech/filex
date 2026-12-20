// Package handlers — audit.go
//
// GET /api/admin/audit?user_id=&action=&from=&to=&limit=50&offset=0
package handlers

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/brf-tech/filex/backend/internal/db"
)

// Audit handles /api/admin/audit.
type Audit struct {
	Store db.Store
	// DemoMode marks a public playground, where this page is readable by
	// whoever read the credentials off the landing page - and the addresses
	// (and the names typed at the sign-in form) in it belong to the other
	// visitors. See demoMask.
	DemoMode bool
}

// NewAudit constructs the handler.
func NewAudit(store db.Store) *Audit { return &Audit{Store: store} }

// auditTenant is the tenant whose rows a caller of the Audit page (and the
// dashboard's Recent activity) reads: a tenant administrator their own
// tenant's - rows written for it (audit_log.tenant_id), with their system
// rows staying the platform operator's (docs/MULTI-TENANCY.md §9) - and nil,
// every row, for the platform operator and an install without tenants. A
// request whose tenant could not be resolved carries tenant.DenyAll, whose
// provider 0 matches no row.
//
// ⚠⚠ The tenant is a condition of the query (db.AuditQuery.TenantID), and
// it is the tenant the row was written for, never who the account belongs to
// today. The page used to be read first and then cut down to "today's users
// of my tenant" in Go: it came back short or empty and its total counted the
// page (GitHub #191).
func auditTenant(ctx context.Context) *int64 {
	scope, confined := confinedScope(ctx)
	if !confined {
		return nil
	}
	id := scope.ProviderID
	return &id
}

// List returns paginated audit entries with optional filters.
func (h *Audit) List(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()

	var userID *int64
	if v := q.Get("user_id"); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			userID = &id
		}
	}
	action := q.Get("action")

	var from, to *time.Time
	if v := q.Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = &t
		}
	}
	if v := q.Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = &t
		}
	}

	limit := 50
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	offset := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}

	entries, total, err := h.Store.ListAuditPage(ctx, db.AuditQuery{
		UserID: userID, Action: action, From: from, To: to,
		TenantID: auditTenant(ctx), Limit: limit, Offset: offset,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if entries == nil {
		entries = []*db.AuditEntryWithUser{}
	}
	// Who acted, as every screen names a person (model.PersonLabel), and
	// WHICH thing the row is about, in words (handlers/audit_targets.go).
	namer := newAuditNamer(ctx, h.Store)
	ids := make([]int64, 0, len(entries))
	for _, e := range entries {
		if e != nil && e.Entry != nil && e.Entry.UserID != nil {
			ids = append(ids, *e.Entry.UserID)
		}
	}
	names := personNames(ctx, h.Store, ids)
	for _, e := range entries {
		if e == nil {
			continue
		}
		e.TargetName = namer.name(e.Entry)
		if e.Entry != nil && e.Entry.UserID != nil {
			e.UserName = names[*e.Entry.UserID]
		}
	}
	if h.DemoMode {
		newDemoMask(ctx, h.Store).auditRows(entries)
	}
	// Each row in words, in the reader's language (audit_label.go) - after
	// the demo mask, so a masked address is said, never printed.
	lang := readerLang(r)
	for _, e := range entries {
		if e == nil || e.Entry == nil {
			continue
		}
		e.Label = auditActionLabel(lang, e.Entry.Action)
		e.TargetLabel = auditTargetLabel(lang, e.Entry.TargetType, e.Entry.TargetID, e.TargetName)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"total":   total,
		"limit":   limit,
		"offset":  offset,
		// The "What" filter: every resource a row can be written under, in
		// the reader's language, with the prefixes the `action` filter takes.
		"resources": auditResourceOptions(lang),
	})
}
