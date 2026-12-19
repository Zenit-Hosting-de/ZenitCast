package meta

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// TestPublishInstagramResume covers how a retry treats the container stored
// by an earlier attempt: it must never create a second post for a container
// that Instagram already published, and must start over only when the old
// container is unusable.
func TestPublishInstagramResume(t *testing.T) {
	first := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) string { return first.Add(d).Format("2006-01-02T15:04:05-0700") }
	media := func(items string) http.HandlerFunc { return jsonReply(`{"data":[` + items + `]}`) }

	tests := []struct {
		name       string
		number     int
		state      string
		firstAt    time.Time
		container  http.HandlerFunc // GET /900 on resume
		mediaList  http.HandlerFunc // GET /{ig}/media
		wantNew    bool             // a new container must be created
		wantID     string
		wantCode   string
		transient  bool
		wantNoPost bool // neither container nor media_publish may be called
	}{
		{name: "first attempt ignores state", number: 1, state: `{"containerId":"900"}`, wantNew: true, wantID: "951"},
		{name: "malformed state", number: 2, state: `{"containerId":`, wantNew: true, wantID: "951"},
		{name: "non-numeric container id", number: 2, state: `{"containerId":"../me"}`, wantNew: true, wantID: "951"},
		{name: "container gone", number: 2, state: `{"containerId":"900"}`,
			container: graphErr(404, `{"error":{"message":"Unsupported get request","code":100}}`, nil), wantNew: true, wantID: "951"},
		{name: "container expired", number: 2, state: `{"containerId":"900"}`,
			container: jsonReply(`{"status_code":"EXPIRED"}`), wantNew: true, wantID: "951"},
		{name: "container failed", number: 2, state: `{"containerId":"900"}`,
			container: jsonReply(`{"status_code":"ERROR"}`), wantNew: true, wantID: "951"},
		{name: "container status unavailable", number: 2, state: `{"containerId":"900"}`,
			container: graphErr(500, `{"error":{"message":"boom","code":2,"is_transient":true}}`, nil),
			wantCode:  publish.CodeServer, transient: true, wantNoPost: true},
		{name: "published, media found", number: 2, state: `{"containerId":"900"}`, firstAt: first,
			container: jsonReply(`{"status_code":"PUBLISHED"}`),
			mediaList: media(`{"id":"801","caption":"other","timestamp":"` + ts(time.Second) + `"},
				{"id":"802","caption":" x\n","timestamp":"` + ts(30*time.Second) + `"}`),
			wantID: "802", wantNoPost: true},
		{name: "published, clock skew tolerated", number: 2, state: `{"containerId":"900"}`, firstAt: first,
			container: jsonReply(`{"status_code":"PUBLISHED"}`),
			mediaList: media(`{"id":"803","caption":"x","timestamp":"` + ts(-30*time.Second) + `"}`),
			wantID:    "803", wantNoPost: true},
		{name: "published, only older media with same caption", number: 2, state: `{"containerId":"900"}`, firstAt: first,
			container: jsonReply(`{"status_code":"PUBLISHED"}`),
			mediaList: media(`{"id":"804","caption":"x","timestamp":"` + ts(-2*time.Minute) + `"},
				{"id":"805","caption":"x","timestamp":"not a time"}`),
			wantCode: publish.CodeInvalidResponse, wantNoPost: true},
		{name: "published, no first attempt time", number: 2, state: `{"containerId":"900"}`,
			container: jsonReply(`{"status_code":"PUBLISHED"}`),
			mediaList: media(`{"id":"bad","caption":"x"},{"id":"806","caption":"x","timestamp":"garbage"}`),
			wantID:    "806", wantNoPost: true},
		{name: "published, media list fails", number: 2, state: `{"containerId":"900"}`, firstAt: first,
			container: jsonReply(`{"status_code":"PUBLISHED"}`),
			mediaList: graphErr(503, `{"error":{"message":"down","code":2}}`, nil),
			wantCode:  publish.CodeServer, transient: true, wantNoPost: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, srv := newFake(t)
			var created, published atomic.Int32
			f.on("POST /"+igID+"/media", func(w http.ResponseWriter, r *http.Request) {
				created.Add(1)
				jsonReply(`{"id":"950"}`)(w, r)
			})
			f.on("GET /950", jsonReply(`{"status_code":"FINISHED"}`))
			if tt.container != nil {
				f.on("GET /900", tt.container)
			}
			if tt.mediaList != nil {
				f.on("GET /"+igID+"/media", tt.mediaList)
			}
			f.on("POST /"+igID+"/media_publish", func(w http.ResponseWriter, r *http.Request) {
				published.Add(1)
				if got := r.PostForm.Get("creation_id"); got != "950" {
					t.Errorf("creation_id %q", got)
				}
				jsonReply(`{"id":"951"}`)(w, r)
			})
			for _, id := range []string{"951", "802", "803", "806"} {
				f.on("GET /"+id, jsonReply(`{"id":"`+id+`"}`))
			}
			var saved json.RawMessage
			at := publish.Attempt{Number: tt.number, FirstAttemptAt: tt.firstAt, State: json.RawMessage(tt.state),
				SaveState: func(_ context.Context, s json.RawMessage) error { saved = s; return nil }}
			res, err := newConn(srv).Publish(publish.WithAttempt(context.Background(), at),
				igAccount("https://img.example/a.jpg"), publish.PostContent{Text: "x"}, "k")
			if tt.wantCode != "" {
				if publish.ErrorCode(err) != tt.wantCode || publish.IsTransient(err) != tt.transient {
					t.Fatalf("err %v, want code %s transient %v", err, tt.wantCode, tt.transient)
				}
			} else if err != nil || res.ExternalID != tt.wantID {
				t.Fatalf("res %+v err %v, want id %s", res, err, tt.wantID)
			}
			if tt.wantNoPost && (created.Load() != 0 || published.Load() != 0) {
				t.Fatalf("created=%d published=%d, want none", created.Load(), published.Load())
			}
			if tt.wantNew {
				if created.Load() != 1 || published.Load() != 1 {
					t.Fatalf("created=%d published=%d, want 1/1", created.Load(), published.Load())
				}
				if string(saved) != `{"containerId":"950"}` {
					t.Fatalf("saved state %s", saved)
				}
			}
		})
	}
}
