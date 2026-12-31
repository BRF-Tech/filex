package notify_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// The bell is told of a row the moment it is in it: the addressee, or nobody
// in particular for a broadcast. A row held for a digest is not news; the
// digest that tells it is, once.
//
// Break: drop the bellNews call in Send or in the digest's tell, or call it
// for held rows too, and this is red.
func TestBellNews_SaysWhoseBellHasSomethingNew(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	clock := &digestClock{}
	svc, dg := digestService(t, store, clock, notify.Config{})
	defer svc.Stop()
	st := newStorage(t, store, "ekip")
	uid := digestUser(t, store, "ayse@example.test", "tr")
	ctx := context.Background()

	var heard []int64 // 0 = everybody
	bn, ok := svc.(interface{ SetBellNews(func(*int64)) })
	require.True(t, ok)
	bn.SetBellNews(func(userID *int64) {
		if userID == nil {
			heard = append(heard, 0)
			return
		}
		heard = append(heard, *userID)
	})

	upload(t, svc, uid, st.ID, "Rapor/a.pdf")
	require.Equal(t, []int64{uid}, heard, "told at once")

	heard = nil
	_, err := svc.Send(ctx, notify.Event{Event: notify.EventAuthProviderDown, Severity: notify.SeverityWarning, Meta: map[string]any{"provider": "ldap", "reason": "x"}})
	require.NoError(t, err)
	require.Equal(t, []int64{0}, heard, "a broadcast names nobody")

	heard = nil
	holds(t, svc, dg, uid, string(notify.EventFileUploaded))
	upload(t, svc, uid, st.ID, "Rapor/b.pdf")
	upload(t, svc, uid, st.ID, "Rapor/c.pdf")
	require.Empty(t, heard, "a held row is not in the bell yet")
	clock.advance(16 * time.Minute)
	made, err := dg.FlushDueDigests(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, made)
	require.Equal(t, []int64{uid}, heard, "the digest is, once")
}
