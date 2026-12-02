package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/instancesettings"
	"github.com/brf-tech/filex/backend/internal/wasmplugin"
)

type mediaSettingsStore map[string]string

func (m mediaSettingsStore) GetSetting(_ context.Context, key string) (string, error) {
	return m[key], nil
}

func (m mediaSettingsStore) UpsertSetting(_ context.Context, key, value string) error {
	m[key] = value
	return nil
}

// ⚠ Task #385: the five stream limits were marked "applies at the next
// start" while the server applied them at once; the page and the docs said
// at once. A value saved on Admin → Settings → Plugins reaches the stream
// sessions straight away, with the other limits as they were, and the page
// never says a restart is waiting.
func TestWireMediaLimits_ASavedValueHoldsAtOnce(t *testing.T) {
	ctx := context.Background()
	start := config.MediaConfig{MaxTranscodes: 2, MaxTranscodesPerUser: 1, MaxSessionsPerUser: 8, IdleTimeoutSeconds: 300, SessionTTLMinutes: 240}
	var got []wasmplugin.MediaLimits
	wireMediaLimits(func(l wasmplugin.MediaLimits) { got = append(got, l) }, start)
	t.Cleanup(func() {
		for _, k := range mediaLimitKeys {
			instancesettings.SetLive(k.key, nil)
		}
	})

	st := mediaSettingsStore{}
	_, err := instancesettings.Write(ctx, st, map[string]json.RawMessage{
		"media.max_transcodes":       json.RawMessage("0"),
		"media.idle_timeout_seconds": json.RawMessage("60"),
	})
	require.NoError(t, err)
	require.Len(t, got, 2)
	want := mediaLimitsOf(start)
	want.MaxTranscodes = 0
	want.IdleTimeout = time.Minute
	assert.Equal(t, want, got[1])

	seen := 0
	for _, it := range instancesettings.Items(ctx, st, string(instancesettings.GroupApps)) {
		if !strings.HasPrefix(it.Key, "media.") {
			continue
		}
		seen++
		assert.False(t, it.Restart, it.Key)
		assert.False(t, it.RestartPending, it.Key)
	}
	assert.Equal(t, len(mediaLimitKeys), seen)
}
