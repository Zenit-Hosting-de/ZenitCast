package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func TestQueryHelpers(t *testing.T) {
	req := func(q string) *http.Request { return httptest.NewRequest("GET", "/x?"+q, nil) }

	intCases := []struct {
		q       string
		want    int
		wantErr bool
	}{
		{"", 50, false},
		{"limit=0", 0, false},
		{"limit=7", 7, false},
		{"limit=501", 500, false}, // capped, not rejected
		{"limit=-1", 0, true},
		{"limit=1.5", 0, true},
		{"limit=abc", 0, true},
		{"limit=99999999999999999999", 0, true},
	}
	for _, tc := range intCases {
		got, err := queryInt(req(tc.q), "limit", 50, 500)
		if (err != nil) != tc.wantErr || (!tc.wantErr && got != tc.want) {
			t.Errorf("queryInt(%q) = %d, %v", tc.q, got, err)
		}
		if err != nil {
			var ae *apiError
			if !errors.As(err, &ae) || ae.status != 422 || ae.details[0].Path != "limit" {
				t.Errorf("queryInt(%q): error %v is not a 422 on limit", tc.q, err)
			}
		}
	}
	if n, err := queryInt(req("limit=100000"), "limit", 1, 0); err != nil || n != 100000 {
		t.Errorf("max 0 must not cap: %d %v", n, err)
	}

	timeCases := []struct {
		q       string
		want    time.Time
		wantNil bool
		wantErr bool
	}{
		{"", time.Time{}, true, false},
		{"before=2026-12-07T10:00:00Z", time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC), false, false},
		// Offsets are converted to UTC.
		{"before=2026-12-07T11:00:00%2B01:00", time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC), false, false},
		{"before=2026-12-07T10:00:00.123456789Z", time.Date(2026, 12, 7, 10, 0, 0, 123456789, time.UTC), false, false},
		{"before=2026-12-07", time.Time{}, false, true},
		{"before=2026-12-07T10:00:00", time.Time{}, false, true}, // no zone
		{"before=1733565600", time.Time{}, false, true},
	}
	for _, tc := range timeCases {
		got, err := queryTime(req(tc.q), "before")
		switch {
		case tc.wantErr:
			if err == nil {
				t.Errorf("queryTime(%q): want error, got %v", tc.q, got)
			}
		case tc.wantNil:
			if err != nil || got != nil {
				t.Errorf("queryTime(%q) = %v, %v", tc.q, got, err)
			}
		default:
			if err != nil || got == nil || !got.Equal(tc.want) || got.Location() != time.UTC {
				t.Errorf("queryTime(%q) = %v, %v; want %v UTC", tc.q, got, err, tc.want)
			}
		}
	}

	if id, err := queryUUID(req("id=not-a-uuid"), "id"); err == nil {
		t.Errorf("queryUUID accepted %v", id)
	}
	if id, err := queryUUID(req(""), "id"); err != nil || id != nil {
		t.Errorf("queryUUID empty: %v %v", id, err)
	}
	if itoa(-42) != "-42" {
		t.Error("itoa")
	}
}

func TestTrimPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"source: invalid config: url is missing": "url is missing",
		"no prefix":                              "no prefix",
		"trailing: ":                             "trailing: ",
		"":                                       "",
	} {
		if got := trimPrefix(in); got != want {
			t.Errorf("trimPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFailMapping(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logs, nil))}
	cases := []struct {
		name   string
		err    error
		status int
		code   string
		detail string
	}{
		{"not found", fmt.Errorf("get: %w", store.ErrNotFound), 404, "not_found", ""},
		{"conflict", store.ErrConflict, 409, "conflict", ""},
		{"version conflict", fmt.Errorf("%w: v2", store.ErrVersionConflict), 409, "version_conflict", ""},
		{"invalid transition", &review.TransitionError{Action: review.ActionSelect}, 409, "invalid_transition", ""},
		{"comment required", review.ErrCommentRequired, 422, "invalid", "comment"},
		{"not approved", review.ErrNotApproved, 409, "not_approved", ""},
		{"not schedulable", schedule.ErrNotSchedulable, 409, "not_approved", ""},
		{"past time", schedule.ErrPastTime, 422, "invalid", "plannedAt"},
		{"bad rrule", schedule.ErrInvalidRule, 422, "invalid", "rrule"},
		{"platform disabled", schedule.ErrPlatformDisabled, 409, "platform_disabled", ""},
		{"dense rrule", fmt.Errorf("%w: %w", schedule.ErrInvalidRule, schedule.ErrRuleTooDense), 422, "invalid", "rrule"},
		{"entry state", schedule.ErrEntryState, 409, "invalid_transition", ""},
		{"unknown config key", settings.ErrUnknownKey, 404, "not_found", ""},
		{"read-only config", settings.ErrReadOnly, 503, "read_only", ""},
		{"deadline", context.DeadlineExceeded, 504, "timeout", ""},
		{"platform error", publish.Permanent(publish.CodeAuth, "Zugang abgelaufen", nil), 502, "platform_error", ""},
		{"body too large", &http.MaxBytesError{Limit: 10}, 413, "too_large", ""},
		{"api error", invalid("x", "kaputt"), 422, "invalid", "x"},
		{"unavailable", errUnavailable, 503, "unavailable", ""},
		{"unknown", errors.New("pq: password=hunter2 connection refused"), 500, "internal", ""},
		// Cancelled by the server, not the client: still an internal error.
		{"cancel without client gone", context.Canceled, 500, "internal", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.fail(w, httptest.NewRequest("GET", "/api/x", nil), tc.err)
			var b ErrorBody
			if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
				t.Fatalf("body %q: %v", w.Body, err)
			}
			if w.Code != tc.status || b.Error.Code != tc.code {
				t.Fatalf("got %d %s, want %d %s", w.Code, b.Error.Code, tc.status, tc.code)
			}
			if tc.detail != "" && (len(b.Error.Details) == 0 || b.Error.Details[0].Path != tc.detail) {
				t.Fatalf("details %+v, want path %s", b.Error.Details, tc.detail)
			}
			if strings.Contains(w.Body.String(), "hunter2") {
				t.Fatal("internal error details leaked to the client")
			}
		})
	}
	w := httptest.NewRecorder()
	s.fail(w, httptest.NewRequest("POST", "/api/x", nil), fmt.Errorf("%w: %w", schedule.ErrInvalidRule, schedule.ErrRuleTooDense))
	if !strings.Contains(w.Body.String(), "höchstens 24 Termine pro Tag") {
		t.Fatalf("dense rule message unclear: %s", w.Body)
	}
	if !strings.Contains(logs.String(), "hunter2") {
		t.Fatal("internal errors must be logged server-side")
	}

	// The client went away: nothing is written.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w = httptest.NewRecorder()
	s.fail(w, httptest.NewRequest("GET", "/api/x", nil).WithContext(ctx), fmt.Errorf("query: %w", context.Canceled))
	if w.Body.Len() != 0 || w.Code != 200 { // recorder default: nothing written
		t.Fatalf("response written for a gone client: %d %q", w.Code, w.Body)
	}
}

func TestDecodeStrictness(t *testing.T) {
	s := &Server{opts: Options{MaxBodyBytes: 64}}
	type payload struct {
		A int `json:"a"`
	}
	cases := []struct {
		name    string
		body    string
		wantA   int
		wantErr bool
		want413 bool
	}{
		{"empty body", "", 0, false, false},
		{"valid json", `{"a":7}`, 7, false, false},
		{"trailing whitespace", "{\"a\":7}  \n\t", 7, false, false},
		{"unknown field", `{"a":7,"extra":1}`, 0, true, false},
		{"trailing object", `{"a":7}{"a":8}`, 0, true, false},
		{"trailing null", `{"a":7} null`, 0, true, false},
		{"trailing garbage", `{"a":7} junk`, 0, true, false},
		{"oversized body", `{"a":` + strings.Repeat("1", 70) + `}`, 0, true, true},
		{"oversized trailing bytes", `{"a":7}` + strings.Repeat(" ", 70), 0, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var p payload
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(tc.body))
			err := s.decode(rec, req, &p)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil (p=%+v)", tc.body, p)
				}
				var mbe *http.MaxBytesError
				if tc.want413 && !errors.As(err, &mbe) {
					t.Fatalf("expected MaxBytesError for %q, got %T: %v", tc.body, err, err)
				}
				if !tc.want413 {
					var ae *apiError
					if !errors.As(err, &ae) || ae.status != http.StatusBadRequest {
						t.Fatalf("expected 400 apiError for %q, got %T: %v", tc.body, err, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.body, err)
			}
			if p.A != tc.wantA {
				t.Fatalf("got A=%d, want %d", p.A, tc.wantA)
			}
		})
	}
}

func TestFailRedactsSecretPatternsInLogs(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logs, nil))}
	rec := httptest.NewRecorder()
	s.fail(rec, httptest.NewRequest(http.MethodGet, "/api/x", nil), errors.New("upstream failed: https://discord.com/api/webhooks/123456/fakewebhookpart?access_token=dummyqueryvalue"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	got := logs.String()
	if strings.Contains(got, "fakewebhookpart") || strings.Contains(got, "dummyqueryvalue") {
		t.Fatalf("secret pattern leaked into server logs: %s", got)
	}
	if !strings.Contains(got, publish.Redacted) {
		t.Fatalf("expected redacted placeholder in logs: %s", got)
	}
}
