package smbtest

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"

	"github.com/brf-tech/filex/backend/internal/smbserve/internal/wire"
)

// Disk is a share as a program on this computer sees it. Every call and every
// open file has a connection of its own, so they can run at the same time.
type Disk struct {
	T                               testing.TB
	Addr, Share, Username, Password string
}

func (d Disk) dial() *Client { return Login(d.T, d.Addr, d.Share, d.Username, d.Password) }

func failed(what, name string, status uint32) error {
	if status == 0 {
		return nil
	}
	err := fmt.Errorf("%s %s: status %08X", what, name, status)
	switch status {
	case wire.StatusObjectNameNotFound, wire.StatusObjectPathNotFound:
		err = fmt.Errorf("%w (%w)", err, os.ErrNotExist)
	case wire.StatusAccessDenied, wire.StatusSharingViolation:
		err = fmt.Errorf("%w (%w)", err, os.ErrPermission)
	case wire.StatusObjectNameCollision:
		err = fmt.Errorf("%w (%w)", err, os.ErrExist)
	}
	return err
}

const everything = wire.ShareRead | wire.ShareWrite | wire.ShareDelete

func (d Disk) open(name string, access, disposition uint32) (*File, error) {
	c := d.dial()
	id, st := c.Create(name, Opts{Access: access, Share: everything, Disposition: disposition, Options: wire.OptionNonDirectory})
	if st != 0 {
		_ = c.Conn.Close()
		return nil, failed("open", name, st)
	}
	return &File{c: c, id: id, name: name}, nil
}

const (
	toRead = wire.FileReadData | wire.FileReadAttributes
	toEdit = toRead | wire.FileWriteData
)

// Open opens a file, to write as well when edit is set.
func (d Disk) Open(name string, edit bool) (*File, error) {
	if edit {
		return d.open(name, toEdit, wire.DispositionOpen)
	}
	return d.open(name, toRead, wire.DispositionOpen)
}

// Create makes a file or empties it.
func (d Disk) Create(name string) (*File, error) {
	return d.open(name, toEdit, wire.DispositionOverwriteIf)
}

// Read is what a file holds.
func (d Disk) Read(name string) ([]byte, error) {
	f, err := d.Open(name, false)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.NewSectionReader(f, 0, 1<<62))
	return b, errors.Join(err, f.Close())
}

// Write makes a file or replaces what it holds.
func (d Disk) Write(name string, content []byte) error {
	f, err := d.Create(name)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(content, 0)
	return errors.Join(err, f.Close())
}

// Rename gives a file another name. One that has it already is replaced.
func (d Disk) Rename(from, to string) error {
	c := d.dial()
	defer c.Conn.Close()
	id, st := c.Create(from, Opts{Access: wire.AccessDelete | wire.FileReadAttributes, Share: everything, Disposition: wire.DispositionOpen})
	if st != 0 {
		return failed("rename", from, st)
	}
	st = c.Call(wire.CmdSetInfo, SetInfoBody(id, wire.FileRenameInformation, RenameData(to, true))).Header.Status
	return errors.Join(failed("rename", from, st), failed("close", from, c.Close(id)))
}

// Remove deletes a file or an empty folder.
func (d Disk) Remove(name string) error {
	c := d.dial()
	defer c.Conn.Close()
	id, st := c.Create(name, Opts{Access: wire.AccessDelete, Share: everything, Disposition: wire.DispositionOpen})
	if st != 0 {
		return failed("delete", name, st)
	}
	st = c.Call(wire.CmdSetInfo, SetInfoBody(id, wire.FileDispositionInformation, []byte{1})).Header.Status
	return errors.Join(failed("delete", name, st), failed("close", name, c.Close(id)))
}

// RenameData is the content of FILE_RENAME_INFORMATION.
func RenameData(name string, replace bool) []byte {
	encoded := wire.EncodeUTF16(name)
	w := wire.NewWriter(20 + len(encoded))
	if replace {
		w.U8(1)
	} else {
		w.U8(0)
	}
	w.Zero(7)
	w.U64(0)
	w.U32(uint32(len(encoded)))
	w.Bytes(encoded)
	return w.B
}

// File is an open file.
type File struct {
	mu   sync.Mutex
	c    *Client
	id   wire.FileID
	name string
}

const piece = 65536 // What one credit pays for

// ReadAt reads, as io.ReaderAt.
func (f *File) ReadAt(b []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for n < len(b) {
		r := f.c.Call(wire.CmdRead, ReadBody(f.id, uint64(off)+uint64(n), uint32(min(len(b)-n, piece))))
		if r.Header.Status == wire.StatusEndOfFile {
			return n, io.EOF
		}
		if r.Header.Status != 0 {
			return n, failed("read", f.name, r.Header.Status)
		}
		n += copy(b[n:], r.Body[16:])
	}
	return n, nil
}

// WriteAt writes, as io.WriterAt.
func (f *File) WriteAt(b []byte, off int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for n < len(b) {
		p := b[n:min(len(b), n+piece)]
		if st := f.c.Call(wire.CmdWrite, WriteBody(f.id, uint64(off)+uint64(n), p)).Header.Status; st != 0 {
			return n, failed("write", f.name, st)
		}
		n += len(p)
	}
	return n, nil
}

// Truncate sets the size.
func (f *File) Truncate(size int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data := binary.LittleEndian.AppendUint64(nil, uint64(size))
	return failed("truncate", f.name, f.c.Call(wire.CmdSetInfo, SetInfoBody(f.id, wire.FileEndOfFileInformation, data)).Header.Status)
}

// Flush has the server save what was written.
func (f *File) Flush() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	body := binary.LittleEndian.AppendUint32(nil, 24)
	body = append(append(body, 0, 0, 0, 0), CloseBody(f.id)[8:]...)
	return failed("flush", f.name, f.c.Call(wire.CmdFlush, body).Header.Status)
}

// Close closes it. Its answer is the server's: that is where a file is saved.
func (f *File) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer f.c.Conn.Close()
	return failed("close", f.name, f.c.Close(f.id))
}
