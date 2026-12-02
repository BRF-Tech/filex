package wasmplugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/enginebin"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/mediacmd"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── The stream address: GET <base>/_appui/_media/<app>/<token> ──────────
//
// On the interface origin, beside the interfaces' packages, and like them
// outside every auth chain: the token in the path is the credential. A
// cookie or an Authorization header is not read - WebKit sends filex's
// session cookie with a sandboxed frame's requests to its own site, and an
// address that honoured it would be a way for any page to read a person's
// files. The interface's media-src names this path for its own app only
// (uipolicy.go), and `_media` cannot be an app's name (nameRe), so the path
// never meets a package.
//
// filex's access log writes the path with the token replaced
// (api.redactMediaPath). ⚠ A reverse proxy or a CDN in front of filex writes
// its own log, with the whole address: the token is in it, and works until
// the session ends (docs/CONFIGURATION.md → Streaming media).
//
// No `Access-Control-Allow-Origin`: a <video> or <audio> element plays the
// address without CORS (a no-cors request, which media-src allows), and an
// address that any origin could read with fetch() is one any page holding it
// could copy out. Up to the first 0.63 candidates it said `*`.

// mediaPathSegment is the stream route's segment under UIPrefix.
const mediaPathSegment = "_media"

// MediaPathPrefix is the stream route under the base path, for the router
// and the access log: `/_appui/_media/`.
const MediaPathPrefix = UIPrefix + mediaPathSegment + "/"

// MediaHandler answers the stream addresses. Mount it at
// `<base>/_appui/_media/*` (GET and HEAD); it reads the app and the token
// from the end of the path, so the base path is the router's business.
func (r *Registry) MediaHandler() http.Handler {
	return http.HandlerFunc(r.serveMedia)
}

func (r *Registry) serveMedia(w http.ResponseWriter, req *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Referrer-Policy", "no-referrer")
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	app, token, ok := r.splitMediaPath(req.URL.Path)
	if !ok {
		http.NotFound(w, req)
		return
	}
	m := r.media()
	s := m.byBrowserToken(app, token)
	if s == nil || !m.checkAccess(req.Context(), s) {
		http.NotFound(w, req)
		return
	}
	switch s.mode {
	case wire.MediaModeDirect:
		m.serveDirect(w, req, s)
	case wire.MediaModeTranscode:
		start, err := mediacmd.ParseStart(req.URL.Query().Get("start"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.serveTranscode(w, req, s, start)
	default:
		http.NotFound(w, req)
	}
}

// splitMediaPath reads `/_appui/_media/<app>/<token>` - from the start of
// the path the router hands over (the base path taken off), or after the
// base path itself: exactly two segments, the app's name and the token.
// ⚠ Up to the first 0.63 candidates it searched the path from the END, so
// `/_appui/_media/A/x/_appui/_media/B/<token>` - an address under app A's
// media-src - served app B's session.
func (r *Registry) splitMediaPath(p string) (app, token string, ok bool) {
	rest, found := strings.CutPrefix(p, MediaPathPrefix)
	if !found {
		if base := strings.TrimRight(r.opts.BasePath, "/"); base != "" {
			rest, found = strings.CutPrefix(p, base+MediaPathPrefix)
		}
	}
	if !found {
		return "", "", false
	}
	app, token, ok = strings.Cut(rest, "/")
	if !ok || !nameRe.MatchString(app) || token == "" || strings.Contains(token, "/") {
		return "", "", false
	}
	return app, token, true
}

// mediaWriter counts what reaches the browser into its session.
type mediaWriter struct {
	http.ResponseWriter
	s   *mediaSession
	now func() time.Time
}

func (w *mediaWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.s.touch(w.now(), int64(n))
	}
	return n, err
}

// Unwrap lets http.ResponseController reach the connection (flush, write
// deadline).
func (w *mediaWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// begin registers the request on its session; the context is cancelled and
// the connection's writes cut off when the session ends.
func (m *mediaManager) begin(w http.ResponseWriter, req *http.Request, s *mediaSession) (context.Context, *mediaReq, bool) {
	ctx, cancel := context.WithCancel(req.Context())
	q := &mediaReq{cancel: cancel, rc: http.NewResponseController(w)}
	if !m.admit(s, q) {
		cancel()
		return nil, nil, false
	}
	return ctx, q, true
}

func (m *mediaManager) end(s *mediaSession, q *mediaReq) {
	m.release(s, q)
	q.cancel()
}

// serveDirect serves the file as it is, with every range the browser asks
// for read from the storage when it asks.
func (m *mediaManager) serveDirect(w http.ResponseWriter, req *http.Request, s *mediaSession) {
	ctx, q, ok := m.begin(w, req, s)
	if !ok {
		http.NotFound(w, req)
		return
	}
	defer m.end(s, q)
	src, err := m.openSource(s.file)
	if err != nil {
		http.Error(w, "the file cannot be read now", http.StatusServiceUnavailable)
		return
	}
	seek := storage.NewRangeSeeker(ctx, src, s.file.size)
	defer seek.Close()
	w.Header().Set("Content-Type", s.contentType)
	http.ServeContent(&mediaWriter{ResponseWriter: w, s: s, now: m.now}, req.WithContext(ctx), "", time.Time{}, seek)
}

// serveTranscode runs ffmpeg from `start` and hands its fragmented MP4 to
// the browser as it comes. A request replaces the run the session had (a
// seek is a new request); the browser leaving stops the run's whole process
// group at once.
func (m *mediaManager) serveTranscode(w http.ResponseWriter, req *http.Request, s *mediaSession, start float64) {
	h := w.Header()
	h.Set("Content-Type", "video/mp4")
	h.Set("Accept-Ranges", "none")
	if req.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	bin := enginebin.Probe().Path(enginebin.FFmpeg)
	base, err := m.sourceBase()
	if bin == "" || err != nil {
		http.Error(w, "the stream cannot be made now", http.StatusServiceUnavailable)
		return
	}
	ctx, q, ok := m.begin(w, req, s)
	if !ok {
		http.NotFound(w, req)
		return
	}
	defer m.end(s, q)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := &mediaRun{cancel: cancel}
	switch m.takeRun(s, run) {
	case runEnded:
		http.NotFound(w, req)
		return
	case runTooSoon:
		w.Header().Set("Retry-After", strconv.Itoa(int(mediaRunEvery/time.Second)))
		http.Error(w, "the stream was started again too often", http.StatusTooManyRequests)
		return
	}

	input := base + mediaSourcePrefix + s.src
	args := m.transcodeArgs(s, input, start)
	runDir, err := os.MkdirTemp(m.reg.spoolRoot(), "media-")
	if err != nil {
		m.dropRun(s, run, nil, "", "")
		http.Error(w, "the stream cannot be made now", http.StatusServiceUnavailable)
		return
	}
	defer os.RemoveAll(runDir)

	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = runDir
	cmd.Env = mediaEnv(runDir)
	setProcAttr(cmd)
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = 5 * time.Second
	// The loopback address is taken out of the error output as it is
	// written, before the tail is cut: a cut through the address would
	// otherwise leave part of the source token in what the app reads.
	stderr := newScrubTail(mediaStderrBytes, input, s.src)
	cmd.Stderr = stderr
	// ⚠ os.Pipe, not StdoutPipe: Wait closes a StdoutPipe's read end while
	// the copy below may still be reading it.
	pr, pw, err := os.Pipe()
	if err != nil {
		m.dropRun(s, run, nil, "", "")
		http.Error(w, "the stream cannot be made now", http.StatusServiceUnavailable)
		return
	}
	cmd.Stdout = pw
	// The cgroup's out-of-memory kills as the run starts: a rise by the time
	// it was killed says why (exitReason).
	oomBefore, oomOK := mediaOOMKills()
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		m.dropRun(s, run, nil, "", "")
		m.reg.log.Warn("app-plugins: media: ffmpeg did not start", slog.String("plugin", s.app), slog.Any("err", err))
		http.Error(w, "the stream cannot be made now", http.StatusServiceUnavailable)
		return
	}
	_ = pw.Close()

	ended := m.pump(w, q, s, pr)
	// Read before anything below cancels it: whether the browser, the
	// session or filex stopped the run, rather than ffmpeg ending.
	stopped := runCtx.Err() != nil
	if ended {
		// ffmpeg closed its output: it is writing nothing more and exits;
		// one that lingers is stopped all the same.
		t := time.AfterFunc(10*time.Second, cancel)
		defer t.Stop()
	} else {
		cancel()
	}
	_ = pr.Close()
	werr := cmd.Wait()
	code := -1
	reason := ""
	var ee *exec.ExitError
	switch {
	case !ended || stopped:
	case werr == nil:
		code = 0
	case errors.As(werr, &ee) && runCtx.Err() == nil:
		// -1 is a signal filex did not send (its own stops are the cases
		// above): killed, perhaps for memory (task #385).
		code = ee.ExitCode()
		reason = exitReason(code, oomBefore, oomOK)
	}
	m.dropRun(s, run, &code, reason, stderr.String())
}

// pump copies ffmpeg's output to the browser: the header only once there is
// a first byte (an ffmpeg that fails at once is a 503, not an empty 200).
// It answers whether the output ended (ffmpeg closed it, by itself or
// stopped) rather than the browser refusing a write.
func (m *mediaManager) pump(w http.ResponseWriter, q *mediaReq, s *mediaSession, pr *os.File) bool {
	buf := make([]byte, 64<<10)
	mw := &mediaWriter{ResponseWriter: w, s: s, now: m.now}
	wrote := false
	for {
		n, rerr := pr.Read(buf)
		if n > 0 {
			if !wrote {
				w.WriteHeader(http.StatusOK)
				wrote = true
			}
			if _, err := mw.Write(buf[:n]); err != nil {
				return false
			}
			_ = q.rc.Flush()
		}
		if rerr != nil {
			if !wrote {
				http.Error(w, "the stream could not be made", http.StatusServiceUnavailable)
			}
			return errors.Is(rerr, io.EOF)
		}
	}
}

// What takeRun answers.
const (
	runTaken = iota
	runEnded
	runTooSoon
)

// takeRun makes run the session's one ffmpeg, stopping the one it had -
// when the session is open and the address has a start left (runCredit:
// mediaRunBurst at once, one more every mediaRunEvery).
func (m *mediaManager) takeRun(s *mediaSession, run *mediaRun) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.ended != "" {
		return runEnded
	}
	now := m.now()
	if el := now.Sub(s.runCreditAt); el > 0 {
		s.runCredit = min(mediaRunBurst, s.runCredit+float64(el)/float64(mediaRunEvery))
	}
	s.runCreditAt = now
	if s.runCredit < 1 {
		return runTooSoon
	}
	s.runCredit--
	if s.run != nil {
		s.run.cancel()
	}
	s.run = run
	s.runs++
	return runTaken
}

// dropRun records how a run ended (its exit code, why it was killed, its
// error output), and forgets it unless a newer one took its place.
func (m *mediaManager) dropRun(s *mediaSession, run *mediaRun, exit *int, reason, stderr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.run == run {
		s.run = nil
	}
	if exit != nil {
		s.lastExit = exit
		s.exitReason = reason
		s.stderrTail = stderr
	}
}

// transcodeArgs is ffmpeg's whole command line: everything around the app's
// options is filex's (docs: What a transcode may say), with the thread
// counts of mediacmd.LimitThreads (task #385: the app writes no input
// option, so the input's `-threads` is filex's).
func (m *mediaManager) transcodeArgs(s *mediaSession, input string, start float64) []string {
	args := []string{"-nostdin", "-hide_banner", "-nostats", "-loglevel", "error"}
	args = append(args, hwFlags(s.hwaccel, m.renderDevice())...)
	args = append(args, mediacmd.InputGuard(mediacmd.ProtocolWhitelist)...)
	if start > 0 {
		args = append(args, "-ss", strconv.FormatFloat(start, 'f', -1, 64))
	}
	args = append(args, "-i", input)
	args = append(args, s.args...)
	args = append(args, "-f", "mp4", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "pipe:1")
	return mediacmd.LimitThreads(args, ffmpegThreads())
}

// hwFlags are the input-side flags of a hardware kind, with the device filex
// found: the app names the kind and nothing else.
func hwFlags(kind, device string) []string {
	switch kind {
	case wire.MediaHWVAAPI:
		return []string{"-init_hw_device", "vaapi=va:" + device, "-filter_hw_device", "va",
			"-hwaccel", "vaapi", "-hwaccel_device", "va", "-hwaccel_output_format", "vaapi"}
	case wire.MediaHWQSV:
		return []string{"-init_hw_device", "vaapi=va:" + device, "-init_hw_device", "qsv=qs@va", "-filter_hw_device", "qs",
			"-hwaccel", "qsv", "-hwaccel_device", "qs", "-hwaccel_output_format", "qsv"}
	case wire.MediaHWNVENC:
		return []string{"-init_hw_device", "cuda=cu:0", "-filter_hw_device", "cu",
			"-hwaccel", "cuda", "-hwaccel_device", "cu", "-hwaccel_output_format", "cuda"}
	}
	return nil
}

// scrubTail keeps the last bytes of ffmpeg's error output with the loopback
// address and the source token taken out AS THEY ARE WRITTEN, before the
// tail is cut: the source token is filex's, and an app reads the tail
// (media_stream_state). Up to the first 0.63 candidates the address was
// replaced in the tail after it was cut, and a cut through it left part of
// the token behind.
type scrubTail struct {
	tail    tailBuffer
	secrets []string
	// held is what may still be the start of a secret the next write
	// completes.
	held []byte
}

func newScrubTail(max int, secrets ...string) *scrubTail {
	t := &scrubTail{tail: tailBuffer{max: max}}
	for _, s := range secrets {
		if s != "" {
			t.secrets = append(t.secrets, s)
		}
	}
	return t
}

// longest is the length of the longest secret.
func (t *scrubTail) longest() int {
	n := 0
	for _, s := range t.secrets {
		n = max(n, len(s))
	}
	return n
}

func (t *scrubTail) Write(p []byte) (int, error) {
	buf := scrubSecrets(string(t.held)+string(p), t.secrets)
	keep := min(len(buf), max(0, t.longest()-1))
	_, _ = t.tail.Write([]byte(buf[:len(buf)-keep]))
	t.held = []byte(buf[len(buf)-keep:])
	return len(p), nil
}

// String is the tail, the bytes held back included (scrubbed: a secret
// they would start is not whole).
func (t *scrubTail) String() string {
	if len(t.held) > 0 {
		_, _ = t.tail.Write(t.held)
		t.held = nil
	}
	return t.tail.String()
}

// scrubSecrets replaces every secret in text with <input>, longest first (the
// address contains the token).
func scrubSecrets(text string, secrets []string) string {
	sorted := append([]string(nil), secrets...)
	sort.Slice(sorted, func(i, j int) bool { return len(sorted[i]) > len(sorted[j]) })
	for _, s := range sorted {
		text = strings.ReplaceAll(text, s, "<input>")
	}
	return text
}
