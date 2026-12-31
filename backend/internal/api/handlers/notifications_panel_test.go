package handlers_test

// A notice about the panel leads to the page it is about - for whoever can
// open that page, through a client that knows how to.

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

type placedItem struct {
	Event  string                    `json:"event"`
	Target *model.NotificationTarget `json:"target"`
	Opens  bool                      `json:"opens"`
}

// placed is the newest row of an event in a bell; nil when the bell has none.
func placed(t *testing.T, c *http.Client, url string, event notify.EventType) *placedItem {
	t.Helper()
	status, body := mtGet(t, c, url)
	require.Equal(t, http.StatusOK, status, body)
	var page struct {
		Items []placedItem `json:"items"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &page), body)
	for i := range page.Items {
		if page.Items[i].Event == string(event) {
			return &page.Items[i]
		}
	}
	return nil
}

func TestNotifications_APanelNoticeLeadsToItsPage(t *testing.T) {
	f := newMTFix(t, false)
	f.sendNotice(t, notify.Event{Event: notify.EventPluginRequested, Meta: map[string]any{"plugin": "sign", "request_id": 12}})
	f.sendNotice(t, notify.Event{Event: notify.EventAppUpdateAvailable, Meta: map[string]any{"plugin": "sign"}})
	// An emitter cannot hand a page in, so neither can an app through one.
	f.sendNotice(t, notify.Event{Event: notify.EventPluginNotice, Title: "hello",
		Target: &notify.Target{Kind: notify.TargetAdmin, ID: "users"}})

	bell, asks := f.URL+"/api/notifications", f.URL+"/api/notifications?targets=admin"
	for _, url := range []string{asks, f.URL + "/api/admin/notifications?limit=50&targets=admin"} {
		it := placed(t, f.Super, url, notify.EventPluginRequested)
		require.NotNil(t, it, url)
		assert.Equal(t, &model.NotificationTarget{Kind: model.TargetAdmin, ID: "plugin-requests", Record: "12"}, it.Target)
		assert.True(t, it.Opens)
	}
	it := placed(t, f.Super, asks, notify.EventAppUpdateAvailable)
	require.NotNil(t, it)
	assert.Equal(t, &model.NotificationTarget{Kind: model.TargetAdmin, ID: "app", Record: "sign"}, it.Target)

	// A client from before the kind: a plain row, not one that opens nothing.
	it = placed(t, f.Super, bell, notify.EventPluginRequested)
	require.NotNil(t, it)
	assert.Nil(t, it.Target)
	assert.False(t, it.Opens)

	it = placed(t, f.Super, asks, notify.EventPluginNotice)
	require.NotNil(t, it)
	assert.Nil(t, it.Target)
	assert.False(t, it.Opens)

	assert.Nil(t, placed(t, f.A, asks, notify.EventPluginRequested), "a member never reads it")
}

// Rows written before their emitter set a target are followed too.
func TestNotifications_AnOldRowIsFollowed(t *testing.T) {
	f := newMTFix(t, false)
	ctx := context.Background()
	old := func(event notify.EventType, uid *int64, meta map[string]any) {
		raw, err := json.Marshal(meta)
		require.NoError(t, err)
		_, err = f.Store.InsertNotification(ctx, &model.NotificationInput{Event: string(event), Severity: "info",
			Title: string(event), MetaJSON: raw, UserID: uid})
		require.NoError(t, err)
	}
	old(notify.EventUpdateAvailable, nil, map[string]any{"version": "9.9.9"})
	old(notify.EventFileUploaded, &f.UserA, map[string]any{
		"node": map[string]any{"storage_id": f.StA.ID, "path": "blog/a.pdf", "name": "a.pdf"}})

	it := placed(t, f.Super, f.URL+"/api/notifications?targets=admin", notify.EventUpdateAvailable)
	require.NotNil(t, it)
	require.NotNil(t, it.Target)
	assert.Equal(t, "updates", it.Target.ID)

	it = placed(t, f.A, f.URL+"/api/notifications", notify.EventFileUploaded)
	require.NotNil(t, it)
	assert.Equal(t, &model.NotificationTarget{Kind: model.TargetFile, Storage: f.StA.Name, Path: "blog/a.pdf"}, it.Target)
	assert.True(t, it.Opens)
}

// A tenant's administrator is given the pages a tenant has, and nobody is given
// a page over the folder they can open when the page is not theirs.
func TestNotifications_PanelPagesByReader(t *testing.T) {
	f := newMTFix(t, true)
	ctx := context.Background()
	admin, err := f.Store.GetUserByEmail(ctx, "admin@alpha.test")
	require.NoError(t, err)
	for _, uid := range []int64{admin.ID, f.UserA} {
		f.sendNotice(t, notify.Event{Event: notify.EventRuleApprovalRequested, UserID: &uid,
			Meta: map[string]any{"rule": "tidy", "rule_id": 7},
			Node: &notify.NodeRef{StorageID: f.StA.ID, Path: "/blog", Name: "blog"}, Target: notify.DirTarget("/blog")})
	}
	f.sendNotice(t, notify.Event{Event: notify.EventTenantDomainSuspended, UserID: &admin.ID,
		Meta: map[string]any{"domain": "files.alpha.test"}})

	asks := f.URL + "/api/notifications?targets=admin"
	it := placed(t, f.AdminA, asks, notify.EventRuleApprovalRequested)
	require.NotNil(t, it)
	assert.Equal(t, &model.NotificationTarget{Kind: model.TargetAdmin, ID: "rules", Record: "7"}, it.Target)
	it = placed(t, f.AdminA, asks, notify.EventTenantDomainSuspended)
	require.NotNil(t, it)
	require.NotNil(t, it.Target)
	assert.Equal(t, "my-tenant", it.Target.ID)

	folder := &model.NotificationTarget{Kind: model.TargetDir, Storage: f.StA.Name, Path: "blog"}
	it = placed(t, f.A, asks, notify.EventRuleApprovalRequested)
	require.NotNil(t, it)
	assert.Equal(t, folder, it.Target, "a member opens the folder")

	// A token confined to a folder is nobody at the panel.
	tok := tokenClient(testutil.NewAPIToken(t, f.Store, admin.ID, "read,write,root:"+f.StA.Name+"://blog"))
	it = placed(t, tok, asks, notify.EventRuleApprovalRequested)
	require.NotNil(t, it)
	assert.Equal(t, folder, it.Target)
}
