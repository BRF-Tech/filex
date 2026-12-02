package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Task #381: which first-login rules open an account for anybody - the half
// of the "open to every new account" warning a provider decides.
//
// Break: drop the allowed_groups half of OpensToAnyone - a provider that
// admits only "staff" is reported as open to anybody.
func TestFirstLoginPolicy_OpensToAnyone(t *testing.T) {
	for _, c := range []struct {
		name string
		p    FirstLoginPolicy
		want bool
	}{
		{"auto_create on, no groups", FirstLoginPolicy{AutoCreate: true}, true},
		{"auto_create on, an empty group list", FirstLoginPolicy{AutoCreate: true, AllowedGroups: []string{}}, true},
		{"auto_create on, allowed groups", FirstLoginPolicy{AutoCreate: true, AllowedGroups: []string{"staff"}}, false},
		{"auto_create off, no groups", FirstLoginPolicy{}, false},
		{"auto_create off, allowed groups", FirstLoginPolicy{AllowedGroups: []string{"staff"}}, false},
	} {
		assert.Equal(t, c.want, c.p.OpensToAnyone(), c.name)
	}
	// A provider configured with nothing (OIDC, LDAP, the header proxy) opens
	// to anybody: auto_create's default is on.
	assert.True(t, FirstLoginPolicyFrom(map[string]any{}).OpensToAnyone())
	assert.False(t, FirstLoginPolicyFrom(map[string]any{"allowed_groups": "staff"}).OpensToAnyone())
	assert.False(t, FirstLoginPolicyFrom(map[string]any{"auto_create": false}).OpensToAnyone())
}
