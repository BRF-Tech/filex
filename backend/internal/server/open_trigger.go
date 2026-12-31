package server

import (
	"context"

	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/instancesettings"
)

// wireOpenTrigger publishes the server's "one click opens" default, at start
// and again on every save.
func wireOpenTrigger(caps *capability.Service, single bool) {
	caps.SetSingleClickOpen(single)
	instancesettings.SetLive("explorer.single_click_open", func(_ context.Context, v any) {
		if on, ok := v.(bool); ok {
			caps.SetSingleClickOpen(on)
		}
	})
}
