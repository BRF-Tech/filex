package smbserve

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Samba's client, where there is one.
func TestWithSmbclient(t *testing.T) {
	program, err := exec.LookPath("smbclient")
	if err != nil {
		t.Skip("smbclient is not installed")
	}
	h := newHarness(t)
	h.share.put("Müşteri listesi.txt", "hello")
	dir := t.TempDir()
	account := func(name, password string) string {
		p := filepath.Join(dir, "account")
		if err := os.WriteFile(p, fmt.Appendf(nil, "username = %s\npassword = %s\n", name, password), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := func(auth, commands string, args ...string) (string, error) {
		cmd := exec.Command(program, append([]string{`//localhost/data`, "-p", strconv.Itoa(h.srv.Port()), "-A", auth, "-c", commands}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	big := strings.Repeat("0123456789abcdef", 1<<18)
	if err := os.WriteFile(filepath.Join(dir, "big"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	good := account(testUserName, testPassword)
	out, err := run(good, `ls; put big; get big back; mkdir d; rename big d\big; ls d\*; del d\big; rmdir d; du`, "--client-protection=sign")
	if err != nil || strings.Contains(out, "NT_STATUS") {
		t.Errorf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Müşteri listesi.txt") {
		t.Errorf("listing:\n%s", out)
	}
	if back, err := os.ReadFile(filepath.Join(dir, "back")); err != nil || string(back) != big {
		t.Errorf("%d bytes came back, %v", len(back), err)
	}
	for name, c := range map[string]struct {
		auth string
		args []string
	}{
		"SMB 3.0.2":  {good, []string{"--option=client max protocol=SMB3_02"}},
		"SMB 2":      {good, []string{"--option=client max protocol=SMB2_10"}},
		"SMB 1":      {good, []string{"--option=client min protocol=NT1", "--option=client max protocol=NT1"}},
		"encryption": {good, []string{"--client-protection=encrypt"}},
		"nobody":     {good, []string{"-N", "-U", "%"}},
	} {
		if out, err := run(c.auth, "ls", c.args...); err == nil {
			t.Errorf("%s: it got in\n%s", name, out)
		}
	}
	if out, err := run(account(testUserName, "wrong"), "ls"); err == nil || !strings.Contains(out, "LOGON_FAILURE") {
		t.Errorf("a wrong password: %v\n%s", err, out)
	}
	if n := h.srv.opens.Load(); n != 0 {
		t.Errorf("%d files open", n)
	}
}
