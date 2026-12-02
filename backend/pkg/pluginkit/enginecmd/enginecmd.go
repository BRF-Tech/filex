// Package enginecmd is the rule engine_run's arguments are held to, in one
// copy: the host (internal/wasmplugin engines.go) and the test kit
// (pluginkit/plugintest) both call Check, so an app's tests refuse exactly
// what filex refuses. Up to 0.62 each had its own list, and the kit's had
// fallen behind the host's (it took -dNOSAFER and %pipe%).
//
// # The rule
//
// Every argument is a bare token: no path separator, no `..`, no NUL, no
// leading `@` (a list read from a file), no drive (`D:secret.pdf`, or an
// option's `=` value `-sOutputICCProfile=D:x.icc`: on Windows a drive with
// no separator is that drive's current directory, outside the run
// directory), and no protocol or option that reaches past the run
// directory (`file:`, `http:`, `tcp:`, `pipe:`, `-safe`,
// `-protocol_whitelist`, …). That keeps an engine inside its private run
// directory, whose files are the scope's own inputs.
//
// No argument of any engine may hand an output to a program: one that starts
// with `|` or `-o|`, or has `=|`, `#|` or `:|` anywhere (ImageMagick's `|cmd`
// and `png:|cmd`, Ghostscript's `-o|cmd`, `-sOutputFile=|cmd` and `#|cmd`),
// or names Ghostscript's `%pipe%` device in any case, is refused.
//
// ffmpeg's command line is read option by option (mediacmd.CheckCommand): its
// inputs and outputs are bare file names, its formats come from a list, its
// filter graphs are decoded the way ffmpeg decodes them and held to a list of
// filters that open no file, socket or library, and the host reads every
// input through the file protocol and a format list of its own.
//
// Ghostscript runs with -dSAFER first (the host adds it); its arguments may
// not take it back by any spelling (`-dNOSAFER`, `-dSAFER=false`,
// `-dSAFER#false`, `-dDELAYSAFER`, in any case), widen what it may open
// (`--permit-file-*`), or move where it looks for its own files: `-P` (the
// run directory first; only `-P-` is allowed), `-I<dirs>`, and the
// directory and font-path parameters (`-sGenericResourceDir`,
// `-sFONTPATH`, `-sFONTMAP`, every `-s…Dir`). Measured on the 0.62.1
// image's Ghostscript 10.08.0: with `-P` or `-I.` it takes a gs_init.ps in
// the run directory for its own initialisation file, which runs before
// -dSAFER is in force. No input of a Ghostscript run, staged or named, may
// carry the name of one of its library files (`gs_*.ps`, `Resource`,
// `Fontmap`, …: CheckInputs). Its output (`-o`, `-o<name>`,
// `-sOutputFile=`, `-sOutputFile#`) is a bare file name: letters, digits,
// `.`, `_`, `-` and a page number (`%d`, `%03d`).
//
// ImageMagick's output names are bare too (the last argument, `-write` and
// `+write`): ImageMagick expands `%[filename:…]` in an output name to a
// property the run sets, and a property can be read from the input file
// (its comment, `%c`), so an output name with an escape is a path the input
// chooses (measured on the 0.62.1 image's ImageMagick 7.1.2: a comment of
// `/tmp/x` wrote /tmp/x.png); a coder before an output name has two letters
// at least (`png8:`, `mpr:`), as one letter is a drive on Windows. `-script`
// (arguments read from a file in the run directory, past this rule) is
// refused, and so are the coders that read the screen or the clipboard
// (`screenshot:`, `clipboard:`, `x:`). The first argument is an option, an
// image (a name with its extension or a coder: `in.png`, `in.pdf[0]`,
// `xc:white`) or one of the tools engine_run runs - magick, convert,
// identify, compare, composite, montage - never another word: `magick`
// dispatches its first argument to a tool (`conjure` runs MSL, `import`
// grabs the screen, `mogrify` writes in place), and ImageMagick takes a
// name ending in "script" for its script mode, which reads the next
// argument as a file of arguments.
package enginecmd

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
)

// MaxArgs is how many arguments one engine_run may pass.
const MaxArgs = 256

// maxArg is the longest one argument may be.
const maxArg = 4096

// refused are the prefixes an argument may not start with, nor carry after
// an `=`: protocols and options that reach past the run directory.
var refused = []string{
	"file:", "http:", "https:", "ftp:", "pipe:", "tcp:", "udp:", "rtsp:", "rtmp:", "concat:", "subfile:", "subfile,", "data:",
	"-safe", "-protocol_whitelist", "-dnosafer", "-dnosafer=", "--infilter", "-shell", "%pipe%", "-sdevice=pipe",
}

// driveRe is a drive at the start of an argument or of an option's `=`
// (or Ghostscript's `#`) value: a letter and a colon. Windows reads
// `D:name` as name in drive D's current directory.
var driveRe = regexp.MustCompile(`^(-{1,2}[A-Za-z0-9_.-]+[=#])?\s*[A-Za-z]:`)

// pipeRe finds an output handed to a program: `|` first, after `-o`, or
// after `=`, `#` or `:` (spaces between allowed), and Ghostscript's `%pipe%`
// device. Matched on the lowercased argument.
var pipeRe = regexp.MustCompile(`^\s*\||^\s*-o\s*\||[=#:]\s*\||%pipe%`)

// CheckArg holds one argument to the bare-token rule.
func CheckArg(a string) error {
	if len(a) > maxArg {
		return errors.New("argument too long")
	}
	if strings.ContainsAny(a, "/\\\x00") || strings.Contains(a, "..") {
		return fmt.Errorf("argument may not contain path separators or '..': %s", clip(a))
	}
	if strings.HasPrefix(a, "@") {
		return fmt.Errorf("argument may not read a file list: %s", clip(a))
	}
	if driveRe.MatchString(a) {
		return fmt.Errorf("argument may not name a drive: %s", clip(a))
	}
	lower := strings.ToLower(a)
	if pipeRe.MatchString(lower) {
		return fmt.Errorf("argument not allowed: %s (an output may not be a program)", clip(a))
	}
	for _, bad := range refused {
		if strings.HasPrefix(lower, bad) || strings.Contains(lower, "="+bad) {
			return fmt.Errorf("argument not allowed: %s", clip(a))
		}
	}
	return nil
}

// Check holds an engine_run's whole argument list to the rule: the count,
// every argument, ffmpeg's command line (mediacmd.CheckCommand),
// Ghostscript's and ImageMagick's. The error is a sentence for the app's
// author; the host answers it as `invalid`.
func Check(engine string, args []string) error {
	if len(args) > MaxArgs {
		return errors.New("too many arguments")
	}
	for _, a := range args {
		if err := CheckArg(a); err != nil {
			return err
		}
	}
	switch engine {
	case "ffmpeg":
		if err := mediacmd.CheckCommand(args); err != nil {
			return err
		}
	case "ghostscript":
		if err := checkGhostscript(args); err != nil {
			return err
		}
	case "imagemagick":
		if err := checkImageMagick(args); err != nil {
			return err
		}
	}
	return nil
}

// CheckInputs holds the names an engine_run stages its inputs under (the
// request's `inputs` keys) to what the engine may find in its run
// directory: for Ghostscript, no name of one of its own library files. The
// host and the kit call it with Check.
func CheckInputs(engine string, names []string) error {
	if engine != "ghostscript" {
		return nil
	}
	for _, n := range names {
		if ghostscriptLibNameRe.MatchString(n) {
			return fmt.Errorf("input %q has the name of one of Ghostscript's own files: stage it under another name", clip(n))
		}
	}
	return nil
}

// ghostscriptSaferKeys are the switches that undo -dSAFER, by their
// lowercased name: given at all (with or without a value) they are refused.
var ghostscriptSaferKeys = map[string]bool{
	"-dnosafer": true, "-snosafer": true, "-ddelaysafer": true, "-sdelaysafer": true,
}

// ghostscriptOutputKeys are the parameters that name a file Ghostscript
// writes, by their lowercased name.
var ghostscriptOutputKeys = map[string]bool{
	"-soutputfile": true, "-doutputfile": true, "-sstdout": true, "-dstdout": true,
}

// ghostscriptPathKeys are the parameters that tell Ghostscript where to
// look for its fonts and font maps, by their lowercased name (without the
// -d or -s). Every key ending in "dir" or "path" is refused too
// (GenericResourceDir, FontResourceDir, ICCProfilesDir, FONTPATH,
// CIDSUBSTPATH, …).
var ghostscriptPathKeys = map[string]bool{
	"fontmap": true, "cidfmap": true, "fapiconfig": true, "fapifontmap": true, "fapicidfmap": true,
}

// ghostscriptLibNameRe is a name Ghostscript looks up as one of its own
// files: an initialisation or procedure file (gs_init.ps, gs_pdfwr.ps,
// pdf_*.ps), the Resource tree, a font map. Case-insensitive, as Windows'
// file system is.
var ghostscriptLibNameRe = regexp.MustCompile(`(?i)^(gs_.*\.ps|pdf_.*\.ps|resource|fontmap(\..*)?|cidfmap|fapi.*|xlatmap)$`)

func checkGhostscript(args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		lower := strings.ToLower(a)
		if strings.HasPrefix(lower, "--permit-") {
			return fmt.Errorf("argument not allowed: %s (Ghostscript runs with -dSAFER)", clip(a))
		}
		// Where Ghostscript looks for its own files: -P (the current
		// directory first; -P- is the default, "not"), -I<dirs>.
		if (strings.HasPrefix(a, "-P") && a != "-P-") || strings.HasPrefix(a, "-I") {
			return fmt.Errorf("argument not allowed: %s (Ghostscript looks for its own files where filex installed them)", clip(a))
		}
		if !strings.HasPrefix(a, "-") && ghostscriptLibNameRe.MatchString(a) {
			return fmt.Errorf("input %q has the name of one of Ghostscript's own files: stage it under another name", clip(a))
		}
		if lower == "-o" {
			if i+1 >= len(args) {
				return errors.New("-o needs an output file name")
			}
			i++
			if err := OutputName(args[i]); err != nil {
				return fmt.Errorf("-o: %w", err)
			}
			continue
		}
		if strings.HasPrefix(lower, "-o") {
			if err := OutputName(a[2:]); err != nil {
				return fmt.Errorf("-o: %w", err)
			}
			continue
		}
		if !strings.HasPrefix(lower, "-d") && !strings.HasPrefix(lower, "-s") {
			continue
		}
		// Ghostscript reads `#` exactly as `=` in -d and -s.
		key, value, hasValue := strings.Cut(strings.ReplaceAll(a, "#", "="), "=")
		lkey := strings.ToLower(strings.TrimSpace(key))
		name := strings.TrimPrefix(strings.TrimPrefix(lkey, "-d"), "-s")
		switch {
		case ghostscriptPathKeys[name] || strings.HasSuffix(name, "dir") || strings.HasSuffix(name, "path"):
			return fmt.Errorf("argument not allowed: %s (Ghostscript looks for its own files where filex installed them)", clip(a))
		case ghostscriptSaferKeys[lkey]:
			return fmt.Errorf("argument not allowed: %s (Ghostscript runs with -dSAFER)", clip(a))
		case (lkey == "-dsafer" || lkey == "-ssafer") && (hasValue || lkey == "-ssafer"):
			return fmt.Errorf("argument not allowed: %s (Ghostscript runs with -dSAFER)", clip(a))
		case ghostscriptOutputKeys[lkey]:
			if !hasValue {
				return fmt.Errorf("%s needs an output file name", clip(key))
			}
			if err := OutputName(value); err != nil {
				return fmt.Errorf("%s: %w", clip(key), err)
			}
		}
	}
	return nil
}

// imageMagickTools are the tools engine_run's `magick` may be made by its
// first argument: the conversion itself (magick, convert) and identify,
// compare, composite and montage, which read what they are given and write
// their last argument. The others `magick` dispatches to are not: MSL
// scripts (conjure), a screen grab (import), a display (display, animate),
// a stream, files changed in place or written to another directory
// (mogrify; measured: `magick MOGRIFY …` too, in any case), and whatever
// tool a later ImageMagick adds.
var imageMagickTools = map[string]bool{
	"magick": true, "convert": true, "identify": true, "compare": true, "composite": true, "montage": true,
}

// imageMagickFirst holds the first argument to an option, an image (a name
// with its extension or a coder: `in.png`, `in.pdf[0]`, `xc:white`,
// `rose:`) or one of imageMagickTools. A bare word is refused, because
// `magick` reads its first argument as a tool when it names one, and a
// name ending in "script" is the one ImageMagick takes for its script mode
// (MagickWand/magick-cli.c: the next argument is read as a file of
// arguments; the source looks for it in the program's own name, argv[0],
// and the first argument is held to this all the same).
func imageMagickFirst(a string) error {
	lower := strings.ToLower(a)
	switch {
	case strings.HasSuffix(lower, "script"):
		return fmt.Errorf("argument not allowed: %s (ImageMagick reads a name ending in \"script\" as its script mode)", clip(a))
	case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+"), imageMagickTools[lower], strings.ContainsAny(a, ".:"):
		return nil
	}
	return fmt.Errorf("first argument %q is not an option, an image with its extension or coder, or one of magick, convert, identify, compare, composite, montage (engine_run runs no other ImageMagick tool)", clip(a))
}

// imageMagickCaptureCoders read the screen (screenshot: on Windows, x: on
// X11) or the clipboard (Windows).
var imageMagickCaptureCoders = []string{"screenshot:", "clipboard:", "x:"}

// imageMagickCoderRe is a coder prefix on an output name (`png8:out.png`,
// `null:`): two letters or digits at least, as `D:` is a drive on Windows.
var imageMagickCoderRe = regexp.MustCompile(`^[A-Za-z0-9]{2,16}:`)

func checkImageMagick(args []string) error {
	if len(args) == 0 {
		return nil
	}
	if err := imageMagickFirst(args[0]); err != nil {
		return err
	}
	for i, a := range args {
		lower := strings.ToLower(a)
		if lower == "-script" || lower == "+script" {
			return fmt.Errorf("argument not allowed: %s (it reads arguments from a file, past this rule)", clip(a))
		}
		for _, c := range imageMagickCaptureCoders {
			if strings.HasPrefix(lower, c) {
				return fmt.Errorf("argument not allowed: %s (it reads the screen or the clipboard)", clip(a))
			}
		}
		if lower == "-write" || lower == "+write" {
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs an output file name", a)
			}
			if err := imageMagickOutput(args[i+1]); err != nil {
				return fmt.Errorf("%s: %w", a, err)
			}
		}
	}
	if strings.EqualFold(args[0], "identify") {
		return nil
	}
	if err := imageMagickOutput(args[len(args)-1]); err != nil {
		return fmt.Errorf("output: %w", err)
	}
	return nil
}

// imageMagickOutput holds an ImageMagick output name to a bare name: a
// coder prefix (`png8:`), then letters, digits, `.`, `_`, `-` and a scene
// number (`%d`, `%03d`); or a coder alone (`null:`). No `%[…]` escape: it
// expands to a property, which the input file can set.
func imageMagickOutput(v string) error {
	if m := imageMagickCoderRe.FindString(v); m != "" {
		if v = v[len(m):]; v == "" {
			return nil
		}
	}
	return OutputName(v)
}

// pageSpecRe is a page number in an output name: `%d`, `%03d`, and `%%`.
var pageSpecRe = regexp.MustCompile(`%%|%[0-9]{0,3}d`)

// outputNameRe is what an output name is made of once its page numbers are
// taken out.
var outputNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// OutputName holds an engine's output file name to a bare name in its run
// directory: letters, digits, `.`, `_`, `-`, and page numbers (`%d`, `%03d`).
// Nothing that names a device, a program or another place (`%pipe%`,
// `%printer%`, `|`, `:`), and not `-` (standard output).
func OutputName(v string) error {
	if v == "" || strings.HasPrefix(v, "-") {
		return fmt.Errorf("%q is not a file name in the run directory", clip(v))
	}
	rest := pageSpecRe.ReplaceAllString(v, "0")
	if rest == "" || !outputNameRe.MatchString(rest) {
		return fmt.Errorf("%q is not a bare file name (letters, digits, '.', '_', '-' and a page number such as %%d)", clip(v))
	}
	return nil
}

func clip(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}
