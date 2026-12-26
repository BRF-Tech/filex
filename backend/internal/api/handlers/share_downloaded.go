package handlers

import (
	"log/slog"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
)

// tellDownloaded tells sh's creator that their link was downloaded, once: for
// the FIRST download, and only when they asked for it as they made the link
// (Share.DownloadNotice). node is the shared item - for a file taken out of a
// shared folder, the folder.
//
// Call it when the bytes start to leave, never before: a slot that is handed
// back (the storage did not answer) is not a download. Not for a preview
// (?inline=1, a gallery tile, an app's viewer), and a HEAD takes nothing.
//
// The notice says nothing about who downloaded: a public link has no name for
// its visitor, and an address is not something to put in a bell.
func (h *Share) tellDownloaded(r *http.Request, sh *model.Share, node *model.Node) {
	if r.Method == http.MethodHead || node == nil {
		return
	}
	first, err := h.Service.ClaimDownloadNotice(r.Context(), sh)
	if err != nil {
		slog.Warn("share: first download notice", slog.Int64("share", sh.ID), slog.String("err", err.Error()))
		return
	}
	if !first {
		return
	}
	target := notify.FileTarget(node.Path)
	if node.Type == model.NodeTypeDirectory {
		target = notify.DirTarget(node.Path)
	}
	emitFileEvent(r.Context(), notify.Event{
		Event:  notify.EventShareDownloaded,
		Body:   node.Path,
		Meta:   map[string]any{"kind": sh.Kind},
		Node:   &notify.NodeRef{StorageID: node.StorageID, Path: node.Path, Name: node.Name, Size: node.Size},
		Share:  &notify.ShareRef{Token: sh.Token, Path: node.Path},
		UserID: sh.CreatedBy,
		Target: target,
	})
}
