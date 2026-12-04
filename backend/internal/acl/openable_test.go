package acl

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/pathkey"
)

// statsStore answers StatsUnder from a table of part figures and GetNodeByPath
// from a table of part dates (a part without one has no row), and counts what
// it was asked: OpenableUnder's only questions to the database.
type statsStore struct {
	db.Store
	figures map[string][2]int64
	dates   map[string]time.Time
	asked   map[string]int
	err     error
	rowErr  error
}

func (s *statsStore) GetNodeByPath(_ context.Context, storageID int64, hash string) (*model.Node, error) {
	if s.rowErr != nil {
		return nil, s.rowErr
	}
	for rel, at := range s.dates {
		if pathkey.Hash(storageID, rel) == hash {
			at := at
			return &model.Node{Path: "/" + rel, BackendMtime: &at, CreatedAt: at.Add(-time.Hour)}, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (s *statsStore) StatsUnder(_ context.Context, _ int64, dir string) (int64, int64, error) {
	s.asked[dir]++
	if s.err != nil {
		return 0, 0, s.err
	}
	f := s.figures[dir]
	return f[0], f[1], nil
}

func newStatsStore() *statsStore {
	return &statsStore{
		figures: map[string][2]int64{
			"projeler/acme":               {2, 1500},
			"projeler/acme/ek":            {1, 300},
			"projeler/gizli/maaşlar.xlsx": {1, 59700},
			"arşiv/2024":                  {4, 9000},
		},
		dates: map[string]time.Time{
			"projeler/acme":                acmeAt,
			"projeler/acme/ek":             acmeAt.Add(24 * time.Hour), // inside acme: acme's own date already holds it
			"/projeler/gizli/maaşlar.xlsx": maaslarAt,
			// arşiv/2024 is not catalogued yet: it has no row to date it by.
		},
		asked: map[string]int{},
	}
}

var (
	acmeAt    = time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	maaslarAt = time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
)

func fileGrant(prefix, level string) *model.FileGrant {
	g := grant(prefix, level)
	g.IsDir = false
	return g
}

// A folder the caller cannot open says what they hold below it, every part
// once; a folder they can open, and every folder for whoever can open the
// root, is not in the answer (its own size is theirs) - GitHub #149.
func TestOpenableUnder(t *testing.T) {
	ctx := context.Background()
	grants := []*model.FileGrant{
		grant("projeler/acme", model.GrantViewer),
		grant("projeler/acme/ek", model.GrantEditor), // inside the one above: counted with it
		fileGrant("projeler/gizli/maaşlar.xlsx", model.GrantViewer),
		grant("arşiv/2024", model.GrantViewer),
	}

	t.Run("a folder on the way to grants", func(t *testing.T) {
		st := newStatsStore()
		r := &Resolver{store: st}
		set := mkSet(model.RoleUser, true, grants...)
		got, err := r.OpenableUnder(ctx, set, []string{"projeler", "/projeler/gizli/", "arşiv", "", "projeler/acme", "projeler/acme/ek", "boş"})
		require.NoError(t, err)
		assert.Equal(t, map[string]Openable{
			"projeler":         {Held: true, Files: 3, Bytes: 1500 + 59700, Newest: maaslarAt.UnixMilli()},
			"/projeler/gizli/": {Held: true, Files: 1, Bytes: 59700, Newest: maaslarAt.UnixMilli()},
			"arşiv":            {Held: true, Files: 4, Bytes: 9000},
			"":                 {Held: true, Files: 7, Bytes: 1500 + 59700 + 9000, Newest: maaslarAt.UnixMilli()},
			"boş":              {},
		}, got, "keyed as asked; the newest of the parts' own dates, none where no part has a row; nothing held where nothing below is the caller's; a folder the caller can open is not in the answer")
		assert.Equal(t, map[string]int{"projeler/acme": 1, "projeler/gizli/maaşlar.xlsx": 1, "arşiv/2024": 1}, st.asked,
			"each part counted once per call however many folders hold it, a part inside another never")

		_, err = r.OpenableUnder(ctx, set, []string{"projeler", ""})
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"projeler/acme": 1, "projeler/gizli/maaşlar.xlsx": 1, "arşiv/2024": 1}, st.asked,
			"and reused, by the next request too, within openableTTL")
	})

	t.Run("whoever can open the root", func(t *testing.T) {
		for name, set := range map[string]*Set{
			"administrator": mkSet(model.RoleAdmin, true),
			"RBAC off":      mkSet(model.RoleUser, false),
			"root grant":    mkSet(model.RoleUser, true, grant("", model.GrantViewer)),
		} {
			st := newStatsStore()
			got, err := (&Resolver{store: st}).OpenableUnder(ctx, set, []string{"projeler", ""})
			require.NoError(t, err, name)
			assert.Nil(t, got, "%s: every folder's own size is theirs", name)
			assert.Empty(t, st.asked, name)
		}
	})

	t.Run("nothing to answer", func(t *testing.T) {
		st := newStatsStore()
		r := &Resolver{store: st}
		var nilSet *Set
		got, err := r.OpenableUnder(ctx, nilSet, []string{"projeler"})
		require.NoError(t, err)
		assert.Nil(t, got, "no ACL wired")
		got, err = r.OpenableUnder(ctx, mkSet(model.RoleUser, true, grants...), nil)
		require.NoError(t, err)
		assert.Nil(t, got)
		assert.Empty(t, st.asked)
	})

	t.Run("a part that cannot be counted", func(t *testing.T) {
		st := newStatsStore()
		st.err = errors.New("database is locked")
		_, err := (&Resolver{store: st}).OpenableUnder(ctx, mkSet(model.RoleUser, true, grants...), []string{"projeler"})
		require.Error(t, err, "an error, never a smaller sum presented as the answer")

		_, err = (&Resolver{}).OpenableUnder(ctx, mkSet(model.RoleUser, true, grants...), []string{"projeler"})
		require.ErrorIs(t, err, errNoStore)

		st = newStatsStore()
		st.rowErr = errors.New("database is locked")
		_, err = (&Resolver{store: st}).OpenableUnder(ctx, mkSet(model.RoleUser, true, grants...), []string{"projeler"})
		require.Error(t, err, "a date that cannot be read is an error too, never a missing date")
	})

	t.Run("a part dated only by when filex first saw it", func(t *testing.T) {
		st := newStatsStore()
		st.dates = nil
		seen := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		r := &Resolver{store: &firstSeenStore{statsStore: st, seen: seen}}
		got, err := r.OpenableUnder(ctx, mkSet(model.RoleUser, true, grant("arşiv/2024", model.GrantViewer)), []string{"arşiv"})
		require.NoError(t, err)
		assert.Equal(t, seen.UnixMilli(), got["arşiv"].Newest, "the listing's own rule: no storage date, the row's first sighting")
	})
}

// firstSeenStore has a row for every part, with no storage date.
type firstSeenStore struct {
	*statsStore
	seen time.Time
}

func (s *firstSeenStore) GetNodeByPath(context.Context, int64, string) (*model.Node, error) {
	return &model.Node{CreatedAt: s.seen}, nil
}
