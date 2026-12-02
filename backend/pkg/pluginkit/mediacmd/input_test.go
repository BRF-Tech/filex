package mediacmd

// The input side (input.go, task #390): every user's file filex gives ffmpeg
// or ffprobe is read as a container and over one protocol, never as a list
// of other places to open.

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestInputGuard_TheTwoWhitelistsBeforeTheInput(t *testing.T) {
	cases := map[string]string{LocalProtocols: "file", ProtocolWhitelist: "http,tcp"}
	for protocols, want := range cases {
		got := InputGuard(protocols)
		exp := []string{"-protocol_whitelist", want, "-format_whitelist", FormatWhitelist}
		if strings.Join(got, "\x00") != strings.Join(exp, "\x00") {
			t.Errorf("InputGuard(%q) = %q, want %q", protocols, got, exp)
		}
	}
	// Each call is its own slice: a caller appending to one must not write
	// into the next caller's.
	a := InputGuard(LocalProtocols)
	_ = append(a[:1], "changed")
	if InputGuard(LocalProtocols)[1] != "file" {
		t.Error("InputGuard hands out a shared slice")
	}
}

// listReaders open what a file names (a manifest, a playlist, a script, a
// session description, a sequence of other files) or read a device. None of
// them may read a user's file.
var listReaders = []string{
	"hls", "dash", "concat", "sdp", "imf", "rtp", "rtsp", "sap",
	"webm_dash_manifest", "image2", "image2pipe", "lavfi", "avisynth",
	"vapoursynth", "dvdvideo", "libopenmpt", "tee", "ffmetadata",
	"v4l2", "video4linux2", "alsa", "pulse", "x11grab", "fbdev", "kmsgrab",
}

func TestFormatWhitelist_NoReaderThatOpensWhatAFileNames(t *testing.T) {
	names := map[string]bool{}
	for _, n := range strings.Split(FormatWhitelist, ",") {
		if n == "" || strings.TrimSpace(n) != n {
			t.Fatalf("FormatWhitelist has an empty or padded entry: %q", FormatWhitelist)
		}
		if names[n] {
			t.Errorf("FormatWhitelist names %q twice", n)
		}
		names[n] = true
	}
	for _, r := range listReaders {
		if names[r] {
			t.Errorf("FormatWhitelist lets a user's file be read as %q, which opens what the file names", r)
		}
	}
}

// Every entry is one of ffmpeg's demuxer names (the first column of
// `ffmpeg -demuxers`, or one of a comma-joined row's names): a name ffmpeg
// does not have matches nothing, and the files it was meant for are refused
// without a word.
//
// ⚠ RED on 0.62.1's list on a full ffmpeg: it said "y4m", and the YUV4MPEG
// demuxer is "yuv4mpegpipe".
func TestFormatWhitelist_EveryNameIsADemuxerOfThisFFmpeg(t *testing.T) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not in PATH; the whitelist's names are unproven on this machine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-hide_banner", "-demuxers").Output()
	if err != nil {
		t.Fatalf("ffmpeg -demuxers: %v", err)
	}
	have := parseDemuxerNames(string(out))
	if len(have) < 100 {
		t.Skipf("this ffmpeg lists %d demuxers; a build that small cannot judge the list", len(have))
	}
	for _, n := range strings.Split(FormatWhitelist, ",") {
		if !have[n] {
			t.Errorf("%q is not a demuxer of %s: it matches nothing in -format_whitelist", n, bin)
		}
	}
}

// parseDemuxerNames reads `ffmpeg -demuxers`: after the "--" line, a flags
// column (D, and d for a device) and the name, which may be several names
// joined by commas ("mov,mp4,m4a,3gp,3g2,mj2").
func parseDemuxerNames(listing string) map[string]bool {
	names := map[string]bool{}
	started := false
	for _, line := range strings.Split(listing, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if !started {
			started = strings.HasPrefix(f[0], "--")
			continue
		}
		if len(f) < 2 || !strings.HasPrefix(f[0], "D") {
			continue
		}
		name := f[1]
		if (name == "d" || name == "E") && len(f) > 2 {
			name = f[2]
		}
		for _, n := range strings.Split(name, ",") {
			names[n] = true
		}
	}
	return names
}

func TestParseDemuxerNames(t *testing.T) {
	listing := "File formats:\n D.. = Demuxing supported\n .E. = Muxing supported\n ..d = Is a device\n ---\n" +
		" D   aac             raw ADTS AAC (Advanced Audio Coding)\n" +
		" D d lavfi           Libavfilter virtual input device\n" +
		" D   mov,mp4,m4a,3gp,3g2,mj2 QuickTime / MOV\n" +
		" DE  matroska,webm   Matroska / WebM\n"
	got := parseDemuxerNames(listing)
	for _, n := range []string{"aac", "lavfi", "mov", "mp4", "mj2", "matroska", "webm"} {
		if !got[n] {
			t.Errorf("%q not read from the listing: %v", n, got)
		}
	}
	for _, n := range []string{"d", "D..", "=", "File"} {
		if got[n] {
			t.Errorf("%q read as a demuxer", n)
		}
	}
}
