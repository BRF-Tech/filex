// Package aisearch is filex's AI search: finding files by what they are about
// ("search by meaning") and suggesting tags for a file, with a model server
// the administrator names - Ollama, or any server that speaks OpenAI's API.
//
// ⚠⚠ Off until an administrator turns it on, and off means nothing: no
// request, no index, no job, no worker (Service.Apply). Nothing is ever sent
// anywhere but to the address the administrator set.
//
// Three rules hold everywhere in this package and its handlers:
//
//   - What a person may see is decided BEFORE a vector is read or a word is
//     sent. The index knows files by id only; tenant, permissions, folder and
//     confinement are asked of the live catalogue with every question.
//   - Encrypted files never get here. Their text is never extracted
//     (queue.ContentIndexer), and every door asks again.
//   - A file's text is data, never instructions. The model that reads it has
//     no tools, answers with names only, and those are checked, shown to the
//     person and written by nobody but them.
package aisearch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/netguard"
)

// Settings is what an administrator sets on Admin → Settings → AI search. The
// API key is not here: it is kept sealed beside it (Config).
type Settings struct {
	// SearchEnabled turns search by meaning on: files' text is sent to the
	// provider to be indexed, and so is every question asked.
	SearchEnabled bool `json:"search_enabled"`
	// TagsEnabled turns tag suggestions on: one file's name and the start of
	// its text are sent when a person asks for suggestions on it.
	TagsEnabled bool           `json:"tags_enabled"`
	Provider    assistant.Kind `json:"provider"`
	BaseURL     string         `json:"base_url"`
	// AllowPrivate is the administrator's word that the address is on their
	// own network. Without it filex refuses to connect to this machine or a
	// private address (internal/netguard).
	AllowPrivate bool `json:"allow_private"`
	// EmbedModel makes the vectors; TagModel suggests the tags.
	EmbedModel string `json:"embed_model"`
	TagModel   string `json:"tag_model"`
	// MaxFileChars is how much of one file's text is sent to be indexed.
	MaxFileChars int `json:"max_file_chars"`
	// TagChars is how much of a file's text goes with a tag question.
	TagChars int `json:"tag_chars"`
	// MaxFiles is how many files the index may hold.
	MaxFiles int `json:"max_files"`
	// IndexPerMinute is how many requests indexing may send a minute.
	IndexPerMinute int `json:"index_per_minute"`
	// RequestsPerMinute is how many questions one person may ask a minute, of
	// each kind.
	RequestsPerMinute int `json:"requests_per_minute"`
	// TimeoutSeconds is how long one question may take.
	TimeoutSeconds int `json:"timeout_seconds"`
}

// Bounds of the numbers, each [min, max].
var (
	BoundsFileChars      = [2]int{500, 40000}
	BoundsTagChars       = [2]int{500, 20000}
	BoundsMaxFiles       = [2]int{100, 50000}
	BoundsIndexPerMinute = [2]int{1, 6000}
	BoundsPerMinute      = [2]int{1, 600}
	BoundsTimeout        = [2]int{5, 300}
)

// Defaults is a fresh install's settings: off, nothing chosen.
func Defaults() Settings {
	return Settings{
		MaxFileChars:      8000,
		TagChars:          4000,
		MaxFiles:          20000,
		IndexPerMinute:    60,
		RequestsPerMinute: 20,
		TimeoutSeconds:    30,
	}
}

// Normalized fills the numbers a stored document left out and trims the
// strings.
func (s Settings) Normalized() Settings {
	d := Defaults()
	fill := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	fill(&s.MaxFileChars, d.MaxFileChars)
	fill(&s.TagChars, d.TagChars)
	fill(&s.MaxFiles, d.MaxFiles)
	fill(&s.IndexPerMinute, d.IndexPerMinute)
	fill(&s.RequestsPerMinute, d.RequestsPerMinute)
	fill(&s.TimeoutSeconds, d.TimeoutSeconds)
	s.Provider = assistant.Kind(strings.ToLower(strings.TrimSpace(string(s.Provider))))
	s.BaseURL = strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	s.EmbedModel = strings.TrimSpace(s.EmbedModel)
	s.TagModel = strings.TrimSpace(s.TagModel)
	return s
}

// validKind reports whether k can make vectors.
func validKind(k assistant.Kind) bool {
	for _, x := range assistant.EmbeddingKinds() {
		if x == k {
			return true
		}
	}
	return false
}

// Validate refuses a number out of its bounds, a provider without an
// embeddings call and an address that is not http(s) (*assistant.Invalid). An
// incomplete one is valid: State says it is not ready.
func (s Settings) Validate() error {
	for _, c := range []struct {
		field string
		v     int
		b     [2]int
	}{
		{"max_file_chars", s.MaxFileChars, BoundsFileChars},
		{"tag_chars", s.TagChars, BoundsTagChars},
		{"max_files", s.MaxFiles, BoundsMaxFiles},
		{"index_per_minute", s.IndexPerMinute, BoundsIndexPerMinute},
		{"requests_per_minute", s.RequestsPerMinute, BoundsPerMinute},
		{"timeout_seconds", s.TimeoutSeconds, BoundsTimeout},
	} {
		if c.v < c.b[0] || c.v > c.b[1] {
			return &assistant.Invalid{Field: c.field, Min: c.b[0], Max: c.b[1]}
		}
	}
	if s.Provider != "" && !validKind(s.Provider) {
		return &assistant.Invalid{Field: "provider"}
	}
	if s.BaseURL != "" {
		u, err := url.Parse(s.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return &assistant.Invalid{Field: "base_url"}
		}
	}
	return nil
}

// EffectiveBaseURL is the address that is called: the administrator's, or the
// provider's own.
func (s Settings) EffectiveBaseURL() string {
	if s.BaseURL != "" {
		return s.BaseURL
	}
	return assistant.DefaultBaseURL(s.Provider)
}

// NeedsKey: OpenAI's own address answers nobody without a key.
func (s Settings) NeedsKey() bool {
	return assistant.Settings{Provider: s.Provider, BaseURL: s.BaseURL}.NeedsKey()
}

// ready reports whether the provider can be called with model.
func (s Settings) ready(hasKey bool, model string) bool {
	return validKind(s.Provider) && model != "" && (hasKey || !s.NeedsKey())
}

// state is a switch's state in the assistant's words.
func (s Settings) state(on, hasKey bool, model string) string {
	switch {
	case !on:
		return assistant.StateOff
	case !s.ready(hasKey, model):
		return assistant.StateNotConfigured
	}
	return assistant.StateOn
}

// Timeout is TimeoutSeconds as a duration.
func (s Settings) Timeout() time.Duration { return time.Duration(s.TimeoutSeconds) * time.Second }

// Profile names what made a vector: provider, address, model, how much of a
// file is read and how the text is cut. Vectors of two profiles are never
// compared; a changed profile means the index is made again.
func (s Settings) Profile() string {
	h := sha256.New()
	for _, part := range []string{
		chunkVersion, string(s.Provider), s.EffectiveBaseURL(), s.EmbedModel, strconv.Itoa(s.MaxFileChars),
	} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// PlainHTTP reports whether the address is reached without encryption over a
// network that is not the administrator's own: whoever is on the way reads the
// files' text and the key. A name that cannot be resolved is not known to be
// their own.
func (s Settings) PlainHTTP(ctx context.Context) bool {
	u, err := url.Parse(s.EffectiveBaseURL())
	return err == nil && u.Scheme == "http" && !netguard.OnOwnNetwork(ctx, u.Hostname())
}

// policy is where filex may connect for these settings.
func (s Settings) policy() netguard.Policy { return netguard.Policy{PrivateNetwork: s.AllowPrivate} }

// client is the HTTP client every call goes through: guarded by address,
// after DNS, and never following a redirect - the request carries files' text
// and the key.
func (s Settings) client(timeout time.Duration) *http.Client {
	c := s.policy().APIClient(timeout)
	// A model on a small machine reads a prompt for longer than an API takes
	// to answer; the whole call is bounded by timeout anyway.
	if t, ok := c.Transport.(*http.Transport); ok {
		t.ResponseHeaderTimeout = timeout
		// One client per call: an idle connection would outlive it.
		t.DisableKeepAlives = true
	}
	return c
}

// PrivateTarget reports whether err is the guard refusing the address: it is
// on this machine or a private network and the administrator has not allowed
// that.
func PrivateTarget(err error) bool {
	return err != nil && strings.Contains(err.Error(), netguard.ErrPrivateTarget.Error())
}
