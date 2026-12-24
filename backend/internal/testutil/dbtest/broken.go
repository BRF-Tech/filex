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
// storages and grants, as a database does that is restarting or locked.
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
