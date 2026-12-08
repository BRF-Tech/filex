package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

// NewAccounts is Admin → Settings → New accounts (task #400): whether people
// may sign up on the sign-in page, and what every account filex opens by
// itself starts with (auth.StartNewAccount).
//
//	GET /api/admin/new-accounts
//	PUT /api/admin/new-accounts  {registration, role, groups, access, folder,
//	                              quota_bytes, role_quotas}
//
// The platform's administrators only: the setting is the install's.
type NewAccounts struct {
	Store db.Store
	// Reg answers whether sign-up can open at all (password sign-in running,
	// a single-tenant install) and whether mail works.
	Reg *Registration
}

// NewNewAccounts builds the handler.
func NewNewAccounts(store db.Store, reg *Registration) *NewAccounts {
	return &NewAccounts{Store: store, Reg: reg}
}

const newAccountsAreInstanceWide = "New accounts are the install's setting"

type registrationSwitches struct {
	Enabled     bool `json:"enabled"`
	Approval    bool `json:"approval"`
	VerifyEmail bool `json:"verify_email"`
}

// newAccountsBody is the GET answer, and what a PUT sends back.
type newAccountsBody struct {
	Registration  registrationSwitches   `json:"registration"`
	MailReady     bool                   `json:"mail_ready"`
	PasswordLogin bool                   `json:"password_login"`
	MultiTenant   bool                   `json:"multi_tenant"`
	Role          string                 `json:"role"`
	Groups        []int64                `json:"groups"`
	Access        []auth.NewAccountGrant `json:"access"`
	// Folder is the folder of its own each new account gets; null: off.
	Folder *auth.NewAccountFolder `json:"folder"`
	// QuotaBytes is the storage quota every new account starts with; 0 is
	// unlimited. RoleQuotas are the roles with a value of their own (GitHub
	// #152, auth.StartingAccess.QuotaFor).
	QuotaBytes int64                      `json:"quota_bytes"`
	RoleQuotas []auth.NewAccountRoleQuota `json:"role_quotas"`
	Summary    newAccountsSummary         `json:"summary"`
}

// Get answers GET /api/admin/new-accounts.
func (h *NewAccounts) Get(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, newAccountsAreInstanceWide) {
		return
	}
	writeJSON(w, http.StatusOK, h.body(r.Context()))
}

func (h *NewAccounts) body(ctx context.Context) newAccountsBody {
	sa := auth.ReadStartingAccess(ctx, h.Store)
	out := newAccountsBody{
		Registration: registrationSwitches{
			Enabled:     auth.RegistrationSetting.Resolve(ctx, h.Store),
			Approval:    auth.RegistrationApprovalSetting.Resolve(ctx, h.Store),
			VerifyEmail: auth.RegistrationVerifySetting.Resolve(ctx, h.Store),
		},
		Role:       wireRole(sa.Role),
		Groups:     sa.Groups,
		Access:     sa.Access,
		Folder:     sa.Folder,
		QuotaBytes: sa.Quota,
		RoleQuotas: sa.RoleQuotas,
		Summary:    summarizeNewAccounts(ctx, h.Store, sa),
	}
	if out.Groups == nil {
		out.Groups = []int64{}
	}
	if out.Access == nil {
		out.Access = []auth.NewAccountGrant{}
	}
	if out.RoleQuotas == nil {
		out.RoleQuotas = []auth.NewAccountRoleQuota{}
	}
	if h.Reg != nil {
		out.MailReady = h.Reg.Mailer.Ready(ctx)
		out.PasswordLogin = h.Reg.localLogin()
		out.MultiTenant = h.Reg.MultiTenant
	}
	return out
}

// wireRole is the role as the page names it: "" for the built-in Standard
// user (what the panel's role pickers call the default).
func wireRole(role string) string {
	if role == model.RoleUser {
		return ""
	}
	return role
}

type newAccountsPut struct {
	Registration *registrationSwitches  `json:"registration"`
	Role         *string                `json:"role"`
	Groups       []int64                `json:"groups"`
	Access       []auth.NewAccountGrant `json:"access"`
	// Folder: absent keeps the own folder as it is, null switches it off, an
	// object ({storage_id, parent}) switches it on there.
	Folder json.RawMessage `json:"folder"`
	// QuotaBytes: absent keeps the quota every new account starts with; 0 is
	// unlimited. RoleQuotas: absent keeps the roles' own values, a list
	// (empty too) replaces them.
	QuotaBytes *int64                     `json:"quota_bytes"`
	RoleQuotas []auth.NewAccountRoleQuota `json:"role_quotas"`
}

// Put answers PUT /api/admin/new-accounts. Everything it holds is saved at
// once; a part left out of the body keeps what is stored.
//
//	400 {error, field, index?, code, message}  a role, group, access, folder
//	    or quota the setting cannot hold (auth.StartingAccessError)
func (h *NewAccounts) Put(w http.ResponseWriter, r *http.Request) {
	if !requireSupertenant(w, r, newAccountsAreInstanceWide) {
		return
	}
	var req newAccountsPut
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
		return
	}
	ctx := r.Context()
	cur := auth.ReadStartingAccess(ctx, h.Store)
	want := cur
	if req.Role != nil {
		want.Role = *req.Role
	}
	if req.Groups != nil {
		want.Groups = req.Groups
	}
	if req.Access != nil {
		want.Access = req.Access
	}
	if req.QuotaBytes != nil {
		want.Quota = *req.QuotaBytes
	}
	if req.RoleQuotas != nil {
		want.RoleQuotas = req.RoleQuotas
	}
	if len(req.Folder) > 0 {
		want.Folder = nil
		if string(bytes.TrimSpace(req.Folder)) != "null" {
			var f auth.NewAccountFolder
			if err := json.Unmarshal(req.Folder, &f); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
				return
			}
			want.Folder = &f
		}
	}
	clean, bad := auth.CleanStartingAccess(ctx, h.Store, want)
	if bad != nil {
		key := "server.new_accounts." + bad.Code
		if bad.Field == "folder" && srvtext.Has(key+"_folder") {
			key += "_folder"
		}
		body := map[string]any{
			"error": bad.English, "field": bad.Field, "code": bad.Code,
			"message": srvtext.Text(requestLang(r), key, nil),
		}
		if bad.Field == "groups" || bad.Field == "access" || bad.Field == "role_quotas" {
			body["index"] = bad.Index
		}
		writeJSON(w, http.StatusBadRequest, body)
		return
	}
	if err := auth.WriteStartingAccess(ctx, h.Store, clean); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if s := req.Registration; s != nil {
		for _, kv := range []struct {
			spec dbsetting.BoolSpec
			v    bool
		}{
			{auth.RegistrationSetting, s.Enabled},
			{auth.RegistrationApprovalSetting, s.Approval},
			{auth.RegistrationVerifySetting, s.VerifyEmail},
		} {
			if err := h.Store.UpsertSetting(ctx, kv.spec.Key, dbsetting.FormatBool(kv.v)); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
		}
	}
	auth.SetAuditTarget(ctx, "setting", "New accounts")
	auth.AddAuditDetail(ctx, "role", clean.Role)
	auth.AddAuditDetail(ctx, "groups", clean.Groups)
	auth.AddAuditDetail(ctx, "access", len(clean.Access))
	if f := clean.Folder; f != nil {
		auth.AddAuditDetail(ctx, "folder_storage_id", f.StorageID)
		auth.AddAuditDetail(ctx, "folder_parent", f.Parent)
	} else {
		auth.AddAuditDetail(ctx, "folder", false)
	}
	auth.AddAuditDetail(ctx, "quota_bytes", clean.Quota)
	if len(clean.RoleQuotas) > 0 {
		rq := map[string]int64{}
		for _, q := range clean.RoleQuotas {
			rq[q.Role] = q.QuotaBytes
		}
		auth.AddAuditDetail(ctx, "role_quotas", rq)
	}
	if s := req.Registration; s != nil {
		auth.AddAuditDetail(ctx, "registration", s.Enabled)
		auth.AddAuditDetail(ctx, "registration_approval", s.Approval)
		auth.AddAuditDetail(ctx, "registration_verify_email", s.VerifyEmail)
	}
	writeJSON(w, http.StatusOK, h.body(ctx))
}

// ── What a new account starts with, in words the pages can show ───────────

type summaryRole struct {
	// Kind is "builtin" (Value user or viewer) or "custom" (ID, Name).
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
	ID    int64  `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
}

type summaryGroup struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type summaryAccess struct {
	StorageID   int64  `json:"storage_id"`
	StorageName string `json:"storage_name"`
	Path        string `json:"path"`
	Level       string `json:"level"`
}

// summaryFolder is the own folder: made under Parent of the storage.
type summaryFolder struct {
	StorageID   int64  `json:"storage_id"`
	StorageName string `json:"storage_name"`
	Parent      string `json:"parent"`
}

// summaryQuota is the storage quota a new account starts with: Bytes for
// every new account (0: unlimited), and the roles with a value of their own,
// by name. A custom role removed since is left out, as QuotaFor never meets
// it.
type summaryQuota struct {
	Bytes int64              `json:"bytes"`
	Roles []summaryRoleQuota `json:"roles"`
}

type summaryRoleQuota struct {
	// Role is "builtin" (Value admin, user or viewer) or "custom" (ID, Name).
	Role  summaryRole `json:"role"`
	Bytes int64       `json:"bytes"`
}

// newAccountsSummary is what a new account starts with as it stands now -
// what StartNewAccount would give: a role, group or storage removed since the
// setting was saved is left out, as it would be - and the warning the pages
// show when that is no storage at all.
type newAccountsSummary struct {
	Role   summaryRole     `json:"role"`
	Groups []summaryGroup  `json:"groups"`
	Access []summaryAccess `json:"access"`
	// Folder is the folder of its own a new account gets; null: none.
	Folder *summaryFolder `json:"folder"`
	// Quota is the storage quota it starts with.
	Quota summaryQuota `json:"quota"`
	// RBACStorages counts the storages with per-item access control on: a
	// new account reaches them only through a group or an access given here
	// (or an administrator's grant later).
	RBACStorages int `json:"rbac_storages"`
	// Warn: no group, no access and no own folder, while RBACStorages > 0 -
	// a new account starts with no storage, the empty page of GitHub
	// discussion #148.
	Warn bool `json:"warn"`
}

func summarizeNewAccounts(ctx context.Context, store db.Store, sa auth.StartingAccess) newAccountsSummary {
	out := newAccountsSummary{
		Role: summaryRole{Kind: "builtin", Value: model.RoleUser}, Groups: []summaryGroup{}, Access: []summaryAccess{},
		Quota: summaryQuota{Bytes: sa.Quota, Roles: []summaryRoleQuota{}},
	}
	if store == nil {
		return out
	}
	for _, rq := range sa.RoleQuotas {
		role := summaryRole{Kind: "builtin", Value: rq.Role}
		if id, custom := auth.CustomRoleID(rq.Role); custom {
			rule, err := store.GetPermissionRule(ctx, id)
			if err != nil || rule == nil {
				continue
			}
			role = summaryRole{Kind: "custom", ID: rule.ID, Name: rule.Name}
		}
		out.Quota.Roles = append(out.Quota.Roles, summaryRoleQuota{Role: role, Bytes: rq.QuotaBytes})
	}
	switch id, custom := auth.CustomRoleID(sa.Role); {
	case custom:
		if rule, err := store.GetPermissionRule(ctx, id); err == nil && rule != nil && rule.Enabled {
			out.Role = summaryRole{Kind: "custom", ID: rule.ID, Name: rule.Name}
		}
	case sa.Role == model.RoleViewer:
		out.Role.Value = model.RoleViewer
	}
	for _, id := range sa.Groups {
		if g, err := store.GetGroup(ctx, id); err == nil && auth.StartingGroupAllowed(g) {
			out.Groups = append(out.Groups, summaryGroup{ID: g.ID, Name: g.Name})
		}
	}
	storages, err := store.ListStorages(ctx)
	if err != nil {
		return out
	}
	byID := map[int64]*model.Storage{}
	for _, st := range storages {
		byID[st.ID] = st
		if st.RBACEnabled {
			out.RBACStorages++
		}
	}
	for _, a := range sa.Access {
		if st := byID[a.StorageID]; st != nil && st.RBACEnabled {
			out.Access = append(out.Access, summaryAccess{StorageID: st.ID, StorageName: st.Name, Path: a.Path, Level: a.Level})
		}
	}
	if f := sa.Folder; f != nil {
		if st := byID[f.StorageID]; st != nil && st.RBACEnabled {
			out.Folder = &summaryFolder{StorageID: st.ID, StorageName: st.Name, Parent: f.Parent}
		}
	}
	out.Warn = len(out.Groups) == 0 && len(out.Access) == 0 && out.Folder == nil && out.RBACStorages > 0
	return out
}

// newAccountsSummaryFor is the summary the Identity providers page shows.
func newAccountsSummaryFor(ctx context.Context, store db.Store) newAccountsSummary {
	return summarizeNewAccounts(ctx, store, auth.ReadStartingAccess(ctx, store))
}
