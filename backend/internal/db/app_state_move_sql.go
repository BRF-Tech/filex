package db

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/pathkey"
	"github.com/brf-tech/filex/backend/internal/syspath"
)

// ──────────── An app's per-file state goes where its file goes (task #425) ────────────
//
// app_plugin_state (migration 00042; the path beside the hash since 00048)
// names a FILE by its place: (storage_id, path_hash), with `rel` beside it.
// The documented promise is that the records "move and vanish with it"
// (docs/PLUGIN-KIT.md), and 00042 says "a move can carry it along". Up to
// 0.65.1 nothing did: no rename, move, delete into the trash or purge ever
// touched the table, so measured on 0.65.1:
//
//   - a renamed or moved file lost its records: state_get on it found nothing,
//     state_list named the path it had left, and a menu row an app shows only
//     where one of its keys is set (applies.state) was gone from it;
//   - a NEW file or folder made under the old name answered with the old
//     records - "waiting for your signature", a person's to-do, a counter,
//     another document's state shown to whoever reached the new one - and the
//     path counted as one the app keeps state on, which lets the app's jobs
//     name it by path (wasmplugin handedPath);
//   - the same after a delete into the trash and after a delete for good.
//
// So a record now goes where its file goes, by the rule task #403 gave the
// grants (grant_move_sql.go) and for the same reason: the bytes are already
// wherever the item went, and a record left on the path is a record on
// whatever takes the name next.
//
//   - a rename or a move rewrites it (MoveAppPluginState, from
//     protocolsync.MoveRows, where every surface's rename and move ends), and
//     a move to another storage carries it there (protocolsync.AppStateLeave,
//     from the queue's and the AI/MCP tools' moves between storages);
//   - a delete into the trash carries it to the item's trash key
//     (AppStateIntoTrash, from SoftDeleteAndRetag on every engine, and from
//     the surfaces' own branch for an item the catalogue had no row for);
//     the restore brings it back to where the item lands, the purge removes
//     it (internal/trash);
//   - a delete for good removes it (DeleteAppPluginStateUnder, from
//     protocolsync.DeleteRows, where every delete that does not keep the
//     bytes ends);
//   - what stood where a moved item lands is gone, and its records with it:
//     a move REPLACES the records at its destination and below, it never
//     merges into them (no surface merges a moved folder into another).
//
// A change made outside filex (a scan finds an item gone or renamed on the
// disk) is none of these, and its records stay on the old path, as the grants
// do: a storage that went away for a while looks the same to a scan.
//
// The records an older version left are settled after the upgrade, in the
// background (wasmplugin.StateSettler): first in the catalogue
// (SettleLegacyAppPluginState), then storage by storage, asking each storage
// whether a file stands where a record says (UnplacedAppPluginState,
// DropUnplacedAppPluginState).
//
// A record is moved as a PLACE - every app's keys on one file at once - by
// (storage_id, path_hash). Below a folder the places are found by `rel`,
// matched as a path, byte for byte, on every engine: SUBSTR on the character
// count, not LIKE (a `%` or `_` in a name is data), and checked again here, so
// "Team/Acme" never takes "Team/Acme 2" or "team/acme" along (MySQL compares
// the column without regard to case).

// AppStateSQL implements the moves of app_plugin_state (task #425), written
// ONCE for every engine and embedded in each driver's Store - the arrangement
// of AppSetupSQL.
type AppStateSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
	// Key is the table's `key` column as the engine names it: "`key`" on
	// SQLite and MySQL (a reserved word there), "key" on PostgreSQL. Only the
	// settling of an older version's records names it.
	Key string
	// Time binds a timestamp compared with updated_at: nil (CatalogueTime)
	// on SQLite and MySQL, which compare it as text, PlainTime on PostgreSQL.
	Time func(t *time.Time) any
}

func (p *AppStateSQL) q(query string) string { return rebind(p.Placeholders, query) }

func (p *AppStateSQL) t(v time.Time) any {
	if p.Time != nil {
		return p.Time(&v)
	}
	return CatalogueTime(&v)
}

// stateHash is the path_hash a record on rel is keyed by (wasmplugin
// stateKeyRel).
func stateHash(storageID int64, rel string) string { return pathkey.Hash(storageID, "/"+rel) }

// statePlace is one file's records: every app's keys at (storage, path_hash).
type statePlace struct {
	hash string
	rel  string
}

// placesAt answers the places at rel and below it on a storage: rel's own,
// found by the hash it is keyed on, and every place whose path lies below rel.
// rel is GrantRel's form - the form app_plugin_state.rel holds a path in: no
// leading or trailing slash - and never the root.
func (p *AppStateSQL) placesAt(ctx context.Context, ex Querier, storageID int64, rel string) ([]statePlace, error) {
	var out []statePlace
	own := stateHash(storageID, rel)
	// rel's own place, by the hash its records are keyed on: the one lookup
	// that also finds a record written before the path was kept beside it.
	var n int
	if err := ex.QueryRowContext(ctx, p.q(`SELECT COUNT(*) FROM app_plugin_state WHERE storage_id=? AND path_hash=?`),
		storageID, own).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		out = append(out, statePlace{hash: own, rel: rel})
	}
	// Below it, by the path beside the hash.
	below := rel + "/"
	rows, err := ex.QueryContext(ctx, p.q(`SELECT path_hash, rel FROM app_plugin_state WHERE storage_id=? AND SUBSTR(rel,1,?)=?`),
		storageID, PrefixChars(below), below)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{own: true}
	for rows.Next() {
		var pl statePlace
		if err := rows.Scan(&pl.hash, &pl.rel); err != nil {
			return nil, err
		}
		pl.rel = GrantRel(pl.rel)
		// Checked again byte for byte: on MySQL the comparison above ignores
		// case.
		if seen[pl.hash] || !strings.HasPrefix(pl.rel, below) {
			continue
		}
		seen[pl.hash] = true
		out = append(out, pl)
	}
	return out, rows.Err()
}

// dropPlace removes every record at one place and answers how many rows went.
func (p *AppStateSQL) dropPlace(ctx context.Context, ex Querier, storageID int64, hash string) (int, error) {
	res, err := ex.ExecContext(ctx, p.q(`DELETE FROM app_plugin_state WHERE storage_id=? AND path_hash=?`), storageID, hash)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// AppStateMoved is what MoveAppPluginState did, counted in rows (one per app
// and key).
type AppStateMoved struct {
	// Moved counts the records that now name the item's new place.
	Moved int
	// Dropped counts the records that named its destination and below - what
	// stood there before the move landed - and are gone.
	Dropped int
}

// MoveAppPluginState is what a rename or a move does to the apps' per-file
// state (task #425): every record at `from` and below it on fromStorageID is
// rewritten to the same place under `to` on toStorageID, in one transaction.
// A record keeps its app, its key, its value and when it was written.
//
// The records at `to` and below it go first, whatever moves: they named what
// stood there before the move landed - a file a protocol's rename replaced,
// or a path an item left before this version, whose records stayed on it -
// and the item that lands there now is not that one.
//
// Nothing happens when either end is the storage root, or, on one storage,
// when the two are the same or one is inside the other: no rename or move
// does that.
func (p *AppStateSQL) MoveAppPluginState(ctx context.Context, fromStorageID int64, from string, toStorageID int64, to string) (AppStateMoved, error) {
	var out AppStateMoved
	from, to = GrantRel(from), GrantRel(to)
	if from == "" || to == "" || fromStorageID <= 0 || toStorageID <= 0 {
		return out, nil
	}
	if fromStorageID == toStorageID && (from == to || grantUnder(to, from) || grantUnder(from, to)) {
		return out, nil
	}
	err := RunInTx(ctx, p.Pool, func(ctx context.Context) error {
		out = AppStateMoved{}
		tx := Conn(ctx, p.Pool)
		moving, err := p.placesAt(ctx, tx, fromStorageID, from)
		if err != nil {
			return err
		}
		there, err := p.placesAt(ctx, tx, toStorageID, to)
		if err != nil {
			return err
		}
		for _, pl := range there {
			n, err := p.dropPlace(ctx, tx, toStorageID, pl.hash)
			if err != nil {
				return err
			}
			out.Dropped += n
		}
		for _, pl := range moving {
			rel := to + strings.TrimPrefix(pl.rel, from)
			res, err := tx.ExecContext(ctx, p.q(`UPDATE app_plugin_state SET storage_id=?, path_hash=?, rel=? WHERE storage_id=? AND path_hash=?`),
				toStorageID, stateHash(toStorageID, rel), rel, fromStorageID, pl.hash)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			out.Moved += int(n)
		}
		return nil
	})
	if err != nil {
		return AppStateMoved{}, err
	}
	return out, nil
}

// DeleteAppPluginStateUnder removes every record at rel and below it on a
// storage, in one transaction, and answers how many rows went (task #425):
// what a delete for good does (DeleteRows; from the trash, rel is the entry's
// trash key). What is in the trash from under rel's path is not under rel: its
// records are at its own trash key, and stay. The storage root is never
// removed this way.
func (p *AppStateSQL) DeleteAppPluginStateUnder(ctx context.Context, storageID int64, rel string) (int, error) {
	rel = GrantRel(rel)
	if rel == "" || storageID <= 0 {
		return 0, nil
	}
	gone := 0
	err := RunInTx(ctx, p.Pool, func(ctx context.Context) error {
		gone = 0
		tx := Conn(ctx, p.Pool)
		places, err := p.placesAt(ctx, tx, storageID, rel)
		if err != nil {
			return err
		}
		for _, pl := range places {
			n, err := p.dropPlace(ctx, tx, storageID, pl.hash)
			if err != nil {
				return err
			}
			gone += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return gone, nil
}

// DropAppPluginStateOfStorage removes every app's records on a storage - its
// files', and those its trash entries carry - and answers how many rows went
// (task #429). The table has no foreign key to storages (00042), so up to
// 0.66 deleting a storage left them behind: the background settle only looks
// at a gone storage's records once, after an upgrade
// (wasmplugin.StateSettler). Each driver's DeleteStorage calls it, in the
// transaction that deletes the storage's row (it runs on the one ctx carries).
func (p *AppStateSQL) DropAppPluginStateOfStorage(ctx context.Context, storageID int64) (int, error) {
	if storageID <= 0 {
		return 0, nil
	}
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(`DELETE FROM app_plugin_state WHERE storage_id = ?`), storageID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// AppStateIntoTrash is what a delete into the trash does to the apps'
// per-file state (task #425): every record at the item's path and below goes
// with it to its trash key. SoftDeleteAndRetag calls it on every engine, the
// one place every delete into the trash of an item with a row ends; the
// surfaces call it themselves for an item the catalogue had no row for. On the
// key the records reach nothing anybody browses, and a new item made at the
// old path starts with none of them. The restore brings them back, the purge
// removes them (internal/trash).
//
// Nothing happens unless trashPath is the root of a trash entry and origPath
// is outside the trash. Best effort, like GrantsIntoTrash: the bytes are in
// the trash already, and a failure is logged and leaves the records where
// they were.
func (p *AppStateSQL) AppStateIntoTrash(ctx context.Context, storageID int64, origPath, trashPath string) {
	if key, ok := trashEntryOf(trashPath); !ok || key != GrantRel(trashPath) || syspath.InTrash(GrantRel(origPath)) {
		return
	}
	if _, err := p.MoveAppPluginState(ctx, storageID, origPath, storageID, trashPath); err != nil {
		slog.WarnContext(ctx, "trash: the apps' records did not go with the item; they stay on its path",
			slog.Int64("storage", storageID), slog.String("path", origPath), slog.String("err", err.Error()))
	}
}

// AppStateSettled is what SettleLegacyAppPluginState did.
type AppStateSettled struct {
	// Entries counts the trash entries looked at, Carried the records they
	// took into the trash.
	Entries, Carried int
	// Filled counts the records from before migration 00048 (a hash and no
	// path) given the path of the file the catalogue has at that hash.
	Filled int
}

// SettleLegacyAppPluginState is the catalogue's half of settling the per-file
// records an older version left (task #425); wasmplugin.StateSettler runs it
// once, in the background after the start, before asking the storages about
// the rest. Up to 0.65.1 a record stayed on the path its file had when it was
// written, whatever happened to the file afterwards. Here:
//
//   - a record of an item that is in the trash now goes to the item's trash
//     key, so the restore brings it back and the purge removes it. Each trash
//     entry (the root of a trash key whose row records the path it came
//     from), oldest delete first, takes the records at that path and below
//     that were written no later than it was deleted (updated_at <=
//     deleted_at). One written later was written about something made there
//     afterwards, and stays. Oldest first: of two entries from the same path,
//     a record goes with the one that stood there when it was written - the
//     rule of CarryTrashedGrants;
//   - a record from before migration 00048 has no path beside its hash: on a
//     file the catalogue has it is given that file's path, so a move of the
//     folder it is in finds it.
//
// What is left where the catalogue has no live row is the storages' to answer
// (UnplacedAppPluginState): it may be a file no listing or scan has reached,
// or nothing at all.
//
// One transaction per trash entry and one for the paths: what was done stays
// done if a later step fails, and a second run finds nothing left to do.
func (p *AppStateSQL) SettleLegacyAppPluginState(ctx context.Context) (AppStateSettled, error) {
	var out AppStateSettled
	entries, err := trashedEntries(ctx, Conn(ctx, p.Pool), p.q)
	if err != nil {
		return out, err
	}

	for _, e := range entries {
		carried, err := p.carryIntoTrash(ctx, e.storageID, e.orig, e.at, e.deleted)
		if err != nil {
			return out, err
		}
		out.Entries++
		out.Carried += carried
	}

	filled, err := p.fillLegacyPaths(ctx)
	if err != nil {
		return out, err
	}
	out.Filled = filled
	return out, nil
}

// carryIntoTrash moves the records at orig and below written no later than
// deleted to the same place under the trash key at, one record at a time
// (each has its own updated_at), in one transaction.
func (p *AppStateSQL) carryIntoTrash(ctx context.Context, storageID int64, orig, at string, deleted time.Time) (int, error) {
	carried := 0
	err := RunInTx(ctx, p.Pool, func(ctx context.Context) error {
		carried = 0
		tx := Conn(ctx, p.Pool)
		places, err := p.placesAt(ctx, tx, storageID, orig)
		if err != nil {
			return err
		}
		type record struct {
			pluginID int64
			key      string
			written  time.Time
		}
		for _, pl := range places {
			var recs []record
			rows, err := tx.QueryContext(ctx, p.q(`SELECT plugin_id, `+p.Key+`, updated_at FROM app_plugin_state WHERE storage_id=? AND path_hash=?`),
				storageID, pl.hash)
			if err != nil {
				return err
			}
			for rows.Next() {
				var r record
				if err := rows.Scan(&r.pluginID, &r.key, &r.written); err != nil {
					rows.Close()
					return err
				}
				recs = append(recs, r)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
			rel := at + strings.TrimPrefix(pl.rel, orig)
			hash := stateHash(storageID, rel)
			for _, r := range recs {
				if r.written.After(deleted) {
					continue
				}
				if _, err := tx.ExecContext(ctx, p.q(`DELETE FROM app_plugin_state WHERE plugin_id=? AND storage_id=? AND path_hash=? AND `+p.Key+`=?`),
					r.pluginID, storageID, hash, r.key); err != nil {
					return err
				}
				res, err := tx.ExecContext(ctx, p.q(`UPDATE app_plugin_state SET path_hash=?, rel=? WHERE plugin_id=? AND storage_id=? AND path_hash=? AND `+p.Key+`=?`),
					hash, rel, r.pluginID, storageID, pl.hash, r.key)
				if err != nil {
					return err
				}
				n, _ := res.RowsAffected()
				carried += int(n)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return carried, nil
}

// fillLegacyPaths gives a record kept from before migration 00048 (no path
// beside its hash) the path of the file the catalogue has at its hash, in one
// transaction, and answers how many rows it filled.
func (p *AppStateSQL) fillLegacyPaths(ctx context.Context) (int, error) {
	filled := 0
	err := RunInTx(ctx, p.Pool, func(ctx context.Context) error {
		filled = 0
		tx := Conn(ctx, p.Pool)
		type place struct {
			storageID int64
			hash, rel string
		}
		var fill []place
		seen := map[place]bool{}
		rows, err := tx.QueryContext(ctx, `SELECT st.storage_id, st.path_hash, n.path FROM app_plugin_state st
			JOIN nodes n ON n.storage_id = st.storage_id AND n.path_hash = st.path_hash AND n.deleted_at IS NULL
			WHERE st.rel = ''`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var pl place
			var at string
			if err := rows.Scan(&pl.storageID, &pl.hash, &at); err != nil {
				rows.Close()
				return err
			}
			if pl.rel = GrantRel(at); pl.rel == "" || seen[pl] {
				continue
			}
			seen[pl] = true
			fill = append(fill, pl)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, pl := range fill {
			res, err := tx.ExecContext(ctx, p.q(`UPDATE app_plugin_state SET rel=? WHERE storage_id=? AND path_hash=? AND rel=''`),
				pl.rel, pl.storageID, pl.hash)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			filled += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return filled, nil
}

// AppStatePlace is one file's records that the catalogue cannot place: every
// app's keys at one path hash of a storage where no live catalogue row
// stands (UnplacedAppPluginState).
type AppStatePlace struct {
	// Hash is the path hash the records are keyed on, and the cursor of the
	// next page.
	Hash string
	// Rel is the path beside the hash, "" for a record from before migration
	// 00048 that no catalogued file gave a path (there is no path to ask a
	// storage about).
	Rel string
	// Records counts the rows at the place (one per app and key).
	Records int
}

// unplacedWhere is the condition every unplaced query shares, after the
// storage, the root hash and the cursor: no live catalogue row at the hash,
// and outside the trash (a record there went in with its item, and its
// restore or purge settles it).
const unplacedWhere = ` FROM app_plugin_state st
	LEFT JOIN nodes n ON n.storage_id = st.storage_id AND n.path_hash = st.path_hash AND n.deleted_at IS NULL
	WHERE st.storage_id=? AND n.id IS NULL AND st.path_hash<>? AND st.path_hash>?
	AND st.rel<>? AND SUBSTR(st.rel,1,?)<>?`

func (p *AppStateSQL) unplacedArgs(storageID int64, after string) []any {
	pfx := syspath.Trash + "/"
	return []any{storageID, stateHash(storageID, ""), after, syspath.Trash, PrefixChars(pfx), pfx}
}

// AppPluginStateStorages answers every storage the table holds a record on,
// in id order: the storages the settling of an older version's records walks
// (wasmplugin.StateSettler). A storage that no longer exists is among them
// when its records outlived it.
func (p *AppStateSQL) AppPluginStateStorages(ctx context.Context) ([]int64, error) {
	rows, err := Conn(ctx, p.Pool).QueryContext(ctx, `SELECT DISTINCT storage_id FROM app_plugin_state ORDER BY storage_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// UnplacedAppPluginState answers, a page at a time, the places on a storage
// where the apps keep records and the catalogue has no live row (task #425):
// after the trash entries took theirs (SettleLegacyAppPluginState), what is
// left is either a file no listing or scan has reached - its records are its
// own - or nothing at all, the record of an item that left. Only the storage
// can tell the two apart (wasmplugin.StateSettler asks it). The storage root's
// records and the trash's are not among them.
//
// In path-hash order, after the hash `after` ("" for the first page), at most
// limit places.
func (p *AppStateSQL) UnplacedAppPluginState(ctx context.Context, storageID int64, after string, limit int) ([]AppStatePlace, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := Conn(ctx, p.Pool).QueryContext(ctx,
		p.q(`SELECT st.path_hash, MAX(st.rel), COUNT(*)`+unplacedWhere+` GROUP BY st.path_hash ORDER BY st.path_hash LIMIT ?`),
		append(p.unplacedArgs(storageID, after), limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AppStatePlace
	for rows.Next() {
		var pl AppStatePlace
		if err := rows.Scan(&pl.Hash, &pl.Rel, &pl.Records); err != nil {
			return nil, err
		}
		pl.Rel = GrantRel(pl.Rel)
		out = append(out, pl)
	}
	return out, rows.Err()
}

// CountUnplacedAppPluginState counts the records UnplacedAppPluginState would
// still answer after the hash `after`: what the settling of a storage left
// for a later start when the storage did not answer.
func (p *AppStateSQL) CountUnplacedAppPluginState(ctx context.Context, storageID int64, after string) (int, error) {
	var n int
	err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(`SELECT COUNT(*)`+unplacedWhere), p.unplacedArgs(storageID, after)...).Scan(&n)
	return n, err
}

// DropUnplacedAppPluginState removes the records at the given places of a
// storage - places its storage said nothing stands at - in one transaction,
// and answers how many rows went. A place where the catalogue has gained a
// live row since is left alone, and so is every record written at or after
// writtenBefore: the server is serving while the settling runs, and a file
// made there meanwhile, and the records an app wrote on it, are not the ones
// that were asked about.
func (p *AppStateSQL) DropUnplacedAppPluginState(ctx context.Context, storageID int64, hashes []string, writtenBefore time.Time) (int, error) {
	if len(hashes) == 0 || storageID <= 0 {
		return 0, nil
	}
	dropped := 0
	err := RunInTx(ctx, p.Pool, func(ctx context.Context) error {
		dropped = 0
		tx := Conn(ctx, p.Pool)
		for _, h := range hashes {
			res, err := tx.ExecContext(ctx, p.q(`DELETE FROM app_plugin_state WHERE storage_id=? AND path_hash=? AND updated_at<?
				AND NOT EXISTS (SELECT 1 FROM nodes n WHERE n.storage_id=? AND n.path_hash=? AND n.deleted_at IS NULL)`),
				storageID, h, p.t(writtenBefore), storageID, h)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			dropped += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return dropped, nil
}
