package trash

import (
	"context"
	"time"

	"github.com/brf-tech/filex/backend/internal/recovery"
)

// The protection period (internal/recovery) in the trash: until it is over,
// nothing deleted goes for good. The nightly clean-up and "empty the trash"
// pass over it here; a single entry somebody asks to delete is refused in the
// handler, because filex's own clean-ups purge through PurgeOne too.

// KeepDays is how long the trash keeps an entry: its own retention, or the
// protection period when that is longer.
func (s *Service) KeepDays(ctx context.Context) int {
	return max(s.RetentionDays(ctx), s.protectionDays(ctx))
}

func (s *Service) protectionDays(ctx context.Context) int {
	if s == nil || s.Store == nil {
		return 0
	}
	return recovery.Days(ctx, s.Store)
}

// bound is where the job's purge really ends: at Before, or where the
// protection period begins when that is earlier.
//
// ⚠ For an empty that was asked for, the period counts back from now, not
// from when it was asked: a run that waited is judged when it runs, and what
// it finds too young stays.
func (s *Service) bound(ctx context.Context, job EmptyJob) time.Time {
	days := s.protectionDays(ctx)
	if job.Override || days == 0 {
		return job.Before
	}
	if from := EmptyCutoff(time.Now(), days); from.Before(job.Before) {
		return from
	}
	return job.Before
}

// Protected counts what the job would have deleted, was it not for the
// protection period.
func (s *Service) Protected(ctx context.Context, job EmptyJob) (int, error) {
	if job.Override || s.protectionDays(ctx) == 0 {
		return 0, nil
	}
	goes, _, err := s.Tally(ctx, job)
	if err != nil {
		return 0, err
	}
	job.Override = true
	all, _, err := s.Tally(ctx, job)
	return max(all-goes, 0), err
}
