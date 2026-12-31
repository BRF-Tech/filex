package notify

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

var declaredEvent = regexp.MustCompile(`(?m)^\s*(Event\w+)\s+EventType\s*=\s*"([^"]+)"`)

// Every event says where a click on it goes, or why it goes nowhere. A new one
// in event.go is red here until it is decided in place.go.
func TestEveryEventHasAPlace(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(backendRoot(t), "internal", "notify", "event.go"))
	require.NoError(t, err)
	declared := map[EventType]string{}
	for _, m := range declaredEvent.FindAllStringSubmatch(string(src), -1) {
		declared[EventType(m[2])] = m[1]
	}
	require.Greater(t, len(declared), 45, "event.go is not read as it was")
	for event, name := range declared {
		p, placed := places[event]
		why, excused := placeless[event]
		switch {
		case !placed && !excused:
			t.Errorf("%s (%s) has no place: say in place.go where a click on it goes", name, event)
		case placed && excused:
			t.Errorf("%s (%s) has a place and an excuse for having none", name, event)
		case placed && p.own == nil && p.panel == nil:
			t.Errorf("%s (%s) is listed with nowhere to go", name, event)
		case excused && len(why) < 20:
			t.Errorf("%s (%s) is excused without a reason", name, event)
		}
	}
	for event := range places {
		assert.Contains(t, declared, event, "a place for an event nobody declares")
	}
	// An administrators' alarm leads to the panel: its reader has no other door.
	for _, event := range operatorEvents {
		require.NotNil(t, places[event].panel, "%s", event)
	}
}

func facts(t *testing.T, meta string) rowFacts {
	t.Helper()
	require.True(t, json.Valid([]byte(meta)), meta)
	return factsOf(json.RawMessage(meta))
}

func TestPanelPlace(t *testing.T) {
	for _, tc := range []struct {
		event        EventType
		meta         string
		page, record string
	}{
		{EventAppUpdateAvailable, `{"plugin":"sign","version":"1.2.0"}`, "app", "sign"},
		{EventAppUpdated, `{}`, "app", ""},
		{EventPluginRequested, `{"plugin":"sign","request_id":12}`, "plugin-requests", "12"},
		{EventPluginUpdateAvailable, `{"plugin":"dropbox"}`, "storage-plugins", ""},
		{EventUpdateAvailable, `{"version":"9.9.9"}`, "updates", ""},
		{EventReplicaFail, `{"storage_id":3,"path":"a/b"}`, "replica", ""},
		{EventReplicaStatusReport, `{"failed_paths":["a","b"]}`, "replica-report", ""},
		{EventPrimaryReadFail, `{"storage_id":3,"path":"a/b"}`, "storages", "3"},
		{EventPrimaryReadFail, `{"path":"a/b"}`, "replica", ""},
		{EventQuotaFull, `{"node":{"storage_id":4}}`, "storages", "4"},
		{EventQuotaNearFull, `{}`, "storage-space", ""},
		{EventDiskFull, `{}`, "storage-space", ""},
		{EventAuthProviderDown, `{"provider":"corp-sso"}`, "auth-providers", "corp-sso"},
		{EventFileDamaged, `{"count":3}`, "protection", ""},
		{EventRuleApprovalRequested, `{"rule_id":7}`, "rules", "7"},
		{EventE2ERequestCreated, `{"request_id":8}`, "encryption", "8"},
		// A record an address cannot carry is left out, not escaped into one.
		{EventAppUpdated, `{"plugin":"../users"}`, "app", ""},
		{EventAuthProviderDown, `{"provider":"a/b?x=1"}`, "auth-providers", ""},
		// A digest of one is that one.
		{EventNotificationDigest, `{"count":1,"item":{"event":"plugin_requested","meta":{"request_id":5}}}`, "plugin-requests", "5"},
		// Several alarms about one page, and about different ones.
		{EventNotificationDigest, `{"count":3,"other":{"app_updated":1,"app_update_failed":2}}`, "app", ""},
		{EventNotificationDigest, `{"count":2,"other":{"app_updated":1,"replica_fail":1}}`, "notifications", ""},
	} {
		got := panelPlace(tc.event, facts(t, tc.meta))
		require.NotNil(t, got, "%s %s", tc.event, tc.meta)
		assert.Equal(t, Target{Kind: TargetAdmin, ID: tc.page, Record: tc.record}, *got, "%s %s", tc.event, tc.meta)
		assert.Contains(t, panelPages, got.ID)
	}
	// An app cannot send anybody into the panel, whatever facts it adds.
	assert.Nil(t, panelPlace(EventPluginNotice, facts(t, `{"plugin":"evil","request_id":1,"target":"admin","kind":4}`)))
	// A digest that names a folder opens the folder.
	assert.Nil(t, panelPlace(EventNotificationDigest,
		facts(t, `{"count":2,"groups":[{"storage":"docs","path":"a"}],"other":{"app_updated":1}}`)))
}

func TestDigestPlace(t *testing.T) {
	at := func(meta string) Target { return *placeOf(EventNotificationDigest, facts(t, meta)) }
	assert.Equal(t, Target{Kind: TargetDir, Storage: "docs", Path: "most"},
		at(`{"count":5,"groups":[{"storage":"docs","path":"most"},{"storage":"docs","path":"less"}]}`))
	assert.Equal(t, Target{Kind: TargetDir, Storage: "docs", Path: "plain"},
		at(`{"count":5,"groups":[{"storage":"docs","path":"x/ciphertext","encrypted":true,"e2e_root":"docs://x"},{"storage":"docs","path":"plain"}]}`))
	assert.Equal(t, Target{Kind: TargetDir, Storage: "docs", Path: "x"},
		at(`{"count":5,"groups":[{"storage":"docs","path":"x/ciphertext","encrypted":true,"e2e_root":"docs://x"}]}`))
	assert.Equal(t, Target{Kind: TargetSettings, ID: "rules"},
		at(`{"count":2,"other":{"rule.paused":1,"rule.notice":1}}`))
	assert.Equal(t, Target{Kind: TargetSettings, ID: "notifications"},
		at(`{"count":2,"other":{"plugin.notice":2}}`))
}

// Who may be given which page: the panel's own menu (web adminNav.ts `only`).
func TestPanelReaders(t *testing.T) {
	for page := range panelPages {
		assert.False(t, MemberBell.opensPage(page), page)
	}
	for _, page := range []string{pageApp, pagePluginRequests, pageUpdates, pageReplica, pageProtection, pageTenants} {
		assert.False(t, TenantAdminBell.opensPage(page), page)
	}
	for _, page := range []string{pageRules, pageEncryption, pageMyTenant, pageStorages} {
		assert.True(t, TenantAdminBell.opensPage(page), page)
	}
	assert.True(t, AdminBell.opensPage(pageApp))
	assert.False(t, AdminBell.opensPage(pageTenants), "a single-tenant install has no tenants page")
	assert.True(t, PlatformAdminBell.opensPage(pageTenants))
	assert.False(t, AdminBell.opensPage("https://evil.example"))

	row := func() *model.Notification {
		return &model.Notification{Panel: &Target{Kind: TargetAdmin, ID: pageMyTenant}}
	}
	n := row()
	ShowPanel(TenantAdminBell, []*model.Notification{n})
	assert.Equal(t, pageMyTenant, n.Target.ID)
	n = row()
	ShowPanel(PlatformAdminBell, []*model.Notification{n})
	assert.Equal(t, pageTenants, n.Target.ID)
	n = row()
	ShowPanel(AdminBell, []*model.Notification{n})
	assert.Nil(t, n.Target)
	assert.False(t, *n.Opens)
}
