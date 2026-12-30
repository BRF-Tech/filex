package handlers

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/realtime"
)

// ── Who may be in an encrypted folder's channel (#630) ──────────────────
//
// The hub passes sealed notes between the members of an encrypted folder
// (realtime/e2enote.go). This file decides who is one, and goes on deciding:
// a mount stays connected for days, and a person whose access was taken back
// must stop hearing who works on what.

// e2eRecheckEvery (nanoseconds) is how often a membership is asked again: the
// upper bound on how long it outlives the right it was given by, whatever took
// that right (a grant, a role, a token, the storage's tenant, the folder's
// encryption). A change made through filex is asked about at once
// (Client.AccessNews). The co-editing relay asks as often (coeditTouchEvery).
// Atomic so a test can shorten it.
var e2eRecheckEvery atomic.Int64

func init() { e2eRecheckEvery.Store(int64(15 * time.Second)) }

// handleE2EJoin makes the connection a member of the encrypted folder at
// rawPath, or answers `e2e.left` with the reason. It always answers: a client
// that hears nothing is talking to a server without the channel.
func (h *WS) handleE2EJoin(client *realtime.Client, rawPath string) {
	// Not the socket's context: it carries the rights of the moment it opened.
	storageID, dir, reason := h.resolveE2E(context.Background(), client, rawPath)
	if reason == "" {
		reason = h.Hub.JoinE2E(client, storageID, dir, rawPath)
	}
	if reason != "" {
		h.sendE2ELeft(client, rawPath, reason)
	}
}

// handleE2ENote passes a member's sealed note on. A refused one is answered
// with an error frame; the sender may have been taken out a moment ago.
func (h *WS) handleE2ENote(client *realtime.Client, rawPath string, data []byte) {
	var n realtime.E2ENote
	reason := realtime.E2EMalformed
	if json.Unmarshal(data, &n) == nil {
		reason = h.Hub.NoteE2E(client, rawPath, n)
	}
	if reason != "" {
		h.sendError(client, rawPath, reason)
	}
}

// resolveE2E answers which encrypted folder rawPath is and whether the
// connection may be a member of it NOW, or why not: "forbidden", "not_found",
// "not_encrypted" (it is not the root of an encrypted folder) or "unavailable"
// (the catalogue could not be read).
//
// ⚠ The person, their token and their tenant are read from the rows each time,
// never taken from the socket's context: that context is the moment the socket
// opened. A demoted administrator, a storage moved to another tenant and a
// deleted token all look unchanged in it. folderAsker is the one door of every
// subscription (ws_members.go).
//
// ⚠ Whether the folder is encrypted is told only to somebody who may read it.
func (h *WS) resolveE2E(ctx context.Context, client *realtime.Client, rawPath string) (storageID int64, dir, reason string) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ask := h.askAs(cctx, client.UserID, client.TokenID)
	storageID, dir, reason = ask.folder(client, rawPath)
	if ask.err != nil {
		return 0, "", "unavailable"
	}
	if reason != "" {
		return 0, "", reason
	}
	encrypted, err := e2e.RootOrErr(ask.ctx, h.Store, storageID, dir)
	if err != nil {
		return 0, "", "unavailable"
	}
	if !encrypted {
		return 0, "", "not_encrypted"
	}
	return storageID, dir, ""
}

// holdE2E asks again, for as long as the socket is open, whether it may still
// be a member of each encrypted folder it joined, and takes it out of the ones
// it may not (`e2e.left`). The socket itself stays: it is also the person's
// live listing, in folders they still have.
//
// A question that fails counts as no, like the co-editing relay's
// (CoEdit.stillAllowed): the client may join again, and a note is only news.
func (h *WS) holdE2E(ctx context.Context, client *realtime.Client) {
	t := time.NewTicker(time.Duration(e2eRecheckEvery.Load()))
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-client.AccessNews():
		}
		for _, m := range h.Hub.E2EMemberships(client) {
			storageID, dir, reason := h.resolveE2E(ctx, client, m.Path)
			if ctx.Err() != nil {
				return
			}
			if reason == "" && realtime.RoomKey(storageID, dir) != realtime.RoomKey(m.StorageID, m.Dir) {
				// The name is another storage's now.
				reason = "not_found"
			}
			if reason != "" {
				h.Hub.DropE2E(client, m, reason)
			}
		}
	}
}

func (h *WS) sendE2ELeft(client *realtime.Client, path, reason string) {
	frame, err := json.Marshal(map[string]string{"type": "e2e.left", "path": path, "error": reason})
	if err != nil {
		return
	}
	select {
	case client.Send <- frame:
	default:
	}
}
