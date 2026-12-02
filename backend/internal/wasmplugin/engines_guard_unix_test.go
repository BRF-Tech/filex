//go:build unix

package wasmplugin

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
)

// ⚠ Task #388 (H2): engine_run's ffmpeg reads every input through the file
// protocol and the host's own format list, put before each -i. Up to 0.62.1
// an input's format was ffmpeg's guess, and a playlist in the run directory
// read any address it named.
//
// ⚠ Second review: the list was this ffmpeg's `-demuxers` but the ones
// known to follow references, so a newer ffmpeg's new demuxer was on it
// unread. It is a closed list now (mediacmd.CommandFormatWhitelist), and
// ffmpeg is not asked for its demuxers at all.
func TestEngineRun_FFmpegReadsItsInputsThroughTheHostsFormats(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "ffmpeg")
	script := "#!/bin/sh\n" +
		"if [ \"$2\" = \"-demuxers\" ]; then\n" +
		"  echo asked >> '" + dir + "/asked'\n" +
		"  exit 0\n" +
		"fi\n" +
		": > '" + dir + "/args'\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\" >> '" + dir + "/args'; done\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))

	e := &engineSet{}
	res, err := e.runBinary(context.Background(), "ffmpeg", bin, []string{"-y", "-i", "a.mp4", "-f", "lavfi", "-i", "anullsrc", "-shortest", "out.mp4"}, t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, 0, res.Exit)
	b, err := os.ReadFile(filepath.Join(dir, "args"))
	require.NoError(t, err)
	// Task #385: with the thread counts of mediacmd.LimitThreads, sized by
	// ffmpegThreads (the processors filex may use).
	n := strconv.Itoa(ffmpegThreads())
	guard := []string{"-protocol_whitelist", "file", "-format_whitelist", mediacmd.CommandFormatWhitelist, "-threads", n}
	want := append(append(append(append(append([]string{"-filter_threads", n, "-filter_complex_threads", n, "-y"}, guard...), "-i", "a.mp4", "-f", "lavfi"), guard...), "-i", "anullsrc"), "-shortest", "out.mp4")
	assert.Equal(t, want, strings.Split(strings.TrimSpace(string(b)), "\n"))
	_, err = os.Stat(filepath.Join(dir, "asked"))
	assert.True(t, os.IsNotExist(err), "ffmpeg is not asked for its demuxers: the list is filex's own")
}
