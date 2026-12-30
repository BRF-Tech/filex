package coedit

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/filelock"
)

// Texts, moved files, the document lock and a folder's new key (#630).

func textReq(doc string) OpenRequest {
	q := docReq(doc)
	q.App, q.Build = TextApp, "text-1"
	return q
}

func startedText(t *testing.T, r *Relay, doc string, who Identity) Hello {
	t.Helper()
	h, err := r.Open(ctx, textReq(doc), who)
	if err != nil || !h.Created {
		t.Fatalf("start: %+v %v", h, err)
	}
	if _, err := r.PutBlob(ctx, h.SID, h.Me.Client, BaseBlob, bytes.NewReader([]byte("base"))); err != nil {
		t.Fatal(err)
	}
	return h
}

func write(t *testing.T, r *Relay, h Hello, ctr uint64) uint64 {
	t.Helper()
	seq, err := r.Append(ctx, h.SID, h.Me.Client, AppendRequest{Kind: KindText, Base: head(t, r, h.SID), Ctr: ctr, CT: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

func TestText_TwoWritersOnOneBaseAndOnlyOneLands(t *testing.T) {
	g := newRig(t)
	p1, p2 := g.relay(), g.relay()
	a := startedText(t, p1, "a.md", person(7, true))
	b, err := p2.Open(ctx, textReq("a.md"), person(8, true))
	if err != nil {
		t.Fatal(err)
	}
	base := head(t, p1, a.SID)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, w := range []struct {
		r *Relay
		c string
	}{{p1, a.Me.Client}, {p2, b.Me.Client}} {
		wg.Go(func() {
			_, errs[i] = w.r.Append(ctx, a.SID, w.c, AppendRequest{Kind: KindText, Base: base, Ctr: 1, CT: []byte("x")})
		})
	}
	wg.Wait()
	won, lost := 0, 0
	for _, err := range errs {
		var c *ConflictError
		switch {
		case err == nil:
			won++
		case errors.As(err, &c) && c.Head == base+1:
			lost++
		default:
			t.Fatalf("neither landed nor sent back: %v", err)
		}
	}
	if won != 1 || lost != 1 {
		t.Fatalf("%d landed, %d sent back", won, lost)
	}
	if s, _ := p1.Session(ctx, a.SID); uint64(s.ChangesHead) != base+1 || !Unsaved(s) {
		t.Fatalf("a text change is a change to save: %+v", s)
	}
}

func TestText_ItsKindIsItsOwn(t *testing.T) {
	g := newRig(t)
	r := g.relay()
	a := startedText(t, r, "a.md", person(7, true))
	for _, k := range []Kind{KindChanges, KindLock, KindRelease} {
		if _, err := r.Append(ctx, a.SID, a.Me.Client, AppendRequest{Kind: k, Base: 1, Ctr: 1, CT: []byte("x")}); !errors.Is(err, ErrKind) {
			t.Fatalf("%s in a text: %v", k, err)
		}
	}
	o := started(t, r, "d.docx", person(7, true))
	if _, err := r.Append(ctx, o.SID, o.Me.Client, AppendRequest{Kind: KindText, Base: 1, Ctr: 1, CT: []byte("x")}); !errors.Is(err, ErrKind) {
		t.Fatalf("a text change in an app's session: %v", err)
	}
	if _, err := r.Open(ctx, docReq("a.md"), person(8, true)); !errors.Is(err, ErrBuild) {
		t.Fatalf("an app in a text's session: %v", err)
	}
}

func TestMoved_TheSessionGoesWithItsFile(t *testing.T) {
	g := newRig(t)
	r := g.relay()
	a := startedText(t, r, "docs/a.md", person(7, true))
	other := startedText(t, r, "docsx/a.md", person(7, true))
	write(t, r, a, 1)
	resign := func(_ context.Context, _, _, sig string) string { return sig + "+" }
	if err := r.Moved(ctx, Move{FromStorage: 3, From: "/docs", ToStorage: 3, To: "/old/docs", Resign: resign}); err != nil {
		t.Fatal(err)
	}
	q := textReq("old/docs/a.md")
	q.FileSig = "100:1+"
	b, err := r.Open(ctx, q, person(8, true))
	if err != nil {
		t.Fatal(err)
	}
	if b.SID != a.SID || b.Doc != DocKey(3, "docs/a.md") || b.Doc != a.Doc {
		t.Fatalf("the same session, by the key it began under: %+v / %+v", a, b)
	}
	if s, _ := r.Session(ctx, other.SID); s.Path != "docsx/a.md" {
		t.Fatalf("a folder whose name only begins the same: %+v", s)
	}
	c, err := r.Open(ctx, textReq("docs/a.md"), person(9, true))
	if err != nil || c.SID == a.SID || !c.Created {
		t.Fatalf("a new file under the old name: %+v %v", c, err)
	}
	// To another storage, and over a file that has a session of its own.
	d := startedText(t, r, "gone.md", person(9, true))
	if err := r.Moved(ctx, Move{FromStorage: 3, From: "old/docs/a.md", ToStorage: 3, To: "gone.md"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.Session(ctx, d.SID); s == nil || atHome(s) || s.Members != 1 {
		t.Fatalf("what stood there keeps its members, off its name: %+v", s)
	}
	if err := r.Moved(ctx, Move{FromStorage: 3, From: "gone.md", ToStorage: 4, To: "x/gone.md"}); err != nil {
		t.Fatal(err)
	}
	got, err := r.Status(ctx, 4, "x/gone.md")
	if err != nil || got == nil || got.Session.SID != a.SID || len(got.Members) != 2 {
		t.Fatalf("on the other storage: %+v %v", got, err)
	}
}

func TestMoved_WhereItsSavesGoComesAlong(t *testing.T) {
	g := newRig(t)
	r := g.relay()
	a := started(t, r, "docs/a.doc", person(7, true))
	if _, err := r.SavedTo(ctx, a.SID, a.Me.Client, 1, "7:7", "docs/a.docx"); err != nil {
		t.Fatal(err)
	}
	if err := r.Moved(ctx, Move{FromStorage: 3, From: "docs", ToStorage: 3, To: "new"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.Session(ctx, a.SID); s.Path != "new/a.doc" || s.SavedTo != "new/a.docx" || s.SavedBy != "user 7" || s.SavedMs == 0 {
		t.Fatalf("both: %+v", s)
	}
	if err := r.Moved(ctx, Move{FromStorage: 3, From: "new/a.docx", ToStorage: 4, To: "a.docx"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.Session(ctx, a.SID); s.Path != "new/a.doc" || s.StorageID != 3 || s.SavedTo != "" || s.SavedSig != "" {
		t.Fatalf("the file beside it left the storage: %+v", s)
	}
}

func lockOn(t *testing.T, l *filelock.Service, rel string) (string, string) {
	t.Helper()
	got, err := l.On(ctx, time.Now(), filelock.At(3, rel))
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		return "", ""
	}
	return got.Client, got.HolderName
}

func TestLock_ASessionWithAWriterHasTheFile(t *testing.T) {
	g := newRig(t)
	r := g.relay()
	locks := filelock.New(g.store)
	r.AttachLocks(locks)
	a := startedText(t, r, "a.md", person(7, true))
	b, err := r.Open(ctx, textReq("a.md"), person(8, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Open(ctx, textReq("a.md"), person(9, false)); err != nil {
		t.Fatal(err)
	}
	expect := func(rel, client, name string) {
		t.Helper()
		if c, n := lockOn(t, locks, rel); c != client || n != name {
			t.Fatalf("%s: %q %q, want %q %q", rel, c, n, client, name)
		}
	}
	expect("a.md", filelock.ClientCoEdit, "user 7")
	mount := filelock.Want{Place: filelock.At(3, "a.md"), For: filelock.Lease, Holder: filelock.Holder{UserID: 5, Name: "Word", Client: filelock.ClientMount}}
	if _, _, err := locks.Take(ctx, time.Now(), mount); !errors.Is(err, filelock.ErrLocked) {
		t.Fatalf("a mounted drive took the file from under the session: %v", err)
	}
	if err := r.Moved(ctx, Move{FromStorage: 3, From: "a.md", ToStorage: 3, To: "b.md"}); err != nil {
		t.Fatal(err)
	}
	expect("a.md", "", "")
	expect("b.md", filelock.ClientCoEdit, "user 7")
	if err := r.Leave(ctx, a.SID, a.Me.Client, "left"); err != nil {
		t.Fatal(err)
	}
	expect("b.md", filelock.ClientCoEdit, "user 8")
	if err := r.Leave(ctx, a.SID, b.Me.Client, "left"); err != nil {
		t.Fatal(err)
	}
	expect("b.md", "", "")
}

func TestLock_AnotherProgramsLockStaysItsOwn(t *testing.T) {
	g := newRig(t)
	r := g.relay()
	locks := filelock.New(g.store)
	r.AttachLocks(locks)
	_, _, err := locks.Take(ctx, time.Now(), filelock.Want{Place: filelock.At(3, "a.md"), For: filelock.Lease, Holder: filelock.Holder{UserID: 5, Name: "Word", Client: filelock.ClientMount}})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.LockedBy(ctx, 3, "a.md"); got == nil || got.HolderName != "Word" {
		t.Fatalf("who has it: %+v", got)
	}
	a := startedText(t, r, "a.md", person(7, true))
	if a.LockedBy == nil || a.LockedBy.HolderName != "Word" {
		t.Fatalf("the join says who has it: %+v", a.LockedBy)
	}
	l, err := locks.On(ctx, time.Now(), filelock.At(3, "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := locks.Release(ctx, l); err != nil {
		t.Fatal(err)
	}
	if got := r.HoldLock(ctx, a.SID); got != nil {
		t.Fatalf("still: %+v", got)
	}
	if c, _ := lockOn(t, locks, "a.md"); c != filelock.ClientCoEdit {
		t.Fatalf("the session takes the file over: %q", c)
	}
}

func folderSession(t *testing.T, r *Relay, doc, sealed string, unsaved bool) Hello {
	t.Helper()
	q := textReq(doc)
	q.KeyMode = KeyFolder
	h, err := r.Open(ctx, q, person(7, true))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.SetKey(ctx, h.SID, h.Me.Client, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := r.PutBlob(ctx, h.SID, h.Me.Client, BaseBlob, bytes.NewReader([]byte("base"))); err != nil {
		t.Fatal(err)
	}
	if unsaved {
		write(t, r, h, 1)
	}
	return h
}

func TestRekey_TheFolderKeyChangesUnderOpenSessions(t *testing.T) {
	g := newRig(t)
	r := g.relay()
	kept := folderSession(t, r, "kasa/a.md", "old", true)
	clean := folderSession(t, r, "kasa/b.md", "old", false)
	w := r.Watch(kept.SID, kept.Me.Client)
	defer w.Close()
	until := g.clock.now().Add(RekeyAsk)
	if err := r.AskToSave(ctx, kept.SID, until); err != nil {
		t.Fatal(err)
	}
	if got := <-w.Rekey; got != until.UnixMilli() {
		t.Fatalf("asked to save until %d", got)
	}
	q := textReq("kasa/a.md")
	q.KeyMode = KeyFolder
	if _, err := r.Open(ctx, q, person(8, true)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a join while the members save: %v", err)
	}
	if err := r.Reseal(ctx, kept.SID, Reseal{Was: "old", Sealed: "new"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("a reseal under a member: %v", err)
	}
	left, err := r.CloseForRekey(ctx, kept.SID)
	if err != nil || left == nil {
		t.Fatalf("unsaved work stays: %+v %v", left, err)
	}
	if why := <-w.Ended; why != "rekeyed" {
		t.Fatalf("the member is told %q", why)
	}
	// Everything saved: kept all the same, for whoever has no connection now.
	if left, err := r.CloseForRekey(ctx, clean.SID); err != nil || left == nil || left.Members != 0 {
		t.Fatalf("a session with everything saved: %+v %v", left, err)
	}
	if err := r.Reseal(ctx, clean.SID, Reseal{Was: "old", Sealed: "new"}); err != nil {
		t.Fatal(err)
	}
	b2 := textReq("kasa/b.md")
	b2.KeyMode = KeyFolder
	if h, err := r.Open(ctx, b2, person(8, true)); err != nil || h.SID != clean.SID || h.SealedKey != "new" {
		t.Fatalf("back in the same session: %+v %v", h, err)
	}
	if _, err := r.Open(ctx, q, person(8, true)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a join before the new key is there: %v", err)
	}
	if err := r.Reseal(ctx, kept.SID, Reseal{Was: "other", Sealed: "new"}); !errors.Is(err, ErrKeyChanged) {
		t.Fatalf("against another key: %v", err)
	}
	from := func(want string) func(string) bool { return func(sig string) bool { return sig == want } }
	if err := r.Reseal(ctx, kept.SID, Reseal{Was: "old", Sealed: "new", File: &Rewritten{From: from("9:9"), To: "100:2"}}); !errors.Is(err, ErrKeyChanged) {
		t.Fatalf("a file that is not the session's version: %v", err)
	}
	if err := r.Reseal(ctx, kept.SID, Reseal{Was: "old", Sealed: "new", File: &Rewritten{From: from("100:1"), To: "100:2"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.Reseal(ctx, kept.SID, Reseal{Was: "old", Sealed: "newer"}); !errors.Is(err, ErrKeyChanged) {
		t.Fatalf("twice: %v", err)
	}
	q.FileSig = "100:2"
	b, err := r.Open(ctx, q, person(8, true))
	if err != nil || b.SID != kept.SID || b.SealedKey != "new" || b.ChangesHead == 0 {
		t.Fatalf("the next person: %+v %v", b, err)
	}

	// Begun with the old key by somebody who came late, over a file that has
	// its new header already.
	late := folderSession(t, r, "kasa/late.md", "old", true)
	if _, err := r.CloseForRekey(ctx, late.SID); err != nil {
		t.Fatal(err)
	}
	if err := r.Reseal(ctx, late.SID, Reseal{Was: "old", Sealed: "new", File: &Rewritten{From: from("50:1"), To: "100:1"}}); err != nil {
		t.Fatalf("a session that holds the new version already: %v", err)
	}
}

func TestRekey_AChangeGivenUpHalfWayLetsPeopleInAgain(t *testing.T) {
	g := newRig(t)
	r := g.relay()
	a := folderSession(t, r, "kasa/a.md", "old", true)
	if _, err := r.CloseForRekey(ctx, a.SID); err != nil {
		t.Fatal(err)
	}
	q := textReq("kasa/a.md")
	q.KeyMode = KeyFolder
	g.clock.add(RekeyHold + time.Second)
	if b, err := r.Open(ctx, q, person(8, true)); err != nil || b.SealedKey != "old" {
		t.Fatalf("after the hold: %+v %v", b, err)
	}
	if got, _ := r.UnderFolder(ctx, 3, "kasa"); len(got) != 1 {
		t.Fatalf("below the folder: %d", len(got))
	}
	if got, _ := r.UnderFolder(ctx, 3, "kas"); len(got) != 0 {
		t.Fatalf("below another: %d", len(got))
	}
	if a.Doc != DocKey(3, "kasa/a.md") {
		t.Fatalf("the key the members know: %q", a.Doc)
	}
}
