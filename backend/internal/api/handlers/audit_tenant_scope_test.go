package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

// GitHub #191, task #519. A tenant administrator's Audit page and the
// dashboard's Recent activity read the rows written FOR their tenant, in the
// query:
//
//   - the page used to be read first and cut down to "today's users of my
//     tenant" in Go, so a page came back short or empty (here: the newest rows
//     are another tenant's) and `total` counted the page, not the log;
//   - a row stays with the tenant it was written for when its account is
//     moved to another one.
//
// The tenant of a row is fixed when it is written: the acting account's, at
// that moment. A row nobody signed in wrote (a scheduled job, a sign-in
// refusal) is the platform operator's alone.
func TestAudit_ATenantAdminReadsTheRowsWrittenForTheirTenant(t *testing.T) {
	srv, _, store := ownershipServer(t, true)
	ctx := context.Background()
	acmeID, acmeEmail, acmePw := seedTenant(t, store, "acme", "admin@acme.test", false)
	globexID, globexEmail, globexPw := seedTenant(t, store, "globex", "admin@globex.test", false)
	acmeAdmin, err := store.GetUserByEmail(ctx, acmeEmail)
	require.NoError(t, err)
	globexAdmin, err := store.GetUserByEmail(ctx, globexEmail)
	require.NoError(t, err)
	moved, err := store.CreateUser(ctx, "alice@acme.test", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, store.SetUserProvider(ctx, moved.ID, acmeID, ""))

	write := func(u *model.User, action string) {
		t.Helper()
		e := &model.AuditEntry{Action: action, TargetType: "node", TargetID: "1"}
		if u != nil {
			id := u.ID
			e.UserID = &id
		}
		require.NoError(t, store.InsertAuditEntry(ctx, e))
	}
	for i := 0; i < 3; i++ {
		write(acmeAdmin, fmt.Sprintf("probe.acme_%d", i))
	}
	write(moved, "probe.alice_in_acme")
	write(moved, "probe.alice_in_acme_again")
	// The newest rows are another tenant's: the first page the old code read
	// held none of acme's.
	for i := 0; i < 12; i++ {
		write(globexAdmin, fmt.Sprintf("probe.globex_%d", i))
	}
	// The operator moves alice to globex; what she does from now on is globex's.
	require.NoError(t, store.SetUserProvider(ctx, moved.ID, globexID, ""))
	write(moved, "probe.alice_in_globex")
	write(nil, "probe.system")

	type page struct {
		Entries []struct {
			Entry struct {
				Action   string `json:"action"`
				TenantID *int64 `json:"tenant_id"`
			} `json:"entry"`
		} `json:"entries"`
		Total int64 `json:"total"`
	}
	read := func(c *http.Client, q string) (page, []string) {
		t.Helper()
		var p page
		status := getJSONInto(t, c, srv.URL+"/api/admin/audit?action=probe.&"+q, &p)
		require.Equal(t, http.StatusOK, status)
		var actions []string
		for _, e := range p.Entries {
			actions = append(actions, e.Entry.Action)
		}
		return p, actions
	}

	acme := auditJarClient(t)
	testutil.LoginAs(t, srv, acme, acmeEmail, acmePw)
	p, actions := read(acme, "limit=2")
	assert.Equal(t, int64(5), p.Total, "acme's three rows and alice's two from before the move: %v", actions)
	require.Len(t, actions, 2, "a full page, though the newest rows are globex's")
	assert.Equal(t, []string{"probe.alice_in_acme_again", "probe.alice_in_acme"}, actions)
	for _, e := range p.Entries {
		require.NotNil(t, e.Entry.TenantID)
		assert.Equal(t, acmeID, *e.Entry.TenantID)
	}
	_, actions = read(acme, "limit=2&offset=4")
	assert.Equal(t, []string{"probe.acme_0"}, actions, "the last page")
	_, actions = read(acme, "limit=50")
	assert.NotContains(t, actions, "probe.alice_in_globex", "what alice does in globex is not acme's")
	assert.NotContains(t, actions, "probe.system", "a row nobody signed in wrote is the operator's")

	globex := auditJarClient(t)
	testutil.LoginAs(t, srv, globex, globexEmail, globexPw)
	p, actions = read(globex, "limit=50")
	assert.Equal(t, int64(13), p.Total, "%v", actions)
	assert.Contains(t, actions, "probe.alice_in_globex")
	assert.NotContains(t, actions, "probe.alice_in_acme", "alice's rows written in acme are acme's")
	assert.NotContains(t, actions, "probe.alice_in_acme_again")
	assert.NotContains(t, actions, "probe.acme_0")

	// The dashboard's Recent activity: acme's ten newest, not "the ten newest
	// rows of the install, of which none was acme's".
	var dash struct {
		RecentActivity []struct {
			Action string `json:"action"`
		} `json:"recent_activity"`
	}
	require.Equal(t, http.StatusOK, getJSONInto(t, acme, srv.URL+"/api/admin/dashboard", &dash))
	seen := map[string]bool{}
	for _, r := range dash.RecentActivity {
		seen[r.Action] = true
		assert.NotContains(t, r.Action, "globex", "another tenant's row on acme's dashboard")
	}
	for _, a := range []string{"probe.acme_0", "probe.acme_1", "probe.acme_2", "probe.alice_in_acme", "probe.alice_in_acme_again"} {
		assert.True(t, seen[a], "acme's dashboard shows %s: %v", a, dash.RecentActivity)
	}

	// The platform operator reads every row, the system's too.
	operator := auditJarClient(t)
	opEmail, opPw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, operator, opEmail, opPw)
	p, actions = read(operator, "limit=50")
	assert.Equal(t, int64(19), p.Total, "%v", actions)
	assert.Contains(t, actions, "probe.system")
}

// An install without tenants is untouched: its one administrator reads every
// row, those of an account with no tenant and the system's.
func TestAudit_SingleTenantReadsEveryRow(t *testing.T) {
	srv, client, store := ownershipServer(t, false)
	ctx := context.Background()
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	admin, err := store.GetUserByEmail(ctx, email)
	require.NoError(t, err)
	id := admin.ID
	require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{Action: "probe.admin", UserID: &id}))
	require.NoError(t, store.InsertAuditEntry(ctx, &model.AuditEntry{Action: "probe.system"}))
	var p struct {
		Total int64 `json:"total"`
	}
	require.Equal(t, http.StatusOK, getJSONInto(t, client, srv.URL+"/api/admin/audit?action=probe.", &p))
	assert.Equal(t, int64(2), p.Total)
}

// auditJarClient is a client of its own, for one signed-in person.
func auditJarClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	return &http.Client{Jar: jar}
}

// getJSONInto GETs url and decodes the answer into out, returning the status.
func getJSONInto(t *testing.T, c *http.Client, url string, out any) int {
	t.Helper()
	resp, err := c.Get(url)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
	return resp.StatusCode
}
