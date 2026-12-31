package wasmplugin

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/secretbox"
	"github.com/brf-tech/filex/backend/pkg/pluginkit/wire"
)

// ── An app in one tenant ───────────────────────────────────────────────────
//
// docs/MULTI-TENANCY.md → Apps in a tenant. The platform operator installs an
// app, once, for the whole install. A tenant may have three things of its
// own, and this file is where all three are decided:
//
//   - its settings: a manifest field marked `tenant_scoped` reads the
//     tenant's own value when it has one, else the operator's, else the
//     manifest's default. The operator may lock such a field;
//   - whether the app runs for it: the operator's word (`blocked`) and the
//     tenant's own switch (`switched_off`), either of which stops it;
//   - its setup: an app whose `setup` block is `tenant_scoped` asks its
//     setup view of the tenant's administrator too, answers kept in the
//     tenant's own data scope.
//
// On a single-tenant install none of it is read: every call's tenants are
// "nobody said", which is the operator's values and an app that runs.

// msgAppOffHere is the refusal of an app that is off for the call's tenant.
const msgAppOffHere = "the app is switched off for this tenant"

// callTenants are the tenants a call is made for: the one of the person, the
// link or the visited address behind it, and - for a call with none of them,
// a scheduled job or a thumbnail - those of the storage it runs on. Empty:
// nothing says which (the wake-up, a single-tenant install). 0 is the
// platform's own tenant.
//
// ⚠ A storage may be linked to several tenants. Then the call is for no ONE
// of them: it reads the operator's settings and the platform's data
// (settingsTenant), and it is off only when the app is off for them all
// (offForAll).
func (s *Scope) callTenants(ctx context.Context) ([]int64, error) {
	if s == nil || s.reg == nil || !s.reg.opts.MultiTenant {
		return nil, nil
	}
	switch {
	case s.tenantSet:
		return []int64{s.tenant}, nil
	case s.actor != nil && s.actor.ID != 0:
		return []int64{s.reg.tenantKey(ctx, tenantOf(s.actor))}, nil
	case s.page != nil && s.page.TenantID > 0:
		return []int64{s.reg.tenantKey(ctx, s.page.TenantID)}, nil
	case s.system:
		return nil, nil
	}
	id := s.storageID
	if id == 0 {
		id = s.tenantStorage
	}
	return s.reg.storageTenants(ctx, id)
}

// storageTenants are the tenants a storage is linked to, as callTenants
// names them.
func (r *Registry) storageTenants(ctx context.Context, storageID int64) ([]int64, error) {
	if storageID <= 0 || !r.opts.MultiTenant || r.opts.Store == nil {
		return nil, nil
	}
	ids, err := r.opts.Store.ListStorageTenantIDs(ctx, storageID)
	if err != nil {
		return nil, err
	}
	for i, id := range ids {
		ids[i] = r.tenantKey(ctx, id)
	}
	return ids, nil
}

// settingsTenant is the one tenant whose settings a call reads, and whose data
// (dataTenant); 0 (the operator's) when there is not exactly one.
func settingsTenant(tenants []int64) int64 {
	if len(tenants) == 1 {
		return tenants[0]
	}
	return 0
}

// settings are the settings a call of this scope is handed: its tenant's,
// without the secret ones.
func (s *Scope) settings(ctx context.Context) map[string]string {
	tenants, err := s.callTenants(ctx)
	if err != nil {
		return nil
	}
	return s.reg.publicSettings(ctx, s.plugin, settingsTenant(tenants))
}

// ── Whether it runs ────────────────────────────────────────────────────────

// offForAll reports whether the app is off for every one of tenants (and
// there is one). ⚠ An error reading it counts as off: an app a tenant
// switched off must not run because a row could not be read.
func (r *Registry) offForAll(ctx context.Context, pluginID int64, tenants []int64) bool {
	if len(tenants) == 0 {
		return false
	}
	for _, t := range tenants {
		if t == 0 {
			return false // the platform's own tenant: the app's own switch is its switch
		}
		row, err := r.opts.Store.GetAppTenant(ctx, pluginID, t)
		if err == nil && !row.Off() {
			return false
		}
	}
	return true
}

// tenantRuns refuses a call made for a tenant the app is off for.
//
// ⚠⚠ Compiled.Call asks it for every call that carries a scope, so no door -
// a screen, a job, a public page, a scheduled run, a thumbnail, MCP - can
// reach the module by forgetting to. The doors that reach no module (an
// interface's reads and saves, the lists) ask RunsFor.
func (s *Scope) tenantRuns(ctx context.Context) error {
	if s == nil || s.reg == nil || !s.reg.opts.MultiTenant || s.plugin == nil || s.plugin.Row == nil {
		return nil
	}
	tenants, err := s.callTenants(ctx)
	if err != nil {
		return &CallError{Code: CodeUnsupported, Message: "the call's tenant could not be read", Cause: err}
	}
	if s.reg.offForAll(ctx, s.plugin.Row.ID, tenants) {
		return &CallError{Code: CodeUnsupported, Message: msgAppOffHere}
	}
	return nil
}

// offOnStorage reports whether the app is off for the tenants of a storage,
// asked once per call and storage.
func (s *Scope) offOnStorage(ctx context.Context, storageID int64) bool {
	s.mu.Lock()
	off, known := s.offStorages[storageID]
	s.mu.Unlock()
	if known {
		return off
	}
	tenants, err := s.reg.storageTenants(ctx, storageID)
	off = err != nil || s.reg.offForAll(ctx, s.plugin.Row.ID, tenants)
	s.mu.Lock()
	if s.offStorages == nil {
		s.offStorages = map[int64]bool{}
	}
	s.offStorages[storageID] = off
	s.mu.Unlock()
	return off
}

// RunsFor reports whether the app runs for u's tenant.
func (r *Registry) RunsFor(ctx context.Context, p *Installed, u *model.User) bool {
	if r == nil || p == nil || p.Row == nil || !r.opts.MultiTenant || u == nil {
		return true
	}
	return !r.offForAll(ctx, p.Row.ID, []int64{r.tenantKey(ctx, tenantOf(u))})
}

// RunsOnStorage reports whether the app runs for the tenants of a storage.
func (r *Registry) RunsOnStorage(ctx context.Context, app string, storageID int64) bool {
	if r == nil || !r.opts.MultiTenant {
		return true
	}
	p, ok := r.ByName(app)
	if !ok {
		return true // the app's own refusal says why
	}
	tenants, err := r.storageTenants(ctx, storageID)
	return err == nil && !r.offForAll(ctx, p.Row.ID, tenants)
}

// RunsOnLink reports whether the app runs for the tenant of a public link:
// the link's own, or its storage's when the link names none.
func (r *Registry) RunsOnLink(ctx context.Context, p *Installed, sh *model.Share) bool {
	if r == nil || p == nil || p.Row == nil || !r.opts.MultiTenant || sh == nil {
		return true
	}
	tenants, err := r.linkTenants(ctx, sh)
	return err == nil && !r.offForAll(ctx, p.Row.ID, tenants)
}

func (r *Registry) linkTenants(ctx context.Context, sh *model.Share) ([]int64, error) {
	if sh.TenantID > 0 {
		return []int64{r.tenantKey(ctx, sh.TenantID)}, nil
	}
	storageID, _ := r.pageAnchor(ctx, sh)
	return r.storageTenants(ctx, storageID)
}

// offApps are the apps (by row id) that are off for u's tenant, in one read.
func (r *Registry) offApps(ctx context.Context, u *model.User) (map[int64]bool, error) {
	if !r.opts.MultiTenant || u == nil {
		return nil, nil
	}
	tenant := r.tenantKey(ctx, tenantOf(u))
	if tenant == 0 {
		return nil, nil
	}
	rows, err := r.opts.Store.ListAppsOfTenant(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, row := range rows {
		if row.Off() {
			out[row.PluginID] = true
		}
	}
	return out, nil
}

// ActionsForUser is ActionsFor without the apps that are off for u's tenant.
func (r *Registry) ActionsForUser(ctx context.Context, u *model.User) (*ActionsAnswer, error) {
	ans, err := r.ActionsFor(ctx, u != nil && u.IsAdmin())
	if err != nil {
		return nil, err
	}
	off, err := r.offApps(ctx, u)
	if err != nil || len(off) == 0 {
		return ans, err
	}
	hidden := func(name string) bool {
		p, ok := r.ByName(name)
		return ok && off[p.Row.ID]
	}
	actions := ans.Actions[:0]
	for _, a := range ans.Actions {
		if !hidden(a.Plugin) {
			actions = append(actions, a)
		}
	}
	views := ans.Views[:0]
	for _, v := range ans.Views {
		if !hidden(v.Plugin) {
			views = append(views, v)
		}
	}
	ans.Actions, ans.Views = actions, views
	return ans, nil
}

// NewDocumentsFor is NewDocuments without the apps that are off for u's
// tenant.
func (r *Registry) NewDocumentsFor(ctx context.Context, u *model.User) []AppNewDocument {
	rows := r.NewDocuments()
	off, err := r.offApps(ctx, u)
	if err != nil {
		return nil
	}
	if len(off) == 0 {
		return rows
	}
	out := rows[:0]
	for _, d := range rows {
		if p, ok := r.ByName(d.Plugin); ok && off[p.Row.ID] {
			continue
		}
		out = append(out, d)
	}
	return out
}

// NewDocumentFor is NewDocument for u: not offered either when the app is off
// for their tenant.
func (r *Registry) NewDocumentFor(ctx context.Context, u *model.User, key string) (AppNewDocument, bool) {
	row, ok := r.NewDocument(key)
	if !ok {
		return AppNewDocument{}, false
	}
	if p, there := r.ByName(row.Plugin); !there || !r.RunsFor(ctx, p, u) {
		return AppNewDocument{}, false
	}
	return row, true
}

// ── Settings ───────────────────────────────────────────────────────────────

// tenantSecretAAD binds a tenant's sealed secret to its own row, so the value
// of one tenant copied into another's row does not open there.
func tenantSecretAAD(pluginID, tenant int64, key string) string {
	return fmt.Sprintf("app_plugin_tenant_settings:%d:%d:%s", pluginID, tenant, key)
}

// tenantFields are the settings a tenant may have its own value of.
func tenantFields(m *Manifest) []wire.Field {
	var out []wire.Field
	if m == nil {
		return nil
	}
	for _, f := range m.Settings {
		if f.TenantScoped {
			out = append(out, f)
		}
	}
	return out
}

// tenantValues are a tenant's own values that count now: of fields the
// manifest lets it have and the operator has not locked. Secrets stay sealed.
func (r *Registry) tenantValues(ctx context.Context, p *Installed, tenant int64) (own map[string]string, locked map[string]bool, err error) {
	stored, err := r.opts.Store.GetAppTenantSettings(ctx, p.Row.ID, tenant)
	if err != nil {
		return nil, nil, err
	}
	locked, err = r.opts.Store.GetAppSettingLocks(ctx, p.Row.ID)
	if err != nil {
		return nil, nil, err
	}
	own = map[string]string{}
	for _, f := range tenantFields(p.Manifest) {
		if v, has := stored[f.Key]; has && !locked[f.Key] {
			own[f.Key] = v
		}
	}
	return own, locked, nil
}

// overlayTenant lays a tenant's own values over the operator's (opened) ones.
//
// ⚠⚠ The address of a service and the password for it go together, and a
// tenant that types its own address must not be sent the operator's password
// by the app. So two rules drop the operator's SECRETS from the call:
//
//   - a value of the tenant's own that may be an address (carriesAddress)
//     drops them all: a locked one, and one the manifest does not even mark
//     tenant_scoped - an author's or an operator's oversight must not be the
//     leak;
//   - any value of its own drops the ones the tenant could have its own of.
//
// Read on every call, so it holds whatever order the locks and the values
// were saved in.
func (r *Registry) overlayTenant(ctx context.Context, p *Installed, tenant int64, vals map[string]string) error {
	fields := tenantFields(p.Manifest)
	if tenant <= 0 || !r.opts.MultiTenant || len(fields) == 0 {
		return nil
	}
	own, locked, err := r.tenantValues(ctx, p, tenant)
	if err != nil {
		return err
	}
	if len(own) == 0 {
		return nil
	}
	address := false
	for _, f := range fields {
		v, has := own[f.Key]
		address = address || (has && carriesAddress(f, v))
	}
	for _, f := range p.Manifest.Settings {
		if _, has := own[f.Key]; f.Secret && !has && (address || (f.TenantScoped && !locked[f.Key])) {
			delete(vals, f.Key)
		}
	}
	for _, f := range fields {
		v, has := own[f.Key]
		switch {
		case !has:
		case secretbox.IsSealed(v):
			plain, err := r.box.OpenFor(v, tenantSecretAAD(p.Row.ID, tenant, f.Key))
			if err != nil {
				// Unreadable (another FILEX_SECRET_KEY): not set, and not the
				// operator's either.
				delete(vals, f.Key)
				continue
			}
			vals[f.Key] = plain
		default:
			vals[f.Key] = v
		}
	}
	return nil
}

// carriesAddress reports whether a tenant's own value of a setting may be an
// address an app sends something to. The kinds that cannot be are named, so a
// kind added later counts as one that can, and the VALUE is looked at: what
// is stored may not fit its field (a date is not checked at the save, and an
// app's update may have changed the field's kind).
func carriesAddress(f wire.Field, v string) bool {
	if f.Secret {
		return false // a password of its own takes the operator's place, it is not where one is sent
	}
	switch f.Type {
	case "bool", "int", "select", "color", "emblem":
		return strings.TrimSpace(v) != "" && CheckSetting(f, v) != nil
	case "date":
		_, err := time.Parse("2006-01-02", strings.TrimSpace(v))
		return strings.TrimSpace(v) != "" && err != nil
	}
	return true
}

// mayCarryAddress reports whether tenants may type an address into a setting.
func mayCarryAddress(f wire.Field) bool {
	switch f.Type {
	case "bool", "int", "select", "color", "emblem", "date":
		return false
	}
	return !f.Secret
}

// ── What a tenant's administrator sees and changes ─────────────────────────

// TenantApp is one app on a tenant's Apps screen.
type TenantApp struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Label       wire.Text `json:"label"`
	Description wire.Text `json:"description,omitempty"`
	Icon        string    `json:"icon,omitempty"`
	// Enabled is the tenant's own switch; Blocked the operator's word, which
	// the tenant reads and cannot change.
	Enabled bool `json:"enabled"`
	Blocked bool `json:"blocked"`
	// Settings is how many settings the tenant may have its own value of.
	Settings int `json:"settings"`
	// Setup is there when the app asks the tenant its setup questions.
	Setup *TenantAppSetup `json:"setup,omitempty"`
}

// TenantAppSetup is how far a tenant's own setup of an app is.
type TenantAppSetup struct {
	View   string     `json:"view"`
	DoneAt *time.Time `json:"done_at,omitempty"`
}

// TenantField is one setting as a tenant's administrator sees it.
type TenantField struct {
	Field wire.Field `json:"field"`
	// Value is the tenant's own value ("***" for a secret), when Own.
	Value string `json:"value"`
	Own   bool   `json:"own"`
	// Inherited is what holds without a value of its own: the operator's,
	// else the manifest's default. Never a secret's value: InheritedSet says
	// whether there is one.
	Inherited    string `json:"inherited"`
	InheritedSet bool   `json:"inherited_set"`
	// Locked: the operator keeps this one for everybody.
	Locked bool `json:"locked"`
}

// TenantAppDetail is one app with the tenant's settings.
type TenantAppDetail struct {
	TenantApp
	Fields []TenantField `json:"fields"`
}

// offeredToTenants reports whether a tenant's administrator is shown the app: it runs
// on the platform, and it is not a language pack, whose words are the
// install's.
func (p *Installed) offeredToTenants() bool {
	state, _ := p.State()
	return state == StateRunning && (p.HasModule() || p.UI() != nil)
}

func (r *Registry) tenantAppOf(p *Installed, row model.AppPluginTenant) TenantApp {
	a := TenantApp{Name: p.Row.Name, Version: p.Row.Version, Label: p.Manifest.Label,
		Description: p.Manifest.Description, Icon: p.Manifest.Icon,
		Enabled: !row.SwitchedOff, Blocked: row.Blocked, Settings: len(tenantFields(p.Manifest))}
	if p.Manifest.tenantSetup() {
		a.Setup = &TenantAppSetup{View: p.Manifest.Setup.View}
		if row.SetupDoneAt > 0 {
			at := time.Unix(row.SetupDoneAt, 0).UTC()
			a.Setup.DoneAt = &at
		}
	}
	return a
}

// tenantSetup reports whether the app asks each tenant its setup questions.
func (m *Manifest) tenantSetup() bool {
	return m != nil && m.Setup != nil && m.Setup.TenantScoped && m.Setup.View != ""
}

// TenantApps lists the apps of one tenant, by name.
func (r *Registry) TenantApps(ctx context.Context, tenant int64) ([]TenantApp, error) {
	rows, err := r.opts.Store.ListAppsOfTenant(ctx, tenant)
	if err != nil {
		return nil, err
	}
	byID := map[int64]model.AppPluginTenant{}
	for _, row := range rows {
		byID[row.PluginID] = row
	}
	out := []TenantApp{}
	for _, p := range r.All() {
		if p.offeredToTenants() {
			out = append(out, r.tenantAppOf(p, byID[p.Row.ID]))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// tenantTarget is the app a tenant's door names, and the tenant's row for it.
func (r *Registry) tenantTarget(ctx context.Context, tenant int64, app string) (*Installed, model.AppPluginTenant, error) {
	p, ok := r.ByName(app)
	if !ok || !p.offeredToTenants() || !r.opts.MultiTenant || tenant <= 0 || r.tenantKey(ctx, tenant) != tenant {
		return nil, model.AppPluginTenant{}, installErr(ErrCodeNotFound, "no such app")
	}
	row, err := r.opts.Store.GetAppTenant(ctx, p.Row.ID, tenant)
	return p, row, err
}

// TenantApp answers one app with a tenant's settings.
func (r *Registry) TenantApp(ctx context.Context, tenant int64, app string) (*TenantAppDetail, error) {
	p, row, err := r.tenantTarget(ctx, tenant, app)
	if err != nil {
		return nil, err
	}
	out := &TenantAppDetail{TenantApp: r.tenantAppOf(p, row), Fields: []TenantField{}}
	if out.Settings == 0 {
		return out, nil
	}
	platform, err := r.openSettings(ctx, p, 0)
	if err != nil {
		return nil, err
	}
	now, err := r.openSettings(ctx, p, tenant)
	if err != nil {
		return nil, err
	}
	own, locked, err := r.tenantValues(ctx, p, tenant)
	if err != nil {
		return nil, err
	}
	shown := map[string]bool{}
	for _, f := range tenantFields(p.Manifest) {
		shown[f.Key] = true
	}
	for _, f := range tenantFields(p.Manifest) {
		// A condition on a field the tenant is not shown is answered here,
		// by what holds for it now.
		if c := f.ShowWhen; c != nil && !shown[c.Key] {
			if !conditionHolds(c, now) {
				continue
			}
			f.ShowWhen = nil
		}
		if c := f.RequiredWhen; c != nil && !shown[c.Key] {
			f.Required = f.Required || conditionHolds(c, now)
			f.RequiredWhen = nil
		}
		t := TenantField{Field: f, Locked: locked[f.Key]}
		t.Value, t.Own = own[f.Key]
		t.Inherited, t.InheritedSet = platform[f.Key]
		if f.Secret {
			if t.Own {
				t.Value = secretMask
			}
			// What the app is given (overlayTenant), not what the operator set.
			t.InheritedSet = !t.Own && now[f.Key] != ""
			t.Inherited = ""
		}
		out.Fields = append(out.Fields, t)
	}
	return out, nil
}

func conditionHolds(c *wire.Condition, vals map[string]string) bool {
	for _, want := range c.Equals {
		if vals[c.Key] == want {
			return true
		}
	}
	return false
}

// PutTenantSettings changes a tenant's own values: a key given a value gets
// it, a key given nil goes back to the operator's, a key not named stays. The
// whole save is refused - nothing stored - when it names a setting that is
// not the tenant's to change or one that is locked, or when a value does not
// fit its field (*SettingError).
func (r *Registry) PutTenantSettings(ctx context.Context, tenant int64, app string, values map[string]*string) error {
	p, row, err := r.tenantTarget(ctx, tenant, app)
	if err != nil {
		return err
	}
	if r.opts.Demo {
		return installErr(ErrCodeDemo, "app plugins cannot be changed on the demo instance")
	}
	if row.Blocked {
		return installErr(ErrCodeTenantBlocked, "the platform operator switched this app off for the tenant")
	}
	locked, err := r.opts.Store.GetAppSettingLocks(ctx, p.Row.ID)
	if err != nil {
		return err
	}
	fields := map[string]wire.Field{}
	for _, f := range tenantFields(p.Manifest) {
		fields[f.Key] = f
	}
	set, drop := map[string]string{}, []string{}
	for key, v := range values {
		f, ok := fields[key]
		if !ok {
			return installErr(ErrCodeNotTenantSetting, "the setting "+clip(key, 80)+" is not the tenant's to change")
		}
		if locked[key] {
			return installErr(ErrCodeSettingLocked, "the platform operator keeps the setting "+key)
		}
		switch {
		case v == nil, f.Secret && *v == "":
			drop = append(drop, key)
		case f.Secret && *v == secretMask:
			// As it is.
		default:
			if prob := CheckSetting(f, *v); prob != nil {
				return &SettingError{FieldProblem: *prob}
			}
			if !f.Secret {
				set[key] = *v
				continue
			}
			if !r.box.Enabled() {
				return installErr(ErrCodeManifestInvalid, "secret settings need FILEX_SECRET_KEY to be stored")
			}
			sealed, err := r.box.SealFor(*v, tenantSecretAAD(p.Row.ID, tenant, key))
			if err != nil {
				return err
			}
			set[key] = sealed
		}
	}
	if err := r.opts.Store.PutAppTenantSettings(ctx, p.Row.ID, tenant, set, drop); err != nil {
		return err
	}
	r.forgetSettings(p.Row.Name)
	return nil
}

// SetTenantEnabled is a tenant's own switch on an app.
func (r *Registry) SetTenantEnabled(ctx context.Context, tenant int64, app string, on bool) error {
	p, row, err := r.tenantTarget(ctx, tenant, app)
	if err != nil {
		return err
	}
	if r.opts.Demo {
		return installErr(ErrCodeDemo, "app plugins cannot be changed on the demo instance")
	}
	if row.Blocked {
		return installErr(ErrCodeTenantBlocked, "the platform operator switched this app off for the tenant")
	}
	if err := r.opts.Store.SetAppTenantOff(ctx, p.Row.ID, tenant, !on); err != nil {
		return err
	}
	r.tenantSwitched(ctx, p, tenant)
	return nil
}

// tenantSwitched makes a change of a tenant's switch count at once here: the
// kept settings of visits are read again, the streams of a tenant the app is
// now off for end, and that tenant's open pages list their apps again.
func (r *Registry) tenantSwitched(ctx context.Context, p *Installed, tenant int64) {
	r.forgetSettings(p.Row.Name)
	r.appsChangedIn(tenant)
	r.media().endOff(ctx, p.Row.ID)
}

// ── A tenant's own setup ───────────────────────────────────────────────────

// TenantSetupView answers one event of the app's setup view for a tenant.
// What the app keeps goes into the tenant's data scope; a write to the `app`
// scope, which every tenant reads, is refused (appScopeWrite).
func (r *Registry) TenantSetupView(ctx context.Context, tenant int64, app string, actor *model.User, locale string, in wire.ViewEventInput) (*wire.Surface, *TenantAppSetup, error) {
	p, row, err := r.tenantTarget(ctx, tenant, app)
	if err != nil {
		return nil, nil, err
	}
	if !p.Manifest.tenantSetup() {
		return nil, nil, ErrNoSetup
	}
	if r.opts.Demo {
		return nil, nil, installErr(ErrCodeDemo, "app plugins cannot be changed on the demo instance")
	}
	if row.Blocked {
		return nil, nil, installErr(ErrCodeTenantBlocked, "the platform operator switched this app off for the tenant")
	}
	c, err := p.running()
	if err != nil {
		return nil, nil, err
	}
	s, err := r.callSetupView(ctx, p, c, actor, locale, in, func(sc *Scope) {
		sc.setTenant(tenant)
		sc.tenantSetup = true
	})
	if err != nil {
		return nil, nil, err
	}
	if s.Done {
		row.SetupDoneAt = time.Now().Unix()
		if err := r.opts.Store.SetAppTenantSetupDone(ctx, p.Row.ID, tenant, row.SetupDoneAt); err != nil {
			return nil, nil, err
		}
	}
	return s, r.tenantAppOf(p, row).Setup, nil
}

// appScopeWrite refuses a write to the data every tenant reads from a call
// that is one tenant's setup.
func (s *Scope) appScopeWrite(scope string) error {
	if s.tenantSetup && scope == wire.DataApp {
		return hostErr(wire.ErrPermissionDenied, "a tenant's setup keeps its answers in the tenant scope")
	}
	return nil
}

// ── The operator's side ────────────────────────────────────────────────────

// AppTenantRow is one tenant on the operator's Tenants section of an app.
type AppTenantRow struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Allowed is the operator's word, Enabled the tenant's own switch.
	Allowed bool `json:"allowed"`
	Enabled bool `json:"enabled"`
	// Own names the settings the tenant has its own value of - the keys,
	// never a value.
	Own []string `json:"own"`
	// SetupDoneAt: when the tenant finished the app's setup for itself.
	SetupDoneAt *time.Time `json:"setup_done_at,omitempty"`
}

// TenantSettingRow is a setting a tenant may have its own value of.
type TenantSettingRow struct {
	Key    string     `json:"key"`
	Field  wire.Field `json:"field"`
	Locked bool       `json:"locked"`
	// Withheld: a locked secret that is NOT given to every tenant, because a
	// setting that may hold an address is open beside it: a tenant with an
	// address of its own gets none of the operator's secrets (overlayTenant).
	Withheld bool `json:"withheld,omitempty"`
}

// AppTenantsAnswer is GET /api/admin/app-plugins/{id}/tenants.
type AppTenantsAnswer struct {
	// MultiTenant false: a single-tenant install; there is nothing here.
	MultiTenant bool               `json:"multi_tenant"`
	Settings    []TenantSettingRow `json:"settings"`
	Setup       bool               `json:"setup"`
	Tenants     []AppTenantRow     `json:"tenants"`
}

// AppTenants answers how an app stands in every tenant.
func (r *Registry) AppTenants(ctx context.Context, id int64) (*AppTenantsAnswer, error) {
	p, ok := r.ByID(id)
	if !ok {
		return nil, installErr(ErrCodeNotFound, "no such plugin")
	}
	out := &AppTenantsAnswer{MultiTenant: r.opts.MultiTenant, Settings: []TenantSettingRow{}, Tenants: []AppTenantRow{}}
	// A language pack's words are the install's: no tenant has its own.
	if !r.opts.MultiTenant || (!p.HasModule() && p.UI() == nil) {
		out.MultiTenant = false
		return out, nil
	}
	out.Setup = p.Manifest.tenantSetup()
	locked, err := r.opts.Store.GetAppSettingLocks(ctx, id)
	if err != nil {
		return nil, err
	}
	scoped, address := map[string]bool{}, false
	for _, f := range tenantFields(p.Manifest) {
		address = address || (!locked[f.Key] && mayCarryAddress(f))
	}
	for _, f := range tenantFields(p.Manifest) {
		scoped[f.Key] = true
		out.Settings = append(out.Settings, TenantSettingRow{Key: f.Key, Field: f, Locked: locked[f.Key],
			Withheld: f.Secret && locked[f.Key] && address})
	}
	rows, err := r.opts.Store.ListAppTenants(ctx, id)
	if err != nil {
		return nil, err
	}
	byTenant := map[int64]model.AppPluginTenant{}
	for _, row := range rows {
		byTenant[row.TenantID] = row
	}
	keys, err := r.opts.Store.ListAppTenantSettingKeys(ctx, id)
	if err != nil {
		return nil, err
	}
	provs, err := r.opts.Store.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range provs {
		if t.IsSupertenant {
			continue
		}
		row := byTenant[t.ID]
		a := AppTenantRow{ID: t.ID, Name: t.Name, Allowed: !row.Blocked, Enabled: !row.SwitchedOff, Own: []string{}}
		if a.Name == "" {
			a.Name = t.Slug
		}
		for _, k := range keys[t.ID] {
			if scoped[k] {
				a.Own = append(a.Own, k)
			}
		}
		if row.SetupDoneAt > 0 {
			at := time.Unix(row.SetupDoneAt, 0).UTC()
			a.SetupDoneAt = &at
		}
		out.Tenants = append(out.Tenants, a)
	}
	return out, nil
}

// SetTenantAllowed is the operator's word on whether an app runs in a tenant.
func (r *Registry) SetTenantAllowed(ctx context.Context, id, tenant int64, allowed bool) error {
	p, ok := r.ByID(id)
	if !ok {
		return installErr(ErrCodeNotFound, "no such plugin")
	}
	if r.opts.Demo {
		return installErr(ErrCodeDemo, "app plugins cannot be changed on the demo instance")
	}
	if !r.opts.MultiTenant || tenant <= 0 {
		return ErrNoSuchTenant
	}
	if t, err := r.opts.Store.GetProvider(ctx, tenant); err != nil || t == nil || t.IsSupertenant {
		return ErrNoSuchTenant
	}
	if err := r.opts.Store.SetAppTenantBlocked(ctx, id, tenant, !allowed); err != nil {
		return err
	}
	r.tenantSwitched(ctx, p, tenant)
	return nil
}

// PutSettingLocks replaces the settings the operator keeps for every tenant.
// A key that is not a tenant's setting is refused.
func (r *Registry) PutSettingLocks(ctx context.Context, id int64, keys []string) error {
	p, ok := r.ByID(id)
	if !ok {
		return installErr(ErrCodeNotFound, "no such plugin")
	}
	if r.opts.Demo {
		return installErr(ErrCodeDemo, "app plugins cannot be changed on the demo instance")
	}
	scoped := map[string]bool{}
	for _, f := range tenantFields(p.Manifest) {
		scoped[f.Key] = true
	}
	seen, list := map[string]bool{}, []string{}
	for _, k := range keys {
		if !scoped[k] {
			return installErr(ErrCodeNotTenantSetting, "the setting "+clip(k, 80)+" is no tenant's to have its own value of")
		}
		if !seen[k] {
			seen[k] = true
			list = append(list, k)
		}
	}
	if err := r.opts.Store.PutAppSettingLocks(ctx, id, list); err != nil {
		return err
	}
	r.forgetSettings(p.Row.Name)
	return nil
}
