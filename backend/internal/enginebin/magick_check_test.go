package enginebin

import (
	"strings"
	"testing"
)

// The check at start (magick_check.go), task #387 second review: ImageMagick
// is used only when `-list policy` of a run shows filex's policy in force.

const listedOurs = "/tmp/filex-magick-check-1/run/.magick/policy.xml"

// listingOurs is `-list policy` of a run under filex's policy on the 0.62.1
// image (ImageMagick 7.1.2-35), shortened: ours first, then the system's
// policy.xml (which restricts nothing) and the built-in entry. ImageMagick
// ends every rights line with a space; the cases written as quoted strings
// keep it.
const listingOurs = `
Path: ` + listedOurs + `
  Policy: Resource
    name: time
    value: 900
  Policy: Delegate
    rights: None
    pattern: *
  Policy: Path
    rights: Read Write
    pattern: *
  Policy: Path
    rights: None
    pattern: */*
  Policy: Path
    rights: Read Write
    pattern: /tmp/filex-magick-check-1/run/*
  Policy: Coder
    rights: None
    pattern: {MVG,MSL,MSVG,TEXT,EPHEMERAL,INLINE,URL,HTTP,HTTPS,FTP,FILE,VID,X,SCREENSHOT,CLIPBOARD}
  Policy: Coder
    rights: Write
    pattern: {PDF,PDFA}
`

const listingSystem = `
Path: /etc/ImageMagick-7/policy.xml
  Policy: Undefined
    rights: None
`

const listingBuiltIn = `
Path: [built-in]
  Policy: Undefined
    rights: None
`

func TestCheckPolicyListing(t *testing.T) {
	for _, c := range []struct {
		name    string
		listing string
		ours    string
		want    string // "" = holds; else a part of the reason
	}{
		{"filex's policy, then the system's open one (measured)", listingOurs + listingSystem + listingBuiltIn, listedOurs, ""},
		{"Windows spells it with backslashes", strings.ReplaceAll(listingOurs, "/tmp/filex-magick-check-1/run/.magick/policy.xml", `C:\Temp\run\.magick\policy.xml`), `C:\Temp\run\.magick\policy.xml`, ""},
		{"a later policy that only refuses more", listingOurs + `
Path: /etc/ImageMagick-6/policy.xml
  Policy: Resource
    name: memory
    value: 256MiB
  Policy: Coder
    rights: None
    pattern: PS
  Policy: Path
    rights: None
    pattern: @*
  Policy: Module
    rights: Read Write
    pattern: {PNG,JPEG}
`, listedOurs, ""},
		{"a grant before filex's (filex's later rules decide)", `
Path: /home/x/.config/ImageMagick/policy.xml
  Policy: Coder
    rights: Read Write
    pattern: MSL
` + listingOurs, listedOurs, ""},

		{"no policy read (measured: MAGICK_CONFIGURE_PATH not read)", listingSystem + listingBuiltIn, listedOurs, "did not read filex's security policy"},
		{"a zero-configuration build", "\nPath: [zero-configuration]\n  Policy: Resource\n    name: memory\n    value: 2GiB\n", listedOurs, "did not read filex's security policy"},
		{"nothing listed", "", listedOurs, "did not read filex's security policy"},
		{"a later grant (measured: a system policy granting MSL let MSL run)", listingOurs + `
Path: /etc/ImageMagick-7/policy.xml
  Policy: Undefined
    rights: None
  Policy: Coder
    rights: Read Write
    pattern: MSL
` + listingBuiltIn, listedOurs, "/etc/ImageMagick-7/policy.xml grants the coder rule \"MSL\""},
		{"a later delegate grant", listingOurs + "\nPath: /etc/ImageMagick-7/policy.xml\n  Policy: Delegate\n    rights: Execute \n    pattern: gs\n", listedOurs, "delegate rule"},
		{"a later path grant", listingOurs + "\nPath: /etc/ImageMagick-7/policy.xml\n  Policy: Path\n    rights: Read \n    pattern: /etc/*\n", listedOurs, "path rule"},
		{"a policy.xml read from the working directory", listingOurs + "\nPath: policy.xml\n  Policy: Coder\n    rights: None \n    pattern: " + magickCwdMarker + "\n", listedOurs, "working directory"},
		{"filex's file read but without its refusals", "\nPath: " + listedOurs + "\n  Policy: Resource\n    name: time\n    value: 900\n", listedOurs, "does not list its refusals"},
		{"another run's policy", listingOurs, "/tmp/filex-magick-check-2/run/.magick/policy.xml", "did not read filex's security policy"},
	} {
		err := checkPolicyListing(c.listing, c.ours)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && err == nil:
			t.Errorf("%s: held, want a refusal (%s)", c.name, c.want)
		case c.want != "" && !strings.Contains(err.Error(), c.want):
			t.Errorf("%s: %v, want it to say %q", c.name, err, c.want)
		}
	}
}

func TestParsePolicyListing(t *testing.T) {
	got := parsePolicyListing(listingOurs + listingSystem)
	if len(got) != 8 {
		t.Fatalf("%d rules, want 8: %+v", len(got), got)
	}
	if p := got[5]; p.file != listedOurs || p.domain != "Coder" || p.rights != "None" || !strings.Contains(p.pattern, "MSL") {
		t.Errorf("rule 6 = %+v", p)
	}
	if p := got[7]; p.file != "/etc/ImageMagick-7/policy.xml" || p.domain != "Undefined" {
		t.Errorf("rule 8 = %+v", p)
	}
}

// listingOf is `-list policy` for policy read from file, as ImageMagick
// prints it: domains and rights by name, each rights line ending in a space,
// patterns as its policy reader hands them on.
func listingOf(t *testing.T, file string, policy []byte) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("\nPath: " + file + "\n")
	for _, r := range policyRulesOf(t, policy) {
		b.WriteString("  Policy: " + strings.ToUpper(r.Domain[:1]) + r.Domain[1:] + "\n")
		if r.Name != "" {
			b.WriteString("    name: " + r.Name + "\n")
		}
		if r.Value != "" {
			b.WriteString("    value: " + r.Value + "\n")
		}
		if r.Rights != "" {
			rights := ""
			for _, g := range strings.Split(strings.ReplaceAll(r.Rights, " ", ""), "|") {
				rights += strings.ToUpper(g[:1]) + g[1:] + " "
			}
			b.WriteString("    rights: " + rights + "\n")
		}
		if r.Pattern != "" {
			b.WriteString("    pattern: " + r.Pattern + "\n")
		}
	}
	return b.String()
}

// listingWebsafe is ImageMagick 7.1.2-35's own config/policy-websafe.xml as
// a system policy, listed after filex's: its refusals and its module rules.
// Module rules are not judged by the listing check; under this policy the
// check's run fails its first step instead (the XC module refused; INFO and
// standard output are refused too), and whyRefused names it.
const listingWebsafe = `
Path: /etc/ImageMagick-7/policy.xml
  Policy: Resource
    name: time
    value: 30
  Policy: Path
    rights: None 
    pattern: -
  Policy: Path
    rights: None 
    pattern: @*
  Policy: Path
    rights: None 
    pattern: [Ff][Dd\]:*
  Policy: Path
    rights: None 
    pattern: /etc/*
  Policy: Path
    rights: None 
    pattern: |*
  Policy: Delegate
    rights: None 
    pattern: *
  Policy: Filter
    rights: None 
    pattern: *
  Policy: Module
    rights: None 
    pattern: *
  Policy: Module
    rights: Read Write 
    pattern: {BMP,GIF,JPEG,PNG,TIFF,WEBP}
`

// listingCoderAllowList is the hardening many guides give: refuse every
// coder, then allow a few picture formats.
const listingCoderAllowList = `
Path: /etc/ImageMagick-7/policy.xml
  Policy: Coder
    rights: None 
    pattern: *
  Policy: Coder
    rights: Read Write 
    pattern: {GIF,JPEG,PNG,WEBP}
`

// Third review of #387: a rule read after filex's fails the check only when
// it gives back a right filex's policy takes from a name; the whole policy,
// as ImageMagick lists it, is judged.
func TestCheckPolicyListing_LaterGrantsAreJudgedByWhatTheyGiveBack(t *testing.T) {
	const file = "/tmp/filex-magick-check-1/run/.magick/policy.xml"
	ours := listingOf(t, file, magickPolicy("/tmp/filex-magick-check-1/run", false))
	later := func(domain, rights, pattern string) string {
		return "\nPath: /etc/ImageMagick-7/policy.xml\n  Policy: " + domain + "\n    rights: " + rights + " \n    pattern: " + pattern + "\n"
	}
	for _, c := range []struct {
		name  string
		after string
		want  string // "" = holds; else a part of the reason
	}{
		{"nothing after it", "", ""},
		{"the system's open policy and the built-in entry", listingSystem + listingBuiltIn, ""},
		{"ImageMagick's websafe policy", listingWebsafe + listingBuiltIn, ""},
		{"a coder allow-list (refuse all, allow a few picture formats)", listingCoderAllowList, ""},
		{"a coder allow-list alone", later("Coder", "Read Write", "{GIF,JPEG,PNG,WEBP}"), ""},
		{"a grant of a format filex leaves open", later("Coder", "Read", "HEIC"), ""},
		{"a grant to write PDF, which filex allows", later("Coder", "Write", "PDF"), ""},
		{"a path grant of a bare name", later("Path", "Read", "logo.png"), ""},
		{"a later refusal", later("Path", "None", "*"), ""},

		{"a coder allow-list holding MSL", later("Coder", "Read Write", "{GIF,PNG,MSL}"), `coder rule "{GIF,PNG,MSL}"`},
		{"the allow-list, then reading PDF (Ghostscript) again", listingCoderAllowList + later("Coder", "Read Write", "PDF"), `"PDF"`},
		{"every coder granted", later("Coder", "Read Write", "*"), "coder rule"},
		{"a coder granted by a class", later("Coder", "Read", "[MT][SE][LX]*"), "coder rule"},
		{"a delegate granted", later("Delegate", "Execute", "gs"), "delegate rule"},
		{"every delegate granted", later("Delegate", "Execute", "*"), "delegate rule"},
		{"a folder granted", later("Path", "Read", "/srv/filex/*"), "path rule"},
		{"every path granted", later("Path", "Read Write", "*"), "path rule"},
		{"pictures anywhere", later("Path", "Read", "*.png"), "path rule"},
		{"descriptors granted", later("Path", "Read Write", "FD:*"), "path rule"},
		{"one descriptor granted", later("Path", "Write", "fd:1"), `"fd:1"`},
		{"a device name granted", later("Path", "Write", "NUL"), `"NUL"`},
		{"up from the run's folder granted", later("Path", "Write", "/tmp/filex-magick-check-1/run/../*"), "path rule"},
		{"a grant too wide to judge", later("Path", "Read", strings.Repeat("[abcdefgh]", 6)), "too wide to judge"},
	} {
		err := checkPolicyListing(ours+c.after, file)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && err == nil:
			t.Errorf("%s: held, want a refusal (%s)", c.name, c.want)
		case c.want != "" && !strings.Contains(err.Error(), c.want):
			t.Errorf("%s: %v, want it to say %q", c.name, err, c.want)
		}
	}
}

// Follow-up of #387's third review: a step of the check that fails in the
// run's own folder is logged with what refused it, not as "could not read
// the run's file". The refusals are ImageMagick's words, measured on
// 7.1.2-35 (and the "not allowed" spelling of 7.1.1).
func TestWhyRefused_NamesTheStepsRefusal(t *testing.T) {
	const folder = "/tmp/filex-magick-check-1/run"
	const file = folder + "/.magick/policy.xml"
	refusal := func(name string) string {
		return "magick: attempt to perform an operation not authorized by the security policy `" + name + "' @ error/blob.c/OpenBlob/3418."
	}
	ours := listingOf(t, file, magickPolicy(folder, false))
	for _, c := range []struct {
		name, folder, after, said string
		want                      []string // each must be in the explanation; nil = said unchanged
	}{
		// The check's first step under websafe: its module rules keep XC from
		// loading, and ImageMagick says only that it has no such format.
		{"websafe: the XC module", folder, listingWebsafe, "magick: no decode delegate for this image format `xc:red' @ error/constitute.c/ReadImageInternal/739.",
			[]string{"/etc/ImageMagick-7/policy.xml refuses the XC module", `module rule "*"`}},
		{"websafe: a thumbnail to standard output", folder, listingWebsafe, refusal("-"),
			[]string{"/etc/ImageMagick-7/policy.xml refuses standard output", `path rule "-"`}},
		{"websafe: the HEIC module", folder, listingWebsafe, "magick: attempt to perform an operation not authorized by the security policy `HEIC' @ error/module.c/OpenModule/1273.",
			[]string{"refuses the HEIC module"}},
		{"a refused module, as 7.1.1 words a refusal", folder, listingWebsafe, "magick: attempt to perform an operation not allowed by the security policy `INFO' @ error/module.c/OpenModule/1273.",
			[]string{"refuses the INFO module"}},
		{"a module refused for writing", folder, "\nPath: /etc/ImageMagick-7/policy.xml\n  Policy: Module\n    rights: None \n    pattern: {PNG,JPEG}\n", "magick: no encode delegate for this image format `PNG' @ error/constitute.c/WriteImage/1336.",
			[]string{"refuses the PNG module", `module rule "{PNG,JPEG}"`}},
		{"a format this ImageMagick lacks", folder, "", "magick: no decode delegate for this image format `xc:red' @ error/constitute.c/ReadImageInternal/739.", nil},
		{"a coder allow-list without XC", folder, listingCoderAllowList, refusal("XC"),
			[]string{"refuses the XC coder", `coder rule "*"`}},
		{"a later policy refusing the temporary folder", folder, "\nPath: /etc/ImageMagick-7/policy.xml\n  Policy: Path\n    rights: None \n    pattern: /tmp/*\n", refusal("check.png"),
			[]string{"/etc/ImageMagick-7/policy.xml refuses the run's own files", `path rule "/tmp/*"`}},
		{"a server folder named like a device", "/srv/con.d/run-1", "", refusal("check.png"),
			[]string{`the folder "con.d"`, `[cC][oO][nN][.: ]*`, "TMPDIR"}},
		{"a server folder named like NUL", "/srv/x/nul.x/run-1", "", refusal("check.png"),
			[]string{`the folder "nul.x"`}},
		{"a server folder named ...", "/srv/.../run-1", "", refusal("check.png"),
			[]string{`the folder "..."`}},
		{"a server folder named CONIN$.d", "/srv/CONIN$.d/run-1", "", refusal("check.png"),
			[]string{`the folder "CONIN$.d"`}},
		{"no refusal quoted", folder, "", "magick: unable to open image `check.png': No such file or directory", nil},
		{"a refusal nothing listed explains", folder, "", refusal("check.png"), nil},
	} {
		listing := ours
		if c.folder != folder {
			listing = listingOf(t, c.folder+"/.magick/policy.xml", magickPolicy(c.folder, false))
		}
		got := whyRefused(parsePolicyListing(listing+c.after), c.folder+"/.magick/policy.xml", c.folder, c.said)
		if c.want == nil {
			if got != c.said {
				t.Errorf("%s: %q, want ImageMagick's own words", c.name, got)
			}
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q, want it to say %q", c.name, got, w)
			}
		}
		if !strings.Contains(got, c.said) {
			t.Errorf("%s: %q leaves out ImageMagick's own words", c.name, got)
		}
	}
	// Server folders whose names only look like these are not blamed
	// (measured on 7.1.2-35: a run under a folder named "CON" wrote its
	// files; under "con.d", "nul.x", "aux.dir", "com1.x" and "..." none).
	for _, f := range []string{"/srv/con/run-1", "/srv/CON/run-1", "/srv/a..b/run-1", "/srv/..x/run-1", "/srv/console/run-1", "/srv/null.d/run-1"} {
		pol := parsePolicyListing(listingOf(t, f+"/.magick/policy.xml", magickPolicy(f, false)))
		if part, rule := refusedFolderPart(pol, f+"/.magick/policy.xml", f); part != "" {
			t.Errorf("%s: blamed %q (%s)", f, part, rule)
		}
	}
	for _, f := range []string{"/srv/aux.dir/run-1", "/srv/com1.x/run-1"} {
		pol := parsePolicyListing(listingOf(t, f+"/.magick/policy.xml", magickPolicy(f, false)))
		if part, _ := refusedFolderPart(pol, f+"/.magick/policy.xml", f); part != strings.Split(f, "/")[2] {
			t.Errorf("%s: blamed %q", f, part)
		}
	}

	// The read step under websafe: the INFO module refused, ImageMagick
	// prints nothing, says nothing and exits 0 (measured on 7.1.2-35).
	got := whyNoSize(parsePolicyListing(ours+listingWebsafe), "no answer")
	for _, w := range []string{"/etc/ImageMagick-7/policy.xml refuses the INFO module", "prints nothing"} {
		if !strings.Contains(got, w) {
			t.Errorf("no size under websafe: %q, want it to say %q", got, w)
		}
	}
	if got := whyNoSize(parsePolicyListing(ours), "no answer"); got != "no answer" {
		t.Errorf("no size with nothing refusing INFO: %q", got)
	}
}
