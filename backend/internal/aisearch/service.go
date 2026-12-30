package aisearch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/queue"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// TextSource is where a file's already extracted text is read from
// (*search.Index).
type TextSource interface {
	StoredContent(nodeID int64) (content, sig string)
}

// The numbers indexing runs by.
const (
	// embedBatch is how many passages go in one request.
	embedBatch = 16
	// backfillPage is how many files one look at the catalogue brings;
	// backfillSend and backfillTime end a job, which queues the next one: a
	// file that changed meanwhile waits for one job, not for the whole walk.
	backfillPage = 200
	backfillSend = 25
	backfillTime = 30 * time.Second
	// reconcileEvery is how often the whole catalogue is walked again.
	reconcileEvery = 24 * time.Hour
	// refusalsInARow is how many files the provider may refuse one after the
	// other before the fault is taken to be the provider's, not the files'.
	refusalsInARow = 5
	// indexTimeout is the least one indexing request may take: nobody waits
	// for it, and a small machine needs the time.
	indexTimeout = 2 * time.Minute
	poolPoll     = 2 * time.Second
)

// pauses is how long indexing stops after a provider failure, by how many
// came in a row.
var pauses = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

// Service is the AI search: its index, its jobs and its questions.
type Service struct {
	Config *Config
	store  db.Store
	text   TextSource
	queue  queue.Driver

	// asked and tagged count a person's questions of each kind, repeated the
	// ones answered from asks.
	asked, tagged, repeated assistant.Limiter
	asks                    askedVectors
	places                  *places

	applyMu sync.Mutex
	base    context.Context
	pool    *queue.Pool

	mu          sync.Mutex
	pausedUntil time.Time
	failures    int
	lastError   string
	refused     []int64
	nextCall    time.Time
	ready       int64
	readyAt     time.Time

	now func() time.Time
}

// New wires the service. text or q nil (no search index, no queue): nothing
// can be indexed, and only tag suggestions work.
func New(cfg *Config, store db.Store, text TextSource, q queue.Driver) *Service {
	return &Service{Config: cfg, store: store, text: text, queue: q,
		places: newPlaces(), now: time.Now}
}

// CanIndex reports whether this server has what indexing needs.
func (s *Service) CanIndex() bool { return s != nil && s.text != nil && s.queue != nil }

// ── on and off ──────────────────────────────────────────────────────────────

// Start gives the service the life of the server and applies the settings.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.applyMu.Lock()
	s.base = ctx
	s.applyMu.Unlock()
	if s.Config.Load(ctx).SearchOn() {
		s.Apply(ctx)
	}
}

// Stop ends the worker, for shutdown. Nothing is removed.
func (s *Service) Stop() {
	if s == nil {
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.base = nil
	s.stopPool()
}

func (s *Service) stopPool() {
	if s.pool != nil {
		s.pool.Stop()
		s.pool = nil
	}
}

// Apply makes the server match the settings after they changed. On: a worker
// runs and the walk over the files begins. Off: no worker, no waiting job and
// no index - the vectors were made from people's files and there is nothing
// left to keep them for. On but not set up: no worker, the index stays.
func (s *Service) Apply(ctx context.Context) {
	if !s.CanIndex() {
		return
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	l := s.Config.Load(ctx)
	s.asks.forget()
	if !l.SearchOn() {
		s.stopPool()
		s.dropJobs(ctx)
		if !l.SearchEnabled {
			if err := s.store.ClearAIDocuments(ctx); err != nil {
				slog.Error("ai search: the index could not be removed", slog.String("err", err.Error()))
			}
		}
		s.forgive()
		return
	}
	s.forgive()
	if s.pool == nil && s.base != nil {
		s.pool = queue.NewPool(s.queue, 1, queue.WithPollInterval(poolPoll))
		s.pool.Register(queue.TypeAIIndex, s.HandleIndex)
		s.pool.Register(queue.TypeAIBackfill, s.HandleBackfill)
		s.pool.Start(s.base)
	}
	s.enqueueBackfill(ctx, l, 0, "now", 0)
}

// Rebuild throws the index away and makes it again.
func (s *Service) Rebuild(ctx context.Context) error {
	if err := s.store.ClearAIDocuments(ctx); err != nil {
		return err
	}
	s.Apply(ctx)
	return nil
}

// forgive forgets the failures: the settings changed, or an administrator
// asked again.
func (s *Service) forgive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pausedUntil, s.failures, s.lastError, s.refused = time.Time{}, 0, "", nil
	s.readyAt = time.Time{}
}

// dropJobs cancels the jobs that wait: with no worker they would stand in the
// queue for ever.
func (s *Service) dropJobs(ctx context.Context) {
	const page = 200
	for offset, rounds := 0, 0; rounds < 1000; rounds++ {
		ops, _, err := s.queue.List(ctx, queue.StatusPending, page, offset)
		if err != nil {
			slog.Warn("ai search: waiting jobs could not be listed", slog.String("err", err.Error()))
			return
		}
		for _, op := range ops {
			if op.Type != queue.TypeAIIndex && op.Type != queue.TypeAIBackfill {
				offset++
				continue
			}
			if err := s.queue.Cancel(ctx, op.ID); err != nil {
				// Taken meanwhile by another server's worker: it finds the
				// switch off and does nothing.
				offset++
			}
		}
		if len(ops) < page {
			return
		}
	}
}

// ── jobs ────────────────────────────────────────────────────────────────────

// TextChanged hears of every file whose extracted text was just written to
// the search index (queue.ContentIndexer.AttachTextHook) and queues it.
func (s *Service) TextChanged(ctx context.Context, n *model.Node) {
	if !s.CanIndex() || n == nil || !s.Config.Load(ctx).SearchOn() {
		return
	}
	_, err := s.queue.Enqueue(ctx, queue.Op{
		Type:     queue.TypeAIIndex,
		Payload:  map[string]any{"node_id": n.ID},
		DedupKey: queue.TypeAIIndex + ":" + strconv.FormatInt(n.ID, 10),
	})
	if err != nil && !errors.Is(err, queue.ErrDuplicate) {
		slog.Warn("ai search: enqueue failed", slog.Int64("node", n.ID), slog.String("err", err.Error()))
	}
}

// enqueueBackfill queues the walk from after on, in wait. which keeps the
// three kinds of waiting walk apart - the one that goes on now, the one that
// tries again after a failure and tomorrow's - so none of them stands in for
// another.
func (s *Service) enqueueBackfill(ctx context.Context, l Loaded, after int64, which string, wait time.Duration) {
	op := queue.Op{
		Type:     queue.TypeAIBackfill,
		Payload:  map[string]any{"after": after, "profile": l.Profile()},
		DedupKey: queue.TypeAIBackfill + ":" + which,
	}
	if wait > 0 {
		at := s.now().Add(wait)
		op.NotBefore = &at
	}
	if _, err := s.queue.Enqueue(ctx, op); err != nil && !errors.Is(err, queue.ErrDuplicate) {
		slog.Warn("ai search: enqueue failed", slog.String("err", err.Error()))
	}
}

// HandleIndex is the ai_index job: one file whose text changed.
func (s *Service) HandleIndex(ctx context.Context, op queue.Op) error {
	l := s.Config.Load(ctx)
	// Paused: the walk that ends the pause finds this file.
	if !l.SearchOn() || s.paused() > 0 {
		return nil
	}
	n, err := s.store.GetNode(ctx, queue.PayloadInt64(op.Payload, "node_id"))
	if err != nil || n == nil {
		return nil // Deleted for good, and its vectors with it.
	}
	have, err := s.store.GetAIDocument(ctx, n.ID)
	if err != nil {
		return err
	}
	_, err = s.indexFile(ctx, l, n, have)
	_, err = s.settle(ctx, l, n, err)
	return err
}

// HandleBackfill is the ai_backfill job: a part of the walk over every file.
func (s *Service) HandleBackfill(ctx context.Context, op queue.Op) error {
	l := s.Config.Load(ctx)
	if p, _ := op.Payload["profile"].(string); !l.SearchOn() || p != l.Profile() {
		return nil // The settings changed; the walk they started replaces this one.
	}
	after := queue.PayloadInt64(op.Payload, "after")
	if wait := s.paused(); wait > 0 {
		s.enqueueBackfill(ctx, l, after, "retry", wait)
		return nil
	}
	began, sent := s.now(), 0
	for {
		nodes, err := s.store.ListLiveFilesAfter(ctx, after, backfillPage)
		if err != nil {
			return err
		}
		if len(nodes) == 0 {
			s.enqueueBackfill(ctx, l, 0, "daily", reconcileEvery)
			return nil
		}
		ids := make([]int64, len(nodes))
		for i, n := range nodes {
			ids[i] = n.ID
		}
		have, err := s.store.ListAIDocuments(ctx, ids)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			did, err := s.indexFile(ctx, l, n, have[n.ID])
			paused, err := s.settle(ctx, l, n, err)
			if err != nil {
				return err
			}
			if paused {
				return nil // settle queued the walk that tries again.
			}
			after = n.ID
			if did {
				sent++
			}
			if sent >= backfillSend || s.now().Sub(began) > backfillTime {
				s.enqueueBackfill(ctx, l, after, "now", 0)
				return nil
			}
		}
	}
}

// settle turns what indexing one file ended with into what the job does next:
// a failure of the provider pauses indexing and queues the walk that tries
// again; anything else that is an error is the queue's to retry.
func (s *Service) settle(ctx context.Context, l Loaded, n *model.Node, err error) (paused bool, _ error) {
	var perr *assistant.ProviderError
	switch {
	case err == nil:
		return false, nil
	case ctx.Err() != nil:
		return false, ctx.Err() // The worker is stopping: the job comes back.
	case errors.As(err, &perr), errors.Is(err, context.DeadlineExceeded):
	default:
		return false, err
	}
	s.mu.Lock()
	wait := pauses[min(s.failures, len(pauses)-1)]
	s.failures++
	s.pausedUntil = s.now().Add(wait)
	s.lastError = err.Error()
	refused := s.refused
	s.refused = nil
	s.mu.Unlock()
	// Refused one after the other: the fault was not theirs.
	for _, id := range refused {
		if derr := s.store.DeleteAIDocument(ctx, id); derr != nil {
			return false, derr
		}
	}
	// The provider's words can quote what it was sent: they are the settings
	// page's (LastError), never the log's.
	slog.Info("ai search: the provider failed; indexing pauses",
		slog.Duration("for", wait), slog.Int("status", ProviderStatus(err)))
	s.enqueueBackfill(ctx, l, 0, "retry", wait)
	return true, nil
}

// paused is how long indexing still waits after a failure; 0 when it runs.
func (s *Service) paused() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(0, s.pausedUntil.Sub(s.now()))
}

// ── one file ────────────────────────────────────────────────────────────────

// Allowed reports whether a file's text may leave the server: a live file, not
// one of filex's own, and not encrypted - by where it is or by its name. Asked
// before every request that carries a file's text.
func (s *Service) Allowed(ctx context.Context, n *model.Node) bool {
	if n == nil || n.Type != model.NodeTypeFile || n.DeletedAt != nil {
		return false
	}
	if syspath.Unlisted(n.Name) || syspath.Hidden(n.Path) || syspath.Sealed(n.Path) || e2e.LooksEncryptedFile(n.Name) {
		return false
	}
	// A failed lookup is not "not encrypted".
	_, encrypted, err := e2e.FindRootOrErr(ctx, s.store, n.StorageID, leafname.Folder(n.Path))
	return err == nil && !encrypted
}

// Text is the text filex already extracted of n; "" when there is none, and
// when it may not be sent.
func (s *Service) Text(ctx context.Context, n *model.Node) string {
	if s == nil || s.text == nil || n == nil {
		return ""
	}
	text, _ := s.text.StoredContent(n.ID)
	if strings.TrimSpace(text) == "" || !s.Allowed(ctx, n) || e2e.HasEncryptedPrefix([]byte(text)) {
		return ""
	}
	return text
}

// indexFile makes n's vectors when its text has none of this profile, and
// removes what is stored when it has no text to send. have is what is stored
// (nil: nothing). did: the provider was asked.
func (s *Service) indexFile(ctx context.Context, l Loaded, n *model.Node, have *model.AIDocument) (did bool, err error) {
	passages := Passages(s.Text(ctx, n), l.MaxFileChars)
	if len(passages) == 0 {
		if have != nil {
			return false, s.store.DeleteAIDocument(ctx, n.ID)
		}
		return false, nil
	}
	doc := &model.AIDocument{NodeID: n.ID, Profile: l.Profile(), ContentSig: textSig(passages), State: model.AIDocumentReady}
	if have != nil && have.Profile == doc.Profile && have.ContentSig == doc.ContentSig {
		return false, nil
	}
	if have == nil || have.Profile != doc.Profile {
		full, err := s.full(ctx, l)
		if err != nil || full {
			return false, err
		}
	}
	texts := make([]string, len(passages))
	for i, p := range passages {
		texts[i] = forDocument(l.EmbedModel, p.Text)
	}
	vecs := make([]model.AIVector, 0, len(passages))
	for from := 0; from < len(texts); from += embedBatch {
		to := min(from+embedBatch, len(texts))
		if err := s.pace(ctx, l); err != nil {
			return true, err
		}
		answer, err := s.embed(ctx, l, texts[from:to], max(indexTimeout, l.Timeout()))
		if err != nil {
			if !refusedText(err) || !s.oneMoreRefusal(n.ID) {
				return true, err
			}
			doc.State, vecs = model.AIDocumentFailed, nil
			break
		}
		for i, v := range answer {
			if q := quantise(v); q != nil {
				p := passages[from+i]
				vecs = append(vecs, model.AIVector{NodeID: n.ID, Chunk: from + i, Start: p.Start, End: p.End, Vec: q})
			}
		}
	}
	if doc.State == model.AIDocumentReady {
		s.worked()
	}
	return true, s.keep(ctx, doc, vecs)
}

// keep stores doc if the world is still as it was when its text was read: the
// provider took its time, and meanwhile the switch may have been turned off,
// the model changed, the file deleted or its folder encrypted.
func (s *Service) keep(ctx context.Context, doc *model.AIDocument, vecs []model.AIVector) error {
	still := func() bool {
		l := s.Config.Load(ctx)
		if !l.SearchOn() || l.Profile() != doc.Profile {
			return false
		}
		n, err := s.store.GetNode(ctx, doc.NodeID)
		return err == nil && s.Allowed(ctx, n)
	}
	if !still() {
		return s.store.DeleteAIDocument(ctx, doc.NodeID)
	}
	doc.UpdatedMs = s.now().UnixMilli()
	if err := s.store.PutAIDocument(ctx, doc, vecs); err != nil {
		if n, gerr := s.store.GetNode(ctx, doc.NodeID); gerr != nil || n == nil {
			return nil // Deleted for good between the two: there is no row to hang it on.
		}
		return err
	}
	// Turned off on another server while this wrote.
	if !still() {
		return s.store.DeleteAIDocument(ctx, doc.NodeID)
	}
	return nil
}

// textSig is a hash of the text the passages are.
func textSig(passages []Passage) string {
	h := sha256.New()
	for _, p := range passages {
		h.Write([]byte(p.Text))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// full reports whether the index holds as many files as it may. The count is
// kept for a moment: it is asked for every new file.
func (s *Service) full(ctx context.Context, l Loaded) (bool, error) {
	s.mu.Lock()
	ready, fresh := s.ready, s.now().Sub(s.readyAt) < 30*time.Second
	s.mu.Unlock()
	if !fresh {
		st, err := s.store.AIIndexStats(ctx, l.Profile())
		if err != nil {
			return false, err
		}
		ready = st.Ready + st.Failed
		s.mu.Lock()
		s.ready, s.readyAt = ready, s.now()
		s.mu.Unlock()
	}
	return ready >= int64(l.MaxFiles), nil
}

// refusedText reports whether the provider refused what it was sent, rather
// than failing: another try with the same text ends the same way.
func refusedText(err error) bool {
	var perr *assistant.ProviderError
	if !errors.As(err, &perr) {
		return false
	}
	switch perr.Status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// ProviderStatus is the HTTP status the provider failed with, for the log; 0
// when it did not answer.
func ProviderStatus(err error) int {
	var perr *assistant.ProviderError
	if errors.As(err, &perr) {
		return perr.Status
	}
	return 0
}

// oneMoreRefusal counts a refused file; false when it is one too many in a
// row for the files to be at fault.
func (s *Service) oneMoreRefusal(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.refused)+1 >= refusalsInARow {
		return false
	}
	s.refused = append(s.refused, id)
	return true
}

// worked ends a run of failures.
func (s *Service) worked() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures, s.lastError, s.refused = 0, "", nil
	s.ready++
}

// pace waits for the next indexing request's turn (IndexPerMinute).
func (s *Service) pace(ctx context.Context, l Loaded) error {
	s.mu.Lock()
	now := s.now()
	at := s.nextCall
	if at.Before(now) {
		at = now
	}
	s.nextCall = at.Add(time.Minute / time.Duration(l.IndexPerMinute))
	s.mu.Unlock()
	t := time.NewTimer(at.Sub(now))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// embed asks the provider for texts' vectors, within timeout.
func (s *Service) embed(ctx context.Context, l Loaded, texts []string, timeout time.Duration) ([][]float32, error) {
	e, err := assistant.NewEmbedder(l.Provider, l.EffectiveBaseURL(), l.Key, l.client(timeout))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return e.Embed(ctx, l.EmbedModel, texts)
}

// ── what the settings page says ─────────────────────────────────────────────

// Status is the index and its worker, as the settings page shows them.
type Status struct {
	// Indexed, Refused and Waiting count files: with vectors, refused by the
	// provider, and still carrying another model's vectors.
	Indexed int64 `json:"indexed"`
	Refused int64 `json:"refused"`
	Waiting int64 `json:"waiting"`
	// Full: the index holds as many files as the limit allows.
	Full bool `json:"full"`
	// Running: a worker runs on this server.
	Running bool `json:"running"`
	// PausedSeconds is how long indexing still waits after a failure, and
	// LastError the provider's own words (never the key).
	PausedSeconds int    `json:"paused_seconds"`
	LastError     string `json:"last_error,omitempty"`
}

// Status reads the index and the worker.
func (s *Service) Status(ctx context.Context, l Loaded) (Status, error) {
	st, err := s.store.AIIndexStats(ctx, l.Profile())
	if err != nil {
		return Status{}, err
	}
	s.applyMu.Lock()
	running := s.pool != nil
	s.applyMu.Unlock()
	out := Status{Indexed: st.Ready, Refused: st.Failed, Waiting: st.Other,
		Full: st.Ready+st.Failed >= int64(l.MaxFiles), Running: running,
		PausedSeconds: int(s.paused().Round(time.Second) / time.Second)}
	s.mu.Lock()
	out.LastError = s.lastError
	s.mu.Unlock()
	return out, nil
}
