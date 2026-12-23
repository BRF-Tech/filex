package notify

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/webpush"
)

// The phone apps' half of push (push.go): how a push reaches a device that is
// not a browser, and whose device it is when an API key registered it.
//
// WHAT is pushed is the same for every kind - the person's bell, the same
// JSON, encrypted for the device (RFC 8291). Only the road differs:
//
//   - webpush, unifiedpush: POSTed to the device's endpoint, signed with the
//     VAPID key. A UnifiedPush distributor hands the app the body as it came
//     (the specification's own words: the raw POST data), so the app opens
//     what a browser would.
//   - apns: handed to the relay (webpush.Relay).
//
// ⚠ A phone app signs in with an API key. A device a key registered is that
// key's: the key sees and removes only its own, the row goes when the key is
// deleted (ON DELETE CASCADE), and before anything is sent the key is asked
// again - one that expired, was narrowed to a folder or whose owner may no
// longer use keys is not a road to the person's whole bell.

// PushOwner is who asks about push devices: a person, and the API key they
// ask with (0: a browser signed in as them, which sees every device of
// theirs).
type PushOwner struct {
	UserID  int64
	TokenID int64
}

// holds reports whether sub is one of the devices who may see and remove.
func (who PushOwner) holds(sub *model.PushSubscription) bool {
	return sub.UserID == who.UserID && (who.TokenID == 0 || sub.TokenID == who.TokenID)
}

// ownPushDevices is the devices who may see and remove, the oldest first.
func (s *service) ownPushDevices(ctx context.Context, who PushOwner) ([]*model.PushSubscription, error) {
	subs, err := s.store.ListPushSubscriptions(ctx, who.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]*model.PushSubscription, 0, len(subs))
	for _, d := range subs {
		if who.holds(d) {
			d.Service = webpush.ServiceOf(d.Endpoint)
			out = append(out, d)
		}
	}
	return out, nil
}

// PushKinds are the kinds of device this configuration can push to, as
// capabilities publishes them (`push_kinds`).
func PushKinds(apnsRelay bool) []string {
	out := []string{model.PushKindWeb, model.PushKindUnified}
	if apnsRelay {
		out = append(out, model.PushKindAPNs)
	}
	return out
}

// pushAddress is the address a push to in goes to, or a *PushRefusal: an
// endpoint of a push service filex knows, or the app's device token.
func (p *pushRuntime) pushAddress(in PushSubscriptionInput) (kind, address string, err error) {
	switch in.Kind {
	case "", model.PushKindWeb:
		kind, address = model.PushKindWeb, in.Endpoint
	case model.PushKindUnified:
		kind, address = model.PushKindUnified, in.Endpoint
	case model.PushKindAPNs:
		if p.cfg.Relay == nil {
			return "", "", &PushRefusal{Code: "push_kind_unavailable",
				Err: fmt.Errorf("this server has no relay to Apple's push service")}
		}
		address, err := webpush.APNsAddress(in.DeviceToken, in.Environment)
		if err != nil {
			return "", "", &PushRefusal{Code: "push_endpoint_refused", Err: err}
		}
		return model.PushKindAPNs, address, nil
	default:
		return "", "", &PushRefusal{Code: "push_kind_unavailable", Err: fmt.Errorf("unknown kind of push device")}
	}
	if err := p.checkEndpoint(kind, address); err != nil {
		return "", "", &PushRefusal{Code: "push_endpoint_refused", Err: err}
	}
	return kind, address, nil
}

// checkEndpoint is the SSRF gate of a kind that has an endpoint.
func (p *pushRuntime) checkEndpoint(kind, endpoint string) error {
	policy := p.cfg.Endpoints
	if kind == model.PushKindUnified {
		policy = policy.With(webpush.UnifiedPushHosts...)
	}
	return policy.Check(endpoint)
}

// sendPush hands m to the device's push service.
func (p *pushRuntime) sendPush(ctx context.Context, key *webpush.Key, sub *model.PushSubscription, m pushMessage) (webpush.Result, error) {
	to := webpush.Subscription{Endpoint: sub.Endpoint, P256dh: sub.P256dh, Auth: sub.Auth}
	if sub.Kind == model.PushKindAPNs {
		if p.cfg.Relay == nil {
			// Switched off since: the device waits for it to come back.
			return webpush.Result{}, fmt.Errorf("no APNs relay is configured")
		}
		body, err := pushPayload(m, webpush.APNsMaxPayload)
		if err != nil {
			return webpush.Result{}, err
		}
		return p.cfg.Relay.Send(ctx, to, body, m.Tag)
	}
	if err := p.checkEndpoint(sub.Kind, sub.Endpoint); err != nil {
		return webpush.Result{}, err
	}
	body, err := pushPayload(m, webpush.MaxPayload)
	if err != nil {
		return webpush.Result{}, err
	}
	return p.sender.Send(ctx, key, to, webpush.Message{Payload: body, TTL: pushTTL, Urgency: m.urgency})
}

// ── the relay asking to wait ────────────────────────────────────────────

// holdRelay notes that the relay asked to be left alone for d.
func (p *pushRuntime) holdRelay(d time.Duration) {
	p.mu.Lock()
	p.relayUntil = time.Now().Add(d)
	p.mu.Unlock()
}

// relayHeld is how long the relay is still to be left alone, 0 for not.
func (p *pushRuntime) relayHeld() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return max(time.Until(p.relayUntil), 0)
}

// ── whose device ────────────────────────────────────────────────────────

// pushStands reports whether sub may still be told its person's bell. A
// browser's subscription does while the account does. A key's needs the key:
// one that could not read the whole bell itself is told nothing through its
// device either, and the device is forgotten - except when the keys could not
// be read, which forgets nobody.
func (s *service) pushStands(ctx context.Context, u *model.User, sub *model.PushSubscription) bool {
	if sub.TokenID == 0 {
		return true
	}
	tok, err := s.store.GetAPITokenByID(ctx, sub.TokenID)
	if err != nil {
		slog.Warn("notify: a push device's API key could not be read", slog.Int64("device", sub.ID), slog.String("err", err.Error()))
		return false
	}
	if tok != nil && tok.UserID == sub.UserID && !tok.IsApp() && !auth.TokenIsConfined(tok) &&
		tok.HasScope("read") && (tok.ExpiresAt == nil || tok.ExpiresAt.After(time.Now())) {
		if auth.TokenMayBeUsed(ctx, s.store, u, tok) {
			return true
		}
		// The permission to use keys was taken away and may be given back:
		// the key is still there, and so is its device.
		return false
	}
	slog.Info("notify: a push device was forgotten", slog.Int64("device", sub.ID), slog.String("why", "its API key no longer reads the whole bell"))
	_ = s.store.DropPushSubscription(ctx, sub.ID)
	return false
}
