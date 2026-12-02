package wasmplugin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── media_probe: ffprobe's JSON read into the contract (task #385) ─────

// What ffprobe 8.1 answers for a camera file: a 10-bit 4:2:2 picture turned
// a quarter, interlaced, two sound tracks, a subtitle, and a cover picture
// that is not a picture to play.
const probeSample = `{
  "streams": [
    { "index": 0, "codec_type": "video", "codec_name": "h264", "profile": "High 4:2:2",
      "pix_fmt": "yuv422p10le", "width": 1920, "height": 1080,
      "avg_frame_rate": "30000/1001", "r_frame_rate": "60000/1001", "field_order": "tt",
      "color_transfer": "arib-std-b67", "color_primaries": "bt2020", "bit_rate": "50000000",
      "disposition": { "default": 1 }, "tags": { "language": "und" },
      "side_data_list": [ { "side_data_type": "Display Matrix", "rotation": -90 } ] },
    { "index": 1, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2,
      "channel_layout": "stereo", "sample_rate": "48000", "bit_rate": "192000",
      "disposition": { "default": 1 }, "tags": { "language": "tur" } },
    { "index": 2, "codec_type": "audio", "codec_name": "ac3", "channels": 6,
      "channel_layout": "5.1(side)", "sample_rate": "48000",
      "disposition": { "default": 0 }, "tags": { "language": "eng" } },
    { "index": 3, "codec_type": "subtitle", "codec_name": "mov_text",
      "disposition": { "default": 0 }, "tags": { "language": "eng" } },
    { "index": 4, "codec_type": "video", "codec_name": "mjpeg", "pix_fmt": "yuvj420p",
      "width": 600, "height": 600, "avg_frame_rate": "0/0",
      "disposition": { "default": 0, "attached_pic": 1 } },
    { "index": 5, "codec_type": "data", "codec_name": "bin_data" }
  ],
  "format": { "format_name": "mov,mp4,m4a,3gp,3g2,mj2", "duration": "5423.400000",
    "size": "32681544213", "bit_rate": "48210000" }
}`

func TestParseProbe(t *testing.T) {
	p, err := parseProbe([]byte(probeSample))
	require.NoError(t, err)
	assert.Equal(t, 5423.4, p.DurationS)
	assert.Equal(t, "mov,mp4,m4a,3gp,3g2,mj2", p.Container)
	assert.Equal(t, int64(32681544213), p.Size, "past 4 GiB")
	assert.Equal(t, int64(48210000), p.BitRate)

	require.Len(t, p.Video, 1, "the cover picture is not a picture to play")
	v := p.Video[0]
	assert.Equal(t, wire.MediaVideoStream{
		Index: 0, Codec: "h264", Profile: "High 4:2:2", PixFmt: "yuv422p10le",
		Chroma: "4:2:2", BitDepth: 10, Width: 1920, Height: 1080, FPS: 29.97,
		Rotation: 90, FieldOrder: "tt", ColorTransfer: "arib-std-b67", ColorPrimaries: "bt2020",
		BitRate: 50000000, Default: true,
	}, v)

	require.Len(t, p.Audio, 2)
	assert.Equal(t, wire.MediaAudioStream{Index: 1, Codec: "aac", Profile: "LC", Channels: 2, Layout: "stereo",
		SampleRate: 48000, BitRate: 192000, Language: "tur", Default: true}, p.Audio[0])
	assert.Equal(t, 6, p.Audio[1].Channels)
	assert.False(t, p.Audio[1].Default)
	require.Len(t, p.Subtitles, 1)
	assert.Equal(t, wire.MediaSubtitleInfo{Index: 3, Codec: "mov_text", Language: "eng"}, p.Subtitles[0])
}

// The lists are empty, never absent: a sound file has no video and says so.
func TestParseProbe_EmptyListsAndBadAnswers(t *testing.T) {
	p, err := parseProbe([]byte(`{"streams":[{"index":0,"codec_type":"audio","codec_name":"flac","channels":2,"sample_rate":"96000"}],"format":{"format_name":"flac","duration":"N/A"}}`))
	require.NoError(t, err)
	assert.NotNil(t, p.Video)
	assert.Empty(t, p.Video)
	assert.NotNil(t, p.Subtitles)
	assert.Equal(t, 0.0, p.DurationS, "N/A is unknown")
	assert.Equal(t, 96000, p.Audio[0].SampleRate)

	_, err = parseProbe([]byte(`not json`))
	assert.Error(t, err)
}

func TestPixFmtFacts(t *testing.T) {
	for pf, want := range map[string]struct {
		chroma string
		depth  int
	}{
		"yuv420p":     {"4:2:0", 8},
		"yuvj420p":    {"4:2:0", 8},
		"yuv420p10le": {"4:2:0", 10},
		"yuv422p10le": {"4:2:2", 10},
		"yuv422p12be": {"4:2:2", 12},
		"yuv444p16le": {"4:4:4", 16},
		"yuva444p10":  {"4:4:4", 10},
		"nv12":        {"4:2:0", 8},
		"p010le":      {"4:2:0", 10},
		"p016le":      {"4:2:0", 16},
		"p210le":      {"4:2:2", 10},
		"p410le":      {"4:4:4", 10},
		"y210le":      {"4:2:2", 10},
		"yuyv422":     {"4:2:2", 8},
		"yuv411p":     {"4:1:1", 8},
		"yuv440p":     {"4:4:0", 8},
		"yuv410p":     {"4:1:0", 8},
		"gray":        {"4:0:0", 8},
		"gray12le":    {"4:0:0", 12},
		"gbrp10le":    {"", 10},
		"rgb24":       {"", 8},
		"":            {"", 0},
	} {
		c, d := pixFmtFacts(pf)
		assert.Equal(t, want.chroma, c, "%s chroma", pf)
		assert.Equal(t, want.depth, d, "%s depth", pf)
	}
}

func TestProbeRateRotationFieldOrder(t *testing.T) {
	assert.Equal(t, 29.97, rate("30000/1001"))
	assert.Equal(t, 23.976, rate("24000/1001"))
	assert.Equal(t, 25.0, rate("25"))
	assert.Equal(t, 0.0, rate("0/0"))
	assert.Equal(t, 0.0, rate("x"))

	f90 := -90.0
	f180 := 180.0
	assert.Equal(t, 90, rotation("", []probeSideData{{Rotation: &f90}}), "the display matrix turns the other way")
	assert.Equal(t, 180, rotation("", []probeSideData{{}, {Rotation: &f180}}))
	assert.Equal(t, 270, rotation("270", nil), "the old rotate tag")
	assert.Equal(t, 270, rotation("-90", nil))
	assert.Equal(t, 0, rotation("", nil))

	for _, fo := range []string{"progressive", "tt", "bb", "tb", "bt"} {
		assert.Equal(t, fo, fieldOrder(fo))
	}
	assert.Equal(t, "", fieldOrder("unknown"))
	assert.Equal(t, "", fieldOrder("TT"))
}
