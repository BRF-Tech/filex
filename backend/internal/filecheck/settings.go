package filecheck

import "github.com/brf-tech/filex/backend/internal/dbsetting"

// The three settings, edited on Admin → Protection. Read at the point of use:
// switching the check off, or slowing it, reaches a pass that is running.
var (
	// EnabledSetting is the switch. Off unless an administrator turns it on:
	// the check reads every stored byte, which on an object store may be paid
	// traffic.
	EnabledSetting = dbsetting.BoolSpec{Key: "file_check.enabled", EnvVar: "FILEX_FILE_CHECK", Default: false}
	// RateSetting is the most the check reads, in MiB per second.
	RateSetting = dbsetting.IntSpec{
		Key: "file_check.mb_per_second", EnvVar: "FILEX_FILE_CHECK_MB_PER_SECOND",
		Default: 10, Min: 1, Max: 1000, Unit: "MB per second",
	}
	// EveryDaysSetting is the time from the end of one pass to the next.
	EveryDaysSetting = dbsetting.IntSpec{
		Key: "file_check.every_days", EnvVar: "FILEX_FILE_CHECK_EVERY_DAYS",
		Default: 30, Min: 1, Max: 365, Unit: "days",
	}
)

// Settings lists them for the boot seeding (server dbSeeders).
func Settings() []dbsetting.Seeder {
	return []dbsetting.Seeder{EnabledSetting, RateSetting, EveryDaysSetting}
}
