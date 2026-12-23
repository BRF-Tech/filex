package notify_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/notify"
	"github.com/brf-tech/filex/backend/internal/testutil/dbtest"
	"github.com/brf-tech/filex/backend/internal/webpush"
)

// The phone apps' push (push_kinds.go): the same bell and the same payload by
// another road, and a device that is its API key's.

// appleRelay stands in for the relay: it opens each payload with the
// device's own key, as the app would.
type appleRelay struct {
	*httptest.Server
	mu     sync.Mutex
	dev    *handset
	status int
	after  string
	asked  int
	got    []pushed
}

func newAppleRelay(t *testing.T) *appleRelay {
	t.Helper()
	ar := &appleRelay{status: http.StatusAccepted}
	ar.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ar.mu.Lock()
		defer ar.mu.Unlock()
		ar.asked++
		if ar.status != http.StatusAccepted {
			if ar.after != "" {
				w.Header().Set("Retry-After", ar.after)
			}
			w.WriteHeader(ar.status)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var in struct{ Payload string }
		_ = json.Unmarshal(raw, &in)
		sealed, _ := base64.RawURLEncoding.DecodeString(in.Payload)
		plain, err := webpush.Decrypt(sealed, ar.dev.priv, ar.dev.auth)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var p pushed
		_ = json.Unmarshal(plain, &p)
		ar.got = append(ar.got, p)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(ar.Close)
	return ar
}

func (ar *appleRelay) answer(status int, after string) {
	ar.mu.Lock()
	ar.status, ar.after = status, after
	ar.mu.Unlock()
}

func (ar *appleRelay) told() (int, []pushed) {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	return ar.asked, append([]pushed(nil), ar.got...)
}

const iphoneToken = "00fc13adff785122b4ad28809a3420982341241421348097878e577c991de8f0"

// iphone is what the iPhone app hands filex.
func (ar *appleRelay) iphone(t *testing.T, ps *pushService) notify.PushSubscriptionInput {
	t.Helper()
	in := ps.handset(t, "iphone")
	ps.mu.Lock()
	ar.dev = ps.devices["iphone"]
	ps.mu.Unlock()
	return notify.PushSubscriptionInput{Kind: model.PushKindAPNs, DeviceToken: iphoneToken, Environment: "production",
		P256dh: in.P256dh, Auth: in.Auth, Label: "filex on iPhone"}
}

func relaySetup(t *testing.T, store db.Store, ps *pushService, ar *appleRelay) (notify.Service, notify.Pushes) {
	t.Helper()
	cfg := pushConfig(t, ps, "push-test-secret")
	if ar != nil {
		r, err := webpush.NewRelay(ar.URL)
		require.NoError(t, err)
		cfg.Relay = r
	}
	svc, _ := digestService(t, store, &digestClock{}, notify.Config{Push: cfg})
	return svc, svc.(notify.Pushes)
}

func phoneKey(t *testing.T, store db.Store, uid int64, label string) *model.APIToken {
	t.Helper()
	k, err := store.CreateAPIToken(context.Background(), &model.APIToken{UserID: uid, Label: label,
		TokenHash: "hash-" + label, Scopes: "read,write", Kind: model.TokenKindUser})
	require.NoError(t, err)
	return k
}

func TestPushKinds_TheIPhoneAppIsToldWhatABrowserIs(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ps, ar := newPushService(t), newAppleRelay(t)
	svc, p := relaySetup(t, store, ps, ar)
	defer svc.Stop()
	st := newStorage(t, store, "ekip")
	uid := digestUser(t, store, "ayse@example.test", "tr")
	who := notify.PushOwner{UserID: uid}
	ctx := context.Background()
	_, err := p.PushSubscribe(ctx, who, ps.handset(t, "browser"))
	require.NoError(t, err)
	dev, err := p.PushSubscribe(ctx, who, ar.iphone(t, ps))
	require.NoError(t, err)
	require.Equal(t, model.PushKindAPNs, dev.Kind)
	require.Equal(t, "push.apple.com", dev.Service)
	raw, err := json.Marshal(dev)
	require.NoError(t, err)
	require.NotContains(t, string(raw), iphoneToken, "a device's address came back")

	upload(t, svc, uid, st.ID, "Rapor/rapor.pdf")
	require.Equal(t, 2, flush(t, p))
	_, got := ar.told()
	require.Equal(t, ps.received("browser"), got)

	// The relay says the token is dead: forgotten, the browser is not.
	ar.answer(http.StatusGone, "")
	upload(t, svc, uid, st.ID, "Rapor/iki.pdf")
	require.Equal(t, 1, flush(t, p))
	devs, err := p.PushDevices(ctx, who)
	require.NoError(t, err)
	require.Len(t, devs, 1)
	require.Equal(t, model.PushKindWeb, devs[0].Kind)
}

// 429: nothing is lost and the relay is left alone until its Retry-After.
func TestPushKinds_ARelayThatAsksToWaitIsWaitedFor(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ps, ar := newPushService(t), newAppleRelay(t)
	svc, p := relaySetup(t, store, ps, ar)
	defer svc.Stop()
	st := newStorage(t, store, "ekip")
	uid := digestUser(t, store, "ayse@example.test", "tr")
	ctx := context.Background()
	_, err := p.PushSubscribe(ctx, notify.PushOwner{UserID: uid}, ar.iphone(t, ps))
	require.NoError(t, err)

	ar.answer(http.StatusTooManyRequests, "1")
	first := upload(t, svc, uid, st.ID, "Rapor/bir.pdf")
	require.Zero(t, flush(t, p))
	second := upload(t, svc, uid, st.ID, "Rapor/iki.pdf")
	require.Zero(t, flush(t, p))
	asked, _ := ar.told()
	require.Equal(t, 1, asked, "the relay was asked again while it had asked to wait")

	ar.answer(http.StatusAccepted, "")
	require.Eventually(t, func() bool {
		_, _ = p.FlushPush(ctx)
		_, got := ar.told()
		return len(got) == 2
	}, 10*time.Second, 50*time.Millisecond, "what waited was not told")
	_, got := ar.told()
	require.Equal(t, []int64{first, second}, []int64{got[0].ID, got[1].ID})
}

func TestPushKinds_NoRelayNoIPhone(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ps, ar := newPushService(t), newAppleRelay(t)
	svc, p := relaySetup(t, store, ps, nil)
	defer svc.Stop()
	uid := digestUser(t, store, "ayse@example.test", "tr")
	refused := func(in notify.PushSubscriptionInput, code string) {
		t.Helper()
		_, err := p.PushSubscribe(context.Background(), notify.PushOwner{UserID: uid}, in)
		var ref *notify.PushRefusal
		require.ErrorAs(t, err, &ref)
		require.Equal(t, code, ref.Code)
	}
	in := ar.iphone(t, ps)
	refused(in, "push_kind_unavailable")
	in.Kind = "carrier-pigeon"
	refused(in, "push_kind_unavailable")
	require.Equal(t, []string{"webpush", "unifiedpush"}, notify.PushKinds(false))
	require.Equal(t, []string{"webpush", "unifiedpush", "apns"}, notify.PushKinds(true))
}

// The road of a UnifiedPush device is a browser's; the list of push services
// is not. ⚠ The private network stays refused by address and by name.
func TestPushKinds_AUnifiedPushEndpointIsHeldToAList(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ps := newPushService(t)
	cfg := pushConfig(t, ps, "push-test-secret")
	cfg.Endpoints = webpush.Policy{}
	svc, _ := digestService(t, store, &digestClock{}, notify.Config{Push: cfg})
	defer svc.Stop()
	p := svc.(notify.Pushes)
	uid := digestUser(t, store, "ayse@example.test", "tr")
	sub := func(kind, endpoint string) error {
		in := ps.handset(t, "x")
		in.Kind, in.Endpoint = kind, endpoint
		_, err := p.PushSubscribe(context.Background(), notify.PushOwner{UserID: uid}, in)
		return err
	}
	require.NoError(t, sub(model.PushKindUnified, "https://ntfy.sh/upabc?up=1"))
	require.Error(t, sub(model.PushKindWeb, "https://ntfy.sh/upabc?up=1"), "no browser's push service")
	for _, e := range []string{"http://ntfy.sh/upabc", "https://192.168.1.20/up", "https://169.254.169.254/latest", "https://localhost/x", "https://ntfy.home.lan/up"} {
		var ref *notify.PushRefusal
		require.ErrorAs(t, sub(model.PushKindUnified, e), &ref, e)
		require.Equal(t, "push_endpoint_refused", ref.Code)
	}
}

func TestPushKinds_AKeysDevicesAreItsOwnAndGoWithIt(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ps := newPushService(t)
	svc, p := relaySetup(t, store, ps, nil)
	defer svc.Stop()
	st := newStorage(t, store, "ekip")
	uid := digestUser(t, store, "ayse@example.test", "tr")
	ctx := context.Background()
	key1, key2 := phoneKey(t, store, uid, "one"), phoneKey(t, store, uid, "two")
	browser := notify.PushOwner{UserID: uid}
	one, two := notify.PushOwner{UserID: uid, TokenID: key1.ID}, notify.PushOwner{UserID: uid, TokenID: key2.ID}

	_, err := p.PushSubscribe(ctx, browser, ps.handset(t, "browser"))
	require.NoError(t, err)
	in1 := ps.handset(t, "phone1")
	in1.Kind = model.PushKindUnified
	d1, err := p.PushSubscribe(ctx, one, in1)
	require.NoError(t, err)
	in2 := ps.handset(t, "phone2")
	in2.Kind = model.PushKindUnified
	_, err = p.PushSubscribe(ctx, two, in2)
	require.NoError(t, err)

	count := func(who notify.PushOwner) int {
		devs, err := p.PushDevices(ctx, who)
		require.NoError(t, err)
		return len(devs)
	}
	require.Equal(t, 3, count(browser), "the person sees every device")
	require.Equal(t, 1, count(one))

	// Another key's device is one that does not exist.
	ok, err := p.PushForget(ctx, two, d1.ID)
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = p.PushForgetEndpoint(ctx, two, in1.Endpoint)
	require.NoError(t, err)
	require.False(t, ok)
	res, err := p.PushTest(ctx, two)
	require.NoError(t, err)
	require.Equal(t, 1, res.Sent)
	require.Empty(t, ps.received("phone1"))

	upload(t, svc, uid, st.ID, "Rapor/bir.pdf")
	require.Equal(t, 3, flush(t, p))

	// Narrowed to a folder: it may not read the whole bell any more.
	require.NoError(t, store.UpdateAPITokenScopes(ctx, key1.ID, "read,root:ekip://Rapor"))
	upload(t, svc, uid, st.ID, "Gizli/iki.pdf")
	require.Equal(t, 2, flush(t, p))
	require.Len(t, ps.received("phone1"), 1, "a folder's key was told the whole bell")
	require.Zero(t, count(one))

	// Deleted: its device with it.
	require.NoError(t, store.DeleteAPIToken(ctx, key2.ID))
	upload(t, svc, uid, st.ID, "Rapor/uc.pdf")
	require.Equal(t, 1, flush(t, p))
	require.Equal(t, 1, count(browser))
}

func TestPushKinds_AnExpiredKeyOrAnAccountSwitchedOffIsToldNothing(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ps := newPushService(t)
	svc, p := relaySetup(t, store, ps, nil)
	defer svc.Stop()
	st := newStorage(t, store, "ekip")
	uid := digestUser(t, store, "ayse@example.test", "tr")
	ctx := context.Background()
	soon := time.Now().Add(1500 * time.Millisecond)
	key, err := store.CreateAPIToken(ctx, &model.APIToken{UserID: uid, Label: "k", TokenHash: "h", Scopes: "read",
		Kind: model.TokenKindUser, ExpiresAt: &soon})
	require.NoError(t, err)
	in := ps.handset(t, "phone")
	in.Kind = model.PushKindUnified
	_, err = p.PushSubscribe(ctx, notify.PushOwner{UserID: uid, TokenID: key.ID}, in)
	require.NoError(t, err)
	_, err = p.PushSubscribe(ctx, notify.PushOwner{UserID: uid}, ps.handset(t, "browser"))
	require.NoError(t, err)
	time.Sleep(time.Until(soon) + 1100*time.Millisecond)
	upload(t, svc, uid, st.ID, "Rapor/bir.pdf")
	require.Equal(t, 1, flush(t, p))
	require.Empty(t, ps.received("phone"))

	off := false
	require.NoError(t, store.SetUserEnabled(ctx, uid, off))
	upload(t, svc, uid, st.ID, "Rapor/iki.pdf")
	require.Zero(t, flush(t, p), "an account that is switched off was pushed")
	require.Len(t, ps.received("browser"), 1)
}

// A push to the app is cut to what Apple takes, whatever the name is.
func TestPushKinds_ALongNameStillFitsApple(t *testing.T) {
	_, store := dbtest.NewTestDB(t)
	ps, ar := newPushService(t), newAppleRelay(t)
	svc, p := relaySetup(t, store, ps, ar)
	defer svc.Stop()
	st := newStorage(t, store, "ekip")
	uid := digestUser(t, store, "ayse@example.test", "en")
	_, err := p.PushSubscribe(context.Background(), notify.PushOwner{UserID: uid}, ar.iphone(t, ps))
	require.NoError(t, err)
	upload(t, svc, uid, st.ID, strings.Repeat("\"ğ", 1200)+"/x.pdf")
	require.Equal(t, 1, flush(t, p))
	_, got := ar.told()
	require.Len(t, got, 1)
	require.NotEmpty(t, got[0].Body)
}
