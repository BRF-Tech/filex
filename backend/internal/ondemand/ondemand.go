// Package ondemand is the engine half of Files On-Demand (design:
// docs/handovers/2026-12-09-files-on-demand-design.md, sections 7.3-7.5):
// it answers the Cloud Files platform's callbacks for one on-demand pair,
// keeps the placeholder tree in step with the server, and turns what people
// do in Explorer (open, rename, move, delete, edit, keep, free up space)
// into server operations.
//
// It talks to the server through Remote and to Windows through Platform,
// two narrow interfaces: the CLI adapts cliclient and internal/cloudfiles to
// them, and the tests use an in-memory server and a fake platform on any OS.
//
// The rules are folder sync's: nothing local is deleted because the server
// says so unless the local copy is exactly what the server had (in sync or
// never downloaded); an edit beats a delete; when both sides changed, both
// are kept; a delete here goes to the server's trash.
package ondemand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
)

// Entry is one item of a server listing.
type Entry struct {
	Name  string
	ID    string
	Dir   bool
	Size  int64
	MTime int64 // ms since the epoch, as the listing reports it
	// E2E marks an end-to-end encrypted folder or file: not shown in the MVP.
	E2E bool
}

// Listing is a server folder's listing.
type Listing struct {
	Entries []Entry
	// ReadOnly: the account may read but not write here.
	ReadOnly bool
}

// ErrNotFound is what a Remote returns for a path the server does not have.
var ErrNotFound = errors.New("ondemand: not on the server")

// ErrRefused is what a Remote wraps a refusal that will not pass with
// time in (the name is taken, the account may not): the operation is
// dropped, and the server's view puts the local tree back.
var ErrRefused = errors.New("ondemand: refused by the server")

// ErrTaken is the ErrRefused of a name that is taken.
var ErrTaken = fmt.Errorf("%w: the name is taken", ErrRefused)

// ErrChanged is what Remote.Upload returns when its precondition failed: the
// server's file is no longer the one this computer last saw.
var ErrChanged = errors.New("ondemand: the file changed on the server")

// Remote is the server, as narrow as the engine needs it.
type Remote interface {
	List(ctx context.Context, remote string) (*Listing, error)
	Stat(ctx context.Context, remote string) (*Entry, error)
	ReadRange(ctx context.Context, remote string, offset, length int64) ([]byte, error)
	// Upload writes localPath to remote; expect is "" (unconditional),
	// "none" (must not exist) or "<size>:<mtime-ms>" (must still be that).
	Upload(ctx context.Context, localPath, remote, expect string) (*Entry, error)
	Mkdir(ctx context.Context, remote string) error
	Move(ctx context.Context, from, to string) error
	Remove(ctx context.Context, remote string) error
	// ConflictKept says that both versions of remote were kept, the second as
	// name in the same folder, for the person who saved it before to be told.
	// theirsIsCopy: the second one is theirs. Best effort, it answers nothing.
	ConflictKept(ctx context.Context, remote, name string, theirsIsCopy bool)
}

// Platform is the Cloud Files platform as the engine uses it; System is the
// real one.
type Platform interface {
	CreatePlaceholder(dir string, p cloudfiles.Placeholder) error
	UpdatePlaceholder(path string, p cloudfiles.Placeholder, opt cloudfiles.UpdateOptions) error
	SetInSync(path string, inSync bool) error
	Hydrate(path string) error
	Dehydrate(path string) error
	State(path string) (cloudfiles.State, error)
	Convert(path string, identity []byte, markInSync, dehydrate bool) error
	SetPin(path string, pin cloudfiles.Pin, recurse bool) error
}

// System is the Platform of internal/cloudfiles.
type System struct{}

func (System) CreatePlaceholder(dir string, p cloudfiles.Placeholder) error {
	return cloudfiles.CreatePlaceholder(dir, p)
}
func (System) UpdatePlaceholder(path string, p cloudfiles.Placeholder, opt cloudfiles.UpdateOptions) error {
	return cloudfiles.UpdatePlaceholder(path, p, opt)
}
func (System) SetInSync(path string, inSync bool) error    { return cloudfiles.SetInSync(path, inSync) }
func (System) Hydrate(path string) error                   { return cloudfiles.Hydrate(path) }
func (System) Dehydrate(path string) error                 { return cloudfiles.Dehydrate(path) }
func (System) State(path string) (cloudfiles.State, error) { return cloudfiles.GetState(path) }
func (System) Convert(path string, identity []byte, markInSync, dehydrate bool) error {
	return cloudfiles.Convert(path, identity, markInSync, dehydrate)
}
func (System) SetPin(path string, pin cloudfiles.Pin, recurse bool) error {
	return cloudfiles.SetPin(path, pin, recurse)
}

// Identity is what each placeholder carries (CF file identity): the item's
// name ON THE SERVER, which differs from the local name when Windows cannot
// hold it, and the server signature it was made from. It deliberately holds
// no path: a folder renamed or moved here does not make its children's
// identities stale, because a remote path is always rebuilt from the local
// tree (Provider.remoteOf).
type Identity struct {
	V     int    `json:"v"`
	Name  string `json:"n"`
	ID    string `json:"i,omitempty"`
	Dir   bool   `json:"d,omitempty"`
	Size  int64  `json:"s,omitempty"`
	MTime int64  `json:"m,omitempty"`
	// RO: the folder holding it is read-only for this account, so it may
	// not be renamed, moved or deleted here.
	RO bool `json:"r,omitempty"`
}

const identityVersion = 1

// identityOf is the identity of a listed entry.
func identityOf(e Entry, readOnly bool) Identity {
	return Identity{V: identityVersion, Name: e.Name, ID: e.ID, Dir: e.Dir, Size: e.Size, MTime: e.MTime, RO: readOnly}
}

// Encode is the identity's bytes; it fails past the platform's limit.
func (id Identity) Encode() ([]byte, error) {
	id.V = identityVersion
	b, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	if len(b) > cloudfiles.MaxIdentity {
		return nil, fmt.Errorf("ondemand: identity of %q is %d bytes, the platform holds %d", id.Name, len(b), cloudfiles.MaxIdentity)
	}
	return b, nil
}

// DecodeIdentity reads an identity Encode wrote.
func DecodeIdentity(b []byte) (Identity, error) {
	var id Identity
	if len(b) == 0 {
		return id, errors.New("ondemand: placeholder without an identity")
	}
	if err := json.Unmarshal(b, &id); err != nil {
		return id, fmt.Errorf("ondemand: identity: %w", err)
	}
	if id.V != identityVersion {
		return id, fmt.Errorf("ondemand: identity version %d", id.V)
	}
	return id, nil
}

// Expect is the upload precondition that says "the server still has what
// this placeholder was made from".
func (id Identity) Expect() string { return fmt.Sprintf("%d:%d", id.Size, id.MTime) }

// sameSignature reports whether e is what id was made from.
func (id Identity) sameSignature(e Entry) bool {
	return id.Dir == e.Dir && (id.Dir || (id.Size == e.Size && id.MTime == e.MTime))
}

// placeholderFor builds the platform placeholder for a listed entry under
// its local name.
func placeholderFor(local string, e Entry, readOnly bool) (cloudfiles.Placeholder, error) {
	b, err := identityOf(e, readOnly).Encode()
	if err != nil {
		return cloudfiles.Placeholder{}, err
	}
	p := cloudfiles.Placeholder{Name: local, Dir: e.Dir, Identity: b, Modified: time.UnixMilli(e.MTime)}
	if !e.Dir {
		p.Size = e.Size
		p.ReadOnly = readOnly
	}
	return p, nil
}

// Event is something the engine reports: one line of `filex sync run
// --json` (code + params; the CLI words it in the person's language).
type Event struct {
	Code   string
	Path   string // local path, when there is one
	Params map[string]any
	// Err is the server's answer behind an "ondemand.op_dropped".
	Err error `json:"-"`
}
