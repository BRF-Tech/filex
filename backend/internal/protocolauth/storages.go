package protocolauth

import (
	"context"
	"database/sql"
	"errors"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/storageref"
	"github.com/brf-tech/filex/backend/internal/tenant"
)

// The two questions every protocol asks about storages: which one is this,
// and which ones are there. WebDAV, SFTP, FTPS, NFS and S3 ask them here.
//
// Both have three answers and not two. "None" is known: no such storage, one
// that is switched off, another tenant's, one the credential does not reach,
// one no grant of the caller's is on - all the same to the caller, or the
// answer would tell strangers which storages there are. An error is a question
// the catalogue did not answer, and a client told "none" for it takes every
// file below for deleted: a one-way sync deletes its own copies.

// SetOf answers what the caller may do on a storage, for a door that keeps
// the sets of its session itself. nil asks Principal.ACL.
type SetOf func(*model.Storage) (*acl.Set, error)

// FindStorage is the storage ref names and what the caller may do on it. nil
// without an error: none for this caller.
//
// ⚠ An error tells too. With the grants unreadable only a storage that exists
// had grants to ask for, so it alone would fail, and "none" would say that
// there is nothing. So whoever is told "none" had their grants asked for as
// well, past every cache, and gets the same error.
func (p *Principal) FindStorage(ctx context.Context, store storageref.Store, ref string, setOf SetOf) (*model.Storage, *acl.Set, error) {
	st, err := storageref.Resolve(ctx, store, ref)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	if err != nil || st == nil || !st.Enabled || !p.mayReach(ctx, st) {
		return nil, nil, p.grantsAnswer(ctx)
	}
	set, err := p.setOf(ctx, st, setOf)
	if err != nil {
		return nil, nil, err
	}
	if !set.StorageVisible() {
		return nil, nil, p.grantsAnswer(ctx)
	}
	return st, set, nil
}

// StorageLister is the slice of the catalogue VisibleStorages needs.
type StorageLister interface {
	ListEnabledStorages(ctx context.Context) ([]*model.Storage, error)
}

// VisibleStorages is every storage the caller sees, in the admin's order. One
// whose grants cannot be read fails the list: left out, it would look removed.
func (p *Principal) VisibleStorages(ctx context.Context, store StorageLister, setOf SetOf) ([]*model.Storage, error) {
	all, err := store.ListEnabledStorages(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*model.Storage, 0, len(all))
	for _, st := range all {
		if !p.mayReach(ctx, st) {
			continue
		}
		set, err := p.setOf(ctx, st, setOf)
		if err != nil {
			return nil, err
		}
		if set.StorageVisible() {
			out = append(out, st)
		}
	}
	return out, nil
}

// mayReach is the tenant's boundary and the credential's. ⚠ The store's
// by-name lookup is not confined to a tenant (its lists are), and a door may
// be handed a raw store, so the tenant is asked here in both cases. A
// credential confined to a folder (a `root:` token) reaches its own storage
// and no other; inside it the set is bounded to the folder.
func (p *Principal) mayReach(ctx context.Context, st *model.Storage) bool {
	scope, _ := tenant.FromContext(ctx)
	return scope.CanAccessStorage(st.ID) && p.ReachesStorage(st.Name)
}

func (p *Principal) setOf(ctx context.Context, st *model.Storage, setOf SetOf) (*acl.Set, error) {
	if setOf != nil {
		return setOf(st)
	}
	return p.ACL(ctx, st)
}

// grantsAnswer asks for the caller's grants and says only whether they could
// be read.
func (p *Principal) grantsAnswer(ctx context.Context) error {
	if p == nil || p.acl == nil {
		return ErrUnauthorized
	}
	_, err := p.acl.LoadSet(ctx, p.User, &model.Storage{RBACEnabled: true})
	return err
}
