package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"
	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/filesync"
	"github.com/brf-tech/filex/backend/internal/homename"
	"github.com/brf-tech/filex/backend/internal/localname"
)

// Read-only advice for desktop Keep. The normal sync add stores the
// chosen name once, as Pair.Local. Empty means use the original mirror.
func syncKeepCmd(opts *clientOpts) *cobra.Command {
	return quiet(&cobra.Command{Use: "keep-name <mirror> <remote>", Hidden: true, Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			rp, err := cliclient.ParseRemotePath(args[1])
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(keepHomeLeaf(cmd.Context(), opts, rp, args[0]))
		}})
}

// keepHomeLeaf is the leaf a mirror of its own of the own folder rp gets
// beside mirror (the uid's path the desktop would use): homename's choice
// (Names.Keep), judged here by the same rule the engine's step 2b judges a
// name in a parent pair (filesync localnames.go, pick):
//
//   - no item of the server folder has the name;
//   - free here, or a folder no pair holds (nor holds anything inside or
//     around it): one an earlier pairing of this folder left behind ("Keep
//     online only" leaving the local copy), which the new pair compares and
//     takes over instead of downloading the folder a second time beside it.
//
// Anything it cannot tell for sure (no names, the server folder cannot be
// listed, the pairs cannot be read) keeps the uid, as before 0.69.
func keepHomeLeaf(ctx context.Context, opts *clientOpts, rp cliclient.RemotePath, mirror string) string {
	if !homename.IsUID(rp.Base()) || filepath.Base(mirror) != rp.Base() {
		return ""
	}
	if _, err := os.Lstat(mirror); !os.IsNotExist(err) {
		return ""
	}
	st, err := syncStore()
	if err != nil {
		return ""
	}
	pairs, err := st.LoadPairs()
	if err != nil {
		return ""
	}
	api, err := opts.api(true)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, homeNamesWait)
	defer cancel()
	names := newHomeNamer(api).get(ctx)
	if names.Label(rp.String()) == "" {
		return ""
	}
	listing, err := api.List(ctx, rp.Dir().String())
	if err != nil {
		return ""
	}
	taken := map[string]bool{}
	for _, f := range listing.Files {
		taken[localname.Key(localname.Safe(f.Basename, runtime.GOOS), runtime.GOOS)] = true
	}
	held := func(p string) bool {
		for _, pair := range pairs {
			if filesync.Within(p, pair.Local) || filesync.Within(pair.Local, p) {
				return true
			}
		}
		return false
	}
	return names.Keep(rp.String(), runtime.GOOS, func(leaf string) bool {
		if filesync.IgnoredName(leaf) || taken[localname.Key(leaf, runtime.GOOS)] {
			return false
		}
		at := filepath.Join(filepath.Dir(mirror), leaf)
		info, err := os.Lstat(at)
		if os.IsNotExist(err) {
			return true
		}
		return err == nil && info.IsDir() && !held(at)
	})
}
