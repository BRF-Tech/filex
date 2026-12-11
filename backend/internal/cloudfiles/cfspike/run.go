package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/cloudfiles"
)

func run(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "info":
		build, rev, integ, err := cloudfiles.PlatformVersion()
		out := map[string]any{"platform_build": build, "platform_revision": rev, "platform_integration": integ}
		if err != nil {
			out["platform_error"] = err.Error()
		}
		if err := cloudfiles.Supported(); err != nil {
			out["supported"] = false
			out["supported_error"] = err.Error()
		} else {
			out["supported"] = true
		}
		if m, err := cloudfiles.ProcessPlaceholderMode(); err != nil {
			out["placeholder_mode_error"] = err.Error()
		} else {
			out["placeholder_mode"] = m
		}
		printJSON(out)
		return nil

	case "register", "unregister", "registered":
		id := fs.String("id", "", "sync root id")
		root := fs.String("root", "", "sync root folder")
		name := fs.String("name", "cfspike", "display name")
		icon := fs.String("icon", `%SystemRoot%\system32\imageres.dll,-1043`, "icon resource")
		low := fs.Bool("low", false, "CfRegisterSyncRoot only (no Explorer entry)")
		autoDehydrate := fs.Bool("autodehydrate", false, "let Windows free in-sync files without the provider (AutoDehydrationAllowed)")
		linger := fs.Duration("linger", 0, "unregister: wait this long after the call before exiting")
		lookupFirst := fs.Bool("lookup-first", false, "unregister: look the root up first, as filex's cloudfiles.Unregister does (without it: the bare call, for the lab's red)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		r := cloudfiles.SyncRoot{ID: *id, Path: *root, DisplayName: *name, Icon: os.ExpandEnv(expandWin(*icon)), Version: "1", AutoDehydrate: *autoDehydrate}
		switch {
		case cmd == "registered":
			info, ok, err := cloudfiles.Registration(*id)
			if err != nil {
				return err
			}
			printJSON(map[string]any{"id": *id, "registered": ok, "auto_dehydrate": info.AutoDehydrate})
			return nil
		case cmd == "register" && *low:
			return cloudfiles.RegisterLowLevel(r)
		case cmd == "register":
			return cloudfiles.Register(r)
		case *low:
			return cloudfiles.UnregisterLowLevel(*root)
		default:
			// The two lines say how far the process got: on arm64 it
			// sometimes ends with 0xC0000409 after the registration is gone
			// (#432), and stderr shows whether that was inside the call or
			// after it returned.
			cloudfiles.LookUpBeforeUnregister = *lookupFirst
			fmt.Fprintln(os.Stderr, "unregister: calling")
			err := cloudfiles.Unregister(*id)
			fmt.Fprintf(os.Stderr, "unregister: returned %v\n", err)
			if *linger > 0 {
				time.Sleep(*linger)
				fmt.Fprintln(os.Stderr, "unregister: lingered")
			}
			return err
		}

	case "winrt-stress":
		// What odRegister does - look the root up, then register it - again
		// and again, each WinRT call on a thread of its own (#432).
		id := fs.String("id", "", "sync root id")
		root := fs.String("root", "", "sync root folder")
		n := fs.Int("n", 60, "rounds")
		icon := fs.String("icon", "", "icon resource (none: what cloudfiles does without one)")
		keep := fs.Bool("keep-mta", true, "hold the process's MTA, as filex does")
		if err := fs.Parse(args); err != nil {
			return err
		}
		cloudfiles.KeepMTA = *keep
		r := cloudfiles.SyncRoot{ID: *id, Path: *root, DisplayName: "cfspike stress", Version: "1", Icon: *icon}
		failed, first := 0, ""
		start := time.Now()
		for i := 0; i < *n; i++ {
			fmt.Fprintf(os.Stderr, "round %d\n", i+1)
			_, _, err := cloudfiles.Registration(*id)
			if err == nil {
				err = cloudfiles.Register(r)
			}
			if err != nil {
				failed++
				if first == "" {
					first = fmt.Sprintf("round %d: %v", i+1, err)
				}
			}
		}
		unreg := ""
		if err := cloudfiles.Unregister(*id); err != nil {
			unreg = err.Error()
		}
		printJSON(map[string]any{"rounds": *n, "keep_mta": *keep, "failed": failed, "first_error": first,
			"ms": time.Since(start).Milliseconds(), "unregister_error": unreg})
		return nil

	case "serve":
		root := fs.String("root", "", "sync root folder (registered)")
		src := fs.String("src", "", "the folder that plays the server")
		populate := fs.String("populate", "one", "one, batch or create")
		ready := fs.String("ready", "", "file written once connected")
		stop := fs.String("stop", "", "file whose appearance stops the server")
		logPath := fs.String("log", "", "JSON lines log (stderr as well)")
		delay := fs.Duration("delay", 0, "pause before each block sent (to test cancellation)")
		limit := fs.Duration("for", 10*time.Minute, "longest run")
		selfHydrate := fs.String("selfhydrate", "", "file that, when it appears, names a path this process hydrates itself (CfHydratePlaceholder from the provider's own process)")
		selfDehydrate := fs.String("selfdehydrate", "", "file that, when it appears, names a path this process frees itself (CfDehydratePlaceholder from the provider's own process, as the engine does)")
		dehydrateNotify := fs.Bool("dehydrate-notify", false, "register NOTIFY_DEHYDRATE (the provider is asked before Windows frees a file's space)")
		dehydrateVeto := fs.Bool("dehydrate-veto", false, "with -dehydrate-notify: refuse every dehydration asked")
		dehydrateSelf := fs.Bool("dehydrate-self", false, "with -dehydrate-notify: allow, then free the file from this process as well")
		unpinWatch := fs.Bool("unpinwatch", false, "watch the root and free files marked unpinned (attrib +U, Explorer's Free up space) from this process, as the engine does")
		selfList := fs.String("selflist", "", "file that, when it appears, names a folder this process lists itself (does a listing from the provider's own process make Windows ask it for the folder?)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		mode, err := cloudfiles.ParsePopulate(*populate)
		if err != nil {
			return err
		}
		lg, err := newLogger(*logPath)
		if err != nil {
			return err
		}
		defer lg.close()
		p := &mirror{root: *root, src: *src, delay: *delay, log: lg.event, dehydrateVeto: *dehydrateVeto, dehydrateSelf: *dehydrateSelf}
		conn, err := cloudfiles.Connect(*root, p, cloudfiles.ConnectOptions{Populate: mode, Log: lg.event, DehydrateNotify: *dehydrateNotify})
		if err != nil {
			return err
		}
		lg.event("connected", "root", *root, "src", *src, "populate", mode.String())
		if *unpinWatch {
			wctx, wcancel := context.WithCancel(context.Background())
			defer wcancel()
			go func() {
				err := cloudfiles.WatchTree(wctx, *root, func(path string) {
					st, err := cloudfiles.GetState(path)
					if err != nil || !st.Placeholder || !st.Unpinned || st.OnDisk == 0 || !st.InSync {
						return
					}
					t0 := time.Now()
					err = cloudfiles.Dehydrate(path)
					if err == nil {
						err = cloudfiles.SetPin(path, cloudfiles.PinUnspecified, false)
					}
					lg.event("unpin_dehydrate", "path", path, "ms", time.Since(t0).Milliseconds(), "err", fmt.Sprint(err))
				})
				lg.event("unpin_watch_ended", "err", fmt.Sprint(err))
			}()
		}
		if *ready != "" {
			if err := os.WriteFile(*ready, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
				_ = conn.Close()
				return err
			}
		}
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		deadline := time.After(*limit)
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
	wait:
		for {
			select {
			case <-sig:
				break wait
			case <-deadline:
				lg.event("time_limit", "for", limit.String())
				break wait
			case <-tick.C:
				if *selfHydrate != "" {
					if b, err := os.ReadFile(*selfHydrate); err == nil {
						_ = os.Remove(*selfHydrate)
						target := strings.TrimSpace(string(b))
						go func() {
							t0 := time.Now()
							err := cloudfiles.Hydrate(target)
							lg.event("self_hydrate", "path", target, "ms", time.Since(t0).Milliseconds(), "err", fmt.Sprint(err))
						}()
					}
				}
				if *selfDehydrate != "" {
					if b, err := os.ReadFile(*selfDehydrate); err == nil {
						_ = os.Remove(*selfDehydrate)
						target := strings.TrimSpace(string(b))
						go func() {
							t0 := time.Now()
							err := cloudfiles.Dehydrate(target)
							lg.event("self_dehydrate", "path", target, "ms", time.Since(t0).Milliseconds(), "err", fmt.Sprint(err))
						}()
					}
				}
				if *selfList != "" {
					if b, err := os.ReadFile(*selfList); err == nil {
						_ = os.Remove(*selfList)
						target := strings.TrimSpace(string(b))
						go func() {
							t0 := time.Now()
							entries, err := os.ReadDir(target)
							lg.event("self_list", "path", target, "entries", len(entries), "ms", time.Since(t0).Milliseconds(), "err", fmt.Sprint(err))
						}()
					}
				}
				if *stop != "" {
					if _, err := os.Stat(*stop); err == nil {
						break wait
					}
				}
			}
		}
		err = conn.Close()
		lg.event("closed", "err", fmt.Sprint(err))
		return err

	case "release":
		root := fs.String("root", "", "sync root folder (no provider connected)")
		dry := fs.Bool("n", false, "only say what would happen")
		if err := fs.Parse(args); err != nil {
			return err
		}
		counts := map[string]int{}
		items := []map[string]string{}
		err := cloudfiles.Release(*root, *dry, func(what, path string) {
			counts[what]++
			items = append(items, map[string]string{"what": what, "path": path})
		})
		out := map[string]any{"counts": counts, "items": items, "dry_run": *dry}
		if err != nil {
			out["error"] = err.Error()
		}
		printJSON(out)
		return err

	case "state":
		out := []map[string]any{}
		for _, p := range args {
			st, err := cloudfiles.GetState(p)
			m := map[string]any{"path": p, "placeholder": st.Placeholder, "sync_root": st.SyncRoot, "in_sync": st.InSync, "partial": st.Partial, "pinned": st.Pinned, "unpinned": st.Unpinned, "on_disk": st.OnDisk, "identity": string(st.Identity)}
			if err != nil {
				m["error"] = err.Error()
			}
			out = append(out, m)
		}
		printJSON(out)
		return nil

	case "hydrate", "dehydrate", "pin", "unpin":
		within := fs.Duration("within", 0, "wait limit (cloudfiles.OpLimit; HydrateStall for hydrate); 0 keeps the package's")
		if err := fs.Parse(args); err != nil {
			return err
		}
		args = fs.Args()
		if len(args) != 1 {
			return fmt.Errorf("%s [-within D] PATH", cmd)
		}
		if *within > 0 {
			cloudfiles.OpLimit = *within
			cloudfiles.HydrateStall = *within
		}
		switch cmd {
		case "hydrate":
			return cloudfiles.Hydrate(args[0])
		case "dehydrate":
			return cloudfiles.Dehydrate(args[0])
		case "pin":
			return cloudfiles.SetPin(args[0], cloudfiles.PinPinned, false)
		default:
			return cloudfiles.SetPin(args[0], cloudfiles.PinUnpinned, false)
		}

	case "insync":
		if len(args) != 2 {
			return errors.New("insync PATH true|false")
		}
		v, err := strconv.ParseBool(args[1])
		if err != nil {
			return err
		}
		return cloudfiles.SetInSync(args[0], v)

	case "create":
		dir := fs.String("dir", "", "folder to create in")
		name := fs.String("name", "", "leaf name")
		size := fs.Int64("size", 0, "file size")
		folder := fs.Bool("folder", false, "a folder placeholder")
		if err := fs.Parse(args); err != nil {
			return err
		}
		return cloudfiles.CreatePlaceholder(*dir, cloudfiles.Placeholder{Name: *name, Dir: *folder, Size: *size, Modified: time.Now(), Identity: []byte("created:" + *name), Populated: *folder})
	}
	return fmt.Errorf("unknown command %q", cmd)
}

// expandWin turns %VAR% into ${VAR} for os.ExpandEnv.
func expandWin(s string) string {
	out := []rune{}
	open := false
	for _, r := range s {
		if r == '%' {
			if open {
				out = append(out, '}')
			} else {
				out = append(out, '$', '{')
			}
			open = !open
			continue
		}
		out = append(out, r)
	}
	return string(out)
}
