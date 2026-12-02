package wasmplugin

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// engine_run's ffmpeg is held to the stream rule's filter list (one rule,
// pluginkit/enginecmd + mediacmd), before the engine is even looked up: up
// to 0.62 `-vf zmq` passed the bare-token rule, and only a host without
// ffmpeg refused it (as unavailable).
func TestEngineRun_FFmpegFilterRule(t *testing.T) {
	e := &engineSet{bins: map[string]string{}}
	for _, args := range [][]string{
		{"-i", "in.mp4", "-vf", "zmq", "out.mp4"},
		{"-f", "lavfi", "-i", "nullsrc,azmq", "out.wav"},
		{"-i", "in.mp4", "-filter_script", "g.txt", "out.mp4"},
		{"-dNOSAFER"},
	} {
		_, err := e.run(context.Background(), &Scope{}, &engineRequest{Engine: "ffmpeg", Args: args})
		assert.Equal(t, wire.ErrInvalid, hostCode(err), "%v", args)
	}
	_, err := e.run(context.Background(), &Scope{}, &engineRequest{Engine: "ffmpeg", Args: []string{"-i", "in.mp4", "-vf", "scale=-2:720", "out.mp4"}})
	assert.Equal(t, wire.ErrUnavailable, hostCode(err), "a good command line reaches the engine lookup")
}
