package ldap

// What an account this provider opens at a first sign-in starts with: the New
// accounts setting (task #400, auth.StartNewAccount, GitHub discussion #148).
//
// RED PROOF (before task #400): the first sign-in opened the bare account - no
// group, no access - and on a storage with per-item access control on the
// newcomer saw an empty page; AssertGiven failed on the group and the folder.

import (
	"context"
	"testing"

	goldap "github.com/go-ldap/ldap/v3"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/perm"
	"github.com/brf-tech/filex/backend/internal/testutil/newaccounttest"
)

func TestFirstSignIn_StartsWithTheNewAccountsSetting(t *testing.T) {
	t.Cleanup(perm.Invalidate)
	fc := &fakeConn{userPassword: "pw", entries: []*goldap.Entry{entry("cn=ayse,dc=example,dc=com", "ayse@example.com")}}
	d, store := newDriver(t, fc, nil)
	f := newaccounttest.Arrange(t, store)

	u, _, err := d.Login(context.Background(), "ayse@example.com", "pw")
	require.NoError(t, err)
	f.AssertGiven(t, store, u.ID)
}
