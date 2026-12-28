package handlers_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/realtime"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// readCounter counts the reads a round makes, and can be told to fail them.
type readCounter struct {
	db.Store
	reads atomic.Int64
	fail  atomic.Bool
}

func (s *readCounter) count() error {
	s.reads.Add(1)
	if s.fail.Load() {
		return context.DeadlineExceeded
	}
	return nil
}

func (s *readCounter) GetUser(ctx context.Context, id int64) (*model.User, error) {
	if err := s.count(); err != nil {
		return nil, err
	}
	return s.Store.GetUser(ctx, id)
}

func (s *readCounter) GetProvider(ctx context.Context, id int64) (*model.Provider, error) {
	if err := s.count(); err != nil {
		return nil, err
	}
	return s.Store.GetProvider(ctx, id)
}

func (s *readCounter) ListEnabledStorages(ctx context.Context) ([]*model.Storage, error) {
	if err := s.count(); err != nil {
		return nil, err
	}
	return s.Store.ListEnabledStorages(ctx)
}

func (s *readCounter) ListFileGrantsByStorageUser(ctx context.Context, storageID, userID int64) ([]*model.FileGrant, error) {
	if err := s.count(); err != nil {
		return nil, err
	}
	return s.Store.ListFileGrantsByStorageUser(ctx, storageID, userID)
}

// Another tab, another folder and another watch of the same account cost the
// database nothing: a round reads per account, not per socket.
func TestWSMembers_ARoundReadsPerAccountNotPerTab(t *testing.T) {
	_, plain := testutil.NewTestDB(t)
	ctx := context.Background()
	st, err := plain.CreateStorage(ctx, &model.Storage{Name: "main", Driver: "local", MountPath: "/m", Enabled: true, RBACEnabled: true, ConfigJSON: []byte(`{"root":"/tmp/x"}`)})
	require.NoError(t, err)
	store := &readCounter{Store: plain}
	hub := realtime.NewHub()
	ws := handlers.NewWS(store, acl.New(store), hub, nil, "")

	const accounts = 50
	tab := func(user int64, n int) *realtime.Client {
		c := realtime.NewClient(user, "x", 64)
		hub.Connect(c)
		hub.Subscribe(c, st.ID, fmt.Sprintf("p/%d", n), fmt.Sprintf("main://p/%d", n))
		roots := make([]realtime.WatchRoot, 0, 5)
		for w := range 5 {
			dir := fmt.Sprintf("p/w%d", w)
			roots = append(roots, realtime.WatchRoot{StorageID: st.ID, Dir: dir, Display: "main://" + dir})
		}
		hub.Watch(c, roots)
		return c
	}
	users := make([]int64, accounts)
	for i := range users {
		u, err := plain.CreateUser(ctx, fmt.Sprintf("u%d@test.local", i), "x", model.RoleUser, "en", "UTC")
		require.NoError(t, err)
		users[i] = u.ID
		_, err = plain.CreateFileGrant(ctx, &model.FileGrant{StorageID: st.ID, PathPrefix: "p", IsDir: true, UserID: u.ID, Level: model.GrantViewer})
		require.NoError(t, err)
		tab(u.ID, 0)
	}
	round := func() (int64, time.Duration) {
		store.reads.Store(0)
		began := time.Now()
		ws.RecheckMembers()
		return store.reads.Load(), time.Since(began)
	}
	one, tookOne := round()
	require.Positive(t, one)
	var last *realtime.Client
	for _, u := range users {
		for n := 1; n < 20; n++ {
			last = tab(u, n)
		}
	}
	twenty, tookTwenty := round()
	t.Logf("%d accounts: 1 tab each %d reads in %s; 20 tabs each (1000 sockets, 6000 folders) %d reads in %s", accounts, one, tookOne, twenty, tookTwenty)
	require.Equal(t, one, twenty)
	require.LessOrEqual(t, one, int64(accounts*4))

	// A database that does not answer is no verdict: nobody is silenced.
	store.fail.Store(true)
	round()
	for _, m := range hub.Members(false) {
		for _, ms := range m.Memberships {
			require.Empty(t, ms.Refused)
		}
	}
	require.NotNil(t, last)

	// And one that does is.
	store.fail.Store(false)
	grants, err := plain.ListFileGrantsByStorageUser(ctx, st.ID, users[0])
	require.NoError(t, err)
	require.NoError(t, plain.DeleteFileGrant(ctx, grants[0].ID))
	round()
	for _, m := range hub.Members(false) {
		for _, ms := range m.Memberships {
			require.Equal(t, m.Client.UserID == users[0], ms.Refused == "forbidden")
		}
	}
}
