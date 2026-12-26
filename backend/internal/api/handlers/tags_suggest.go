package handlers

// Tag suggestions (docs/AI-SEARCH.md): which tags would fit this file. Asked
// by a person on one file; nothing is suggested, or sent, on its own.
//
// ⚠⚠ Nothing here writes a tag. The answer is a list on the screen, and a tag
// the person accepts goes the way every tag goes (POST /manager/tags, with its
// own rules). What the model wrote is a name and nothing more: its kind, and
// whether it exists already, are the server's to say.

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/confine"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/tagname"
)

const (
	// similarFiles is how many of the closest files are asked for their tags,
	// similarTags the most of them suggested.
	similarFiles = 10
	similarTags  = 4
)

// tagSuggestion is a tag that would fit.
type tagSuggestion struct {
	tagItem
	// Source is where it comes from: `similar`, a tag on files like this one,
	// or `model`.
	Source string `json:"source"`
	// Exists: the caller already sees a tag of this name.
	Exists bool `json:"exists"`
}

// SuggestTags answers tags that would fit a file, and changes nothing.
//
//	POST /api/files/manager/tags/suggest   {node_id}
func (h *Meta) SuggestTags(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, ok := tagCallerOf(ctx)
	if !ok {
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", nil)
		return
	}
	var l aisearch.Loaded
	if h.AI != nil {
		l = h.AI.Config.Load(ctx)
	}
	if h.AI == nil || !l.TagsOn() {
		writeError(w, r, http.StatusConflict, "aisearch_tags_off", nil)
		return
	}
	var req struct {
		NodeID int64 `json:"node_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NodeID <= 0 {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	n, level, ok := h.tagNode(w, r, req.NodeID)
	if !ok {
		return
	}
	auth.SetAuditTarget(ctx, strconv.FormatInt(n.ID, 10), n.Path)
	if n.Type == model.NodeTypeFile && !h.AI.Allowed(ctx, n) {
		writeError(w, r, http.StatusConflict, "aisearch_encrypted", nil)
		return
	}
	text := h.AI.Text(ctx, n)
	if text == "" {
		writeError(w, r, http.StatusConflict, "aisearch_no_text", nil)
		return
	}
	if err := h.AI.AllowTags(l, c.userID); err != nil {
		writeAISearchError(w, r, "SuggestTags", err)
		return
	}
	ops := h.tagOps()
	on, err := ops.visibleOnNode(ctx, c, n.ID)
	if err != nil {
		writeInternal(w, r, "SuggestTags", err)
		return
	}
	vocabulary, err := ops.visibleVocabulary(ctx, c, 0)
	if err != nil {
		writeInternal(w, r, "SuggestTags", err)
		return
	}

	list := newSuggestions(on, vocabulary, level)
	if l.SearchOn() {
		tags, err := h.tagsOfSimilar(r, l, c, n)
		if err != nil {
			writeInternal(w, r, "SuggestTags", err)
			return
		}
		for _, name := range tags {
			if len(list.out) == similarTags {
				break
			}
			list.add(name, "similar")
		}
	}
	names := make([]string, 0, len(vocabulary))
	for _, it := range itemsOf(vocabulary) {
		names = append(names, it.Name)
	}
	asked, err := h.AI.AskTags(ctx, l, n.Name, text, names)
	if err != nil && (len(list.out) == 0 || r.Context().Err() != nil) {
		writeAISearchError(w, r, "SuggestTags", err)
		return
	}
	for _, name := range asked {
		list.add(name, "model")
	}
	writeJSON(w, http.StatusOK, map[string]any{"node_id": n.ID, "suggestions": list.out})
}

// tagsOfSimilar is the names of the tags on the files most like n, the most
// telling first: only files the caller may see, and only tags they see there.
func (h *Meta) tagsOfSimilar(r *http.Request, l aisearch.Loaded, c tagCaller, n *model.Node) ([]string, error) {
	ctx := r.Context()
	root, rooted := confine.RootFrom(ctx)
	names := map[int64]string{}
	gate, err := aiGate(ctx, h.Store, h.ACL, 0, func(o *model.Node) bool {
		if !rooted {
			return true
		}
		name, ok := names[o.StorageID]
		if !ok {
			if st, err := h.Store.GetStorage(ctx, o.StorageID); err == nil && st != nil {
				name = st.Name
			}
			names[o.StorageID] = name
		}
		return root.Within(name, o.Path)
	})
	if err != nil {
		return nil, err
	}
	like, err := h.AI.Similar(ctx, l, c.userID, n, gate, similarFiles)
	if err != nil {
		return nil, err
	}
	weight, spelling := map[string]float64{}, map[string]string{}
	for _, m := range like {
		tags, err := h.tagOps().visibleOnNode(ctx, c, m.Node.ID)
		if err != nil {
			return nil, err
		}
		for _, name := range namesOf(itemsOf(tags)) {
			k := tagname.Key(name)
			weight[k] += m.Score
			if spelling[k] == "" {
				spelling[k] = name
			}
		}
	}
	out := make([]string, 0, len(weight))
	for k := range weight {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if weight[out[i]] != weight[out[j]] {
			return weight[out[i]] > weight[out[j]]
		}
		return out[i] < out[j]
	})
	for i, k := range out {
		out[i] = spelling[k]
	}
	return out, nil
}

// suggestions collects what is suggested: no tag the file carries, none
// twice, at most aisearch.MaxTags.
type suggestions struct {
	out   []tagSuggestion
	skip  map[string]bool
	known map[string]tagItem
}

// newSuggestions starts the list. A name that is a tag already is suggested
// as that tag; a team tag only to somebody who may change team tags here,
// else as a tag of their own. A new name is personal: publishing a label to
// everybody is a person's decision.
func newSuggestions(on, vocabulary []*model.Tag, level acl.Level) *suggestions {
	s := &suggestions{out: []tagSuggestion{}, skip: map[string]bool{}, known: map[string]tagItem{}}
	for _, t := range on {
		s.skip[tagname.Key(t.Name)] = true
	}
	for _, it := range itemsOf(vocabulary) {
		if it.Kind == model.TagTeam && level < acl.LevelEditor {
			it.Kind = model.TagPersonal
		}
		if have, ok := s.known[it.Key]; !ok || (have.Kind == model.TagPersonal && it.Kind == model.TagTeam) {
			s.known[it.Key] = it
		}
	}
	return s
}

func (s *suggestions) add(name, source string) {
	k := tagname.Key(name)
	if s.skip[k] || len(s.out) >= aisearch.MaxTags {
		return
	}
	s.skip[k] = true
	it, exists := s.known[k]
	if !exists {
		it = tagItem{Name: name, Kind: model.TagPersonal, Key: k}
	}
	s.out = append(s.out, tagSuggestion{tagItem: it, Source: source, Exists: exists})
}
