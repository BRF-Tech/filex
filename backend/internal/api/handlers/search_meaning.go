package handlers

// Search by meaning (docs/AI-SEARCH.md): `scope=meaning` on the search route
// every search box already uses. The answer has the shape of any other, so
// there is no second results screen.
//
// ⚠⚠ Order matters. Which storages, which folders, which files the caller may
// see is settled first (aiGate); only those files' vectors are read, and only
// the words of the question ever go to the provider.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

const (
	// matchedMeaning is `matched` on such a hit.
	matchedMeaning = "meaning"
	// meaningQuestionMax is the longest question, in characters.
	meaningQuestionMax = 1000
	// meaningLimitMax is the most files one question is answered with.
	meaningLimitMax = 200
)

// meaningQuestion is one search by meaning. accepts is what narrows it:
// the token's folder, the tags, the filters.
type meaningQuestion struct {
	text    string
	storage int64
	limit   int
	accepts func(*model.Node) bool
}

// byMeaning answers q; ok is false when it has written the refusal itself.
func (h *Search) byMeaning(w http.ResponseWriter, r *http.Request, q meaningQuestion) (found []searchResult, more, ok bool) {
	ctx := r.Context()
	found = []searchResult{}
	var l aisearch.Loaded
	if h.AI != nil {
		l = h.AI.Config.Load(ctx)
	}
	if !h.AI.CanIndex() || !l.SearchOn() {
		writeError(w, r, http.StatusConflict, "aisearch_off", nil)
		return nil, false, false
	}
	if q.text == "" {
		return found, false, true
	}
	if utf8.RuneCountInString(q.text) > meaningQuestionMax {
		writeError(w, r, http.StatusBadRequest, "aisearch_question_long", apierr.Params{"max": strconv.Itoa(meaningQuestionMax)})
		return nil, false, false
	}
	gate, err := aiGate(ctx, h.Store, h.ACL, q.storage, q.accepts)
	if err != nil {
		writeInternal(w, r, "Search", err)
		return nil, false, false
	}
	hits, more, err := h.AI.Search(ctx, l, personID(ctx), q.text, gate, min(q.limit, meaningLimitMax))
	if err != nil {
		writeAISearchError(w, r, "Search", err)
		return nil, false, false
	}
	for _, m := range hits {
		found = append(found, searchResult{Node: m.Node, ShownSize: shownSize{m.Node}, Matched: matchedMeaning,
			Score: m.Score, Snippet: h.AI.Snippet(ctx, m)})
	}
	return found, more, true
}

// personID is the caller's account, 0 when there is none.
func personID(ctx context.Context) int64 {
	if u := auth.UserFrom(ctx); u != nil {
		return u.ID
	}
	return 0
}

// aiGate is what the caller may be answered with: the enabled storages of
// their tenant (one of them, when storage is not 0) and, in those, the files
// they hold at least viewer on. accepts narrows it further. A storage whose
// rules cannot be read is an error, not an open door.
func aiGate(ctx context.Context, store db.Store, res *acl.Resolver, storage int64, accepts func(*model.Node) bool) (aisearch.Gate, error) {
	all, err := store.ListEnabledStorages(ctx)
	if err != nil {
		return aisearch.Gate{}, err
	}
	scope, scoped := tenant.FromContext(ctx)
	sets := map[int64]*acl.Set{}
	var g aisearch.Gate
	for _, st := range all {
		if (storage != 0 && st.ID != storage) || (scoped && !scope.CanAccessStorage(st.ID)) {
			continue
		}
		if res != nil {
			set, err := res.LoadSet(ctx, auth.UserFrom(ctx), st)
			if err != nil {
				return aisearch.Gate{}, err
			}
			if set == nil {
				continue
			}
			sets[st.ID] = set
		}
		g.Storages = append(g.Storages, st.ID)
	}
	g.Sees = func(n *model.Node) bool {
		if syspath.Unlisted(n.Name) || syspath.Hidden(n.Path) {
			return false
		}
		if res != nil {
			set := sets[n.StorageID]
			if set == nil || set.Effective(n.Path) < acl.LevelViewer {
				return false
			}
		}
		return accepts == nil || accepts(n)
	}
	return g, nil
}

// writeAISearchError says why the AI search could not answer. The provider's
// own words are the administrator's to read (the settings page), not
// everybody's.
func writeAISearchError(w http.ResponseWriter, r *http.Request, op string, err error) {
	var busy *aisearch.ErrBusy
	var perr *assistant.ProviderError
	switch {
	case r.Context().Err() != nil:
		return // Nobody is waiting for the answer any more.
	case errors.As(err, &busy):
		w.Header().Set("Retry-After", strconv.Itoa(int(busy.Retry/time.Second)+1))
		writeError(w, r, http.StatusTooManyRequests, "aisearch_busy", nil)
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, r, http.StatusGatewayTimeout, "aisearch_timeout", nil)
	case errors.As(err, &perr):
		slog.Info("ai search: the provider failed", slog.String("op", op), slog.Int("status", perr.Status))
		writeError(w, r, http.StatusBadGateway, "aisearch_provider", nil)
	default:
		writeInternal(w, r, op, err)
	}
}
