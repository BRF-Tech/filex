package instancesettings

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
)

// Fails if the variable stops reaching the configuration, or a first start no
// longer stores it as the setting's row.
func TestBoot_SingleClickOpenIsSeededFromTheEnvironment(t *testing.T) {
	t.Setenv("FILEX_SINGLE_CLICK_OPEN", "1")
	cfg, err := config.Load("")
	require.NoError(t, err)
	st := memStore{}

	Boot(context.Background(), st, &cfg)

	assert.Equal(t, "true", st["explorer.single_click_open"])
	assert.True(t, cfg.Explorer.SingleClickOpen)
}
