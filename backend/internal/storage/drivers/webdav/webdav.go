// Package webdav is a Storage Driver fronting a WebDAV server.
//
// Tested against Nextcloud, ownCloud, Apache mod_dav, nginx-dav, and
// SabreDAV. Authenticates via Basic auth — Bearer is V2.
package webdav

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/stall"
)

func init() {
	storage.Register("webdav", func() storage.Driver { return &Driver{} })
}

// Driver is the WebDAV storage driver.
type Driver struct {
	endpoint *url.URL
	// basePath is endpoint.Path joined with the configured root — the
	// prefix every request is built from and stripped against.
	basePath string
	user     string
	pass     string
	client   *http.Client
	// policy bounds how long a server that does not answer is waited for
	// (timeout.go); what names the server in the error that says so.
	policy stall.Policy
	what   string
	// maxAnswer bounds a listing's answer in bytes, 0 for no bound: a guarded
	// driver's server is anybody's (guarded.go).
	maxAnswer int64
	// skipTLSVerify: the connection's own insecure_skip_tls_verify.
	skipTLSVerify bool
	folders       knownFolders // parents.go
}

// Name implements storage.Driver.
func (d *Driver) Name() string { return "webdav" }

// Init configures the driver. Required: url, user, root; password optional
// (some servers authenticate the URL itself).
//
// The config keys are declared in descriptor.go — keep the two in step,
// there is a test that fails when they drift. Legacy spellings are read
// through the descriptor's aliases ("username" for user, "base_path" /
// "remote_path" for root).
//
// root scopes the mount below the base URL. A row saved before the driver
// read it has no root, which joins to nothing: the mount stays exactly
// where it was.
func (d *Driver) Init(_ context.Context, cfg map[string]any) error {
	rawURL := storage.ConfigString(cfg, "url")
	user := storage.ConfigString(cfg, "user", "username")
	pass := storage.ConfigString(cfg, "password")
	root := storage.ConfigString(cfg, "root", "base_path", "remote_path")
	if rawURL == "" || user == "" {
		return errors.New("webdav: url and user required")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("webdav: bad url: %w", err)
	}
	d.endpoint = u
	d.basePath = path.Join(u.Path, root)
	d.user = user
	d.pass = pass
	// ⚠ No http.Client.Timeout: it bounds the WHOLE request, body included,
	// so the 60 s it used to be cut every transfer longer than a minute
	// (issue #73). Silence is bounded per attempt instead (timeout.go).
	d.policy = stall.Settings{
		AttemptTimeout: cfg["attempt_timeout_s"],
		MaxAttempts:    cfg["max_attempts"],
		TotalTimeout:   cfg["total_timeout_s"],
	}.Policy(defaults)
	d.skipTLSVerify, _ = cfg["insecure_skip_tls_verify"].(bool)
	d.client = &http.Client{Transport: d.transport()}
	d.what = "webdav server " + (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
	return nil
}

// Capabilities — WebDAV supports everything except Presign and Watch.
func (d *Driver) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		Read:   true,
		Range:  true,
		Write:  true,
		Move:   true,
		Copy:   true,
		Delete: true,
		Mkdir:  true,
	}
}

func (d *Driver) urlFor(p string) string {
	clean := strings.TrimLeft(path.Clean("/"+p), "/")
	u := *d.endpoint
	u.Path = path.Join(d.basePath, clean)
	return u.String()
}

// Standard PROPFIND XML body — Depth: 1.
const propfindBody = `<?xml version="1.0" encoding="utf-8" ?>
<D:propfind xmlns:D="DAV:">
  <D:prop>
    <D:displayname/>
    <D:getcontentlength/>
    <D:getlastmodified/>
    <D:getetag/>
    <D:getcontenttype/>
    <D:resourcetype/>
  </D:prop>
</D:propfind>`

// multistatusResponse models the WebDAV Multi-Status XML reply.
type multistatusResponse struct {
	XMLName   xml.Name `xml:"multistatus"`
	Responses []struct {
		Href     string `xml:"href"`
		Propstat struct {
			Prop struct {
				DisplayName  string `xml:"displayname"`
				ContentLen   string `xml:"getcontentlength"`
				LastModified string `xml:"getlastmodified"`
				ETag         string `xml:"getetag"`
				ContentType  string `xml:"getcontenttype"`
				ResourceType struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

// List implements storage.Driver.
func (d *Driver) List(ctx context.Context, p string) ([]storage.Object, error) {
	if err := storage.StaysUnder(p); err != nil {
		return nil, err
	}
	resp, err := d.exchange(ctx, propfind(p, "1"), true)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, storage.ErrNotFound
	}
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, &answerError{op: "list", code: resp.StatusCode}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("webdav: list: %w", err)
	}
	var ms multistatusResponse
	if err := xml.Unmarshal(body, &ms); err != nil {
		return nil, fmt.Errorf("webdav: parse: %w", err)
	}
	out := make([]storage.Object, 0, len(ms.Responses))
	parentClean := strings.TrimLeft(path.Clean("/"+p), "/")
	for _, r := range ms.Responses {
		// ⚠ PathUnescape: an href is a path, where `+` is a plus sign.
		// QueryUnescape read it as a space, and a server that leaves `+`
		// unescaped (it may) then had `a+b.txt` listed as `a b.txt`, which
		// is not there. A href that does not decode is used as it came
		// rather than as an empty name, which dropped the entry silently.
		href, err := url.PathUnescape(r.Href)
		if err != nil {
			href = r.Href
		}
		// Some servers answer whole addresses, not paths (RFC 4918 allows both).
		if u, err := url.Parse(r.Href); err == nil && u.Scheme != "" && u.Host != "" {
			href = u.Path
		}
		// Strip the mount prefix (base URL path + root) so the reported
		// path is relative to the storage, not to the server.
		hrefPath := strings.Trim(strings.TrimPrefix(href, d.basePath), "/")
		if hrefPath == parentClean {
			continue
		}
		name := path.Base(hrefPath)
		// `.` and `..` name no entry, and joined to a path they would leave it.
		if name == "" || name == "." || name == ".." || name == "/" {
			continue
		}
		obj := storage.Object{
			Path: path.Join(p, name),
			Name: name,
			Etag: r.Propstat.Prop.ETag,
			Mime: r.Propstat.Prop.ContentType,
		}
		if r.Propstat.Prop.ResourceType.Collection != nil {
			obj.Kind = storage.KindDirectory
		} else {
			obj.Kind = storage.KindFile
			if n, err := strconv.ParseInt(r.Propstat.Prop.ContentLen, 10, 64); err == nil && n >= 0 {
				obj.Size = n
			} else {
				obj.Metadata = map[string]string{storage.MetaSizeUnknown: "1"}
			}
			if t, err := time.Parse(time.RFC1123, r.Propstat.Prop.LastModified); err == nil {
				obj.Mtime = t
			}
		}
		out = append(out, obj)
	}
	return out, nil
}

// Stat implements storage.Driver — emulated via PROPFIND Depth:0.
func (d *Driver) Stat(ctx context.Context, p string) (storage.Object, error) {
	if err := storage.StaysUnder(p); err != nil {
		return storage.Object{}, err
	}
	resp, err := d.exchange(ctx, propfind(p, "0"), true)
	if err != nil {
		return storage.Object{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return storage.Object{}, storage.ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		return storage.Object{}, &answerError{op: "stat", code: resp.StatusCode}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return storage.Object{}, fmt.Errorf("webdav: stat: %w", err)
	}
	var ms multistatusResponse
	if err := xml.Unmarshal(body, &ms); err != nil {
		return storage.Object{}, err
	}
	if len(ms.Responses) == 0 {
		return storage.Object{}, storage.ErrNotFound
	}
	r := ms.Responses[0]
	obj := storage.Object{
		Path: p,
		Name: path.Base(p),
		Etag: r.Propstat.Prop.ETag,
		Mime: r.Propstat.Prop.ContentType,
	}
	if r.Propstat.Prop.ResourceType.Collection != nil {
		obj.Kind = storage.KindDirectory
	} else {
		obj.Kind = storage.KindFile
		if n, err := strconv.ParseInt(r.Propstat.Prop.ContentLen, 10, 64); err == nil {
			obj.Size = n
		}
		if t, err := time.Parse(time.RFC1123, r.Propstat.Prop.LastModified); err == nil {
			obj.Mtime = t
		}
	}
	return obj, nil
}

// quotaBody asks for RFC 4331's two quota properties and nothing else.
const quotaBody = `<?xml version="1.0" encoding="utf-8" ?>
<D:propfind xmlns:D="DAV:">
  <D:prop>
    <D:quota-available-bytes/>
    <D:quota-used-bytes/>
  </D:prop>
</D:propfind>`

// quotaMultistatus is the answer to quotaBody. A server that knows one of the
// two properties and not the other answers them in separate propstats (200 and
// 404), hence the slice.
type quotaMultistatus struct {
	Responses []struct {
		Propstat []struct {
			Prop struct {
				Available string `xml:"quota-available-bytes"`
				Used      string `xml:"quota-used-bytes"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

// Space implements storage.SpaceReporter through RFC 4331's quota properties,
// which Nextcloud, ownCloud, Apache mod_dav, IIS and filex's own /dav answer.
// The server says what the account has left and what it has used; the size is
// the two added, which is how Windows draws a mapped WebDAV drive as well.
//
// Asked at the storage's root whatever p is: a server keeps one quota per
// account, and Volume says so, so two storages on one account are counted
// once.
func (d *Driver) Space(ctx context.Context, _ string) (storage.Space, error) {
	c := propfind("", "0")
	c.xml = quotaBody
	resp, err := d.exchange(ctx, c, true)
	if err != nil {
		return storage.Space{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return storage.Space{}, storage.ErrNotFound
	}
	if resp.StatusCode != http.StatusMultiStatus {
		return storage.Space{}, fmt.Errorf("webdav: quota http %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	var ms quotaMultistatus
	if err := xml.Unmarshal(body, &ms); err != nil {
		return storage.Space{}, fmt.Errorf("webdav: parse: %w", err)
	}
	var availText, usedText string
	if len(ms.Responses) > 0 {
		for _, ps := range ms.Responses[0].Propstat {
			if ps.Prop.Available != "" {
				availText = ps.Prop.Available
			}
			if ps.Prop.Used != "" {
				usedText = ps.Prop.Used
			}
		}
	}
	// Missing, or one of the negative markers some servers send instead of a
	// number (Nextcloud: -3 for no quota, -2 for not computed yet): the server
	// cannot tell, which is not the same as a full disk.
	avail, err := strconv.ParseInt(strings.TrimSpace(availText), 10, 64)
	if err != nil || avail < 0 {
		return storage.Space{}, storage.ErrUnsupported
	}
	used, err := strconv.ParseInt(strings.TrimSpace(usedText), 10, 64)
	if err != nil || used < 0 {
		used = 0
	}
	return storage.Space{
		Total:  uint64(avail) + uint64(used),
		Used:   uint64(used),
		Free:   uint64(avail),
		Volume: "webdav://" + d.user + "@" + d.endpoint.Host,
	}, nil
}

// Read implements storage.Driver.
func (d *Driver) Read(ctx context.Context, p string) (io.ReadCloser, error) {
	if err := storage.StaysUnder(p); err != nil {
		return nil, err
	}
	resp, err := d.exchange(ctx, call{method: http.MethodGet, path: p}, false)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, storage.ErrNotFound
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, &answerError{op: "read", code: resp.StatusCode}
	}
	return resp.Body, nil
}

// ReadRange implements storage.RangeReader with a `Range:` request header
// on GET.
//
// ⚠ A WebDAV server is free to ignore Range and answer 200 with the whole
// body. Returning that body as if it started at off would hand the caller
// the wrong bytes — silent corruption — so a 200 is an error whenever off
// > 0. At off == 0 the body is correct by construction (it starts where we
// asked), so the response is accepted and simply capped at length.
func (d *Driver) ReadRange(ctx context.Context, p string, off, length int64) (io.ReadCloser, error) {
	if err := storage.StaysUnder(p); err != nil {
		return nil, err
	}
	if off < 0 {
		return nil, fmt.Errorf("webdav: negative range offset %d", off)
	}
	if length == 0 {
		return storage.EmptyReadCloser(), nil
	}
	rng := fmt.Sprintf("bytes=%d-", off)
	if length > 0 {
		rng = fmt.Sprintf("bytes=%d-%d", off, off+length-1)
	}
	resp, err := d.exchange(ctx, call{method: http.MethodGet, path: p, header: http.Header{"Range": {rng}}}, false)
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		resp.Body.Close()
		return nil, storage.ErrNotFound
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		// Offset at or past EOF — a short read, not a failure.
		resp.Body.Close()
		return storage.EmptyReadCloser(), nil
	case resp.StatusCode == http.StatusPartialContent:
		// The server honoured it; it may have returned a shorter window
		// than asked for, which LimitReadCloser tolerates.
		return storage.LimitReadCloser(resp.Body, length), nil
	case resp.StatusCode == http.StatusOK && off == 0:
		return storage.LimitReadCloser(resp.Body, length), nil
	case resp.StatusCode == http.StatusOK:
		resp.Body.Close()
		return nil, fmt.Errorf("webdav: server ignored Range %s (answered 200); refusing to serve wrong bytes", rng)
	default:
		resp.Body.Close()
		return nil, fmt.Errorf("webdav: read range http %d", resp.StatusCode)
	}
}

// Write implements storage.Writer.
func (d *Driver) Write(ctx context.Context, p string, r io.Reader, size int64) error {
	if err := storage.StaysUnder(p); err != nil {
		return err
	}
	return d.write(ctx, p, r, size, "")
}

// WriteWithMime is Write carrying the object's Content-Type. A WebDAV server
// that keeps DAV:getcontenttype from the PUT request (RFC 4918) then answers
// the same type in Stat, so the declared type survives on this file-backed
// storage. Servers that derive the property themselves may ignore the header.
func (d *Driver) WriteWithMime(ctx context.Context, p string, r io.Reader, size int64, mime string) error {
	if err := storage.StaysUnder(p); err != nil {
		return err
	}
	return d.write(ctx, p, r, size, mime)
}

func (d *Driver) write(ctx context.Context, p string, r io.Reader, size int64, mime string) error {
	if err := d.makeParent(ctx, p); err != nil {
		return err
	}
	c := call{method: http.MethodPut, path: p, stream: r, size: size}
	if mime != "" {
		c.header = http.Header{"Content-Type": {mime}}
	}
	resp, err := d.exchange(ctx, c, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusRequestEntityTooLarge {
		// The server (or the proxy in front of it: nginx's
		// client_max_body_size, a Nextcloud upload limit) refuses the file for
		// its size - storage.IsTooLarge, which every door answers as the
		// client's to change rather than as a fault to retry (issue #159).
		return fmt.Errorf("%w: webdav: write http %d", storage.ErrTooLarge, resp.StatusCode)
	}
	d.folders.check(p, resp.StatusCode)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("webdav: write http %d", resp.StatusCode)
	}
	return nil
}

// Move implements storage.Mover.
func (d *Driver) Move(ctx context.Context, src, dst string) error {
	if err := storage.StaysUnder(src, dst); err != nil {
		return err
	}
	if err := d.makeParent(ctx, dst); err != nil {
		return err
	}
	d.folders.forget(src)
	resp, err := d.exchange(ctx, call{method: "MOVE", path: src, header: d.destination(dst)}, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	d.folders.check(dst, resp.StatusCode)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("webdav: move http %d", resp.StatusCode)
	}
	return nil
}

// Copy implements storage.Copier.
func (d *Driver) Copy(ctx context.Context, src, dst string) error {
	if err := storage.StaysUnder(src, dst); err != nil {
		return err
	}
	if err := d.makeParent(ctx, dst); err != nil {
		return err
	}
	resp, err := d.exchange(ctx, call{method: "COPY", path: src, header: d.destination(dst)}, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	d.folders.check(dst, resp.StatusCode)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("webdav: copy http %d", resp.StatusCode)
	}
	return nil
}

// Delete implements storage.Deleter.
func (d *Driver) Delete(ctx context.Context, p string) error {
	if err := storage.StaysUnder(p); err != nil {
		return err
	}
	d.folders.forget(p)
	resp, err := d.exchange(ctx, call{method: http.MethodDelete, path: p}, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("webdav: delete http %d", resp.StatusCode)
	}
	return nil
}

// Mkdir implements storage.Mkdirer (MKCOL).
func (d *Driver) Mkdir(ctx context.Context, p string) error {
	if err := storage.StaysUnder(p); err != nil {
		return err
	}
	status, err := d.mkcol(ctx, p)
	if err == nil && status == http.StatusConflict {
		// The folder above is not there either.
		if err = d.makeParent(ctx, p); err == nil {
			status, err = d.mkcol(ctx, p)
		}
	}
	if err != nil {
		return err
	}
	if !made(status) {
		return fmt.Errorf("webdav: mkdir http %d", status)
	}
	return nil
}
