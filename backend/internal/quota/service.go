// Package quota tracks per-user storage usage and enforces the
// users.quota_bytes ceiling at upload time.
//
// quota_bytes == 0 means "unlimited". usage_bytes is incremented atomically
// in the DB on successful uploads and decremented on deletes; a periodic
// Recompute() job rebuilds it from authoritative node sizes.
package quota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"

	"github.com/brf-tech/filex/backend/internal/db"
	"github.com/brf-tech/filex/backend/internal/perm"
)

// ErrQuotaExceeded is returned by CheckCanWrite when the user is out of room.
var ErrQuotaExceeded = errors.New("quota: exceeded")

var ErrTenantQuotaExceeded = fmt.Errorf("%w: tenant storage quota exceeded", ErrQuotaExceeded)

// ErrFileTooLarge is returned by CheckFile when one file is larger than the
// per-file limit a permission rule sets (package perm, max_upload_bytes). It
// wraps ErrQuotaExceeded on purpose: every write surface already turns that
// into its protocol's "over the limit" answer (507, QuotaExceeded, ENOSPC…),
// and that is the right class of answer — only the sentence differs.
var ErrFileTooLarge = fmt.Errorf("%w: the file is larger than your per-file upload limit", ErrQuotaExceeded)

// ErrUserNotFound means the id doesn't name a user.
//
// usage_bytes and quota_bytes are COALESCE'd columns on `users`, so a user
// that exists always reads back (0, 0) = "unlimited, nothing used". A
// no-rows result therefore says nothing about quotas — it says there is no
// such user, and the caller should answer 404 rather than leak
// `sql: no rows in result set` as a 500 (a production report, 2026-08-05).
var ErrUserNotFound = errors.New("quota: user not found")

// lookupUsage reads (used, limit) and normalises the missing-user case.
func (s *Service) lookupUsage(ctx context.Context, userID int64) (int64, int64, error) {
	used, limit, err := s.Store.GetUserUsage(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrUserNotFound
	}
	return used, limit, err
}

// Service is the quota façade exposed to the rest of the codebase.
type Service struct {
	Store db.Store

	permsOnce sync.Once
	perms     *perm.Loader
}

// loader is the permission loader for the per-file limit, built on first use
// so a Service literal ({Store: s}) keeps working.
func (s *Service) loader() *perm.Loader {
	s.permsOnce.Do(func() { s.perms = perm.NewLoader(s.Store) })
	return s.perms
}

// CheckFile is the check every single-file write makes: fileSize against
// the per-file upload limit of the rules binding userID, then addBytes (the
// bytes the write adds — usually the same number) against the quota.
func (s *Service) CheckFile(ctx context.Context, userID int64, fileSize, addBytes int64) error {
	return s.CheckFileOn(ctx, userID, 0, fileSize, addBytes)
}

func (s *Service) CheckFileOn(ctx context.Context, userID, storageID, fileSize, addBytes int64) error {
	if err := s.CheckFileSize(ctx, userID, fileSize); err != nil {
		return err
	}
	return s.CheckWriteOn(ctx, userID, storageID, addBytes)
}

// CheckFileSize returns ErrFileTooLarge when size exceeds the per-file limit
// of the permission rules binding userID. No limit, anonymous and system
// writes, and administrators (bound by no rule) pass.
func (s *Service) CheckFileSize(ctx context.Context, userID int64, size int64) error {
	if s == nil || s.Store == nil || userID <= 0 || size <= 0 {
		return nil
	}
	u, err := s.Store.GetUser(ctx, userID)
	if err != nil || u == nil {
		return nil // no account to hold a limit — as CheckCanWrite
	}
	res, err := s.loader().Load(ctx, u)
	if err != nil {
		return fmt.Errorf("quota: read upload limit: %w", err)
	}
	if max := res.Settings.MaxUploadBytes; max != nil && size > *max {
		return ErrFileTooLarge
	}
	return nil
}

// New constructs a Service.
func New(store db.Store) *Service { return &Service{Store: store} }

// Snapshot is the value returned by Get — used by the /me/quota handler.
type Snapshot struct {
	Tenant      *TenantSnapshot `json:"tenant,omitempty"`
	UsedBytes   int64           `json:"used_bytes"`
	QuotaBytes  int64           `json:"quota_bytes"` // 0 == unlimited
	PercentUsed float64         `json:"percent_used"`
	Unlimited   bool            `json:"unlimited"`
}

type TenantSnapshot struct {
	UsedBytes    int64 `json:"used_bytes"`
	PendingBytes int64 `json:"pending_bytes"`
	QuotaBytes   int64 `json:"quota_bytes"`
}

// CheckCanWrite returns ErrQuotaExceeded when (used + addBytes) > quota.
// Both ceilings apply independently; zero disables only that ceiling.
func (s *Service) CheckCanWrite(ctx context.Context, userID int64, addBytes int64) error {
	return s.CheckWriteOn(ctx, userID, 0, addBytes)
}

func (s *Service) CheckWriteOn(ctx context.Context, userID, storageID, addBytes int64) error {
	if s == nil || s.Store == nil {
		return nil
	}
	if userID <= 0 || addBytes <= 0 {
		return nil
	}
	return s.checkAdd(ctx, userID, storageID, addBytes)
}

// CheckTransferOn is CheckWriteOn for a move between storages, whose own files
// are on the usage twice until their sources go (ops.TransferQuota): addBytes
// is what the file adds less those. Zero or below still asks whether the usage
// fits once they are off it: such an answer read as "adds nothing" let a move
// with one large file of its own carry any number of somebody else's.
func (s *Service) CheckTransferOn(ctx context.Context, userID, storageID, addBytes int64) error {
	if s == nil || s.Store == nil || userID <= 0 {
		return nil
	}
	return s.checkAdd(ctx, userID, storageID, addBytes)
}

func (s *Service) checkAdd(ctx context.Context, userID, storageID, addBytes int64) error {
	used, limit, err := s.lookupUsage(ctx, userID)
	if errors.Is(err, ErrUserNotFound) {
		// Anonymous/system writes already pass above; an id with no user
		// row is not something to enforce a ceiling against.
		return nil
	}
	if err != nil {
		return fmt.Errorf("quota: read usage: %w", err)
	}
	if limit > 0 {
		pending, err := s.Store.SumOpenStagedUploadBytes(ctx, userID)
		if err != nil {
			return fmt.Errorf("quota: read reservations: %w", err)
		}
		if exceeds(limit, used, pending, addBytes) {
			return ErrQuotaExceeded
		}
	}
	used, pending, limit, err := s.Store.TenantUsage(ctx, userID, storageID, false)
	if err != nil {
		return fmt.Errorf("quota: read tenant usage: %w", err)
	}
	if limit > 0 && exceeds(limit, used, pending, addBytes) {
		return ErrTenantQuotaExceeded
	}
	return nil
}

// Subtract in steps so even MaxInt64 declarations cannot overflow a sum. add
// is zero or below only for CheckTransferOn: bytes that go, then the question.
func exceeds(limit, used, pending, add int64) bool {
	if add <= 0 {
		used = max(0, used+add)
		return used > limit || pending > limit-used
	}
	return used >= limit || pending >= limit-used || add > limit-used-pending
}

// AddUsage atomically grows usage_bytes by `bytes`.
func (s *Service) AddUsage(ctx context.Context, userID int64, bytes int64) error {
	if s == nil || s.Store == nil || userID <= 0 || bytes == 0 {
		return nil
	}
	return s.Store.IncrementUserUsage(ctx, userID, bytes)
}

// SubUsage atomically shrinks usage_bytes by `bytes`. The DB layer clamps
// the result at zero.
func (s *Service) SubUsage(ctx context.Context, userID int64, bytes int64) error {
	if s == nil || s.Store == nil || userID <= 0 || bytes == 0 {
		return nil
	}
	return s.Store.IncrementUserUsage(ctx, userID, -bytes)
}

// Recompute rebuilds usage_bytes from the SUM(size) of nodes owned by the user.
// Returns ErrUserNotFound for an id that isn't a user — the underlying UPDATE
// would otherwise touch no rows and report success.
func (s *Service) Recompute(ctx context.Context, userID int64) (int64, error) {
	if s == nil || s.Store == nil || userID <= 0 {
		return 0, nil
	}
	if _, _, err := s.lookupUsage(ctx, userID); err != nil {
		return 0, err
	}
	return s.Store.RecomputeUserUsage(ctx, userID)
}

// SetQuota writes a new quota_bytes value (admin only — caller enforces).
// Returns ErrUserNotFound for an id that isn't a user, so an admin doesn't
// get a 200 for a write that landed nowhere.
func (s *Service) SetQuota(ctx context.Context, userID int64, bytes int64) error {
	if s == nil || s.Store == nil {
		return nil
	}
	if _, _, err := s.lookupUsage(ctx, userID); err != nil {
		return err
	}
	return s.Store.SetUserQuota(ctx, userID, bytes)
}

// Get returns the current snapshot. Returns ErrUserNotFound for an id that
// isn't a user.
func (s *Service) Get(ctx context.Context, userID int64) (Snapshot, error) {
	if s == nil || s.Store == nil {
		return Snapshot{Unlimited: true}, nil
	}
	used, limit, err := s.lookupUsage(ctx, userID)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{UsedBytes: used, QuotaBytes: limit}
	if limit <= 0 {
		snap.Unlimited = true
		return snap, nil
	}
	if used > 0 && limit > 0 {
		snap.PercentUsed = (float64(used) / float64(limit)) * 100.0
	}
	return snap, nil
}
