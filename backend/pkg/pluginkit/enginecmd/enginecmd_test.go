package enginecmd

import (
	"strings"
	"testing"
)

// The bare-token rule, for every engine: what reaches past the run directory
// is refused, an ordinary command line is not.
func TestCheck_BareTokens(t *testing.T) {
	for _, ok := range []struct {
		engine string
		args   []string
	}{
		{"ffmpeg", []string{"-i", "in.mp4", "-c:v", "libx264", "-crf", "23", "-vf", "scale=-2:720,format=yuv420p", "out.mp4"}},
		{"imagemagick", []string{"-density", "150", "in.pdf[0]", "-quality", "85", "page.jpg"}},
		{"ghostscript", []string{"-sDEVICE=png16m", "-r150", "-o", "page-%d.png", "in.pdf"}},
	} {
		if err := Check(ok.engine, ok.args); err != nil {
			t.Errorf("%s %v: %v", ok.engine, ok.args, err)
		}
	}
	for why, bad := range map[string][]string{
		"a path":                    {"-i", "../etc/passwd"},
		"an absolute path":          {"-i", "/etc/passwd"},
		"a file list":               {"@list.txt"},
		"a protocol":                {"-i", "tcp:example.org:80"},
		"a protocol after =":        {"-vf", "movie=filename=http:x"},
		"Ghostscript without SAFER": {"-dNOSAFER"},
		"Ghostscript's pipe":        {"-sOutputFile=%pipe%cat"},
		"the protocol whitelist":    {"-protocol_whitelist", "file,tcp"},
	} {
		if err := Check("ghostscript", bad); err == nil {
			t.Errorf("%s: %v was taken", why, bad)
		}
	}
	if err := Check("ffmpeg", make([]string, MaxArgs+1)); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("too many arguments: %v", err)
	}
}

// ffmpeg's command line is held to the stream rule's filter list too: a
// filter graph is one bare token that can open a socket or load code. Up to
// 0.62 engine_run took `-vf zmq`.
func TestCheck_FFmpegFilterGraphs(t *testing.T) {
	for why, bad := range map[string][]string{
		"zmq in -vf":                {"-i", "in.mp4", "-vf", "scale=640:-2,zmq", "out.mp4"},
		"azmq in -af":               {"-i", "in.mp4", "-af", "azmq", "out.mp4"},
		"a stream specifier":        {"-i", "in.mp4", "-filter:v", "zmq", "out.mp4"},
		"filter_complex with pads":  {"-i", "in.mp4", "-filter_complex", "[0:v]split[a][b];[a]ladspa=f=x[c]", "out.mp4"},
		"-lavfi":                    {"-i", "in.mp4", "-lavfi", "lv2=p=x", "out.mp4"},
		"a lavfi input":             {"-f", "lavfi", "-i", "nullsrc,zmq", "out.mp4"},
		"movie as a source":         {"-f", "lavfi", "-i", "movie=in.mp4", "out.mp4"},
		"an OpenCL program":         {"-i", "in.mp4", "-vf", "program_opencl=source=k.cl", "out.mp4"},
		"a graph from a file":       {"-i", "in.mp4", "-filter_script", "graph.txt", "out.mp4"},
		"a complex graph from file": {"-i", "in.mp4", "-filter_complex_script", "graph.txt", "out.mp4"},
		"a script input":            {"-f", "vapoursynth", "-i", "in.vpy", "out.mp4"},
	} {
		if err := Check("ffmpeg", bad); err == nil {
			t.Errorf("%s: %v was taken", why, bad)
		}
	}
	// A file NAMED like a filter is a file: only a lavfi input is a graph.
	if err := Check("ffmpeg", []string{"-i", "movie.mp4", "-f", "mp4", "zmq.mp4"}); err != nil {
		t.Errorf("file names: %v", err)
	}
	// The filter rule is ffmpeg's: another engine's `-vf` is not a graph.
	if err := Check("imagemagick", []string{"-vf", "zmq"}); err != nil {
		t.Errorf("imagemagick: %v", err)
	}
}

// Ghostscript runs with -dSAFER first; no other spelling takes it back, no
// option widens what it may open, and no output is a program.
func TestCheck_GhostscriptKeepsSafer(t *testing.T) {
	for _, bad := range []string{"-dSAFER=false", "-dDELAYSAFER", "--permit-file-all=*", "--permit-file-read=x", "-sOutputFile=|lpr", "-sOutputFile= |lpr"} {
		if err := Check("ghostscript", []string{bad, "in.pdf"}); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	if err := Check("ghostscript", []string{"-dSAFER", "-sDEVICE=png16m", "-r150", "-sOutputFile=page-%d.png", "in.pdf"}); err != nil {
		t.Errorf("an ordinary command line: %v", err)
	}
	// ffmpeg's `|` is a list separator in a filter's options, not a pipe.
	if err := Check("ffmpeg", []string{"-i", "in.wav", "-af", "aformat=sample_fmts=fltp|s16", "out.wav"}); err != nil {
		t.Errorf("ffmpeg list separator: %v", err)
	}
}

// ⚠ Task #388: from 0.43.0 to 0.62.1 an output could be handed to a
// program. Those versions did not look for `|` at all, and the first fix
// looked for it only right after an `=`: Ghostscript takes `-o |cmd`,
// `-o|cmd`, `-sOutputFile#|cmd` and `-sOutputFile#%pipe%cmd`, ImageMagick
// `|cmd` and `png:|cmd`. No engine takes any of them now.
func TestCheck_NoEngineHandsAnOutputToAProgram(t *testing.T) {
	for _, engine := range []string{"ghostscript", "imagemagick", "ffmpeg", "poppler", "rsvg"} {
		for _, bad := range [][]string{
			{"|lpr"},
			{" |lpr"},
			{"in.pdf", "png:|cat"},
			{"-sOutputFile=|lpr"},
			{"-sOutputFile = | lpr"},
			{"-sOutputFile#|lpr"},
			{"-sOutputFile#%pipe%lpr"},
			{"-sOutputFile=%PIPE%lpr"},
			{"-o|lpr"},
			{"-o", "|lpr"},
			{"-o", "%pipe%lpr"},
			{"-o%Pipe%lpr"},
		} {
			if err := Check(engine, append(bad, "in.pdf")); err == nil {
				t.Errorf("%s: %q was taken", engine, bad)
			}
		}
	}
}

// Ghostscript reads `#` as `=`, takes its switches in any case, and runs
// with -dSAFER first: no spelling takes it back, and its output is a bare
// file name in the run directory, however it is named.
func TestCheck_GhostscriptEverySpelling(t *testing.T) {
	for _, bad := range [][]string{
		{"-dSAFER=false"}, {"-dSAFER#false"}, {"-dsafer=0"}, {"-dSafer#0"}, {"-dSAFER="},
		{"-sSAFER=x"}, {"-sSAFER"},
		{"-dNOSAFER"}, {"-dNOSAFER#"}, {"-dnosafer=true"}, {"-dNoSafer"}, {"-sNOSAFER=1"},
		{"-dDELAYSAFER"}, {"-ddelaysafer#true"}, {"-sDELAYSAFER=1"},
		{"--permit-file-read=x"}, {"--PERMIT-FILE-ALL=x"}, {"--permit-devices=x"},
		{"-sOutputFile=out:x.pdf"}, {"-sOutputFile=-"}, {"-sOutputFile=%stdout%"}, {"-sOutputFile=%printer%x"},
		{"-soutputfile#x y.pdf"}, {"-sOutputFile"}, {"-sOutputFile="}, {"-dOutputFile=x:y"},
		{"-o"}, {"-o", "-"}, {"-o", "out.pdf", "-o", "x:y"}, {"-o%stdout%"}, {"-sstdout=%stderr%"},
	} {
		if err := Check("ghostscript", append([]string{"in.pdf"}, bad...)); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	// What filex-convert writes (internal/engines ghostscript) passes.
	for _, ok := range [][]string{
		{"-dSAFER", "-q", "-sDEVICE=pdfwrite", "-dDownsampleColorImages=true", "-dColorImageResolution=150", "-dCompatibilityLevel=1.5", "-dEmbedAllFonts=true", "-sOutputFile=report.pdf", "in.pdf"},
		{"-q", "-sDEVICE=pdfwrite", "-dPDFA=2", "-dPDFACompatibilityPolicy=1", "-sColorConversionStrategy=RGB", "-sOutputFile=report.pdf", "in.pdf"},
		{"-q", "-sDEVICE=eps2write", "-dFirstPage=2", "-dLastPage=2", "-sOutputFile=page.eps", "in.pdf"},
		{"-q", "-sDEVICE=png16m", "-r150", "-dTextAlphaBits=4", "-dGraphicsAlphaBits=4", "-sOutputFile=page-%03d.png", "in.pdf"},
		{"-q", "-sDEVICE=jpeg", "-dJPEGQ=85", "-r300", "-o", "page-%d.jpg", "in.pdf"},
		{"-sDEVICE=txtwrite", "-opage.txt", "in.pdf"},
		{"-sDEVICE=pdfwrite", "-sOutputFile#out.pdf", "in.pdf"},
	} {
		if err := Check("ghostscript", ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
}

// ⚠ Task #388, second review: where Ghostscript looks for its own files.
// Measured on the 0.62.1 image's Ghostscript 10.08.0: with -P (the current
// directory first), -I. or -I<dir> it takes a gs_init.ps in the run
// directory for its initialisation file, which runs before -dSAFER is in
// force; the resource, font and ICC directories and the font maps move
// where it reads PostScript resources from. Every line below passed the
// first 0.63 candidate.
func TestCheck_GhostscriptLooksOnlyWhereFilexPutItsFiles(t *testing.T) {
	for _, bad := range [][]string{
		{"-P"}, {"-Pfoo"}, {"-I."}, {"-Ifoo"}, {"-I", "foo"}, {"-I"},
		{"-sGenericResourceDir=r"}, {"-sGenericResourceDir#r"}, {"-sgenericresourcedir=r"}, {"-dGenericResourceDir"},
		{"-sFontResourceDir=f"}, {"-sICCProfilesDir=p"}, {"-sFONTPATH=f"}, {"-sFONTMAP=m"}, {"-sFontMap#m"},
		{"-sCIDFMAP=c"}, {"-sCIDSUBSTPATH=c"}, {"-sFAPIconfig=c"}, {"-sFAPIfontmap=c"}, {"-sFAPIcidfmap=c"},
		{"gs_init.ps"}, {"GS_INIT.PS"}, {"gs_pdfwr.ps"}, {"pdf_main.ps"}, {"Resource"}, {"Fontmap"}, {"Fontmap.GS"},
		{"cidfmap"}, {"xlatmap"},
	} {
		if err := Check("ghostscript", append(append([]string{"-sDEVICE=pdfwrite", "-o", "out.pdf"}, bad...), "in.pdf")); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	// -P- is Ghostscript's default ("not the current directory first").
	if err := Check("ghostscript", []string{"-P-", "-sDEVICE=pdfwrite", "-o", "out.pdf", "in.pdf"}); err != nil {
		t.Errorf("-P-: %v", err)
	}
	// An input staged under one of those names is refused before the run;
	// other engines' inputs are not Ghostscript's business.
	for _, n := range []string{"gs_init.ps", "Gs_Init.ps", "gs_fonts.ps", "pdf_base.ps", "Resource", "resource", "Fontmap", "cidfmap"} {
		if err := CheckInputs("ghostscript", []string{"in.pdf", n}); err == nil {
			t.Errorf("an input staged as %q was taken", n)
		}
		if err := CheckInputs("imagemagick", []string{n}); err != nil {
			t.Errorf("imagemagick input %q: %v", n, err)
		}
	}
	if err := CheckInputs("ghostscript", []string{"in.pdf", "report.ps", "init.ps", "gs.pdf"}); err != nil {
		t.Errorf("ordinary inputs: %v", err)
	}
}

// ⚠ Task #388, second review: ImageMagick. An output name may not carry a
// `%[…]` escape (measured on the 0.62.1 image's ImageMagick 7.1.2:
// `-set filename:x '%c' '%[filename:x].png'` wrote where the input file's
// own comment said, /tmp included); -script reads arguments from a file;
// a first argument picks another tool (measured: `magick conjure`,
// `magick mogrify`, `magick import`, any case); screenshot:, clipboard:
// and x: read the screen or the clipboard. Every line below passed the
// first 0.63 candidate.
func TestCheck_ImageMagickOutputsAndTools(t *testing.T) {
	for _, bad := range [][]string{
		{"in.png", "-set", "filename:x", "%c", "%[filename:x].png"},
		{"in.png", "-set", "filename:x", "%c", "o_%[filename:x].png"},
		{"in.png", "-set", "filename:x", "%c", "png:%[filename:x]"},
		{"in.png", "-write", "w_%[filename:x].png", "out.png"},
		{"in.png", "+write", "%[filename:x]", "out.png"},
		{"in.png", "-write"},
		{"in.png", "out.png", "%[filename:x]"},
		{"-script", "s.txt"},
		{"+script", "s.txt"},
		{"in.png", "-SCRIPT", "s.txt", "out.png"},
		{"conjure", "s.msl"},
		{"MOGRIFY", "-format", "gif", "in.png"},
		{"mogrify", "-path", "other", "in.png"},
		{"import", "-window", "root", "shot.png"},
		{"display", "in.png"},
		{"animate", "in.gif"},
		{"stream", "in.png", "out.raw"},
		{"screenshot:", "shot.png"},
		{"SCREENSHOT:[0]", "shot.png"},
		{"clipboard:", "out.png"},
		{"in.png", "clipboard:"},
		{"x:root", "shot.png"},
		{"in.png", "-texture", "screenshot:", "out.png"},
		{"in.png", "-"},
		{"in.png", "out png"},
	} {
		if err := Check("imagemagick", bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	// What filex-convert writes (internal/engines magick) passes, and the
	// usual shapes besides.
	for _, ok := range [][]string{
		{"-density", "150", "in.pdf[0-9998]", "page.png"},
		{"-density", "150", "-background", "none", "in.svg", "-quality", "85", "-background", "white", "-alpha", "remove", "-alpha", "off", "out.jpg"},
		{"in.ico[0]", "-define", "icon:auto-resize=256,128,64,48,32,16", "out.ico"},
		{"in.png", "-compress", "jpeg", "-quality", "92", "out.pdf"},
		{"in.png", "-define", "dds:compression=dxt5", "out.dds"},
		{"in.psd", "-auto-orient", "-flatten", "-scene", "1", "page-%d.png"},
		{"in.exr", "-colorspace", "sRGB", "out.png"},
		{"in.png", "-write", "mpr:x", "-resize", "50%", "png8:small.png"},
		{"in.png", "-resize", "50%", "-write", "half.png", "null:"},
		{"identify", "in.png[0]"},
		{"compare", "a.png", "b.png", "diff.png"},
		{"montage", "a.png", "b.png", "-tile", "2x1", "sheet.png"},
	} {
		if err := Check("imagemagick", ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
}

// ⚠ Second review: `subfile,…:` is a protocol ffmpeg finds without a `:`
// after the first word; the bare-token rule refuses it for every engine.
func TestCheck_SubfileForEveryEngine(t *testing.T) {
	for _, engine := range []string{"ghostscript", "imagemagick", "poppler", "rsvg"} {
		if err := Check(engine, []string{"subfile,,start,0,end,0,,:in.pdf", "out.png"}); err == nil {
			t.Errorf("%s: subfile was taken", engine)
		}
		if err := Check(engine, []string{"-x=subfile,,start,0,end,0,,:in.pdf", "out.png"}); err == nil {
			t.Errorf("%s: subfile after = was taken", engine)
		}
	}
}

// ⚠ Task #388, third review. A drive with no separator (Windows reads
// `D:secret.pdf` in drive D's current directory) is refused for every
// engine, as an argument and as an option's `=` or `#` value; a coder
// before an ImageMagick output has two letters at least; and ImageMagick's
// first argument is an option, an image or one of the tools engine_run
// runs - never another word, nor a name ending in "script" (ImageMagick's
// script mode reads the next argument as a file of arguments).
func TestCheck_ThirdReview(t *testing.T) {
	for _, c := range []struct {
		engine string
		args   []string
	}{
		{"ghostscript", []string{"-sDEVICE=png16m", "-o", "page-%d.png", "D:secret.pdf"}},
		{"ghostscript", []string{"-sDEVICE=png16m", "-sOutputICCProfile=D:x.icc", "-o", "out.png", "in.pdf"}},
		{"ghostscript", []string{"-sDEVICE=png16m", "-sOutputICCProfile#d:x.icc", "-o", "out.png", "in.pdf"}},
		{"poppler", []string{"-png", "C:secret.pdf", "out"}},
		{"rsvg", []string{"--stylesheet=D:x.css", "-o", "out.png", "in.svg"}},
		{"imagemagick", []string{"in.png", "D:out.png"}},
		{"imagemagick", []string{"in.png", "-write", "d:x.png", "out.png"}},
		{"imagemagick", []string{"D:in.png", "out.png"}},
		{"imagemagick", []string{"magick-script", "s.txt"}},
		{"imagemagick", []string{"MAGICK-SCRIPT", "s.txt", "out.png"}},
		{"imagemagick", []string{"x.script", "s.txt", "out.png"}},
		{"imagemagick", []string{"newtool", "in.png", "out.png"}},
		{"imagemagick", []string{"Stream", "in.png", "out.raw"}},
	} {
		if err := Check(c.engine, c.args); err == nil {
			t.Errorf("%s %q was taken", c.engine, c.args)
		}
	}
	for _, c := range []struct {
		engine string
		args   []string
	}{
		{"imagemagick", []string{"convert", "in.png", "out.jpg"}},
		{"imagemagick", []string{"magick", "in.png", "out.jpg"}},
		{"imagemagick", []string{"Composite", "a.png", "b.png", "out.png"}},
		{"imagemagick", []string{"rose:", "rose.png"}},
		{"imagemagick", []string{"-size", "64x64", "xc:white", "PNG8:out.png"}},
		{"imagemagick", []string{"in.png", "-write", "mpr:x", "null:"}},
		{"imagemagick", []string{"in.png", "-annotate", "+10+10", "Q1 2026", "out.png"}},
		{"ghostscript", []string{"-sDEVICE=png16m", "-r150", "-dFirstPage=1", "-sPageList=1,3", "-o", "page-%03d.png", "in.pdf"}},
		{"ffmpeg", []string{"-i", "in.mp4", "-metadata:s:a:0", "language=eng", "-map", "0:a:0", "-c:a", "copy", "out.m4a"}},
	} {
		if err := Check(c.engine, c.args); err != nil {
			t.Errorf("%s %q refused: %v", c.engine, c.args, err)
		}
	}
}
