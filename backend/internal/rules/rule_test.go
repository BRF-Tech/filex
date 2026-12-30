package rules

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
	"github.com/brf-tech/filex/backend/internal/srvtext"
)

func TestScheduleNext(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return v
	}
	for _, c := range []struct {
		name, zone string
		s          Schedule
		after      string
		want       string
	}{
		{"later today", "Europe/Istanbul", Schedule{Every: EveryDay, At: "23:30"}, "2026-03-01T10:00:00Z", "2026-03-01T20:30:00Z"},
		{"the time itself is not after it", "UTC", Schedule{Every: EveryDay, At: "10:00"}, "2026-03-01T10:00:00Z", "2026-03-02T10:00:00Z"},
		{"three stays three when the clocks go forward", "Europe/Berlin", Schedule{Every: EveryDay, At: "03:30"}, "2026-03-28T10:00:00Z", "2026-03-29T01:30:00Z"},
		{"and when they go back", "Europe/Berlin", Schedule{Every: EveryDay, At: "03:30"}, "2026-10-24T10:00:00Z", "2026-10-25T02:30:00Z"},
		{"the last day of a month", "UTC", Schedule{Every: EveryDay, At: "01:00"}, "2026-02-28T02:00:00Z", "2026-03-01T01:00:00Z"},
		{"a Sunday", "UTC", Schedule{Every: EveryWeek, At: "01:00", Weekday: 7}, "2026-03-01T02:00:00Z", "2026-03-08T01:00:00Z"},
		{"a Monday", "UTC", Schedule{Every: EveryWeek, At: "01:00", Weekday: 1}, "2026-03-01T02:00:00Z", "2026-03-02T01:00:00Z"},
		{"every hour", "UTC", Schedule{Every: EveryHour, At: "00:15"}, "2026-03-01T10:15:00Z", "2026-03-01T11:15:00Z"},
		{"on a clock half an hour off", "Asia/Kolkata", Schedule{Every: EveryHour, At: "00:15"}, "2026-03-01T10:00:00Z", "2026-03-01T10:45:00Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.s.Next(c.zone, at(c.after))
			require.NoError(t, err)
			assert.Equal(t, c.want, got.UTC().Format(time.RFC3339))
		})
	}
	// A time the clocks jump over, and one they pass twice, come once a day.
	for _, day := range []struct{ from, at string }{{"2026-03-28T12:00:00Z", "02:30"}, {"2026-10-24T12:00:00Z", "02:30"}} {
		s, now, n := Schedule{Every: EveryDay, At: day.at}, at(day.from), 0
		for end := now.Add(47 * time.Hour); ; n++ {
			next, err := s.Next("Europe/Berlin", now)
			require.NoError(t, err)
			require.True(t, next.After(now))
			if next.After(end) {
				break
			}
			now = next
		}
		assert.Equal(t, 2, n, day.from)
	}
	for _, bad := range []struct {
		zone string
		s    Schedule
	}{{"", Schedule{Every: EveryDay, At: "01:00"}}, {"Local", Schedule{Every: EveryDay, At: "01:00"}}, {"No/Where", Schedule{Every: EveryDay, At: "01:00"}},
		{"UTC", Schedule{Every: EveryDay, At: "24:00"}}, {"UTC", Schedule{Every: "month", At: "01:00"}}, {"UTC", Schedule{Every: EveryWeek, At: "01:00"}}, {"UTC", Schedule{Every: EveryWeek, At: "01:00", Weekday: 8}}} {
		_, err := bad.s.Next(bad.zone, time.Now())
		assert.Error(t, err, "%+v", bad)
	}
}

func TestConditions(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"*", "", true}, {"", "x", true}, {"report*", "Report 2026.pdf", true}, {"report*", "a report", false}, {"*.tar.gz", "a.b.TAR.gz", true},
		{"a?c", "abc", true}, {"a?c", "ac", false}, {"*ı*", "Kırmızı", true}, {"a*b*c", "aXbYbZc", true}, {"a*b*c", "aXbYbZ", false}, {"**", "x", true},
	} {
		assert.Equal(t, c.want, Conditions{Name: c.pattern}.NameFits(c.name), "%s ~ %s", c.pattern, c.name)
	}
	ext := Conditions{Extensions: []string{"pdf", "tar.gz"}}
	assert.True(t, ext.NameFits("A.PDF"))
	assert.True(t, ext.NameFits("a.tar.gz"))
	assert.False(t, ext.NameFits("pdf"))
	assert.False(t, ext.NameFits("a.pdf.part"))

	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	n := func(size int64, age time.Duration) *model.Node {
		at := now.Add(-age)
		return &model.Node{Name: "x", Size: size, BackendMtime: &at, UpdatedAt: now}
	}
	lo, hi, days := int64(10), int64(20), 30
	c := Conditions{MinSize: &lo, MaxSize: &hi, OlderThanDays: &days}
	assert.True(t, c.Fits(n(10, 31*24*time.Hour), now))
	assert.True(t, c.Fits(n(20, 31*24*time.Hour), now))
	assert.False(t, c.Fits(n(9, 31*24*time.Hour), now))
	assert.False(t, c.Fits(n(21, 31*24*time.Hour), now))
	assert.False(t, c.Fits(n(15, 30*24*time.Hour), now), "thirty days old is not older than that")
	assert.False(t, c.Fits(&model.Node{Name: "x", Size: 15}, now), "no time known: not old")
}

func TestInsideAndCovers(t *testing.T) {
	for _, c := range []struct {
		dir, rel     string
		deep, inside bool
	}{
		{"", "a.txt", false, true}, {"", "d/a.txt", false, false}, {"", "d/a.txt", true, true}, {"/In", "In/a", false, true},
		{"/In", "In/x/a", false, false}, {"/In", "In/x/a", true, true}, {"/In", "Inbox/a", true, false}, {"/In", "In", true, false},
	} {
		assert.Equal(t, c.inside, Inside(c.dir, c.rel, c.deep), "%+v", c)
	}
	assert.True(t, Covers("/In", "In", false))
	assert.False(t, Covers("/In", "In/Sub", false))
	assert.True(t, Covers("/In", "In/Sub", true))
	assert.True(t, Covers("", "Any", true))
	assert.False(t, Covers("/In", "Inbox", true))
}

// ⚠⚠ The one question about the approval of a rule that deletes.
func TestMayRunAsksForTheApprovalOfExactlyThis(t *testing.T) {
	tenant, other := int64(1), int64(2)
	fresh := func() *Parsed {
		p := &Parsed{FileRule: &model.FileRule{Enabled: true, Trigger: model.RuleSchedule, StorageID: 1, FolderNodeID: 5, FolderPath: "/a", TenantID: &tenant, TimeZone: "UTC", Name: "n"},
			Actions: []Action{{Type: ActTrash}}, When: Schedule{Every: EveryDay, At: "03:00"}}
		p.Approval, p.ApprovedDigest = model.RuleApprovalApproved, p.Digest()
		return p
	}
	_, ok := fresh().MayRun()
	require.True(t, ok)
	same := map[string]func(*Parsed){
		"the name":                func(p *Parsed) { p.Name = "x" },
		"where the folder is now": func(p *Parsed) { p.FolderPath = "/b" },
	}
	for what, change := range same {
		p := fresh()
		change(p)
		_, ok := p.MayRun()
		assert.True(t, ok, what)
	}
	size, days := int64(1), 1
	for what, change := range map[string]func(*Parsed){
		"another folder":     func(p *Parsed) { p.FolderNodeID = 6 },
		"another storage":    func(p *Parsed) { p.StorageID = 2 },
		"subfolders":         func(p *Parsed) { p.Subfolders = true },
		"the trigger":        func(p *Parsed) { p.Trigger = model.RuleArrive },
		"the time":           func(p *Parsed) { p.When.At = "04:00" },
		"how often":          func(p *Parsed) { p.When.Every = EveryHour },
		"the zone":           func(p *Parsed) { p.TimeZone = "Europe/Istanbul" },
		"a name":             func(p *Parsed) { p.Cond.Name = "*" },
		"an extension":       func(p *Parsed) { p.Cond.Extensions = []string{"a"} },
		"a size":             func(p *Parsed) { p.Cond.MinSize = &size },
		"another size":       func(p *Parsed) { p.Cond.MaxSize = &size },
		"an age":             func(p *Parsed) { p.Cond.OlderThanDays = &days },
		"another action":     func(p *Parsed) { p.Actions = append([]Action{{Type: ActNotify}}, p.Actions...) },
		"another tenant":     func(p *Parsed) { p.TenantID = &other },
		"approval none":      func(p *Parsed) { p.Approval = model.RuleApprovalNone },
		"approval pending":   func(p *Parsed) { p.Approval = model.RuleApprovalPending },
		"rejected":           func(p *Parsed) { p.Approval = model.RuleApprovalRejected },
		"a digest of nought": func(p *Parsed) { p.ApprovedDigest = "" },
	} {
		p := fresh()
		change(p)
		code, ok := p.MayRun()
		assert.False(t, ok, what)
		assert.Equal(t, CodeApproval, code, what)
	}
	p := fresh()
	p.Enabled = false
	code, ok := p.MayRun()
	assert.False(t, ok)
	assert.Equal(t, CodeStopped, code)
	p = fresh()
	p.PausedCode = CodeAdminOff
	code, ok = p.MayRun()
	assert.False(t, ok)
	assert.Equal(t, CodeAdminOff, code)
	move := &Parsed{FileRule: &model.FileRule{Enabled: true}, Actions: []Action{{Type: ActMove}}}
	_, ok = move.MayRun()
	assert.True(t, ok, "what does not delete asks nobody")
}

func TestEveryReasonHasItsSentence(t *testing.T) {
	for _, code := range Codes {
		key := "server.error.file_rule_" + code
		for _, lang := range []string{"en", "tr"} {
			s := srvtext.Text(lang, key, nil)
			assert.NotEmpty(t, s, code)
			assert.NotEqual(t, key, s, "%s has no sentence in %s", code, lang)
		}
	}
}
