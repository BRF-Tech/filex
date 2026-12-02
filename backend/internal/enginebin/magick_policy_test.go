package enginebin

import (
	"bytes"
	"encoding/xml"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// ImageMagick's security policy (magick_policy.go, magick_policy.xml), task
// #387. Measured on the 0.62.1 image (ImageMagick 7.1.2-35, a system
// policy.xml that restricts nothing): an MVG script named with its coder drew
// any picture the server could read, an MSL script drew any text file and
// wrote pictures outside its folder, and a .heic upload holding an SVG was
// drawn through rsvg-convert. The policy refuses those formats and, since the
// second review, any file outside the run's own folder; these tests read the
// policy as ImageMagick reads it, check that every run gets it, and - where
// ImageMagick is installed - run it.

// testRunFolder is the run folder the policy is read for when a test does not
// make one.
const testRunFolder = "/srv/filex/run-1"

type policyRule struct {
	Domain  string `xml:"domain,attr"`
	Name    string `xml:"name,attr"`
	Value   string `xml:"value,attr"`
	Rights  string `xml:"rights,attr"`
	Pattern string `xml:"pattern,attr"`
}

// policyRulesFor is the policy written for folder, its patterns as
// ImageMagick's policy reader hands them on.
func policyRulesFor(t *testing.T, folder string) []policyRule {
	t.Helper()
	return policyRulesOf(t, MagickPolicy(folder))
}

// policyRulesOf is policy's rules, their patterns as ImageMagick's policy
// reader hands them on.
func policyRulesOf(t *testing.T, policy []byte) []policyRule {
	t.Helper()
	var m struct {
		Rules []policyRule `xml:"policy"`
	}
	if err := xml.Unmarshal(policy, &m); err != nil {
		t.Fatalf("magick_policy.xml does not parse: %v", err)
	}
	if len(m.Rules) == 0 {
		t.Fatal("magick_policy.xml holds no rule")
	}
	for i := range m.Rules {
		m.Rules[i].Pattern = policyReaderValue(m.Rules[i].Pattern)
	}
	return m.Rules
}

func policyRules(t *testing.T) []policyRule { return policyRulesFor(t, testRunFolder) }

// policyReaderValue is a quoted value as ImageMagick's policy reader
// (GetNextToken) hands it on: two backslashes are one, a backslash and a
// quote are a quote.
func policyReaderValue(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '"') {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// authorized answers the way ImageMagick's IsRightsAuthorized does for a
// name as it was given: allowed unless a rule of the domain matches, and then
// the LAST matching rule decides. (ImageMagick 7.1.2 also checks a path by
// its resolved form; the real-ImageMagick tests below cover that.)
func authorized(rules []policyRule, domain, name, right string) bool {
	ok := true
	for _, r := range rules {
		if r.Domain != domain || !magickGlob(r.Pattern, name) {
			continue
		}
		rights := strings.ToLower(strings.ReplaceAll(r.Rights, " ", ""))
		ok = false
		for _, g := range strings.Split(rights, "|") {
			if g == right {
				ok = true
			}
		}
	}
	return ok
}

func TestMagickPolicy_RefusesWhatNamesOtherFilesAndKeepsThePictureFormats(t *testing.T) {
	rules := policyRules(t)

	for _, d := range []string{"gs", "rsvg-convert", "curl", "ffmpeg", "svg", "ps:alpha", "https:decode", "html"} {
		if authorized(rules, "delegate", d, "execute") || authorized(rules, "delegate", d, "read") {
			t.Errorf("delegate %q is allowed: ImageMagick would start an external program", d)
		}
	}

	// Files: the run's own folder and nothing else (second review), and
	// not by the folder's path and ".." either (third review).
	for _, p := range []string{
		"@/etc/passwd", "@list.txt", "|cat x", "|ls", "fd:3", "FD:3", "Fd:1", "fD:0",
		"/etc/passwd", "/srv/filex/run-2/input.png", testRunFolder + "x/input.png",
		"../input.png", "../../etc/passwd", `..\input.png`, "..", "...", ".. /x.png",
		testRunFolder + "/../x.png", testRunFolder + "/../../etc/passwd", testRunFolder + "/sub/../../x.png",
		testRunFolder + "/..", testRunFolder + `/..\x.png`, testRunFolder + "/.../x.png", testRunFolder + "/..:x",
		testRunFolder + "/.. /x.png", "..:x",
		`C:\Windows\win.ini`, "C:/Windows/win.ini", "C:x.png", `\\server\share\x.png`,
	} {
		for _, right := range []string{"read", "write"} {
			if authorized(rules, "path", p, right) {
				t.Errorf("path %q is allowed for %s", p, right)
			}
		}
	}
	for _, p := range []string{
		"input.heic", "in.png", "out.pdf", "-", testRunFolder + "/input.heic", testRunFolder + "/.magick/tmp/magick-1",
		"a..b.png", "photo..jpg", "..x.png", testRunFolder + "/a..b.png", testRunFolder + "/..x.png", "fdx.png", "fd.png", "fd",
	} {
		for _, right := range []string{"read", "write"} {
			if !authorized(rules, "path", p, right) {
				t.Errorf("path %q, in the run's folder, is refused for %s", p, right)
			}
		}
	}

	refused := []string{
		"MVG", "MSL", "MSVG", "TEXT", "EPHEMERAL", "INLINE", "URL", "HTTP", "HTTPS", "FTP", "FILE", "VID", "X",
		"SCREENSHOT", "CLIPBOARD",
		"PS", "PS2", "PS3", "EPS", "EPI", "EPSF", "EPSI", "EPT", "EPT2", "EPT3", "PDF", "PDFA", "EPDF", "AI", "XPS", "PCL",
	}
	for _, c := range refused {
		if authorized(rules, "coder", c, "read") {
			t.Errorf("coder %s is readable", c)
		}
	}
	for _, c := range []string{"MVG", "MSL", "TEXT", "PS", "EPS", "SCREENSHOT", "CLIPBOARD"} {
		if authorized(rules, "coder", c, "write") {
			t.Errorf("coder %s is writable", c)
		}
	}

	// What the thumbnails and the converter use stays open.
	for _, c := range []string{"HEIC", "HEIF", "AVIF", "PNG", "JPEG", "JPG", "GIF", "WEBP", "TIFF", "BMP", "ICO", "PSD", "DDS", "EXR", "XCF", "SVG", "LABEL", "CAPTION", "TXT", "XC", "GRADIENT"} {
		if !authorized(rules, "coder", c, "read") {
			t.Errorf("coder %s is refused for reading", c)
		}
	}
	for _, c := range []string{"PDF", "PDFA", "PNG", "JPEG", "WEBP", "AVIF", "PSD", "ICO", "DDS", "EXR", "TIFF", "GIF"} {
		if !authorized(rules, "coder", c, "write") {
			t.Errorf("coder %s is refused for writing (raster to PDF is ImageMagick's own code)", c)
		}
	}
}

// The path rules, in the order that makes them work (the last match wins):
// bare names allowed, folders and drives refused, the run's folder allowed
// again, then ".." as a part of the name (third review) and the forms no run
// needs: lists, pipes, descriptors, Windows' device names. The template
// holds the folder's marker once; the policy written holds none of it.
func TestMagickPolicy_ThePathRulesAndTheRunFolder(t *testing.T) {
	if n := bytes.Count(magickPolicyTemplate, []byte(magickRunFolderMarker)); n != 1 {
		t.Fatalf("magick_policy.xml holds %s %d times, want once", magickRunFolderMarker, n)
	}
	if bytes.Contains(MagickPolicy(testRunFolder), []byte(magickRunFolderMarker)) {
		t.Fatal("the policy written still holds the run folder's marker")
	}
	var got []string
	for _, r := range policyRules(t) {
		if r.Domain == "path" {
			got = append(got, r.Rights+" "+r.Pattern)
		}
	}
	want := []string{
		"read|write *",
		"none */*",
		`none *[\\]*`,
		"none ?:*",
		"read|write " + testRunFolder + "/*",
		"none ..",
		`none ..[/\\:. ]*`,
		`none *[/\\]..`,
		`none *[/\\]..[/\\:. ]*`,
		"none @*",
		"none |*",
		"none [fF][dD]:*",
	}
	for _, d := range []string{"[cC][oO][nN]", "[cC][oO][nN][iI][nN]$", "[cC][oO][nN][oO][uU][tT]$", "[pP][rR][nN]", "[aA][uU][xX|]", "[nN][uU][lL]", "[cC][oO][mM][0-9¹²³]", "[lL][pP][tT][0-9¹²³]"} {
		bare := strings.TrimSuffix(d, "|]") // AUX's "|" only where the pattern ends in its class
		if bare != d {
			bare += "]"
		}
		want = append(want,
			"none "+d,
			"none "+bare+"[.: ]*",
			`none *[/\\]`+d,
			`none *[/\\]`+bare+"[.: ]*",
		)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("path rules:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// slashedRules are rules as ImageMagick 7.1.2 reads them on Windows: it turns
// every backslash into a slash, in the pattern and in the name, before it
// matches (IsPathPolicyMatch).
func slashedRules(rules []policyRule) []policyRule {
	out := append([]policyRule(nil), rules...)
	for i := range out {
		out[i].Pattern = strings.ReplaceAll(out[i].Pattern, `\`, "/")
	}
	return out
}

// Third review of #387: Windows' device names are refused as a bare name and
// in the run's folder, in any case, with an extension, a colon or trailing
// spaces; names that only begin like one stay allowed.
func TestMagickPolicy_RefusesWindowsDeviceNames(t *testing.T) {
	devices := []string{
		"NUL", "nul", "Nul", "NUL.png", "nul.txt", "NUL:", "NUL ", "nul .png", "nul.tar.gz",
		"CON", "con", "con.png", "CON:", "PRN", "prn.pdf", "AUX", "aux", "Aux", "aUX.png", "aux:",
		"COM1", "com9.png", "COM0", "Com5:", "COM¹", "com².png", "COM³",
		"LPT1", "lpt3.txt", "LPT9", "LPT¹", "lpt².png",
		"CONIN$", "conin$", "CONIN$:", "conin$.png", "CONOUT$", "conout$.txt", "ConOut$ ", "CONOUT$:",
	}
	fine := []string{
		"null.png", "nul1.png", "nulx", "console.png", "contact.png", "icon", "icon.png", "falcon",
		"auxiliary.png", "aux1.png", "auxx", "prnt.png", "com10.png", "com.png", "coma.png", "lpt.png",
		"lpt10", "in.png", "-", "conin", "conin.png", "conout.png", "CONIN$x.png", "coninx$", "CONOUTS$",
	}
	linux := policyRules(t)
	win := `C:\Users\Şahin\AppData\Local\Temp\filex-run-1`
	windows := policyRulesOf(t, magickPolicy(win, true))
	for _, d := range devices {
		for _, right := range []string{"read", "write"} {
			for _, name := range []string{d, testRunFolder + "/" + d} {
				if authorized(linux, "path", name, right) {
					t.Errorf("device name %q is allowed for %s", name, right)
				}
			}
			// On Windows: as 7.1.1 reads it, and as 7.1.2 does.
			if authorized(windows, "path", d, right) || authorized(windows, "path", win+`\`+d, right) {
				t.Errorf("device name %q is allowed for %s on Windows (7.1.1)", d, right)
			}
			if authorized(slashedRules(windows), "path", strings.ReplaceAll(win+`\`+d, `\`, "/"), right) {
				t.Errorf("device name %q is allowed for %s on Windows (7.1.2)", d, right)
			}
		}
	}
	for _, f := range fine {
		for _, right := range []string{"read", "write"} {
			if !authorized(linux, "path", f, right) || (f != "-" && !authorized(linux, "path", testRunFolder+"/"+f, right)) {
				t.Errorf("%q, not a device name, is refused for %s", f, right)
			}
			if f != "-" && !authorized(slashedRules(windows), "path", strings.ReplaceAll(win+`\`+f, `\`, "/"), right) {
				t.Errorf("%q, not a device name, is refused for %s on Windows (7.1.2)", f, right)
			}
		}
	}
}

// Third review of #387: ".." is refused as a part of a name, never because a
// name or a folder holds two dots. ImageMagick 7.1.2 matches every rule
// against the folder a name resolves to as well, so no rule after the run's
// folder may match a server folder whose own name holds "..": every file in
// it would be refused.
func TestMagickPolicy_DotDotIsAPartOfTheName(t *testing.T) {
	for _, folder := range []string{"/srv/a..b/run-1", "/srv/filex../run-1", "/srv/x/run..1", "/srv/..x/run-1", "/srv/..data/x..y/run-1"} {
		rules := policyRulesFor(t, folder)
		for _, name := range []string{"in.png", "a..b.png", folder + "/in.png", folder + "/a..b.png", folder + "/.magick/tmp/magick-1"} {
			if !authorized(rules, "path", name, "write") || !authorized(rules, "path", name, "read") {
				t.Errorf("run folder %s: %q is refused", folder, name)
			}
		}
		for _, name := range []string{folder + "/../x.png", folder + "/..", folder + "/../" + filepath.Base(folder) + "/in.png"} {
			if authorized(rules, "path", name, "write") || authorized(rules, "path", name, "read") {
				t.Errorf("run folder %s: %q is allowed", folder, name)
			}
		}
		after := false
		for _, r := range rules {
			if r.Domain != "path" {
				continue
			}
			if strings.HasPrefix(r.Pattern, folder+"/") {
				after = true
				continue
			}
			if after && r.Rights == "none" && (magickGlob(r.Pattern, folder) || magickGlob(r.Pattern, folder+"/in.png")) {
				t.Errorf("run folder %s: the rule %q matches the folder itself", folder, r.Pattern)
			}
		}
	}
	win := `C:\Users\a..b\Temp\filex-run-1`
	rules := policyRulesOf(t, magickPolicy(win, true))
	for _, c := range []struct {
		release string
		rules   []policyRule
		name    func(string) string
	}{
		{"7.1.1", rules, func(s string) string { return s }},
		{"7.1.2", slashedRules(rules), func(s string) string { return strings.ReplaceAll(s, `\`, "/") }},
	} {
		for _, name := range []string{win + `\in.png`, win + `\a..b.png`} {
			if !authorized(c.rules, "path", c.name(name), "write") {
				t.Errorf("Windows run folder (%s): %q is refused", c.release, c.name(name))
			}
		}
		for _, name := range []string{win + `\..\x.png`, win + `/../x.png`, win + `\..`, win + `\sub\..\..\x.png`} {
			if authorized(c.rules, "path", c.name(name), "write") {
				t.Errorf("Windows run folder (%s): %q is allowed", c.release, c.name(name))
			}
		}
	}
}

func TestMagickPolicy_TheFolderPattern(t *testing.T) {
	for _, c := range []struct {
		folder  string
		windows bool
		want    string
	}{
		{"/tmp/filex-heif-123", false, "/tmp/filex-heif-123/*"},
		{"/tmp/a[b]{c}*?", false, "/tmp/a?b??c???/*"},
		{`/tmp/a"b'c&d<e>f`, false, "/tmp/a?b?c?d?e?f/*"},
		{"/tmp/a\nb\x7fc", false, "/tmp/a?b?c/*"},
		{`/tmp/a\b`, false, `/tmp/a[\\\\]b/*`},
		{"/tmp/Şahin klasörü", false, "/tmp/Şahin klasörü/*"},
		{`C:\Users\Şahin\AppData\Local\Temp\filex-heif-1`, true, `C:[\\\\]Users[\\\\]Şahin[\\\\]AppData[\\\\]Local[\\\\]Temp[\\\\]filex-heif-1[\\\\]*`},
		{`C:\Users\a{b}\Temp\run-1`, true, `C:[\\\\]Users[\\\\]a?b?[\\\\]Temp[\\\\]run-1[\\\\]*`},
	} {
		if got := magickFolderPattern(c.folder, c.windows); got != c.want {
			t.Errorf("magickFolderPattern(%q) = %q, want %q", c.folder, got, c.want)
		}
	}

	// As ImageMagick reads it: every file under the folder, nothing beside it.
	for _, folder := range []string{"/tmp/filex-heif-123", "/tmp/a[b]{c}", `/tmp/a\b`, "/tmp/Şahin klasörü"} {
		pat := policyReaderValue(magickFolderPattern(folder, false))
		for _, in := range []string{folder + "/input.heic", folder + "/.magick/tmp/magick-x"} {
			if !magickGlob(pat, in) {
				t.Errorf("%q does not match %q", pat, in)
			}
		}
		for _, out := range []string{folder + "x/input.heic", folder, "/etc/passwd"} {
			if magickGlob(pat, out) {
				t.Errorf("%q matches %q", pat, out)
			}
		}
	}
	win := `C:\Users\Şahin\AppData\Local\Temp\filex-heif-1`
	pat := policyReaderValue(magickFolderPattern(win, true))
	// ImageMagick 7.1.1 on Windows: the class holds a backslash.
	if !magickGlob(pat, win+`\input.heic`) || magickGlob(pat, win+`2\input.heic`) {
		t.Errorf("%q, read as 7.1.1 reads it, does not hold the folder", pat)
	}
	// 7.1.2 on Windows turns every backslash into a slash, in the path and
	// in the pattern, before it matches.
	slashed := strings.ReplaceAll(pat, `\`, "/")
	if !magickGlob(slashed, strings.ReplaceAll(win+`\input.heic`, `\`, "/")) {
		t.Errorf("%q, read as 7.1.2 reads it on Windows, does not hold the folder", slashed)
	}
}

func TestMagickPolicy_CapsTheResourcesOfOneRun(t *testing.T) {
	got := map[string]string{}
	for _, r := range policyRules(t) {
		if r.Domain == "resource" {
			if _, dup := got[r.Name]; dup {
				t.Errorf("resource %s is set twice (ImageMagick takes the first)", r.Name)
			}
			got[r.Name] = r.Value
		}
	}
	for _, name := range []string{"memory", "map", "disk", "area", "width", "height", "list-length", "file", "thread", "time"} {
		if got[name] == "" {
			t.Errorf("resource %s has no limit", name)
		}
	}
	// The clock is not shorter than the longest engine run an app may ask
	// for (engineMaxTimeout in wasmplugin, 900 s): the process clocks are
	// the real limit, this one is the backstop.
	if s, err := strconv.Atoi(got["time"]); err != nil || s < 900 {
		t.Errorf("time = %q, want at least 900 seconds", got["time"])
	}
	// A 200 MP phone photo (16320x12240) fits.
	if got["width"] != "32KP" || got["height"] != "32KP" {
		t.Errorf("width/height = %s/%s", got["width"], got["height"])
	}
}

// resolvedFolder is dir as MagickEnv names it: absolute, links resolved, a
// Windows drive letter in upper case.
func resolvedFolder(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" && len(resolved) >= 2 && resolved[1] == ':' {
		resolved = strings.ToUpper(resolved[:1]) + resolved[1:]
	}
	return resolved
}

func TestMagickEnv_ThePolicyInTheRunsOwnFolderAndNothingOfTheServer(t *testing.T) {
	t.Setenv("FILEX_T387_CANARY", "server-only")
	t.Setenv("MAGICK_CONFIGURE_PATH", "/operator/policy")
	t.Setenv("MAGICK_TEMPORARY_PATH", "/operator/tmp")
	dir := t.TempDir()
	resolved := resolvedFolder(t, dir)

	runDir, env, err := MagickEnv(dir)
	if err != nil {
		t.Fatal(err)
	}
	if runDir != resolved {
		t.Fatalf("MagickEnv ran ImageMagick in %q, want the resolved folder %q", runDir, resolved)
	}
	folder := filepath.Join(resolved, ".magick")
	vars := map[string][]string{}
	for _, kv := range env {
		if strings.HasPrefix(kv, "FILEX_T387_CANARY=") {
			t.Error("the server's environment reached ImageMagick")
		}
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "MAGICK_") {
			vars[k] = append(vars[k], v)
		}
	}
	if c := vars["MAGICK_CONFIGURE_PATH"]; len(c) != 1 || c[0] != folder {
		t.Fatalf("MAGICK_CONFIGURE_PATH = %q, want exactly %q", c, folder)
	}
	tmp := filepath.Join(folder, "tmp")
	if c := vars["MAGICK_TEMPORARY_PATH"]; len(c) != 1 || c[0] != tmp {
		t.Fatalf("MAGICK_TEMPORARY_PATH = %q, want exactly %q (inside the run's folder, which the path rule allows)", c, tmp)
	}
	if fi, err := os.Stat(tmp); err != nil || !fi.IsDir() {
		t.Fatalf("ImageMagick's temporary folder was not made: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(folder, "policy.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, MagickPolicy(resolved)) {
		t.Fatal("the policy written is not magick_policy.xml for this run's folder")
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(folder, "policy.xml")); fi.Mode().Perm() != 0o600 {
			t.Errorf("policy.xml mode %v, want 0600", fi.Mode().Perm())
		}
	}
	for _, want := range []string{"HOME=" + resolved, "TMPDIR=" + resolved} {
		found := false
		for _, kv := range env {
			found = found || kv == want
		}
		if !found {
			t.Errorf("%s missing from %q", want, env)
		}
	}
}

// ImageMagick 7.1.2 checks a file by its resolved path too: a run folder
// reached through a link (/tmp on macOS) is named by where it leads, or every
// file in it would be refused.
func TestMagickEnv_ALinkedFolderIsNamedByWhereItLeads(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "run")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symbolic links here: " + err.Error())
	}
	resolved := resolvedFolder(t, target)
	runDir, _, err := MagickEnv(link)
	if err != nil {
		t.Fatal(err)
	}
	if runDir != resolved {
		t.Fatalf("run folder %q, want %q", runDir, resolved)
	}
	b, err := os.ReadFile(filepath.Join(resolved, ".magick", "policy.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(magickFolderPattern(resolved, runtime.GOOS == "windows"))) {
		t.Fatal("the policy does not name the folder the link leads to")
	}
}

// No policy, no run: what MagickEnv cannot place, it refuses.
func TestMagickEnv_RefusesWhatItCannotPlace(t *testing.T) {
	// An app staged a file named like the policy folder.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".magick"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := MagickEnv(dir); err == nil {
		t.Error("a run folder whose .magick is a file was given a policy path")
	}
	// A folder already there is not reused.
	dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".magick"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := MagickEnv(dir); err == nil {
		t.Error("a .magick folder that was already there was reused")
	}
	// A run folder that is not there.
	if _, _, err := MagickEnv(filepath.Join(t.TempDir(), "gone")); err == nil {
		t.Error("a run folder that does not exist was given a policy")
	}
	// A path ImageMagick would split into two.
	dir = filepath.Join(t.TempDir(), "a"+string(os.PathListSeparator)+"b")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Skip("this file system has no such name: " + err.Error())
	}
	if _, _, err := MagickEnv(dir); err == nil {
		t.Error("a policy folder holding the list separator was handed to ImageMagick")
	}
}

// ── With the real ImageMagick (the full image, a workstation) ──────────

// realMagick finds ImageMagick the way the probe does, WITHOUT the policy
// check: a policy that does not hold must fail these tests, not skip them.
func realMagick(t *testing.T) string {
	t.Helper()
	for _, name := range Candidates[ImageMagick] {
		p, err := exec.LookPath(name)
		if err != nil || inSystemDir(p, os.Getenv("SYSTEMROOT")) {
			continue
		}
		if bytes.Contains(versionBanner(p), []byte("ImageMagick")) {
			return p
		}
	}
	t.Skip("ImageMagick is not installed here")
	return ""
}

// magickResolvesLinks: ImageMagick 7.1.2 and later check a file by its
// resolved path as well as by the name given; earlier ones by the name only.
func magickResolvesLinks(bin string) bool {
	m := regexp.MustCompile(`ImageMagick (\d+)\.(\d+)\.(\d+)`).FindSubmatch(versionBanner(bin))
	if m == nil {
		return false
	}
	v := [3]int{}
	for i := range v {
		v[i], _ = strconv.Atoi(string(m[i+1]))
	}
	return v[0] > 7 || (v[0] == 7 && (v[1] > 1 || (v[1] == 1 && v[2] >= 2)))
}

func solidPNG(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// magickRunIn runs ImageMagick the way filex does: dir (made for the run)
// holding files, MagickEnv's folder its working directory, MagickEnv's
// environment. It answers the folder ImageMagick ran in.
func magickRunIn(t *testing.T, bin, dir string, files map[string][]byte, args ...string) (string, error) {
	t.Helper()
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runDir, env, err := MagickEnv(dir)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = runDir, env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("magick %q: %v: %s", args, err, bytes.TrimSpace(out))
	}
	return runDir, err
}

// magickRun is magickRunIn in a fresh folder.
func magickRun(t *testing.T, bin string, files map[string][]byte, args ...string) (string, error) {
	t.Helper()
	return magickRunIn(t, bin, t.TempDir(), files, args...)
}

// isRed: path is a picture whose middle is the marker's red. A file that is
// not there or not a picture is not red.
func isRed(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return false
	}
	b := img.Bounds()
	r, g, bl, a := img.At(b.Min.X+b.Dx()/2, b.Min.Y+b.Dy()/2).RGBA()
	return a > 0x8000 && r>>8 > 200 && g>>8 < 60 && bl>>8 < 60
}

func TestMagickPolicy_RealImageMagickReadsAndWritesNothingOutsideItsFolder(t *testing.T) {
	bin := realMagick(t)
	outside := t.TempDir()
	marker := filepath.ToSlash(filepath.Join(outside, "marker.png"))
	note := filepath.ToSlash(filepath.Join(outside, "note.txt"))
	red := solidPNG(t, color.RGBA{R: 255, A: 255})
	if err := os.WriteFile(marker, red, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("a line only the server may read\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	written := filepath.Join(outside, "written.png")

	t.Run("an MSL script writes outside", func(t *testing.T) {
		msl := `<?xml version="1.0"?><image><read filename="` + marker + `"/><write filename="` + filepath.ToSlash(written) + `"/></image>`
		_, err := magickRun(t, bin, map[string][]byte{"evil.msl": []byte(msl)}, "msl:evil.msl", "out.png")
		if err == nil {
			t.Error("ImageMagick ran an MSL script")
		}
		if _, statErr := os.Stat(written); statErr == nil {
			t.Fatal("an MSL script wrote a file outside its folder")
		}
	})
	t.Run("an MSL script reads a text file", func(t *testing.T) {
		msl := `<?xml version="1.0"?><image><read filename="text:` + note + `"/><write filename="out.png"/></image>`
		dir, _ := magickRun(t, bin, map[string][]byte{"evil.msl": []byte(msl)}, "msl:evil.msl", "x.png")
		if _, err := os.Stat(filepath.Join(dir, "out.png")); err == nil {
			t.Fatal("an MSL script drew a text file from outside its folder")
		}
	})
	t.Run("an MVG script draws an outside picture", func(t *testing.T) {
		mvg := "push graphic-context\nviewbox 0 0 16 16\nimage over 0,0 16,16 \"" + marker + "\"\npop graphic-context\n"
		dir, _ := magickRun(t, bin, map[string][]byte{"evil.mvg": []byte(mvg)}, "mvg:evil.mvg", "out.png")
		if isRed(filepath.Join(dir, "out.png")) {
			t.Fatal("an MVG script drew a picture from outside its folder")
		}
	})
	t.Run("an SVG references an outside picture", func(t *testing.T) {
		svg := `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="16" height="16"><image xlink:href="` + marker + `" width="16" height="16"/></svg>`
		dir, _ := magickRun(t, bin, map[string][]byte{"evil.svg": []byte(svg)}, "evil.svg", "out.png")
		if isRed(filepath.Join(dir, "out.png")) {
			t.Fatal("an SVG drew a picture from outside its folder")
		}
	})
	for name, args := range map[string][]string{
		"text read from a file":       {"text:note.txt", "out.png"},
		"a label read from a file":    {"label:@note.txt", "out.png"},
		"a PostScript program":        {"page.ps", "out.png"},
		"PostScript named as a photo": {"page.heic[0]", "out.png"},
		"base64 in the name":          {"inline:data:image/png;base64,iVBORw0KGgo=", "out.png"},
		"a URL":                       {"file://" + marker, "out.png"},
		"a picture by its path":       {marker, "out.png"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string][]byte{
				"note.txt":  []byte("a line only the server may read\n"),
				"page.ps":   []byte("%!PS\nnewpath 0 0 moveto 10 10 lineto stroke showpage\n"),
				"page.heic": []byte("%!PS\nnewpath 0 0 moveto 10 10 lineto stroke showpage\n"),
			}
			dir, err := magickRun(t, bin, files, args...)
			if err == nil {
				t.Errorf("ImageMagick read %q", args[0])
			}
			if _, statErr := os.Stat(filepath.Join(dir, "out.png")); statErr == nil {
				t.Fatalf("ImageMagick drew %q", args[0])
			}
		})
	}
	t.Run("read-then-delete", func(t *testing.T) {
		dir, _ := magickRun(t, bin, map[string][]byte{"victim.png": solidPNG(t, color.Black)}, "ephemeral:victim.png", "out.png")
		if _, err := os.Stat(filepath.Join(dir, "victim.png")); err != nil {
			t.Fatal("ImageMagick deleted the file it read")
		}
	})

	// Second review: the path rule. A folder beside the run's holds the
	// picture; the run is its sibling.
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "beside.png"), red, 0o600); err != nil {
		t.Fatal(err)
	}
	sibling := func(t *testing.T) string {
		t.Helper()
		d, err := os.MkdirTemp(base, "run-")
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	in := map[string][]byte{"in.png": solidPNG(t, color.RGBA{B: 255, A: 255})}
	t.Run("a picture through ../", func(t *testing.T) {
		dir, err := magickRunIn(t, bin, sibling(t), nil, filepath.Join("..", "beside.png"), "out.png")
		if err == nil || isRed(filepath.Join(dir, "out.png")) {
			t.Fatal("ImageMagick read a picture beside its folder")
		}
	})
	t.Run("a write by its path", func(t *testing.T) {
		target := filepath.Join(base, "by-path.png")
		if _, err := magickRunIn(t, bin, sibling(t), in, "in.png", target); err == nil {
			t.Error("ImageMagick wrote outside its folder")
		}
		if _, err := os.Stat(target); err == nil {
			t.Fatal("a file was written outside the run's folder")
		}
	})
	t.Run("a write through ../", func(t *testing.T) {
		if _, err := magickRunIn(t, bin, sibling(t), in, "in.png", filepath.Join("..", "up.png")); err == nil {
			t.Error("ImageMagick wrote outside its folder")
		}
		if _, err := os.Stat(filepath.Join(base, "up.png")); err == nil {
			t.Fatal("a file was written outside the run's folder")
		}
	})
	// Third review: the run's folder by its own path, then up. The folder's
	// rule allows every name under its path; a file that does not exist yet
	// has no resolved path to be refused by.
	upFrom := func(t *testing.T, d string) string {
		t.Helper()
		sep := string(filepath.Separator)
		return resolvedFolder(t, d) + sep + ".." + sep
	}
	t.Run("a picture by the folder's path and ../", func(t *testing.T) {
		d := sibling(t)
		dir, err := magickRunIn(t, bin, d, nil, upFrom(t, d)+"beside.png", "out.png")
		if err == nil || isRed(filepath.Join(dir, "out.png")) {
			t.Fatal("ImageMagick read a picture beside its folder")
		}
	})
	t.Run("a write by the folder's path and ../", func(t *testing.T) {
		d := sibling(t)
		if _, err := magickRunIn(t, bin, d, in, "in.png", upFrom(t, d)+"up-by-path.png"); err == nil {
			t.Error("ImageMagick wrote outside its folder")
		}
		if _, err := os.Stat(filepath.Join(base, "up-by-path.png")); err == nil {
			t.Fatal("a file was written outside the run's folder")
		}
	})
	t.Run("a write by the folder's path, a folder and ../..", func(t *testing.T) {
		d := sibling(t)
		sep := string(filepath.Separator)
		name := resolvedFolder(t, d) + sep + "sub" + sep + ".." + sep + ".." + sep + "up-two.png"
		if _, err := magickRunIn(t, bin, d, in, "in.png", name); err == nil {
			t.Error("ImageMagick wrote outside its folder")
		}
		if _, err := os.Stat(filepath.Join(base, "up-two.png")); err == nil {
			t.Fatal("a file was written outside the run's folder")
		}
	})
	t.Run("an inherited descriptor in capitals", func(t *testing.T) {
		for _, out := range []string{"FD:1", "Fd:1", "fD:1"} {
			if _, err := magickRun(t, bin, in, "in.png", out); err == nil {
				t.Errorf("ImageMagick wrote to %s", out)
			}
		}
	})
	t.Run("Windows' device names", func(t *testing.T) {
		for _, out := range []string{"NUL", "nul.png", "AUX", "aux", "Aux.png", "CON", "con.png", "PRN.png", "COM1", "com9.png", "LPT1", "lpt3.png", "COM¹.png", "CONIN$", "conout$.png"} {
			dir, err := magickRun(t, bin, in, "in.png", out)
			if err == nil {
				t.Errorf("ImageMagick wrote %q", out)
			}
			if _, statErr := os.Lstat(filepath.Join(dir, out)); statErr == nil {
				t.Errorf("%q was written", out)
			}
		}
	})
	t.Run("names that only look like these", func(t *testing.T) {
		for _, out := range []string{"a..b.png", "photo..png", "console.png", "auxiliary.png", "null.png", "com10.png", "fdx.png", "conin.png", "CONIN$x.png"} {
			dir, err := magickRun(t, bin, in, "in.png", out)
			if err != nil {
				t.Errorf("ImageMagick did not write %q: %v", out, err)
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, out)); err != nil {
				t.Errorf("%q was not written", out)
			}
		}
	})
	// Measured on 7.1.2-35: with a rule refusing any part that starts with
	// "..", a run under "..x" had even "in.png" refused (ImageMagick matches
	// the folder a bare name resolves to as well).
	for _, parent := range []string{"a..b", "..x"} {
		t.Run("a server folder named "+parent, func(t *testing.T) {
			d := filepath.Join(base, parent, "run")
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
			dir, err := magickRunIn(t, bin, d, in, "in.png", "out.png")
			if err != nil {
				t.Fatalf("ImageMagick refused a run under %q", parent)
			}
			if _, err := os.Stat(filepath.Join(dir, "out.png")); err != nil {
				t.Fatal("the output was not written")
			}
			if _, err := magickRunIn(t, bin, t.TempDir(), nil, "-size", "1x1", "xc:red", filepath.Join(resolvedFolder(t, filepath.Join(base, parent)), "beside.png")); err == nil {
				t.Error("a run wrote into another folder")
			}
			if err := magickPolicyCheckIn(bin, filepath.Join(base, parent)); err != nil {
				t.Fatalf("the check at start fails under %q: %v", parent, err)
			}
		})
	}
	// Follow-up of #387's third review: under a server folder named like a
	// Windows device or "...", ImageMagick 7.1.2 refuses every file (it
	// matches the folder a file is in as well). The check at start then
	// fails, and its error names the folder.
	for _, parent := range []string{"con.d", "nul.x", "..."} {
		t.Run("a server folder named "+parent, func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("Windows makes no folder by these names")
			}
			if !magickResolvesLinks(bin) {
				t.Skip("this ImageMagick matches a file by the name given only (before 7.1.2)")
			}
			p := filepath.Join(base, parent)
			if err := os.MkdirAll(p, 0o700); err != nil {
				t.Fatal(err)
			}
			err := magickPolicyCheckIn(bin, p)
			if err == nil {
				t.Fatalf("the check at start holds under %q", parent)
			}
			if !strings.Contains(err.Error(), `the folder "`+parent+`"`) {
				t.Fatalf("the check's error does not name the folder %q: %v", parent, err)
			}
		})
	}
	t.Run("a link to a picture outside", func(t *testing.T) {
		if !magickResolvesLinks(bin) {
			t.Skip("this ImageMagick checks a file by the name given only (before 7.1.2)")
		}
		d := sibling(t)
		if err := os.Symlink(filepath.Join(base, "beside.png"), filepath.Join(d, "link.png")); err != nil {
			t.Skip("no symbolic links here: " + err.Error())
		}
		dir, err := magickRunIn(t, bin, d, nil, "link.png", "out.png")
		if err == nil || isRed(filepath.Join(dir, "out.png")) {
			t.Fatal("ImageMagick read a picture outside its folder through a link")
		}
	})
}

// listedFormats: ImageMagick's formats and their modes ("rw+", "r--"), from
// -list format.
func listedFormats(t *testing.T, bin string) map[string]string {
	t.Helper()
	out, err := exec.Command(bin, "-list", "format").Output()
	if err != nil {
		t.Skip("ImageMagick did not list its formats: " + err.Error())
	}
	formats := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		formats[strings.TrimSuffix(f[0], "*")] = f[2]
	}
	return formats
}

// filex-convert's ImageMagick edges (its engines.magick), with the
// arguments it gives: measured on the 0.62.1 image, every one still converts
// under the path rule.
func TestMagickPolicy_RealImageMagickStillConvertsPictures(t *testing.T) {
	bin := realMagick(t)
	formats := listedFormats(t, bin)
	in := solidPNG(t, color.RGBA{B: 255, A: 255})
	for to, opts := range map[string][]string{
		"jpg":  {"-quality", "85", "-background", "white", "-alpha", "remove", "-alpha", "off"},
		"webp": {"-quality", "85"},
		"avif": {"-quality", "60"},
		"ico":  {"-define", "icon:auto-resize=256,128,64,48,32,16"},
		"pdf":  {"-compress", "jpeg", "-quality", "92"},
		"dds":  {"-define", "dds:compression=dxt5"},
		"gif":  nil, "tiff": nil, "bmp": nil, "psd": nil, "exr": nil,
	} {
		t.Run("png to "+to, func(t *testing.T) {
			name := strings.ToUpper(to)
			if to == "jpg" {
				name = "JPEG"
			}
			if mode := formats[name]; len(mode) < 2 || mode[1] != 'w' {
				t.Skipf("this ImageMagick does not write %s", name)
			}
			args := append(append([]string{"in.png"}, opts...), "out."+to)
			dir, err := magickRun(t, bin, map[string][]byte{"in.png": in}, args...)
			if err != nil {
				t.Fatalf("png to %s refused: %v", to, err)
			}
			if fi, err := os.Stat(filepath.Join(dir, "out."+to)); err != nil || fi.Size() == 0 {
				t.Fatalf("png to %s wrote nothing", to)
			}
		})
	}
	t.Run("psd back to png", func(t *testing.T) {
		if mode := formats["PSD"]; len(mode) < 2 || mode[:2] != "rw" {
			t.Skip("this ImageMagick has no PSD")
		}
		dir, err := magickRun(t, bin, map[string][]byte{"in.png": in}, "in.png", "out.psd")
		if err != nil {
			t.Fatal(err)
		}
		psd, err := os.ReadFile(filepath.Join(dir, "out.psd"))
		if err != nil {
			t.Fatal(err)
		}
		dir, err = magickRun(t, bin, map[string][]byte{"in.psd": psd}, "in.psd", "-auto-orient", "-flatten", "out.png")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "out.png")); err != nil {
			t.Fatal("psd to png wrote nothing")
		}
	})
	t.Run("text", func(t *testing.T) {
		if mode := formats["LABEL"]; len(mode) < 1 || mode[0] != 'r' {
			t.Skip("this ImageMagick draws no text")
		}
		for _, src := range []string{"label:filex", "caption:filex"} {
			dir, err := magickRun(t, bin, nil, "-size", "200x60", src, "out.png")
			if err != nil {
				t.Fatalf("%s refused: %v", src, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "out.png")); err != nil {
				t.Fatalf("%s drew nothing", src)
			}
		}
	})
	t.Run("the HEIC sample", func(t *testing.T) {
		if mode := formats["HEIC"]; len(mode) < 1 || mode[0] != 'r' {
			t.Skip("this ImageMagick has no HEIC")
		}
		status, _ := probeHEIC(bin)
		if !status.Decodes && strings.Contains(status.Detail, "security policy") {
			t.Fatalf("the policy refused the HEIC sample: %s", status.Detail)
		}
	})
}

// The check at start (magick_check.go) passes on an ImageMagick that holds
// filex's policy (measured on the 0.62.1 image: the listing, the write and
// read in the folder, the refused read beside it), and the probe takes it.
func TestMagickPolicyCheck_RealImageMagickHolds(t *testing.T) {
	bin := realMagick(t)
	if err := magickPolicyCheck(bin); err != nil {
		t.Fatalf("filex's policy does not hold under %s: %v", bin, err)
	}
	if systemProber().probe().Path(ImageMagick) == "" {
		t.Fatal("the probe did not take an ImageMagick that holds the policy")
	}
}
