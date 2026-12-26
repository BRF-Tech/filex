package windows

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

// A Windows account is not signed in to a filex account whose person only
// wrote its address.
func TestAddress_AWindowsAccountIsNotGivenAnAccountThatWroteItsAddress(t *testing.T) {
	ctx := context.Background()
	for _, tell := range []bool{true, false} {
		d, store := newDriver(t, people(), map[string]any{"show_refusal_reason": tell, "auto_create": true})
		bob, err := store.CreateUser(ctx, "bob@example.test", "$2a$10$hash", model.RoleUser, "en", model.TimezoneUnset)
		require.NoError(t, err)
		dbtest.OwnAddress(t, store, bob.ID, "ayse@local")

		u, err := d.VerifyPassword(ctx, "ayse", "pw-ayse")
		assert.ErrorIs(t, err, auth.ErrUnauthorized)
		assert.Nil(t, u)
		if tell {
			assert.Equal(t, "address_unconfirmed", auth.SSOReason(err))
		} else {
			assert.Same(t, auth.ErrUnauthorized, err, "off: the wrong-password answer")
		}
		rows := auditRows(t, store)
		require.Len(t, rows, 1)
		assert.Equal(t, "address_unconfirmed", rows[0].Metadata["reason"])

		ok, err := store.ConfirmUserEmail(ctx, bob.ID, "ayse@local")
		require.NoError(t, err)
		require.True(t, ok)
		u, err = d.VerifyPassword(ctx, "ayse", "pw-ayse")
		require.NoError(t, err)
		assert.Equal(t, bob.ID, u.ID)
	}
}
