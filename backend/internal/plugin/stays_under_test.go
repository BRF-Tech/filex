package plugin_test

import (
	"errors"
	"testing"

	"github.com/brf-tech/filex/backend/internal/plugin"
	"github.com/brf-tech/filex/backend/internal/testutil/winserver"
)

type noHandle struct{}

func (noHandle) Client() (*plugin.Client, error) { return nil, errors.New("the plugin was asked") }
func (noHandle) DriverName() string              { return "plugin:none" }

// A storage plugin may front any server: it is not handed a path that leaves
// its folder where a backslash separates.
func TestPluginDriver_EveryVerbStaysUnderItsFolder(t *testing.T) {
	winserver.EveryVerbRefuses(t, "plugin", plugin.NewDriver(noHandle{}, fullCaps()), `alice/..\bob`)
}
