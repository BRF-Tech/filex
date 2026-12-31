package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// Service is the public façade subsystems use to emit events. Send
// persists to DB synchronously and dispatches the webhook in a
// background goroutine — callers do not block on the upstream POST.
type Service interface {
	// Send fans the event out to (a) the in-app history table and
	// (b) every configured webhook destination: the legacy global
	// webhook plus each enabled, event-matching webhook_targets row.
	// Errors from webhook delivery are recorded against the row, not
	// bubbled up — webhook failure should never break the originating
	// request.
	Send(ctx context.Context, e Event) (id int64, err error)

	// List + Mark + Settings just delegate to the store; they're on
	// the Service interface so handlers don't have to know about the
	// store. Pass userID nil for admin-global views; bell (which
	// broadcasts a per-user read takes) is ignored there.
	List(ctx context.Context, userID *int64, bell Bell, onlyUnread bool, limit, offset int) ([]*model.Notification, int64, error)
	UnreadCount(ctx context.Context, userID *int64, bell Bell) (int64, error)
	// ListVisible is a per-user read whose BROADCASTS the caller judges one by
	// one after the store (keep — a member's grants, a tenant): the reader's
	// own rows are counted in SQL and only the broadcasts their bell admits are
	// walked, so the total is exact and a page is cut where the reader sees
	// it. keep nil is List. keepOwn, when set, judges the reader's own rows too
	// (a folder-confined token reads only its folder's), walked the same way.
	ListVisible(ctx context.Context, userID int64, bell Bell, onlyUnread bool, limit, offset int, keep, keepOwn func(*model.Notification) bool) ([]*model.Notification, int64, error)
	// History is the admin-global list with each broadcast's read state as
	// readerID has it (0: the rows' own column).
	History(ctx context.Context, readerID int64, onlyUnread bool, limit, offset int) ([]*model.Notification, int64, error)
	// MarkRead and MarkAllRead stamp rows ADDRESSED to userID only. A
	// broadcast is read per reader: MarkBroadcastsRead marks single ones,
	// after the caller has checked the reader may see them, and
	// MarkAllBroadcastsRead reads every broadcast up to now for the reader —
	// ones their bell does not show included, which only ever changes what
	// that reader sees.
	MarkRead(ctx context.Context, id int64, userID *int64) error
	MarkAllRead(ctx context.Context, userID *int64) error
	MarkBroadcastsRead(ctx context.Context, readerID int64, ids []int64) error
	MarkAllBroadcastsRead(ctx context.Context, readerID int64) error
	GetSettings(ctx context.Context, userID int64) (*model.NotificationSettings, error)
	UpsertSettings(ctx context.Context, s *model.NotificationSettings) error

	// SetWebhook is invoked by the admin handler when the operator
	// changes the webhook URL/token at runtime. Pass empty values to
	// disable webhook delivery without taking the in-app channel down.
	SetWebhook(url, bearerToken string)

	// WebhookConfig returns the currently effective webhook URL and a
	// flag indicating whether a token is set (the token itself is
	// never echoed back).
	WebhookConfig() (url string, tokenSet bool)

	// TestTarget synchronously fires a sample event at one webhook
	// target (single attempt, no retries) and returns the outcome.
	// Backs the admin "Test" button; the result is also recorded as
	// the target's in-memory last-delivery status.
	TestTarget(ctx context.Context, target *model.WebhookTarget) TargetDeliveryStatus

	// TargetStatuses returns the last-delivery status per target id.
	// In-memory only (process lifetime) — the schema stays at the
	// frozen webhook_targets contract, so per-target status is not
	// persisted; the notifications table remains the durable audit.
	TargetStatuses() map[int64]TargetDeliveryStatus

	// Wait blocks until any in-flight webhook deliveries return. Used
	// by tests; production calls Stop() instead which cancels the
	// dispatch context AND waits.
	Wait()

	// Stop cancels in-flight dispatches and waits for them to finish.
	Stop()
}

// TargetDeliveryStatus is the outcome of the most recent delivery (or
// admin test fire) to one webhook target.
type TargetDeliveryStatus struct {
	Status string    `json:"status"` // "sent" | "failed"
	Error  string    `json:"error,omitempty"`
	At     time.Time `json:"at"`
}

// Config bootstraps a Service. WebhookURL and WebhookToken are
// optional — leave empty to skip webhook delivery (in-app still
// records the event).
type Config struct {
	WebhookURL   string
	WebhookToken string
	// WebhookLang is the language the legacy webhook's title and body are
	// said in (FILEX_WEBHOOK_LANG); "" is the instance's. A webhook target
	// has its own (model.WebhookTarget.Lang).
	WebhookLang   string
	HTTPTimeout   time.Duration
	RetryBackoffs []time.Duration // attempt delays; default {1s,3s,9s}

	// Digest switches the notification digest on (digest.go). Nil: every
	// notification is told on its own, as before 0.53.
	Digest *DigestConfig
	// Mail sends the emails an event asks for (Event.Mail) and the digest's.
	// Nil: no email.
	Mail MailFunc
	// Push switches Web Push on (push.go): what a person's bell tells them
	// reaches their devices while filex is closed. Nil: no push.
	Push *PushConfig
	// Now is the clock the digest windows are measured with (tests). Nil:
	// time.Now.
	Now func() time.Time
}

// New returns a Service backed by the given store.
func New(store db.Store, cfg Config) Service {
	if cfg.HTTPTimeout == 0 {
		cfg.HTTPTimeout = 10 * time.Second
	}
	if len(cfg.RetryBackoffs) == 0 {
		cfg.RetryBackoffs = []time.Duration{
			1 * time.Second,
			3 * time.Second,
			9 * time.Second,
		}
	}
	s := &service{
		store:        store,
		http:         &http.Client{Timeout: cfg.HTTPTimeout},
		backoffs:     cfg.RetryBackoffs,
		stopCh:       make(chan struct{}),
		targetStatus: make(map[int64]TargetDeliveryStatus),
		now:          cfg.Now,
		mail:         cfg.Mail,
	}
	if cfg.Digest != nil {
		s.dig = &digestRuntime{cfg: *cfg.Digest, people: map[int64]personDigest{}}
	}
	if cfg.Push != nil {
		s.push = newPushRuntime(*cfg.Push)
	}
	s.idle = sync.NewCond(&s.inflightMu)
	s.SetWebhook(cfg.WebhookURL, cfg.WebhookToken)
	s.webhookLang = strings.TrimSpace(cfg.WebhookLang)
	return s
}

// service is the concrete impl.
type service struct {
	store db.Store
	http  *http.Client

	mu          sync.RWMutex
	webhookURL  string
	bearer      string
	webhookLang string
	backoffs    []time.Duration
	stopOnce    sync.Once
	stopCh      chan struct{}

	// The deliveries in flight, counted under inflightMu - not a
	// WaitGroup: a delivery is started by whichever goroutine sends (a write
	// hook may still be emitting while the server shuts down), and a
	// WaitGroup's Add from zero must not run concurrently with its Wait.
	// Once stopped is set no delivery starts (dispatch), so Stop's wait
	// ends. idle is signalled when inflight drops to zero.
	inflightMu sync.Mutex
	idle       *sync.Cond
	inflight   int
	stopped    bool
	// loopDone is closed when the digest's background pass has returned
	// (StartDigests); nil while none runs. Guarded by inflightMu, like
	// stopped: a pass that starts after Stop is refused there.
	loopDone chan struct{}
	// pushDone is the same for Web Push's pass (StartPush).
	pushDone chan struct{}

	// targetStatus caches the last delivery outcome per webhook target
	// id (guarded by tsMu). Feeds the admin list's "last status" column.
	tsMu         sync.Mutex
	targetStatus map[int64]TargetDeliveryStatus

	// The digest (digest.go): nil when it is off. viewer is guarded by mu.
	dig    *digestRuntime
	viewer Viewer
	// onBell (SetBellNews) is guarded by mu.
	onBell func(userID *int64)
	now    func() time.Time
	mail   MailFunc

	// Web Push (push.go): nil when it is off. pushIcon (SetPushIcon) is
	// guarded by mu.
	push     *pushRuntime
	pushIcon func(ctx context.Context, u *model.User) string
}

// destination is one webhook endpoint a single event is delivered to —
// either the legacy global webhook (targetID 0, bearer auth) or one
// webhook_targets row (HMAC signing when secret is set).
type destination struct {
	targetID int64
	name     string
	url      string
	bearer   string
	secret   string
	// lang is the language the receiver is told in: the target's own, the
	// legacy webhook's (FILEX_WEBHOOK_LANG); "" the instance's.
	lang string
}

// Signature computes the X-Filex-Signature header value for a payload
// signed with secret: "sha256=" + hex(HMAC-SHA256(secret, body)).
// Exported so receivers/tests can verify deliveries.
func Signature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Send persists then async-delivers.
//
// A row of a kind its addressee holds for their digest (digest.go) is written
// the same way and goes to the webhooks the same way; what waits is telling
// the person — their window is opened here, and their digest tells it.
func (s *service) Send(ctx context.Context, e Event) (int64, error) {
	e, input, announce, err := s.prepare(ctx, e)
	if err != nil || !announce {
		return 0, err
	}
	// ⚠ Before the insert: a person's first held row must be above their
	// digest point (holdFor makes it).
	held := s.holdFor(ctx, e)
	id, err := s.store.InsertNotification(db.Together(ctx), input)
	if err != nil {
		return 0, err
	}
	if held != nil {
		s.openWindow(ctx, *e.UserID, held)
	} else {
		if e.Mail != nil && e.UserID != nil {
			s.mailNow(ctx, e)
		}
		// Told at once: the person's devices are told too (push.go) - the
		// addressee's, or for a broadcast everybody's whose bell takes it. A
		// held row is pushed as its digest, which wakes the pass in turn.
		s.wakePush(e.UserID)
		s.bellNews(e.UserID)
	}
	if e.NoWebhook {
		_ = s.store.UpdateWebhookStatus(db.Together(context.Background()), id, string(WebhookStatusSkipped), SkipSibling)
		return id, nil
	}
	s.dispatch(id, e)
	return id, nil
}

// prepare turns an event into the row it is stored as: its meaning to a
// person (personview.go) — or announce=false when it means nothing and is not
// announced at all — its one click target and its encrypted-folder mark.
// Before anything is stored or sent, so the bell row and every webhook body
// carry the same meaning. Send and the digest (digest.go) both write through
// it.
func (s *service) prepare(ctx context.Context, e Event) (Event, *model.NotificationInput, bool, error) {
	if e.Event == "" || e.Severity == "" {
		return e, nil, false, errors.New("notify: event and severity required")
	}
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	if e.At.IsZero() {
		e.At = e.TS
	}
	var announce bool
	if e, announce = personView(e); !announce {
		slog.Debug("notify: not announcing a write inside filex's own directories",
			slog.String("event", string(e.Event)))
		return e, nil, false, nil
	}
	if e.Title == "" {
		e.Title = string(e.Event)
	}
	e.Target = s.resolveTarget(ctx, e)
	e = s.stampE2eRoot(ctx, e)
	metaJSON, err := marshalMeta(e)
	if err != nil {
		return e, nil, false, fmt.Errorf("notify: marshal meta: %w", err)
	}
	return e, &model.NotificationInput{
		Event:    string(e.Event),
		Severity: string(e.Severity),
		Title:    e.Title,
		Body:     e.Body,
		MetaJSON: metaJSON,
		UserID:   e.UserID,
	}, true, nil
}

// mailNow emails an event's addressee at once (Event.Mail): the words their
// bell says (say.go), in their language - the title as the subject, the body
// and the Link as the text. Off the caller's path, counted with the
// deliveries so Stop waits for it; a mail that cannot go (no SMTP set up, no
// address) is left out quietly, as the drop notice always did.
func (s *service) mailNow(ctx context.Context, e Event) {
	if s.mail == nil || s.store == nil || e.UserID == nil || e.Mail == nil {
		return
	}
	u, err := s.store.GetUser(ctx, *e.UserID)
	if err != nil || u == nil || strings.TrimSpace(u.Email) == "" {
		return
	}
	lang := PersonLang(u)
	said := SayEvent(lang, e)
	c := MailContent{Event: string(e.Event), Title: said.Title, Lines: said.Lines, Link: e.Mail.Link, TenantID: userTenantID(u)}
	to := u.Email
	if !s.beginDelivery() {
		return
	}
	go func() {
		defer s.endDelivery()
		if err := s.mail(context.WithoutCancel(ctx), lang, to, c); err != nil {
			slog.Debug("notify: email not sent", slog.String("event", string(e.Event)), slog.String("err", err.Error()))
		}
	}()
}

// stampE2eRoot marks a row about an item INSIDE an end-to-end encrypted folder
// with `meta.e2e_root` ("<storage>://<root>", the wire form listings use).
//
// wiring:e2 names — in a folder whose names are encrypted (level 2), the path
// and name this row carries are ciphertext; the server has nothing else. The
// mark is what lets the bell (web and desktop) show "🔒 Encrypted item" — or
// the real name, where the reader's explorer has the folder unlocked —
// instead of printing ciphertext. One place for every emitter: they all come
// through Send with a Node.
//
// A row about the encrypted folder ITSELF (the password-change and escrow
// events) is not marked: the root is not inside itself, and its name is
// plaintext.
func (s *service) stampE2eRoot(ctx context.Context, e Event) Event {
	if s.store == nil || e.Node == nil || e.Node.StorageID == 0 || strings.Trim(e.Node.Path, "/") == "" {
		return e
	}
	if _, set := e.Meta["e2e_root"]; set {
		return e
	}
	dir := leafname.Folder(e.Node.Path)
	root, ok := e2e.FindRoot(ctx, s.store, e.Node.StorageID, dir)
	if !ok {
		return e
	}
	storageName := ""
	if e.Target != nil {
		storageName = e.Target.Storage
	}
	if storageName == "" {
		if st, err := s.store.GetStorage(ctx, e.Node.StorageID); err == nil && st != nil {
			storageName = st.Name
		}
	}
	if storageName == "" {
		return e
	}
	m := make(map[string]any, len(e.Meta)+1)
	for k, v := range e.Meta {
		m[k] = v
	}
	m["e2e_root"] = storageName + "://" + root
	e.Meta = m
	return e
}

// marshalMeta folds the structured Node/Share/Actor refs into the
// persisted meta_json next to the free-form Meta map, so the in-app
// history keeps the event context without extra columns.
func marshalMeta(e Event) ([]byte, error) {
	// A panel page is worked out when the row is read (place.go), never stored.
	hasTarget := e.Target != nil && e.Target.Kind != "" && e.Target.Kind != TargetNone && e.Target.Kind != TargetAdmin
	if len(e.Meta) == 0 && e.Node == nil && e.Share == nil && e.Actor == nil && e.Mail == nil && !hasTarget {
		return []byte("{}"), nil
	}
	m := make(map[string]any, len(e.Meta)+4)
	for k, v := range e.Meta {
		m[k] = v
	}
	if e.Node != nil {
		m["node"] = e.Node
	}
	if e.Share != nil {
		m["share"] = e.Share
	}
	if e.Actor != nil {
		m["actor"] = e.Actor
	}
	// The email the event asked for (Event.Mail): kept so that a digest made
	// after a restart still knows to send one.
	if e.Mail != nil {
		m["mail"] = e.Mail
	}
	// ⚠ Only a REAL target is persisted. A `{"kind":"none"}` blob in every
	// row would be a field that is always present and never useful, and the
	// read side (model.TargetFromMeta) already treats "absent" and "none" as
	// the same answer — so writing it would only make every historical row
	// look different from a new one for no gain.
	if hasTarget {
		m["target"] = e.Target
	}
	return json.Marshal(m)
}

// resolveTarget produces the ONE target the event ships with — the backend
// half of the single-resolver rule.
//
// Two jobs, both of which have to happen in exactly one place:
//
//  1. Fill in the storage NAME. Emitters know a numeric storage id (it is what
//     their node row carries) and the clients cannot turn one into a name —
//     /api/admin/storages is admin-only, and the explorer addresses storages
//     by name. Resolving it here means one DB lookup per event on a path the
//     caller has already left, instead of a lookup (or a guess) in every
//     emitter.
//  2. Refuse to ship half an address. A target whose storage cannot be
//     resolved — the row is gone, the store errored — is downgraded to
//     TargetNone, which every surface renders as "opens the notifications
//     page". A path with no storage would otherwise resolve, client-side, to
//     whatever storage happened to be open, which is how a click lands
//     somebody in a folder that is not the one the event is about.
//
// An emitter that set no target at all still gets one: a share ref means the
// share, a node means the file. That default is what stops a new emitter from
// silently producing unclickable notifications.
//
// ⚠ An event with nothing to open but a page of the administrators' panel says
// that page (panelPlace): what a webhook receiver reads. It is not stored.
func (s *service) resolveTarget(ctx context.Context, e Event) *Target {
	if t := s.emittedTarget(ctx, e); t.Kind != TargetNone {
		return t
	}
	if p := panelPlace(e.Event, factsOfEvent(e)); p != nil {
		return p
	}
	return &Target{Kind: TargetNone}
}

// emittedTarget is the target the emitter set, or the event's own place where
// it set none (place.go).
func (s *service) emittedTarget(ctx context.Context, e Event) *Target {
	t := e.Target
	if t == nil {
		t = placeOf(e.Event, factsOfEvent(e))
	}
	if t == nil {
		switch {
		case e.Share != nil && strings.TrimSpace(e.Share.Token) != "":
			t = ShareTarget(e.Share.Token)
		case e.Node != nil && strings.TrimSpace(e.Node.Path) != "":
			t = FileTarget(e.Node.Path)
		default:
			return &Target{Kind: TargetNone}
		}
	}
	switch t.Kind {
	case TargetShare:
		if strings.TrimSpace(t.ID) == "" {
			return &Target{Kind: TargetNone}
		}
		return &Target{Kind: TargetShare, ID: t.ID}
	case TargetSettings:
		if strings.TrimSpace(t.ID) == "" {
			return &Target{Kind: TargetNone}
		}
		return &Target{Kind: TargetSettings, ID: t.ID}
	case TargetApp:
		// An app's home page: no storage to resolve, and nothing else to
		// carry. Half of one (no plugin, no view) is no address at all.
		if t.Open == nil || strings.TrimSpace(t.Open.Plugin) == "" || strings.TrimSpace(t.Open.View) == "" {
			return &Target{Kind: TargetNone}
		}
		o := *t.Open
		o.Action = ""
		return &Target{Kind: TargetApp, Open: &o}
	case TargetFile, TargetDir, TargetTrash:
	default:
		return &Target{Kind: TargetNone}
	}
	out := &Target{Kind: t.Kind, Storage: strings.TrimSpace(t.Storage), Path: t.Path, ID: t.ID, Open: t.Open}
	if out.Storage == "" && e.Node != nil && e.Node.StorageID != 0 && s.store != nil {
		if st, err := s.store.GetStorage(ctx, e.Node.StorageID); err == nil && st != nil {
			out.Storage = st.Name
		} else if err != nil {
			slog.Warn("notify: resolve target storage",
				slog.Int64("storage_id", e.Node.StorageID),
				slog.String("err", err.Error()))
		}
	}
	if out.Kind == TargetTrash {
		// The Trash view spans every storage, so it is a destination on its
		// own; the storage and path only say which row to SELECT there. Half
		// of that is no selection at all, never a wrong one.
		if out.Storage == "" || out.Path == "" {
			return &Target{Kind: TargetTrash}
		}
		return &Target{Kind: TargetTrash, Storage: out.Storage, Path: out.Path}
	}
	if out.Storage == "" {
		// A file target with no storage is not a location. Say "nothing to
		// open" rather than let a client pick a storage for us.
		return &Target{Kind: TargetNone}
	}
	// A file target whose path is only the storage root names no file.
	if out.Kind == TargetFile && out.Path == "" {
		out.Kind = TargetDir
	}
	return out
}

// dispatch fires off the webhook fan-out. The function returns
// immediately; a background goroutine resolves the destination set
// (legacy global webhook + matching webhook_targets rows), runs each
// destination's retry chain in parallel, and writes one aggregated
// webhook_status back on the notification row.
//
// We deliberately do NOT propagate the request ctx — short-lived HTTP
// handlers don't extend their lifetime to the webhook call. Instead a
// derived context with the configured HTTP timeout per attempt is used,
// and Stop() cancels via stopCh.
func (s *service) dispatch(id int64, e Event) {
	s.mu.RLock()
	legacyURL := s.webhookURL
	token := s.bearer
	legacyLang := s.webhookLang
	backoffs := append([]time.Duration(nil), s.backoffs...)
	s.mu.RUnlock()

	// ⚠⚠ Translated at the LAST stop (the maintainers' rule, 2026-10-08):
	// the event travels untranslated - its facts and its catalogue keys - and
	// is said only for the receiver, in the receiver's language. A webhook is
	// a receiver no person stands behind, so it has the language chosen for
	// it (a target's own, FILEX_WEBHOOK_LANG for the legacy one), else the
	// instance's. The body also carries the message untranslated (`i18n`:
	// the keys and their values) for a receiver that translates for itself.
	bodies := map[string][]byte{}
	bodyFor := func(lang string) ([]byte, error) {
		lang = srvtext.Pick(lang)
		if b, ok := bodies[lang]; ok {
			return b, nil
		}
		said := SayEvent(lang, e)
		out := e
		out.Title, out.Body = said.Title, said.Body
		out.I18n = MessageOf(lang, e)
		b, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		bodies[lang] = b
		return b, nil
	}
	if _, err := bodyFor(legacyLang); err != nil {
		_ = s.store.UpdateWebhookStatus(db.Together(context.Background()), id, string(WebhookStatusFailed), "marshal event: "+err.Error())
		return
	}

	if !s.beginDelivery() {
		// Stopped: the row is kept, nothing is sent after shutdown began.
		_ = s.store.UpdateWebhookStatus(db.Together(context.Background()), id, string(WebhookStatusSkipped), SkipStopped)
		return
	}
	go func() {
		defer s.endDelivery()
		ctx, cancel := context.WithCancel(db.Together(context.Background()))
		defer cancel()
		go func() {
			select {
			case <-s.stopCh:
				cancel()
			case <-ctx.Done():
			}
		}()

		// ⚠ A digest goes only where it was asked for by name: every row it
		// sums up went to the webhooks on its own already, so the legacy
		// webhook and a target with an empty list (everything) would receive
		// each event twice over (EventNotificationDigest).
		// So does a person's own sign-in (EventDeviceConnected).
		named := namedOnly(e.Event)
		dests := make([]destination, 0, 4)
		if legacyURL != "" && !named {
			dests = append(dests, destination{url: legacyURL, bearer: token, lang: legacyLang})
		}
		targets, err := s.store.ListWebhookTargets(ctx)
		if err != nil {
			// Degrade to the legacy destination rather than dropping the
			// event on the floor; the admin list will surface DB errors.
			slog.Warn("notify: list webhook targets", slog.String("err", err.Error()))
		}
		for _, t := range targets {
			if !t.Enabled || !t.MatchesEvent(string(e.Event)) {
				continue
			}
			if named && !hasString(t.EventList(), string(e.Event)) {
				continue
			}
			dests = append(dests, destination{targetID: t.ID, name: t.Name, url: t.URL, secret: t.Secret, lang: t.Lang})
		}
		if len(dests) == 0 {
			// No webhook configured — still record the skip for the audit,
			// as a code the admin page says in words (webhook_reason.go).
			why := SkipNoDestination
			switch {
			case e.Event == EventNotificationDigest:
				why = SkipDigestUnnamed
			case named:
				why = SkipUnnamed
			}
			_ = s.store.UpdateWebhookStatus(db.Together(context.Background()), id, string(WebhookStatusSkipped), why)
			return
		}

		var (
			wg    sync.WaitGroup
			errMu sync.Mutex
			errs  []string
		)
		for _, d := range dests {
			// Each receiver its own language (bodies are made one at a time,
			// here, and shared by the receivers of the same language).
			body, err := bodyFor(d.lang)
			if err != nil {
				errMu.Lock()
				errs = append(errs, d.name+": marshal event: "+err.Error())
				errMu.Unlock()
				continue
			}
			wg.Add(1)
			go func(d destination, body []byte) {
				defer wg.Done()
				code, err := s.deliver(ctx, d, string(e.Event), body, backoffs)
				if d.targetID != 0 {
					s.recordTargetStatus(d.targetID, code, err)
				}
				if err != nil {
					errMu.Lock()
					if d.targetID == 0 {
						errs = append(errs, err.Error())
					} else {
						errs = append(errs, d.name+": "+err.Error())
					}
					errMu.Unlock()
				}
			}(d, body)
		}
		wg.Wait()

		if len(errs) == 0 {
			_ = s.store.UpdateWebhookStatus(db.Together(context.Background()), id, string(WebhookStatusSent), "")
		} else {
			_ = s.store.UpdateWebhookStatus(db.Together(context.Background()), id, string(WebhookStatusFailed), strings.Join(errs, "; "))
		}
	}()
}

// deliver runs the retry chain against one destination. Every attempt
// of one delivery shares a single X-Filex-Delivery id (mint-per-
// delivery, GitHub-style) so receivers can deduplicate retries.
//
// The returned int is the FINAL attempt's HTTP status code — 0 when the
// request never got a response (DNS/connect/timeout/bad URL). It feeds
// the persisted per-target last_status column.
func (s *service) deliver(ctx context.Context, d destination, eventName string, body []byte, backoffs []time.Duration) (int, error) {
	deliveryID := uuid.NewString()
	var (
		lastErr  string
		lastCode int
	)
	for attempt, wait := 0, time.Duration(0); attempt <= len(backoffs); attempt++ {
		if attempt > 0 {
			wait = backoffs[attempt-1]
		}
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return lastCode, errors.New("service stopped mid-retry")
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(body))
		if err != nil {
			return 0, errors.New("build request: " + err.Error()) // don't retry — the URL won't magically parse
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "filex-webhook/1.0")
		req.Header.Set("X-Filex-Event", eventName)
		req.Header.Set("X-Filex-Delivery", deliveryID)
		if d.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+d.bearer)
		}
		if d.secret != "" {
			req.Header.Set("X-Filex-Signature", Signature(d.secret, body))
		}
		resp, err := s.http.Do(req)
		if err != nil {
			lastErr = err.Error()
			lastCode = 0
			continue
		}
		func() {
			defer resp.Body.Close()
			lastCode = resp.StatusCode
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				lastErr = ""
			} else {
				lastErr = fmt.Sprintf("HTTP %d", resp.StatusCode)
			}
		}()
		if lastErr == "" {
			return lastCode, nil
		}
	}
	return lastCode, errors.New(lastErr)
}

// recordTargetStatus stores the outcome of the newest delivery to a
// target — both in the in-memory map (sync Test responses) and in the
// webhook_targets last_* columns (migration 00019) so the admin list
// survives restarts. httpStatus is the final attempt's status code
// (0 = no response). Best-effort: a DB error only logs.
func (s *service) recordTargetStatus(targetID int64, httpStatus int, err error) {
	now := time.Now().UTC()
	st := TargetDeliveryStatus{Status: "sent", At: now}
	errMsg := ""
	if err != nil {
		st.Status = "failed"
		st.Error = err.Error()
		errMsg = err.Error()
	}
	s.tsMu.Lock()
	s.targetStatus[targetID] = st
	s.tsMu.Unlock()
	if uerr := s.store.UpdateWebhookTargetDelivery(context.Background(), targetID, httpStatus, errMsg, now); uerr != nil {
		slog.Warn("notify: persist target delivery status",
			slog.Int64("target", targetID), slog.String("err", uerr.Error()))
	}
}

// TestTarget fires a synthetic event at one target with a single
// attempt (no retries) and returns the outcome synchronously.
func (s *service) TestTarget(ctx context.Context, target *model.WebhookTarget) TargetDeliveryStatus {
	now := time.Now().UTC()
	sample := Event{
		Event:    "webhook_test",
		Severity: SeverityInfo,
		Title:    "filex webhook test",
		Body:     "Sample delivery fired from the admin panel to verify this webhook target.",
		Meta:     map[string]any{"source": "webhook_test", "target": target.Name},
		TS:       now,
		At:       now,
		Node: &NodeRef{
			StorageID: 0,
			Path:      "/example/hello.txt",
			Name:      "hello.txt",
			Size:      11,
		},
		// ⚠⚠ `none`, SAID rather than left to happen. The sample carries a
		// `node` so a receiver can see the payload shape it will get, and an
		// event with a node and no target is exactly the silent shape rule 1
		// warns about (docs/NOTIFICATIONS.md → "The bell, and who can reach
		// it"). It did resolve to `none` — but only because storage id 0
		// happens to be unresolvable, which is an accident standing in for a
		// decision. There is no file called `/example/hello.txt`, so a click
		// must open nothing, and saying so keeps that true whatever the
		// resolver later does with id 0.
		Target: &Target{Kind: TargetNone},
	}
	body, err := json.Marshal(sample)
	if err != nil {
		return TargetDeliveryStatus{Status: "failed", Error: "marshal event: " + err.Error(), At: now}
	}
	d := destination{targetID: target.ID, name: target.Name, url: target.URL, secret: target.Secret}
	code, deliverErr := s.deliver(ctx, d, string(sample.Event), body, nil)
	if target.ID != 0 {
		s.recordTargetStatus(target.ID, code, deliverErr)
	}
	st := TargetDeliveryStatus{Status: "sent", At: time.Now().UTC()}
	if deliverErr != nil {
		st.Status = "failed"
		st.Error = deliverErr.Error()
	}
	return st
}

// TargetStatuses returns a copy of the in-memory last-status map.
func (s *service) TargetStatuses() map[int64]TargetDeliveryStatus {
	s.tsMu.Lock()
	defer s.tsMu.Unlock()
	out := make(map[int64]TargetDeliveryStatus, len(s.targetStatus))
	for k, v := range s.targetStatus {
		out[k] = v
	}
	return out
}

// bellPrefs resolves the per-user display preferences that gate the in-app
// bell: silenced is in_app_enabled=false, muted is the muted_events list.
//
// ⚠ A silenced bell is not an empty one: it still tells what nobody can switch
// off (unmutable). Whoever got into an account could otherwise turn the bell
// off and hide the notice that says so.
//
// ⚠ userID nil is the admin/global view and is NEVER filtered. It is an audit
// of everything the system recorded, and one admin's personal mute list must
// not delete rows from it.
//
// ⚠ It fails OPEN. A settings row that cannot be read — none written yet, a DB
// hiccup — resolves to "show everything", because the alternative is an
// unreadable preference silently emptying a bell and hiding a real event (an
// antivirus hit, a failed replica) behind a transient error.
//
// muted starts with what the reader's Bell leaves out at every address (the
// operator alarms, for a non-administrator — Bell.never), which rides the same
// SQL filter so the badge and the list agree.
func (s *service) bellPrefs(ctx context.Context, userID *int64, bell Bell) (muted []string, silenced bool) {
	if userID == nil {
		return nil, false
	}
	muted = eventIDs(bell.never())
	st, err := s.store.GetNotificationSettings(ctx, *userID)
	if err != nil {
		slog.Warn("notify: read notification settings",
			slog.Int64("user_id", *userID), slog.String("err", err.Error()))
		return muted, false
	}
	if st == nil {
		return muted, false
	}
	return append(muted, mutable(st.MutedList())...), !st.InAppEnabled
}

// List returns the user's bell history with their preferences applied.
//
// ⚠⚠ The preferences gate the READ, not the write. Send still records every
// event, so muting one neither erases it from the audit nor touches webhook
// delivery — that is global and configured in Admin → Webhooks. Muting
// changes what a user sees, not what the system keeps. The same holds for
// bell: a broadcast a bell does not take stays in the table and in the
// admin-global list.
//
// userID nil is the admin-global list, read with the row's own read state
// (History reads it with a reader's).
func (s *service) List(ctx context.Context, userID *int64, bell Bell, onlyUnread bool, limit, offset int) ([]*model.Notification, int64, error) {
	if userID == nil {
		return s.History(ctx, 0, onlyUnread, limit, offset)
	}
	f := bellFilter(userID, bell)
	f.Digest = s.quietFilter(ctx, *userID, View{Bell: bell}, true)
	muted, silenced := s.bellPrefs(ctx, userID, bell)
	if silenced {
		f.Events = eventIDs(unmutable)
	}
	return s.read(ctx, userID, onlyUnread, muted, f, limit, offset)
}

// History reads the admin-global list: every row, a broadcast carrying
// readerID's read state (0: the rows' own column), each broadcast labelled
// with who it reaches (model.Notification.Audience).
//
// ⚠ Through the same read as a bell (read below). PR #43 gave the history a
// store call of its own, which skipped v0.43.0's person view: rows about
// filex's own directories and `meta.trash_path` came back on the admin page,
// and so did `user #2` where a name belongs.
func (s *service) History(ctx context.Context, readerID int64, onlyUnread bool, limit, offset int) ([]*model.Notification, int64, error) {
	return s.read(ctx, nil, onlyUnread, nil, model.BroadcastFilter{ReaderID: readerID}, limit, offset)
}

// visibleScanMax bounds the broadcasts ListVisible walks per read. A bell's
// broadcasts are the few kinds it admits at all (Bell), so the walk is short;
// past this, the rest are neither shown nor counted rather than paid for on
// every poll.
const visibleScanMax = 5000

// storePageMax is the store's own per-read ceiling (ListNotifications clamps
// limit to 500 and turns anything above into 50).
const storePageMax = 500

func (s *service) ListVisible(ctx context.Context, userID int64, bell Bell, onlyUnread bool, limit, offset int, keep, keepOwn func(*model.Notification) bool) ([]*model.Notification, int64, error) {
	uid := userID
	if keep == nil {
		return s.List(ctx, &uid, bell, onlyUnread, limit, offset)
	}
	if limit <= 0 || limit > storePageMax {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	// ⚠ A window is told only through the person's whole bell: a
	// folder-confined read (keepOwn) sees a part of it, and a digest made from
	// that part would tell the rest as nothing.
	f := bellFilter(&uid, bell)
	f.Digest = s.quietFilter(ctx, uid, View{Bell: bell, Keep: keep}, keepOwn == nil)
	muted, silenced := s.bellPrefs(ctx, &uid, bell)
	if silenced {
		f.Events = eventIDs(unmutable)
	}

	// The broadcasts, walked and judged.
	bf := f
	bf.BroadcastsOnly = true
	shown, err := s.walk(ctx, uid, onlyUnread, muted, bf, keep)
	if err != nil {
		return nil, 0, err
	}

	of := f
	of.OwnOnly = true
	if keepOwn != nil {
		// The reader's own rows judged as well: walked, not counted.
		own, err := s.walk(ctx, uid, onlyUnread, muted, of, keepOwn)
		if err != nil {
			return nil, 0, err
		}
		merged := mergeNewestFirst(own, shown)
		total := int64(len(merged))
		if offset >= len(merged) {
			return []*model.Notification{}, total, nil
		}
		return merged[offset:min(offset+limit, len(merged))], total, nil
	}

	// The reader's own rows, counted in SQL; only as many read as the page
	// can need (a page at `offset` holds at most offset+limit of them).
	var (
		own      []*model.Notification
		ownTotal int64
	)
	need := offset + limit
	for off := 0; ; off += storePageMax {
		n := min(storePageMax, need-off)
		rows, total, err := s.read(ctx, &uid, onlyUnread, muted, of, max(n, 1), off)
		if err != nil {
			return nil, 0, err
		}
		if off == 0 {
			ownTotal = total
		}
		own = append(own, rows...)
		if len(own) >= need || len(rows) < n || int64(off+storePageMax) >= total {
			break
		}
	}

	merged := mergeNewestFirst(own, shown)
	if offset >= len(merged) {
		return []*model.Notification{}, ownTotal + int64(len(shown)), nil
	}
	return merged[offset:min(offset+limit, len(merged))], ownTotal + int64(len(shown)), nil
}

// walk reads one half of a per-user read in store pages, up to visibleScanMax
// rows, and keeps what keep admits.
func (s *service) walk(ctx context.Context, uid int64, onlyUnread bool, muted []string, f model.BroadcastFilter, keep func(*model.Notification) bool) ([]*model.Notification, error) {
	var out []*model.Notification
	for off := 0; off < visibleScanMax; off += storePageMax {
		rows, total, err := s.read(ctx, &uid, onlyUnread, muted, f, storePageMax, off)
		if err != nil {
			return nil, err
		}
		for _, n := range rows {
			if keep(n) {
				out = append(out, n)
			}
		}
		if len(rows) < storePageMax && int64(off+storePageMax) >= total {
			break
		}
	}
	return out, nil
}

// mergeNewestFirst merges two lists already in the store's order (created_at,
// then id, newest first).
func mergeNewestFirst(a, b []*model.Notification) []*model.Notification {
	out := make([]*model.Notification, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if newerThan(a[i], b[j]) {
			out = append(out, a[i])
			i++
		} else {
			out = append(out, b[j])
			j++
		}
	}
	out = append(out, a[i:]...)
	return append(out, b[j:]...)
}

func newerThan(x, y *model.Notification) bool {
	if !x.CreatedAt.Equal(y.CreatedAt) {
		return x.CreatedAt.After(y.CreatedAt)
	}
	return x.ID > y.ID
}

// read is the one path every list takes out of the store.
func (s *service) read(ctx context.Context, userID *int64, onlyUnread bool, muted []string, f model.BroadcastFilter, limit, offset int) ([]*model.Notification, int64, error) {
	rows, total, err := s.store.ListNotifications(ctx, userID, onlyUnread, muted, hiddenBodies(), f, limit, offset)
	// One sanitise + hydrate for every reader: the user bell and the
	// admin-global list both come through here, so `target` cannot be present
	// on one surface and missing on the other — and neither can show a row
	// about filex's own directories, whenever it was recorded (personview.go).
	kept := rows[:0]
	names := map[int64]string{}
	for _, n := range rows {
		if !sanitizeRow(n) {
			// Only a row the SQL filter could not recognise by its body gets
			// here; it leaves this page one short rather than showing it.
			total--
			continue
		}
		s.hydrate(ctx, n, names)
		kept = append(kept, n)
	}
	if userID == nil {
		s.nameOwners(ctx, kept)
		markAudience(kept)
	} else if f.Digest != nil {
		quietRead(kept, f.Digest)
	}
	return kept, total, err
}

// markAudience says, on the admin list, who each broadcast reaches — by the
// same rule the bells apply (BroadcastAudience). ⚠ The Scope column said
// "Everyone" beside "filex v0.42.2 available" — a row no plain user's bell
// shows since the release-candidate sweep (2026-09-21); since PR #42 it would
// have said it beside a drop notice only administrators get, too.
func markAudience(rows []*model.Notification) {
	for _, n := range rows {
		n.Audience = BroadcastAudience(n)
		n.AdminsOnly = n.Audience == AudienceAdmins
	}
}

// nameOwners fills UserName on the admin list's user-scoped rows: one query
// for the page (GetUserDisplayNames, names only). Best-effort — a lookup that
// fails leaves the id, which the page still shows.
func (s *service) nameOwners(ctx context.Context, rows []*model.Notification) {
	ids := make([]int64, 0, len(rows))
	seen := map[int64]bool{}
	for _, n := range rows {
		if n.UserID != nil && !seen[*n.UserID] {
			seen[*n.UserID] = true
			ids = append(ids, *n.UserID)
		}
	}
	if len(ids) == 0 {
		return
	}
	names, err := s.store.GetUserDisplayNames(ctx, ids)
	if err != nil {
		return
	}
	for _, n := range rows {
		if n.UserID != nil {
			n.UserName = names[*n.UserID]
		}
	}
}

func (s *service) MarkBroadcastsRead(ctx context.Context, readerID int64, ids []int64) error {
	return s.store.MarkBroadcastsRead(ctx, readerID, ids)
}

func (s *service) MarkAllBroadcastsRead(ctx context.Context, readerID int64) error {
	return s.store.MarkAllBroadcastsRead(ctx, readerID)
}

func (s *service) UnreadCount(ctx context.Context, userID *int64, bell Bell) (int64, error) {
	f := bellFilter(userID, bell)
	if userID != nil {
		f.Digest = s.quietFilter(ctx, *userID, View{Bell: bell}, true)
	}
	muted, silenced := s.bellPrefs(ctx, userID, bell)
	if silenced {
		f.Events = eventIDs(unmutable)
	}
	return s.store.UnreadNotificationCount(ctx, userID, muted, hiddenBodies(), f)
}

func (s *service) MarkRead(ctx context.Context, id int64, userID *int64) error {
	return s.store.MarkNotificationRead(ctx, id, userID)
}

func (s *service) MarkAllRead(ctx context.Context, userID *int64) error {
	return s.store.MarkAllNotificationsRead(ctx, userID)
}

func (s *service) GetSettings(ctx context.Context, userID int64) (*model.NotificationSettings, error) {
	return s.store.GetNotificationSettings(ctx, userID)
}

func (s *service) UpsertSettings(ctx context.Context, st *model.NotificationSettings) error {
	return s.store.UpsertNotificationSettings(ctx, st)
}

func (s *service) SetWebhook(url, token string) {
	s.mu.Lock()
	s.webhookURL = url
	s.bearer = token
	s.mu.Unlock()
}

// SetWebhookLang is the language the default webhook is told in ("" = the
// instance's): a setting since 0.57 (Admin → Settings → Webhooks), applied to
// the next delivery (internal/instancesettings SetLive).
func (s *service) SetWebhookLang(lang string) {
	s.mu.Lock()
	s.webhookLang = strings.TrimSpace(lang)
	s.mu.Unlock()
}

// SetBellNews installs what is told when a bell has a new row to show: the
// addressee's id, or nil for a broadcast. A row held for a digest is not news;
// its digest is. The realtime hub is made after this service (api.BuildRouter).
// fn must not block.
func (s *service) SetBellNews(fn func(userID *int64)) {
	s.mu.Lock()
	s.onBell = fn
	s.mu.Unlock()
}

func (s *service) bellNews(userID *int64) {
	s.mu.RLock()
	fn := s.onBell
	s.mu.RUnlock()
	if fn != nil {
		fn(userID)
	}
}

func (s *service) WebhookConfig() (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.webhookURL, s.bearer != ""
}

// beginDelivery counts one more delivery in flight, unless the service is
// stopped (then nothing starts and it answers false).
func (s *service) beginDelivery() bool {
	s.inflightMu.Lock()
	defer s.inflightMu.Unlock()
	if s.stopped {
		return false
	}
	s.inflight++
	return true
}

// endDelivery counts one delivery done and wakes the waiters at zero.
func (s *service) endDelivery() {
	s.inflightMu.Lock()
	s.inflight--
	if s.inflight == 0 {
		s.idle.Broadcast()
	}
	s.inflightMu.Unlock()
}

// waitIdle blocks until no delivery is in flight.
func (s *service) waitIdle() {
	s.inflightMu.Lock()
	for s.inflight > 0 {
		s.idle.Wait()
	}
	s.inflightMu.Unlock()
}

func (s *service) Wait() {
	s.waitIdle()
}

func (s *service) Stop() {
	s.stopOnce.Do(func() {
		s.inflightMu.Lock()
		s.stopped = true
		s.inflightMu.Unlock()
		close(s.stopCh)
	})
	// The digest's background pass ends at its next look at stopCh; what it
	// was telling is in the database either way (digest.go). No pass starts
	// once stopped is set (StartDigests checks it under the same mutex).
	s.inflightMu.Lock()
	done, pushDone := s.loopDone, s.pushDone
	s.inflightMu.Unlock()
	if done != nil {
		<-done
	}
	if pushDone != nil {
		<-pushDone
	}
	s.waitIdle()
}

// userTenantID is the tenant u's account is in (0: none).
func userTenantID(u *model.User) int64 {
	if u != nil && u.ProviderID != nil {
		return *u.ProviderID
	}
	return 0
}
