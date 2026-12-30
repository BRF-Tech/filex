package smbserve

import "github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"

// handleIoctl answers the one control code that is served, a call on a named
// pipe. Copying inside the server is not offered: the client then reads and
// writes, which is a copy inside this computer anyway.
func (c *conn) handleIoctl(r *request) *response {
	q, err := wire.ParseIoctl(r.raw)
	if err != nil {
		return errorResponse(wire.StatusInvalidParameter)
	}
	if q.Flags&wire.IoctlIsFsctl == 0 {
		return errorResponse(wire.StatusNotSupported)
	}
	if !r.checkCharge(max(uint64(len(q.Input)), uint64(q.MaxOutputResponse))) {
		return errorResponse(wire.StatusInvalidParameter)
	}
	switch q.CtlCode {
	case wire.FsctlPipeTransceive:
		return c.transceive(r, q)
	case wire.FsctlDfsGetReferrals, wire.FsctlDfsGetReferralsEx:
		// This server has no DFS namespace
		return errorResponse(wire.StatusNotFound)
	}
	return errorResponse(wire.StatusInvalidDeviceRequest)
}

func (c *conn) transceive(r *request, q *wire.IoctlRequest) *response {
	o, status := r.open(q.FileID)
	if status != wire.StatusOK {
		return errorResponse(status)
	}
	if o.pipe == nil {
		return errorResponse(wire.StatusInvalidDeviceRequest)
	}
	o.pipeMu.Lock()
	defer o.pipeMu.Unlock()
	if o.pipe.Write(q.Input) != nil {
		return errorResponse(wire.StatusPipeDisconnected)
	}
	output, more := o.pipe.Read(int(q.MaxOutputResponse))

	const fixed = 48
	w := wire.NewWriter(fixed + len(output))
	w.U16(49)
	w.U16(0)
	w.U32(q.CtlCode)
	w.Bytes(q.FileID[:])
	w.U32(wire.HeaderSize + fixed)
	w.U32(0)
	w.U32(wire.HeaderSize + fixed)
	w.U32(uint32(len(output)))
	w.U32(0)
	w.U32(0)
	w.Bytes(output)
	res := &response{body: w.B}
	if more {
		res.status = wire.StatusBufferOverflow
	}
	return res
}
