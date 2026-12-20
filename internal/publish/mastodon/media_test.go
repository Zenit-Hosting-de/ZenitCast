package mastodon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishWithMediaAndPolling(t *testing.T) {
	var mu sync.Mutex
	var polls atomic.Int32
	var gotStatus statusBody
	var gotDesc string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v2/instance" || r.URL.Path == "/api/v1/instance":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/media":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse multipart: %v", err)
			}
			desc := r.FormValue("description")
			mu.Lock()
			gotDesc = desc
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"m42"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media/m42":
			if polls.Add(1) == 1 {
				w.WriteHeader(http.StatusPartialContent)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"m42"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/statuses":
			var st statusBody
			_ = json.NewDecoder(r.Body).Decode(&st)
			mu.Lock()
			gotStatus = st
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"999","url":"https://social.example/@me/999"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	settings, _ := json.Marshal(Settings{InstanceURL: srv.URL})
	creds, _ := json.Marshal(Credentials{AccessToken: accessToken})
	acc := publish.Account{Platform: "mastodon", Settings: settings, Credentials: creds}
	c := New(Options{AllowInsecureHTTP: true, MediaPollInterval: time.Millisecond, MediaPollAttempts: 3})

	res, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text: "Podcast Clip",
		Media: []publish.MediaAttachment{{
			Kind: "audio", MIMEType: "audio/mpeg", AltText: "Folge 1", Data: []byte("ID3"),
		}},
	}, "k-media")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	desc, st := gotDesc, gotStatus
	mu.Unlock()
	if res.ExternalID != "999" || desc != "Folge 1" || polls.Load() != 2 {
		t.Fatalf("res=%+v desc=%q polls=%d", res, desc, polls.Load())
	}
	if len(st.MediaIDs) != 1 || st.MediaIDs[0] != "m42" {
		t.Fatalf("media_ids=%v", st.MediaIDs)
	}
}

func TestValidateMaxMedia(t *testing.T) {
	c := New(Options{})
	four := make([]publish.MediaAttachment, MaxMedia)
	for i := range four {
		four[i] = publish.MediaAttachment{Kind: "image", MIMEType: "image/png", Data: []byte("x")}
	}
	if issues := c.Validate(publish.PostContent{Text: "ok", Media: four}); len(issues) != 0 {
		t.Fatalf("4 attachments should be valid, got %+v", issues)
	}
	five := append(append([]publish.MediaAttachment{}, four...), publish.MediaAttachment{Kind: "image", MIMEType: "image/png", Data: []byte("x")})
	issues := c.Validate(publish.PostContent{Text: "too many", Media: five})
	if len(issues) != 1 || issues[0].Code != publish.IssueTooManyMedia || !strings.Contains(issues[0].Message, "höchstens 4") {
		t.Fatalf("expected 4-attachment error, got %+v", issues)
	}
	issuesFor := c.ValidateFor(context.Background(), publish.Account{Platform: "mastodon"}, publish.PostContent{Text: "too many", Media: five})
	if len(issuesFor) != 1 || issuesFor[0].Code != publish.IssueTooManyMedia {
		t.Fatalf("ValidateFor issues = %+v", issuesFor)
	}
}

func TestMediaPollingTimeoutAndCancel(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v2/instance" || r.URL.Path == "/api/v1/instance":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/media":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"m99"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/media/m99":
			polls.Add(1)
			w.WriteHeader(http.StatusPartialContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	settings, _ := json.Marshal(Settings{InstanceURL: srv.URL})
	creds, _ := json.Marshal(Credentials{AccessToken: accessToken})
	acc := publish.Account{Platform: "mastodon", Settings: settings, Credentials: creds}
	c := New(Options{AllowInsecureHTTP: true, MediaPollInterval: time.Millisecond, MediaPollAttempts: 3})

	_, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Video",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", Data: []byte("mp4")}},
	}, "k-timeout")
	if !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeServer {
		t.Fatalf("expected transient server timeout error, got %v", err)
	}
	if polls.Load() != 3 || !strings.Contains(err.Error(), "Zeitüberschreitung") {
		t.Fatalf("polls=%d err=%v", polls.Load(), err)
	}

	// Already cancelled context aborts immediately without polling.
	polls.Store(0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = c.waitForMedia(ctx, session{base: srv.URL, token: accessToken}, "m99")
	if !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeNetwork || polls.Load() != 0 {
		t.Fatalf("cancelled waitForMedia: err=%v polls=%d", err, polls.Load())
	}
}

func TestWaitForMediaRetriesTransientErrors(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := polls.Add(1)
		switch r.URL.Path {
		case "/api/v1/media/recover":
			if n == 1 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/api/v1/media/always502":
			w.WriteHeader(http.StatusBadGateway)
		case "/api/v1/media/perm401":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	c := New(Options{AllowInsecureHTTP: true, MediaPollInterval: time.Millisecond, MediaPollAttempts: 3})
	s := session{base: srv.URL, token: accessToken}

	// Recovers after a transient 502 on the first poll.
	if err := c.waitForMedia(context.Background(), s, "recover"); err != nil || polls.Load() != 2 {
		t.Fatalf("recover: err=%v polls=%d, want nil and 2", err, polls.Load())
	}

	// Returns transient error when final attempt also fails transiently.
	polls.Store(0)
	if err := c.waitForMedia(context.Background(), s, "always502"); !publish.IsTransient(err) || publish.ErrorCode(err) != publish.CodeServer || polls.Load() != 3 {
		t.Fatalf("always502: err=%v polls=%d, want transient CodeServer and 3", err, polls.Load())
	}

	// Aborts immediately on permanent error without retrying.
	polls.Store(0)
	if err := c.waitForMedia(context.Background(), s, "perm401"); publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) || polls.Load() != 1 {
		t.Fatalf("perm401: err=%v polls=%d, want permanent CodeAuth and 1", err, polls.Load())
	}
}
