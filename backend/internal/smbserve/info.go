package smbserve

import (
	"encoding/binary"
	"hash/crc32"
	"strings"

	"github.com/brf-tech/filex/backend/internal/localname"
	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// Volume attributes reported in FileFsAttributeInformation.
const (
	fsCaseSensitiveSearch uint32 = 0x00000001
	fsCasePreservedNames  uint32 = 0x00000002
	fsUnicodeOnDisk       uint32 = 0x00000004
	fsNamedStreams        uint32 = 0x00040000
	fsReadOnlyVolume      uint32 = 0x00080000
)

const (
	sectorSize     = 512
	sectorsPerUnit = 8
	clusterSize    = sectorSize * sectorsPerUnit
)

func volumeSerial(s Share) uint64 {
	return uint64(crc32.ChecksumIEEE([]byte(s.Name())))
}

func (c *conn) handleQueryInfo(r *request) *response {
	q, err := wire.ParseQueryInfo(r.raw)
	if err != nil || !r.checkCharge(uint64(q.MaxOutput)) {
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
		return queryPipe(q)
	}
	switch q.InfoType {
	case wire.InfoFile:
		return c.queryFile(o, q)
	case wire.InfoFilesystem:
		return c.queryFilesystem(o, q)
	case wire.InfoSecurity:
		return c.querySecurity(o, q)
	}
	return errorResponse(wire.StatusNotSupported)
}

func infoResponse(data []byte, limit uint32, variable bool) *response {
	status := uint32(wire.StatusOK)
	if uint32(len(data)) > limit {
		if !variable {
			return errorResponse(wire.StatusInfoLengthMismatch)
		}
		data = data[:limit]
		status = wire.StatusBufferOverflow
	}
	w := wire.NewWriter(8 + len(data))
	w.U16(9)
	w.U16(wire.HeaderSize + 8)
	w.U32(uint32(len(data)))
	w.Bytes(data)
	return &response{status: status, body: w.B}
}

func queryPipe(q *wire.QueryInfoRequest) *response {
	if q.InfoType == wire.InfoFile && q.Class == wire.FileStandardInformation {
		w := wire.NewWriter(24)
		w.U64(4096)
		w.U64(0)
		w.U32(1)
		w.U8(1) // Delete pending, as Windows reports for a pipe
		w.U8(0)
		w.U16(0)
		return infoResponse(w.B, q.MaxOutput, false)
	}
	return errorResponse(wire.StatusInvalidInfoClass)
}

// putTimes writes the four times of a file. filex knows one of them.
func putTimes(w *wire.Writer, info FileInfo) {
	for i := 0; i < 4; i++ {
		w.U64(wire.Filetime(info.ModTime))
	}
}

func boolByte(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

func (o *open) standardInfo(w *wire.Writer, info FileInfo) {
	size := info.Size
	if info.IsDir {
		size = 0
	}
	w.U64(allocationOf(size))
	w.U64(uint64(size))
	w.U32(1)
	w.U8(boolByte(o.handle.DeletePending()))
	w.U8(boolByte(info.IsDir))
	w.U16(0)
}

func (c *conn) queryFile(o *open, q *wire.QueryInfoRequest) *response {
	// Only these reveal attributes. Windows opens a file with DELETE alone and
	// still asks for its standard information before removing it.
	switch q.Class {
	case wire.FileBasicInformation, wire.FileAllInformation, wire.FileNetworkOpenInformation, wire.FileAttributeTagInformation:
		if o.access&wire.FileReadAttributes == 0 {
			return errorResponse(wire.StatusAccessDenied)
		}
	}
	share := o.tree.share
	info, err := o.info()
	if err != nil {
		return errorResponse(statusOf(err))
	}
	p := o.getPath()

	w := wire.NewWriter(128)
	variable := false
	switch q.Class {
	case wire.FileBasicInformation:
		putTimes(w, info)
		w.U32(attributesOf(info))
		w.U32(0)
	case wire.FileStandardInformation:
		o.standardInfo(w, info)
	case wire.FileInternalInformation:
		w.U64(share.numbers.at(p))
	case wire.FileEaInformation, wire.FileModeInformation, wire.FileAlignmentInformation:
		w.U32(0)
	case wire.FileAccessInformation:
		w.U32(o.access)
	case wire.FilePositionInformation:
		w.U64(0)
	case wire.FileAllInformation:
		putTimes(w, info)
		w.U32(attributesOf(info))
		w.U32(0)
		o.standardInfo(w, info)
		w.U64(share.numbers.at(p))
		w.U32(0)
		w.U32(o.access)
		w.U64(0)
		w.U32(0)
		w.U32(0)
		name := wire.EncodeUTF16(`\` + wirePath(p))
		w.U32(uint32(len(name)))
		w.Bytes(name)
		variable = true
	case wire.FileNormalizedNameInformation:
		name := wire.EncodeUTF16(wirePath(p))
		w.U32(uint32(len(name)))
		w.Bytes(name)
		variable = true
	case wire.FileNetworkOpenInformation:
		putTimes(w, info)
		size := info.Size
		if info.IsDir {
			size = 0
		}
		w.U64(allocationOf(size))
		w.U64(uint64(size))
		w.U32(attributesOf(info))
		w.U32(0)
	case wire.FileAttributeTagInformation:
		w.U32(attributesOf(info))
		w.U32(0)
	case wire.FileStreamInformation:
		variable = true
		base, _, isStream := splitStreamPath(p)
		if isStream {
			if of, err := share.Stat(base); err == nil {
				info = of
			}
		}
		w.Bytes(share.streamInfo(base, info))
	case wire.FileIdInformation:
		w.U64(volumeSerial(share))
		w.U64(share.numbers.at(p))
		w.U64(0)
	case wire.FileCompressionInformation:
		w.U64(uint64(info.Size))
		w.Zero(8)
	case wire.FileAlternateNameInformation:
		// There are no 8.3 names
		return errorResponse(wire.StatusObjectNameNotFound)
	default:
		return errorResponse(wire.StatusInvalidInfoClass)
	}
	return infoResponse(w.B, q.MaxOutput, variable)
}

// wirePath turns a share path into the backslashed form Windows expects,
// passing each name through the same mapping as a listing.
func wirePath(p string) string {
	base, stream, isStream := splitStreamPath(p)
	parts := strings.Split(base, "/")
	for i, part := range parts {
		parts[i] = toWireName(part)
	}
	out := strings.Join(parts, `\`)
	if isStream {
		out += ":" + toWireName(stream)
	}
	return out
}

func (c *conn) queryFilesystem(o *open, q *wire.QueryInfoRequest) *response {
	share := o.tree.share
	w := wire.NewWriter(64)
	variable := false
	switch q.Class {
	case wire.FileFsVolumeInformation:
		label := wire.EncodeUTF16(share.Name())
		w.U64(0)
		w.U32(uint32(volumeSerial(share)))
		w.U32(uint32(len(label)))
		w.U8(0)
		w.U8(0)
		w.Bytes(label)
		variable = true
	case wire.FileFsSizeInformation:
		total, free := share.Usage()
		w.U64(total / clusterSize)
		w.U64(free / clusterSize)
		w.U32(sectorsPerUnit)
		w.U32(sectorSize)
	case wire.FileFsFullSizeInformation:
		total, free := share.Usage()
		w.U64(total / clusterSize)
		w.U64(free / clusterSize)
		w.U64(free / clusterSize)
		w.U32(sectorsPerUnit)
		w.U32(sectorSize)
	case wire.FileFsDeviceInformation:
		w.U32(0x00000007) // FILE_DEVICE_DISK
		w.U32(0)
	case wire.FileFsAttributeInformation:
		flags := fsCaseSensitiveSearch | fsCasePreservedNames | fsUnicodeOnDisk | fsNamedStreams
		if share.ReadOnly() {
			flags |= fsReadOnlyVolume
		}
		name := wire.EncodeUTF16("NTFS")
		w.U32(flags)
		w.U32(maxNameComponent)
		w.U32(uint32(len(name)))
		w.Bytes(name)
		variable = true
	case wire.FileFsSectorSizeInformation:
		for i := 0; i < 4; i++ {
			w.U32(sectorSize)
		}
		w.U32(0x03) // Aligned device, partition aligned
		w.U32(0)
		w.U32(0)
	default:
		return errorResponse(wire.StatusInvalidInfoClass)
	}
	return infoResponse(w.B, q.MaxOutput, variable)
}

// Security information bits
const (
	secOwner uint32 = 0x00000001
	secGroup uint32 = 0x00000002
	secDACL  uint32 = 0x00000004
)

// buildDescriptor makes a self relative security descriptor. It only says what
// the connected user may do: access is decided by filex, never by these bytes.
func buildDescriptor(owner, group wire.SID, mask, selector uint32) []byte {
	const (
		selfRelative  = 0x8000
		daclProtected = 0x1000
		daclPresent   = 0x0004
		fixed         = 20
	)
	control := uint16(selfRelative)
	body := wire.NewWriter(96)
	var ownerAt, groupAt, daclAt uint32

	if selector&secOwner != 0 {
		ownerAt = fixed + uint32(body.Len())
		body.Bytes(owner.Bytes())
	}
	if selector&secGroup != 0 {
		groupAt = fixed + uint32(body.Len())
		body.Bytes(group.Bytes())
	}
	if selector&secDACL != 0 {
		control |= daclPresent | daclProtected
		daclAt = fixed + uint32(body.Len())
		sid := owner.Bytes()
		aceSize := 8 + len(sid)
		body.U8(2) // ACL revision
		body.U8(0)
		body.U16(uint16(8 + aceSize))
		body.U16(1)
		body.U16(0)
		body.U8(0) // Access allowed
		body.U8(0)
		body.U16(uint16(aceSize))
		body.U32(mask)
		body.Bytes(sid)
	}

	w := wire.NewWriter(fixed + body.Len())
	w.U8(1)
	w.U8(0)
	w.U16(control)
	w.U32(ownerAt)
	w.U32(groupAt)
	w.U32(0)
	w.U32(daclAt)
	w.Bytes(body.B)
	return w.B
}

func (c *conn) querySecurity(o *open, q *wire.QueryInfoRequest) *response {
	if o.access&wire.ReadControl == 0 {
		return errorResponse(wire.StatusAccessDenied)
	}
	owner := wire.UserSID(c.srv.machineSID, c.srv.cfg.Username)
	data := buildDescriptor(owner, wire.SIDUsers, maximalAccess(o.tree.share), q.Additional)
	if uint32(len(data)) > q.MaxOutput {
		need := make([]byte, 4)
		binary.LittleEndian.PutUint32(need, uint32(len(data)))
		return &response{status: wire.StatusBufferTooSmall, errData: need}
	}
	return infoResponse(data, q.MaxOutput, false)
}

func (c *conn) handleSetInfo(r *request) *response {
	q, err := wire.ParseSetInfo(r.raw)
	if err != nil || !r.checkCharge(uint64(len(q.Data))) {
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
		return errorResponse(wire.StatusNotSupported)
	}
	st := uint32(wire.StatusNotSupported)
	switch {
	case o.tree.share.ReadOnly():
		st = wire.StatusAccessDenied
	case q.InfoType == wire.InfoFile:
		st = c.setFile(o, q)
	case q.InfoType == wire.InfoSecurity:
		st = wire.StatusOK // Accepted and ignored: filex decides, not Windows ACLs
	}
	if st != wire.StatusOK {
		return errorResponse(st)
	}
	return &response{body: []byte{2, 0}}
}

// setFile changes something about an open file. The caller holds it open.
func (c *conn) setFile(o *open, q *wire.SetInfoRequest) uint32 {
	switch q.Class {
	case wire.FileBasicInformation:
		if len(q.Data) < 40 {
			return wire.StatusInfoLengthMismatch
		}
		if o.access&wire.FileWriteAttributes == 0 {
			return wire.StatusAccessDenied
		}
		// ⚠ Accepted and ignored, as on the FUSE mounts: a file's date in filex
		// is when it was saved, and a copy that cannot set one is reported as
		// failed.
		return wire.StatusOK
	case wire.FileEndOfFileInformation, wire.FileAllocationInformation:
		return c.setSize(o, q.Data, q.Class == wire.FileAllocationInformation)
	case wire.FileDispositionInformation:
		if len(q.Data) < 1 {
			return wire.StatusInfoLengthMismatch
		}
		return c.setDisposition(o, q.Data[0] != 0)
	case wire.FileDispositionInformationEx:
		if len(q.Data) < 4 {
			return wire.StatusInfoLengthMismatch
		}
		return c.setDisposition(o, binary.LittleEndian.Uint32(q.Data)&0x01 != 0)
	case wire.FileRenameInformation, wire.FileRenameInformationEx:
		return c.setRename(o, q)
	case wire.FileLinkInformation:
		return wire.StatusNotSupported
	case wire.FilePositionInformation, wire.FileModeInformation, wire.FileShortNameInformation:
		return wire.StatusOK
	}
	return wire.StatusInvalidInfoClass
}

func (c *conn) setSize(o *open, data []byte, allocation bool) uint32 {
	if len(data) < 8 {
		return wire.StatusInfoLengthMismatch
	}
	size := int64(binary.LittleEndian.Uint64(data))
	if o.isDir || size < 0 {
		return wire.StatusInvalidParameter
	}
	if o.access&wire.FileWriteData == 0 {
		return wire.StatusAccessDenied
	}
	if allocation {
		// Space reserved ahead of a copy is only a hint, unless it shrinks the
		// file
		info, err := o.info()
		if err != nil {
			return statusOf(err)
		}
		if size >= info.Size {
			return wire.StatusOK
		}
	}
	file, err := o.writer()
	if err != nil {
		return statusOf(err)
	}
	if file == nil {
		return wire.StatusAccessDenied
	}
	if err := file.Truncate(size); err != nil {
		return statusOf(err)
	}
	c.wrote(o)
	return wire.StatusOK
}

func (c *conn) setDisposition(o *open, pending bool) uint32 {
	p := o.getPath()
	if o.access&wire.AccessDelete == 0 || p == "" {
		return wire.StatusAccessDenied
	}
	if pending && o.isDir {
		// ⚠ Asked now, because this is the answer a program listens to: a folder
		// that is not empty is never deleted with what is in it.
		list, err := o.tree.share.ReadDir(p)
		if err != nil {
			return statusOf(err)
		}
		if len(list) > 0 {
			return wire.StatusDirectoryNotEmpty
		}
	}
	o.handle.SetDisposition(pending)
	return wire.StatusOK
}

func (c *conn) setRename(o *open, q *wire.SetInfoRequest) uint32 {
	if len(q.Data) < 20 {
		return wire.StatusInfoLengthMismatch
	}
	source := o.getPath()
	if o.access&wire.AccessDelete == 0 || source == "" {
		return wire.StatusAccessDenied
	}
	if isStreamPath(source) {
		// A stream moves with its file, never on its own
		return wire.StatusInvalidParameter
	}
	replace := q.Data[0]&0x01 != 0
	length := binary.LittleEndian.Uint32(q.Data[16:])
	if uint64(length) > uint64(len(q.Data)-20) {
		return wire.StatusInvalidParameter
	}
	rawName, ok := wire.DecodeUTF16(q.Data[20 : 20+length])
	if !ok {
		return wire.StatusInvalidParameter
	}
	rel, stream, status := parsePathStream(rawName)
	if status != wire.StatusOK {
		return status
	}
	if rel == "" || stream != "" {
		return wire.StatusObjectNameInvalid
	}

	// Walk to the real parent folder, but keep the new name exactly as typed:
	// it may differ from the old one by nothing except case
	share := o.tree.share
	names := share.names
	parent, err := resolve(share, names, dirName(rel))
	if err != nil {
		return statusOf(err)
	}
	if !parent.exists || !parent.info.IsDir {
		return wire.StatusObjectPathNotFound
	}
	target := joinPath(parent.path, baseName(rel))
	if target == source {
		return wire.StatusOK
	}
	if strings.HasPrefix(target, source+"/") {
		return wire.StatusInvalidParameter // A folder into itself
	}

	if localname.Lower(source) != localname.Lower(target) {
		res, err := resolve(share, names, target)
		if err != nil {
			return statusOf(err)
		}
		if res.exists {
			if !replace {
				return wire.StatusObjectNameCollision
			}
			if res.info.IsDir || o.isDir {
				return wire.StatusAccessDenied
			}
			// The file that is there goes, whatever case its name is in
			target = res.path
		}
	}

	oldKey, newKey := o.handle.Key(), fileKey(target)
	if st := o.handle.CanRename(newKey); st != wire.StatusOK {
		return st
	}
	if err := share.Rename(source, target); err != nil {
		return statusOf(err)
	}
	o.handle.Rename(newKey, target)
	share.streams.renamed(source, target)
	share.numbers.renamed(source, target)
	share.leases.renamed(oldKey, newKey)
	names.forget(dirName(source))
	names.forget(dirName(target))
	share.watches.renamed(source, target, o.isDir)
	return wire.StatusOK
}
