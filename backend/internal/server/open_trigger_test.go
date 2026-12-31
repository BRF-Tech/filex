package server

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/instancesettings"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// Fails if a saved value waits for a restart, if the cached snapshot outlives
// the save, or if switching off still sends the key.
func TestWireOpenTrigger_ASavedValueHoldsAtOnce(t *testing.T) {
	ctx := context.Background()
	_, store := dbtest.NewTestDB(t)
	caps := capability.New(store)
	wireOpenTrigger(caps, false)
	t.Cleanup(func() { instancesettings.SetLive("explorer.single_click_open", nil) })

	published := func() string {
		snap, err := caps.Get(ctx)
		require.NoError(t, err)
		body, err := json.Marshal(snap)
		require.NoError(t, err)
		return string(body)
	}
	save := func(value string) {
		_, err := instancesettings.Write(ctx, store, map[string]json.RawMessage{"explorer.single_click_open": json.RawMessage(value)})
		require.NoError(t, err)
	}

	assert.NotContains(t, published(), "default_open_trigger")
	save("true")
	assert.Contains(t, published(), `"default_open_trigger":"single"`)
	save("false")
	assert.NotContains(t, published(), "default_open_trigger")
}
