package llm

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("tzdata for %s missing: %v", name, err)
	}
	return l
}

func TestPausedUntilClockTimes(t *testing.T) {
	berlin := mustLoc(t, "Europe/Berlin")
	ny := mustLoc(t, "America/New_York")
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.LimitDetection.ResetTimePattern = `\|(\d{10,13})`
	p.LimitDetection.DefaultPauseMinutes = 60
	d, err := NewDetector(p)
	if err != nil {
		t.Fatal(err)
	}
	d.loc = berlin

	at := func(l *time.Location, y int, mo time.Month, day, h, mi int) time.Time {
		return time.Date(y, mo, day, h, mi, 0, 0, l)
	}
	now := at(berlin, 2026, time.December, 7, 10, 0)
	cases := []struct {
		name string
		now  time.Time
		text string
		want time.Time
	}{
		{"minutes pm", now, "You've hit your session limit · resets 3:45pm", at(berlin, 2026, 12, 7, 15, 45)},
		{"hour only", now, "5-hour limit reached ∙ resets 3pm", at(berlin, 2026, 12, 7, 15, 0)},
		{"am", now, "limit reached · resets 11am", at(berlin, 2026, 12, 7, 11, 0)},
		{"12am is midnight", now, "resets 12am", at(berlin, 2026, 12, 8, 0, 0)},
		{"12pm is noon", now, "resets 12pm", at(berlin, 2026, 12, 7, 12, 0)},
		{"24h", now, "limit will reset at 18:30", at(berlin, 2026, 12, 7, 18, 30)},
		{"past time today is tomorrow", now, "resets 9:15am", at(berlin, 2026, 12, 8, 9, 15)},
		{"same minute is tomorrow", now, "resets 10am", at(berlin, 2026, 12, 8, 10, 0)},
		{"zone given", now, "Session limit reached ∙ resets 2am (America/New_York)", at(ny, 2026, 12, 7, 2, 0).AddDate(0, 0, 1)},
		{"zone given today", now, "resets 3pm (America/New_York)", at(ny, 2026, 12, 7, 15, 0)},
		{"unknown zone uses local", now, "resets 3pm (Mars/Base)", at(berlin, 2026, 12, 7, 15, 0)},
		{"date", now, "Weekly limit reached · resets Dec 9, 3pm", at(berlin, 2026, 12, 9, 15, 0)},
		{"date with at and zone", now, "resets Dec 9 at 3:30pm (Europe/Berlin)", at(berlin, 2026, 12, 9, 15, 30)},
		{"weekday past same day rolls to next week", now, "You\u2019ve hit your weekly limit · resets Mon 12:00am", at(berlin, 2026, 12, 14, 0, 0)},
		{"weekday future same day", now, "resets Mon 3pm", at(berlin, 2026, 12, 7, 15, 0)},
		{"weekday later this week", now, "Weekly limit reached · resets Wed 9am", at(berlin, 2026, 12, 9, 9, 0)},
		{"full weekday name", now, "resets Sunday, 6pm", at(berlin, 2026, 12, 13, 18, 0)},
		{"weekday with explicit date", now, "resets Mon, Dec 14, 3pm", now.Add(MaxPause)},
		{"date long beyond cap", now, "resets Dec 31, 3pm", now.Add(MaxPause)},
		{"date past rolls to next year, capped", now, "resets Oct 9, 3pm", now.Add(MaxPause)},
		{"explicit past year skipped for later match", now, "resets Jan 1, 2020, 9am; resets Dec 9, 3pm", at(berlin, 2026, 12, 9, 15, 0)},
		{"explicit past year falls back to default", now, "resets Jan 1, 2020, 9am", now.Add(time.Hour)},
		{"date across new year", at(berlin, 2026, 12, 30, 20, 0), "resets Jan 2, 8am", at(berlin, 2027, 1, 2, 8, 0)},
		{"epoch still wins", now, "usage limit reached|" + itoa(now.Add(2*time.Hour).Unix()) + " resets 3pm", now.Add(2 * time.Hour)},
		{"epoch capped", now, "usage limit reached|" + itoa(now.Add(30*24*time.Hour).Unix()), now.Add(MaxPause)},
		{"unparsable", now, "You've hit your limit · resets soon", now.Add(time.Hour)},
		{"bare number is no clock time", now, "resets 3 times", now.Add(time.Hour)},
		{"invalid hour", now, "resets 13pm", now.Add(time.Hour)},
		{"invalid date", now, "resets Feb 30, 3pm", now.Add(time.Hour)},
		// DST spring forward in Berlin: 2026-03-29 02:00 CET -> 03:00 CEST.
		{"dst spring same day", at(berlin, 2026, 3, 29, 1, 0), "resets 3:45pm", time.Date(2026, 3, 29, 13, 45, 0, 0, time.UTC)},
		{"dst spring next day", at(berlin, 2026, 3, 28, 20, 0), "resets 9am", time.Date(2026, 3, 29, 7, 0, 0, 0, time.UTC)},
		// DST fall back in Berlin: 2026-10-25 03:00 CEST -> 02:00 CET.
		{"dst fall next day", at(berlin, 2026, 10, 24, 22, 0), "resets 8am", time.Date(2026, 10, 25, 7, 0, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := d.PausedUntil(c.now, c.text)
			if !got.Equal(c.want) {
				t.Fatalf("%q: got %v, want %v", c.text, got.In(berlin), c.want.In(berlin))
			}
		})
	}
}

func TestPausedUntilUsesLocalZoneByDefault(t *testing.T) {
	d, err := NewDetector(fakePreset(ParserPlainText, PromptViaStdin))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	got := d.PausedUntil(now, "resets 3:45pm")
	l := got.In(time.Local)
	if l.Hour() != 15 || l.Minute() != 45 || !got.After(now) || got.After(now.Add(25*time.Hour)) {
		t.Fatalf("got %v (local %v)", got, l)
	}
}

func TestClaudeJSONErrorEnvelopes(t *testing.T) {
	p, _ := NewParser(ParserClaudeJSON, ParserOptions{})
	cases := []struct {
		name, in string
		want     []string
	}{
		{"error_during_execution with errors", `{"type":"result","subtype":"error_during_execution","is_error":true,"duration_ms":12,"num_turns":0,"session_id":"s","total_cost_usd":0,"errors":["You've hit your session limit · resets 3:45pm"]}`,
			[]string{"session limit", "resets 3:45pm", "error_during_execution"}},
		{"error_max_turns without result", `{"type":"result","subtype":"error_max_turns","is_error":false,"num_turns":2,"errors":[]}`,
			[]string{"error_max_turns"}},
		{"several errors", `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["Invalid API key · Please run /login","second"]}`,
			[]string{"Invalid API key · Please run /login; second"}},
		{"is_error with result text", `{"type":"result","subtype":"success","is_error":true,"result":"Claude AI usage limit reached|1700000000","errors":null}`,
			[]string{"usage limit reached|1700000000"}},
		{"array envelope", `[{"type":"system","subtype":"init"},{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["OAuth token has expired"]}]`,
			[]string{"OAuth token has expired"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, err := p.Parse([]byte(c.in))
			if err != nil || !out.IsError {
				t.Fatalf("%+v %v", out, err)
			}
			for _, w := range c.want {
				if !strings.Contains(out.ErrorText, w) {
					t.Fatalf("error text %q lacks %q", out.ErrorText, w)
				}
			}
		})
	}
}

func TestClaudeJSONErrorsReachDetector(t *testing.T) {
	berlin := mustLoc(t, "Europe/Berlin")
	reg, err := LoadPresets("")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := reg.Get("claude")
	d, err := NewDetector(c)
	if err != nil {
		t.Fatal(err)
	}
	d.loc = berlin
	p, _ := NewParser(ParserClaudeJSON, ParserOptions{})

	out, err := p.Parse([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["You've hit your session limit · resets 3:45pm"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !d.IsLimit(1, out.ErrorText) {
		t.Fatalf("limit not detected in %q", out.ErrorText)
	}
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, berlin)
	if got, want := d.PausedUntil(now, out.ErrorText), time.Date(2026, 12, 7, 15, 45, 0, 0, berlin); !got.Equal(want) {
		t.Fatalf("paused until %v, want %v", got, want)
	}

	out, err = p.Parse([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["OAuth token has expired. Please obtain a new token or refresh your existing token."]}`))
	if err != nil || !d.IsAuth(out.ErrorText) || d.IsLimit(1, out.ErrorText) {
		t.Fatalf("auth not detected: %+v %v", out, err)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
