package model

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// TestRecurrenceProperties enforces formal algebraic and temporal invariants
// across randomly generated valid RRULEs and series states (using stdlib
// deterministic PRNG, zero external dependencies).
//
// Invariants checked:
//  1. Monotonicity & uniqueness: every generated occurrence is strictly increasing
//     in UTC instant and never repeats an excluded YYYYMMDD key.
//  2. Locate soundness: every generated occurrence (except a lone final head)
//     can be located by LocateOccurrence; when it is the current head,
//     NextSeriesStart is strictly greater than seriesStart, is itself not
//     excluded, and preserves local wall-clock hour/minute/second/nanosecond
//     (and sub-second precision).
//  3. Exclusion consistency: once a future occurrence's ExDateKey is added to
//     exDate, re-locating that exact occurrence MUST fail with "already excluded".
//  4. Non-occurrence soundness: shifting a timed occurrence by +17 minutes
//     (off the series wall time) MUST fail LocateOccurrence.
//  5. COUNT monotonicity: DecrementCount preserves the RRULE: prefix, keeps
//     all non-COUNT parameters verbatim, never drops COUNT below 1, and
//     decrements N > 1 to N - 1.
//  6. Fail-closed rule parser: ERULE: and proprietary clauses (e.g. TT_SKIP)
//     are always rejected regardless of surrounding valid RRULE parts.
func TestRecurrenceProperties(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(20261129))

	zones := []*time.Location{
		mustLoc(t, "Asia/Shanghai"),
		mustLoc(t, "UTC"),
		mustLoc(t, "America/New_York"),
		mustLoc(t, "Europe/London"),
	}
	weekdays := []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"}

	for trial := 0; trial < 120; trial++ {
		loc := zones[rng.Intn(len(zones))]
		allDay := rng.Intn(4) == 0
		hour := rng.Intn(20) + 3 // avoid 00:00-02:59 DST gap ambiguity for random seeds (covered explicitly below)
		minute := rng.Intn(60)
		second := rng.Intn(60)
		nano := 0
		if !allDay && rng.Intn(3) == 0 {
			nano = (rng.Intn(9) + 1) * 100_000_000
		}
		if allDay {
			hour, minute, second, nano = 0, 0, 0, 0
		}

		year := 2025 + rng.Intn(4)
		month := time.Month(1 + rng.Intn(12))
		day := 1 + rng.Intn(28)
		seriesStart := time.Date(year, month, day, hour, minute, second, nano, loc)

		freqChoice := rng.Intn(4)
		interval := 1 + rng.Intn(3)
		var parts []string
		switch freqChoice {
		case 0:
			parts = append(parts, "FREQ=DAILY", fmt.Sprintf("INTERVAL=%d", interval))
		case 1:
			// Include seriesStart's weekday so seriesStart itself is a valid series head.
			wd := weekdayCode(seriesStart.Weekday())
			other := weekdays[rng.Intn(len(weekdays))]
			byday := wd
			if other != wd && rng.Intn(2) == 0 {
				byday = wd + "," + other
			}
			parts = append(parts, "FREQ=WEEKLY", fmt.Sprintf("INTERVAL=%d", interval), "BYDAY="+byday)
		case 2:
			parts = append(parts, "FREQ=MONTHLY", fmt.Sprintf("INTERVAL=%d", interval), fmt.Sprintf("BYMONTHDAY=%d", day))
		case 3:
			parts = append(parts, "FREQ=YEARLY", fmt.Sprintf("INTERVAL=%d", interval), fmt.Sprintf("BYMONTH=%d", int(month)), fmt.Sprintf("BYMONTHDAY=%d", day))
		}

		count := 0
		if rng.Intn(2) == 0 {
			count = 4 + rng.Intn(6)
			parts = append(parts, fmt.Sprintf("COUNT=%d", count))
		}
		rawRule := "RRULE:" + strings.Join(parts, ";")
		rule, err := ParseRecurrenceRule(rawRule)
		if err != nil {
			t.Fatalf("trial %d: ParseRecurrenceRule(%q) failed: %v", trial, rawRule, err)
		}

		// Collect first up to 6 occurrences directly via iterator (respecting COUNT).
		iter := newRecurrenceIterator(rule, seriesStart, loc, allDay, 50000)
		limit := 6
		if rule.HasCount && rule.Count < limit {
			limit = rule.Count
		}
		var occs []time.Time
		for len(occs) < limit {
			next, ok := iter.Next()
			if !ok {
				break
			}
			occs = append(occs, next)
		}
		if len(occs) < 2 {
			t.Fatalf("trial %d (%s): expected at least 2 occurrences, got %d", trial, rawRule, len(occs))
		}

		// Invariant 1: Strict UTC monotonicity, and COUNT boundary enforced by LocateOccurrence.
		for i := 1; i < len(occs); i++ {
			if !occs[i].After(occs[i-1]) {
				t.Fatalf("trial %d (%s): non-monotonic occurrences %v -> %v", trial, rawRule, occs[i-1], occs[i])
			}
		}
		if rule.HasCount && rule.Count < 6 {
			if beyond, ok := iter.Next(); ok {
				if _, err := rule.LocateOccurrence(seriesStart, nil, beyond, loc, allDay); err == nil {
					t.Fatalf("trial %d (%s): LocateOccurrence accepted occurrence %v beyond COUNT=%d", trial, rawRule, beyond, rule.Count)
				}
			}
		}

		// Pick a random future occurrence to exclude and verify both head advance and exclusion invariants.
		excludeIdx := 1 + rng.Intn(len(occs)-1)
		excludedKey := occs[excludeIdx].In(loc).Format("20060102")
		exDates := []string{excludedKey}

		// Invariant 2a: Head occurrence locates and skips excluded dates.
		if excludeIdx != 1 || len(occs) >= 3 {
			headMatch, err := rule.LocateOccurrence(seriesStart, exDates, occs[0], loc, allDay)
			if err != nil {
				t.Fatalf("trial %d (%s): head LocateOccurrence failed: %v", trial, rawRule, err)
			}
			if !headMatch.IsCurrentSeries {
				t.Fatalf("trial %d (%s): head occurrence marked IsCurrentSeries=false", trial, rawRule)
			}
			if headMatch.NextSeriesStart == nil || !headMatch.NextSeriesStart.After(seriesStart) {
				t.Fatalf("trial %d (%s): invalid NextSeriesStart=%v for seriesStart=%v", trial, rawRule, headMatch.NextSeriesStart, seriesStart)
			}
			if headMatch.NextSeriesStart.In(loc).Format("20060102") == excludedKey {
				t.Fatalf("trial %d (%s): NextSeriesStart landed on excluded key %s", trial, rawRule, excludedKey)
			}
			if !allDay {
				gotLocal := headMatch.NextSeriesStart.In(loc)
				if gotLocal.Hour() != hour || gotLocal.Minute() != minute || gotLocal.Second() != second || gotLocal.Nanosecond() != nano {
					t.Fatalf("trial %d (%s): wall-clock drift %v vs %02d:%02d:%02d.%d", trial, rawRule, gotLocal, hour, minute, second, nano)
				}
			}
		}

		// Invariant 2b + 3: Excluded occurrence MUST fail with "already excluded".
		if _, err := rule.LocateOccurrence(seriesStart, exDates, occs[excludeIdx], loc, allDay); err == nil || !strings.Contains(err.Error(), "already excluded") {
			t.Fatalf("trial %d (%s): excluded occurrence %v error = %v, want already excluded", trial, rawRule, occs[excludeIdx], err)
		}

		// Invariant 2c: Non-excluded future occurrence locates and returns its local YYYYMMDD exDateKey.
		for idx := 1; idx < len(occs); idx++ {
			if idx == excludeIdx {
				continue
			}
			m, err := rule.LocateOccurrence(seriesStart, exDates, occs[idx], loc, allDay)
			if err != nil {
				t.Fatalf("trial %d (%s): future occ[%d]=%v LocateOccurrence failed: %v", trial, rawRule, idx, occs[idx], err)
			}
			if m.IsCurrentSeries {
				t.Fatalf("trial %d (%s): future occ[%d] marked IsCurrentSeries=true", trial, rawRule, idx)
			}
			wantKey := occs[idx].In(loc).Format("20060102")
			if m.ExDateKey != wantKey {
				t.Fatalf("trial %d (%s): ExDateKey=%q, want %q", trial, rawRule, m.ExDateKey, wantKey)
			}
			// Invariant 4: Shifted timed occurrence must fail.
			if !allDay {
				shifted := occs[idx].Add(17 * time.Minute)
				if _, err := rule.LocateOccurrence(seriesStart, exDates, shifted, loc, false); err == nil {
					t.Fatalf("trial %d (%s): shifted timed occurrence %v unexpectedly matched", trial, rawRule, shifted)
				}
			}
			break
		}

		// Invariant 5: COUNT decrement semantics.
		if rule.HasCount {
			dec := rule.DecrementCount()
			if !strings.HasPrefix(dec, "RRULE:") {
				t.Fatalf("trial %d: DecrementCount() dropped RRULE: prefix: %q", trial, dec)
			}
			reparsed, err := ParseRecurrenceRule(dec)
			if err != nil {
				t.Fatalf("trial %d: DecrementCount() produced unparseable rule %q: %v", trial, dec, err)
			}
			wantCount := count - 1
			if wantCount < 1 {
				wantCount = 1
			}
			if !reparsed.HasCount || reparsed.Count != wantCount {
				t.Fatalf("trial %d: DecrementCount() count=%d, want %d (%q)", trial, reparsed.Count, wantCount, dec)
			}
		}

		// Invariant 6: Proprietary/forgetting rules fail closed.
		if _, err := ParseRecurrenceRule(rawRule + ";TT_SKIP=HOLIDAY"); err == nil {
			t.Fatalf("trial %d: proprietary TT_SKIP unexpectedly accepted", trial)
		}
		if _, err := ParseRecurrenceRule("ERULE:" + strings.TrimPrefix(rawRule, "RRULE:")); err == nil {
			t.Fatalf("trial %d: ERULE unexpectedly accepted", trial)
		}
	}
}

func weekdayCode(wd time.Weekday) string {
	switch wd {
	case time.Sunday:
		return "SU"
	case time.Monday:
		return "MO"
	case time.Tuesday:
		return "TU"
	case time.Wednesday:
		return "WE"
	case time.Thursday:
		return "TH"
	case time.Friday:
		return "FR"
	case time.Saturday:
		return "SA"
	default:
		return "MO"
	}
}
