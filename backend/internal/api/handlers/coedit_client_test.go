package handlers_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/cliclient"
	"github.com/brf-tech/filex/backend/internal/coedit"
	"github.com/brf-tech/filex/backend/internal/coeditclient"
	"github.com/brf-tech/filex/backend/internal/e2edecrypt"
	"github.com/brf-tech/filex/backend/internal/textot"
)

// The command line's member (internal/coeditclient) against this relay: an
// ordinary folder's text and an encrypted one's.
func TestCoeditClient_AgainstTheRelay(t *testing.T) {
	f := newAppFixture(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	c := cliclient.New(cliclient.Conn{URL: f.srv.URL, Token: issueToken(t, f.store, 1, fullScopes, nil)})
	key := bytes.Repeat([]byte{7}, 32)
	enc, err := e2edecrypt.EncryptContent(key, []byte("plan\r\n"), rand.Reader)
	require.NoError(t, err)
	f.writeFile(t, "docs/a.md", "plan\r\n")
	f.markEncrypted(t, f.st, f.root, "kasa")
	f.writeFile(t, "kasa/a.md", string(enc))

	for _, at := range []struct {
		path string
		key  []byte
	}{{"docs/a.md", nil}, {"kasa/a.md", key}} {
		t.Run(at.path, func(t *testing.T) {
			o := coeditclient.Options{Client: c, Path: "main://" + at.path, FolderKey: at.key}
			a, err := coeditclient.Join(ctx, o)
			require.NoError(t, err)
			b, err := coeditclient.Join(ctx, o)
			require.NoError(t, err)
			for i, s := range []*coeditclient.Session{a, b} {
				op, err := textot.Change(textot.Len(s.Text()), i*4, 0, string(rune('A'+i)))
				require.NoError(t, err)
				require.NoError(t, s.AppendText(op))
			}
			_, err = a.Save(ctx)
			require.NoError(t, err)
			_, err = b.Save(ctx)
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				a.Entries()
				b.Entries()
				return a.Text() == "AplanB\r\n" && b.Text() == a.Text()
			}, 10*time.Second, 5*time.Millisecond, "%q %q", a.Text(), b.Text())
			st, err := coeditclient.StatusOf(ctx, c, o.Path)
			require.NoError(t, err)
			require.True(t, st.Active)
			require.Equal(t, coedit.TextApp, st.App)
			require.Equal(t, coedit.TextApp, coeditclient.TextApp)
			require.Equal(t, []coeditclient.Member{b.Me()}, a.Members())
			require.Equal(t, []coeditclient.Member{a.Me()}, b.Members())
			require.Len(t, st.Members, 1, "one person in two windows")
			require.NoError(t, a.Leave(ctx))
			require.NoError(t, b.Leave(ctx))
			raw, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(at.path)))
			require.NoError(t, err)
			if at.key != nil {
				raw, err = e2edecrypt.DecryptContent(at.key, raw)
				require.NoError(t, err)
			}
			require.Equal(t, "AplanB\r\n", string(raw))
		})
	}
}
