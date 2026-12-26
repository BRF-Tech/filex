package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/brf-tech/filex/backend/internal/model"
)

// AISearchSQL implements the AI search index's half of Store (migration
// 00159), written once for every engine and embedded in each driver's Store -
// the arrangement of AssistantSQL. The vectors are plain bytes: comparing
// them is internal/aisearch's work, never the database's, so no engine needs
// a vector extension.
type AISearchSQL struct {
	Pool *sql.DB
	// Placeholders turns `?` into the engine's own (PostgreSQL:
	// DollarPlaceholders). Nil for SQLite and MySQL.
	Placeholders func(q string) string
	// Columns is the driver's node column list and Scan reads one row of it.
	Columns string
	Scan    func(RowScanner) (*model.Node, error)
}

func (p *AISearchSQL) q(query string) string { return rebind(p.Placeholders, query) }

func (p *AISearchSQL) scanNode(r rowScanner) (*model.Node, error) { return p.Scan(r) }

// idList is `?,?,…` for ids, and ids as arguments.
func idList(ids []int64) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), args
}

func scanAIDocument(r rowScanner) (*model.AIDocument, error) {
	d := &model.AIDocument{}
	if err := r.Scan(&d.NodeID, &d.Profile, &d.ContentSig, &d.Chunks, &d.State, &d.UpdatedMs); err != nil {
		return nil, err
	}
	return d, nil
}

func scanAIVector(r rowScanner) (*model.AIVector, error) {
	v := &model.AIVector{}
	if err := r.Scan(&v.NodeID, &v.Chunk, &v.Start, &v.End, &v.Vec); err != nil {
		return nil, err
	}
	return v, nil
}

const aiDocumentCols = `node_id, profile, content_sig, chunks, state, updated_ms`

// GetAIDocument is what is indexed of one file; nil (no error) when nothing is.
func (p *AISearchSQL) GetAIDocument(ctx context.Context, nodeID int64) (*model.AIDocument, error) {
	return queryRow(ctx, p.Pool, scanAIDocument, "get ai document",
		p.q(`SELECT `+aiDocumentCols+` FROM ai_documents WHERE node_id=?`), nodeID)
}

// ListAIDocuments is what is indexed of nodeIDs, by file.
func (p *AISearchSQL) ListAIDocuments(ctx context.Context, nodeIDs []int64) (map[int64]*model.AIDocument, error) {
	out := map[int64]*model.AIDocument{}
	if len(nodeIDs) == 0 {
		return out, nil
	}
	in, args := idList(nodeIDs)
	rows, err := queryRows(ctx, p.Pool, scanAIDocument, "list ai documents",
		p.q(`SELECT `+aiDocumentCols+` FROM ai_documents WHERE node_id IN (`+in+`)`), args...)
	if err != nil {
		return nil, err
	}
	for _, d := range rows {
		out[d.NodeID] = d
	}
	return out, nil
}

// PutAIDocument replaces everything indexed of d's file with d and vecs, in
// one transaction: a search sees the old passages or the new ones, never a
// mix.
func (p *AISearchSQL) PutAIDocument(ctx context.Context, d *model.AIDocument, vecs []model.AIVector) error {
	if d == nil || d.NodeID == 0 {
		return errors.New("ai document: missing file")
	}
	return RunInTx(ctx, p.Pool, func(ctx context.Context) error {
		if err := p.DeleteAIDocument(ctx, d.NodeID); err != nil {
			return err
		}
		c := Conn(ctx, p.Pool)
		if _, err := c.ExecContext(ctx, p.q(`INSERT INTO ai_documents (`+aiDocumentCols+`) VALUES (?,?,?,?,?,?)`),
			d.NodeID, d.Profile, d.ContentSig, len(vecs), d.State, d.UpdatedMs); err != nil {
			return fmt.Errorf("insert ai document: %w", err)
		}
		for _, v := range vecs {
			if _, err := c.ExecContext(ctx, p.q(`INSERT INTO ai_vectors (node_id, chunk, start_at, end_at, vec) VALUES (?,?,?,?,?)`),
				d.NodeID, v.Chunk, v.Start, v.End, v.Vec); err != nil {
				return fmt.Errorf("insert ai vector: %w", err)
			}
		}
		return nil
	})
}

// DeleteAIDocument removes everything indexed of one file.
//
// The vectors are named, not left to the cascade: the answer must not depend
// on whether the connection enforces foreign keys.
func (p *AISearchSQL) DeleteAIDocument(ctx context.Context, nodeID int64) error {
	c := Conn(ctx, p.Pool)
	if _, err := c.ExecContext(ctx, p.q(`DELETE FROM ai_vectors WHERE node_id=?`), nodeID); err != nil {
		return fmt.Errorf("delete ai vectors: %w", err)
	}
	if _, err := c.ExecContext(ctx, p.q(`DELETE FROM ai_documents WHERE node_id=?`), nodeID); err != nil {
		return fmt.Errorf("delete ai document: %w", err)
	}
	return nil
}

// ClearAIDocuments empties the index.
func (p *AISearchSQL) ClearAIDocuments(ctx context.Context) error {
	c := Conn(ctx, p.Pool)
	if _, err := c.ExecContext(ctx, `DELETE FROM ai_vectors`); err != nil {
		return fmt.Errorf("clear ai vectors: %w", err)
	}
	if _, err := c.ExecContext(ctx, `DELETE FROM ai_documents`); err != nil {
		return fmt.Errorf("clear ai documents: %w", err)
	}
	return nil
}

// AIIndexStats counts the index, seen from profile.
func (p *AISearchSQL) AIIndexStats(ctx context.Context, profile string) (model.AIIndexStats, error) {
	var s model.AIIndexStats
	err := Conn(ctx, p.Pool).QueryRowContext(ctx, p.q(
		`SELECT COALESCE(SUM(CASE WHEN profile=? AND state=? THEN 1 ELSE 0 END),0),
		        COALESCE(SUM(CASE WHEN profile=? AND state<>? THEN 1 ELSE 0 END),0),
		        COALESCE(SUM(CASE WHEN profile<>? THEN 1 ELSE 0 END),0) FROM ai_documents`),
		profile, model.AIDocumentReady, profile, model.AIDocumentReady, profile).Scan(&s.Ready, &s.Failed, &s.Other)
	if err != nil {
		return s, fmt.Errorf("ai index stats: %w", err)
	}
	return s, nil
}

// ListAICandidates pages through the live files profile has vectors for, in
// storageIDs only, by id: the rows a search judges - who may see them, what
// narrows them - BEFORE a vector is read. No storage, no rows.
func (p *AISearchSQL) ListAICandidates(ctx context.Context, profile string, storageIDs []int64, after int64, limit int) ([]*model.Node, error) {
	if len(storageIDs) == 0 {
		return nil, nil
	}
	in, storages := idList(storageIDs)
	args := append([]any{profile, model.AIDocumentReady}, storages...)
	args = append(args, after, limit)
	return queryRows(ctx, p.Pool, p.scanNode, "list ai candidates", p.q(
		`SELECT `+p.Columns+` FROM nodes WHERE id IN (SELECT node_id FROM ai_documents WHERE profile=? AND state=?)
		 AND deleted_at IS NULL AND storage_id IN (`+in+`) AND id>? ORDER BY id LIMIT ?`), args...)
}

// ListAIVectors is every passage of nodeIDs.
func (p *AISearchSQL) ListAIVectors(ctx context.Context, nodeIDs []int64) ([]*model.AIVector, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	in, args := idList(nodeIDs)
	return queryRows(ctx, p.Pool, scanAIVector, "list ai vectors",
		p.q(`SELECT node_id, chunk, start_at, end_at, vec FROM ai_vectors WHERE node_id IN (`+in+`) ORDER BY node_id, chunk`), args...)
}

// ListLiveFilesAfter pages through every live file of the installation by id:
// the reconciliation's walk.
func (p *AISearchSQL) ListLiveFilesAfter(ctx context.Context, after int64, limit int) ([]*model.Node, error) {
	return queryRows(ctx, p.Pool, p.scanNode, "list live files", p.q(
		`SELECT `+p.Columns+` FROM nodes WHERE id>? AND type=? AND deleted_at IS NULL ORDER BY id LIMIT ?`),
		after, string(model.NodeTypeFile), limit)
}
