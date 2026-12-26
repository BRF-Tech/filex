package aisearch

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/secretbox"
)

// The settings rows.
const (
	// SettingKey holds the Settings document.
	SettingKey = "aisearch.config"
	// SecretKey holds the provider's API key, sealed. Its last segment is a
	// secret's name, so the generic settings list shows "***" for it.
	SecretKey = "aisearch.secret"
)

// secretAAD binds the sealed key to its row: a value copied into another row
// does not open there.
const secretAAD = "settings:" + SecretKey

// ErrNoSecretKey: a key was given and there is no FILEX_SECRET_KEY to seal it
// with.
var ErrNoSecretKey = errors.New("no FILEX_SECRET_KEY to seal the AI search's API key with")

// Config reads and writes the settings.
//
// ⚠⚠ The API key goes one way, like the assistant's: sealed when it arrives,
// opened only to call the provider, never in an answer, an audit row or a log
// line.
type Config struct {
	Store db.Store
	// Box seals the API key. Nil or without a key: no key can be stored.
	Box *secretbox.Box
}

// Loaded is the settings as they stand, with the key opened.
type Loaded struct {
	Settings
	Key    string
	HasKey bool
}

// SearchState and TagsState are each switch's state: assistant.StateOn,
// StateOff or StateNotConfigured.
func (l Loaded) SearchState() string { return l.state(l.SearchEnabled, l.HasKey, l.EmbedModel) }
func (l Loaded) TagsState() string   { return l.state(l.TagsEnabled, l.HasKey, l.TagModel) }

// SearchOn and TagsOn: switched on and set up.
func (l Loaded) SearchOn() bool { return l.SearchState() == assistant.StateOn }
func (l Loaded) TagsOn() bool   { return l.TagsState() == assistant.StateOn }

// Load reads the settings: the defaults - off - when nothing was saved, when
// the row cannot be read and when it does not parse.
func (c *Config) Load(ctx context.Context) Loaded {
	out := Loaded{Settings: Defaults()}
	if c == nil || c.Store == nil {
		return out
	}
	raw, err := c.Store.GetSetting(ctx, SettingKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return out
	}
	var s Settings
	if jerr := json.Unmarshal([]byte(raw), &s); jerr != nil {
		slog.Warn("ai search: the settings row does not parse; using the defaults", slog.String("err", jerr.Error()))
		return out
	}
	out.Settings = s.Normalized()
	sealed, err := c.Store.GetSetting(ctx, SecretKey)
	if err != nil || strings.TrimSpace(sealed) == "" {
		return out
	}
	if !secretbox.IsSealed(sealed) {
		slog.Warn("ai search: the API key row is not sealed; it is not used")
		return out
	}
	key, oerr := c.Box.OpenFor(sealed, secretAAD)
	if oerr != nil {
		slog.Warn("ai search: the API key cannot be opened", slog.String("err", oerr.Error()))
		return out
	}
	out.Key, out.HasKey = key, key != ""
	return out
}

// Save writes the settings row.
func (c *Config) Save(ctx context.Context, s Settings) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return c.Store.UpsertSetting(ctx, SettingKey, string(b))
}

// CanStoreKey: FILEX_SECRET_KEY is set.
func (c *Config) CanStoreKey() bool { return c.Box != nil && c.Box.Enabled() }

// SaveKey seals and writes key; "" removes it.
func (c *Config) SaveKey(ctx context.Context, key string) error {
	if key == "" {
		return c.Store.UpsertSetting(ctx, SecretKey, "")
	}
	if !c.CanStoreKey() {
		return ErrNoSecretKey
	}
	sealed, err := c.Box.SealFor(key, secretAAD)
	if err != nil {
		return err
	}
	return c.Store.UpsertSetting(ctx, SecretKey, sealed)
}
