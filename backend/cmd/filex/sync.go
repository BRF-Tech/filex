package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/readableplace"
	"github.com/brf-tech/filex/backend/internal/srvtext"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// apiAdapter bridges the REST client to the narrow interface the sync engine
// asks for. The engine deliberately does not import cliclient — keeping the
// seam here is what lets the engine be tested against an in-memory server.
type apiAdapter struct{ c *cliclient.Client }

func (a apiAdapter) List(ctx context.Context, remote string) (*filesync.Listing, error) {
	res, err := a.c.List(ctx, remote)
	if err != nil {
		// Only a 404 may be skipped by the walk; see ErrRemoteNotFound.
		var ae *cliclient.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %v", filesync.ErrRemoteNotFound, err)
		}
		return nil, refusedErr(err)
	}
	out := &filesync.Listing{Files: make([]filesync.ListedFile, 0, len(res.Files)),
		ReadOnly: res.ReadOnly || res.Perm == model.GrantViewer || res.Perm == "none"}
	for _, f := range res.Files {
		out.Files = append(out.Files, filesync.ListedFile{
			Basename:     f.Basename,
			IsDir:        f.Type == "dir",
			Size:         f.Size,
			LastModified: f.LastModified,
			ID:           f.ID,
		})
	}
	// ⚠⚠ An encrypted folder's key file is in no listing, and a copy without
	// it cannot be opened by anyone (task #641). What cannot be said about it
	// is said, never left out: the engine takes "not listed" for "deleted".
	key, err := a.c.KeyFile(ctx, remote, res)
	switch {
	case err == nil && key == nil:
	case err == nil:
		out.Files = append(out.Files, filesync.ListedFile{Basename: key.Basename, Size: key.Size, LastModified: key.LastModified})
	case ctx.Err() != nil || cliclient.IsUnauthorized(err):
		return nil, err
	case errors.Is(err, cliclient.ErrE2EUnknown):
		out.Files = append(out.Files, filesync.ListedFile{Basename: syspath.E2EKeyFile, Err: filesync.ErrUntold})
	default:
		out.Files = append(out.Files, filesync.ListedFile{Basename: syspath.E2EKeyFile,
			Err: fmt.Errorf("the encrypted folder's key file was not copied, and without it the copy cannot be opened: %w", err)})
	}
	return out, nil
}

func (a apiAdapter) Download(ctx context.Context, remote string, size int64, w io.Writer) (int64, error) {
	return a.c.DownloadSized(ctx, remote, w, size)
}

// Upload sends one file with the engine's precondition and reports the file as
// the server listed it afterwards.
//
// The multipart upload answers with a listing of the folder it wrote into —
// the same shape as `index` — so the new server-side signature normally
// costs nothing. The staged path (large files) answers with a commit receipt
// instead; then the folder is listed once, right here, so the engine records
// the result of ITS write and not whatever the folder holds a whole pass
// later.
func (a apiAdapter) Upload(ctx context.Context, localPath, remote, expect string) (*filesync.ListedFile, error) {
	rp, err := cliclient.ParseRemotePath(remote)
	if err != nil {
		return nil, err
	}
	raw, err := a.c.UploadTo(ctx, localPath, rp.Dir(), rp.Base(), expect)
	if err != nil {
		if errors.Is(err, cliclient.ErrPreconditionFailed) {
			return nil, fmt.Errorf("%w (%v)", filesync.ErrRemoteChanged, err)
		}
		return nil, err
	}
	if f := listedIn(raw, rp.Base()); f != nil {
		return f, nil
	}
	l, err := a.List(ctx, rp.Dir().String())
	if err != nil {
		return nil, nil // the engine lists the folder again at the end of the pass
	}
	for _, f := range l.Files {
		if f.Basename == rp.Base() && !f.IsDir && f.Err == nil {
			f := f
			return &f, nil
		}
	}
	return nil, nil
}

// listedIn finds name in an upload answer that carries a folder listing.
func listedIn(raw []byte, name string) *filesync.ListedFile {
	if f := cliclient.ListedIn(raw, name); f != nil {
		return &filesync.ListedFile{Basename: f.Basename, Size: f.Size, LastModified: f.LastModified}
	}
	return nil
}

func (a apiAdapter) Mkdir(ctx context.Context, remote string) error {
	_, err := a.c.Mkdir(ctx, remote)
	var ae *cliclient.APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		// Not even the storage is there, for this account.
		return fmt.Errorf("%w: %w", filesync.ErrRemoteNotFound, err)
	}
	return refusedErr(err)
}

func (a apiAdapter) Remove(ctx context.Context, remote string) error {
	_, err := a.c.Remove(ctx, remote)
	return refusedErr(err)
}

// Move says which of its refusals this is, in the engine's words. An error
// without a server's answer behind it stays as it is: the engine then stops.
func (a apiAdapter) Move(ctx context.Context, from, to string) error {
	err := a.c.MoveTo(ctx, from, to)
	var ae *cliclient.APIError
	var oe *cliclient.OpError
	switch {
	case err == nil || cliclient.IsUnauthorized(err):
		return err
	case errors.As(err, &ae):
		switch ae.Status {
		case http.StatusConflict:
			return fmt.Errorf("%w: %w", filesync.ErrNameTaken, err)
		case http.StatusNotFound:
			return fmt.Errorf("%w: %w", filesync.ErrRemoteNotFound, err)
		case http.StatusForbidden:
			return refusedErr(err)
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return err // nobody is behind the proxy
		}
		return fmt.Errorf("%w: %w", filesync.ErrBlocked, err)
	case errors.As(err, &oe):
		switch oe.Op.ErrorCode {
		case "name_taken":
			return fmt.Errorf("%w: %w", filesync.ErrNameTaken, err)
		case opDenied:
			return refusedErr(err)
		}
		return fmt.Errorf("%w: %w", filesync.ErrBlocked, err)
	}
	return err
}

// opDenied is the code of a queued operation the account may not carry out:
// asked again when its turn came, for the item and for everything in it.
const opDenied = "job_item_denied"

func refusedErr(err error) error {
	var ae *cliclient.APIError
	var oe *cliclient.OpError
	if errors.As(err, &ae) && ae.Status == http.StatusForbidden || errors.As(err, &oe) && oe.Op.ErrorCode == opDenied {
		return fmt.Errorf("%w: %w", filesync.ErrRefused, err)
	}
	return err
}

func (a apiAdapter) ConflictKept(ctx context.Context, remote, name string, theirsIsCopy bool) {
	a.c.ConflictKept(ctx, remote, name, theirsIsCopy)
}

func syncStore() (*filesync.Store, error) {
	dir, err := filesync.DefaultStoreDir()
	if err != nil {
		return nil, err
	}
	return &filesync.Store{Dir: dir}, nil
}

// syncCmd builds the `filex sync` tree.
func syncCmd() *cobra.Command {
	opts := &clientOpts{}
	c := &cobra.Command{
		Use:   "sync",
		Short: "Keep a local folder in step with a folder on the server",
		Long: "Pair a folder on this machine with a folder on a filex server and keep\n" +
			"them in step in both directions.\n\n" +
			"Nothing is deleted on the first run of a pair: with no record of a previous\n" +
			"sync there is no way to tell \"you deleted this\" from \"you have not\n" +
			"downloaded it yet\", so the two folders are merged instead. Afterwards\n" +
			"deletes do propagate: a file deleted on the server is deleted here, and the\n" +
			"server's trash is where either side's deletions are restored from.\n\n" +
			"When a file changed in both places, both versions are kept: yours keeps its\n" +
			"name and the server's copy lands beside it.",
	}
	c.PersistentFlags().StringVar(&opts.url, "url", "", "filex server URL (default: $FILEX_URL or ~/.filex/cli.yaml)")
	c.PersistentFlags().StringVar(&opts.token, "token", "", "API or session token (default: $FILEX_TOKEN, else the session ~/.filex/cli.yaml saved for this server URL)")
	opts.tls.persistentFlagOn(c)
	var lang string
	c.PersistentFlags().StringVar(&lang, "lang", "", "language of the messages in --json output, e.g. tr (default: $FILEX_LANG, else the account's language on the server, else English; a language a language pack on the server adds works too)")

	c.AddCommand(
		syncAddCmd(&lang),
		syncAllowCmd(&lang),
		syncCheckFolderCmd(&lang),
		syncKeepCmd(opts),
		syncListCmd(),
		syncMoveCmd(&lang),
		syncRemoveCmd(),
		syncRunCmd(opts, &lang),
		syncConfirmCmd(),
		syncDiscardCmd(opts, &lang),
		syncDoCmd(),
		syncPendingCmd(),
		syncWindowCmd(&lang),
		syncPinCmd(true),
		syncPinCmd(false),
		syncOnDemandCmd(),
	)
	return c
}

func syncAddCmd(lang *string) *cobra.Command {
	var (
		account  string
		isFile   bool
		onDemand bool
		notFilex bool
	)
	c := &cobra.Command{
		Use:   "add <local-folder> <adapter://remote/path>",
		Short: "Pair a local folder (or, with --file, a single file) with the server",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			if onDemand {
				return addOnDemand(cmd, st, filesync.Pair{Local: args[0], Remote: args[1], Account: account, OnDemand: true})
			}
			p := filesync.Pair{Local: args[0], Remote: args[1], Account: account, File: isFile}
			if notFilex {
				if p, err = filesync.NotFilex(p); err != nil {
					return placeErr(*lang, err)
				}
			}
			if p, err = st.AddPair(p); err != nil {
				return allowHint(*lang, err, "add it with --not-filex")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  <->  %s\n", p.ID, p.Local, p.Remote)
			fmt.Fprintf(cmd.OutOrStdout(), "Run `filex sync run` to start. The first run merges both sides and deletes nothing.\n")
			return nil
		},
	}
	c.Flags().StringVar(&account, "account", "", "label recording which signed-in server this pair belongs to")
	c.Flags().BoolVar(&isFile, "file", false, "pair a single file instead of a folder")
	c.Flags().BoolVar(&notFilex, "not-filex", false, notFilexUsage)
	c.Flags().BoolVar(&onDemand, "on-demand", false, "Windows: show the storage (adapter://) in File Explorer under <local-folder>, every file downloading when it is opened (Files On-Demand; needs "+onDemandEnv+"=1 for now)")
	return quiet(c)
}

// placeErr says in the language asked for that a folder is no place to sync
// (readableplace); any other error stays as it is.
func placeErr(lang string, err error) error {
	code, vars := placeReport(err)
	if code == "" {
		return err
	}
	return errors.New(syncText(srvtext.Pick(langWant(lang)), code, nil, vars))
}

// allowHint is placeErr, with what to do on the command line when the person
// can allow the place. It comes first: the desktop app shows the last line.
func allowHint(lang string, err error, how string) error {
	var held *readableplace.Error
	if !errors.As(err, &held) || held.Certain() {
		return placeErr(lang, err)
	}
	return fmt.Errorf("if you know that it is neither a filex drive nor an open vault, %s\n%w", how, placeErr(lang, err))
}

func syncListCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "list",
		Short: "Show the configured folder pairs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			pairs, err := st.LoadPairs()
			if err != nil {
				return err
			}
			// The desktop app reads this. Parsing the human table would break
			// the moment a column moved, so it gets the real shape.
			if asJSON {
				if pairs == nil {
					pairs = []filesync.Pair{}
				}
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(pairs)
			}
			if len(pairs) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No folders are paired yet. Add one with `filex sync add <folder> <adapter://path>`.")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tLOCAL\tREMOTE\tSTATE")
			for _, p := range pairs {
				state := "active"
				if p.Paused {
					state = "paused"
				}
				if p.HoldNew {
					state = fmt.Sprintf("holding %d item(s)", p.Held)
				}
				if p.OnDemand {
					state = "on demand (File Explorer)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", p.ID, p.Local, p.Remote, state)
			}
			return w.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the pairs as JSON")
	return quiet(c)
}

func syncMoveCmd(lang *string) *cobra.Command {
	var notFilex bool
	c := &cobra.Command{
		Use:   "move <pair-id> <new-local-path>",
		Short: "Repoint a pair at a folder that moved (its sync history moves with it)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			move := st.MovePairLocal
			if notFilex {
				move = st.MovePairNotFilex
			}
			p, err := move(args[0], args[1])
			if err != nil {
				return allowHint(*lang, err, "move it with --not-filex")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  <->  %s\n", p.ID, p.Local, p.Remote)
			fmt.Fprintln(cmd.OutOrStdout(), "History kept - the next run is an ordinary incremental one.")
			return nil
		},
	}
	c.Flags().BoolVar(&notFilex, "not-filex", false, notFilexUsage)
	return quiet(c)
}

func syncRemoveCmd() *cobra.Command {
	return quiet(&cobra.Command{
		Use:   "remove <pair-id>",
		Short: "Stop syncing a pair (files on both sides are left alone)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			if p, err := findPair(st, args[0]); err == nil && p.OnDemand {
				return removeOnDemand(cmd, st, p, false)
			}
			if err := st.RemovePair(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s unpaired. Your files were not touched.\n", args[0])
			return nil
		},
	})
}

// nowFunc is the sync window's clock; tests move it.
var nowFunc = time.Now

func syncRunCmd(opts *clientOpts, langArg *string) *cobra.Command {
	var (
		asJSON    bool
		pairID    string
		account   string
		dryRun    bool
		watch     time.Duration
		quietOut  bool
		transfers int
		live      bool
		limitDown int64
		limitUp   int64
		windowArg string
		watchMax  time.Duration
		fullEvery time.Duration
		pausedAll bool
	)
	c := &cobra.Command{
		Use:   "run",
		Short: "Sync every pair once, or keep syncing with --watch",
		Long: "Sync every pair once. With --watch, keep running: changes on either\n" +
			"side are synced as they happen - the server announces its changes over\n" +
			"the same live stream the web explorer uses, and the local folders are\n" +
			"watched by the file system. The --watch interval is the safety net: it\n" +
			"asks the server's change log what changed while the stream was down,\n" +
			"walks a pair whose local tree changed unseen, retries what failed, and\n" +
			"walks every pair at least every --full-every.\n\n" +
			"The live state is printed as `live: connected|polling|offline - …`.\n" +
			"A token the server refuses stops the command with exit status 3.\n\n" +
			"One engine per pair on this computer: a pair another filex is already\n" +
			"syncing (the desktop app, a second copy of it, another terminal) is\n" +
			"left alone and reported as `<pair>: lock: busy - …`. A single run skips\n" +
			"it, syncs the rest and exits with status 4; --watch takes the pair over\n" +
			"once the other process stops (`<pair>: lock: acquired`). A single run\n" +
			"in which a pair, or a file of one, could not be synced exits with 1.\n\n" +
			"With --json every report is one JSON object per line on stdout instead\n" +
			"- {event, pair, code, params, message} - with the message in the --lang\n" +
			"language: what the desktop app reads (docs/DESKTOP.md \"The engine's\n" +
			"event stream\").",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) (retErr error) {
			// A stop request (Ctrl-C, SIGTERM) cancels the pass in flight, which
			// still writes its ledger; a plain kill lands between two
			// checkpoints.
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			// Every report goes through rep: the plain lines, or with --json
			// the event stream (syncevents.go). Until the server can be asked,
			// it speaks the language asked for if filex ships it.
			want := langWant(*langArg)
			rep := &syncReporter{asJSON: asJSON, lang: srvtext.Pick(want), out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr()}
			// Whatever the run stops with is said once, as a "fatal" event.
			defer func() { retErr = rep.fatal(retErr) }()
			win, err := parseSyncWindow(windowArg)
			if err != nil {
				return err
			}
			if limitDown < 0 || limitUp < 0 {
				return errors.New("--limit-down and --limit-up are KiB/s and cannot be negative")
			}
			st, err := syncStore()
			if err != nil {
				return err
			}
			api, err := opts.api(true)
			if err != nil {
				return authHint(err)
			}
			api.Program = "sync"
			if asJSON {
				rep.lang = syncLanguage(ctx, want, api)
				rep.hello()
			}
			api.DownLimit = cliclient.NewRateLimiter(kibPerSecond(limitDown))
			api.UpLimit = cliclient.NewRateLimiter(kibPerSecond(limitUp))
			// ⚠ One token cannot speak for two servers. The desktop app runs
			// one process per signed-in account and filters here; without
			// that, pairs belonging to account B would be synced with account
			// A's credentials and fail — or worse, hit a different server's
			// folder of the same name.
			selected := func(all []filesync.Pair) []filesync.Pair {
				var out []filesync.Pair
				for _, p := range all {
					if pausedAll || p.Paused || (pairID != "" && p.ID != pairID) || (account != "" && p.Account != account) {
						continue
					}
					out = append(out, p)
				}
				return out
			}
			pairs, err := st.LoadPairs()
			if err != nil {
				return err
			}
			if len(pairs) == 0 {
				return errNoPairs
			}
			// ⚠ A 401 is not a bad pass, it is the end: the token was revoked
			// or has expired, and retrying it only fills the server's log while
			// the person is told nothing. Every pair of this process shares the
			// token, so the whole command stops, with a status the desktop app
			// acts on (exitSignedOut).
			signedOut := func(err error) error {
				if cliclient.IsUnauthorized(err) {
					return &exitError{code: exitSignedOut, err: errSignedOut}
				}
				return nil
			}

			// The pair locks --watch holds (synclock.go). A one-shot run holds
			// none here: each pass takes its own pair's lock.
			locks := newPairLocks(st)
			// The on-demand pairs' connections (syncondemand.go).
			// The accounts' own folders, named on this computer (#163).
			homes := newHomeNamer(api)
			odHost := newOnDemandHost(st, api, rep, locks)
			odHost.homes = homes
			defer odHost.closeAll()
			odHost.setAll(pairs)
			// An engine's transfers report side by side; their lines go out one
			// at a time.
			var saying sync.Mutex
			say := func(line string) {
				saying.Lock()
				defer saying.Unlock()
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			engineFor := func(p filesync.Pair) *filesync.Engine {
				eng := &filesync.Engine{Pair: p, API: apiAdapter{api}, Store: st, Transfers: transfers,
					StopOn: cliclient.IsUnauthorized, Lock: locks.get(p.ID)}
				// Progress prints even with --quiet: without these lines a big
				// first sync spent its whole inventory phase looking dead. With
				// --json the figures become "progress" events instead, and the
				// per-action log is not part of the stream.
				if rep.asJSON {
					eng.OnProgress = func(ev filesync.ProgressEvent) { rep.progress(p.ID, ev) }
					return eng
				}
				eng.Progress = func(s string) { say(p.ID + ": " + s) }
				if !quietOut {
					eng.Log = say
				}
				return eng
			}
			// runPass is one engine pass; dirs == nil is a full pass.
			reporter := newPassReporterFor(rep)
			runPass := func(ctx context.Context, p filesync.Pair, dirs []string) (filesync.Result, error) {
				if p.OnDemand {
					res, err := odHost.pass(ctx, p, dirs)
					if err != nil && ctx.Err() != nil && !cliclient.IsUnauthorized(err) {
						reporter.pass(p, dirs != nil, res, nil)
						return res, err
					}
					reporter.pass(p, dirs != nil, res, err)
					return res, err
				}
				eng := engineFor(p)
				eng.HomeNames = homes.get(ctx)
				var res filesync.Result
				var err error
				if dirs == nil {
					res, err = eng.Run(ctx)
				} else {
					res, err = eng.RunDirs(ctx, dirs)
				}
				if err != nil && ctx.Err() != nil && !cliclient.IsUnauthorized(err) {
					// A stop request or a closing sync window is not a failure
					// of the pair; the pass wrote its ledger and says so.
					reporter.pass(p, dirs != nil, res, nil)
					return res, err
				}
				reporter.pass(p, dirs != nil, res, err)
				return res, err
			}

			var failed []string // the pairs a single run did not sync, or not all of
			if dryRun {
				for _, p := range selected(pairs) {
					if p.OnDemand {
						fmt.Fprintf(cmd.OutOrStdout(), "%s  %s (on demand): nothing is planned ahead; files download when opened\n", p.ID, p.Local)
						continue
					}
					if err := printPlan(ctx, cmd, api, st, p); err != nil {
						if so := signedOut(err); so != nil {
							return so
						}
						rep.passFailed(p, err)
						failed = append(failed, p.ID)
					}
				}
				return errPairsFailed(failed)
			}
			if watch <= 0 {
				// Outside the window only a pair's first pass runs (firstPassOwed),
				// and only a pass that is not one is cut when the window closes.
				open := win == nil || win.contains(nowFunc())
				rctx, cancel := context.WithCancel(ctx)
				if win != nil && open {
					rctx, cancel = context.WithDeadline(ctx, win.closesAfter(nowFunc()))
				}
				defer cancel()
				owesFirst := firstPassOwed(st)
				var busy []string
				held := false // a pair the window left for later
				for _, p := range selected(pairs) {
					first := win != nil && owesFirst(p)
					if !first && (!open || rctx.Err() != nil) {
						held = true
						continue
					}
					pctx := rctx
					if first {
						pctx = ctx
					}
					res, err := runPass(pctx, p, nil)
					if so := signedOut(err); so != nil {
						return so
					}
					switch {
					case errors.Is(err, filesync.ErrPairBusy):
						busy = append(busy, p.ID)
					case err != nil && pctx.Err() != nil: // stopped, or the window closed
					case err != nil || len(res.Errors) > 0:
						failed = append(failed, p.ID)
					}
					if ctx.Err() != nil {
						break
					}
					if !first && rctx.Err() != nil {
						held = true
					}
				}
				switch {
				case win == nil || ctx.Err() != nil || !held:
				case open:
					rep.window("window.closed", win, nowFunc())
				default:
					rep.window("window.outside", win, nowFunc())
				}
				if len(failed) > 0 {
					return errPairsFailed(failed)
				}
				if len(busy) > 0 {
					return &exitError{code: exitPairBusy, err: errPairsBusy(busy)}
				}
				return nil
			}
			return runLive(ctx, cmd, rep, st, api, locks, selected, runPass, watchSettings{
				interval: watch, watchMax: watchMax, fullEvery: fullEvery, window: win, live: live,
			}, odHost, func(all []filesync.Pair) []filesync.Pair {
				var out []filesync.Pair
				for _, p := range all {
					if p.OnDemand && (pairID == "" || p.ID == pairID) && (account == "" || p.Account == account) {
						out = append(out, p)
					}
				}
				return out
			})
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON event per line on stdout instead of the plain lines (for programs: the desktop app)")
	c.Flags().StringVar(&pairID, "pair", "", "sync only this pair")
	c.Flags().BoolVar(&pausedAll, "paused", false, "sync nothing in the background (the desktop app's Pause); Files On-Demand folders stay connected, so a file opened in File Explorer still downloads")
	c.Flags().StringVar(&account, "account", "", "sync only pairs recorded against this account")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "show what would happen without changing anything")
	c.Flags().DurationVar(&watch, "watch", 0, "keep running; the safety-net check of every pair runs at this interval (e.g. 30s)")
	c.Flags().BoolVar(&live, "live", true, "with --watch: sync changes as they happen (server change stream + local file-system events); false = interval checks only")
	c.Flags().BoolVar(&quietOut, "quiet", false, "print only the summary line per pair (progress lines still print)")
	c.Flags().IntVar(&transfers, "transfers", 0, "concurrent uploads/downloads per pair (0 = default 4, 1 = fully serial)")
	c.Flags().Int64Var(&limitDown, "limit-down", 0, "cap downloads at this many KiB/s, all transfers together (0 = no limit)")
	c.Flags().Int64Var(&limitUp, "limit-up", 0, "cap uploads at this many KiB/s, all transfers together (0 = no limit)")
	c.Flags().StringVar(&windowArg, "window", "", "only sync between these local times, e.g. 22:00-07:00 (may wrap midnight); a newly added pair's first sync runs at once")
	c.Flags().DurationVar(&watchMax, "watch-max", 5*time.Minute, "with --watch, the longest wait between walks of a quiet pair on a server that cannot report changes")
	c.Flags().DurationVar(&fullEvery, "full-every", 30*time.Minute, "with --watch, walk every pair at least this often even when nothing seems to change (0 = never)")
	return quiet(c)
}

// firstPassOwed reports, for --window, whether a pair's first sync is still
// to come: it has no baseline yet. That pass is not held to the window - it
// runs outside it and is not cut when it closes - and the window applies from
// the pair's second pass on (task #481, GitHub #163: a folder added at noon
// with "Evenings & nights" chosen stayed empty on the computer until 19:00,
// and the person was left asking where the files were). A Files On-Demand
// pair has no first sync to run.
func firstPassOwed(st *filesync.Store) func(filesync.Pair) bool {
	return func(p filesync.Pair) bool { return !p.OnDemand && !st.HasBaseline(p.ID) }
}

// maxKiBPerSecond keeps a --limit-* value from overflowing when it is turned
// into bytes: anything above it (≈ 8 EiB/s) is no limit anyway.
const maxKiBPerSecond = int64(1) << 53

// kibPerSecond is a --limit-* value in bytes per second (0 = no limit).
func kibPerSecond(kib int64) int64 {
	if kib <= 0 || kib > maxKiBPerSecond {
		return 0
	}
	return kib * 1024
}

// watchSettings is what `sync run --watch` was asked for.
type watchSettings struct {
	interval, watchMax, fullEvery time.Duration
	window                        *syncWindow
	// live switches the change stream and the file-system watcher on; off,
	// only the interval's checks find changes.
	live bool
}

// runLive is `sync run --watch` (synclive.go). It holds the lock of every pair
// it syncs in locks, which runPass hands to each pass (synclock.go).
func runLive(ctx context.Context, cmd *cobra.Command, rep *syncReporter, st *filesync.Store, api *cliclient.Client,
	locks *pairLocks,
	selected func([]filesync.Pair) []filesync.Pair,
	runPass func(context.Context, filesync.Pair, []string) (filesync.Result, error),
	ws watchSettings, odHost *onDemandHost, onDemandOf func([]filesync.Pair) []filesync.Pair) error {
	out := cmd.OutOrStdout()
	loop := &liveLoop{
		rep:    rep,
		locker: locks,
		errOut: cmd.ErrOrStderr(),
		loadPairs: func() ([]filesync.Pair, error) {
			all, err := st.LoadPairs()
			if err != nil {
				return nil, err
			}
			// On-demand roots stay connected while paused: opening a file
			// still downloads it (design decision 4).
			odHost.setAll(all)
			odHost.apply(onDemandOf(all))
			return selected(all), nil
		},
		runPass: runPass,
		localChanged: func(p filesync.Pair, dir string) bool {
			changed, err := (&filesync.Engine{Pair: p, Store: st}).LocalDirChanged(dir)
			return err != nil || changed
		},
		changes: func(ctx context.Context, p filesync.Pair, since string) (string, bool, error) {
			return api.Changes(ctx, p.WatchRoot(), since)
		},
		localFP: func(p filesync.Pair) (string, error) {
			if p.OnDemand {
				// ⚠ Never a walk: see syncondemand.go.
				return "", nil
			}
			return filesync.LocalFingerprint(p)
		},
		planner:   newWatchPlanner(ws.interval, ws.watchMax, ws.fullEvery),
		window:    ws.window,
		firstOwed: firstPassOwed(st),
		clock:     nowFunc,
		interval:  ws.interval,
		out:       out,
	}
	if ws.live {
		loop.stream = &cliclient.ChangeStream{
			Client:         api,
			OnChange:       loop.noteRemote,
			OnState:        loop.streamState,
			OnConnected:    loop.streamConnected,
			OnUnauthorized: func(err error) { loop.signedOut(err) },
			OnAccessChanged: func(all bool) {
				if !all {
					loop.noteAccess()
					return
				}
				// Everybody it can concern was told: spread the listings
				// over a moment instead of every client asking at once.
				time.AfterFunc(time.Duration(rand.Int64N(int64(15*time.Second))), loop.noteAccess)
			},
		}
		applyWatchBudgetEnv(os.Getenv)
		odHost.noteLocal = loop.noteLocal
		if lw, err := newLocalWatcher(st.Dir, loop.noteLocal, loop.notePairsFile, loop.localState); err == nil {
			loop.local = lw
		} else {
			// No watcher at all: every pair says so, under its own folder.
			loop.localDown = err
		}
		if !rep.asJSON {
			fmt.Fprintf(out, "Watching: changes on either side are synced as they happen; a safety-net check every %s. Ctrl-C to stop.\n", ws.interval)
		}
	} else if !rep.asJSON {
		fmt.Fprintf(out, "Watching; checking every %s. Ctrl-C to stop.\n", ws.interval)
	}
	return loop.Run(ctx)
}

// printPlan is --dry-run. It answers the question people actually ask before
// letting a sync tool near their files: what are you about to do?
func printPlan(ctx context.Context, cmd *cobra.Command, api *cliclient.Client, st *filesync.Store, p filesync.Pair) error {
	if err := filesync.CheckPlace(p); err != nil {
		return err
	}
	local, _, err := filesync.WalkLocal(p.Local)
	if err != nil {
		return err
	}
	remote, err := filesync.WalkRemote(ctx, apiAdapter{api}, p.Remote, nil)
	if err != nil {
		return err
	}
	base, had, err := st.LoadBaseline(p.ID)
	if err != nil {
		return err
	}
	actions := filesync.Plan(local, remote, base, filesync.Options{FirstRun: !had, Now: time.Now()})
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "%s  %s <-> %s\n", p.ID, p.Local, p.Remote)
	if !had {
		fmt.Fprintln(out, "  (first run - both sides are merged and nothing is deleted)")
	}
	moves, err := st.WaitingMoves(p)
	if err != nil {
		return err
	}
	if len(actions) == 0 && len(moves) == 0 {
		fmt.Fprintln(out, "  already in step")
		return nil
	}
	// Made on the server before anything is compared (`sync do`).
	for _, in := range moves {
		fmt.Fprintf(out, "  %-14s %s -> %s\n", "move", in.From, in.To)
	}
next:
	for _, a := range actions {
		for _, in := range moves {
			if in.Touches(a.Rel) {
				continue next // the move's own two places
			}
		}
		fmt.Fprintf(out, "  %-14s %s  (%s)\n", a.Kind, a.Rel, a.Reason)
	}
	return nil
}

// passReporter prints what each pass did. Every line names its pair: the
// desktop app keeps one status per pair (desktop/src/syncstatus.ts), and a
// terminal running several pairs is easier to read that way too.
//
// failing remembers which pairs' LAST pass failed. A targeted (live) pass that
// found nothing to do — typically the echo of this engine's own upload — stays
// silent, because "already in step" for every echo would bury the lines that
// matter; EXCEPT right after a failure: that clean summary is what tells the
// desktop the failure is over. Without it the stale error stood under the
// folder until the next full check.
type passReporter struct {
	rep     *syncReporter
	failing map[string]bool
}

// newPassReporter reports in plain lines on out and errOut.
func newPassReporter(out, errOut io.Writer) *passReporter {
	return newPassReporterFor(plainReporter(out, errOut))
}

// newPassReporterFor reports through rep (plain lines or the event stream).
func newPassReporterFor(rep *syncReporter) *passReporter {
	return &passReporter{rep: rep, failing: map[string]bool{}}
}

func (r *passReporter) pass(p filesync.Pair, targeted bool, res filesync.Result, err error) {
	if errors.Is(err, filesync.ErrPairBusy) {
		// Not a failure of the pair: another process on this computer is
		// syncing it, and this pass touched nothing. Its own report, so the
		// desktop app says so instead of showing an error (synclock.go).
		r.rep.lockBusy(true, p.ID, err)
		return
	}
	if err != nil {
		r.failing[p.ID] = true
		r.rep.passFailed(p, err)
		return
	}
	failed := len(res.Errors) > 0
	quiet := targeted && res.Planned == 0 && !failed && !r.failing[p.ID]
	r.failing[p.ID] = failed
	if !quiet {
		r.rep.result(p, res)
	}
}

// errNoPairs: `filex sync run` with nothing paired.
var errNoPairs = errors.New("no folders are paired; add one with `filex sync add`")

// pairsBusyError is the one-shot run's closing error when it skipped pairs
// another process on this computer holds (exitPairBusy).
type pairsBusyError struct{ ids []string }

func (e *pairsBusyError) Error() string {
	what, it := "1 pair was", "it"
	if len(e.ids) > 1 {
		what, it = fmt.Sprintf("%d pairs were", len(e.ids)), "them"
	}
	return fmt.Sprintf("%s not synced (%s): another filex on this computer is syncing %s - "+
		"run again once that one has stopped (in the desktop app: Pause sync, or quit it)",
		what, strings.Join(e.ids, ", "), it)
}

func errPairsBusy(ids []string) error { return &pairsBusyError{ids: ids} }

// errPairsFailed is how a one-shot run ends when it could not sync these pairs,
// or not every file of them: what went wrong was said as it did, and this is
// the exit status a script reads (task #300). nil for none.
func errPairsFailed(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return fmt.Errorf("not everything was synced (%s)", strings.Join(ids, ", "))
}

// printResult is writeResult on a command's own streams.
func printResult(cmd *cobra.Command, p filesync.Pair, res filesync.Result) {
	writeResult(cmd.OutOrStdout(), cmd.ErrOrStderr(), p, res)
}

// writeResult reports one pass.
//
// ⚠ The summary says ", N failed" when the pass had errors: a reader that
// clears a pair's error on its next clean summary gets the error TEXT on
// stderr — a different pipe, read in no guaranteed order against stdout.
// Only a summary that carries the verdict itself cannot clear the error it
// came with. (The desktop app reads the --json stream, one ordered pipe:
// syncReporter.result.)
func writeResult(out, errOut io.Writer, p filesync.Pair, res filesync.Result) {
	if res.Planned == 0 && len(res.Errors) == 0 && res.Held == 0 {
		fmt.Fprintf(out, "%s: already in step\n", p.ID)
	} else {
		fmt.Fprintf(out, "%s: %d/%d done - %d up, %d down, %d removed here, %d removed on the server",
			p.ID, res.Applied, res.Planned, res.Uploaded, res.Downloaded, res.DeletedLocal, res.DeletedRemot)
		if res.Conflicts > 0 {
			fmt.Fprintf(out, ", %d kept as both versions", res.Conflicts)
		}
		if res.Identical > 0 {
			fmt.Fprintf(out, ", %d already identical", res.Identical)
		}
		if res.Held > 0 {
			fmt.Fprintf(out, ", %d held for a decision", res.Held)
		}
		if n := len(res.Errors); n > 0 {
			fmt.Fprintf(out, ", %d failed", n)
		}
		fmt.Fprintf(out, "  (%s)\n", res.Duration.Round(time.Millisecond))
	}
	// Report what was NOT done rather than letting a summary imply full coverage.
	for _, e := range res.Errors {
		fmt.Fprintf(errOut, "%s: ! %s\n", p.ID, e)
	}
	// Names the pass could not use as they are (task #238), in the stream's
	// own English sentence: one wording for both. Synced under another name
	// is a note; the rest were not synced.
	for _, nr := range res.Names {
		mark, w := "!", errOut
		if nr.Reason == filesync.ReasonSyncedAs {
			mark, w = "note:", out
		}
		fmt.Fprintf(w, "%s: %s %s\n", p.ID, mark, syncText("en", "pass.name."+nr.Reason, nil,
			srvtext.Vars{"name": nr.Rel, "local": nr.Other, "other": nr.Other}))
	}
	// Not errors: the other side moved while this pass ran, nothing was
	// overwritten, and the next pass keeps both versions.
	for _, rc := range res.Raced {
		fmt.Fprintf(out, "%s: ~ %s - both versions are kept on the next pass\n", p.ID, rc)
	}
	// Worth reading, not a failure: a symlink in a synced folder is reported
	// on every full check for as long as it is there.
	if n := len(res.Skipped); n > 0 {
		fmt.Fprintf(errOut, "%s: note: skipped %d unreadable or non-regular item(s), e.g. %s\n", p.ID, n, res.Skipped[0])
	}
	if res.DeletedLocal > 0 {
		fmt.Fprintf(out, "%s: %d item(s) deleted here because they were deleted on the server - restore them from the server's trash\n",
			p.ID, res.DeletedLocal)
	}
}

// findPair returns the stored pair with this id.
func findPair(st *filesync.Store, id string) (filesync.Pair, error) {
	pairs, err := st.LoadPairs()
	if err != nil {
		return filesync.Pair{}, err
	}
	for _, p := range pairs {
		if p.ID == id {
			return p, nil
		}
	}
	return filesync.Pair{}, fmt.Errorf("no such pair: %s", id)
}

func syncConfirmCmd() *cobra.Command {
	return quiet(&cobra.Command{
		Use:   "confirm <pair-id>",
		Short: "Send the items a pair is holding for a decision to the server",
		Long: "A first run that would upload many files the server does not have, into a\n" +
			"server folder that already has content, holds them instead: with no sync\n" +
			"history, a file that is new here and a file that was deleted on the server\n" +
			"look the same. `confirm` says they are wanted: the next run uploads them.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			p, err := findPair(st, args[0])
			if err != nil {
				return err
			}
			if !p.HoldNew {
				fmt.Fprintf(cmd.OutOrStdout(), "%s is not holding anything.\n", p.ID)
				return nil
			}
			n, err := st.ConfirmHeld(p.ID)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %d held item(s) go to the server on the next run.\n", p.ID, n)
			return nil
		},
	})
}

func syncDiscardCmd(opts *clientOpts, langArg *string) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "discard <pair-id>",
		Short: "Delete from this computer the held files the server still has a copy of",
		Long: "The other answer to a hold: the files are not wanted on the server (typically\n" +
			"they were cleaned up there, and this machine's copy is stale).\n\n" +
			"A held file is DELETED from this computer - not moved anywhere - only when\n" +
			"the server still holds an identical copy of it (the same bytes, sha256): in\n" +
			"your trash on the server, or elsewhere in the pair's storage. Nothing is\n" +
			"then lost. Every other held file stays where it is and stays held, and the\n" +
			"command says why, file by file: the server has no copy, the file changed\n" +
			"after it was held, or the server could not be asked. `filex sync confirm`\n" +
			"sends what is still held; deleting it yourself is the other way.\n\n" +
			"It asks the server, so it needs to be signed in (as `sync run` does). With\n" +
			"--json every report is one JSON object per line, {event, pair, code,\n" +
			"params, message}, the message in the --lang language (docs/SYNC.md).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			want := langWant(*langArg)
			rep := &syncReporter{asJSON: asJSON, lang: srvtext.Pick(want), out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr()}
			st, err := syncStore()
			if err != nil {
				return err
			}
			p, err := findPair(st, args[0])
			if err != nil {
				return err
			}
			api, err := opts.api(true)
			if err != nil {
				return authHint(err)
			}
			api.Program = "sync"
			if asJSON {
				rep.lang = syncLanguage(ctx, want, api)
				rep.hello()
			}
			if !p.HoldNew {
				rep.discardNotHolding(p.ID)
				return nil
			}
			res, err := st.DiscardHeld(ctx, p, newServerCopies(api, p.Remote))
			if err != nil {
				return err
			}
			rep.discardResult(p.ID, res)
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON event per line on stdout instead of the plain lines (for programs: the desktop app)")
	return quiet(c)
}
