package handlers

import (
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

// TestTotpStep: only the RFC 6238 code of the current step and the one beside
// it on each side passes, and the step is the one the code belongs to.
func TestTotpStep(t *testing.T) {
	const secret = "JBSWY3DPEHPK3PXP"
	at := time.Unix(1_800_000_010, 0)
	now := at.Unix() / totpPeriod
	code := func(off int64) string {
		c, err := totp.GenerateCode(secret, at.Add(time.Duration(off*totpPeriod)*time.Second))
		if err != nil {
			t.Fatalf("GenerateCode: %v", err)
		}
		return c
	}
	wrong := "0" + code(0)[1:]
	if code(0)[0] == '0' {
		wrong = "1" + code(0)[1:]
	}
	cases := []struct {
		name, secret, code string
		step               int64
		want               bool
	}{
		{"this step", secret, code(0), now, true},
		{"with spaces around it", secret, " " + code(0) + " ", now, true},
		{"the next one", secret, code(1), now + 1, true},
		{"the one before", secret, code(-1), now - 1, true},
		{"two ahead", secret, code(2), 0, false},
		{"two behind", secret, code(-2), 0, false},
		{"wrong 6-digit code", secret, wrong, 0, false},
		{"too short", secret, "12345", 0, false},
		{"non-numeric", secret, "abcdef", 0, false},
		{"empty code", secret, "", 0, false},
		{"empty secret", "", code(0), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			step, ok := totpStep(tc.secret, tc.code, at)
			if ok != tc.want || step != tc.step {
				t.Fatalf("totpStep = %d, %v; want %d, %v", step, ok, tc.step, tc.want)
			}
		})
	}
}

// TestRenderQRSVG checks we emit a real QR (vector path) and not the old
// "QR placeholder" stub the frontend used to v-html.
func TestRenderQRSVG(t *testing.T) {
	svg := renderQRSVG("otpauth://totp/filex:a@b?secret=JBSWY3DPEHPK3PXP&issuer=filex")
	if !strings.HasPrefix(svg, "<svg") {
		t.Fatalf("expected an <svg> root, got: %.40q", svg)
	}
	if strings.Contains(svg, "QR placeholder") {
		t.Fatal("placeholder SVG is still being returned")
	}
	if !strings.Contains(svg, "<path") {
		t.Fatal("expected QR module <path> data")
	}
}
