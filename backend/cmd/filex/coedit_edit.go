package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/coeditclient"
	"github.com/brf-tech/filex/backend/internal/e2eview"
	"github.com/brf-tech/filex/backend/internal/textot"
)

const terminate = syscall.SIGTERM

func coeditEditCmd(opts *clientOpts) *cobra.Command {
	var (
		editor string
		sec    secretFlags
	)
	c := &cobra.Command{
		Use:   "edit <file>",
		Short: "Edit a text together, in an editor of this computer",
		Long: `Edit a text of the server in an editor of this computer while other people have
it open. What is saved in the editor is sent to them and saved on the server,
and what they change is written into the file the editor has open, as long as
nothing in it waits to be sent. Changes to different places are both kept.

Many editors show what others wrote only once the file is read again (:e in vi).
Saving without that is safe: what they wrote stays.

The editor is --editor, else $VISUAL, else $EDITOR, else vi (Notepad on
Windows). One that opens a window and returns at once needs its option to wait,
as in --editor 'code --wait'.

While it is being edited the text is a readable file in ~/.filex/edit, also when
it comes from an encrypted folder. It is deleted at the end; the file of a
command that was killed is deleted by the next one. A text in it that was not
sent goes to ~/.filex/unsaved: encrypted, for filex decrypt, when it comes from an
encrypted folder, and then only once that folder's password was given again.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home, err := filexHome()
			if err != nil {
				return err
			}
			tidyWork(cmd, nil) // whatever becomes of this run
			f, err := findShared(cmd, opts, args[0], sec, true)
			if err != nil {
				return err
			}
			defer f.close()
			e := &editing{
				file: f, home: home, out: cmd.ErrOrStderr(), look: 250 * time.Millisecond, again: 15 * time.Second,
				run: func(at string) (*exec.Cmd, error) { return editorCommand(cmd, editor, at, sec.fromStdin) },
			}
			if in, ok := cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(in.Fd())) {
				e.enter = func() <-chan struct{} { return enterPressed(in) }
			}
			return e.do(cmd.Context())
		},
	}
	c.Flags().StringVar(&editor, "editor", "", "the editor, with its options (default: $VISUAL, $EDITOR, else vi or Notepad)")
	sec.on(c)
	return quiet(c)
}

// filexHome is where filex keeps what is this user's.
func filexHome() (string, error) {
	p, err := cliclient.DefaultConfigPath()
	return filepath.Dir(p), err
}

// tidyWork clears away what killed runs left, and encrypts what waited for the
// password of f's folder; nil, no folder is unlocked.
func tidyWork(cmd *cobra.Command, f *sharedFile) {
	home, err := filexHome()
	if err != nil {
		return
	}
	key := func(from workFrom) e2eview.Sealed {
		if f == nil || f.view == nil || from.Server != f.api.BaseURL {
			return nil
		}
		return f.view.Sealed(from.Root)
	}
	sweepWork(filepath.Join(home, "edit"), filepath.Join(home, "unsaved"), key,
		func(s string) { fmt.Fprintln(cmd.ErrOrStderr(), visible(s)) })
}

// editorCommand is the editor on the file at.
func editorCommand(cmd *cobra.Command, editor, at string, stdinTaken bool) (*exec.Cmd, error) {
	for _, from := range []string{os.Getenv("VISUAL"), os.Getenv("EDITOR")} {
		if editor == "" {
			editor = strings.TrimSpace(from)
		}
	}
	var c *exec.Cmd
	switch {
	case editor == "" && runtime.GOOS == "windows":
		c = exec.Command("notepad.exe", at)
	case editor == "":
		c = exec.Command("vi", at)
	case runtime.GOOS == "windows":
		words := editorWords(editor)
		if len(words) == 0 {
			return nil, errors.New("the editor is not named")
		}
		c = exec.Command(words[0], append(words[1:], at)...)
	default:
		// As git does it: a command of the shell, with the file as its argument.
		c = exec.Command("sh", "-c", editor+` "$@"`, editor, at)
	}
	c.Stdin, c.Stdout, c.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	if stdinTaken {
		// The password came that way: the person is at the terminal.
		c.Stdin = nil
		if tty, err := os.Open("/dev/tty"); err == nil {
			c.Stdin = tty
		}
	}
	return c, nil
}

// editorWords cuts a command of Windows into its words; one in double quotes
// may have spaces in it, and so may the whole of it when it is a file.
func editorWords(s string) []string {
	if st, err := os.Stat(s); err == nil && !st.IsDir() {
		return []string{s}
	}
	var (
		out    []string
		word   strings.Builder
		quoted bool
		begun  bool
	)
	for _, r := range s {
		switch {
		case r == '"':
			quoted, begun = !quoted, true
		case (r == ' ' || r == '\t') && !quoted:
			if begun {
				out = append(out, word.String())
				word.Reset()
			}
			begun = false
		default:
			word.WriteRune(r)
			begun = true
		}
	}
	if begun {
		out = append(out, word.String())
	}
	return out
}

func enterPressed(in io.Reader) <-chan struct{} {
	c := make(chan struct{})
	go func() {
		_, _ = bufio.NewReader(in).ReadString('\n')
		close(c)
	}()
	return c
}

// ─────────────────── the editing ───────────────────

// editing is one run of `filex coedit edit`: the session on one side, the
// working file on the other, and one goroutine (do) that carries between them.
type editing struct {
	file *sharedFile
	home string
	out  io.Writer // what the person is told
	run  func(at string) (*exec.Cmd, error)
	// enter waits for the person at the terminal; nil without one.
	enter func() <-chan struct{}
	look  time.Duration // between two looks at the file
	again time.Duration // between two attempts to get back in

	s    *coeditclient.Session
	w    *workFile
	dir  *workDir
	held []string // told once the editor has given the terminal back
	hold bool

	dirty   bool // something was changed since the last save began
	mine    bool // and some of it here
	touched bool // something ever was, here
	saving  bool
	saved   chan saveDone
	saveErr error
	retry   time.Time // not before, after a save that failed
	broken  string    // what the last look found wrong with the file
	over    error     // the session ended, and there was none since
	alone   bool      // the person knows what that means
}

type saveDone struct {
	res coeditclient.Saved
	err error
	s   *coeditclient.Session
}

func (e *editing) say(format string, a ...any) {
	line := visible(fmt.Sprintf(format, a...))
	if e.hold {
		e.held = append(e.held, line)
		return
	}
	fmt.Fprintln(e.out, line)
}

func (e *editing) release() {
	e.hold = false
	for _, l := range e.held {
		fmt.Fprintln(e.out, l)
	}
	e.held = nil
}

func (e *editing) do(ctx context.Context) error {
	s, err := e.file.join(ctx)
	if err != nil {
		return e.file.joinErr(err)
	}
	e.s = s
	defer func() { leaveNow(ctx, e.s) }()
	if !s.Me().CanEdit {
		return fmt.Errorf("you may read %s, not change it; `filex coedit watch` follows what is changed in it", e.file.remote)
	}
	rp, err := cliclient.ParseRemotePath(e.file.remote)
	if err != nil {
		return err
	}
	name := localName(rp.Base())
	if e.dir, err = newWorkDir(filepath.Join(e.home, "edit"), workFrom{
		Name: name, Server: e.file.api.BaseURL, Remote: e.file.remote, Root: e.file.root,
	}); err != nil {
		return err
	}
	defer func() {
		if err := e.dir.Remove(); err != nil {
			fmt.Fprintf(e.out, "warning: the readable copy could not be deleted: %v\n", err)
		}
	}()
	e.dir.Sent(s.Text())
	if e.w, err = newWorkFile(filepath.Join(e.dir.path, name), s.Text()); err != nil {
		return err
	}
	for _, m := range s.Members() {
		e.say("%s is in it too%s", m.Name, readsOnly(m))
	}
	e.say("while you edit it, the text is a readable file on this computer: %s", e.w.path)

	// ⚠ Before the editor starts. Ctrl-C is the editor's: the terminal sends it
	// to both, and here it would throw away what is open there.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, terminate, syscall.SIGHUP)
	defer signal.Stop(signals)

	c, err := e.run(e.w.path)
	if err != nil {
		return err
	}
	began := time.Now()
	if err := c.Start(); err != nil {
		return fmt.Errorf("the editor could not be started: %w", err)
	}
	e.hold = e.enter != nil
	left := make(chan error, 1)
	go func() { left <- c.Wait() }()
	failed := e.follow(ctx, signals, left, c, began)
	e.release()
	return e.finish(signals, failed)
}

// follow carries until the editor is done, and answers what was wrong with it.
func (e *editing) follow(ctx context.Context, signals <-chan os.Signal, left <-chan error, c *exec.Cmd, began time.Time) error {
	e.saved = make(chan saveDone, 1)
	tick := time.NewTicker(e.look)
	defer tick.Stop()
	var (
		enter <-chan struct{}
		next  time.Time // to get back in
	)
	for {
		done := e.s.Done()
		if e.over != nil {
			done = nil
		}
		select {
		case <-tick.C:
			e.exchange(false)
			if e.over != nil && !next.IsZero() && time.Now().After(next) {
				next = time.Now().Add(e.again)
				if e.rejoin(ctx) {
					next = time.Time{}
				}
			}
		case <-e.s.Ready():
			e.exchange(false)
		case d := <-e.saved:
			e.landed(d)
		case <-done:
			e.exchange(false)
			e.over = e.s.Err()
			if e.comesBack() {
				next = time.Now().Add(min(e.again, 2*time.Second))
			} else {
				e.staysHere()
			}
		case err := <-left:
			left = nil
			e.exchange(true)
			if err == nil && e.enter != nil && time.Since(began) < 2*time.Second && !e.touched {
				e.release()
				e.say("The editor returned at once. If it has the file open in a window, go on there, and press Enter here once you have closed it.")
				enter = e.enter()
				continue
			}
			return err
		case <-enter:
			return nil
		case sig := <-signals:
			if sig == os.Interrupt && left != nil {
				continue
			}
			if left != nil {
				_ = c.Process.Kill()
			}
			return nil
		case <-ctx.Done():
			if left != nil {
				_ = c.Process.Kill()
			}
			return nil
		}
	}
}

// exchange sends what was saved in the editor, and writes what the others
// changed into the file.
func (e *editing) exchange(final bool) {
	op, err := e.w.look(final)
	switch {
	case err != nil && err.Error() != e.broken:
		e.broken = err.Error()
		e.say("%v", err)
	case err == nil:
		e.broken = ""
	}
	if op != nil {
		e.dirty, e.mine, e.touched = true, true, true
		if err := e.s.AppendText(op); err != nil && e.over == nil {
			e.over = err
		}
		if e.over != nil {
			e.staysHere()
		}
	}
	for _, en := range e.s.Entries() {
		switch en.Kind {
		case "text":
			e.dirty = true
			if err := e.w.theirs(en.Op); err != nil {
				e.over = err
			}
		case "join":
			if en.Member != nil && en.Client != e.s.Me().Client {
				e.say("%s is in it too%s", en.Member.Name, readsOnly(*en.Member))
			}
		case "rekey":
			e.say("the password of the encrypted folder is being changed: what you have is saved now, and this session ends then")
			op = textot.Op{}
		}
	}
	if err := e.w.write(); err != nil {
		e.say("what the others changed could not be written into the file: %v", err)
	}
	if !e.mine && !e.saving {
		e.dir.Sent(e.w.last()) // the others' part of it is the server's
	}
	if op != nil || (e.mine && e.saveErr != nil && !final && time.Now().After(e.retry)) {
		e.save()
	}
}

// save saves the session's text on the server, in the background.
func (e *editing) save() {
	if e.saving || e.over != nil {
		return // landed looks again
	}
	e.saving = true
	d := saveDone{s: e.s}
	e.dirty, e.mine = false, false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		d.res, d.err = d.s.Save(ctx)
		e.saved <- d
	}()
}

func (e *editing) landed(d saveDone) {
	e.saving = false
	if d.err != nil {
		e.dirty, e.mine = true, true
		if e.saveErr == nil || e.saveErr.Error() != d.err.Error() {
			e.say("it is not saved on the server yet: %v", d.err)
		}
		e.saveErr, e.retry = d.err, time.Now().Add(5*time.Second)
		return
	}
	e.saveErr = nil
	if d.res.Conflict != "" {
		e.say("somebody changed the file outside the editing: this text is saved beside it, as %s", d.res.Conflict)
	}
	if e.mine {
		e.save()
	}
}

// staysHere says once that nothing is sent any more.
func (e *editing) staysHere() {
	if !e.alone {
		e.alone = true
		e.say("%v. What you save from now on stays on this computer; you are told where at the end.", e.over)
	}
}

// comesBack: the session is gone, and another one can take its place without
// anything lost.
func (e *editing) comesBack() bool {
	if e.mine || e.saving {
		return false
	}
	var ended *coeditclient.EndedError
	if errors.As(e.over, &ended) {
		return ended.Reason == "timeout" || ended.Reason == "closed" || ended.Reason == "gone"
	}
	return apiCode(e.over) == "coedit_log_full"
}

// rejoin gets back in. What was sent is all saved then, so the working file is
// the file as it was, and what is different now others did.
func (e *editing) rejoin(ctx context.Context) bool {
	if e.mine || e.w.half != nil {
		return false // something was saved meanwhile, with no session to send it to
	}
	jctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	s, err := e.file.join(jctx)
	if err != nil {
		return false
	}
	if !s.Me().CanEdit {
		leaveNow(ctx, s)
		return false
	}
	leaveNow(ctx, e.s)
	e.s, e.over, e.dirty = s, nil, false
	e.w.ahead = textot.Diff(e.w.last(), s.Text())
	return true
}

// finish sends and saves the last of it, and keeps what cannot be.
func (e *editing) finish(signals <-chan os.Signal, failed error) error {
	e.exchange(true)
	for tries := 0; tries < 2 && (e.saving || (e.dirty && e.over == nil)); {
		if !e.saving {
			e.save()
		}
		select {
		case d := <-e.saved:
			e.landed(d)
		case <-signals:
			tries, e.mine, e.saveErr = 2, true, errors.New("interrupted")
		}
		if e.saveErr != nil {
			tries++
		}
	}
	why := e.saveErr
	if why == nil {
		why = e.over
	}
	if e.broken != "" {
		why = errors.New(e.broken)
	}
	if e.broken == "" && !e.mine {
		if failed != nil {
			return fmt.Errorf("the editor: %w", failed)
		}
		fmt.Fprintf(e.out, "done: %s\n", e.file.remote)
		return nil
	}
	at, err := e.keep()
	if err != nil {
		// The working file is the only copy: it stays.
		e.dir.release()
		e.dir = &workDir{path: filepath.Join(e.dir.path, "none"), release: func() {}}
		return fmt.Errorf("not saved on the server (%v), and it could not be put aside either (%w): the text is in %s", why, err, e.w.path)
	}
	return fmt.Errorf("not saved on the server (%v): your text is in %s", why, at)
}

// keep puts the text aside: encrypted when it comes from an encrypted folder.
func (e *editing) keep() (string, error) {
	text, err := os.ReadFile(e.w.path)
	if err != nil {
		return "", err
	}
	var sealed e2eview.Sealed
	if e.file.root != "" {
		if sealed = e.file.view.Sealed(e.file.remote); sealed == nil {
			return "", errors.New("its folder is locked")
		}
	}
	return putAside(filepath.Join(e.home, "unsaved"), filepath.Base(e.w.path), sealed, text)
}
