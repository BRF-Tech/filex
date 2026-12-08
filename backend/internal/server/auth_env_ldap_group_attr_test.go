package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/authsetup"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// GitHub #160 (task #427): an LDAP set up from the environment (Helm, Compose,
// config.yaml) with no FILEX_LDAP_GROUP_ATTR reached the driver with no group
// attribute, so it read nobody's groups unless FILEX_LDAP_ALLOWED_GROUPS was
// set: directory sync brought the directory's groups in, but none of their
// members, and a role given to such a group reached nobody. The Identity
// providers page has always filled in memberOf. The environment now does too,
// from the same constant, and "off" is how to read none.
//
// Red before the change: group_attr was not in the driver's configuration at
// all. The driver's side (sync fills the groups with memberOf, "off" reads
// none) is ldap TestGroupAttr_TheDefaultFillsGroupsAndOffReadsNone.
func TestEnvAuthEntries_LDAPReadsGroupsLikeThePage(t *testing.T) {
	build := func(t *testing.T, given string) authsetup.Entry {
		t.Helper()
		_, store := testutil.NewTestDB(t)
		cfg := config.Config{}
		cfg.Auth.Drivers = []string{"ldap"}
		cfg.Auth.DriversFrom = "FILEX_AUTH_DRIVERS"
		cfg.Auth.LDAP.URL = "ldaps://directory.invalid"
		cfg.Auth.LDAP.BaseDN = "dc=example,dc=com"
		cfg.Auth.LDAP.GroupAttr = given

		entries, err := envAuthEntries(context.Background(), cfg, store, "")
		require.NoError(t, err)
		require.Len(t, entries, 1)
		require.True(t, entries[0].Live(), "the provider starts: %s", entries[0].Err)
		return entries[0]
	}

	page, ok := authsetup.FieldOf("ldap", "group_attr")
	require.True(t, ok)

	e := build(t, "")
	require.Equal(t, "memberOf", e.Config()["group_attr"], "no FILEX_LDAP_GROUP_ATTR: memberOf, so people's groups are read")
	require.Equal(t, page.Default, e.Config()["group_attr"], "the Identity providers page's default, the same value")
	require.Equal(t, "memberOf", e.Display["group_attr"], "and the page shows it on the environment's provider")

	require.Equal(t, "isMemberOf", build(t, "isMemberOf").Config()["group_attr"], "a named attribute is kept")
	require.Equal(t, "off", build(t, "off").Config()["group_attr"], "off reaches the driver, which then reads none")
}
