//go:build windows

package osmount

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Windows attaches a WebDAV server as a drive letter with `net use`, through
// its own WebDAV client - the WebClient service. Two things about it are said
// before the mount, with their fix:
//
//   - the service may be disabled (Windows Server has no WebDAV client until
//     the "WebDAV Redirector" feature is installed);
//   - FileSizeLimitInBytes: by default the client refuses to open a file over
//     50 000 000 bytes, and it can be raised to 4 GB at most.

const webClientParams = `SYSTEM\CurrentControlSet\Services\WebClient\Parameters`

var scField = regexp.MustCompile(`(?m)^\s*(STATE|START_TYPE)\s*:\s*(\d+)`)

func scValues(args ...string) map[string]string {
	out, err := exec.Command("sc.exe", args...).CombinedOutput()
	if err != nil {
		return nil
	}
	vals := map[string]string{}
	for _, m := range scField.FindAllStringSubmatch(string(out), -1) {
		vals[m[1]] = m[2]
	}
	return vals
}

// DAVFileLimit is the largest file Windows opens over WebDAV, in bytes.
//
// ⚠ What the registry says. The service reads it when it starts, so a value
// raised since then does not count yet.
func DAVFileLimit() int64 {
	limit := int64(50000000)
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, webClientParams, registry.QUERY_VALUE); err == nil {
		if v, _, err := k.GetIntegerValue("FileSizeLimitInBytes"); err == nil {
			limit = int64(v)
		}
		_ = k.Close()
	}
	return limit
}

// DAVLeavesCopies: the WebClient service keeps a readable copy of every file
// it has opened or saved in its own folder, after the file is closed and after
// the drive is gone (measured, filex-windows-lab run 52079799376). An
// administrator of the computer can read it.
const DAVLeavesCopies = true

// warnWebClient says what would stop Windows from attaching the drive, or from
// opening large files on it.
func (d DAV) warnWebClient() {
	if cfg := scValues("qc", "WebClient"); cfg == nil {
		d.warn("warning: this Windows has no WebDAV client (the WebClient service). On Windows Server, install the",
			`  "WebDAV Redirector" feature: Install-WindowsFeature WebDAV-Redirector (then restart).`)
	} else if cfg["START_TYPE"] == "4" {
		d.warn("warning: the Windows WebDAV client (the WebClient service) is disabled, so Windows cannot attach the",
			"  drive. As administrator:  sc config WebClient start= demand  &&  net start WebClient")
	}
	if limit := DAVFileLimit(); limit < 0xFFFFFFFF {
		d.warn(fmt.Sprintf("warning: Windows' WebDAV client refuses files over %d MB (FileSizeLimitInBytes). To raise it to", limit/1000000),
			"  the 4 GB it allows, as administrator, then restart the service:",
			`    reg add HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters /v FileSizeLimitInBytes /t REG_DWORD /d 4294967295 /f`,
			"    net stop WebClient && net start WebClient",
			"  Files over 4 GB cannot be opened through a Windows WebDAV drive at all: use filex client download for them,",
			"  or filex decrypt for those in a vault.")
	}
}

// FreeDriveLetter is the last free letter from Z: down to D:, "" when there is
// none.
func FreeDriveLetter() string {
	for c := 'Z'; c >= 'D'; c-- {
		d := string(c) + ":"
		if _, err := os.Stat(d + `\`); err != nil {
			return d
		}
	}
	return ""
}

// MountDAV maps it to a drive letter.
func MountDAV(ctx context.Context, d DAV) (*Mounted, error) {
	d.warnWebClient()
	drive := d.Mountpoint
	if drive == "" {
		if drive = FreeDriveLetter(); drive == "" {
			return nil, ErrNoLetter
		}
	}
	if !isLetter(drive) {
		return nil, fmt.Errorf("on Windows the mountpoint is a free drive letter, like Z: (not %q)", drive)
	}
	out, err := exec.CommandContext(ctx, "net", "use", drive, d.URL, "/persistent:no").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("net use %s: %v: %s", drive, err, strings.TrimSpace(string(out)))
	}
	return &Mounted{
		Where: drive + ` (` + d.Label + `)`,
		Path:  drive + `\`,
		Left:  Attachment{How: byLetter, At: drive},
		Attached: func() bool {
			_, err := os.Stat(drive + `\`)
			return err == nil
		},
		Unmount: func() error {
			out, err := exec.Command("net", "use", drive, "/delete", "/y").CombinedOutput()
			if err != nil {
				return fmt.Errorf("net use %s /delete: %v: %s", drive, err, strings.TrimSpace(string(out)))
			}
			return nil
		},
	}, nil
}
