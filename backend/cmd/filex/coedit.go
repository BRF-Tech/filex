package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/coeditclient"
	"github.com/brf-tech/filex/backend/internal/e2eview"
)

// `filex coedit` is editing a file together with the people who have it open in
// the browser: internal/coeditclient is the member of the session, and here is
// what a terminal shows of it.

func coeditCmd() *cobra.Command {
	opts := &clientOpts{}
	c := &cobra.Command{
		Use:   "coedit",
		Short: "Edit a file together with the people who have it open",
		Long: `Edit a file of a filex server together with the people who have it open there.

  filex coedit status docs://notes/plan.md    who is editing it
  filex coedit open   docs://notes/plan.md    open it in the browser
  filex coedit watch  docs://notes/plan.md    follow what they change
  filex coedit edit   docs://notes/plan.md    edit it in an editor here

watch and edit are for text. An Office document or a drawing is edited together
in the browser: open opens it there, status and watch say who is in it.

The connection is the one ` + "`filex client`" + ` uses.`,
	}
	c.PersistentFlags().StringVar(&opts.url, "url", "", "filex server URL (default: $FILEX_URL or ~/.filex/cli.yaml)")
	c.PersistentFlags().StringVar(&opts.token, "token", "", "API or session token (default: $FILEX_TOKEN, else the saved session)")
	opts.tls.persistentFlagOn(c)
	c.AddCommand(coeditStatusCmd(opts), coeditOpenCmd(opts), coeditWatchCmd(opts), coeditEditCmd(opts))
	return c
}

// ─────────────────── the file ───────────────────

// secretFlags are how an encrypted folder is opened.
type secretFlags struct{ recovery, fromStdin bool }

func (f *secretFlags) on(c *cobra.Command) {
	c.Flags().BoolVar(&f.recovery, "recovery-key", false, "an encrypted folder: open it with its recovery key instead of the password")
	c.Flags().BoolVar(&f.fromStdin, "password-stdin", false, "an encrypted folder: read the password (or recovery key) from the first line of stdin")
}

// sharedFile is a file to edit together.
type sharedFile struct {
	api    *cliclient.Client
	remote string // as the person names it
	stored string // as the server does
	// view holds the key of the encrypted folder it is in; nil in another
	// folder, and when the key was not needed.
	view *e2eview.View
	root string // that folder
}

func (f *sharedFile) close() {
	if f.view != nil {
		f.view.Close()
	}
}

// findShared looks the file up. The secret of an encrypted folder is asked for
// when the file's text is wanted, and when its name is one only the key can
// tell.
func findShared(cmd *cobra.Command, opts *clientOpts, remote string, sec secretFlags, text bool) (*sharedFile, error) {
	ctx := cmd.Context()
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	if rp.IsRoot() {
		return nil, errors.New("name a file, like docs://notes/plan.md")
	}
	api, err := opts.api(true)
	if err != nil {
		return nil, err
	}
	f := &sharedFile{api: api, remote: rp.String(), stored: rp.String()}
	root := ""
	st, err := api.StatPath(ctx, f.remote)
	switch {
	case err == nil && st.IsDir:
		return nil, fmt.Errorf("%s is a folder", f.remote)
	case err == nil && st.E2EUnknown:
		return nil, e2eview.ErrUnknown
	case err == nil:
		root = st.E2ERoot
		if root == "" || !text {
			return f, nil
		}
	default:
		// In a folder with encrypted names the server knows nothing by this one.
		if root = encryptedAbove(ctx, api, rp); root == "" {
			return nil, authHint(fmt.Errorf("%s: %w", f.remote, err))
		}
	}
	secret, err := secretOf(cmd, sec.recovery, sec.fromStdin)(root)
	if err != nil {
		return nil, err
	}
	view := e2eview.New(api, e2eview.Config{})
	if _, err := view.Unlock(ctx, root, secret); err != nil {
		view.Close()
		return nil, unlockErr(root, err)
	}
	f.view, f.root = view, root
	tidyWork(cmd, f)
	if f.stored, _, err = view.Where(ctx, f.remote); err != nil {
		f.close()
		return nil, fmt.Errorf("%s: %w", f.remote, err)
	}
	return f, nil
}

// encryptedAbove is the encrypted folder the nearest folder above rp that the
// server knows is in, "" for none.
func encryptedAbove(ctx context.Context, api *cliclient.Client, rp cliclient.RemotePath) string {
	for !rp.IsRoot() {
		rp = rp.Dir()
		if res, err := api.List(ctx, rp.String()); err == nil {
			return res.E2ERoot
		}
	}
	return ""
}

// join becomes a member of the file's session, or starts it.
func (f *sharedFile) join(ctx context.Context) (*coeditclient.Session, error) {
	o := coeditclient.Options{Client: f.api, Path: f.stored}
	if f.view != nil {
		var err error
		if o.FolderKey, o.PreviousKey, err = f.view.Key(f.remote); err != nil {
			return nil, err
		}
		defer clear(o.FolderKey)
		defer clear(o.PreviousKey)
	}
	return coeditclient.Join(ctx, o)
}

func apiCode(err error) string {
	var ae *cliclient.APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

// joinErr says why the text cannot be edited together.
func (f *sharedFile) joinErr(err error) error {
	var ae *cliclient.APIError
	switch code := apiCode(err); {
	case errors.Is(err, coeditclient.ErrNotText), code == "coedit_not_text":
		return fmt.Errorf("%s is not a text; `filex coedit open` opens it in the browser", f.remote)
	case errors.As(err, &ae) && (code == "coedit_locked" || code == "coedit_too_large" || code == "coedit_nothing_to_watch"):
		return fmt.Errorf("%s: %s", f.remote, ae.Message)
	}
	return authHint(fmt.Errorf("%s: %w", f.remote, err))
}

// address is the page of the file in the web app.
//
// ⚠ A file whose name the server does not know is named as the server stores
// it, and its type is not said: an address ends up in histories and logs.
func (f *sharedFile) address() string {
	q := "path=" + url.QueryEscape(f.stored)
	if f.stored == f.remote {
		q += "&type=" + url.QueryEscape(strings.ToLower(strings.TrimPrefix(path.Ext(f.stored), ".")))
	}
	return strings.TrimRight(f.api.BaseURL, "/") + "/drive/files/edit?" + q + "&mode=edit"
}

// leaveNow leaves, however the command ends.
func leaveNow(ctx context.Context, s *coeditclient.Session) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = s.Leave(ctx)
}

// ─────────────────── status ───────────────────

func coeditStatusCmd(opts *clientOpts) *cobra.Command {
	var (
		asJSON bool
		sec    secretFlags
	)
	c := &cobra.Command{
		Use:   "status <file>",
		Short: "Who is editing a file together",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := findShared(cmd, opts, args[0], sec, false)
			if err != nil {
				return err
			}
			defer f.close()
			st, err := coeditclient.StatusOf(cmd.Context(), f.api, f.stored)
			if err != nil {
				return f.joinErr(err)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if st.Members == nil {
					st.Members = []coeditclient.Member{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(st)
			}
			clean := cleaner(out)
			switch {
			case st.Active:
				fmt.Fprintf(out, "%s is being edited in %s\n", f.remote, appName(st.App))
				for _, m := range st.Members {
					fmt.Fprintf(out, "  %s%s\n", clean(m.Name), readsOnly(m))
				}
			case st.Unsaved:
				fmt.Fprintf(out, "nobody is editing %s now; there are changes that were not saved, and whoever opens it next finds them\n", f.remote)
			default:
				fmt.Fprintf(out, "nobody is editing %s\n", f.remote)
			}
			if st.SavedAt > 0 {
				by := ""
				if st.SavedBy != "" {
					by = " by " + clean(st.SavedBy)
				}
				fmt.Fprintf(out, "saved %s%s\n", time.UnixMilli(st.SavedAt).Format("2006-01-02 15:04:05"), by)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the answer as JSON")
	sec.on(c)
	return quiet(c)
}

func readsOnly(m coeditclient.Member) string {
	if m.CanEdit {
		return ""
	}
	return " (reads)"
}

func appName(app string) string {
	if app == coeditclient.TextApp {
		return "the text editor"
	}
	return "the app " + app
}

// cleaner is for texts and names of other people: on a terminal, what is not to
// be seen in them is not sent to it, since it would be obeyed.
func cleaner(w io.Writer) func(string) string {
	if f, ok := w.(*os.File); !ok || !term.IsTerminal(int(f.Fd())) {
		return func(s string) string { return s }
	}
	return visible
}

func visible(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\t' && r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return unicode.ReplacementChar
		}
		return r
	}, s)
}

// ─────────────────── open ───────────────────

func coeditOpenCmd(opts *clientOpts) *cobra.Command {
	var (
		show bool
		sec  secretFlags
	)
	c := &cobra.Command{
		Use:   "open <file>",
		Short: "Open a file in the browser, to edit it together there",
		Long: `Open a file in the browser, in the app that edits it there. The address is
printed as well. Whoever follows it signs in, and gives the password of an
encrypted folder: neither is in it.

Without a desktop to open a browser on, the address is only printed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := findShared(cmd, opts, args[0], sec, false)
			if err != nil {
				return err
			}
			defer f.close()
			fmt.Fprintln(cmd.OutOrStdout(), f.address())
			if show {
				return nil
			}
			if err := openBrowser(f.address()); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "no browser was opened (%v)\n", err)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&show, "print", false, "only print the address")
	sec.on(c)
	return quiet(c)
}

// openBrowser hands an address to the desktop, and does not wait for what it
// makes of it.
func openBrowser(address string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	case "darwin":
		c = exec.Command("open", address)
	default:
		// ⚠ Without a display xdg-open starts a browser of the terminal, which
		// takes the terminal and waits.
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("there is no desktop here")
		}
		c = exec.Command("xdg-open", address)
	}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

// ─────────────────── watch ───────────────────

// watchEvent is one line of `filex coedit watch --json`.
type watchEvent struct {
	Event string    `json:"event"` // waiting, text, change, join, leave, saved, app, end
	At    time.Time `json:"at"`
	By    string    `json:"by,omitempty"`
	Text  *string   `json:"text,omitempty"` // text: the whole of it
	Line  int       `json:"line,omitempty"` // change: the first line, from 1
	Old   []string  `json:"old,omitempty"`  // change: the lines that were there
	New   []string  `json:"new,omitempty"`  // and the ones that are
	App   string    `json:"app,omitempty"`
	Why   string    `json:"why,omitempty"`
}

type watcher struct {
	file  *sharedFile
	emit  func(watchEvent)
	every time.Duration // between two questions to the server
}

func coeditWatchCmd(opts *clientOpts) *cobra.Command {
	var (
		asJSON bool
		sec    secretFlags
	)
	c := &cobra.Command{
		Use:   "watch <file>",
		Short: "Follow what people change in a file",
		Long: `Follow what people change in a file, until Ctrl-C.

Of a text, its text is printed and then every change to it: who, at which line,
the lines that were there and the lines that are. Of an Office document or a
drawing, who comes, who goes and who saves.

Watching starts no editing and keeps nobody out: while nobody is editing the
file, it waits.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f, err := findShared(cmd, opts, args[0], sec, true)
			if err != nil {
				return err
			}
			defer f.close()
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, terminate)
			defer stop()
			out := cmd.OutOrStdout()
			w := &watcher{file: f, every: 3 * time.Second, emit: func(e watchEvent) { printWatch(out, e) }}
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetEscapeHTML(false)
				w.emit = func(e watchEvent) { _ = enc.Encode(e) }
			}
			err = w.run(ctx)
			if ctx.Err() != nil {
				return nil
			}
			return err
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON object per line")
	sec.on(c)
	return quiet(c)
}

func (w *watcher) say(e watchEvent) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	w.emit(e)
}

// run asks who is editing, and follows a text from inside its session while
// somebody else is in it.
//
// ⚠ Never the first in, and never the last: this member may be one that may
// change the file, and then a session it is alone in keeps every other program
// from opening it.
func (w *watcher) run(ctx context.Context) error {
	var (
		was  coeditclient.Status
		said bool
	)
	for {
		st, err := coeditclient.StatusOf(ctx, w.file.api, w.file.stored)
		var ae *cliclient.APIError
		if errors.As(err, &ae) && ae.Status < 500 && ae.Status != 429 {
			return w.file.joinErr(err)
		}
		if err == nil {
			if st.Active && st.App == coeditclient.TextApp {
				followed, err := w.text(ctx)
				if err != nil {
					return err
				}
				st, was = coeditclient.Status{SavedAt: st.SavedAt}, coeditclient.Status{}
				said = said && !followed
			} else {
				w.compare(was, st)
			}
			if !st.Active && (!said || was.Active) {
				w.say(watchEvent{Event: "waiting"})
			}
			was, said = st, true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(w.every):
		}
	}
}

// compare tells what happened between two answers of the server.
func (w *watcher) compare(was, st coeditclient.Status) {
	if st.Active && !was.Active {
		w.say(watchEvent{Event: "app", App: st.App})
	}
	in := func(all []coeditclient.Member, m coeditclient.Member) bool {
		return slices.ContainsFunc(all, func(o coeditclient.Member) bool { return o.User == m.User && o.Name == m.Name })
	}
	for _, m := range st.Members {
		if !in(was.Members, m) {
			w.say(watchEvent{Event: "join", By: m.Name})
		}
	}
	for _, m := range was.Members {
		if !in(st.Members, m) {
			w.say(watchEvent{Event: "leave", By: m.Name})
		}
	}
	if was.Active && st.SavedAt > was.SavedAt {
		w.say(watchEvent{Event: "saved", By: st.SavedBy, At: time.UnixMilli(st.SavedAt)})
	}
}

// text follows the session of a text until nobody else is in it. Not followed:
// they were gone before this member was in.
func (w *watcher) text(ctx context.Context) (followed bool, err error) {
	s, err := w.file.join(ctx)
	if apiCode(err) == "coedit_nothing_to_watch" {
		return false, nil
	}
	if err != nil {
		return false, w.file.joinErr(err)
	}
	defer leaveNow(ctx, s)
	names := map[string]string{}
	others := s.Members()
	if len(others) == 0 {
		return false, nil
	}
	shown := s.Text()
	w.say(watchEvent{Event: "text", Text: &shown})
	for _, m := range others {
		names[m.Client] = m.Name
		w.say(watchEvent{Event: "join", By: m.Name})
	}

	// Typing is a change for every key: one person's are told together, once
	// they pause or another begins.
	var (
		by    string
		since time.Time
		pause = time.NewTicker(300 * time.Millisecond)
	)
	defer pause.Stop()
	told := func(now string) {
		if now != shown {
			e := lineChange(shown, now)
			e.By = names[by]
			w.say(e)
			shown = now
		}
	}
	text := shown
	for {
		for _, e := range s.Entries() {
			if e.Kind == "text" {
				if e.Client != by {
					told(text)
				}
				if text, err = e.Op.Apply(text); err != nil {
					return true, err
				}
				by, since = e.Client, time.Now()
				continue
			}
			told(text)
			switch e.Kind {
			case "join":
				if e.Member != nil && e.Client != s.Me().Client {
					names[e.Client] = e.Member.Name
					w.say(watchEvent{Event: "join", By: e.Member.Name, At: e.At})
				}
			case "leave":
				w.say(watchEvent{Event: "leave", By: names[e.Client], At: e.At})
			case "saved":
				w.say(watchEvent{Event: "saved", By: names[e.Client], At: e.At})
			}
		}
		if len(s.Members()) == 0 {
			told(text)
			return true, nil
		}
		select {
		case <-s.Ready():
		case <-pause.C:
			if time.Since(since) > time.Second {
				told(text)
			}
		case <-s.Done():
			told(text)
			var ended *coeditclient.EndedError
			if errors.As(s.Err(), &ended) && ended.Reason != "revoked" && ended.Reason != "rekeyed" {
				w.say(watchEvent{Event: "end", Why: ended.Reason})
				return true, nil // and whoever begins again is followed again
			}
			return true, s.Err()
		case <-ctx.Done():
			return true, ctx.Err()
		}
	}
}

// lineChange is the lines that differ, from the first to the last.
func lineChange(old, now string) watchEvent {
	a, b := strings.Split(old, "\n"), strings.Split(now, "\n")
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	end := 0
	for end < len(a)-start && end < len(b)-start && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	return watchEvent{Event: "change", Line: start + 1, Old: a[start : len(a)-end], New: b[start : len(b)-end]}
}

func printWatch(out io.Writer, e watchEvent) {
	clean := cleaner(out)
	who := clean(e.By)
	if who == "" {
		who = "somebody"
	}
	say := func(format string, a ...any) {
		fmt.Fprintf(out, "[%s] %s\n", e.At.Format("15:04:05"), fmt.Sprintf(format, a...))
	}
	switch e.Event {
	case "waiting":
		say("nobody is editing it; waiting")
	case "app":
		say("it is being edited in %s", appName(e.App))
	case "text":
		fmt.Fprintln(out, strings.TrimSuffix(clean(*e.Text), "\n"))
	case "change":
		say("%s changed line %d", who, e.Line)
		for _, l := range e.Old {
			fmt.Fprintln(out, "- "+clean(l))
		}
		for _, l := range e.New {
			fmt.Fprintln(out, "+ "+clean(l))
		}
	case "join":
		say("%s is in it", who)
	case "leave":
		say("%s left", who)
	case "saved":
		say("%s saved it", who)
	case "end":
		say("the session ended (%s)", e.Why)
	}
}
