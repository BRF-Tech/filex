// Package sealstore keeps the secrets filex has to read back sealed in its
// database when the instance has a key (FILEX_SECRET_KEY, internal/secretbox),
// and in the clear as before when it has none, so an install without a key
// loses nothing: two-factor sign-in, mail, webhooks and tenant OIDC work as
// they did.
//
// It is a db.Store wrapper, the innermost one (internal/server.New wraps the
// driver's store with it first), so every reader and writer above it - the
// handlers, the mailer, the notifier, the thumbnail signer, the sign-up
// links, the tenant OIDC drivers, the CLI - sees the secret itself and writes
// it through here:
//
//   - a tenant's OIDC client secret (providers.oidc_client_secret);
//   - a webhook's signing secret (webhook_targets.secret);
//   - the settings it owns (OwnedSettings): the SMTP password, the sign-up
//     links' key, the thumbnail addresses' key - opened here for every reader;
//   - a two-factor secret (users.totp_secret, totp_pending_secret): sealed on
//     its way in, opened by OpenTOTP where a code is checked;
//   - a secret written through the general settings API (PUT/PATCH
//     /api/admin/settings, the MCP tool) for a key whose own page seals it -
//     an identity provider's client secret or bind password, the captcha's
//     secret, the assistant's key - sealed the way that page seals it, so its
//     reader opens it like one saved there.
//
// Values only compared are digested whatever the key (no key needed): the
// recovery codes of two-factor sign-in, and (in the drivers) session tokens
// (db.SessionDigest).
//
// A value stored in the clear - before 0.68, or written while there was no
// key - is read as it is (secretbox Open's rule) and sealed at the next start
// that has the key (SealAtRest).
package sealstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/secretbox"
)

// The additional data each kind of secret is sealed with: a value copied into
// another column does not open there.
const (
	aadProvider = "providers.oidc_client_secret"
	aadWebhook  = "webhook_targets.secret"
	// aadTOTP is one for both columns: ActivateTotp copies the pending secret
	// into totp_secret as it is.
	aadTOTP = "users.totp"
)

// OwnedSettings are the settings whose value is a secret this package seals
// and opens for every reader (additional data "settings:<key>").
var OwnedSettings = map[string]bool{
	"smtp.password":                true,
	"accounts.registration.secret": true,
	"thumb_signing_key":            true,
}

// settingAAD is the additional data of a sealed setting - the same spelling
// the captcha and the assistant use for theirs.
func settingAAD(key string) string { return "settings:" + key }

// pageSealed reports how the page that owns key seals it, for a value that
// reaches the settings table some other way: with SealFor and "settings:<key>"
// (the captcha's secret, the assistant's and the AI search's keys), or with Seal and no additional
// data (an identity provider's secret field, internal/authsetup).
func pageSealed(key string) (aad string, plainSeal, ok bool) {
	switch key {
	case "captcha.secret", "assistant.secret", "aisearch.secret":
		return settingAAD(key), false, true
	}
	if strings.HasPrefix(key, "auth.") {
		leaf := key[strings.LastIndex(key, ".")+1:]
		switch leaf {
		case "client_secret", "secret", "password", "bind_password", "token":
			return "", true, true
		}
	}
	return "", false, false
}

// Store seals and opens the secrets above (see the package comment).
type Store struct {
	db.Store
	box *secretbox.Box

	mu   sync.Mutex
	said map[string]bool
}

// New wraps s. box may hold no key: nothing is sealed then, and a sealed value
// cannot be opened (it reads as no secret, said once in the log).
func New(s db.Store, box *secretbox.Box) *Store {
	return &Store{Store: s, box: box, said: map[string]bool{}}
}

// Wrap is New with the instance's key (FILEX_SECRET_KEY), for a command that
// opens the database itself (the CLI).
func Wrap(s db.Store, key string) db.Store {
	box, err := secretbox.New(key)
	if err != nil {
		slog.Warn("secret key unusable; secrets sealed in the database cannot be read", slog.String("err", err.Error()))
	}
	return New(s, box)
}

// UseBox gives the Store the instance's box, for a harness that builds the
// store before it reads its configuration. Call it before the store is used.
func (s *Store) UseBox(box *secretbox.Box) { s.box = box }

// Unwrap answers the store under this one (db.Innermost).
func (s *Store) Unwrap() db.Store { return s.Store }

// seal is what is stored for v: sealed when the instance has a key, v itself
// when it has none (or v is empty, or already sealed).
func (s *Store) seal(v, aad string) (string, error) {
	if v == "" || secretbox.IsSealed(v) || !s.box.Enabled() {
		return v, nil
	}
	return s.box.SealFor(v, aad)
}

// open is the secret stored holds; one that cannot be opened is no secret,
// said once per kind in the log.
func (s *Store) open(stored, aad string) string {
	v, err := s.box.OpenFor(stored, aad)
	if err != nil {
		s.mu.Lock()
		said := s.said[aad]
		s.said[aad] = true
		s.mu.Unlock()
		if !said {
			slog.Warn("a secret stored in the database cannot be opened, so it is not used: set the FILEX_SECRET_KEY it was sealed with, or enter it again",
				slog.String("kind", aad), slog.String("err", err.Error()))
		}
		return ""
	}
	return v
}

// ── settings ──────────────────────────────────────────────────────────

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	v, err := s.Store.GetSetting(ctx, key)
	if err != nil || !OwnedSettings[key] {
		return v, err
	}
	return s.open(v, settingAAD(key)), nil
}

func (s *Store) ListSettings(ctx context.Context) (map[string]string, error) {
	m, err := s.Store.ListSettings(ctx)
	if err != nil {
		return m, err
	}
	for k, v := range m {
		if OwnedSettings[k] && v != "" {
			m[k] = s.open(v, settingAAD(k))
		}
	}
	return m, nil
}

func (s *Store) UpsertSetting(ctx context.Context, key, value string) error {
	v, err := s.sealSetting(key, value)
	if err != nil {
		return err
	}
	return s.Store.UpsertSetting(ctx, key, v)
}

// sealSetting is what is stored for a setting's value.
func (s *Store) sealSetting(key, value string) (string, error) {
	if OwnedSettings[key] {
		return s.seal(value, settingAAD(key))
	}
	aad, plainSeal, ok := pageSealed(key)
	switch {
	case !ok, value == "", secretbox.IsSealed(value), !s.box.Enabled():
		return value, nil
	case plainSeal:
		return s.box.Seal(value)
	default:
		return s.box.SealFor(value, aad)
	}
}

// ── providers (tenants) ───────────────────────────────────────────────

func (s *Store) openProvider(p *model.Provider) *model.Provider {
	if p != nil && p.OIDCClientSecret != "" {
		p.OIDCClientSecret = s.open(p.OIDCClientSecret, aadProvider)
	}
	return p
}

func (s *Store) sealedProvider(p *model.Provider) (*model.Provider, error) {
	if p == nil {
		return nil, nil
	}
	cp := *p
	v, err := s.seal(p.OIDCClientSecret, aadProvider)
	if err != nil {
		return nil, err
	}
	cp.OIDCClientSecret = v
	return &cp, nil
}

func (s *Store) CreateProvider(ctx context.Context, p *model.Provider) (*model.Provider, error) {
	cp, err := s.sealedProvider(p)
	if err != nil {
		return nil, err
	}
	out, err := s.Store.CreateProvider(ctx, cp)
	return s.openProvider(out), err
}

func (s *Store) UpdateProvider(ctx context.Context, p *model.Provider) error {
	cp, err := s.sealedProvider(p)
	if err != nil {
		return err
	}
	return s.Store.UpdateProvider(ctx, cp)
}

func (s *Store) GetProvider(ctx context.Context, id int64) (*model.Provider, error) {
	p, err := s.Store.GetProvider(ctx, id)
	return s.openProvider(p), err
}

func (s *Store) GetProviderBySlug(ctx context.Context, slug string) (*model.Provider, error) {
	p, err := s.Store.GetProviderBySlug(ctx, slug)
	return s.openProvider(p), err
}

func (s *Store) GetProviderByHost(ctx context.Context, host string) (*model.Provider, error) {
	p, err := s.Store.GetProviderByHost(ctx, host)
	return s.openProvider(p), err
}

func (s *Store) GetProviderByRealm(ctx context.Context, realm string) (*model.Provider, error) {
	p, err := s.Store.GetProviderByRealm(ctx, realm)
	return s.openProvider(p), err
}

func (s *Store) GetSupertenant(ctx context.Context) (*model.Provider, error) {
	p, err := s.Store.GetSupertenant(ctx)
	return s.openProvider(p), err
}

func (s *Store) ListProviders(ctx context.Context) ([]*model.Provider, error) {
	ps, err := s.Store.ListProviders(ctx)
	for _, p := range ps {
		s.openProvider(p)
	}
	return ps, err
}

// ── webhooks ──────────────────────────────────────────────────────────

func (s *Store) openWebhook(t *model.WebhookTarget) *model.WebhookTarget {
	if t != nil && t.Secret != "" {
		t.Secret = s.open(t.Secret, aadWebhook)
	}
	return t
}

func (s *Store) sealedWebhook(t *model.WebhookTarget) (*model.WebhookTarget, error) {
	if t == nil {
		return nil, nil
	}
	cp := *t
	v, err := s.seal(t.Secret, aadWebhook)
	if err != nil {
		return nil, err
	}
	cp.Secret = v
	return &cp, nil
}

func (s *Store) CreateWebhookTarget(ctx context.Context, t *model.WebhookTarget) (*model.WebhookTarget, error) {
	cp, err := s.sealedWebhook(t)
	if err != nil {
		return nil, err
	}
	out, err := s.Store.CreateWebhookTarget(ctx, cp)
	return s.openWebhook(out), err
}

func (s *Store) UpdateWebhookTarget(ctx context.Context, t *model.WebhookTarget) error {
	cp, err := s.sealedWebhook(t)
	if err != nil {
		return err
	}
	return s.Store.UpdateWebhookTarget(ctx, cp)
}

func (s *Store) GetWebhookTarget(ctx context.Context, id int64) (*model.WebhookTarget, error) {
	t, err := s.Store.GetWebhookTarget(ctx, id)
	return s.openWebhook(t), err
}

func (s *Store) ListWebhookTargets(ctx context.Context) ([]*model.WebhookTarget, error) {
	ts, err := s.Store.ListWebhookTargets(ctx)
	for _, t := range ts {
		s.openWebhook(t)
	}
	return ts, err
}

// ── two-factor sign-in ────────────────────────────────────────────────

// recoveryDigestPrefix marks a recovery code kept as its digest.
const recoveryDigestPrefix = "sha256:"

// RecoveryCodeDigest is what is kept for a two-factor recovery code: only
// ever compared, so its digest, whatever the key.
func RecoveryCodeDigest(code string) string {
	if strings.HasPrefix(code, recoveryDigestPrefix) {
		return code
	}
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return recoveryDigestPrefix + hex.EncodeToString(sum[:])
}

// SetTotpPendingSecret keeps the pending secret sealed (when there is a key)
// and the recovery codes as their digests.
func (s *Store) SetTotpPendingSecret(ctx context.Context, id int64, secret string, recoveryCodes []string) error {
	v, err := s.seal(secret, aadTOTP)
	if err != nil {
		return err
	}
	codes := make([]string, len(recoveryCodes))
	for i, c := range recoveryCodes {
		codes[i] = RecoveryCodeDigest(c)
	}
	return s.Store.SetTotpPendingSecret(ctx, id, v, codes)
}

// OpenTOTP is the two-factor secret stored holds, for checking a code: the
// sealed one opened by the Store wrapping st (found under st's other
// wrappers), one in the clear as it is.
func OpenTOTP(st db.Store, stored string) string {
	if stored == "" || !secretbox.IsSealed(stored) {
		return stored
	}
	for st != nil {
		if s, ok := st.(*Store); ok {
			return s.open(stored, aadTOTP)
		}
		u, ok := st.(db.Unwrapper)
		if !ok {
			break
		}
		st = u.Unwrap()
	}
	return ""
}

// recoveryJSON is a recovery-codes column with every code as its digest, and
// whether it changed.
func recoveryJSON(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return raw, false
	}
	var codes []string
	if err := json.Unmarshal([]byte(raw), &codes); err != nil {
		return raw, false
	}
	changed := false
	for i, c := range codes {
		if d := RecoveryCodeDigest(c); d != c {
			codes[i] = d
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	out, err := json.Marshal(codes)
	if err != nil {
		return raw, false
	}
	return string(out), true
}
