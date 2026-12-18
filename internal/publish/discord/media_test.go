package discord

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishMultipartWithMedia(t *testing.T) {
	var gotPayload map[string]any
	var gotFile []byte
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		ct := r.Header.Get("Content-Type")
		if !strings.HasPrefix(ct, "multipart/form-data;") {
			t.Errorf("expected multipart, got %q", ct)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &gotPayload); err != nil {
			t.Fatalf("payload_json: %v", err)
		}
		f, hdr, err := r.FormFile("files[0]")
		if err != nil {
			t.Fatalf("files[0]: %v", err)
		}
		defer f.Close()
		if hdr.Filename != "media-0.png" {
			t.Errorf("filename=%q", hdr.Filename)
		}
		gotFile, _ = io.ReadAll(f)
		_, _ = w.Write([]byte(`{"id":"123","channel_id":"55","guild_id":"77"}`))
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Bild-Post",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNGDATA")}},
	}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "123" || gotPayload["content"] != "Bild-Post" || string(gotFile) != "PNGDATA" {
		t.Fatalf("res=%+v payload=%v file=%q", res, gotPayload, gotFile)
	}
}
