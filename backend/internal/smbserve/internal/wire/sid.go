package wire

import (
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"strings"
)

// SID is a Windows security identifier. Nothing in the server decides access
// from one: they only let the Properties dialog show who a file belongs to.
type SID struct {
	Authority uint64
	SubAuth   []uint32
}

// Well known identities
var (
	SIDUsers = SID{Authority: 5, SubAuth: []uint32{32, 545}}
)

// MachineSID derives a stable S-1-5-21 domain SID from a seed, so an install
// keeps its identities across restarts with nothing extra to store.
func MachineSID(seed []byte) SID {
	sum := sha256.Sum256(append([]byte("filex-smb-machine-sid"), seed...))
	return SID{Authority: 5, SubAuth: []uint32{
		21,
		binary.LittleEndian.Uint32(sum[0:]),
		binary.LittleEndian.Uint32(sum[4:]),
		binary.LittleEndian.Uint32(sum[8:]),
	}}
}

// UserSID derives the identity of a user below a machine SID. RIDs below 1000
// are reserved by Windows, so they are skipped.
func UserSID(machine SID, username string) SID {
	rid := crc32.ChecksumIEEE([]byte(strings.ToLower(username)))&0x3FFFFFFF + 1000
	sub := append(append([]uint32{}, machine.SubAuth...), rid)
	return SID{Authority: machine.Authority, SubAuth: sub}
}

// Bytes returns the binary form used in security descriptors.
func (s SID) Bytes() []byte {
	b := make([]byte, 8+4*len(s.SubAuth))
	b[0] = 1
	b[1] = uint8(len(s.SubAuth))
	for i := 0; i < 6; i++ {
		b[2+i] = byte(s.Authority >> (8 * (5 - i)))
	}
	for i, v := range s.SubAuth {
		binary.LittleEndian.PutUint32(b[8+4*i:], v)
	}
	return b
}
