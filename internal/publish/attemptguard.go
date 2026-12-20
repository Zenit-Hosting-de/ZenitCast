package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

type attemptGuardState struct {
	SentAt string `json:"sentAt"`
}

// AttemptGuard prevents duplicate posts on platforms that have no idempotency
// key and no way to look up an earlier post. Before sending the request,
// BeginAttemptGuard persists a "sentAt" marker via Attempt.SaveState. A retry
// (Attempt.Number > 1) that sees the marker fails permanently with
// CodeUncertain. If the request fails without acquiring a connection or with
// an HTTP 4xx response, Finish clears the marker so a retry is safe.
type AttemptGuard struct {
	att     Attempt
	gotConn atomic.Bool
}

// BeginAttemptGuard checks the attempt state and persists a "sentAt" marker
// before a non-idempotent publish request is sent. If now is nil, time.Now is
// used.
func BeginAttemptGuard(ctx context.Context, now func() time.Time, uncertainMsg string) (*AttemptGuard, error) {
	att, _ := AttemptFrom(ctx)
	if att.Number > 1 && hasSentAt(att.State) {
		return nil, Permanent(CodeUncertain, uncertainMsg, nil)
	}
	if now == nil {
		now = time.Now
	}
	if att.SaveState != nil {
		state, _ := json.Marshal(attemptGuardState{SentAt: now().UTC().Format(time.RFC3339)})
		if err := att.SaveState(ctx, state); err != nil {
			return nil, Transient(CodeServer, "Der Sendeversuch konnte nicht vorgemerkt werden.", err)
		}
	}
	return &AttemptGuard{att: att}, nil
}

func hasSentAt(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var st attemptGuardState
	if err := json.Unmarshal(trimmed, &st); err != nil {
		return true
	}
	return st.SentAt != ""
}

func (g *AttemptGuard) clientTrace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { g.gotConn.Store(true) },
	}
}

// TraceRequest attaches a connection trace to req so Finish knows whether a
// connection was obtained before an error occurred.
func (g *AttemptGuard) TraceRequest(req *http.Request) *http.Request {
	return req.WithContext(g.TraceContext(req.Context()))
}

// TraceContext attaches a connection trace to ctx so Finish knows whether a
// connection was obtained before an error occurred.
func (g *AttemptGuard) TraceContext(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, g.clientTrace())
}

// Finish clears the persisted "sentAt" marker when err is non-nil and either
// no connection was acquired or the platform returned an HTTP 4xx status.
func (g *AttemptGuard) Finish(ctx context.Context, err error) {
	if g == nil || err == nil || g.att.SaveState == nil {
		return
	}
	var pe *Error
	is4xx := errors.As(err, &pe) && pe.Status >= 400 && pe.Status < 500 && pe.Status != http.StatusRequestTimeout
	if !g.gotConn.Load() || is4xx {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if saveErr := g.att.SaveState(saveCtx, json.RawMessage("{}")); saveErr != nil {
			slog.Default().Warn("attempt guard: failed to clear state", "error", saveErr)
		}
	}
}
