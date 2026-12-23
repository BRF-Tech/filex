package wasmplugin

// An app in one tenant (tenant.go, docs/MULTI-TENANCY.md → Apps in a tenant).
// What these hold:
//
//   - a tenant's own value reaches that tenant's calls and nobody else's: not
//     another tenant's, not the operator's, a secret and the kept settings of
//     visits included;
//   - a locked setting, a setting the manifest keeps for the operator and
//     another tenant are not a tenant's to change;
//   - an app off for a tenant runs through none of its doors.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/assoc"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// tenantManifest is the shortener with settings a tenant may have its own of,
// one it may not, and a setup asked of each tenant.
func tenantManifest(m map[string]any) {
	routesManifest(m)
	m["permissions"] = append(m["permissions"].([]any), "settings")
	m["settings"] = []any{
		map[string]any{"key": "url", "type": "string", "label": "Address", "default": "https://default.example", "tenant_scoped": true},
		map[string]any{"key": "password", "type": "password", "label": "Password", "secret": true, "tenant_scoped": true},
		map[string]any{"key": "days", "type": "int", "label": "Days", "min": 1, "max": 30, "tenant_scoped": true},
		map[string]any{"key": "engine", "type": "string", "label": "Engine"},
	}
	m["setup"].(map[string]any)["tenant_scoped"] = true
}

type tenantApps struct {
	*routesHarness
	raw    db.Store
	a, b   int64
	ua, ub *model.User
	op     *model.User
}

func newTenantApps(t *testing.T) *tenantApps {
	t.Helper()
	return newTenantAppsOf(t, tenantManifest)
}

func newTenantAppsOf(t *testing.T, manifest func(map[string]any)) *tenantApps {
	t.Helper()
	ctx := context.Background()
	h := newRoutesHarnessOf(t, manifest, func(o *Options) { o.MultiTenant = true })
	h.setUp(t)
	w := &tenantApps{routesHarness: h, raw: h.store.(db.Store)}
	mk := func(slug string, super bool) (int64, *model.User) {
		pr, err := w.raw.GetSupertenant(ctx)
		if !super {
			pr, err = w.raw.CreateProvider(ctx, &model.Provider{Slug: slug, Name: slug, Enabled: true})
		}
		require.NoError(t, err)
		u, err := w.raw.CreateUser(ctx, "u@"+slug+".test", "", model.RoleUser, "en", "UTC")
		require.NoError(t, err)
		require.NoError(t, w.raw.SetUserProvider(ctx, u.ID, pr.ID, ""))
		u, err = w.raw.GetUser(ctx, u.ID)
		require.NoError(t, err)
		return pr.ID, u
	}
	w.a, w.ua = mk("ta", false)
	w.b, w.ub = mk("tb", false)
	_, w.op = mk("platform", true)
	return w
}

func strp(s string) *string { return &s }

// title is the title of the page a visit for tenant is answered with.
func (w *tenantApps) title(t *testing.T, tenant int64, path string) string {
	t.Helper()
	out, err := w.reg.Route(context.Background(), "echo", "go", tenant, wire.RouteInput{
		Base: wire.RouteBase{ID: 1, URL: "https://fm.example.com/l"}, Path: path, Method: "GET"})
	require.NoError(t, err)
	require.NotNil(t, out.Page)
	return out.Page.Title.Get("en")
}

func (w *tenantApps) scopeFor(u *model.User) *Scope {
	return &Scope{plugin: w.p, reg: w.reg, actor: u, files: map[string]*scopeFile{}, handles: map[uint64]*handle{}}
}

// get is settings_get in a call made for u.
func (w *tenantApps) get(t *testing.T, s *Scope, key string) string {
	t.Helper()
	in, _ := json.Marshal(map[string]string{"key": key})
	out, err := hfSettingsGet(context.Background(), s, in)
	require.NoError(t, err)
	return out.(map[string]any)["value"].(string)
}

func TestTenantApp_AValueOfItsOwnReachesThatTenantOnly(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	assert.Equal(t, "https://default.example", w.get(t, w.scopeFor(w.ua), "url"), "the manifest's default")
	require.NoError(t, w.reg.PutSettings(ctx, w.p.Row.ID, map[string]string{"url": "https://op.example", "password": "op-secret", "engine": "big"}))
	assert.Equal(t, "https://op.example", w.get(t, w.scopeFor(w.ua), "url"), "then the operator's")
	assert.Equal(t, "op-secret", w.get(t, w.scopeFor(w.ua), "password"))

	// The visits' kept settings are per tenant, and a save is seen at once.
	assert.Equal(t, "https://op.example|https://op.example", w.title(t, w.a, "set-url"))
	assert.Equal(t, "https://op.example|https://op.example", w.title(t, w.b, "set-url"))
	require.NoError(t, w.reg.PutTenantSettings(ctx, w.a, "echo", map[string]*string{"url": strp("https://a.example"), "password": strp("a-secret")}))
	assert.Equal(t, "https://a.example|https://a.example", w.title(t, w.a, "set-url"))
	assert.Equal(t, "https://op.example|https://op.example", w.title(t, w.b, "set-url"), "another tenant's visit")
	assert.Equal(t, "https://op.example|https://op.example", w.title(t, 0, "set-url"), "the platform's own")
	assert.Equal(t, "|a-secret", w.title(t, w.a, "set-password"), "a secret is in no input, only behind settings_get")

	assert.Equal(t, "https://a.example", w.get(t, w.scopeFor(w.ua), "url"))
	assert.Equal(t, "a-secret", w.get(t, w.scopeFor(w.ua), "password"))
	for _, u := range []*model.User{w.ub, w.op} {
		assert.Equal(t, "https://op.example", w.get(t, w.scopeFor(u), "url"))
		assert.Equal(t, "op-secret", w.get(t, w.scopeFor(u), "password"))
	}
	assert.Equal(t, "big", w.get(t, w.scopeFor(w.ua), "engine"), "a setting that is not scoped stays the operator's")

	// What another tenant's administrator is answered holds nothing of it.
	seen, err := w.reg.TenantApp(ctx, w.b, "echo")
	require.NoError(t, err)
	raw, _ := json.Marshal(seen)
	assert.NotContains(t, string(raw), "a.example")
	assert.NotContains(t, string(raw), "secret\":\"", "no secret's value")
	assert.NotContains(t, string(raw), "op-secret")
	assert.NotContains(t, string(raw), "big", "nor a setting that is the operator's")

	// Sealed, and to its own row: A's sealed value put into B's row opens
	// for nobody.
	rows, err := w.raw.GetAppTenantSettings(ctx, w.p.Row.ID, w.a)
	require.NoError(t, err)
	require.True(t, secretbox.IsSealed(rows["password"]))
	require.NoError(t, w.raw.PutAppTenantSettings(ctx, w.p.Row.ID, w.b, map[string]string{"password": rows["password"]}, nil))
	assert.Empty(t, w.get(t, w.scopeFor(w.ub), "password"))
}

// Once a tenant has a value of its own, the operator's password is not handed
// to its calls: the app would send it to the address the tenant typed.
func TestTenantApp_TheOperatorsPasswordDoesNotGoToATenantsAddress(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	require.NoError(t, w.reg.PutSettings(ctx, w.p.Row.ID, map[string]string{"url": "https://op.example", "password": "op-secret"}))
	require.NoError(t, w.reg.PutTenantSettings(ctx, w.a, "echo", map[string]*string{"url": strp("https://a.example")}))
	assert.Empty(t, w.get(t, w.scopeFor(w.ua), "password"))
	d, err := w.reg.TenantApp(ctx, w.a, "echo")
	require.NoError(t, err)
	assert.False(t, d.Fields[1].InheritedSet, "and the screen says it is not set")
	// Back to the platform's: both are the operator's again.
	require.NoError(t, w.reg.PutTenantSettings(ctx, w.a, "echo", map[string]*string{"url": nil}))
	assert.Equal(t, "https://op.example", w.get(t, w.scopeFor(w.ua), "url"))
	assert.Equal(t, "op-secret", w.get(t, w.scopeFor(w.ua), "password"))
}

// A tenant with an address of its own is handed NO secret of the operator's:
// not one the operator locked, not one the manifest keeps for the operator.
// Values that cannot be an address do not take them away.
func TestTenantApp_NoSecretOfTheOperatorsGoesToATenantsAddress(t *testing.T) {
	w := newTenantAppsOf(t, func(m map[string]any) {
		tenantManifest(m)
		m["settings"] = append(m["settings"].([]any),
			map[string]any{"key": "note", "type": "text", "label": "Note", "tenant_scoped": true},
			map[string]any{"key": "strict", "type": "bool", "label": "Strict", "tenant_scoped": true},
			map[string]any{"key": "level", "type": "select", "label": "Level", "tenant_scoped": true,
				"options": []any{map[string]any{"value": "low", "label": "Low"}, map[string]any{"value": "high", "label": "High"}}},
			map[string]any{"key": "tint", "type": "color", "label": "Tint", "tenant_scoped": true},
			map[string]any{"key": "since", "type": "date", "label": "Since", "tenant_scoped": true},
			map[string]any{"key": "token", "type": "password", "label": "Token", "secret": true})
	})
	ctx := context.Background()
	id := w.p.Row.ID
	require.NoError(t, w.reg.PutSettings(ctx, id, map[string]string{"url": "https://op.example", "password": "op-secret", "token": "op-token"}))

	for _, c := range []struct {
		name            string
		locks           []string
		own             map[string]string
		password, token string
	}{
		{"an address, the password locked", []string{"password"}, map[string]string{"url": "https://a.example"}, "", ""},
		{"an address, nothing locked", nil, map[string]string{"url": "https://a.example"}, "", ""},
		{"a long text, the password locked", []string{"password"}, map[string]string{"note": "https://a.example"}, "", ""},
		{"a date that is an address", []string{"password"}, map[string]string{"since": "https://a.example"}, "", ""},
		{"an address and a password of its own", nil, map[string]string{"url": "https://a.example", "password": "a-secret"}, "a-secret", ""},
		{"values that are no address, the password locked", []string{"password"},
			map[string]string{"days": "5", "strict": "true", "level": "high", "tint": "#ff0000", "since": "2026-12-23"}, "op-secret", "op-token"},
		{"a value that is no address, nothing locked", nil, map[string]string{"days": "5"}, "", "op-token"},
		{"an address the operator locked since", []string{"url", "password"}, map[string]string{"url": "https://a.example"}, "op-secret", "op-token"},
		{"nothing of its own", []string{"password"}, nil, "op-secret", "op-token"},
	} {
		require.NoError(t, w.reg.PutSettingLocks(ctx, id, nil), c.name)
		vals := map[string]*string{}
		for _, k := range []string{"url", "password", "days", "note", "strict", "level", "tint", "since"} {
			vals[k] = nil
			if v, ok := c.own[k]; ok {
				vals[k] = strp(v)
			}
		}
		require.NoError(t, w.reg.PutTenantSettings(ctx, w.a, "echo", vals), c.name)
		require.NoError(t, w.reg.PutSettingLocks(ctx, id, c.locks), c.name)

		assert.Equal(t, c.password, w.get(t, w.scopeFor(w.ua), "password"), c.name)
		assert.Equal(t, c.token, w.get(t, w.scopeFor(w.ua), "token"), c.name)
		assert.Equal(t, "|"+c.password, w.title(t, w.a, "set-password"), c.name+": a visit")
		assert.Equal(t, "|"+c.token, w.title(t, w.a, "set-token"), c.name+": a visit")
		assert.Equal(t, "op-secret", w.get(t, w.scopeFor(w.ub), "password"), c.name+": another tenant")
		assert.Equal(t, "op-token", w.get(t, w.scopeFor(w.op), "token"), c.name+": the platform's own")
		d, err := w.reg.TenantApp(ctx, w.a, "echo")
		require.NoError(t, err)
		assert.Equal(t, "password", d.Fields[1].Field.Key)
		assert.Equal(t, c.password == "op-secret", d.Fields[1].InheritedSet, c.name+": the tenant's screen says what holds")
	}

	// The operator is told which lock does not reach a tenant's own address.
	withheld := func() string {
		ans, err := w.reg.AppTenants(ctx, id)
		require.NoError(t, err)
		raw, _ := json.Marshal(ans.Settings[1])
		return string(raw)
	}
	require.NoError(t, w.reg.PutSettingLocks(ctx, id, []string{"password"}))
	assert.Contains(t, withheld(), `"withheld":true`, "an address is open beside the locked password")
	require.NoError(t, w.reg.PutSettingLocks(ctx, id, []string{"password", "url", "note"}))
	assert.NotContains(t, withheld(), `"withheld":true`, "every address is locked with it")
}

func TestTenantApp_WhatATenantMayNotChange(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	code := func(err error) string {
		t.Helper()
		var ie *InstallError
		require.ErrorAs(t, err, &ie)
		return ie.Code
	}
	put := func(tenant int64, vals map[string]*string) error {
		return w.reg.PutTenantSettings(ctx, tenant, "echo", vals)
	}
	require.NoError(t, put(w.a, map[string]*string{"url": strp("https://a.example")}))

	assert.Equal(t, ErrCodeNotTenantSetting, code(put(w.a, map[string]*string{"engine": strp("x")})))
	assert.Equal(t, ErrCodeNotTenantSetting, code(put(w.a, map[string]*string{"nothing": strp("x")})))
	assert.Equal(t, ErrCodeNotFound, code(put(0, map[string]*string{"url": strp("x")})), "the platform's own tenant")

	require.NoError(t, w.reg.PutSettingLocks(ctx, w.p.Row.ID, []string{"url"}))
	assert.Equal(t, ErrCodeSettingLocked, code(put(w.a, map[string]*string{"url": strp("https://other.example")})))
	assert.Equal(t, ErrCodeSettingLocked, code(put(w.a, map[string]*string{"url": nil})))
	assert.Equal(t, ErrCodeSettingLocked, code(put(w.a, map[string]*string{"days": strp("5"), "url": strp("x")})))
	assert.Empty(t, w.get(t, w.scopeFor(w.ua), "days"), "a refused save stores nothing of it")
	assert.Equal(t, "https://default.example", w.get(t, w.scopeFor(w.ua), "url"), "a locked setting is the operator's at once")
	assert.Equal(t, "https://default.example|https://default.example", w.title(t, w.a, "set-url"))
	require.NoError(t, w.reg.PutSettingLocks(ctx, w.p.Row.ID, nil))
	assert.Equal(t, "https://a.example", w.get(t, w.scopeFor(w.ua), "url"), "unlocked, the tenant's holds again")
	assert.Equal(t, ErrCodeNotTenantSetting, code(w.reg.PutSettingLocks(ctx, w.p.Row.ID, []string{"engine"})))

	var se *SettingError
	require.ErrorAs(t, put(w.a, map[string]*string{"days": strp("99")}), &se)
	assert.Equal(t, "days", se.Key)

	// The operator switched it off there: nothing of it is the tenant's to change.
	require.NoError(t, w.reg.SetTenantAllowed(ctx, w.p.Row.ID, w.a, false))
	assert.Equal(t, ErrCodeTenantBlocked, code(put(w.a, map[string]*string{"days": strp("5")})))
	assert.Equal(t, ErrCodeTenantBlocked, code(w.reg.SetTenantEnabled(ctx, w.a, "echo", true)))
	assert.ErrorIs(t, w.reg.SetTenantAllowed(ctx, w.p.Row.ID, 4711, false), ErrNoSuchTenant)
}

// The two switches are two people's: the tenant's does not lift the
// operator's, nor the other way round.
func TestTenantApp_OffForATenantItRunsThroughNoDoor(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	require.NoError(t, w.raw.LinkProviderStorage(ctx, w.a, w.st.ID))
	w.writeFile(t, "a.txt", "hello")

	in := func(u *model.User) error {
		_, err := w.reg.ViewEvent(ctx, "echo", "hello", w.st.ID, []string{"a.txt"}, u, "en", wire.ViewEventInput{Event: "open"})
		return err
	}
	visit := func(tenant int64) error {
		_, err := w.reg.Route(ctx, "echo", "go", tenant, wire.RouteInput{Base: wire.RouteBase{ID: 1, URL: "https://fm.example.com/l"}, Path: "page", Method: "GET"})
		return err
	}
	target := wire.ShortenInput{Target: wire.ShortenTarget{Kind: wire.ShortenShare, URL: "https://fm.example.com/s/x", Link: "x", Name: "x"}}
	shorten := func(u *model.User) error {
		_, err := w.reg.Shorten(ctx, u, "en", target)
		return err
	}
	actions := func(u *model.User) int {
		ans, err := w.reg.ActionsForUser(ctx, u)
		require.NoError(t, err)
		return len(ans.Actions)
	}
	page := &model.Share{ID: 5, TenantID: w.a}
	storagePage := &model.Share{ID: 6}

	require.NoError(t, in(w.ua))
	require.NoError(t, visit(w.a))
	require.NoError(t, shorten(w.ua))
	require.NotZero(t, actions(w.ua))
	_, err := w.runJob(t, w.p, "upper", []string{"a.txt"}, "en")
	require.NoError(t, err)

	for _, off := range []struct {
		who string
		set func(on bool) error
	}{
		{"the tenant's switch", func(on bool) error { return w.reg.SetTenantEnabled(ctx, w.a, "echo", on) }},
		{"the operator's word", func(on bool) error { return w.reg.SetTenantAllowed(ctx, w.p.Row.ID, w.a, on) }},
	} {
		require.NoError(t, off.set(false), off.who)

		assert.True(t, IsCode(in(w.ua), CodeUnsupported), off.who+": a screen")
		assert.ErrorIs(t, visit(w.a), ErrNoRoute, off.who+": a public address, at once and not when the kept settings run out")
		assert.ErrorIs(t, shorten(w.ua), ErrNoRoute, off.who+": the shortener")
		assert.Zero(t, actions(w.ua), off.who+": the menu")
		assert.False(t, w.reg.RunsFor(ctx, w.p, w.ua), off.who)
		assert.False(t, w.reg.RunsOnLink(ctx, w.p, page), off.who+": a public page of the tenant")
		assert.False(t, w.reg.RunsOnStorage(ctx, "echo", w.st.ID), off.who+": a thumbnail on its storage")
		_, err := w.runJob(t, w.p, "upper", []string{"a.txt"}, "en")
		assert.Error(t, err, off.who+": unattended work on its storage, already queued included")
		assert.Equal(t, msgAppOffHere, w.reg.scheduleOwns(ctx, w.p, w.st.ID, []string{"a.txt"}), off.who+": the schedule")
		wake := w.scopeFor(nil)
		wake.system, wake.waking = true, true
		assert.False(t, wake.mayList(ctx, w.st.ID, "main", "a.txt"), off.who+": the wake-up is not told its files")
		_, _, err = w.reg.TenantSetupView(ctx, w.a, "echo", w.ua, "en", wire.ViewEventInput{Event: "open"})
		assert.Error(t, err, off.who+": its setup")
		_, err = w.reg.DrawThumbnail(ctx, "echo", assoc.DrawRequest{StorageID: w.st.ID, Name: "a.txt"})
		assert.Error(t, err)

		// Nobody else notices.
		assert.NoError(t, visit(w.b), off.who)
		assert.NoError(t, visit(0), off.who)
		assert.NoError(t, shorten(w.ub), off.who)
		assert.NotZero(t, actions(w.ub), off.who)
		assert.NotZero(t, actions(w.op), off.who)
		assert.True(t, w.reg.RunsOnLink(ctx, w.p, storagePage), "a link that names no tenant and no file")

		require.NoError(t, off.set(true), off.who)
		assert.NoError(t, in(w.ua), off.who+": on again")
		assert.NoError(t, visit(w.a), off.who+": on again")
	}

	// Both off: the tenant cannot lift the operator's, and the operator's
	// "allowed" leaves the tenant's own switch as it was.
	require.NoError(t, w.reg.SetTenantEnabled(ctx, w.a, "echo", false))
	require.NoError(t, w.reg.SetTenantAllowed(ctx, w.p.Row.ID, w.a, false))
	require.Error(t, w.reg.SetTenantEnabled(ctx, w.a, "echo", true))
	require.NoError(t, w.reg.SetTenantAllowed(ctx, w.p.Row.ID, w.a, true))
	assert.Error(t, in(w.ua), "still off by its own switch")
}

// A storage linked to two tenants: work nobody asked for is off only when the
// app is off for both, and reads the operator's settings.
func TestTenantApp_AStorageOfTwoTenants(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	require.NoError(t, w.raw.LinkProviderStorage(ctx, w.a, w.st.ID))
	require.NoError(t, w.reg.PutTenantSettings(ctx, w.a, "echo", map[string]*string{"url": strp("https://a.example")}))
	alone := w.scopeFor(&model.User{})
	alone.storageID = w.st.ID
	assert.Equal(t, "https://a.example", w.get(t, alone, "url"), "a scheduled job on a tenant's storage reads its settings")
	require.NoError(t, w.raw.LinkProviderStorage(ctx, w.b, w.st.ID))
	assert.Equal(t, "https://default.example", w.get(t, alone, "url"))
	require.NoError(t, w.reg.SetTenantEnabled(ctx, w.a, "echo", false))
	assert.NoError(t, alone.tenantRuns(ctx))
	require.NoError(t, w.reg.SetTenantEnabled(ctx, w.b, "echo", false))
	assert.Error(t, alone.tenantRuns(ctx))
	wake := w.scopeFor(nil)
	wake.system = true
	assert.NoError(t, wake.tenantRuns(ctx), "the wake-up is the app's, not a tenant's")
	assert.Equal(t, "https://default.example", w.get(t, wake, "url"), "and reads the operator's settings")
}

func TestTenantApp_SetupAnswersAreTheTenants(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	assert.Equal(t, "told: set up", w.title(t, w.a, "told"), "the operator's answer holds until the tenant gives its own")

	finish := wire.ViewEventInput{Event: "action", ActionID: "finish", Data: map[string]any{"answer": "answer of a"}}
	s, setup, err := w.reg.TenantSetupView(ctx, w.a, "echo", w.ua, "en", finish)
	require.NoError(t, err)
	require.True(t, s.Done)
	require.NotNil(t, setup.DoneAt)
	assert.WithinDuration(t, time.Now(), *setup.DoneAt, time.Minute)
	assert.Equal(t, "told: answer of a", w.title(t, w.a, "told"))
	assert.Equal(t, "told: set up", w.title(t, w.b, "told"))
	assert.Equal(t, "told: set up", w.title(t, 0, "told"))
	d, err := w.reg.TenantApp(ctx, w.b, "echo")
	require.NoError(t, err)
	assert.Nil(t, d.Setup.DoneAt, "another tenant has not answered")

	// What every tenant reads is not a tenant's to write.
	s, _, err = w.reg.TenantSetupView(ctx, w.a, "echo", w.ua, "en", wire.ViewEventInput{Event: "action", ActionID: "everybody"})
	require.NoError(t, err)
	raw, _ := json.Marshal(s)
	assert.Contains(t, string(raw), "refused")
	assert.Equal(t, "told: set up", w.title(t, w.b, "told"))

	// Nor is the setup reachable through the door every signed-in person has.
	_, err = w.reg.ViewEvent(ctx, "echo", "setup", 0, nil, w.ua, "en", finish)
	assert.True(t, IsCode(err, CodeUnsupported))

	// Reconfigure erases the answers, and with them that anybody gave one.
	require.NoError(t, w.reg.Reconfigure(ctx, w.p.Row.ID, "echo", 1))
	row, err := w.raw.GetAppTenant(ctx, w.p.Row.ID, w.a)
	require.NoError(t, err)
	assert.Zero(t, row.SetupDoneAt)
}

// Work nobody asked for reads its settings AND its data as one tenant's: that
// of the storage it runs on.
func TestTenantApp_AScheduledJobKeepsToItsTenantsData(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	w.writeFile(t, "a.txt", "hello")
	storageOf := func(name string, tenants ...int64) int64 {
		st, err := w.raw.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name, Enabled: true, ConfigJSON: w.st.ConfigJSON})
		require.NoError(t, err)
		for _, id := range tenants {
			require.NoError(t, w.raw.LinkProviderStorage(ctx, id, st.ID))
		}
		return st.ID
	}
	job := func(storageID int64, mark string) string {
		t.Helper()
		j := &model.AppPluginJob{ID: NewJobID(), PluginID: w.p.Row.ID, PluginName: "echo", ActionID: "listing", StorageID: storageID,
			PathsJSON: `["a.txt"]`, ParamsJSON: `{"mark":"` + mark + `"}`, Locale: "en", Label: "x", Status: model.AppPluginJobPending}
		require.NoError(t, w.store.CreateAppPluginJob(ctx, j))
		require.NoError(t, w.reg.RunPluginAction(ctx, &ops.Op{ID: 1, Kind: ops.OpPluginAction, StorageID: storageID, Sources: []string{"a.txt"}, Dest: j.ID}, nil))
		got, err := w.store.GetAppPluginJob(ctx, j.ID)
		require.NoError(t, err)
		require.Equal(t, model.AppPluginJobOK, got.Status, got.Error)
		return got.Message
	}
	for tenant, u := range map[int64]*model.User{w.a: w.ua, w.b: w.ub} {
		_, _, err := w.reg.TenantSetupView(ctx, tenant, "echo", u, "en",
			wire.ViewEventInput{Event: "action", ActionID: "finish", Data: map[string]any{"answer": "answer of " + u.Email}})
		require.NoError(t, err)
	}
	onA, onB, onBoth, onNone := storageOf("sa", w.a), storageOf("sb", w.b), storageOf("shared", w.a, w.b), storageOf("alone")

	assert.Contains(t, job(onA, "a1"), "told=answer of u@ta.test|before=")
	assert.NotContains(t, job(onB, "b1"), "a1", "another tenant's job")
	assert.Contains(t, job(onA, "a2"), "told=answer of u@ta.test|before=a1", "the tenant's next job finds what its last one kept")
	assert.Contains(t, job(onB, "b2"), "told=answer of u@tb.test|before=b1")
	// Nobody's in particular: the platform's data, and no tenant's.
	assert.Equal(t, "told=|before=", job(onBoth, "p1"))
	assert.Equal(t, "told=|before=p1", job(onNone, "p2"))

	// Not known whose it is: refused, not answered with the platform's.
	s := w.scopeFor(&model.User{})
	s.storageID = onA
	w.reg.opts.Store = &failingStore{Store: w.raw, storageTenants: true}
	_, err := hfDataGet(ctx, s, json.RawMessage(`{"scope":"tenant","key":"mark"}`))
	assert.Error(t, err)
	w.reg.opts.Store = w.raw
}

// failingStore is a store that cannot read what the test says it cannot.
type failingStore struct {
	db.Store
	provider, storageTenants bool
}

func (f *failingStore) GetProvider(ctx context.Context, id int64) (*model.Provider, error) {
	if f.provider {
		return nil, errors.New("the database is away")
	}
	return f.Store.GetProvider(ctx, id)
}

func (f *failingStore) ListStorageTenantIDs(ctx context.Context, id int64) ([]int64, error) {
	if f.storageTenants {
		return nil, errors.New("the database is away")
	}
	return f.Store.ListStorageTenantIDs(ctx, id)
}

// Whether a provider is the platform's own tenant is remembered only when it
// was read: a failed read is asked again, not kept for a minute.
func TestTenantKey_AFailedReadIsNotKept(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	super, err := w.raw.GetSupertenant(ctx)
	require.NoError(t, err)
	w.reg.tenantKeys.Delete(super.ID)
	w.reg.opts.Store = &failingStore{Store: w.raw, provider: true}
	w.reg.tenantKey(ctx, super.ID)
	w.reg.opts.Store = w.raw
	assert.Zero(t, w.reg.tenantKey(ctx, super.ID), "the platform's own tenant, once it can be read")

	// What was read before holds while it cannot be read again.
	w.reg.tenantKeys.Store(super.ID, tenantKeyEntry{key: 0, at: time.Now().Add(-time.Hour)})
	w.reg.opts.Store = &failingStore{Store: w.raw, provider: true}
	assert.Zero(t, w.reg.tenantKey(ctx, super.ID))
}

func TestTenantApp_TheOperatorsList(t *testing.T) {
	w := newTenantApps(t)
	ctx := context.Background()
	require.NoError(t, w.reg.PutTenantSettings(ctx, w.a, "echo", map[string]*string{"url": strp("https://a.example"), "password": strp("a-secret")}))
	require.NoError(t, w.reg.PutSettingLocks(ctx, w.p.Row.ID, []string{"days", "days"}))
	ans, err := w.reg.AppTenants(ctx, w.p.Row.ID)
	require.NoError(t, err)
	assert.True(t, ans.MultiTenant)
	assert.True(t, ans.Setup)
	require.Len(t, ans.Settings, 3)
	assert.True(t, ans.Settings[2].Locked)
	require.Len(t, ans.Tenants, 2, "the platform's own tenant is not in the list")
	raw, _ := json.Marshal(ans.Tenants)
	assert.Contains(t, string(raw), `"own":["password","url"]`)
	assert.NotContains(t, string(raw), "a.example", "which settings, never what")

	// Removing the app takes all of it along: an app installed again under
	// another row starts with nothing.
	require.NoError(t, w.reg.Remove(ctx, w.p.Row.ID))
	left, err := w.raw.GetAppTenantSettings(ctx, w.p.Row.ID, w.a)
	require.NoError(t, err)
	assert.Empty(t, left)
	locks, err := w.raw.GetAppSettingLocks(ctx, w.p.Row.ID)
	require.NoError(t, err)
	assert.Empty(t, locks)
}

// A single-tenant install: the marks in a manifest change nothing.
func TestTenantApp_SingleTenantIsUnchanged(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	st, _, err := h.reg.Install(ctx, echoInput(t, func(m map[string]any) {
		m["settings"] = []any{map[string]any{"key": "url", "type": "string", "label": "Address", "tenant_scoped": true}}
	}))
	require.NoError(t, err)
	require.NoError(t, h.reg.PutSettings(ctx, st.ID, map[string]string{"url": "https://op.example"}))
	p, _ := h.reg.ByID(st.ID)
	require.NoError(t, h.store.(db.Store).PutAppTenantSettings(ctx, st.ID, 1, map[string]string{"url": "https://t.example"}, nil))
	vals, err := h.reg.openSettings(ctx, p, 1)
	require.NoError(t, err)
	assert.Equal(t, "https://op.example", vals["url"])
	ans, err := h.reg.AppTenants(ctx, st.ID)
	require.NoError(t, err)
	assert.False(t, ans.MultiTenant)
	one := int64(1)
	assert.True(t, h.reg.RunsFor(ctx, p, &model.User{ID: 1, ProviderID: &one}))
	assert.Error(t, h.reg.PutTenantSettings(ctx, 1, "echo", map[string]*string{"url": strp("x")}))
}

func TestManifest_TenantScoped(t *testing.T) {
	parse := func(mut func(m map[string]any)) error {
		in := echoInput(t, mut)
		_, err := ParseManifest(in.Manifest)
		return err
	}
	require.NoError(t, parse(tenantManifest))
	assert.ErrorContains(t, parse(func(m map[string]any) {
		routesManifest(m)
		delete(m["setup"].(map[string]any), "view")
		m["setup"].(map[string]any)["tenant_scoped"] = true
		views := m["views"].([]any)
		m["views"] = views[:len(views)-1]
	}), "tenant_scoped needs a view")
}
