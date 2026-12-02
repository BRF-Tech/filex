package thumb

// What ffmpeg may read a user's file as (task #390).
//
// ffmpeg picks the demuxer from the bytes. Through 0.62.1 a DASH manifest
// uploaded under a video name made the thumbnail the first frame of any
// video on the server it named by absolute path (measured on the 0.62.1
// image's ffmpeg 8.1.3), and an ffconcat script drew the files next to it.
// Every thumbnail ffmpeg now carries mediacmd.InputGuard: containers only,
// read over file.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
)

// recordingFFmpeg puts an ffmpeg first on PATH that writes each run's
// arguments (one per line, a line "--run--" after each run) and fails.
func recordingFFmpeg(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in ffmpeg is a shell script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\" >> '" + log + "'; done\n" +
		"printf -- '--run--\\n' >> '" + log + "'\n" +
		"echo 'stand-in ffmpeg: no frame' >&2\n" +
		"exit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// runsOf reads the stand-in's log back as one argument list per run.
func runsOf(t *testing.T, log string) [][]string {
	t.Helper()
	b, err := os.ReadFile(log)
	require.NoError(t, err)
	var runs [][]string
	var cur []string
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if line == "--run--" {
			runs = append(runs, cur)
			cur = nil
			continue
		}
		cur = append(cur, line)
	}
	return runs
}

// requireGuardBeforeInput fails unless the guard stands, whole and in order,
// before the run's one -i.
func requireGuardBeforeInput(t *testing.T, args []string, input string) {
	t.Helper()
	at := -1
	for i, a := range args {
		if a == "-i" {
			require.Equal(t, -1, at, "a thumbnail ffmpeg reads one input: %q", args)
			at = i
		}
	}
	require.GreaterOrEqual(t, at, 6, "no -i, or no room for the guard before it: %q", args)
	require.Equal(t, input, args[at+1])
	// mediacmd.LimitThreads writes the input's -threads right before its -i.
	n := strconv.Itoa(thumbThreads())
	require.Equal(t, []string{"-threads", n}, args[at-2:at], "the input's decoder threads (task #385): %q", args)
	guard := mediacmd.InputGuard(mediacmd.LocalProtocols)
	require.Equal(t, guard, args[at-2-len(guard):at-2],
		"the input is not read under the guard (containers only, over file): %q", args)
}

// ⚠ Task #385: a thumbnail ffmpeg had no thread count, opened a frame thread
// per core it saw (16 on a 20-core machine) and a 4K 4:2:2 10-bit HEVC
// thumbnail was killed by a 1280 MiB memory limit next to a stream. Every
// run decodes and filters with at most ThumbThreads.
func TestThumbFFmpeg_EveryRunHasFewThreads(t *testing.T) {
	log := recordingFFmpeg(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "clip.mp4")
	require.NoError(t, os.WriteFile(src, []byte("not really a film"), 0o600))

	require.Error(t, extractFirstFrame(context.Background(), pathInput(src), filepath.Join(dir, "v.jpg")))
	require.Error(t, drawWaveform(context.Background(), pathInput(src), filepath.Join(dir, "a.jpg")))

	require.LessOrEqual(t, thumbThreads(), ThumbThreads)
	require.GreaterOrEqual(t, thumbThreads(), 1)
	n := strconv.Itoa(thumbThreads())
	runs := runsOf(t, log)
	require.Len(t, runs, 3)
	for _, args := range runs {
		require.Equal(t, []string{"-filter_threads", n, "-filter_complex_threads", n}, args[:4], "%q", args)
		requireGuardBeforeInput(t, args, src)
	}
}

// ⚠ Task #385: video thumbnails run one ffmpeg at a time (ThumbVideoSlots);
// a render that runs out of time waiting is errThumbBusy, which the pipeline
// leaves pending (drawn again later), not failed.
func TestThumbVideoSlots_AWaitThatRunsOutIsBusyNotAFailure(t *testing.T) {
	var held []func()
	for range ThumbVideoSlots {
		release, err := acquireVideoSlot(context.Background())
		require.NoError(t, err)
		held = append(held, release)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := acquireVideoSlot(ctx)
	require.ErrorIs(t, err, errThumbBusy)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	held[0]()
	release, err := acquireVideoSlot(context.Background())
	require.NoError(t, err, "a released slot is free again")
	release()
	for _, r := range held[1:] {
		r()
	}
}

// Both passes of a video's first frame and an audio's waveform read their
// input under the guard.
//
// ⚠ RED on 0.62.1: no thumbnail ffmpeg had a format or protocol whitelist
// (and drawWaveform did not exist; generateAudio wrote its command inline).
func TestThumbFFmpeg_EveryRunReadsTheInputUnderTheGuard(t *testing.T) {
	log := recordingFFmpeg(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "clip.mp4")
	require.NoError(t, os.WriteFile(src, []byte("not really a film"), 0o600))

	require.Error(t, extractFirstFrame(context.Background(), pathInput(src), filepath.Join(dir, "v.jpg")))
	require.Error(t, drawWaveform(context.Background(), pathInput(src), filepath.Join(dir, "a.jpg")))

	runs := runsOf(t, log)
	require.Len(t, runs, 3, "two passes for the video, one for the audio")
	for _, args := range runs {
		requireGuardBeforeInput(t, args, src)
	}
	// the opening window stays an input option, ahead of the guard (after
	// the filter thread counts mediacmd.LimitThreads writes first)
	require.Equal(t, []string{"-y", "-t", firstFrameWindowSeconds}, runs[0][4:7])
}

// A refusal by the whitelist ends the video at once with errNotMedia: the
// second pass would be refused the same way.
func TestThumbFFmpeg_ARefusedFormatIsSaidOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in ffmpeg is a shell script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf -- '--run--\\n' >> '" + log + "'\n" +
		"echo \"[in#0 @ 0x1] Format not on whitelist 'mov,matroska'\" >&2\nexit 234\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	src := filepath.Join(dir, "film.mp4")
	require.NoError(t, os.WriteFile(src, []byte("<MPD/>"), 0o600))

	err := extractFirstFrame(context.Background(), pathInput(src), filepath.Join(dir, "v.jpg"))
	require.ErrorIs(t, err, errNotMedia)
	require.Len(t, runsOf(t, log), 1, "the second pass ran after the whitelist refused the file")
	require.ErrorIs(t, drawWaveform(context.Background(), pathInput(src), filepath.Join(dir, "a.jpg")), errNotMedia)
}

func TestRefusedFormat(t *testing.T) {
	require.True(t, refusedFormat([]byte("[in#0 @ 0x7a] Format not on whitelist 'mov'")))
	require.True(t, refusedFormat([]byte("[dash @ 0x7d] Format not on whitelist 'mov'")))
	require.True(t, refusedFormat([]byte("Protocol 'http' not on whitelist 'file'!")))
	require.False(t, refusedFormat([]byte("Invalid data found when processing input")))
}

// dashManifest is a DASH manifest whose one representation is the file at
// target (an absolute path), the shape the measurement used.
func dashManifest(target, mime string) []byte {
	return []byte(`<?xml version="1.0"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011" type="static" mediaPresentationDuration="PT2S" minBufferTime="PT1S">
 <Period>
  <AdaptationSet mimeType="` + mime + `">
   <Representation id="1" bandwidth="100000">
    <BaseURL>` + filepath.ToSlash(target) + `</BaseURL>
   </Representation>
  </AdaptationSet>
 </Period>
</MPD>
`)
}

// makeAudio renders a one-second tone with ffmpeg itself.
func makeAudio(t *testing.T, path string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffmpeg", "-y", "-loglevel", "error", "-f", "lavfi", "-i", "sine=d=1", path).CombinedOutput()
	require.NoError(t, err, "building the audio fixture failed: %s", string(out))
	return path
}

// A manifest or a concat script under a video or audio name draws nothing:
// not the video it names elsewhere on the server, not the one next to it.
// Real files still draw.
//
// ⚠ RED on 0.62.1 with an ffmpeg that has the DASH demuxer (libxml2, the
// image's and the distributions' builds): the manifest's thumbnail was the
// other video's first frame, and the concat script's the neighbour's.
func TestThumbFFmpeg_AListUnderAMediaNameDrawsNothingElse(t *testing.T) {
	ffmpegOrSkip(t)
	elsewhere := t.TempDir()
	secret := makeClip(t, elsewhere, "secret.mp4", "-f", "lavfi", "-i", "color=c=red:s=64x48:d=2")
	secretAudio := makeAudio(t, filepath.Join(elsewhere, "secret.m4a"))

	up := t.TempDir()
	makeClip(t, up, "neighbor.mp4", "-f", "lavfi", "-i", "color=c=green:s=64x48:d=2")
	manifest := filepath.Join(up, "film.mp4")
	require.NoError(t, os.WriteFile(manifest, dashManifest(secret, "video/mp4"), 0o600))
	concat := filepath.Join(up, "list.mp4")
	require.NoError(t, os.WriteFile(concat, []byte("ffconcat version 1.0\nfile neighbor.mp4\n"), 0o600))
	audioManifest := filepath.Join(up, "song.mp3")
	require.NoError(t, os.WriteFile(audioManifest, dashManifest(secretAudio, "audio/mp4"), 0o600))

	for _, src := range []string{manifest, concat} {
		out := filepath.Join(up, filepath.Base(src)+".jpg")
		err := extractFirstFrame(context.Background(), pathInput(src), out)
		require.ErrorIs(t, err, errNotMedia, "%s", filepath.Base(src))
		require.False(t, wroteFrame(out), "%s drew a picture of another file", filepath.Base(src))
	}
	for _, src := range []string{audioManifest, concat} {
		out := filepath.Join(up, filepath.Base(src)+".wave.jpg")
		err := drawWaveform(context.Background(), pathInput(src), out)
		require.ErrorIs(t, err, errNotMedia, "%s", filepath.Base(src))
		require.False(t, wroteFrame(out), "%s drew the waveform of another file", filepath.Base(src))
	}

	// the real files: a video and a tone, each under the guard
	out := filepath.Join(up, "real.jpg")
	require.NoError(t, extractFirstFrame(context.Background(), pathInput(secret), out))
	require.True(t, wroteFrame(out))
	wave := filepath.Join(up, "real.wave.jpg")
	require.NoError(t, drawWaveform(context.Background(), pathInput(makeAudio(t, filepath.Join(up, "tone.wav"))), wave))
	require.True(t, wroteFrame(wave))
}
