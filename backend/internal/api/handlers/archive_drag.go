package handlers

import (
	"context"
	"net/http"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
)

// A hover stores only the requested roots, never a listing. Pin storage IDs
// too: an adapter name (or the default adapter) can change before drop.
type dragArchive struct {
	paths        []string
	storageIDs   []int64
	hostProvider int64
	session      func(context.Context) bool
}

func (a *Archive) mintDragArchive(w http.ResponseWriter, r *http.Request, req archiveDownloadRequest) {
	ctx := r.Context()
	owner := auth.UserFrom(ctx)
	if owner == nil || owner.ID <= 0 {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if len(req.Paths) > archiveMaxMembers {
		http.Error(w, "too many paths", http.StatusRequestEntityTooLarge)
		return
	}
	// The browser download stack cannot repeat the Authorization header.
	// As for media streams, check the original session at use, not a cookie
	// from a possibly different account arriving on the public GET.
	grant := mediaGrantOf(r, a.Store)
	if grant.TokenID == 0 && grant.Session == nil {
		http.Error(w, "invalid session", http.StatusForbidden)
		return
	}
	drag := &dragArchive{paths: req.Paths, hostProvider: a.hostProvider(r), session: grant.Session}
	for _, raw := range req.Paths {
		id, rel, err := a.resolveStorage(ctx, 0, raw)
		if err != nil || rel == "" {
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
		if sealedFor(ctx, rel) {
			http.NotFound(w, r)
			return
		}
		if !a.allowArchiveSource(w, r, id, rel, raw) {
			return
		}
		drag.storageIDs = append(drag.storageIDs, id)
	}
	const ttl = time.Minute
	ticket := &archiveTicket{
		Name: ArchiveName(req.Paths, req.Name), Owner: owner, TokenID: grant.TokenID,
		ExpiresAt: time.Now().Add(ttl), Drag: drag,
	}
	tok, err := a.Tickets.mint(ticket)
	if err != nil {
		writeInternal(w, r, "mintDragArchive", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, archiveDownloadInfo{
		URL: "/z/" + tok, Ticket: tok, Name: ticket.Name, Mode: "drag-zip",
		TTLSeconds: int(ttl / time.Second), ExpiresAt: ticket.ExpiresAt.UTC().Format(time.RFC3339),
	})
}
