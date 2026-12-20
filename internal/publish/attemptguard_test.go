package publish

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAttemptGuardLifecycle(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var saved json.RawMessage
	saveErr := error(nil)
	var savedCtxErr error
	att := Attempt{
		Number: 1,
		SaveState: func(ctx context.Context, state json.RawMessage) error {
			savedCtxErr = ctx.Err()
			if saveErr != nil {
				return saveErr
			}
			saved = state
			return nil
		},
	}

	// SaveState failure prevents sending.
	saveErr = errors.New("db down")
	if _, err := BeginAttemptGuard(WithAttempt(context.Background(), att), func() time.Time { return now }, "uncertain"); ErrorCode(err) != CodeServer || !IsTransient(err) {
		t.Fatalf("save failure: %v", err)
	}
	saveErr = nil

	// First attempt saves sentAt.
	g, err := BeginAttemptGuard(WithAttempt(context.Background(), att), func() time.Time { return now }, "uncertain")
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != `{"sentAt":"2026-06-01T12:00:00Z"}` {
		t.Fatalf("saved = %s", saved)
	}

	// Retry with sentAt returns permanent CodeUncertain.
	att2 := att
	att2.Number = 2
	att2.State = saved
	if _, err := BeginAttemptGuard(WithAttempt(context.Background(), att2), func() time.Time { return now }, "check manually"); ErrorCode(err) != CodeUncertain || IsTransient(err) || err.Error() != "check manually" {
		t.Fatalf("retry with sentAt: %v", err)
	}

	// Finish clears state when no connection was acquired even if ctx is canceled.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g.Finish(ctx, Transient(CodeNetwork, "dial failed", nil))
	if string(saved) != `{}` || savedCtxErr != nil {
		t.Fatalf("clear without conn: saved=%s ctxErr=%v", saved, savedCtxErr)
	}

	// After a connection is acquired, 5xx keeps sentAt while 4xx clears it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer srv.Close()

	g, err = BeginAttemptGuard(WithAttempt(context.Background(), att), func() time.Time { return now }, "uncertain")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	req = g.TraceRequest(req)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	g.Finish(context.Background(), &Error{Kind: KindTransient, Code: CodeServer, Status: 500})
	if string(saved) == `{}` {
		t.Fatal("5xx after conn must keep sentAt")
	}

	g.Finish(context.Background(), &Error{Kind: KindPermanent, Code: CodeRejected, Status: 400})
	if string(saved) != `{}` {
		t.Fatalf("4xx after conn must clear sentAt, got %s", saved)
	}

	// 408 Request Timeout after connection is ambiguous and must keep sentAt.
	g, err = BeginAttemptGuard(WithAttempt(context.Background(), att), func() time.Time { return now }, "uncertain")
	if err != nil {
		t.Fatal(err)
	}
	req, _ = http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	req = g.TraceRequest(req)
	resp, err = srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	g.Finish(context.Background(), &Error{Kind: KindTransient, Code: CodeServer, Status: http.StatusRequestTimeout})
	if string(saved) == `{}` {
		t.Fatal("408 after conn must keep sentAt")
	}

	// SaveState failure during Finish clear does not panic.
	saveErr = errors.New("db clear failed")
	g.Finish(context.Background(), &Error{Kind: KindPermanent, Code: CodeRejected, Status: 400})
	saveErr = nil
}

func TestHasSentAt(t *testing.T) {
	cases := []struct {
		name string
		raw  json.RawMessage
		want bool
	}{
		{"nil", nil, false},
		{"empty", json.RawMessage(""), false},
		{"whitespace", json.RawMessage("   "), false},
		{"null", json.RawMessage("null"), false},
		{"empty object", json.RawMessage("{}"), false},
		{"empty sentAt", json.RawMessage(`{"sentAt":""}`), false},
		{"other field", json.RawMessage(`{"foo":"bar"}`), false},
		{"with sentAt", json.RawMessage(`{"sentAt":"2026-06-01T12:00:00Z"}`), true},
		{"corrupt json fails closed", json.RawMessage(`{corrupt`), true},
		{"wrong json type fails closed", json.RawMessage(`[1,2,3]`), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasSentAt(tc.raw); got != tc.want {
				t.Fatalf("hasSentAt(%q) = %v, want %v", string(tc.raw), got, tc.want)
			}
		})
	}

	// Retry with corrupt state fails closed with permanent CodeUncertain.
	att := Attempt{Number: 2, State: json.RawMessage(`{broken`)}
	if _, err := BeginAttemptGuard(WithAttempt(context.Background(), att), nil, "uncertain corrupt"); ErrorCode(err) != CodeUncertain || IsTransient(err) {
		t.Fatalf("expected permanent CodeUncertain for corrupt state, got %v", err)
	}
}
