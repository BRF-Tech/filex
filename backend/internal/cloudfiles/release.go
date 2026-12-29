package cloudfiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Release turns the placeholders under root into what stays on this
// computer once the folder is no longer on demand (`filex sync on-demand
// unregister`, the uninstaller):
//
//   - a file whose bytes are here becomes an ordinary file ("revert", or
//     "keep-unsynced" when it changed here and never reached the server);
//   - a file whose bytes are only on the server is deleted ("delete");
//   - a server folder that ends up empty goes ("delete-folder"), one that
//     still holds something stays as an ordinary folder ("keep-folder");
//   - anything made here (not a placeholder) is left alone.
//
// ⚠ No provider may be connected to root (the caller holds the pair's
// lock): with one connected, every deletion here would reach the server.
// With dryRun nothing changes and say still tells what would; a folder
// Windows never listed is then reported as going without being read.
// Root itself is not touched: unregistering it is the caller's next step.
func Release(root string, dryRun bool, say func(what, path string)) error {
	if say == nil {
		say = func(string, string) {}
	}
	// A root Windows never listed holds nothing of the server's, and
	// reading it with no provider connected fails. One registered again
	// over its old self says the same and still holds files (lab run 6):
	// what can be read is released.
	if st, err := GetState(root); err == nil && st.Partial {
		if _, err := os.ReadDir(root); err != nil {
			return nil
		}
	}
	return releaseSettled(func() error {
		_, err := release(root, dryRun, say)
		return err
	}, func() error { return settle(root) })
}

// errProviderTerminated is ERROR_CLOUD_FILE_PROVIDER_TERMINATED, "The cloud
// file provider exited unexpectedly".
const errProviderTerminated = syscall.Errno(404)

// releaseSettled runs release, and once more after settle when it ran into
// a file whose download was cut. A provider that ends without disconnecting
// (killed, crashed) while a program waits for a file leaves that file
// answering every open and delete with errProviderTerminated. Waiting does
// not help (90 s of trying, Windows lab, #214); a provider that connects
// and disconnects in order does. release may run again over its own work.
func releaseSettled(release, settle func() error) error {
	err := release()
	if !errors.Is(err, errProviderTerminated) {
		return err
	}
	if serr := settle(); serr != nil {
		return errors.Join(err, serr)
	}
	return release()
}

// settle connects to root and disconnects again.
func settle(root string) error {
	c, err := Connect(root, refuser{}, ConnectOptions{})
	if err != nil {
		return err
	}
	return c.Close()
}

// errLettingGo is what a refuser answers.
var errLettingGo = errors.New("cloudfiles: the folder is being let go")

// refuser is the provider of a root that is being released: nothing is
// listed, sent, deleted or renamed through it, so what a program does in the
// folder in that moment neither reaches the server nor marks a folder as
// listed that was not.
type refuser struct{ NopProvider }

func (refuser) FetchPlaceholders(context.Context, *Request) ([]Placeholder, error) {
	return nil, errLettingGo
}
func (refuser) FetchData(context.Context, *Request, int64, int64, *DataWriter) error {
	return errLettingGo
}
func (refuser) Delete(context.Context, *Request, DeleteInfo) error { return errLettingGo }
func (refuser) Rename(context.Context, *Request, RenameInfo) error { return errLettingGo }

// release handles the entries of dir and returns how many stay in it.
func release(dir string, dryRun bool, say func(what, path string)) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	stay := 0
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		st, err := GetState(path)
		if err != nil || !st.Placeholder {
			stay++ // made here: untouched
			continue
		}
		if e.IsDir() {
			gone, err := releaseDir(path, st, dryRun, say)
			if err != nil {
				return stay, err
			}
			if !gone {
				stay++
			}
			continue
		}
		info, err := e.Info()
		if err != nil {
			return stay, err
		}
		if st.Partial || st.OnDisk == 0 && info.Size() > 0 {
			say("delete", path)
			if !dryRun {
				if err := os.Remove(path); err != nil {
					return stay, err
				}
			}
			continue
		}
		stay++
		what := "revert"
		if !st.InSync {
			what = "keep-unsynced"
		}
		say(what, path)
		if !dryRun {
			if err := Revert(path); err != nil {
				return stay, err
			}
		}
	}
	return stay, nil
}

// releaseDir handles one server folder and reports whether it went.
func releaseDir(path string, st State, dryRun bool, say func(what, path string)) (bool, error) {
	if st.Partial {
		if dryRun {
			say("delete-folder", path)
			return true, nil
		}
		// Windows never listed it, so nothing of the server's is here, and
		// reverting it would need the provider (CfRevertPlaceholder: "the
		// cloud file provider is not running", lab run 3). It goes as it
		// is; one that holds something refuses and is reverted below.
		if err := os.Remove(path); err == nil {
			say("delete-folder", path)
			return true, nil
		}
	}
	if !dryRun {
		// An ordinary folder first, so reading it never asks a provider for
		// a listing: a folder Windows never listed may still hold files
		// written into it by path.
		if err := Revert(path); err != nil {
			return false, err
		}
	}
	n, err := release(path, dryRun, say)
	if err != nil {
		return false, err
	}
	if n > 0 {
		say("keep-folder", path)
		return false, nil
	}
	say("delete-folder", path)
	if !dryRun {
		if err := os.Remove(path); err != nil {
			return false, err
		}
	}
	return true, nil
}
