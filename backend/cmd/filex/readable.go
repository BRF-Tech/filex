package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/mountctl"
	"github.com/brf-tech/filex/backend/internal/readableplace"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// Where the content of an encrypted folder reads as plain text on this
// computer (readableplace): what the sync commands and `filex client upload`
// say about it.

func init() {
	readableplace.OnDrive = func(path string) bool { return onFilexDrive(path) }
}

// drivesWithin bounds the question to the drives: a pass waits for it.
const drivesWithin = 5 * time.Second

// onFilexDrive asks the drives of `filex mount` for path. A variable for the
// tests.
var onFilexDrive = func(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), drivesWithin)
	defer cancel()
	drives, err := mountctl.Drives(ctx)
	if err != nil {
		return false
	}
	defer hangUp(drives)
	for _, d := range drives {
		if d.Status.On(path) {
			return true
		}
	}
	return false
}

// plainOnDrive reports whether a drive says that file is in no encrypted
// folder. A variable for the tests.
var plainOnDrive = func(ctx context.Context, file string) bool {
	ctx, cancel := context.WithTimeout(ctx, drivesWithin)
	defer cancel()
	drives, err := mountctl.Drives(ctx)
	if err != nil {
		return false
	}
	defer hangUp(drives)
	// One attached inside another: the inner one holds the file.
	var on *mountctl.Mounted
	for i, d := range drives {
		if d.Status.On(file) && (on == nil || len(d.Status.Path) > len(on.Status.Path)) {
			on = &drives[i]
		}
	}
	if on == nil {
		return false
	}
	at, err := on.Resolve(ctx, file)
	return err == nil && !at.Encrypted
}

// checkPlaceOf is a variable for the tests.
var checkPlaceOf = filesync.CheckPlace

// warnReadable says on stderr, in one line, that what is about to be uploaded
// may come from an encrypted folder and will be readable on the server.
//
// ⚠ It refuses nothing and changes no exit code: the person typed the command.
func warnReadable(cmd *cobra.Command, api *cliclient.Client, local, remote string, tree bool) {
	abs, err := filepath.Abs(local)
	if err != nil {
		return
	}
	var held *readableplace.Error
	if !errors.As(checkPlaceOf(filesync.Pair{Local: abs, File: !tree}), &held) {
		return
	}
	if held.Certain() && !tree && plainOnDrive(cmd.Context(), abs) {
		return
	}
	if encryptedThere(cmd.Context(), api, remote) {
		return
	}
	is := "may be"
	if held.Certain() {
		is = "is"
	}
	where := held.Path
	if !held.Inside {
		where = local
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s %s on a filex drive or in an open vault: what an encrypted folder holds there is uploaded unencrypted, and everybody who can open %s can read it\n", where, is, remote)
}

// encryptedThere reports whether remote lies in an encrypted folder. It need
// not exist yet: the nearest folder above it that does is asked.
func encryptedThere(ctx context.Context, api *cliclient.Client, remote string) bool {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return false
	}
	for {
		l, err := api.List(ctx, rp.String())
		if err == nil {
			return l.E2E || l.E2ERoot != ""
		}
		if rp.IsRoot() || ctx.Err() != nil || cliclient.IsUnauthorized(err) {
			return false
		}
		rp = rp.Dir()
	}
}

// folderAnswer is `filex sync check-folder --json`: whether a folder may be
// synced, for the desktop app to ask before it adds or moves anything.
type folderAnswer struct {
	OK bool `json:"ok"`
	// CanAllow: it is not known to be filex's, and a person who knows better
	// can allow it (--not-filex).
	CanAllow bool   `json:"can_allow"`
	Code     string `json:"code,omitempty"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message,omitempty"`
}

func syncCheckFolderCmd(lang *string) *cobra.Command {
	var asJSON, isFile bool
	c := &cobra.Command{
		Use:   "check-folder <local-folder>",
		Short: "Say whether a folder may be synced, or is on a filex drive or in an open vault",
		Long: "An encrypted folder reads as plain text on a filex drive and in an open\n" +
			"vault, and syncing from there would put the plain text on the server. This\n" +
			"says whether <local-folder>, or anything attached in it, is such a place.\n\n" +
			"With --json the answer is one JSON object: ok, can_allow (it is not known\n" +
			"to be filex's; --not-filex of `sync add` allows it), and code, path and\n" +
			"message (in the --lang language). The command then exits 0 either way.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			abs, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			err = checkPlaceOf(filesync.Pair{Local: abs, File: isFile})
			if !asJSON {
				if err != nil {
					return placeErr(*lang, err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s may be synced.\n", abs)
				return nil
			}
			ans := folderAnswer{OK: err == nil}
			if err != nil {
				var held *readableplace.Error
				if !errors.As(err, &held) {
					return err
				}
				code, vars := placeReport(held)
				ans.CanAllow, ans.Code, ans.Path = !held.Certain(), code, held.Path
				ans.Message = syncText(srvtext.Pick(langWant(*lang)), code, nil, vars)
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			return enc.Encode(ans)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the answer as JSON")
	c.Flags().BoolVar(&isFile, "file", false, "a single file instead of a folder")
	return quiet(c)
}

const notFilexUsage = "you know that the folder is on no filex drive and in no open vault, e.g. a Samba share of this computer; holds for this folder only, and what is known to be filex's is refused all the same"

func syncAllowCmd(lang *string) *cobra.Command {
	return quiet(&cobra.Command{
		Use:   "allow <pair-id>",
		Short: "Say that a pair's folder is on no filex drive and in no open vault, and sync it",
		Long: "A folder on a drive that a program of this computer serves (a Samba or\n" +
			"WebDAV share), or on one the system does not describe, may be a filex drive\n" +
			"or an open vault, where an encrypted folder reads as plain text. It is not\n" +
			"synced until you say that it is neither. Your word holds for this pair, this\n" +
			"folder and what is attached there now: it is asked for again when any of them\n" +
			"changes. What is known to be filex's cannot be allowed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			p, err := st.AllowPlace(args[0])
			if err != nil {
				return placeErr(*lang, err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  <->  %s\n", p.ID, p.Local, p.Remote)
			fmt.Fprintln(cmd.OutOrStdout(), "Allowed: it is synced on the next run.")
			return nil
		},
	})
}
