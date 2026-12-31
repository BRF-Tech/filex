package handlers

import "github.com/brf-tech/filex/backend/internal/model"

// transferFields adds the listing's `transfer_state` for a file whose bytes
// are not on the storage: "staged" while they are on their way, "failed" when
// they did not get there (model.TransferState*). A stored file, a folder and a
// row from before staged uploads get no key.
//
// The file lists and opens like any other meanwhile, from the server's staging
// area (filebody), so without this a listing gives no sign that the storage -
// and a backup taken of it - does not have the file.
func transferFields(entry map[string]any, n *model.Node) {
	if n == nil || n.Type != model.NodeTypeFile {
		return
	}
	switch n.TransferState {
	case model.TransferStateStaged, model.TransferStateFailed:
		entry["transfer_state"] = n.TransferState
	}
}
