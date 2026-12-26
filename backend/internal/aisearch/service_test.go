package aisearch_test

// The index and its worker, against a real store (SQLite), a real queue and a
// fake provider that keeps what it was sent.
//
// RED PROOF: take the Allowed call out of Service.Text and
// TestEncryptedFilesAreNeverSent fails with the text in the fake's log; take
// the SearchOn checks out of TextChanged and HandleBackfill and
// TestOffIsNothingAtAll does.

import (
	"context"
	"database/sql"
	"net/http"
	"path"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/aisearch"
	"github.com/brf-tech/filex/backend/internal/assistant"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/queue"
	_ "github.com/brf-tech/filex/backend/internal/queue/drivers/sqlite"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/fakeai"
)

// texts is a search index's extracted texts, by file.
type texts map[int64]string

func (x texts) StoredContent(id int64) (string, string) { return x[id], "" }

type fixture struct {
	t     *testing.T
	ctx   context.Context
	store db.Store
	sql   *sql.DB
	queue queue.Driver
	text  texts
	ai    *fakeai.Server
	svc   *aisearch.Service
	st    *model.Storage
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	sqlDB, store := testutil.NewTestDB(t)
	q := queue.MustGet("sqlite")
	require.NoError(t, q.Init(ctx, map[string]any{"db": sqlDB}))
	st, err := store.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/main", Enabled: true})
	require.NoError(t, err)
	f := &fixture{t: t, ctx: ctx, store: store, sql: sqlDB, queue: q, text: texts{}, ai: fakeai.New(t), st: st}
	f.svc = aisearch.New(&aisearch.Config{Store: store}, store, f.text, q)
	return f
}

// set saves the settings: on, at the fake, unless change says otherwise.
func (f *fixture) set(change func(*aisearch.Settings)) {
	f.t.Helper()
	s := aisearch.Defaults()
	s.SearchEnabled, s.TagsEnabled, s.AllowPrivate = true, true, true
	s.Provider, s.BaseURL, s.EmbedModel, s.TagModel = assistant.KindOpenAI, f.ai.URL, "fake-embed", "fake-chat"
	s.IndexPerMinute = aisearch.BoundsIndexPerMinute[1]
	if change != nil {
		change(&s)
	}
	require.NoError(f.t, f.svc.Config.Save(f.ctx, s))
}

func (f *fixture) node(p string, typ model.NodeType) *model.Node {
	f.t.Helper()
	n, err := f.store.CreateNode(f.ctx, &model.Node{
		StorageID: f.st.ID, Name: path.Base(p), Path: p, PathHash: pathkey.Hash(f.st.ID, p), Type: typ, Mime: "text/plain", Size: 10,
	})
	require.NoError(f.t, err)
	return n
}

func (f *fixture) file(p, text string) *model.Node {
	f.t.Helper()
	n := f.node(p, model.NodeTypeFile)
	f.text[n.ID] = text
	return n
}

// walk runs the walk over every file, to its end.
func (f *fixture) walk() {
	f.t.Helper()
	l := f.svc.Config.Load(f.ctx)
	require.NoError(f.t, f.svc.HandleBackfill(f.ctx, queue.Op{Type: queue.TypeAIBackfill,
		Payload: map[string]any{"after": int64(0), "profile": l.Profile()}}))
}

func (f *fixture) indexed(n *model.Node) *model.AIDocument {
	f.t.Helper()
	d, err := f.store.GetAIDocument(f.ctx, n.ID)
	require.NoError(f.t, err)
	return d
}

func (f *fixture) status() aisearch.Status {
	f.t.Helper()
	st, err := f.svc.Status(f.ctx, f.svc.Config.Load(f.ctx))
	require.NoError(f.t, err)
	return st
}

func (f *fixture) waiting() []queue.Op {
	f.t.Helper()
	ops, _, err := f.queue.List(f.ctx, queue.StatusPending, 100, 0)
	require.NoError(f.t, err)
	return ops
}

func (f *fixture) search(question string) []string {
	f.t.Helper()
	found, _, err := f.svc.Search(f.ctx, f.svc.Config.Load(f.ctx), 1, question,
		aisearch.Gate{Storages: []int64{f.st.ID}, Sees: func(*model.Node) bool { return true }}, 20)
	require.NoError(f.t, err)
	out := []string{}
	for _, m := range found {
		out = append(out, m.Node.Name)
	}
	return out
}

func TestOffIsNothingAtAll(t *testing.T) {
	f := newFixture(t)
	n := f.file("/a.txt", "invoice")
	// Everything is filled in; only the switch is off.
	f.set(func(s *aisearch.Settings) { s.SearchEnabled, s.TagsEnabled = false, false })

	f.svc.Start(f.ctx)
	t.Cleanup(f.svc.Stop)
	f.svc.TextChanged(f.ctx, n)
	f.walk()
	require.NoError(t, f.svc.HandleIndex(f.ctx, queue.Op{Payload: map[string]any{"node_id": n.ID}}))
	assert.Empty(t, f.ai.Requests())
	assert.Empty(t, f.waiting())
	assert.Nil(t, f.indexed(n))
	assert.False(t, f.status().Running)
}

func TestFindsByMeaningAndKeepsUp(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	bill := f.file("/march.txt", "Please settle the invoice for March")
	f.file("/trip.txt", "Our hotel by the beach")
	f.node("/folder", model.NodeTypeDirectory)
	f.file("/empty.txt", "")
	f.walk()

	assert.EqualValues(t, 2, f.status().Indexed)
	assert.Equal(t, []string{"march.txt"}, f.search("what do I owe"), "not one word of the question is in the file")
	assert.Equal(t, []string{"trip.txt"}, f.search("vacation"))

	// Nothing changed: nothing is sent again.
	f.ai.Forget()
	f.walk()
	assert.Empty(t, f.ai.Requests())

	// The text changed.
	f.text[bill.ID] = "The server needs a new disk"
	require.NoError(t, f.svc.HandleIndex(f.ctx, queue.Op{Payload: map[string]any{"node_id": bill.ID}}))
	assert.Equal(t, []string{"march.txt"}, f.search("backup"))
	assert.NotContains(t, f.search("payment"), "march.txt")

	// The text is gone (an unreadable file now), and so are its vectors.
	f.text[bill.ID] = ""
	f.walk()
	assert.Nil(t, f.indexed(bill))
}

func TestDeletedFilesLeaveTheIndex(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	gone, trashed := f.file("/gone.txt", "invoice"), f.file("/trashed.txt", "invoice")
	f.walk()
	require.Len(t, f.search("bill"), 2)

	require.NoError(t, f.store.SoftDeleteNode(f.ctx, trashed.ID))
	require.NoError(t, f.store.HardDeleteNode(f.ctx, gone.ID))
	assert.Empty(t, f.search("bill"))
	assert.Nil(t, f.indexed(gone), "its vectors went with the row")

	// Deleted while the provider was reading it.
	last := f.file("/last.txt", "invoice")
	f.ai.Set(fakeai.Behaviour{OnEmbed: func() { _ = f.store.HardDeleteNode(f.ctx, last.ID) }})
	f.walk()
	assert.Nil(t, f.indexed(last))
}

func TestEncryptedFilesAreNeverSent(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	f.node("/kasa", model.NodeTypeDirectory)
	f.node("/kasa/"+e2e.MarkerName, model.NodeTypeFile)
	inside := f.file("/kasa/alt/secret.txt", "invoice kasa-secret")
	alone := f.file("/notes.txt.fxe", "invoice alone-secret")
	open := f.file("/open/plain.txt", "invoice plain")
	f.walk()
	assert.NotContains(t, f.ai.Sent(), "secret")
	assert.Nil(t, f.indexed(inside))
	assert.Nil(t, f.indexed(alone))
	assert.Empty(t, f.svc.Text(f.ctx, inside), "nor for a tag suggestion")
	require.NotNil(t, f.indexed(open))

	// The folder is encrypted later: out of the answers at once, out of the
	// index with the next walk.
	f.node("/open/"+e2e.MarkerName, model.NodeTypeFile)
	assert.Empty(t, f.search("bill"))
	f.walk()
	assert.Nil(t, f.indexed(open))
}

func TestAnotherModelMeansAnotherIndex(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	n := f.file("/a.txt", "invoice")
	f.walk()
	first := f.indexed(n)
	require.NotNil(t, first)

	f.set(func(s *aisearch.Settings) { s.EmbedModel = "other-embed" })
	st := f.status()
	assert.EqualValues(t, 0, st.Indexed)
	assert.EqualValues(t, 1, st.Waiting)
	assert.Empty(t, f.search("bill"), "vectors of two models are not compared")
	// The walk the old settings started does nothing any more.
	f.ai.Forget()
	require.NoError(t, f.svc.HandleBackfill(f.ctx, queue.Op{Payload: map[string]any{"after": int64(0), "profile": first.Profile}}))
	assert.Empty(t, f.ai.Requests())

	f.walk()
	assert.NotEqual(t, first.Profile, f.indexed(n).Profile)
	assert.Equal(t, []string{"a.txt"}, f.search("bill"))
}

func TestTurnedOffTheIndexGoes(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	n := f.file("/a.txt", "invoice")
	f.walk()
	f.svc.TextChanged(f.ctx, n)
	f.svc.TextChanged(f.ctx, n)
	_, err := f.queue.Enqueue(f.ctx, queue.Op{Type: queue.TypeContentIndex, Payload: map[string]any{"node_id": n.ID}})
	require.NoError(t, err)
	kinds := map[string]int{}
	for _, op := range f.waiting() {
		kinds[op.Type]++
	}
	assert.Equal(t, 1, kinds[queue.TypeAIIndex], "one job per file, however often it changed")

	// Not set up any more, but still switched on: the index waits for that.
	f.set(func(s *aisearch.Settings) { s.EmbedModel = "" })
	f.svc.Apply(f.ctx)
	require.NotNil(t, f.indexed(n))

	f.set(func(s *aisearch.Settings) { s.SearchEnabled = false })
	f.svc.Apply(f.ctx)
	assert.Nil(t, f.indexed(n))
	left := f.waiting()
	require.Len(t, left, 1, "only the other feature's job is left")
	assert.Equal(t, queue.TypeContentIndex, left[0].Type)
}

// Turned off while the provider was working on a file: the answer that comes
// back is not kept.
func TestTurnedOffMeanwhile(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	n := f.file("/a.txt", "invoice")
	f.ai.Set(fakeai.Behaviour{OnEmbed: func() { f.set(func(s *aisearch.Settings) { s.SearchEnabled = false }) }})
	f.walk()
	assert.Nil(t, f.indexed(n))
}

func TestAProviderThatFailsPausesTheIndexing(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	n := f.file("/a.txt", "invoice")
	f.ai.Set(fakeai.Behaviour{Status: http.StatusUnauthorized, Words: "bad key"})
	f.walk()

	st := f.status()
	assert.Positive(t, st.PausedSeconds)
	assert.Contains(t, st.LastError, "bad key")
	assert.Nil(t, f.indexed(n), "not the file's fault")
	ops := f.waiting()
	require.Len(t, ops, 1)
	assert.Equal(t, queue.TypeAIBackfill, ops[0].Type)
	require.NotNil(t, ops[0].NotBefore)
	assert.True(t, ops[0].NotBefore.After(time.Now()), "it tries again later, not now")

	// Paused: nothing is sent, whatever changes.
	f.ai.Forget()
	f.ai.Set(fakeai.Behaviour{})
	f.walk()
	require.NoError(t, f.svc.HandleIndex(f.ctx, queue.Op{Payload: map[string]any{"node_id": n.ID}}))
	assert.Empty(t, f.ai.Requests())

	// An administrator changed something: it starts over at once.
	f.svc.Apply(f.ctx)
	assert.Zero(t, f.status().PausedSeconds)
	f.walk()
	assert.NotNil(t, f.indexed(n))
	assert.Empty(t, f.status().LastError)
}

func TestATextTheProviderRefuses(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	bad, good := f.file("/bad.txt", "invoice REFUSED"), f.file("/good.txt", "invoice")
	f.ai.Set(fakeai.Behaviour{Refuse: "REFUSED"})
	f.walk()
	require.NotNil(t, f.indexed(bad))
	assert.Equal(t, model.AIDocumentFailed, f.indexed(bad).State)
	assert.Equal(t, model.AIDocumentReady, f.indexed(good).State, "one file does not stop the others")
	assert.Equal(t, []string{"good.txt"}, f.search("bill"))
	f.ai.Forget()
	f.walk()
	assert.Empty(t, f.ai.Requests(), "the same text is not tried again")

	// Everything refused: the provider's fault, not the files'.
	for i := range 6 {
		f.file("/more"+strconv.Itoa(i)+".txt", "invoice REFUSED "+strconv.Itoa(i))
	}
	f.walk()
	st := f.status()
	assert.Positive(t, st.PausedSeconds)
	assert.EqualValues(t, 1, st.Refused, "the ones just marked are taken back")
}

func TestTheIndexHoldsNoMoreThanItMay(t *testing.T) {
	f := newFixture(t)
	f.set(func(s *aisearch.Settings) { s.MaxFiles = 2 })
	first := f.file("/0.txt", "invoice 0")
	for i := 1; i < 5; i++ {
		f.file("/"+strconv.Itoa(i)+".txt", "invoice "+strconv.Itoa(i))
	}
	f.walk()
	st := f.status()
	assert.EqualValues(t, 2, st.Indexed)
	assert.True(t, st.Full)
	// A file that is in it is still kept up to date.
	f.text[first.ID] = "hotel"
	f.walk()
	assert.Equal(t, []string{"0.txt"}, f.search("beach"))
}

// A long walk is many jobs, each queued by the one before it.
func TestALongWalkGoesOnInAnotherJob(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	for i := range 30 {
		f.file("/"+strconv.Itoa(i)+".txt", "invoice "+strconv.Itoa(i))
	}
	f.walk()
	assert.Less(t, f.status().Indexed, int64(30))
	ops := f.waiting()
	require.Len(t, ops, 1)
	assert.Positive(t, queue.PayloadInt64(ops[0].Payload, "after"))
	require.NoError(t, f.svc.HandleBackfill(f.ctx, ops[0]))
	assert.EqualValues(t, 30, f.status().Indexed)
}

// The real thing: Start finds it on, the worker walks, Stop ends it.
func TestTheWorker(t *testing.T) {
	f := newFixture(t)
	f.set(nil)
	n := f.file("/a.txt", "invoice")
	f.svc.Start(f.ctx)
	t.Cleanup(f.svc.Stop)
	assert.True(t, f.status().Running)
	require.Eventually(t, func() bool {
		d, err := f.store.GetAIDocument(f.ctx, n.ID)
		return err == nil && d != nil
	}, 20*time.Second, 50*time.Millisecond)
	f.svc.Stop()
	assert.False(t, f.status().Running)
	f.svc.Stop() // Twice is once.
}

// filex does not connect to a private address on an administrator's typing
// alone, and never to where a cloud keeps its credentials.
func TestThePrivateAddressNeedsAWord(t *testing.T) {
	f := newFixture(t)
	f.set(func(s *aisearch.Settings) { s.AllowPrivate = false })
	res := f.svc.Test(f.ctx, f.svc.Config.Load(f.ctx))
	require.Error(t, res.EmbedErr)
	assert.True(t, aisearch.PrivateTarget(res.EmbedErr), res.EmbedErr.Error())
	assert.Empty(t, f.ai.Requests())

	f.set(func(s *aisearch.Settings) { s.BaseURL = "http://169.254.169.254/v1" })
	res = f.svc.Test(f.ctx, f.svc.Config.Load(f.ctx))
	require.Error(t, res.EmbedErr)
	assert.True(t, aisearch.PrivateTarget(res.EmbedErr), "said to be my own network, and refused all the same")

	f.set(nil)
	res = f.svc.Test(f.ctx, f.svc.Config.Load(f.ctx))
	require.NoError(t, res.EmbedErr)
	require.NoError(t, res.TagErr)
	assert.ElementsMatch(t, []string{"fake-embed", "fake-chat"}, res.Models)
	assert.Positive(t, res.Dimensions)
}

// The same words again, a moment later, are not a new request to the
// provider; another person's limit is their own.
func TestQuestionsAreCountedAndRemembered(t *testing.T) {
	f := newFixture(t)
	f.set(func(s *aisearch.Settings) { s.RequestsPerMinute = 1 })
	f.file("/a.txt", "invoice")
	f.walk()
	f.ai.Forget()
	l := f.svc.Config.Load(f.ctx)
	gate := aisearch.Gate{Storages: []int64{f.st.ID}, Sees: func(*model.Node) bool { return true }}
	for range 3 {
		found, _, err := f.svc.Search(f.ctx, l, 1, "bill", gate, 10)
		require.NoError(t, err)
		assert.Len(t, found, 1)
	}
	assert.Len(t, f.ai.Requests(), 1)
	_, _, err := f.svc.Search(f.ctx, l, 1, "another question", gate, 10)
	var busy *aisearch.ErrBusy
	require.ErrorAs(t, err, &busy)
	assert.Positive(t, busy.Retry)
	_, _, err = f.svc.Search(f.ctx, l, 2, "another question", gate, 10)
	require.NoError(t, err)

	// Nobody who may look nowhere sends a word.
	f.ai.Forget()
	found, _, err := f.svc.Search(f.ctx, l, 3, "a third one", aisearch.Gate{}, 10)
	require.NoError(t, err)
	assert.Empty(t, found)
	assert.Empty(t, f.ai.Requests())
}

// A remembered question costs the provider nothing and is limited all the
// same, more widely: the index is read for it.
func TestRepeatedQuestionsHaveTheirOwnLimit(t *testing.T) {
	f := newFixture(t)
	f.set(func(s *aisearch.Settings) { s.RequestsPerMinute = 1 })
	f.file("/a.txt", "invoice")
	f.walk()
	f.ai.Forget()
	l := f.svc.Config.Load(f.ctx)
	gate := aisearch.Gate{Storages: []int64{f.st.ID}, Sees: func(*model.Node) bool { return true }}
	var busy *aisearch.ErrBusy
	answered := 0
	for range 100 {
		_, _, err := f.svc.Search(f.ctx, l, 1, "bill", gate, 10)
		if err != nil {
			require.ErrorAs(t, err, &busy)
			break
		}
		answered++
	}
	assert.Equal(t, 61, answered, "the first, and sixty more")
	assert.Len(t, f.ai.Requests(), 1)
}
