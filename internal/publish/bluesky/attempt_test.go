package bluesky

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// TestPublishAttemptStateFailures covers the persisted-attempt paths that
// must not lead to a duplicate post: a state that cannot be saved or a
// lookup that fails aborts before createRecord.
func TestPublishAttemptStateFailures(t *testing.T) {
	const text = "einmalig"
	stored := func(createdAt string) json.RawMessage {
		b, _ := json.Marshal(attemptState{CreatedAt: createdAt})
		return b
	}
	saveErr := errors.New("db down")
	tests := []struct {
		name       string
		state      json.RawMessage
		saveFails  bool
		records    []map[string]any
		override   map[string]http.HandlerFunc
		wantCode   string
		transient  bool
		wantCreate int
		wantID     string
		wantSaved  string // createdAt persisted afterwards
	}{
		{name: "first attempt cannot save state", saveFails: true,
			wantCode: publish.CodeServer, transient: true},
		{name: "malformed state counts as first attempt", state: json.RawMessage(`{"createdAt":`),
			wantCreate: 1, wantSaved: "2026-12-07T10:00:00.000Z"},
		{name: "empty createdAt counts as first attempt", state: stored(""),
			wantCreate: 1, wantSaved: "2026-12-07T10:00:00.000Z"},
		{name: "retry lookup fails", state: stored("2026-12-07T09:00:00.000Z"),
			override: map[string]http.HandlerFunc{"com.atproto.repo.listRecords": func(w http.ResponseWriter, _ *http.Request) {
				xrpcError(w, 502, `{"error":"UpstreamFailure"}`)
			}},
			wantCode: publish.CodeServer, transient: true, wantSaved: "2026-12-07T09:00:00.000Z"},
		{name: "retry finds record", state: stored("2026-12-07T09:00:00.000Z"),
			records: []map[string]any{
				{"uri": "at://did:plc:abc123/app.bsky.feed.post/3kold", "cid": "c0", "value": map[string]any{"text": text, "createdAt": "2026-12-07T08:00:00.000Z"}},
				{"uri": "at://did:plc:abc123/app.bsky.feed.post/3kother", "cid": "c1", "value": map[string]any{"text": "anders", "createdAt": "2026-12-07T09:00:00.000Z"}},
				{"uri": postURI, "cid": "c2", "value": map[string]any{"text": text, "createdAt": "2026-12-07T09:00:00.000Z"}},
			},
			wantID: postURI, wantSaved: "2026-12-07T09:00:00.000Z"},
		{name: "retry without match cannot save fresh createdAt", state: stored("2026-12-07T09:00:00.000Z"), saveFails: true,
			records: []map[string]any{
				{"uri": "at://did:plc:abc123/app.bsky.feed.post/3kold", "cid": "c0", "value": map[string]any{"text": text, "createdAt": "2026-12-07T08:00:00.000Z"}},
			},
			wantCode: publish.CodeServer, transient: true, wantSaved: "2026-12-07T09:00:00.000Z"},
		{name: "retry without match posts fresh", state: stored("2026-12-07T09:00:00.000Z"),
			wantCreate: 1, wantSaved: "2026-12-07T10:00:00.000Z"},
		{name: "createRecord without uri", override: map[string]http.HandlerFunc{
			"com.atproto.repo.createRecord": func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, map[string]string{"cid": "x"}) },
		}, wantCode: publish.CodeInvalidResponse, wantCreate: 1, wantSaved: "2026-12-07T10:00:00.000Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			off := false
			c, acc, pds, _ := setup(t, setupOpts{settings: &Settings{LinkCard: &off}})
			pds.mu.Lock()
			pds.records = tt.records
			for k, h := range tt.override {
				pds.override[k] = h
			}
			pds.mu.Unlock()
			state := tt.state
			at := publish.Attempt{Number: 2, State: state, SaveState: func(_ context.Context, s json.RawMessage) error {
				if tt.saveFails {
					return saveErr
				}
				state = append(json.RawMessage(nil), s...)
				return nil
			}}
			res, err := c.Publish(publish.WithAttempt(context.Background(), at), acc, publish.PostContent{Text: text}, "key")
			noLeak(t, err)
			pds.mu.Lock()
			creates := pds.calls["com.atproto.repo.createRecord"]
			pds.mu.Unlock()
			if creates != tt.wantCreate {
				t.Fatalf("createRecord calls %d, want %d", creates, tt.wantCreate)
			}
			if tt.wantCode != "" {
				if publish.ErrorCode(err) != tt.wantCode || publish.IsTransient(err) != tt.transient {
					t.Fatalf("err %v, want %s transient %v", err, tt.wantCode, tt.transient)
				}
				if tt.saveFails && !errors.Is(err, saveErr) {
					t.Fatalf("cause lost: %v", err)
				}
			} else if err != nil || (tt.wantID != "" && res.ExternalID != tt.wantID) {
				t.Fatalf("res %+v err %v", res, err)
			}
			var st attemptState
			_ = json.Unmarshal(state, &st)
			if st.CreatedAt != tt.wantSaved {
				t.Fatalf("saved createdAt %q, want %q", st.CreatedAt, tt.wantSaved)
			}
		})
	}
}
