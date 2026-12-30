package rules

import (
	"errors"
	"time"
)

// How often a schedule comes round.
const (
	EveryHour = "hour"
	EveryDay  = "day"
	EveryWeek = "week"
)

// Schedule is when a scheduled rule runs, in the rule's own time zone.
type Schedule struct {
	Every string `json:"every,omitempty"`
	// At is "15:04". Of an hourly schedule only the minutes count.
	At string `json:"at,omitempty"`
	// Weekday is 1 for Monday to 7 for Sunday; a weekly schedule's only.
	Weekday int `json:"weekday,omitempty"`
}

var errBadSchedule = errors.New("rules: not a schedule")

// Next is the first time after after that the schedule names in zone.
//
// ⚠ Worked out on the calendar and never by adding 24 hours, so three in the
// morning stays three in the morning when the clocks change. A time the clocks
// jump over, or pass twice, comes once.
func (s Schedule) Next(zone string, after time.Time) (time.Time, error) {
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "" || zone == "Local" {
		return time.Time{}, errBadSchedule
	}
	at, err := time.Parse("15:04", s.At)
	if err != nil {
		return time.Time{}, errBadSchedule
	}
	now := after.In(loc)
	switch s.Every {
	case EveryHour:
		// The minute counts on the zone's own clock (some are half an hour off).
		back := time.Duration(now.Minute())*time.Minute + time.Duration(now.Second())*time.Second + time.Duration(now.Nanosecond())
		t := now.Add(-back).Add(time.Duration(at.Minute()) * time.Minute)
		for !t.After(now) {
			t = t.Add(time.Hour)
		}
		return t, nil
	case EveryDay, EveryWeek:
		if s.Every == EveryWeek && (s.Weekday < 1 || s.Weekday > 7) {
			return time.Time{}, errBadSchedule
		}
		for d := 0; d <= 8; d++ {
			t := time.Date(now.Year(), now.Month(), now.Day()+d, at.Hour(), at.Minute(), 0, 0, loc)
			day := time.Date(now.Year(), now.Month(), now.Day()+d, 12, 0, 0, 0, loc).Weekday()
			if t.After(now) && (s.Every == EveryDay || day == time.Weekday(s.Weekday%7)) {
				return t, nil
			}
		}
	}
	return time.Time{}, errBadSchedule
}
