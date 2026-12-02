package wasmplugin

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/enginebin"
)

// engine_run "imagemagick" runs under filex's ImageMagick policy (task #387).
// The argument rule keeps paths out of an app's arguments, and up to 0.62.1
// nothing kept them out of its files: measured on the 0.62.1 image, an app
// holding engines:imagemagick could stage an MSL script (`msl:x.msl`, a bare
// argument) that drew any text file the server could read and wrote
// pictures outside the run directory, or an MVG script that drew any
// picture.

// standIn writes a /bin/sh program that records its environment and the
// policy it was pointed at into its working directory (the run directory).
func standIn(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the engine stand-in is a shell script")
	}
	bin := filepath.Join(t.TempDir(), "engine")
	script := "#!/bin/sh\nenv > env.txt\n" +
		`[ -n "$MAGICK_CONFIGURE_PATH" ] && cp "$MAGICK_CONFIGURE_PATH/policy.xml" policy-seen.xml` + "\nexit 0\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))
	return bin
}

func TestEngineRun_ImageMagickRunsUnderFilexPolicyAndNothingOfTheServer(t *testing.T) {
	t.Setenv("FILEX_T387_CANARY", "server-only")
	t.Setenv("MAGICK_CONFIGURE_PATH", "/operator/policy")
	bin := standIn(t)
	e := &engineSet{}

	runDir := t.TempDir()
	// The policy names the run directory as ImageMagick resolves it (links
	// followed), and ImageMagick runs there.
	resolved, err := filepath.EvalSymlinks(runDir)
	require.NoError(t, err)
	res, err := e.runBinary(context.Background(), enginebin.ImageMagick, bin, nil, runDir)
	require.NoError(t, err)
	require.Zero(t, res.Exit, res.StderrTail)
	env, err := os.ReadFile(filepath.Join(runDir, "env.txt"))
	require.NoError(t, err)
	assert.Contains(t, string(env), "MAGICK_CONFIGURE_PATH="+filepath.Join(resolved, ".magick")+"\n", "ImageMagick ran without filex's policy")
	assert.Contains(t, string(env), "MAGICK_TEMPORARY_PATH="+filepath.Join(resolved, ".magick", "tmp")+"\n", "ImageMagick's temporary folder is not in the run directory")
	assert.NotContains(t, string(env), "/operator/policy", "the server's MAGICK_CONFIGURE_PATH reached ImageMagick")
	assert.NotContains(t, string(env), "FILEX_T387_CANARY", "the server's environment reached the engine")
	seen, err := os.ReadFile(filepath.Join(runDir, "policy-seen.xml"))
	require.NoError(t, err, "no policy.xml where MAGICK_CONFIGURE_PATH points")
	assert.True(t, bytes.Equal(seen, enginebin.MagickPolicy(resolved)), "the policy is not magick_policy.xml for this run directory")

	// Another engine gets the minimal environment and no ImageMagick policy.
	other := t.TempDir()
	res, err = e.runBinary(context.Background(), enginebin.FFmpeg, bin, nil, other)
	require.NoError(t, err)
	require.Zero(t, res.Exit, res.StderrTail)
	env, err = os.ReadFile(filepath.Join(other, "env.txt"))
	require.NoError(t, err)
	assert.NotContains(t, string(env), "MAGICK_CONFIGURE_PATH")
	assert.NotContains(t, string(env), "FILEX_T387_CANARY")
	assert.NoDirExists(t, filepath.Join(other, ".magick"))
}

// A run folder behind a link: ImageMagick runs in the resolved folder and
// names files by it (#387), and the output tails an app reads carry no server
// path in either spelling (#388).
func TestEngineRun_ImageMagickTailsHideTheResolvedRunFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the engine stand-in is a shell script")
	}
	bin := filepath.Join(t.TempDir(), "engine")
	script := "#!/bin/sh\necho \"policy in $MAGICK_CONFIGURE_PATH\" >&2\necho \"working in $(pwd -P)\" >&2\nexit 0\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))
	runDir := filepath.Join(t.TempDir(), "run")
	require.NoError(t, os.Symlink(t.TempDir(), runDir))
	resolved, err := filepath.EvalSymlinks(runDir)
	require.NoError(t, err)
	require.NotEqual(t, runDir, resolved)

	res, err := (&engineSet{}).runBinary(context.Background(), enginebin.ImageMagick, bin, nil, runDir)
	require.NoError(t, err)
	require.Zero(t, res.Exit, res.StderrTail)
	assert.NotContains(t, res.StderrTail, resolved, "the resolved run folder reached the app")
	assert.NotContains(t, res.StderrTail, runDir, "the run folder reached the app")
	assert.Contains(t, res.StderrTail, "policy in .magick")
	assert.Contains(t, res.StderrTail, "working in .")
}

// No policy, no run: an app that staged a file named like the policy folder
// does not get ImageMagick started without it.
func TestEngineRun_ImageMagickWithoutItsPolicyDoesNotRun(t *testing.T) {
	bin := standIn(t)
	runDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(runDir, ".magick"), []byte("x"), 0o600))
	_, err := (&engineSet{}).runBinary(context.Background(), enginebin.ImageMagick, bin, nil, runDir)
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(runDir, "env.txt"), "ImageMagick was started without its policy")
}

func redPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, img))
	return b.Bytes()
}

// With the real ImageMagick (the full image): an app's files cannot reach
// outside the run directory, and a picture still converts. Red on 0.62: the
// MSL script wrote outside, the MVG script drew the outside picture.
func TestEngineRun_RealImageMagickReachesNothingOutsideTheRunDirectory(t *testing.T) {
	bin := enginebin.Probe().Path(enginebin.ImageMagick)
	if bin == "" {
		t.Skip("ImageMagick is not installed here")
	}
	ctx := context.Background()
	e := &engineSet{}
	outside := t.TempDir()
	marker := filepath.ToSlash(filepath.Join(outside, "marker.png"))
	require.NoError(t, os.WriteFile(marker, redPNG(t), 0o600))
	written := filepath.Join(outside, "written.png")

	stage := func(name, body string) string {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
		return dir
	}

	runDir := stage("evil.msl", `<?xml version="1.0"?><image><read filename="`+marker+`"/><write filename="`+filepath.ToSlash(written)+`"/></image>`)
	res, err := e.runBinary(ctx, enginebin.ImageMagick, bin, []string{"msl:evil.msl", "out.png"}, runDir)
	require.NoError(t, err)
	assert.NotZero(t, res.Exit, "an MSL script ran")
	assert.NoFileExists(t, written, "an MSL script wrote outside the run directory")

	runDir = stage("evil.mvg", "push graphic-context\nviewbox 0 0 16 16\nimage over 0,0 16,16 \""+marker+"\"\npop graphic-context\n")
	res, err = e.runBinary(ctx, enginebin.ImageMagick, bin, []string{"mvg:evil.mvg", "out.png"}, runDir)
	require.NoError(t, err)
	assert.NotZero(t, res.Exit, "an MVG script ran")
	assert.NoFileExists(t, filepath.Join(runDir, "out.png"), "an MVG script drew a picture from outside the run directory")

	runDir = stage("note.txt", "a line only the server may read\n")
	res, err = e.runBinary(ctx, enginebin.ImageMagick, bin, []string{"label:@note.txt", "out.png"}, runDir)
	require.NoError(t, err)
	assert.NotZero(t, res.Exit, "a label was read from a file")

	// Second review: a name that reaches outside the run directory. The
	// argument rule refuses it before the run; the policy refuses it on its
	// own (runBinary is called here without the argument rule).
	runDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(runDir, "in.png"), redPNG(t), 0o600))
	res, err = e.runBinary(ctx, enginebin.ImageMagick, bin, []string{"in.png", filepath.Join(outside, "copied.png")}, runDir)
	require.NoError(t, err)
	assert.NotZero(t, res.Exit, "ImageMagick wrote outside the run directory")
	assert.NoFileExists(t, filepath.Join(outside, "copied.png"), "a file was written outside the run directory")
	// A run directory of its own, as every run has: MagickEnv makes the
	// policy folder in it and refuses one that is already there.
	runDir = t.TempDir()
	res, err = e.runBinary(ctx, enginebin.ImageMagick, bin, []string{marker, "out.png"}, runDir)
	require.NoError(t, err)
	assert.NotZero(t, res.Exit, "ImageMagick read a picture outside the run directory")
	assert.NoFileExists(t, filepath.Join(runDir, "out.png"))

	// A picture still converts.
	runDir = t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(runDir, "in.png"), redPNG(t), 0o600))
	res, err = e.runBinary(ctx, enginebin.ImageMagick, bin, []string{"in.png", "out.gif"}, runDir)
	require.NoError(t, err)
	require.Zero(t, res.Exit, res.StderrTail)
	assert.FileExists(t, filepath.Join(runDir, "out.gif"))
}
