package rpc

import "github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"

/*
	ndr.go

	The parts of NDR (the DCE/RPC encoding) that the implemented calls need.
	Pointers inside a structure are written as a non zero id, and what they
	point at follows after the structure, in order. Alignment counts from the
	start of the stub.
*/

type ndrWriter struct {
	wire.Writer
	nextRef uint32
}

func newNDR() *ndrWriter {
	return &ndrWriter{nextRef: 0x00020000}
}

func (n *ndrWriter) u32(v uint32) {
	n.Align(4)
	n.U32(v)
}

func (n *ndrWriter) u16(v uint16) {
	n.Align(2)
	n.U16(v)
}

// pointer writes a non null pointer id.
func (n *ndrWriter) pointer() {
	n.u32(n.nextRef)
	n.nextRef += 4
}

// null writes a null pointer.
func (n *ndrWriter) null() { n.u32(0) }

// wstring writes a NUL terminated conformant varying string.
func (n *ndrWriter) wstring(s string) {
	encoded := wire.EncodeUTF16(s + "\x00")
	chars := uint32(len(encoded) / 2)
	n.u32(chars)
	n.u32(0)
	n.u32(chars)
	n.Bytes(encoded)
}

// readString reads a conformant varying string.
func readString(r *wire.Reader) string {
	r.Align(4)
	r.U32() // Max count
	r.U32() // Offset
	chars := int(r.U32())
	if chars < 0 || chars > r.Left()/2 {
		r.Skip(r.Left() + 1)
		return ""
	}
	s, _ := wire.DecodeUTF16(r.Bytes(chars * 2))
	for len(s) > 0 && s[len(s)-1] == 0 {
		s = s[:len(s)-1]
	}
	return s
}

// readOptionalString reads a [unique] string pointer.
func readOptionalString(r *wire.Reader) string {
	r.Align(4)
	if r.U32() == 0 {
		return ""
	}
	return readString(r)
}
