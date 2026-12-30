package handlers_test

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/activity"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/testutil"
)

type fileActivityPage struct {
	Items []struct {
		Action      string `json:"action"`
		ActionLabel string `json:"action_label"`
		Path        string `json:"path"`
		Protocol    string `json:"protocol"`
		Client      string `json:"client"`
		ClientLabel string `json:"client_label"`
		TenantID    *int64 `json:"tenant_id"`
		StorageName string `json:"storage_name"`
	} `json:"items"`
	Total   int64 `json:"total"`
	Clients []struct {
		Value string `json:"value"`
		Label string `json:"label"`
	} `json:"clients"`
	Storages []struct {
		Name string `json:"name"`
	} `json:"storages"`
	Tenants *[]struct {
		ID int64 `json:"id"`
	} `json:"tenants"`
	Stats struct {
		Written int64 `json:"written"`
		Dropped int64 `json:"dropped"`
	} `json:"stats"`
}

// GitHub #191, task #519: the File activity page. A tenant administrator
// reads the rows written for their tenant and nothing else, whatever the
// request asks: the tenant is a condition of the query, so the page is full
// and the total is the tenant's, the CSV export holds the same rows, and the
// storages offered are the tenant's. An account moved to another tenant
// leaves its rows with the tenant they were written for. The platform
// operator reads every row - the system's and a public link's included - and
// narrows to one tenant.
func TestFileActivity_TenantScope(t *testing.T) {
	srv, _, store := ownershipServer(t, true)
	ctx := context.Background()
	rec := activity.New(testutil.SQLDB(srv), "sqlite")
	restore := activity.SetDefault(rec)
	t.Cleanup(func() {
		rec.Close()
		restore()
	})

	acmeID, acmeEmail, acmePw := seedTenant(t, store, "acme", "admin@acme.test", false)
	globexID, globexEmail, globexPw := seedTenant(t, store, "globex", "admin@globex.test", false)
	acmeSt := seedStorageFor(t, store, acmeID, "acme-docs")
	globexSt := seedStorageFor(t, store, globexID, "globex-docs")
	acmeAdmin, err := store.GetUserByEmail(ctx, acmeEmail)
	require.NoError(t, err)
	globexAdmin, err := store.GetUserByEmail(ctx, globexEmail)
	require.NoError(t, err)
	alice, err := store.CreateUser(ctx, "alice@acme.test", "", model.RoleUser, "en", "UTC")
	require.NoError(t, err)
	require.NoError(t, store.SetUserProvider(ctx, alice.ID, acmeID, ""))

	as := func(uid int64, protocol string) context.Context {
		return activity.WithSource(quotastore.WithActor(ctx, uid), activity.Source{Protocol: protocol, IP: "192.0.2.7"})
	}
	activity.Record(as(alice.ID, activity.ProtocolWebDAV), activity.Entry{
		StorageID: activity.Int64(acmeSt.ID), Action: activity.ActionCreate, Path: "/Reports/q1.pdf", SizeAfter: activity.Int64(10),
	})
	activity.Record(activity.WithSource(as(alice.ID, activity.ProtocolSFTP), activity.Source{Client: activity.ClientMount}), activity.Entry{
		StorageID: activity.Int64(acmeSt.ID), Action: activity.ActionDownload, Path: "/Reports/q1.pdf",
	})
	// The newest rows are another tenant's.
	for i := 0; i < 12; i++ {
		activity.Record(as(globexAdmin.ID, activity.ProtocolS3), activity.Entry{
			StorageID: activity.Int64(globexSt.ID), Action: activity.ActionModify, Path: fmt.Sprintf("/Plans/p%d.txt", i),
		})
	}
	// The operator moves alice to globex: what she does from now on is globex's.
	rec.Flush()
	require.NoError(t, store.SetUserProvider(ctx, alice.ID, globexID, ""))
	activity.Record(as(alice.ID, activity.ProtocolWeb), activity.Entry{
		StorageID: activity.Int64(globexSt.ID), Action: activity.ActionCreate, Path: "/Plans/alice.txt",
	})
	// A public link of acme's administrator: nobody signed in, acme's row.
	activity.Record(activity.WithSource(ctx, activity.Source{Protocol: activity.ProtocolShare, Credential: "share:1", TenantOf: acmeAdmin.ID}), activity.Entry{
		StorageID: activity.Int64(acmeSt.ID), Action: activity.ActionDownload, Path: "/Reports/q1.pdf",
	})
	// Nobody at all: the operator's.
	activity.Record(ctx, activity.Entry{Action: activity.ActionDelete, Path: "/tmp/x"})
	rec.Flush()

	read := func(c *http.Client, q string) (fileActivityPage, []string) {
		t.Helper()
		var p fileActivityPage
		require.Equal(t, http.StatusOK, getJSONInto(t, c, srv.URL+"/api/admin/file-activity?"+q, &p))
		var rows []string
		for _, it := range p.Items {
			rows = append(rows, it.Action+" "+it.Path)
		}
		return p, rows
	}

	acme := auditJarClient(t)
	testutil.LoginAs(t, srv, acme, acmeEmail, acmePw)
	p, rows := read(acme, "page_size=2")
	assert.EqualValues(t, 3, p.Total, "%v", rows)
	assert.Equal(t, []string{"download /Reports/q1.pdf", "download /Reports/q1.pdf"}, rows, "a full page, though the newest rows are globex's")
	for _, it := range p.Items {
		require.NotNil(t, it.TenantID)
		assert.Equal(t, acmeID, *it.TenantID)
		assert.Equal(t, "acme-docs", it.StorageName)
		assert.Equal(t, "downloaded", it.ActionLabel, "the action in words")
	}
	assert.Nil(t, p.Tenants, "a tenant administrator is offered no tenant filter")
	require.Len(t, p.Storages, 1)
	assert.Equal(t, "acme-docs", p.Storages[0].Name)
	_, rows = read(acme, "page_size=2&page=2")
	assert.Equal(t, []string{"create /Reports/q1.pdf"}, rows)
	p, _ = read(acme, fmt.Sprintf("tenant_id=%d", globexID))
	assert.EqualValues(t, 3, p.Total, "a tenant administrator cannot ask for another tenant")
	p, _ = read(acme, "action=download")
	assert.EqualValues(t, 2, p.Total)
	p, _ = read(acme, "protocol=webdav,sftp")
	assert.EqualValues(t, 2, p.Total)
	p, _ = read(acme, "client=mount")
	require.EqualValues(t, 1, p.Total)
	assert.Equal(t, "mount", p.Items[0].Client)
	assert.Equal(t, "Mounted drive", p.Items[0].ClientLabel)
	assert.Len(t, p.Clients, len(activity.Clients))
	p, _ = read(acme, "user=ALICE")
	assert.EqualValues(t, 2, p.Total, "part of the address, any case")
	p, _ = read(acme, "path=q1")
	assert.EqualValues(t, 3, p.Total)
	p, _ = read(acme, "result=error")
	assert.EqualValues(t, 0, p.Total)

	// The export: the same rows, nothing else, no formula a spreadsheet runs.
	resp, err := acme.Get(srv.URL + "/api/admin/file-activity.csv")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Contains(t, resp.Header.Get("Content-Type"), "text/csv")
	assert.Contains(t, resp.Header.Get("Content-Disposition"), "attachment")
	recs, err := csv.NewReader(strings.NewReader(string(body))).ReadAll()
	require.NoError(t, err)
	require.Len(t, recs, 4, "a header and acme's three rows: %s", body)
	assert.Equal(t, "id", recs[0][0])
	assert.Equal(t, "client", recs[0][len(recs[0])-1])
	assert.NotContains(t, string(body), "/Plans/")
	assert.Contains(t, string(body), "acme-docs")

	globex := auditJarClient(t)
	testutil.LoginAs(t, srv, globex, globexEmail, globexPw)
	p, rows = read(globex, "page_size=50")
	assert.EqualValues(t, 13, p.Total, "%v", rows)
	assert.Contains(t, rows, "create /Plans/alice.txt")
	assert.NotContains(t, rows, "create /Reports/q1.pdf", "alice's rows written in acme stay acme's")

	operator := auditJarClient(t)
	opEmail, opPw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, operator, opEmail, opPw)
	p, rows = read(operator, "page_size=50")
	assert.EqualValues(t, 17, p.Total, "%v", rows)
	assert.Contains(t, rows, "delete /tmp/x")
	require.NotNil(t, p.Tenants, "the operator narrows to a tenant")
	assert.GreaterOrEqual(t, len(*p.Tenants), 2)
	assert.EqualValues(t, 17, p.Stats.Written)
	assert.Zero(t, p.Stats.Dropped)
	p, _ = read(operator, fmt.Sprintf("tenant_id=%d", acmeID))
	assert.EqualValues(t, 3, p.Total)
}

// Nothing changes or deletes a row of the log, and nobody signed out reads it.
func TestFileActivity_ReadOnlyAndBehindTheAuditPermission(t *testing.T) {
	srv, client, store := ownershipServer(t, false)
	email, pw := testutil.SeedAdmin(t, store)
	testutil.LoginAs(t, srv, client, email, pw)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req, err := http.NewRequest(m, srv.URL+"/api/admin/file-activity", nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Contains(t, []int{http.StatusMethodNotAllowed, http.StatusNotFound, http.StatusForbidden}, resp.StatusCode, m)
	}
	anon, err := http.Get(srv.URL + "/api/admin/file-activity")
	require.NoError(t, err)
	_ = anon.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, anon.StatusCode)
}
