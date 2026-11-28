package model

import (
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v", name, err)
	}
	return loc
}

func TestParseRecurrenceRuleSupportedAndUnsupported(t *testing.T) {
	t.Parallel()
	supported := []string{
		"RRULE:FREQ=DAILY;INTERVAL=1",
		"RRULE:FREQ=WEEKLY;WKST=MO;INTERVAL=2;BYDAY=MO,WE",
		"RRULE:FREQ=MONTHLY;INTERVAL=1;BYMONTHDAY=1",
		"RRULE:FREQ=MONTHLY;BYDAY=-1FR",
		"RRULE:FREQ=YEARLY;BYMONTH=12;BYMONTHDAY=25;COUNT=5",
		"RRULE:FREQ=WEEKLY;BYDAY=MO;UNTIL=20261231T235959Z",
	}
	for _, raw := range supported {
		if _, err := ParseRecurrenceRule(raw); err != nil {
			t.Fatalf("ParseRecurrenceRule(%q) unexpected err: %v", raw, err)
		}
	}

	unsupported := []struct {
		raw  string
		want string
	}{
		{"", "no repeatFlag"},
		{"ERULE:NAME=FORGETTING;CYCLE=1", "forgetting-curve"},
		{"RRULE:FREQ=DAILY;TT_SKIP=HOLIDAY", "unsupported repeat clause"},
		{"RRULE:FREQ=WEEKLY;BYDAY=2MO", "ordinal BYDAY"},
		{"RRULE:FREQ=MONTHLY;BYSETPOS=1;BYDAY=MO", "unsupported repeat clause"},
		{"RRULE:FREQ=HOURLY", "unsupported repeat frequency"},
	}
	for _, tc := range unsupported {
		if _, err := ParseRecurrenceRule(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("ParseRecurrenceRule(%q) err = %v, want %q", tc.raw, err, tc.want)
		}
	}
}

func TestRecurrenceRuleLocateOccurrenceWeeklyCurrentAndFuture(t *testing.T) {
	t.Parallel()
	loc := mustLoc(t, "Asia/Shanghai")
	rule, err := ParseRecurrenceRule("RRULE:FREQ=WEEKLY;WKST=MO;INTERVAL=1;BYDAY=MO")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	seriesStart := time.Date(2026, 12, 7, 9, 0, 0, 0, loc)

	// 1. Future occurrence (2026-12-14)
	match, err := rule.LocateOccurrence(seriesStart, nil, time.Date(2026, 12, 14, 9, 0, 0, 0, loc), loc, false)
	if err != nil {
		t.Fatalf("future occurrence err: %v", err)
	}
	if match.IsCurrentSeries {
		t.Fatalf("expected IsCurrentSeries=false for future occurrence")
	}
	if match.ExDateKey != "20261214" {
		t.Fatalf("ExDateKey = %q, want 20261214", match.ExDateKey)
	}

	// 2. Current occurrence (2026-12-07) with 20261214 already excluded -> next should jump to 2026-12-21
	match, err = rule.LocateOccurrence(seriesStart, []string{"20261214"}, seriesStart, loc, false)
	if err != nil {
		t.Fatalf("current occurrence err: %v", err)
	}
	if !match.IsCurrentSeries {
		t.Fatalf("expected IsCurrentSeries=true")
	}
	if match.NextSeriesStart == nil || match.NextSeriesStart.Format("2006-01-02 15:04") != "2026-12-21 09:00" {
		t.Fatalf("NextSeriesStart = %v, want 2026-12-21 09:00", match.NextSeriesStart)
	}

	// 3. Already excluded date should fail
	if _, err := rule.LocateOccurrence(seriesStart, []string{"20261214"}, time.Date(2026, 12, 14, 9, 0, 0, 0, loc), loc, false); err == nil || !strings.Contains(err.Error(), "already excluded") {
		t.Fatalf("excluded occurrence err = %v, want already excluded", err)
	}

	// 4. Non-matching weekday (Tuesday) should fail
	if _, err := rule.LocateOccurrence(seriesStart, nil, time.Date(2026, 12, 8, 9, 0, 0, 0, loc), loc, false); err == nil || !strings.Contains(err.Error(), "does not match repeat rule") {
		t.Fatalf("non-matching day err = %v, want does not match repeat rule", err)
	}

	// 5. Wrong wall time (10:00 instead of 09:00) on timed task should fail
	if _, err := rule.LocateOccurrence(seriesStart, nil, time.Date(2026, 12, 14, 10, 0, 0, 0, loc), loc, false); err == nil || !strings.Contains(err.Error(), "scheduled wall time") {
		t.Fatalf("wrong time err = %v, want scheduled wall time", err)
	}
}

func TestRecurrenceRuleCountAndDecrement(t *testing.T) {
	t.Parallel()
	loc := mustLoc(t, "Asia/Shanghai")
	rule, err := ParseRecurrenceRule("RRULE:FREQ=DAILY;INTERVAL=1;COUNT=2")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	base := time.Date(2026, 12, 7, 9, 0, 0, 0, loc)

	// 3rd day exceeds COUNT=2
	if _, err := rule.LocateOccurrence(base, nil, time.Date(2026, 12, 9, 9, 0, 0, 0, loc), loc, false); err == nil {
		t.Fatalf("expected 3rd day to fail COUNT=2")
	}

	// Decrement COUNT=2 -> COUNT=1
	if got := rule.DecrementCount(); got != "RRULE:FREQ=DAILY;INTERVAL=1;COUNT=1" {
		t.Fatalf("DecrementCount() = %q", got)
	}

	// COUNT=1 current occurrence has no subsequent occurrence -> error
	rule1, _ := ParseRecurrenceRule("RRULE:FREQ=DAILY;INTERVAL=1;COUNT=1")
	if _, err := rule1.LocateOccurrence(base, nil, base, loc, false); err == nil || !strings.Contains(err.Error(), "final occurrence") {
		t.Fatalf("COUNT=1 current occurrence err = %v, want final occurrence", err)
	}
}

func TestRecurrenceRuleMonthlyAndYearly(t *testing.T) {
	t.Parallel()
	loc := mustLoc(t, "Asia/Shanghai")

	// Last Friday of month
	rule, err := ParseRecurrenceRule("RRULE:FREQ=MONTHLY;BYDAY=-1FR")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	base := time.Date(2026, 11, 27, 14, 0, 0, 0, loc) // last Friday of Nov 2026
	// Last Friday of Dec 2026 is Dec 25
	match, err := rule.LocateOccurrence(base, nil, time.Date(2026, 12, 25, 14, 0, 0, 0, loc), loc, false)
	if err != nil {
		t.Fatalf("monthly -1FR err: %v", err)
	}
	if match.ExDateKey != "20261225" {
		t.Fatalf("ExDateKey = %q, want 20261225", match.ExDateKey)
	}

	// Yearly on Feb 29 (skips non-leap years)
	leapRule, err := ParseRecurrenceRule("RRULE:FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=29")
	if err != nil {
		t.Fatalf("parse leap: %v", err)
	}
	leapBase := time.Date(2024, 2, 29, 0, 0, 0, 0, loc)
	leapMatch, err := leapRule.LocateOccurrence(leapBase, nil, time.Date(2028, 2, 29, 0, 0, 0, 0, loc), loc, true)
	if err != nil {
		t.Fatalf("leap year err: %v", err)
	}
	if leapMatch.ExDateKey != "20280229" {
		t.Fatalf("ExDateKey = %q, want 20280229", leapMatch.ExDateKey)
	}
}

func TestRecurrenceRuleReviewEdgeCases(t *testing.T) {
	t.Parallel()
	shanghai := mustLoc(t, "Asia/Shanghai")
	ny := mustLoc(t, "America/New_York")

	// 1. FREQ=MONTHLY;BYMONTH=1;BYMONTHDAY=1 must jump from 2026-01-01 to 2027-01-01 (not 2026-02-01)
	rMonthlyByMonth, err := ParseRecurrenceRule("RRULE:FREQ=MONTHLY;BYMONTH=1;BYMONTHDAY=1")
	if err != nil {
		t.Fatalf("parse monthly BYMONTH: %v", err)
	}
	baseJan := time.Date(2026, 1, 1, 9, 0, 0, 0, shanghai)
	mJan, err := rMonthlyByMonth.LocateOccurrence(baseJan, nil, baseJan, shanghai, false)
	if err != nil {
		t.Fatalf("monthly BYMONTH locate: %v", err)
	}
	if mJan.NextSeriesStart == nil || mJan.NextSeriesStart.Format("2006-01-02") != "2027-01-01" {
		t.Fatalf("NextSeriesStart = %v, want 2027-01-01", mJan.NextSeriesStart)
	}

	// 2. FREQ=YEARLY;BYMONTHDAY=1 without BYMONTH is rejected explicitly (fail-closed)
	if _, err := ParseRecurrenceRule("RRULE:FREQ=YEARLY;BYMONTHDAY=1"); err == nil {
		t.Fatalf("expected FREQ=YEARLY;BYMONTHDAY=1 without BYMONTH to fail closed")
	}

	// 3. Spring-forward DST gap: America/New_York daily 02:30 starting 2027-03-13
	// 2027-03-14 has no 02:30 local time, so next series head must be 2027-03-15 02:30 EDT (not 01:30).
	rDaily, err := ParseRecurrenceRule("RRULE:FREQ=DAILY;INTERVAL=1")
	if err != nil {
		t.Fatalf("parse daily: %v", err)
	}
	dstBase := time.Date(2027, 3, 13, 2, 30, 0, 0, ny)
	mDST, err := rDaily.LocateOccurrence(dstBase, nil, dstBase, ny, false)
	if err != nil {
		t.Fatalf("DST daily locate: %v", err)
	}
	if mDST.NextSeriesStart == nil || mDST.NextSeriesStart.In(ny).Format("2006-01-02 15:04") != "2027-03-15 02:30" {
		t.Fatalf("DST NextSeriesStart = %v, want 2027-03-15 02:30 EDT", mDST.NextSeriesStart)
	}

	// 4. Date-only UNTIL=20261231 in Asia/Shanghai all-day must reject 2027-01-01
	rUntil, err := ParseRecurrenceRule("RRULE:FREQ=DAILY;UNTIL=20261231")
	if err != nil {
		t.Fatalf("parse date-only UNTIL: %v", err)
	}
	uBase := time.Date(2026, 12, 30, 0, 0, 0, 0, shanghai)
	if _, err := rUntil.LocateOccurrence(uBase, nil, time.Date(2027, 1, 1, 0, 0, 0, 0, shanghai), shanghai, true); err == nil {
		t.Fatalf("expected 2027-01-01 to be rejected by UNTIL=20261231 in Asia/Shanghai")
	}

	// 5. Fall-back DST ambiguous hour: 01:30-04:00 vs 01:30-05:00 on 2026-11-01 must NOT match each other
	fallFirst, _ := time.Parse(time.RFC3339, "2026-11-01T01:30:00-04:00")
	fallSecond, _ := time.Parse(time.RFC3339, "2026-11-01T01:30:00-05:00")
	if _, err := rDaily.LocateOccurrence(fallFirst, nil, fallSecond, ny, false); err == nil {
		t.Fatalf("expected different fall-back DST offset instant to be rejected")
	}

	// 6. Sub-second precision: .125Z must not match .900Z and must preserve .125 on advance
	msBase := time.Date(2026, 12, 7, 9, 0, 0, 125_000_000, shanghai)
	msWrong := time.Date(2026, 12, 7, 9, 0, 0, 900_000_000, shanghai)
	if _, err := rDaily.LocateOccurrence(msBase, nil, msWrong, shanghai, false); err == nil {
		t.Fatalf("expected different millisecond instant to be rejected")
	}
	mMS, err := rDaily.LocateOccurrence(msBase, nil, msBase, shanghai, false)
	if err != nil || mMS.NextSeriesStart == nil || mMS.NextSeriesStart.Nanosecond() != 125_000_000 {
		t.Fatalf("millisecond preservation failed: match=%+v err=%v", mMS, err)
	}

	// 7. Multi-year DAILY search (> 1200 days, e.g. 2026-01-01 -> 2030-01-01) must succeed
	longBase := time.Date(2026, 1, 1, 9, 0, 0, 0, shanghai)
	longTarget := time.Date(2030, 1, 1, 9, 0, 0, 0, shanghai)
	if _, err := rDaily.LocateOccurrence(longBase, nil, longTarget, shanghai, false); err != nil {
		t.Fatalf("multi-year daily locate failed: %v", err)
	}
}
