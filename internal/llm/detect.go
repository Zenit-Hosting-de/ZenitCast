package llm

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultPause applies when a preset sets no defaultPauseMinutes.
const DefaultPause = 60 * time.Minute

// Detector recognizes limit and auth errors of one preset.
type Detector struct {
	limit      []*regexp.Regexp
	auth       []*regexp.Regexp
	reset      *regexp.Regexp
	exitCodes  []int
	defaultDur time.Duration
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
// now + defaultPauseMinutes.
func (d *Detector) PausedUntil(now time.Time, texts ...string) time.Time {
	if d.reset != nil {
		for _, t := range texts {
			m := d.reset.FindStringSubmatch(t)
			if len(m) < 2 {
				continue
			}
			if ts, ok := parseResetTime(m[1]); ok && ts.After(now) {
				return ts
			}
		}
	}
	return now.Add(d.defaultDur)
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
