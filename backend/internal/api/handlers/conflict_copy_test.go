package handlers_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Task #598: a mount kept two versions of a document, and the person who saved
// it first is told (handlers/conflict_copy.go).

type conflictFix struct {
	*lockFix
	got chan notify.Event
}

func newConflictFix(t *testing.T) *conflictFix {
	t.Helper()
	f := &conflictFix{lockFix: newLockFix(t, nil), got: make(chan notify.Event, 16)}
	listens(t, f.srv, f.got)
	return f
}

// listens has the file activity log and the bell run for srv.
func listens(t *testing.T, srv *httptest.Server, got chan notify.Event) {
	t.Helper()
	rec := activity.New(testutil.SQLDB(srv), "sqlite")
	restore := activity.SetDefault(rec)
	handlers.SetNotifySink(&capturingSink{got: got})
	t.Cleanup(func() {
		handlers.SetNotifySink(nil)
		rec.Close()
		restore()
	})
}

func (f *conflictFix) saves(t *testing.T, token, remote, content string) {
	t.Helper()
	tmp := filepath.Join(t.TempDir(), "body")
	require.NoError(t, os.WriteFile(tmp, []byte(content), 0o600))
	_, _, err := cliclient.New(cliclient.Conn{URL: f.srv.URL, Token: token}).Upload(context.Background(), tmp, remote)
	require.NoError(t, err)
}

func (f *conflictFix) tells(t *testing.T, token, remote, name, theirs string) int {
	t.Helper()
	code, _ := f.call(t, token, http.MethodPost, "/api/files/conflict-copy", map[string]any{"path": remote, "copy": name, "theirs": theirs})
	return code
}

// heard is who was told, with the event; nobody within a moment is 0.
func heard(t *testing.T, got chan notify.Event) (int64, notify.Event) {
	t.Helper()
	for {
		select {
		case e := <-got:
			if e.Meta["conflict_of"] == nil {
				continue // the upload's own event
			}
			require.NotNil(t, e.UserID)
			return *e.UserID, e
		case <-time.After(400 * time.Millisecond):
			return 0, notify.Event{}
		}
	}
}

func TestConflictCopy_TheFirstSaverIsTold(t *testing.T) {
	const mounts, syncs = "plan (conflict 2026-12-25 10.00).docx", "plan (server copy 2026-12-25 10-00) (2).docx"
	for _, c := range []struct{ copied, theirs, en, tr string }{
		{mounts, "name", "yours is still plan.docx, and the other one is " + mounts, "plan.docx hâlâ sizin sürümünüz"},
		{mounts, "copy", "plan.docx is the other version now, and yours is " + mounts, "plan.docx artık öteki sürüm"},
		{syncs, "copy", "plan.docx is the other version now, and yours is " + syncs, "plan.docx artık öteki sürüm"},
	} {
		t.Run(c.theirs+" "+c.copied, func(t *testing.T) {
			f := newConflictFix(t)
			name := c.copied
			f.saves(t, f.admin, "depo://iş/plan.docx", "an older version")
			f.saves(t, f.ada, "depo://iş/plan.docx", "ada's")
			f.saves(t, f.bora, "depo://iş/"+name, "ada's")
			require.Equal(t, http.StatusNoContent, f.tells(t, f.bora, "depo://iş/plan.docx", name, c.theirs))
			who, e := heard(t, f.got)
			require.Equal(t, f.adaID, who)
			require.Equal(t, "plan.docx was changed by two people", e.Meta["title_en"])
			require.Contains(t, e.Meta["body_en"], "Bora changed plan.docx too")
			require.Contains(t, e.Meta["body_en"], c.en)
			require.Contains(t, e.Meta["body_tr"], "Bora tarafından da değiştirildi")
			require.Contains(t, e.Meta["body_tr"], c.tr)
			require.Equal(t, "iş/"+name, e.Target.Path)
			require.True(t, e.NoWebhook)

			// Once for each copy.
			require.Equal(t, http.StatusNoContent, f.tells(t, f.bora, "depo://iş/plan.docx", name, c.theirs))
			who, _ = heard(t, f.got)
			require.Zero(t, who)

			// And of one document once a minute, however many copies there are.
			const next = "plan (conflict 2026-12-25 10.01).docx"
			f.saves(t, f.ada, "depo://iş/plan.docx", "ada's")
			f.saves(t, f.bora, "depo://iş/"+next, "ada's")
			require.Equal(t, http.StatusNoContent, f.tells(t, f.bora, "depo://iş/plan.docx", next, c.theirs))
			who, _ = heard(t, f.got)
			require.Zero(t, who)
		})
	}
}

// Nothing is told when it is nobody else's save, or when it is not known whose.
func TestConflictCopy_NobodyToTell(t *testing.T) {
	const name = "plan (conflict 2026-12-25 10.00).docx"
	for _, c := range []struct {
		what string
		do   func(t *testing.T, f *conflictFix)
	}{
		{"the same person at another computer", func(t *testing.T, f *conflictFix) { f.saves(t, f.bora, "depo://plan.docx", "one") }},
		{"changed on the disk since", func(t *testing.T, f *conflictFix) {
			f.saves(t, f.ada, "depo://plan.docx", "one")
			n, err := f.store.GetNodeByPath(context.Background(), f.st.ID, pathkey.Hash(f.st.ID, "/plan.docx"))
			require.NoError(t, err)
			require.NoError(t, f.store.UpdateNodeMeta(context.Background(), n.ID, 99, n.Mime, "", time.Now()))
		}},
		{"an account that is switched off", func(t *testing.T, f *conflictFix) {
			f.saves(t, f.ada, "depo://plan.docx", "one")
			require.NoError(t, f.store.SetUserEnabled(context.Background(), f.adaID, false))
		}},
		{"a document nobody here has saved", func(t *testing.T, f *conflictFix) { f.file(t, f.root, "plan.docx") }},
	} {
		t.Run(c.what, func(t *testing.T) {
			f := newConflictFix(t)
			c.do(t, f)
			f.saves(t, f.bora, "depo://"+name, "two")
			require.Equal(t, http.StatusNoContent, f.tells(t, f.bora, "depo://plan.docx", name, "name"))
			who, _ := heard(t, f.got)
			require.Zero(t, who)
		})
	}
}

// It is no way to write into somebody's bell.
func TestConflictCopy_Refusals(t *testing.T) {
	f := newConflictFix(t)
	const name = "plan (conflict 2026-12-25 10.00).docx"
	f.saves(t, f.ada, "depo://plan.docx", "ada")
	f.saves(t, f.bora, "depo://"+name, "bora")
	f.saves(t, f.bora, "depo://not.docx", "bora")
	for _, c := range []struct {
		what, token, path, name, theirs string
		want                            int
	}{
		{"nobody signed in", "", "depo://plan.docx", name, "name", http.StatusUnauthorized},
		{"somebody who may only look", f.veli, "depo://plan.docx", name, "name", http.StatusForbidden},
		{"somebody else's copy", f.admin, "depo://plan.docx", name, "name", http.StatusNotFound},
		{"a copy that is not there", f.bora, "depo://plan.docx", "plan (conflict 2026-12-25 11.00).docx", "name", http.StatusNotFound},
		{"a file of another name", f.bora, "depo://plan.docx", "not.docx", "name", http.StatusBadRequest},
		{"another document's copy", f.bora, "depo://not.docx", name, "name", http.StatusBadRequest},
		{"words of one's own", f.bora, "depo://plan.docx", "plan (conflict 2026-12-25 10.00) call me.docx", "name", http.StatusBadRequest},
		{"another folder", f.bora, "depo://plan.docx", "../" + name, "name", http.StatusBadRequest},
		{"neither of the two", f.bora, "depo://plan.docx", name, "both", http.StatusBadRequest},
		{"a storage that is not there", f.bora, "yok://plan.docx", name, "name", http.StatusBadRequest},
	} {
		require.Equal(t, c.want, f.tells(t, c.token, c.path, c.name, c.theirs), c.what)
	}
	who, _ := heard(t, f.got)
	require.Zero(t, who)
}

// Whoever has lost the folder since is not told what goes on in it, and
// whoever may not write there tells nobody.
func TestConflictCopy_WithoutAccess(t *testing.T) {
	f := newConflictFix(t)
	ctx := context.Background()
	st := f.storage(t, "gizli", t.TempDir(), true)
	grant := func(uid int64, level string) *model.FileGrant {
		g, err := f.store.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, UserID: uid, PathPrefix: "iş", IsDir: true, Level: level})
		require.NoError(t, err)
		return g
	}
	const name = "plan (conflict 2026-12-25 10.00).docx"
	hers := grant(f.adaID, model.GrantEditor)
	grant(f.boraID, model.GrantEditor)
	f.saves(t, f.ada, "gizli://iş/plan.docx", "ada")
	f.saves(t, f.bora, "gizli://iş/"+name, "bora")
	require.Equal(t, http.StatusNotFound, f.tells(t, f.veli, "gizli://iş/plan.docx", name, "name"))
	require.NoError(t, f.store.DeleteFileGrant(ctx, hers.ID))
	require.Equal(t, http.StatusNoContent, f.tells(t, f.bora, "gizli://iş/plan.docx", name, "name"))
	who, _ := heard(t, f.got)
	require.Zero(t, who)
}

// Another tenant's storage reads like one that does not exist.
func TestConflictCopy_AnotherTenant(t *testing.T) {
	srv, _, store := testutil.NewTestServerWith(t, func(c *config.Config) { c.MultiTenant = true },
		func(d *api.Deps) { d.StorageResolver = verbLocalResolver(d.Store) })
	member := func(slug string) string {
		id, _, _ := seedTenant(t, store, slug, "admin@"+slug+".test", false)
		seedStorageFor(t, store, id, slug+"-depo")
		return testutil.NewAPIToken(t, store, seedUserIn(t, store, id, "uye@"+slug+".test"), lockVerbs)
	}
	member("acme")
	globex := member("globex")
	for _, storage := range []string{"acme-depo", "yok-depo"} {
		code, m := lockCall(t, srv.URL, globex, http.MethodPost, "/api/files/conflict-copy", map[string]any{
			"path": storage + "://plan.docx", "copy": "plan (conflict 2026-12-25 10.00).docx", "theirs": "name"})
		require.Equal(t, http.StatusBadRequest, code)
		require.Equal(t, map[string]any{"error": "unknown adapter: " + storage}, m)
	}
}

// A sync that keeps hundreds of files twice does not fill somebody's bell.
func TestConflictCopy_OnePersonHearsOfAFewInAMinute(t *testing.T) {
	f := newConflictFix(t)
	told := 0
	for i := range 8 {
		doc, name := fmt.Sprintf("plan%d.docx", i), fmt.Sprintf("plan%d (server copy 2026-12-25 10-00).docx", i)
		f.saves(t, f.ada, "depo://"+doc, "ada's")
		f.saves(t, f.bora, "depo://"+name, "ada's")
		require.Equal(t, http.StatusNoContent, f.tells(t, f.bora, "depo://"+doc, name, "copy"))
		if who, _ := heard(t, f.got); who != 0 {
			require.Equal(t, f.adaID, who)
			told++
		}
	}
	require.Equal(t, 5, told)

	// Somebody else's bell is their own.
	const name = "x (server copy 2026-12-25 10-00).docx"
	f.saves(t, f.admin, "depo://x.docx", "one")
	f.saves(t, f.bora, "depo://"+name, "one")
	require.Equal(t, http.StatusNoContent, f.tells(t, f.bora, "depo://x.docx", name, "copy"))
	who, _ := heard(t, f.got)
	require.NotZero(t, who)
	require.NotEqual(t, f.adaID, who)
}
