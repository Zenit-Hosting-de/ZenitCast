package web

import "testing"

func TestSlotLocalTimeMustBeHHMM(t *testing.T) {
	e := newEnv(t)
	for _, lt := range []string{"9:00", "+9:05", "09:5", "24:00"} {
		c, raw, _ := e.req("POST", "/api/slots", map[string]any{"platform": "hook", "weekday": 1, "localTime": lt}, true)
		if got, details := code(t, raw); c != 422 || got != "invalid" || len(details) != 1 || details[0].Path != "localTime" {
			t.Errorf("localTime %q: %d %s", lt, c, raw)
		}
	}
	c, raw, _ := e.req("POST", "/api/slots", map[string]any{"platform": "hook", "weekday": 1, "localTime": "09:00"}, true)
	if c != 201 {
		t.Fatalf("valid slot: %d %s", c, raw)
	}
}
