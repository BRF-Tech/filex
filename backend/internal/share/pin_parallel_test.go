package share

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/waitline"
)

// PINs that arrive together are counted one after another. Each visitor's
// request read the link's row before any of them was counted.
func TestWrongPINsSentTogetherAreHeldToTheLimit(t *testing.T) {
	svc, n := withKey(t, "together")
	svc.pinLine.MaxWait = 5 * time.Minute // no test waits this long
	ctx := context.Background()
	made, err := svc.Create(ctx, CreateOpts{NodeID: n.ID, PIN: "834595"})
	require.NoError(t, err)

	errs := make(chan error, 40)
	for range 40 {
		row, err := svc.store.GetShareByID(ctx, made.ID)
		require.NoError(t, err)
		go func() { errs <- svc.CheckPIN(ctx, row, "000000") }()
	}
	wrong := 0
	for range 40 {
		if err := <-errs; err != ErrLocked {
			require.ErrorIs(t, err, ErrBadPIN)
			wrong++
		}
	}
	require.Equal(t, pinMaxFails-1, wrong)
	require.ErrorIs(t, svc.CheckPIN(ctx, made, "834595"), ErrLocked, "the right PIN does not lift the lock")
	require.Zero(t, svc.pinLine.Open())
}

func TestRightPINsSentTogetherAllPass(t *testing.T) {
	svc, n := withKey(t, "right")
	svc.pinLine.MaxWait = 5 * time.Minute
	ctx := context.Background()
	made, err := svc.Create(ctx, CreateOpts{NodeID: n.ID, PIN: "834595"})
	require.NoError(t, err)
	errs := make(chan error, 12)
	for range 12 {
		row := *made
		go func() { errs <- svc.CheckPIN(ctx, &row, "834595") }()
	}
	for range 12 {
		require.NoError(t, <-errs)
	}
	require.Zero(t, svc.pinLine.Open())
}

func TestAPINWhoseTurnDoesNotComeIsNotCounted(t *testing.T) {
	svc, n := withKey(t, "busy")
	svc.pinLine.MaxWait = time.Millisecond
	ctx := context.Background()
	made, err := svc.Create(ctx, CreateOpts{NodeID: n.ID, PIN: "834595"})
	require.NoError(t, err)
	slot, res := svc.pinLine.Enter(ctx, &svc.pinMu, []int64{made.ID},
		func(func(int64) int) waitline.Decision { return waitline.Admit }, nil)
	require.Equal(t, waitline.Admitted, res)
	require.ErrorIs(t, svc.CheckPIN(ctx, made, "000000"), ErrPinBusy)
	slot.Release()
	row, err := svc.store.GetShareByID(ctx, made.ID)
	require.NoError(t, err)
	require.Zero(t, row.PinFails)
	require.NoError(t, svc.CheckPIN(ctx, made, "834595"))
}
