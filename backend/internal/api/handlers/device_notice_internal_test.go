package handlers

// A device let into an account is told to its person (EventDeviceConnected),
// through each of the three ways in: the desktop app's exchange, an app
// allowed by redirect, a phone from a QR code.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
)

func TestDeviceNotice_EveryWayInTellsThePersonOnce(t *testing.T) {
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	exchange := func(h *DesktopAuth, uid int64, source, redirect, sent string) int {
		h.pending["st"] = &desktopPending{
			challenge: challenge, code: "c0de", userID: uid, label: "Office PC", scopes: "read",
			source: source, redirect: redirect, stamp: auth.SignInStamp(&model.User{PasswordHash: "hash"}), expires: time.Now().Add(time.Minute),
		}
		w := httptest.NewRecorder()
		h.Exchange(w, httptest.NewRequest(http.MethodPost, "/api/auth/desktop/exchange", strings.NewReader(
			`{"state":"st","code":"`+sent+`","verifier":"`+verifier+`","redirect_uri":"`+redirect+`"}`)))
		return w.Code
	}
	phone := func(h *DesktopAuth, uid int64) int {
		d := NewDevicePair(h)
		claim := sha256.Sum256([]byte("claim"))
		p := &devicePairing{
			id: "p1", userID: uid, scopes: "read", name: "Office PC", state: deviceAllowed, claim: claim,
			challenge: challenge, stamp: auth.SignInStamp(&model.User{PasswordHash: "hash"}), plain: "plain-key", expires: time.Now().Add(time.Minute),
		}
		d.byID[p.id], d.byClaim[claim] = p, p
		code := 0
		// The phone asks again when an answer is lost: still one notice.
		for range 2 {
			w := httptest.NewRecorder()
			d.Confirm(w, httptest.NewRequest(http.MethodPost, "/api/auth/device/confirm",
				strings.NewReader(`{"claim":"claim","verifier":"`+verifier+`"}`)))
			code = w.Code
		}
		return code
	}

	for name, c := range map[string]struct {
		in     func(h *DesktopAuth, uid int64) int
		status int
		told   int
		title  string
		link   string
	}{
		"desktop": {func(h *DesktopAuth, uid int64) int { return exchange(h, uid, model.TokenSourceDesktop, "", "c0de") },
			http.StatusOK, 1, "Yeni cihaz bağlandı: Office PC", "https://files.example.test/drive/home?settings=devices"},
		"an app allowed by redirect": {func(h *DesktopAuth, uid int64) int {
			return exchange(h, uid, model.TokenSourceConnect, "https://mail.example.test/cb", "c0de")
		}, http.StatusOK, 1, "Hesabınıza uygulama bağlandı: Office PC", "https://files.example.test/drive/home?settings=api-keys"},
		"a phone": {phone, http.StatusOK, 1, "Yeni cihaz bağlandı: Office PC", "https://files.example.test/drive/home?settings=devices"},
		"a refused code": {func(h *DesktopAuth, uid int64) int { return exchange(h, uid, model.TokenSourceDesktop, "", "wrong") },
			http.StatusForbidden, 0, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			_, store := dbtest.NewTestDB(t)
			me, err := store.CreateUser(ctx, "me@notice.test", "hash", model.RoleUser, "tr", "Europe/Istanbul")
			require.NoError(t, err)
			other, err := store.CreateUser(ctx, "other@notice.test", "hash", model.RoleUser, "en", "UTC")
			require.NoError(t, err)
			var mu sync.Mutex
			mails := map[string]notify.MailContent{}
			svc := notify.New(store, notify.Config{RetryBackoffs: []time.Duration{}, Mail: func(_ context.Context, _, to string, c notify.MailContent) error {
				mu.Lock()
				defer mu.Unlock()
				mails[to] = c
				return nil
			}})
			h := NewDesktopAuth(store)
			h.Notify = svc
			h.Origin = func(*http.Request) string { return "https://files.example.test" }

			require.Equal(t, c.status, c.in(h, me.ID))
			svc.Stop() // waits for the email

			rows, _, err := svc.List(ctx, &me.ID, notify.MemberBell, false, 50, 0)
			require.NoError(t, err)
			require.Len(t, rows, c.told)
			theirs, _, err := svc.List(ctx, &other.ID, notify.AdminBell, false, 50, 0)
			require.NoError(t, err)
			assert.Empty(t, theirs, "somebody else, an administrator included, is not told")
			if c.told == 0 {
				assert.Empty(t, mails)
				return
			}
			said := notify.Say("tr", rows[0])
			assert.Equal(t, string(notify.EventDeviceConnected), rows[0].Event)
			assert.Equal(t, c.title, said.Title)
			require.NotNil(t, rows[0].Target)
			assert.Equal(t, model.TargetSettings, rows[0].Target.Kind)
			assert.Equal(t, c.link, "https://files.example.test/drive/home?settings="+rows[0].Target.ID, "a click and the email open the same place")
			assert.Contains(t, said.Body, "192.0.2.1", "the address it came from")
			assert.Contains(t, said.Body, "(UTC+03:00)", "on the person's clock")
			require.Len(t, mails, 1)
			assert.Equal(t, c.title, mails["me@notice.test"].Title)
			assert.Equal(t, c.link, mails["me@notice.test"].Link)
		})
	}
}
