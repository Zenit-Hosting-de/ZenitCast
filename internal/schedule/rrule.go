package schedule

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/teambition/rrule-go"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// ErrInvalidRule is returned for an RRULE that cannot be parsed or has no
// occurrence.
var ErrInvalidRule = errors.New("schedule: invalid recurrence rule")

// ErrRuleTooDense is returned (together with ErrInvalidRule) for a rule that
// can yield more than MaxOccurrencesPerDay occurrences on one day.
var ErrRuleTooDense = errors.New("schedule: recurrence rule yields too many occurrences per day")

// BuildRecurrence normalises a user supplied RRULE ("FREQ=WEEKLY;BYDAY=MO",
// optionally prefixed with "RRULE:") into the stored form of
// domain.Recurrence.RRule: a DTSTART line in the given location followed by
// the RRULE line, e.g.
//
//	DTSTART;TZID=Europe/Berlin:20261207T183000
//	RRULE:FREQ=WEEKLY;BYDAY=MO
//
// COUNT and UNTIL inside the rule are moved to MaxCount/Until unless those
// are given explicitly (explicit values win). Occurrences keep their wall
// clock time across DST changes because they are computed in loc.
func BuildRecurrence(rule string, start time.Time, loc *time.Location, until *time.Time, maxCount *int) (domain.Recurrence, error) {
	if loc == nil {
		loc = time.UTC
	}
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return domain.Recurrence{}, fmt.Errorf("%w: empty", ErrInvalidRule)
	}
	if strings.Contains(rule, "\n") || strings.Contains(strings.ToUpper(rule), "DTSTART") {
		return domain.Recurrence{}, fmt.Errorf("%w: DTSTART is derived from the planned time and must not be given", ErrInvalidRule)
	}
	opt, err := rrule.StrToROptionInLocation(strings.TrimPrefix(rule, "RRULE:"), loc)
	if err != nil {
		return domain.Recurrence{}, fmt.Errorf("%w: %v", ErrInvalidRule, err)
	}
	if maxCount == nil && opt.Count > 0 {
		c := opt.Count
		maxCount = &c
	}
	if until == nil && !opt.Until.IsZero() {
		u := opt.Until
		until = &u
	}
	if n := maxPerDay(opt); n > MaxOccurrencesPerDay {
		return domain.Recurrence{}, fmt.Errorf("%w: %w: up to %d, at most %d are allowed", ErrInvalidRule, ErrRuleTooDense, n, MaxOccurrencesPerDay)
	}
	if maxCount != nil && *maxCount <= 0 {
		return domain.Recurrence{}, fmt.Errorf("%w: maxCount must be positive", ErrInvalidRule)
	}
	if until != nil && until.Before(start) {
		return domain.Recurrence{}, fmt.Errorf("%w: until lies before the first occurrence", ErrInvalidRule)
	}
	opt.Count, opt.Until = 0, time.Time{}
	opt.Dtstart = start.In(loc).Truncate(time.Second)
	rec := domain.Recurrence{RRule: opt.String(), Timezone: loc.String(), Until: until, MaxCount: maxCount}
	if _, err := ParseRecurrence(rec); err != nil {
		return domain.Recurrence{}, err
	}
	return rec, nil
}

// MaxOccurrencesPerDay bounds how dense a recurrence may be (hourly at most).
// It is a fixed safety limit, not a setting: every occurrence becomes a
// schedule entry and a publish, materialised Horizon ahead, so a
// FREQ=SECONDLY or MINUTELY rule would create millions of rows in one
// transaction and flood the platform account (rate limits, spam flags).
const MaxOccurrencesPerDay = 24

// maxPerDay is an upper bound on the occurrences opt can yield on one day:
// the hours of a day it can hit times the minutes per hour times the seconds
// per minute (BY* lists filter a finer FREQ, which only lowers the count).
func maxPerDay(opt *rrule.ROption) int {
	distinct := func(v []int) int {
		m := map[int]bool{}
		for _, x := range v {
			m[x] = true
		}
		return len(m)
	}
	per := func(n int) int { // steps of INTERVAL that fit into n units
		i := max(opt.Interval, 1)
		if i >= n {
			return 1
		}
		return (n + i - 1) / i
	}
	h, m, s := distinct(opt.Byhour), distinct(opt.Byminute), distinct(opt.Bysecond)
	switch opt.Freq {
	case rrule.SECONDLY:
		return per(86400)
	case rrule.MINUTELY:
		return per(1440) * max(s, 1)
	case rrule.HOURLY:
		if h == 0 {
			h = per(24)
		}
	}
	return max(h, 1) * max(m, 1) * max(s, 1)
}

// ParseRecurrence turns a stored recurrence into an rrule with its Until
// applied. Occurrences are returned in the recurrence's timezone. MaxCount is
// not applied here: rrule-go counts the wall-clock occurrences, and a
// nonexistent local time (spring DST gap) is normalised onto a real one that
// may also occur on its own. Occurrences and nextOccurrence therefore count
// distinct instants themselves.
func ParseRecurrence(rec domain.Recurrence) (*rrule.RRule, error) {
	loc := time.UTC
	if rec.Timezone != "" {
		l, err := time.LoadLocation(rec.Timezone)
		if err != nil {
			return nil, fmt.Errorf("%w: timezone %q: %v", ErrInvalidRule, rec.Timezone, err)
		}
		loc = l
	}
	opt, err := rrule.StrToROptionInLocation(rec.RRule, loc)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRule, err)
	}
	if opt.Dtstart.IsZero() {
		return nil, fmt.Errorf("%w: missing DTSTART", ErrInvalidRule)
	}
	opt.Dtstart = opt.Dtstart.In(loc)
	opt.Count = 0
	if rec.Until != nil {
		opt.Until = rec.Until.In(loc)
	}
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRule, err)
	}
	return r, nil
}

// walk calls fn for each distinct occurrence instant of rec in generation
// order, honouring MaxCount on distinct instants, until fn returns false.
func walk(rec domain.Recurrence, fn func(t time.Time) bool) error {
	r, err := ParseRecurrence(rec)
	if err != nil {
		return err
	}
	next := r.Iterator()
	seen := map[int64]bool{}
	n := 0
	for {
		t, ok := next()
		if !ok {
			return nil
		}
		k := t.Unix()
		if seen[k] {
			continue
		}
		pruneSeen(seen, k)
		seen[k] = true
		n++
		if rec.MaxCount != nil && n > *rec.MaxCount {
			return nil
		}
		if !fn(t) {
			return nil
		}
	}
}

// pruneSeen bounds memory of walk's deduplication map on long hourly
// recurrences while keeping a full day of timestamps for DST gap shifts.
func pruneSeen(seen map[int64]bool, currentUnix int64) {
	if len(seen) <= 1024 {
		return
	}
	cutoff := currentUnix - 86400
	for ts := range seen {
		if ts < cutoff {
			delete(seen, ts)
		}
	}
}

// Occurrences returns the distinct occurrences of rec in [from, to] (both
// inclusive), in UTC.
func Occurrences(rec domain.Recurrence, from, to time.Time) ([]time.Time, error) {
	var out []time.Time
	stopAfter := to.Add(3 * time.Hour)
	err := walk(rec, func(t time.Time) bool {
		if t.After(stopAfter) {
			return false
		}
		if !t.Before(from) && !t.After(to) {
			out = append(out, t.UTC())
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	sortTimes(out)
	return out, nil
}

// nextOccurrence returns the first occurrence strictly after t, or false.
func nextOccurrence(rec domain.Recurrence, t time.Time) (time.Time, bool, error) {
	var best time.Time
	var stopAfter time.Time
	err := walk(rec, func(x time.Time) bool {
		if x.After(t) && (best.IsZero() || x.Before(best)) {
			best = x
			stopAfter = best.Add(3 * time.Hour)
		}
		if !best.IsZero() && x.After(stopAfter) {
			return false
		}
		return true
	})
	if err != nil {
		return time.Time{}, false, err
	}
	return best, !best.IsZero(), nil
}
