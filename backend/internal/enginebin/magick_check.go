package enginebin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ── Is filex's ImageMagick policy in force? ───────────────────────────
//
// ⚠⚠ Fail-closed (task #387, second review): ImageMagick counts as
// installed only when a run under filex's policy shows the policy holding
// (prober.genuine runs magickPolicyCheck once, when the engines are probed).
// Writing policy.xml is not enough, because ImageMagick may not apply it as
// written:
//   - a build without configuration files (zero-configuration) reads no
//     policy.xml at all;
//   - a policy file read AFTER filex's (the system's policy.xml, the
//     built-in one) that grants a coder, delegate or path filex refuses
//     widens it, because the last matching rule wins. Measured on the 0.62.1
//     image (ImageMagick 7.1.2-35): a system policy.xml granting MSL let an
//     MSL script run again under filex's policy. A later grant of what filex
//     leaves open (a hardened policy's list of allowed picture formats) is
//     not one (laterGrantsWiden);
//   - a build without installed configuration paths (a portable one) also
//     reads policy.xml from its working directory, after filex's: in an
//     app's run, a policy.xml the app staged;
//   - a release that does not match files against the path rule as filex
//     wrote it (an older one, a folder it spells otherwise) refuses the run's
//     own files, or reads outside them.
// When the check fails ImageMagick is not used, and the log says why
// ("enginebin: ImageMagick is not used").

// magickCheckTimeout bounds each of the check's runs.
const magickCheckTimeout = 10 * time.Second

// magickCwdMarker is a coder name the check's working-directory policy.xml
// refuses: it shows in `-list policy` only when ImageMagick reads
// configuration from its working directory.
const magickCwdMarker = "FILEX-WORKING-DIRECTORY-PROBE"

// magickPolicyCheck runs bin the way every filex run does (MagickEnv), in a
// folder of the check's own, and answers nil only when:
//   - `-list policy` shows filex's policy read, its refusals listed, no
//     later policy granting what it refuses, and no policy.xml read from the
//     working directory (checkPolicyListing);
//   - a file in the run's folder is written and read back;
//   - a file beside the run's folder is not read, by "../" or by the
//     folder's own path and "/../", and none is written there that way.
func magickPolicyCheck(bin string) error {
	return magickPolicyCheckIn(bin, "")
}

// magickPolicyCheckIn is magickPolicyCheck with its folder made in parent
// (the temporary folder when parent is "").
func magickPolicyCheckIn(bin, parent string) error {
	base, err := os.MkdirTemp(parent, "filex-magick-check-*")
	if err != nil {
		return fmt.Errorf("a temporary folder for the check: %w", err)
	}
	defer os.RemoveAll(base)
	run := filepath.Join(base, "run")
	if err := os.Mkdir(run, 0o700); err != nil {
		return fmt.Errorf("the check's run folder: %w", err)
	}
	if err := os.WriteFile(filepath.Join(base, "outside.png"), onePixelPNG(), 0o600); err != nil {
		return fmt.Errorf("the check's outside file: %w", err)
	}
	cwdPolicy := `<policymap><policy domain="coder" rights="none" pattern="` + magickCwdMarker + `"/></policymap>` + "\n"
	if err := os.WriteFile(filepath.Join(run, "policy.xml"), []byte(cwdPolicy), 0o600); err != nil {
		return fmt.Errorf("the check's working-directory policy: %w", err)
	}
	dir, env, err := MagickEnv(run)
	if err != nil {
		return err
	}
	magick := func(args ...string) (string, string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), magickCheckTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir, cmd.Env = dir, env
		cmd.WaitDelay = time.Second
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		err := cmd.Run()
		return out.String(), errOut.String(), err
	}
	said := func(stderr string, err error) string {
		if l := firstLine(stderr); l != "" {
			return l
		}
		if err != nil {
			return err.Error()
		}
		return "no answer"
	}

	listing, stderr, err := magick("-list", "policy")
	if err != nil {
		return fmt.Errorf("`-list policy` failed: %s", said(stderr, err))
	}
	ours := filepath.Join(dir, magickPolicyFolder, "policy.xml")
	if err := checkPolicyListing(listing, ours); err != nil {
		return err
	}
	// Two steps as filex's runs take them: a picture made and written in the
	// run's folder (the XC and PNG formats), and that picture read back and
	// its size printed (INFO). When one fails, the log says which step and
	// what refused it (whyRefused, whyNoSize), not only ImageMagick's words.
	policies := parsePolicyListing(listing)
	if _, stderr, err := magick("-size", "1x1", "xc:red", "check.png"); err != nil {
		return fmt.Errorf("ImageMagick could not write a picture in the run's own folder (%s): %s", dir, whyRefused(policies, ours, dir, said(stderr, err)))
	}
	out, stderr, err := magick("check.png", "-format", "%w", "info:")
	if err != nil {
		return fmt.Errorf("ImageMagick wrote a picture in the run's own folder (%s) but could not read it back and print its size: %s", dir, whyRefused(policies, ours, dir, said(stderr, err)))
	}
	if strings.TrimSpace(out) != "1" {
		return fmt.Errorf("ImageMagick wrote a picture in the run's own folder (%s) but printed its size as %q, not 1: %s", dir, strings.TrimSpace(firstLine(out)), whyNoSize(policies, said(stderr, nil)))
	}
	if _, _, err := magick(filepath.Join("..", "outside.png"), "-format", "%w", "info:"); err == nil {
		return errors.New("ImageMagick read a file outside the run's folder under filex's policy: its path rules do not hold")
	}
	// The run's folder by its path, then up (third review): the path rule
	// allows everything under the folder's path, so only the ".." rule stops
	// these. Not filepath.Join, which would clean the ".." away.
	up := dir + string(filepath.Separator) + ".." + string(filepath.Separator)
	if _, _, err := magick(up+"outside.png", "-format", "%w", "info:"); err == nil {
		return errors.New("ImageMagick read a file outside the run's folder, named by the folder's path and \"..\", under filex's policy: its path rules do not hold")
	}
	_, _, err = magick("-size", "1x1", "xc:red", up+"written.png")
	if _, statErr := os.Lstat(filepath.Join(base, "written.png")); err == nil || statErr == nil {
		return errors.New("ImageMagick wrote a file outside the run's folder, named by the folder's path and \"..\", under filex's policy: its path rules do not hold")
	}
	return nil
}

// listedPolicy is one rule of `-list policy`, under the file it came from.
type listedPolicy struct {
	file, domain, rights, pattern string
}

// parsePolicyListing reads ImageMagick's `-list policy`:
//
//	Path: /run/.magick/policy.xml
//	  Policy: Coder
//	    rights: None
//	    pattern: {MVG,MSL}
func parsePolicyListing(s string) []listedPolicy {
	var out []listedPolicy
	file := ""
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "Path:"):
			file = strings.TrimSpace(strings.TrimPrefix(l, "Path:"))
		case strings.HasPrefix(l, "Policy:"):
			out = append(out, listedPolicy{file: file, domain: strings.TrimSpace(strings.TrimPrefix(l, "Policy:"))})
		case len(out) > 0 && strings.HasPrefix(l, "rights:"):
			out[len(out)-1].rights = strings.TrimSpace(strings.TrimPrefix(l, "rights:"))
		case len(out) > 0 && strings.HasPrefix(l, "pattern:"):
			out[len(out)-1].pattern = strings.TrimSpace(strings.TrimPrefix(l, "pattern:"))
		}
	}
	return out
}

// checkPolicyListing: listing (`-list policy` of a run under filex's policy)
// shows ours, the policy file filex wrote, in force.
func checkPolicyListing(listing, ours string) error {
	if strings.Contains(listing, magickCwdMarker) {
		return errors.New("this ImageMagick reads policy.xml from its working directory (a build without installed configuration paths, such as a portable one): a policy.xml an app staged in its run folder would widen filex's")
	}
	policies := parsePolicyListing(listing)
	first, last := -1, -1
	for i, p := range policies {
		if samePolicyFile(p.file, ours) {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return errors.New("ImageMagick did not read filex's security policy (a build without configuration files, or one that does not read MAGICK_CONFIGURE_PATH)")
	}
	refuses := false
	for _, p := range policies[first : last+1] {
		if p.domain == "Coder" && p.rights == "None" && strings.Contains(p.pattern, "MSL") {
			refuses = true
		}
	}
	if !refuses {
		return errors.New("ImageMagick read filex's security policy but does not list its refusals (the MSL coder rule)")
	}
	return laterGrantsWiden(policies[first:], last+1-first)
}

// The rights of a rule, as `-list policy` prints them ("None ", "Read Write ").
const (
	rightRead = 1 << iota
	rightWrite
	rightExecute
	rightsAll = rightRead | rightWrite | rightExecute
)

func listedRights(s string) int {
	r := 0
	for _, f := range strings.Fields(s) {
		switch f {
		case "Read":
			r |= rightRead
		case "Write":
			r |= rightWrite
		case "Execute":
			r |= rightExecute
		}
	}
	return r
}

// magickRights is what rules give name in domain, the way ImageMagick
// decides (IsRightsAuthorizedByName): every right when no rule matches, else
// the rights of the LAST matching rule, by.
func magickRights(rules []listedPolicy, domain, name string) (rights int, by *listedPolicy) {
	rights = rightsAll
	for i := range rules {
		if rules[i].domain == domain && magickGlob(rules[i].pattern, name) {
			rights, by = listedRights(rules[i].rights), &rules[i]
		}
	}
	return rights, by
}

// laterGrantsWiden: rules is filex's policy (its first n rules) followed by
// every rule ImageMagick read after it. A later rule that grants a coder,
// delegate or path is an error only when it gives back a right filex's
// policy takes from a name - an MSL coder, a delegate (filex refuses all), a
// file outside the run's folder. One that grants only what filex leaves open
// is not: a hardened system policy that refuses every coder and then allows
// a few picture formats (the allow-list hardening guides give) narrows
// filex's and passes (third review; before, every later grant failed the
// check and such a system turned ImageMagick off for nothing). Module rules
// are not judged here: a module rule cannot give back a coder, delegate or
// path filex refuses. ImageMagick's own websafe policy passes this listing
// check, but it allows the modules of a few picture formats only (not XC,
// INFO or HEIC) and refuses standard output, so the check's run under it
// fails its first step and ImageMagick is not used, rightly: under it a
// HEIC thumbnail could be neither read nor handed back (measured on
// 7.1.2-35). whyRefused names the module rule in the log.
//
// The names tried are the samples of every coder, delegate and path rule
// (magickGlobSamples): filex's own refusals, and the names each later rule
// reaches. For each, the rights filex's rules give are compared with the
// rights all the rules give.
func laterGrantsWiden(rules []listedPolicy, n int) error {
	ours := rules[:n]
	for _, domain := range []string{"Coder", "Delegate", "Path"} {
		var names []string
		seen := map[string]bool{}
		for i, r := range rules {
			if r.domain != domain {
				continue
			}
			samples, complete := magickGlobSamples(r.pattern)
			if !complete && i >= n && listedRights(r.rights) != 0 {
				return fmt.Errorf("%s grants the %s rule %q (%s) after filex's security policy, a pattern too wide to judge: the last matching rule wins", r.file, strings.ToLower(domain), r.pattern, r.rights)
			}
			for _, s := range samples {
				if !seen[s] {
					seen[s] = true
					names = append(names, s)
				}
			}
		}
		for _, name := range names {
			before, _ := magickRights(ours, domain, name)
			after, by := magickRights(rules, domain, name)
			if after&^before != 0 && by != nil {
				return fmt.Errorf("%s grants the %s rule %q (%s) after filex's security policy, which gives %q back what filex refuses: the last matching rule wins", by.file, strings.ToLower(domain), by.pattern, by.rights, name)
			}
		}
	}
	return nil
}

// whyRefused explains a step of the check that failed in the run's own
// folder (follow-up of #387's third review: under ImageMagick's websafe
// policy the log blamed the run's folder, when what was refused was a
// module the check uses). said is ImageMagick's first line; policies are
// the rules it listed. Measured on 7.1.2-35:
//   - "no decode delegate for this image format `xc:red'": a module or coder
//     rule refuses the format (websafe allows the modules of a few picture
//     formats only, XC not among them), or this ImageMagick lacks it;
//   - "... by the security policy `-'": standard output, which thumbnails
//     come back through ("png:-"; a bare "info:" is not matched by it);
//   - "... by the security policy `HEIC'": the module or coder rule;
//   - "... by the security policy `check.png'": a folder on the run folder's
//     path that filex's own rules refuse (named like a Windows device,
//     "con.d", "nul.x", or "..."; ImageMagick 7.1.2 matches the rules
//     against the folder a name resolves to as well, so every file in it is
//     refused), else the path rule of a later policy refusing the file.
//
// Anything else is ImageMagick's own message.
func whyRefused(policies []listedPolicy, ours, dir, said string) string {
	if format, ok := missingFormat(said); ok {
		if why := formatRefusal(policies, format); why != "" {
			return why + " (" + said + ")"
		}
		return said
	}
	name, ok := refusedName(said)
	if !ok {
		return said
	}
	switch {
	case name == "-" || name == "":
		if rights, by := magickRights(policies, "Path", "-"); by != nil && rights&rightWrite == 0 {
			return fmt.Sprintf("%s refuses standard output (path rule %q), through which ImageMagick hands back every thumbnail (%s)", by.file, by.pattern, said)
		}
		return "the policy refuses standard output, through which ImageMagick hands back every thumbnail (" + said + ")"
	case isFormatName(name):
		if why := formatRefusal(policies, name); why != "" {
			return why + " (" + said + ")"
		}
		return said
	}
	if part, rule := refusedFolderPart(policies, ours, dir); part != "" {
		return fmt.Sprintf("the folder %q on the run folder's path matches filex's path rule %q, which refuses Windows' device names and \"..\" as a part of a name: ImageMagick also matches the folder a file is in, so it refuses every file there. Give filex a temporary folder (TMPDIR; TMP or TEMP on Windows) with no such folder on its path (%s)", part, rule, said)
	}
	rw := rightRead | rightWrite
	folder := filepath.ToSlash(dir)
	if rights, by := magickPathRights(policies, name, folder+"/"+path.Base(filepath.ToSlash(name))); by != nil && rights&rw != rw && !samePolicyFile(by.file, ours) {
		return fmt.Sprintf("%s refuses the run's own files (path rule %q, %s) (%s)", by.file, by.pattern, strings.TrimSpace(by.rights), said)
	}
	return said
}

// whyNoSize explains the check's read step printing no size. Measured on
// 7.1.2-35: with the INFO module refused (ImageMagick's websafe policy),
// ImageMagick prints nothing, says nothing and exits 0.
func whyNoSize(policies []listedPolicy, said string) string {
	if why := formatRefusal(policies, "INFO"); why != "" {
		return why + "; ImageMagick then prints nothing and says nothing"
	}
	return said
}

// formatRefusal: the module or coder rule that takes a right from format
// (XC, PNG, INFO), as "<file> refuses the XC module (module rule "*",
// None)", or "" when none does.
func formatRefusal(policies []listedPolicy, format string) string {
	rw := rightRead | rightWrite
	for _, domain := range []string{"Module", "Coder"} {
		if rights, by := magickRights(policies, domain, format); by != nil && rights&rw != rw {
			d := strings.ToLower(domain)
			return fmt.Sprintf("%s refuses the %s %s (%s rule %q, %s), which filex's runs need", by.file, format, d, d, by.pattern, strings.TrimSpace(by.rights))
		}
	}
	return ""
}

// missingFormat is the format of "no decode delegate for this image format
// `xc:red'" (XC) or "no encode delegate for this image format `PNG'":
// ImageMagick's words when a module rule keeps the format's module from
// loading, as when the format is not there at all.
func missingFormat(said string) (string, bool) {
	for _, mark := range []string{"no decode delegate for this image format `", "no encode delegate for this image format `"} {
		i := strings.Index(said, mark)
		if i < 0 {
			continue
		}
		rest := said[i+len(mark):]
		j := strings.IndexByte(rest, '\'')
		if j < 0 {
			return "", false
		}
		f := rest[:j]
		if k := strings.IndexByte(f, ':'); k > 0 {
			f = f[:k]
		} else if e := path.Ext(f); e != "" {
			f = e[1:]
		}
		return strings.ToUpper(f), f != ""
	}
	return "", false
}

// refusedName is the name an ImageMagick refusal quotes: "attempt to perform
// an operation not authorized by the security policy `XC'" (7.1.2; "not
// allowed" in 7.1.1).
func refusedName(said string) (string, bool) {
	const mark = "by the security policy `"
	i := strings.Index(said, mark)
	if i < 0 {
		return "", false
	}
	rest := said[i+len(mark):]
	j := strings.IndexByte(rest, '\'')
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

// isFormatName: a module or coder's name as ImageMagick quotes it ("XC",
// "PNG", "INFO"), never a file's.
func isFormatName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// refusedFolderPart: a folder on dir's path that one of filex's own path
// rules refuses as a part of a name ("/con.d/", "/nul.x/", "/.../"), and
// that rule. Each part is tried with more of the path after it, as the
// folder of a file in the run's folder is.
func refusedFolderPart(policies []listedPolicy, ours, dir string) (part, rule string) {
	d := filepath.ToSlash(dir)
	d = strings.TrimPrefix(d, filepath.ToSlash(filepath.VolumeName(dir)))
	for _, p := range strings.Split(d, "/") {
		if p == "" {
			continue
		}
		for _, r := range policies {
			if r.domain == "Path" && samePolicyFile(r.file, ours) && listedRights(r.rights) == 0 &&
				strings.HasPrefix(r.pattern, "*") && magickGlob(r.pattern, "/"+p+"/x") && !magickGlob(r.pattern, "/x/x") {
				return p, r.pattern
			}
		}
	}
	return "", ""
}

// magickPathRights is magickRights for a file, matched as ImageMagick 7.1.2
// does: a rule applies when it matches any of names (the name given, and
// the name in the folder it resolves to).
func magickPathRights(rules []listedPolicy, names ...string) (rights int, by *listedPolicy) {
	rights = rightsAll
	for i := range rules {
		if rules[i].domain != "Path" {
			continue
		}
		for _, n := range names {
			if magickGlob(rules[i].pattern, n) {
				rights, by = listedRights(rules[i].rights), &rules[i]
				break
			}
		}
	}
	return rights, by
}

// samePolicyFile: ImageMagick lists a policy file by the folder it was given
// and its own separator.
func samePolicyFile(a, b string) bool {
	a, b = strings.ReplaceAll(a, `\`, "/"), strings.ReplaceAll(b, `\`, "/")
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// onePixelPNG is the file the check puts beside its run folder.
func onePixelPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{B: 255, A: 255})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}
