package dav

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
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
// readable file into an encrypted folder, and any new readable name in one
// whose names are encrypted. A PUT's content is judged and handed on.
func (h *Handler) plaintextRefused(r *http.Request, st *model.Storage, rel string) (int, string) {
	ctx := r.Context()
	switch {
	case rel == "":
		return 0, ""
	case r.Method == "MKCOL":
		return plaintextAnswer(ctx, h.door().Name(ctx, st.ID, rel))
	case r.Method != http.MethodPut && r.Method != "LOCK":
		return 0, ""
	}
	ask := plaindoor.AskStorage(ctx, h.cfg.Resolver, st.ID)
	if r.Method == http.MethodPut && r.ContentLength != 0 {
		body, err := h.door().Take(ctx, st.ID, rel, r.Body)
		if errors.Is(err, plaindoor.ErrBody) {
			return http.StatusBadRequest, "the content could not be read"
		}
		if err != nil {
			return plaintextAnswer(ctx, err)
		}
		r.Body = takenBody{body, r.Body}
		return 0, ""
	}
	refused := plaindoor.OpeningRefusal(ctx, h.cfg.Store, ask, st.ID, rel)
	if r.Method == "LOCK" && errors.Is(refused, plaindoor.ErrUploadNotEncrypted) {
		if drv, err := h.cfg.Resolver(st.ID); err == nil {
			// A folder that is there is locked, not written: what goes into it
			// is judged when it comes.
			if obj, err := drv.Stat(ctx, rel); err == nil && obj.Kind == storage.KindDirectory {
				return 0, ""
			}
			if plaindoor.SealedAt(ctx, drv, rel) {
				return 0, ""
			}
		}
	}
	if refused == nil {
		refused = h.door().Name(ctx, st.ID, rel)
	}
	return plaintextAnswer(ctx, refused)
}

// takenBody is the content as the door gives it on, over the request's own.
type takenBody struct {
	io.Reader
	io.Closer
}

// plaintextCarried refuses a MOVE or a COPY that brings something readable into
// an encrypted folder (plaindoor.Door.Carried).
func (h *Handler) plaintextCarried(ctx context.Context, src *model.Storage, rel string, dst *model.Storage, drel string) (int, string) {
	return plaintextAnswer(ctx, h.door().Carried(ctx, src.ID, rel, dst.ID, drel))
}

func (h *Handler) door() plaindoor.Door {
	return plaindoor.Door{Store: h.cfg.Store, Resolve: h.cfg.Resolver}
}

// plaintextAnswer says the rule's verdict: 403 in the account's language, or
// 503 when nobody could tell whether the folder is encrypted.
func plaintextAnswer(ctx context.Context, err error) (int, string) {
	switch {
	case err == nil:
		return 0, ""
	case plaindoor.Refused(err):
		return http.StatusForbidden, plaindoor.Say(ctx, err)
	}
	slog.Warn("dav: encrypted folder lookup failed", slog.String("err", err.Error()))
	return http.StatusServiceUnavailable, plaindoor.Say(ctx, err)
}
