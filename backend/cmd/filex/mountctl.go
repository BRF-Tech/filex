package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountctl"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
	"github.com/brf-tech/filex/backend/internal/mountvia"
	"github.com/brf-tech/filex/backend/internal/osmount"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/unsaved"
)

// ─────────────────── what a mount tells the program that started it ───────

// mountEvent is one line of `filex mount --json`: mounted, then unmounted; or
// failed. Everything in between goes through the control channel.
type mountEvent struct {
	Event string `json:"event"`
	*mountctl.Info
	// Control is the address of the channel (internal/mountctl), "" when it
	// could not be opened.
	Control string         `json:"control,omitempty"`
	Skipped []mountSkipped `json:"skipped,omitempty"`
	Code    string         `json:"code,omitempty"`
	Message string         `json:"message,omitempty"`
}

type mountSkipped struct {
	Via string `json:"via"`
	Why string `json:"why"`
}

func (o *mountOpts) emit(e mountEvent) {
	if o.events != nil {
		_ = json.NewEncoder(o.events).Encode(e)
	}
}

// mountFailure is the code of a drive that could not be attached.
func mountFailure(err error) string {
	var (
		cert     *tls.CertificateVerificationError
		unknown  x509.UnknownAuthorityError
		host     x509.HostnameError
		record   tls.RecordHeaderError
		netErr   net.Error
		notFuse  = errors.Is(err, mountfs.ErrUnsupported)
		noDriver = runtime.GOOS == "linux" && errors.Is(err, mountvia.ErrNone)
	)
	switch {
	case cliclient.IsUnauthorized(err):
		return "auth"
	case errors.As(err, &cert), errors.As(err, &unknown), errors.As(err, &host), errors.As(err, &record):
		return "tls"
	case errors.Is(err, osmount.ErrInUse):
		return "in_use"
	case errors.Is(err, osmount.ErrNoLetter):
		return "no_letter"
	case notFuse, noDriver:
		return "no_fuse"
	case errors.As(err, &netErr):
		return "unreachable"
	}
	return mountctl.Refusal(err).Code
}

// ─────────────────── asking a mount that runs ───────────────────

func mountStatusCmd() *cobra.Command {
	var (
		asJSON, wait bool
		timeout      time.Duration
	)
	c := &cobra.Command{
		Use:   "status [<drive>]",
		Short: "The drives of this computer, and what of them is not on the server yet",
		Long: `The drives that ` + "`filex mount`" + ` has attached on this computer for you: how each
is attached, which encrypted folders have been come across on it, and which files
written on it are not on the server yet.

The exit code says whether everything has arrived:
  0  everything that was written is on the server
  8  something is still being written or uploaded
  9  something will not get there by itself: an upload failed, a folder has to be
     unlocked, or an earlier mount left files (see ` + "`filex mount recover`" + `)

--wait returns when nothing is being uploaded any more, or after --timeout:
  filex mount status --wait --timeout 10m && shutdown now`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("timeout") && !wait {
				return errors.New("--timeout is how long --wait waits")
			}
			ctx := cmd.Context()
			var over <-chan time.Time
			if wait && timeout > 0 {
				t := time.NewTimer(timeout)
				defer t.Stop()
				over = t.C
			}
			all, err := driveStatus(ctx, args)
			for err == nil && wait && arrival(all) == exitMountPending {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-over:
					wait = false
				case <-time.After(waitEvery):
				}
				all, err = driveStatus(ctx, args)
			}
			if err != nil {
				return err
			}
			// A mount that ended before its uploads did cannot say so any more.
			left := 0
			if len(all) == 0 {
				left = len(unsaved.Left(mountfs.UnsavedDir()))
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				if err := enc.Encode(all); err != nil {
					return err
				}
			} else if len(all) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no drive is mounted")
				if left > 0 {
					printLeftCount(cmd, left)
				}
			} else {
				for _, s := range all {
					printMount(cmd, s)
				}
			}
			code := arrival(all)
			if left > 0 {
				code = exitMountStuck
			}
			switch code {
			case exitMountPending:
				return &exitError{code: exitMountPending, err: errors.New("not everything is on the server yet")}
			case exitMountStuck:
				return &exitError{code: exitMountStuck, err: errors.New("something that was written will not reach the server by itself")}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the drives as JSON")
	c.Flags().BoolVar(&wait, "wait", false, "wait until nothing is being written or uploaded any more")
	c.Flags().DurationVar(&timeout, "timeout", 0, "with --wait: give up after this long, e.g. 10m (0 waits as long as it takes)")
	return quiet(c)
}

func printLeftCount(cmd *cobra.Command, n int) {
	fmt.Fprintf(cmd.OutOrStdout(), "  %d file(s) written earlier are not on the server: see `filex mount recover`\n", n)
}

// waitEvery is how often --wait looks.
const waitEvery = 500 * time.Millisecond

// driveStatus is every drive of this computer, or the one args name.
func driveStatus(ctx context.Context, args []string) ([]mountctl.Status, error) {
	drives, err := mountctl.Drives(ctx)
	if err != nil {
		return nil, err
	}
	defer hangUp(drives)
	all := []mountctl.Status{}
	for _, d := range drives {
		if len(args) == 0 || d.Status.On(absolute(args[0])) {
			all = append(all, d.Status)
		}
	}
	if len(args) == 1 && len(all) == 0 {
		return nil, fmt.Errorf("%s is no drive of filex mount", args[0])
	}
	return all, nil
}

// arrival is the exit code that says whether everything is on the server.
func arrival(all []mountctl.Status) int {
	code := 0
	for _, s := range all {
		for _, u := range s.Uploads {
			switch u.State {
			case mountfs.UploadFailed, mountfs.UploadLocked:
				code = exitMountStuck
			default:
				return exitMountPending
			}
		}
		if s.Left > 0 {
			code = exitMountStuck
		}
	}
	return code
}

func printMount(cmd *cobra.Command, s mountctl.Status) {
	remote, mode := s.Remote, "read/write"
	if remote == "" {
		remote = "every storage"
	}
	if s.ReadOnly {
		mode = "read-only"
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "%s\t%s on %s, via %s, %s\n", s.Where, remote, s.Server, s.Via, mode)
	for _, f := range s.Folders {
		state := "locked"
		switch f.State {
		case mountunlock.Unlocked:
			state = "unlocked"
		case mountunlock.KeyChanged:
			state = "needs its new password"
		}
		fmt.Fprintf(w, "  %s\t%s\n", f.Root, state)
	}
	for _, u := range s.Uploads {
		state := "is open, and was changed"
		switch u.State {
		case mountfs.UploadLocked:
			state = "is saved once its folder is unlocked"
		case mountfs.UploadQueued:
			state = "is about to be uploaded"
		case mountfs.UploadGoing:
			state = fmt.Sprintf("is being uploaded: %s of %s", humanSize(u.Sent), humanSize(u.Size))
		case mountfs.UploadFailed:
			state = "could not be uploaded: " + u.Error
		}
		fmt.Fprintf(w, "  %s\t%s\n", u.Path, state)
	}
	_ = w.Flush()
	out := cmd.OutOrStdout()
	if s.Pending > 0 {
		fmt.Fprintf(out, "  %s not on the server yet\n", humanSize(s.Pending))
	}
	if s.Left > 0 {
		printLeftCount(cmd, s.Left)
	}
	if s.Settled {
		fmt.Fprintln(out, "  everything that was written is on the server")
	}
}

func mountUnlockCmd() *cobra.Command {
	var recovery, fromStdin bool
	c := &cobra.Command{
		Use:   "unlock [<drive>] <folder>",
		Short: "Open an encrypted folder on a drive that is mounted",
		Long: `Open an end-to-end encrypted folder on a drive that ` + "`filex mount`" + ` has
attached, without stopping it. Its password is asked for, and the folder stays
open until ` + "`filex mount lock`" + ` or the end of the mount.

  filex mount unlock Z: docs://Accounts
  filex mount unlock docs://Accounts            # there is one drive
  filex mount unlock ~/filex/docs/Accounts      # as it is called on the drive`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return onDrive(cmd.Context(), args, func(d mountctl.Mounted, folder string) error {
				if d.Status.LeavesCopies {
					fmt.Fprintln(cmd.ErrOrStderr(), srvtext.Text(d.Status.Lang, "server.mount.leaves_copies", srvtext.Vars{"system": systemName()}))
				}
				secret, err := secretOf(cmd, recovery, fromStdin)(folder)
				if err != nil {
					return err
				}
				u, err := d.Unlock(cmd.Context(), folder, secret.Password, secret.RecoveryKey)
				if err != nil {
					return askedErr("unlock", folder, err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "unlocked %s\n", u.Root)
				if u.Unsaved != "" {
					return fmt.Errorf("the folder is open, and something that waited for it could not be saved: %s", u.Unsaved)
				}
				return nil
			})
		},
	}
	c.Flags().BoolVar(&recovery, "recovery-key", false, "unlock with the recovery key instead of the password")
	c.Flags().BoolVar(&fromStdin, "password-stdin", false, "read the password (or recovery key) from the first line of stdin")
	return quiet(c)
}

func mountLockCmd() *cobra.Command {
	return quiet(&cobra.Command{
		Use:   "lock [<drive>] <folder>",
		Short: "Close an encrypted folder on a drive that is mounted",
		Long: `Close an end-to-end encrypted folder that is open on a drive. What was written
in it is saved first. While a program has a file of it open for writing, nothing
is closed, and the file is named.`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return onDrive(cmd.Context(), args, func(d mountctl.Mounted, folder string) error {
				u, err := d.Lock(cmd.Context(), folder)
				if err != nil {
					return askedErr("lock", folder, err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "locked %s\n", u.Root)
				return nil
			})
		},
	})
}

// onDrive does something with the folder of the drive args name: a drive, or
// none when only one can be meant, and the folder, by its path on the server or
// on the drive.
func onDrive(ctx context.Context, args []string, do func(mountctl.Mounted, string) error) error {
	drives, err := mountctl.Drives(ctx)
	if err != nil {
		return err
	}
	defer hangUp(drives)
	folder := args[len(args)-1]
	local := !strings.Contains(folder, "://")
	if local {
		folder = absolute(folder)
	}
	var fits []mountctl.Mounted
	for _, d := range drives {
		switch {
		case len(args) == 2 && !d.Status.On(absolute(args[0])):
		case local && !d.Status.On(folder):
		case !local && !shows(d.Status.Remote, folder):
		default:
			fits = append(fits, d)
		}
	}
	switch {
	case len(fits) == 0 && len(args) == 2:
		return fmt.Errorf("%s is no drive of filex mount that shows %s (see `filex mount status`)", args[0], args[1])
	case len(fits) == 0:
		return fmt.Errorf("no drive shows %s (see `filex mount status`)", args[0])
	case len(fits) > 1:
		var at []string
		for _, d := range fits {
			at = append(at, d.Status.Where)
		}
		return fmt.Errorf("%s is on more than one drive; name one of them first: %s", folder, strings.Join(at, ", "))
	}
	if local {
		p, err := fits[0].Resolve(ctx, folder)
		if err != nil {
			return err
		}
		if !p.Encrypted {
			return fmt.Errorf("%s is not encrypted", folder)
		}
		folder = p.Root
	}
	return do(fits[0], folder)
}

// shows: a drive of remote has the folder in it, or lies in it.
func shows(remote, folder string) bool {
	if remote == "" {
		return true
	}
	a, err := cliclient.ParseRemotePath(remote)
	b, berr := cliclient.ParseRemotePath(folder)
	if err != nil || berr != nil || a.Adapter != b.Adapter {
		return false
	}
	in := func(p, dir string) bool { return dir == "" || p == dir || strings.HasPrefix(p, dir+"/") }
	return in(a.Rel, b.Rel) || in(b.Rel, a.Rel)
}

func hangUp(drives []mountctl.Mounted) {
	for _, d := range drives {
		if d.Client != nil {
			d.Close()
		}
	}
}

// absolute is p as the system writes it; a drive letter stays one.
func absolute(p string) string {
	if osmount.IsDriveLetter(p) {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// askedErr is the refusal of a mount, with `filex decrypt`'s exit codes.
func askedErr(what, folder string, err error) error {
	var e *mountctl.Error
	if !errors.As(err, &e) {
		return fmt.Errorf("%s %s: %w", what, folder, err)
	}
	switch e.Code {
	case mountctl.CodeWrongPassword, mountctl.CodeWrongRecoveryKey:
		return &exitError{code: exitDecryptWrongSecret, err: fmt.Errorf("%s (%s)", e.Message, folder)}
	case mountctl.CodeBusy:
		return fmt.Errorf("nothing was locked: %s", e.Message)
	}
	return fmt.Errorf("%s %s: %s", what, folder, e.Message)
}
