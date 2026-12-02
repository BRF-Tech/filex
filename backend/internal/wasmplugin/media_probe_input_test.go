package wasmplugin

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── media_probe reads a user's file as a container only (task #390) ────
//
// The real ffprobe, through the loopback source, under mediacmd.InputGuard.
// A DASH manifest or an ffconcat script in the app's file is refused as
// invalid; nothing it names is opened. A real film is probed.

func realProbeOrSkip(t *testing.T) (ffmpeg, ffprobe string) {
	t.Helper()
	var err error
	if ffmpeg, err = exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not in PATH; the probe's input rule is unproven on this machine")
	}
	if ffprobe, err = exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not in PATH; the probe's input rule is unproven on this machine")
	}
	t.Cleanup(enginebin.SetForTest(map[string]string{"ffmpeg": ffmpeg, "ffprobe": ffprobe}))
	return ffmpeg, ffprobe
}

func renderClip(t *testing.T, ffmpeg, path string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, ffmpeg, "-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=red:s=64x48:d=2", "-pix_fmt", "yuv420p", path).CombinedOutput()
	require.NoError(t, err, "building the clip failed: %s", string(out))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return b
}

func TestMediaProbe_AListIsNotReadAndAFilmIs(t *testing.T) {
	ffmpeg, _ := realProbeOrSkip(t)
	f := newMediaFix(t)
	elsewhere := filepath.Join(t.TempDir(), "secret.mp4")
	film := renderClip(t, ffmpeg, elsewhere)

	probe := func(body []byte) (*wire.MediaProbe, error) {
		f.write(t, mediaFilm, body)
		return f.m.probe(context.Background(), mediaFile{storageID: 1, rel: mediaFilm, size: int64(len(body))}, 30*time.Second)
	}

	manifest := `<?xml version="1.0"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011" type="static" mediaPresentationDuration="PT2S" minBufferTime="PT1S">
 <Period><AdaptationSet mimeType="video/mp4"><Representation id="1" bandwidth="100000">
  <BaseURL>` + filepath.ToSlash(elsewhere) + `</BaseURL>
 </Representation></AdaptationSet></Period>
</MPD>
`
	for name, body := range map[string]string{
		"a DASH manifest":  manifest,
		"an ffconcat list": "ffconcat version 1.0\nfile secret.mp4\n",
	} {
		p, err := probe([]byte(body))
		assert.Nil(t, p, name)
		assert.Equal(t, wire.ErrInvalid, hostCode(err), "%s: %v", name, err)
	}

	p, err := probe(film)
	require.NoError(t, err, "a real film is probed")
	assert.True(t, strings.Contains(p.Container, "mov"), p.Container)
	assert.NotEmpty(t, p.Video)
}
