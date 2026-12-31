package cliclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// `--totp` is advised to somebody who gave no code, not to somebody whose code
// was refused: they read the server's sentence about it.
func TestLogin_TheTotpAdviceIsForASignInWithoutACode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid two-factor code","message":"The verification code was used already.","totp_required":true}`))
	}))
	defer srv.Close()
	c := New(Conn{URL: srv.URL})

	_, err := c.Login(context.Background(), LoginRequest{Email: "ada", Password: "x"})
	require.ErrorContains(t, err, "pass --totp <code>")
	_, err = c.Login(context.Background(), LoginRequest{Email: "ada", Password: "x", TOTP: "123456"})
	require.ErrorContains(t, err, "The verification code was used already.")
	require.NotContains(t, err.Error(), "--totp")
}
