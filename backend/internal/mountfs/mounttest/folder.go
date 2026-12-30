package mounttest

import (
	"io"
	"os"
	"path/filepath"
)

// Disk is a drive as the programs of one computer see it. Names have no
// folder: "report.docx".
type Disk interface {
	// Read opens name, reads all of it and closes it.
	Read(name string) ([]byte, error)
	// Write creates name, or replaces what it holds, and closes it.
	Write(name string, content []byte) error
	// Open opens name and keeps it open; edit: to write as well. A program that
	// holds a file open does not keep others from renaming or deleting it.
	Open(name string, edit bool) (File, error)
	// Create makes name, or empties it, and keeps it open.
	Create(name string) (File, error)
	Rename(from, to string) error
	Remove(name string) error
}

// File is one open file. *os.File is one.
type File interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
	Truncate(size int64) error
}

// Folder is the drive a system has attached at a folder or a drive letter,
// used with the calls every program makes.
type Folder string

func (d Folder) at(name string) string { return filepath.Join(string(d), name) }

func (d Folder) Read(name string) ([]byte, error)    { return os.ReadFile(d.at(name)) }
func (d Folder) Write(name string, b []byte) error   { return os.WriteFile(d.at(name), b, 0o644) }
func (d Folder) Create(name string) (File, error)    { return file(os.Create(d.at(name))) }
func (d Folder) Rename(from, to string) error        { return os.Rename(d.at(from), d.at(to)) }
func (d Folder) Remove(name string) error            { return os.Remove(d.at(name)) }
func (d Folder) Open(n string, e bool) (File, error) { return file(openShared(d.at(n), e)) }

func file(f *os.File, err error) (File, error) {
	if err != nil {
		return nil, err
	}
	return f, nil
}
