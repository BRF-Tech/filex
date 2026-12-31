package wasmplugin

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every change of what the installed apps offer is said to whoever keeps a
// list of them, and the list is already the new one when it is said.
func TestAppsListener_HearsEveryChangeOfWhatIsOffered(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	var heard atomic.Int32
	h.reg.SetAppsListener(func(tenant int64) {
		assert.Zero(t, tenant, "the whole instance's")
		heard.Add(1)
	})
	step := func(name string, do func() error) {
		t.Helper()
		before := heard.Load()
		require.NoError(t, do(), name)
		assert.Greater(t, heard.Load(), before, "%s said nothing", name)
	}
	var id int64
	step("install", func() error { id = h.install(t).Row.ID; return nil })
	step("override", func() error {
		return h.reg.PutOverrides(ctx, id, []OverrideRow{{ID: "upper", AdminOnly: true}})
	})
	step("off", func() error { _, err := h.reg.SetEnabled(ctx, id, false); return err })
	step("on", func() error { _, err := h.reg.SetEnabled(ctx, id, true); return err })

	// Reading the list, or running an app, is no news: every page would ask
	// again after every click.
	before := heard.Load()
	_, err := h.reg.ActionsFor(ctx, true)
	require.NoError(t, err)
	h.writeFile(t, "a.txt", "hello")
	p, _ := h.reg.ByID(id)
	_, _ = h.runJob(t, p, "upper", []string{"a.txt"}, "en")
	assert.Equal(t, before, heard.Load(), "using an app is not a change of it")

	step("remove", func() error { return h.reg.Remove(ctx, id) })
}

// An app switched off for one tenant is that tenant's news only.
func TestAppsListener_ATenantsSwitchIsThatTenants(t *testing.T) {
	w := newTenantApps(t)
	var heard []int64
	w.reg.SetAppsListener(func(tenant int64) { heard = append(heard, tenant) })
	require.NoError(t, w.reg.SetTenantEnabled(context.Background(), w.a, "echo", false))
	assert.Equal(t, []int64{w.a}, heard)
}
