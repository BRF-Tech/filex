// Package recovery is the protection period (GitHub #213): for how long what
// is deleted or replaced can be brought back, whoever asks for it to go.
//
// While it lasts:
//
//   - nothing in the trash, and no version of a file, is deleted for good: not
//     by "empty the trash", not by the nightly clean-up, not one by one. The
//     platform's operator may do it with a reason, which goes to the audit log;
//   - the versions kept are the newest ones (versions.keep_n, as ever) AND the
//     first of every hour of the last two days AND the first of every day
//     before that (versioning.Beyond), so that a file saved a hundred times in
//     a night still has the content it had before;
//   - the versions of a file deleted or renamed on the storage itself stay
//     (issue #666);
//   - what happens to the files is written down (internal/history).
//
// It costs disk space, and every setting that turns it on or up says so.
package recovery

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// SettingKey holds the period in days: one of Choices, "0" is off.
	SettingKey = "recovery.days"
	// SettingKeySince is when the journal began without a break, in unix
	// milliseconds: the period was switched on, or filex learned to keep it.
	SettingKeySince = "recovery.since"
	// DefaultDays is the period of an install that chose none.
	DefaultDays = 30
)

// Choices are the periods an administrator may choose, 0 is off.
var Choices = []int{30, 14, 0}

// Getter reads one settings row (db.Store).
type Getter interface {
	GetSetting(ctx context.Context, key string) (string, error)
}

// Setter writes one.
type Setter interface {
	UpsertSetting(ctx context.Context, key, value string) error
}

// Days is the period in force. A row nobody could read or parse is the
// default: a doubt never makes something deletable.
func Days(ctx context.Context, g Getter) int {
	v, err := g.GetSetting(ctx, SettingKey)
	if err != nil {
		return DefaultDays
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return DefaultDays
	}
	return n
}

// Period is Days as a duration, 0 when it is off.
func Period(ctx context.Context, g Getter) time.Duration {
	return time.Duration(Days(ctx, g)) * 24 * time.Hour
}

// Validate refuses a period that is not one of Choices.
func Validate(days int) error {
	if !slices.Contains(Choices, days) {
		return fmt.Errorf("recovery_days must be one of %v", Choices)
	}
	return nil
}

// Until is the moment something deleted or replaced at `at` may go for good,
// and whether that is still ahead.
func Until(ctx context.Context, g Getter, at time.Time) (time.Time, bool) {
	until := at.Add(Period(ctx, g))
	return until, until.After(time.Now())
}

// Set stores the period, and when the journal's unbroken record begins: a
// record that was off meanwhile knows nothing of what happened then.
func Set(ctx context.Context, s interface {
	Getter
	Setter
}, days int) error {
	if err := Validate(days); err != nil {
		return err
	}
	since := ""
	if days > 0 {
		if Days(ctx, s) > 0 {
			since, _ = s.GetSetting(ctx, SettingKeySince)
		}
		if since == "" {
			since = strconv.FormatInt(time.Now().UnixMilli(), 10)
		}
	}
	if err := s.UpsertSetting(ctx, SettingKeySince, since); err != nil {
		return err
	}
	return s.UpsertSetting(ctx, SettingKey, strconv.Itoa(days))
}

// Since is when the unbroken record begins, and false when there is none.
func Since(ctx context.Context, g Getter) (time.Time, bool) {
	v, err := g.GetSetting(ctx, SettingKeySince)
	if err != nil {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

// Begin records, at a start of the server, that the record begins now when
// the period is on and nothing says since when.
func Begin(ctx context.Context, s interface {
	Getter
	Setter
}) error {
	if Days(ctx, s) == 0 {
		return nil
	}
	if _, ok := Since(ctx, s); ok {
		return nil
	}
	return s.UpsertSetting(ctx, SettingKeySince, strconv.FormatInt(time.Now().UnixMilli(), 10))
}
