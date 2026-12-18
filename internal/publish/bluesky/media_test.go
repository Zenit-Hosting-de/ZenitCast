package bluesky

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
