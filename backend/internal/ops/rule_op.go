package ops

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/brf-tech/filex/backend/internal/activity"
)

// ErrRuleNoTrash is a delete a rule asked for on a storage that has no trash.
var ErrRuleNoTrash = errors.New("this storage has no trash, and a rule deletes nothing for good")

// FindRuleOp answers the job a rule's run opened for its action number step, 0
// for none. A server that takes over a run whose own server died asks before
// it opens one: the job may have been queued just before its number was
// written down, and opened again it would copy the file twice.
func (s *Service) FindRuleOp(ctx context.Context, actorID, runID int64, step int) (int64, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT id, source_json FROM pending_ops WHERE actor_id=? AND source_json LIKE ? ORDER BY id DESC`),
		actorID, `%"rule_run":`+strconv.FormatInt(runID, 10)+`%`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var found int64
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return 0, err
		}
		var src activity.Source
		if json.Unmarshal([]byte(raw), &src) == nil && src.RuleRun == runID && src.RuleStep == step && found == 0 {
			found = id
		}
	}
	return found, rows.Err()
}
