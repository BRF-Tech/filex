package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/mountfs"
	"github.com/brf-tech/filex/backend/internal/mountunlock"
)

// `filex mount recover`: what was written on a drive and is not on the server.
// It works on this computer's disk and needs no drive to be mounted.

func mountRecoverCmd() *cobra.Command {
	conn := &clientOpts{}
	var (
		upload, beside, discard, readable bool
		saveTo                            string
		asJSON, recovery, fromStdin       bool
	)
	c := &cobra.Command{
		Use:   "recover [<id>]",
		Short: "What was written on a drive and did not reach the server",
		Long: `What was written on a drive of ` + "`filex mount`" + ` and is on this computer instead of
the server: the connection was gone, or filex or the computer stopped before the
upload had ended. Without an id they are listed. Nothing is uploaded by itself,
and for each of them you choose:

  filex mount recover 3f2a --upload            # where it was written for
  filex mount recover 3f2a --copy              # beside it, under a name of its own
  filex mount recover 3f2a --save-to ~/Desktop # on this computer
  filex mount recover 3f2a --discard           # nowhere

--upload replaces the version the file was made from and no other: when
somebody has saved a newer one since, nothing is uploaded, and --copy keeps
both.

A file of an end-to-end encrypted folder lies here encrypted, and the password
of the folder is asked for. --save-to writes it readable, and wants --readable
to say that this is meant.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var actions []mountfs.RecoverAction
			for a, on := range map[mountfs.RecoverAction]bool{
				mountfs.RecoverUpload: upload, mountfs.RecoverCopy: beside,
				mountfs.RecoverSave: saveTo != "", mountfs.RecoverDiscard: discard,
			} {
				if on {
					actions = append(actions, a)
				}
			}
			switch {
			case len(actions) > 1:
				return errors.New("choose one of --upload, --copy, --save-to and --discard")
			case len(actions) == 1 && len(args) == 0:
				return errors.New("say which file: `filex mount recover` lists them with their ids")
			}
			fsys, folders, server, err := recoverFS(cmd.Context(), conn)
			if err != nil {
				return err
			}
			defer folders.Close()
			if len(actions) == 0 {
				return listLeft(cmd, fsys, args, server, asJSON)
			}
			r := mountfs.Recovery{ID: args[0], Action: actions[0], To: saveTo, Readable: readable}
			if r.To != "" {
				if r.To, err = filepath.Abs(r.To); err != nil {
					return err
				}
			}
			done, err := recoverOne(cmd.Context(), fsys, folders, r, secretOf(cmd, recovery, fromStdin))
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(done)
			}
			fmt.Fprintln(cmd.OutOrStdout(), recovered(r.Action, done))
			return nil
		},
	}
	f := c.Flags()
	f.StringVar(&conn.url, "url", "", "filex server URL (default: $FILEX_URL or ~/.filex/cli.yaml)")
	f.StringVar(&conn.token, "token", "", "API or session token (default: $FILEX_TOKEN, else the session ~/.filex/cli.yaml saved for this server URL)")
	conn.tls.flagOn(c)
	f.BoolVar(&upload, "upload", false, "upload it to where it was written for, unless there is a newer version")
	f.BoolVar(&beside, "copy", false, "upload it beside that, as a copy")
	f.StringVar(&saveTo, "save-to", "", "write it to this file or folder of this computer; nothing is replaced")
	f.BoolVar(&discard, "discard", false, "delete it")
	f.BoolVar(&readable, "readable", false, "with --save-to: a file of an encrypted folder may lie readable there")
	f.BoolVar(&recovery, "recovery-key", false, "open the encrypted folder with its recovery key instead of the password")
	f.BoolVar(&fromStdin, "password-stdin", false, "read the password (or recovery key) from stdin, one line each time it is needed")
	f.BoolVar(&asJSON, "json", false, "print JSON")
	return quiet(c)
}

// recoverFS is a file system that is mounted nowhere, for what earlier ones
// left. Without a server to sign in to it can still list, save and delete.
func recoverFS(ctx context.Context, conn *clientOpts) (*mountfs.FS, *mountunlock.Folders, string, error) {
	api, err := conn.api(false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: nothing can be uploaded: %v\n", err)
		api = cliclient.New(cliclient.Conn{})
	}
	api.Program = "mount"
	computer, _ := os.Hostname()
	cfg := mountfs.Config{Client: api, Server: api.BaseURL, Computer: computer, Device: cliclient.InstallID()}
	if api.BaseURL != "" {
		if cfg.Account, cfg.AccountName, err = api.Account(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s was not reached, so nothing can be uploaded now: %v\n", api.BaseURL, err)
		}
	}
	folders := mountunlock.Of(&cfg, false)
	fsys, err := mountfs.New(cfg)
	if err != nil {
		folders.Close()
		return nil, nil, "", err
	}
	folders.Mounted(fsys)
	return fsys, folders, api.BaseURL, nil
}

func listLeft(cmd *cobra.Command, fsys *mountfs.FS, args []string, server string, asJSON bool) error {
	out := cmd.OutOrStdout()
	list := fsys.Left(cmd.Context(), server != "")
	if len(args) == 1 {
		var one []mountfs.LeftFile
		for _, l := range list {
			if len(args[0]) <= len(l.ID) && l.ID[:len(args[0])] == args[0] {
				one = append(one, l)
			}
		}
		if list = one; len(list) == 0 {
			return fmt.Errorf("there is no unsaved file %s", args[0])
		}
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	if len(list) == 0 {
		fmt.Fprintln(out, "everything that was written is on the server")
		return nil
	}
	for _, l := range list {
		printLeft(out, l)
	}
	fmt.Fprintln(out, "\nChoose for each: filex mount recover <id> --upload, --copy, --save-to <path> or --discard")
	return nil
}

func printLeft(out io.Writer, l mountfs.LeftFile) {
	name := l.Remote
	if name == "" {
		name = "a file in " + l.Folder
	}
	fmt.Fprintf(out, "%s  %s\n          %s, written %s, for %s", l.ID[:min(8, len(l.ID))], name, humanSize(l.Size), l.Since.Local().Format("2006-01-02 15:04"), l.Server)
	if l.Account != "" {
		fmt.Fprintf(out, " (%s)", l.Account)
	}
	fmt.Fprintln(out)
	if l.File != "" {
		fmt.Fprintf(out, "          it is in %s\n", l.File)
	}
	if l.Reason != "" {
		fmt.Fprintf(out, "          it could not be saved: %s\n", l.Reason)
	}
	if why := map[mountfs.LeftProblem]string{
		mountfs.ProblemAccount:    "it is another account's: sign in there to upload it",
		mountfs.ProblemLocked:     "the password of " + l.Folder + " is needed for it",
		mountfs.ProblemChanged:    "the server has a newer version: --upload is refused, --copy keeps both",
		mountfs.ProblemEditing:    "somebody is editing the file on the server right now",
		mountfs.ProblemUnreadable: "it was still being written in an encrypted folder and cannot be read again: only --discard is left",
		mountfs.ProblemUnfinished: "it was still being written, and may be half of the file: --upload is refused",
		mountfs.ProblemUnknown:    "the server could not say what it has there now",
	}[l.Problem]; why != "" {
		fmt.Fprintf(out, "          %s\n", why)
	}
}

// recoverOne does r, and asks for the password of an encrypted folder when it
// turns out to be needed: the one it has now, and the one it had when the file
// was written if that is another one.
func recoverOne(ctx context.Context, fsys *mountfs.FS, folders *mountunlock.Folders, r mountfs.Recovery, ask func(string) (mountunlock.Secret, error)) (mountfs.Recovered, error) {
	for try := 0; ; try++ {
		done, err := fsys.Recover(ctx, r)
		var no *mountfs.RecoverError
		if !errors.As(err, &no) || no.Code != string(mountfs.ProblemLocked) || no.Folder == "" || try == 2 {
			return done, err
		}
		if try == 1 {
			fmt.Fprintln(os.Stderr, no.Message)
		}
		secret, aerr := ask(no.Folder)
		if aerr != nil {
			return done, aerr
		}
		r.Password, r.RecoveryKey = secret.Password, secret.RecoveryKey
		if try > 0 {
			continue
		}
		if _, _, uerr := folders.Unlock(ctx, no.Folder, secret); uerr != nil && r.Action != mountfs.RecoverSave {
			return done, unlockErr(no.Folder, uerr)
		}
	}
}

func recovered(a mountfs.RecoverAction, r mountfs.Recovered) string {
	switch {
	case a == mountfs.RecoverDiscard:
		return "deleted"
	case r.Already:
		return "the server has it already: " + r.Remote
	case r.File != "":
		return "saved " + r.File
	}
	return "uploaded " + r.Remote
}
