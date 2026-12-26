package handlers_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/acl"
	"github.com/brf-tech/filex/backend/internal/api"
	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth"
	authlocal "github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/capability"
	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/identitystore"
	"github.com/brf-tech/filex/backend/internal/importer"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/ops"
	"github.com/brf-tech/filex/backend/internal/quotastore"
	"github.com/brf-tech/filex/backend/internal/share"
	"github.com/brf-tech/filex/backend/internal/storage"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/local"
	syncpkg "github.com/brf-tech/filex/backend/internal/sync"
	"github.com/brf-tech/filex/backend/internal/tenantstore"
	"github.com/brf-tech/filex/backend/internal/testutil"
	"github.com/brf-tech/filex/backend/internal/testutil/fakecloud"
)

// importFix is a running filex with two tenants, and a cloud to import from.
type importFix struct {
	t        *testing.T
	URL      string
	Store    db.Store
	SQL      *sql.DB
	Ops      *ops.Service
	Switches *importer.Switches
	Cloud    *fakecloud.Server
	St, StB  *model.Storage
	Root     string
	User     int64
	A, B     *http.Client

	resolver func(int64) (storage.Driver, error)
	quota    *quotastore.Store
	secret   string
	stop     func()
	srv      *httptest.Server
}

func newImportFix(t *testing.T) *importFix {
	t.Helper()
	ctx := context.Background()
	sqlDB, raw := testutil.NewTestDB(t)
	accounting := quotastore.New(raw)
	store := db.Store(identitystore.New(accounting))
	f := &importFix{t: t, Store: store, SQL: sqlDB, Cloud: fakecloud.New(t), Root: t.TempDir(),
		quota: accounting, secret: "a-key-for-the-import-tests-0123456789"}
	rootB := t.TempDir()
	drvs := map[int64]storage.Driver{}
	mk := func(name, root string) *model.Storage {
		drv := &local.Driver{}
		require.NoError(t, drv.Init(ctx, map[string]any{"root": root}))
		st, err := store.CreateStorage(ctx, &model.Storage{Name: name, Driver: "local", MountPath: "/" + name, Enabled: true,
			ConfigJSON: json.RawMessage(`{"root":"` + strings.ReplaceAll(root, `\`, `\\`) + `"}`)})
		require.NoError(t, err)
		drvs[st.ID] = drv
		return st
	}
	f.St, f.StB = mk("alpha", f.Root), mk("bravo", rootB)
	f.resolver = func(id int64) (storage.Driver, error) {
		if d := drvs[id]; d != nil {
			return d, nil
		}
		return nil, fmt.Errorf("unknown storage id %d", id)
	}
	provA, _, _ := seedTenant(t, store, "alpha", "admin@alpha.test", false)
	provB, _, _ := seedTenant(t, store, "bravo", "admin@bravo.test", false)
	require.NoError(t, store.LinkProviderStorage(ctx, provA, f.St.ID))
	require.NoError(t, store.LinkProviderStorage(ctx, provB, f.StB.ID))
	f.User = seedUserIn(t, store, provA, "member@alpha.test")
	seedUserIn(t, store, provB, "member@bravo.test")
	f.Switches = &importer.Switches{}
	f.Switches.SetLoopback(true)
	f.start()
	return f
}

// start stands filex up over the fixture's database and folders; a second one
// is the server started again.
func (f *importFix) start() {
	t := f.t
	t.Helper()
	ctx := context.Background()
	opsSvc := ops.New(f.SQL, f.resolver)
	require.NoError(t, opsSvc.Migrate(ctx))
	opsSvc.SetSync(handlers.NewManager(f.Store, f.resolver))
	localDrv := authlocal.New(f.Store)
	require.NoError(t, localDrv.Init(ctx, nil))
	auth.SetEnabled([]auth.Driver{localDrv})
	cfg := config.Default()
	cfg.PublicURL = "http://test.local"
	cfg.MultiTenant = true
	cfg.SecretKey = f.secret
	store := tenantstore.New(f.Store)
	srv := httptest.NewServer(api.BuildRouter(&api.Deps{
		Cfg: cfg, Store: store, Quota: f.quota.Quota(), ACL: acl.New(store),
		Worker: syncpkg.New(f.Store), Caps: capability.New(f.Store), Share: share.NewService(f.Store),
		StorageResolver: f.resolver, Ops: opsSvc, LocalAuth: localDrv, ImportSwitches: f.Switches,
	}))
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); opsSvc.Run(runCtx) }()
	f.URL, f.Ops, f.srv = srv.URL, opsSvc, srv
	stopped := false
	f.stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		opsSvc.Stop()
		<-done
		srv.Close()
	}
	t.Cleanup(f.stop)
	f.A = mtLogin(t, srv, "alpha", "member@alpha.test", mtUserPass)
	f.B = mtLogin(t, srv, "bravo", "member@bravo.test", mtUserPass)
}

type importAnswer struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Enabled bool   `json:"enabled"`
	Pending bool   `json:"pending"`
	SignIn  string `json:"sign_in"`
	Login   string `json:"login_url"`
	Source  struct {
		ID        int64 `json:"id"`
		Connected bool  `json:"connected"`
	} `json:"source"`
	Import  importRow   `json:"import"`
	Imports []importRow `json:"imports"`
	Folders []struct {
		Name string `json:"name"`
		Path string `json:"path"`
	} `json:"folders"`
	Files    int `json:"files"`
	Problems []struct {
		Path     string `json:"path"`
		IsFolder bool   `json:"is_folder"`
		Reason   string `json:"reason"`
		Message  string `json:"message"`
	} `json:"problems"`
}

type importRow struct {
	ID        int64              `json:"id"`
	OpID      int64              `json:"op_id"`
	Status    string             `json:"status"`
	ErrorCode string             `json:"error_code"`
	Message   string             `json:"message"`
	Dest      string             `json:"dest"`
	Running   bool               `json:"running"`
	Counts    model.ImportCounts `json:"counts"`
}

// ask sends one request and wants status back. ⚠ Whatever is answered never
// holds a credential.
func (f *importFix) ask(c *http.Client, status int, method, p string, body any) importAnswer {
	f.t.Helper()
	got, raw := doReq(f.t, c, method, f.URL+"/api/files/imports"+p, body)
	require.Equal(f.t, status, got, "%s %s: %s", method, p, raw)
	assert.NotContains(f.t, string(raw), fakecloud.Password)
	assert.NotContains(f.t, string(raw), "minted-password")
	var a importAnswer
	if len(raw) > 0 {
		require.NoError(f.t, json.Unmarshal(raw, &a), string(raw))
	}
	return a
}

func (f *importFix) connect() int64 {
	f.t.Helper()
	a := f.ask(f.A, http.StatusCreated, "POST", "/sources", map[string]any{"url": f.Cloud.URL, "login": fakecloud.Login, "password": fakecloud.Password})
	require.True(f.t, a.Source.Connected)
	return a.Source.ID
}

func (f *importFix) begin(source int64, folder, dest, conflict string) importRow {
	f.t.Helper()
	return f.ask(f.A, http.StatusCreated, "POST", "", map[string]any{
		"source_id": source, "source_folder": folder, "dest": dest, "conflict": conflict, "keep": true}).Import
}

func (f *importFix) wait(id int64) importRow {
	f.t.Helper()
	var row importRow
	require.Eventually(f.t, func() bool {
		row = f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/%d", id), nil).Import
		return !row.Running
	}, 30*time.Second, 20*time.Millisecond)
	return row
}

func (f *importFix) again(id int64) importRow {
	f.t.Helper()
	f.ask(f.A, http.StatusOK, "POST", fmt.Sprintf("/%d/run", id), nil)
	return f.wait(id)
}

func (f *importFix) problems(id int64, state string) map[string]string {
	f.t.Helper()
	out := map[string]string{}
	for _, p := range f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/%d/problems?state=%s", id, state), nil).Problems {
		out[p.Path] = p.Reason
		assert.NotEmpty(f.t, p.Message, p.Reason)
	}
	return out
}

// here is what is in a folder of the storage: every file with its content,
// every folder as "".
func (f *importFix) here(dir string) map[string]string {
	f.t.Helper()
	out := map[string]string{}
	base := filepath.Join(f.Root, dir)
	require.NoError(f.t, filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		rel = filepath.ToSlash(rel)
		switch {
		case rel == ".":
		case d.IsDir():
			out[rel+"/"] = ""
		default:
			b, err := os.ReadFile(p)
			require.NoError(f.t, err)
			out[rel] = string(b)
		}
		return nil
	}))
	return out
}

func (f *importFix) write(rel, data string) {
	f.t.Helper()
	p := filepath.Join(f.Root, rel)
	require.NoError(f.t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(f.t, os.WriteFile(p, []byte(data), 0o644))
}

var importDay = time.Date(2019, 5, 4, 3, 2, 1, 0, time.UTC)

func TestImport_SignInFolderAndEveryFile(t *testing.T) {
	f := newImportFix(t)
	names := map[string]string{
		"Fotoğraflar/İzmir gezisi/ığdır şöleni.jpg": "jpg",
		"Fotoğraflar/100% + #1 ?soru & 'tek'.txt":   "special",
		"Fotoğraflar/%41 yüzde.txt":                 "percent",
		"Fotoğraflar/boş.txt":                       "",
		"Fotoğraflar/日本語/メモ.md":                     "ja",
	}
	for p, data := range names {
		f.Cloud.Put(p, data, importDay)
	}
	f.Cloud.Mkdir("Fotoğraflar/Boş klasör")
	f.Cloud.Put("Belgeler/baska.txt", "not chosen", importDay)

	a := f.ask(f.A, http.StatusCreated, "POST", "/connect", map[string]any{"url": f.Cloud.URL + "/index.php/apps/files/?dir=/x"})
	assert.Equal(t, f.Cloud.URL+"/index.php/login/v2/flow/abc", a.Login, "the page is opened at the address the person typed")
	poll := "/connect/" + a.SignIn
	assert.True(t, f.ask(f.A, http.StatusOK, "POST", poll, nil).Pending)
	assert.Equal(t, "import_sign_in_expired", f.ask(f.B, http.StatusGone, "POST", poll, nil).Error, "somebody else's sign-in")
	f.Cloud.Allow()
	src := f.ask(f.A, http.StatusOK, "POST", poll, nil).Source
	assert.Equal(t, src.ID, f.ask(f.A, http.StatusOK, "POST", poll, nil).Source.ID, "asked again, the same answer")

	row, err := f.Store.GetImportSource(context.Background(), src.ID)
	require.NoError(t, err)
	assert.NotContains(t, row.Secret, "minted")
	assert.True(t, strings.HasPrefix(row.Secret, "enc:"), "sealed: %.8s", row.Secret)

	top := f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/sources/%d/folders", src.ID), nil)
	require.Len(t, top.Folders, 2)
	assert.Equal(t, "Belgeler", top.Folders[0].Name)
	in := f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/sources/%d/folders?in=%s", src.ID, url.QueryEscape("Fotoğraflar")), nil)
	require.Len(t, in.Folders, 3)
	assert.Equal(t, 3, in.Files)

	job := f.ask(f.A, http.StatusCreated, "POST", "", map[string]any{
		"source_id": src.ID, "source_folder": "Fotoğraflar", "dest": "alpha://Buluttan/Fotoğraflar"}).Import
	got := f.wait(job.ID)
	require.Equal(t, "ok", got.Status, "%+v", got)
	assert.Equal(t, int64(len(names)), got.Counts.Found)
	assert.Equal(t, got.Counts.Found, got.Counts.Copied)
	assert.Equal(t, got.Counts.FoundBytes, got.Counts.HereBytes)
	assert.Equal(t, "alpha://Buluttan/Fotoğraflar", got.Dest)

	want := map[string]string{"Boş klasör/": "", "İzmir gezisi/": "", "日本語/": ""}
	for p, data := range names {
		want[strings.TrimPrefix(p, "Fotoğraflar/")] = data
	}
	assert.Equal(t, want, f.here("Buluttan/Fotoğraflar"))
	st, err := os.Stat(filepath.Join(f.Root, "Buluttan/Fotoğraflar/%41 yüzde.txt"))
	require.NoError(t, err)
	assert.Equal(t, importDay, st.ModTime().UTC(), "the time it was changed")

	// In the listing too, under the type its name says and not the one the
	// server claimed.
	_, list := mtGet(t, f.A, f.URL+"/api/files/manager?action=index&path="+url.QueryEscape("alpha://Buluttan/Fotoğraflar/日本語"))
	assert.Contains(t, list, "メモ.md")
	assert.NotContains(t, list, "text/html")

	// Nothing was left to do and nobody asked to keep it: the credential is
	// gone, here and there.
	require.Eventually(t, func() bool { return f.Cloud.Revoked() == 1 }, 5*time.Second, 10*time.Millisecond)
	row, err = f.Store.GetImportSource(context.Background(), src.ID)
	require.NoError(t, err)
	assert.Empty(t, row.Secret)
	assert.Equal(t, "import_signed_out", f.ask(f.A, http.StatusConflict, "POST", fmt.Sprintf("/%d/run", job.ID), nil).Error)
	assert.Empty(t, f.Cloud.Writes(), "the source is only read")
}

func TestImport_AgainBringsWhatIsNewAndReadsNothingElse(t *testing.T) {
	f := newImportFix(t)
	f.Cloud.Put("d/a.txt", "a", importDay)
	f.Cloud.Put("d/b.txt", "b", importDay)
	f.Cloud.Put("d/c.txt", "c", importDay)
	job := f.begin(f.connect(), "d", "alpha://d", "skip")
	require.Equal(t, "ok", f.wait(job.ID).Status)
	f.Cloud.Gets()

	got := f.again(job.ID)
	assert.Equal(t, int64(3), got.Counts.Unchanged)
	assert.Zero(t, got.Counts.Copied)
	assert.Empty(t, f.Cloud.Gets(), "an unchanged file was read again")

	f.Cloud.Put("d/a.txt", "a, newer", importDay.Add(time.Hour)) // changed there
	f.Cloud.Put("d/b.txt", "b, newer", importDay.Add(time.Hour)) // changed there and here
	f.write("d/b.txt", "b, mine")
	require.NoError(t, os.Remove(filepath.Join(f.Root, "d/c.txt"))) // deleted here
	f.Cloud.Put("d/new.txt", "new", importDay)
	got = f.again(job.ID)
	require.Equal(t, "ok", got.Status)
	assert.Equal(t, int64(3), got.Counts.Copied)
	assert.Equal(t, int64(1), got.Counts.Skipped, "what the person changed here is theirs")
	assert.Equal(t, map[string]string{"a.txt": "a, newer", "b.txt": "b, mine", "c.txt": "c", "new.txt": "new"}, f.here("d"))
	assert.Equal(t, map[string]string{"b.txt": "taken"}, f.problems(job.ID, "skipped"))
	assert.Len(t, f.ask(f.A, http.StatusOK, "GET", "", nil).Imports, 1, "the same import, not a second one")
}

func TestImport_WhatHappensToAFileThatIsThere(t *testing.T) {
	for rule, want := range map[string]map[string]string{
		"skip":      {"a.txt": "mine", "b.txt": "theirs", "sub/": "", "sub/c.txt": "theirs"},
		"overwrite": {"a.txt": "theirs", "b.txt": "theirs", "sub/": "", "sub/c.txt": "theirs"},
		"keep_both": {"a.txt": "mine", "a (2).txt": "theirs", "b.txt": "theirs", "sub/": "", "sub/c.txt": "theirs"},
	} {
		t.Run(rule, func(t *testing.T) {
			f := newImportFix(t)
			for _, p := range []string{"a.txt", "b.txt", "sub/c.txt"} {
				f.Cloud.Put(p, "theirs", importDay)
			}
			f.write("d/a.txt", "mine")
			f.write("d/sub/.keep", "")
			require.NoError(t, os.Remove(filepath.Join(f.Root, "d/sub/.keep")))
			job := f.begin(f.connect(), "", "alpha://d", rule)
			require.Equal(t, "ok", f.wait(job.ID).Status)
			assert.Equal(t, want, f.here("d"))
			got := f.again(job.ID)
			assert.Equal(t, "ok", got.Status)
			assert.Equal(t, want, f.here("d"), "and the same again")
			assert.Equal(t, got.Counts.Found, got.Counts.Unchanged+got.Counts.Skipped)
		})
	}
}

// leavesHalf keeps what a broken write had brought, as a server does that
// writes under the name it is given.
type leavesHalf struct{ *local.Driver }

func (d leavesHalf) Write(ctx context.Context, p string, r io.Reader, _ int64) error {
	b, rerr := io.ReadAll(r)
	if err := d.Driver.Write(ctx, p, bytes.NewReader(b), int64(len(b))); err != nil {
		return err
	}
	return rerr
}

func TestImport_AFileThatCannotBeReadIsNamedAndTheRestArrives(t *testing.T) {
	f := newImportFix(t)
	f.serve(func(d *local.Driver) storage.Driver { return leavesHalf{d} })
	for _, p := range []string{"a.txt", "closed.txt", "gone.txt", "cut.txt", "z/ok.txt", "locked/in1.txt", "locked/in2.txt"} {
		f.Cloud.Put(p, "content of "+p, importDay)
	}
	f.Cloud.Fail("closed.txt", http.StatusForbidden)
	f.Cloud.Fail("gone.txt", http.StatusNotFound)
	f.Cloud.Cut("cut.txt", true)
	src := f.connect()
	f.write("d/cut.txt", "mine, still whole")
	job := f.begin(src, "", "alpha://d", "overwrite")
	got := f.wait(job.ID)
	assert.Equal(t, "partial", got.Status)
	assert.Equal(t, int64(3), got.Counts.Failed)
	assert.Equal(t, int64(4), got.Counts.Copied)
	assert.Equal(t, map[string]string{"closed.txt": "unreadable", "gone.txt": "gone", "cut.txt": "unreadable"}, f.problems(job.ID, "failed"))
	here := f.here("d")
	assert.Equal(t, "mine, still whole", here["cut.txt"], "half a file took the place of a whole one")
	for p := range here {
		assert.NotContains(t, p, ".part", "a half-written file stayed")
	}
	row, err := f.Store.GetImportSource(context.Background(), src)
	require.NoError(t, err)
	assert.NotEmpty(t, row.Secret, "there is something left to do")

	// A folder that does not open: named once, its files counted.
	f.Cloud.Fail("closed.txt", 0)
	f.Cloud.Fail("gone.txt", 0)
	f.Cloud.Cut("cut.txt", false)
	f.Cloud.Fail("locked", http.StatusForbidden)
	got = f.again(job.ID)
	assert.Equal(t, "partial", got.Status)
	assert.Equal(t, map[string]string{"locked": "unreadable"}, f.problems(job.ID, "failed"))
	f.Cloud.Fail("locked", 0)
	got = f.again(job.ID)
	assert.Equal(t, "ok", got.Status)
	assert.Equal(t, int64(7), got.Counts.Unchanged+got.Counts.Copied)
	assert.Equal(t, "content of cut.txt", f.here("d")["cut.txt"])
}

func TestImport_QuotaIsAskedForEveryFile(t *testing.T) {
	f := newImportFix(t)
	require.NoError(t, f.Store.SetUserQuota(context.Background(), f.User, 1000))
	f.Cloud.Put("1.bin", strings.Repeat("x", 600), importDay)
	f.Cloud.Put("2.bin", strings.Repeat("x", 600), importDay)
	f.Cloud.Put("3.bin", strings.Repeat("x", 300), importDay)
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	got := f.wait(job.ID)
	assert.Equal(t, "partial", got.Status)
	assert.Equal(t, map[string]string{"2.bin": "quota"}, f.problems(job.ID, "failed"))
	assert.Len(t, f.here("d"), 2)
}

func TestImport_AServerThatStopsCarriesOn(t *testing.T) {
	f := newImportFix(t)
	for i := range 12 {
		f.Cloud.Put(fmt.Sprintf("%02d.txt", i), fmt.Sprintf("content %02d", i), importDay)
	}
	release := f.Cloud.Hold("06.txt")
	job := f.begin(f.connect(), "", "alpha://d", "overwrite")
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.Root, "d/05.txt"))
		return err == nil
	}, 10*time.Second, 10*time.Millisecond)
	f.stop()
	release()
	f.Cloud.Gets()

	f.start()
	got := f.wait(job.ID)
	require.Equal(t, "ok", got.Status, "%+v", got)
	assert.Equal(t, int64(12), got.Counts.Found)
	assert.Equal(t, int64(12), got.Counts.Copied)
	here := f.here("d")
	assert.Len(t, here, 12)
	assert.Equal(t, "content 06", here["06.txt"])
	gets := f.Cloud.Gets()
	sort.Strings(gets)
	assert.Equal(t, []string{"06.txt", "07.txt", "08.txt", "09.txt", "10.txt", "11.txt"}, gets, "what was here was read again")
}

// How many files there are is known before the first of them is here, and a
// long first file is when the person looks.
func TestImport_SaysHowManyThereAreFromTheStart(t *testing.T) {
	f := newImportFix(t)
	for i := range 3 {
		f.Cloud.Put(fmt.Sprintf("%d.txt", i), "content", importDay)
	}
	release := f.Cloud.Hold("0.txt")
	defer release()
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	require.Eventually(t, func() bool {
		return f.ask(f.A, http.StatusOK, "GET", fmt.Sprintf("/%d", job.ID), nil).Import.Counts.Found == 3
	}, 10*time.Second, 10*time.Millisecond)
	list := f.ask(f.A, http.StatusOK, "GET", "", nil).Imports
	require.Len(t, list, 1)
	assert.True(t, list[0].Running)
	assert.Equal(t, int64(3), list[0].Counts.Found)
	assert.Zero(t, list[0].Counts.Copied)
	release()
	assert.Equal(t, int64(3), f.wait(job.ID).Counts.Found)
}

func TestImport_StopsWhenTheSourceDoes(t *testing.T) {
	f := newImportFix(t)
	for i := range 4 {
		f.Cloud.Put(fmt.Sprintf("%d.txt", i), "content", importDay)
	}
	release := f.Cloud.Hold("1.txt")
	src := f.connect()
	job := f.begin(src, "", "alpha://d", "skip")
	assert.Equal(t, "import_running", f.ask(f.A, http.StatusConflict, "POST", fmt.Sprintf("/sources/%d/disconnect", src), nil).Error)
	assert.Equal(t, "import_running", f.ask(f.A, http.StatusConflict, "DELETE", fmt.Sprintf("/%d", job.ID), nil).Error)
	assert.Equal(t, "import_running", f.ask(f.A, http.StatusConflict, "POST", fmt.Sprintf("/%d/run", job.ID), nil).Error)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.Root, "d/0.txt"))
		return err == nil
	}, 10*time.Second, 10*time.Millisecond)
	f.reading("1.txt") // not refused before it is asked for
	f.Cloud.ForgetPasswords()
	release()
	got := f.wait(job.ID)
	assert.Equal(t, "failed", got.Status)
	assert.Equal(t, "import_login_refused", got.ErrorCode)
	assert.Contains(t, got.Message, "127.0.0.1")
	assert.Len(t, f.here("d"), 2)
}

func TestImport_CancelKeepsWhatIsHere(t *testing.T) {
	f := newImportFix(t)
	for i := range 4 {
		f.Cloud.Put(fmt.Sprintf("%d.txt", i), "content", importDay)
	}
	release := f.Cloud.Hold("2.txt")
	defer release()
	job := f.begin(f.connect(), "", "alpha://d", "skip")
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(f.Root, "d/1.txt"))
		return err == nil
	}, 10*time.Second, 10*time.Millisecond)
	st, raw := doReq(t, f.B, "POST", fmt.Sprintf("%s/api/files/ops/%d/cancel", f.URL, job.OpID), nil)
	assert.GreaterOrEqual(t, st, 400, "another tenant's person cancelled it: %s", raw)
	st, raw = doReq(t, f.A, "POST", fmt.Sprintf("%s/api/files/ops/%d/cancel", f.URL, job.OpID), nil)
	require.Less(t, st, 300, string(raw))
	got := f.wait(job.ID)
	assert.Equal(t, "cancelled", got.Status)
	assert.Equal(t, map[string]string{"0.txt": "content", "1.txt": "content"}, f.here("d"))
}

func TestImport_IsOnePersonsOwn(t *testing.T) {
	f := newImportFix(t)
	f.Cloud.Put("a.txt", "a", importDay)
	src := f.connect()
	job := f.begin(src, "", "alpha://d", "skip")
	f.wait(job.ID)

	assert.Empty(t, f.ask(f.B, http.StatusOK, "GET", "", nil).Imports)
	one := fmt.Sprintf("/%d", job.ID)
	for _, c := range [][2]string{{"GET", one}, {"POST", one + "/run"}, {"GET", one + "/problems"}, {"DELETE", one}} {
		assert.Equal(t, "import_not_found", f.ask(f.B, http.StatusNotFound, c[0], c[1], nil).Error, c)
	}
	for _, c := range [][2]string{{"GET", fmt.Sprintf("/sources/%d/folders", src)}, {"POST", fmt.Sprintf("/sources/%d/disconnect", src)}} {
		assert.Equal(t, "import_source_not_found", f.ask(f.B, http.StatusNotFound, c[0], c[1], nil).Error, c)
	}
	f.ask(f.B, http.StatusNotFound, "POST", "", map[string]any{"source_id": src, "dest": "bravo://d"})
	// Another tenant's storage, by its name.
	st, _ := doReq(t, f.A, "POST", f.URL+"/api/files/imports", map[string]any{"source_id": src, "dest": "bravo://d"})
	assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, st)
	// Signed out, and an app's token.
	st, _ = doReq(t, &http.Client{}, "GET", f.URL+"/api/files/imports", nil)
	assert.Equal(t, http.StatusUnauthorized, st)

	f.ask(f.A, http.StatusNoContent, "DELETE", one, nil)
	f.ask(f.A, http.StatusNotFound, "GET", one, nil)
	assert.Equal(t, map[string]string{"a.txt": "a"}, f.here("d"), "what it brought stays")
	assert.False(t, f.ask(f.A, http.StatusOK, "POST", fmt.Sprintf("/sources/%d/disconnect", src), nil).Source.Connected)
}

func TestImport_AKeyWithLessThanThePersonGetsLess(t *testing.T) {
	f := newImportFix(t)
	src := f.connect()
	ask := func(scopes string, method, p string, body any) int {
		key, _ := personalToken(t, f.Store, f.User, scopes, nil)
		resp := aiReq(t, &http.Client{}, method, f.URL+"/api/files/imports"+p, key, body)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusOK, ask("read,write", "GET", "", nil))
	assert.Equal(t, http.StatusForbidden, ask("read", "POST", "/connect", map[string]any{"url": f.Cloud.URL}))
	assert.Equal(t, http.StatusForbidden, ask("read", "POST", "", map[string]any{"source_id": src, "dest": "alpha://d"}))
	assert.Equal(t, http.StatusForbidden, ask("read,write,root:alpha://kutu", "GET", "", nil), "a key for one folder does not list the account elsewhere")
	resp := aiReq(t, &http.Client{}, "GET", f.URL+"/api/files/imports", appToken(t, f.Store, f.User), nil)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "an app's token is no person")
}

func TestImport_OnlyWhereThePersonMayWrite(t *testing.T) {
	f := newImportFix(t)
	ctx := context.Background()
	f.Cloud.Put("a.txt", "a", importDay)
	src := f.connect()
	st, err := f.Store.GetStorage(ctx, f.St.ID)
	require.NoError(t, err)
	st.RBACEnabled = true
	err = f.Store.UpdateStorage(ctx, st)
	require.NoError(t, err)
	refused := func() {
		t.Helper()
		a := f.ask(f.A, http.StatusForbidden, "POST", "", map[string]any{"source_id": src, "dest": "alpha://d"})
		assert.Equal(t, "permission_denied", a.Error)
		assert.NoDirExists(t, filepath.Join(f.Root, "d"))
	}
	refused()
	_, err = f.Store.CreateFileGrant(ctx, &model.FileGrant{
		StorageID: f.St.ID, PathPrefix: "d", IsDir: true, UserID: f.User, Level: model.GrantViewer})
	require.NoError(t, err)
	refused() // may look, may not write

	st.RBACEnabled, st.ReadOnly = false, true
	err = f.Store.UpdateStorage(ctx, st)
	require.NoError(t, err)
	assert.Equal(t, "read_only", f.ask(f.A, http.StatusForbidden, "POST", "", map[string]any{"source_id": src, "dest": "alpha://d"}).Error)
}

func TestImport_SwitchedOff(t *testing.T) {
	f := newImportFix(t)
	src := f.connect()
	caps := func() string { _, raw := mtGet(t, f.A, f.URL+"/api/capabilities"); return raw }
	assert.Contains(t, caps(), `"imports":true`)
	f.Switches.SetEnabled(false)
	assert.NotContains(t, caps(), `"imports":true`)
	assert.False(t, f.ask(f.A, http.StatusOK, "GET", "", nil).Enabled)
	for _, p := range []string{"/connect", "/sources", ""} {
		assert.Equal(t, "import_disabled", f.ask(f.A, http.StatusForbidden, "POST", p, map[string]any{"source_id": src, "url": f.Cloud.URL}).Error)
	}
	assert.False(t, f.ask(f.A, http.StatusOK, "POST", fmt.Sprintf("/sources/%d/disconnect", src), nil).Source.Connected, "letting go is always allowed")
}

func TestImport_AddressesFilexDoesNotAsk(t *testing.T) {
	f := newImportFix(t)
	f.Switches.SetLoopback(false)
	for addr, code := range map[string]string{
		"":                          "import_address_invalid",
		"ftp://cloud.example.com":   "import_address_invalid",
		"https://u:p@example.com":   "import_address_invalid",
		"http://cloud.example.com":  "import_address_plain_http",
		"https://127.0.0.1":         "import_address_private",
		"https://10.0.0.7/nc":       "import_address_private",
		"https://[::1]:8443":        "import_address_private",
		"https://169.254.169.254":   "import_address_private",
		"https://localhost":         "import_address_private", // a name that answers one
		"https://[::ffff:10.0.0.7]": "import_address_private",
	} {
		assert.Equal(t, code, f.ask(f.A, http.StatusBadRequest, "POST", "/connect", map[string]any{"url": addr}).Error, addr)
	}
	// Allowed by the administrator: the internal network, and still not this
	// machine or the cloud provider's metadata.
	f.Switches.SetAllowPrivate(true)
	for _, addr := range []string{"http://127.0.0.1", "http://169.254.169.254", "http://localhost"} {
		assert.Equal(t, "import_address_private", f.ask(f.A, http.StatusBadRequest, "POST", "/connect", map[string]any{"url": addr}).Error, addr)
	}
	assert.Empty(t, f.Cloud.Gets())
}

func TestImport_AuditedWithoutTheCredential(t *testing.T) {
	f := newImportFix(t)
	f.Cloud.Put("a.txt", "a", importDay)
	src := f.connect()
	job := f.begin(src, "", "alpha://d", "skip")
	f.wait(job.ID)
	f.ask(f.A, http.StatusOK, "POST", fmt.Sprintf("/sources/%d/disconnect", src), nil)
	rows, err := f.SQL.Query(`SELECT action, COALESCE(metadata_json,'') FROM audit_log WHERE action LIKE 'import%' ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var a, m string
		require.NoError(t, rows.Scan(&a, &m))
		actions = append(actions, a)
		assert.NotContains(t, m, fakecloud.Password)
	}
	assert.Equal(t, []string{"import_source.connect", "import.start", "import_source.disconnect"}, actions)
}
