package web

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestSlotValidationAndLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hookAcc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Hook"}
	otherAcc := &domain.PlatformAccount{Platform: "fakeoauth", DisplayName: "OAuth"}
	for _, a := range []*domain.PlatformAccount{hookAcc, otherAcc} {
		if err := e.st.CreatePlatformAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	valid := func(mod func(m map[string]any)) map[string]any {
		m := map[string]any{"platform": "hook", "weekday": 1, "localTime": "09:30", "timezone": "Europe/Berlin"}
		if mod != nil {
			mod(m)
		}
		return m
	}
	cases := []struct {
		name   string
		body   map[string]any
		status int
		path   string
	}{
		{"unknown platform", valid(func(m map[string]any) { m["platform"] = "myspace" }), 422, "platform"},
		{"missing platform", valid(func(m map[string]any) { delete(m, "platform") }), 422, "platform"},
		{"weekday 7", valid(func(m map[string]any) { m["weekday"] = 7 }), 422, "weekday"},
		{"weekday -1", valid(func(m map[string]any) { m["weekday"] = -1 }), 422, "weekday"},
		{"unknown time zone", valid(func(m map[string]any) { m["timezone"] = "Mars/Olympus" }), 422, "timezone"},
		{"account of other platform", valid(func(m map[string]any) { m["accountId"] = otherAcc.ID }), 422, "accountId"},
		{"unknown account", valid(func(m map[string]any) { m["accountId"] = "00000000-0000-0000-0000-000000000001" }), 422, "accountId"},
		{"minute 60", valid(func(m map[string]any) { m["localTime"] = "09:60" }), 422, "localTime"},
		{"trimmed values", valid(func(m map[string]any) { m["platform"] = " hook "; m["timezone"] = " UTC " }), 201, ""},
		{"no time zone", valid(func(m map[string]any) { delete(m, "timezone") }), 201, ""},
		{"with matching account", valid(func(m map[string]any) { m["accountId"] = hookAcc.ID; m["weekday"] = 0 }), 201, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, _ := e.req("POST", "/api/slots", tc.body, true)
			if c != tc.status {
				t.Fatalf("status %d %s", c, raw)
			}
			if tc.path != "" {
				if _, d := code(t, raw); len(d) != 1 || d[0].Path != tc.path {
					t.Fatalf("details %+v", d)
				}
			}
		})
	}

	c, raw, _ := e.req("POST", "/api/slots", valid(nil), true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var slot domain.TimeSlot
	if err := json.Unmarshal(raw, &slot); err != nil || !slot.Active || slot.Weekday != time.Monday {
		t.Fatalf("slot %s", raw)
	}
	path := "/api/slots/" + slot.ID.String()

	// A partial update keeps the other fields and is validated as a whole.
	if c, raw, _ := e.req("PATCH", path, map[string]any{"timezone": "Nowhere/Land"}, true); c != 422 {
		t.Fatalf("invalid update: %d %s", c, raw)
	}
	c, raw, _ = e.req("PATCH", path, map[string]any{"active": false, "localTime": "18:00"}, true)
	var upd domain.TimeSlot
	if c != 200 || json.Unmarshal(raw, &upd) != nil || upd.Active || upd.LocalTime != "18:00" || upd.Timezone != "Europe/Berlin" || upd.Platform != "hook" {
		t.Fatalf("update: %d %s", c, raw)
	}
	stored, err := e.st.GetTimeSlot(ctx, slot.ID)
	if err != nil || stored.Active || stored.LocalTime != "18:00" {
		t.Fatalf("stored slot: %+v %v", stored, err)
	}
	// Clearing the account with null.
	c, raw, _ = e.req("PATCH", path, map[string]any{"accountId": hookAcc.ID}, true)
	if c != 200 {
		t.Fatalf("set account: %d %s", c, raw)
	}
	c, raw, _ = e.req("PATCH", path, map[string]any{"accountId": nil}, true)
	if c != 200 || json.Unmarshal(raw, &upd) != nil || upd.AccountID != nil {
		t.Fatalf("clear account: %d %s", c, raw)
	}

	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"PATCH", "/api/slots/00000000-0000-0000-0000-000000000001", 404},
		{"PATCH", "/api/slots/kaputt", 404},
		{"DELETE", "/api/slots/kaputt", 404},
		{"DELETE", path, 204},
		{"DELETE", path, 404},
	} {
		if c, raw, _ := e.req(tc.method, tc.path, map[string]any{}, true); c != tc.status {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, c, raw)
		}
	}

	// Listing filters by platform; editors may read but not change slots.
	c, raw, _ = e.req("GET", "/api/slots?platform=fakeoauth", nil, false)
	if c != 200 || string(raw) == "" {
		t.Fatalf("list: %d %s", c, raw)
	}
	var list []domain.TimeSlot
	if err := json.Unmarshal(raw, &list); err != nil || len(list) != 0 {
		t.Fatalf("filtered list: %s", raw)
	}
	tok, csrf, _ := e.loginAs("eddi", domain.RoleEditor)
	if c, _, _ := e.reqAs(tok, csrf, "GET", "/api/slots", nil, false); c != 200 {
		t.Fatalf("editor list: %d", c)
	}
	if c, _, _ := e.reqAs(tok, csrf, "POST", "/api/slots", valid(nil), true); c != 403 {
		t.Fatalf("editor create: %d", c)
	}
}

func TestScheduleEndpointsValidation(t *testing.T) {
	e := newEnv(t)
	id := "/api/schedule/00000000-0000-0000-0000-000000000001"
	cases := []struct {
		method, path string
		body         any
		status       int
		detail       string
	}{
		{"GET", "/api/schedule?from=morgen", nil, 422, "from"},
		{"GET", "/api/schedule?to=2026-13-01T00:00:00Z", nil, 422, "to"},
		{"GET", "/api/schedule?draftId=x", nil, 422, "draftId"},
		{"GET", "/api/schedule?limit=-3", nil, 422, "limit"},
		{"GET", "/api/schedule?from=2026-01-01T00:00:00Z&to=2026-02-01T00:00:00%2B01:00&status=PENDING&status=", nil, 200, ""},
		{"PATCH", id, map[string]any{}, 422, "plannedAt"},
		{"PATCH", id, map[string]any{"plannedAt": "nächste Woche"}, 400, ""},
		// Without a scheduler the entry actions are unavailable.
		{"PATCH", id, map[string]any{"plannedAt": "2030-01-01T10:00:00Z"}, 503, ""},
		{"DELETE", id, nil, 503, ""},
		{"POST", id + "/retry", nil, 503, ""},
		{"GET", "/api/slots/next?platform=hook", nil, 503, ""},
	}
	for _, tc := range cases {
		c, raw, _ := e.req(tc.method, tc.path, tc.body, true)
		if c != tc.status {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, c, raw)
			continue
		}
		if tc.detail != "" {
			if _, d := code(t, raw); len(d) == 0 || d[0].Path != tc.detail {
				t.Errorf("%s %s: details %+v", tc.method, tc.path, d)
			}
		}
	}
	c, raw, _ := e.req("GET", "/api/schedule", nil, false)
	if c != 200 || (string(raw) != "[]\n" && string(raw) != "[]") {
		t.Fatalf("empty schedule: %d %q", c, raw)
	}
}
