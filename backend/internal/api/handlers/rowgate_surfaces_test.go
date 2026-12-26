package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/drafts"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/testutil/gatetest"
	"github.com/brf-tech/filex/backend/internal/trash"
	"github.com/brf-tech/filex/backend/internal/writehook"
)

// The row gate on the explorer's and the agent's own write paths (issue
// #201, after #192).
//
// A move, a delete into the trash and a restore from it change the storage
// first and the catalogue after. Between the two a storage scan judges a row
// whose bytes have already gone: it confirms it gone by a Stat of its old path
// and drops it, or catalogues the bytes at their new place as a NEW file. The
// queue and the explorer's rename and move have held the storage's row gate
// (internal/rowgate) since 0.54; the agent's move and delete, the explorer's
// delete, the drafts area's save and the trash's restore did their two steps
// bare. Each test below stops its verb right after the bytes changed
// (gatetest.Driver) and asks for the gate the way a scan does
// (gatetest.HeldHalfWay). The gate is process-wide: no t.Parallel here.

// gateRig is the mutate fixture with its driver caught half way.
type gateRig struct {
	*renameRig
	drv *gatetest.Driver
	// served is what the rig's resolver hands out for its storage: drv
	// itself, or drv's view of a storage with no trash (withoutTrash).
	served storage.Driver
}

func newGateRig(t *testing.T) *gateRig {
	t.Helper()
	_, store, base, st, root := newMutateFixture(t)
	drv := gatetest.Wrap(base)
	drv.Arm(false)
	t.Cleanup(drv.Finish)
	g := &gateRig{drv: drv, served: drv}
	g.renameRig = &renameRig{mh: handlers.NewManager(store, g.resolve), store: store, st: st, root: root}
	return g
}

func (g *gateRig) resolve(id int64) (storage.Driver, error) {
	if id != g.st.ID {
		return nil, fmt.Errorf("unknown storage %d", id)
	}
	return g.served, nil
}

// withoutTrash puts the rig's storage on a driver with no Move and no Copy
// (gatetest's NoTrash view): a delete there cannot be kept and is for good.
// Its Delete still stops half way, on g.drv.
func (g *gateRig) withoutTrash() { g.served = g.drv.NoTrash() }

// draftOf seeds a draft of doc.txt, meant for Docs, for a new account: its
// file in the account's drafts area, the rows a sync would have made for it,
// and the draft's record. It answers the file's row, the draft's key and a
// request context carrying the account and the key as the router would.
func (g *gateRig) draftOf(t *testing.T) (*model.Node, string, context.Context) {
	t.Helper()
	ctx := context.Background()
	u, err := g.store.CreateUser(ctx, "drafts@gate.test", "x", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	key := drafts.NewKey()
	dir := syspath.DraftDir(u.ID, key)
	g.dir(t, syspath.Drafts)
	g.dir(t, syspath.Drafts+"/"+strconv.FormatInt(u.ID, 10))
	g.dir(t, dir)
	doc := g.file(t, dir+"/doc.txt", "draft")
	g.dir(t, "Docs")
	_, err = g.store.CreateDraft(ctx, &model.Draft{
		Key: key, UserID: u.ID, StorageID: g.st.ID, NodeID: doc.ID,
		TargetDir: "Docs", TargetName: "doc.txt", DocType: "txt",
	})
	require.NoError(t, err)

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("key", key)
	return doc, key, context.WithValue(auth.WithUser(ctx, u), chi.RouteCtxKey, rctx)
}

func (g *gateRig) rowAt(p string) *model.Node {
	n, err := g.store.GetNodeByPath(context.Background(), g.st.ID, pathkey.Hash(g.st.ID, p))
	if err != nil {
		return nil
	}
	return n
}

// inTrash reports whether row id is a trash entry now.
func (g *gateRig) inTrash(id int64) bool {
	n, err := g.store.GetNode(context.Background(), id)
	return err == nil && n != nil && n.DeletedAt != nil
}

// gateServe runs one request in the background - it stops half way, so the
// test goroutine is free to ask for the gate - and hands its answer back.
func gateServe(t *testing.T, ctx context.Context, handle func(http.ResponseWriter, *http.Request), target string, body any) <-chan *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(raw)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		handle(rec, req)
		done <- rec
	}()
	return done
}

func gateAnswer(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-done:
		return rec
	case <-time.After(10 * time.Second):
		t.Fatal("the request never answered")
		return nil
	}
}

// The agent's move (POST /api/ai/move, MCP file_move) of a folder holds the
// gate until the folder's rows have followed its bytes: a scan half way would
// see the folder at its new name with its rows still at the old one.
//
// Break: take rowgate.Change out of aiOps.Move - the scan's judgement gets the
// gate while Leo/a.txt has no row yet.
func TestRowGate_AIMoveHoldsTheGateUntilTheRowsFollow(t *testing.T) {
	g := newGateRig(t)
	g.dir(t, "Leon")
	g.file(t, "Leon/a.txt", "a")

	g.drv.Arm(true)
	done := gateServe(t, context.Background(), handlers.NewAI(g.store, g.resolve, nil, "").Move,
		"/api/ai/move", map[string]any{"src": "main://Leon", "dst": "main://Leo"})
	gatetest.HeldHalfWay(t, g.st.ID, g.drv, func() bool { return g.rowAt("/Leo/a.txt") != nil })

	rec := gateAnswer(t, done)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The agent's delete (POST /api/ai/delete, MCP file_delete) holds the gate
// until the row is in the trash: a scan half way would confirm the live row
// gone and drop it, and the trash entry with it.
//
// Break: take rowgate.Move out of aiOps.Delete.
func TestRowGate_AIDeleteHoldsTheGateUntilTheRowIsInTheTrash(t *testing.T) {
	g := newGateRig(t)
	a := g.file(t, "a.txt", "a")

	g.drv.Arm(true)
	done := gateServe(t, context.Background(), handlers.NewAI(g.store, g.resolve, nil, "").Delete,
		"/api/ai/delete", map[string]any{"path": "main://a.txt"})
	gatetest.HeldHalfWay(t, g.st.ID, g.drv, func() bool { return g.inTrash(a.ID) })

	rec := gateAnswer(t, done)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// The explorer's delete (?action=delete, vfDelete) holds the gate per item
// until the row is in the trash.
//
// Break: take rowgate.Move out of Manager.deleteItem.
func TestRowGate_ExplorerDeleteHoldsTheGateUntilTheRowIsInTheTrash(t *testing.T) {
	g := newGateRig(t)
	a := g.file(t, "a.txt", "a")

	g.drv.Arm(true)
	done := gateServe(t, context.Background(), g.mh.Mutate, "/api/files/manager?action=delete",
		map[string]any{"path": "main://", "items": []map[string]string{{"path": "main://a.txt"}}})
	gatetest.HeldHalfWay(t, g.st.ID, g.drv, func() bool { return g.inTrash(a.ID) })

	rec := gateAnswer(t, done)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Saving a draft (POST /api/files/drafts/{key}/save) moves its file out of the
// drafts area and holds the gate until the draft's own row has followed: a
// scan half way would catalogue the document at its place as a NEW file, and
// the draft's row - its id, the one an open editor saves by - would have to
// push that one out to land.
//
// Break: take rowgate.Change out of Manager.SaveDraft.
func TestRowGate_DraftSaveHoldsTheGateUntilTheDraftsRowFollows(t *testing.T) {
	g := newGateRig(t)
	doc, key, reqCtx := g.draftOf(t)

	g.drv.Arm(true)
	done := gateServe(t, reqCtx, g.mh.SaveDraft, "/api/files/drafts/"+key+"/save", map[string]any{})
	gatetest.HeldHalfWay(t, g.st.ID, g.drv, func() bool {
		n := g.rowAt("/Docs/doc.txt")
		return n != nil && n.ID == doc.ID
	})

	rec := gateAnswer(t, done)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A restore from the trash answered at once (POST /api/files/manager/restore
// without queued=1) holds the gate until the row is live again, as a queued
// one does (ops.runRestore): a scan half way would find the bytes back at
// their path with no live row and catalogue them as a NEW file.
//
// Break: take rowgate.Move out of Trash.restoreGated.
func TestRowGate_TrashRestoreHoldsTheGateUntilTheRowIsLive(t *testing.T) {
	g := newGateRig(t)
	a := g.file(t, "a.txt", "a")
	rec := callMutate(t, g.mh, "delete", map[string]any{
		"path": "main://", "items": []map[string]string{{"path": "main://a.txt"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.True(t, g.inTrash(a.ID), "the file did not go to the trash")

	th := handlers.NewTrash(trash.New(g.store, g.resolve, nil), g.store)
	g.drv.Arm(true)
	done := gateServe(t, context.Background(), th.Restore, "/api/files/manager/restore",
		map[string]any{"node_id": a.ID})
	gatetest.HeldHalfWay(t, g.st.ID, g.drv, func() bool {
		n, err := g.store.GetNode(context.Background(), a.ID)
		return err == nil && n != nil && n.DeletedAt == nil
	})

	rec = gateAnswer(t, done)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// Every change of a name in a request waits for everybody else's change of the
// same name, and what puts something there for a file being written there
// (writehook.Names, Onto): two of them that asked at once both found it free,
// and the second one's bytes replaced the first one's.
//
// Break: take the turn out of any of them - it goes through while the name is
// somebody else's.
func TestNameTurn_EveryRequestThatChangesAName(t *testing.T) {
	bg := context.Background()
	item := func(rel string) []map[string]string { return []map[string]string{{"path": "main://" + rel}} }
	manager := func(action string, body map[string]any) func(*testing.T, *gateRig) *httptest.ResponseRecorder {
		body["path"] = "main://"
		if action == "move" {
			body["path"] = "main://Docs"
		}
		return func(t *testing.T, g *gateRig) *httptest.ResponseRecorder {
			return gateAnswer(t, gateServe(t, bg, g.mh.Mutate, "/api/files/manager?action="+action, body))
		}
	}
	rename := manager("rename", map[string]any{"item": "main://a.txt", "name": "b.txt"})
	move := manager("move", map[string]any{"items": item("a.txt")})
	aiMove := func(t *testing.T, g *gateRig) *httptest.ResponseRecorder {
		return gateAnswer(t, gateServe(t, bg, handlers.NewAI(g.store, g.resolve, nil, "").Move,
			"/api/ai/move", map[string]any{"src": "main://a.txt", "dst": "main://b.txt"}))
	}
	for _, c := range []struct {
		name, rel string
		// writer: what the change puts at rel waits for a file being written there.
		writer bool
		change func(*testing.T, *gateRig) *httptest.ResponseRecorder
	}{
		{"a rename, its new name", "b.txt", true, rename},
		{"a rename, its old name", "a.txt", false, rename},
		{"a move, where it goes", "Docs/a.txt", true, move},
		{"a move, what it takes away", "a.txt", false, move},
		{"a delete", "a.txt", false, manager("delete", map[string]any{"items": item("a.txt")})},
		{"a new document", "yeni.txt", true, manager("newfile", map[string]any{"name": "yeni", "type": "txt"})},
		{"the agent's move, where it goes", "b.txt", true, aiMove},
		{"the agent's move, what it takes away", "a.txt", false, aiMove},
		{"the agent's delete", "a.txt", false, func(t *testing.T, g *gateRig) *httptest.ResponseRecorder {
			return gateAnswer(t, gateServe(t, bg, handlers.NewAI(g.store, g.resolve, nil, "").Delete,
				"/api/ai/delete", map[string]any{"path": "main://a.txt"}))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := func(wait func(*testing.T, int64, string, func())) {
				g := newGateRig(t)
				g.dir(t, "Docs")
				g.file(t, "a.txt", "a")
				var rec *httptest.ResponseRecorder
				wait(t, g.st.ID, c.rel, func() { rec = c.change(t, g) })
				require.NotNil(t, rec)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			}
			run(gatetest.WaitsForName)
			if c.writer {
				run(gatetest.WaitsForWriter)
			}
		})
	}
	t.Run("a draft's save", func(t *testing.T) {
		g := newGateRig(t)
		_, key, reqCtx := g.draftOf(t)
		var rec *httptest.ResponseRecorder
		gatetest.WaitsForName(t, g.st.ID, "Docs/doc.txt", func() {
			rec = gateAnswer(t, gateServe(t, reqCtx, g.mh.SaveDraft, "/api/files/drafts/"+key+"/save", map[string]any{}))
		})
		require.NotNil(t, rec)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})
	t.Run("a restore", func(t *testing.T) {
		g := newGateRig(t)
		a := g.file(t, "a.txt", "a")
		rec := callMutate(t, g.mh, "delete", map[string]any{"path": "main://", "items": item("a.txt")})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		th := handlers.NewTrash(trash.New(g.store, g.resolve, nil), g.store)
		gatetest.WaitsForName(t, g.st.ID, "a.txt", func() {
			rec = gateAnswer(t, gateServe(t, bg, th.Restore, "/api/files/manager/restore", map[string]any{"node_id": a.ID}))
		})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.False(t, g.inTrash(a.ID))
	})
	t.Run("an app's output", func(t *testing.T) {
		g := newGateRig(t)
		apps := handlers.NewAppPlugins(nil, g.store, nil, nil, g.resolve, nil, nil)
		var rel string
		var err error
		gatetest.WaitsForName(t, g.st.ID, "cikti.pdf", func() {
			rel, err = apps.CommitSibling(bg, g.st.ID, "", "cikti.pdf", strings.NewReader("x"), 1, nil)
		})
		require.NoError(t, err)
		require.Equal(t, "cikti.pdf", rel)
	})
}

// Whoever waited asks again, and does not replace what took the name.
func TestNameTurn_TheNameIsTakenMeanwhile(t *testing.T) {
	bg := context.Background()
	for _, c := range []struct {
		name, rel string
		code      int
		action    string
		body      map[string]any
	}{
		{"a rename is refused", "b.txt", http.StatusConflict, "rename", map[string]any{"path": "main://", "item": "main://a.txt", "name": "b.txt"}},
		{"a new document is refused", "yeni.txt", http.StatusConflict, "newfile", map[string]any{"path": "main://", "name": "yeni", "type": "txt"}},
		{"a move steps aside", "Docs/a.txt", http.StatusOK, "move", map[string]any{"path": "main://Docs", "items": []map[string]string{{"path": "main://a.txt"}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newGateRig(t)
			g.dir(t, "Docs")
			g.file(t, "a.txt", "mine")
			held, err := writehook.Onto(bg, time.Second, g.st.ID, c.rel)
			require.NoError(t, err)
			defer held()
			done := gateServe(t, bg, g.mh.Mutate, "/api/files/manager?action="+c.action, c.body)
			time.Sleep(300 * time.Millisecond) // it has asked, and found the name free
			g.file(t, c.rel, "theirs")
			held()
			rec := gateAnswer(t, done)
			require.Equal(t, c.code, rec.Code, rec.Body.String())
			require.Equal(t, "theirs", g.read(t, c.rel))
			if c.action == "move" {
				require.Equal(t, "mine", g.read(t, "Docs/a-copy.txt"))
			} else {
				require.Equal(t, "mine", g.read(t, "a.txt"))
			}
		})
	}
}

// A name that is never let go is answered, not waited for without end: 503,
// and the same request goes through later.
func TestNameTurn_BusyIsAnswered(t *testing.T) {
	was := writehook.NameWait
	writehook.NameWait = 50 * time.Millisecond
	t.Cleanup(func() { writehook.NameWait = was })
	g := newGateRig(t)
	g.file(t, "a.txt", "a")
	held, err := writehook.Names(context.Background(), time.Second, g.st.ID, "a.txt")
	require.NoError(t, err)
	defer held()
	rec := g.rename(t, "a.txt", "b.txt")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	require.Equal(t, "a", g.read(t, "a.txt"))
	held()
	rec = g.rename(t, "a.txt", "b.txt")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// A restore whose place somebody else is changing is told to try again, and the
// entry stays in the trash.
func TestNameTurn_ABusyRestoreIsAnswered(t *testing.T) {
	was := writehook.NameWait
	writehook.NameWait = 50 * time.Millisecond
	t.Cleanup(func() { writehook.NameWait = was })
	g := newGateRig(t)
	a := g.file(t, "a.txt", "a")
	rec := callMutate(t, g.mh, "delete", map[string]any{
		"path": "main://", "items": []map[string]string{{"path": "main://a.txt"}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	th := handlers.NewTrash(trash.New(g.store, g.resolve, nil), g.store)
	restore := func() *httptest.ResponseRecorder {
		return gateAnswer(t, gateServe(t, context.Background(), th.Restore, "/api/files/manager/restore",
			map[string]any{"node_id": a.ID}))
	}
	held, err := writehook.Names(context.Background(), time.Second, g.st.ID, "a.txt")
	require.NoError(t, err)
	defer held()
	rec = restore()
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	require.True(t, g.inTrash(a.ID), "the refused restore took the entry out of the trash")
	held()
	rec = restore()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "a", g.read(t, "a.txt"))
}

// A move passes over a name that stays somebody else's, and answers: it used to
// choose that name again under the gate and go round.
func TestNameTurn_AMovePassesOverANameThatStaysHeld(t *testing.T) {
	was := ops.PickWait
	ops.PickWait = 50 * time.Millisecond
	t.Cleanup(func() { ops.PickWait = was })
	g := newGateRig(t)
	g.dir(t, "Docs")
	g.file(t, "a.txt", "mine")
	held, err := writehook.Onto(context.Background(), time.Second, g.st.ID, "Docs/a.txt")
	require.NoError(t, err)
	defer held()
	rec := gateAnswer(t, gateServe(t, context.Background(), g.mh.Mutate, "/api/files/manager?action=move",
		map[string]any{"path": "main://Docs", "items": []map[string]string{{"path": "main://a.txt"}}}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "mine", g.read(t, "Docs/a-copy.txt"))
}
