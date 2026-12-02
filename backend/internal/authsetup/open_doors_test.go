package authsetup

// Task #381: which sign-in providers open an account for anybody at a first
// sign-in, per tenant. The storage list warns with them about a storage whose
// per-item access control is off (handlers/open_first_sign_in.go).

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/auth"
	authldap "github.com/brf-tech/filex/backend/internal/auth/drivers/ldap"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	authoidc "github.com/brf-tech/filex/backend/internal/auth/drivers/oidc"
	authpam "github.com/brf-tech/filex/backend/internal/auth/drivers/pam"
	authproxyheader "github.com/brf-tech/filex/backend/internal/auth/drivers/proxyheader"
	authwindows "github.com/brf-tech/filex/backend/internal/auth/drivers/windows"
	"github.com/brf-tech/filex/backend/internal/model"
)

// Every provider that opens accounts at a first sign-in says the rule it runs.
// One that stops saying it would never be warned about, whatever it admits.
var (
	_ auth.FirstLoginReporter = (*authoidc.Driver)(nil)
	_ auth.FirstLoginReporter = (*authldap.Driver)(nil)
	_ auth.FirstLoginReporter = (*authproxyheader.Driver)(nil)
	_ auth.FirstLoginReporter = (*authpam.Driver)(nil)
	_ auth.FirstLoginReporter = (*authwindows.Driver)(nil)
)

// doorDriver is a running provider with a first-login rule.
type doorDriver struct {
	name string
	rule auth.FirstLoginPolicy
}

func (d doorDriver) Name() string                               { return d.name }
func (d doorDriver) Init(context.Context, map[string]any) error { return nil }
func (d doorDriver) Authenticate(*http.Request) (*model.User, error) {
	return nil, auth.ErrUnauthorized
}
func (d doorDriver) Capabilities() auth.Capabilities       { return auth.Capabilities{} }
func (d doorDriver) FirstLoginRule() auth.FirstLoginPolicy { return d.rule }

func doorEntry(slug string, instanceID, owner int64, rule auth.FirstLoginPolicy) Entry {
	return Entry{Name: "oidc", Slug: slug, InstanceID: instanceID, Owner: owner, Driver: doorDriver{name: "oidc", rule: rule}}
}

func slugsOf(es []Entry) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.Slug)
	}
	return out
}

// Break: drop the FirstLoginReporter check from Entry.OpensToAnyone and answer
// true for every running provider - `local` and the closed ones are warned
// about.
func TestEntry_OpensToAnyone(t *testing.T) {
	open := auth.FirstLoginPolicy{AutoCreate: true}
	assert.True(t, doorEntry("oidc", 1, 0, open).OpensToAnyone())
	assert.False(t, doorEntry("oidc", 1, 0, auth.FirstLoginPolicy{}).OpensToAnyone(), "auto_create off")
	assert.False(t, doorEntry("oidc", 1, 0, auth.FirstLoginPolicy{AutoCreate: true, AllowedGroups: []string{"staff"}}).OpensToAnyone(), "only some groups")
	assert.False(t, Entry{Name: "oidc", Slug: "oidc"}.OpensToAnyone(), "a provider that could not start opens nothing")
	assert.False(t, Entry{Name: "local", Slug: "local", Driver: authlocal.New(nil)}.OpensToAnyone(),
		"local has no first sign-in: an account is made by an administrator")
}

// On one tenant every provider serves everybody.
//
// Break: return s.Entries from OpenDoors - the closed provider is listed.
func TestSet_OpenDoors_OneTenant(t *testing.T) {
	s := &Set{Entries: []Entry{
		doorEntry("oidc", 1, 0, auth.FirstLoginPolicy{AutoCreate: true}),
		doorEntry("kurum", 2, 0, auth.FirstLoginPolicy{AutoCreate: true, AllowedGroups: []string{"staff"}}),
		doorEntry("eski", 3, 0, auth.FirstLoginPolicy{}),
	}}
	assert.Equal(t, []string{"oidc"}, slugsOf(s.OpenDoors(0)))
	assert.Equal(t, []string{"oidc"}, slugsOf(s.OpenDoors(7)), "any tenant id: there is one")
}

// On a multi-tenant install a provider opens accounts only in the tenants it
// is bound to, and a tenant's own provider only in that tenant.
//
// Break: drop the Serves check from OpenDoors - tenant 20's provider is
// listed for tenant 30, whose storages it never reaches.
func TestSet_OpenDoors_PerTenant(t *testing.T) {
	open := auth.FirstLoginPolicy{AutoCreate: true}
	b := &Bindings{
		Main:    10,
		tenants: []int64{10, 20, 30},
		byInstance: map[int64]map[int64]bool{
			1: {10: true, 20: true, 30: true}, // the platform's, bound to everybody
			2: {20: true},                     // tenant 20's own
			3: {10: true},                     // the platform's own staff
		},
	}
	s := &Set{multiTenant: true, binds: b, Entries: []Entry{
		doorEntry("herkes", 1, 0, auth.FirstLoginPolicy{AutoCreate: true, AllowedGroups: []string{"staff"}}),
		doorEntry("yirmi", 2, 20, open),
		doorEntry("ana", 3, 0, open),
	}}
	assert.Equal(t, []string{"ana"}, slugsOf(s.OpenDoors(0)), "0 is the platform's own tenant")
	assert.Equal(t, []string{"ana"}, slugsOf(s.OpenDoors(10)))
	assert.Equal(t, []string{"yirmi"}, slugsOf(s.OpenDoors(20)))
	assert.Empty(t, s.OpenDoors(30), "bound only to a provider that admits some groups")
}
