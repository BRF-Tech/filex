package ldap

import (
	"context"
	"strings"
	"testing"

	goldap "github.com/go-ldap/ldap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

// GitHub #160 (task #427): an LDAP set up from the environment (Helm, Compose,
// config.yaml) with no FILEX_LDAP_GROUP_ATTR read nobody's groups unless
// FILEX_LDAP_ALLOWED_GROUPS was set. Directory sync brought the directory's
// groups in, but none of their members, so a role given to such a group
// reached nobody. The Identity providers page has always filled in memberOf.
//
// The environment now hands the driver the same DefaultGroupAttr
// (authsetup.LDAPGroupAttr; server TestEnvAuthEntries_LDAPReadsGroupsLikeThePage
// holds that end). This test holds the other: with it, sync fills both the
// group it brings in and a filex group linked by hand, and "off" keeps what
// such an LDAP did before 0.66 - no group read, except memberOf for
// allowed_groups.
func TestGroupAttr_TheDefaultFillsGroupsAndOffReadsNone(t *testing.T) {
	ctx := context.Background()
	directory := func() *fakeConn {
		return &fakeConn{
			entries: []*goldap.Entry{person("cn=ayse,dc=example,dc=com", "ayse@example.com", "cn=finance,ou=groups,dc=example,dc=com")},
			groups:  []*goldap.Entry{dirGroup("u-fin", "finance")},
		}
	}

	t.Run("the default fills the synced group and a linked one", func(t *testing.T) {
		d, store := newDriver(t, directory(), map[string]any{"group_attr": DefaultGroupAttr})
		byHand := linkedGroup(t, store, "Money", "finance")
		_, err := d.SyncDirectory(ctx)
		require.NoError(t, err)
		synced := groupNamed(t, store, "finance")
		require.Nil(t, synced, "a directory group linked by hand already is not brought in twice")
		ayse, err := store.GetUserByEmail(ctx, "ayse@example.com")
		require.NoError(t, err)
		assert.Equal(t, map[int64]string{byHand.ID: model.GroupSourceLDAP}, membership(t, store, ayse.ID))

		d2, store2 := newDriver(t, directory(), map[string]any{"group_attr": DefaultGroupAttr})
		_, err = d2.SyncDirectory(ctx)
		require.NoError(t, err)
		synced = groupNamed(t, store2, "finance")
		require.NotNil(t, synced, "sync brings the directory's group in")
		ayse, err = store2.GetUserByEmail(ctx, "ayse@example.com")
		require.NoError(t, err)
		assert.Equal(t, map[int64]string{synced.ID: model.GroupSourceLDAP}, membership(t, store2, ayse.ID), "and fills it")
	})

	t.Run("off reads no group: the group comes in empty", func(t *testing.T) {
		for _, off := range []string{GroupAttrOff, "OFF", " off "} {
			fc := directory()
			d, store := newDriver(t, fc, map[string]any{"group_attr": off})
			assert.Empty(t, d.groupAttr, "%q", off)
			_, err := d.SyncDirectory(ctx)
			require.NoError(t, err)
			require.NotNil(t, groupNamed(t, store, "finance"), "%q: groups are still brought in", off)
			ayse, err := store.GetUserByEmail(ctx, "ayse@example.com")
			require.NoError(t, err)
			assert.Empty(t, membership(t, store, ayse.ID), "%q: nobody's groups are read", off)
			for _, s := range fc.searches {
				for _, a := range s.Attributes {
					assert.NotEqual(t, "off", strings.ToLower(a), "%q is no attribute to ask the directory for", off)
				}
			}
		}
	})

	t.Run("off with allowed_groups still reads memberOf for the door", func(t *testing.T) {
		d, _ := newDriver(t, directory(), map[string]any{"group_attr": GroupAttrOff, "allowed_groups": "finance"})
		assert.Equal(t, DefaultGroupAttr, d.groupAttr)
	})

	t.Run("a named attribute is read as named", func(t *testing.T) {
		d, _ := newDriver(t, directory(), map[string]any{"group_attr": "isMemberOf"})
		assert.Equal(t, "isMemberOf", d.groupAttr)
	})
}
