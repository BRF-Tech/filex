package writehook

import (
	"context"
	"log/slog"
)

// OverwriteGuardFunc runs BEFORE a destructive write and may refuse it.
//
// The mirror image of OnFileWritten: that hook fans out the side effects of a
// write that already happened; this one is the last moment at which the bytes
// about to be replaced still exist. `rel` is the storage-relative path of the
// file that is about to be written, in whatever spelling the caller has —
// leading slash optional, since pathkey.Hash cleans the path it is given.
//
// Returning an error MUST abort the write. Versioning is the only guard today,
// and losing history is not a reason to lose the file: if the snapshot cannot
// be taken, the surface answers 503 rather than overwriting unrecoverably.
type OverwriteGuardFunc func(ctx context.Context, storageID int64, rel string) error

// overwriteGuard stays nil until ConfigureOverwriteGuard wires it at startup,
// so an unwired deployment (and every existing test) behaves exactly as before.
// Package-level, like the Configure/OnFileWritten pair above it: this package
// is already the process-wide seam every write surface reaches for without
// threading a dependency through half the handler tree.
var overwriteGuard OverwriteGuardFunc

// guardFailsOpen: the installed guard lets a write through when it fails.
var guardFailsOpen bool

// ConfigureOverwriteGuard installs the process-wide pre-write guard. Call once
// at boot, after the versioning service exists. nil disables it.
func ConfigureOverwriteGuard(g OverwriteGuardFunc) { overwriteGuard, guardFailsOpen = g, false }

// ConfigureFailOpenGuard installs g so that its failure lets the write through
// (FILEX_VERSIONS_FAIL_OPEN=1), with a line in the log for each.
func ConfigureFailOpenGuard(g OverwriteGuardFunc) {
	overwriteGuard, guardFailsOpen = func(ctx context.Context, storageID int64, rel string) error {
		if err := g(ctx, storageID, rel); err != nil {
			slog.Warn("overwrite proceeding without a snapshot",
				slog.Int64("storage", storageID),
				slog.String("path", rel),
				slog.String("err", err.Error()))
		}
		return nil
	}, true
}

// BeforeOverwrite runs the configured guard. Safe to call unconditionally from
// any write surface; a nil guard is a no-op returning nil.
func BeforeOverwrite(ctx context.Context, storageID int64, rel string) error {
	if overwriteGuard == nil {
		return nil
	}
	return overwriteGuard(ctx, storageID, rel)
}

// OverwriteGuarded reports whether every overwrite keeps what it replaces or is
// refused: a guard is installed, and it does not let a write through when it
// fails (ConfigureFailOpenGuard).
//
// It exists for the one surface whose own API already offers to snapshot the
// bytes it is about to replace: POST /api/files/versions/restore takes a
// `snapshot_current` flag. Where this is true, BeforeOverwrite takes that same
// snapshot, and doing both would record the identical content twice and spend a
// version slot on it. Where it is false the flag has to keep working: with the
// guard off (FILEX_VERSIONS_ON_OVERWRITE=0) an operator would otherwise
// silently lose the explicit one too, and with one that fails open
// (FILEX_VERSIONS_FAIL_OPEN=1) a person who asked for the current content to be
// kept would be told that it was, and it might not have been.
func OverwriteGuarded() bool { return overwriteGuard != nil && !guardFailsOpen }
