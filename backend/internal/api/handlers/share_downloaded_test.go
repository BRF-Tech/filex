package handlers_test

// "Tell me when it is downloaded" (migration 00157): the FIRST download of a
// link its creator asked to be told about makes one notification, addressed to
// them. The second makes none, a link nobody asked it of makes none, and a
// preview, a gallery tile and a download that never started are not downloads.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/sharezip"
	"github.com/brf-tech/filex/backend/internal/storage"
)

type downloadedFixture struct {
	h     *handlers.Share
	store db.Store
	svc   *share.Service
	owner int64
	file  *model.Node // report.txt
	dir   *model.Node // docs, holding a.txt and b.png
	sink  *whFakeSink
	// drv is what the handler reads through; a test may replace it.
	drv storage.Driver
}

func newDownloadedFixture(t *testing.T) *downloadedFixture {
	t.Helper()
	ctx := context.Background()
	_, store, drv, st, _ := newMutateFixture(t)
	f := &downloadedFixture{store: store, drv: drv, sink: &whFakeSink{ch: make(chan notify.Event, 32)}}

	put := func(p, body string) {
		require.NoError(t, drv.Write(ctx, p, strings.NewReader(body), int64(len(body))))
	}
	put("report.txt", "shared bytes")
	require.NoError(t, drv.Mkdir(ctx, "docs"))
	put("docs/a.txt", "alpha")
	put("docs/b.png", browseTestGif)

	node := func(name string, typ model.NodeType, size int64) *model.Node {
		n, err := store.CreateNode(ctx, &model.Node{
			StorageID: st.ID, Name: name, Path: name,
			PathHash: mutTestPathHash(st.ID, name), Type: typ, Size: size,
		})
		require.NoError(t, err)
		return n
	}
	f.file = node("report.txt", model.NodeTypeFile, int64(len("shared bytes")))
	f.dir = node("docs", model.NodeTypeDirectory, 0)

	owner, err := store.CreateUser(ctx, "owner@example.com", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	f.owner = owner.ID

	f.svc = share.NewService(store)
	resolver := func(int64) (storage.Driver, error) { return f.drv, nil }
	f.h = handlers.NewShare(f.svc, store, resolver, "", sharezip.New(zipCacheDir(t)))

	handlers.SetNotifySink(f.sink)
	t.Cleanup(func() { handlers.SetNotifySink(nil) })
	return f
}

func (f *downloadedFixture) link(t *testing.T, n *model.Node, tell bool) *model.Share {
	t.Helper()
	sh, err := f.svc.Create(context.Background(), share.CreateOpts{NodeID: n.ID, CreatedBy: &f.owner, NotifyDownload: tell})
	require.NoError(t, err)
	return sh
}

// quiet: nothing more is told. Emission is off the request path, so it waits a
// moment for one that should not come.
func (f *downloadedFixture) quiet(t *testing.T, why string) {
	t.Helper()
	select {
	case e := <-f.sink.ch:
		t.Fatalf("%s: told %s (%s)", why, e.Event, e.Body)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestShareDownloaded_TheFirstDownloadIsToldOnce(t *testing.T) {
	f := newDownloadedFixture(t)
	sh := f.link(t, f.file, true)

	rec := browseGet(f.h, sh.Token, "?download=1")
	require.Equal(t, 200, rec.Code)
	require.Equal(t, "shared bytes", rec.Body.String())

	e := f.sink.wait(t)
	require.Equal(t, notify.EventShareDownloaded, e.Event)
	require.NotNil(t, e.UserID, "addressed, never a broadcast")
	require.Equal(t, f.owner, *e.UserID)
	require.Nil(t, e.Actor, "a public link has no name for its visitor")
	require.NotNil(t, e.Node)
	require.Equal(t, "report.txt", e.Node.Name)
	require.Equal(t, notify.TargetFile, e.Target.Kind)
	raw, err := json.Marshal(e)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "192.0.2.1", "httptest's visitor address is not in the notice")

	require.Equal(t, 200, browseGet(f.h, sh.Token, "").Code)
	f.quiet(t, "the second download")
}

func TestShareDownloaded_OffUnlessAskedFor(t *testing.T) {
	f := newDownloadedFixture(t)
	sh := f.link(t, f.file, false)
	require.Equal(t, 200, browseGet(f.h, sh.Token, "?download=1").Code)
	f.quiet(t, "a link nobody asked it of")
}

func TestShareDownloaded_APreviewIsNotADownload(t *testing.T) {
	f := newDownloadedFixture(t)
	sh := f.link(t, f.file, true)
	require.Equal(t, 200, browseGet(f.h, sh.Token, "?inline=1").Code)
	f.quiet(t, "?inline=1")
	require.Equal(t, 200, browseGet(f.h, sh.Token, "").Code)
	require.Equal(t, notify.EventShareDownloaded, f.sink.wait(t).Event, "the preview did not use the notice up")
}

func TestShareDownloaded_AFolderByItsZip(t *testing.T) {
	f := newDownloadedFixture(t)
	sh := f.link(t, f.dir, true)

	require.Equal(t, 200, browseGet(f.h, sh.Token, "").Code)
	require.Equal(t, 200, browseGet(f.h, sh.Token, "?zip=status").Code)
	f.quiet(t, "the folder's page and the status poll")

	require.Equal(t, 200, browseGet(f.h, sh.Token, "?zip=wait").Code)
	e := f.sink.wait(t)
	require.Equal(t, "docs", e.Node.Name)
	require.Equal(t, notify.TargetDir, e.Target.Kind)
	require.Equal(t, 200, browseGet(f.h, sh.Token, "?zip=wait").Code)
	f.quiet(t, "the second ZIP")
}

func TestShareDownloaded_AFileOutOfAFolder(t *testing.T) {
	f := newDownloadedFixture(t)
	sh := f.link(t, f.dir, true)

	// The gallery shows a picture inline, with no question about taking it.
	require.Equal(t, 200, browseGetFile(f.h, sh.Token, "b.png", "").Code)
	require.Equal(t, 200, browseGetFile(f.h, sh.Token, "b.png", "?thumb=1").Code)
	require.Equal(t, 200, browseGetFile(f.h, sh.Token, "a.txt", "?inline=1").Code)
	f.quiet(t, "looking")

	// The page's own link asks for the same picture with ?download=1.
	require.Equal(t, 200, browseGetFile(f.h, sh.Token, "b.png", "?download=1").Code)
	require.Equal(t, "docs", f.sink.wait(t).Node.Name, "the shared folder")
	require.Equal(t, 200, browseGetFile(f.h, sh.Token, "a.txt", "?download=1").Code)
	f.quiet(t, "the second file")
}

// readFails is a storage that lists but does not answer a read.
type readFails struct{ storage.Driver }

func (readFails) Read(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("storage is away")
}

func TestShareDownloaded_ADownloadThatNeverStartedLeavesTheNotice(t *testing.T) {
	f := newDownloadedFixture(t)
	sh := f.link(t, f.file, true)
	good := f.drv
	f.drv = readFails{good}
	require.NotEqual(t, 200, browseGet(f.h, sh.Token, "?download=1").Code)
	f.quiet(t, "a read that failed")
	f.drv = good
	require.Equal(t, 200, browseGet(f.h, sh.Token, "?download=1").Code)
	require.Equal(t, notify.EventShareDownloaded, f.sink.wait(t).Event)
}

func TestShareDownloaded_TwoAtOnceAreToldOnce(t *testing.T) {
	f := newDownloadedFixture(t)
	f.drv = slowDriver{Driver: f.drv, delay: 100 * time.Millisecond}
	sh := f.link(t, f.file, true)
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = browseGet(f.h, sh.Token, "?download=1").Code
		}()
	}
	wg.Wait()
	require.Equal(t, []int{200, 200, 200, 200}, codes)
	f.sink.wait(t)
	f.quiet(t, "the other downloads")
}

// Through the real notification service: the row is the creator's. Neither
// another member nor another tenant's administrator has it in their bell, nor
// does an administrator of the platform in their own, and nothing in it says where the visitor was.
func TestShareDownloaded_ReachesOnlyTheCreator(t *testing.T) {
	f := newDownloadedFixture(t)
	ctx := context.Background()
	member, err := f.store.CreateUser(ctx, "member@example.com", "x", model.RoleUser, "tr", "UTC")
	require.NoError(t, err)
	admin, err := f.store.CreateUser(ctx, "admin@example.com", "x", model.RoleAdmin, "en", "UTC")
	require.NoError(t, err)
	// Another tenant, with an administrator of its own.
	acme, err := f.store.CreateProvider(ctx, &model.Provider{Slug: "acme", Name: "Acme", Enabled: true})
	require.NoError(t, err)
	neighbour, err := f.store.CreateUser(ctx, "admin@acme.example", "x", model.RoleAdmin, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, f.store.SetUserProvider(ctx, neighbour.ID, acme.ID, ""))
	svc := notify.New(f.store, notify.Config{RetryBackoffs: []time.Duration{}})
	defer svc.Stop()
	handlers.SetNotifySink(svc)

	sh := f.link(t, f.file, true)
	require.Equal(t, 200, browseGet(f.h, sh.Token, "?download=1").Code)

	told := func(uid int64, bell notify.Bell) []*model.Notification {
		rows, _, err := svc.List(ctx, &uid, bell, false, 50, 0)
		require.NoError(t, err)
		var out []*model.Notification
		for _, n := range rows {
			if n.Event == string(notify.EventShareDownloaded) {
				out = append(out, n)
			}
		}
		return out
	}
	require.Eventually(t, func() bool { return len(told(f.owner, notify.MemberBell)) == 1 }, 5*time.Second, 20*time.Millisecond)
	raw, err := json.Marshal(told(f.owner, notify.MemberBell)[0])
	require.NoError(t, err)
	require.NotContains(t, string(raw), "192.0.2.1", "the visitor's address")
	require.Empty(t, told(member.ID, notify.MemberBell), "another member")
	require.Empty(t, told(admin.ID, notify.AdminBell), "an administrator's own bell")
	require.Empty(t, told(neighbour.ID, notify.TenantAdminBell), "another tenant's administrator")
}

// The agent doors take the same option, and leave it off unless it is named.
func TestShareDownloaded_TheAgentDoors(t *testing.T) {
	f := newDoorFix(t)
	f.put(t, f.Tok, "main://raporlar/ozet.txt", "x")
	const p = "main://raporlar/ozet.txt"

	code, out := f.rest(t, f.Tok, "POST", "/api/ai/share", map[string]any{"path": p, "notify_download": true})
	require.Equal(t, 200, code, "%v", out)
	require.Equal(t, true, out["notify_download"])
	code, out = f.rest(t, f.Tok, "POST", "/api/ai/share", map[string]any{"path": p})
	require.Equal(t, 200, code, "%v", out)
	require.Nil(t, out["notify_download"])

	tl := f.tool(t, f.Tok, "file_share", map[string]any{"path": p, "notify_download": true})
	require.False(t, tl.IsError, tl.Text)
	require.Contains(t, string(tl.Structured), `"notify_download":true`, "%s", tl.Raw)
}

// The option goes in with the link and comes back with it; a file request has
// no download to tell about.
func TestShareDownloaded_TheOptionOnTheLink(t *testing.T) {
	f := newDownloadedFixture(t)
	create := func(body map[string]any) map[string]any {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest("POST", "/api/files/share", bytes.NewReader(raw))
		req = req.WithContext(auth.WithUser(req.Context(), &model.User{ID: f.owner, Role: model.RoleUser, Enabled: true}))
		rec := httptest.NewRecorder()
		f.h.HandleCreate(rec, req)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var out struct {
			Share map[string]any `json:"share"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Share
	}
	require.Equal(t, true, create(map[string]any{"node_id": f.file.ID, "notify_download": true})["notify_download"])
	require.Equal(t, false, create(map[string]any{"node_id": f.file.ID})["notify_download"])
	require.Equal(t, false, create(map[string]any{"node_id": f.dir.ID, "kind": "drop", "notify_download": true})["notify_download"])
}
