package model

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RecurrenceRule is the supported subset of RFC 5545 RRULE strings used by Dida365
// for single-occurrence ("only this cycle") validation and series advancement.
// Unsupported proprietary extensions (e.g. forgetting-curve ERULE, lunar/custom rules,
// holiday skip rules, or BYSETPOS/BYYEARDAY/BYWEEKNO) are rejected explicitly so
// callers never fall back to mutating the entire recurring series.
type RecurrenceRule struct {
	Raw           string
	Freq          string
	Interval      int
	Count         int
	HasCount      bool
	Until         time.Time
	UntilDateOnly bool
	UntilYear     int
	UntilMonth    time.Month
	UntilDay      int
	HasUntil      bool
	WeekStart     time.Weekday
	ByDay         []WeekdayRule
	ByMonthDay    []int
	ByMonth       []int
	// RawParts keeps original key=value tokens in order (excluding the RRULE: prefix)
	// so COUNT can be decremented while preserving unrelated canonical parameter order.
	rawParts []string
}

// WeekdayRule represents a BYDAY entry such as "MO", "2MO", or "-1FR".
type WeekdayRule struct {
	Weekday time.Weekday
	Ordinal int // 0 means every occurrence of Weekday in period; >0 nth from start; <0 nth from end
}

var weekdayMap = map[string]time.Weekday{
	"SU": time.Sunday,
	"MO": time.Monday,
	"TU": time.Tuesday,
	"WE": time.Wednesday,
	"TH": time.Thursday,
	"FR": time.Friday,
	"SA": time.Saturday,
}

// ParseRecurrenceRule parses a Dida365 repeatFlag into a supported RecurrenceRule.
func ParseRecurrenceRule(repeatFlag string) (RecurrenceRule, error) {
	raw := strings.TrimSpace(repeatFlag)
	if raw == "" {
		return RecurrenceRule{}, fmt.Errorf("task has no repeatFlag")
	}
	upper := strings.ToUpper(raw)
	if strings.HasPrefix(upper, "ERULE:") {
		return RecurrenceRule{}, fmt.Errorf("unsupported repeat rule %q: forgetting-curve rules (ERULE) cannot be safely edited for a single occurrence", raw)
	}
	if !strings.HasPrefix(upper, "RRULE:") {
		return RecurrenceRule{}, fmt.Errorf("unsupported repeat rule %q: expected RRULE: prefix", raw)
	}
	body := strings.TrimSpace(raw[len("RRULE:"):])
	if body == "" {
		return RecurrenceRule{}, fmt.Errorf("invalid repeat rule %q: empty RRULE body", raw)
	}

	rule := RecurrenceRule{
		Raw:       raw,
		Interval:  1,
		WeekStart: time.Monday,
	}

	tokens := strings.Split(body, ";")
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		rule.rawParts = append(rule.rawParts, tok)
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			return RecurrenceRule{}, fmt.Errorf("invalid repeat rule token %q", tok)
		}
		key := strings.ToUpper(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "FREQ":
			freq := strings.ToUpper(val)
			switch freq {
			case "DAILY", "WEEKLY", "MONTHLY", "YEARLY":
				rule.Freq = freq
			default:
				return RecurrenceRule{}, fmt.Errorf("unsupported repeat frequency %q", val)
			}
		case "INTERVAL":
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				return RecurrenceRule{}, fmt.Errorf("invalid INTERVAL %q", val)
			}
			rule.Interval = n
		case "COUNT":
			n, err := strconv.Atoi(val)
			if err != nil || n <= 0 {
				return RecurrenceRule{}, fmt.Errorf("invalid COUNT %q", val)
			}
			rule.Count = n
			rule.HasCount = true
		case "UNTIL":
			u, err := parseRRuleUntil(val)
			if err != nil {
				return RecurrenceRule{}, fmt.Errorf("invalid UNTIL %q: %w", val, err)
			}
			rule.Until = u.instant
			rule.UntilDateOnly = u.dateOnly
			rule.UntilYear = u.year
			rule.UntilMonth = u.month
			rule.UntilDay = u.day
			rule.HasUntil = true
		case "WKST":
			wd, ok := weekdayMap[strings.ToUpper(val)]
			if !ok {
				return RecurrenceRule{}, fmt.Errorf("invalid WKST %q", val)
			}
			rule.WeekStart = wd
		case "BYDAY":
			days, err := parseByDay(val)
			if err != nil {
				return RecurrenceRule{}, err
			}
			rule.ByDay = days
		case "BYMONTHDAY":
			nums, err := parseIntList(val, -31, 31, false)
			if err != nil {
				return RecurrenceRule{}, fmt.Errorf("invalid BYMONTHDAY %q: %w", val, err)
			}
			rule.ByMonthDay = nums
		case "BYMONTH":
			nums, err := parseIntList(val, 1, 12, false)
			if err != nil {
				return RecurrenceRule{}, fmt.Errorf("invalid BYMONTH %q: %w", val, err)
			}
			rule.ByMonth = nums
		default:
			// Reject Dida proprietary tokens (TT_SKIP, TT_WORKDAY, LUNAR, etc.) and unsupported RFC clauses
			// rather than guessing occurrence expansion.
			return RecurrenceRule{}, fmt.Errorf("unsupported repeat clause %q in %q; single-occurrence reschedule is not supported for this rule", key, raw)
		}
	}

	if rule.Freq == "" {
		return RecurrenceRule{}, fmt.Errorf("invalid repeat rule %q: missing FREQ", raw)
	}
	if rule.Freq == "DAILY" && (len(rule.ByDay) > 0 || len(rule.ByMonthDay) > 0 || len(rule.ByMonth) > 0) {
		return RecurrenceRule{}, fmt.Errorf("unsupported DAILY repeat modifiers in %q", raw)
	}
	if rule.Freq == "WEEKLY" && (len(rule.ByMonthDay) > 0 || len(rule.ByMonth) > 0) {
		return RecurrenceRule{}, fmt.Errorf("unsupported WEEKLY repeat modifiers in %q", raw)
	}
	if rule.Freq == "WEEKLY" {
		for _, d := range rule.ByDay {
			if d.Ordinal != 0 {
				return RecurrenceRule{}, fmt.Errorf("unsupported ordinal BYDAY in WEEKLY rule %q", raw)
			}
		}
	}
	if rule.Freq == "MONTHLY" && len(rule.ByDay) > 0 && len(rule.ByMonthDay) > 0 {
		return RecurrenceRule{}, fmt.Errorf("unsupported combined BYDAY and BYMONTHDAY in %q", raw)
	}
	if rule.Freq == "MONTHLY" && len(rule.ByMonth) > 0 {
		// Validate BYMONTH filtering explicitly (supported in iterator below).
	}
	if rule.Freq == "YEARLY" && len(rule.ByDay) > 0 && len(rule.ByMonthDay) > 0 {
		return RecurrenceRule{}, fmt.Errorf("unsupported combined BYDAY and BYMONTHDAY in %q", raw)
	}
	if rule.Freq == "YEARLY" && len(rule.ByMonth) == 0 && (len(rule.ByMonthDay) > 0 || len(rule.ByDay) > 0) {
		return RecurrenceRule{}, fmt.Errorf("unsupported YEARLY rule %q without BYMONTH (ambiguous cross-client expansion)", raw)
	}
	return rule, nil
}

// DecrementCount returns the updated repeatFlag string after removing one occurrence,
// matching the Dida web client behavior (COUNT = max(COUNT-1, 1)) when COUNT is present.
func (r RecurrenceRule) DecrementCount() string {
	if !r.HasCount {
		return r.Raw
	}
	next := r.Count - 1
	if next < 1 {
		next = 1
	}
	parts := make([]string, 0, len(r.rawParts))
	for _, p := range r.rawParts {
		k, _, ok := strings.Cut(p, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "COUNT") {
			parts = append(parts, fmt.Sprintf("COUNT=%d", next))
		} else {
			parts = append(parts, p)
		}
	}
	return "RRULE:" + strings.Join(parts, ";")
}

// OccurrenceMatch describes a located occurrence of a recurring series.
type OccurrenceMatch struct {
	OccurrenceStart time.Time // matched occurrence start in the series timezone
	ExDateKey       string    // YYYYMMDD in the series timezone
	IsCurrentSeries bool      // true when the matched occurrence is the series' current startDate
	NextSeriesStart *time.Time
}

// LocateOccurrence checks whether targetStart is a valid, non-excluded occurrence of
// the recurring series starting at seriesStart (both evaluated in loc).
// When targetStart matches the current series occurrence (seriesStart), it also computes
// the next valid non-excluded occurrence so the series head can advance safely.
func (r RecurrenceRule) LocateOccurrence(seriesStart time.Time, exDates []string, targetStart time.Time, loc *time.Location, allDay bool) (OccurrenceMatch, error) {
	if loc == nil {
		loc = time.UTC
	}
	base := seriesStart.In(loc)
	target := targetStart.In(loc)
	exSet := make(map[string]struct{}, len(exDates))
	for _, raw := range exDates {
		key := strings.TrimSpace(raw)
		if key != "" {
			exSet[key] = struct{}{}
		}
	}

	targetKey := target.Format("20060102")
	if _, excluded := exSet[targetKey]; excluded {
		return OccurrenceMatch{}, fmt.Errorf("occurrence %s is already excluded from this recurring task (exDate contains %s)", target.Format(time.RFC3339), targetKey)
	}
	if !sameOccurrenceTime(base, target, allDay) {
		return OccurrenceMatch{}, fmt.Errorf("occurrence %s does not match the recurring task's scheduled wall time (%s)", target.Format(time.RFC3339), base.Format("15:04:05.000"))
	}
	if !allDay && compareLocalDate(target, base) == 0 && !target.Equal(base) {
		return OccurrenceMatch{}, fmt.Errorf("occurrence %s does not match the recurring task's current instant %s", target.Format(time.RFC3339Nano), base.Format(time.RFC3339Nano))
	}
	if compareLocalDate(target, base) < 0 {
		return OccurrenceMatch{}, fmt.Errorf("occurrence %s is before the recurring task's current startDate %s", target.Format(time.RFC3339), base.Format(time.RFC3339))
	}

	// Expand occurrences up through target (and past it if we need the next valid occurrence).
	// Hard cap iterations to stay bounded while still covering multi-decade daily rules.
	const maxOccurrences = 50000
	const maxSteps = 50000

	// Build candidate dates in chronological order starting at base's local date.
	// Note: In Dida365, the series task's own current startDate is always occurrence #1
	// (count index 1), followed by subsequent RRULE candidates strictly after base.
	var matched bool
	var isCurrent bool
	var nextStart *time.Time

	emitted := 0
	exceedsUntil := func(cand time.Time) bool {
		if !r.HasUntil {
			return false
		}
		if r.UntilDateOnly {
			untilDate := time.Date(r.UntilYear, r.UntilMonth, r.UntilDay, 0, 0, 0, 0, loc)
			return compareLocalDate(cand, untilDate) > 0
		}
		return cand.After(r.Until)
	}
	withinBounds := func(cand time.Time, emittedCount int) bool {
		if exceedsUntil(cand) {
			return false
		}
		if r.HasCount && emittedCount >= r.Count {
			return false
		}
		return true
	}

	// Candidate generator yields local-date occurrences at base's wall clock time.
	iter := newRecurrenceIterator(r, base, loc, allDay, maxSteps)
	for i := 0; i < maxOccurrences; i++ {
		cand, ok := iter.Next()
		if !ok {
			break
		}
		if exceedsUntil(cand) {
			break
		}
		key := cand.Format("20060102")
		isBase := compareLocalDate(cand, base) == 0
		if !isBase {
			if _, excluded := exSet[key]; excluded {
				continue
			}
		}
		emitted++
		if !withinBounds(cand, emitted-1) {
			break
		}

		if matched {
			// We matched the current occurrence and needed the very next valid occurrence.
			c := cand
			nextStart = &c
			break
		}

		cmp := compareLocalDate(cand, target)
		if cmp == 0 {
			if !allDay && !cand.Equal(target) {
				return OccurrenceMatch{}, fmt.Errorf("occurrence %s does not match the scheduled instant %s", target.Format(time.RFC3339Nano), cand.Format(time.RFC3339Nano))
			}
			matched = true
			isCurrent = isBase
			if !isCurrent {
				break
			}
			// If isCurrent, continue one more step to find next valid series occurrence.
			continue
		}
		if cmp > 0 {
			break
		}
	}

	if !matched {
		return OccurrenceMatch{}, fmt.Errorf("occurrence %s does not match repeat rule %q starting from %s", target.Format(time.RFC3339), r.Raw, base.Format(time.RFC3339))
	}
	if isCurrent && nextStart == nil {
		return OccurrenceMatch{}, fmt.Errorf("occurrence %s is the final occurrence of this recurring task; no subsequent occurrence exists to advance the series", target.Format(time.RFC3339))
	}

	return OccurrenceMatch{
		OccurrenceStart: target,
		ExDateKey:       targetKey,
		IsCurrentSeries: isCurrent,
		NextSeriesStart: nextStart,
	}, nil
}

func sameOccurrenceTime(base, target time.Time, allDay bool) bool {
	if allDay {
		return true
	}
	return base.Hour() == target.Hour() &&
		base.Minute() == target.Minute() &&
		base.Second() == target.Second() &&
		base.Nanosecond() == target.Nanosecond()
}

func compareLocalDate(a, b time.Time) int {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	if ay != by {
		if ay < by {
			return -1
		}
		return 1
	}
	if am != bm {
		if am < bm {
			return -1
		}
		return 1
	}
	if ad != bd {
		if ad < bd {
			return -1
		}
		return 1
	}
	return 0
}

type recurrenceIterator struct {
	rule       RecurrenceRule
	base       time.Time
	loc        *time.Location
	allDay     bool
	step       int
	maxSteps   int
	queue      []time.Time
	emittedOne bool
}

func newRecurrenceIterator(rule RecurrenceRule, base time.Time, loc *time.Location, allDay bool, maxSteps int) *recurrenceIterator {
	return &recurrenceIterator{
		rule:     rule,
		base:     base,
		loc:      loc,
		allDay:   allDay,
		maxSteps: maxSteps,
	}
}

func (it *recurrenceIterator) Next() (time.Time, bool) {
	if !it.emittedOne {
		it.emittedOne = true
		return it.base, true
	}
	for len(it.queue) == 0 {
		if it.step >= it.maxSteps {
			return time.Time{}, false
		}
		candidates := it.generatePeriod(it.step)
		it.step++
		for _, c := range candidates {
			if compareLocalDate(c, it.base) > 0 {
				it.queue = append(it.queue, c)
			}
		}
	}
	next := it.queue[0]
	it.queue = it.queue[1:]
	return next, true
}

// makeTime builds a local occurrence timestamp preserving base's wall clock
// (including sub-second precision). On a DST spring-forward gap where the wall
// clock time does not exist on that date, Go shifts time.Date into another hour;
// for timed tasks we reject that non-existent wall time (returning ok=false) so
// advancing the series head never silently rewrites the series wall clock.
func (it *recurrenceIterator) makeTime(year int, month time.Month, day int) (time.Time, bool) {
	cand := time.Date(year, month, day, it.base.Hour(), it.base.Minute(), it.base.Second(), it.base.Nanosecond(), it.loc)
	if !it.allDay {
		if cand.Year() != year || cand.Month() != month || cand.Day() != day ||
			cand.Hour() != it.base.Hour() || cand.Minute() != it.base.Minute() || cand.Second() != it.base.Second() {
			return time.Time{}, false
		}
	}
	return cand, true
}

func (it *recurrenceIterator) generatePeriod(step int) []time.Time {
	switch it.rule.Freq {
	case "DAILY":
		if step == 0 {
			return nil
		}
		d := it.base.AddDate(0, 0, step*it.rule.Interval)
		if t, ok := it.makeTime(d.Year(), d.Month(), d.Day()); ok {
			return []time.Time{t}
		}
		return nil

	case "WEEKLY":
		weekdays := it.rule.ByDay
		if len(weekdays) == 0 {
			weekdays = []WeekdayRule{{Weekday: it.base.Weekday()}}
		}
		weekStartDate := startOfWeek(it.base, it.rule.WeekStart).AddDate(0, 0, step*7*it.rule.Interval)
		out := make([]time.Time, 0, len(weekdays))
		seen := make(map[int]struct{}, len(weekdays))
		for _, wd := range weekdays {
			offset := (int(wd.Weekday) - int(it.rule.WeekStart) + 7) % 7
			if _, ok := seen[offset]; ok {
				continue
			}
			seen[offset] = struct{}{}
			d := weekStartDate.AddDate(0, 0, offset)
			if t, ok := it.makeTime(d.Year(), d.Month(), d.Day()); ok {
				out = append(out, t)
			}
		}
		sortTimes(out)
		return out

	case "MONTHLY":
		targetMonthStart := time.Date(it.base.Year(), it.base.Month(), 1, 0, 0, 0, 0, it.loc).AddDate(0, step*it.rule.Interval, 0)
		if len(it.rule.ByMonth) > 0 && !containsInt(it.rule.ByMonth, int(targetMonthStart.Month())) {
			return nil
		}
		return it.expandMonth(targetMonthStart.Year(), targetMonthStart.Month())

	case "YEARLY":
		year := it.base.Year() + step*it.rule.Interval
		months := it.rule.ByMonth
		if len(months) == 0 {
			months = []int{int(it.base.Month())}
		}
		sortedMonths := append([]int(nil), months...)
		sort.Ints(sortedMonths)
		var out []time.Time
		seenMonth := make(map[int]struct{}, len(sortedMonths))
		for _, m := range sortedMonths {
			if _, ok := seenMonth[m]; ok {
				continue
			}
			seenMonth[m] = struct{}{}
			out = append(out, it.expandMonth(year, time.Month(m))...)
		}
		sortTimes(out)
		return out
	}
	return nil
}

func (it *recurrenceIterator) expandMonth(year int, month time.Month) []time.Time {
	daysInMonth := daysIn(year, month)
	var days []int
	switch {
	case len(it.rule.ByDay) > 0:
		seen := make(map[int]struct{})
		for _, wd := range it.rule.ByDay {
			matched := matchingWeekdaysInMonth(year, month, daysInMonth, wd.Weekday, it.loc)
			if wd.Ordinal == 0 {
				for _, day := range matched {
					if _, ok := seen[day]; !ok {
						seen[day] = struct{}{}
						days = append(days, day)
					}
				}
			} else if wd.Ordinal > 0 && wd.Ordinal <= len(matched) {
				day := matched[wd.Ordinal-1]
				if _, ok := seen[day]; !ok {
					seen[day] = struct{}{}
					days = append(days, day)
				}
			} else if wd.Ordinal < 0 && -wd.Ordinal <= len(matched) {
				day := matched[len(matched)+wd.Ordinal]
				if _, ok := seen[day]; !ok {
					seen[day] = struct{}{}
					days = append(days, day)
				}
			}
		}
	case len(it.rule.ByMonthDay) > 0:
		seen := make(map[int]struct{})
		for _, md := range it.rule.ByMonthDay {
			day := md
			if md < 0 {
				day = daysInMonth + 1 + md
			}
			if day >= 1 && day <= daysInMonth {
				if _, ok := seen[day]; !ok {
					seen[day] = struct{}{}
					days = append(days, day)
				}
			}
		}
	default:
		day := it.base.Day()
		if day <= daysInMonth {
			days = append(days, day)
		}
	}
	sort.Ints(days)
	out := make([]time.Time, 0, len(days))
	for _, day := range days {
		if t, ok := it.makeTime(year, month, day); ok {
			out = append(out, t)
		}
	}
	return out
}

func containsInt(values []int, target int) bool {
	for _, v := range values {
		if v == target {
			return true
		}
	}
	return false
}

func startOfWeek(t time.Time, wkst time.Weekday) time.Time {
	offset := (int(t.Weekday()) - int(wkst) + 7) % 7
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).AddDate(0, 0, -offset)
}

func daysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func matchingWeekdaysInMonth(year int, month time.Month, daysInMonth int, target time.Weekday, loc *time.Location) []int {
	var out []int
	for d := 1; d <= daysInMonth; d++ {
		if time.Date(year, month, d, 0, 0, 0, 0, loc).Weekday() == target {
			out = append(out, d)
		}
	}
	return out
}

func sortTimes(times []time.Time) {
	sort.Slice(times, func(i, j int) bool {
		return times[i].Before(times[j])
	})
}

func parseByDay(val string) ([]WeekdayRule, error) {
	parts := strings.Split(val, ",")
	out := make([]WeekdayRule, 0, len(parts))
	for _, p := range parts {
		p = strings.ToUpper(strings.TrimSpace(p))
		if len(p) < 2 {
			return nil, fmt.Errorf("invalid BYDAY entry %q", p)
		}
		code := p[len(p)-2:]
		wd, ok := weekdayMap[code]
		if !ok {
			return nil, fmt.Errorf("invalid BYDAY weekday %q", p)
		}
		ordinal := 0
		if len(p) > 2 {
			n, err := strconv.Atoi(p[:len(p)-2])
			if err != nil || n == 0 || n < -5 || n > 5 {
				return nil, fmt.Errorf("invalid BYDAY ordinal %q", p)
			}
			ordinal = n
		}
		out = append(out, WeekdayRule{Weekday: wd, Ordinal: ordinal})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty BYDAY value")
	}
	return out, nil
}

func parseIntList(val string, min, max int, allowZero bool) ([]int, error) {
	parts := strings.Split(val, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		n, err := strconv.Atoi(p)
		if err != nil || n < min || n > max || (!allowZero && n == 0) {
			return nil, fmt.Errorf("value %q out of range", p)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty integer list")
	}
	return out, nil
}

type parsedUntil struct {
	instant  time.Time
	dateOnly bool
	year     int
	month    time.Month
	day      int
}

func parseRRuleUntil(val string) (parsedUntil, error) {
	v := strings.TrimSpace(val)
	if len(v) == 8 {
		t, err := time.Parse("20060102", v)
		if err != nil {
			return parsedUntil{}, err
		}
		return parsedUntil{
			dateOnly: true,
			year:     t.Year(),
			month:    t.Month(),
			day:      t.Day(),
		}, nil
	}
	for _, layout := range []string{"20060102T150405Z", "20060102T150405", time.RFC3339} {
		if t, err := time.Parse(layout, v); err == nil {
			return parsedUntil{instant: t.UTC()}, nil
		}
	}
	return parsedUntil{}, fmt.Errorf("unrecognized UNTIL format")
}
