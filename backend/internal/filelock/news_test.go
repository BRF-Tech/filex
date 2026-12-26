package filelock

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Taken, let go of, ended, run out: each is told once, and a renewal is not.
func TestALockThatChangesIsAnnounced(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	told := make(chan string, 16)
	s.announceEvery(20*time.Millisecond, func(_ int64, rel string, _ bool) { told <- rel })
	next := func(want string) {
		t.Helper()
		select {
		case got := <-told:
			require.Equal(t, want, got)
		case <-time.After(5 * time.Second):
			t.Fatalf("nobody was told about %s", want)
		}
	}
	take := func(rel string, d time.Duration) string {
		t.Helper()
		token, _, err := s.Take(ctx, time.Now(), Want{Place: At(1, rel), For: d, Holder: Holder{UserID: 7}})
		require.NoError(t, err)
		next(rel)
		return token
	}
	a, b := take("a.docx", Lease), take("b.docx", Lease)
	take("over.docx", 100*time.Millisecond)
	next("over.docx")

	l, err := s.Mine(ctx, 7, a)
	require.NoError(t, err)
	ok, err := s.Renew(ctx, time.Now(), l, Lease)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.Release(ctx, l))
	next("a.docx")
	l, err = s.Mine(ctx, 7, b)
	require.NoError(t, err)
	_, err = s.End(ctx, time.Now(), l, ReasonBroken, "x")
	require.NoError(t, err)
	next("b.docx")

	// Nothing is live: the looking stops, and starts again with the next one.
	require.Eventually(t, func() bool {
		s.news.mu.Lock()
		defer s.news.mu.Unlock()
		return !s.news.looking
	}, 5*time.Second, 10*time.Millisecond)
	take("c.docx", 60*time.Millisecond)
	next("c.docx")
	require.Empty(t, told)
}
