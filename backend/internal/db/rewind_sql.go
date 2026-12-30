package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// RewindSQL implements rewinds and rewind_items (migration 00171,
// internal/rewind), and what it asks of the journal, the versions and the
// catalogue, written ONCE for every engine and embedded in each driver's Store
// (the arrangement of FileChangeSQL). Times are unix milliseconds.
//
// ⚠ Lists of ids are written into the statements (intList): they are numbers of
// our own, and an engine counts placeholders.
type RewindSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
	// Time binds a timestamp the way the engine compares its own.
	Time func(*time.Time) any
}

func (o *RewindSQL) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := Conn(ctx, o.Pool).ExecContext(ctx, rebind(o.Placeholders, q), args...)
	if err != nil {
		return 0, fmt.Errorf("rewind: %w", err)
	}
	return res.RowsAffected()
}

func (o *RewindSQL) row(ctx context.Context, q string, args ...any) *sql.Row {
	return Conn(ctx, o.Pool).QueryRowContext(ctx, rebind(o.Placeholders, q), args...)
}

// each runs fn over the rows of q. ⚠ fn asks the database nothing: SQLite has
// one connection, and the rows have it.
func (o *RewindSQL) each(ctx context.Context, fn func(r RowScanner) error, q string, args ...any) error {
	rows, err := Conn(ctx, o.Pool).QueryContext(ctx, rebind(o.Placeholders, q), args...)
	if err != nil {
		return fmt.Errorf("rewind: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func intList(ids []int64) string {
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(intLiteral(id))
	}
	return b.String()
}

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

const rewindSelect = `SELECT id, storage_id, path, at_ms, account_ids, new_files, new_folder, state, step, step_at,
	record_since, created_by, created_ms, ready_ms, started_ms, finished_ms, error, bytes_free, op_id FROM rewinds`

func scanRewind(r RowScanner) (*model.Rewind, error) {
	w := &model.Rewind{}
	var accounts string
	if err := r.Scan(&w.ID, &w.StorageID, &w.Path, &w.AtMs, &accounts, &w.NewFiles, &w.NewFolder, &w.State, &w.Step, &w.StepAt,
		&w.RecordSince, &w.CreatedBy, &w.CreatedMs, &w.ReadyMs, &w.StartedMs, &w.FinishedMs, &w.Error, &w.BytesFree, &w.OpID); err != nil {
		return nil, err
	}
	// ⚠ A list that cannot be read is not "everybody": what one account did
	// would become what all of them did.
	if err := json.Unmarshal([]byte(accounts), &w.AccountIDs); err != nil {
		return nil, fmt.Errorf("rewind %d: its accounts cannot be read: %w", w.ID, err)
	}
	return w, nil
}

// CreateRewind adds w and gives it its id.
func (o *RewindSQL) CreateRewind(ctx context.Context, w *model.Rewind) error {
	accounts, err := json.Marshal(append([]int64{}, w.AccountIDs...))
	if err != nil {
		return err
	}
	const q = `INSERT INTO rewinds (storage_id, path, at_ms, account_ids, new_files, new_folder, state, step, step_at,
		record_since, created_by, created_ms, error, op_id) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
	args := []any{w.StorageID, w.Path, w.AtMs, string(accounts), w.NewFiles, w.NewFolder, w.State, w.Step, w.StepAt,
		w.RecordSince, w.CreatedBy, w.CreatedMs, w.Error, w.OpID}
	if o.Placeholders != nil {
		return o.row(ctx, q+` RETURNING id`, args...).Scan(&w.ID)
	}
	res, err := Conn(ctx, o.Pool).ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("rewind: %w", err)
	}
	w.ID, err = res.LastInsertId()
	return err
}

// GetRewind answers (nil, nil) when there is none.
func (o *RewindSQL) GetRewind(ctx context.Context, id int64) (*model.Rewind, error) {
	return oneRewind(scanRewind(o.row(ctx, rewindSelect+` WHERE id=?`, id)))
}

// GetRewindByOp is the rewind the operation opID works for, (nil, nil) for none.
func (o *RewindSQL) GetRewindByOp(ctx context.Context, opID int64) (*model.Rewind, error) {
	return oneRewind(scanRewind(o.row(ctx, rewindSelect+` WHERE op_id=? AND op_id<>0`, opID)))
}

func oneRewind(w *model.Rewind, err error) (*model.Rewind, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

func (o *RewindSQL) rewinds(ctx context.Context, q string, args ...any) ([]*model.Rewind, error) {
	var out []*model.Rewind
	err := o.each(ctx, func(r RowScanner) error {
		w, err := scanRewind(r)
		if err == nil {
			out = append(out, w)
		}
		return err
	}, q, args...)
	return out, err
}

// ListRewinds pages through them, the newest first; before 0 is the first
// page. storages nil is every storage, an empty list none.
func (o *RewindSQL) ListRewinds(ctx context.Context, storages []int64, before int64, limit int) ([]*model.Rewind, error) {
	q, args := rewindSelect+` WHERE 1=1`, []any{}
	if storages != nil {
		if len(storages) == 0 {
			return nil, nil
		}
		q += ` AND storage_id IN (` + intList(storages) + `)`
	}
	if before > 0 {
		q, args = q+` AND id<?`, append(args, before)
	}
	return o.rewinds(ctx, q+` ORDER BY id DESC LIMIT ?`, append(args, limit)...)
}

// ListRewindsIn is the rewinds of a storage in one of states.
func (o *RewindSQL) ListRewindsIn(ctx context.Context, storageID int64, states ...string) ([]*model.Rewind, error) {
	in, args := inStates(states)
	return o.rewinds(ctx, rewindSelect+` WHERE storage_id=? AND `+in+` ORDER BY id`, append([]any{storageID}, args...)...)
}

// ListRewindsBefore is up to limit rewinds in one of states made before ms.
func (o *RewindSQL) ListRewindsBefore(ctx context.Context, ms int64, limit int, states ...string) ([]*model.Rewind, error) {
	in, args := inStates(states)
	return o.rewinds(ctx, rewindSelect+` WHERE created_ms<? AND `+in+` ORDER BY id LIMIT `+strconv.Itoa(limit), append([]any{ms}, args...)...)
}

func inStates(states []string) (string, []any) {
	args := make([]any, len(states))
	for i, s := range states {
		args[i] = s
	}
	return `state IN (` + strings.TrimSuffix(strings.Repeat("?,", len(states)), ",") + `)`, args
}

// MoveRewind writes w's state and what goes with it, if its row is in one of
// from still, and reports whether it was.
func (o *RewindSQL) MoveRewind(ctx context.Context, w *model.Rewind, from ...string) (bool, error) {
	in, args := inStates(from)
	n, err := o.exec(ctx, `UPDATE rewinds SET state=?, step=?, step_at=?, ready_ms=?, started_ms=?, finished_ms=?, error=?, bytes_free=?, op_id=?
		WHERE id=? AND `+in, append([]any{w.State, w.Step, w.StepAt, w.ReadyMs, w.StartedMs, w.FinishedMs, w.Error, w.BytesFree, w.OpID, w.ID}, args...)...)
	return n > 0, err
}

// SetRewindStep notes how far the preview has got.
func (o *RewindSQL) SetRewindStep(ctx context.Context, id int64, step string, at int64) error {
	_, err := o.exec(ctx, `UPDATE rewinds SET step=?, step_at=? WHERE id=?`, step, at, id)
	return err
}

// deleteChunk is how many items one statement deletes.
const deleteChunk = 5000

// DeleteRewind deletes a rewind with its items, a few thousand at a time.
func (o *RewindSQL) DeleteRewind(ctx context.Context, id int64) error {
	for {
		var ids []int64
		if err := o.each(ctx, func(r RowScanner) error {
			var one int64
			err := r.Scan(&one)
			ids = append(ids, one)
			return err
		}, `SELECT id FROM rewind_items WHERE rewind_id=? ORDER BY id LIMIT ?`, id, deleteChunk); err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		if _, err := o.exec(ctx, `DELETE FROM rewind_items WHERE rewind_id=? AND id BETWEEN ? AND ?`, id, ids[0], ids[len(ids)-1]); err != nil {
			return err
		}
	}
	_, err := o.exec(ctx, `DELETE FROM rewinds WHERE id=?`, id)
	return err
}

// ─── What the preview is made from ───

// JournalSpan is the ids of the journal's lines of a storage after sinceMs:
// none is below from, and to is the last one there is now. from 0: there is
// none.
func (o *RewindSQL) JournalSpan(ctx context.Context, storageID, sinceMs int64) (from, to int64, err error) {
	if to, err = o.LastFileChange(ctx); err != nil {
		return 0, 0, err
	}
	// The lowest id is among the first by time: lines are added in time order,
	// give or take what runs at the same moment.
	var first sql.NullInt64
	if err := o.row(ctx, `SELECT MIN(id) FROM (SELECT id FROM file_changes WHERE storage_id=? AND at_ms>? ORDER BY at_ms LIMIT 2000) x`,
		storageID, sinceMs).Scan(&first); err != nil {
		return 0, 0, err
	}
	return first.Int64, to, nil
}

// LastFileChange is the id of the journal's last line, 0 for none.
func (o *RewindSQL) LastFileChange(ctx context.Context) (id int64, err error) {
	err = o.row(ctx, `SELECT COALESCE(MAX(id),0) FROM file_changes`).Scan(&id)
	return id, err
}

// ContentChangedAfter reports whether the journal has a file getting other
// content after line id.
func (o *RewindSQL) ContentChangedAfter(ctx context.Context, nodeID, id int64) (bool, error) {
	var n int
	err := o.row(ctx, `SELECT COUNT(*) FROM file_changes WHERE node_id=? AND id>? AND kind IN ('create','content')`, nodeID, id).Scan(&n)
	return n > 0, err
}

// AddRewindChanged adds the files the journal's lines from..to name as items
// nobody has judged yet.
func (o *RewindSQL) AddRewindChanged(ctx context.Context, w *model.Rewind, from, to int64) error {
	_, err := o.exec(ctx, `INSERT INTO rewind_items (rewind_id, node_id)
		SELECT `+intLiteral(w.ID)+`, c.node_id FROM file_changes c
		 WHERE c.id BETWEEN ? AND ? AND c.storage_id=? AND c.at_ms>? AND c.node_id>0 AND c.node_type='file'
		   AND NOT EXISTS (SELECT 1 FROM rewind_items i WHERE i.rewind_id=? AND i.node_id=c.node_id)
		 GROUP BY c.node_id`, from, to, w.StorageID, w.AtMs, w.ID)
	return err
}

// AddRewindNodes adds files as items nobody has judged yet; the ones that are
// items already stay as they are.
func (o *RewindSQL) AddRewindNodes(ctx context.Context, rewindID int64, nodes []int64) error {
	if len(nodes) == 0 {
		return nil
	}
	_, err := o.exec(ctx, `INSERT INTO rewind_items (rewind_id, node_id)
		SELECT `+intLiteral(rewindID)+`, n.id FROM nodes n WHERE n.id IN (`+intList(nodes)+`)
		   AND NOT EXISTS (SELECT 1 FROM rewind_items i WHERE i.rewind_id=? AND i.node_id=n.id)`, rewindID)
	return err
}

// AddRewindVersioned adds the files of a storage whose content was replaced
// between two moments, by their versions: for the time before the journal.
func (o *RewindSQL) AddRewindVersioned(ctx context.Context, w *model.Rewind, from, to time.Time) error {
	_, err := o.exec(ctx, `INSERT INTO rewind_items (rewind_id, node_id)
		SELECT DISTINCT `+intLiteral(w.ID)+`, n.id FROM node_versions v JOIN nodes n ON n.id=v.node_id
		 WHERE n.storage_id=? AND v.created_at>? AND v.created_at<=?
		   AND NOT EXISTS (SELECT 1 FROM rewind_items i WHERE i.rewind_id=? AND i.node_id=n.id)`, w.StorageID, o.Time(&from), o.Time(&to), w.ID)
	return err
}

// AddRewindTrashed adds the files of a storage put in the trash between two
// moments: for the time before the journal.
func (o *RewindSQL) AddRewindTrashed(ctx context.Context, w *model.Rewind, from, to time.Time) error {
	_, err := o.exec(ctx, `INSERT INTO rewind_items (rewind_id, node_id)
		SELECT `+intLiteral(w.ID)+`, n.id FROM nodes n
		 WHERE n.storage_id=? AND n.type='file' AND n.deleted_at>? AND n.deleted_at<=?
		   AND NOT EXISTS (SELECT 1 FROM rewind_items i WHERE i.rewind_id=? AND i.node_id=n.id)`, w.StorageID, o.Time(&from), o.Time(&to), w.ID)
	return err
}

const changeSelect = `SELECT id, at_ms, storage_id, node_id, kind, node_type, path, dest_path, size, etag, source, actor_id FROM file_changes`

func scanChange(r RowScanner) (*model.FileChange, error) {
	c := &model.FileChange{}
	var typ string
	if err := r.Scan(&c.ID, &c.AtMs, &c.StorageID, &c.NodeID, &c.Kind, &typ, &c.Path, &c.DestPath,
		&c.Size, &c.Etag, &c.Source, &c.ActorID); err != nil {
		return nil, err
	}
	c.NodeType = model.NodeType(typ)
	return c, nil
}

// EachFolderChange hands fn, in order, every folder of a storage that was
// moved, put in the trash or taken out of it after sinceMs, up to line `to`.
func (o *RewindSQL) EachFolderChange(ctx context.Context, storageID, sinceMs, to int64, fn func(*model.FileChange) error) error {
	return o.each(ctx, func(r RowScanner) error {
		c, err := scanChange(r)
		if err != nil {
			return err
		}
		return fn(c)
	}, changeSelect+` WHERE storage_id=? AND at_ms>? AND id<=? AND node_type='dir' AND kind IN ('move','trash','untrash') ORDER BY id`,
		storageID, sinceMs, to)
}

// EachChangeNamed hands fn the changes of the files called name.
func (o *RewindSQL) EachChangeNamed(ctx context.Context, storageID, sinceMs, to int64, name string, fn func(*model.FileChange) error) error {
	return o.each(ctx, func(r RowScanner) error {
		c, err := scanChange(r)
		if err != nil {
			return err
		}
		return fn(c)
	}, changeSelect+` WHERE storage_id=? AND at_ms>? AND id<=? AND node_type='file' AND path LIKE ? ORDER BY id`,
		storageID, sinceMs, to, "%/"+name)
}

// EachChangeOf hands fn what happened to these files after sinceMs, up to line
// `to`: one file after the other, each in order.
func (o *RewindSQL) EachChangeOf(ctx context.Context, nodes []int64, sinceMs, to int64, fn func(*model.FileChange) error) error {
	if len(nodes) == 0 {
		return nil
	}
	return o.each(ctx, func(r RowScanner) error {
		c, err := scanChange(r)
		if err != nil {
			return err
		}
		return fn(c)
	}, changeSelect+` WHERE node_id IN (`+intList(nodes)+`) AND at_ms>? AND id<=? ORDER BY node_id, id`, sinceMs, to)
}

// EachVersionOf hands fn the versions of these files, the oldest first.
func (o *RewindSQL) EachVersionOf(ctx context.Context, nodes []int64, fn func(*model.NodeVersion) error) error {
	if len(nodes) == 0 {
		return nil
	}
	return o.each(ctx, func(r RowScanner) error {
		v := &model.NodeVersion{}
		if err := r.Scan(&v.ID, &v.NodeID, &v.VersionN, &v.StorageKey, &v.Size, &v.Etag, &v.SHA256, &v.CreatedAt); err != nil {
			return err
		}
		return fn(v)
	}, `SELECT id, node_id, version_n, COALESCE(storage_key,''), size, COALESCE(etag,''), COALESCE(sha256,''), created_at
		FROM node_versions WHERE node_id IN (`+intList(nodes)+`) ORDER BY node_id, version_n`)
}

// RewindGaps is when changes of a storage may be missing from the journal, as
// [from, to] in milliseconds, for the gaps that ended after sinceMs.
func (o *RewindSQL) RewindGaps(ctx context.Context, storageID, sinceMs int64) ([][2]int64, error) {
	type end struct{ id, at int64 }
	var ends []end
	if err := o.each(ctx, func(r RowScanner) error {
		var e end
		err := r.Scan(&e.id, &e.at)
		ends = append(ends, e)
		return err
	}, `SELECT id, at_ms FROM file_changes WHERE storage_id=? AND at_ms>=? AND kind='gap' ORDER BY id LIMIT 1000`, storageID, sinceMs); err != nil {
		return nil, err
	}
	out := make([][2]int64, 0, len(ends))
	for _, e := range ends {
		var from int64
		err := o.row(ctx, `SELECT at_ms FROM file_changes WHERE storage_id=? AND at_ms<=? AND id<? ORDER BY at_ms DESC, id DESC LIMIT 1`,
			storageID, e.at, e.id).Scan(&from)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		out = append(out, [2]int64{from, e.at})
	}
	return out, nil
}

// underSQL is "at or below dir" for a path column, and what it is asked with;
// "" for the whole storage.
func underSQL(col, dir string) (string, []any) {
	prefixes := SubtreePrefixVariants([]string{dir})
	if len(prefixes) == 0 {
		return "", nil
	}
	var parts []string
	var args []any
	for _, p := range prefixes {
		parts = append(parts, `SUBSTR(`+col+`,1,`+strconv.Itoa(PrefixChars(p))+`)=? OR `+col+`=?`)
		args = append(args, p, strings.TrimSuffix(p, "/"))
	}
	return `(` + strings.Join(parts, ` OR `) + `)`, args
}

// ListRewindHours is what happened at and below dir, by the hour.
func (o *RewindSQL) ListRewindHours(ctx context.Context, storageID int64, dir string, fromMs, toMs int64) ([]*model.RewindHour, error) {
	q, args := ` WHERE storage_id=? AND at_ms>=? AND at_ms<?`, []any{storageID, fromMs, toMs}
	if under, more := underSQL("path", dir); under != "" {
		q, args = q+` AND `+under, append(args, more...)
	}
	const hour = `(at_ms - at_ms % 3600000)`
	var out []*model.RewindHour
	err := o.each(ctx, func(r RowScanner) error {
		var at, n int64
		var kind string
		if err := r.Scan(&at, &kind, &n); err != nil {
			return err
		}
		if len(out) == 0 || out[len(out)-1].AtMs != at {
			out = append(out, &model.RewindHour{AtMs: at})
		}
		h := out[len(out)-1]
		switch kind {
		case model.ChangeContent:
			h.Modified += n
		case model.ChangeTrash, model.ChangeGone:
			h.Deleted += n
		case model.ChangeCreate, model.ChangeUntrash:
			h.Created += n
		case model.ChangeMove:
			h.Renamed += n
		}
		return nil
	}, `SELECT `+hour+`, kind, COUNT(*) FROM file_changes`+q+` AND kind<>'gap' GROUP BY `+hour+`, kind ORDER BY 1, 2`, args...)
	return out, err
}

// ListRewindAccounts is who changed something at and below dir after sinceMs,
// the busiest first.
func (o *RewindSQL) ListRewindAccounts(ctx context.Context, storageID int64, dir string, sinceMs int64, limit int) ([]*model.RewindAccount, error) {
	q, args := ` WHERE storage_id=? AND at_ms>? AND actor_id IS NOT NULL`, []any{storageID, sinceMs}
	if under, more := underSQL("path", dir); under != "" {
		q, args = q+` AND `+under, append(args, more...)
	}
	var out []*model.RewindAccount
	err := o.each(ctx, func(r RowScanner) error {
		a := &model.RewindAccount{}
		if err := r.Scan(&a.UserID, &a.Changes, &a.LastMs); err != nil {
			return err
		}
		out = append(out, a)
		return nil
	}, `SELECT actor_id, COUNT(*), MAX(at_ms) FROM file_changes`+q+` GROUP BY actor_id ORDER BY 2 DESC, 1 LIMIT ?`, append(args, limit)...)
	return out, err
}

// OfficeNodesOpen is which of these files an office editing session has open.
func (o *RewindSQL) OfficeNodesOpen(ctx context.Context, nodes []int64, nowUnix int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(nodes) == 0 {
		return out, nil
	}
	err := o.each(ctx, func(r RowScanner) error {
		var id int64
		err := r.Scan(&id)
		out[id] = true
		return err
	}, `SELECT DISTINCT node_id FROM office_sessions WHERE dropped=0 AND expires_unix>? AND node_id IN (`+intList(nodes)+`)`, nowUnix)
	return out, err
}

// CoEditPathsOpen is the files of a storage people are editing together.
func (o *RewindSQL) CoEditPathsOpen(ctx context.Context, storageID int64) ([]string, error) {
	var out []string
	err := o.each(ctx, func(r RowScanner) error {
		var p string
		err := r.Scan(&p)
		out = append(out, p)
		return err
	}, `SELECT path FROM coedit_sessions WHERE storage_id=? AND members>0`, storageID)
	return out, err
}

// HoldNodeVersion keeps a version until untilUnix whatever the retention says;
// a longer hold stays.
func (o *RewindSQL) HoldNodeVersion(ctx context.Context, versionID, untilUnix int64) error {
	_, err := o.exec(ctx, `UPDATE node_versions SET hold_until=? WHERE id=? AND (hold_until IS NULL OR hold_until<?)`,
		untilUnix, versionID, untilUnix)
	return err
}

// HoldRewindTargets keeps the versions the selected items go back to until
// untilUnix, so that none is trimmed between the start and its turn.
func (o *RewindSQL) HoldRewindTargets(ctx context.Context, rewindID, untilUnix int64) error {
	_, err := o.exec(ctx, `UPDATE node_versions SET hold_until=? WHERE (hold_until IS NULL OR hold_until<?) AND id IN (
		SELECT version_id FROM rewind_items WHERE rewind_id=? AND selected=1 AND version_id IS NOT NULL)`, untilUnix, untilUnix, rewindID)
	return err
}

// ─── The items ───

const itemSelect = `SELECT id, rewind_id, node_id, kind, path, status, action, reason, version_id, version_ms, size_now, size_then,
	changed_by, last_ms, moved_from, selected, new_files, turn, result, result_reason, seen_path, seen_etag, seen_size, seen_change, goes_to FROM rewind_items`

func scanRewindItem(r RowScanner) (*model.RewindItem, error) {
	i := &model.RewindItem{}
	var by string
	var selected int
	if err := r.Scan(&i.ID, &i.RewindID, &i.NodeID, &i.Kind, &i.Path, &i.Status, &i.Action, &i.Reason, &i.VersionID, &i.VersionMs,
		&i.SizeNow, &i.SizeThen, &by, &i.LastMs, &i.MovedFrom, &selected, &i.NewFiles, &i.Turn, &i.Result, &i.ResultReason,
		&i.SeenPath, &i.SeenEtag, &i.SeenSize, &i.SeenChange, &i.GoesTo); err != nil {
		return nil, err
	}
	i.Selected = selected != 0
	for _, s := range strings.Split(by, ",") {
		if id, err := strconv.ParseInt(s, 10, 64); err == nil {
			i.ChangedBy = append(i.ChangedBy, id)
		}
	}
	return i, nil
}

// itemWhere is q's conditions.
func itemWhere(rewindID int64, q model.RewindItemQuery) (string, []any) {
	where, args := ` WHERE rewind_id=?`, []any{rewindID}
	and := func(s string, a ...any) { where, args = where+` AND `+s, append(args, a...) }
	if q.Status != "" {
		and(`status=?`, q.Status)
	} else {
		and(`status<>''`)
	}
	if q.Result != "" {
		and(`result=?`, q.Result)
	}
	if q.Selected != nil {
		and(`selected=?`, flag(*q.Selected))
	}
	if q.Q != "" {
		// '!' and not a backslash, which MySQL reads as its own escape.
		like := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(q.Q)) + "%"
		and(`LOWER(path) LIKE ? ESCAPE '!'`, like)
	}
	if q.IDs != nil {
		if len(q.IDs) == 0 {
			and(`1=0`)
		} else {
			and(`id IN (` + intList(q.IDs) + `)`)
		}
	}
	if q.After > 0 {
		and(`id>?`, q.After)
	}
	return where, args
}

func (o *RewindSQL) items(ctx context.Context, q string, args ...any) ([]*model.RewindItem, error) {
	var out []*model.RewindItem
	err := o.each(ctx, func(r RowScanner) error {
		i, err := scanRewindItem(r)
		if err == nil {
			out = append(out, i)
		}
		return err
	}, q, args...)
	return out, err
}

// ListRewindItems pages through the judged items q picks, by id.
func (o *RewindSQL) ListRewindItems(ctx context.Context, rewindID int64, q model.RewindItemQuery) ([]*model.RewindItem, error) {
	where, args := itemWhere(rewindID, q)
	return o.items(ctx, itemSelect+where+` ORDER BY id LIMIT ?`, append(args, q.Limit)...)
}

// NextRewindUnjudged is the next items nobody has judged yet.
func (o *RewindSQL) NextRewindUnjudged(ctx context.Context, rewindID int64, limit int) ([]*model.RewindItem, error) {
	return o.items(ctx, itemSelect+` WHERE rewind_id=? AND status='' ORDER BY id LIMIT ?`, rewindID, limit)
}

// CountRewindUnjudged is how many of those there are.
func (o *RewindSQL) CountRewindUnjudged(ctx context.Context, rewindID int64) (n int64, err error) {
	err = o.row(ctx, `SELECT COUNT(*) FROM rewind_items WHERE rewind_id=? AND status=''`, rewindID).Scan(&n)
	return n, err
}

// NextRewindWork is the next selected items of one turn a run has still to do,
// after id.
func (o *RewindSQL) NextRewindWork(ctx context.Context, rewindID int64, turn int, after int64, limit int) ([]*model.RewindItem, error) {
	return o.items(ctx, itemSelect+` WHERE rewind_id=? AND result IN ('pending','started') AND turn=? AND id>? ORDER BY id LIMIT ?`,
		rewindID, turn, after, limit)
}

// RewindItemOf is the item of a file, (nil, nil) for none.
func (o *RewindSQL) RewindItemOf(ctx context.Context, rewindID, nodeID int64) (*model.RewindItem, error) {
	i, err := scanRewindItem(o.row(ctx, itemSelect+` WHERE rewind_id=? AND node_id=?`, rewindID, nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return i, err
}

// SaveRewindItems writes what the preview says about these items, and drops
// the ones it has nothing to say about.
func (o *RewindSQL) SaveRewindItems(ctx context.Context, judged []*model.RewindItem, drop []int64) error {
	return RunInTx(ctx, o.Pool, func(ctx context.Context) error {
		if len(drop) > 0 {
			if _, err := o.exec(ctx, `DELETE FROM rewind_items WHERE id IN (`+intList(drop)+`)`); err != nil {
				return err
			}
		}
		if len(judged) == 0 {
			return nil
		}
		st, err := Conn(ctx, o.Pool).(interface {
			PrepareContext(ctx context.Context, q string) (*sql.Stmt, error)
		}).PrepareContext(ctx, rebind(o.Placeholders, `UPDATE rewind_items SET kind=?, path=?, status=?, action=?, reason=?, version_id=?, version_ms=?,
			size_now=?, size_then=?, changed_by=?, last_ms=?, moved_from=?, selected=?, new_files=?, turn=?, seen_path=?, seen_etag=?, seen_size=?, seen_change=? WHERE id=?`))
		if err != nil {
			return fmt.Errorf("rewind: %w", err)
		}
		defer st.Close()
		for _, i := range judged {
			by := intList(i.ChangedBy)
			for len(by) > 255 {
				by = by[:strings.LastIndexByte(by, ',')]
			}
			if _, err := st.ExecContext(ctx, i.Kind, i.Path, i.Status, i.Action, i.Reason, i.VersionID, i.VersionMs, i.SizeNow, i.SizeThen,
				by, i.LastMs, i.MovedFrom, flag(i.Selected), i.NewFiles, i.Turn, i.SeenPath, i.SeenEtag, i.SeenSize, i.SeenChange, i.ID); err != nil {
				return fmt.Errorf("rewind: %w", err)
			}
		}
		return nil
	})
}

// AddRewindFolders adds folders that are only told about.
func (o *RewindSQL) AddRewindFolders(ctx context.Context, folders []*model.RewindItem) error {
	for _, i := range folders {
		have, err := o.RewindItemOf(ctx, i.RewindID, i.NodeID)
		if err != nil {
			return err
		}
		if have != nil {
			continue
		}
		if _, err := o.exec(ctx, `INSERT INTO rewind_items (rewind_id, node_id, kind, path, status, reason, changed_by, last_ms, moved_from)
			VALUES (?,?,'folder',?,?,?,?,?,?)`, i.RewindID, i.NodeID, i.Path, i.Status, i.Reason, intList(i.ChangedBy), i.LastMs, i.MovedFrom); err != nil {
			return err
		}
	}
	return nil
}

// TallyRewind counts a rewind's items.
func (o *RewindSQL) TallyRewind(ctx context.Context, rewindID int64) ([]model.RewindTally, error) {
	var out []model.RewindTally
	err := o.each(ctx, func(r RowScanner) error {
		var t model.RewindTally
		var selected int
		var bytes float64 // PostgreSQL sums BIGINTs as NUMERIC
		if err := r.Scan(&t.Status, &selected, &t.NewFiles, &t.Result, &t.Items, &bytes); err != nil {
			return err
		}
		t.Selected, t.Bytes = selected != 0, int64(bytes)
		out = append(out, t)
		return nil
	}, `SELECT status, selected, new_files, result, COUNT(*),
			COALESCE(SUM(CASE WHEN action IN ('content','untrash_content') THEN
				CASE WHEN COALESCE(size_then,0)>size_now THEN size_then ELSE size_now END ELSE 0 END),0)
		FROM rewind_items WHERE rewind_id=? AND status<>'' GROUP BY status, selected, new_files, result`, rewindID)
	return out, err
}

// ChangeRewindItems selects or unselects the items q picks, and says where the
// new files among them go; it answers how many it was about. An item nothing
// can be done with is never selected.
func (o *RewindSQL) ChangeRewindItems(ctx context.Context, rewindID int64, q model.RewindItemQuery, selected *bool, newFiles string) (int64, error) {
	var most int64
	err := RunInTx(ctx, o.Pool, func(ctx context.Context) error {
		where, args := itemWhere(rewindID, q)
		if newFiles != "" {
			only := where + ` AND action='remove' AND new_files<>?`
			n, err := o.exec(ctx, `UPDATE rewind_items SET new_files=?`+only, append(append([]any{newFiles}, args...), newFiles)...)
			if err != nil {
				return err
			}
			most = n
		}
		if selected != nil {
			n, err := o.exec(ctx, `UPDATE rewind_items SET selected=?`+where+` AND selected<>? AND status NOT IN ('impossible','skipped')`,
				append(append([]any{flag(*selected)}, args...), flag(*selected))...)
			if err != nil {
				return err
			}
			most = max(most, n)
		}
		return nil
	})
	return most, err
}

// BeginRewindItems makes the selected items a run's work.
func (o *RewindSQL) BeginRewindItems(ctx context.Context, rewindID int64) error {
	_, err := o.exec(ctx, `UPDATE rewind_items SET result='pending' WHERE rewind_id=? AND selected=1 AND result='' AND action<>''`, rewindID)
	return err
}

// RetryRewindItems makes the items that failed for one of reasons (codes) work again.
func (o *RewindSQL) RetryRewindItems(ctx context.Context, rewindID int64, reasons ...string) error {
	_, err := o.exec(ctx, `UPDATE rewind_items SET result='pending', result_reason='' WHERE rewind_id=? AND result='failed' AND result_reason IN ('`+
		strings.Join(reasons, "','")+`')`, rewindID)
	return err
}

// SetRewindItemGoesTo writes where an item is about to be moved.
func (o *RewindSQL) SetRewindItemGoesTo(ctx context.Context, id int64, to string) error {
	_, err := o.exec(ctx, `UPDATE rewind_items SET goes_to=? WHERE id=?`, to, id)
	return err
}

// SetRewindItemResult writes how an item's turn went.
func (o *RewindSQL) SetRewindItemResult(ctx context.Context, id int64, result, reason string) error {
	_, err := o.exec(ctx, `UPDATE rewind_items SET result=?, result_reason=? WHERE id=?`, result, reason, id)
	return err
}
