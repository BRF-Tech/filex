package importer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/netguard"
	"github.com/brf-tech/filex/backend/internal/storage/drivers/webdav"
	"github.com/brf-tech/filex/backend/internal/testutil/fakecloud"
)

func code(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

func TestNormalizeAddress(t *testing.T) {
	for in, want := range map[string]string{
		"cloud.example.com":                                  "https://cloud.example.com",
		" https://Cloud.Example.com/ ":                       "https://cloud.example.com",
		"https://example.com/nextcloud/":                     "https://example.com/nextcloud",
		"https://example.com/nextcloud/index.php/apps/files": "https://example.com/nextcloud",
		"https://example.com/apps/files/files/12?dir=/a":     "https://example.com",
		"https://example.com:8443/login#x":                   "https://example.com:8443",
		"https://example.com/remote.php/dav/files/ay":        "https://example.com",
	} {
		got, err := NormalizeAddress(in, Rules{})
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for in, want := range map[string]string{
		"file:///etc/passwd": CodeBadAddress, "https://": CodeBadAddress, "https://a:b@example.com": CodeBadAddress,
		"javascript:alert(1)": CodeBadAddress, "http://example.com": CodePlainHTTP, "https://192.168.1.9": CodePrivate,
	} {
		_, err := NormalizeAddress(in, Rules{})
		assert.Equal(t, want, code(err), in)
	}
	got, err := NormalizeAddress("http://192.168.1.9/nc", Rules{AllowPrivate: true})
	require.NoError(t, err)
	assert.Equal(t, "http://192.168.1.9/nc", got)
}

// A server that answers with a redirect is refused, and never followed: not
// by the sign-in, and not by a run that reads files with the credential.
func TestARedirectIsNotFollowed(t *testing.T) {
	var asked int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked++ }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	ctx, rules := context.Background(), Rules{Loopback: true}
	_, err := StartSignIn(ctx, srv.URL, rules)
	assert.Equal(t, CodeRedirected, code(err))
	_, err = SignInWithPassword(ctx, srv.URL, "ay", "pw", rules)
	assert.Equal(t, CodeRedirected, code(err))
	d, err := Open(ctx, &model.ImportSource{Provider: model.ProviderNextcloud, URL: srv.URL, Login: "ay", Account: "ay"}, "pw", rules)
	require.NoError(t, err)
	_, err = d.List(ctx, "")
	require.Error(t, err)
	assert.Equal(t, CodeRedirected, Classify(err).Code)
	_, err = d.Read(ctx, "a.txt")
	require.Error(t, err)
	assert.Zero(t, asked, "the other address was asked")
}

// The address is judged at every connection, by the address that is dialled:
// a name that turned to an inner address after the sign-in is refused then.
func TestANameThatTurnsInwardIsRefusedWhenItIsUsed(t *testing.T) {
	cloud := fakecloud.New(t)
	_, port, err := net.SplitHostPort(cloud.Listener.Addr().String())
	require.NoError(t, err)
	src := &model.ImportSource{Provider: model.ProviderNextcloud, URL: "https://localhost:" + port, Login: fakecloud.Login, Account: fakecloud.UserID}
	for _, rules := range []Rules{{}, {AllowPrivate: true}} {
		d, err := Open(context.Background(), src, fakecloud.Password, rules)
		require.NoError(t, err, "a name says nothing about where it leads")
		_, err = d.List(context.Background(), "")
		require.ErrorIs(t, err, netguard.ErrPrivateTarget)
		assert.Equal(t, CodePrivate, Classify(err).Code)
	}
}

func TestTheSignInPageIsAtTheAddressThatWasTyped(t *testing.T) {
	got, err := onServer("https://c.example/nc", "http://evil.example/nc/login/v2/flow/x?a=1")
	require.NoError(t, err)
	assert.Equal(t, "https://c.example/nc/login/v2/flow/x?a=1", got)
	for _, page := range []string{"", "javascript:alert(1)", "https://c.example/other", "//evil.example/x", "/nc/../../x"} {
		_, err := onServer("https://c.example/nc", page)
		assert.Error(t, err, page)
	}
}

func TestOnlyAMintedPasswordIsTakenBack(t *testing.T) {
	cloud := fakecloud.New(t)
	src := &model.ImportSource{Provider: model.ProviderNextcloud, URL: cloud.URL, Login: fakecloud.Login, Account: fakecloud.UserID}
	require.NoError(t, Revoke(context.Background(), src, fakecloud.Password, Rules{Loopback: true}))
	assert.Zero(t, cloud.Revoked())
	src.Minted = true
	require.NoError(t, Revoke(context.Background(), src, fakecloud.Password, Rules{Loopback: true}))
	assert.Equal(t, 1, cloud.Revoked())
}

var _ Source = (*webdav.Driver)(nil)
