package mountunlock_test

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/e2enote"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountfs/mounttest"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
)

const accounts = "docs://accounts"

// page is another member of the folder's channel, as a web page is one.
type page struct {
	t      *testing.T
	stream *cliclient.ChangeStream
	notes  *e2enote.Channel
	joined chan cliclient.E2EJoined
	heard  chan e2enote.Note
}

func opens(r *mounttest.Rig, key []byte) *page {
	t := r.T
	notes, err := e2enote.New(key)
	require.NoError(t, err)
	p := &page{t: t, notes: notes, joined: make(chan cliclient.E2EJoined, 64), heard: make(chan e2enote.Note, 256)}
	p.stream = r.Client().Watch(nil, nil)
	p.stream.OnE2EJoined = func(j cliclient.E2EJoined) {
		_ = notes.Joined(j.Now)
		p.joined <- j
	}
	p.stream.OnE2ENote = func(n cliclient.E2ENote) {
		if note, _, err := notes.Open(n.From.Conn, e2enote.Sealed{Key: n.Key, SN: n.SN, Ctr: n.Ctr, CT: n.CT}); err == nil {
			p.heard <- note
		}
	}
	p.stream.SetRoots([]string{"docs://"})
	ctx, stop := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { defer close(done); p.stream.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	return p
}

// members is how many others are in the folder's channel now.
func (p *page) members() int {
	p.t.Helper()
	p.stream.SetE2EFolders(nil)
	p.stream.SetE2EFolders([]string{accounts})
	select {
	case j := <-p.joined:
		return len(j.Members)
	case <-time.After(5 * time.Second):
		return -1
	}
}

func (p *page) meets(others int) {
	p.t.Helper()
	mounttest.WaitFor(p.t, "the others in the folder's channel", func() bool { return p.members() == others })
}

func (p *page) says(n e2enote.Note) {
	p.t.Helper()
	s, err := p.notes.Seal(n)
	require.NoError(p.t, err)
	require.NoError(p.t, p.stream.SendE2ENote(cliclient.E2ENote{Path: accounts, Key: s.Key, SN: s.SN, Ctr: s.Ctr, CT: s.CT}))
}

func (p *page) hears(action string) e2enote.Note {
	p.t.Helper()
	select {
	case n := <-p.heard:
		require.Equal(p.t, action, n.Action, "%+v", n)
		return n
	case <-time.After(15 * time.Second):
		p.t.Fatalf("no %s came", action)
		return e2enote.Note{}
	}
}

func (p *page) hearsNothing() {
	p.t.Helper()
	select {
	case n := <-p.heard:
		p.t.Fatalf("heard %+v", n)
	case <-time.After(1500 * time.Millisecond):
	}
}

func (c *computer) notice(kind mountfs.NoticeKind) *mountfs.Notice {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.IndexFunc(c.told, func(n mountfs.Notice) bool { return n.Kind == kind }); i >= 0 {
		n := c.told[i]
		return &n
	}
	return nil
}

// following is a computer whose drive is up, with accounts unlocked.
func following(r *mounttest.Rig, shown *bool) *computer {
	c := mounted(r, false, func(cfg *mountfs.Config) { cfg.Locks, cfg.Computer, cfg.Device = mountfs.LocksDocuments, "desk", "d1" })
	if shown != nil {
		c.folders.Shown(func() bool { return *shown })
	}
	c.unlock(password)
	r.Follow(c.fs)
	return c
}

func TestNotes_WhatTheDriveDoesIsSaid(t *testing.T) {
	each(t, func(t *testing.T, names bool) {
		r := newRig(t)
		made := keyFile(t, password, names)
		r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
		c := following(r, nil)
		p := opens(r, made.Keys.FMK)
		p.meets(1)

		require.NoError(t, c.fs.Mkdir(bg, "/accounts/2026"))
		require.NoError(t, c.writes("/accounts/2026/plan.docx", sentence).Close(bg))
		n := p.hears(e2enote.Saved)
		require.Equal(t, "2026/plan.docx", n.Path, "the real name, whatever the server calls it")
		require.NotEmpty(t, n.Version)

		// An Office save: a new file, the document out of the way, the new one in
		// its place. Only the document is news.
		require.NoError(t, c.writes("/accounts/2026/~WRD0001.tmp", "new "+sentence).Close(bg))
		require.NoError(t, c.fs.Rename(bg, "/accounts/2026/plan.docx", "/accounts/2026/~WRL0002.tmp"))
		require.NoError(t, c.fs.Rename(bg, "/accounts/2026/~WRD0001.tmp", "/accounts/2026/plan.docx"))
		require.NoError(t, c.fs.Remove(bg, "/accounts/2026/~WRL0002.tmp"))
		require.Equal(t, "2026/plan.docx", p.hears(e2enote.Saved).Path)

		require.NoError(t, c.fs.Rename(bg, "/accounts/2026", "/accounts/old"))
		n = p.hears(e2enote.Renamed)
		require.Equal(t, []string{"2026", "old"}, []string{n.Path, n.NewPath})
		require.NoError(t, c.fs.Remove(bg, "/accounts/old/plan.docx"))
		require.Equal(t, "old/plan.docx", p.hears(e2enote.Deleted).Path)

		// What is not in the folder is nobody's business.
		require.NoError(t, c.writes("/plain.docx", "x").Close(bg))
		p.hearsNothing()

		require.NoError(t, c.folders.Lock(bg, accounts))
		mounttest.WaitFor(t, "the drive to leave with the lock", func() bool { return p.members() == 0 })
	})
}

func TestNotes_AskedToEditTogether(t *testing.T) {
	each(t, func(t *testing.T, names bool) {
		r := newRig(t)
		made := keyFile(t, password, names)
		r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
		shown := true
		c := following(r, &shown)
		p := opens(r, made.Keys.FMK)
		p.meets(1)
		require.NoError(t, c.writes("/accounts/other.docx", sentence).Close(bg))
		p.hears(e2enote.Saved)
		h := c.writes("/accounts/plan.docx", sentence)
		require.NoError(t, h.Save(bg))
		p.hears(e2enote.Saved)
		mounttest.WaitFor(t, "the lock", func() bool {
			who, err := r.Client().FileLockOn(bg, c.stored("/accounts/plan.docx"))
			return err == nil && who != nil
		})

		for _, inner := range []string{"nothing.docx", "../plain.docx", "/plan.docx", "."} {
			p.says(e2enote.Note{Action: e2enote.Invite, Path: inner})
		}
		p.hearsNothing()
		require.Nil(t, c.notice(mountfs.NoticeInvite), "it is not open here")

		p.says(e2enote.Note{Action: e2enote.Invite, Path: "plan.docx"})
		require.Equal(t, "plan.docx", p.hears(e2enote.Invited).Path)
		n := c.notice(mountfs.NoticeInvite)
		require.NotNil(t, n)
		require.Equal(t, "/accounts/plan.docx", n.Path)
		require.NotEmpty(t, n.Person)
		require.Contains(t, n.Text, n.Person)
		require.Equal(t, []mountfs.NoticeAction{mountfs.ActionEditTogether}, n.Actions)
		require.Equal(t, []string{"/accounts/plan.docx"}, c.fs.OpenForWriting("/"), "and nothing was closed")
		require.NoError(t, h.Close(bg))
	})
}

// Nobody is in front of it: whoever asks must not wait for them.
func TestNotes_AnInvitationNobodySeesIsNotAnswered(t *testing.T) {
	r := newRig(t)
	made := keyFile(t, password, false)
	r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
	shown := false
	c := following(r, &shown)
	p := opens(r, made.Keys.FMK)
	p.meets(1)
	h := c.writes("/accounts/plan.docx", sentence)
	require.NoError(t, h.Save(bg))
	p.hears(e2enote.Saved)
	mounttest.WaitFor(t, "the lock", func() bool {
		who, err := r.Client().FileLockOn(bg, "docs://accounts/plan.docx")
		return err == nil && who != nil
	})
	p.says(e2enote.Note{Action: e2enote.Invite, Path: "plan.docx"})
	mounttest.WaitFor(t, "the notice", func() bool { return c.notice(mountfs.NoticeInvite) != nil })
	p.hearsNothing()
	require.NoError(t, h.Close(bg))
}

func TestNotes_WhoSavedIt(t *testing.T) {
	each(t, func(t *testing.T, names bool) {
		r := newRig(t)
		made := keyFile(t, password, names)
		r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
		c := following(r, nil)
		p := opens(r, made.Keys.FMK)
		p.meets(1)
		require.NoError(t, c.writes("/accounts/plan.docx", sentence).Close(bg))
		p.hears(e2enote.Saved)
		held := c.writes("/accounts/held.docx", sentence)
		require.NoError(t, held.Save(bg))
		p.hears(e2enote.Saved)
		mounttest.WaitFor(t, "the lock", func() bool {
			who, err := r.Client().FileLockOn(bg, c.stored("/accounts/held.docx"))
			return err == nil && who != nil
		})
		open, err := c.fs.OpenFile(bg, "/accounts/plan.docx", os.O_RDONLY)
		require.NoError(t, err)
		defer open.Close(bg)

		// Notes are looked into one after the other: with the second answered, the
		// first is known.
		p.says(e2enote.Note{Action: e2enote.Saved, Path: "plan.docx"})
		p.says(e2enote.Note{Action: e2enote.Invite, Path: "held.docx"})
		p.hears(e2enote.Invited)
		require.Nil(t, c.notice(mountfs.NoticeNewer), "a note alone is not believed")

		mounttest.Later()
		other := mounted(r, false)
		other.unlock(password)
		again, err := other.fs.OpenFile(bg, "/accounts/plan.docx", os.O_RDWR|os.O_TRUNC)
		require.NoError(t, err)
		_, err = again.WriteAt(bg, []byte("newer "+sentence), 0)
		require.NoError(t, err)
		require.NoError(t, again.Close(bg))
		mounttest.WaitFor(t, "the notice", func() bool { return c.notice(mountfs.NoticeNewer) != nil })
		require.NotEmpty(t, c.notice(mountfs.NoticeNewer).Person)
		require.NoError(t, held.Close(bg))
	})
}

// The folder has another key: nothing here waits for a save to find out.
func TestNotes_ANewKeyLocksAtOnce(t *testing.T) {
	for _, how := range []string{"said", "sealed with the new key"} {
		t.Run(how, func(t *testing.T) {
			r := newRig(t)
			made, next := keyFile(t, password, false), keyFile(t, "another password", false)
			r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
			c := following(r, nil)
			key, n := made.Keys.FMK, e2enote.Note{Action: e2enote.Rekeyed}
			if how != "said" {
				key, n = next.Keys.FMK, e2enote.Note{Action: e2enote.Saved, Path: "plan.docx"}
			}
			p := opens(r, key)
			p.meets(1)

			p.says(n)
			p.hearsNothing()
			require.Nil(t, c.notice(mountfs.NoticeKeyChanged), "the key file is as it was")

			r.Put("accounts/"+e2edecrypt.MarkerName, next.Marker)
			if how != "said" {
				time.Sleep(10 * time.Second) // notes under another key have it read this often
			}
			p.says(n)
			mounttest.WaitFor(t, "the notice", func() bool { return c.notice(mountfs.NoticeKeyChanged) != nil })
			require.Equal(t, []mountfs.NoticeAction{mountfs.ActionUnlock}, c.notice(mountfs.NoticeKeyChanged).Actions)
			require.Equal(t, mountunlock.KeyChanged, c.folders.List()[0].State)
			mounttest.WaitFor(t, "the drive to leave", func() bool { return p.members() == 0 })
			c.unlock("another password")
			p.meets(1)
		})
	}
}

// A folder nobody unlocked here has no channel.
func TestNotes_ALockedFolderIsNotJoined(t *testing.T) {
	r := newRig(t)
	made := keyFile(t, password, false)
	r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
	c := mounted(r, false)
	c.lists("/accounts")
	r.Follow(c.fs)
	p := opens(r, made.Keys.FMK)
	time.Sleep(time.Second)
	require.Equal(t, 0, p.members())
}

// stored is where p is on the server.
func (c *computer) stored(p string) string {
	c.t.Helper()
	at, err := c.folders.Where(bg, "docs:/"+p)
	require.NoError(c.t, err)
	return at.Stored
}
