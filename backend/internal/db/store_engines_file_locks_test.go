package db_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/filelock"
	"github.com/brf-tech/filex/backend/internal/model"
)

// TestFileLocksOnEveryEngine walks file_locks (migration 00155) through the
// service that uses it, on every engine and on the table without a database:
// they are one behaviour.
func TestFileLocksOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			walkFileLocks(t, filelock.New(drv.NewStore(sqlDB)))
		})
	}
	t.Run("memory", func(t *testing.T) { walkFileLocks(t, filelock.NewMemory()) })
}

// TestFileLockHandedOverOnEveryEngine: the lock of an editing session goes to
// another of its writers, and to its file's new name, with nobody in between.
func TestFileLockHandedOverOnEveryEngine(t *testing.T) {
	walk := func(t *testing.T, s *filelock.Service) {
		ctx := context.Background()
		now := time.UnixMilli(1_791_000_000_123)
		want := func(rel, name, client string) filelock.Want {
			return filelock.Want{Place: filelock.At(3, rel), For: filelock.Lease, Holder: filelock.Holder{UserID: 7, Name: name, Client: client}}
		}
		_, l, err := s.Take(ctx, now, want("a.md", "Alice", filelock.ClientCoEdit))
		require.NoError(t, err)
		l, err = s.On(ctx, now, l2place(l))
		require.NoError(t, err)
		_, err = s.Hand(ctx, now, l, want("a.md", "Bob", filelock.ClientCoEdit))
		require.NoError(t, err)
		l, err = s.On(ctx, now, filelock.At(3, "a.md"))
		require.NoError(t, err)
		require.Equal(t, "Bob", l.HolderName)
		_, _, err = s.Take(ctx, now, want("b.md", "Word", filelock.ClientMount))
		require.NoError(t, err)
		_, err = s.Hand(ctx, now, l, want("b.md", "Bob", filelock.ClientCoEdit))
		require.ErrorIs(t, err, filelock.ErrLocked, "another program's lock at the new name stays")
		l, err = s.On(ctx, now, filelock.At(3, "a.md"))
		require.NoError(t, err)
		require.Nil(t, l, "and the old name is free either way")
	}
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			walk(t, filelock.New(drv.NewStore(sqlDB)))
		})
	}
	t.Run("memory", func(t *testing.T) { walk(t, filelock.NewMemory()) })
}

func l2place(l *model.FileLock) filelock.Place { return filelock.At(l.StorageID, l.Rel) }

func walkFileLocks(t *testing.T, s *filelock.Service) {
	ctx := context.Background()
	now := time.UnixMilli(1_791_000_000_123)
	ayse := filelock.Holder{UserID: 7, Name: "Ayşe Çelik", Client: filelock.ClientMount, Label: "OFİS-PC", Device: strings.Repeat("a1", 32)}
	want := func(storage int64, rel string, infinite bool) filelock.Want {
		return filelock.Want{Place: filelock.At(storage, rel), Infinite: infinite, Holder: ayse, For: filelock.Lease}
	}
	inTheWay := func(w filelock.Want) *model.FileLock {
		t.Helper()
		_, _, err := s.Take(ctx, now, w)
		var locked *filelock.LockedError
		require.ErrorAs(t, err, &locked)
		return locked.Lock
	}

	const doc = "Bütçe/2026/yeni belge ğüş 새 문서.hwp"
	w := want(3, doc, false)
	w.OwnerXML = "<D:href>ayşe</D:href>"
	token, taken, err := s.Take(ctx, now, w)
	require.NoError(t, err)

	got, err := s.On(ctx, now, filelock.At(3, "/"+doc+"/"))
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NotZero(t, got.ID)
	taken.ID, taken.Rev = got.ID, got.Rev
	require.Equal(t, taken, got, "every column comes back exactly as it went in")
	require.Equal(t, now.Add(filelock.Lease).UnixMilli(), got.LeaseMs)

	// Whose it is, for the next one - who may be the same person.
	require.Equal(t, got, inTheWay(w))
	require.Equal(t, got, inTheWay(want(3, "Bütçe", true)), "a folder's lock over a locked file")
	// Not in the way: another storage, another case, a neighbour, the folder.
	for _, free := range []filelock.Want{want(4, doc, false), want(3, strings.ToUpper(doc), false), want(3, doc+"x", false), want(3, "Bütçe", false)} {
		tok, _, err := s.Take(ctx, now, free)
		require.NoError(t, err, free.Rel)
		l, err := s.ByToken(ctx, now, free.Storage, tok)
		require.NoError(t, err)
		require.NoError(t, s.Release(ctx, l))
	}

	// The token names its lock, in its storage.
	l, err := s.ByToken(ctx, now, 3, token)
	require.NoError(t, err)
	require.Equal(t, got, l)
	for _, no := range []struct {
		storage int64
		token   string
	}{{4, token}, {3, token + "0"}, {3, ""}} {
		l, err := s.ByToken(ctx, now, no.storage, no.token)
		require.NoError(t, err)
		require.Nil(t, l)
	}
	mine, err := s.Mine(ctx, 8, token)
	require.NoError(t, err)
	require.Nil(t, mine, "a token is its holder's alone")

	// Renewing twice in one millisecond is renewing twice.
	for range 2 {
		ok, err := s.Renew(ctx, now, got, filelock.Lease)
		require.NoError(t, err)
		require.True(t, ok)
	}
	later := now.Add(2 * time.Minute)
	ok, err := s.Renew(ctx, later, got, filelock.Lease)
	require.NoError(t, err)
	require.True(t, ok)
	now = later

	// A folder's lock covers what is below it, and the storage's all of it.
	_, folder, err := s.Take(ctx, now, want(3, "Arşiv", true))
	require.NoError(t, err)
	require.Equal(t, folder.TokenHash, inTheWay(want(3, "Arşiv/a/b.txt", false)).TokenHash)
	many, err := s.OnMany(ctx, now, 3, []string{doc, "Arşiv", "Arşiv/a/b.txt", "Arşiv2/b.txt", "serbest.txt"})
	require.NoError(t, err)
	require.Len(t, many, 3)
	require.Equal(t, got.ID, many[doc].ID)
	require.Equal(t, many["Arşiv"].ID, many["Arşiv/a/b.txt"].ID)
	under, err := s.Under(ctx, now, filelock.At(3, "Bütçe"))
	require.NoError(t, err)
	require.Len(t, under, 1)
	under, err = s.Under(ctx, now, filelock.At(3, ""))
	require.NoError(t, err)
	require.Len(t, under, 2)
	require.NotNil(t, inTheWay(want(3, "", true)))

	// More paths than one query asks about.
	var lots []string
	for i := range 1000 {
		lots = append(lots, fmt.Sprintf("liste/%d.txt", i))
	}
	many, err = s.OnMany(ctx, now, 3, append(lots, doc))
	require.NoError(t, err)
	require.Len(t, many, 1)

	// Broken: over at once, and its holder is told by whom.
	ok, err = s.End(ctx, now, got, filelock.ReasonBroken, "Gülşen İnce")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = s.End(ctx, now, got, filelock.ReasonBroken, "somebody else")
	require.NoError(t, err)
	require.False(t, ok, "a lock ends once")
	ok, err = s.Renew(ctx, now, got, filelock.Lease)
	require.NoError(t, err)
	require.False(t, ok, "a broken lock was renewed")
	mine, err = s.Mine(ctx, 7, token)
	require.NoError(t, err)
	reason, by, err := s.Lost(ctx, now, mine)
	require.NoError(t, err)
	require.Equal(t, []string{filelock.ReasonBroken, "Gülşen İnce"}, []string{reason, by})

	// Run out: free, and its holder is told who has the file now.
	tok2, _, err := s.Take(ctx, now, want(3, doc, false))
	require.NoError(t, err)
	now = now.Add(filelock.Lease)
	mine, err = s.Mine(ctx, 7, tok2)
	require.NoError(t, err)
	require.False(t, filelock.Live(mine, now))
	ok, err = s.Renew(ctx, now, mine, filelock.Lease)
	require.NoError(t, err)
	require.False(t, ok, "a lock that ran out was renewed")
	reason, _, err = s.Lost(ctx, now, mine)
	require.NoError(t, err)
	require.Equal(t, filelock.ReasonExpired, reason)
	other := want(3, doc, false)
	other.Holder = filelock.Holder{UserID: 8, Name: "Bora", Client: filelock.ClientWebDAV}
	other.For = -1
	_, l, err = s.Take(ctx, now, other)
	require.NoError(t, err)
	require.Equal(t, now.Add(filelock.MaxLease).UnixMilli(), l.LeaseMs, "a lock without an end gets one")
	reason, by, err = s.Lost(ctx, now, mine)
	require.NoError(t, err)
	require.Equal(t, []string{filelock.ReasonTaken, "Bora"}, []string{reason, by})

	// A day later the old rows go, with the next lock taken.
	now = now.Add(25 * time.Hour)
	_, _, err = s.Take(ctx, now, want(5, "yarın.txt", false))
	require.NoError(t, err)
	mine, err = s.Mine(ctx, 7, tok2)
	require.NoError(t, err)
	require.Nil(t, mine, "a lock that ended yesterday is still kept")

	// One account's locks are counted, over every storage, and only its live ones.
	s.MaxPerUser = 3
	for i := range 2 {
		_, _, err = s.Take(ctx, now, want(int64(6+i), "a.txt", false))
		require.NoError(t, err)
	}
	_, _, err = s.Take(ctx, now, want(8, "a.txt", false))
	require.ErrorIs(t, err, filelock.ErrLimit)
	_, _, err = s.Take(ctx, now, other)
	require.NoError(t, err, "somebody else's count is not mine")
	now = now.Add(filelock.Lease)
	_, _, err = s.Take(ctx, now, want(8, "a.txt", false))
	require.NoError(t, err)

	_, _, err = s.Take(ctx, now, want(8, strings.Repeat("ü", 2049), false))
	require.ErrorIs(t, err, filelock.ErrPathTooLong)
}

// Many at once for one file and for the folders it is in: one of them gets it.
func TestOnlyOneTakesAFileLock(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			for round := range 5 {
				var won atomic.Int32
				var wg sync.WaitGroup
				fail := make(chan error, 12)
				for i := range 12 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						// Its own service each, as in processes of their own.
						s := filelock.New(store)
						w := filelock.Want{Place: filelock.At(int64(round+1), "a/b/c.docx"), For: filelock.Lease, Holder: filelock.Holder{UserID: int64(i + 1)}}
						if i%3 == 0 {
							w.Place, w.Infinite = filelock.At(int64(round+1), []string{"", "a", "a/b", "a/b/c.docx"}[i/3]), true
						}
						switch _, _, err := s.Take(ctx, time.Now(), w); {
						case err == nil:
							won.Add(1)
						default:
							if err.Error() != filelock.ErrLocked.Error() {
								fail <- err
							}
						}
					}()
				}
				wg.Wait()
				close(fail)
				for err := range fail {
					require.NoError(t, err)
				}
				require.Equal(t, int32(1), won.Load(), "round %d", round)
			}
		})
	}
}

// The first start over the lock file of an older filex: what was live there is
// live here, by the same token, and once.
func TestAnOldLockFileIsCarriedOver(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			ctx := context.Background()
			var store db.Store = drv.NewStore(sqlDB)
			s := filelock.New(store)
			now := time.Now()
			file := filepath.Join(t.TempDir(), "dav-locks.json")
			at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339Nano) }
			write(t, file, `[
			 {"token":"opaquelocktoken:open","root":"/depo/açık.docx","duration_ns":600000000000,"owner_xml":"<owner>a</owner>","zero_depth":true,"expiry":"`+at(5*time.Minute)+`"},
			 {"token":"opaquelocktoken:over","root":"/depo/over.docx","duration_ns":600000000000,"owner_xml":"","zero_depth":true,"expiry":"`+at(-time.Minute)+`"},
			 {"token":"opaquelocktoken:endless","root":"/depo/klasör","duration_ns":-1,"owner_xml":"<owner>b</owner>","zero_depth":false,"expiry":"0001-01-01T00:00:00Z"},
			 {"token":"opaquelocktoken:upload","root":"/depo/upload.bin","duration_ns":-1,"owner_xml":"","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"},
			 {"token":"opaquelocktoken:gone","root":"/silinmiş/x.txt","duration_ns":-1,"owner_xml":"c","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"}]`)
			named := func(_ context.Context, name string) ([]int64, error) {
				if name == "depo" {
					return []int64{3, 9}, nil
				}
				return nil, nil
			}

			// The database does not answer about storages yet: nothing is
			// marked as read, and the next start tries again.
			s.ImportFile(ctx, now, file, func(context.Context, string) ([]int64, error) { return nil, fmt.Errorf("not yet") })
			on := func(storage int64, rel string) *model.FileLock {
				t.Helper()
				l, err := s.On(ctx, now, filelock.At(storage, rel))
				require.NoError(t, err)
				return l
			}
			require.Nil(t, on(3, "açık.docx"))

			s.ImportFile(ctx, now, file, named)
			for _, storage := range []int64{3, 9} {
				open := on(storage, "açık.docx")
				require.NotNil(t, open)
				require.InDelta(t, now.Add(5*time.Minute).UnixMilli(), open.LeaseMs, 2)
				require.Zero(t, open.HolderUserID)
				endless := on(storage, "klasör/içinde.txt")
				require.NotNil(t, endless)
				require.Equal(t, now.Add(filelock.MaxLease).UnixMilli(), endless.LeaseMs)
				require.Nil(t, on(storage, "over.docx"))
				require.Nil(t, on(storage, "upload.bin"))
			}
			l, err := s.ByToken(ctx, now, 3, "opaquelocktoken:open")
			require.NoError(t, err)
			require.NotNil(t, l, "the client's token does not name its lock any more")

			// Released, it stays released over the next start...
			require.NoError(t, s.Release(ctx, l))
			s.ImportFile(ctx, now, file, named)
			require.Nil(t, on(3, "açık.docx"))
			require.FileExists(t, file)
			// ...and what an older filex wrote in between is read.
			write(t, file, `[{"token":"opaquelocktoken:new","root":"/depo/ara.docx","duration_ns":-1,"owner_xml":"d","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"}]`)
			s.ImportFile(ctx, now, file, named)
			require.NotNil(t, on(3, "ara.docx"))

			// A file that is no lock file costs its locks and nothing else.
			write(t, file, "{not json at all")
			s.ImportFile(ctx, now, file, named)
			s.ImportFile(ctx, now, file+".none", named)
		})
	}
}

func write(t *testing.T, file, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
}

// everyLockTable runs fn over the table of every engine and the one without a
// database.
func everyLockTable(t *testing.T, fn func(t *testing.T, store db.FileLockStore)) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			fn(t, drv.NewStore(sqlDB))
		})
	}
	t.Run("memory", func(t *testing.T) { fn(t, filelock.NewMemory().Store()) })
}

// A renewal that waited while its lock was ended, or ran out and was taken by
// somebody else, brings nothing back: its `now` is from before that.
func TestARenewalThatCameTooLateBringsNoFileLockBack(t *testing.T) {
	everyLockTable(t, func(t *testing.T, store db.FileLockStore) {
		s := filelock.New(store)
		ctx := context.Background()
		start := time.UnixMilli(1_791_000_000_000)
		take := func(now time.Time, storage int64, rel string, infinite bool, user int64) (string, *model.FileLock) {
			t.Helper()
			token, _, err := s.Take(ctx, now, filelock.Want{Place: filelock.At(storage, rel), Infinite: infinite, For: filelock.Lease, Holder: filelock.Holder{UserID: user, Name: fmt.Sprint("user ", user)}})
			require.NoError(t, err)
			l, err := s.Mine(ctx, user, token)
			require.NoError(t, err)
			return token, l
		}

		// Ended.
		token, l := take(start, 1, "a.docx", false, 7)
		late := start.Add(time.Minute)
		ok, err := s.End(ctx, late.Add(time.Second), l, filelock.ReasonBroken, "Gülşen")
		require.NoError(t, err)
		require.True(t, ok)
		ok, err = s.Renew(ctx, late, l, filelock.Lease)
		require.NoError(t, err)
		require.False(t, ok, "a renewal brought back a lock that was removed")
		on, err := s.On(ctx, late, filelock.At(1, "a.docx"))
		require.NoError(t, err)
		require.Nil(t, on)
		mine, err := s.Mine(ctx, 7, token)
		require.NoError(t, err)
		reason, by, err := s.Lost(ctx, late, mine)
		require.NoError(t, err)
		require.Equal(t, []string{filelock.ReasonBroken, "Gülşen"}, []string{reason, by})
		take(late, 1, "a.docx", false, 8)

		// Run out and taken: on the file itself, by a folder's lock above it,
		// and a folder's by one below it.
		for i, c := range []struct {
			held, took       string
			heldAll, tookAll bool
		}{{"b.docx", "b.docx", false, false}, {"x/b.docx", "x", false, true}, {"y", "y/z/b.docx", true, false}} {
			storage := int64(10 + i)
			_, l := take(start, storage, c.held, c.heldAll, 7)
			over := start.Add(filelock.Lease)
			_, next := take(over, storage, c.took, c.tookAll, 8)
			ok, err := s.Renew(ctx, over.Add(-time.Millisecond), l, filelock.Lease)
			require.NoError(t, err)
			require.False(t, ok, "%s was renewed under somebody else's lock on %s", c.held, c.took)
			on, err := s.On(ctx, over, filelock.At(storage, c.took))
			require.NoError(t, err)
			require.Equal(t, next.ID, on.ID)
		}
	})
}

// The same with both at once, on every engine: whatever the order, a lock
// somebody removed is not there afterwards, and one file has one lock.
func TestFileLockRenewalsRacingItsEnd(t *testing.T) {
	everyLockTable(t, func(t *testing.T, store db.FileLockStore) {
		s := filelock.New(store)
		ctx := context.Background()
		for round := range 15 {
			at := filelock.At(int64(round+1), "a/b.docx")
			start := time.Now()
			token, _, err := s.Take(ctx, start, filelock.Want{Place: at, For: filelock.Lease, Holder: filelock.Holder{UserID: 7}})
			require.NoError(t, err)
			l, err := s.Mine(ctx, 7, token)
			require.NoError(t, err)

			// Even rounds: removed. Odd: run out and taken by somebody else.
			// Renewals from just before that are on their way.
			remove := round%2 == 0
			now := start
			if !remove {
				now = start.Add(filelock.Lease)
			}
			var over atomic.Bool
			errs := make(chan error, 5)
			go func() {
				var err error
				if remove {
					var ok bool
					ok, err = s.End(ctx, now, l, filelock.ReasonBroken, "x")
					over.Store(ok)
				} else {
					_, _, err = s.Take(ctx, now, filelock.Want{Place: at, For: filelock.Lease, Holder: filelock.Holder{UserID: 8}})
					over.Store(err == nil)
					if errors.Is(err, filelock.ErrLocked) {
						err = nil
					}
				}
				errs <- err
			}()
			for range 4 {
				go func() {
					c := *l
					_, err := s.Renew(ctx, now.Add(-time.Millisecond), &c, filelock.Lease)
					errs <- err
				}()
			}
			for range 5 {
				require.NoError(t, <-errs)
			}
			live, err := store.FileLocksIn(ctx, at.Storage, now.UnixMilli())
			require.NoError(t, err)
			if remove {
				require.True(t, over.Load())
				require.Empty(t, live, "a removed lock came back")
				continue
			}
			require.Len(t, live, 1, "one file has one lock")
			holder := int64(7) // a renewal was first, and the other was refused
			if over.Load() {
				holder = 8
			}
			require.Equal(t, holder, live[0].HolderUserID)
		}
	})
}

// A start that could carry over only some of the old locks: the next one
// brings back none that was let go of in the meantime.
func TestALockLetGoOfDoesNotComeBackWithTheOldLockFile(t *testing.T) {
	everyLockTable(t, func(t *testing.T, store db.FileLockStore) {
		s := filelock.New(store)
		ctx, now := context.Background(), time.Now()
		file := filepath.Join(t.TempDir(), "dav-locks.json")
		write(t, file, `[
		 {"token":"opaquelocktoken:a","root":"/depo/a.docx","duration_ns":-1,"owner_xml":"a","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"},
		 {"token":"opaquelocktoken:b","root":"/geç/b.docx","duration_ns":-1,"owner_xml":"b","zero_depth":true,"expiry":"0001-01-01T00:00:00Z"}]`)
		answers := false
		named := func(_ context.Context, name string) ([]int64, error) {
			if name == "depo" {
				return []int64{1}, nil
			}
			if !answers {
				return nil, fmt.Errorf("not yet")
			}
			return []int64{2}, nil
		}
		s.ImportFile(ctx, now, file, named)
		l, err := s.ByToken(ctx, now, 1, "opaquelocktoken:a")
		require.NoError(t, err)
		require.NotNil(t, l)
		require.NoError(t, s.Release(ctx, l))

		answers = true
		s.ImportFile(ctx, now, file, named)
		l, err = s.ByToken(ctx, now, 1, "opaquelocktoken:a")
		require.NoError(t, err)
		require.Nil(t, l, "a lock its holder let go of came back")
		l, err = s.ByToken(ctx, now, 2, "opaquelocktoken:b")
		require.NoError(t, err)
		require.NotNil(t, l, "the lock that waited was not carried over")
	})
}

// Many locks renewed at once: each is judged for itself, and all of one
// storage cost one transaction.
func TestFileLockRenewalsOfManyAtOnce(t *testing.T) {
	type counter func(storage int64) int64
	walk := func(t *testing.T, store db.FileLockStore, writes counter) {
		s := filelock.New(store)
		s.MaxPerUser = 0
		ctx := context.Background()
		start := time.UnixMilli(1_791_000_000_000)
		take := func(now time.Time, storage int64, rel string, infinite bool) *model.FileLock {
			t.Helper()
			token, _, err := s.Take(ctx, now, filelock.Want{Place: filelock.At(storage, rel), Infinite: infinite, For: filelock.Lease, Holder: filelock.Holder{UserID: 7}})
			require.NoError(t, err)
			l, err := s.Mine(ctx, 7, token)
			require.NoError(t, err)
			return l
		}
		var good []*model.FileLock
		for i := range 30 {
			good = append(good, take(start, int64(1+i%2), fmt.Sprintf("a/%d.docx", i), false))
		}
		ended := take(start, 1, "ended.docx", false)
		_, err := s.End(ctx, start, ended, filelock.ReasonBroken, "x")
		require.NoError(t, err)
		gone := take(start, 1, "gone.docx", false)
		require.NoError(t, s.Release(ctx, gone))
		lost := take(start, 1, "x/lost.docx", false)
		over := start.Add(filelock.Lease)
		take(over, 1, "x", true)

		before := []int64{writes(1), writes(2)}
		now := over.Add(-time.Millisecond)
		all := append([]*model.FileLock{ended, gone, lost, good[0]}, good...)
		renewed, err := s.RenewMany(ctx, now, all, filelock.Lease)
		require.NoError(t, err)
		require.Len(t, renewed, len(good))
		for _, l := range good {
			require.True(t, renewed[l.ID])
			require.Equal(t, now.Add(filelock.Lease).UnixMilli(), l.LeaseMs)
			on, err := s.On(ctx, over, filelock.At(l.StorageID, l.Rel))
			require.NoError(t, err)
			require.Equal(t, l.LeaseMs, on.LeaseMs)
		}
		if before[0] >= 0 {
			require.Equal(t, []int64{before[0] + 1, before[1] + 1}, []int64{writes(1), writes(2)}, "transactions")
		}

		// More than one query takes.
		var many []*model.FileLock
		for i := range 450 {
			many = append(many, take(start, 3, fmt.Sprintf("%d.docx", i), false))
		}
		renewed, err = s.RenewMany(ctx, start.Add(time.Minute), many, filelock.Lease)
		require.NoError(t, err)
		require.Len(t, renewed, len(many))

		// Forty clients in one moment: far fewer transactions than that.
		var soon []*model.FileLock
		for i := range 40 {
			soon = append(soon, take(time.Now(), 4, fmt.Sprintf("%d.docx", i), false))
		}
		from := writes(4)
		errs := make(chan error, len(soon))
		for _, l := range soon {
			go func() {
				got, err := s.RenewSoon(ctx, []*model.FileLock{l})
				if err == nil && !got[l.ID] {
					err = fmt.Errorf("%s was not renewed", l.Rel)
				}
				errs <- err
			}()
		}
		for range soon {
			require.NoError(t, <-errs)
		}
		if from >= 0 {
			require.LessOrEqual(t, writes(4)-from, int64(5))
		}
	}
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			walk(t, drv.NewStore(sqlDB), func(storage int64) (n int64) {
				require.NoError(t, sqlDB.QueryRow(fmt.Sprintf(`SELECT rev FROM file_lock_storages WHERE storage_id=%d`, storage)).Scan(&n))
				return n
			})
		})
	}
	t.Run("memory", func(t *testing.T) { walk(t, filelock.NewMemory().Store(), func(int64) int64 { return -1 }) })
}
