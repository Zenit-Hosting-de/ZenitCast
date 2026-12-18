package meta

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishPagePhotoAndInstagramReel(t *testing.T) {
	f, srv := newFake(t)
	c := newConn(srv)

	f.on("POST /"+pageID+"/photos", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") {
			t.Errorf("expected multipart")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		}
		if r.FormValue("alt_text_custom") != "Banner" || r.FormValue("caption") != "Neu" {
			t.Errorf("form=%v", r.MultipartForm.Value)
		}
		_, _ = w.Write([]byte(`{"id":"1234","post_id":"1111_5678"}`))
	})

	res, err := c.Publish(context.Background(), account(Settings{Target: TargetPage}), publish.PostContent{
		Text:  "Neu",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", AltText: "Banner", Data: []byte("PNG")}},
	}, "")
	if err != nil || res.ExternalID != "1111_5678" {
		t.Fatalf("page photo: res=%+v err=%v", res, err)
	}

	// Instagram Reel with https video URL.
	f.on("POST /"+igID+"/media", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("media_type") != "REELS" || r.FormValue("video_url") != "https://cdn.example.com/reel.mp4" {
			t.Errorf("ig reel form=%v", r.Form)
		}
		_, _ = w.Write([]byte(`{"id":"9001"}`))
	})
	f.on("GET /9001", jsonReply(`{"status_code":"FINISHED"}`))
	f.on("POST /"+igID+"/media_publish", jsonReply(`{"id":"9002"}`))
	f.on("GET /9002", jsonReply(`{"permalink":"https://www.instagram.com/reel/abc/"}`))

	res, err = c.Publish(context.Background(), igAccount(""), publish.PostContent{
		Text:  "Reel!",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", Path: "https://cdn.example.com/reel.mp4"}},
	}, "")
	if err != nil || res.ExternalID != "9002" {
		t.Fatalf("ig reel: res=%+v err=%v", res, err)
	}
}
