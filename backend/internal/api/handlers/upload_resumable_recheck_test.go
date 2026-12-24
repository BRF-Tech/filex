package handlers_test

// One request sends a file for hours. Whoever sends it is judged again before
// the file is stored, and while it is still arriving: a key taken back, or an
// account switched off, meanwhile stores nothing.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
	"github.com/brf-tech/filex/backend/internal/auth/drivers/apitoken"
	"github.com/brf-tech/filex/backend/internal/model"
)

// withKey is the fixture used by a client that holds only an API key.
func (f *stagedFixture) withKey(t *testing.T, scopes string, lives time.Duration) (*stagedFixture, int64) {
	t.Helper()
	var until *time.Time
	if lives > 0 {
		at := time.Now().Add(lives)
		until = &at
	}
	const plain = "a-phone-key"
	tok, err := f.store.CreateAPIToken(context.Background(), &model.APIToken{
		UserID: f.userID, Label: "phone", TokenHash: apitoken.HashToken(plain), Scopes: scopes, Kind: model.TokenKindApp,
		ExpiresAt: until,
	})
	require.NoError(t, err)
	phone := *f
	phone.client = &http.Client{Transport: keyed{plain}}
	return &phone, tok.ID
}

type keyed struct{ key string }

func (k keyed) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+k.key)
	return http.DefaultTransport.RoundTrip(r)
}

type takenBack struct {
	name   string
	scopes string // "": the person's own session
	do     func(t *testing.T, f *stagedFixture, key int64)
	status int
	lives  time.Duration // 0: the key does not run out
}

func takenBackCases() []takenBack {
	ctx := context.Background()
	scopes := func(s string) func(*testing.T, *stagedFixture, int64) {
		return func(t *testing.T, f *stagedFixture, key int64) {
			require.NoError(t, f.store.UpdateAPITokenScopes(ctx, key, s))
		}
	}
	off := func(t *testing.T, f *stagedFixture, _ int64) {
		require.NoError(t, f.store.SetUserEnabled(ctx, f.userID, false))
	}
	return []takenBack{
		{"the key is deleted", "read,write", func(t *testing.T, f *stagedFixture, key int64) {
			require.NoError(t, f.store.DeleteAPIToken(ctx, key))
		}, http.StatusUnauthorized, 0},
		{"the key runs out", "read,write", func(*testing.T, *stagedFixture, int64) { time.Sleep(3 * time.Second) }, http.StatusUnauthorized, 2 * time.Second},
		{"the key may only read", "read,write", scopes("read"), http.StatusForbidden, 0},
		{"the key is held to another folder", "read,write", scopes("read,write,root:main://other"), http.StatusForbidden, 0},
		{"the key's account is switched off", "read,write", off, http.StatusForbidden, 0},
		{"the session's account is switched off", "", off, http.StatusForbidden, 0},
	}
}

func (c takenBack) client(t *testing.T, f *stagedFixture) (*stagedFixture, int64) {
	if c.scopes == "" {
		return f, 0
	}
	return f.withKey(t, c.scopes, c.lives)
}

func TestResumable_WhatIsTakenBackMeanwhileStoresNothing(t *testing.T) {
	for _, c := range append(takenBackCases(), takenBack{"nothing is", "read,write", func(*testing.T, *stagedFixture, int64) {}, http.StatusCreated, 0}) {
		t.Run(c.name, func(t *testing.T) {
			f := newStagedFixture(t)
			by, key := c.client(t, f)
			file := randomBytes(200 << 10)
			body := &onRead{Reader: bytes.NewReader(file), then: func() {
				time.Sleep(300 * time.Millisecond) // the request is past its first check
				c.do(t, f, key)
			}}
			a, err := by.ask(t, http.MethodPost, resumableAt("late.bin"), body, int64(len(file)), "Upload-Complete", "?1")
			require.NoError(t, err)
			require.Equal(t, c.status, a.status, "%v", a.body)
			if c.status == http.StatusCreated {
				f.stored(t, a, "late.bin", file)
				return
			}
			time.Sleep(200 * time.Millisecond)
			require.NoFileExists(t, filepath.Join(f.rootDir, "late.bin"))
			n, err := f.store.GetStagedUpload(context.Background(), stagingDirsOnDisk(t, f.dataDir)[0])
			require.NoError(t, err)
			require.Equal(t, model.StagedUploadStaging, n.State, "it was committed")
		})
	}
}

// It does not have to arrive whole to be refused.
func TestResumable_WhatIsTakenBackEndsARunningUpload(t *testing.T) {
	defer handlers.SetResumableRecheck(time.Millisecond)()
	for _, c := range takenBackCases() {
		t.Run(c.name, func(t *testing.T) {
			f := newStagedFixture(t)
			by, key := c.client(t, f)
			file := randomBytes(13 << 20)
			pr, pw := io.Pipe()
			defer pw.Close()
			type result struct {
				a   resumableAnswer
				err error
			}
			done := make(chan result, 1)
			go func() {
				a, err := by.ask(t, http.MethodPost, resumableAt("cut.bin"), pr, int64(len(file)), "Upload-Complete", "?1")
				done <- result{a, err}
			}()
			_, err := pw.Write(file[:5<<20])
			require.NoError(t, err)
			at := f.eventuallyReceived(t, 4<<20)
			c.do(t, f, key)
			go func() { _, _ = pw.Write(file[5<<20 : 12<<20]) }()
			select {
			case r := <-done:
				if r.err == nil { // the connection may close under the bytes still coming
					require.Equal(t, c.status, r.a.status, "%v", r.a.body)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the upload is still being taken")
			}
			row, err := f.store.GetStagedUpload(context.Background(), at)
			require.NoError(t, err)
			require.EqualValues(t, 4<<20, row.ReceivedBytes, "a part that came after was kept")
			require.NoFileExists(t, filepath.Join(f.rootDir, "cut.bin"))
		})
	}
}

// eventuallyReceived waits until the one upload there is says it has n bytes,
// and returns its id.
func (f *stagedFixture) eventuallyReceived(t *testing.T, n int64) (id string) {
	t.Helper()
	require.Eventually(t, func() bool {
		dirs, err := os.ReadDir(filepath.Join(f.dataDir, "uploads"))
		if err != nil || len(dirs) != 1 {
			return false
		}
		id = dirs[0].Name()
		row, err := f.store.GetStagedUpload(context.Background(), id)
		return err == nil && row.ReceivedBytes >= n
	}, 10*time.Second, 20*time.Millisecond, "a running upload does not say how far it is")
	return id
}

// A slow line: nothing arrives for longer than an idle upload is kept.
func TestResumable_TheSweeperLeavesARunningUpload(t *testing.T) {
	f := newStagedFixture(t)
	f.deps.StagedUploads.TTL = time.Second
	file := randomBytes(6 << 20)
	pr, pw := io.Pipe()
	defer pw.Close()
	done := make(chan resumableAnswer, 1)
	go func() {
		a, _ := f.ask(t, http.MethodPost, resumableAt("slow.bin"), pr, int64(len(file)), "Upload-Complete", "?1")
		done <- a
	}()
	_, err := pw.Write(file[:1<<20])
	require.NoError(t, err)
	time.Sleep(3 * time.Second)
	rows, _ := f.deps.StagedUploads.Sweep(context.Background())
	require.Zero(t, rows, "an upload that is being sent was taken for an idle one")
	_, err = pw.Write(file[1<<20:])
	require.NoError(t, err)
	select {
	case a := <-done:
		f.stored(t, a, "slow.bin", file)
	case <-time.After(20 * time.Second):
		t.Fatal("never answered")
	}
}
