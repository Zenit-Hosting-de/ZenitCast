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

// ParseRecurrence turns a stored recurrence into an rrule with its Until and
// MaxCount applied. Occurrences are returned in the recurrence's timezone.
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
	if rec.MaxCount != nil {
		opt.Count = *rec.MaxCount
	}
	if rec.Until != nil {
		opt.Until = rec.Until.In(loc)
	}
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRule, err)
	}
	return r, nil
}

// Occurrences returns the occurrences of rec in [from, to] (both inclusive).
func Occurrences(rec domain.Recurrence, from, to time.Time) ([]time.Time, error) {
	r, err := ParseRecurrence(rec)
	if err != nil {
		return nil, err
	}
	out := r.Between(from, to, true)
	for i := range out {
		out[i] = out[i].UTC()
	}
	return out, nil
}

// nextOccurrence returns the first occurrence strictly after t, or false.
func nextOccurrence(rec domain.Recurrence, t time.Time) (time.Time, bool, error) {
	r, err := ParseRecurrence(rec)
	if err != nil {
		return time.Time{}, false, err
	}
	n := r.After(t, false)
	return n, !n.IsZero(), nil
}
