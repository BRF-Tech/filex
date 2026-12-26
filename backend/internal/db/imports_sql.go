package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
)

// ImportSQL implements the imports half of Store (migration 00156), written
// ONCE for every engine and embedded in each driver's Store, as UploaderSQL
// is. Times are unix seconds.
//
// It reads and writes rows; whose they are and what an import may touch is
// handlers/imports.go's.
type ImportSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own. Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (p *ImportSQL) q(query string) string { return rebind(p.Placeholders, query) }

func (p *ImportSQL) exec(ctx context.Context, what, query string, args ...any) (int64, error) {
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(query), args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", what, err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func importPathHash(rel string) string {
	h := sha256.Sum256([]byte(rel))
	return hex.EncodeToString(h[:])
}

func importDstHash(rel string) string { return importPathHash(strings.ToLower(rel)) }

// fits cuts s to what a column of n characters holds: a value the server of
// somebody else chose (an ETag), compared only with itself.
func fits(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return importPathHash(s)
}

const importSourceSelect = `SELECT id, user_id, provider, url, login, account, secret, spent, minted, keep_it, created_at, used_at FROM import_sources`

func scanImportSource(row interface{ Scan(dst ...any) error }) (*model.ImportSource, error) {
	s := &model.ImportSource{}
	var created, used int64
	if err := row.Scan(&s.ID, &s.UserID, &s.Provider, &s.URL, &s.Login, &s.Account, &s.Secret, &s.Spent, &s.Minted, &s.Keep, &created, &used); err != nil {
		return nil, err
	}
	s.CreatedAt, s.UsedAt = time.Unix(created, 0).UTC(), time.Unix(used, 0).UTC()
	return s, nil
}

// SaveImportSource makes the person's connection to this provider, address
// and account, or finds the one they have; login and minted are renewed. The
// credential is SetImportSecret's, which needs the row's id to seal it.
func (p *ImportSQL) SaveImportSource(ctx context.Context, in *model.ImportSource) (*model.ImportSource, error) {
	if in == nil || in.UserID <= 0 || in.Provider == "" || in.URL == "" || in.Account == "" {
		return nil, errors.New("import source: missing account, provider or address")
	}
	const same = ` WHERE user_id=? AND provider=? AND url=? AND account=?`
	now := time.Now().Unix()
	find := func() (*model.ImportSource, error) {
		return scanImportSource(Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(importSourceSelect+same+` ORDER BY id`),
			in.UserID, in.Provider, in.URL, in.Account))
	}
	cur, err := find()
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := p.exec(ctx, "insert import source",
			`INSERT INTO import_sources (user_id, provider, url, login, account, secret, minted, keep_it, created_at, used_at) VALUES (?,?,?,?,?,'',?,?,?,?)`,
			in.UserID, in.Provider, in.URL, in.Login, in.Account, in.Minted, in.Keep, now, now); err != nil {
			return nil, err
		}
		return find()
	case err != nil:
		return nil, err
	}
	if _, err := p.exec(ctx, "update import source",
		`UPDATE import_sources SET login=?, minted=?, used_at=? WHERE id=?`, in.Login, in.Minted, now, cur.ID); err != nil {
		return nil, err
	}
	return find()
}

// SetImportSecret stores the source's sealed credential; "" deletes it.
func (p *ImportSQL) SetImportSecret(ctx context.Context, id int64, sealed string) error {
	_, err := p.exec(ctx, "set import secret", `UPDATE import_sources SET secret=?, used_at=? WHERE id=?`, sealed, time.Now().Unix(), id)
	return err
}

// TouchImportSource says that the source's credential was used now.
func (p *ImportSQL) TouchImportSource(ctx context.Context, id int64) error {
	_, err := p.exec(ctx, "touch import source", `UPDATE import_sources SET used_at=? WHERE id=?`, time.Now().Unix(), id)
	return err
}

// SetImportSpent stores the credentials that wait to be taken back, sealed;
// "" for none.
func (p *ImportSQL) SetImportSpent(ctx context.Context, id int64, sealed string) error {
	_, err := p.exec(ctx, "set import spent", `UPDATE import_sources SET spent=? WHERE id=?`, sealed, id)
	return err
}

// SetImportKeep says whether the source's credential outlives its imports.
func (p *ImportSQL) SetImportKeep(ctx context.Context, id int64, keep bool) error {
	_, err := p.exec(ctx, "set import keep", `UPDATE import_sources SET keep_it=? WHERE id=?`, keep, id)
	return err
}

// GetImportSource returns one source, sql.ErrNoRows when there is none.
func (p *ImportSQL) GetImportSource(ctx context.Context, id int64) (*model.ImportSource, error) {
	return scanImportSource(Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(importSourceSelect+` WHERE id=?`), id))
}

// ListImportSources returns an account's sources, the last used first.
func (p *ImportSQL) ListImportSources(ctx context.Context, userID int64) ([]*model.ImportSource, error) {
	return p.importSources(ctx, ` WHERE user_id=? ORDER BY used_at DESC, id DESC`, userID)
}

// StaleImportSources returns the sources that still hold a credential and
// were last used before cutoff.
func (p *ImportSQL) StaleImportSources(ctx context.Context, cutoff time.Time) ([]*model.ImportSource, error) {
	return p.importSources(ctx, ` WHERE secret<>'' AND used_at<? ORDER BY id`, cutoff.Unix())
}

// SpentImportSources returns the sources with credentials that wait to be
// taken back.
func (p *ImportSQL) SpentImportSources(ctx context.Context) ([]*model.ImportSource, error) {
	return p.importSources(ctx, ` WHERE spent<>'' ORDER BY id`)
}

func (p *ImportSQL) importSources(ctx context.Context, tail string, args ...any) ([]*model.ImportSource, error) {
	return importRows(ctx, p, "list import sources", importSourceSelect+tail, args, scanImportSource)
}

// importRows reads every row of a query with scan.
func importRows[T any](ctx context.Context, p *ImportSQL, what, query string, args []any, scan func(interface{ Scan(dst ...any) error }) (T, error)) ([]T, error) {
	rows, err := Conn(ctx, p.Pool).QueryContext(ctx, p.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

const importJobSelect = `SELECT id, user_id, source_id, source_path, storage_id, dest_path, tenant_id, conflict, run, op_id, status, error_code,
        n_found, found_bytes, n_folders, n_copied, n_unchanged, n_skipped, n_failed, here_bytes, created_at, finished_at
   FROM import_jobs`

func scanImportJob(row interface{ Scan(dst ...any) error }) (*model.ImportJob, error) {
	j := &model.ImportJob{}
	var created int64
	var finished sql.NullInt64
	c := &j.Counts
	if err := row.Scan(&j.ID, &j.UserID, &j.SourceID, &j.SourcePath, &j.StorageID, &j.DestPath, &j.TenantID, &j.Conflict, &j.Run, &j.OpID,
		&j.Status, &j.ErrorCode, &c.Found, &c.FoundBytes, &c.Folders, &c.Copied, &c.Unchanged, &c.Skipped, &c.Failed, &c.HereBytes,
		&created, &finished); err != nil {
		return nil, err
	}
	j.CreatedAt = time.Unix(created, 0).UTC()
	if finished.Valid {
		t := time.Unix(finished.Int64, 0).UTC()
		j.FinishedAt = &t
	}
	return j, nil
}

func (p *ImportSQL) oneImportJob(ctx context.Context, tail string, args ...any) (*model.ImportJob, error) {
	return scanImportJob(Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(importJobSelect+tail), args...))
}

// SaveImportJob makes the import of this source folder into this destination,
// or finds the one there is: the same import again is the same row, whose
// records say what is here already. The conflict rule and the tenant stamp
// are renewed.
func (p *ImportSQL) SaveImportJob(ctx context.Context, in *model.ImportJob) (*model.ImportJob, error) {
	if in == nil || in.UserID <= 0 || in.SourceID <= 0 || in.StorageID <= 0 {
		return nil, errors.New("import: missing account, source or storage")
	}
	rows, err := p.importJobs(ctx, ` WHERE user_id=? AND source_id=? AND storage_id=? ORDER BY id`, in.UserID, in.SourceID, in.StorageID)
	if err != nil {
		return nil, err
	}
	// ⚠ Compared here, byte for byte: MySQL's default collation says `Fotos`
	// and `fotos` are the same text, and they are two folders.
	for _, j := range rows {
		if j.SourcePath == in.SourcePath && j.DestPath == in.DestPath {
			if _, err := p.exec(ctx, "update import", `UPDATE import_jobs SET conflict=?, tenant_id=? WHERE id=?`, in.Conflict, in.TenantID, j.ID); err != nil {
				return nil, err
			}
			return p.GetImportJob(ctx, j.ID)
		}
	}
	if _, err := p.exec(ctx, "insert import",
		`INSERT INTO import_jobs (user_id, source_id, source_path, storage_id, dest_path, tenant_id, conflict, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		in.UserID, in.SourceID, in.SourcePath, in.StorageID, in.DestPath, in.TenantID, in.Conflict, time.Now().Unix()); err != nil {
		return nil, err
	}
	return p.oneImportJob(ctx, ` WHERE user_id=? AND source_id=? AND storage_id=? ORDER BY id DESC LIMIT 1`, in.UserID, in.SourceID, in.StorageID)
}

// GetImportJob returns one import, sql.ErrNoRows when there is none.
func (p *ImportSQL) GetImportJob(ctx context.Context, id int64) (*model.ImportJob, error) {
	return p.oneImportJob(ctx, ` WHERE id=?`, id)
}

// GetImportJobByOp returns the import whose last run is op opID.
func (p *ImportSQL) GetImportJobByOp(ctx context.Context, opID int64) (*model.ImportJob, error) {
	if opID <= 0 {
		return nil, sql.ErrNoRows
	}
	return p.oneImportJob(ctx, ` WHERE op_id=?`, opID)
}

// ListImportJobs returns an account's imports, the newest first.
func (p *ImportSQL) ListImportJobs(ctx context.Context, userID int64) ([]*model.ImportJob, error) {
	return p.importJobs(ctx, ` WHERE user_id=? ORDER BY id DESC`, userID)
}

func (p *ImportSQL) importJobs(ctx context.Context, tail string, args ...any) ([]*model.ImportJob, error) {
	return importRows(ctx, p, "list imports", importJobSelect+tail, args, scanImportJob)
}

// StartImportRun begins a run of the import under op opID: its number goes up
// and its figures start from nothing.
func (p *ImportSQL) StartImportRun(ctx context.Context, id, opID int64, status string) error {
	_, err := p.exec(ctx, "start import run", `UPDATE import_jobs SET run=run+1, op_id=?, status=?, error_code='',
		n_found=0, found_bytes=0, n_folders=0, n_copied=0, n_unchanged=0, n_skipped=0, n_failed=0, here_bytes=0, finished_at=NULL WHERE id=?`,
		opID, status, id)
	return err
}

// SetImportCounts writes how far a run has got, or what it came to.
func (p *ImportSQL) SetImportCounts(ctx context.Context, id int64, c model.ImportCounts) error {
	_, err := p.exec(ctx, "set import counts", `UPDATE import_jobs SET n_found=?, found_bytes=?, n_folders=?, n_copied=?, n_unchanged=?,
		n_skipped=?, n_failed=?, here_bytes=? WHERE id=?`,
		c.Found, c.FoundBytes, c.Folders, c.Copied, c.Unchanged, c.Skipped, c.Failed, c.HereBytes, id)
	return err
}

// EndImportRun writes how the run under op opID ended. A later run's row is
// left alone.
func (p *ImportSQL) EndImportRun(ctx context.Context, opID int64, status, errorCode string) error {
	_, err := p.exec(ctx, "end import run", `UPDATE import_jobs SET status=?, error_code=?, finished_at=? WHERE op_id=?`,
		status, fits(errorCode, 64), time.Now().Unix(), opID)
	return err
}

// DeleteImportJob removes an import and its records. What it brought stays.
func (p *ImportSQL) DeleteImportJob(ctx context.Context, id, userID int64) (bool, error) {
	n, err := p.exec(ctx, "delete import", `DELETE FROM import_jobs WHERE id=? AND user_id=?`, id, userID)
	if err != nil || n == 0 {
		return false, err
	}
	// The foreign key does this too, where the engine enforces it.
	_, err = p.exec(ctx, "delete import files", `DELETE FROM import_files WHERE import_id=?`, id)
	return true, err
}

const importFileSelect = `SELECT id, import_id, src_path, is_dir, src_etag, src_size, src_mtime, dst_path, dst_etag, dst_size, dst_mtime, state, reason, run FROM import_files`

func scanImportFile(row interface{ Scan(dst ...any) error }) (*model.ImportFile, error) {
	f := &model.ImportFile{}
	if err := row.Scan(&f.ID, &f.ImportID, &f.SrcPath, &f.IsDir, &f.SrcEtag, &f.SrcSize, &f.SrcMtime,
		&f.DstPath, &f.DstEtag, &f.DstSize, &f.DstMtime, &f.State, &f.Reason, &f.Run); err != nil {
		return nil, err
	}
	return f, nil
}

func (p *ImportSQL) oneImportFile(ctx context.Context, tail string, args ...any) (*model.ImportFile, error) {
	return scanImportFile(Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(importFileSelect+tail), args...))
}

// GetImportFile is the import's record of the source entry at srcPath,
// sql.ErrNoRows when it has none.
func (p *ImportSQL) GetImportFile(ctx context.Context, importID int64, srcPath string) (*model.ImportFile, error) {
	return p.oneImportFile(ctx, ` WHERE import_id=? AND src_hash=?`, importID, importPathHash(srcPath))
}

// GetImportFileAt is the record of a source entry other than srcPath that
// this import put at dstPath, sql.ErrNoRows when there is none. ⚠ Upper and
// lower case are one here: on a storage that does not tell them apart, two
// files of the source meet at one name.
func (p *ImportSQL) GetImportFileAt(ctx context.Context, importID int64, dstPath, srcPath string) (*model.ImportFile, error) {
	return p.oneImportFile(ctx, ` WHERE import_id=? AND dst_hash=? AND src_hash<>? ORDER BY id LIMIT 1`,
		importID, importDstHash(dstPath), importPathHash(srcPath))
}

// SaveImportFile writes f, a new record (ID 0, which it is given) or one read
// before.
func (p *ImportSQL) SaveImportFile(ctx context.Context, f *model.ImportFile) error {
	if f == nil || f.ImportID <= 0 {
		return errors.New("import file: missing import")
	}
	f.SrcEtag, f.DstEtag = fits(f.SrcEtag, 255), fits(f.DstEtag, 255)
	if f.ID > 0 {
		_, err := p.exec(ctx, "update import file", `UPDATE import_files SET is_dir=?, src_etag=?, src_size=?, src_mtime=?, dst_hash=?, dst_path=?,
			dst_etag=?, dst_size=?, dst_mtime=?, state=?, reason=?, run=? WHERE id=?`,
			f.IsDir, f.SrcEtag, f.SrcSize, f.SrcMtime, importDstHash(f.DstPath), f.DstPath, f.DstEtag, f.DstSize, f.DstMtime, f.State, f.Reason, f.Run, f.ID)
		return err
	}
	if _, err := p.exec(ctx, "insert import file", `INSERT INTO import_files
		(import_id, src_hash, src_path, is_dir, src_etag, src_size, src_mtime, dst_hash, dst_path, dst_etag, dst_size, dst_mtime, state, reason, run)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		f.ImportID, importPathHash(f.SrcPath), f.SrcPath, f.IsDir, f.SrcEtag, f.SrcSize, f.SrcMtime,
		importDstHash(f.DstPath), f.DstPath, f.DstEtag, f.DstSize, f.DstMtime, f.State, f.Reason, f.Run); err != nil {
		return err
	}
	got, err := p.GetImportFile(ctx, f.ImportID, f.SrcPath)
	if err != nil {
		return err
	}
	f.ID = got.ID
	return nil
}

// ListImportFiles is the entries of the import's run that ended in state, by
// path, after the given id, at most limit.
func (p *ImportSQL) ListImportFiles(ctx context.Context, importID int64, run int, state string, afterID int64, limit int) ([]*model.ImportFile, error) {
	rows, err := Conn(ctx, p.Pool).QueryContext(ctx, p.q(importFileSelect+` WHERE import_id=? AND state=? AND run=? AND id>? ORDER BY id LIMIT ?`),
		importID, state, run, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list import files: %w", err)
	}
	defer rows.Close()
	out := []*model.ImportFile{}
	for rows.Next() {
		f, err := scanImportFile(rows)
		if err != nil {
			return nil, fmt.Errorf("scan import file: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
