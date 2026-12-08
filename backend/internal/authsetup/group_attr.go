package authsetup

import (
	"strings"

	authldap "github.com/brf-tech/filex/backend/internal/auth/drivers/ldap"
)

// LDAPGroupAttr is the group_attr of the LDAP provider the environment
// defines (FILEX_LDAP_GROUP_ATTR, auth.ldap.group_attr in config.yaml): the
// value given, or - when neither names one - the default the Identity
// providers page fills in (authldap.DefaultGroupAttr, Schema), so a directory
// set up in Helm, Compose or config.yaml reads people's groups exactly as one
// set up on the page. "off" is passed on as written: the driver then reads
// none (authldap.GroupAttrOff).
//
// ⚠ Before 0.66 an unset value reached the driver as "", which reads no
// groups unless allowed_groups needs them: directory sync brought the groups
// in but none of their members, so a role given to such a group reached
// nobody, and nothing said so (GitHub #160).
func LDAPGroupAttr(v string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return authldap.DefaultGroupAttr
}
