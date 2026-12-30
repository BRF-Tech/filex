package smbserve

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/rpc"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/state"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// open is one handle the client holds.
type open struct {
	id   wire.FileID
	conn *conn
	tree *tree

	io     sync.RWMutex // Shared by whatever uses the handle, exclusive to close
	closed bool
	gone   chan struct{} // Closed when the handle is

	isDir  bool
	access uint32
	handle *state.Handle

	fileMu sync.Mutex
	file   File
	// lazy is a file opened for reading by a client that asked for whatever it
	// may do (MAXIMUM_ALLOWED). It is opened for writing when it writes: until
	// then the document would be marked as being edited for nothing.
	lazy   bool
	before File // The one it was read through until then

	pipeMu sync.Mutex
	pipe   *rpc.Pipe

	dirMu      sync.Mutex
	dirEntries []dirEntry
	dirPos     int
	dirPattern string
	dirLoaded  bool
	dirSent    bool

	metaMu sync.Mutex
	dirty  bool
	watch  *watch // Once the folder got a CHANGE_NOTIFY

	lease *lease // Guarded by leases.mu
}

const (
	dataRead  = wire.FileReadData | wire.FileExecute
	dataWrite = wire.FileWriteData | wire.FileAppendData
)

// getPath returns where the file is now. It lives in the shared table, so that
// a rename through any handle reaches them all.
func (o *open) getPath() string { return o.handle.Path() }

// reader is the file to read from, nil for a handle that has none.
func (o *open) reader() File {
	o.fileMu.Lock()
	defer o.fileMu.Unlock()
	return o.file
}

// writer is the file to write to.
func (o *open) writer() (File, error) {
	o.fileMu.Lock()
	defer o.fileMu.Unlock()
	if !o.lazy || o.file == nil {
		return o.file, nil
	}
	f, err := o.tree.share.Open(o.getPath(), os.O_RDWR)
	if err != nil {
		return nil, err
	}
	// ⚠ The one for reading stays open until the handle closes: a read may be on
	// its way through it, and it keeps the file at the version it was opened at.
	o.before, o.file, o.lazy = o.file, f, false
	return f, nil
}

// info is the file or folder as this handle sees it.
func (o *open) info() (FileInfo, error) {
	if f := o.reader(); f != nil {
		info := f.Stat()
		info.Name = baseName(o.getPath())
		return info, nil
	}
	return o.stat(o.getPath())
}

func (o *open) stat(p string) (FileInfo, error) {
	if base, stream, ok := splitStreamPath(p); ok {
		return o.tree.share.streams.stat(base, stream)
	}
	info, err := o.tree.share.Stat(p)
	info.Name = baseName(p)
	return info, err
}

func maximalAccess(s Share) uint32 {
	if s.ReadOnly() {
		return wire.ReadOnlyAccess
	}
	return wire.FileAllAccess
}

func expandAccess(desired, maximal uint32) uint32 {
	const generic = wire.GenericAll | wire.GenericRead | wire.GenericWrite | wire.GenericExecute | wire.MaximumAllowed
	out := desired &^ generic
	if desired&wire.GenericAll != 0 {
		out |= wire.FileAllAccess
	}
	if desired&wire.GenericRead != 0 {
		out |= wire.FileGenericRead
	}
	if desired&wire.GenericWrite != 0 {
		out |= wire.FileGenericWrite
	}
	if desired&wire.GenericExecute != 0 {
		out |= wire.FileGenericExecute
	}
	if desired&wire.MaximumAllowed != 0 {
		out |= maximal
	}
	return out
}

// register makes an open reachable by the client.
func (c *conn) register(r *request, o *open) uint32 {
	var id wire.FileID
	if _, err := rand.Read(id[:8]); err != nil {
		return wire.StatusInternalError
	}
	binary.LittleEndian.PutUint64(id[8:], c.srv.fileSeq.Add(1))
	if c.srv.opens.Add(1) > maxOpens {
		c.srv.opens.Add(-1)
		return wire.StatusInsufficientResources
	}

	sess := r.sess
	sess.mu.Lock()
	defer sess.mu.Unlock()
	// ⚠ The session may have ended while the file was being opened. Nobody
	// would close it then.
	if !sess.valid || sess.trees[r.tree.id] != r.tree {
		c.srv.opens.Add(-1)
		return wire.StatusNetworkNameDeleted
	}
	o.id = id
	sess.opens[o.id] = o
	r.chain.fileID = o.id
	r.chain.hasFile = true
	return wire.StatusOK
}

// errAgain is a CREATE that met another one making the same file.
const errAgain = ^uint32(0)

func (c *conn) handleCreate(r *request) *response {
	q, err := wire.ParseCreate(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter)
	}
	if r.tree.isIPC() {
		return c.createPipe(r, q)
	}
	var lq *leaseRequest
	for _, ctx := range q.Contexts {
		switch ctx.Name {
		case wire.ContextDurableRecon, wire.ContextDurableRecon2:
			// Handles that outlive their connection are not granted
			return errorResponse(wire.StatusObjectNameNotFound)
		case wire.ContextLease:
			if q.OplockLevel == oplockLevelLease {
				var ok bool
				if lq, ok = parseLeaseRequest(ctx.Data); !ok {
					return errorResponse(wire.StatusInvalidParameter)
				}
			}
		}
	}
	if q.DesiredAccess&wire.AccessSystemSec != 0 {
		return errorResponse(wire.StatusPrivilegeNotHeld)
	}
	if q.Options&wire.OptionDirectory != 0 && q.Options&wire.OptionNonDirectory != 0 || q.Disposition > wire.DispositionOverwriteIf {
		return errorResponse(wire.StatusInvalidParameter)
	}
	rel, stream, status := parsePathStream(q.Name)
	if status != wire.StatusOK {
		return errorResponse(status)
	}

	for try := 0; ; try++ {
		res, status := c.create(r, q, lq, rel, stream)
		if status == wire.StatusOK {
			return res
		}
		if status != errAgain {
			return errorResponse(status)
		}
		if try >= 100 {
			return errorResponse(wire.StatusSharingViolation)
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-c.done:
			return errorResponse(wire.StatusNetworkNameDeleted)
		}
	}
}

// lookUp finds what a CREATE names.
func (c *conn) lookUp(share *Served, q *wire.CreateRequest, rel, stream string) (resolved, uint32) {
	res, err := resolve(share, share.names, rel)
	if err != nil {
		return res, statusOf(err)
	}
	if stream == "" {
		return res, wire.StatusOK
	}
	// A stream needs its file or folder; then it is a file of its own
	if !res.exists {
		if res.parentExists {
			return res, wire.StatusObjectNameNotFound
		}
		return res, wire.StatusObjectPathNotFound
	}
	if q.Options&wire.OptionDirectory != 0 {
		return res, wire.StatusNotADirectory
	}
	info, err := share.streams.stat(res.path, stream)
	return resolved{path: streamPath(res.path, stream), info: info, exists: err == nil, parentExists: true}, wire.StatusOK
}

// create opens what a CREATE names, or makes it.
func (c *conn) create(r *request, q *wire.CreateRequest, lq *leaseRequest, rel, stream string) (*response, uint32) {
	share := r.tree.share
	res, status := c.lookUp(share, q, rel, stream)
	if status != wire.StatusOK {
		return nil, status
	}
	maximal := maximalAccess(share)
	access := expandAccess(q.DesiredAccess, maximal)
	if access&^maximal != 0 {
		return nil, wire.StatusAccessDenied
	}

	// What the disposition means for this file
	action := wire.ActionOpened
	create, truncate := false, false
	switch q.Disposition {
	case wire.DispositionOpen:
	case wire.DispositionCreate:
		if res.exists {
			return nil, wire.StatusObjectNameCollision
		}
		create = true
	case wire.DispositionOpenIf:
		create = !res.exists
	case wire.DispositionOverwrite:
		action, truncate = wire.ActionOverwritten, res.exists
	case wire.DispositionOverwriteIf:
		action, create, truncate = wire.ActionOverwritten, !res.exists, res.exists
	case wire.DispositionSupersede:
		action, create, truncate = wire.ActionSuperseded, !res.exists, res.exists
	}
	if create {
		action = wire.ActionCreated
	}
	if !res.exists && !res.parentExists {
		return nil, wire.StatusObjectPathNotFound
	}
	if !res.exists && !create {
		return nil, wire.StatusObjectNameNotFound
	}
	if (create || truncate) && maximal != wire.FileAllAccess {
		return nil, wire.StatusAccessDenied
	}

	isDir := res.exists && res.info.IsDir
	wantDir := q.Options&wire.OptionDirectory != 0
	switch {
	case isDir && (truncate || q.Options&wire.OptionNonDirectory != 0):
		return nil, wire.StatusFileIsADirectory
	case res.exists && !isDir && wantDir:
		return nil, wire.StatusNotADirectory
	}
	if create {
		isDir = wantDir
	}
	deleteOnClose := q.Options&wire.OptionDeleteOnCLS != 0
	if deleteOnClose && (access&wire.AccessDelete == 0 || res.path == "") {
		return nil, wire.StatusAccessDenied
	}

	key := fileKey(res.path)
	handle, first, status := share.files.Open(key, res.path, access, q.ShareAccess)
	if status != wire.StatusOK {
		return nil, status
	}
	if create && !first {
		// Somebody else is making it, or has it open since it was looked up
		handle.Close()
		return nil, errAgain
	}

	o := &open{
		conn: c, tree: r.tree, gone: make(chan struct{}),
		isDir: isDir, access: access, handle: handle, dirty: create || truncate,
	}
	base, _, _ := splitStreamPath(res.path)
	share.streams.retain(base)
	if st := c.materialize(o, q, create, truncate); st != wire.StatusOK {
		share.streams.released(base)
		handle.Close()
		if st == wire.StatusObjectNameNotFound && res.exists && stream == "" {
			switch q.Disposition {
			case wire.DispositionOpenIf, wire.DispositionOverwriteIf, wire.DispositionSupersede:
				// Somebody moved it away since it was looked up. The program
				// asked for a new one in that case, not for an error.
				share.names.forget(dirName(res.path))
				return nil, errAgain
			}
		}
		return nil, st
	}
	if create {
		share.names.forget(dirName(res.path))
		share.numbers.made(res.path)
		share.watches.changed(res.path, actionAdded, nameKind(isDir))
	} else if truncate {
		share.leases.changed(key, nil)
		share.watches.changed(res.path, actionModified, notifySize|notifyLastWrite)
	}
	if deleteOnClose {
		handle.SetDeleteOnClose()
	}

	info := res.info
	if create || o.reader() != nil {
		var err error
		if info, err = o.info(); err != nil {
			_ = c.srv.closeOpen(o)
			return nil, statusOf(err)
		}
	}
	info.Name = baseName(res.path)
	if st := c.register(r, o); st != wire.StatusOK {
		_ = c.srv.closeOpen(o)
		return nil, st
	}
	if lq != nil && !isDir && stream == "" {
		share.leases.grant(o, lq, info)
	}
	return &response{body: c.createBody(o, res.path, info, action, q, lq)}, wire.StatusOK
}

func nameKind(isDir bool) uint32 {
	if isDir {
		return notifyDirName
	}
	return notifyFileName
}

// materialize does the actual file system work of a CREATE.
func (c *conn) materialize(o *open, q *wire.CreateRequest, create, truncate bool) uint32 {
	share, p := o.tree.share, o.getPath()
	if o.isDir {
		if create {
			return statusOf(share.Mkdir(p))
		}
		return wire.StatusOK
	}
	if o.access&(dataRead|dataWrite) == 0 && !create && !truncate {
		// An attributes only open needs no file
		return wire.StatusOK
	}
	var err error
	if base, stream, ok := splitStreamPath(p); ok {
		o.file, err = share.streams.open(base, stream, create, truncate)
		return statusOf(err)
	}
	// Whoever asks for as much as there is has not said that it will write
	explicit := expandAccess(q.DesiredAccess&^wire.MaximumAllowed, 0)
	switch {
	case create:
		o.file, err = share.Create(p)
	case truncate:
		o.file, err = share.Open(p, os.O_RDWR|os.O_TRUNC)
	case explicit&dataWrite != 0:
		o.file, err = share.Open(p, os.O_RDWR)
	default:
		o.file, err = share.Open(p, os.O_RDONLY)
		o.lazy = o.access&dataWrite != 0
	}
	if err != nil {
		o.file = nil
	}
	return statusOf(err)
}

func attributesOf(info FileInfo) uint32 {
	a := wire.AttrArchive
	if info.IsDir {
		a = wire.AttrDirectory
	}
	if strings.HasPrefix(info.Name, ".") && info.Name != "." && info.Name != ".." {
		a |= wire.AttrHidden
	}
	return a
}

func allocationOf(size int64) uint64 {
	return (uint64(size) + 4095) &^ 4095
}

func (c *conn) createBody(o *open, p string, info FileInfo, action uint32, q *wire.CreateRequest, lq *leaseRequest) []byte {
	const fixed = 88
	leaseReply := o.tree.share.leases.reply(o, lq)
	w := wire.NewWriter(fixed + 96)
	w.U16(89)
	if leaseReply != nil {
		w.U8(oplockLevelLease)
	} else {
		w.U8(0)
	}
	w.U8(0)
	w.U32(action)
	putTimes(w, info)
	w.U64(allocationOf(info.Size))
	w.U64(uint64(info.Size))
	w.U32(attributesOf(info))
	w.U32(0)
	w.Bytes(o.id[:])

	contexts := createContexts(o.tree.share, p, q, leaseReply)
	if len(contexts) == 0 {
		w.U32(0)
		w.U32(0)
		return w.B
	}
	w.U32(wire.HeaderSize + fixed)
	w.U32(uint32(len(contexts)))
	w.Bytes(contexts)
	return w.B
}

// createContexts answers MxAc, QFid and a lease request. A request with no
// answer is one the server declined.
func createContexts(share *Served, p string, q *wire.CreateRequest, leaseReply []byte) []byte {
	type reply struct {
		name string
		data []byte
	}
	replies := []reply{}
	for _, ctx := range q.Contexts {
		switch ctx.Name {
		case wire.ContextMaximalAccess:
			w := wire.NewWriter(8)
			w.U32(0)
			w.U32(maximalAccess(share))
			replies = append(replies, reply{ctx.Name, w.B})
		case wire.ContextQueryOnDiskID:
			w := wire.NewWriter(32)
			w.U64(share.numbers.at(p))
			w.U64(volumeSerial(share))
			w.Zero(16)
			replies = append(replies, reply{ctx.Name, w.B})
		case wire.ContextLease:
			if leaseReply != nil {
				replies = append(replies, reply{ctx.Name, leaseReply})
				leaseReply = nil
			}
		}
	}

	w := wire.NewWriter(64)
	for i, rep := range replies {
		start := w.Len()
		w.U32(0) // Next, filled in below
		w.U16(16)
		w.U16(uint16(len(rep.name)))
		w.U16(0)
		w.U16(24)
		w.U32(uint32(len(rep.data)))
		w.Bytes([]byte(rep.name))
		w.Zero(4)
		w.Bytes(rep.data)
		if i < len(replies)-1 {
			w.Align(8)
			binary.LittleEndian.PutUint32(w.B[start:], uint32(w.Len()-start))
		}
	}
	return w.B
}

func (c *conn) createPipe(r *request, q *wire.CreateRequest) *response {
	name := strings.ToLower(strings.TrimPrefix(q.Name, `\`))
	pipe, ok := rpc.NewPipe(name, c.srv.rpcEnv())
	if !ok {
		return errorResponse(wire.StatusObjectNameNotFound)
	}
	o := &open{conn: c, tree: r.tree, gone: make(chan struct{}), pipe: pipe, access: wire.FileAllAccess}
	if st := c.register(r, o); st != wire.StatusOK {
		return errorResponse(st)
	}

	const fixed = 88
	w := wire.NewWriter(fixed)
	w.U16(89)
	w.U8(0)
	w.U8(0)
	w.U32(wire.ActionOpened)
	w.Zero(32) // Four times
	w.U64(4096)
	w.U64(0)
	w.U32(wire.AttrNormal)
	w.U32(0)
	w.Bytes(o.id[:])
	w.U32(0)
	w.U32(0)
	return &response{body: w.B}
}

func (c *conn) handleClose(r *request) *response {
	flags, id, err := wire.ParseClose(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter)
	}
	o, status := r.open(id)
	if status != wire.StatusOK {
		return errorResponse(status)
	}
	if o = r.sess.take(o.id); o == nil {
		return errorResponse(wire.StatusFileClosed)
	}
	p := ""
	if o.pipe == nil {
		p = o.getPath()
	}
	// ⚠ This is where what was written is uploaded. The client must hear of it
	// when that fails: the data is not where it thinks it is.
	if err := c.srv.closeOpen(o); err != nil {
		return errorResponse(statusOf(err))
	}

	// Asked after the close, so that the answer has the date the upload got
	w := wire.NewWriter(60)
	w.U16(60)
	if flags&wire.CloseFlagPostQuery != 0 && o.pipe == nil {
		if info, err := o.stat(p); err == nil {
			w.U16(wire.CloseFlagPostQuery)
			w.U32(0)
			putTimes(w, info)
			w.U64(allocationOf(info.Size))
			w.U64(uint64(info.Size))
			w.U32(attributesOf(info))
		}
	}
	if w.Len() < 60 {
		w.Zero(60 - w.Len())
	}
	return &response{body: w.B}
}

// closeOpen ends an open. It waits for whatever still uses the handle, so a
// file is never closed under a request that is reading it.
func (s *Server) closeOpen(o *open) error {
	o.io.Lock()
	defer o.io.Unlock()
	if o.closed {
		return nil
	}
	o.closed = true
	close(o.gone)
	if o.id != (wire.FileID{}) {
		s.opens.Add(-1)
	}
	if o.pipe != nil {
		return nil
	}
	s.endWatch(o)
	share := o.tree.share
	p, key := o.getPath(), o.handle.Key()

	// ⚠ Deleted before it is closed: closing uploads what was written, and a
	// file that goes with its last handle, which is what programs keep beside a
	// document, would be on the server for a moment.
	var gone, failed error
	deleted := false
	if o.handle.DeletesNow() {
		gone = s.remove(o, p)
		deleted = gone == nil || errors.Is(gone, os.ErrNotExist)
	}
	if f := o.reader(); f != nil {
		failed = f.Close()
	}
	if o.before != nil {
		_ = o.before.Close() // Nothing was written through it
	}
	if o.handle.Close() && !deleted && gone == nil {
		// The last of the others went meanwhile
		gone = s.remove(o, p)
		deleted = gone == nil || errors.Is(gone, os.ErrNotExist)
	}
	share.leases.release(o)
	base, stream, isStream := splitStreamPath(p)
	share.streams.released(base)
	if deleted {
		if !isStream {
			share.names.forget(dirName(p))
			share.watches.changed(p, actionRemoved, nameKind(o.isDir))
		} else {
			share.streams.remove(base, stream)
		}
		return nil
	}
	o.metaMu.Lock()
	dirty := o.dirty
	o.metaMu.Unlock()
	if dirty && failed == nil {
		share.leases.changed(key, o)
		share.watches.changed(p, actionModified, notifySize|notifyLastWrite)
	}
	if gone != nil && !errors.Is(gone, os.ErrNotExist) {
		return gone
	}
	return failed
}

func (s *Server) remove(o *open, p string) error {
	if isStreamPath(p) {
		return nil
	}
	return o.tree.share.Remove(p)
}
