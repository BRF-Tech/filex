//go:build windows && (amd64 || arm64)

package cloudfiles

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The placeholder operations the engine calls outside callbacks.

var errAlreadyExists = windows.ERROR_ALREADY_EXISTS

// createInfo fills a CF_PLACEHOLDER_CREATE_INFO for p; keep holds the Go
// memory it points into, which must stay alive until the platform call
// returns.
func createInfo(p Placeholder) (cfPlaceholderCreateInfo, []any, error) {
	if err := p.validate(); err != nil {
		return cfPlaceholderCreateInfo{}, nil, err
	}
	name, err := utf16Ptr(p.Name)
	if err != nil {
		return cfPlaceholderCreateInfo{}, nil, err
	}
	ci := cfPlaceholderCreateInfo{
		RelativeFileName: name,
		FsMetadata:       fsMetadata(p),
		Flags:            cfPlaceholderCreateFlagMarkInSync,
	}
	if p.Dir && p.Populated {
		ci.Flags |= cfPlaceholderCreateFlagDisableOnDemandPopulation
	}
	keep := []any{name}
	if len(p.Identity) > 0 {
		id := append([]byte(nil), p.Identity...)
		ci.FileIdentity = unsafe.Pointer(&id[0])
		ci.FileIdentityLength = uint32(len(id))
		keep = append(keep, id)
	}
	return ci, keep, nil
}

func fsMetadata(p Placeholder) cfFsMetadata {
	t := filetime(p.Modified)
	m := cfFsMetadata{BasicInfo: fileBasicInfo{CreationTime: t, LastAccessTime: t, LastWriteTime: t, ChangeTime: t}}
	if p.Dir {
		m.BasicInfo.FileAttributes = fileAttributeDirectory
	} else {
		m.BasicInfo.FileAttributes = fileAttributeNormal
		m.FileSize = p.Size
	}
	if p.ReadOnly {
		m.BasicInfo.FileAttributes = m.BasicInfo.FileAttributes&^fileAttributeNormal | fileAttributeReadonly
	}
	return m
}

// CreatePlaceholder creates p in dir (absolute), one entry per platform
// call.
func CreatePlaceholder(dir string, p Placeholder) error {
	return bounded(OpLimit, "create placeholder "+p.Name+" in "+dir, func() error { return createPlaceholder(dir, p) })
}

func createPlaceholder(dir string, p Placeholder) error {
	if err := loadAPI(); err != nil {
		return err
	}
	base, err := utf16Ptr(dir)
	if err != nil {
		return err
	}
	ci, keep, err := createInfo(p)
	if err != nil {
		return err
	}
	var processed uint32
	r, _, _ := procCfCreatePlaceholders.Call(uintptr(unsafe.Pointer(base)), uintptr(unsafe.Pointer(&ci)), 1, cfCreateFlagNone, uintptr(unsafe.Pointer(&processed)))
	runtime.KeepAlive(keep)
	if err := hresult(r); err != nil {
		if e := hresult(uintptr(uint32(ci.Result))); e != nil {
			err = e
		}
		return fmt.Errorf("cloudfiles: create placeholder %s in %s: %w", p.Name, dir, err)
	}
	return nil
}

// open opens path for a placeholder call. write asks for the access the
// platform requires to change a placeholder (WRITE_DAC, which a read-only
// file still allows its owner; FILE_WRITE_DATA as the fallback).
func open(path string, write bool) (windows.Handle, error) { return openFlags(path, write, 0) }

// openFlags is open with more flags (FILE_FLAG_OVERLAPPED).
func openFlags(path string, write bool, extra uint32) (windows.Handle, error) {
	p, err := utf16Ptr(path)
	if err != nil {
		return 0, err
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	flags := uint32(windows.FILE_FLAG_BACKUP_SEMANTICS) | extra
	access := uint32(windows.FILE_READ_ATTRIBUTES)
	if write {
		access |= windows.WRITE_DAC
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil && write && errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		h, err = windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_DATA, share, nil, windows.OPEN_EXISTING, flags, 0)
	}
	if err != nil {
		return 0, fmt.Errorf("cloudfiles: open %s: %w", path, err)
	}
	return h, nil
}

func withHandle(path string, write bool, what string, f func(windows.Handle) uintptr) (err error) {
	if err := loadAPI(); err != nil {
		return err
	}
	exposed(func() {
		h, oerr := open(path, write)
		if oerr != nil {
			err = oerr
			return
		}
		defer windows.CloseHandle(h)
		if herr := hresult(f(h)); herr != nil {
			err = fmt.Errorf("cloudfiles: %s %s: %w", what, path, herr)
		}
	})
	return err
}

// UpdatePlaceholder gives the placeholder at path new metadata and identity
// (the server copy changed).
func UpdatePlaceholder(path string, p Placeholder, opt UpdateOptions) error {
	if p.Name == "" {
		p.Name = "-" // the name is not part of an update; validate the rest
	}
	if err := p.validate(); err != nil {
		return err
	}
	meta := fsMetadata(p)
	var flags uintptr
	if opt.Dehydrate {
		flags |= cfUpdateFlagDehydrate
	}
	if opt.MarkInSync {
		flags |= cfUpdateFlagMarkInSync
	}
	if opt.ClearInSync {
		flags |= cfUpdateFlagClearInSync
	}
	if opt.Populated {
		flags |= cfUpdateFlagDisableOnDemandPopulation
	}
	id := append([]byte(nil), p.Identity...)
	var idPtr unsafe.Pointer
	if len(id) > 0 {
		idPtr = unsafe.Pointer(&id[0])
	}
	metaPtr := unsafe.Pointer(&meta)
	if opt.KeepMetadata {
		metaPtr = nil
	}
	// No UpdateUsn (it is optional): on an overlapped call Windows writes it
	// at completion, after this frame is gone.
	return withHandleAsync(path, true, "update placeholder", OpLimit, nil, func(h windows.Handle, ov *windows.Overlapped) uintptr {
		r, _, _ := procCfUpdatePlaceholder.Call(uintptr(h), uintptr(metaPtr), uintptr(idPtr), uintptr(len(id)), 0, 0, flags, 0, uintptr(unsafe.Pointer(ov)))
		runtime.KeepAlive(&meta)
		runtime.KeepAlive(id)
		return r
	})
}

// SetInSync marks the placeholder at path in sync (Explorer's green tick)
// or not (the sync engine has work to do on it).
func SetInSync(path string, inSync bool) error {
	state := uintptr(cfInSyncStateNotInSync)
	if inSync {
		state = cfInSyncStateInSync
	}
	return bounded(OpLimit, "set in-sync state "+path, func() error {
		return withHandle(path, true, "set in-sync state", func(h windows.Handle) uintptr {
			var usn int64
			r, _, _ := procCfSetInSyncState.Call(uintptr(h), state, 0, uintptr(unsafe.Pointer(&usn)))
			return r
		})
	})
}

// SetPin sets the pin state of path (and below, with recurse).
func SetPin(path string, pin Pin, recurse bool) error {
	flags := uintptr(cfSetPinFlagNone)
	if recurse {
		flags = cfSetPinFlagRecurse
	}
	return withHandleAsync(path, false, "set pin state", OpLimit, nil, func(h windows.Handle, ov *windows.Overlapped) uintptr {
		r, _, _ := procCfSetPinState.Call(uintptr(h), uintptr(pin), flags, uintptr(unsafe.Pointer(ov)))
		return r
	})
}

// Hydrate brings the whole file at path here (FETCH_DATA through the
// connection, which must be open). It blocks until it is done, or until
// HydrateStall passes without a byte arriving.
func Hydrate(path string) error {
	var last int64 = -1
	progress := func() bool {
		st, err := getState(path)
		if err != nil || st.OnDisk <= last {
			return false
		}
		last = st.OnDisk
		return true
	}
	return withHandleAsync(path, false, "hydrate", HydrateStall, progress, func(h windows.Handle, ov *windows.Overlapped) uintptr {
		eof := int64(cfEOF)
		r, _, _ := procCfHydratePlaceholder.Call(uintptr(h), 0, uintptr(eof), 0, uintptr(unsafe.Pointer(ov)))
		return r
	})
}

// Dehydrate frees the local bytes of the file at path; it must be in sync.
func Dehydrate(path string) error {
	return withHandleAsync(path, true, "dehydrate", OpLimit, nil, func(h windows.Handle, ov *windows.Overlapped) uintptr {
		eof := int64(cfEOF)
		r, _, _ := procCfDehydratePlaceholder.Call(uintptr(h), 0, uintptr(eof), 0, uintptr(unsafe.Pointer(ov)))
		return r
	})
}

// Convert makes the ordinary file or folder at path a placeholder with
// identity (after its upload), optionally in sync and optionally without
// its local bytes.
func Convert(path string, identity []byte, markInSync, dehydrate bool) error {
	if len(identity) > MaxIdentity {
		return fmt.Errorf("cloudfiles: identity of %d bytes, the platform allows %d", len(identity), MaxIdentity)
	}
	var flags uintptr
	if markInSync {
		flags |= cfConvertFlagMarkInSync
	}
	if dehydrate {
		flags |= cfConvertFlagDehydrate
	}
	id := append([]byte(nil), identity...)
	var idPtr unsafe.Pointer
	if len(id) > 0 {
		idPtr = unsafe.Pointer(&id[0])
	}
	return withHandleAsync(path, true, "convert to placeholder", OpLimit, nil, func(h windows.Handle, ov *windows.Overlapped) uintptr {
		r, _, _ := procCfConvertToPlaceholder.Call(uintptr(h), uintptr(idPtr), uintptr(len(id)), flags, 0, uintptr(unsafe.Pointer(ov)))
		runtime.KeepAlive(id)
		return r
	})
}

// FILE_ATTRIBUTE_TAG_INFO
type fileAttributeTagInfo struct {
	FileAttributes uint32
	ReparseTag     uint32
}

// GetState reads what path is as far as the platform is concerned. It
// never hydrates.
func GetState(path string) (st State, err error) {
	if err := loadAPI(); err != nil {
		return State{}, err
	}
	err = bounded(OpLimit, "state of "+path, func() (e error) {
		exposed(func() { st, e = getState(path) })
		return e
	})
	return st, err
}

func getState(path string) (State, error) {
	h, err := open(path, false)
	if err != nil {
		return State{}, err
	}
	defer windows.CloseHandle(h)

	var tag fileAttributeTagInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo, (*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
		return State{}, fmt.Errorf("cloudfiles: attributes of %s: %w", path, err)
	}
	r, _, _ := procCfGetPlaceholderStateFromAttributeTag.Call(uintptr(tag.FileAttributes), uintptr(tag.ReparseTag))
	ps := uint32(r)
	st := State{
		Pinned:   tag.FileAttributes&fileAttributePinned != 0,
		Unpinned: tag.FileAttributes&fileAttributeUnpinned != 0,
	}
	if ps != cfPlaceholderStateInvalid {
		st.Placeholder = ps&cfPlaceholderStatePlaceholder != 0
		st.SyncRoot = ps&cfPlaceholderStateSyncRoot != 0
		st.InSync = ps&cfPlaceholderStateInSync != 0
		st.Partial = ps&cfPlaceholderStatePartial != 0
	}
	if !st.Placeholder {
		return st, nil
	}
	buf := make([]byte, cfPlaceholderStandardIdentityOffset+MaxIdentity)
	var got uint32
	r, _, _ = procCfGetPlaceholderInfo.Call(uintptr(h), cfPlaceholderInfoStandard, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&got)))
	if err := hresult(r); err != nil {
		return st, fmt.Errorf("cloudfiles: placeholder info of %s: %w", path, err)
	}
	info := (*cfPlaceholderStandardInfo)(unsafe.Pointer(&buf[0]))
	st.OnDisk = info.OnDiskDataSize
	st.InSync = info.InSyncState == cfInSyncStateInSync
	if n := int(info.FileIdentityLength); n > 0 && cfPlaceholderStandardIdentityOffset+n <= len(buf) {
		st.Identity = append([]byte(nil), buf[cfPlaceholderStandardIdentityOffset:cfPlaceholderStandardIdentityOffset+n]...)
	}
	return st, nil
}

// PlatformVersion is the Cloud Files platform's build, revision and
// integration numbers.
func PlatformVersion() (build, revision, integration uint32, err error) {
	if err := loadAPI(); err != nil {
		return 0, 0, 0, err
	}
	var pi cfPlatformInfo
	r, _, _ := procCfGetPlatformInfo.Call(uintptr(unsafe.Pointer(&pi)))
	if err := hresult(r); err != nil {
		return 0, 0, 0, fmt.Errorf("%w (CfGetPlatformInfo: %v)", ErrUnsupported, err)
	}
	return pi.BuildNumber, pi.RevisionNumber, pi.IntegrationNumber, nil
}
