package handlers

import (
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/rules"
)

// What a client is told about each MCP tool before it calls it: the title and
// the annotations of the MCP specification (readOnlyHint, destructiveHint,
// idempotentHint, openWorldHint). A client decides by them which calls to run
// without asking the person, so a wrong one is worse than none: every tool has
// a row here, and TestToolHints_* fails for one that has not.

// toolHints are the annotations of one tool, as flags. None set = it adds
// something, and adds it again when it is called again.
type toolHints uint8

const (
	// hintRead: the call changes nothing (readOnlyHint).
	hintRead toolHints = 1 << iota
	// hintLoses: it may replace, remove, move away or stop something that is
	// there (destructiveHint), also where a version or the trash still has it.
	// The caller's own star and read marks do not count.
	hintLoses
	// hintRepeats: the same call again changes nothing more (idempotentHint).
	hintRepeats
	// hintOutside: it reaches past filex and its storages - a public link, an
	// app, a service somewhere else (openWorldHint).
	hintOutside
)

type toolHint struct {
	title string
	hints toolHints
}

// mcpToolHints is every MCP tool, file and admin.
var mcpToolHints = map[string]toolHint{
	// Core.
	"file_root":          {"Show what this key can reach", hintRead},
	"file_list":          {"List a folder", hintRead},
	"file_info":          {"Get a file's or folder's metadata", hintRead},
	"file_read":          {"Read a file", hintRead},
	"file_write":         {"Create or replace a file", hintLoses},
	"file_upload_ticket": {"Get an upload URL for a local file", hintLoses | hintOutside},
	"file_delete":        {"Delete a file or folder", hintLoses | hintRepeats},
	"file_move":          {"Move or rename a file or folder", hintLoses},
	"file_mkdir":         {"Create a folder", hintRepeats},
	"file_search":        {"Search files and folders", hintRead},
	"file_tags":          {"Read or set tags", hintLoses | hintRepeats},
	"file_share":         {"Make a public download link", hintOutside},
	"file_unshare":       {"Stop a public link", hintLoses | hintRepeats | hintOutside},
	"file_zip":           {"Pack into a ZIP", hintLoses},
	"file_unzip":         {"Unpack a ZIP", hintLoses},

	// Copies, apps, the queue.
	"file_copy":    {"Copy a file or folder", 0},
	"app_actions":  {"List app actions for a file", hintRead},
	"app_run":      {"Run an app action", hintLoses | hintOutside},
	"file_convert": {"Convert a file", hintOutside},
	"ops_list":     {"List your queued operations", hintRead},
	"op_get":       {"Get one operation's state", hintRead},
	"op_cancel":    {"Cancel an operation", hintLoses | hintRepeats},

	// Trash, versions, archives, links.
	"trash_list":           {"List the trash", hintRead},
	"trash_restore":        {"Restore from the trash", 0},
	"file_versions":        {"List a file's versions", hintRead},
	"file_version_restore": {"Restore a file version", hintLoses},
	"file_snapshot":        {"Save a version now", 0},
	"archive_create":       {"Create an archive", 0},
	"archive_extract":      {"Extract an archive", hintLoses},
	"share_list":           {"List your public links", hintRead},
	"file_request_create":  {"Make a public upload link", hintOutside},

	// The bell, stars, comments, permissions.
	"notifications_list":     {"List your notifications", hintRead},
	"notification_read":      {"Mark notifications read", hintRepeats},
	"file_star":              {"Star or unstar an item", hintRepeats},
	"file_comments":          {"List comments", hintRead},
	"file_comment_add":       {"Add a comment", 0},
	"file_comment_delete":    {"Delete a comment", hintLoses | hintRepeats},
	"file_permissions":       {"List who has access", hintRead},
	"file_permission_users":  {"Find people to grant access", hintRead},
	"file_permission_set":    {"Grant access", hintLoses | hintRepeats},
	"file_permission_revoke": {"Revoke access", hintLoses | hintRepeats},

	// Rules.
	"rules_list":   {"List your rules", hintRead},
	"rule_preview": {"Preview a rule", hintRead},
	"rule_save":    {"Create or change a rule", hintLoses},
	"rule_state":   {"Enable, pause or run a rule", hintLoses},
	"rule_delete":  {"Delete a rule", hintLoses | hintRepeats},
	"rule_runs":    {"List what a rule did", hintRead},

	// Overview, settings, people.
	"admin_dashboard":            {"Admin dashboard", hintRead},
	"admin_settings_get":         {"Get instance settings", hintRead},
	"admin_settings_update":      {"Change instance settings", hintLoses | hintRepeats},
	"admin_settings_set":         {"Set one instance setting", hintLoses | hintRepeats},
	"admin_users_list":           {"List users", hintRead},
	"admin_users_get":            {"Get a user", hintRead},
	"admin_users_create":         {"Create a user", 0},
	"admin_users_update":         {"Change a user", hintLoses | hintRepeats},
	"admin_users_delete":         {"Delete a user", hintLoses | hintRepeats},
	"admin_users_reset_password": {"Reset a user's password", hintLoses},

	// Storages and syncs.
	"admin_storages_list":             {"List storages", hintRead},
	"admin_storages_get":              {"Get a storage", hintRead},
	"admin_storages_create":           {"Create a storage", 0},
	"admin_storages_update":           {"Change a storage", hintLoses | hintRepeats},
	"admin_storages_delete":           {"Delete a storage", hintLoses | hintRepeats},
	"admin_storages_sync":             {"Sync a storage now", 0},
	"admin_storages_sync_runs":        {"List a storage's sync runs", hintRead},
	"admin_storages_drift":            {"Get a storage's drift report", hintRead},
	"admin_storages_watch":            {"Get a storage's watch keys", hintRead},
	"admin_storages_watch_key_create": {"Create a watch key", 0},
	"admin_storages_watch_key_delete": {"Revoke a watch key", hintLoses | hintRepeats},
	"admin_storages_order":            {"Set the storage order", hintLoses | hintRepeats},
	"admin_storages_test":             {"Test a storage connection", hintRepeats | hintOutside},
	"admin_sync_runs_list":            {"List sync runs", hintRead},
	"admin_sync_runs_get":             {"Get a sync run", hintRead},

	// Links and trash.
	"admin_shares_list":          {"List all public links", hintRead},
	"admin_shares_revoke":        {"Revoke a public link", hintLoses | hintRepeats | hintOutside},
	"admin_shares_delete":        {"Delete a public link's record", hintLoses | hintRepeats | hintOutside},
	"admin_trash_list":           {"List the trash (admin)", hintRead},
	"admin_trash_restore":        {"Restore from the trash (admin)", 0},
	"admin_trash_empty":          {"Empty the trash", hintLoses | hintRepeats},
	"admin_trash_empty_status":   {"Get trash emptying progress", hintRead},
	"admin_trash_purge":          {"Delete a trash entry for good", hintLoses | hintRepeats},
	"admin_trash_held_list":      {"List held trash folders", hintRead},
	"admin_trash_held_reattach":  {"Put back a held folder's rows", 0},
	"admin_trash_held_discard":   {"Trash a held folder", hintLoses},
	"admin_trash_strays_list":    {"List stray trash files", hintRead},
	"admin_trash_strays_restore": {"Restore stray trash files", 0},
	"admin_trash_strays_delete":  {"Delete stray trash files for good", hintLoses | hintRepeats},
	"admin_trash_purge_batch":    {"Delete trash entries for good", hintLoses | hintRepeats},
	"admin_trash_empty_preview":  {"Preview emptying the trash", hintRead},

	// Search and sign-in.
	"admin_search_stats":               {"Get search index stats", hintRead},
	"admin_search_rebuild":             {"Rebuild the search index", hintLoses},
	"admin_search_settings_get":        {"Get search settings", hintRead},
	"admin_search_settings_update":     {"Change search settings", hintLoses | hintRepeats},
	"admin_auth_providers_list":        {"List sign-in providers", hintRead},
	"admin_auth_providers_update":      {"Change a sign-in provider", hintLoses | hintRepeats | hintOutside},
	"admin_auth_providers_create":      {"Add a sign-in provider", hintOutside},
	"admin_auth_providers_delete":      {"Delete a sign-in provider", hintLoses | hintRepeats},
	"admin_auth_providers_set_tenants": {"Set a sign-in provider's tenants", hintLoses | hintRepeats},
	"admin_auth_providers_test":        {"Test a sign-in provider", hintOutside},
	"admin_login_security_get":         {"Get sign-in limits", hintRead},
	"admin_login_security_update":      {"Change sign-in limits", hintLoses | hintRepeats},
	"admin_login_security_locks":       {"List sign-in locks", hintRead},
	"admin_login_security_unlock":      {"Lift a sign-in lock", hintLoses | hintRepeats},
	"admin_login_security_attempts":    {"List sign-in attempts", hintRead},

	// External services, replicas, the queue.
	"admin_external_list":              {"List external services", hintRead},
	"admin_external_update":            {"Change an external service", hintLoses | hintRepeats},
	"admin_external_test":              {"Test an external service", hintRepeats | hintOutside},
	"admin_replica_rules_list":         {"List replica rules", hintRead},
	"admin_replica_rules_create":       {"Create a replica rule", 0},
	"admin_replica_rules_update":       {"Change a replica rule", hintLoses | hintRepeats},
	"admin_replica_rules_delete":       {"Delete a replica rule", hintLoses | hintRepeats},
	"admin_replica_failures_list":      {"List replica failures", hintRead},
	"admin_replica_failures_count":     {"Count replica failures", hintRead},
	"admin_replica_fix":                {"Retry every replica failure", hintLoses | hintRepeats},
	"admin_replica_fix_one":            {"Retry one replica failure", hintLoses | hintRepeats},
	"admin_replica_links":              {"List replication folders", hintRead},
	"admin_replica_initial_copies":     {"List initial copies", hintRead},
	"admin_replica_report_get":         {"Get the replica report", hintRead},
	"admin_replica_report_run":         {"Make the replica report now", 0},
	"admin_replica_settings_get":       {"Get replica settings", hintRead},
	"admin_replica_settings_update":    {"Change replica settings", hintLoses | hintRepeats},
	"admin_replication_targets_list":   {"List replication targets", hintRead},
	"admin_replication_targets_get":    {"Get a replication target", hintRead},
	"admin_replication_targets_create": {"Create a replication target", 0},
	"admin_replication_targets_update": {"Change a replication target", hintLoses | hintRepeats},
	"admin_replication_targets_delete": {"Delete a replication target", hintLoses | hintRepeats},
	"admin_queue_stats":                {"Get queue counters", hintRead},
	"admin_queue_list":                 {"List queued operations (admin)", hintRead},
	"admin_queue_get":                  {"Get a queued operation (admin)", hintRead},
	"admin_queue_retry":                {"Retry a failed operation", hintLoses},
	"admin_queue_cancel":               {"Cancel a queued operation", hintLoses | hintRepeats},

	// Notifications, audit, access.
	"admin_notifications_list":           {"List all notifications", hintRead},
	"admin_notifications_test":           {"Send a test notification", hintOutside},
	"admin_notifications_webhook_get":    {"Get the notification webhook", hintRead},
	"admin_notifications_webhook_update": {"Set the notification webhook", hintLoses | hintRepeats},
	"admin_notifications_mark_read":      {"Mark a notification read", hintRepeats},
	"admin_webhooks_list":                {"List webhook targets", hintRead},
	"admin_webhooks_create":              {"Add a webhook target", 0},
	"admin_webhooks_update":              {"Change a webhook target", hintLoses | hintRepeats},
	"admin_webhooks_delete":              {"Delete a webhook target", hintLoses | hintRepeats},
	"admin_webhooks_test":                {"Send a test webhook", hintOutside},
	"admin_audit_list":                   {"List the audit log", hintRead},
	"admin_file_activity_list":           {"List file activity", hintRead},
	"admin_grants_list":                  {"List all grants", hintRead},
	"admin_grant_set":                    {"Grant access (admin)", hintLoses | hintRepeats},
	"admin_grant_revoke":                 {"Revoke a person's grant", hintLoses | hintRepeats},
	"admin_group_grant_revoke":           {"Revoke a group's grant", hintLoses | hintRepeats},

	// Protection, archives, AI.
	"admin_protection_get":      {"Get protection settings", hintRead},
	"admin_protection_update":   {"Change protection settings", hintLoses | hintRepeats},
	"admin_archives_get":        {"Get archive settings", hintRead},
	"admin_archives_update":     {"Change archive settings", hintLoses | hintRepeats},
	"admin_archives_test":       {"Test the archive provider", hintRepeats},
	"admin_ai_assistant_get":    {"Get AI assistant settings", hintRead},
	"admin_ai_assistant_update": {"Change AI assistant settings", hintLoses | hintRepeats},
	"admin_ai_assistant_test":   {"Test the AI assistant's provider", hintOutside},
	"admin_ai_search_get":       {"Get AI search settings", hintRead},
	"admin_ai_search_update":    {"Change AI search settings", hintLoses | hintRepeats},
	"admin_ai_search_test":      {"Test the AI search's provider", hintOutside},
	"admin_ai_search_rebuild":   {"Rebuild the AI search index", hintLoses | hintOutside},

	// Plugins and apps.
	"admin_plugins_list":              {"List storage plugins", hintRead},
	"admin_plugin_get":                {"Get a storage plugin", hintRead},
	"admin_plugins_check_updates":     {"Check storage plugins for updates", hintRepeats | hintOutside},
	"admin_app_plugins_list":          {"List apps", hintRead},
	"admin_app_plugin_get":            {"Get an app", hintRead},
	"admin_app_plugin_logs":           {"Get an app's logs", hintRead},
	"admin_app_locks_list":            {"List app locks", hintRead},
	"admin_app_unlock":                {"Lift an app's lock", hintLoses | hintRepeats},
	"admin_file_types_list":           {"List default apps by file type", hintRead},
	"admin_app_plugins_check_updates": {"Check apps for updates", hintRepeats | hintOutside},
	"admin_plugin_request_install":    {"Request a plugin install", hintOutside},
	"admin_plugin_request_upgrade":    {"Request a plugin upgrade", hintOutside},
	"admin_plugin_requests_list":      {"List plugin requests", hintRead},
	"admin_plugin_request_get":        {"Get a plugin request", hintRead},

	// Quotas, uploads, tenants.
	"admin_quota_breakdown":        {"Get a quota's breakdown", hintRead},
	"admin_uploads_list":           {"List running uploads", hintRead},
	"admin_upload_cancel":          {"Cancel an upload", hintLoses | hintRepeats},
	"admin_tenants_list":           {"List tenants", hintRead},
	"admin_tenants_get":            {"Get a tenant", hintRead},
	"admin_tenants_suggest_realm":  {"Suggest a tenant realm", hintRead},
	"admin_tenants_create":         {"Create a tenant", 0},
	"admin_tenants_update":         {"Change a tenant", hintLoses | hintRepeats},
	"admin_tenants_delete":         {"Delete a tenant", hintLoses | hintRepeats},
	"admin_tenants_link_storage":   {"Link a storage to a tenant", hintRepeats},
	"admin_tenants_unlink_storage": {"Unlink a storage from a tenant", hintLoses | hintRepeats},
}

// annotations is the row as the specification's object. destructiveHint and
// openWorldHint default to TRUE in it, so both are always said; for a tool
// that only reads, destructiveHint and idempotentHint mean nothing.
func (h toolHint) annotations() *mcp.ToolAnnotations {
	outside := h.hints&hintOutside != 0
	a := &mcp.ToolAnnotations{Title: h.title, OpenWorldHint: &outside}
	if h.hints&hintRead != 0 {
		a.ReadOnlyHint = true
		return a
	}
	loses := h.hints&hintLoses != 0
	a.DestructiveHint = &loses
	a.IdempotentHint = h.hints&hintRepeats != 0
	return a
}

// mcpInputSchemas are the input schemas with a bound the Go type cannot say.
//
// ⚠ The SDK REFUSES an input that breaks its schema, before the handler sees
// it. A bound belongs here only where the handler refuses everything outside
// it already; where the handler takes more (a limit it clamps, a word it
// reads in any case) the field's description says it instead.
var mcpInputSchemas = map[string]*jsonschema.Schema{
	"file_tags": boundedInput[mcpTagsIn](func(s *jsonschema.Schema) {
		s.Properties["set"].Items.Properties["kind"].Enum = []any{model.TagPersonal, model.TagTeam}
	}),
	"file_permission_set": boundedInput[mcpPermissionSetIn](func(s *jsonschema.Schema) {
		s.Properties["level"].Enum = []any{model.GrantViewer, model.GrantEditor, model.GrantOwner}
	}),
	"archive_create": boundedInput[mcpArchiveCreateIn](func(s *jsonschema.Schema) {
		c := s.Properties["compression"]
		c.Minimum, c.Maximum = jsonschema.Ptr(0.0), jsonschema.Ptr(9.0)
	}),
	"rule_state": boundedInput[mcpRuleStateIn](func(s *jsonschema.Schema) {
		s.Properties["state"].Enum = []any{"enable", "pause", "run"}
	}),
	"rule_save":    boundedInput[mcpRuleSaveIn](boundRule),
	"rule_preview": boundedInput[mcpRulePreviewIn](boundRule),
}

func boundRule(s *jsonschema.Schema) {
	rule := s.Properties["rule"]
	rule.Properties["trigger"].Properties["type"].Enum = []any{model.RuleArrive, model.RuleSchedule}
	rule.Properties["actions"].Items.Properties["type"].Enum = []any{rules.ActTag, rules.ActNotify, rules.ActCopy, rules.ActMove, rules.ActTrash}
}

// boundedInput is the schema the SDK would infer for In, with bound's edits.
func boundedInput[In any](bound func(*jsonschema.Schema)) *jsonschema.Schema {
	s, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err)
	}
	bound(s)
	return s
}

// addTool registers one MCP tool: every one goes through here, so every one
// carries its row of mcpToolHints.
func addTool[In, Out any](srv *mcp.Server, name, desc string, h mcp.ToolHandlerFor[In, Out]) {
	t := &mcp.Tool{Name: name, Description: desc}
	if hint, ok := mcpToolHints[name]; ok {
		t.Annotations = hint.annotations()
	}
	if s, ok := mcpInputSchemas[name]; ok {
		t.InputSchema = s
	}
	mcp.AddTool(srv, t, h)
}
