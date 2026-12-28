// Package handlers — notification_push.go
//
// Web Push's HTTP half (task #191, internal/notify push.go):
//
//	GET    /api/notifications/push                     — {available, reason, public_key, devices}
//	POST   /api/notifications/push/subscriptions       — {kind, endpoint, keys: {p256dh, auth}, label}: this browser, or a phone app
//	DELETE /api/notifications/push/subscriptions/{id}  — one of the caller's devices
//	POST   /api/notifications/push/forget              — {endpoint}: this browser, turning push off or signing out
//	POST   /api/notifications/push/test                — a test push to every device of the caller, now
//	GET    /api/admin/notifications/push               — the instance's key and how many devices there are
//	POST   /api/admin/notifications/push/rotate        — a new key; every device is forgotten
//
// ⚠ A person's own: a browser signed in as them, or their own API key - how
// the phone apps sign in. An app's key and a key confined to a folder are
// refused (draftsFor, the rule for whatever is one person's): a device
// receives the person's WHOLE bell, so a key confined to one folder that
// could register one would read past its folder. A key sees and removes only
// the devices it registered, and they go when it does (notify.PushOwner).
//
// ⚠ The endpoint is an address the person sends; notify refuses anything but
// a browser's push service before it is stored (webpush.Policy), and the
// endpoint and the keys never come back in an answer - a device is named by
// the hex SHA-256 of its endpoint, which the client computes the same way.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/brf-tech/filex/backend/internal/auth"
	"github.com/brf-tech/filex/backend/internal/notify"
)

// pushBodyLimit bounds a subscription body: an endpoint (at most 2048), two
// keys and a label.
const pushBodyLimit = 8 << 10

// pushes is the service's push half, nil when it has none (a test double).
func (h *Notifications) pushes() notify.Pushes {
	if p, ok := h.Service.(notify.Pushes); ok {
		return p
	}
	return nil
}

// pushCaller is who a push request is about, and the push half - or false,
// with the answer written: nobody signed in (401), an API key that is not a
// person's own or is confined to a folder (403 session_required),
// notifications offline (503).
//
// ⚠ Who is asking is answered before whether the service is up: an API key
// is refused the same way on every server, and a 503 never tells a caller
// that has no business here that it might retry (token_verbs_test.go).
func (h *Notifications) pushCaller(w http.ResponseWriter, r *http.Request) (notify.PushOwner, notify.Pushes, bool) {
	var who notify.PushOwner
	user := auth.UserFrom(r.Context())
	if user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return who, nil, false
	}
	tok := auth.TokenFrom(r.Context())
	if tok != nil && !draftsFor(r) {
		sessionOnly(w, r, "Push notifications carry everything your bell tells you: only you, signed in, or your own API key without a folder limit can manage them.", nil)
		return who, nil, false
	}
	who.UserID = user.ID
	if tok != nil {
		who.TokenID = tok.ID
	}
	if h.Service == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications offline"})
		return who, nil, false
	}
	p := h.pushes()
	if p == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "push_unavailable", "reason": notify.PushOffDisabled})
		return who, nil, false
	}
	return who, p, true
}

// pushOff writes a 409 for a server where push does not work, and reports
// whether err was that.
func pushOff(w http.ResponseWriter, err error) bool {
	var off *notify.PushOff
	if !errors.As(err, &off) {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]string{"error": "push_unavailable", "reason": off.Reason})
	return true
}

// pushState is GET /api/notifications/push's answer.
func pushState(ctx context.Context, p notify.Pushes, who notify.PushOwner) (map[string]any, error) {
	devices, err := p.PushDevices(ctx, who)
	if err != nil {
		return nil, err
	}
	info := p.PushInfo(ctx)
	return map[string]any{
		"available":  info.Available,
		"reason":     info.Reason,
		"public_key": info.PublicKey,
		"devices":    devices,
	}, nil
}

// PushStatus answers whether push works here, the key a browser subscribes
// with, and the caller's devices.
//
//	GET /api/notifications/push
func (h *Notifications) PushStatus(w http.ResponseWriter, r *http.Request) {
	who, p, ok := h.pushCaller(w, r)
	if !ok {
		return
	}
	out, err := pushState(r.Context(), p, who)
	if err != nil {
		writeInternal(w, r, "PushStatus", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// PushSubscribe records this browser, or this phone, as one of the caller's
// devices.
//
//	POST /api/notifications/push/subscriptions
//	body: {endpoint, keys: {p256dh, auth}, label} - PushSubscription.toJSON() and a name
//	      {kind: "unifiedpush", endpoint, keys, label} - the distributor's endpoint
//	      {kind: "apns", device_token, environment, keys, label} - through the relay
func (h *Notifications) PushSubscribe(w http.ResponseWriter, r *http.Request) {
	who, p, ok := h.pushCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Kind        string `json:"kind"`
		Endpoint    string `json:"endpoint"`
		DeviceToken string `json:"device_token"`
		Environment string `json:"environment"`
		Keys        struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
		Label string `json:"label"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, pushBodyLimit)).Decode(&body); err != nil || (body.Endpoint == "" && body.DeviceToken == "") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "endpoint (or device_token) and keys are required"})
		return
	}
	dev, err := p.PushSubscribe(r.Context(), who, notify.PushSubscriptionInput{
		Kind: body.Kind, Endpoint: body.Endpoint, DeviceToken: body.DeviceToken, Environment: body.Environment,
		P256dh: body.Keys.P256dh, Auth: body.Keys.Auth, Label: body.Label,
	})
	if err != nil {
		if pushOff(w, err) {
			return
		}
		var ref *notify.PushRefusal
		if errors.As(err, &ref) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": ref.Code, "message": ref.Error()})
			return
		}
		writeInternal(w, r, "PushSubscribe", err)
		return
	}
	// A password or two-factor reset while this browser was being recorded
	// forgets the ones it finds (auth.ChangeSignIn); one it could not see yet
	// is forgotten here. A key's device goes with the key.
	if who.TokenID == 0 && h.Store != nil {
		err := auth.WhileSignedIn(r.Context(), h.Store, who.UserID, stillSignedIn(r, h.Store), func(context.Context) error { return nil })
		if err != nil {
			if _, ferr := p.PushForget(r.Context(), who, dev.ID); ferr != nil {
				err = errors.Join(err, ferr)
			} else if refuseSignInEnded(w, err) {
				return
			}
			writeInternal(w, r, "PushSubscribe", err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, dev)
}

// PushRemove forgets one of the caller's devices.
//
//	DELETE /api/notifications/push/subscriptions/{id}
func (h *Notifications) PushRemove(w http.ResponseWriter, r *http.Request) {
	who, p, ok := h.pushCaller(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad id"})
		return
	}
	removed, err := p.PushForget(r.Context(), who, id)
	if err != nil {
		writeInternal(w, r, "PushRemove", err)
		return
	}
	if !removed {
		// Somebody else's device is answered as one that does not exist.
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PushForget forgets this browser for the caller (by its endpoint): push
// turned off on it, or the person signing out of it.
//
//	POST /api/notifications/push/forget
//	body: {endpoint}
func (h *Notifications) PushForget(w http.ResponseWriter, r *http.Request) {
	who, p, ok := h.pushCaller(w, r)
	if !ok {
		return
	}
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, pushBodyLimit)).Decode(&body); err != nil || body.Endpoint == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "endpoint is required"})
		return
	}
	removed, err := p.PushForgetEndpoint(r.Context(), who, body.Endpoint)
	if err != nil {
		writeInternal(w, r, "PushForget", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": removed})
}

// PushTest pushes a test to every device of the caller, now.
//
//	POST /api/notifications/push/test
func (h *Notifications) PushTest(w http.ResponseWriter, r *http.Request) {
	who, p, ok := h.pushCaller(w, r)
	if !ok {
		return
	}
	res, err := p.PushTest(r.Context(), who)
	if err != nil {
		if pushOff(w, err) {
			return
		}
		writeInternal(w, r, "PushTest", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// adminPushes is the push half for the instance's operator: the key is the
// instance's, so a tenant's administrator is refused (requireSupertenant).
func (h *Notifications) adminPushes(w http.ResponseWriter, r *http.Request) (notify.Pushes, bool) {
	if !requireSupertenant(w, r, "the push key is the instance's; only the platform's administrators manage it") {
		return nil, false
	}
	p := h.pushes()
	if p == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "push_unavailable", "reason": notify.PushOffDisabled})
		return nil, false
	}
	return p, true
}

// AdminPush answers the instance's push key and how many devices there are.
//
//	GET /api/admin/notifications/push
func (h *Notifications) AdminPush(w http.ResponseWriter, r *http.Request) {
	p, ok := h.adminPushes(w, r)
	if !ok {
		return
	}
	n, err := p.PushCount(r.Context())
	if err != nil {
		writeInternal(w, r, "AdminPush", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"push": p.PushInfo(r.Context()), "devices": n})
}

// AdminPushRotate replaces the instance's push key. Every device is
// forgotten (a subscription is bound to the key it was made with); each one
// subscribes again the next time filex opens on it.
//
//	POST /api/admin/notifications/push/rotate
func (h *Notifications) AdminPushRotate(w http.ResponseWriter, r *http.Request) {
	p, ok := h.adminPushes(w, r)
	if !ok {
		return
	}
	if !sessionOnly(w, r, "Rotating the push key needs an administrator signed in to the admin panel; an API key cannot do it.", nil) {
		return
	}
	info, dropped, err := p.RotatePushKey(r.Context())
	if err != nil {
		if pushOff(w, err) {
			return
		}
		writeInternal(w, r, "AdminPushRotate", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"push": info, "devices_forgotten": dropped})
}
