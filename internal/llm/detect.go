package llm

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultPause applies when a preset sets no defaultPauseMinutes.
const DefaultPause = 60 * time.Minute

// MaxPause caps every pause derived from a reset time.
const MaxPause = 7 * 24 * time.Hour

// Detector recognizes limit and auth errors of one preset.
type Detector struct {
	limit      []*regexp.Regexp
	auth       []*regexp.Regexp
	reset      *regexp.Regexp
	exitCodes  []int
	defaultDur time.Duration
	loc        *time.Location // zone for clock times without zone; nil = time.Local
}

// NewDetector compiles the preset's patterns.
func NewDetector(p Preset) (*Detector, error) {
	d := &Detector{exitCodes: p.LimitDetection.ExitCodes, defaultDur: DefaultPause}
	if p.LimitDetection.DefaultPauseMinutes > 0 {
		d.defaultDur = time.Duration(p.LimitDetection.DefaultPauseMinutes) * time.Minute
	}
	for _, s := range p.LimitDetection.Patterns {
		re, err := compilePattern(s)
		if err != nil {
			return nil, err
		}
		d.limit = append(d.limit, re)
	}
	for _, s := range p.AuthErrorPatterns {
		re, err := compilePattern(s)
		if err != nil {
			return nil, err
		}
		d.auth = append(d.auth, re)
	}
	if p.LimitDetection.ResetTimePattern != "" {
		re, err := regexp.Compile(p.LimitDetection.ResetTimePattern)
		if err != nil {
			return nil, err
		}
		d.reset = re
	}
	return d, nil
}

// IsLimit reports whether exitCode or any text indicates a usage limit.
func (d *Detector) IsLimit(exitCode int, texts ...string) bool {
	for _, c := range d.exitCodes {
		if c == exitCode && exitCode != 0 {
			return true
		}
	}
	return matchAny(d.limit, texts)
}

// IsAuth reports whether any text indicates a missing/invalid login.
func (d *Detector) IsAuth(texts ...string) bool { return matchAny(d.auth, texts) }

// PausedUntil returns the reset time found in texts (if in the future) or
// now + defaultPauseMinutes. The preset's resetTimePattern (epoch or RFC 3339)
// is tried first, then clock times as printed by Claude Code ("resets 3:45pm",
// "resets 3pm (Europe/Berlin)", "resets Oct 9, 3pm"). A clock time without
// zone is read in the worker's local zone (TZ). Pauses are capped at MaxPause.
func (d *Detector) PausedUntil(now time.Time, texts ...string) time.Time {
	if d.reset != nil {
		for _, t := range texts {
			m := d.reset.FindStringSubmatch(t)
			if len(m) < 2 {
				continue
			}
			if ts, ok := parseResetTime(m[1]); ok && ts.After(now) {
				return capPause(now, ts)
			}
		}
	}
	loc := d.loc
	if loc == nil {
		loc = time.Local
	}
	for _, t := range texts {
		if ts, ok := parseClockReset(t, now, loc); ok && ts.After(now) {
			return capPause(now, ts)
		}
	}
	return now.Add(d.defaultDur)
}

func capPause(now, ts time.Time) time.Time {
	if limit := now.Add(MaxPause); ts.After(limit) {
		return limit
	}
	return ts
}

// clockResetRe matches "resets [at] [Weekday[,]] [Mon D[, YYYY][,] [at]] H[:MM][am|pm] [(Zone/Name)]".
// A bare hour without minutes needs am/pm so that numbers like epochs never match.
var clockResetRe = regexp.MustCompile(`(?i)\bresets?\s+(?:at\s+)?` +
	`(?:(mon(?:day)?|tue(?:s(?:day)?)?|wed(?:nesday)?|thu(?:r(?:s(?:day)?)?)?|fri(?:day)?|sat(?:urday)?|sun(?:day)?)\.?,?\s+(?:at\s+)?)?` +
	`(?:([a-z]{3,9})\.?\s+(\d{1,2})(?:st|nd|rd|th)?,?\s+(?:(\d{4}),?\s+)?(?:at\s+)?)?` +
	`(\d{1,2})(?::(\d{2}))?\s*(?:([ap])\.?m\.?)?\b` +
	`(?:\s*\(([A-Za-z][A-Za-z0-9_+\-]*(?:/[A-Za-z0-9_+\-]+)*)\))?`)

var weekdayByPrefix = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

var monthByPrefix = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

// parseClockReset finds a clock-time reset in text and returns its next
// occurrence after now (in the named zone, else loc).
func parseClockReset(text string, now time.Time, loc *time.Location) (time.Time, bool) {
	for _, m := range clockResetRe.FindAllStringSubmatch(text, -1) {
		weekdayName, monthName, dayS, yearS, hourS, minS, ampm, zone := m[1], m[2], m[3], m[4], m[5], m[6], m[7], m[8]
		if minS == "" && ampm == "" {
			continue
		}
		hour, _ := strconv.Atoi(hourS)
		minute := 0
		if minS != "" {
			minute, _ = strconv.Atoi(minS)
		}
		if minute > 59 {
			continue
		}
		if ampm != "" {
			if hour < 1 || hour > 12 {
				continue
			}
			hour %= 12
			if strings.EqualFold(ampm, "p") {
				hour += 12
			}
		} else if hour > 23 {
			continue
		}
		zl := loc
		if zone != "" {
			if l, err := time.LoadLocation(zone); err == nil {
				zl = l
			}
		}
		local := now.In(zl)
		if monthName != "" {
			if len(monthName) < 3 {
				continue
			}
			month, ok := monthByPrefix[strings.ToLower(monthName[:3])]
			if !ok {
				continue
			}
			day, _ := strconv.Atoi(dayS)
			year := local.Year()
			if yearS != "" {
				year, _ = strconv.Atoi(yearS)
			}
			ts := time.Date(year, month, day, hour, minute, 0, 0, zl)
			if ts.Day() != day {
				continue // invalid date such as Feb 30
			}
			if !ts.After(now) {
				if yearS != "" {
					continue
				}
				ts = time.Date(year+1, month, day, hour, minute, 0, 0, zl)
			}
			return ts, true
		}
		if weekdayName != "" {
			wd, ok := weekdayByPrefix[strings.ToLower(weekdayName[:3])]
			if !ok {
				continue
			}
			delta := (int(wd) - int(local.Weekday()) + 7) % 7
			ts := time.Date(local.Year(), local.Month(), local.Day()+delta, hour, minute, 0, 0, zl)
			if !ts.After(now) {
				ts = time.Date(local.Year(), local.Month(), local.Day()+delta+7, hour, minute, 0, 0, zl)
			}
			return ts, true
		}
		ts := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, zl)
		if !ts.After(now) {
			ts = time.Date(local.Year(), local.Month(), local.Day()+1, hour, minute, 0, 0, zl)
		}
		return ts, true
	}
	return time.Time{}, false
}

func parseResetTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n > 1e12 {
			return time.UnixMilli(n), true
		}
		return time.Unix(n, 0), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func matchAny(res []*regexp.Regexp, texts []string) bool {
	for _, t := range texts {
		if t == "" {
			continue
		}
		for _, re := range res {
			if re.MatchString(t) {
				return true
			}
		}
	}
	return false
}
