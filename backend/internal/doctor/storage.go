package doctor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/plugin"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

func probe(ctx context.Context, st *model.Storage, inServer bool) (Level, string) {
	if st.ReadOnly {
		return OK, "storage_readonly"
	}
	if !inServer && strings.HasPrefix(st.Driver, plugin.DriverPrefix) {
		return Warning, "storage_plugin"
	}
	drv, err := storage.Get(st.Driver)
	if err != nil {
		return Error, "storage_error"
	}
	cfg := map[string]any{}
	if len(st.ConfigJSON) > 0 && json.Unmarshal(st.ConfigJSON, &cfg) != nil {
		return Error, "storage_error"
	}
	// Local.Init creates a missing root; that could hide a missing mount.
	var rmdir func(string) error
	if st.Driver == "local" {
		root, _ := cfg["path"].(string)
		if root == "" {
			root, _ = cfg["root"].(string)
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			return Error, "storage_error"
		}
		// os.Remove takes a directory only while it is empty, in one step.
		rmdir = func(rel string) error { return os.Remove(filepath.Join(root, filepath.FromSlash(rel))) }
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if drv.Init(ctx, cfg) != nil {
		return Error, "storage_error"
	}
	if closer, ok := drv.(io.Closer); ok {
		defer closer.Close()
	}
	return roundTrip(ctx, drv, rmdir)
}

// probeDir holds the probe object: the soft-delete bin, which filex keeps on
// most writable storages already and which no listing, search, share or sync
// shows (syspath). A storage without a bin gets one for the probe only, and
// it goes again afterwards (dropMadeDir): a run must leave nothing behind.
//
// ⚠ On an S3 bucket with versioning on, deleting the probe leaves a delete
// marker (and the probe's one version) behind it, as every delete there does;
// the bucket's lifecycle rules decide when those go.
const probeDir = syspath.Trash

// roundTrip writes, reads back and deletes one small object in probeDir.
// rmdir, when the driver has real directories that can be removed only while
// empty (a local disk), is that call; nil otherwise.
func roundTrip(ctx context.Context, drv storage.Driver, rmdir func(string) error) (level Level, key string) {
	writer, wok := drv.(storage.Writer)
	deleter, dok := drv.(storage.Deleter)
	caps := drv.Capabilities()
	if !caps.Write {
		return OK, "storage_readonly"
	}
	if !wok || !dok || !caps.Delete || !caps.Read {
		return Error, "storage_error"
	}
	_, statErr := drv.Stat(ctx, probeDir)
	made := errors.Is(statErr, storage.ErrNotFound)
	var nonce [32]byte
	rand.Read(nonce[:])
	path := probeDir + "/doctor-" + hex.EncodeToString(nonce[:16])
	payload := nonce[16:]
	// A timed-out upload may have landed despite the error. Attempt cleanup
	// even then, but keep the write failure as the primary diagnosis.
	writeErr := writer.Write(ctx, path, bytes.NewReader(payload), int64(len(payload)))
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if deleter.Delete(cleanup, path) != nil && writeErr == nil {
			level, key = Error, "storage_cleanup"
			return
		}
		if made {
			dropMadeDir(cleanup, drv, deleter, rmdir)
		}
	}()
	if writeErr != nil {
		return Error, "storage_error"
	}
	body, err := drv.Read(ctx, path)
	if err != nil {
		return Error, "storage_error"
	}
	got, err := io.ReadAll(io.LimitReader(body, int64(len(payload)+1)))
	if body.Close() != nil || err != nil || !bytes.Equal(got, payload) {
		return Error, "storage_error"
	}
	return OK, "storage_ok"
}

// dropMadeDir takes away the bin the probe made, and only while it holds
// nothing: a file someone deleted meanwhile went into it and stays there.
// Best effort: a bin left behind is filex's own, hidden directory.
func dropMadeDir(ctx context.Context, drv storage.Driver, deleter storage.Deleter, rmdir func(string) error) {
	if rmdir != nil {
		_ = rmdir(probeDir)
		return
	}
	// An object store has no folder once its last key is gone.
	obj, err := drv.Stat(ctx, probeDir)
	if err != nil || obj.Kind != storage.KindDirectory {
		return
	}
	// ⚠ Delete takes a directory with whatever is in it (an object store
	// deletes every key under the prefix), so it is asked only for one that
	// lists empty, a moment after the probe made it.
	if items, err := drv.List(ctx, probeDir); err == nil && len(items) == 0 {
		_ = deleter.Delete(ctx, probeDir)
	}
}
