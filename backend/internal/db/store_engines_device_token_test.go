package db_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
)

// TestDeviceTokenOnEveryEngine: the mark of a key a phone made for itself
// (migration 00161) is kept and read back by every way a token is read, and
// signing the devices out ends exactly the devices' keys, in a transaction, on
// every engine.
func TestDeviceTokenOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			me, err := store.CreateUser(ctx, "me@devices.local", "hash", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			other, err := store.CreateUser(ctx, "other@devices.local", "hash", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			key := func(uid int64, name, source string, device int64) *model.APIToken {
				t.Helper()
				row, err := store.CreateAPIToken(ctx, &model.APIToken{
					UserID: uid, Label: name, TokenHash: "h-" + name, Scopes: "read", Kind: model.TokenKindUser, Source: source, DeviceTokenID: device,
				})
				require.NoError(t, err)
				return row
			}
			phone := key(me.ID, "phone", model.TokenSourceDesktop, 0)
			folder := key(me.ID, "folder", "", phone.ID)
			desk := key(me.ID, "desk", model.TokenSourceDesktop, 0)
			key(me.ID, "by-hand", "", 0)
			key(me.ID, "allowed-app", model.TokenSourceConnect, 0)
			key(me.ID, "watch", model.TokenSourceWatch, 0)
			theirs := key(other.ID, "theirs", model.TokenSourceDesktop, 0)

			byID, err := store.GetAPITokenByID(ctx, folder.ID)
			require.NoError(t, err)
			require.Equal(t, phone.ID, byID.DeviceTokenID)
			byHash, err := store.GetAPITokenByHash(ctx, "h-folder")
			require.NoError(t, err)
			require.Equal(t, phone.ID, byHash.DeviceTokenID)
			all, err := store.ListAPITokens(ctx)
			require.NoError(t, err)
			require.Len(t, all, 7)

			// From the desktop: it stays, the phone and its folder go.
			var done auth.DeviceSignOut
			require.NoError(t, store.WithTx(ctx, func(ctx context.Context) error {
				var err error
				done, err = auth.SignOutDevices(ctx, store, me.ID, desk, false)
				return err
			}))
			require.Equal(t, 1, done.Devices)
			require.Equal(t, 2, done.KeysLeft, "the key made by hand and the allowed app")
			require.ElementsMatch(t, []int64{phone.ID, folder.ID}, done.KeyIDs)

			// The phone's own row is gone and its folder's was still known for
			// what it is; from nowhere, the desktop goes too.
			done, err = auth.SignOutDevices(ctx, store, me.ID, nil, false)
			require.NoError(t, err)
			require.Equal(t, []int64{desk.ID}, done.KeyIDs)
			left, err := store.ListAPITokensByUser(ctx, me.ID)
			require.NoError(t, err)
			require.Len(t, left, 3)
			_, err = store.GetAPITokenByID(ctx, theirs.ID)
			require.NoError(t, err, "somebody else's device")
		})
	}
}

// TestDeviceToken_MintAgainstSignOutOnEveryEngine: keys being made while the
// password changes and the devices are signed out. Whichever comes first, no
// device key is left open: it is refused, or it is found and ended.
func TestDeviceToken_MintAgainstSignOutOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
			defer stop()
			me, err := store.CreateUser(ctx, "me@race.local", "hash-0", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			for round := 1; round <= 10; round++ {
				before, after := fmt.Sprintf("hash-%d", round-1), fmt.Sprintf("hash-%d", round)
				start := make(chan struct{})
				var wg sync.WaitGroup
				errs := make(chan error, 5)
				for i := range 4 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						_, err := auth.MintKey(ctx, store, &model.APIToken{
							UserID: me.ID, Label: "phone", TokenHash: fmt.Sprintf("h-%d-%d", round, i), Scopes: "read",
							Kind: model.TokenKindUser, Source: model.TokenSourceDesktop,
						}, func(_ context.Context, u *model.User) (bool, error) { return u.PasswordHash == before, nil })
						if err != nil && !errors.Is(err, auth.ErrSignInEnded) {
							errs <- err
						}
					}()
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					errs <- store.WithTx(ctx, func(ctx context.Context) error {
						if err := store.UpdateUserPassword(ctx, me.ID, after); err != nil {
							return err
						}
						_, err := auth.SignOutDevices(ctx, store, me.ID, nil, false)
						return err
					})
				}()
				close(start)
				wg.Wait()
				close(errs)
				for err := range errs {
					require.NoError(t, err)
				}
				left, err := store.ListAPITokensByUser(ctx, me.ID)
				require.NoError(t, err)
				require.Empty(t, left, "round %d", round)
			}

			_, err = auth.MintKey(ctx, store, &model.APIToken{UserID: me.ID + 1000, TokenHash: "h-nobody", Scopes: "read"},
				func(context.Context, *model.User) (bool, error) { return true, nil })
			require.ErrorIs(t, err, auth.ErrSignInEnded, "an account that is gone")
		})
	}
}

// TestEndKeyOnEveryEngine: a device's sign-in takes the keys its app made for
// itself with it; any other key goes alone.
func TestEndKeyOnEveryEngine(t *testing.T) {
	for _, e := range engines() {
		t.Run(e.name, func(t *testing.T) {
			sqlDB, drv := openMigrated(t, e)
			store := drv.NewStore(sqlDB)
			ctx := context.Background()
			me, err := store.CreateUser(ctx, "me@devices.local", "hash", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			key := func(name, source string, device int64) *model.APIToken {
				t.Helper()
				row, err := store.CreateAPIToken(ctx, &model.APIToken{
					UserID: me.ID, Label: name, TokenHash: "h-" + name, Scopes: "read", Kind: model.TokenKindUser, Source: source, DeviceTokenID: device,
				})
				require.NoError(t, err)
				return row
			}
			phone := key("phone", model.TokenSourceDesktop, 0)
			folder := key("folder", "", phone.ID)
			second := key("second folder", "", phone.ID)
			desk := key("desk", model.TokenSourceDesktop, 0)
			deskFolder := key("desk folder", "", desk.ID)
			byHand := key("by hand", "", 0)

			ended, err := auth.EndKey(ctx, store, folder)
			require.NoError(t, err)
			require.Equal(t, []int64{folder.ID}, ended, "one folder let go")
			ended, err = auth.EndKey(ctx, store, phone)
			require.NoError(t, err)
			require.ElementsMatch(t, []int64{phone.ID, second.ID}, ended)
			left, err := store.ListAPITokensByUser(ctx, me.ID)
			require.NoError(t, err)
			var ids []int64
			for _, k := range left {
				ids = append(ids, k.ID)
			}
			require.ElementsMatch(t, []int64{desk.ID, deskFolder.ID, byHand.ID}, ids)
		})
	}
}

// A folder's key whose phone's row went before "Disconnect" took both still
// ends with the devices.
func TestDeviceToken_AFolderWhosePhoneIsGone(t *testing.T) {
	e := engines()[0]
	sqlDB, drv := openMigrated(t, e)
	store := drv.NewStore(sqlDB)
	ctx := context.Background()
	me, err := store.CreateUser(ctx, "me@devices.local", "hash", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	row, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: me.ID, Label: "folder", TokenHash: "h", Scopes: "read", DeviceTokenID: 4711})
	require.NoError(t, err)
	done, err := auth.SignOutDevices(ctx, store, me.ID, nil, false)
	require.NoError(t, err)
	require.Equal(t, []int64{row.ID}, done.KeyIDs)
	require.Zero(t, done.Devices)
}
