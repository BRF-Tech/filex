package dbtest

import (
	"context"
	"errors"
	"sync"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
)

// ErrNoAnswer is what a BrokenStore says instead of an answer. Its words must
// reach no client.
var ErrNoAnswer = errors.New("database is locked (dbtest)")

// BrokenStore is a store that does not answer some of the questions about
// storages, grants and credentials, as a database does that is restarting or locked.
type BrokenStore struct {
	db.Store

	mu    sync.Mutex
	asked map[string]int
	fails func(method string, n int) bool
}

// Break makes the store answer ErrNoAnswer wherever fails says so; n counts
// the questions of that method from here on, from 1. nil repairs it.
func (s *BrokenStore) Break(fails func(method string, n int) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked, s.fails = map[string]int{}, fails
}

// BreakAll breaks the named methods for good.
func (s *BrokenStore) BreakAll(methods ...string) {
	s.Break(func(m string, _ int) bool {
		for _, x := range methods {
			if x == m {
				return true
			}
		}
		return false
	})
}

// Asked is how often a method was asked since Break.
func (s *BrokenStore) Asked(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked[method]
}

func (s *BrokenStore) ask(method string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.asked == nil {
		s.asked = map[string]int{}
	}
	s.asked[method]++
	if s.fails != nil && s.fails(method, s.asked[method]) {
		return ErrNoAnswer
	}
	return nil
}

func (s *BrokenStore) GetStorage(ctx context.Context, id int64) (*model.Storage, error) {
	if err := s.ask("GetStorage"); err != nil {
		return nil, err
	}
	return s.Store.GetStorage(ctx, id)
}

func (s *BrokenStore) GetStorageByName(ctx context.Context, name string) (*model.Storage, error) {
	if err := s.ask("GetStorageByName"); err != nil {
		return nil, err
	}
	return s.Store.GetStorageByName(ctx, name)
}

func (s *BrokenStore) ListEnabledStorages(ctx context.Context) ([]*model.Storage, error) {
	if err := s.ask("ListEnabledStorages"); err != nil {
		return nil, err
	}
	return s.Store.ListEnabledStorages(ctx)
}

func (s *BrokenStore) ListFileGrantsByStorageUser(ctx context.Context, storageID, userID int64) ([]*model.FileGrant, error) {
	if err := s.ask("ListFileGrantsByStorageUser"); err != nil {
		return nil, err
	}
	return s.Store.ListFileGrantsByStorageUser(ctx, storageID, userID)
}

func (s *BrokenStore) GetUser(ctx context.Context, id int64) (*model.User, error) {
	if err := s.ask("GetUser"); err != nil {
		return nil, err
	}
	return s.Store.GetUser(ctx, id)
}

func (s *BrokenStore) GetUserByEmail(ctx context.Context, email string) (*model.User, error) {
	if err := s.ask("GetUserByEmail"); err != nil {
		return nil, err
	}
	return s.Store.GetUserByEmail(ctx, email)
}

func (s *BrokenStore) GetUserByUsername(ctx context.Context, name string) (*model.User, error) {
	if err := s.ask("GetUserByUsername"); err != nil {
		return nil, err
	}
	return s.Store.GetUserByUsername(ctx, name)
}

func (s *BrokenStore) GetAPITokenByHash(ctx context.Context, hash string) (*model.APIToken, error) {
	if err := s.ask("GetAPITokenByHash"); err != nil {
		return nil, err
	}
	return s.Store.GetAPITokenByHash(ctx, hash)
}

func (s *BrokenStore) GetSSHPublicKey(ctx context.Context, fingerprint string) (*model.SSHPublicKey, error) {
	if err := s.ask("GetSSHPublicKey"); err != nil {
		return nil, err
	}
	return s.Store.GetSSHPublicKey(ctx, fingerprint)
}

func (s *BrokenStore) GetS3AccessKey(ctx context.Context, id string) (*model.S3AccessKey, error) {
	if err := s.ask("GetS3AccessKey"); err != nil {
		return nil, err
	}
	return s.Store.GetS3AccessKey(ctx, id)
}

func (s *BrokenStore) GetNFSExport(ctx context.Context, hash string) (*model.NFSExport, error) {
	if err := s.ask("GetNFSExport"); err != nil {
		return nil, err
	}
	return s.Store.GetNFSExport(ctx, hash)
}

func (s *BrokenStore) GetUserPermissionOverrides(ctx context.Context, userID int64) (map[string]string, error) {
	if err := s.ask("GetUserPermissionOverrides"); err != nil {
		return nil, err
	}
	return s.Store.GetUserPermissionOverrides(ctx, userID)
}

func (s *BrokenStore) GetProvider(ctx context.Context, id int64) (*model.Provider, error) {
	if err := s.ask("GetProvider"); err != nil {
		return nil, err
	}
	return s.Store.GetProvider(ctx, id)
}
