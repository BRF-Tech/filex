package publicaddr

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/basepath"
	"github.com/brf-tech/filex/backend/internal/clientip"
	"github.com/brf-tech/filex/backend/internal/config"
)

type memStore struct {
	mu   sync.Mutex
	rows map[string]string
	fail error
}

func (m *memStore) GetSetting(_ context.Context, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return "", m.fail
	}
	v, ok := m.rows[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

func (m *memStore) UpsertSetting(_ context.Context, key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]string{}
	}
	m.rows[key] = value
	return nil
}

func unset() config.Config {
	cfg := config.Default()
	cfg.PublicURL, cfg.PublicURLSet, cfg.PublicURLFrom = config.DefaultPublicURL, false, ""
	return cfg
}

// The order is the environment, the file, the panel, the guess; the two
// deployment sources pin it, and the panel's value is kept (and shown) under
// them without applying.
func TestAddress_ResolutionOrder(t *testing.T) {
	ctx := context.Background()
	st := &memStore{rows: map[string]string{SettingKey: "https://panel.example.com"}}

	a := New(unset(), st)
	assert.Equal(t, config.DefaultPublicURL, a.URL(), "before Load: the guess")
	assert.False(t, a.Set())
	require.NoError(t, a.Load(ctx))
	u, src := a.Configured()
	assert.Equal(t, "https://panel.example.com", u)
	assert.Equal(t, SourcePanel, src)
	assert.Equal(t, "https://panel.example.com", a.URL())
	assert.True(t, a.Set())
	assert.False(t, a.Pinned())

	for _, from := range []string{config.PublicURLFromEnv, config.PublicURLFromConfig} {
		cfg := unset()
		cfg.PublicURL, cfg.PublicURLSet, cfg.PublicURLFrom = "https://deploy.example.com/", true, from
		p := New(cfg, st)
		require.NoError(t, p.Load(ctx))
		u, src := p.Configured()
		assert.Equal(t, "https://deploy.example.com", u, from)
		assert.Equal(t, Source(from), src)
		assert.True(t, p.Pinned(), from)
		assert.Equal(t, "https://panel.example.com", p.Stored(), "the panel's value is kept under a pinned one")
		_, err := p.Save(ctx, "https://other.example.com")
		assert.ErrorIs(t, err, ErrPinned, "%s: the panel cannot change a pinned address", from)
	}

	// Nobody said: the guess, under the base path.
	cfg := unset()
	cfg.BasePath = "/filex"
	cfg.PublicURL = config.DefaultPublicURL + "/filex"
	g := New(cfg, &memStore{})
	require.NoError(t, g.Load(ctx))
	assert.Equal(t, config.DefaultPublicURL+"/filex", g.URL())
	assert.False(t, g.Set())
	assert.Equal(t, SourceNone, func() Source { _, s := g.Configured(); return s }())
}

// A Config put together by hand (tests, an embedder) that names another
// address without PublicURLSet is that address, configured: it must never
// become "nobody said", which would let request addresses into links.
func TestAddress_AHandBuiltConfigIsTakenAtItsWord(t *testing.T) {
	cfg := unset()
	cfg.PublicURL = "http://test.local"
	a := New(cfg, nil)
	assert.True(t, a.Set())
	assert.True(t, a.Pinned())
	assert.Equal(t, "http://test.local", a.URL())
	assert.False(t, a.Declared(), "nobody SAID it: no banner lifted, no trusted origin")

	cfg.PublicURLSet = true
	assert.True(t, New(cfg, nil).Declared())
	p := New(unset(), &memStore{})
	_, err := p.Save(context.Background(), "https://files.example.com")
	require.NoError(t, err)
	assert.True(t, p.Declared(), "the panel's value is declared")
}

func TestAddress_SaveAppliesAtOnceAndClears(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	a := New(unset(), st)
	require.NoError(t, a.Load(ctx))

	var seen []string
	a.OnChange(func(u string) { seen = append(seen, u) })

	got, err := a.Save(ctx, "  HTTPS://Files.Example.com:443/  ")
	require.NoError(t, err)
	assert.Equal(t, "https://files.example.com", got, "normalised: scheme and host lower case, default port and trailing slash dropped")
	assert.Equal(t, "https://files.example.com", st.rows[SettingKey])
	assert.Equal(t, "https://files.example.com", a.URL())
	assert.True(t, a.Set())

	got, err = a.Save(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, "", got)
	assert.Equal(t, config.DefaultPublicURL, a.URL(), "cleared: the guess again")
	assert.False(t, a.Set())
	assert.Equal(t, []string{"https://files.example.com", config.DefaultPublicURL}, seen)

	_, err = a.Save(ctx, "ftp://files.example.com")
	var ce *CheckError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, CodeScheme, ce.Code)
	assert.False(t, a.Set(), "a refused value changes nothing")
}

// A row that no longer fits (the base path changed since it was saved) is
// ignored: the install says "not set" again instead of handing out links
// that 404.
func TestAddress_AStoredValueThatNoLongerFitsIsIgnored(t *testing.T) {
	ctx := context.Background()
	cfg := unset()
	cfg.BasePath = "/filex"
	cfg.PublicURL = config.DefaultPublicURL + "/filex"
	a := New(cfg, &memStore{rows: map[string]string{SettingKey: "https://files.example.com/other"}})
	require.NoError(t, a.Load(ctx))
	assert.False(t, a.Set())
	assert.Equal(t, config.DefaultPublicURL+"/filex", a.URL())

	b := New(unset(), &memStore{fail: errors.New("disk on fire")})
	assert.Error(t, b.Load(ctx))
	assert.False(t, b.Set())
}

func TestCheck(t *testing.T) {
	cfg := unset()
	cfg.AppUIOrigin = "https://apps.example.com"
	root := New(cfg, nil)
	under := func() *Address {
		c := unset()
		c.BasePath = "/filex"
		c.PublicURL = config.DefaultPublicURL + "/filex"
		return New(c, nil)
	}()

	for _, tc := range []struct {
		a    *Address
		in   string
		want string
		code string
	}{
		{root, "https://files.example.com", "https://files.example.com", ""},
		{root, "https://files.example.com/", "https://files.example.com", ""},
		{root, "http://192.168.1.20:5212", "http://192.168.1.20:5212", ""},
		{root, "http://[::1]:5212/", "http://[::1]:5212", ""},
		{root, "HTTP://NAS.Local:80", "http://nas.local", ""},
		{under, "https://files.example.com", "https://files.example.com/filex", ""},
		{under, "https://files.example.com/filex/", "https://files.example.com/filex", ""},
		{under, "https://files.example.com/other", "", CodePath},
		{root, "https://files.example.com/filex", "", CodePath},
		{root, "files.example.com", "", CodeNotURL},
		{root, "https://files example.com", "", CodeNotURL},
		{root, `https://files.example.com\@evil.example`, "", CodeNotURL},
		{root, "ftp://files.example.com", "", CodeScheme},
		{root, "javascript://files.example.com", "", CodeScheme},
		{root, "https://user:pw@files.example.com", "", CodeUserinfo},
		{root, "https://files.example.com/?a=1", "", CodeQuery},
		{root, "https://files.example.com/#top", "", CodeFragment},
		{root, "https://", "", CodeHost},
		{root, "https://files.example.com:http", "", CodeNotURL},
		{root, "https://apps.example.com", "", CodeTaken},
	} {
		got, err := tc.a.Check(tc.in)
		if tc.code == "" {
			if assert.NoError(t, err, tc.in) {
				assert.Equal(t, tc.want, got, tc.in)
			}
			continue
		}
		var ce *CheckError
		if assert.ErrorAs(t, err, &ce, tc.in) {
			assert.Equal(t, tc.code, ce.Code, "%s: %s", tc.in, ce.Msg)
		}
	}
}

// The forwarded headers are believed only from a trusted proxy (the default
// set: loopback). From anybody else the request's own Host and TLS state
// decide.
func TestRequestOrigin(t *testing.T) {
	set, err := clientip.ParseList("loopback")
	require.NoError(t, err)
	t.Cleanup(clientip.SetSource(func() *clientip.Set { return set }))

	req := func(peer, host string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/admin/public-address", nil)
		r.RemoteAddr = peer
		r.Host = host
		return r
	}

	r := req("203.0.113.9:5555", "files.example.com")
	assert.Equal(t, "http://files.example.com", RequestOrigin(r))
	r.TLS = &tls.ConnectionState{}
	assert.Equal(t, "https://files.example.com", RequestOrigin(r))

	// Forged by a client that is not a proxy: ignored.
	r = req("203.0.113.9:5555", "files.example.com")
	r.Header.Set("X-Forwarded-Host", "evil.example")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("Forwarded", "host=evil.example;proto=https")
	assert.Equal(t, "http://files.example.com", RequestOrigin(r))

	// From the proxy in front of filex: believed.
	r = req("127.0.0.1:5555", "127.0.0.1:5212")
	r.Header.Set("X-Forwarded-Host", "files.example.com, inner.example")
	r.Header.Set("X-Forwarded-Proto", "https")
	assert.Equal(t, "https://files.example.com", RequestOrigin(r))
	r = req("127.0.0.1:5555", "127.0.0.1:5212")
	r.Header.Set("Forwarded", `for=198.51.100.7;host="files.example.com:8443";proto=https`)
	assert.Equal(t, "https://files.example.com:8443", RequestOrigin(r))
	r = req("127.0.0.1:5555", "127.0.0.1:5212")
	r.Header.Set("X-Forwarded-Proto", "gopher")
	assert.Equal(t, "http://127.0.0.1:5212", RequestOrigin(r), "an unknown scheme is not taken")

	// Not a host: nothing, rather than a broken address.
	r = req("127.0.0.1:5555", "127.0.0.1:5212")
	r.Header.Set("X-Forwarded-Host", "evil.example/path@x")
	assert.Equal(t, "", RequestOrigin(r))

	// Under the base path the request arrived on.
	r = req("203.0.113.9:5555", "files.example.com")
	r = r.WithContext(basepath.With(r.Context(), "/filex"))
	assert.Equal(t, "http://files.example.com/filex", RequestOrigin(r))
	assert.Equal(t, "", RequestOrigin(nil))
}
