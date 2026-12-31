package realtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func quietApps(t *testing.T, h *Hub, c *Client) {
	t.Helper()
	time.Sleep(h.appsDelay + 60*time.Millisecond)
	assert.Empty(t, c.Send, "%s heard a frame meant for somebody else", c.Name)
}

// An app installed, upgraded or removed is everybody's: a burst of it is one
// frame per socket, in a room or not, in any tenant, that names nothing.
func TestHub_AppsChangedIsOneFrameToEverybodyAndNamesNothing(t *testing.T) {
	h := NewHub()
	h.appsDelay = 30 * time.Millisecond
	platform := NewClient(1, "Ayşe", 8)
	tenant := NewClient(2, "Cem", 8)
	tenant.Tenant = 7
	h.Connect(platform)
	h.Connect(tenant)

	h.AppsChanged()
	h.AppsChanged()
	h.AppsChangedInTenant(7)

	for _, c := range []*Client{platform, tenant} {
		assert.Equal(t, map[string]any{"type": "apps.changed", "scope": "all"}, waitFrame(t, c), c.Name)
	}
	quietApps(t, h, platform)
	quietApps(t, h, tenant)
}

// An app switched off for ONE tenant is that tenant's news: neither another
// tenant nor the platform's own accounts learn, by a frame's timing, that
// something happened there. ⚠ And tenant 0 is no tenant, not "everybody".
func TestHub_AppsChangedInTenantStaysThere(t *testing.T) {
	h := NewHub()
	h.appsDelay = 10 * time.Millisecond
	mk := func(name string, tenant int64) *Client {
		c := NewClient(tenant+1, name, 8)
		c.Tenant = tenant
		h.Connect(c)
		return c
	}
	acme, beta, platform := mk("acme", 7), mk("beta", 8), mk("platform", 0)

	h.AppsChangedInTenant(0)
	quietApps(t, h, platform)

	h.AppsChangedInTenant(7)
	assert.Equal(t, "apps.changed", waitFrame(t, acme)["type"])
	quietApps(t, h, beta)
	assert.Empty(t, platform.Send)
}
