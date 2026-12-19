package linkedin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishWithImage(t *testing.T) {
	var mu sync.Mutex
	var uploaded []byte
	var posted postBody
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/images":
			_, _ = w.Write([]byte(`{"value":{"uploadUrl":"` + srv.URL + `/upload/1","image":"urn:li:image:1"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/upload/1":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			uploaded = b
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/posts":
			var p postBody
			_ = json.NewDecoder(r.Body).Decode(&p)
			mu.Lock()
			posted = p
			mu.Unlock()
			w.Header().Set("X-Restli-Id", "urn:li:share:42")
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	st, _ := json.Marshal(Settings{OrganizationID: "12345"})
	cr, _ := json.Marshal(Credentials{AccessToken: "tok"})
	acc := publish.Account{Platform: "linkedin", Settings: st, Credentials: cr}
	c := New(Options{APIBaseURL: srv.URL, HTTP: publish.NewHTTP(publish.HTTPOptions{AllowInternalAddresses: true})})

	res, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Hallo LinkedIn",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", AltText: "Logo", Data: []byte("IMG")}},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotUploaded, gotPosted := uploaded, posted
	mu.Unlock()
	if res.ExternalID != "urn:li:share:42" || string(gotUploaded) != "IMG" {
		t.Fatalf("res=%+v uploaded=%q", res, gotUploaded)
	}
	if gotPosted.Content == nil || gotPosted.Content.Media == nil || gotPosted.Content.Media.ID != "urn:li:image:1" || gotPosted.Content.Media.AltText != "Logo" {
		t.Fatalf("posted content=%+v", gotPosted.Content)
	}

	// Unsupported video kind rejected cleanly.
	_, err = c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Video",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", Data: []byte("MP4")}},
	}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("expected invalid content for video, got %v", err)
	}
}
