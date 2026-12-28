package davlogin

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequire(t *testing.T) {
	l, err := New()
	require.NoError(t, err)
	other, err := New()
	require.NoError(t, err)
	require.NotEqual(t, l.user, other.user)
	require.NotEqual(t, l.password, other.password)

	h := l.Require(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	ask := func(user, password string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PROPFIND", "/", nil)
		if user != "" {
			r.SetBasicAuth(user, password)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	for _, c := range [][2]string{{"", ""}, {l.user, ""}, {l.user, other.password}, {other.user, l.password}} {
		rec := ask(c[0], c[1])
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		require.Contains(t, rec.Header().Get("WWW-Authenticate"), "Basic ")
	}
	require.Equal(t, http.StatusNoContent, ask(l.user, l.password).Code)
}

func TestPasswordIsNotPrinted(t *testing.T) {
	l, err := New()
	require.NoError(t, err)
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		require.NotContains(t, fmt.Sprintf(f, l), l.password)
		require.NotContains(t, fmt.Sprintf(f, struct{ L *Login }{l}), l.password)
	}
}

func TestFileAndInput(t *testing.T) {
	l, err := New()
	require.NoError(t, err)
	p, err := l.File(t.TempDir())
	require.NoError(t, err)
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	in, err := io.ReadAll(l.Input())
	require.NoError(t, err)
	require.Equal(t, string(in), string(b))
	require.Equal(t, l.user+"\n"+l.password+"\n", string(b))
	if runtime.GOOS != "windows" {
		st, err := os.Stat(p)
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	}
	in, err = io.ReadAll((*Login)(nil).Input())
	require.NoError(t, err)
	require.Equal(t, "\n\n", string(in))
}
