package handlers

// Admin → Settings → AI search (docs/AI-SEARCH.md): GET/PATCH
// /api/admin/ai-search, POST …/test and …/rebuild, and their admin_ai_search_*
// MCP twins (ai_admin.go). The rows and the key are internal/aisearch's
// (Config); this file is the page's door to them.
//
// ⚠⚠ The key goes one way: `has_key` says whether there is one, the audit row
// names the field, and nothing answers it back.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/search"
)

const aiSearchIsInstanceWide = "the AI search is set up for the whole instance by the platform operator"

// The rows a test and a rebuild leave: the first sent the key to the
// provider, the second sends every file's text again.
const (
	AuditActionAISearchTest    = "ai-search.test"
	AuditActionAISearchRebuild = "ai-search.rebuild"
)

// AISearchAdmin serves Admin → Settings → AI search.
type AISearchAdmin struct {
	AI *aisearch.Service
}

// aiSearchView is the page's answer. ⚠ No key in it - has_key only.
type aiSearchView struct {
	aisearch.Settings
	HasKey   bool `json:"has_key"`
	NeedsKey bool `json:"needs_key"`
	// SecretKeyConfigured: FILEX_SECRET_KEY is set, so a key can be stored.
	SecretKeyConfigured bool `json:"secret_key_configured"`
	// Address is where everything is sent, in full: the one set, or the
	// provider's own.
	Address string `json:"address"`
	// SearchState and TagsState: on, off, not_configured.
	SearchState string `json:"search_state"`
	TagsState   string `json:"tags_state"`
	// CanIndex: this server has a search index and a job queue; without
	// either there is nothing to search by meaning. ContentOn: text is
	// extracted from files at all (the Search page's switch).
	CanIndex  bool                    `json:"can_index"`
	ContentOn bool                    `json:"content_on"`
	Index     aisearch.Status         `json:"index"`
	Providers []assistantProviderInfo `json:"providers"`
	Bounds    map[string][2]int       `json:"bounds"`
}

func (h *AISearchAdmin) view(ctx context.Context) (aiSearchView, error) {
	l := h.AI.Config.Load(ctx)
	st, err := h.AI.Status(ctx, l)
	if err != nil {
		return aiSearchView{}, err
	}
	v := aiSearchView{
		Settings:            l.Settings,
		HasKey:              l.HasKey,
		NeedsKey:            l.NeedsKey(),
		SecretKeyConfigured: h.AI.Config.CanStoreKey(),
		Address:             l.EffectiveBaseURL(),
		SearchState:         l.SearchState(),
		TagsState:           l.TagsState(),
		CanIndex:            h.AI.CanIndex(),
		ContentOn:           search.ContentSetting.Resolve(ctx, h.AI.Config.Store),
		Index:               st,
		Bounds: map[string][2]int{
			"max_file_chars":      aisearch.BoundsFileChars,
			"tag_chars":           aisearch.BoundsTagChars,
			"max_files":           aisearch.BoundsMaxFiles,
			"index_per_minute":    aisearch.BoundsIndexPerMinute,
			"requests_per_minute": aisearch.BoundsPerMinute,
			"timeout_seconds":     aisearch.BoundsTimeout,
		},
	}
	for _, k := range assistant.EmbeddingKinds() {
		v.Providers = append(v.Providers, assistantProviderInfo{
			Kind: k, DefaultBaseURL: assistant.DefaultBaseURL(k), SuggestedModels: []string{},
		})
	}
	return v, nil
}

func (h *AISearchAdmin) writeView(w http.ResponseWriter, r *http.Request) {
	v, err := h.view(r.Context())
	if err != nil {
		writeInternal(w, r, "AISearchSettings", err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// Get answers the page.
//
//	GET /api/admin/ai-search
func (h *AISearchAdmin) Get(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, aiSearchIsInstanceWide) {
		return
	}
	h.writeView(w, r)
}

// aiSearchPatch is a change to the settings: any of the fields. APIKey is the
// new key (an empty string changes nothing); ClearAPIKey removes the one
// stored.
type aiSearchPatch struct {
	SearchEnabled     *bool   `json:"search_enabled,omitempty"`
	TagsEnabled       *bool   `json:"tags_enabled,omitempty"`
	Provider          *string `json:"provider,omitempty"`
	BaseURL           *string `json:"base_url,omitempty"`
	AllowPrivate      *bool   `json:"allow_private,omitempty"`
	EmbedModel        *string `json:"embed_model,omitempty"`
	TagModel          *string `json:"tag_model,omitempty"`
	MaxFileChars      *int    `json:"max_file_chars,omitempty"`
	TagChars          *int    `json:"tag_chars,omitempty"`
	MaxFiles          *int    `json:"max_files,omitempty"`
	IndexPerMinute    *int    `json:"index_per_minute,omitempty"`
	RequestsPerMinute *int    `json:"requests_per_minute,omitempty"`
	TimeoutSeconds    *int    `json:"timeout_seconds,omitempty"`
	APIKey            *string `json:"api_key,omitempty"`
	ClearAPIKey       bool    `json:"clear_api_key,omitempty"`
	// ConfirmPlainHTTP: a new address that is http:// and not on their own
	// network is taken only with this.
	ConfirmPlainHTTP bool `json:"confirm_plain_http,omitempty"`
}

// plainHTTPRefused writes the warning about an unencrypted address, once per
// address: next has one cur did not, and the administrator has not said that
// they mean it.
func plainHTTPRefused(w http.ResponseWriter, r *http.Request, cur, next aisearch.Settings, confirmed bool) bool {
	if confirmed || next.EffectiveBaseURL() == cur.EffectiveBaseURL() || !next.PlainHTTP(r.Context()) {
		return false
	}
	writeError(w, r, http.StatusConflict, "aisearch_plain_http", apierr.Params{"address": next.EffectiveBaseURL()})
	return true
}

// apply writes p over s and answers the names of the fields that changed.
func (p aiSearchPatch) apply(s aisearch.Settings) (aisearch.Settings, []string) {
	changed := []string{}
	setB := func(name string, dst *bool, v *bool) {
		if v != nil && *dst != *v {
			*dst = *v
			changed = append(changed, name)
		}
	}
	setS := func(name string, dst *string, v *string) {
		if v != nil && *dst != strings.TrimSpace(*v) {
			*dst = strings.TrimSpace(*v)
			changed = append(changed, name)
		}
	}
	setI := func(name string, dst *int, v *int) {
		if v != nil && *dst != *v {
			*dst = *v
			changed = append(changed, name)
		}
	}
	setB("search_enabled", &s.SearchEnabled, p.SearchEnabled)
	setB("tags_enabled", &s.TagsEnabled, p.TagsEnabled)
	if p.Provider != nil {
		k := assistant.Kind(strings.ToLower(strings.TrimSpace(*p.Provider)))
		if s.Provider != k {
			s.Provider = k
			changed = append(changed, "provider")
		}
	}
	if p.BaseURL != nil {
		trimmed := strings.TrimRight(strings.TrimSpace(*p.BaseURL), "/")
		setS("base_url", &s.BaseURL, &trimmed)
	}
	setB("allow_private", &s.AllowPrivate, p.AllowPrivate)
	setS("embed_model", &s.EmbedModel, p.EmbedModel)
	setS("tag_model", &s.TagModel, p.TagModel)
	setI("max_file_chars", &s.MaxFileChars, p.MaxFileChars)
	setI("tag_chars", &s.TagChars, p.TagChars)
	setI("max_files", &s.MaxFiles, p.MaxFiles)
	setI("index_per_minute", &s.IndexPerMinute, p.IndexPerMinute)
	setI("requests_per_minute", &s.RequestsPerMinute, p.RequestsPerMinute)
	setI("timeout_seconds", &s.TimeoutSeconds, p.TimeoutSeconds)
	return s, changed
}

// Patch changes the settings and makes the server match them: turned on, the
// index is begun; turned off, it is removed.
//
//	PATCH /api/admin/ai-search
func (h *AISearchAdmin) Patch(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, aiSearchIsInstanceWide) {
		return
	}
	var req aiSearchPatch
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	ctx := r.Context()
	cfg := h.AI.Config
	cur := cfg.Load(ctx)
	// ⚠ Validated as sent: normalizing first would turn a 0 into the default
	// instead of refusing it.
	next, changed := req.apply(cur.Settings)
	if err := next.Validate(); err != nil {
		writeAssistantInvalid(w, r, err)
		return
	}
	if plainHTTPRefused(w, r, cur.Settings, next, req.ConfirmPlainHTTP) {
		return
	}
	newKey := ""
	if req.APIKey != nil {
		newKey = strings.TrimSpace(*req.APIKey)
	}
	// ⚠ A stored key belongs to the address it was given for. The address
	// changed and no key came with it: the old one is removed, not sent to
	// somebody else.
	moved := cur.HasKey && (next.Provider != cur.Provider || next.EffectiveBaseURL() != cur.EffectiveBaseURL())
	if newKey != "" || (cur.HasKey && (req.ClearAPIKey || moved)) {
		if err := cfg.SaveKey(ctx, newKey); err != nil {
			if errors.Is(err, aisearch.ErrNoSecretKey) {
				writeError(w, r, http.StatusConflict, "assistant_no_secret_key", nil)
				return
			}
			writeInternal(w, r, "AISearchSettings", err)
			return
		}
		changed = append(changed, "api_key")
	}
	if err := cfg.Save(ctx, next); err != nil {
		writeInternal(w, r, "AISearchSettings", err)
		return
	}
	auth.AddAuditDetail(ctx, "changed", changed)
	if len(changed) > 0 {
		// The switch must be done with once it is thrown, whoever closes the
		// page meanwhile.
		h.AI.Apply(context.WithoutCancel(ctx))
	}
	h.writeView(w, r)
}

// aiSearchTestReq is the test's form: the values on the page, saved or not. A
// field left out is the saved one.
type aiSearchTestReq struct {
	Provider     *string `json:"provider,omitempty"`
	BaseURL      *string `json:"base_url,omitempty"`
	AllowPrivate *bool   `json:"allow_private,omitempty"`
	EmbedModel   *string `json:"embed_model,omitempty"`
	TagModel     *string `json:"tag_model,omitempty"`
	APIKey       string  `json:"api_key,omitempty"`
	// ConfirmPlainHTTP as in the change: a test sends the key too.
	ConfirmPlainHTTP bool `json:"confirm_plain_http,omitempty"`
}

// aiSearchTestAnswer is what the test found.
type aiSearchTestAnswer struct {
	OK     bool     `json:"ok"`
	Models []string `json:"models"`
	// Message is the outcome in the reader's language; Detail the provider's
	// own words, when it failed.
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

// Test asks the provider for its models, one vector and one answer, with the
// page's values. No file of anybody's is sent.
//
//	POST /api/admin/ai-search/test
func (h *AISearchAdmin) Test(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, aiSearchIsInstanceWide) {
		return
	}
	var req aiSearchTestReq
	// An empty body is a test of the saved values.
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, r, http.StatusBadRequest, "bad_json", nil)
		return
	}
	ctx := r.Context()
	auth.SetAuditAction(ctx, AuditActionAISearchTest, "ai-search")
	saved := h.AI.Config.Load(ctx)
	l := saved
	l.Settings, _ = aiSearchPatch{Provider: req.Provider, BaseURL: req.BaseURL, AllowPrivate: req.AllowPrivate,
		EmbedModel: req.EmbedModel, TagModel: req.TagModel}.apply(saved.Settings)
	// ⚠ The stored key goes only to the address it was saved for.
	switch {
	case strings.TrimSpace(req.APIKey) != "":
		l.Key = strings.TrimSpace(req.APIKey)
	case l.Provider != saved.Provider || l.EffectiveBaseURL() != saved.EffectiveBaseURL():
		l.Key = ""
	}
	if err := l.Validate(); err != nil || l.Provider == "" {
		if err == nil {
			err = &assistant.Invalid{Field: "provider"}
		}
		writeAssistantInvalid(w, r, err)
		return
	}
	if plainHTTPRefused(w, r, saved.Settings, l.Settings, req.ConfirmPlainHTTP) {
		return
	}
	lang := readerLang(r)
	res := h.AI.Test(ctx, l)
	out := aiSearchTestAnswer{Models: res.Models}
	failed := res.EmbedErr
	if failed == nil {
		failed = res.TagErr
	}
	var perr *assistant.ProviderError
	switch {
	case failed != nil && aisearch.PrivateTarget(failed):
		out.Message = apierr.Text(lang, "aisearch_private_address", nil)
	case errors.As(failed, &perr) && perr.Unauthorized():
		out.Message, out.Detail = apierr.Text(lang, "aisearch_key_refused", nil), perr.Message
	case failed != nil:
		out.Message, out.Detail = assistantProviderWords(lang, failed)
	case l.EmbedModel == "" && l.TagModel == "":
		out.Message = assistantText(lang, "test.no_model", nil)
	default:
		out.OK = true
		out.Message = apierr.Text(lang, "aisearch_test_ok", nil)
	}
	writeJSON(w, http.StatusOK, out)
}

// Rebuild throws the index away and makes it again: every file's text is sent
// once more.
//
//	POST /api/admin/ai-search/rebuild
func (h *AISearchAdmin) Rebuild(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, aiSearchIsInstanceWide) {
		return
	}
	ctx := r.Context()
	auth.SetAuditAction(ctx, AuditActionAISearchRebuild, "ai-search")
	if !h.AI.CanIndex() || !h.AI.Config.Load(ctx).SearchOn() {
		writeError(w, r, http.StatusConflict, "aisearch_off", nil)
		return
	}
	if err := h.AI.Rebuild(context.WithoutCancel(ctx)); err != nil {
		writeInternal(w, r, "AISearchRebuild", err)
		return
	}
	h.writeView(w, r)
}
