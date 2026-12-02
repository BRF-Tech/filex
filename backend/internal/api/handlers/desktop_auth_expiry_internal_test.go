package handlers

// A grant that waited past its life is not exchanged (task #370): the
// exchange answers "unknown or expired" and mints nothing, whichever kind it
// is. In-package: the clock of a grant is its own field, set here, instead of
// a test that waits five minutes.

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/model"
)

func TestDesktopAuth_AnExpiredGrantIsNotExchanged(t *testing.T) {
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	for _, source := range []string{model.TokenSourceDesktop, model.TokenSourceConnect} {
		t.Run(source, func(t *testing.T) {
			h := NewDesktopAuth(nil)
			redirect := ""
			if source == model.TokenSourceConnect {
				redirect = "https://mail.example.test/cb"
			}
			h.pending["st"] = &desktopPending{
				challenge: challenge, code: "c0de", userID: 1, source: source, redirect: redirect,
				expires: time.Now().Add(-time.Second),
			}
			body := `{"state":"st","code":"c0de","verifier":"` + verifier + `","redirect_uri":"` + redirect + `"}`
			rec := httptest.NewRecorder()
			h.Exchange(rec, httptest.NewRequest(http.MethodPost, "/api/auth/connect/exchange", strings.NewReader(body)))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "expired")
			assert.Empty(t, h.pending, "an expired grant is dropped")
		})
	}
}

func TestDesktopAuth_GrantLifetimes(t *testing.T) {
	// The redirect's code is on its way to the app, which exchanges it at
	// once; the desktop's waits for a person who may sign in with MFA first.
	assert.Equal(t, 5*time.Minute, connectTTL)
	assert.Equal(t, 10*time.Minute, desktopTTL)
}
