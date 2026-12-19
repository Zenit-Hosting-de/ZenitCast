package discord

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishMultipartWithMedia(t *testing.T) {
	var (
		mu         sync.Mutex
		gotPayload map[string]any
		gotFile    []byte
	)
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		ct := r.Header.Get("Content-Type")
		if !strings.HasPrefix(ct, "multipart/form-data;") {
			t.Errorf("expected multipart, got %q", ct)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		var pl map[string]any
		if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &pl); err != nil {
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
		fb, _ := io.ReadAll(f)
		mu.Lock()
		gotPayload = pl
		gotFile = fb
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"123","channel_id":"55","guild_id":"77"}`))
	})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Bild-Post",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNGDATA")}},
	}, "k")
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if res.ExternalID != "123" || gotPayload["content"] != "Bild-Post" || string(gotFile) != "PNGDATA" {
		t.Fatalf("res=%+v payload=%v file=%q", res, gotPayload, gotFile)
	}
}

func TestValidateMediaLimits(t *testing.T) {
	c := New(Options{})

	// 10 attachments allowed, 11 rejected.
	ten := make([]publish.MediaAttachment, MaxMedia)
	for i := range ten {
		ten[i] = publish.MediaAttachment{Kind: "image", MIMEType: "image/png", Data: []byte("x")}
	}
	if issues := c.Validate(publish.PostContent{Text: "ok", Media: ten}); len(issues) != 0 {
		t.Fatalf("10 attachments should pass, got %+v", issues)
	}
	eleven := append(append([]publish.MediaAttachment{}, ten...), publish.MediaAttachment{Kind: "image", MIMEType: "image/png", Data: []byte("x")})
	issues := c.Validate(publish.PostContent{Text: "too many", Media: eleven})
	if len(issues) != 1 || issues[0].Code != publish.IssueTooManyMedia || !strings.Contains(issues[0].Message, "höchstens 10") {
		t.Fatalf("expected 10-attachment error, got %+v", issues)
	}

	// 25 MiB per-file cap enforced for image, video, and audio.
	for _, kind := range []string{"image", "video", "audio"} {
		ok := publish.PostContent{
			Text:  "ok",
			Media: []publish.MediaAttachment{{Kind: kind, Data: make([]byte, MaxFileBytes)}},
		}
		if issues := c.Validate(ok); len(issues) != 0 {
			t.Fatalf("%s at exact 25 MiB should pass, got %+v", kind, issues)
		}
		big := publish.PostContent{
			Text:  "big",
			Media: []publish.MediaAttachment{{Kind: kind, Data: make([]byte, MaxFileBytes+1)}},
		}
		issues := c.Validate(big)
		if len(issues) != 1 || issues[0].Code != publish.IssueMediaInvalid || !strings.Contains(issues[0].Message, "maximale Dateigröße") {
			t.Fatalf("%s over 25 MiB: got %+v", kind, issues)
		}
	}

	// Path-backed file over 25 MiB is rejected in Publish without hitting webhook.
	var called atomic.Bool
	srvConn, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.WriteHeader(http.StatusInternalServerError)
	})
	bigFile := filepath.Join(t.TempDir(), "too-big.bin")
	if err := os.WriteFile(bigFile, make([]byte, MaxFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := srvConn.Publish(context.Background(), acc, publish.PostContent{
		Text:  "too big file",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", Path: bigFile}},
	}, "k-big")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || !strings.Contains(err.Error(), "25 MiB") || called.Load() {
		t.Fatalf("path over 25 MiB: err=%v called=%v", err, called.Load())
	}
}

func TestPublishAttachmentAltTextTruncated(t *testing.T) {
	var (
		mu         sync.Mutex
		gotPayload map[string]any
	)
	c, acc := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("parse multipart: %v", err)
		}
		var pl map[string]any
		if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &pl); err != nil {
			t.Fatalf("payload_json: %v", err)
		}
		mu.Lock()
		gotPayload = pl
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"123","channel_id":"55","guild_id":"77"}`))
	})
	longAlt := strings.Repeat("ä", 1200)
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Alt-Text",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", AltText: longAlt, Data: []byte("PNG")}},
	}, "k"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	atts, ok := gotPayload["attachments"].([]any)
	if !ok || len(atts) != 1 {
		t.Fatalf("attachments=%v", gotPayload["attachments"])
	}
	att := atts[0].(map[string]any)
	desc, _ := att["description"].(string)
	if len([]rune(desc)) != maxAttachmentDescription {
		t.Fatalf("expected alt-text truncated to %d runes, got %d", maxAttachmentDescription, len([]rune(desc)))
	}
}

func TestPublishBotMediaOverLimitRejectedLocally(t *testing.T) {
	var called atomic.Bool
	c, acc := setupBot(t, Settings{GuildID: testGuildID, ChannelID: testChannelID}, func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.WriteHeader(http.StatusInternalServerError)
	})
	bigFile := filepath.Join(t.TempDir(), "too-big.bin")
	if err := os.WriteFile(bigFile, make([]byte, MaxFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "too big",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", Path: bigFile}},
	}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || !strings.Contains(err.Error(), "25 MiB") || called.Load() {
		t.Fatalf("err=%v called=%v", err, called.Load())
	}
}
