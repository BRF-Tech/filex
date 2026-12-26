// Package server contains the HTTP server lifecycle, the first-run
// detector that bootstraps an admin user, and the boot banner.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/brf-tech/filex/backend/internal/auth/drivers/local"
	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/identity"
	"github.com/brf-tech/filex/backend/internal/model"
)

// defaultAdminEmail is the first administrator's e-mail when FILEX_ADMIN_EMAIL
// is not set.
const defaultAdminEmail = "admin@local"

// FirstRunCredentials is what FirstRun returns when bootstrapping. Empty
// AdminEmail means no first-run was needed (a user already exists).
type FirstRunCredentials struct {
	AdminEmail    string
	AdminPassword string // plaintext — only ever shown ONCE (blank when preset)
	WroteFile     string // path of ~/.filex/.first-run.txt (blank when preset)
	// Preset is true when the admin was created from FILEX_ADMIN_EMAIL /
	// FILEX_ADMIN_PASSWORD — the operator already knows the password, so it is
	// neither written to disk nor echoed in the banner.
	Preset bool
	// seedCheck is filled when no bootstrap was needed (the database already
	// has users): SeedIgnored when FILEX_ADMIN_EMAIL / FILEX_ADMIN_PASSWORD
	// name something the database does not hold - no account with that
	// e-mail, or that account with another password. Start logs it with
	// warnSeedIgnored (GitHub #147: a Helm install whose first start had no
	// admin block came up as admin@local with a random password, the block
	// filled in later was skipped without a word, and signing in with it said
	// "Wrong credentials").
	seedCheck
}

// seedCheck is what a first-boot seed finds on a database that is already
// set up. The first administrator (FILEX_ADMIN_*, FirstRun) and the default
// storage (FILEX_DEFAULT_STORAGE_*, seedDefaultStorage) are applied only to a
// database that has none; on one that has, values the database already holds
// say nothing (a Helm values file passes them on every start), and values it
// does not hold were not applied, which warn says on one line (GitHub #147).
type seedCheck struct {
	// SeedIgnored is true when the values name something the database does
	// not hold: they are a first-boot seed and were not applied.
	SeedIgnored bool
	// DatabaseSetUpAt is when this database's first administrator was made
	// (the `first_run_at` setting, RFC 3339), filled with SeedIgnored. It is
	// how an operator who did set the values before installing tells that
	// the database is not new: a date before the install means its volume was
	// kept from an earlier one (GitHub #147: two crash-restarts in the first
	// seconds while postgres started, then "no migrations to run" and no
	// first-run banner - a schema and accounts already there).
	DatabaseSetUpAt string
}

// checkSeed is the seedCheck of a seed the database holds, or does not.
func checkSeed(ctx context.Context, store db.Store, holds bool) seedCheck {
	if holds {
		return seedCheck{}
	}
	setUp, _ := store.GetSetting(ctx, "first_run_at")
	return seedCheck{SeedIgnored: true, DatabaseSetUpAt: setUp}
}

// warn logs msg on one WARN line when the seed was ignored, with
// database_set_up_at when the database recorded its first start: a date
// before this install says the database volume was kept from an earlier one.
// Nothing otherwise. msg names the variables, why they were not applied and
// where to change things instead, never their values: among them are a
// password and a secret key.
func (c seedCheck) warn(log *slog.Logger, msg string) {
	if !c.SeedIgnored {
		return
	}
	var attrs []any
	if c.DatabaseSetUpAt != "" {
		attrs = append(attrs, slog.String("database_set_up_at", c.DatabaseSetUpAt))
	}
	log.Warn(msg, attrs...)
}

// FirstRun checks whether the users table is empty. If so it creates an admin
// user and records the timestamp in the settings table.
//
// When adminEmail/adminPassword are supplied (from FILEX_ADMIN_* env) they are
// used as-is and nothing is written to disk. Otherwise it falls back to
// admin@local with a fresh random password written to a 0600 file at
// {dataDir}/.first-run.txt.
//
// ⚠ adminEmail/adminPassword are a first-boot seed: with users present they
// change nothing. The result then carries SeedIgnored when they do not match
// the database, and no credentials (zero AdminEmail: no bootstrap was
// performed).
func FirstRun(ctx context.Context, store db.Store, dataDir, adminEmail, adminPassword string) (FirstRunCredentials, error) {
	count, err := store.CountUsers(ctx)
	if err != nil {
		return FirstRunCredentials{}, fmt.Errorf("firstrun: count users: %w", err)
	}
	if count > 0 {
		return FirstRunCredentials{seedCheck: checkSeed(ctx, store, seedHolds(ctx, store, adminEmail, adminPassword))}, nil
	}
	// ⚠ Stored lower case, as every other door that creates an account does
	// (POST /api/admin/users, `filex admin`): sign-in lowercases what is typed
	// (identity.Normalize) and looks the e-mail up exactly, so an administrator
	// seeded as "Admin@Example.com" was never found by its e-mail and every
	// sign-in with it said "Wrong credentials".
	email := identity.Normalize(adminEmail)
	if email == "" {
		email = defaultAdminEmail
	}
	pw := adminPassword
	preset := pw != ""
	if !preset {
		if pw, err = generatePassword(16); err != nil {
			return FirstRunCredentials{}, err
		}
	}
	hash, err := local.HashPassword(pw)
	if err != nil {
		return FirstRunCredentials{}, err
	}
	admin, err := store.CreateUser(ctx, email, hash, model.RoleAdmin, model.LocaleUnset, model.TimezoneUnset)
	if err != nil {
		return FirstRunCredentials{}, fmt.Errorf("firstrun: create user: %w", err)
	}
	_ = store.UpsertSetting(ctx, "first_run_at", time.Now().UTC().Format(time.RFC3339))
	// The account recovery sign-in answers for when password sign-in is off
	// (local.RecoveryLogin). Recorded by id, not by e-mail: the address can be
	// changed in user settings, and the recovery account must not change with it.
	if err := local.RecordBootstrapAdmin(ctx, store, admin.ID); err != nil {
		return FirstRunCredentials{}, fmt.Errorf("firstrun: record bootstrap administrator: %w", err)
	}
	// The bootstrap administrator's login name is "admin" — the one account
	// the reservation lets hold it (identity.ClaimBootstrap). Not fatal: the
	// account already exists with the name EnsureUsername derived.
	if err := identity.ClaimBootstrap(ctx, store, admin); err != nil {
		slog.Warn("firstrun: could not name the first administrator \"admin\"", slog.Any("err", err))
	}

	if preset {
		// Operator supplied the password via env — don't spill it to disk.
		return FirstRunCredentials{AdminEmail: email, Preset: true}, nil
	}

	if err := os.MkdirAll(dataDir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return FirstRunCredentials{}, fmt.Errorf("firstrun: mkdir datadir: %w", err)
	}
	path := filepath.Join(dataDir, ".first-run.txt")
	body := fmt.Sprintf("filex first-run credentials\nWritten: %s\nEmail:    %s\nPassword: %s\n\nThis file is shown ONCE - change the password at /admin/dashboard?settings=1.\n",
		time.Now().UTC().Format(time.RFC3339), email, pw)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return FirstRunCredentials{}, fmt.Errorf("firstrun: write file: %w", err)
	}
	return FirstRunCredentials{
		AdminEmail:    email,
		AdminPassword: pw,
		WroteFile:     path,
	}, nil
}

// seedHolds reports whether a database that already has users holds what the
// first-boot seed names, so a restart with unchanged FILEX_ADMIN_* values says
// nothing (a store package passes both on every start; a Helm values file
// keeps them).
// Nothing supplied holds. The account is the one first run would have created:
// the supplied e-mail, else admin@local; a supplied password must open that
// account's local password. A lookup error counts as "does not hold": the
// warning it leads to is harmless, a silent skip is what #147 was.
func seedHolds(ctx context.Context, store db.Store, adminEmail, adminPassword string) bool {
	email := identity.Normalize(adminEmail)
	if email == "" && adminPassword == "" {
		return true
	}
	if email == "" {
		email = defaultAdminEmail
	}
	user, err := store.GetUserByEmail(ctx, email)
	if (err != nil || user == nil) && adminEmail != "" {
		// An administrator seeded before FirstRun lowercased the e-mail
		// keeps the spelling it was given: the same values still name it.
		user, err = store.GetUserByEmail(ctx, strings.TrimSpace(adminEmail))
	}
	if err != nil || user == nil {
		return false
	}
	if adminPassword == "" {
		return true
	}
	return user.PasswordHash != "" &&
		bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(adminPassword)) == nil
}

// warnSeedIgnored logs, on one line, that FILEX_ADMIN_EMAIL /
// FILEX_ADMIN_PASSWORD were not applied and how to set the password instead.
// Neither value is logged: the password is a secret, and the e-mail is left
// for the operator to fill in (`filex admin random-password` sets the password
// of an existing account, and creates the administrator when there is none
// with that e-mail). The Docker and Kubernetes forms of the command are in
// docs/INSTALLATION.md, First run. The line carries database_set_up_at
// (seedCheck.warn).
func warnSeedIgnored(log *slog.Logger, fr FirstRunCredentials) {
	fr.warn(log, "firstrun: FILEX_ADMIN_EMAIL / FILEX_ADMIN_PASSWORD ignored: they seed the first administrator only while the database has no users, and accounts already exist; set the password with `filex admin random-password --email <email>`")
}

// generatePassword returns a cryptographically-strong random ASCII string.
//
// Charset is alphanumeric + a small set of punctuation safe for shell
// pasting. Default length 16 ≈ 96 bits of entropy.
func generatePassword(n int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ" + "abcdefghjkmnpqrstuvwxyz" +
		"23456789" + "_-+!@%"
	b := make([]byte, n)
	max := big.NewInt(int64(len(alphabet)))
	for i := range b {
		idx, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = alphabet[idx.Int64()]
	}
	return string(b), nil
}

// RandomHex returns 2*n hex characters of cryptographically random data.
func RandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
