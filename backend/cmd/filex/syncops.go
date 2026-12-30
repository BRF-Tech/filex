package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/spf13/cobra"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/ondemand"
)

// `filex sync do` and `filex sync pending`: what the desktop's window does and
// shows while the server is away. Neither of them asks the server anything.

// opAnswer is what `sync do` says, one JSON object.
type opAnswer struct {
	OK bool `json:"ok"`
	// Code is why not (filesync.Op*), Error the same in English.
	Code  string `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
	filesync.LocalOpDone
}

func syncDoCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "do <pair-id>",
		Short: "Make a folder, add, move or delete in a synced folder without the server",
		Long: "Carry out one change in a pair's folder and keep what the server is to be\n" +
			"told about it; the next pass sends it. A file or folder that is renamed or\n" +
			"moved this way is moved on the server too, and keeps its versions, share\n" +
			"links, tags and comments.\n\n" +
			"The change is one JSON object on standard input:\n\n" +
			"  {\"op\":\"mkdir\",\"path\":\"Reports/2026\"}\n" +
			"  {\"op\":\"add\",\"path\":\"Reports/a.pdf\",\"local\":\"/home/me/a.pdf\"}\n" +
			"  {\"op\":\"move\",\"path\":\"Reports/a.pdf\",\"to\":\"Archive/b.pdf\"}\n" +
			"  {\"op\":\"remove\",\"path\":\"Reports/a.pdf\"}\n\n" +
			"Paths are relative to the pair, in the server's names. \"remove\" deletes\n" +
			"nothing: it checks, and answers with the file to delete (the desktop app\n" +
			"puts it into the computer's trash).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var op filesync.LocalOp
			if err := json.NewDecoder(io.LimitReader(cmd.InOrStdin(), 1<<20)).Decode(&op); err != nil {
				return fmt.Errorf("read the change from standard input: %w", err)
			}
			st, err := syncStore()
			if err != nil {
				return err
			}
			var done filesync.LocalOpDone
			p, err := findPair(st, args[0])
			if err != nil {
				err = &filesync.LocalOpError{Code: filesync.OpOutsidePair, Err: err}
			} else {
				done, err = st.Do(cmd.Context(), p, op, "")
			}
			if !asJSON {
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), done.Local)
				return nil
			}
			ans := opAnswer{OK: err == nil, LocalOpDone: done}
			if err != nil {
				ans.Code, ans.Error = filesync.OpFailed, err.Error()
				var oe *filesync.LocalOpError
				if errors.As(err, &oe) {
					ans.Code = oe.Code
				}
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(ans)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "answer with one JSON object")
	return quiet(c)
}

// pendingCap is how many items `sync pending` lists; the count is of all.
const pendingCap = 500

type pendingList struct {
	Items  []filesync.PendingItem `json:"items"`
	Total  int                    `json:"total"`
	Capped bool                   `json:"capped"`
	// Unread are the pairs whose list could not be made.
	Unread []string `json:"unread,omitempty"`
}

func syncPendingCmd() *cobra.Command {
	var asJSON bool
	var account string
	c := &cobra.Command{
		Use:   "pending [pair-id]",
		Short: "Show what was changed here and is not on the server yet",
		Long: "List the changes made on this computer that the server does not have yet,\n" +
			"and those that ended otherwise than they were meant. The server is not asked.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := syncStore()
			if err != nil {
				return err
			}
			pairs, err := st.LoadPairs()
			if err != nil {
				return err
			}
			list := pendingList{Items: []filesync.PendingItem{}}
			for _, p := range pairs {
				if len(args) == 1 && p.ID != args[0] || account != "" && p.Account != account {
					continue
				}
				items, err := pendingIn(cmd, st, p)
				if err != nil {
					// What was found is said all the same.
					list.Unread = append(list.Unread, p.ID)
					fmt.Fprintf(cmd.ErrOrStderr(), "%s: %v\n", p.ID, err)
				}
				list.Items = append(list.Items, items...)
			}
			// What needs the person first.
			sort.SliceStable(list.Items, func(i, j int) bool {
				return list.Items[i].Problem != nil && list.Items[j].Problem == nil
			})
			list.Total = len(list.Items)
			if list.Total > pendingCap {
				list.Items, list.Capped = list.Items[:pendingCap], true
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(list)
			}
			for _, it := range list.Items {
				what, name := it.Kind, it.Path
				if it.From != "" {
					name = it.From + " -> " + it.Path
				}
				if it.Problem != nil {
					what += " (" + *it.Problem + ")"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  %s\n", it.Pair, what, name)
			}
			if list.Capped {
				fmt.Fprintf(cmd.OutOrStdout(), "... and %d more\n", list.Total-pendingCap)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON object")
	c.Flags().StringVar(&account, "account", "", "only the pairs of this account label")
	return quiet(c)
}

func pendingIn(cmd *cobra.Command, st *filesync.Store, p filesync.Pair) ([]filesync.PendingItem, error) {
	if !p.OnDemand {
		return st.Pending(cmd.Context(), p, "")
	}
	// A Files On-Demand folder keeps its renames and deletions in a queue of
	// its own, and Windows knows what was made or changed in it.
	q, err := ondemand.OpenQueue(odQueuePath(st, p.ID))
	if err != nil {
		return nil, err
	}
	out, err := st.Problems(p)
	if err != nil {
		return nil, err
	}
	listed, gone := map[string]bool{}, map[string]bool{}
	for _, op := range q.Ops() {
		it := filesync.PendingItem{Pair: p.ID, Kind: op.Kind, Since: op.Added.UTC().Format(time.RFC3339)}
		from, ok := filesync.BelowRemote(p.Remote, op.From)
		if !ok {
			continue
		}
		it.Path = from
		if op.Kind == "move" {
			it.From = from
			if to, ok := filesync.BelowRemote(p.Remote, op.To); ok {
				it.Path = to
			}
		}
		if op.LastErr != "" {
			code := filesync.ProblemBusy
			it.Problem = &code
		}
		// Windows reports a file put into the recycle bin twice: it is moved
		// out of the folder, and it is gone.
		if op.Kind == "remove" && gone[from] {
			continue
		}
		gone[from] = op.Kind == "remove"
		listed[it.Path] = op.Kind == "move"
		out = append(out, it)
	}
	host := newOnDemandHost(st, nil, nil, nil)
	pairs, err := st.LoadPairs()
	if err != nil {
		return nil, err
	}
	host.setAll(pairs)
	made, err := odWaiting(cmd.Context(), p, host.skipFor(p.ID))
	for _, w := range made {
		rel, ok := filesync.BelowRemote(p.Remote, w.Remote)
		if !ok || listed[rel] {
			continue // said by its move already
		}
		kind := "changed"
		if w.New {
			kind = "new"
		}
		out = append(out, filesync.PendingItem{Pair: p.ID, Path: rel, Kind: kind, Dir: w.Dir, Since: w.Mod.UTC().Format(time.RFC3339)})
	}
	return out, err
}

// odWaitingLimit is how long a Files On-Demand folder is looked through: each
// item is a question to Windows, and somebody waits for the list.
const odWaitingLimit = 20 * time.Second

// odWaiting is what was made or changed in p's folder and waits (tests stand
// in for Windows here).
var odWaiting = func(ctx context.Context, p filesync.Pair, skip func(string) bool) ([]ondemand.Waiting, error) {
	ctx, stop := context.WithTimeout(ctx, odWaitingLimit)
	defer stop()
	prov := &ondemand.Provider{Root: p.Local, P: ondemand.System{}, Skip: skip}
	return prov.Waiting(ctx)
}
