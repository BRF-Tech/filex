package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/e2e"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/rules"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/syspath"
	"github.com/brf-tech/filex/backend/internal/tagname"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// What a rule does, done as its owner (rules.Doer).
//
// ⚠⚠ Every copy, move and delete goes through the explorer's own door
// (Ops.Submit), in process, with the owner on the context as they are at that
// moment: the queue behind it checks no permission, so a rule that called
// ops.SubmitTo would write wherever its row names. The owner is read again
// for every run; a grant taken away an hour ago is not there.

var _ rules.Doer = (*Rules)(nil)

func ruleNo(code string) *rules.Refusal    { return &rules.Refusal{Code: code} }
func ruleLater(code string) *rules.Refusal { return &rules.Refusal{Code: code, Retry: true} }

// As implements rules.Doer.
func (h *Rules) As(ctx context.Context, r *model.FileRule) (context.Context, *rules.Refusal) {
	u, err := h.ops.store.GetUser(ctx, r.OwnerID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && u == nil) {
		return nil, ruleNo(rules.CodeOwnerInactive)
	}
	if err != nil {
		return nil, ruleLater(rules.CodeUnavailable)
	}
	uid, err := h.ops.store.EnsureUserUID(ctx, u.ID)
	if err != nil {
		return nil, ruleLater(rules.CodeUnavailable)
	}
	if uid != r.OwnerUID || auth.AccountBlock(ctx, h.ops.store, u) != "" {
		return nil, ruleNo(rules.CodeOwnerInactive)
	}
	if !ruleSameTenant(u.ProviderID, r.TenantID) {
		// The rule goes with its owner, so their administrators see it; what
		// it may reach there, the owner says by switching it on again.
		if err := h.ops.store.SetFileRuleOwner(ctx, r.ID, u.ProviderID, u.Label()); err != nil {
			return nil, ruleLater(rules.CodeUnavailable)
		}
		return nil, ruleNo(rules.CodeNoAccess)
	}
	out := auth.WithUser(ctx, u)
	if h.MultiTenant {
		out = tenant.WithScope(out, auth.ScopeForUser(ctx, h.ops.store, u))
	}
	return out, nil
}

func ruleSameTenant(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// reach is a storage the caller has, with what they may do in it.
func (h *Rules) reach(ctx context.Context, storageID int64) (*model.Storage, *acl.Set, *rules.Refusal) {
	if !db.AccountReaches(ctx, h.ops.store, auth.UserFrom(ctx), storageID) {
		return nil, nil, ruleNo(rules.CodeNoAccess)
	}
	st, err := h.ops.store.GetStorage(ctx, storageID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (st == nil || !st.Enabled)) {
		return nil, nil, ruleNo(rules.CodeNoAccess)
	}
	if err != nil {
		return nil, nil, ruleLater(rules.CodeUnavailable)
	}
	if h.ops.acl == nil {
		return st, nil, nil
	}
	set, err := h.ops.acl.LoadSet(ctx, auth.UserFrom(ctx), st)
	if err != nil || set == nil {
		return nil, nil, ruleLater(rules.CodeUnavailable)
	}
	return st, set, nil
}

// Folder implements rules.Doer.
func (h *Rules) Folder(ctx context.Context, storageID int64, rel string) *rules.Refusal {
	rel = strings.Trim(rel, "/")
	_, set, no := h.reach(ctx, storageID)
	if no != nil {
		return no
	}
	if syspath.Hidden(rel) || (set != nil && set.Effective(rel) < acl.LevelViewer) {
		return ruleNo(rules.CodeNoAccess)
	}
	_, enc, err := e2e.FindRootAsking(ctx, h.ops.store, storageID, rel, askingOf(ctx, h.ops.resolver, storageID))
	switch {
	case err != nil:
		return ruleLater(rules.CodeUnavailable)
	case enc:
		return ruleNo(rules.CodeEncrypted)
	}
	return nil
}

// Sees implements rules.Doer.
func (h *Rules) Sees(ctx context.Context, storageID int64) (func(rel string) bool, *rules.Refusal) {
	_, set, no := h.reach(ctx, storageID)
	if no != nil {
		return nil, no
	}
	return func(rel string) bool { return set == nil || set.Effective(rel) >= acl.LevelViewer }, nil
}

// Tag implements rules.Doer: it adds tags, and takes none away.
func (h *Rules) Tag(ctx context.Context, n *model.Node, tags []rules.Tag) *rules.Refusal {
	st, _, no := h.reach(ctx, n.StorageID)
	if no != nil {
		return no
	}
	if h.ops.acl != nil && !aclCanStorage(ctx, h.ops.acl, st, rules.Rel(n.Path), perm.FilesTag).ok {
		return ruleNo(rules.CodeNoAccess)
	}
	at := joinAdapterPath(st.Name, rules.Rel(n.Path))
	have, err := h.ops.Tags(ctx, at, nil)
	if err == nil {
		set := have.Tags
		for _, t := range tags {
			known := false
			for _, x := range set {
				known = known || (x.Kind == t.Kind && tagname.Key(x.Name) == tagname.Key(t.Name))
			}
			if !known {
				set = append(set, tagItem{Name: t.Name, Kind: t.Kind})
			}
		}
		if len(set) == len(have.Tags) {
			return nil
		}
		_, err = h.ops.Tags(ctx, at, &set)
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errAIForbidden):
		return ruleNo(rules.CodeNoAccess)
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		return ruleNo(rules.CodeMovedAway)
	}
	return ruleLater(rules.CodeUnavailable)
}

var ruleOpKind = map[string]string{rules.ActCopy: ops.OpCopy, rules.ActMove: ops.OpMove, rules.ActTrash: ops.OpDelete}

// Submit implements rules.Doer.
func (h *Rules) Submit(ctx context.Context, what string, n *model.Node, destStorageID int64, dest string) (int64, *rules.Refusal) {
	kind, ok := ruleOpKind[what]
	if !ok || h.ops.doors == nil {
		return 0, ruleNo(rules.CodeUnavailable)
	}
	for _, id := range []int64{n.StorageID, destStorageID} {
		if id != 0 && !db.AccountReaches(ctx, h.ops.store, auth.UserFrom(ctx), id) {
			return 0, ruleNo(rules.CodeNoAccess)
		}
	}
	body := map[string]any{"kind": kind, "storage_id": n.StorageID, "sources": []string{rules.Rel(n.Path)}}
	if kind == ops.OpDelete {
		if no := h.hasTrash(n.StorageID); no != nil {
			return 0, no
		}
	} else {
		body["dest_storage_id"], body["dest"] = destStorageID, "/"
		if d := rules.Rel(dest); d != "" {
			body["dest"] = d + "/"
		}
	}
	ans := h.ops.door(ctx, h.ops.doors.Ops.Submit, http.MethodPost, "/api/files/ops", nil, body)
	if ans.status >= 300 {
		return 0, ruleRefusalOf(ans)
	}
	var op struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal(ans.body, &op) != nil || op.ID == 0 {
		return 0, ruleLater(rules.CodeUnavailable)
	}
	return op.ID, nil
}

// Again implements rules.Doer.
func (h *Rules) Again(ctx context.Context, opID int64) *rules.Refusal {
	if h.ops.doors == nil {
		return ruleNo(rules.CodeUnavailable)
	}
	id := strconv.FormatInt(opID, 10)
	ans := h.ops.door(ctx, h.ops.doors.Ops.Retry, http.MethodPost, "/api/files/ops/"+id+"/retry", map[string]string{"id": id}, nil)
	if ans.status >= 300 {
		return ruleRefusalOf(ans)
	}
	return nil
}

// hasTrash refuses a storage whose files cannot be put aside: a delete there
// is for good, which no rule does.
func (h *Rules) hasTrash(storageID int64) *rules.Refusal {
	drv, err := h.ops.resolver(storageID)
	if err != nil || drv == nil {
		return ruleLater(rules.CodeUnavailable)
	}
	_, moves := drv.(storage.Mover)
	_, copies := drv.(storage.Copier)
	if !moves && !copies {
		return ruleNo(rules.CodeNoTrash)
	}
	return nil
}

// ruleRefusalOf reads a door's no.
func ruleRefusalOf(ans doorAnswer) *rules.Refusal {
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(ans.body, &body)
	quota := strings.Contains(strings.ToLower(body.Code+" "+body.Error), "quota")
	switch {
	case ans.status == http.StatusLocked:
		return ruleLater(rules.CodeLocked)
	case quota || ans.status == http.StatusRequestEntityTooLarge || ans.status == http.StatusInsufficientStorage:
		return ruleNo(rules.CodeQuota)
	case body.Code == "READ_ONLY":
		return ruleNo(rules.CodeReadOnly)
	case body.Code == codeE2EBoundary:
		return ruleNo(rules.CodeEncrypted)
	case ans.status == http.StatusForbidden || ans.status == http.StatusNotFound || ans.status == http.StatusUnauthorized:
		return ruleNo(rules.CodeNoAccess)
	case ans.status >= 500 || ans.status == http.StatusTooManyRequests || ans.status == http.StatusConflict:
		return ruleLater(rules.CodeUnavailable)
	}
	return ruleNo(rules.CodeOpFailed)
}

func askingOf(ctx context.Context, resolve func(int64) (storage.Driver, error), storageID int64) askMarker {
	ask := askStorages(ctx, resolve)
	if ask == nil {
		return nil
	}
	return func(rel string) (bool, error) { return ask(storageID, rel) }
}
