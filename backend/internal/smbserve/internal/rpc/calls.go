package rpc

import (
	"strings"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

/*
	calls.go

	The implemented calls of srvsvc and wkssvc.
*/

// Windows errors of srvsvc
const (
	errInvalidLevel   = 124
	nerrNetNameNotFnd = 2310
)

// ---- srvsvc ----

func (p *Pipe) srvsvc(opnum uint16, stub []byte) ([]byte, uint32) {
	switch opnum {
	case 15:
		return p.netShareEnumAll(stub)
	case 16:
		return p.netShareGetInfo(stub)
	}
	return nil, faultOpRangeError
}

func (p *Pipe) netShareEnumAll(stub []byte) ([]byte, uint32) {
	r := wire.NewReader(stub)
	readOptionalString(r)
	r.Align(4)
	level := r.U32()
	if r.Bad() {
		return nil, faultCantPerform
	}
	shares := p.env.Shares()

	n := newNDR()
	if level != 0 && level != 1 {
		n.u32(level)
		n.u32(level)
		n.null()
		n.u32(0)
		n.null()
		n.u32(errInvalidLevel)
		return n.B, 0
	}

	n.u32(level)
	n.u32(level)
	n.pointer() // The container
	n.u32(uint32(len(shares)))
	if len(shares) == 0 {
		n.null()
	} else {
		n.pointer()
		n.u32(uint32(len(shares)))
		for _, s := range shares {
			n.pointer()
			if level == 1 {
				n.u32(s.Type)
				n.pointer()
			}
		}
		for _, s := range shares {
			n.wstring(s.Name)
			if level == 1 {
				n.wstring(s.Comment)
			}
		}
	}
	n.u32(uint32(len(shares))) // Total entries
	n.pointer()                // Resume handle
	n.u32(0)
	n.u32(0) // WERROR
	return n.B, 0
}

func (p *Pipe) netShareGetInfo(stub []byte) ([]byte, uint32) {
	r := wire.NewReader(stub)
	readOptionalString(r)
	name := readString(r)
	r.Align(4)
	level := r.U32()
	if r.Bad() {
		return nil, faultCantPerform
	}

	var found *ShareEntry
	for _, s := range p.env.Shares() {
		if strings.EqualFold(s.Name, name) {
			entry := s
			found = &entry
			break
		}
	}

	n := newNDR()
	n.u32(level)
	switch {
	case found == nil:
		n.null()
		n.u32(nerrNetNameNotFnd)
	case level == 0:
		n.pointer()
		n.pointer()
		n.wstring(found.Name)
		n.u32(0)
	case level == 1:
		n.pointer()
		n.pointer()
		n.u32(found.Type)
		n.pointer()
		n.wstring(found.Name)
		n.wstring(found.Comment)
		n.u32(0)
	case level == 1005:
		n.pointer()
		n.u32(0) // No flags
		n.u32(0)
	default:
		n.null()
		n.u32(errInvalidLevel)
	}
	return n.B, 0
}

// ---- wkssvc ----

func (p *Pipe) wkssvc(opnum uint16, stub []byte) ([]byte, uint32) {
	if opnum != 0 {
		return nil, faultOpRangeError
	}
	r := wire.NewReader(stub)
	readOptionalString(r)
	r.Align(4)
	level := r.U32()
	if r.Bad() {
		return nil, faultCantPerform
	}

	const (
		platformNT = 500
		versionMaj = 10
		versionMin = 0
	)
	n := newNDR()
	n.u32(level)
	switch level {
	case 100, 101, 102:
		n.pointer()
		n.u32(platformNT)
		n.pointer() // Computer name
		n.pointer() // Workgroup
		n.u32(versionMaj)
		n.u32(versionMin)
		if level >= 101 {
			n.pointer() // LAN root
		}
		if level == 102 {
			n.u32(1) // Logged on users
		}
		n.wstring(p.env.ServerName)
		n.wstring(p.env.Workgroup)
		if level >= 101 {
			n.wstring("")
		}
		n.u32(0)
	default:
		n.null()
		n.u32(errInvalidLevel)
	}
	return n.B, 0
}
