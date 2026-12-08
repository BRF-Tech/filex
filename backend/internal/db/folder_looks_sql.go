package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
)

// FolderLookSQL implements the folder appearance half of Store (migration
// 00144, internal/folderlook, GitHub #157), written ONCE for every engine and
// embedded in each driver's Store - the arrangement of CaptchaMarkSQL.
//
// It reads and writes rows; what a colour or an icon may be is
// internal/folderlook's (it validates before anything reaches here), and who
// may read or write which row is the caller's (handlers/folder_looks.go, the
// app host functions).
type FolderLookSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
}

func (p *FolderLookSQL) q(query string) string { return rebind(p.Placeholders, query) }

// folderLookBatch bounds one IN list, as the other batched readers do.
const folderLookBatch = 500

// FolderLooksOf answers the appearance rows of nodeIDs a reader may be drawn:
// the team's (owner 0) and ownerID's own (ownerID 0: the team's only). With
// tenants set, only rows of those tenants leave the database (a confined
// caller: its own tenant and 0); nil reads every tenant, for the caller to
// choose among (folderlook.Pick). StorageID is the folder's storage.
//
// ⚠ ONE query per 500 ids, never one per folder: it runs on every listing.
func (p *FolderLookSQL) FolderLooksOf(ctx context.Context, nodeIDs []int64, ownerID int64, tenants []int64) ([]model.FolderLookRow, error) {
	var out []model.FolderLookRow
	if ownerID < 0 {
		ownerID = 0
	}
	for start := 0; start < len(nodeIDs); start += folderLookBatch {
		end := min(start+folderLookBatch, len(nodeIDs))
		ids := nodeIDs[start:end]
		args := make([]any, 0, len(ids)+len(tenants)+1)
		for _, id := range ids {
			args = append(args, id)
		}
		query := `SELECT fl.node_id, n.storage_id, fl.tenant_id, fl.owner_key, fl.color, fl.icon, fl.icon_sha, fl.app, COALESCE(fl.set_by, 0), fl.updated_at
FROM folder_looks fl JOIN nodes n ON n.id = fl.node_id
WHERE fl.node_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `) AND fl.owner_key IN (0, ?)`
		args = append(args, ownerID)
		if tenants != nil {
			if len(tenants) == 0 {
				return nil, nil
			}
			query += ` AND fl.tenant_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(tenants)), ",") + `)`
			for _, t := range tenants {
				args = append(args, t)
			}
		}
		rows, err := Conn(ctx, p.Pool).QueryContext(ctx, p.q(query), args...)
		if err != nil {
			return nil, fmt.Errorf("folder looks: %w", err)
		}
		for rows.Next() {
			var r model.FolderLookRow
			if err := rows.Scan(&r.NodeID, &r.StorageID, &r.TenantID, &r.OwnerID, &r.Color, &r.Icon, &r.IconSHA, &r.App, &r.SetBy, &r.UpdatedAt); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("folder looks: %w", err)
			}
			out = append(out, r)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("folder looks: %w", err)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("folder looks: %w", err)
		}
	}
	return out, nil
}

// PutFolderLook writes one appearance (the row of r.NodeID, r.TenantID and
// r.OwnerID, 0 for the team's) and answers the sha of the uploaded icon the
// row carried before ("" for none), so the caller can let it go
// (DropFolderLookIcon). An empty colour AND icon is the caller's to turn into
// DeleteFolderLook; this writes what it is given.
//
// ⚠ UPDATE, then INSERT when there was no row, and not an upsert: the upsert
// spellings differ per engine and this file is written once. Two writers
// racing on a new row: one INSERT fails on the key, and that writer UPDATEs
// the row the other made (last write wins, as with a second click).
func (p *FolderLookSQL) PutFolderLook(ctx context.Context, r model.FolderLookRow) (string, error) {
	if r.NodeID <= 0 {
		return "", errors.New("folder look: no folder")
	}
	prev, found, err := p.lookSHA(ctx, r.NodeID, r.TenantID, r.OwnerID)
	if err != nil {
		return "", err
	}
	var owner, setBy any
	if r.OwnerID > 0 {
		owner = r.OwnerID
	}
	if r.SetBy > 0 {
		setBy = r.SetBy
	}
	update := func() error {
		_, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(
			`UPDATE folder_looks SET color=?, icon=?, icon_sha=?, app=?, set_by=?, updated_at=? WHERE node_id=? AND tenant_id=? AND owner_key=?`),
			r.Color, r.Icon, r.IconSHA, r.App, setBy, r.UpdatedAt, r.NodeID, r.TenantID, max(r.OwnerID, 0))
		return err
	}
	if found {
		if err := update(); err != nil {
			return "", fmt.Errorf("folder look: %w", err)
		}
		return prev, nil
	}
	if _, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(
		`INSERT INTO folder_looks (node_id, tenant_id, owner_key, owner_id, color, icon, icon_sha, app, set_by, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`),
		r.NodeID, r.TenantID, max(r.OwnerID, 0), owner, r.Color, r.Icon, r.IconSHA, r.App, setBy, r.UpdatedAt); err != nil {
		// The racing writer's row, or a folder that is gone (the foreign
		// key): the UPDATE tells which by finding a row or not.
		if again, found, lerr := p.lookSHA(ctx, r.NodeID, r.TenantID, r.OwnerID); lerr == nil && found {
			if uerr := update(); uerr != nil {
				return "", fmt.Errorf("folder look: %w", uerr)
			}
			return again, nil
		}
		return "", fmt.Errorf("folder look: %w", err)
	}
	return "", nil
}

// DeleteFolderLook removes one appearance and answers the sha of the
// uploaded icon it carried ("" for none, or no row).
func (p *FolderLookSQL) DeleteFolderLook(ctx context.Context, nodeID, tenantID, ownerID int64) (string, error) {
	prev, found, err := p.lookSHA(ctx, nodeID, tenantID, ownerID)
	if err != nil || !found {
		return "", err
	}
	if _, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(
		`DELETE FROM folder_looks WHERE node_id=? AND tenant_id=? AND owner_key=?`),
		nodeID, tenantID, max(ownerID, 0)); err != nil {
		return "", fmt.Errorf("folder look: %w", err)
	}
	return prev, nil
}

func (p *FolderLookSQL) lookSHA(ctx context.Context, nodeID, tenantID, ownerID int64) (string, bool, error) {
	var sha string
	err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(
		`SELECT icon_sha FROM folder_looks WHERE node_id=? AND tenant_id=? AND owner_key=?`),
		nodeID, tenantID, max(ownerID, 0)).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("folder look: %w", err)
	}
	return sha, true, nil
}

// PutFolderLookIcon keeps an uploaded SVG icon under (tenant, sha256 of its
// bytes). The same bytes twice are one row: content-addressed, the second
// write changes nothing.
func (p *FolderLookSQL) PutFolderLookIcon(ctx context.Context, tenantID int64, sha string, svg []byte, now int64) error {
	if len(sha) != 64 || len(svg) == 0 {
		return errors.New("folder look icon: bad key or empty")
	}
	if _, ok, err := p.FolderLookIcon(ctx, tenantID, sha); err != nil {
		return err
	} else if ok {
		return nil
	}
	if _, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(
		`INSERT INTO folder_look_icons (tenant_id, sha256, svg, created_at) VALUES (?,?,?,?)`),
		tenantID, sha, svg, now); err != nil {
		// A racing writer of the same bytes: the row is there, which is all
		// that was asked.
		if _, ok, lerr := p.FolderLookIcon(ctx, tenantID, sha); lerr == nil && ok {
			return nil
		}
		return fmt.Errorf("folder look icon: %w", err)
	}
	return nil
}

// FolderLookIcon reads an uploaded icon's bytes.
func (p *FolderLookSQL) FolderLookIcon(ctx context.Context, tenantID int64, sha string) ([]byte, bool, error) {
	var svg []byte
	err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(
		`SELECT svg FROM folder_look_icons WHERE tenant_id=? AND sha256=?`), tenantID, sha).Scan(&svg)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("folder look icon: %w", err)
	}
	return svg, true, nil
}

// DropFolderLookIcon removes an uploaded icon no appearance of its tenant
// names any more, and answers whether it did. One still in use stays.
func (p *FolderLookSQL) DropFolderLookIcon(ctx context.Context, tenantID int64, sha string) (bool, error) {
	if sha == "" {
		return false, nil
	}
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(
		`DELETE FROM folder_look_icons WHERE tenant_id=? AND sha256=? AND NOT EXISTS (SELECT 1 FROM folder_looks WHERE tenant_id=? AND icon_sha=?)`),
		tenantID, sha, tenantID, sha)
	if err != nil {
		return false, fmt.Errorf("drop folder look icon: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PruneFolderLookIcons removes every uploaded icon created before `before`
// that no appearance of its tenant names: the ones whose last folder was
// purged or whose last person was deleted (ON DELETE CASCADE takes the
// appearance, not the icon). `before` keeps an icon just uploaded, whose
// appearance is being written, out of reach.
func (p *FolderLookSQL) PruneFolderLookIcons(ctx context.Context, before int64) (int64, error) {
	res, err := Conn(ctx, p.Pool).ExecContext(ctx, p.q(
		`DELETE FROM folder_look_icons WHERE created_at < ? AND NOT EXISTS (SELECT 1 FROM folder_looks fl WHERE fl.tenant_id = folder_look_icons.tenant_id AND fl.icon_sha = folder_look_icons.sha256)`),
		before)
	if err != nil {
		return 0, fmt.Errorf("prune folder look icons: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
