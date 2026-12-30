package coedit

import (
	"context"

	"github.com/brf-tech/filex/backend/internal/model"
)

// Status is what somebody who opens a file is told about its session (#630).
type Status struct {
	Session *model.CoEditSession
	Members []Member
}

// Status answers the session of a file and who is in it, nil when there is
// none.
func (r *Relay) Status(ctx context.Context, storageID int64, path string) (*Status, error) {
	s, err := r.store.GetCoEditSessionByDoc(ctx, DocKey(storageID, path))
	if err != nil || s == nil {
		return nil, err
	}
	ms, err := r.store.ListCoEditMembers(ctx, s.SID)
	if err != nil {
		return nil, err
	}
	out := &Status{Session: s, Members: make([]Member, 0, len(ms))}
	for _, m := range ms {
		out.Members = append(out.Members, wireMember(m))
	}
	return out, nil
}
