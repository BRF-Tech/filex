package cloudfiles

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrUnsupported is returned on every platform but 64-bit Windows, and on a
// Windows that has no Cloud Files platform (before 10 1709, or Server Core
// without the filter).
var ErrUnsupported = errors.New("cloudfiles: Files On-Demand needs Windows 10 1709 or later on amd64 or arm64")

// Wait limits of the calls this package makes (#432: no call of ours may
// wait for ever, whether the provider is stopped, slow or never answers).
// KeepMTA and LookUpBeforeUnregister are false only in the lab (cfspike
// winrt-stress -keep-mta=false, cfspike unregister without -lookup-first),
// to show what the WinRT calls do without the apartment hold (holdMTA) and
// an unregister without the look-up before it (Unregister).
var (
	KeepMTA                = true
	LookUpBeforeUnregister = true
)

// Variables so tests and the lab's cfspike can shorten them.
var (
	// OpLimit bounds a call that reads or changes one placeholder (free its
	// space, pin, revert, update, convert, in-sync state, create, state)
	// and a registration.
	OpLimit = 60 * time.Second
	// HydrateStall bounds a hydration that makes no progress: a large file
	// may take hours, but not minutes without a byte.
	HydrateStall = 2 * time.Minute
)

// ErrTimedOut is wrapped by a call that did not finish within its limit.
// A call that takes an OVERLAPPED was cancelled; nothing changed that the
// caller relies on, and it may be tried again.
var ErrTimedOut = errors.New("Windows did not finish the request in time")

// MaxIdentity is the platform's limit on a placeholder's file identity, the
// opaque bytes the provider stores with each placeholder and gets back in
// every callback about it.
const MaxIdentity = 4096

// Placeholder is one entry for Windows to show: a file whose bytes are not
// here yet, or a folder whose listing is not here yet.
type Placeholder struct {
	// Name is the leaf name, already safe for Windows.
	Name string
	Dir  bool
	// Size is the file's size on the server (0 for a folder).
	Size int64
	// Modified is the server's modification time; also used for the
	// creation, access and change times, which a server does not have.
	Modified time.Time
	// Identity is what the provider wants back in callbacks about this
	// entry (at most MaxIdentity bytes).
	Identity []byte
	// Populated marks a folder whose children are all created already, so
	// Windows does not ask for its listing (CF_PLACEHOLDER_CREATE_FLAG_
	// DISABLE_ON_DEMAND_POPULATION). An empty server folder is created this
	// way.
	Populated bool
	// ReadOnly sets FILE_ATTRIBUTE_READONLY, for a grant without write.
	ReadOnly bool
}

func (p Placeholder) validate() error {
	if p.Name == "" {
		return errors.New("cloudfiles: placeholder without a name")
	}
	if len(p.Identity) > MaxIdentity {
		return fmt.Errorf("cloudfiles: identity of %q is %d bytes, the platform allows %d", p.Name, len(p.Identity), MaxIdentity)
	}
	if p.Size < 0 {
		return fmt.Errorf("cloudfiles: negative size for %q", p.Name)
	}
	return nil
}

// Process is the program that caused a callback, when the platform says
// (the connection asks for it).
type Process struct {
	PID       uint32
	ImagePath string
	// PackageName is set for a packaged (MSIX) program.
	PackageName string
}

// Request is what every callback carries about its file or folder.
type Request struct {
	// Path is the absolute local path (drive letter included).
	Path string
	// Identity is the placeholder's identity, copied out of the callback.
	Identity []byte
	// FileSize is the placeholder's logical size.
	FileSize int64
	Process  Process

	connKey     int64
	transferKey int64
	requestKey  int64
	fileID      int64
}

// DeleteInfo describes a delete Windows is about to do.
type DeleteInfo struct {
	Dir bool
	// Undelete is set when Windows is cancelling a delete it announced.
	Undelete bool
}

// RenameInfo describes a rename or move Windows is about to do. Target is
// the absolute destination path; TargetInScope is false for a move out of
// the sync root (which the provider should treat as a delete).
type RenameInfo struct {
	Dir           bool
	Target        string
	SourceInScope bool
	TargetInScope bool
}

// Provider is the sync engine as the platform sees it. Every method runs on
// a goroutine of its own, never on the platform's callback thread, so it may
// block on the network; the platform's 60-second timer is reset by every
// transfer the writer makes.
//
// Methods that return an error refuse the operation: the user sees the
// program's own "could not ..." for that file. The completion methods are
// notifications, delivered in the order Windows sent them.
type Provider interface {
	// FetchPlaceholders lists the folder at req.Path.
	FetchPlaceholders(ctx context.Context, req *Request) ([]Placeholder, error)
	// FetchData writes [offset, offset+length) of the file at req.Path to w,
	// in order. length is already clamped to the file's size.
	FetchData(ctx context.Context, req *Request, offset, length int64, w *DataWriter) error
	// Delete is asked before Windows deletes; nil allows it.
	Delete(ctx context.Context, req *Request, info DeleteInfo) error
	// Deleted is told after the delete really happened.
	Deleted(req *Request, info DeleteInfo)
	// Rename is asked before Windows renames or moves; nil allows it.
	Rename(ctx context.Context, req *Request, info RenameInfo) error
	// Renamed is told after the rename really happened; source is the old
	// absolute path and req.Path the new one.
	Renamed(req *Request, source string, dir bool)
	// Dehydrate is asked before Windows frees a file's space; nil allows it.
	// Only with ConnectOptions.DehydrateNotify.
	Dehydrate(ctx context.Context, req *Request) error
}

// NopProvider allows every change and has nothing to list or read. A real
// provider embeds it and overrides what it handles.
type NopProvider struct{}

func (NopProvider) FetchPlaceholders(context.Context, *Request) ([]Placeholder, error) {
	return nil, nil
}
func (NopProvider) FetchData(context.Context, *Request, int64, int64, *DataWriter) error {
	return errors.New("cloudfiles: no data")
}
func (NopProvider) Delete(context.Context, *Request, DeleteInfo) error { return nil }
func (NopProvider) Deleted(*Request, DeleteInfo)                       {}
func (NopProvider) Rename(context.Context, *Request, RenameInfo) error { return nil }
func (NopProvider) Renamed(*Request, string, bool)                     {}
func (NopProvider) Dehydrate(context.Context, *Request) error          { return nil }

// State is what a path is, as far as the platform is concerned.
type State struct {
	Placeholder bool // a cloud file or folder (has the reparse point)
	SyncRoot    bool
	InSync      bool
	// Partial is set for a file whose bytes are not (all) here, or a
	// folder whose listing is not here yet.
	Partial  bool
	Pinned   bool // "Always keep on this device"
	Unpinned bool // "Free up space" asked
	Identity []byte
	// OnDisk is how many bytes of the file are here.
	OnDisk int64
}

// SyncRoot is what registering a folder with Explorer needs.
type SyncRoot struct {
	// ID is the registration's id, `<provider>!<user SID>!<account>`. Build
	// it with RootID.
	ID string
	// Path is the folder (NTFS, absolute, not under %TEMP%).
	Path string
	// DisplayName is the name in Explorer's navigation pane. It is stored
	// under HKLM, readable by every user of the machine: keep it free of
	// personal data (no e-mail address).
	DisplayName string
	// Icon is "<path to exe or dll>,<index>".
	Icon string
	// Version is the provider's version; Explorer redraws when it changes.
	Version string
	// Identity is the provider's own bytes for the root (at most 64 KiB).
	Identity []byte
	// RecycleBinURI, when set, is what Explorer's "view online" / recycle bin
	// link opens (the server's trash).
	RecycleBinURI string
	// AutoDehydrate lets Windows free the space of in-sync, unpinned files
	// without the provider (HydrationPolicyModifier AutoDehydrationAllowed,
	// 1903 and later): Storage Sense, and CfDehydratePlaceholder called by
	// another process, which waited for ever without it (lab runs 3 and 4).
	AutoDehydrate bool
}

// RootInfo is what Registration reads back of a registered root.
type RootInfo struct {
	AutoDehydrate bool
}

// RootID builds a sync root id. The platform requires the three parts
// separated by '!' and none of them may contain '!'.
func RootID(provider, userSID, account string) (string, error) {
	for _, part := range []string{provider, userSID, account} {
		if part == "" {
			return "", errors.New("cloudfiles: empty part in sync root id")
		}
		for _, r := range part {
			if r == '!' || r == '\\' {
				return "", fmt.Errorf("cloudfiles: %q in sync root id part %q", r, part)
			}
		}
	}
	return provider + "!" + userSID + "!" + account, nil
}

// Populate is how a folder's listing is handed to Windows. The platform's
// documented way is one TRANSFER_PLACEHOLDERS answer; batches of several
// entries have been seen to leave corrupt metadata (error 363) on some
// builds, so the default sends the entries one per call. The spike runs all
// three on GitHub's runners and the result decides.
type Populate int

const (
	// PopulateOne answers with one TRANSFER_PLACEHOLDERS per entry.
	PopulateOne Populate = iota
	// PopulateBatch answers with a single TRANSFER_PLACEHOLDERS of all.
	PopulateBatch
	// PopulateCreate creates each entry with CfCreatePlaceholders (one per
	// call) and answers with an empty TRANSFER_PLACEHOLDERS.
	PopulateCreate
)

func (p Populate) String() string {
	switch p {
	case PopulateOne:
		return "one"
	case PopulateBatch:
		return "batch"
	case PopulateCreate:
		return "create"
	}
	return fmt.Sprintf("Populate(%d)", int(p))
}

// ParsePopulate is the inverse of String.
func ParsePopulate(s string) (Populate, error) {
	for _, p := range []Populate{PopulateOne, PopulateBatch, PopulateCreate} {
		if p.String() == s {
			return p, nil
		}
	}
	return 0, fmt.Errorf("cloudfiles: populate mode %q (one, batch or create)", s)
}

// ConnectOptions tune a connection; the zero value is what filex uses.
type ConnectOptions struct {
	Populate Populate
	// Block is DataWriter's block size (DefaultBlock when 0).
	Block int
	// Log, when set, is told about every callback and every failed
	// platform call (event name, then key/value pairs).
	Log func(event string, kv ...any)
	// DehydrateNotify asks Windows to tell the provider before it frees a
	// file's space (NOTIFY_DEHYDRATE, answered by Provider.Dehydrate).
	// ⚠ Off unless a provider has to refuse: with it on, a
	// CfDehydratePlaceholder from another process waited for ever after
	// the answer was sent (lab run 3, x64 and arm64). The provider's own
	// dehydrations, which "Free up space" goes through, are never announced.
	DehydrateNotify bool
}

// UpdateOptions say what UpdatePlaceholder does besides new metadata.
type UpdateOptions struct {
	// Dehydrate drops the local bytes (the server copy changed).
	Dehydrate bool
	// MarkInSync / ClearInSync set the in-sync state with the update.
	MarkInSync  bool
	ClearInSync bool
	// KeepMetadata leaves size, times and attributes as they are and
	// changes only the identity (and the flags above).
	KeepMetadata bool
	// Populated marks a folder fully listed: Windows stops asking for it.
	Populated bool
}

// Pin is a placeholder's pin state (CF_PIN_STATE).
type Pin int

const (
	PinUnspecified Pin = 0
	// PinPinned is "Always keep on this device".
	PinPinned Pin = 1
	// PinUnpinned is "Free up space".
	PinUnpinned Pin = 2
	PinExcluded Pin = 3
	PinInherit  Pin = 4
)
