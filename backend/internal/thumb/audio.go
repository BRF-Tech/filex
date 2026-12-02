package thumb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// generateAudio renders an audio waveform PNG via ffmpeg's `showwavespic`
// filter. Bands the waveform across the canvas so a flat (silent or
// near-silent) clip still produces something visible, and the listener
// can recognise the audio at a glance without opening the file.
//
// Output is a 320×120 JPEG matching the rest of the pipeline (Pipeline
// caches every state as `<id>.jpg` regardless of source). showwavespic
// writes PNG by default — we let ffmpeg re-encode to JPEG via the
// output extension.
//
// ⚠ ffmpeg reads the file as a media container and nothing else, under the
// same guard as a video (video.go, generateVideo; task #390).
func (p *Pipeline) generateAudio(ctx context.Context, node *model.Node, drv storage.Driver) error {
	in, err := p.sourceInput(ctx, drv, node, "filex-aud-*.bin")
	if err != nil {
		return err
	}
	defer in.close()

	if err := os.MkdirAll(p.cacheDir, 0o755); err != nil {
		return err
	}
	return drawWaveform(ctx, in, filepath.Join(p.cacheDir, fmt.Sprintf("%d.jpg", node.ID)))
}

// drawWaveform writes the waveform of the audio `in` to `outPath`. Split out
// from generateAudio so it can be measured against real files without a
// store, a driver or a node behind it (as extractFirstFrame is).
func drawWaveform(ctx context.Context, in input, outPath string) error {
	cmd := in.command(ctx, "ffmpeg", ffmpegArgs(
		[]string{"-y"},
		in.path,
		"-filter_complex",
		fmt.Sprintf("aformat=channel_layouts=mono,showwavespic=s=%dx120:colors=0x3b82f6", thumbMaxWidth),
		"-frames:v", "1",
		outPath,
	)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		if refusedFormat(out) {
			return errNotMedia
		}
		return fmt.Errorf("thumb: ffmpeg(audio): %w (%s)", err, string(out))
	}
	return nil
}
