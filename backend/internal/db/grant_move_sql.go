package db

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// ─────────────── A grant goes where its item goes (task #403) ───────────────
//
// A grant names a PATH (file_grants and group_file_grants, path_prefix), not a
// catalogue row. Until 0.64 nothing rewrote that path when filex renamed or
// moved the item, so measured on 0.63.0 (protocolsync.MoveRows, the one place
// every surface's rename and move ends):
//
//   - a person granted "Team/Acme" lost it the moment the folder became
//     "Team/Acme 2" or moved to "Archive/", and so did a group;
//   - a new folder made under the old name answered with the old grants: the
//     people the moved folder was shared with were let into whatever took its
//     name;
//   - a move to another storage left the grants on the source path, with the
//     same effect there.
//
// The same was true of a purge (an item deleted for good, from the trash or
// without one), and of the trash itself: a deleted item's grants waited on its
// path for the restore, so a new item made there while it was in the trash
// was reached through them too.
//
// So a grant now goes where its item goes:
//
//   - a rename or a move inside one storage rewrites it (MoveFileGrants);
//   - a delete into the trash carries it to the item's trash key
//     (GrantsIntoTrash, from SoftDeleteAndRetag on every engine), where it
//     reaches nothing live; the restore brings it back to wherever the item
//     lands (RestoreFileGrants), the purge removes it (DeleteFileGrantsUnder
//     on the key);
//   - a delete for good, or a move to another storage, removes it
//     (DeleteFileGrantsUnder);
//   - the trash entries an older version left (their grants still on the path
//     they came from) are given theirs once, at the upgrade
//     (CarryTrashedGrants).
//
// A change made outside filex (a scan finds an item gone) is none of these,
// and its grants stay on the old path (docs/RBAC.md).
//
// Written ONCE for every engine, on GroupSQL: it is the store's one
// implementation of grants shared by all engines, and it holds the group
// table anyway. The person's table is reached with the same statements.

// grantTable is one of the two tables a grant lives in and the column that
// names who holds it.
type grantTable struct{ name, holder string }

var grantTables = [...]grantTable{
	{"file_grants", "user_id"},
	{"group_file_grants", "group_id"},
}

func (t grantTable) columns() string {
	return `id, storage_id, path_prefix, is_dir, ` + t.holder + `, level, created_by, created_at`
}

func (t grantTable) scan(r RowScanner) (*model.FileGrant, error) {
	gr := &model.FileGrant{}
	var createdBy sql.NullInt64
	var who int64
	if err := r.Scan(&gr.ID, &gr.StorageID, &gr.PathPrefix, &gr.IsDir, &who, &gr.Level, &createdBy, &gr.CreatedAt); err != nil {
		return nil, err
	}
	if t.holder == "group_id" {
		gr.GroupID = who
	} else {
		gr.UserID = who
	}
	gr.CreatedBy = nullInt(createdBy)
	return gr, nil
}

func (t grantTable) holderOf(gr *model.FileGrant) int64 {
	if t.holder == "group_id" {
		return gr.GroupID
	}
	return gr.UserID
}

// GrantRel is a path in the form a grant is written in: cleaned, no leading or
// trailing slash, "" for the storage root (acl.CleanRel, which this package
// cannot import).
func GrantRel(p string) string { return strings.Trim(path.Clean("/"+p), "/") }

// grantUnder reports whether p is rel or below it.
func grantUnder(p, rel string) bool { return p == rel || strings.HasPrefix(p, rel+"/") }

// grantsAt returns the grants of one table at rel or below it on a storage.
//
// ⚠ The subtree is matched with SUBSTR on the CHARACTER count (PrefixChars),
// not LIKE: a `%` or `_` in a folder name is data. path_prefix compares byte
// for byte on every engine (utf8mb4_0900_bin on MySQL since 00041 and 00074),
// and the answer is checked again here, so "Team/Acme" never takes
// "Team/Acme 2" or "team/acme" along.
func (g *GroupSQL) grantsAt(ctx context.Context, ex Querier, t grantTable, storageID int64, rel string) ([]*model.FileGrant, error) {
	rows, err := ex.QueryContext(ctx, g.q(`SELECT `+t.columns()+` FROM `+t.name+`
		WHERE storage_id=? AND (path_prefix=? OR SUBSTR(path_prefix,1,?)=?) ORDER BY id`),
		storageID, rel, PrefixChars(rel+"/"), rel+"/")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.FileGrant
	for rows.Next() {
		gr, err := t.scan(rows)
		if err != nil {
			return nil, err
		}
		if grantUnder(gr.PathPrefix, rel) {
			out = append(out, gr)
		}
	}
	return out, rows.Err()
}

// trashEntryOf answers the trash entry rel is in, `.filex-trash/<key>` (the
// root of what one delete put in the trash), and whether rel is in one.
func trashEntryOf(rel string) (string, bool) {
	rest, ok := strings.CutPrefix(GrantRel(rel), syspath.Trash+"/")
	if !ok || rest == "" {
		return "", false
	}
	key, _, _ := strings.Cut(rest, "/")
	return syspath.Trash + "/" + key, true
}

// trashedEntry is one entry of the trash as the catalogue holds it: where it
// lies (at, `.filex-trash/<key>`), the path it had before the delete (orig,
// its storage_key) and when it went in.
type trashedEntry struct {
	storageID int64
	at, orig  string
	deleted   time.Time
}

// trashedEntries lists the trash's entries that say where they came from,
// oldest first: what CarryTrashedGrants (grants) and
// SettleLegacyAppPluginState (an app's per-file records) carry into the
// trash with each, once, for the deletes an older version made without
// carrying anything. q rebinds the placeholders for the engine. The rows are
// closed before it returns, so the caller may start a transaction per entry
// (SQLite has one connection).
func trashedEntries(ctx context.Context, c Querier, q func(string) string) ([]trashedEntry, error) {
	pfx, slashed := syspath.Trash+"/", "/"+syspath.Trash+"/"
	rows, err := c.QueryContext(ctx, q(`SELECT storage_id, path, storage_key, deleted_at FROM nodes
		WHERE deleted_at IS NOT NULL AND (SUBSTR(path,1,?)=? OR SUBSTR(path,1,?)=?)
		ORDER BY deleted_at, id`), PrefixChars(pfx), pfx, PrefixChars(slashed), slashed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []trashedEntry
	for rows.Next() {
		var e trashedEntry
		var at string
		var key sql.NullString
		var deleted sql.NullTime
		if err := rows.Scan(&e.storageID, &at, &key, &deleted); err != nil {
			return nil, err
		}
		e.at, e.orig = GrantRel(at), GrantRel(key.String)
		if root, ok := trashEntryOf(e.at); !ok || root != e.at || !key.Valid || e.orig == "" || syspath.InTrash(e.orig) || !deleted.Valid {
			continue
		}
		e.deleted = deleted.Time
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// grantRank orders the levels (model.GrantViewer < GrantEditor < GrantOwner).
func grantRank(level string) int {
	switch level {
	case model.GrantViewer:
		return 1
	case model.GrantEditor:
		return 2
	case model.GrantOwner:
		return 3
	}
	return 0
}

// GrantsMoved is what MoveFileGrants did: how many grants now name the new
// place, and the grants their holders already had there, which the moved ones
// replaced (gone from the database; the caller writes them to the audit log).
type GrantsMoved struct {
	Moved    int
	Replaced []*model.FileGrant
}

// MoveFileGrants is what a rename or a move inside one storage does to the
// grants: every grant at src or below, a person's and a group's, is rewritten
// to the same place under dst, in one transaction. The row keeps its id, its
// level, its holder and who gave it.
//
// Where the holder already had a grant at the path a moved one lands on (a
// grant left on a path nothing stood at, or the file a protocol's move
// overwrote), the moved grant replaces it: the item brings the access it had,
// as its shares, comments and versions come with its row. Grants of OTHER
// holders on the destination stay where they are and cover what is there now,
// as they always did.
//
// Nothing moves when either end is the storage root, when the two are the
// same, or when one is inside the other: no rename or move does that.
func (g *GroupSQL) MoveFileGrants(ctx context.Context, storageID int64, src, dst string) (GrantsMoved, error) {
	return g.moveGrants(ctx, storageID, src, dst, nil)
}

// moveGrants is MoveFileGrants for the grants keep picks (nil: all of them).
func (g *GroupSQL) moveGrants(ctx context.Context, storageID int64, src, dst string, keep func(*model.FileGrant) bool) (GrantsMoved, error) {
	var out GrantsMoved
	src, dst = GrantRel(src), GrantRel(dst)
	if src == "" || dst == "" || src == dst || grantUnder(dst, src) || grantUnder(src, dst) {
		return out, nil
	}
	err := RunInTx(ctx, g.conn, func(ctx context.Context) error {
		out = GrantsMoved{}
		tx := g.db(ctx)
		for _, t := range grantTables {
			moving, err := g.grantsAt(ctx, tx, t, storageID, src)
			if err != nil {
				return err
			}
			for _, gr := range moving {
				if keep != nil && !keep(gr) {
					continue
				}
				replaced, err := g.land(ctx, tx, t, storageID, gr, dst+strings.TrimPrefix(gr.PathPrefix, src))
				if err != nil {
					return err
				}
				if replaced != nil {
					out.Replaced = append(out.Replaced, replaced)
				}
				out.Moved++
			}
		}
		return nil
	})
	if err != nil {
		return GrantsMoved{}, err
	}
	return out, nil
}

// land rewrites gr to the path to. A grant its holder already had there is
// removed and answered: the one that moves replaces it.
func (g *GroupSQL) land(ctx context.Context, tx Querier, t grantTable, storageID int64, gr *model.FileGrant, to string) (*model.FileGrant, error) {
	var replaced *model.FileGrant
	there, err := t.scan(tx.QueryRowContext(ctx, g.q(`SELECT `+t.columns()+` FROM `+t.name+`
		WHERE storage_id=? AND path_prefix=? AND `+t.holder+`=?`), storageID, to, t.holderOf(gr)))
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, err
	case there.ID != gr.ID:
		if _, err := tx.ExecContext(ctx, g.q(`DELETE FROM `+t.name+` WHERE id=?`), there.ID); err != nil {
			return nil, err
		}
		replaced = there
	}
	if _, err := tx.ExecContext(ctx, g.q(`UPDATE `+t.name+` SET path_prefix=? WHERE id=?`), to, gr.ID); err != nil {
		return nil, err
	}
	return replaced, nil
}

// DeleteFileGrantsUnder removes every grant at rel or below on a storage, a
// person's and a group's, in one transaction, and returns them (task #403):
// what a purge does (the item deleted for good: from the trash, rel is its
// trash key; without one, its path), and what a move to ANOTHER storage does
// once the source is gone. The grants are not carried to the destination:
// there they would be given by whoever moved the item, who need not be allowed
// to give access on that storage.
//
// What is in the trash under rel's path is not under rel: its grants are at
// its own trash key, and stay.
//
// The storage root is never removed this way: nothing deletes or moves a
// whole storage.
func (g *GroupSQL) DeleteFileGrantsUnder(ctx context.Context, storageID int64, rel string) ([]*model.FileGrant, error) {
	rel = GrantRel(rel)
	if rel == "" {
		return nil, nil
	}
	var out []*model.FileGrant
	err := RunInTx(ctx, g.conn, func(ctx context.Context) error {
		out = nil
		tx := g.db(ctx)
		for _, t := range grantTables {
			under, err := g.grantsAt(ctx, tx, t, storageID, rel)
			if err != nil {
				return err
			}
			for _, gr := range under {
				if _, err := tx.ExecContext(ctx, g.q(`DELETE FROM `+t.name+` WHERE id=?`), gr.ID); err != nil {
					return err
				}
				out = append(out, gr)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GrantsIntoTrash is what a delete into the trash does to the grants (task
// #403): every grant at the item's path and below, a person's and a group's,
// goes with it to its trash key. SoftDeleteAndRetag calls it on every engine,
// the one place every delete into the trash ends (the explorer's, the
// queue's, WebDAV, SFTP, FTPS, NFS and the S3 gateway's, the AI/MCP tools',
// the virus scan's quarantine). On the key the grants reach nothing anybody
// browses, and a new item made at the old path starts with none of them. The
// restore brings them back (RestoreFileGrants), the purge removes them
// (DeleteFileGrantsUnder on the key).
//
// Best effort, like the retag of a folder's rows: the bytes are in the trash
// already. A failure is logged and leaves the grants where they were, as up
// to 0.63.
func (g *GroupSQL) GrantsIntoTrash(ctx context.Context, storageID int64, origPath, trashPath string) {
	if key, ok := trashEntryOf(trashPath); !ok || key != GrantRel(trashPath) || syspath.InTrash(GrantRel(origPath)) {
		return
	}
	res, err := g.MoveFileGrants(ctx, storageID, origPath, trashPath)
	if err != nil {
		slog.WarnContext(ctx, "trash: the grants did not go with the item; they stay on its path",
			slog.Int64("storage", storageID), slog.String("path", origPath), slog.String("err", err.Error()))
		return
	}
	for _, gr := range res.Replaced {
		slog.WarnContext(ctx, "trash: a fresh trash key held a grant already; replaced",
			slog.Int64("storage", storageID), slog.Int64("grant", gr.ID), slog.String("path", gr.PathPrefix))
	}
}

// GrantsRestored is what RestoreFileGrants did.
type GrantsRestored struct {
	// Moved counts the item's own grants, now at the path it came back to.
	Moved int
	// Given counts the holders given on the item itself the access it had
	// through a folder still in the trash (a new grant, or one it brought,
	// raised).
	Given int
	// Replaced are the grants their holders already had where a moved one
	// landed (gone from the database; the caller writes them to the audit
	// log).
	Replaced []*model.FileGrant
}

// RestoreFileGrants is what a restore does to the grants (task #403): the item
// at `at`, its path in the trash, comes back at dest, the path it lands on,
// with the access it had.
//
//   - Its own grants, at `at` and below, move to dest (MoveFileGrants' rule:
//     one its holder already had there is replaced, and answered).
//   - An item restored on its own out of a folder that is still in the trash
//     reached, in the trash, whoever the folder's grants name. Each such
//     holder's highest folder grant inside the same trash entry is given on
//     dest itself (isDir: the item is a folder), or raises the grant the item
//     brought, so it comes back reaching exactly who it reached. The folder's
//     grants stay with the folder, for its own restore or purge.
//
// Nothing happens for `at` outside the trash (a row an older version deleted
// where it stood) or for a dest in the trash.
func (g *GroupSQL) RestoreFileGrants(ctx context.Context, storageID int64, at, dest string, isDir bool) (GrantsRestored, error) {
	var out GrantsRestored
	at, dest = GrantRel(at), GrantRel(dest)
	entry, ok := trashEntryOf(at)
	if !ok || dest == "" || syspath.InTrash(dest) {
		return out, nil
	}
	err := RunInTx(ctx, g.conn, func(ctx context.Context) error {
		out = GrantsRestored{}
		mv, err := g.moveGrants(ctx, storageID, at, dest, nil)
		if err != nil {
			return err
		}
		out.Moved, out.Replaced = mv.Moved, mv.Replaced
		if at == entry {
			return nil
		}
		var above []any
		for p := path.Dir(at); grantUnder(p, entry); p = path.Dir(p) {
			above = append(above, p)
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(above)), ",")
		tx := g.db(ctx)
		for _, t := range grantTables {
			best, err := g.highestOn(ctx, tx, t, storageID, marks, above)
			if err != nil {
				return err
			}
			for _, gr := range best {
				given, err := g.give(ctx, tx, t, storageID, dest, isDir, gr)
				if err != nil {
					return err
				}
				if given {
					out.Given++
				}
			}
		}
		return nil
	})
	if err != nil {
		return GrantsRestored{}, err
	}
	return out, nil
}

// highestOn answers each holder's highest folder grant of one table on the
// paths `paths` (marks is their placeholders), in holder order.
func (g *GroupSQL) highestOn(ctx context.Context, tx Querier, t grantTable, storageID int64, marks string, paths []any) ([]*model.FileGrant, error) {
	rows, err := tx.QueryContext(ctx, g.q(`SELECT `+t.columns()+` FROM `+t.name+`
		WHERE storage_id=? AND path_prefix IN (`+marks+`) ORDER BY id`), append([]any{storageID}, paths...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	best := map[int64]*model.FileGrant{}
	var order []int64
	for rows.Next() {
		gr, err := t.scan(rows)
		if err != nil {
			return nil, err
		}
		if !gr.IsDir {
			continue
		}
		who := t.holderOf(gr)
		if cur, seen := best[who]; !seen {
			best[who] = gr
			order = append(order, who)
		} else if grantRank(gr.Level) > grantRank(cur.Level) {
			best[who] = gr
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	out := make([]*model.FileGrant, 0, len(order))
	for _, who := range order {
		out = append(out, best[who])
	}
	return out, nil
}

// give gives gr's holder gr's level on dest: a new grant, or the one the
// holder has there raised to it. A higher one there is left alone.
func (g *GroupSQL) give(ctx context.Context, tx Querier, t grantTable, storageID int64, dest string, isDir bool, gr *model.FileGrant) (bool, error) {
	there, err := t.scan(tx.QueryRowContext(ctx, g.q(`SELECT `+t.columns()+` FROM `+t.name+`
		WHERE storage_id=? AND path_prefix=? AND `+t.holder+`=?`), storageID, dest, t.holderOf(gr)))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err := g.insert(ctx, tx, `INSERT INTO `+t.name+` (storage_id, path_prefix, is_dir, `+t.holder+`, level, created_by) VALUES (?,?,?,?,?,?)`,
			storageID, dest, g.b(isDir), t.holderOf(gr), gr.Level, gr.CreatedBy)
		return err == nil, err
	case err != nil:
		return false, err
	case grantRank(there.Level) < grantRank(gr.Level):
		_, err := tx.ExecContext(ctx, g.q(`UPDATE `+t.name+` SET level=? WHERE id=?`), gr.Level, there.ID)
		return err == nil, err
	}
	return false, nil
}

// TrashedGrantsCarried is what CarryTrashedGrants did.
type TrashedGrantsCarried struct {
	// Entries counts the trash entries looked at, Moved the grants carried.
	Entries, Moved int
}

// CarryTrashedGrants gives the trash entries an older version made their
// grants (task #403; once, at the upgrade: trash.CarryLegacyGrants). Up to
// 0.63 a delete into the trash left the item's grants on the path it came
// from, where a new item made under that name reached them.
//
// Each entry (the root of a trash key whose row records the path it came
// from), oldest delete first, takes the grants at that path and below that
// were given before it was deleted (created_at <= deleted_at): those were
// written about it, or about what it held. One given later was written about
// something made there afterwards, or about the empty path, and stays. Oldest
// first: of two entries from the same path, a grant goes with the one that
// stood there when it was given.
//
// ⚠ An item made at such a path after the entry was deleted was reached
// through the entry's grants until now; from here on it is not, as an item
// made there from this version on never is. docs/RBAC.md says so.
//
// One transaction per entry: what it moved stays moved if a later one fails,
// and a second run finds nothing left to move for it.
func (g *GroupSQL) CarryTrashedGrants(ctx context.Context) (TrashedGrantsCarried, error) {
	var out TrashedGrantsCarried
	entries, err := trashedEntries(ctx, g.db(ctx), g.q)
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		res, err := g.moveGrants(ctx, e.storageID, e.orig, e.at, func(gr *model.FileGrant) bool {
			return !gr.CreatedAt.After(e.deleted)
		})
		if err != nil {
			return out, err
		}
		out.Entries++
		out.Moved += res.Moved
	}
	return out, nil
}
