package enginebin

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ── ImageMagick's security policy ──────────────────────────────────────
//
// ⚠⚠ Every ImageMagick run filex starts goes through MagickEnv: the HEIC,
// HEIF and AVIF thumbnails (thumb.generateHEIF), the HEIC decode probe
// (probeHEIC), the check at start (magickPolicyCheck) and an app's
// engine_run "imagemagick" (wasmplugin runBinary). A new caller that runs
// ImageMagick without it runs it unrestricted.
//
// Why (task #387, measured on the 0.62.1 image, ImageMagick 7.1.2-35, whose
// system policy.xml restricts nothing): ImageMagick picks SVG and PostScript
// by the file's CONTENT whatever its name says, and an MVG or MSL script
// named with its coder (`mvg:x`, `msl:x`) names other files inside it. An
// app holding engines:imagemagick could stage such a script and have
// ImageMagick read any image or text file the server can read and write
// image files anywhere it can write; a .heic upload holding an SVG was drawn
// through rsvg-convert, which reads images under the temporary folder. The
// argument rule (no path separators) never saw any of it: the paths were
// inside the files.
//
// The policy (magick_policy.xml, the only copy) refuses those formats, every
// delegate (external program), `@file` reads and pipes, any file outside the
// run's own folder, and caps the resources one run may take. It is written
// per run, into a folder of the run's own (dir/.magick), with that run's
// folder in its path rule, so nothing outlives the run and nothing another
// process or a temporary-files cleaner did to a shared folder can change it.
//
// Second review of #387 (measured on the same image): the path rule, the
// screen and clipboard coders of Windows, and the check at start
// (magick_check.go) that the policy is in force at all. Third review: the
// run's folder followed by "/../" (allowed by the folder's rule, so an output
// could be written beside it), "FD:" as well as "fd:", Windows' device names,
// and a later policy's grants judged by what they give back.

//go:embed magick_policy.xml
var magickPolicyTemplate []byte

// magickPolicyFolder is the run folder's sub-folder that holds policy.xml.
// A sub-folder, because an app names only files in its run folder (no path
// separators), so it can neither replace the policy nor collect it as an
// output; the leading dot keeps it out of a run's collected outputs.
const magickPolicyFolder = ".magick"

// magickTempFolder, under magickPolicyFolder, is ImageMagick's temporary
// folder (MAGICK_TEMPORARY_PATH): inside the run's folder, so the path rule
// allows it, and out of the run's collected outputs.
const magickTempFolder = "tmp"

// magickRunFolderMarker is the text of magick_policy.xml that MagickPolicy
// replaces with the run's folder. Left in place it matches no path, and every
// existing file is refused (measured): a policy written without it fails
// closed.
const magickRunFolderMarker = "FILEX_RUN_FOLDER"

// MagickPolicy is filex's ImageMagick policy for a run whose folder is
// folder: absolute, its links resolved (the path ImageMagick 7.1.2 resolves a
// file to before it applies the path rules).
func MagickPolicy(folder string) []byte {
	return magickPolicy(folder, runtime.GOOS == "windows")
}

// magickPolicy is MagickPolicy as it is written on Windows (windows) or
// elsewhere: the tests read both on any system.
func magickPolicy(folder string, windows bool) []byte {
	return bytes.Replace(magickPolicyTemplate, []byte(magickRunFolderMarker),
		[]byte(magickFolderPattern(folder, windows)), 1)
}

// magickFolderPattern is the policy's path pattern for every file under
// folder, as it is written into policy.xml.
//
// ImageMagick's pattern is a glob, and its own escape cannot be used: in
// 7.1.2-35 a backslash before a character matches a backslash, not the
// character (measured: `\[` never matched "["), and on Windows a backslash
// is a folder separator. So:
//   - a glob character, or a character the policy reader would take for the
//     end of the value or for markup, becomes "?" (any one character: a
//     folder of the same name with another character there would match,
//     which a run folder's random name makes moot);
//   - a backslash becomes the class [\\] - written [\\\\], because the
//     policy reader halves backslashes - which matches one backslash in
//     7.1.1 and, on Windows from 7.1.2 on, where ImageMagick turns every
//     backslash into a slash before matching, one slash.
func magickFolderPattern(folder string, windows bool) string {
	const backslash = `[\\\\]`
	var b strings.Builder
	for _, r := range folder {
		switch {
		case r == '\\':
			b.WriteString(backslash)
		case r < 0x20, r == 0x7f, strings.ContainsRune(`*?[]{}"'&<>`, r):
			b.WriteByte('?')
		default:
			b.WriteRune(r)
		}
	}
	if windows {
		b.WriteString(backslash)
	} else {
		b.WriteByte('/')
	}
	b.WriteByte('*')
	return b.String()
}

// Env is the environment an engine binary runs with, dir being the run's own
// folder (its working directory, home and temporary folder): PATH, and on
// Windows SYSTEMROOT, from the server; nothing else of the server's
// environment (its secrets, an operator's MAGICK_* variables) reaches the
// engine.
func Env(dir string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"TMPDIR=" + dir,
		"TMP=" + dir,
		"TEMP=" + dir,
		"XDG_CACHE_HOME=" + filepath.Join(dir, ".cache"),
		"XDG_CONFIG_HOME=" + filepath.Join(dir, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(dir, ".data"),
		"LANG=C.UTF-8",
	}
	if sr := os.Getenv("SYSTEMROOT"); sr != "" {
		env = append(env, "SYSTEMROOT="+sr)
	}
	return env
}

// MagickEnv prepares dir, the run's own folder made for this run, for an
// ImageMagick run: filex's policy in dir/.magick/policy.xml, ImageMagick's
// temporary folder in dir/.magick/tmp. It answers the folder to run
// ImageMagick in - dir, absolute and with its links resolved, which is what
// the policy's path rule names - and the run's environment: Env with
// MAGICK_CONFIGURE_PATH and MAGICK_TEMPORARY_PATH naming those folders.
// Callers run ImageMagick there (cmd.Dir) and name its files by their bare
// names: a bare name is allowed by every ImageMagick release's reading of the
// path rules, an absolute one only where the release spells the folder as
// filex wrote it.
//
// It refuses rather than run ImageMagick without the policy: the folders
// cannot be made (something is already there - an app staged a file of that
// name), the file cannot be written, or the path would not reach ImageMagick
// as one folder (it holds the list separator, so ImageMagick would split
// it; an empty or relative entry would make it read the working directory).
func MagickEnv(dir string) (string, []string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", nil, fmt.Errorf("enginebin: ImageMagick run folder: %w", err)
	}
	// ImageMagick 7.1.2 checks a file by its resolved path too (links
	// followed): the folder in the policy must be that one, or every file
	// in it is refused (/tmp is a link on macOS, a Windows temporary folder
	// can be a short 8.3 name).
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", nil, fmt.Errorf("enginebin: ImageMagick run folder: %w", err)
	}
	if runtime.GOOS == "windows" && len(resolved) >= 2 && resolved[1] == ':' {
		resolved = strings.ToUpper(resolved[:1]) + resolved[1:]
	}
	folder := filepath.Join(resolved, magickPolicyFolder)
	if strings.ContainsRune(folder, os.PathListSeparator) {
		return "", nil, fmt.Errorf("enginebin: ImageMagick policy folder %q holds the path list separator %q", folder, os.PathListSeparator)
	}
	// Mkdir, not MkdirAll: the folder is new, or the run does not start.
	if err := os.Mkdir(folder, 0o700); err != nil {
		return "", nil, fmt.Errorf("enginebin: ImageMagick policy folder: %w", err)
	}
	tmp := filepath.Join(folder, magickTempFolder)
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return "", nil, fmt.Errorf("enginebin: ImageMagick temporary folder: %w", err)
	}
	if err := os.WriteFile(filepath.Join(folder, "policy.xml"), MagickPolicy(resolved), 0o600); err != nil {
		return "", nil, fmt.Errorf("enginebin: ImageMagick policy: %w", err)
	}
	return resolved, append(Env(resolved), "MAGICK_CONFIGURE_PATH="+folder, "MAGICK_TEMPORARY_PATH="+tmp), nil
}
