//go:build windows && (amd64 || arm64)

package cloudfiles

import (
	"errors"
	"fmt"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

// The cldapi.dll functions; their structs and constants are in
// cfapi_structs.go.

var (
	modcldapi = windows.NewLazySystemDLL("cldapi.dll")

	procCfConnectSyncRoot                     = modcldapi.NewProc("CfConnectSyncRoot")
	procCfDisconnectSyncRoot                  = modcldapi.NewProc("CfDisconnectSyncRoot")
	procCfExecute                             = modcldapi.NewProc("CfExecute")
	procCfCreatePlaceholders                  = modcldapi.NewProc("CfCreatePlaceholders")
	procCfUpdatePlaceholder                   = modcldapi.NewProc("CfUpdatePlaceholder")
	procCfConvertToPlaceholder                = modcldapi.NewProc("CfConvertToPlaceholder")
	procCfSetInSyncState                      = modcldapi.NewProc("CfSetInSyncState")
	procCfSetPinState                         = modcldapi.NewProc("CfSetPinState")
	procCfHydratePlaceholder                  = modcldapi.NewProc("CfHydratePlaceholder")
	procCfDehydratePlaceholder                = modcldapi.NewProc("CfDehydratePlaceholder")
	procCfGetPlaceholderInfo                  = modcldapi.NewProc("CfGetPlaceholderInfo")
	procCfGetPlaceholderStateFromAttributeTag = modcldapi.NewProc("CfGetPlaceholderStateFromAttributeTag")
	procCfGetPlatformInfo                     = modcldapi.NewProc("CfGetPlatformInfo")
	procCfRegisterSyncRoot                    = modcldapi.NewProc("CfRegisterSyncRoot")
	procCfUnregisterSyncRoot                  = modcldapi.NewProc("CfUnregisterSyncRoot")
	procCfRevertPlaceholder                   = modcldapi.NewProc("CfRevertPlaceholder")
)

// The placeholder compatibility mode (ntdll, Windows 10 1709 and later).
var (
	modntdll = windows.NewLazySystemDLL("ntdll.dll")

	procRtlSetThreadPlaceholderCompatibilityMode    = modntdll.NewProc("RtlSetThreadPlaceholderCompatibilityMode")
	procRtlQueryProcessPlaceholderCompatibilityMode = modntdll.NewProc("RtlQueryProcessPlaceholderCompatibilityMode")
)

// PHCM_* values.
const (
	phcmApplicationDefault  = 0
	phcmDisguisePlaceholder = 1
	phcmExposePlaceholders  = 2
)

// exposed runs f on one OS thread that sees placeholders as what they are.
//
// ⚠ A process whose manifest does not name Windows 10 1803 or later (every
// Go program) sees placeholders DISGUISED: no FILE_ATTRIBUTE_REPARSE_POINT
// and no reparse tag, so every placeholder, the sync root included, reads
// as an ordinary file and GetState says "not a placeholder" (lab run 2,
// 2026-12-09: all seven jobs). Only this thread is switched, and only while
// f runs: Go's os package reports a reparse point that is not a link as
// ModeIrregular, so the rest of the process keeps the disguise and keeps
// seeing ordinary files and folders.
func exposed(f func()) {
	if procRtlSetThreadPlaceholderCompatibilityMode.Find() != nil {
		f()
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	r, _, _ := procRtlSetThreadPlaceholderCompatibilityMode.Call(phcmExposePlaceholders)
	if prev := int8(r); prev >= 0 {
		defer procRtlSetThreadPlaceholderCompatibilityMode.Call(uintptr(prev))
	}
	f()
}

// ProcessPlaceholderMode is the process's placeholder compatibility mode:
// "default", "disguise" or "expose" (what a placeholder looks like to code
// outside this package).
func ProcessPlaceholderMode() (string, error) {
	if err := procRtlQueryProcessPlaceholderCompatibilityMode.Find(); err != nil {
		return "", fmt.Errorf("%w (%v)", ErrUnsupported, err)
	}
	r, _, _ := procRtlQueryProcessPlaceholderCompatibilityMode.Call()
	switch m := int8(r); m {
	case phcmApplicationDefault:
		return "default", nil
	case phcmDisguisePlaceholder:
		return "disguise", nil
	case phcmExposePlaceholders:
		return "expose", nil
	default:
		return "", fmt.Errorf("cloudfiles: placeholder compatibility mode %d", m)
	}
}

// HRESULTError is a failing HRESULT that is not a plain Win32 error.
type HRESULTError uint32

func (e HRESULTError) Error() string {
	return fmt.Sprintf("HRESULT 0x%08X: %s", uint32(e), windows.Errno(e).Error())
}

// hresult turns an HRESULT into an error: nil for success, the Win32
// Errno for FACILITY_WIN32 (so errors.Is with windows.ERROR_* works), an
// HRESULTError otherwise. Only the low 32 bits of the register are the
// HRESULT.
func hresult(r uintptr) error {
	code := uint32(r)
	if int32(code) >= 0 {
		return nil
	}
	if code&0xFFFF0000 == 0x80070000 {
		return windows.Errno(code & 0xFFFF)
	}
	return HRESULTError(code)
}

// Win32 errors the Cloud Files platform reports.
const (
	errCloudFileProviderNotRunning = windows.Errno(362)
	errCloudFileMetadataCorrupt    = windows.Errno(363)
	errNotACloudFile               = windows.Errno(376)
	errCloudFileNotInSync          = windows.Errno(377)
)

// filetime is t as a FILETIME count (100 ns since 1601); the zero time is
// now, since a placeholder dated 1601 helps nobody.
func filetime(t time.Time) int64 {
	if t.IsZero() {
		t = time.Now()
	}
	return t.UnixNano()/100 + 116444736000000000
}

func utf16Ptr(s string) (*uint16, error) {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return nil, fmt.Errorf("cloudfiles: %q: %w", s, err)
	}
	return p, nil
}

func utf16String(p *uint16) string {
	if p == nil {
		return ""
	}
	return windows.UTF16PtrToString(p)
}

// loadAPI reports whether cldapi.dll and the functions used are there.
func loadAPI() error {
	if err := modcldapi.Load(); err != nil {
		return fmt.Errorf("%w (cldapi.dll: %v)", ErrUnsupported, err)
	}
	for _, p := range []*windows.LazyProc{procCfConnectSyncRoot, procCfExecute, procCfCreatePlaceholders, procCfUpdatePlaceholder, procCfGetPlaceholderInfo} {
		if err := p.Find(); err != nil {
			return fmt.Errorf("%w (%s: %v)", ErrUnsupported, p.Name, err)
		}
	}
	return nil
}

var errClosed = errors.New("cloudfiles: connection closed")
