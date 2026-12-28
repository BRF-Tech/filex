package dav

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path"

	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Inside an end-to-end encrypted folder /dav takes only what is encrypted
// already (internal/plaindoor, the rule the file API's uploads have): a file
// written there as it is stayed readable for whoever has the server's disk,
// among files that are not.
//
// A mapped drive makes an empty file, or takes a lock, before it sends the
// content, and of these answers alone the program hears. So they are judged
// too, by the name (plaindoor.OpeningRefusal) and, for a lock on a file that
// is there, by what it holds. ⚠ Through such a drive a NEW encrypted file with
// an ordinary name (a level 1 folder's) is therefore refused: nothing tells it
// from a readable one before its content comes. A client that sends the
// content with its first PUT is not concerned.

// plaintextRefused refuses a PUT or a LOCK that puts, or is about to put, a
// readable file into an encrypted folder. A PUT's first bytes are read and
// handed on.
func (h *Handler) plaintextRefused(r *http.Request, st *model.Storage, rel string) (int, string) {
	if rel == "" || (r.Method != http.MethodPut && r.Method != "LOCK") {
		return 0, ""
	}
	ctx := r.Context()
	ask := plaindoor.AskStorage(ctx, h.cfg.Resolver, st.ID)
	if r.Method == http.MethodPut && r.ContentLength != 0 {
		head, body, err := plaindoor.PeekHead(r.Body)
		if err != nil {
			return http.StatusBadRequest, "the content could not be read"
		}
		r.Body = body
		return plaintextAnswer(ctx, plaindoor.UploadRefusal(ctx, h.cfg.Store, ask, st.ID, rel, head))
	}
	refused := plaindoor.OpeningRefusal(ctx, h.cfg.Store, ask, st.ID, rel)
	if r.Method == "LOCK" && errors.Is(refused, plaindoor.ErrUploadNotEncrypted) {
		if drv, err := h.cfg.Resolver(st.ID); err == nil {
			// A folder that is there is locked, not written: what goes into it
			// is judged when it comes.
			if obj, err := drv.Stat(ctx, rel); err == nil && obj.Kind == storage.KindDirectory {
				return 0, ""
			}
			if sealedAt(ctx, drv, rel) {
				return 0, ""
			}
		}
	}
	return plaintextAnswer(ctx, refused)
}

// plaintextCarried refuses a MOVE or a COPY that takes a readable file from
// outside an encrypted folder into it: the file itself, or any file of a
// folder. What is encrypted already goes in, and nothing else of the transfer
// guard (e2e.GuardTransfer) is asked here.
func (h *Handler) plaintextCarried(ctx context.Context, src *model.Storage, rel string, dst *model.Storage, drel string) (int, string) {
	err := plaindoor.GuardTransfer(ctx, h.cfg.Store, plaindoor.AskStorages(ctx, h.cfg.Resolver), src.ID, []string{rel}, dst.ID, parentOf(drel))
	if errors.Is(err, e2e.ErrUnknown) {
		return plaintextAnswer(ctx, err)
	}
	// Between two encrypted folders too, and an encrypted folder into another:
	// a file written in the clear before lies readable in the first.
	if !errors.Is(err, e2e.ErrPlaintextIntoEncrypted) && !errors.Is(err, e2e.ErrAcrossEncrypted) && !errors.Is(err, e2e.ErrNestedEncrypted) {
		return 0, ""
	}
	drv, err := h.cfg.Resolver(src.ID)
	if err != nil {
		return http.StatusInternalServerError, "storage driver unavailable"
	}
	obj, err := drv.Stat(ctx, rel)
	if err != nil {
		return 0, "" // the library's 404
	}
	files := []string{rel}
	if obj.Kind == storage.KindDirectory {
		if files, err = walkFiles(ctx, drv, rel); err != nil {
			return http.StatusInternalServerError, "could not list the source folder"
		}
	} else if plaindoor.BelongsInEncrypted(drel, nil) {
		return 0, "" // it becomes the key file, or a long name's file
	}
	for _, f := range files {
		if !plaindoor.BelongsInEncrypted(f, nil) && !sealedAt(ctx, drv, f) {
			return plaintextAnswer(ctx, plaindoor.ErrUploadNotEncrypted)
		}
	}
	return 0, ""
}

// sealedAt reports whether the file at rel is encrypted, by its first bytes.
func sealedAt(ctx context.Context, drv storage.Driver, rel string) bool {
	rc, err := drv.Read(ctx, rel)
	if err != nil {
		return false
	}
	defer rc.Close()
	head, _, err := plaindoor.PeekHead(rc)
	return err == nil && plaindoor.BelongsInEncrypted(path.Base(rel), head)
}

// plaintextAnswer says the rule's verdict: 403 in the account's language, or
// 503 when nobody could tell whether the folder is encrypted.
func plaintextAnswer(ctx context.Context, err error) (int, string) {
	switch {
	case err == nil:
		return 0, ""
	case errors.Is(err, plaindoor.ErrUploadNotEncrypted):
		return http.StatusForbidden, srvtext.Text(langFrom(ctx), "server.error.upload_not_encrypted", nil)
	}
	slog.Warn("dav: encrypted folder lookup failed", slog.String("err", err.Error()))
	return http.StatusServiceUnavailable, srvtext.Text(langFrom(ctx), "server.error.encryption_unknown", nil)
}
