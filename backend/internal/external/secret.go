package external

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/brf-tech/filex/backend/internal/config"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/secretbox"
)

// ── A service's secret: from the environment, or sealed where it is kept ─
//
// A service's secret (ONLYOFFICE's shared JWT secret) is the key filex signs
// the document server's download addresses and verifies its save callbacks
// with. filex has to read it back, so it cannot be a hash. It comes from one
// of two places, and neither leaves it in the clear in the database:
//
//   - The environment (FILEX_ONLYOFFICE_JWT, EnvSecrets): read from the
//     configuration while filex runs and never written to the database, with
//     or without FILEX_SECRET_KEY. The environment already holds it on the
//     host; a copy in the database could only drift from it and travel with
//     every backup. The admin page shows that it comes from the environment
//     and does not take another one (409 external_secret_env_managed).
//   - The admin page (`external_services.secret_enc`): sealed with the
//     instance's key (FILEX_SECRET_KEY, internal/secretbox), bound to its row,
//     like every other secret filex reads back. Without the key a new one is
//     refused (409 external_no_secret_key), never kept in the clear.
//
// A stored secret stands over the environment's: before 0.68 the environment
// only gave the row its first value, and an administrator who changed the
// secret on the page since kept it. Reading: Secrets.Open; a value stored in
// the clear (before 0.68, or a backup of then) is the secret itself.
//
// TidyStoredSecrets, at every start, leaves no secret in the clear that need
// not be: a stored copy of the environment's own secret (what every release
// before 0.68 wrote at its first start) is removed - the environment gives
// the same value - and any other stored secret is sealed when the key is
// there. A stored secret in the clear that is not the environment's and has
// no key to be sealed with stays as it is, working, and the log says so.
//
// ⚠ Going back to a release before 0.68 after this: that release reads a
// sealed value as the secret itself, and finds no secret where the
// environment's copy was removed. Enter the secret again on External services
// there, or run `filex settings reseed --external` when FILEX_ONLYOFFICE_JWT
// gives it.

// ErrNoSecretKey is Seal's answer when the instance has no FILEX_SECRET_KEY:
// filex does not write a new secret in the clear.
var ErrNoSecretKey = secretbox.ErrNoKey

// EnvSecrets are the services' secrets the configuration gives
// (FILEX_ONLYOFFICE_JWT, or external_services.onlyoffice.jwt_secret in
// config.yaml), by service name; a service it gives none is absent.
func EnvSecrets(cfg config.Config) map[string]string {
	out := map[string]string{}
	if v := cfg.ExternalServices.OnlyOffice.JWTSecret; v != "" {
		out[OnlyOffice] = v
	}
	return out
}

// EnvSecretVar names the variable each service's secret comes from.
var EnvSecretVar = map[string]string{OnlyOffice: "FILEX_ONLYOFFICE_JWT"}

// secretAAD binds a sealed secret to its row: a value copied onto another
// service's row by somebody who can write the database does not open there.
func secretAAD(name string) string { return "external_services.secret_enc:" + name }

// Secrets seals and opens the secret column of `external_services`.
type Secrets struct {
	box *secretbox.Box
}

// NewSecrets is the instance's Secrets, from FILEX_SECRET_KEY ("" is a
// Secrets that opens nothing sealed and seals nothing).
func NewSecrets(key string) (*Secrets, error) {
	box, err := secretbox.New(key)
	if err != nil {
		return nil, err
	}
	return &Secrets{box: box}, nil
}

// Enabled reports whether a secret can be sealed (the instance has a key).
func (s *Secrets) Enabled() bool { return s != nil && s.box.Enabled() }

// Seal is what is stored for the secret plain of the service name: "" for
// none, else plain sealed for its row. ErrNoSecretKey without a key.
func (s *Secrets) Seal(name, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if !s.Enabled() {
		return "", ErrNoSecretKey
	}
	return s.box.SealFor(plain, secretAAD(name))
}

// Open is the secret a stored value holds: a sealed one opened, one stored
// in the clear (before 0.68, or from a backup of then) as it is. A sealed
// value without the key, or under another key or row, is an error and no
// secret.
func (s *Secrets) Open(name, stored string) (string, error) {
	if stored == "" || !secretbox.IsSealed(stored) {
		return stored, nil
	}
	if s == nil || s.box == nil {
		return "", ErrNoSecretKey
	}
	return s.box.OpenFor(stored, secretAAD(name))
}

// Holds reports whether stored holds the secret plain ("" holds "").
func (s *Secrets) Holds(name, stored, plain string) bool {
	got, err := s.Open(name, stored)
	return err == nil && got == plain
}

// Tidied is what TidyStoredSecrets did.
type Tidied struct {
	// Cleared are the services whose stored copy of the environment's secret
	// was removed.
	Cleared []string
	// Sealed are the services whose stored secret was sealed in place.
	Sealed []string
}

// TidyStoredSecrets leaves no secret in the clear in `external_services`
// that need not be, once per start (env is EnvSecrets):
//
//   - a stored secret that holds exactly the environment's secret is a copy
//     (every release before 0.68 wrote one at its first start) and is
//     removed: the environment gives the same value, so nothing changes for
//     the running service;
//   - any other stored secret in the clear is sealed, when the key is there;
//   - without the key such a secret stays as it is and keeps working, and
//     the log says so.
//
// Only those two writes, each on a row re-read and matched right before it
// is written; the rest of the row goes back as it was.
func TidyStoredSecrets(ctx context.Context, store db.Store, s *Secrets, env map[string]string) (Tidied, error) {
	var done Tidied
	if store == nil {
		return done, nil
	}
	rows, err := store.ListExternalServices(ctx)
	if err != nil {
		return done, fmt.Errorf("external: list services: %w", err)
	}
	var errs []error
	for _, listed := range rows {
		if listed == nil || listed.SecretEnc == "" {
			continue
		}
		name := listed.Name
		fromEnv := env[name]
		copyOfEnv := fromEnv != "" && s.Holds(name, listed.SecretEnc, fromEnv)
		inClear := !secretbox.IsSealed(listed.SecretEnc)
		if !copyOfEnv && fromEnv != "" {
			slog.Info("external service: "+EnvSecretVar[name]+" is set but the secret stored on Office and previews differs; the stored one stands (clear it there, or run filex settings reseed --external, to use the environment's)",
				slog.String("name", name))
		}
		var next string
		switch {
		case copyOfEnv:
			next = ""
		case inClear && s.Enabled():
			v, err := s.Seal(name, listed.SecretEnc)
			if err != nil {
				errs = append(errs, fmt.Errorf("external: seal %s: %w", name, err))
				continue
			}
			next = v
		case inClear:
			slog.Warn("external service: its secret is stored unsealed because FILEX_SECRET_KEY is not set; set it and restart to seal it - docs/CONFIGURATION.md#the-secret-key",
				slog.String("name", name))
			continue
		default:
			continue
		}
		// Re-read: the row is written only while it still holds what was
		// decided on.
		row, err := store.GetExternalService(ctx, name)
		if err != nil || row == nil || row.SecretEnc != listed.SecretEnc {
			continue
		}
		lastCheck := time.Time{}
		if row.LastCheck != nil {
			lastCheck = *row.LastCheck
		}
		if err := store.UpsertExternalService(ctx, row.Name, row.Enabled, row.URL, next, row.OptionsJSON, lastCheck, row.LastState); err != nil {
			errs = append(errs, fmt.Errorf("external: write %s: %w", name, err))
			continue
		}
		if copyOfEnv {
			slog.Info("external service: the stored copy of the environment's secret was removed; it is read from "+EnvSecretVar[name],
				slog.String("name", name))
			done.Cleared = append(done.Cleared, name)
		} else {
			done.Sealed = append(done.Sealed, name)
		}
	}
	return done, errors.Join(errs...)
}
