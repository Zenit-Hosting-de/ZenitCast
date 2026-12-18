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
}
