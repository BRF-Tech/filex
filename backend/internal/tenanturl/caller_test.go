package tenanturl_test

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/publicaddr"
	"github.com/brf-tech/filex/backend/internal/tenanturl"
)

const guess = "http://localhost:5212"

// signedIn stands in for auth.UserFrom: the test marks the request.
type signedKey struct{}

func signed(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), signedKey{}, true))
}

func isSigned(r *http.Request) bool { v, _ := r.Context().Value(signedKey{}).(bool); return v }

func callerResolver(addr *publicaddr.Address) tenanturl.Resolver {
	rv := tenanturl.New(newStore(), addr.URL(), false)
	rv.Address = addr
	rv.Signed = isSigned
	rv.RequestOrigin = publicaddr.RequestOrigin
	return rv
}

// While nobody named the install's address, a link handed back to the
// signed-in person who asked for it takes the address that person reached
// filex at (task #408): the share dialog no longer shows localhost:5212.
// Every other path - an anonymous request, a link built for a mail
// (FromRequest, ForStorage), an install whose address is named - keeps the
// configured address or the guess.
func TestForCaller_EchoesOnlyToTheSignedInCallerOfAnUnsetInstall(t *testing.T) {
	trustOnly(t, "loopback")
	unset := callerResolver(publicaddr.Static(guess, false))

	r := fromPeer("198.51.100.4:5555", "nas.local:5299", nil)
	assert.Equal(t, guess, unset.ForCaller(r), "anonymous: never the request's address")
	assert.Equal(t, "http://nas.local:5299", unset.ForCaller(signed(r)), "signed in: the address they reached filex at")
	assert.Equal(t, guess, unset.FromRequest(signed(r)), "FromRequest - every mail - never reads the request")
	assert.Equal(t, guess, unset.ForStorage(context.Background(), 42))

	// Forwarded headers from a client that is not a proxy are its own word.
	r = signed(fromPeer("198.51.100.4:5555", "nas.local:5299", map[string]string{
		"X-Forwarded-Host": "evil.example", "X-Forwarded-Proto": "https",
	}))
	assert.Equal(t, "http://nas.local:5299", unset.ForCaller(r))
	// From the proxy in front of filex they are believed.
	r = signed(fromPeer("127.0.0.1:5555", "127.0.0.1:5212", map[string]string{
		"X-Forwarded-Host": "files.example.com", "X-Forwarded-Proto": "https",
	}))
	assert.Equal(t, "https://files.example.com", unset.ForCaller(r))

	// Named (the environment, the file, the panel): the request never moves it.
	named := callerResolver(publicaddr.Static("https://files.example.com", true))
	r = signed(fromPeer("198.51.100.4:5555", "evil.example", nil))
	assert.Equal(t, "https://files.example.com", named.ForCaller(r))

	// A resolver without an Address counts as named: it never echoes.
	bare := tenanturl.New(newStore(), guess, false)
	bare.Signed = isSigned
	bare.RequestOrigin = publicaddr.RequestOrigin
	assert.Equal(t, guess, bare.ForCaller(r))

	// Nor does one nobody handed a way to read the request's address.
	blind := callerResolver(publicaddr.Static(guess, false))
	blind.RequestOrigin = nil
	assert.Equal(t, guess, blind.ForCaller(signed(fromPeer("198.51.100.4:5555", "nas.local:5299", nil))))
}

// ForStorageCaller is ForCaller for code that has only a context (the AI and
// ShareX doors build their links from a storage): WithCaller carries the
// caller's address there, and only an unset install's fallback gives way to
// it.
func TestForStorageCaller_CarriesTheCallersAddressThroughTheContext(t *testing.T) {
	trustOnly(t, "loopback")
	unset := callerResolver(publicaddr.Static(guess, false))

	r := signed(fromPeer("198.51.100.4:5555", "nas.local:5299", nil))
	ctx := unset.WithCaller(r).Context()
	assert.Equal(t, "http://nas.local:5299", unset.ForStorageCaller(ctx, 42))
	assert.Equal(t, guess, unset.ForStorage(ctx, 42), "ForStorage - a link that leaves - ignores the carried address")

	anon := fromPeer("198.51.100.4:5555", "nas.local:5299", nil)
	assert.Equal(t, guess, unset.ForStorageCaller(unset.WithCaller(anon).Context(), 42))
	assert.Equal(t, guess, unset.ForStorageCaller(context.Background(), 42))

	// The panel saves an address: the next link takes it, whatever the
	// context carries.
	st := &memSettings{}
	addr := publicaddr.New(publicaddrConfig(), st)
	require.NoError(t, addr.Load(context.Background()))
	live := callerResolver(addr)
	ctx = live.WithCaller(r).Context()
	assert.Equal(t, "http://nas.local:5299", live.ForStorageCaller(ctx, 42))
	_, err := addr.Save(context.Background(), "https://files.example.com")
	require.NoError(t, err)
	assert.Equal(t, "https://files.example.com", live.ForStorageCaller(ctx, 42))
	assert.Equal(t, "https://files.example.com", live.FromRequest(r))
}

type memSettings struct{ rows map[string]string }

func (m *memSettings) GetSetting(_ context.Context, key string) (string, error) {
	v, ok := m.rows[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

func (m *memSettings) UpsertSetting(_ context.Context, key, value string) error {
	if m.rows == nil {
		m.rows = map[string]string{}
	}
	m.rows[key] = value
	return nil
}

func publicaddrConfig() config.Config {
	cfg := config.Default()
	cfg.PublicURL, cfg.PublicURLSet, cfg.PublicURLFrom = guess, false, ""
	return cfg
}
