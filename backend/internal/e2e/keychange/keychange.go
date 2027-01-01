// Package keychange answers whether the key of an end-to-end encrypted folder
// was replaced after a moment, for a restore of ONE thing from before it: a
// version of a file (internal/versioning) or an item of the trash
// (internal/trash). Both ask here, so both follow one rule.
//
// A re-key wraps the key of every file in the folder anew (docs/
// E2E-ENCRYPTION.md → "Re-keying"). Versions and what is in the trash keep the
// old wrapping, and nobody can open them in the folder any more: put back, they
// are files that open with no password. Rewind leaves the same files alone
// (internal/rewind, encrypted_since).
//
// ⚠ A new password alone replaces no key, and everything from before it still
// opens. Rewind, which judges thousands of files at once, does not tell the two
// apart; a person who asks for one file is not refused for it. What tells them
// apart, the surest first:
//
//   - the version of the key file that was in force at the moment, where it is
//     still there: the same key in the same slot is the same key;
//   - the audit log: every rewrite of a key file is in it with what changed
//     (e2e/keyfilewatch);
//   - the journal (file_changes): a change of the key file that the audit log
//     does not explain counts as a new key. It was made on the disk itself, or
//     while no version was kept to compare it with.
package keychange

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/apierr"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/plaindoor"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// Code is the refusal's code (docs/API-ERRORS.md).
const Code = "before_key_change"

// ErrReplaced: what would be restored is from before the folder's key was
// replaced. It carries Code (apierr).
var ErrReplaced = errors.New("the encrypted folder's key was replaced after this was saved, and no password opens it there any more")

// Store is what the question needs of db.Store.
type Store interface {
	GetNodeByPath(ctx context.Context, storageID int64, pathHash string) (*model.Node, error)
	EachChangeOf(ctx context.Context, nodes []int64, sinceMs, to int64, fn func(*model.FileChange) error) error
	ListNodeVersions(ctx context.Context, nodeID int64) ([]*model.NodeVersion, error)
	ListAuditFiltered(ctx context.Context, userID *int64, action string, from, to *time.Time, limit, offset int) ([]*db.AuditEntryWithUser, int64, error)
}

// Check is nil when what lay at rel at the moment `at` still opens there as far
// as filex can know, ErrReplaced when the key was replaced since, and
// e2e.ErrUnknown when nobody could tell. Nothing outside an encrypted folder is
// refused, nor is an encrypted folder itself (it brings its own key file) or a
// key file.
func Check(ctx context.Context, store Store, resolve plaindoor.Resolver, storageID int64, rel string, at time.Time) error {
	rel = strings.Trim(rel, "/")
	if path.Base(rel) == e2e.MarkerName {
		return nil
	}
	root, enc, err := plaindoor.RootAt(ctx, store, plaindoor.AskStorage(ctx, resolve, storageID), storageID, leafname.Folder(rel))
	if err != nil || !enc {
		return err
	}
	key := path.Join(strings.Trim(root, "/"), e2e.MarkerName)
	node, err := store.GetNodeByPath(ctx, storageID, pathkey.Hash(storageID, key))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && node == nil) {
		return nil // not catalogued yet: nothing is known about its past
	}
	if err != nil {
		return plaindoor.Unknown(err)
	}
	replaced, err := since(ctx, store, resolve, node, key, at)
	if err != nil {
		return plaindoor.Unknown(err)
	}
	if replaced {
		return apierr.New(Code, nil, ErrReplaced)
	}
	return nil
}

func since(ctx context.Context, store Store, resolve plaindoor.Resolver, node *model.Node, key string, at time.Time) (bool, error) {
	if same, err := sameKeyAsAt(ctx, store, resolve, node, key, at); err != nil || same {
		return false, err
	}
	told, rekeyed, sameSecond, err := audited(ctx, store, node, at)
	if err != nil || rekeyed {
		return rekeyed, err
	}
	changes := 0
	err = store.EachChangeOf(ctx, []int64{node.ID}, at.UnixMilli(), math.MaxInt64, func(c *model.FileChange) error {
		if c.Kind == model.ChangeCreate || c.Kind == model.ChangeContent {
			changes++
		}
		return nil
	})
	return changes > told || (sameSecond && changes > 0), err
}

// audited reads the rewrites of the key file since at: how many are known to
// have left the key alone, and whether one replaced it. One that did so in the
// very second of at is before or after it; the journal, in milliseconds, says.
func audited(ctx context.Context, store Store, node *model.Node, at time.Time) (told int, rekeyed, sameSecond bool, err error) {
	// The log counts whole seconds.
	from := at.UTC().Truncate(time.Second)
	ask := from.Add(-time.Second)
	id := strconv.FormatInt(node.ID, 10)
	const page = 500
	for offset := 0; ; offset += page {
		rows, _, err := store.ListAuditFiltered(ctx, nil, "e2e.key_file_rewritten", &ask, nil, page, offset)
		if err != nil {
			return 0, false, false, err
		}
		for _, r := range rows {
			if r.Entry == nil || r.Entry.TargetID != id || r.Entry.CreatedAt.Before(from) {
				continue
			}
			switch judge(r.Entry.Metadata) {
			case replacedKey:
				if r.Entry.CreatedAt.Before(from.Add(time.Second)) {
					sameSecond = true
					continue
				}
				return 0, true, false, nil
			case keptKey:
				told++
			}
		}
		if len(rows) < page {
			return told, false, sameSecond, nil
		}
	}
}

type verdict int

const (
	notCompared verdict = iota
	keptKey
	replacedKey
)

// judge reads one audit row of a key file (keyfilewatch.Watch.OnWritten).
func judge(meta map[string]any) verdict {
	valid, _ := meta["valid"].(bool)
	compared, _ := meta["compared"].(bool)
	if !valid || !compared {
		return notCompared
	}
	changes, ok := meta["changes"].([]any)
	if !ok && meta["changes"] != nil {
		return notCompared
	}
	for _, c := range changes {
		switch c {
		case "rekey":
			return replacedKey
		case "created": // what it replaced was no key file
			return notCompared
		}
	}
	return keptKey
}

// maxKeyFile is far more than a key file is.
const maxKeyFile = 1 << 20

// sameKeyAsAt reports whether the key file of the moment is still there as a
// version and holds the key of today's. It is the oldest version taken since:
// a version is made right before the content is replaced. Somebody who undid a
// change of the key by restoring it has the old key back, whatever the log says
// happened in between.
func sameKeyAsAt(ctx context.Context, store Store, resolve plaindoor.Resolver, node *model.Node, key string, at time.Time) (bool, error) {
	if resolve == nil {
		return false, nil
	}
	versions, err := store.ListNodeVersions(ctx, node.ID) // newest first
	if err != nil {
		return false, err
	}
	var then *model.NodeVersion
	for _, v := range versions {
		if !v.CreatedAt.Before(at) {
			then = v
		}
	}
	if then == nil {
		return false, nil
	}
	drv, err := resolve(node.StorageID)
	if err != nil {
		return false, err
	}
	before, err := read(ctx, drv, then.StorageKey)
	if errors.Is(err, storage.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	now, err := read(ctx, drv, key)
	if err != nil {
		return false, err
	}
	return sameSlot(before, now), nil
}

func read(ctx context.Context, drv storage.Driver, key string) ([]byte, error) {
	rc, err := drv.Read(ctx, key)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxKeyFile))
}

// sameSlot reports whether two key files certainly hold the same folder key:
// they name it alike, or its password slot is byte for byte the same one.
// ⚠ False is "not certain": a new password seals the same key anew.
//
// A key file in the middle of a re-key holds both keys, and the files it finds
// are still under the old one: it is never "the same".
func sameSlot(a, b []byte) bool {
	if halfway(a) || halfway(b) {
		return false
	}
	if id := e2e.KeyIDOf(a); id != "" && e2e.KeyIDOf(b) != "" {
		return id == e2e.KeyIDOf(b)
	}
	slot := func(raw []byte) []byte {
		var m struct {
			Salt   string `json:"salt"`
			Verify string `json:"verify"`
			FMK    string `json:"fmk"`
			FMKPw  string `json:"fmk_pw"`
		}
		if json.Unmarshal(raw, &m) != nil || m.Salt == "" || m.Verify == "" {
			return nil
		}
		out, _ := json.Marshal(m)
		return out
	}
	s := slot(a)
	return s != nil && bytes.Equal(s, slot(b))
}

func halfway(raw []byte) bool {
	var m struct {
		Rekey json.RawMessage `json:"rekey"`
	}
	return json.Unmarshal(raw, &m) == nil && len(m.Rekey) > 0 && string(m.Rekey) != "null"
}
