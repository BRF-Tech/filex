package wasmplugin

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── media_probe: ffprobe, read into wire.MediaProbe ────────────────────
//
// ffprobe reads the file the way a transcode does: through the loopback
// source, from where the file is, under a token that lives for the probe.
// Its JSON is read here, once, into the shape the contract promises, with
// the two facts an app needs most and ffprobe does not state: the chroma
// subsampling and the bit depth, read from the pixel format.

// mediaProbeOutMax is the most of ffprobe's answer read; a file with more
// streams than that is not one a player opens.
const mediaProbeOutMax = 1 << 20

// probe runs ffprobe on a file.
func (m *mediaManager) probe(ctx context.Context, f mediaFile, timeout time.Duration) (*wire.MediaProbe, error) {
	bin := enginebin.Probe().Path(enginebin.FFprobe)
	if bin == "" {
		return nil, hostErr(wire.ErrUnavailable, "ffprobe is not installed on this server")
	}
	base, err := m.sourceBase()
	if err != nil {
		return nil, hostErr(wire.ErrUnavailable, "the media source cannot listen: "+err.Error())
	}
	token, give := m.lendSource(f)
	defer give()
	input := base + mediaSourcePrefix + token

	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dir, err := os.MkdirTemp(m.reg.spoolRoot(), "probe-")
	if err != nil {
		return nil, hostErr(wire.ErrInternal, "probe: "+err.Error())
	}
	defer os.RemoveAll(dir)
	// The one input rule for a user's file (mediacmd.InputGuard, task #390):
	// containers only, read over the loopback source.
	args := append([]string{"-v", "error", "-hide_banner"}, mediacmd.InputGuard(mediacmd.ProtocolWhitelist)...)
	args = append(args, "-show_format", "-show_streams", "-print_format", "json", "-i", input)
	cmd := exec.CommandContext(pctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = mediaEnv(dir)
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = 2 * time.Second
	out := &capBuffer{max: mediaProbeOutMax}
	stderr := newScrubTail(2<<10, input, token)
	cmd.Stdout = out
	cmd.Stderr = stderr
	err = cmd.Run()
	switch {
	case pctx.Err() != nil && ctx.Err() == nil:
		return nil, hostErr(wire.ErrTimeout, "ffprobe did not finish in "+timeout.String())
	case ctx.Err() != nil:
		return nil, hostErr(wire.ErrTimeout, "the call ended before ffprobe did")
	case out.over:
		return nil, hostErr(wire.ErrTooLarge, "ffprobe's answer is larger than a player reads")
	case err != nil:
		msg := firstLine(stderr.String(), err)
		return nil, hostErr(wire.ErrInvalid, "ffprobe cannot read the file: "+msg)
	}
	p, perr := parseProbe(out.buf)
	if perr != nil {
		return nil, hostErr(wire.ErrInternal, "ffprobe's answer: "+perr.Error())
	}
	if p.Size == 0 {
		p.Size = f.size
	}
	return p, nil
}

// capBuffer keeps the first max bytes and notes anything past them.
type capBuffer struct {
	buf  []byte
	max  int
	over bool
}

func (c *capBuffer) Write(p []byte) (int, error) {
	if room := c.max - len(c.buf); room < len(p) {
		c.over = true
		if room > 0 {
			c.buf = append(c.buf, p[:room]...)
		}
		return len(p), nil
	}
	c.buf = append(c.buf, p...)
	return len(p), nil
}

// ffprobe's JSON, the parts read.
type probeJSON struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
		BitRate    string `json:"bit_rate"`
		Size       string `json:"size"`
	} `json:"format"`
	Streams []struct {
		Index            int    `json:"index"`
		CodecType        string `json:"codec_type"`
		CodecName        string `json:"codec_name"`
		Profile          string `json:"profile"`
		PixFmt           string `json:"pix_fmt"`
		Width            int    `json:"width"`
		Height           int    `json:"height"`
		AvgFrameRate     string `json:"avg_frame_rate"`
		FieldOrder       string `json:"field_order"`
		RFrameRate       string `json:"r_frame_rate"`
		BitsPerRawSample string `json:"bits_per_raw_sample"`
		ColorTransfer    string `json:"color_transfer"`
		ColorPrimaries   string `json:"color_primaries"`
		BitRate          string `json:"bit_rate"`
		Channels         int    `json:"channels"`
		ChannelLayout    string `json:"channel_layout"`
		SampleRate       string `json:"sample_rate"`
		Disposition      struct {
			Default int `json:"default"`
		} `json:"disposition"`
		Tags         map[string]string `json:"tags"`
		SideDataList []probeSideData   `json:"side_data_list"`
	} `json:"streams"`
}

// probeSideData is one side data entry of a stream: the display matrix
// carries the rotation.
type probeSideData struct {
	Rotation *float64 `json:"rotation"`
}

// parseProbe reads ffprobe's JSON into the contract's shape. The lists are
// empty, never absent.
func parseProbe(raw []byte) (*wire.MediaProbe, error) {
	var j probeJSON
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, err
	}
	p := &wire.MediaProbe{
		DurationS: atof(j.Format.Duration),
		Container: j.Format.FormatName,
		BitRate:   atoi64(j.Format.BitRate),
		Size:      atoi64(j.Format.Size),
		Video:     []wire.MediaVideoStream{},
		Audio:     []wire.MediaAudioStream{},
		Subtitles: []wire.MediaSubtitleInfo{},
	}
	for _, s := range j.Streams {
		lang := s.Tags["language"]
		def := s.Disposition.Default == 1
		switch s.CodecType {
		case "video":
			// A cover picture in a music file is a "video" stream of one
			// frame; it is not a picture to play.
			if s.CodecName == "mjpeg" || s.CodecName == "png" {
				if s.AvgFrameRate == "0/0" || s.Tags["comment"] == "Cover (front)" {
					continue
				}
			}
			chroma, depth := pixFmtFacts(s.PixFmt)
			if d, err := strconv.Atoi(s.BitsPerRawSample); err == nil && d > 0 {
				depth = d
			}
			fps := rate(s.AvgFrameRate)
			if fps == 0 {
				fps = rate(s.RFrameRate)
			}
			p.Video = append(p.Video, wire.MediaVideoStream{
				Index: s.Index, Codec: s.CodecName, Profile: s.Profile, PixFmt: s.PixFmt,
				Chroma: chroma, BitDepth: depth, Width: s.Width, Height: s.Height,
				FPS: fps, Rotation: rotation(s.Tags["rotate"], s.SideDataList),
				FieldOrder:    fieldOrder(s.FieldOrder),
				ColorTransfer: s.ColorTransfer, ColorPrimaries: s.ColorPrimaries,
				BitRate: atoi64(s.BitRate), Default: def,
			})
		case "audio":
			p.Audio = append(p.Audio, wire.MediaAudioStream{
				Index: s.Index, Codec: s.CodecName, Profile: s.Profile, Channels: s.Channels,
				Layout: s.ChannelLayout, SampleRate: int(atoi64(s.SampleRate)),
				BitRate: atoi64(s.BitRate), Language: lang, Default: def,
			})
		case "subtitle":
			p.Subtitles = append(p.Subtitles, wire.MediaSubtitleInfo{Index: s.Index, Codec: s.CodecName, Language: lang, Default: def})
		}
	}
	return p, nil
}

// semiPlanarDepth are the pixel formats whose name does not end in their
// depth (nv12 is 8 bits, p010 is 10).
var semiPlanarDepth = map[string]int{
	"nv12": 8, "nv21": 8, "nv16": 8, "nv24": 8, "nv42": 8, "nv20": 10, "y210": 10, "y212": 12,
	"p010": 10, "p012": 12, "p016": 16, "p210": 10, "p212": 12, "p216": 16, "p410": 10, "p412": 12, "p416": 16,
}

// planarDepthRe is a planar format whose name ends in its depth:
// yuv420p10, yuvj422p12, gbrp10, gbrap16, gray12, ya16.
var planarDepthRe = regexp.MustCompile(`^(?:yuvj?a?[0-9]{3}p|gbra?p|gray|ya)([0-9]{1,2})$`)

// pixFmtFacts reads the chroma subsampling and the bit depth from a pixel
// format's name: yuv420p → 4:2:0, 8; yuv422p10le → 4:2:2, 10; p010le →
// 4:2:0, 10; gray12le → 4:0:0, 12; an RGB format → "", 8 unless its name
// says otherwise.
func pixFmtFacts(pf string) (string, int) {
	pf = strings.ToLower(strings.TrimSpace(pf))
	if pf == "" {
		return "", 0
	}
	core := strings.TrimSuffix(strings.TrimSuffix(pf, "le"), "be")
	depth := 8
	if d, ok := semiPlanarDepth[core]; ok {
		depth = d
	} else if m := planarDepthRe.FindStringSubmatch(core); m != nil {
		if d, err := strconv.Atoi(m[1]); err == nil && d >= 8 && d <= 16 {
			depth = d
		}
	}
	has := func(prefixes ...string) bool {
		for _, p := range prefixes {
			if strings.HasPrefix(core, p) {
				return true
			}
		}
		return false
	}
	switch {
	case has("yuv420", "yuvj420", "yuva420", "nv12", "nv21", "p01"):
		return "4:2:0", depth
	case has("yuv422", "yuvj422", "yuva422", "nv16", "nv20", "p21", "yuyv422", "uyvy422", "yvyu422", "y21"):
		return "4:2:2", depth
	case has("yuv444", "yuvj444", "yuva444", "nv24", "nv42", "p41"):
		return "4:4:4", depth
	case has("yuv411", "yuvj411", "uyyvyy411"):
		return "4:1:1", depth
	case has("yuv440", "yuvj440"):
		return "4:4:0", depth
	case has("yuv410"):
		return "4:1:0", depth
	case has("gray", "ya"):
		return "4:0:0", depth
	}
	return "", depth
}

// fieldOrder keeps ffprobe's field order when it is one of the five it
// states ("unknown" and anything else is "").
func fieldOrder(fo string) string {
	switch fo {
	case "progressive", "tt", "bb", "tb", "bt":
		return fo
	}
	return ""
}

// rate reads "30000/1001" (or "25") as frames per second, three decimals.
func rate(s string) float64 {
	num, den, ok := strings.Cut(s, "/")
	n := atof(num)
	d := 1.0
	if ok {
		d = atof(den)
	}
	if n <= 0 || d <= 0 {
		return 0
	}
	return math.Round(n/d*1000) / 1000
}

// rotation is the display rotation in whole degrees, 0..270: the rotate tag
// of older files, else the display matrix (whose angle is counter-clockwise
// and negative for a clockwise turn).
func rotation(tag string, side []probeSideData) int {
	deg := 0.0
	if tag != "" {
		deg = atof(tag)
	} else {
		for _, sd := range side {
			if sd.Rotation != nil {
				deg = -*sd.Rotation
				break
			}
		}
	}
	r := int(math.Round(deg)) % 360
	if r < 0 {
		r += 360
	}
	return r
}

func atof(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

func atoi64(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}
