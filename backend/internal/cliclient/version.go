package cliclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Which version of a file an answer is about - what a program that keeps
// bytes of a remote file needs and a whole-file copy does not (issue #195).
//
// `filex mount` reads a file in pieces, minutes apart, and keeps the pieces.
// Without a name for the version they came from it cannot tell its copy from
// the file somebody else has saved since, and it hands out the old one.

// fileVersionHeader names the version a download's bytes are of, as
// "<size>:<mtime ms>" - the form an upload's precondition takes. Servers
// before 0.72 do not send it.
const fileVersionHeader = "X-Filex-Version"

// fileTransferHeader is on a download whose bytes come from an upload that is
// still on its way to the storage: that upload's id. When it arrives the file
// gets the storage's date, so its version changes while its bytes do not.
const fileTransferHeader = "X-Filex-Transfer"

// fileContentHeader names the bytes themselves, where the file's storage keeps
// such a name (an object store's digest). An older server, and one whose
// storage has none, does not send it.
const fileContentHeader = "X-Filex-Content"

// FileVersion is one version of a remote file, as an answer described it: its
// size and date, which is what the server tells versions apart by.
type FileVersion struct {
	Size int64
	// Stored is how long the file is on the server when that is not Size, else
	// 0: the content of an encrypted file is shorter than the file
	// (internal/e2eview). The server knows a version by this length, so the
	// version's name and its precondition are made of it.
	Stored  int64
	ModTime time.Time
	// Exact: ModTime is the server's own date to the millisecond. Not so for
	// a server before 0.72, whose download says it in whole seconds.
	Exact bool
	// Transfer is the upload these bytes are still arriving from, or "".
	Transfer string
	// Content names the bytes, or is "" (SameBytes).
	Content string
	// Asked is the server's clock when it answered, in whole seconds.
	Asked time.Time
}

// stored is the file's length on the server.
func (v FileVersion) stored() int64 {
	if v.Stored > 0 {
		return v.Stored
	}
	return v.Size
}

// String is the version's name, "<size>:<mtime ms>".
func (v FileVersion) String() string {
	var ms int64
	if !v.ModTime.IsZero() {
		ms = v.ModTime.UnixMilli()
	}
	return strconv.FormatInt(v.stored(), 10) + ":" + strconv.FormatInt(ms, 10)
}

// Expect is the precondition naming this version (UploadTo), or "" when the
// answer did not name it exactly enough: a listing does (ListEntry.Version).
func (v FileVersion) Expect() string {
	if !v.Exact || v.Transfer != "" {
		return ""
	}
	return v.String()
}

// Same reports whether a file described as v, and as now later on, is one
// version of it: nobody has written it in between.
func (v FileVersion) Same(now FileVersion) bool {
	if v.stored() != now.stored() {
		return false
	}
	// An upload reaching its storage changes the date and nothing else.
	if v.Transfer != "" && (now.Transfer == v.Transfer || now.Transfer == "") {
		return true
	}
	if v.Exact && now.Exact {
		return v.ModTime.UnixMilli() == now.ModTime.UnixMilli()
	}
	return v.ModTime.Unix() == now.ModTime.Unix()
}

// WholeSeconds reports whether the storage seems to keep no finer date than a
// second (S3), or gives none at all.
func (v FileVersion) WholeSeconds() bool {
	return v.ModTime.IsZero() || v.ModTime.UnixMilli()%1000 == 0
}

// Settled reports whether the version names its content for good. It does not
// yet right after a save: a second save of the same length within the same
// tick of the storage's clock would carry the same size and the same date.
func (v FileVersion) Settled() bool {
	if v.ModTime.IsZero() || v.Asked.IsZero() {
		return false
	}
	tick := time.Second // Asked has whole seconds
	if v.WholeSeconds() {
		tick = 3 * time.Second // and some file systems count in twos
	}
	return v.Asked.Sub(v.ModTime) >= tick
}

// SameForSure is Same when the two descriptions leave no room for a save in
// between: the date is fine enough on both sides, or it had settled when v was
// asked. Otherwise - and when an upload has reached its storage since, with a
// date nobody has seen before - only the bytes can tell.
func (v FileVersion) SameForSure(now FileVersion) bool {
	if !v.Same(now) || v.Transfer != now.Transfer {
		return false
	}
	return v.Settled() || (v.Exact && now.Exact && !v.WholeSeconds())
}

// SameBytes reports that v and now hold the same bytes whatever their dates
// say. False when that is not known, too.
func (v FileVersion) SameBytes(now FileVersion) bool {
	return v.Content != "" && v.Content == now.Content && v.stored() == now.stored()
}

// VersionChangedError is a ranged read refused because the file is no longer
// the version the caller asked for. None of the other version's bytes are
// handed over.
type VersionChangedError struct {
	Remote string
	Now    FileVersion
}

func (e *VersionChangedError) Error() string {
	return e.Remote + ": the file changed on the server"
}

// namedVersion is the version an answer's headers name, or nil.
func namedVersion(h http.Header) *FileVersion {
	size, ms, _ := strings.Cut(h.Get(fileVersionHeader), ":")
	n, err1 := strconv.ParseInt(size, 10, 64)
	m, err2 := strconv.ParseInt(ms, 10, 64)
	if err1 != nil || err2 != nil {
		return nil
	}
	v := &FileVersion{Size: n, ModTime: time.UnixMilli(m), Exact: true,
		Transfer: h.Get(fileTransferHeader), Content: h.Get(fileContentHeader)}
	v.Asked, _ = http.ParseTime(h.Get("Date"))
	return v
}

// versionOf reads an answer's headers.
func versionOf(resp *http.Response) (FileVersion, error) {
	v := FileVersion{Size: -1, Transfer: resp.Header.Get(fileTransferHeader)}
	v.Asked, _ = http.ParseTime(resp.Header.Get("Date"))
	switch resp.StatusCode {
	case http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		cr := resp.Header.Get("Content-Range")
		if i := strings.LastIndexByte(cr, '/'); i >= 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(cr[i+1:]), 10, 64); err == nil {
				v.Size = n
			}
		}
	case http.StatusOK:
		v.Size = resp.ContentLength
	}
	if named := namedVersion(resp.Header); named != nil {
		if v.Size >= 0 && v.Size != named.Size {
			return v, fmt.Errorf("cliclient: the answer holds %d bytes of a file of %d", v.Size, named.Size)
		}
		return *named, nil
	}
	if v.Size < 0 {
		return v, errors.New("cliclient: the server did not report a size")
	}
	// A server before 0.72: the size and a date in whole seconds.
	v.ModTime, _ = http.ParseTime(resp.Header.Get("Last-Modified"))
	return v, nil
}

// rangeRequest is one GET of a file's bytes.
func (c *Client) rangeRequest(ctx context.Context, remote, rng string, asks ...string) (*http.Response, error) {
	rp, err := ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("action", "download")
	q.Set("path", rp.String())
	req, err := c.newRequest(ctx, http.MethodGet, managerPath, q, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", rng)
	for _, h := range asks {
		req.Header.Set(h, "1")
	}
	return c.HTTP.Do(req)
}

// versionOnlyHeader asks for the version's headers and none of the bytes
// (GitHub #216): 204 No Content.
const versionOnlyHeader = "X-Filex-Version-Only"

// Version asks which version of a file the server holds now. It costs one
// small request. A server before 0.76.1 reads the file's last byte for it:
// that range is the one request that answers with every header of a download,
// for an empty file too, and that no server counts as a download of the file.
func (c *Client) Version(ctx context.Context, remote string) (FileVersion, error) {
	resp, err := c.rangeRequest(ctx, remote, "bytes=-1", versionOnlyHeader)
	if err != nil {
		return FileVersion{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return FileVersion{}, apiErrorFrom(resp.StatusCode, b)
	}
	if resp.StatusCode == http.StatusPartialContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1)) // so the connection is used again
	}
	return versionOf(resp)
}

// ReadRangeOf is ReadRange of one version of the file: exactly length bytes at
// off, or an error. When the file is another version by now the answer is a
// *VersionChangedError, and a body that ends early is io.ErrUnexpectedEOF -
// never a short read, which a file system would take for the end of the file.
func (c *Client) ReadRangeOf(ctx context.Context, remote string, off, length int64, of FileVersion) ([]byte, error) {
	if off < 0 || length <= 0 || off+length > of.Size {
		return nil, fmt.Errorf("cliclient: bad range %d+%d of %d", off, length, of.Size)
	}
	resp, err := c.rangeRequest(ctx, remote, fmt.Sprintf("bytes=%d-%d", off, off+length-1))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent, http.StatusOK, http.StatusRequestedRangeNotSatisfiable:
	default:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, apiErrorFrom(resp.StatusCode, b)
	}
	now, err := versionOf(resp)
	if err != nil {
		return nil, err
	}
	if !of.Same(now) {
		return nil, &VersionChangedError{Remote: remote, Now: now}
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable ||
		(resp.StatusCode == http.StatusOK && off > 0) {
		return nil, ErrNoRange
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return buf, nil
}

// ListedIn finds the file called name in an upload's answer, which is the
// folder's listing as the upload left it; nil when the answer is another one.
func ListedIn(raw []byte, name string) *ListEntry {
	var res ListResult
	if json.Unmarshal(raw, &res) != nil {
		return nil
	}
	for i, f := range res.Files {
		if f.Basename == name && f.Type != "dir" {
			return &res.Files[i]
		}
	}
	return nil
}

// Version is the version a listing describes.
func (e ListEntry) Version() FileVersion {
	if e.LastModified <= 0 {
		return FileVersion{Size: e.Size, Stored: e.Stored}
	}
	return FileVersion{Size: e.Size, Stored: e.Stored, ModTime: time.UnixMilli(e.LastModified), Exact: true}
}
