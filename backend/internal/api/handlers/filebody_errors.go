package handlers

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/filebody"
)

// stagingGoneStatus is the answer when a node says its bytes are staged but
// the staging area cannot produce them.
//
// 503, not 404: the file exists, it is listed, and answering "not found" would
// send a user hunting for a file they can see. Not 500 either — this is a known
// state with a known cause (a failed transfer whose staging was swept, or a
// staging directory removed by hand), and the message says so. What it must
// never be is a 200 with a short body.
const stagingGoneStatus = http.StatusServiceUnavailable

// codeStagingGone is the wire `code` of that answer, beside the envelope's
// `error: staging_gone`.
const codeStagingGone = "STAGING_GONE"

// writeStagingGone answers a read that could not be backed by bytes. It
// separates the staging-gone case (a real message, 503) from every other
// backend failure (500), so the two are distinguishable in a log and on screen.
// Which staging session it was goes to the log: the text names a server path.
func writeStagingGone(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, filebody.ErrStagingGone) {
		slog.Warn("read: the staged copy is gone", slog.String("err", err.Error()))
		writeError(w, r, stagingGoneStatus, "staging_gone", nil, "code", codeStagingGone)
		return
	}
	writeInternal(w, r, "read: staging", err)
}

// writeStagingGone is the same answer to a public link's visitor, who can
// neither upload the file again nor see its notification: whoever sent the
// link can. A browser gets the page every other dead end of a link gets.
func (h *Share) writeStagingGone(w http.ResponseWriter, r *http.Request, err error) {
	if !errors.Is(err, filebody.ErrStagingGone) {
		http.Error(w, "read error", http.StatusInternalServerError)
		return
	}
	slog.Warn("share: the staged copy is gone", slog.String("err", err.Error()))
	if wantsHTML(r) {
		h.renderErrorPage(w, r, stagingGoneStatus, "unavailable")
		return
	}
	_, t, _, _ := publicPageLang(h.Branding, r, h.DefaultLocale)
	writeJSON(w, stagingGoneStatus, map[string]string{
		"error": "staging_gone", "code": codeStagingGone, "message": t["err_unavailable_body"],
	})
}
