//go:build windows && (amd64 || arm64)

package cloudfiles

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// The callback side. The platform calls a registered function on one of its
// own thread-pool threads; that function copies what it needs out of the
// callback's structures (they are only valid during the call), then hands
// the work to a goroutine and returns at once. Answers go back through
// CfExecute from that goroutine, keyed by the connection, transfer and
// request keys the callback carried.

var (
	cbOnce   sync.Once
	cbTables [2][]cfCallbackRegistration // [0] without NOTIFY_DEHYDRATE, [1] with

	conns      sync.Map // uintptr connection id -> *Conn
	nextConnID atomic.Uintptr
)

// handled is the set of callbacks this package registers.
var handled = []int32{
	cfCallbackTypeFetchData,
	cfCallbackTypeCancelFetchData,
	cfCallbackTypeFetchPlaceholders,
	cfCallbackTypeCancelFetchPlaceholders,
	cfCallbackTypeNotifyDehydrate,
	cfCallbackTypeNotifyDelete,
	cfCallbackTypeNotifyDeleteCompletion,
	cfCallbackTypeNotifyRename,
	cfCallbackTypeNotifyRenameCompletion,
}

// callbackTable builds the CF_CALLBACK_REGISTRATION tables once per
// process: syscall.NewCallback slots are a limited, never-freed resource, so
// the functions are shared by every connection and find theirs through the
// callback context. dehydrate says whether the table asks for
// NOTIFY_DEHYDRATE (ConnectOptions.DehydrateNotify).
func callbackTable(dehydrate bool) *cfCallbackRegistration {
	cbOnce.Do(func() {
		for _, t := range handled {
			t := t
			cb := syscall.NewCallback(func(info *cfCallbackInfo, params unsafe.Pointer) uintptr {
				onCallback(t, info, params)
				return 0
			})
			reg := cfCallbackRegistration{Type: t, Callback: cb}
			cbTables[1] = append(cbTables[1], reg)
			if t != cfCallbackTypeNotifyDehydrate {
				cbTables[0] = append(cbTables[0], reg)
			}
		}
		end := cfCallbackRegistration{Type: cfCallbackTypeNone}
		cbTables[0] = append(cbTables[0], end)
		cbTables[1] = append(cbTables[1], end)
	})
	if dehydrate {
		return &cbTables[1][0]
	}
	return &cbTables[0][0]
}

// Conn is a connection to a registered sync root: while it is open, Windows
// asks its Provider for listings and bytes.
type Conn struct {
	id       uintptr
	key      int64
	root     string
	p        Provider
	opt      ConnectOptions
	ctx      context.Context
	stop     context.CancelFunc
	notify   chan func()
	loopDone chan struct{}

	mu      sync.Mutex
	closing bool
	wg      sync.WaitGroup
	work    map[int64][]*pending // by transfer key
	deletes map[int64]DeleteInfo // by file id, NOTIFY_DELETE until its completion
}

type pending struct {
	offset, end int64 // end < 0: to the end; a listing has offset -1
	cancel      context.CancelFunc
}

// Connect connects to the sync root at root (registered already) and serves
// p until Close.
func Connect(root string, p Provider, opt ConnectOptions) (*Conn, error) {
	if err := loadAPI(); err != nil {
		return nil, err
	}
	path, err := utf16Ptr(root)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	c := &Conn{
		id:       nextConnID.Add(1),
		root:     root,
		p:        p,
		opt:      opt,
		ctx:      ctx,
		stop:     stop,
		notify:   make(chan func(), 256),
		loopDone: make(chan struct{}),
		work:     map[int64][]*pending{},
		deletes:  map[int64]DeleteInfo{},
	}
	conns.Store(c.id, c)
	go c.notifyLoop()

	var key int64
	flags := uintptr(cfConnectFlagRequireProcessInfo | cfConnectFlagRequireFullFilePath | cfConnectFlagBlockSelfImplicitHydration)
	r, _, _ := procCfConnectSyncRoot.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(callbackTable(c.opt.DehydrateNotify))), c.id, flags, uintptr(unsafe.Pointer(&key)))
	if err := hresult(r); err != nil {
		conns.Delete(c.id)
		stop()
		<-c.loopDone
		return nil, fmt.Errorf("cloudfiles: connect %s: %w", root, err)
	}
	c.key = key
	return c, nil
}

// Close disconnects. Requests in flight are cancelled; Windows fails what
// they had not finished.
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return nil
	}
	c.closing = true
	c.mu.Unlock()

	err := bounded(OpLimit, "disconnect "+c.root, func() error {
		r, _, _ := procCfDisconnectSyncRoot.Call(uintptr(c.key))
		return hresult(r)
	})
	conns.Delete(c.id)
	c.stop()
	c.wg.Wait()
	<-c.loopDone
	if err != nil {
		return fmt.Errorf("cloudfiles: disconnect %s: %w", c.root, err)
	}
	return nil
}

func (c *Conn) log(event string, kv ...any) {
	if c.opt.Log != nil {
		c.opt.Log(event, kv...)
	}
}

// notifyLoop runs the completion notifications one at a time, in the order
// Windows sent them.
func (c *Conn) notifyLoop() {
	defer close(c.loopDone)
	for {
		select {
		case f := <-c.notify:
			c.safely("notify", f)
		case <-c.ctx.Done():
			for {
				select {
				case f := <-c.notify:
					c.safely("notify", f)
				default:
					return
				}
			}
		}
	}
}

func (c *Conn) enqueue(f func()) {
	select {
	case c.notify <- f:
	case <-c.ctx.Done():
	}
}

func (c *Conn) safely(what string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			c.log("panic", "in", what, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
		}
	}()
	f()
}

// spawn runs f on a goroutine of its own, tracked for Close; it refuses
// once Close has begun.
func (c *Conn) spawn(what string, f func()) bool {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return false
	}
	c.wg.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.wg.Done()
		c.safely(what, f)
	}()
	return true
}

func (c *Conn) track(transferKey int64, p *pending) {
	c.mu.Lock()
	c.work[transferKey] = append(c.work[transferKey], p)
	c.mu.Unlock()
}

func (c *Conn) untrack(transferKey int64, p *pending) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.work[transferKey]
	for i, q := range list {
		if q == p {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(c.work, transferKey)
	} else {
		c.work[transferKey] = list
	}
}

// cancel cancels the work on transferKey that overlaps [offset,
// offset+length); a listing (offset -1) is matched by offset -1.
func (c *Conn) cancel(transferKey, offset, length int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, p := range c.work[transferKey] {
		if offset < 0 {
			if p.offset < 0 {
				p.cancel()
				n++
			}
			continue
		}
		if p.offset < 0 {
			continue
		}
		end := offset + length
		if length < 0 || p.end < 0 || (p.offset < end && offset < p.end) {
			p.cancel()
			n++
		}
	}
	return n
}

// onCallback runs on the platform's thread.
func onCallback(t int32, info *cfCallbackInfo, params unsafe.Pointer) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "cloudfiles: panic in callback %d: %v\n%s", t, r, debug.Stack())
		}
	}()
	v, ok := conns.Load(info.CallbackContext)
	if !ok {
		return
	}
	c := v.(*Conn)
	vol := utf16String(info.VolumeDosName)
	if vol == "" {
		vol = strings.TrimSuffix(utf16String(info.VolumeGuidName), `\`)
	}
	req := &Request{
		Path:        joinVolume(vol, utf16String(info.NormalizedPath)),
		FileSize:    info.FileSize,
		connKey:     info.ConnectionKey,
		transferKey: info.TransferKey,
		requestKey:  info.RequestKey,
		fileID:      info.FileId,
	}
	if info.FileIdentity != nil && info.FileIdentityLength > 0 {
		req.Identity = append([]byte(nil), unsafe.Slice((*byte)(info.FileIdentity), info.FileIdentityLength)...)
	}
	if pi := info.ProcessInfo; pi != nil {
		req.Process = Process{PID: pi.ProcessId, ImagePath: utf16String(pi.ImagePath), PackageName: utf16String(pi.PackageName)}
	}
	u := paramsUnion(params)

	switch t {
	case cfCallbackTypeFetchData:
		fp := (*cfFetchDataParams)(u)
		off, length := fp.RequiredFileOffset, fp.RequiredLength
		c.log("fetch_data", "path", req.Path, "offset", off, "length", length, "size", req.FileSize, "explicit", fp.Flags&cfCallbackFetchDataFlagExplicitHydration != 0, "pid", req.Process.PID, "image", req.Process.ImagePath)
		c.startFetchData(req, off, length)

	case cfCallbackTypeCancelFetchData:
		cp := (*cfCancelParams)(u)
		n := c.cancel(req.transferKey, cp.FileOffset, cp.Length)
		c.log("cancel_fetch_data", "path", req.Path, "offset", cp.FileOffset, "length", cp.Length, "cancelled", n)

	case cfCallbackTypeFetchPlaceholders:
		pp := (*cfFetchPlaceholdersParams)(u)
		c.log("fetch_placeholders", "path", req.Path, "pattern", utf16String(pp.Pattern), "pid", req.Process.PID, "image", req.Process.ImagePath)
		c.startFetchPlaceholders(req)

	case cfCallbackTypeCancelFetchPlaceholders:
		n := c.cancel(req.transferKey, -1, -1)
		c.log("cancel_fetch_placeholders", "path", req.Path, "cancelled", n)

	case cfCallbackTypeNotifyDehydrate:
		dp := (*cfDehydrateParams)(u)
		c.log("dehydrate", "path", req.Path, "reason", dp.Reason, "flags", dp.Flags, "pid", req.Process.PID, "image", req.Process.ImagePath)
		c.spawn("dehydrate", func() {
			status := uint32(statusSuccess)
			if err := c.p.Dehydrate(c.ctx, req); err != nil {
				status = statusCloudFileAccessDenied
				c.log("dehydrate_refused", "path", req.Path, "err", err.Error())
			}
			op := cfOpAckDehydrate{CompletionStatus: status}
			op.ParamSize = uint32(unsafe.Sizeof(op))
			if len(req.Identity) > 0 {
				op.FileIdentity = unsafe.Pointer(&req.Identity[0])
				op.FileIdentityLength = uint32(len(req.Identity))
			}
			c.ack("ack_dehydrate", cfOperationTypeAckDehydrate, req, unsafe.Pointer(&op))
			runtime.KeepAlive(req.Identity)
		})

	case cfCallbackTypeNotifyDelete:
		fl := (*cfFlagsParams)(u).Flags
		di := DeleteInfo{Dir: fl&cfCallbackDeleteFlagIsDirectory != 0, Undelete: fl&cfCallbackDeleteFlagIsUndelete != 0}
		c.mu.Lock()
		c.deletes[req.fileID] = di
		c.mu.Unlock()
		c.log("delete", "path", req.Path, "dir", di.Dir, "undelete", di.Undelete, "pid", req.Process.PID, "image", req.Process.ImagePath)
		c.spawn("delete", func() {
			status := uint32(statusSuccess)
			if err := c.p.Delete(c.ctx, req, di); err != nil {
				status = statusCloudFileAccessDenied
				c.log("delete_refused", "path", req.Path, "err", err.Error())
			}
			op := cfOpAck{CompletionStatus: status}
			op.ParamSize = uint32(unsafe.Sizeof(op))
			c.ack("ack_delete", cfOperationTypeAckDelete, req, unsafe.Pointer(&op))
		})

	case cfCallbackTypeNotifyDeleteCompletion:
		c.mu.Lock()
		di, ok := c.deletes[req.fileID]
		delete(c.deletes, req.fileID)
		c.mu.Unlock()
		if !ok {
			// No NOTIFY_DELETE seen (the connection is newer than the
			// delete): whether it was a folder is unknown here, and the
			// provider looks the path up in its own records.
			di = DeleteInfo{}
		}
		c.log("delete_completion", "path", req.Path, "dir", di.Dir)
		c.enqueue(func() { c.p.Deleted(req, di) })

	case cfCallbackTypeNotifyRename:
		rp := (*cfRenameParams)(u)
		ri := RenameInfo{
			Dir:           rp.Flags&cfCallbackRenameFlagIsDirectory != 0,
			Target:        joinVolume(vol, utf16String(rp.Path)),
			SourceInScope: rp.Flags&cfCallbackRenameFlagSourceInScope != 0,
			TargetInScope: rp.Flags&cfCallbackRenameFlagTargetInScope != 0,
		}
		c.log("rename", "path", req.Path, "target", ri.Target, "dir", ri.Dir, "target_in_scope", ri.TargetInScope, "pid", req.Process.PID, "image", req.Process.ImagePath)
		c.spawn("rename", func() {
			status := uint32(statusSuccess)
			if err := c.p.Rename(c.ctx, req, ri); err != nil {
				status = statusCloudFileAccessDenied
				c.log("rename_refused", "path", req.Path, "err", err.Error())
			}
			op := cfOpAck{CompletionStatus: status}
			op.ParamSize = uint32(unsafe.Sizeof(op))
			c.ack("ack_rename", cfOperationTypeAckRename, req, unsafe.Pointer(&op))
		})

	case cfCallbackTypeNotifyRenameCompletion:
		rp := (*cfRenameParams)(u)
		source := joinVolume(vol, utf16String(rp.Path))
		dir := false
		if fi, err := os.Lstat(req.Path); err == nil {
			dir = fi.IsDir()
		}
		c.log("rename_completion", "path", req.Path, "source", source, "dir", dir)
		c.enqueue(func() { c.p.Renamed(req, source, dir) })
	}
}

// joinVolume makes an absolute path of the volume's DOS name ("C:") and a
// path from the volume root ("\Users\...").
func joinVolume(vol, rel string) string {
	if rel == "" {
		return vol + `\`
	}
	if !strings.HasPrefix(rel, `\`) {
		rel = `\` + rel
	}
	return vol + rel
}

func (c *Conn) execute(typ int32, req *Request, params unsafe.Pointer) error {
	info := cfOperationInfo{
		Type:          typ,
		ConnectionKey: req.connKey,
		TransferKey:   req.transferKey,
		RequestKey:    req.requestKey,
	}
	info.StructSize = uint32(unsafe.Sizeof(info))
	r, _, _ := procCfExecute.Call(uintptr(unsafe.Pointer(&info)), uintptr(params))
	return hresult(r)
}

// ack answers a notification. Each answer is logged, done or not: a
// caller of CfDehydratePlaceholder waited 20 minutes on one (lab run 2) and
// the log could not say whether the answer had been sent.
func (c *Conn) ack(event string, typ int32, req *Request, params unsafe.Pointer) {
	start := time.Now()
	if err := c.execute(typ, req, params); err != nil {
		c.log(event+"_failed", "path", req.Path, "err", err.Error(), "ms", time.Since(start).Milliseconds())
		return
	}
	c.log(event, "path", req.Path, "ms", time.Since(start).Milliseconds())
}

func (c *Conn) startFetchData(req *Request, offset, length int64) {
	ctx, cancel := context.WithCancel(c.ctx)
	end := offset + length
	if length < 0 {
		end = -1
	}
	p := &pending{offset: offset, end: end, cancel: cancel}
	c.track(req.transferKey, p)
	if !c.spawn("fetch_data", func() {
		defer c.untrack(req.transferKey, p)
		defer cancel()
		c.fetchData(ctx, req, offset, length)
	}) {
		c.untrack(req.transferKey, p)
		cancel()
	}
}

func (c *Conn) fetchData(ctx context.Context, req *Request, offset, length int64) {
	transfers := 0
	w, err := newDataWriter(offset, length, req.FileSize, c.opt.Block, func(off int64, b []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		transfers++
		return c.transferData(req, off, b)
	})
	if err != nil {
		c.log("fetch_data_failed", "path", req.Path, "err", err.Error())
		if length < 0 {
			length = req.FileSize - offset
		}
		c.failData(req, offset, length)
		return
	}
	if w.Remaining() == 0 {
		// Nothing to send (an empty file): an empty successful transfer
		// completes the request.
		if err := c.transferData(req, w.Offset(), nil); err != nil {
			c.log("fetch_data_failed", "path", req.Path, "err", err.Error())
		}
		return
	}
	err = c.p.FetchData(ctx, req, w.Offset(), w.Remaining(), w)
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		c.log("fetch_data_failed", "path", req.Path, "offset", w.failFrom(), "err", err.Error())
		c.failData(req, w.failFrom(), w.failEnd()-w.failFrom())
		return
	}
	c.log("fetch_data_done", "path", req.Path, "transfers", transfers)
}

func (c *Conn) transferData(req *Request, offset int64, b []byte) error {
	op := cfOpTransferData{CompletionStatus: statusSuccess, Offset: offset, Length: int64(len(b))}
	op.ParamSize = uint32(unsafe.Sizeof(op))
	if len(b) > 0 {
		op.Buffer = unsafe.Pointer(&b[0])
	}
	err := c.execute(cfOperationTypeTransferData, req, unsafe.Pointer(&op))
	runtime.KeepAlive(b)
	return err
}

// failData fails [offset, offset+length) of a FETCH_DATA request; the
// program that was reading gets an error for this file.
func (c *Conn) failData(req *Request, offset, length int64) {
	if length <= 0 {
		return
	}
	op := cfOpTransferData{CompletionStatus: statusUnsuccessful, Offset: offset, Length: length}
	op.ParamSize = uint32(unsafe.Sizeof(op))
	c.ack("fail_data", cfOperationTypeTransferData, req, unsafe.Pointer(&op))
}

func (c *Conn) startFetchPlaceholders(req *Request) {
	ctx, cancel := context.WithCancel(c.ctx)
	p := &pending{offset: -1, end: -1, cancel: cancel}
	c.track(req.transferKey, p)
	if !c.spawn("fetch_placeholders", func() {
		defer c.untrack(req.transferKey, p)
		defer cancel()
		c.fetchPlaceholders(ctx, req)
	}) {
		c.untrack(req.transferKey, p)
		cancel()
	}
}

func (c *Conn) fetchPlaceholders(ctx context.Context, req *Request) {
	list, err := c.p.FetchPlaceholders(ctx, req)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		c.log("fetch_placeholders_failed", "path", req.Path, "err", err.Error())
		c.transferPlaceholders(req, nil, 0, statusUnsuccessful, true)
		return
	}
	keep := list[:0]
	for _, p := range list {
		if err := p.validate(); err != nil {
			c.log("placeholder_skipped", "path", req.Path, "err", err.Error())
			continue
		}
		keep = append(keep, p)
	}
	list = keep

	switch c.opt.Populate {
	case PopulateBatch:
		c.transferPlaceholders(req, list, int64(len(list)), statusSuccess, true)
	case PopulateCreate:
		for _, p := range list {
			if err := CreatePlaceholder(req.Path, p); err != nil {
				c.log("placeholder_failed", "path", req.Path, "name", p.Name, "err", err.Error())
			}
		}
		c.transferPlaceholders(req, nil, 0, statusSuccess, true)
	default:
		if len(list) == 0 {
			c.transferPlaceholders(req, nil, 0, statusSuccess, true)
		}
		for i := range list {
			c.transferPlaceholders(req, list[i:i+1], int64(len(list)), statusSuccess, i == len(list)-1)
		}
	}
	c.log("fetch_placeholders_done", "path", req.Path, "entries", len(list), "mode", c.opt.Populate.String())
}

// transferPlaceholders answers a FETCH_PLACEHOLDERS with list (which may be
// a part of total entries); last marks the folder fully populated, so
// Windows does not ask for its listing again.
func (c *Conn) transferPlaceholders(req *Request, list []Placeholder, total int64, status uint32, last bool) {
	infos := make([]cfPlaceholderCreateInfo, 0, len(list))
	names := make([]string, 0, len(list))
	keep := make([]any, 0, 2*len(list))
	for _, p := range list {
		ci, k, err := createInfo(p)
		if err != nil {
			c.log("placeholder_skipped", "path", req.Path, "err", err.Error())
			continue
		}
		infos = append(infos, ci)
		names = append(names, p.Name)
		keep = append(keep, k...)
	}
	op := cfOpTransferPlaceholders{
		CompletionStatus:      status,
		PlaceholderTotalCount: total,
		PlaceholderCount:      uint32(len(infos)),
		EntriesProcessed:      uint32(len(infos)),
	}
	if last {
		op.Flags = cfOperationTransferPlaceholdersFlagDisableOnDemandPopulation
	}
	op.ParamSize = uint32(unsafe.Sizeof(op))
	if len(infos) > 0 {
		op.PlaceholderArray = unsafe.Pointer(&infos[0])
	}
	err := c.execute(cfOperationTypeTransferPlaceholders, req, unsafe.Pointer(&op))
	runtime.KeepAlive(infos)
	runtime.KeepAlive(keep)
	if err != nil {
		c.log("transfer_placeholders_failed", "path", req.Path, "count", len(infos), "err", err.Error())
		return
	}
	for i := range infos {
		if e := hresult(uintptr(uint32(infos[i].Result))); e != nil && e != errAlreadyExists {
			c.log("placeholder_failed", "path", req.Path, "name", names[i], "err", e.Error())
		}
	}
}
