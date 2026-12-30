package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/coeditclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/e2eview"
	"github.com/brf-tech/filex/backend/internal/mountfs/mountrig"
	"github.com/brf-tech/filex/backend/internal/textot"
)

// ─────────────────── the working file ───────────────────

func saveAs(t *testing.T, w *workFile, text string) textot.Op {
	t.Helper()
	require.NoError(t, os.WriteFile(w.path, []byte(text), 0o600))
	op, err := w.look(false)
	require.NoError(t, err)
	require.Nil(t, op, "it may still be being written")
	op, err = w.look(false)
	require.NoError(t, err)
	return op
}

func onDisk(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(b)
}

func workOf(t *testing.T, text string) *workFile {
	w, err := newWorkFile(filepath.Join(t.TempDir(), "plan.md"), text)
	require.NoError(t, err)
	return w
}

func TestWorkFile_WhatOthersWriteDoesNotReplaceASave(t *testing.T) {
	w := workOf(t, "one\ntwo\n")
	session := "one\ntwo\nthree\n"
	require.NoError(t, w.theirs(textot.Diff("one\ntwo\n", session)))

	require.NoError(t, os.WriteFile(w.path, []byte("ONE\ntwo\n"), 0o600))
	require.NoError(t, w.write())
	require.Equal(t, "ONE\ntwo\n", onDisk(t, w.path), "saved, and not looked at yet")

	op, err := w.look(false)
	require.NoError(t, err)
	require.Nil(t, op)
	require.NoError(t, w.write())
	require.Equal(t, "ONE\ntwo\n", onDisk(t, w.path), "seen, and not sent yet")

	op, err = w.look(false)
	require.NoError(t, err)
	session, err = op.Apply(session)
	require.NoError(t, err)
	require.Equal(t, "ONE\ntwo\nthree\n", session)
	require.NoError(t, w.write())
	require.Equal(t, session, onDisk(t, w.path), "and now it has both")
}

// An editor that never reads the file again saves what it read at the start,
// with its own changes.
func TestWorkFile_AnEditorThatDoesNotLookAgain(t *testing.T) {
	w := workOf(t, "one\ntwo\n")
	session := "one\ntwo\n"
	for _, more := range []string{"three\n", "four\n"} {
		op := textot.Diff(session, session+more)
		require.NoError(t, w.theirs(op))
		require.NoError(t, w.write())
		session += more
		require.Equal(t, session, onDisk(t, w.path))
	}
	op := saveAs(t, w, "ONE\ntwo\n")
	session, err := op.Apply(session)
	require.NoError(t, err)
	require.Equal(t, "ONE\ntwo\nthree\nfour\n", session)
	require.NoError(t, w.write())
	require.Equal(t, session, onDisk(t, w.path))

	// And again, from the same old text.
	op = saveAs(t, w, "ONE\nTWO\n")
	session, err = op.Apply(session)
	require.NoError(t, err)
	require.Equal(t, "ONE\nTWO\nthree\nfour\n", session)
}

func TestWorkFile_KeepsTheFirstTextOfManyWrites(t *testing.T) {
	w := workOf(t, "one\n")
	session := "one\n"
	for range 3 * workTexts {
		require.NoError(t, w.theirs(textot.Diff(session, session+"more\n")))
		session += "more\n"
		require.NoError(t, w.write())
	}
	require.LessOrEqual(t, len(w.texts), workTexts)
	op := saveAs(t, w, "ONE\n")
	got, err := op.Apply(session)
	require.NoError(t, err)
	require.Equal(t, "ONE\n"+strings.TrimPrefix(session, "one\n"), got)
}

func TestWorkFile_NotText(t *testing.T) {
	w := workOf(t, "one\n")
	require.NoError(t, os.WriteFile(w.path, []byte{0xff, 0xfe, 'a'}, 0o600))
	_, err := w.look(true)
	require.ErrorIs(t, err, errNotText)
}

func noKey(workFrom) e2eview.Sealed { return nil }

func TestSweepWork(t *testing.T) {
	root, unsaved := t.TempDir(), t.TempDir()
	put := func(text, sent, encrypted string) (*workDir, string) {
		d, err := newWorkDir(root, workFrom{Name: "plan.md", Server: "https://x", Remote: "docs://a/plan.md", Root: encrypted})
		require.NoError(t, err)
		d.Sent(sent)
		p := filepath.Join(d.path, "plan.md")
		require.NoError(t, os.WriteFile(p, []byte(text), 0o600))
		return d, p
	}
	live, at := put("secret", "secret", "")
	dead, _ := put("secret", "secret", "docs://a")
	unsent, _ := put("plain, and more", "plain", "")
	waiting, waits := put("secret, and more", "secret", "docs://a")
	for _, d := range []*workDir{dead, unsent, waiting} {
		d.release() // as when the process is killed
	}

	for range 2 { // and it goes on waiting
		var told []string
		sweepWork(root, unsaved, noKey, func(s string) { told = append(told, s) })
		require.Equal(t, "secret", onDisk(t, at), "somebody is editing it")
		require.Contains(t, strings.Join(told, "\n"), waits)
		require.Equal(t, "secret, and more", onDisk(t, waits), "only its folder's key may take it away")
		require.NoDirExists(t, dead.path)
		require.NoDirExists(t, unsent.path)
		kept, err := filepath.Glob(filepath.Join(unsaved, "*", "plan.md"))
		require.NoError(t, err)
		require.Len(t, kept, 1)
		require.Equal(t, "plain, and more", onDisk(t, kept[0]))
	}
	require.NoError(t, live.Remove())
	left, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Len(t, left, 2, "what waits, and its lock")

	// Nowhere to put it: it stays.
	full := filepath.Join(t.TempDir(), "a file")
	require.NoError(t, os.WriteFile(full, nil, 0o600))
	again, p := put("plain, and more", "plain", "")
	again.release()
	sweepWork(root, full, noKey, func(string) {})
	require.Equal(t, "plain, and more", onDisk(t, p))
}

// ─────────────────── with the server ───────────────────

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// sit is a person at the working file: the editor runs until close.
type sit struct {
	t    *testing.T
	home string
	path string
	out  lockedBuffer
	done chan error
}

// sitDown runs `coedit edit` on remote with an editor that does nothing itself.
func sitDown(t *testing.T, r *mountrig.Rig, remote, stdin string, more ...string) *sit {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the editor of this test is a shell script")
	}
	p := &sit{t: t, home: t.TempDir(), done: make(chan error, 1)}
	t.Setenv("FILEX_CLI_CONFIG", filepath.Join(p.home, "cli.yaml"))
	at := filepath.Join(p.home, "at")
	script := filepath.Join(p.home, "editor.sh")
	require.NoError(t, os.WriteFile(script, []byte("printf %s \"$1\" > "+at+".new; mv "+at+".new "+at+"\nwhile [ ! -e "+p.home+"/quit ]; do sleep 0.02; done\n"), 0o700))
	cmd := coeditCmd()
	cmd.SetArgs(append([]string{"edit", remote, "--url", r.URL, "--token", r.Token, "--editor", "sh " + script}, more...))
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&p.out)
	cmd.SetErr(&p.out)
	go func() { p.done <- cmd.Execute() }()
	mountrig.WaitFor(t, "the editor", func() bool {
		b, err := os.ReadFile(at)
		p.path = string(b)
		return err == nil
	})
	return p
}

func (p *sit) save(text string) {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(p.path, []byte(text), 0o600))
}

func (p *sit) close() error {
	p.t.Helper()
	require.NoError(p.t, os.WriteFile(filepath.Join(p.home, "quit"), nil, 0o600))
	select {
	case err := <-p.done:
		return err
	case <-time.After(60 * time.Second):
		p.t.Fatalf("it does not end: %s", p.out.String())
		return nil
	}
}

// other is somebody else in the session.
func other(t *testing.T, o coeditclient.Options) *coeditclient.Session {
	t.Helper()
	s, err := coeditclient.Join(t.Context(), o)
	require.NoError(t, err)
	t.Cleanup(func() { leaveNow(context.Background(), s) })
	return s
}

func types(t *testing.T, s *coeditclient.Session, now string) {
	t.Helper()
	s.Entries()
	require.NoError(t, s.AppendText(textot.Diff(s.Text(), now)))
}

func TestCoeditEdit_WithSomebodyElse(t *testing.T) {
	r := mountrig.New(t, mountrig.Options{CoEdit: true})
	r.Put("notes/plan.md", []byte("one\ntwo\nthree\n"))
	s := other(t, coeditclient.Options{Client: r.Client(), Path: "docs://notes/plan.md"})
	p := sitDown(t, r, "docs://notes/plan.md", "")
	require.Equal(t, "one\ntwo\nthree\n", onDisk(t, p.path))
	st, err := os.Stat(filepath.Dir(p.path))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), st.Mode().Perm())

	p.save("ONE\ntwo\nthree\n")
	mountrig.WaitFor(t, "the other one to see it", func() bool { s.Entries(); return s.Text() == "ONE\ntwo\nthree\n" })
	types(t, s, "ONE\ntwo\nTHREE\n")
	mountrig.WaitFor(t, "it in the file", func() bool { return onDisk(t, p.path) == "ONE\ntwo\nTHREE\n" })
	mountrig.WaitFor(t, "the save", func() bool { return strings.HasPrefix(r.OnServer("notes/plan.md"), "ONE\n") })

	// The editor still has the text from before THREE.
	p.save("ONE\ntwo!\nthree\n")
	require.NoError(t, p.close(), p.out.String())
	mountrig.WaitFor(t, "both", func() bool { s.Entries(); return s.Text() == "ONE\ntwo!\nTHREE\n" })
	require.Equal(t, "ONE\ntwo!\nTHREE\n", r.OnServer("notes/plan.md"))
	left, err := os.ReadDir(filepath.Join(p.home, "edit"))
	require.NoError(t, err)
	require.Empty(t, left, "no readable copy stays")
}

func TestCoeditEdit_EncryptedFolder(t *testing.T) {
	for _, names := range []bool{false, true} {
		r := mountrig.New(t, mountrig.Options{CoEdit: true})
		made, err := e2edecrypt.CreateFolder("the password", e2edecrypt.CreateOptions{EncryptNames: names})
		require.NoError(t, err)
		r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
		view := e2eview.New(r.Client(), e2eview.Config{TempDir: t.TempDir()})
		defer view.Close()
		_, err = view.Unlock(t.Context(), "docs://accounts", e2eview.Secret{Password: "the password"})
		require.NoError(t, err)
		dir, err := cliclient.ParseRemotePath("docs://accounts")
		require.NoError(t, err)
		_, err = view.UploadContent(t.Context(), strings.NewReader("one\n"), 4, dir, "a.md", "")
		require.NoError(t, err)
		stored, _, err := view.Where(t.Context(), "docs://accounts/a.md")
		require.NoError(t, err)
		require.Equal(t, names, stored != "docs://accounts/a.md")
		p := sitDown(t, r, "docs://accounts/a.md", "the password\n", "--password-stdin")
		require.Equal(t, "one\n", onDisk(t, p.path))
		p.save("one\ntwo\n")
		require.NoError(t, p.close(), p.out.String())
		raw, err := r.Stored(strings.TrimPrefix(stored, "docs://"))
		require.NoError(t, err)
		require.NotContains(t, string(raw), "two")
		plain, err := e2edecrypt.DecryptContent(made.Keys.FMK, raw)
		require.NoError(t, err)
		require.Equal(t, "one\ntwo\n", string(plain))
		require.NotContains(t, p.out.String(), "the password")
	}
}

const editChildEnv = "FILEX_TEST_COEDIT_CHILD"

// TestCoeditChild is not a test: it is the `coedit edit` that is killed below.
func TestCoeditChild(t *testing.T) {
	args := os.Getenv(editChildEnv)
	if args == "" {
		t.Skip("run by TestCoeditEdit_KilledInAnEncryptedFolder")
	}
	cmd := coeditCmd()
	cmd.SetArgs(strings.Split(args, "\n"))
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// What a killed run had not sent is readable only until somebody gives the
// folder's password: then it is kept as a mount keeps such a file.
func TestCoeditEdit_KilledInAnEncryptedFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the editor of this test is a shell script")
	}
	for _, names := range []bool{false, true} {
		r := mountrig.New(t, mountrig.Options{CoEdit: true})
		made, err := e2edecrypt.CreateFolder("the password", e2edecrypt.CreateOptions{EncryptNames: names})
		require.NoError(t, err)
		r.Save("accounts/"+e2edecrypt.MarkerName, string(made.Marker))
		view := e2eview.New(r.Client(), e2eview.Config{TempDir: t.TempDir()})
		defer view.Close()
		_, err = view.Unlock(t.Context(), "docs://accounts", e2eview.Secret{Password: "the password"})
		require.NoError(t, err)
		dir, err := cliclient.ParseRemotePath("docs://accounts")
		require.NoError(t, err)
		_, err = view.UploadContent(t.Context(), strings.NewReader("one\n"), 4, dir, "a.md", "")
		require.NoError(t, err)

		home := t.TempDir()
		at := filepath.Join(home, "at")
		t.Cleanup(func() { _ = os.WriteFile(filepath.Join(home, "quit"), nil, 0o600) })
		script := filepath.Join(home, "editor.sh")
		require.NoError(t, os.WriteFile(script, []byte("printf %s \"$1\" > "+at+".new; mv "+at+".new "+at+"\nwhile [ ! -e "+home+"/quit ]; do sleep 0.02; done\n"), 0o700))
		child := exec.Command(os.Args[0], "-test.run=^TestCoeditChild$")
		child.Env = append(os.Environ(), "FILEX_CLI_CONFIG="+filepath.Join(home, "cli.yaml"),
			editChildEnv+"="+strings.Join([]string{"edit", "docs://accounts/a.md", "--url", r.URL, "--token", r.Token, "--editor", "sh " + script, "--password-stdin"}, "\n"))
		child.Stdin = strings.NewReader("the password\n")
		require.NoError(t, child.Start())
		t.Cleanup(func() { _ = child.Process.Kill() })
		mountrig.WaitFor(t, "the editor", func() bool { _, err := os.Stat(at); return err == nil })
		work := onDisk(t, at)
		require.NoError(t, child.Process.Kill())
		_ = child.Wait()
		require.NoError(t, os.WriteFile(work, []byte("one\nnever sent\n"), 0o600))

		t.Setenv("FILEX_CLI_CONFIG", filepath.Join(home, "cli.yaml"))
		run := func(password string) string {
			var out bytes.Buffer
			cmd := coeditCmd()
			cmd.SetArgs([]string{"edit", "docs://accounts/a.md", "--url", r.URL, "--token", r.Token, "--editor", "true", "--password-stdin"})
			cmd.SetIn(strings.NewReader(password + "\n"))
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			_ = cmd.Execute()
			return out.String()
		}
		require.Contains(t, run("another"), work)
		require.Equal(t, "one\nnever sent\n", onDisk(t, work), "not deleted, and nothing readable elsewhere")
		require.NoDirExists(t, filepath.Join(home, "unsaved"))

		said := run("the password")
		require.NoDirExists(t, filepath.Dir(work), said)
		all, err := os.ReadDir(filepath.Join(home, "unsaved"))
		require.NoError(t, err)
		require.Len(t, all, 1, said)
		if names {
			require.NotContains(t, all[0].Name(), "a.md")
		}
		kept := filepath.Join(home, "unsaved", all[0].Name())
		require.NoError(t, filepath.WalkDir(kept, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				require.NotContains(t, onDisk(t, p), "never sent")
			}
			return err
		}))
		job, err := e2edecrypt.Open(kept, e2edecrypt.OpenOptions{Out: filepath.Join(home, "plain")})
		require.NoError(t, err)
		require.NoError(t, job.Unlock("the password", false))
		_, err = job.Run()
		job.Close()
		require.NoError(t, err)
		require.Equal(t, "one\nnever sent\n", onDisk(t, filepath.Join(home, "plain", "a.md")))
	}
}

func TestCoeditEdit_KeepsWhatCannotBeSaved(t *testing.T) {
	r := mountrig.New(t, mountrig.Options{CoEdit: true})
	r.Put("plan.md", []byte("one\n"))
	s := other(t, coeditclient.Options{Client: r.Client(), Path: "docs://plan.md"})
	p := sitDown(t, r, "docs://plan.md", "")
	_, err := r.SQL.Exec("DELETE FROM coedit_members")
	require.NoError(t, err)
	_, err = r.SQL.Exec("DELETE FROM coedit_sessions")
	require.NoError(t, err)
	_ = s
	p.save("mine\n")
	require.ErrorContains(t, p.close(), "your text is in")
	kept, err := filepath.Glob(filepath.Join(p.home, "unsaved", "*", "plan.md"))
	require.NoError(t, err)
	require.Len(t, kept, 1, p.out.String())
	require.Equal(t, "mine\n", onDisk(t, kept[0]))
	left, _ := os.ReadDir(filepath.Join(p.home, "edit"))
	require.Empty(t, left)
}

func TestCoeditWatch_NeverAlone(t *testing.T) {
	r := mountrig.New(t, mountrig.Options{CoEdit: true})
	r.Put("plan.md", []byte("one\ntwo\n"))
	var (
		mu  sync.Mutex
		got []watchEvent
	)
	w := &watcher{
		file: &sharedFile{api: r.Client(), remote: "docs://plan.md", stored: "docs://plan.md"}, every: 50 * time.Millisecond,
		emit: func(e watchEvent) { mu.Lock(); defer mu.Unlock(); got = append(got, e) },
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- w.run(ctx) }()
	seen := func(what string, ok func(watchEvent) bool) {
		t.Helper()
		mountrig.WaitFor(t, what, func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, e := range got {
				if ok(e) {
					return true
				}
			}
			return false
		})
	}
	active := func() bool {
		st, err := coeditclient.StatusOf(t.Context(), r.Client(), "docs://plan.md")
		require.NoError(t, err)
		return st.Active
	}
	seen("that nobody is there", func(e watchEvent) bool { return e.Event == "waiting" })
	time.Sleep(300 * time.Millisecond)
	require.False(t, active(), "watching starts no session")

	s, err := coeditclient.Join(t.Context(), coeditclient.Options{Client: r.Client(), Path: "docs://plan.md"})
	require.NoError(t, err)
	seen("the text", func(e watchEvent) bool { return e.Event == "text" && *e.Text == "one\ntwo\n" })
	types(t, s, "one\ntwo!\n")
	types(t, s, "one\ntwo!!\n")
	seen("the change", func(e watchEvent) bool {
		return e.Event == "change" && e.Line == 2 && strings.Join(e.Old, "") == "two" && strings.Join(e.New, "") == "two!!"
	})
	_, err = s.Save(t.Context())
	require.NoError(t, err)
	seen("the save", func(e watchEvent) bool { return e.Event == "saved" })
	require.NoError(t, s.Leave(t.Context()))
	mountrig.WaitFor(t, "the session to end with it", func() bool { return !active() })
	stop()
	<-done
}

func TestCoeditStatusAndOpen(t *testing.T) {
	r := mountrig.New(t, mountrig.Options{CoEdit: true})
	r.Put("a b/ş&.md", []byte("one\n"))
	t.Setenv("FILEX_CLI_CONFIG", filepath.Join(t.TempDir(), "cli.yaml"))
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	do := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := coeditCmd()
		cmd.SetArgs(append(args, "--url", r.URL, "--token", r.Token))
		cmd.SetIn(strings.NewReader(""))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		return out.String(), err
	}
	out, err := do("status", "docs://a b/ş&.md")
	require.NoError(t, err)
	require.Contains(t, out, "nobody is editing")
	other(t, coeditclient.Options{Client: r.Client(), Path: "docs://a b/ş&.md"})
	out, err = do("status", "docs://a b/ş&.md")
	require.NoError(t, err)
	require.Contains(t, out, "is being edited in the text editor")
	out, err = do("status", "--json", "docs://a b/ş&.md")
	require.NoError(t, err)
	require.Contains(t, out, `"active": true`)
	_, err = do("status", "docs://nothing.md")
	require.Error(t, err)

	out, err = do("open", "--print", "docs://a b/ş&.md")
	require.NoError(t, err)
	require.Equal(t, r.URL+"/drive/files/edit?path=docs%3A%2F%2Fa+b%2F%C5%9F%26.md&type=md&mode=edit\n", out)
	if runtime.GOOS == "linux" {
		began := time.Now()
		out, err = do("open", "docs://a b/ş&.md")
		require.NoError(t, err)
		require.Contains(t, out, "no browser was opened")
		require.Less(t, time.Since(began), 10*time.Second)
	}
}

// ─────────────────── the rest ───────────────────

func TestEditorWords(t *testing.T) {
	require.Equal(t, []string{"code", "--wait"}, editorWords("code  --wait"))
	require.Equal(t, []string{`C:\Program Files\x.exe`, "-n"}, editorWords(`"C:\Program Files\x.exe" -n`))
	dir := filepath.Join(t.TempDir(), "a b")
	require.NoError(t, os.WriteFile(dir, nil, 0o600))
	require.Equal(t, []string{dir}, editorWords(dir))
}

func TestVisible(t *testing.T) {
	require.Equal(t, "a\tş\n\uFFFD[31m\uFFFDx", visible("a\tş\n\x1b[31m\u202ex"))
}

// The editor's variables, and an editor with options, as git has them.
func TestEditorCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell's")
	}
	t.Setenv("VISUAL", "printf '%s|'")
	t.Setenv("EDITOR", "false")
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetIn(strings.NewReader(""))
	c, err := editorCommand(cmd, "", "/a b", false)
	require.NoError(t, err)
	require.NoError(t, c.Run())
	require.Equal(t, "/a b|", out.String())
}
