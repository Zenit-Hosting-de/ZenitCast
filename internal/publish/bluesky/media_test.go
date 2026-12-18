package bluesky

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishImagesAndVideo(t *testing.T) {
	pds := newFakePDS(t)
	srv := httptest.NewServer(pds)
	t.Cleanup(srv.Close)
	settings, _ := json.Marshal(Settings{ServiceURL: srv.URL, DID: testDID, Handle: testHandle})
	creds, _ := json.Marshal(Credentials{AccessJwt: pds.access, RefreshJwt: pds.refresh, DID: testDID, Handle: testHandle})
	acc := publish.Account{Platform: "bluesky", Settings: settings, Credentials: creds}
	conn := New(Options{AllowInsecureHTTP: true})

	// Image upload embed.
	pc := publish.PostContent{
		Text: "Mit Bild",
		Media: []publish.MediaAttachment{{
			Kind: "image", MIMEType: "image/png", AltText: "Diagramm",
			Data: []byte("fake-png"), Width: 800, Height: 600,
		}},
	}
	res, err := conn.Publish(context.Background(), acc, pc, "img-1")
	if err != nil {
		t.Fatalf("publish image: %v", err)
	}
	if res.ExternalID == "" {
		t.Fatal("missing external ID")
	}
	emb := pds.createdBody.Record.Embed
	if emb == nil || emb.Type != "app.bsky.embed.images" || len(emb.Images) != 1 || emb.Images[0].Alt != "Diagramm" {
		t.Fatalf("unexpected image embed: %+v", emb)
	}
	if emb.Images[0].AspectRatio == nil || emb.Images[0].AspectRatio.Width != 800 || emb.Images[0].AspectRatio.Height != 600 {
		t.Fatalf("unexpected aspect ratio: %+v", emb.Images[0].AspectRatio)
	}

	// Audio rejected locally.
	_, err = conn.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Audio",
		Media: []publish.MediaAttachment{{Kind: "audio", MIMEType: "audio/mpeg", Data: []byte("mp3")}},
	}, "aud-1")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("expected invalid content for audio, got %v", err)
	}

	// Video embed.
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "video/mp4" {
			t.Errorf("video blob content type %q", r.Header.Get("Content-Type"))
		}
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkvid"}, "mimeType": "video/mp4", "size": 3}})
	}
	pds.mu.Unlock()
	vc := publish.PostContent{
		Text:  "Mit Video",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", AltText: "Clip", Data: []byte("mp4")}},
	}
	if _, err := conn.Publish(context.Background(), acc, vc, "vid-1"); err != nil {
		t.Fatalf("publish video: %v", err)
	}
	if emb := pds.createdBody.Record.Embed; emb == nil || emb.Type != "app.bsky.embed.video" || emb.Alt != "Clip" {
		t.Fatalf("unexpected video embed: %+v", emb)
	}
}

func TestImageSizeLimitAndOptionalAspectRatio(t *testing.T) {
	conn := New(Options{AllowInsecureHTTP: true})

	// Exact 1 MB image passes Validate; 1 MB + 1 byte fails.
	okImg := publish.PostContent{
		Text:  "Exact limit",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: make([]byte, MaxImageBytes)}},
	}
	if issues := conn.Validate(okImg); len(issues) != 0 {
		t.Fatalf("exact MaxImageBytes should pass Validate, got %+v", issues)
	}
	bigImg := publish.PostContent{
		Text:  "Too big",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: make([]byte, MaxImageBytes+1)}},
	}
	issues := conn.Validate(bigImg)
	if len(issues) != 1 || issues[0].Code != publish.IssueMediaInvalid || !strings.Contains(issues[0].Message, "maximale Dateigröße") {
		t.Fatalf("oversized image Validate issues = %+v", issues)
	}

	// More than 4 images and mixed image+video are rejected.
	five := make([]publish.MediaAttachment, MaxImages+1)
	for i := range five {
		five[i] = publish.MediaAttachment{Kind: "image", MIMEType: "image/png", Data: []byte("x")}
	}
	if issues := conn.Validate(publish.PostContent{Text: "5", Media: five}); len(issues) != 1 || issues[0].Code != publish.IssueTooManyMedia {
		t.Fatalf("expected too many media, got %+v", issues)
	}
	mixed := publish.PostContent{
		Text: "mixed",
		Media: []publish.MediaAttachment{
			{Kind: "image", MIMEType: "image/png", Data: []byte("i")},
			{Kind: "video", MIMEType: "video/mp4", Data: []byte("v")},
		},
	}
	if issues := conn.Validate(mixed); len(issues) != 1 || issues[0].Code != publish.IssueMediaInvalid {
		t.Fatalf("expected invalid mixed media, got %+v", issues)
	}

	pds := newFakePDS(t)
	srv := httptest.NewServer(pds)
	t.Cleanup(srv.Close)
	uploaded := 0
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, r *http.Request) {
		uploaded++
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkimg"}, "mimeType": "image/png", "size": 3}})
	}
	pds.mu.Unlock()
	settings, _ := json.Marshal(Settings{ServiceURL: srv.URL, DID: testDID, Handle: testHandle})
	creds, _ := json.Marshal(Credentials{AccessJwt: pds.access, RefreshJwt: pds.refresh, DID: testDID, Handle: testHandle})
	acc := publish.Account{Platform: "bluesky", Settings: settings, Credentials: creds}

	// Inline oversized image fails without uploading.
	if _, err := conn.Publish(context.Background(), acc, bigImg, "big-inline"); publish.ErrorCode(err) != publish.CodeInvalidContent || uploaded != 0 {
		t.Fatalf("inline oversized: err=%v uploaded=%d", err, uploaded)
	}

	// Path-backed oversized image also fails without uploading.
	bigFile := filepath.Join(t.TempDir(), "big.png")
	if err := os.WriteFile(bigFile, make([]byte, MaxImageBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	bigPath := publish.PostContent{
		Text:  "Too big file",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Path: bigFile}},
	}
	_, err := conn.Publish(context.Background(), acc, bigPath, "big-path")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || !strings.Contains(err.Error(), "1 MB") || uploaded != 0 {
		t.Fatalf("path oversized: err=%v uploaded=%d", err, uploaded)
	}

	// Missing height omits aspectRatio in embed.
	noRatio := publish.PostContent{
		Text:  "No ratio",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("img"), Width: 800, Height: 0}},
	}
	if _, err := conn.Publish(context.Background(), acc, noRatio, "no-ratio"); err != nil {
		t.Fatalf("publish without full aspect ratio: %v", err)
	}
	raw, _ := json.Marshal(pds.createdBody.Record.Embed.Images[0])
	if strings.Contains(string(raw), "aspectRatio") {
		t.Fatalf("expected aspectRatio omitted when height==0, got %s", raw)
	}
}
