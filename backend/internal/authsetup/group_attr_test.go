package authsetup_test

// The LDAP group attribute has one default wherever a directory is set up
// (GitHub #160, task #427): the Identity providers page and the environment
// both read memberOf when nothing names one, and "off" reads none in both.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authldap "github.com/brf-tech/filex/backend/internal/auth/drivers/ldap"
	"github.com/brf-tech/filex/backend/internal/authsetup"
)

// The page's behaviour is unchanged: nothing stored, or an emptied box, is
// memberOf; a named attribute is used as named.
func TestGroupAttr_ThePageIsUnchanged(t *testing.T) {
	b := box(t, testKey)
	f, ok := authsetup.FieldOf("ldap", "group_attr")
	require.True(t, ok)
	assert.Equal(t, "memberOf", f.Default)
	assert.Equal(t, authldap.DefaultGroupAttr, f.Default, "the page's default is the driver's constant, not a copy")

	for name, stored := range map[string]map[string]string{
		"nothing stored": {},
		"an emptied box": {"group_attr": ""},
	} {
		cfg, _, err := authsetup.DriverConfig(&authsetup.Stored{Name: "ldap", Values: stored}, b, authsetup.Options{})
		require.NoError(t, err, name)
		assert.Equal(t, "memberOf", cfg["group_attr"], name)
	}
	cfg, _, err := authsetup.DriverConfig(&authsetup.Stored{Name: "ldap", Values: map[string]string{"group_attr": "isMemberOf"}}, b, authsetup.Options{})
	require.NoError(t, err)
	assert.Equal(t, "isMemberOf", cfg["group_attr"])
	cfg, _, err = authsetup.DriverConfig(&authsetup.Stored{Name: "ldap", Values: map[string]string{"group_attr": authldap.GroupAttrOff}}, b, authsetup.Options{})
	require.NoError(t, err)
	assert.Equal(t, "off", cfg["group_attr"], "handed to the driver as written; the driver reads it as none")
}

// The environment's LDAP takes the page's default when FILEX_LDAP_GROUP_ATTR
// (or auth.ldap.group_attr) names none; before 0.66 it took none at all.
func TestLDAPGroupAttr_TheEnvironmentTakesThePagesDefault(t *testing.T) {
	f, ok := authsetup.FieldOf("ldap", "group_attr")
	require.True(t, ok)
	assert.Equal(t, f.Default, authsetup.LDAPGroupAttr(""))
	assert.Equal(t, f.Default, authsetup.LDAPGroupAttr("   "))
	assert.Equal(t, "isMemberOf", authsetup.LDAPGroupAttr(" isMemberOf "))
	assert.Equal(t, "off", authsetup.LDAPGroupAttr("off"))
}
