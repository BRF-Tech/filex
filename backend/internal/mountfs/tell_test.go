package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/mountfs/e2etest"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// Task #598: when a mount keeps two versions, the person who saved first hears
// of it from the server, and hears which of the two files is theirs.

// bell is the server's notifications.
type bell struct {
	notify.Service
	got chan notify.Event
}

func (b *bell) Send(_ context.Context, e notify.Event) (int64, error) {
	b.got <- e
	return 1, nil
}

// told waits for the notice about a second version; nil when none comes.
func (b *bell) told(wait time.Duration) *notify.Event {
	for end := time.After(wait); ; {
		select {
		case e := <-b.got:
			if e.Meta["conflict_of"] != nil {
				return &e
			}
		case <-end:
			return nil
		}
	}
}

// somebody is one more person, who saves through the API.
func (r *rig) somebody(name string) (id int64, save func(doc, content string)) {
	r.t.Helper()
	u, err := r.store.CreateUser(context.Background(), name+"@test.local", "x", model.RoleUser, "en", "UTC")
	if err != nil {
		r.t.Fatal(err)
	}
	c := cliclient.New(cliclient.Conn{URL: r.url, Token: testutil.NewAPIToken(r.t, r.store, u.ID, "read,write,delete")})
	c.ResumeDir = r.t.TempDir()
	var in cliclient.Server = c
	if r.e2e != nil {
		in = r.e2e.View(r.t, c, r.t.TempDir())
	}
	return u.ID, func(doc, content string) {
		r.t.Helper()
		tmp := filepath.Join(r.t.TempDir(), "body")
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			r.t.Fatal(err)
		}
		to, err := cliclient.ParseRemotePath("docs://" + doc)
		if err != nil {
			r.t.Fatal(err)
		}
		if _, err := in.UploadTo(context.Background(), tmp, to.Dir(), to.Base(), ""); err != nil {
			r.t.Fatalf("%s saves %s: %v", name, doc, err)
		}
	}
}

// rings has the server keep its file activity log and send to the bell.
func (r *rig) rings() *bell {
	rec := activity.New(r.sql, "sqlite")
	restore := activity.SetDefault(rec)
	b := &bell{got: make(chan notify.Event, 64)}
	handlers.SetNotifySink(b)
	r.t.Cleanup(func() {
		handlers.SetNotifySink(nil)
		rec.Close()
		restore()
	})
	return b
}

func TestTell_TheOtherPersonHearsWhichFileIsTheirs(t *testing.T) {
	if e2etest.HidesNames() {
		t.Skip("the server knows a second file by its name, which it cannot read")
	}
	for _, c := range []struct {
		name  string
		save  func(t *testing.T, r *rig, meanwhile func())
		yours string
	}{
		{"written into the document", func(t *testing.T, r *rig, meanwhile func()) {
			h := open(t, r.fs(nil), "plan.docx", os.O_RDWR)
			write(t, h, "MINE", 0)
			meanwhile()
			_ = h.Close(bg)
		}, "yours is still plan.docx"},
		{"put in its place", func(t *testing.T, r *rig, meanwhile func()) {
			w := runs(t, r.fs(nil), word)
			w.looks("plan.docx")
			meanwhile()
			w.saves("plan.docx", v3)
		}, "plan.docx is the other version now"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			b := r.rings()
			ada, adaSaves := r.somebody("ada")
			r.save("plan.docx", v1)
			later()
			c.save(t, r, func() { later(); adaSaves("plan.docx", v2) })
			e := b.told(5 * time.Second)
			if e == nil {
				t.Fatal("nobody was told")
			}
			if e.UserID == nil || *e.UserID != ada {
				t.Errorf("told: %v, want %d", e.UserID, ada)
			}
			if s, _ := e.Meta["body_en"].(string); !strings.Contains(s, c.yours) || !strings.Contains(s, beside(t, r, "plan.docx")) {
				t.Errorf("the words: %q", s)
			}
			if e := b.told(300 * time.Millisecond); e != nil {
				t.Errorf("told twice: %v", e.Meta)
			}
		})
	}
}

// One person at two computers has been told at the second one.
func TestTell_NotOneself(t *testing.T) {
	r := newRig(t)
	b := r.rings()
	r.save("plan.docx", v1)
	w := runs(t, r.fs(nil), word)
	w.looks("plan.docx")
	later()
	r.save("plan.docx", v2)
	w.saves("plan.docx", v3)
	r.kept("plan.docx", v3, v2)
	if e := b.told(500 * time.Millisecond); e != nil {
		t.Errorf("told: %v", e.Meta)
	}
}
