package enginebin

import (
	"errors"
	"path/filepath"
	"testing"
)

// fakeHost is a PATH, a set of version banners and the answer of the
// policy check (magickPolicyCheck) per binary.
type fakeHost struct {
	path      map[string]string // binary name → resolved path
	banners   map[string]string // resolved path → `-version` output
	policyErr map[string]error  // resolved path → the policy check's answer (nil: holds)
	ran       []string          // paths whose banner was asked for
	checked   []string          // paths whose policy was checked
}

func (h *fakeHost) prober(systemRoot string) prober {
	return prober{
		lookPath: func(name string) (string, error) {
			if p, ok := h.path[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		banner: func(bin string) []byte {
			h.ran = append(h.ran, bin)
			return []byte(h.banners[bin])
		},
		policy: func(bin string) error {
			h.checked = append(h.checked, bin)
			return h.policyErr[bin]
		},
		systemRoot: systemRoot,
	}
}

const imBanner = "Version: ImageMagick 7.1.1-38 Q16-HDRI x64 https://imagemagick.org"

// The release-candidate sweep, 2026-09-21: on Windows `convert` is
// C:\Windows\System32\convert.exe, the FAT→NTFS disk converter. It must
// never count as ImageMagick — and it must not even be RUN to find out.
func TestTheWindowsDiskToolIsNeverImageMagick(t *testing.T) {
	for _, path := range []string{
		`C:\Windows\System32\convert.exe`,
		`c:\windows\system32\CONVERT.EXE`,
		`C:/Windows/System32/convert.exe`,
		`D:\Win\SysWOW64\convert.exe`,
	} {
		h := &fakeHost{
			path: map[string]string{"convert": path},
			// even a banner that claims to be ImageMagick does not rescue it
			banners: map[string]string{path: imBanner},
		}
		s := h.prober(`D:\Win`).probe()
		if s.Has(ImageMagick) {
			t.Errorf("%s was taken for ImageMagick", path)
		}
		if len(h.ran) != 0 || len(h.checked) != 0 {
			t.Errorf("%s was run to ask its version or its policy; a system disk tool is refused by where it lives", path)
		}
	}
}

// ImageMagick 7's `magick` is preferred to the legacy `convert` — even when
// the `convert` beside it is a genuine ImageMagick 6 that would also pass.
func TestMagickIsProbedFirst(t *testing.T) {
	h := &fakeHost{
		path: map[string]string{
			"magick":  `C:\Program Files\ImageMagick-7\magick.exe`,
			"convert": `C:\Program Files\ImageMagick-6\convert.exe`,
		},
		banners: map[string]string{
			`C:\Program Files\ImageMagick-7\magick.exe`:  imBanner,
			`C:\Program Files\ImageMagick-6\convert.exe`: "Version: ImageMagick 6.9.13-10 Q16 x64",
		},
	}
	s := h.prober(`C:\Windows`).probe()
	if got := s.Path(ImageMagick); got != `C:\Program Files\ImageMagick-7\magick.exe` {
		t.Fatalf("ImageMagick resolved to %q, want magick.exe", got)
	}
}

// A `convert` elsewhere that is not ImageMagick (its banner says so) is not
// the engine either; a genuine ImageMagick 6 `convert` is.
func TestConvertCountsOnlyWhenItSaysImageMagick(t *testing.T) {
	h := &fakeHost{
		path:    map[string]string{"convert": "/usr/local/bin/convert"},
		banners: map[string]string{"/usr/local/bin/convert": "convert: some other tool 1.0"},
	}
	if h.prober("").probe().Has(ImageMagick) {
		t.Fatal("a convert that does not say ImageMagick was accepted")
	}
	h.banners["/usr/local/bin/convert"] = "Version: ImageMagick 6.9.11-60 Q16 x86_64"
	if !h.prober("").probe().Has(ImageMagick) {
		t.Fatal("a genuine ImageMagick 6 convert was refused")
	}
}

// Task #387, second review: an ImageMagick under which filex's security
// policy does not hold (a zero-configuration build, a later policy that
// grants what filex's refuses, one that reads policy.xml from its working
// directory, path rules it does not apply) is not used at all: no thumbnail,
// no engine_run, the capability says no. Fail-closed: a prober with no
// policy check takes no ImageMagick either.
func TestImageMagickWhosePolicyDoesNotHoldIsNotUsed(t *testing.T) {
	const bin = "/usr/bin/magick"
	h := &fakeHost{
		path:      map[string]string{"magick": bin},
		banners:   map[string]string{bin: imBanner},
		policyErr: map[string]error{bin: errors.New("ImageMagick did not read filex's security policy")},
	}
	if h.prober("").probe().Has(ImageMagick) {
		t.Fatal("an ImageMagick whose policy does not hold was taken")
	}
	if len(h.checked) != 1 || h.checked[0] != bin {
		t.Fatalf("policy checked for %v, want %s", h.checked, bin)
	}

	h.policyErr = nil
	if !h.prober("").probe().Has(ImageMagick) {
		t.Fatal("an ImageMagick whose policy holds was refused")
	}

	p := h.prober("")
	p.policy = nil
	if p.probe().Has(ImageMagick) {
		t.Fatal("ImageMagick was taken without its policy being checked")
	}
}

// A binary that does not say ImageMagick is not asked about the policy:
// the check runs ImageMagick's own arguments.
func TestThePolicyIsCheckedOnlyOnImageMagick(t *testing.T) {
	h := &fakeHost{
		path:    map[string]string{"convert": "/usr/local/bin/convert", "ffmpeg": "/usr/bin/ffmpeg"},
		banners: map[string]string{"/usr/local/bin/convert": "convert: some other tool 1.0"},
	}
	h.prober("").probe()
	if len(h.checked) != 0 {
		t.Fatalf("the policy check ran %v", h.checked)
	}
}

// The other engines have no namesake to guard against; they are taken as
// found, without running anything.
func TestOtherEnginesAreTakenAsFound(t *testing.T) {
	h := &fakeHost{path: map[string]string{
		"ffmpeg": "/usr/bin/ffmpeg", "soffice": "/usr/bin/soffice", "gs": "/usr/bin/gs",
		"pdftoppm": "/usr/bin/pdftoppm", "rsvg-convert": "/usr/bin/rsvg-convert",
	}}
	s := h.prober("").probe()
	for _, e := range []string{FFmpeg, Ghostscript, Poppler, RSVG} {
		if !s.Has(e) {
			t.Errorf("%s not found", e)
		}
	}
	if s.Has(ImageMagick) {
		t.Error("no ImageMagick on this PATH")
	}
	if len(h.ran) != 0 || len(h.checked) != 0 {
		t.Errorf("nothing needed running: %v %v", h.ran, h.checked)
	}
	if got := s.Missing([]string{FFmpeg, ImageMagick}); len(got) != 1 || got[0] != ImageMagick {
		t.Errorf("missing %v", got)
	}
}

// Probe is ONE answer for the process; SetForTest swaps it and puts it back.
func TestProbeIsOneAnswer(t *testing.T) {
	restore := SetForTest(map[string]string{FFmpeg: "/x/ffmpeg"})
	if !Probe().Has(FFmpeg) || Probe().Has(ImageMagick) {
		t.Fatalf("the answer set for the test is not the one read: %v", Probe().Available())
	}
	if Probe() != Probe() {
		t.Fatal("two reads, two answers")
	}
	restore()
}

func TestDisplayNames(t *testing.T) {
	for id, want := range map[string]string{ImageMagick: "ImageMagick", FFmpeg: "FFmpeg", RSVG: "librsvg", "unknown": "unknown"} {
		if got := DisplayName(id); got != want {
			t.Errorf("%s → %q, want %q", id, got, want)
		}
	}
}

// 0.50: the office engine is the connected OnlyOffice Document Server, so a
// LibreOffice on PATH is not an engine any more - not under its own name, and
// not under the office engine's. Red before 0.50: soffice was probed and
// Has(LibreOffice) answered true.
func TestSofficeIsNeverAnEngine(t *testing.T) {
	h := &fakeHost{path: map[string]string{"soffice": "/usr/bin/soffice", "libreoffice": "/usr/bin/libreoffice"}}
	s := h.prober("").probe()
	for _, e := range []string{LibreOffice, Office} {
		if s.Has(e) {
			t.Errorf("%s counted as installed because soffice is on PATH", e)
		}
	}
	if _, ok := s.Available()[LibreOffice]; ok {
		t.Error("the binary probe still answers for libreoffice")
	}
}

// libreoffice is an alias of the office engine: known (an old manifest still
// installs), read as ONLYOFFICE, and never listed as an engine of its own.
func TestLibreOfficeIsAnAliasOfTheOfficeEngine(t *testing.T) {
	if Canonical(LibreOffice) != Office || Canonical(Office) != Office || Canonical(FFmpeg) != FFmpeg {
		t.Fatalf("Canonical: libreoffice=%q office=%q ffmpeg=%q", Canonical(LibreOffice), Canonical(Office), Canonical(FFmpeg))
	}
	for _, id := range []string{LibreOffice, Office, FFmpeg, ImageMagick, Ghostscript, Poppler, RSVG} {
		if !Known(id) {
			t.Errorf("%s is not known", id)
		}
	}
	if Known("soffice") || Known("unknown") {
		t.Error("an unknown engine is known")
	}
	if got := DisplayName(LibreOffice); got != "ONLYOFFICE" {
		t.Errorf("libreoffice reads as %q, want ONLYOFFICE", got)
	}
	if got := DisplayName(Office); got != "ONLYOFFICE" {
		t.Errorf("office reads as %q, want ONLYOFFICE", got)
	}
	names := Names()
	var office, lo bool
	for _, n := range names {
		office = office || n == Office
		lo = lo || n == LibreOffice
	}
	if !office || lo {
		t.Errorf("Names() = %v: want office listed and libreoffice not", names)
	}
	if a := AliasesOf(Office); len(a) != 1 || a[0] != LibreOffice {
		t.Errorf("AliasesOf(office) = %v", a)
	}
}

// ffprobe is found beside the ffmpeg that was found (the same package
// installs both), then on PATH; it is never an engine of its own.
func TestFFprobeIsFoundBesideFFmpeg(t *testing.T) {
	h := &fakeHost{path: map[string]string{"ffmpeg": "/opt/ff/bin/ffmpeg", "ffprobe": "/usr/bin/ffprobe"}}
	p := h.prober("")
	beside := filepath.Join(filepath.Dir("/opt/ff/bin/ffmpeg"), ffprobeName())
	p.isFile = func(path string) bool { return path == beside }
	if got := p.probe().Path(FFprobe); got != beside {
		t.Errorf("beside ffmpeg: %q", got)
	}
	p.isFile = func(string) bool { return false }
	if got := p.probe().Path(FFprobe); got != "/usr/bin/ffprobe" {
		t.Errorf("on PATH: %q", got)
	}
	none := (&fakeHost{path: map[string]string{"ffprobe": "/usr/bin/ffprobe"}}).prober("")
	none.isFile = func(string) bool { return true }
	if got := none.probe().Path(FFprobe); got != "" {
		t.Errorf("without ffmpeg there is no media probe: %q", got)
	}
	s := p.probe()
	if Known(FFprobe) || s.Available()[FFprobe] {
		t.Error("ffprobe is not an engine")
	}
}
