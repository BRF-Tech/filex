package smbserve

import (
	"errors"
	"io"
	"math"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// inRange reports whether a range from the wire is one a file can have.
//
// ⚠ An offset is 64 bits without a sign there and has one here: beyond
// math.MaxInt64 it would be negative by the time a Share sees it.
func inRange(offset, length uint64) bool {
	return offset <= math.MaxInt64 && length <= math.MaxInt64-offset
}

// use holds an open against its close for the length of a request.
func (o *open) use() (done func(), ok bool) {
	o.io.RLock()
	if o.closed {
		o.io.RUnlock()
		return nil, false
	}
	return o.io.RUnlock, true
}

func (c *conn) handleRead(r *request) *response {
	q, err := wire.ParseRead(r.raw)
	if err != nil || !r.checkCharge(uint64(q.Length)) || !inRange(q.Offset, uint64(q.Length)) {
		return errorResponse(wire.StatusInvalidParameter)
	}
	o, status := r.open(q.FileID)
	if status != wire.StatusOK {
		return errorResponse(status)
	}
	done, ok := o.use()
	if !ok {
		return errorResponse(wire.StatusFileClosed)
	}
	defer done()
	if o.pipe != nil {
		return c.readPipe(o, q)
	}
	if o.isDir {
		return errorResponse(wire.StatusInvalidDeviceRequest)
	}
	file := o.reader()
	if o.access&dataRead == 0 || file == nil {
		return errorResponse(wire.StatusAccessDenied)
	}
	if st := o.handle.CheckIO(q.Offset, uint64(q.Length), false); st != wire.StatusOK {
		return errorResponse(st)
	}

	const fixed = 16
	body := make([]byte, fixed+int(q.Length))
	n, err := io.ReadFull(io.NewSectionReader(file, int64(q.Offset), int64(q.Length)), body[fixed:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return errorResponse(statusOf(err))
	}
	if n == 0 && q.Length > 0 || uint32(n) < q.MinCount {
		return errorResponse(wire.StatusEndOfFile)
	}
	return &response{body: readBody(body[:fixed+n], n)}
}

// readBody writes the fixed part of a READ response in front of the n bytes
// that are in body already.
func readBody(body []byte, n int) []byte {
	w := wire.Writer{B: body[:0]}
	w.U16(17)
	w.U8(wire.HeaderSize + 16)
	w.U8(0)
	w.U32(uint32(n))
	w.U32(0)
	w.U32(0)
	return body
}

func (c *conn) readPipe(o *open, q *wire.ReadRequest) *response {
	o.pipeMu.Lock()
	data, more := o.pipe.Read(int(q.Length))
	o.pipeMu.Unlock()
	if len(data) == 0 {
		return errorResponse(wire.StatusEndOfFile)
	}
	body := make([]byte, 16+len(data))
	copy(body[16:], data)
	res := &response{body: readBody(body, len(data))}
	if more {
		res.status = wire.StatusBufferOverflow
	}
	return res
}

func (c *conn) handleWrite(r *request) *response {
	q, err := wire.ParseWrite(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter)
	}
	length := uint64(len(q.Data))
	if !r.checkCharge(length) || !inRange(q.Offset, length) {
		return errorResponse(wire.StatusInvalidParameter)
	}
	o, status := r.open(q.FileID)
	if status != wire.StatusOK {
		return errorResponse(status)
	}
	done, ok := o.use()
	if !ok {
		return errorResponse(wire.StatusFileClosed)
	}
	defer done()
	if o.pipe != nil {
		o.pipeMu.Lock()
		defer o.pipeMu.Unlock()
		if o.pipe.Write(q.Data) != nil {
			return errorResponse(wire.StatusPipeDisconnected)
		}
		return &response{body: writeBody(len(q.Data))}
	}
	if o.isDir {
		return errorResponse(wire.StatusInvalidDeviceRequest)
	}
	if o.access&dataWrite == 0 {
		return errorResponse(wire.StatusAccessDenied)
	}
	if st := o.handle.CheckIO(q.Offset, length, true); st != wire.StatusOK {
		return errorResponse(st)
	}
	file, err := o.writer()
	if err != nil {
		return errorResponse(statusOf(err))
	}
	if file == nil {
		return errorResponse(wire.StatusAccessDenied)
	}
	n, err := file.WriteAt(q.Data, int64(q.Offset))
	if n > 0 {
		c.wrote(o)
	}
	if err != nil {
		return errorResponse(statusOf(err))
	}
	return &response{body: writeBody(n)}
}

// wrote notes that the bytes of a file are others now, once they are: a client
// that hears of it earlier reads the old ones again, and keeps them.
func (c *conn) wrote(o *open) {
	o.metaMu.Lock()
	o.dirty = true
	o.metaMu.Unlock()
	o.tree.share.leases.changed(o.handle.Key(), o)
}

func writeBody(n int) []byte {
	w := wire.NewWriter(16)
	w.U16(17)
	w.U16(0)
	w.U32(uint32(n))
	w.U32(0)
	w.U16(0)
	w.U16(0)
	return w.B
}

func (c *conn) handleFlush(r *request) *response {
	id, err := wire.ParseFlush(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter)
	}
	o, status := r.open(id)
	if status != wire.StatusOK {
		return errorResponse(status)
	}
	done, ok := o.use()
	if !ok {
		return errorResponse(wire.StatusFileClosed)
	}
	defer done()
	if o.pipe == nil && o.access&dataWrite != 0 {
		if f := o.reader(); f != nil {
			if err := f.Sync(); err != nil {
				return errorResponse(statusOf(err))
			}
		}
	}
	return &response{body: []byte{4, 0, 0, 0}}
}

func (c *conn) handleLock(r *request) *response {
	q, err := wire.ParseLock(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter)
	}
	o, status := r.open(q.FileID)
	if status != wire.StatusOK {
		return errorResponse(status)
	}
	if o.pipe != nil || o.isDir {
		return errorResponse(wire.StatusInvalidParameter)
	}
	ok := &response{body: []byte{4, 0, 0, 0}}

	// A request either unlocks or locks, never both
	if q.Locks[0].Flags&wire.LockUnlock != 0 {
		for _, l := range q.Locks {
			if l.Flags != wire.LockUnlock {
				return errorResponse(wire.StatusInvalidParameter)
			}
		}
		if st := o.handle.Unlock(q.Locks); st != wire.StatusOK {
			return errorResponse(st)
		}
		return ok
	}

	wait := false
	for _, l := range q.Locks {
		kind := l.Flags &^ wire.LockFailImmediately
		if kind != wire.LockShared && kind != wire.LockExclusive {
			return errorResponse(wire.StatusInvalidParameter)
		}
		if l.Flags&wire.LockFailImmediately == 0 {
			wait = true
		}
	}
	if wait && len(q.Locks) > 1 {
		return errorResponse(wire.StatusInvalidParameter)
	}

	status = o.handle.LockSet(q.Locks)
	if status == wire.StatusOK {
		return ok
	}
	if status != wire.StatusLockNotGranted || !wait {
		return errorResponse(status)
	}

	op := c.newAsync(r)
	if op == nil {
		return errorResponse(wire.StatusInsufficientResources)
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.guard(func() { c.waitForLock(op, o, q.Locks) })
	}()
	return &response{status: wire.StatusPending, async: op}
}

// waitForLock retries a blocking lock whenever the file's locks change, until
// it has it, the client cancels it or the handle closes.
func (c *conn) waitForLock(op *asyncOp, o *open, locks []wire.LockElement) {
	for {
		changed := o.handle.Changed()
		if st := o.handle.LockSet(locks); st != wire.StatusLockNotGranted {
			var body []byte
			if st == wire.StatusOK {
				body = []byte{4, 0, 0, 0}
			}
			if !c.finishAsyncResponse(op, &response{status: st, body: body}) && st == wire.StatusOK {
				// Cancelled in that moment: nobody knows of the lock
				o.handle.Unlock(locks)
			}
			return
		}
		select {
		case <-changed:
		case <-o.gone:
			c.finishAsync(op, wire.StatusRangeNotLocked, nil)
			return
		case <-op.finished:
			return
		case <-c.done:
			return
		}
	}
}

func (c *conn) handleChangeNotify(r *request) *response {
	q, err := wire.ParseChangeNotify(r.raw)
	if err != nil || !r.checkCharge(uint64(q.MaxOutput)) {
		return errorResponse(wire.StatusInvalidParameter)
	}
	o, status := r.open(q.FileID)
	if status != wire.StatusOK {
		return errorResponse(status)
	}
	if !o.isDir {
		return errorResponse(wire.StatusInvalidParameter)
	}
	done, ok := o.use()
	if !ok {
		return errorResponse(wire.StatusFileClosed)
	}
	w := c.startWatch(o, q)
	done()
	if res := w.ready(q.MaxOutput); res != nil {
		return res
	}
	// The request stays open until something changes, the folder closes or
	// the client cancels it
	op := c.newAsync(r)
	if op == nil {
		return errorResponse(wire.StatusInsufficientResources)
	}
	w.wait(op, q.MaxOutput)
	return &response{status: wire.StatusPending, async: op}
}
