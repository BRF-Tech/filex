package wasmplugin

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ⚠ Task #385: the thread count filex gives a stream's ffmpeg is
// mediacmd.Processors, the processors filex may use (held to 1..16 in
// mediacmd, TestThreads).
func TestFFmpegThreads_TheProcessorsFilexMayUse(t *testing.T) {
	assert.Equal(t, mediacmd.Processors(), ffmpegThreads())
	assert.Equal(t, mediacmd.Threads(runtime.GOMAXPROCS(0)), ffmpegThreads())
}

// The memory cgroup filex runs in, and its out-of-memory kill count, as
// cgroup v2 writes them.
func TestCgroupOOMKills_Read(t *testing.T) {
	p, ok := cgroupV2Path("0::/\n")
	assert.True(t, ok)
	assert.Equal(t, "/", p)
	p, ok = cgroupV2Path("12:memory:/docker/abc\n0::/system.slice/filex.service\n")
	assert.True(t, ok)
	assert.Equal(t, "/system.slice/filex.service", p)
	_, ok = cgroupV2Path("12:memory:/docker/abc\n4:cpu:/docker/abc\n")
	assert.False(t, ok, "cgroup v1 only")

	n, ok := parseOOMKills("low 0\nhigh 0\nmax 12\noom 3\noom_kill 2\noom_group_kill 0\n")
	assert.True(t, ok)
	assert.Equal(t, uint64(2), n)
	_, ok = parseOOMKills("low 0\nhigh 0\n")
	assert.False(t, ok)
}

// exitReason: an exit code of ffmpeg's own has none; a signal is "killed",
// "out_of_memory" when the count rose since the start.
func TestExitReason(t *testing.T) {
	old := mediaOOMKills
	defer func() { mediaOOMKills = old }()
	mediaOOMKills = func() (uint64, bool) { return 5, true }
	assert.Empty(t, exitReason(0, 5, true))
	assert.Empty(t, exitReason(1, 4, true), "an exit code is ffmpeg's own, whatever the count")
	assert.Equal(t, wire.MediaExitKilled, exitReason(-1, 5, true))
	assert.Equal(t, wire.MediaExitOutOfMemory, exitReason(-1, 4, true))
	assert.Equal(t, wire.MediaExitKilled, exitReason(-1, 0, false), "no count at the start")
	mediaOOMKills = func() (uint64, bool) { return 0, false }
	assert.Equal(t, wire.MediaExitKilled, exitReason(-1, 4, true), "no count at the end")
}
