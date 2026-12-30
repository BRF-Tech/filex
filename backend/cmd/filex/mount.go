// mount.go wires the `filex mount` subcommand: a remote filex server, attached
// to a folder on this machine.
//
// It is the third answer to "let me use filex as a drive", and the one that
// works from anywhere: NFS needs a LAN, SFTP needs sshfs or WinFsp installed
// and configured, and this needs the same HTTPS and the same session token the
// web app already uses. Authentication, ACLs, the tenant scope and reach
// through whatever proxy sits in between all come for free, because underneath
// it is the REST API.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/holdoff"
	"github.com/brf-tech/filex/backend/internal/mountctl"
	"github.com/brf-tech/filex/backend/internal/mountdav"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountsmb"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
	"github.com/brf-tech/filex/backend/internal/mountvia"
	"github.com/brf-tech/filex/backend/internal/osmount"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/version"
)

type mountOpts struct {
	client      *clientOpts
	control     bool // a program started it (--control)
	remote      string
	readOnly    bool
	blockSize   int64
	cacheBlocks int
	attrTTL     time.Duration
	spoolDir    string
	locks       string
	debug       bool
	via         string
	noOSMount   bool

	unlock       []string
	fromStdin    bool
	recovery     bool
	encryptedRaw bool

	// events is where --json writes; nil without it. ended is closed when
	// whoever started a --control mount is gone.
	events io.Writer
	ended  <-chan struct{}
	// holdOff: a shutdown of the computer waits for uploads.
	holdOff bool
	begin   func() // starts to look, once every password is read
	// ask reads one folder's secret; nil asks nobody (secretOf).
	ask func(remote string) (mountunlock.Secret, error)
}

func mountCmd() *cobra.Command {
	o := &mountOpts{client: &clientOpts{}}

	var asJSON, control bool

	cmd := &cobra.Command{
		Use:   "mount [<mountpoint>]",
		Short: "Mount a remote filex server as a folder on this machine",
		Long: `Mount a remote filex server as a folder.

Nothing is copied to this machine except a bounded read cache, so a mount opens
one file out of a hundred thousand without downloading the rest. That is the
difference from ` + "`filex sync`" + `, which keeps a folder on disk and is still the
right answer when you want the files when you are offline.

Examples:
  filex mount ~/filex                       # every storage you can see
  filex mount --remote docs:// ~/docs       # one storage
  filex mount --remote 'docs://projects/acme' --read-only ~/acme
  filex mount                               # the first free drive letter, or a folder in ~/filex-drives
  filex mount Z:                            # Windows: a drive letter

Nothing has to be installed. --via auto takes the first of these that works:
  fuse  a file system driver: FUSE on Linux, WinFsp on Windows if it is there
  smb   the system's own network drive, over SMB: Windows 11 24H2 or later, and
        macOS
  dav   the same over WebDAV (Windows opens no file over 50 MB there unless an
        administrator raises that limit)
smb and dav are connected to a server inside this command that only this
computer can reach.

An end-to-end encrypted folder is listed, and its files do not open until its
password is given:
  filex mount --unlock docs://Accounts Z:
It stays open while the mount is up. The key is only in the memory of this
command: nothing here remembers the password. While it runs, another terminal
opens and closes them:
  filex mount status
  filex mount unlock Z: docs://Accounts
  filex mount lock Z: docs://Accounts
(A folder that is itself called status is ./status.)

A file is uploaded when the program that wrote it closes it. "filex mount status"
says what has not arrived yet, and "filex mount status --wait" waits for it.
While something is being uploaded, Windows and Linux with systemd are asked to
hold off a shutdown (--warn-shutdown=false asks for nothing).

Stop the mount with Ctrl-C or by unmounting it. If the process is killed or the
computer stops, a second small filex process detaches the drive, and what was not
uploaded yet stays on this computer: the next mount says so, and
"filex mount recover" uploads it, saves it elsewhere or deletes it.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mountpoint := ""
			if len(args) == 1 {
				mountpoint = args[0]
			}
			if o.recovery && len(o.unlock) == 0 {
				return errors.New("--recovery-key says what --unlock asks for: name the folder with --unlock")
			}
			o.ask = secretOf(cmd, o.recovery, o.fromStdin)
			if asJSON || control {
				o.events = cmd.OutOrStdout()
			}
			if control {
				in, ended := cmd.InOrStdin(), make(chan struct{})
				o.ended = ended
				o.begin = func() {
					go func() {
						_, _ = io.Copy(io.Discard, in)
						close(ended)
					}()
				}
			}
			o.control = control
			err := o.run(cmd.Context(), mountpoint)
			if err != nil {
				o.emit(mountEvent{Event: "failed", Code: mountFailure(err), Message: err.Error()})
			}
			return err
		},
	}

	f := cmd.Flags()
	// The same connection resolution `filex client` uses — flags, then
	// FILEX_URL/FILEX_TOKEN, then ~/.filex/cli.yaml. A mount that needed its
	// own login would be a second place for a token to go stale.
	f.StringVar(&o.client.url, "url", "", "filex server URL (default: $FILEX_URL or ~/.filex/cli.yaml)")
	f.StringVar(&o.client.token, "token", "", "API or session token (default: $FILEX_TOKEN, else the session ~/.filex/cli.yaml saved for this server URL)")
	o.client.tls.flagOn(cmd)
	f.StringVar(&o.remote, "remote", "", "what to mount: empty for every storage, `docs://` for one, `docs://sub/dir` for a subtree")
	f.BoolVar(&o.readOnly, "read-only", false, "refuse every write through this mount")
	f.Int64Var(&o.blockSize, "block-size", 4<<20, "read granularity in bytes")
	f.IntVar(&o.cacheBlocks, "cache-blocks", 64, "how many blocks to keep in memory")
	f.DurationVar(&o.attrTTL, "attr-ttl", 5*time.Second, "how long a listing is trusted before it is re-fetched")
	f.StringVar(&o.spoolDir, "spool-dir", "", "where in-flight writes are spooled (default: ~/.filex/unsaved)")
	f.StringVar(&o.locks, "locks", "documents", "which files others see as being edited while a program has them open for writing: documents (Office, OpenDocument and the like), all, or off")
	f.StringVar(&o.via, "via", mountvia.Auto, "how to attach it: auto, fuse (WinFsp on Windows), smb or dav")
	f.BoolVar(&o.noOSMount, "no-os-mount", false, "do not attach it: serve it over WebDAV on this machine and print the address for a WebDAV client")
	f.StringArrayVar(&o.unlock, "unlock", nil, "open this end-to-end encrypted folder with its password, which is asked for (docs://Accounts; repeatable)")
	f.BoolVar(&o.recovery, "recovery-key", false, "unlock with the recovery key instead of the password")
	f.BoolVar(&o.fromStdin, "password-stdin", false, "read the password (or recovery key) from stdin, one line for each --unlock, in that order")
	f.BoolVar(&o.encryptedRaw, "encrypted-raw", false, "show encrypted folders that are not unlocked as the server holds them, key file and all, to back them up encrypted")
	f.BoolVar(&o.holdOff, "warn-shutdown", true, "while files are being uploaded, ask the system to hold off a shutdown and to say why (Windows, and Linux with systemd)")
	f.BoolVar(&o.debug, "debug", false, "log every filesystem call")
	f.BoolVar(&asJSON, "json", false, "print one JSON event per line on stdout instead of the plain lines (for programs)")
	f.BoolVar(&control, "control", false, "for a program that starts this command: --json, and the drive is detached when stdin ends")
	cmd.AddCommand(mountStatusCmd(), mountUnlockCmd(), mountLockCmd(), mountRecoverCmd())
	return quiet(cmd)
}

// howTo is what a terminal adds to a notice: the commands. at is where the
// drive is, "" while it cannot be asked.
func howTo(lang, at string, n mountfs.Notice) (out []string) {
	add := func(code string, vars srvtext.Vars) {
		out = append(out, srvtext.Text(lang, "server.mount."+code, vars))
	}
	switch {
	case n.Copy != "" && n.Sealed:
		add("kept_at_encrypted", srvtext.Vars{"file": n.Copy})
	case n.Copy != "":
		add("kept_at", srvtext.Vars{"file": n.Copy})
	}
	if n.Kind == mountfs.NoticeKeptHere || slices.Contains(n.Actions, mountfs.ActionRecover) {
		add("recover_how", srvtext.Vars{"command": "filex mount recover"})
	}
	if at != "" && (n.Kind == mountfs.NoticeLocked || n.Kind == mountfs.NoticeKeyChanged) {
		add("unlock_how", srvtext.Vars{"command": unlockCommand(at, n.Folder)})
	}
	return out
}

func (o *mountOpts) run(ctx context.Context, mountpoint string) error {
	api, err := o.client.api(true)
	if err != nil {
		return err
	}
	api.Program = "mount"

	locks, err := mountfs.ParseLockMode(o.locks)
	if err != nil {
		return err
	}
	computer, _ := os.Hostname()
	lang := syncLanguage(ctx, langWant(""), api)
	who, cancel := context.WithTimeout(ctx, 10*time.Second)
	account, accountName, err := api.Account(who)
	cancel()
	if err != nil && cliclient.IsUnauthorized(err) {
		return authHint(err)
	}
	say := func(msg string) {
		fmt.Fprintf(os.Stderr, "%s  %s\n", time.Now().Format("15:04:05"), msg)
	}

	cfg := mountfs.Config{
		Client:      api,
		Remote:      o.remote,
		ReadOnly:    o.readOnly,
		BlockSize:   o.blockSize,
		CacheBlocks: o.cacheBlocks,
		AttrTTL:     o.attrTTL,
		SpoolDir:    o.spoolDir,
		Server:      api.BaseURL,
		Account:     account,
		AccountName: accountName,
		Locks:       locks,
		Computer:    computer,
		Lang:        lang,
		Device:      cliclient.InstallID(),
		Notice:      func(n mountfs.Notice) { say(n.Text) },
	}
	folders := mountunlock.Of(&cfg, o.encryptedRaw)
	defer folders.Close() // after the last file is closed and every lock given back
	ctl := mountctl.NewServer()
	defer ctl.Close()
	over := make(chan struct{})
	defer close(over)
	var place atomic.Pointer[string] // where the drive is, once it can be asked
	cfg.Notice = func(n mountfs.Notice) {
		say(n.Text)
		if !o.control { // whoever started it with --control has buttons for that
			at := place.Load()
			if at == nil {
				at = new(string)
			}
			for _, l := range howTo(lang, *at, n) {
				say(l)
			}
		}
		ctl.Notice(n)
	}
	for _, at := range o.unlock {
		secret, err := o.ask(at)
		if err != nil {
			return err
		}
		root, _, err := folders.Unlock(ctx, at, secret)
		if err != nil {
			return unlockErr(at, err)
		}
		fmt.Fprintf(os.Stderr, "unlocked %s\n", root)
	}
	// In the window of this command, or in a program that watches the drive.
	folders.Shown(func() bool { return ctl.Watched() || (o.events == nil && term.IsTerminal(int(os.Stderr.Fd()))) })
	if o.begin != nil {
		o.begin()
	}
	fsys, err := mountfs.New(cfg)
	if err != nil {
		return err
	}
	folders.Mounted(fsys)

	// One request before mounting, so a wrong URL or an expired token is an
	// error message here rather than an unexplained I/O failure inside a
	// mounted directory a minute later.
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	_, probeErr := fsys.ReadDir(probeCtx, "/")
	cancel()
	if probeErr != nil {
		return authHint(fmt.Errorf("cannot read %s: %w", fsys.Describe(), probeErr))
	}

	dav := mountdav.Face{SpoolDir: o.spoolDir}
	via := o.via
	if o.noOSMount {
		dav.NoOS, via = true, mountvia.DAV
	}
	// Ctrl-C while the system is still connecting it must not leave it a drive
	// with nobody behind it.
	attaching, attached := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	srv, chosen, err := mountvia.Attach(attaching, via, []mountvia.Face{
		mountvia.Driver{},
		mountsmb.Face{},
		dav,
	}, mountvia.Request{
		FS:         fsys,
		Mountpoint: mountpoint,
		Label:      driveLabel(o.remote),
		Lang:       lang,
		Debug:      o.debug,
		Say:        cfg.Notice,
	})
	attached()
	if err != nil {
		if runtime.GOOS == "linux" {
			return fmt.Errorf("%w\nWithout a mount, `filex mount --no-os-mount` prints an address that a WebDAV client opens (Dolphin: webdav://)", err)
		}
		return err
	}
	where := srv.Where()

	for _, s := range chosen.Skipped {
		fmt.Fprintf(os.Stderr, "not via %s: %v\n", s.Via, s.Why)
	}
	// Who asks for the drive to be detached, and waits for it.
	detach := make(chan chan error)
	drive := &mountctl.Drive{
		FS: fsys, Folders: folders,
		Info: mountctl.Info{
			Path: srv.Path(), Where: where, Via: chosen.Via, Remote: o.remote, Server: api.BaseURL,
			Session:      mountctl.SessionMark(api.Token),
			LeavesCopies: srv.LeavesCopies(), ReadOnly: o.readOnly, Lang: lang,
			PID: os.Getpid(), Version: version.Version, Since: time.Now(),
		},
		Detach: func() error {
			done := make(chan error, 1)
			select {
			case detach <- done:
				return <-done
			case <-over:
				return nil
			}
		},
	}
	control, err := ctl.Serve(drive)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: `filex mount status`, `unlock` and `lock` will not find this drive: %v\n", err)
	} else {
		at := srv.Path()
		place.Store(&at)
	}

	if o.events != nil {
		ev := mountEvent{Event: "mounted", Info: &drive.Info, Control: control}
		for _, s := range chosen.Skipped {
			ev.Skipped = append(ev.Skipped, mountSkipped{s.Via, s.Why.Error()})
		}
		o.emit(ev)
	} else if o.noOSMount {
		fmt.Fprintf(os.Stdout, "%s is served on this machine at\n  %s\nStop it with Ctrl-C.\n", fsys.Describe(), where)
		if l, ok := srv.(interface{ LoginFile() string }); ok && l.LoginFile() != "" {
			fmt.Fprintf(os.Stdout, "The client asks for a user name and a password: they are the two lines of\n  %s\n(only your account can read it, and it is deleted when this command ends).\n", l.LoginFile())
		}
	} else {
		fmt.Fprintf(os.Stdout, "mounted %s at %s (via %s)\n%s\n", fsys.Describe(), where, chosen.Via, unmountHint(chosen.Via, srv.Path()))
	}
	if srv.LeavesCopies() {
		say(srvtext.Text(lang, "server.mount.leaves_copies", srvtext.Vars{"system": systemName()}))
	}

	// What takes the drive away if this process cannot.
	calledOff, err := osmount.Guard(srv.Left())
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: if this command is killed, the drive has to be detached by hand: %v\n", err)
	}
	detached := false
	defer func() {
		if detached {
			calledOff()
		}
	}()

	// Given back after the unmount, when the last file is closed.
	locking, unlock := context.WithCancel(context.WithoutCancel(ctx))
	unlocked := make(chan struct{})
	go func() {
		defer close(unlocked)
		fsys.KeepLocks(locking)
	}()
	defer func() {
		unlock()
		<-unlocked
	}()
	// What others do on the server meanwhile. Over before the unmount: it tells
	// the driver.
	following, unfollow := context.WithCancel(ctx)
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		fsys.Follow(following)
	}()
	// What an earlier mount left. It asks the server about each file, and the
	// drive is there meanwhile.
	told := make(chan struct{})
	go func() {
		defer close(told)
		fsys.TellLeft(following)
	}()
	stopFollowing := func() {
		unfollow()
		<-followed
		<-told
	}
	defer stopFollowing()

	// ⚠⚠ The unmount on the way out is not optional. A mount whose process died
	// without detaching leaves a directory where every `ls` hangs until somebody
	// runs fusermount by hand — and the person who hits that is rarely the
	// person who knows the command.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		srv.Wait()
		close(done)
	}()
	if o.holdOff {
		defer holdShutdown(fsys, lang, stop)()
	}

	var asked chan<- error
	select {
	case <-stop:
		if o.events == nil {
			fmt.Fprintln(os.Stdout, "unmounting…")
			if n, size := underWay(fsys); n > 0 {
				fmt.Fprintf(os.Stdout, "%d file(s), %s, are still being uploaded; this waits for them\n", n, humanSize(size))
			}
		}
	case <-ctx.Done():
	case <-o.ended:
	case asked = <-detach:
	case <-done:
		// Somebody unmounted it from outside; that is a normal way to stop.
		detached = true
		o.emit(mountEvent{Event: "unmounted"})
		return nil
	}
	stopFollowing()
	if err = srv.Unmount(); err != nil {
		err = fmt.Errorf("unmount %s: %w (%s)", where, err, unmountHint(chosen.Via, srv.Path()))
	} else {
		<-done
		detached = true
		o.emit(mountEvent{Event: "unmounted"})
	}
	if asked != nil {
		asked <- err
	}
	return err
}

// underWay is how many files are being uploaded or about to be, and how much of
// them is not on the server.
func underWay(fsys *mountfs.FS) (files int, size int64) {
	for _, u := range fsys.Uploads() {
		if u.State == mountfs.UploadGoing || u.State == mountfs.UploadQueued {
			files++
			size += u.Size - u.Sent
		}
	}
	return files, size
}

const (
	holdEvery = time.Second
	// holdAfter is how long uploads have to go on for a shutdown to wait for
	// them: one that is over at once needs nobody's attention.
	holdAfter = 3
	// endWithin is what Windows gives a program at the end of a session.
	endWithin = 20 * time.Second
)

// holdShutdown has a shutdown of the computer wait while files are being
// uploaded, until the function it answers is called. A session that ends all
// the same stops the mount.
func holdShutdown(fsys *mountfs.FS, lang string, stop chan<- os.Signal) func() {
	over, watched := make(chan struct{}), make(chan struct{})
	hold := holdoff.New(func() {
		select {
		case stop <- syscall.SIGTERM:
		default:
		}
		select {
		case <-over:
		case <-time.After(endWithin):
		}
	})
	go func() {
		defer close(watched)
		tick := time.NewTicker(holdEvery)
		defer tick.Stop()
		going := 0
		for {
			select {
			case <-over:
				return
			case <-tick.C:
			}
			n, _ := underWay(fsys)
			if going++; n == 0 {
				going = 0
			}
			why := ""
			if going > holdAfter {
				why = srvtext.Text(lang, "server.mount.holds_shutdown", nil)
			}
			if err := hold.Set(why); err != nil {
				slog.Debug("mount: a shutdown will not wait for uploads", "err", err)
				return // this computer does not do that
			}
		}
	}()
	return func() {
		close(over)
		<-watched
		hold.Close()
	}
}

// secretOf reads the password, or the recovery key, of one folder: from the
// terminal without echo, or a line of stdin.
//
// ⚠ Never a flag or a variable of the environment: every program on the
// computer can read those.
func secretOf(cmd *cobra.Command, recovery, fromStdin bool) func(string) (mountunlock.Secret, error) {
	if fromStdin {
		// One reader for all the lines (readSecret makes none of its own of it).
		cmd.SetIn(bufio.NewReader(cmd.InOrStdin()))
	}
	return func(remote string) (mountunlock.Secret, error) {
		label := "Password of " + remote
		if recovery {
			label = "Recovery key of " + remote
		}
		s, err := readSecret(cmd, label, fromStdin)
		if err == nil && s == "" {
			err = fmt.Errorf("no %s was given", strings.ToLower(label[:1])+label[1:])
		}
		if recovery {
			return mountunlock.Secret{RecoveryKey: s}, err
		}
		return mountunlock.Secret{Password: s}, err
	}
}

// unlockErr says what is wrong with an --unlock, with `filex decrypt`'s exit
// codes. Nothing is mounted then: a program would find a locked folder where a
// script expects an open one.
func unlockErr(remote string, err error) error {
	switch {
	case errors.Is(err, e2edecrypt.ErrWrongPassword):
		return &exitError{code: exitDecryptWrongSecret, err: &mountctl.Error{Code: mountctl.CodeWrongPassword, Message: "wrong password for " + remote}}
	case errors.Is(err, e2edecrypt.ErrWrongRecoveryKey):
		return &exitError{code: exitDecryptWrongSecret, err: &mountctl.Error{Code: mountctl.CodeWrongRecoveryKey, Message: "wrong recovery key for " + remote + " (or the folder has none)"}}
	}
	return authHint(fmt.Errorf("unlock %s: %w", remote, err))
}

// unlockCommand is what unlocks the folder in another terminal. at is the
// drive, "" when it has no place of its own.
func unlockCommand(at, folder string) string {
	words := []string{"filex mount unlock"}
	// ⚠ Z: and not Z:\, whose backslash would take the closing quote with it.
	for _, w := range []string{strings.TrimSuffix(at, `\`), folder} {
		switch {
		case w == "":
			continue
		case runtime.GOOS == "windows" && strings.ContainsAny(w, " '&()$`"):
			w = `"` + w + `"`
		case runtime.GOOS != "windows" && strings.ContainsAny(w, " '\"&();$`!*?[]<>|\\"):
			w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
		words = append(words, w)
	}
	return strings.Join(words, " ")
}

// unmountHint is what to tell the user, in their platform's own words.
//
// ⚠ It used to say `fusermount -u` unconditionally. On Windows that names a
// command the machine does not have, which is worse than saying nothing: the
// person reads it, it fails, and they conclude the mount is stuck.
func unmountHint(via, at string) string {
	switch {
	case runtime.GOOS == "windows":
		return "stop it with Ctrl-C in this window, or `net use " + strings.TrimSuffix(at, `\`) + " /delete`"
	case runtime.GOOS == "darwin":
		return "stop it with Ctrl-C, or unmount with: umount '" + at + "'"
	case via == mountvia.FUSE:
		// Fedora, Arch and openSUSE have fuse3's own name only.
		tool := "fusermount3"
		if _, err := exec.LookPath(tool); err != nil {
			tool = "fusermount"
		}
		return "unmount with: " + tool + " -u " + at
	}
	return "stop it with Ctrl-C"
}

// driveLabel is the drive's name: the folder or the storage it shows.
func driveLabel(remote string) string {
	rest := strings.Trim(remote, "/")
	if i := strings.LastIndex(rest, "/"); i >= 0 {
		rest = rest[i+1:]
	}
	if rest = strings.TrimSuffix(rest, ":"); rest == "" {
		return "filex"
	}
	return rest
}

func systemName() string {
	if runtime.GOOS == "darwin" {
		return "macOS"
	}
	return "Windows"
}

// mountGuardCmd is the process beside a drive that detaches it when filex is
// gone (osmount.Guard). Nobody types it.
func mountGuardCmd() *cobra.Command {
	return quiet(&cobra.Command{
		Use: osmount.GuardCommand, Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return osmount.RunGuard(cmd.InOrStdin()) },
	})
}
