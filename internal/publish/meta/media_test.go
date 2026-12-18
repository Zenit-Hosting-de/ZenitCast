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

func TestMediaUploadRequirementsValidation(t *testing.T) {
	f, srv := newFake(t)
	c := newConn(srv)
	igWithFallback := igAccount("https://img.example/brand.jpg")

	// Instagram rejects raw bytes without public https URL (even if ImageURL is configured).
	rawImg := publish.PostContent{
		Text:  "Raw Bild",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNG")}},
	}
	issues := c.ValidateFor(context.Background(), igWithFallback, rawImg)
	if len(issues) != 1 || issues[0].Code != IssueMediaInvalid {
		t.Fatalf("ig raw image ValidateFor = %+v", issues)
	}
	if !strings.Contains(issues[0].Message, "https-URL") || !strings.Contains(issues[0].Message, "Facebook") {
		t.Fatalf("expected actionable German message, got %q", issues[0].Message)
	}
	if _, err := c.Publish(context.Background(), igWithFallback, rawImg, ""); publish.ErrorCode(err) != publish.CodeInvalidContent || f.count() != 0 {
		t.Fatalf("ig raw image Publish: err=%v calls=%d", err, f.count())
	}

	// Instagram rejects video without public https URL (must not fall back to ImageURL).
	rawVid := publish.PostContent{
		Text:  "Raw Reel",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", Path: "/local/reel.mp4"}},
	}
	issues = c.ValidateFor(context.Background(), igWithFallback, rawVid)
	if len(issues) != 1 || issues[0].Code != IssueMediaInvalid || !strings.Contains(issues[0].Message, "https-URL") {
		t.Fatalf("ig local video ValidateFor = %+v", issues)
	}
	if _, err := c.Publish(context.Background(), igWithFallback, rawVid, ""); publish.ErrorCode(err) != publish.CodeInvalidContent || f.count() != 0 {
		t.Fatalf("ig local video Publish: err=%v calls=%d", err, f.count())
	}

	// Instagram accepts public https URL for image and video.
	for _, m := range []publish.MediaAttachment{
		{Kind: "image", MIMEType: "image/jpeg", Path: "https://cdn.example.com/a.jpg"},
		{Kind: "video", MIMEType: "video/mp4", Path: "https://cdn.example.com/a.mp4"},
	} {
		if issues := c.ValidateFor(context.Background(), igAccount(""), publish.PostContent{Text: "ok", Media: []publish.MediaAttachment{m}}); len(issues) != 0 {
			t.Fatalf("ig public https %s should pass, got %+v", m.Kind, issues)
		}
	}

	// Facebook Page accepts binary Data and rejects URL-only attachment without Data.
	fbAcc := account(Settings{Target: TargetPage})
	if issues := c.ValidateFor(context.Background(), fbAcc, rawImg); len(issues) != 0 {
		t.Fatalf("fb binary image should pass, got %+v", issues)
	}
	urlOnly := publish.PostContent{
		Text:  "URL only",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/jpeg", Path: "https://cdn.example.com/a.jpg"}},
	}
	issues = c.ValidateFor(context.Background(), fbAcc, urlOnly)
	if len(issues) != 1 || issues[0].Code != IssueMediaInvalid || !strings.Contains(issues[0].Message, "binäre") {
		t.Fatalf("fb url-only ValidateFor = %+v", issues)
	}
	if _, err := c.Publish(context.Background(), fbAcc, urlOnly, ""); publish.ErrorCode(err) != publish.CodeInvalidContent || f.count() != 0 {
		t.Fatalf("fb url-only Publish: err=%v calls=%d", err, f.count())
	}
}
