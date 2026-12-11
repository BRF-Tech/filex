//go:build windows && (amd64 || arm64)

package cloudfiles

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/saltosystems/winrt-go/windows/foundation"
	"github.com/saltosystems/winrt-go/windows/storage/streams"
	"golang.org/x/sys/windows"

	"github.com/brf-tech/filex/backend/internal/cloudfiles/internal/winrt/storage"
	"github.com/brf-tech/filex/backend/internal/cloudfiles/internal/winrt/storage/provider"
)

// Registration with Explorer: StorageProviderSyncRootManager, the WinRT
// class that writes the sync root under HKLM\...\SyncRootManager, adds the
// navigation pane entry and registers the folder with the cloud filter
// (it calls CfRegisterSyncRoot itself). An unpackaged program may call it;
// a packaged (MSIX) one also needs the windows.cloudFiles extension in its
// manifest so Windows removes the registration on uninstall.

const roInitMultithreaded = 1

// withWinRT runs fn on an OS thread of its own in the multithreaded
// apartment. The thread is never unlocked, so it ends with the goroutine
// and takes its COM state with it.
func withWinRT(fn func() error) (err error) {
	holdMTA()
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer func() {
			if r := recover(); r != nil {
				done <- fmt.Errorf("cloudfiles: WinRT call panicked: %v", r)
			}
		}()
		if err := ole.RoInitialize(roInitMultithreaded); err != nil {
			var oe *ole.OleError
			if !errors.As(err, &oe) || oe.Code() != 1 { // S_FALSE: already initialised
				done <- fmt.Errorf("cloudfiles: RoInitialize: %w", err)
				return
			}
		}
		done <- fn()
	}()
	return <-done
}

var mtaOnce sync.Once

// holdMTA keeps the process's multithreaded apartment for the life of the
// process. Each withWinRT call joins the MTA on a thread of its own, and the
// thread ends with the call; when it was the only MTA thread, COM tears the
// apartment down as it ends, and a call starting on the next thread at that
// moment is refused with CO_E_SERVER_STOPPING ("Object server is stopping
// when OLE service contacts it"). odRegister looks the root up and
// registers it right after, so `filex sync add --on-demand` failed that way
// in two of four lab jobs (lab run 48268374051, #432).
// CoIncrementMTAUsage (Windows 8 and later) is Microsoft's answer to
// exactly this: the apartment stays while no MTA thread runs. The cookie is
// never given back.
func holdMTA() {
	mtaOnce.Do(func() {
		if !KeepMTA {
			return
		}
		p := windows.NewLazySystemDLL("ole32.dll").NewProc("CoIncrementMTAUsage")
		if p.Find() != nil {
			return
		}
		var cookie uintptr
		_, _, _ = p.Call(uintptr(unsafe.Pointer(&cookie)))
	})
}

// Supported reports nil when this Windows can host a sync root.
func Supported() error {
	if _, _, _, err := PlatformVersion(); err != nil {
		return err
	}
	return withWinRT(func() error {
		ok, err := provider.StorageProviderSyncRootManagerIsSupported()
		if err != nil {
			// IsSupported is newer than the manager itself (Windows 10
			// 2004); without it, cldapi being there is the answer.
			return nil
		}
		if !ok {
			return ErrUnsupported
		}
		return nil
	})
}

// awaitAsync waits for a WinRT IAsyncOperation by polling its IAsyncInfo
// status: no completion delegate, so no COM callback into Go.
func awaitAsync(op *foundation.IAsyncOperation, limit time.Duration) error {
	itf, err := op.QueryInterface(ole.NewGUID(foundation.GUIDIAsyncInfo))
	if err != nil {
		return fmt.Errorf("cloudfiles: IAsyncInfo: %w", err)
	}
	info := (*foundation.IAsyncInfo)(unsafe.Pointer(itf))
	defer info.Release()
	deadline := time.Now().Add(limit)
	for {
		st, err := info.GetStatus()
		if err != nil {
			return fmt.Errorf("cloudfiles: async status: %w", err)
		}
		switch st {
		case foundation.AsyncStatusCompleted:
			return nil
		case foundation.AsyncStatusCanceled:
			return errors.New("cloudfiles: async operation cancelled")
		case foundation.AsyncStatusError:
			code, err := info.GetErrorCode()
			if err != nil {
				return fmt.Errorf("cloudfiles: async operation failed: %w", err)
			}
			return fmt.Errorf("cloudfiles: async operation failed: %w", hresult(uintptr(uint32(code.Value))))
		}
		if time.Now().After(deadline) {
			_ = info.Cancel()
			return fmt.Errorf("cloudfiles: async operation still running after %s", limit)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// folderFromPath is StorageFolder.GetFolderFromPathAsync(path), as its
// default interface IStorageFolder. The caller releases it.
func folderFromPath(path string) (*storage.IStorageFolder, error) {
	op, err := storage.StorageFolderGetFolderFromPathAsync(path)
	if err != nil {
		return nil, fmt.Errorf("cloudfiles: StorageFolder for %s: %w", path, err)
	}
	defer op.Release()
	if err := awaitAsync(op, 30*time.Second); err != nil {
		return nil, fmt.Errorf("cloudfiles: StorageFolder for %s: %w", path, err)
	}
	res, err := op.GetResults()
	if err != nil {
		return nil, fmt.Errorf("cloudfiles: StorageFolder for %s: %w", path, err)
	}
	if res == nil {
		return nil, fmt.Errorf("cloudfiles: StorageFolder for %s: no result", path)
	}
	return (*storage.IStorageFolder)(res), nil
}

// buffer copies b into a WinRT IBuffer. The caller releases it.
func buffer(b []byte) (*streams.IBuffer, error) {
	w, err := streams.NewDataWriter()
	if err != nil {
		return nil, err
	}
	defer w.Release()
	if len(b) > 0 {
		if err := w.WriteBytes(uint32(len(b)), b); err != nil {
			return nil, err
		}
	}
	return w.DetachBuffer()
}

// Register registers r with Explorer (or updates the registration with the
// same id). The folder must exist, be on NTFS and not be under %TEMP%.
//
// Registering again over a root Windows had listed in full marks the root
// as never listed, and marking it listed again right after does not hold
// (lab runs 6 and 7). Nothing is lost: the next listing of the root asks
// the provider again (what is already there stays), and Release reads such
// a root (lab run 7).
func Register(r SyncRoot) error {
	return bounded(OpLimit, "register "+r.ID, func() error { return register(r) })
}

func register(r SyncRoot) error {
	if r.ID == "" || r.Path == "" || r.DisplayName == "" {
		return errors.New("cloudfiles: a sync root needs an id, a path and a display name")
	}
	if err := loadAPI(); err != nil {
		return err
	}
	return withWinRT(func() error {
		info, err := provider.NewStorageProviderSyncRootInfo()
		if err != nil {
			return fmt.Errorf("cloudfiles: StorageProviderSyncRootInfo: %w", err)
		}
		defer info.Release()
		folder, err := folderFromPath(r.Path)
		if err != nil {
			return err
		}
		defer folder.Release()
		if r.Icon == "" {
			r.Icon = defaultIcon()
		}
		rootIdentity := r.Identity
		if len(rootIdentity) == 0 {
			rootIdentity = []byte(r.ID)
		}
		ctxBuf, err := buffer(rootIdentity)
		if err != nil {
			return fmt.Errorf("cloudfiles: context buffer: %w", err)
		}
		defer ctxBuf.Release()

		steps := []struct {
			what string
			do   func() error
		}{
			{"Id", func() error { return info.SetId(r.ID) }},
			{"Path", func() error { return info.SetPath(folder) }},
			{"DisplayNameResource", func() error { return info.SetDisplayNameResource(r.DisplayName) }},
			{"IconResource", func() error { return info.SetIconResource(r.Icon) }},
			{"Version", func() error { return info.SetVersion(r.Version) }},
			{"HydrationPolicy", func() error { return info.SetHydrationPolicy(provider.StorageProviderHydrationPolicyFull) }},
			{"HydrationPolicyModifier", func() error {
				m := provider.StorageProviderHydrationPolicyModifierNone
				if r.AutoDehydrate {
					m = provider.StorageProviderHydrationPolicyModifierAutoDehydrationAllowed
				}
				return info.SetHydrationPolicyModifier(m)
			}},
			{"PopulationPolicy", func() error { return info.SetPopulationPolicy(provider.StorageProviderPopulationPolicyFull) }},
			{"InSyncPolicy", func() error {
				return info.SetInSyncPolicy(provider.StorageProviderInSyncPolicyPreserveInsyncForSyncEngine)
			}},
			{"HardlinkPolicy", func() error { return info.SetHardlinkPolicy(provider.StorageProviderHardlinkPolicyNone) }},
			{"ShowSiblingsAsGroup", func() error { return info.SetShowSiblingsAsGroup(false) }},
			{"AllowPinning", func() error { return info.SetAllowPinning(true) }},
			{"Context", func() error { return info.SetContext(ctxBuf) }},
		}
		for _, s := range steps {
			if s.what == "Version" && r.Version == "" {
				continue
			}
			if err := s.do(); err != nil {
				return fmt.Errorf("cloudfiles: sync root %s: %w", s.what, err)
			}
		}
		if err := provider.StorageProviderSyncRootManagerRegister(info); err != nil {
			return fmt.Errorf("cloudfiles: register %s at %s: %w", r.ID, r.Path, err)
		}
		return nil
	})
}

// defaultIcon is the icon of a sync root registered without one. Windows
// does not take a root without an icon: StorageProviderSyncRootManager.
// Register faults (0xC0000005 inside the call, the whole process gone) when
// IconResource was never set (lab run 48270171961, cfspike winrt-stress,
// every round on x64). filex passes its own exe; this is for the case where
// that path is unknown.
func defaultIcon() string {
	dir, err := windows.GetSystemDirectory()
	if err != nil || dir == "" {
		dir = `C:\Windows\System32`
	}
	return dir + `\imageres.dll,-1043`
}

// Unregister removes the registration with id. Placeholders that were
// never hydrated stay behind as files that cannot be opened; the caller
// deals with the folder (filex's uninstall leaves it to the user). A
// registration that is not there is not an error: a removal run again
// after it stopped half-way finishes.
//
// It looks the root up first, and that is also what keeps the process
// alive on arm64. In a process that has not used the sync root manager
// yet, StorageProviderSyncRootManager.Unregister sometimes ends the whole
// process once the registration is gone: Windows_FileExplorer_Common's
// CSyncRootManagerCache::RemoveStorageProviderInfo ->
// SetSyncRootManagerRegistryUpdateEvent -> SetEvent fails with
// ERROR_INVALID_HANDLE and WIL fails fast, 0xC0000409
// FAST_FAIL_FATAL_APP_EXIT (cdb, lab run 48277340032). Measured on arm64
// runners: 23 of about 430 fresh-process unregisters ended so without the
// look-up, 0 of 240 with it (runs 48272637178 to 48278979697); x64 never.
func Unregister(id string) error {
	return bounded(OpLimit, "unregister "+id, func() error {
		if LookUpBeforeUnregister {
			if found, err := registered(id); err == nil && !found {
				return nil
			}
		}
		return unregister(id)
	})
}

func unregister(id string) error {
	return withWinRT(func() error {
		if err := provider.StorageProviderSyncRootManagerUnregister(id); err != nil {
			return fmt.Errorf("cloudfiles: unregister %s: %w", id, err)
		}
		return nil
	})
}

// Registered reports whether a sync root with id is registered.
func Registered(id string) (found bool, err error) {
	err = bounded(OpLimit, "look up "+id, func() (e error) {
		found, e = registered(id)
		return e
	})
	return found, err
}

// registered asks only whether the id is there: it runs right after an
// unregister too, when reading anything more of a root on its way out once
// ended the process (0xC0000409, arm64, lab run 6).
func registered(id string) (bool, error) {
	_, found, err := lookUp(id, false)
	return found, err
}

// Registration reads back how the root with id is registered: what a newer
// filex compares with what it would register now, to re-register a root an
// older one left with other policies.
func Registration(id string) (info RootInfo, found bool, err error) {
	err = bounded(OpLimit, "look up "+id, func() (e error) {
		info, found, e = lookUp(id, true)
		return e
	})
	return info, found, err
}

func lookUp(id string, policy bool) (RootInfo, bool, error) {
	var found bool
	var ri RootInfo
	err := withWinRT(func() error {
		info, err := provider.StorageProviderSyncRootManagerGetSyncRootInformationForId(id)
		if err != nil {
			var oe *ole.OleError
			if errors.As(err, &oe) {
				switch uint32(oe.Code()) {
				case 0x80070490, 0x80070002, 0x80070003: // ERROR_NOT_FOUND, FILE_NOT_FOUND, PATH_NOT_FOUND
					return nil
				}
			}
			return fmt.Errorf("cloudfiles: look up %s: %w", id, err)
		}
		if info != nil {
			defer info.Release()
			found = true
			if !policy {
				return nil
			}
			m, err := info.GetHydrationPolicyModifier()
			if err != nil {
				return fmt.Errorf("cloudfiles: policy of %s: %w", id, err)
			}
			ri.AutoDehydrate = m&provider.StorageProviderHydrationPolicyModifierAutoDehydrationAllowed != 0
		}
		return nil
	})
	return ri, found, err
}

// RegisterLowLevel registers path with the cloud filter only
// (CfRegisterSyncRoot): placeholders and callbacks work, but there is no
// navigation pane entry and no HKLM SyncRootManager key. The spike uses it
// to tell a WinRT problem from a filter problem; filex does not.
func RegisterLowLevel(r SyncRoot) error {
	return bounded(OpLimit, "CfRegisterSyncRoot "+r.Path, func() error { return registerLowLevel(r) })
}

func registerLowLevel(r SyncRoot) error {
	if err := loadAPI(); err != nil {
		return err
	}
	path, err := utf16Ptr(r.Path)
	if err != nil {
		return err
	}
	name, err := utf16Ptr(r.DisplayName)
	if err != nil {
		return err
	}
	ver := r.Version
	if ver == "" {
		ver = "0"
	}
	version, err := utf16Ptr(ver)
	if err != nil {
		return err
	}
	ident := append([]byte(nil), r.Identity...)
	if len(ident) == 0 {
		ident = []byte(r.ID)
	}
	reg := cfSyncRegistration{
		ProviderName:           name,
		ProviderVersion:        version,
		SyncRootIdentity:       unsafe.Pointer(&ident[0]),
		SyncRootIdentityLength: uint32(len(ident)),
	}
	reg.StructSize = uint32(unsafe.Sizeof(reg))
	pol := cfSyncPolicies{
		HydrationPrimary:  cfHydrationPolicyFull,
		PopulationPrimary: cfPopulationPolicyFull,
		InSync:            cfInSyncPolicyPreserveForEngine,
	}
	if r.AutoDehydrate {
		pol.HydrationModifier = cfHydrationModifierAutoDehydrationAllowed
	}
	pol.StructSize = uint32(unsafe.Sizeof(pol))
	r1, _, _ := procCfRegisterSyncRoot.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&reg)), uintptr(unsafe.Pointer(&pol)), cfRegisterFlagUpdate)
	runtime.KeepAlive(ident)
	runtime.KeepAlive(name)
	runtime.KeepAlive(version)
	if err := hresult(r1); err != nil {
		return fmt.Errorf("cloudfiles: CfRegisterSyncRoot %s: %w", r.Path, err)
	}
	return nil
}

// UnregisterLowLevel is CfUnregisterSyncRoot(path).
func UnregisterLowLevel(path string) error {
	return bounded(OpLimit, "CfUnregisterSyncRoot "+path, func() error { return unregisterLowLevel(path) })
}

func unregisterLowLevel(path string) error {
	if err := loadAPI(); err != nil {
		return err
	}
	p, err := utf16Ptr(path)
	if err != nil {
		return err
	}
	r, _, _ := procCfUnregisterSyncRoot.Call(uintptr(unsafe.Pointer(p)))
	if err := hresult(r); err != nil {
		return fmt.Errorf("cloudfiles: CfUnregisterSyncRoot %s: %w", path, err)
	}
	return nil
}
