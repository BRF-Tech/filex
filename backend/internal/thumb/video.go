package thumb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
)

const (
	// Average luma (0-255) a frame has to clear to count as "something to
	// look at". Video black is 16, not 0 — a frame sitting on the broadcast
	// floor has nothing in it — and measurement on 2026-09-12 showed a
	// threshold of exactly 16 still letting black frames through, so the
	// number carries a margin over the floor rather than sitting on it.
	minFrameLuma = 24
	// How far into the clip the search for an opening frame runs. Long
	// enough for a title card or a fade-in, short enough that one thumbnail
	// never turns into a full decode of a feature film.
	firstFrameWindowSeconds = "10"
)

// ThumbThreads is the most threads a thumbnail's ffmpeg decodes and filters
// with (task #385): mediacmd.Processors, at most this. A thumbnail is
// background work after one picture, and its speed does not matter; each
// frame thread decodes a picture ahead and holds it. Up to the first 0.63
// candidates the thumbnail ffmpeg had no thread count at all, opened a frame
// thread per core it saw (16 on a 20-core machine, whatever the container's
// share), and a 4K 4:2:2 10-bit HEVC thumbnail reached 535-588 MB and was
// killed by a 1280 MiB memory limit next to a stream; with 1 or 2 threads
// the same decode stays at about 300-450 MB. Not Processors alone: a
// container with a memory limit and no CPU limit counts every core. 2, not
// 1: the first pass decodes the opening seconds looking for a bright frame.
const ThumbThreads = 2

// ThumbVideoSlots is how many video thumbnails' ffmpeg this process runs at
// once (task #385). The thumbnail work comes from several places at the
// same time (the storage scan's four workers, the listing refresher's two,
// one per upload or sync), and two 4K decodes that started together next to
// a stream were killed by a 1280 MiB memory limit. A render that waits past
// its time is left pending, not failed, and drawn again later (Assess).
const ThumbVideoSlots = 1

// videoSlots holds ThumbVideoSlots.
var videoSlots = make(chan struct{}, ThumbVideoSlots)

// errThumbBusy is a render that ran out of time waiting for a video slot:
// nothing was drawn and nothing is wrong with the file.
var errThumbBusy = errors.New("thumb: waited for a free video thumbnail slot")

// thumbThreads is the n of a thumbnail ffmpeg's mediacmd.LimitThreads.
func thumbThreads() int { return min(mediacmd.Processors(), ThumbThreads) }

// generateVideo writes the video's FIRST frame to the cache as a JPEG.
//
// "First" needs one qualification, and it is the whole design. A great many
// real videos open on black — a fade-in, a slate, a camera's own leader — so
// the literal frame 0 of a holiday clip is a black rectangle, which tells the
// reader exactly as much as the coloured "MP4" tile it was meant to replace.
// So the rule is: the first frame with something in it, looked for over the
// opening seconds; and when the clip is dark the whole way through, the
// literal first frame, because then black really is what the video looks like.
//
// ⚠ This replaces a single `-ss 1` seek, which failed in two measured ways
// (both on the fixtures in this repo's thumbnail harness, 2026-09-12):
//
//   - A clip SHORTER than one second decoded no frame at all. ffmpeg printed
//     "Output file is empty, nothing was encoded" and exited ZERO, so the
//     pipeline wrote state=ready for a thumbnail that had never been created
//     and the card 404ed on /api/files/thumb/{id} — landing on the generic
//     extension tile with nothing anywhere saying why. A 0.4s fixture
//     reproduced it every time.
//   - One second was not a guard against black either: a 1.6s fade-in puts
//     the one-second mark inside the fade, and the fixture produced a
//     581-byte pure-black JPEG that the pipeline happily called ready.
//
// Both are why every ffmpeg run here is followed by wroteFrame(): ffmpeg's
// exit code does not tell you whether a frame came out, so the file itself is
// the only honest answer.
//
// The video is read in place when it is a local file (source_file.go, issue
// #114): ffmpeg reads the opening seconds, not the whole film.
//
// ⚠⚠ ffmpeg reads the file as a media container and nothing else (task
// #390). It picks the demuxer from the bytes, whatever the name, and a DASH
// manifest or an ffconcat script named film.mp4 made it open what the list
// names: through 0.62.1 a manifest drew the first frame of any video on the
// server, by absolute path, as this file's thumbnail. Every run carries
// mediacmd.InputGuard (containers only, read over file) before its -i; a
// file that is not one fails with errNotMedia, and nothing else is opened.
func (p *Pipeline) generateVideo(ctx context.Context, node *model.Node, drv storage.Driver) error {
	in, err := p.sourceInput(ctx, drv, node, "filex-vid-*.bin")
	if err != nil {
		return err
	}
	defer in.close()

	if err := os.MkdirAll(p.cacheDir, 0o755); err != nil {
		return err
	}
	release, err := acquireVideoSlot(ctx)
	if err != nil {
		return err
	}
	defer release()
	return extractFirstFrame(ctx, in, filepath.Join(p.cacheDir, fmt.Sprintf("%d.jpg", node.ID)))
}

// acquireVideoSlot waits for one of the ThumbVideoSlots, or for ctx:
// errThumbBusy then.
func acquireVideoSlot(ctx context.Context) (release func(), err error) {
	select {
	case videoSlots <- struct{}{}:
		return func() { <-videoSlots }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", errThumbBusy, ctx.Err())
	}
}

// extractFirstFrame writes the opening frame of the video `src` to
// `outPath`. Split out from generateVideo so the decision it makes — which
// frame, and what to do when there is none — can be measured against real
// clips without a store, a driver or a node behind it.
func extractFirstFrame(ctx context.Context, src input, outPath string) error {
	_ = os.Remove(outPath)

	// Pass 1 — the first frame that is not black. signalstats publishes each
	// frame's average luma as metadata and the metadata filter drops the
	// frames below the threshold, so `-frames:v 1` stops on the first one
	// that survives.
	selectBright := fmt.Sprintf(
		"signalstats,metadata=mode=select:key=lavfi.signalstats.YAVG:value=%d:function=greater,scale=%d:-1",
		minFrameLuma, thumbMaxWidth,
	)
	first := src.command(ctx, "ffmpeg", ffmpegArgs(
		[]string{"-y", "-t", firstFrameWindowSeconds},
		src.path,
		"-vf", selectBright,
		"-frames:v", "1",
		"-q:v", "5",
		// ⚠ An OUTPUT option, and it has to stay after the input: given to
		// ffmpeg before `-i` it is parsed as an input option, the image2
		// muxer never gets it, and the run writes nothing at all.
		"-update", "1",
		outPath,
	)...)
	firstOut, firstErr := first.CombinedOutput()
	if firstErr == nil && wroteFrame(outPath) {
		return nil
	}
	if firstErr != nil && refusedFormat(firstOut) {
		// Not a container ffmpeg may read: the second pass would be refused
		// the same way.
		return errNotMedia
	}

	// Pass 2 — the literal first frame. Reached when the opening really is
	// dark (an all-black clip, a night shot) or when signalstats is not
	// available in this ffmpeg build.
	_ = os.Remove(outPath)
	second := src.command(ctx, "ffmpeg", ffmpegArgs(
		[]string{"-y"},
		src.path,
		"-vf", fmt.Sprintf("scale=%d:-1", thumbMaxWidth),
		"-frames:v", "1",
		"-q:v", "5",
		"-update", "1",
		outPath,
	)...)
	secondOut, secondErr := second.CombinedOutput()
	if secondErr != nil && refusedFormat(secondOut) {
		return errNotMedia
	}
	if secondErr != nil {
		return fmt.Errorf("thumb: ffmpeg: %w (%s)", secondErr, string(secondOut))
	}
	if !wroteFrame(outPath) {
		// Exit code zero, no frame. Say so, and carry what the first pass
		// reported too — when a file is damaged the two runs usually fail
		// for the same reason and only one of them prints it.
		return fmt.Errorf(
			"thumb: ffmpeg exited 0 but wrote no frame (first pass: %v %s) (second pass: %s)",
			firstErr, tail(string(firstOut)), tail(string(secondOut)),
		)
	}
	return nil
}

// errNotMedia is a thumbnail's reason when ffmpeg found no container it may
// read the file as (mediacmd.FormatWhitelist): a manifest, a playlist, a
// concat script or an image sequence under a video or audio name. ffmpeg
// opened nothing else.
var errNotMedia = errors.New("thumb: ffmpeg: the content is not a media container filex reads (a playlist, manifest or list is not opened)")

// ffmpegArgs is a thumbnail ffmpeg's command line: the options before the
// input, mediacmd.InputGuard, the input, then the rest, with the thread
// counts of mediacmd.LimitThreads at thumbThreads (task #385). The guard is
// the one rule for every user's file filex gives ffmpeg (task #390); both
// are written here once so no pass can leave them out.
func ffmpegArgs(before []string, input string, after ...string) []string {
	args := append([]string(nil), before...)
	args = append(args, mediacmd.InputGuard(mediacmd.LocalProtocols)...)
	args = append(args, "-i", input)
	return mediacmd.LimitThreads(append(args, after...), thumbThreads())
}

// refusedFormat says whether ffmpeg's transcript is the format whitelist
// refusing the input ("Format not on whitelist", or the "not on the
// whitelist" a nested open prints).
func refusedFormat(out []byte) bool {
	s := strings.ToLower(string(out))
	return strings.Contains(s, "not on whitelist") || strings.Contains(s, "not on the whitelist")
}

// wroteFrame answers the only question that matters after an ffmpeg or
// ghostscript run: is there an image on disk? Their exit codes do not say —
// ffmpeg reports success for "Output file is empty, nothing was encoded" —
// so the pipeline must not take a zero exit as proof that a card has
// something to show.
func wroteFrame(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() > 0
}

// tail keeps the end of a subprocess transcript — the part with the error in
// it. ffmpeg leads with a banner and a stream dump nobody needs in a log line.
func tail(s string) string {
	const max = 400
	if len(s) <= max {
		return s
	}
	return "…" + s[len(s)-max:]
}
