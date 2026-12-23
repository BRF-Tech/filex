package wasmplugin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── Stream sessions ────────────────────────────────────────────────────
//
// A session is kept in memory and nowhere else: a restart ends them all. It
// belongs to one person, one app (by name AND row id: an app removed and
// installed again is another app) and one file, and it carries two tokens:
//
//   - the BROWSER token, in the address the interface plays
//     (<base>/_appui/_media/<app>/<token>). It is the credential of that
//     address: 32 random bytes, kept here only as its SHA-256.
//   - the SOURCE token, in the loopback address ffmpeg reads the file from
//     (media_source.go). Never handed to the app or the browser; scrubbed
//     from the ffmpeg error output the app may read.
//
// It ends when the app closes it, when another of the same person's in the
// same app takes its place over a limit, when it delivered nothing for the
// idle time, when its life is over, when the access asked again while it is
// read is gone (the account, the credential it was opened with, the tenant,
// the root, the ACL, an encrypted folder: SetMediaAccess), when the file is
// no longer the one it was opened on ("changed": its node, size, etag or
// modification time moved), or when filex stops. An ended session is
// answered by media_stream_state for a minute, then forgotten.

// mediaEndedKeep is how long an ended session is still answered.
const mediaEndedKeep = time.Minute

// mediaAccessEvery is how often a session being read asks again whether the
// person and the app may still read its file.
const mediaAccessEvery = 30 * time.Second

// mediaStderrBytes is how much of an ffmpeg's error output a session keeps.
const mediaStderrBytes = 4 << 10

// mediaFile is the file a session or a probe reads. A session's carries
// what tells the content apart (fingerprint): the storage's etag and
// modification time and the catalogue's node at the path, so a file written
// over, replaced, moved or deleted ends the session (sameFile) instead of
// serving whatever is at the path now.
type mediaFile struct {
	storageID int64
	rel       string
	size      int64
	etag      string
	mtime     time.Time
	nodeID    int64
}

// mediaOpen is a session about to be opened (hfMediaStreamOpen has judged
// the request).
type mediaOpen struct {
	app      string
	pluginID int64
	// userID is the person the session is for; on a share link
	// (share_view.go) it is 0 and shareID / visit say whose it is, and alive
	// asks again whether the link still serves the file.
	userID  int64
	shareID int64
	visit   string
	alive   func(ctx context.Context) bool
	// grant is what the person's request opened the session with, asked
	// again with the access (MediaAccessQuery).
	grant       MediaGrant
	file        mediaFile
	mode        string
	hwaccel     string
	args        []string
	contentType string
	// tenants are the call's (tenant.go): the session ends when the app is
	// switched off for them.
	tenants []int64
}

// mediaShareTranscodes is how many transcodes one share link runs at a time,
// whatever the per-person limit says: a link handed to a crowd is one
// person's worth of conversions, with the server's limit on top.
const mediaShareTranscodes = 1

// mediaShareSessions is how many sessions of either mode one share link
// holds at a time (every visit of it together), whatever the per-person
// limit says.
const mediaShareSessions = 4

// mediaLinkSessions is how many sessions every share link together holds on
// the server: links have a pool of their own, so visitors nobody signed in
// cannot take what the server keeps for its people.
const mediaLinkSessions = 32

// linkTranscodes is how many transcodes every share link together runs: half
// of the server's, rounded down - never the last one, which is kept for the
// people signed in (a server that runs one runs none for links).
func linkTranscodes(l MediaLimits) int { return l.MaxTranscodes / 2 }

// A transcode session's address may start ffmpeg again (a seek is a new
// request with ?start=) mediaRunBurst times in a row, and once every
// mediaRunEvery after that: a player seeking starts a few at once, a
// script restarting ffmpeg in a loop is answered 429.
const (
	mediaRunBurst = 8
	mediaRunEvery = 4 * time.Second
)

// mediaOwner is whose a session is: a person, or one visit of a share link.
type mediaOwner struct {
	userID  int64
	shareID int64
	visit   string
}

func (o *mediaOpen) owner() mediaOwner {
	return mediaOwner{userID: o.userID, shareID: o.shareID, visit: o.visit}
}

// principal is what the per-person limits count: the person, or the link
// (every visit of it).
func (w mediaOwner) principal() mediaOwner {
	if w.shareID != 0 {
		return mediaOwner{shareID: w.shareID}
	}
	return mediaOwner{userID: w.userID}
}

func (w mediaOwner) zero() bool { return w.userID == 0 && w.shareID == 0 }

type mediaSession struct {
	mediaOpen
	id       string
	tokenKey [32]byte
	srcKey   [32]byte
	src      string
	created  time.Time
	expires  time.Time
	// idle is the idle timeout the session was opened with (and the app was
	// told, idle_timeout_s): a limit changed later holds the sessions opened
	// after it, like the end time.
	idle time.Duration

	// lastNano is the last time a byte reached the browser (or a request
	// arrived), as Unix nanoseconds; bytes counts what reached it.
	lastNano atomic.Int64
	bytes    atomic.Int64

	// Guarded by mediaManager.mu.
	checked    time.Time
	ended      string
	endedAt    time.Time
	runs       int
	lastExit   *int
	exitReason string
	stderrTail string
	run        *mediaRun
	reqs       map[*mediaReq]struct{}
	// runCredit is how many ffmpeg starts the address has left
	// (mediaRunBurst at most, one more every mediaRunEvery), counted at
	// runCreditAt.
	runCredit   float64
	runCreditAt time.Time
}

// mediaReq is one request of the browser's being answered: ending the
// session unblocks it (a write the browser is not reading would otherwise
// hold the handler).
type mediaReq struct {
	cancel context.CancelFunc
	rc     *http.ResponseController
}

func (q *mediaReq) stop() {
	q.cancel()
	if q.rc != nil {
		_ = q.rc.SetWriteDeadline(time.Now())
	}
}

// mediaRun is the ffmpeg a transcode session is running; cancel stops its
// process group.
type mediaRun struct {
	cancel context.CancelFunc
}

// mediaSrc is a file the loopback source serves under one token: a
// session's, or a probe's for the length of the probe.
type mediaSrc struct {
	file mediaFile
}

type mediaManager struct {
	reg *Registry
	now func() time.Time
	// reapEvery is how often the reaper looks (5 seconds; tests move it).
	reapEvery time.Duration

	mu      sync.Mutex
	limits  MediaLimits
	access  func(ctx context.Context, q MediaAccessQuery) bool
	byID    map[string]*mediaSession
	byToken map[[32]byte]*mediaSession
	bySrc   map[[32]byte]*mediaSrc
	closed  bool
	reaping bool
	stopped chan struct{}

	source mediaSourceState
	hw     mediaHWState
}

func newMediaManager(r *Registry) *mediaManager {
	l := DefaultMediaLimits()
	if r.opts.Media.Limits != nil {
		l = *r.opts.Media.Limits
	}
	return &mediaManager{
		reg: r, now: time.Now, reapEvery: 5 * time.Second, limits: l.normal(),
		byID: map[string]*mediaSession{}, byToken: map[[32]byte]*mediaSession{},
		bySrc: map[[32]byte]*mediaSrc{}, stopped: make(chan struct{}),
	}
}

func (m *mediaManager) setLimits(l MediaLimits) {
	m.mu.Lock()
	m.limits = l.normal()
	m.mu.Unlock()
}

func (m *mediaManager) setAccess(fn func(ctx context.Context, q MediaAccessQuery) bool) {
	m.mu.Lock()
	m.access = fn
	m.mu.Unlock()
}

func (m *mediaManager) currentLimits() MediaLimits {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.limits
}

// newToken is 32 random bytes, base64url, and the SHA-256 it is kept as.
func newToken() (string, [32]byte) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("wasmplugin: no randomness: " + err.Error())
	}
	t := base64.RawURLEncoding.EncodeToString(b)
	return t, sha256.Sum256([]byte(t))
}

func tokenKey(t string) [32]byte { return sha256.Sum256([]byte(t)) }

// active counts the open transcodes, the server's and one person's (or one
// share link's: who.principal()).
func (m *mediaManager) active(who mediaOwner) wire.MediaActive {
	m.mu.Lock()
	defer m.mu.Unlock()
	var a wire.MediaActive
	for _, s := range m.byID {
		if s.ended == "" && s.mode == wire.MediaModeTranscode {
			a.Transcodes++
			if !who.zero() && s.owner().principal() == who.principal() {
				a.Mine++
			}
		}
	}
	return a
}

// open holds a new session to the limits, makes room for it among the same
// person's sessions in the same app when a per-person limit is reached, and
// opens it. A refused open ends nothing.
func (m *mediaManager) open(o mediaOpen) (*wire.MediaStream, error) {
	token, tk := newToken()
	src, sk := newToken()
	idb := make([]byte, 12)
	_, _ = rand.Read(idb)
	now := m.now()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, hostErr(wire.ErrUnavailable, "filex is stopping")
	}
	lim := m.limits
	who := o.owner()
	// The per-person limits, held by the person - or by the link, every
	// visit of it together, with at most mediaShareTranscodes transcodes.
	perT, perS, one := lim.MaxTranscodesPerUser, lim.MaxSessionsPerUser, "one person"
	if who.shareID != 0 {
		one = "one share link"
		perT = min(perT, mediaShareTranscodes)
		perS = min(perS, mediaShareSessions)
	}
	// links counts every share link's open sessions and linksT their
	// transcodes: the links' own pool (mediaLinkSessions, linkTranscodes).
	var mine, mineT, allT []*mediaSession
	links, linksT := 0, 0
	for _, s := range m.byID {
		if s.ended != "" {
			continue
		}
		if s.mode == wire.MediaModeTranscode {
			allT = append(allT, s)
		}
		if s.shareID != 0 {
			links++
			if s.mode == wire.MediaModeTranscode {
				linksT++
			}
		}
		if s.owner().principal() == who.principal() {
			mine = append(mine, s)
			if s.mode == wire.MediaModeTranscode {
				mineT = append(mineT, s)
			}
		}
	}
	free := map[*mediaSession]bool{}
	// take marks the oldest n of list that are this app's and the same
	// owner's as making way; false when there are not that many. On a link
	// the owner is the visit: one visitor's new stream never ends another
	// visitor's.
	take := func(list []*mediaSession, n int) bool {
		sort.Slice(list, func(i, j int) bool { return list[i].created.Before(list[j].created) })
		for _, s := range list {
			if n <= 0 {
				break
			}
			if s.app == o.app && s.pluginID == o.pluginID && s.owner() == who && !free[s] {
				free[s] = true
				n--
			}
		}
		return n <= 0
	}
	if o.mode == wire.MediaModeTranscode {
		if lim.MaxTranscodes <= 0 {
			return nil, hostErr(wire.ErrUnavailable, "transcoding is switched off on this server")
		}
		if len(mineT) >= perT && !take(mineT, len(mineT)-perT+1) {
			return nil, hostErr(wire.ErrBusy, one+" may run "+strconv.Itoa(perT)+" transcodes at a time, and theirs are another app's")
		}
		if len(allT)-len(free) >= lim.MaxTranscodes {
			return nil, hostErr(wire.ErrBusy, "the server runs "+strconv.Itoa(lim.MaxTranscodes)+" transcodes at a time")
		}
		if who.shareID != 0 {
			lt := linkTranscodes(lim)
			if lt <= 0 {
				return nil, hostErr(wire.ErrUnavailable, "this server keeps its transcodes for the people signed in: on a share link the file plays as it is")
			}
			if linksT-countFreed(free, true) >= lt {
				return nil, hostErr(wire.ErrBusy, "share links run "+strconv.Itoa(lt)+" transcodes at a time on this server")
			}
		}
	}
	if left := len(mine) - len(free); left >= perS && !take(mine, left-perS+1) {
		return nil, hostErr(wire.ErrBusy, one+" may hold "+strconv.Itoa(perS)+" stream sessions at a time, and theirs are another app's")
	}
	if who.shareID != 0 && links-countFreed(free, false) >= mediaLinkSessions {
		return nil, hostErr(wire.ErrBusy, "share links hold "+strconv.Itoa(mediaLinkSessions)+" stream sessions at a time on this server")
	}
	for s := range free {
		m.endLocked(s, wire.MediaEndedReplaced)
	}

	s := &mediaSession{
		mediaOpen: o,
		id:        "ms_" + base64.RawURLEncoding.EncodeToString(idb),
		tokenKey:  tk, srcKey: sk, src: src,
		created: now, expires: now.Add(lim.SessionTTL), idle: lim.IdleTimeout,
		checked: now, reqs: map[*mediaReq]struct{}{},
		runCredit: mediaRunBurst, runCreditAt: now,
	}
	s.lastNano.Store(now.UnixNano())
	m.byID[s.id] = s
	m.byToken[tk] = s
	m.bySrc[sk] = &mediaSrc{file: o.file}
	m.startReaperLocked()

	out := &wire.MediaStream{
		Session: s.id, URL: m.reg.mediaURL(o.app, token), Mode: o.mode,
		ContentType: o.contentType, ExpiresAt: s.expires.UTC(),
		IdleTimeoutS: int(lim.IdleTimeout / time.Second),
	}
	if o.mode == wire.MediaModeTranscode {
		out.HWAccel = o.hwaccel
	}
	return out, nil
}

// countFreed counts the share links' sessions among those making way (only
// their transcodes when transcodes is true).
func countFreed(free map[*mediaSession]bool, transcodes bool) int {
	n := 0
	for s := range free {
		if s.shareID != 0 && (!transcodes || s.mode == wire.MediaModeTranscode) {
			n++
		}
	}
	return n
}

// fingerprint is f with what tells its content apart, read from the storage
// now: its size, etag and modification time, and the catalogue's node at
// its path (0 when the catalogue does not know it). A session is bound to
// it (sameFile).
func (m *mediaManager) fingerprint(ctx context.Context, f mediaFile) (mediaFile, error) {
	drv := m.reg.storageDriver(f.storageID)
	if drv == nil {
		return f, hostErr(wire.ErrUnavailable, "no storage for this call")
	}
	obj, err := drv.Stat(ctx, f.rel)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return f, hostErr(wire.ErrNotFound, "the file is gone")
	case err != nil:
		return f, hostErr(wire.ErrUnavailable, "the file cannot be read now")
	case obj.Kind == storage.KindDirectory:
		return f, hostErr(wire.ErrNotFound, "the file is gone")
	}
	if obj.Size > 0 {
		f.size = obj.Size
	}
	f.etag, f.mtime = obj.Etag, obj.Mtime
	f.nodeID = m.nodeAt(ctx, f)
	return f, nil
}

// nodeAt is the catalogue's node id at f's path; 0 when there is no
// catalogue or it does not know the path.
func (m *mediaManager) nodeAt(ctx context.Context, f mediaFile) int64 {
	st := m.reg.opts.Store
	if st == nil {
		return 0
	}
	n, err := st.GetNodeByPath(ctx, f.storageID, pathkey.Hash(f.storageID, "/"+strings.Trim(f.rel, "/")))
	if err != nil || n == nil {
		return 0
	}
	return n.ID
}

// sameFile reports whether the file at a session's path is still the one it
// was opened on: there, the same size, the same etag and modification time
// where the storage gives them, the same node where the catalogue knew one.
// Anything unreadable is "no".
func (m *mediaManager) sameFile(ctx context.Context, f mediaFile) bool {
	now, err := m.fingerprint(ctx, mediaFile{storageID: f.storageID, rel: f.rel})
	if err != nil {
		return false
	}
	switch {
	case now.size != f.size:
		return false
	case f.etag != "" && now.etag != f.etag:
		return false
	case !f.mtime.IsZero() && !now.mtime.Equal(f.mtime):
		return false
	case f.nodeID != 0 && now.nodeID != f.nodeID:
		return false
	}
	return true
}

// mediaURL is a session's address, path-absolute: the interface's page is
// served from the same origin and base (uiserve.go), so it resolves there -
// on FILEX_APP_UI_ORIGIN when that is set.
func (r *Registry) mediaURL(app, token string) string {
	return strings.TrimRight(r.opts.BasePath, "/") + UIPrefix + mediaPathSegment + "/" + app + "/" + token
}

// ownLocked finds a session of this owner (a person, or one visit of a
// link) in this app; nil otherwise, so a session id of somebody else's is the
// same answer as one that never was.
func (m *mediaManager) ownLocked(app string, who mediaOwner, id string) *mediaSession {
	s := m.byID[id]
	if s == nil || s.app != app || who.zero() || s.owner() != who {
		return nil
	}
	return s
}

func (m *mediaManager) state(app string, who mediaOwner, id string) (*wire.MediaStreamState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.ownLocked(app, who, id)
	if s == nil {
		return nil, hostErr(wire.ErrNotFound, "no such stream session")
	}
	st := &wire.MediaStreamState{
		Session: s.id, Mode: s.mode, Open: s.ended == "", Ended: s.ended,
		Running: s.run != nil, Runs: s.runs, BytesSent: s.bytes.Load(),
		StderrTail:   s.stderrTail,
		LastActivity: time.Unix(0, s.lastNano.Load()).UTC(), ExpiresAt: s.expires.UTC(),
	}
	if s.lastExit != nil {
		v := *s.lastExit
		st.LastExit = &v
		st.ExitReason = s.exitReason
	}
	return st, nil
}

func (m *mediaManager) closeSession(app string, who mediaOwner, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.ownLocked(app, who, id)
	if s == nil {
		return hostErr(wire.ErrNotFound, "no such stream session")
	}
	m.endLocked(s, wire.MediaEndedClosed)
	return nil
}

// endLocked ends a session: its tokens stop answering, its ffmpeg is
// stopped, every request of it is cut off. The first reason stays.
func (m *mediaManager) endLocked(s *mediaSession, reason string) {
	if s.ended != "" {
		return
	}
	s.ended, s.endedAt = reason, m.now()
	delete(m.byToken, s.tokenKey)
	delete(m.bySrc, s.srcKey)
	if s.run != nil {
		s.run.cancel()
	}
	for q := range s.reqs {
		q.stop()
	}
}

// byBrowserToken finds the open session a browser request names, and checks
// it is the app's whose path it came on. One answer for a token that is
// unknown, ended, or another app's.
func (m *mediaManager) byBrowserToken(app, token string) *mediaSession {
	if len(token) != 43 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byToken[tokenKey(token)]
	if s == nil || s.ended != "" || s.app != app {
		return nil
	}
	if !m.now().Before(s.expires) {
		m.endLocked(s, wire.MediaEndedExpired)
		return nil
	}
	return s
}

// touch records that something reached the browser (n bytes) or that a
// request arrived (n = 0).
func (s *mediaSession) touch(now time.Time, n int64) {
	s.lastNano.Store(now.UnixNano())
	if n > 0 {
		s.bytes.Add(n)
	}
}

// admit registers a request of the browser's on an open session; false when
// the session ended in the meantime. release takes it off again.
func (m *mediaManager) admit(s *mediaSession, q *mediaReq) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.ended != "" {
		return false
	}
	s.reqs[q] = struct{}{}
	s.touch(m.now(), 0)
	return true
}

func (m *mediaManager) release(s *mediaSession, q *mediaReq) {
	m.mu.Lock()
	delete(s.reqs, q)
	m.mu.Unlock()
}

// checkAccess asks again, at most every mediaAccessEvery, whether the app
// still holds media:stream and runs, and whether the person may still read
// the file with what they opened the session with (SetMediaAccess) - or,
// for a share link's session, whether the app may still run on links and
// the link still serves the file. Gone, the session ends ("access"). Then
// whether the file is still the one it was opened on (sameFile); not, it
// ends "changed".
func (m *mediaManager) checkAccess(ctx context.Context, s *mediaSession) bool {
	m.mu.Lock()
	if s.ended != "" {
		m.mu.Unlock()
		return false
	}
	if m.now().Sub(s.checked) < mediaAccessEvery {
		m.mu.Unlock()
		return true
	}
	access := m.access
	m.mu.Unlock()

	ok := m.appMayStream(s.app, s.pluginID) && !m.reg.offForAll(ctx, s.pluginID, s.tenants)
	switch {
	case !ok:
	case s.shareID != 0:
		ok = s.alive != nil && m.reg.shareLinksOnName(ctx, s.app) && s.alive(ctx)
	case access != nil:
		ok = access(ctx, MediaAccessQuery{UserID: s.userID, StorageID: s.file.storageID, Rel: s.file.rel, Grant: s.grant})
	}
	reason := wire.MediaEndedAccess
	if ok && !m.sameFile(ctx, s.file) {
		ok, reason = false, wire.MediaEndedChanged
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if !ok {
		m.endLocked(s, reason)
		return false
	}
	s.checked = m.now()
	return s.ended == ""
}

// endOff ends the sessions of an app that are for a tenant it is off for.
func (m *mediaManager) endOff(ctx context.Context, pluginID int64) {
	m.mu.Lock()
	var open []*mediaSession
	for _, s := range m.byID {
		if s.ended == "" && s.pluginID == pluginID && len(s.tenants) > 0 {
			open = append(open, s)
		}
	}
	m.mu.Unlock()
	for _, s := range open {
		if m.reg.offForAll(ctx, pluginID, s.tenants) {
			m.mu.Lock()
			m.endLocked(s, wire.MediaEndedAccess)
			m.mu.Unlock()
		}
	}
}

// appMayStream: the app of that row is installed, runs, and holds
// media:stream.
func (m *mediaManager) appMayStream(app string, pluginID int64) bool {
	p, ok := m.reg.ByName(app)
	if !ok || p.Row == nil || p.Row.ID != pluginID || !p.Grants.Has(PermMediaStream) {
		return false
	}
	_, err := p.running()
	return err == nil
}

// endShare ends the sessions of one share link (shareID), or of every link
// of one app (shareID 0, app named): the link was revoked or changed, the
// app no longer runs on links (share_view.go).
func (m *mediaManager) endShare(shareID int64, app string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.byID {
		if s.shareID == 0 || s.ended != "" {
			continue
		}
		if (shareID != 0 && s.shareID == shareID) || (shareID == 0 && app != "" && s.app == app) {
			m.endLocked(s, wire.MediaEndedAccess)
		}
	}
}

// srcFor is the file a loopback token serves (media_source.go).
func (m *mediaManager) srcFor(token string) (mediaFile, bool) {
	if len(token) != 43 {
		return mediaFile{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.bySrc[tokenKey(token)]
	if src == nil {
		return mediaFile{}, false
	}
	return src.file, true
}

// lendSource opens a loopback token on a file for a probe; the returned
// function takes it back.
func (m *mediaManager) lendSource(f mediaFile) (string, func()) {
	t, k := newToken()
	m.mu.Lock()
	m.bySrc[k] = &mediaSrc{file: f}
	m.mu.Unlock()
	return t, func() {
		m.mu.Lock()
		delete(m.bySrc, k)
		m.mu.Unlock()
	}
}

// ── the reaper ─────────────────────────────────────────────────────────

func (m *mediaManager) startReaperLocked() {
	if m.reaping || m.closed {
		return
	}
	m.reaping = true
	go m.reap()
}

// reap ends the sessions that are idle or expired and forgets the ended
// ones after a minute, every few seconds, for as long as there is a
// session to look at.
func (m *mediaManager) reap() {
	t := time.NewTicker(m.reapEvery)
	defer t.Stop()
	for {
		select {
		case <-m.stopped:
			return
		case <-t.C:
		}
		more, reading := m.sweep()
		// A request can last as long as the film: the access is asked again
		// while it is read, not only when it starts.
		for _, s := range reading {
			m.checkAccess(context.Background(), s)
		}
		if !more {
			return
		}
	}
}

// sweep is one pass of the reaper: it ends the idle and the expired, forgets
// the long ended, and answers the sessions being read whose access is due to
// be asked again. more is false when nothing is left to watch (the reaper
// stops, open starts it again).
func (m *mediaManager) sweep() (more bool, reading []*mediaSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for id, s := range m.byID {
		switch {
		case s.ended != "":
			if now.Sub(s.endedAt) >= mediaEndedKeep {
				delete(m.byID, id)
			}
		case !now.Before(s.expires):
			m.endLocked(s, wire.MediaEndedExpired)
		case now.Sub(time.Unix(0, s.lastNano.Load())) >= s.idle:
			m.endLocked(s, wire.MediaEndedIdle)
		case (len(s.reqs) > 0 || s.run != nil) && now.Sub(s.checked) >= mediaAccessEvery:
			reading = append(reading, s)
		}
	}
	if len(m.byID) == 0 {
		m.reaping = false
		return false, nil
	}
	return true, reading
}

// closeAll ends every session ("stopped") and stops the loopback source:
// Registry.Close.
func (m *mediaManager) closeAll() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	for _, s := range m.byID {
		m.endLocked(s, wire.MediaEndedStopped)
	}
	close(m.stopped)
	m.mu.Unlock()
	m.source.stop()
}
