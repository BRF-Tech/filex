package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/dbsetting"
	"github.com/brf-tech/filex/backend/internal/group"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/perm"
)

// ── What an account filex opens by itself starts with (task #400) ──────────
//
// Since 0.63 a new storage starts with per-item access control on, so an
// account a provider opened at a first sign-in saw an empty page until an
// administrator gave it a storage (GitHub discussion #148). The New accounts
// setting (Admin → Settings → New accounts) is the ONE answer to "what does it
// start with", for every account filex opens by itself:
//
//	open registration on the sign-in page (local accounts)
//	the first sign-in of OIDC, LDAP, PAM, Windows and the header proxy
//	(ProvisionFirstLogin)
//
// Both call StartNewAccount, and nothing else does: an account made on the
// Users page or by an invitation is not given it (the administrator chooses
// its role, groups and access right there) - only its starting quota, below.
// There is no per-provider override: one setting, one rule.
//
// It is five choices, any of them, together:
//
//	role    a built-in level (Standard user, Viewer) or a custom role
//	groups  filex groups the account joins (access comes from the group)
//	access  grants written on the account: a storage, or a folder in one,
//	        at a level
//	folder  a folder of its own, <storage>/<parent>/<uid>, as Owner
//	        (homefolder.go)
//	quota   the storage quota it starts with (GitHub #152): one value for
//	        every new account, and a value of its own for any role; 0 is
//	        unlimited (StartingAccess.QuotaFor)
//
// ⚠ The quota is the one part that also reaches an account an administrator
// makes (the Users page, an invitation, a folder invitation that makes an
// account, the admin API): it is the default those forms fill in and the
// API applies when the request names none (StartingQuota). Everything else
// above is the administrator's to choose there.
//
// ⚠ Precedence of the role: an administrator (the OIDC admin group, the header
// proxy's admin role) keeps Administrator and gets no role; a role the
// person's SSO groups name (a role's "starting role for SSO groups",
// perm.StartingRole) wins over the setting's role; the setting's role is for a
// new account whose groups name none. docs/RBAC.md says it the same way.

// The sign-up switches and the role are seeded from the environment once
// (package dbsetting: the row wins from then on).
var (
	// RegistrationSetting: people may create their own (local) account on
	// the sign-in page. OFF by default.
	RegistrationSetting = dbsetting.BoolSpec{Key: "accounts.registration", EnvVar: "FILEX_REGISTRATION", Default: false}
	// RegistrationApprovalSetting: an account made by sign-up stays switched
	// off until an administrator switches it on (model.DisabledPendingApproval).
	// ON by default.
	RegistrationApprovalSetting = dbsetting.BoolSpec{Key: "accounts.registration_approval", EnvVar: "FILEX_REGISTRATION_APPROVAL", Default: true}
	// RegistrationVerifySetting: a sign-up confirms its e-mail address before
	// the account opens (model.DisabledEmailUnconfirmed) - when SMTP is
	// verified; without working mail nothing can be confirmed and the step is
	// skipped. ON by default.
	RegistrationVerifySetting = dbsetting.BoolSpec{Key: "accounts.registration_verify_email", EnvVar: "FILEX_REGISTRATION_VERIFY_EMAIL", Default: true}
	// NewAccountRoleSetting: the role a new account starts with - "user"
	// (the built-in Standard user, the default), "viewer", or "custom:<id>".
	NewAccountRoleSetting = dbsetting.StringSpec{
		Key: "accounts.new_role", EnvVar: "FILEX_NEW_ACCOUNT_ROLE", Default: model.RoleUser,
		Normalize: normNewAccountRole, Check: checkNewAccountRole,
	}
	// NewAccountQuotaSetting: the storage quota every new account starts
	// with, in bytes; "0" (the default) is unlimited, as users.quota_bytes
	// says it. The variable may carry a unit (ParseQuota: 10GB, 512MiB). A
	// role's own value (NewAccountAccess.RoleQuotas) wins over it.
	NewAccountQuotaSetting = dbsetting.StringSpec{
		Key: "accounts.new_quota", EnvVar: "FILEX_NEW_ACCOUNT_QUOTA", Default: "0",
		Normalize: normQuota, Check: checkQuota,
	}
)

// NewAccountAccessKey is the settings row holding the groups and the access a
// new account starts with (JSON, NewAccountAccess). It names groups and
// storages by id, which only exist once the panel made them, so it has no
// environment seed.
const NewAccountAccessKey = "accounts.new_access"

// NewAccountSettings is the family's seeded settings (server dbSeeders).
func NewAccountSettings() []dbsetting.Seeder {
	return []dbsetting.Seeder{RegistrationSetting, RegistrationApprovalSetting, RegistrationVerifySetting, NewAccountRoleSetting, NewAccountQuotaSetting}
}

// SeedNewAccountSettings writes the first values of the New accounts
// settings on a boot where their rows do not exist yet: the environment
// first, then config.yaml (`auth.registration.*`, `auth.new_account_role`,
// `auth.new_account_quota`) for a setting whose variable is not set. A
// config value equal to the default seeds nothing, so a later release's
// default still reaches the install (search.SeedSettings does the same).
func SeedNewAccountSettings(ctx context.Context, st dbsetting.Store, enabled, approval, verify *bool, role, quota string) {
	dbsetting.SeedAll(ctx, st, NewAccountSettings()...)
	const yaml = "config.yaml auth."
	seed := func(spec dbsetting.BoolSpec, v *bool, key string) {
		if v == nil || *v == spec.Default || os.Getenv(spec.EnvVar) != "" {
			return
		}
		if err := spec.SeedValue(ctx, st, *v, yaml+key); err != nil {
			slog.Warn("auth: seeding a setting from config.yaml failed", slog.String("key", spec.Key), slog.String("err", err.Error()))
		}
	}
	seed(RegistrationSetting, enabled, "registration.enabled")
	seed(RegistrationApprovalSetting, approval, "registration.approval")
	seed(RegistrationVerifySetting, verify, "registration.verify_email")
	if r := normNewAccountRole(role); r != "" && r != NewAccountRoleSetting.Default && os.Getenv(NewAccountRoleSetting.EnvVar) == "" {
		if err := NewAccountRoleSetting.SeedValueFrom(ctx, st, r, yaml+"new_account_role"); err != nil {
			slog.Warn("auth: seeding a setting from config.yaml failed", slog.String("key", NewAccountRoleSetting.Key), slog.String("err", err.Error()))
		}
	}
	if q := normQuota(quota); q != "" && q != NewAccountQuotaSetting.Default && os.Getenv(NewAccountQuotaSetting.EnvVar) == "" {
		if err := NewAccountQuotaSetting.SeedValueFrom(ctx, st, q, yaml+"new_account_quota"); err != nil {
			slog.Warn("auth: seeding a setting from config.yaml failed", slog.String("key", NewAccountQuotaSetting.Key), slog.String("err", err.Error()))
		}
	}
}

// ── The starting quota (GitHub #152) ─────────────────────────────────────

// ParseQuota reads a storage quota as an operator writes it: a byte count
// ("10737418240"), or a number with a unit - decimal kB, MB, GB, TB (the
// panel's GB, 1000-based, so "10GB" here is the panel's "10 GB") or binary
// KiB, MiB, GiB, TiB; case and the space before the unit do not matter. "",
// "0" and "unlimited" are 0: unlimited. A negative or unreadable size is an
// error.
func ParseQuota(raw string) (int64, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "unlimited" {
		return 0, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n < 0 {
			return 0, fmt.Errorf("a quota cannot be negative")
		}
		return n, nil
	}
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if i <= 0 {
		return 0, fmt.Errorf("a quota is a number of bytes, or a number with a unit (10GB, 512MiB)")
	}
	unit, ok := quotaUnits[strings.TrimSpace(s[i:])]
	num, err := strconv.ParseFloat(s[:i], 64)
	if !ok || err != nil || num < 0 {
		return 0, fmt.Errorf("a quota is a number of bytes, or a number with a unit (10GB, 512MiB)")
	}
	bytes := num * float64(unit)
	if bytes >= float64(math.MaxInt64) {
		return 0, fmt.Errorf("a quota that large is not one filex can hold")
	}
	return int64(math.Round(bytes)), nil
}

// quotaUnits are the units ParseQuota reads, lower case.
var quotaUnits = map[string]int64{
	"b": 1,
	"k": 1e3, "kb": 1e3, "m": 1e6, "mb": 1e6, "g": 1e9, "gb": 1e9, "t": 1e12, "tb": 1e12,
	"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30, "tib": 1 << 40,
}

// normQuota is the setting's Normalize: a readable quota is stored as its
// byte count, so the row, the seed and the drift log all say one thing. An
// unreadable one is handed on as typed, for checkQuota to refuse.
func normQuota(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	n, err := ParseQuota(s)
	if err != nil {
		return s
	}
	return strconv.FormatInt(n, 10)
}

func checkQuota(v string) error {
	_, err := ParseQuota(v)
	return err
}

// QuotaRole is the key a role's own starting quota is kept under: "admin",
// "user", "viewer" or "custom:<id>" ("" reads as "user", the built-in
// Standard user).
func QuotaRole(role string) string {
	r := normNewAccountRole(role)
	if r == "" {
		return model.RoleUser
	}
	return r
}

// checkQuotaRole accepts a role a starting quota can be kept for: every
// built-in role (an administrator too - a provider's first sign-in, or the
// Users page, opens one) or a custom role's shape.
func checkQuotaRole(role string) bool {
	if role == model.RoleAdmin {
		return true
	}
	return checkNewAccountRole(role) == nil
}

// QuotaFor is the storage quota, in bytes (0: unlimited), an account that
// starts with role gets: the role's own value of the New accounts setting
// when it has one, else the value for every new account.
//
// ⭐ The ONE rule. StartNewAccount gives it, StartingQuota answers it for
// the forms and the admin API, and the New accounts page shows it; nothing
// re-derives it.
func (sa StartingAccess) QuotaFor(role string) int64 {
	key := QuotaRole(role)
	for _, rq := range sa.RoleQuotas {
		if QuotaRole(rq.Role) == key {
			return rq.QuotaBytes
		}
	}
	return sa.Quota
}

// StartingQuota is QuotaFor of the setting in force: the quota an account
// that starts with role gets. The Users page's form fills it in, and an
// account made by an administrator or an invitation gets it when the request
// names no quota of its own.
func StartingQuota(ctx context.Context, g dbsetting.Getter, role string) int64 {
	return ReadStartingAccess(ctx, g).QuotaFor(role)
}

const customRolePrefix = "custom:"

func normNewAccountRole(raw string) string { return strings.ToLower(strings.TrimSpace(raw)) }

// checkNewAccountRole accepts the role's shape; whether a custom role exists
// is the API's question (ValidateStartingAccess), a seed cannot know it.
func checkNewAccountRole(v string) error {
	switch v {
	case model.RoleUser, model.RoleViewer:
		return nil
	}
	if id, ok := CustomRoleID(v); ok && id > 0 {
		return nil
	}
	return fmt.Errorf("must be user, viewer or custom:<role id>")
}

// CustomRoleID reads "custom:<id>".
func CustomRoleID(v string) (int64, bool) {
	if !strings.HasPrefix(v, customRolePrefix) {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(v, customRolePrefix), 10, 64)
	return id, err == nil
}

// NewAccountGrant is one access a new account starts with: a storage, or a
// folder in it (Path, storage-relative; "" the whole storage), at a level.
type NewAccountGrant struct {
	StorageID int64  `json:"storage_id"`
	Path      string `json:"path"`
	Level     string `json:"level"`
}

// NewAccountFolder is the folder of its own a new account is given: one
// named after the account's uid, made under Parent (storage-relative; "" the
// storage's root) of the storage, given to it as Owner (homefolder.go).
type NewAccountFolder struct {
	StorageID int64  `json:"storage_id"`
	Parent    string `json:"parent"`
}

// NewAccountRoleQuota is a role's own starting quota: an account that starts
// with Role gets QuotaBytes (0: unlimited) instead of the value for every new
// account. Role is "admin", "user", "viewer" or "custom:<id>" (QuotaRole).
type NewAccountRoleQuota struct {
	Role       string `json:"role"`
	QuotaBytes int64  `json:"quota_bytes"`
}

// NewAccountAccess is the stored groups and grants (NewAccountAccessKey), the
// own folder when it is on (nil: off, the default), and the roles that have a
// starting quota of their own. Kept in the one JSON row: a role's quota names
// a custom role by id, which only exists once the panel made it - so, like
// the groups, it has no environment seed, and no table of its own (a column on
// the custom roles would leave the built-in roles out).
type NewAccountAccess struct {
	Groups     []int64               `json:"groups"`
	Access     []NewAccountGrant     `json:"access"`
	Folder     *NewAccountFolder     `json:"folder,omitempty"`
	RoleQuotas []NewAccountRoleQuota `json:"role_quotas,omitempty"`
}

// StartingAccess is everything a new account starts with.
type StartingAccess struct {
	// Role is "user", "viewer" or "custom:<id>".
	Role string
	// Quota is the storage quota every new account starts with, in bytes;
	// 0 is unlimited (NewAccountQuotaSetting). RoleQuotas win over it
	// (QuotaFor).
	Quota int64
	NewAccountAccess
}

// ReadStartingAccess reads the setting in force. An unreadable row of groups
// and access reads as none (and says so in the log): an account opened then
// starts with its role only, which is what it had before the setting existed.
func ReadStartingAccess(ctx context.Context, g dbsetting.Getter) StartingAccess {
	out := StartingAccess{Role: NewAccountRoleSetting.Resolve(ctx, g)}
	// The Check has passed (Resolve answers the default otherwise), so the
	// text reads.
	out.Quota, _ = ParseQuota(NewAccountQuotaSetting.Resolve(ctx, g))
	if g == nil {
		return out
	}
	raw, err := g.GetSetting(ctx, NewAccountAccessKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out.NewAccountAccess); err != nil {
		slog.Warn("auth: the stored starting access of new accounts is not readable; new accounts start with their role only",
			slog.String("key", NewAccountAccessKey), slog.String("err", err.Error()))
		out.NewAccountAccess = NewAccountAccess{}
	}
	return out
}

// StartingAccessError is a choice the setting cannot hold, with what the page
// needs to say it beside the field.
type StartingAccessError struct {
	// Field is "role", "groups", "access", "folder", "quota" or
	// "role_quotas"; Index the row of groups/access/role_quotas.
	Field string
	Index int
	// Code: unknown_role, unknown_group, admin_group, directory_group,
	// unknown_storage, rbac_off, bad_level, bad_path, bad_quota,
	// duplicate_role.
	Code    string
	English string
}

func (e *StartingAccessError) Error() string { return e.Field + ": " + e.English }

// startingGroupBar is why a new account cannot start in g, as a
// StartingAccessError code and its English; "" when it can. ⭐ One rule for
// the setting's save (CleanStartingAccess), the account it opens
// (StartNewAccount) and the summary the pages read (StartingGroupAllowed); the
// card offers exactly the groups it lets through (NewAccountsCard.vue).
//
//   - admin_group: the group makes its members administrators, so a sign-up
//     would open an administrator.
//   - directory_group: a directory sync brought the group in (or brought it in
//     and its directory group is gone, until an administrator keeps it as a
//     filex group). Its members are the directory's to decide; every new
//     account joining it by hand would contradict the directory.
func startingGroupBar(g *model.Group) (code, english string) {
	switch {
	case g.GivesAdmin:
		return "admin_group", "this group makes its members administrators; a new account cannot start in it"
	case g.DirectoryID != "":
		return "directory_group", "this group comes from a directory, whose sync decides its members; a new account cannot start in it"
	}
	return "", ""
}

// StartingGroupAllowed reports whether a new account may start in g
// (startingGroupBar).
func StartingGroupAllowed(g *model.Group) bool {
	if g == nil {
		return false
	}
	code, _ := startingGroupBar(g)
	return code == ""
}

// startingStore is the slice of db.Store the setting and StartNewAccount use.
type startingStore interface {
	dbsetting.Store
	startingRoleStore
	GetUser(ctx context.Context, id int64) (*model.User, error)
	GetPermissionRule(ctx context.Context, id int64) (*model.PermissionRule, error)
	GetGroup(ctx context.Context, id int64) (*model.Group, error)
	AddGroupMember(ctx context.Context, groupID, userID int64) error
	GetStorage(ctx context.Context, id int64) (*model.Storage, error)
	CreateFileGrant(ctx context.Context, g *model.FileGrant) (*model.FileGrant, error)
	GetProvider(ctx context.Context, id int64) (*model.Provider, error)
	ListProviderStorageIDs(ctx context.Context, providerID int64) ([]int64, error)
	SetUserQuota(ctx context.Context, userID int64, bytes int64) error
}

// CleanStartingAccess validates a choice and answers it the way it is stored:
// the role canonical ("" reads as "user"), groups once each, grant paths
// cleaned (acl.CleanRel), every grant once per storage and folder. A group that
// makes its members administrators is refused - a sign-up would open an
// administrator - and so is a group that came from a directory
// (startingGroupBar), and a storage whose per-item access control is off,
// where a grant changes nothing (every account reaches it already). A quota
// is 0 (unlimited) or more; a role's own quota names a role that exists, once.
func CleanStartingAccess(ctx context.Context, store startingStore, in StartingAccess) (StartingAccess, *StartingAccessError) {
	out := StartingAccess{Role: normNewAccountRole(in.Role)}
	if out.Role == "" {
		out.Role = model.RoleUser
	}
	if checkNewAccountRole(out.Role) != nil {
		return out, &StartingAccessError{Field: "role", Code: "unknown_role", English: "the role is not Standard user, Viewer or a custom role"}
	}
	if id, ok := CustomRoleID(out.Role); ok {
		r, err := store.GetPermissionRule(ctx, id)
		if err != nil || r == nil {
			return out, &StartingAccessError{Field: "role", Code: "unknown_role", English: "no custom role has this id"}
		}
	}
	out.Groups = []int64{}
	seen := map[int64]bool{}
	for i, id := range in.Groups {
		if seen[id] {
			continue
		}
		g, err := store.GetGroup(ctx, id)
		if err != nil || g == nil {
			return out, &StartingAccessError{Field: "groups", Index: i, Code: "unknown_group", English: "no group has this id"}
		}
		if code, english := startingGroupBar(g); code != "" {
			return out, &StartingAccessError{Field: "groups", Index: i, Code: code, English: english}
		}
		seen[id] = true
		out.Groups = append(out.Groups, id)
	}
	out.Access = []NewAccountGrant{}
	type spot struct {
		storage int64
		path    string
	}
	have := map[spot]bool{}
	for i, a := range in.Access {
		if !model.ValidGrantLevel(a.Level) {
			return out, &StartingAccessError{Field: "access", Index: i, Code: "bad_level", English: "the level is not viewer, editor or owner"}
		}
		if strings.Contains(a.Path, "\x00") || strings.Contains("/"+strings.ReplaceAll(a.Path, "\\", "/")+"/", "/../") {
			return out, &StartingAccessError{Field: "access", Index: i, Code: "bad_path", English: "the folder is not a path inside the storage"}
		}
		st, err := store.GetStorage(ctx, a.StorageID)
		if err != nil || st == nil {
			return out, &StartingAccessError{Field: "access", Index: i, Code: "unknown_storage", English: "no storage has this id"}
		}
		if !st.RBACEnabled {
			return out, &StartingAccessError{Field: "access", Index: i, Code: "rbac_off", English: "this storage has per-item access control off: every account reaches it already"}
		}
		g := NewAccountGrant{StorageID: st.ID, Path: acl.CleanRel(a.Path), Level: a.Level}
		if have[spot{g.StorageID, g.Path}] {
			continue
		}
		have[spot{g.StorageID, g.Path}] = true
		out.Access = append(out.Access, g)
	}
	if f := in.Folder; f != nil {
		// The own folder: the same refusals as a row of access, beside the
		// folder's own fields.
		if strings.Contains(f.Parent, "\x00") || strings.Contains("/"+strings.ReplaceAll(f.Parent, "\\", "/")+"/", "/../") {
			return out, &StartingAccessError{Field: "folder", Code: "bad_path", English: "the folder is not a path inside the storage"}
		}
		st, err := store.GetStorage(ctx, f.StorageID)
		if err != nil || st == nil {
			return out, &StartingAccessError{Field: "folder", Code: "unknown_storage", English: "no storage has this id"}
		}
		if !st.RBACEnabled {
			return out, &StartingAccessError{Field: "folder", Code: "rbac_off", English: "this storage has per-item access control off: every account reaches it already"}
		}
		out.Folder = &NewAccountFolder{StorageID: st.ID, Parent: acl.CleanRel(f.Parent)}
	}
	if in.Quota < 0 {
		return out, &StartingAccessError{Field: "quota", Code: "bad_quota", English: "a quota is 0 (unlimited) or a number of bytes"}
	}
	out.Quota = in.Quota
	out.RoleQuotas = nil
	quotaFor := map[string]bool{}
	for i, rq := range in.RoleQuotas {
		role := QuotaRole(rq.Role)
		if !checkQuotaRole(role) {
			return out, &StartingAccessError{Field: "role_quotas", Index: i, Code: "unknown_role", English: "the role is not Administrator, Standard user, Viewer or a custom role"}
		}
		if id, ok := CustomRoleID(role); ok {
			if r, err := store.GetPermissionRule(ctx, id); err != nil || r == nil {
				return out, &StartingAccessError{Field: "role_quotas", Index: i, Code: "unknown_role", English: "no custom role has this id"}
			}
		}
		if quotaFor[role] {
			// Two values for one role: which one wins would be a guess.
			return out, &StartingAccessError{Field: "role_quotas", Index: i, Code: "duplicate_role", English: "this role has a quota already"}
		}
		if rq.QuotaBytes < 0 {
			return out, &StartingAccessError{Field: "role_quotas", Index: i, Code: "bad_quota", English: "a quota is 0 (unlimited) or a number of bytes"}
		}
		quotaFor[role] = true
		out.RoleQuotas = append(out.RoleQuotas, NewAccountRoleQuota{Role: role, QuotaBytes: rq.QuotaBytes})
	}
	return out, nil
}

// WriteStartingAccess stores a choice CleanStartingAccess answered.
func WriteStartingAccess(ctx context.Context, store dbsetting.Store, sa StartingAccess) error {
	if err := store.UpsertSetting(ctx, NewAccountRoleSetting.Key, sa.Role); err != nil {
		return err
	}
	if err := store.UpsertSetting(ctx, NewAccountQuotaSetting.Key, strconv.FormatInt(sa.Quota, 10)); err != nil {
		return err
	}
	b, err := json.Marshal(sa.NewAccountAccess)
	if err != nil {
		return err
	}
	return store.UpsertSetting(ctx, NewAccountAccessKey, string(b))
}

// StartNewAccount gives an account filex has just opened by itself what the
// New accounts setting says it starts with: the role (unless it is an
// administrator, or its SSO groups name a starting role, which wins), the
// groups, the access, the own folder, then the storage quota of the role it
// ended up with (QuotaFor: an administrator's, its custom role's, else its
// built-in role's). groups are the groups the provider reported (none for a
// sign-up).
//
// ⭐ The one place this happens: ProvisionFirstLogin (every provider's first
// sign-in) and the sign-up both call it, and nothing else does. Nothing here
// refuses the account: a group or a storage removed since the setting was
// saved, a group a new account may no longer start in (startingGroupBar), or
// one of another tenant, is left out and logged, and the account opens with
// the rest. It returns the account as stored afterwards (its level
// may have moved with a group's role).
func StartNewAccount(ctx context.Context, store startingStore, driver string, u *model.User, groups []string) *model.User {
	if u == nil || store == nil {
		return u
	}
	sa := ReadStartingAccess(ctx, store)
	// The role the quota is picked by: an administrator's, the custom role
	// the account starts with, else its built-in role (read once the groups
	// below may have moved its level).
	quotaRole := ""
	if u.IsAdmin() {
		quotaRole = model.RoleAdmin
	} else if id := startRole(ctx, store, driver, u, groups, sa.Role); id != 0 {
		quotaRole = customRolePrefix + strconv.FormatInt(id, 10)
	}
	joined := false
	for _, id := range sa.Groups {
		g, err := store.GetGroup(ctx, id)
		switch {
		case err != nil || g == nil:
			slog.Warn(driver+": a group new accounts join no longer exists; left out", slog.Int64("group_id", id))
			continue
		case !StartingGroupAllowed(g):
			code, english := startingGroupBar(g)
			slog.Warn(driver+": a group new accounts join cannot take a new account; left out",
				slog.Int64("group_id", id), slog.String("code", code), slog.String("why", english))
			continue
		case !groupForAccount(ctx, store, g, u):
			slog.Info(driver+": a group new accounts join is not of the new account's tenant; left out",
				slog.Int64("group_id", id), slog.Int64("user_id", u.ID))
			continue
		}
		if err := store.AddGroupMember(ctx, g.ID, u.ID); err != nil {
			slog.Warn(driver+": could not put the new account in a group", slog.Int64("group_id", id),
				slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
			continue
		}
		joined = true
	}
	if joined {
		if s, ok := store.(db.Store); ok {
			if err := group.SyncLevels(ctx, s, []int64{u.ID}); err != nil {
				slog.Warn(driver+": could not bring the new account's level in step with its groups",
					slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
			}
		}
	}
	if fresh, err := store.GetUser(ctx, u.ID); err == nil && fresh != nil {
		u = fresh
	}
	for _, a := range sa.Access {
		startGrant(ctx, store, driver, u, a)
	}
	if sa.Folder != nil {
		if s, ok := store.(db.Store); ok {
			owesHomeFolder(ctx, s, driver, u)
		}
	}
	if quotaRole == "" {
		quotaRole = u.Role
	}
	startQuota(ctx, store, driver, u, sa.QuotaFor(quotaRole))
	perm.InvalidateFor(ctx, u.ID)
	return u
}

// startQuota is the quota part of StartNewAccount: a new account is made
// with none (0, unlimited), so only a limit is written.
func startQuota(ctx context.Context, store startingStore, driver string, u *model.User, bytes int64) {
	if bytes <= 0 || u.QuotaBytes == bytes {
		return
	}
	if err := store.SetUserQuota(ctx, u.ID, bytes); err != nil {
		slog.Warn(driver+": could not give the new account its starting quota", slog.Int64("user_id", u.ID),
			slog.Int64("quota_bytes", bytes), slog.String("err", err.Error()))
		return
	}
	u.QuotaBytes = bytes
}

// startRole is the role part of StartNewAccount. It answers the custom role
// the account was given, 0 for none (it keeps a built-in role).
func startRole(ctx context.Context, store startingStore, driver string, u *model.User, groups []string, role string) int64 {
	if len(groups) > 0 {
		rules, err := store.ListPermissionRules(ctx)
		if err != nil {
			slog.Warn(driver+": starting role: list roles", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
		} else if sso := perm.StartingRole(rules, groups, u.ProviderID); sso != nil {
			if giveRole(ctx, store, driver, u, sso) {
				return sso.ID
			}
			return 0
		}
	}
	if id, ok := CustomRoleID(role); ok {
		r, err := store.GetPermissionRule(ctx, id)
		if err != nil || r == nil || !r.Enabled || (r.ProviderID != nil && (u.ProviderID == nil || *u.ProviderID != *r.ProviderID)) {
			slog.Warn(driver+": the role new accounts start with is gone, switched off or of another tenant; the account keeps its built-in role",
				slog.Int64("role_id", id), slog.Int64("user_id", u.ID))
			return 0
		}
		if giveRole(ctx, store, driver, u, r) {
			return r.ID
		}
		return 0
	}
	if role == model.RoleViewer && u.Role != model.RoleViewer {
		if err := store.UpdateUserRole(ctx, u.ID, model.RoleViewer); err != nil {
			slog.Warn(driver+": could not give the new account the Viewer role", slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
			return 0
		}
		u.Role = model.RoleViewer
	}
	return 0
}

// groupForAccount reports whether u may be put in g: a group of u's own
// tenant, or an install-wide group when u is the platform's (or no tenant's)
// account - the rule a group's SSO links follow (group.SyncLinked).
func groupForAccount(ctx context.Context, store startingStore, g *model.Group, u *model.User) bool {
	if !perm.GroupInScope(g, u.ProviderID) {
		return false
	}
	if g.ProviderID != nil || u.ProviderID == nil {
		return true
	}
	p, err := store.GetProvider(ctx, *u.ProviderID)
	return err == nil && p != nil && p.IsSupertenant
}

// startGrant writes one access of the setting on the new account.
func startGrant(ctx context.Context, store startingStore, driver string, u *model.User, a NewAccountGrant) {
	st, err := store.GetStorage(ctx, a.StorageID)
	if err != nil || st == nil {
		slog.Warn(driver+": a storage new accounts start with no longer exists; left out", slog.Int64("storage_id", a.StorageID))
		return
	}
	if !st.RBACEnabled {
		// Every account reaches it already; a grant would change nothing.
		return
	}
	if !storageForAccount(ctx, store, st.ID, u) {
		slog.Info(driver+": a storage new accounts start with is not one the new account's tenant reaches; left out",
			slog.Int64("storage_id", st.ID), slog.Int64("user_id", u.ID))
		return
	}
	level := a.Level
	if u.IsViewer() && level != model.GrantViewer {
		// A viewer account holds viewer grants only (the Grants API's ceiling).
		level = model.GrantViewer
	}
	if _, err := store.CreateFileGrant(ctx, &model.FileGrant{
		StorageID: st.ID, PathPrefix: acl.CleanRel(a.Path), IsDir: true, UserID: u.ID, Level: level,
	}); err != nil {
		slog.Warn(driver+": could not give the new account its starting access", slog.Int64("storage_id", st.ID),
			slog.Int64("user_id", u.ID), slog.String("err", err.Error()))
	}
}

// storageForAccount reports whether u's tenant reaches the storage: any
// storage for the platform's own tenant (and an account of no tenant), the
// storages linked to it for any other.
func storageForAccount(ctx context.Context, store startingStore, storageID int64, u *model.User) bool {
	if u.ProviderID == nil {
		return true
	}
	p, err := store.GetProvider(ctx, *u.ProviderID)
	if err != nil || p == nil {
		return false
	}
	if p.IsSupertenant {
		return true
	}
	ids, err := store.ListProviderStorageIDs(ctx, p.ID)
	if err != nil {
		return false
	}
	for _, id := range ids {
		if id == storageID {
			return true
		}
	}
	return false
}
