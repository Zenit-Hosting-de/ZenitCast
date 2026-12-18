package linkedin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishWithImage(t *testing.T) {
	var uploaded []byte
	var posted postBody
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/images":
			_, _ = w.Write([]byte(`{"value":{"uploadUrl":"` + srv.URL + `/upload/1","image":"urn:li:image:1"}}`))
		case r.Method == http.MethodPut && r.URL.Path == "/upload/1":
			uploaded, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/rest/posts":
			_ = json.NewDecoder(r.Body).Decode(&posted)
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
	if res.ExternalID != "urn:li:share:42" || string(uploaded) != "IMG" {
		t.Fatalf("res=%+v uploaded=%q", res, uploaded)
	}
	if posted.Content == nil || posted.Content.Media == nil || posted.Content.Media.ID != "urn:li:image:1" || posted.Content.Media.AltText != "Logo" {
		t.Fatalf("posted content=%+v", posted.Content)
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
