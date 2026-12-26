package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/brf-tech/filex/backend/internal/db"
)

// SavedSearches is independent of index availability: even with search paused,
// the caller should still be able to remove their personal queries.
func (h *Search) SavedSearches(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	u, ok := panelCaller(w, r)
	if !ok {
		return
	}
	// A confined/app identity must not learn personal queries or paths outside its root.
	if !draftsFor(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	store := h.Store
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	var err error
	switch r.Method {
	case http.MethodGet:
		var rows []db.SavedSearch
		rows, err = store.SavedSearchList(ctx, u.ID)
		if err == nil {
			writeJSON(w, 200, map[string]any{"searches": rows})
			return
		}
	case http.MethodDelete:
		err = store.SavedSearchDelete(ctx, u.ID, id)
		if err == nil {
			w.WriteHeader(204)
			return
		}
	case http.MethodPost, http.MethodPut:
		var row db.SavedSearch
		if !decodeSmall(w, r, &row) {
			return
		}
		row.Name = strings.TrimSpace(row.Name)
		row.Query = strings.TrimSpace(row.Query)
		if row.Scope == "" {
			row.Scope = "name"
		}
		if len(row.Filters) == 0 {
			row.Filters = json.RawMessage(`{}`)
		}
		if !validSavedSearch(row) {
			writeJSON(w, 400, map[string]string{"error": "invalid_saved_search"})
			return
		}
		create := r.Method == http.MethodPost
		status := 200
		if create {
			id = uuid.NewString()
			status = 201
		}
		row.ID = id
		err = store.SavedSearchWrite(ctx, u.ID, row, create)
		if err == nil {
			writeJSON(w, status, row)
			return
		}
	default:
		w.WriteHeader(405)
		return
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeJSON(w, 404, map[string]string{"error": "not_found"})
	case errors.Is(err, db.ErrSavedSearchFull):
		writeJSON(w, 409, map[string]string{"error": "saved_search_limit"})
	default:
		writeInternal(w, nil, "saved searches", err)
	}
}

func validSavedSearch(s db.SavedSearch) bool {
	if s.Name == "" || utf8.RuneCountInString(s.Name) > 255 || len(s.Query) > 4096 || len(s.Target) > 4096 || len(s.Filters) > 8192 || strings.ContainsRune(s.Name+s.Query+s.Target, 0) {
		return false
	}
	if s.Scope != "name" && s.Scope != "content" && s.Scope != "all" && s.Scope != "meaning" {
		return false
	}
	var fields map[string]any
	if json.Unmarshal(s.Filters, &fields) != nil || fields == nil {
		return false
	}
	for k, v := range fields {
		switch k {
		case "type", "modified", "size", "name", "aroundDate", "aroundSpan", "pathMode", "pathBase", "people":
			if _, ok := v.(string); !ok {
				return false
			}
		case "sizeMin", "sizeMax":
			if n, ok := v.(float64); v != nil && (!ok || n < 0) {
				return false
			}
		default:
			return false
		}
	}
	return s.Query != ""
}
