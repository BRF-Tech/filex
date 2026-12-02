package wasmplugin

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// ── The loopback source ────────────────────────────────────────────────
//
// ffmpeg and ffprobe read the file from filex itself: an HTTP listener on
// 127.0.0.1 (::1 where there is no IPv4 loopback), on a port of its own that
// the system picks, started the first time a stream or a probe needs it.
// It is not the router filex serves the world from, so no reverse proxy,
// no other container and no browser reaches it, and it answers only
//
//	GET|HEAD /src/<token>
//
// for a token a session or a probe holds, from a loopback peer, with byte
// ranges read from the storage as they are asked for (the driver's ranged
// read where it has one). Nothing is copied first, so no size limit applies:
// a 40 GB film is read the way a browser would read it.
//
// filex writes this address into ffmpeg's command line itself; an app never
// names an input (mediacmd), and the source token never reaches the app or
// the browser.

const mediaSourcePrefix = "/src/"

type mediaSourceState struct {
	mu   sync.Mutex
	srv  *http.Server
	base string
	err  error
}

// sourceBase is the loopback listener's address (`http://127.0.0.1:<port>`),
// started on first use.
func (m *mediaManager) sourceBase() (string, error) {
	st := &m.source
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.srv != nil {
		return st.base, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		ln, err = net.Listen("tcp", "[::1]:0")
	}
	if err != nil {
		st.err = err
		return "", err
	}
	st.srv = &http.Server{
		Handler:           http.HandlerFunc(m.serveSource),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	st.base = "http://" + ln.Addr().String()
	srv := st.srv
	go func() { _ = srv.Serve(ln) }()
	return st.base, nil
}

func (st *mediaSourceState) stop() {
	st.mu.Lock()
	srv := st.srv
	st.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

// serveSource answers one read of ffmpeg's or ffprobe's.
func (m *mediaManager) serveSource(w http.ResponseWriter, r *http.Request) {
	if !loopbackPeer(r.RemoteAddr) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token, ok := strings.CutPrefix(r.URL.Path, mediaSourcePrefix)
	if !ok || strings.Contains(token, "/") {
		http.NotFound(w, r)
		return
	}
	f, ok := m.srcFor(token)
	if !ok {
		http.NotFound(w, r)
		return
	}
	src, err := m.openSource(f)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	seek := storage.NewRangeSeeker(r.Context(), src, f.size)
	defer seek.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, seek)
}

// openSource is the ranged reader of a file, its storage resolved now: a
// session outlives the call that opened it, and the driver it had then.
func (m *mediaManager) openSource(f mediaFile) (storage.RangeSource, error) {
	resolve := m.reg.opts.StorageResolver
	if resolve == nil {
		return nil, errors.New("no storage resolver")
	}
	drv, err := resolve(f.storageID)
	if err != nil {
		return nil, err
	}
	if drv == nil {
		return nil, errors.New("no storage")
	}
	return rangeOf(drv, f.rel), nil
}

// loopbackPeer: the peer is this machine.
func loopbackPeer(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return false
	}
	return ap.Addr().Unmap().IsLoopback()
}

// rangeOf is a ranged reader of one file of a driver: the driver's own
// ranged read where it has one, else a read from the start that discards
// up to the offset - slow for a far seek on such a storage, never wrong.
func rangeOf(drv storage.Driver, rel string) storage.RangeSource {
	if rr, ok := drv.(storage.RangeReader); ok {
		return storage.BoundRange{Reader: rr, Path: rel}
	}
	return skipRange{drv: drv, rel: rel}
}

// skipRange is a RangeSource over a driver that cannot start at an offset.
type skipRange struct {
	drv storage.Driver
	rel string
}

func (s skipRange) ReadRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	if off < 0 {
		return nil, errors.New("negative offset")
	}
	rc, err := s.drv.Read(ctx, s.rel)
	if err != nil {
		return nil, err
	}
	if off > 0 {
		if _, err := io.CopyN(io.Discard, rc, off); err != nil {
			_ = rc.Close()
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			return nil, err
		}
	}
	return storage.LimitReadCloser(rc, length), nil
}
