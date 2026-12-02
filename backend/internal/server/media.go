package server

import (
	"context"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/instancesettings"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
)

// ── The apps' stream sessions (media:stream, task #385) ────────────────
//
// internal/wasmplugin media.go keeps the sessions; this wires what it needs
// from the rest of the server: the limits in force (instance settings, live).
// The question a stream asks again while it is read is the handlers'
// (handlers.MediaAccess), where the doors it repeats live.

// mediaOptions are the registry's stream options at start: the limits
// instancesettings.Boot wrote into cfg, the operator's render node.
func mediaOptions(c config.MediaConfig) wasmplugin.MediaOptions {
	l := mediaLimitsOf(c)
	return wasmplugin.MediaOptions{Limits: &l, RenderDevice: c.RenderDevice}
}

// mediaLimitsOf is the limits a configuration says.
func mediaLimitsOf(c config.MediaConfig) wasmplugin.MediaLimits {
	return wasmplugin.MediaLimits{
		MaxTranscodes:        c.MaxTranscodes,
		MaxTranscodesPerUser: c.MaxTranscodesPerUser,
		MaxSessionsPerUser:   c.MaxSessionsPerUser,
		IdleTimeout:          time.Duration(c.IdleTimeoutSeconds) * time.Second,
		SessionTTL:           time.Duration(c.SessionTTLMinutes) * time.Minute,
	}
}

// mediaLimitKeys are the instance settings each limit is, with the field it
// writes.
var mediaLimitKeys = []struct {
	key string
	set func(*config.MediaConfig, int)
}{
	{"media.max_transcodes", func(c *config.MediaConfig, n int) { c.MaxTranscodes = n }},
	{"media.max_transcodes_per_user", func(c *config.MediaConfig, n int) { c.MaxTranscodesPerUser = n }},
	{"media.max_sessions_per_user", func(c *config.MediaConfig, n int) { c.MaxSessionsPerUser = n }},
	{"media.idle_timeout_seconds", func(c *config.MediaConfig, n int) { c.IdleTimeoutSeconds = n }},
	{"media.session_ttl_minutes", func(c *config.MediaConfig, n int) { c.SessionTTLMinutes = n }},
}

// wireMediaLimits makes the five limits live: a value saved on Admin →
// Settings → Plugins holds the next session opened (the open ones keep
// running), with no restart.
func wireMediaLimits(set func(wasmplugin.MediaLimits), start config.MediaConfig) {
	var mu sync.Mutex
	cur := start
	for _, k := range mediaLimitKeys {
		write := k.set
		instancesettings.SetLive(k.key, func(_ context.Context, v any) {
			n, ok := v.(int)
			if !ok {
				return
			}
			mu.Lock()
			write(&cur, n)
			l := mediaLimitsOf(cur)
			mu.Unlock()
			set(l)
		})
	}
}
