package publish

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaAttachmentHelpers(t *testing.T) {
	m := MediaAttachment{Kind: "image", MIMEType: "image/png", Data: []byte("png")}
	b, err := m.Bytes()
	if err != nil || string(b) != "png" {
		t.Fatalf("Bytes = %q %v", b, err)
	}
	if got := m.Filename(2); got != "media-2.png" {
		t.Fatalf("Filename = %q", got)
	}
	if got := (MediaAttachment{Kind: "audio"}).ContentType(); got != "audio/mpeg" {
		t.Fatalf("ContentType = %q", got)
	}

	tmp := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(tmp, []byte("mp4bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	mf := MediaAttachment{Kind: "video", Path: tmp}
	fb, err := mf.Bytes()
	if err != nil || string(fb) != "mp4bytes" {
		t.Fatalf("file Bytes = %q %v", fb, err)
	}
	if got := mf.Filename(0); got != "media-0.mp4" {
		t.Fatalf("file Filename = %q", got)
	}
}

func TestValidateMedia(t *testing.T) {
	caps := MediaCapabilities{MaxItems: 2, Kinds: []string{"image", "video"}, MaxImageBytes: 5}
	if issues := ValidateMedia(nil, caps); len(issues) != 0 {
		t.Fatalf("empty media issues: %v", issues)
	}
	if issues := ValidateMedia([]MediaAttachment{{Kind: "audio", Data: []byte("a")}}, caps); len(issues) != 1 || issues[0].Code != IssueMediaUnsupported {
		t.Fatalf("unsupported kind: %v", issues)
	}
	if issues := ValidateMedia([]MediaAttachment{{Kind: "image", Data: []byte("123456")}}, caps); len(issues) != 1 || issues[0].Code != IssueMediaInvalid {
		t.Fatalf("oversized: %v", issues)
	}
	if issues := ValidateMedia([]MediaAttachment{{Kind: "image"}, {Kind: "image"}, {Kind: "image"}}, caps); len(issues) != 1 || issues[0].Code != IssueTooManyMedia {
		t.Fatalf("too many: %v", issues)
	}
	if issues := ValidateMedia([]MediaAttachment{{Kind: "image"}}, MediaCapabilities{}); len(issues) != 1 || issues[0].Code != IssueMediaUnsupported {
		t.Fatalf("disabled: %v", issues)
	}
}

func TestMediaAttachmentBytesDropsOSPathAndFilenameSanitizesExt(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "secret-local-dir", "missing.png")
	_, err := (MediaAttachment{Kind: "image", Path: missing}).Bytes()
	if ErrorCode(err) != CodeInvalidContent {
		t.Fatalf("err=%v, want CodeInvalidContent", err)
	}
	if errors.Unwrap(err) != nil || strings.Contains(err.Error(), "secret-local-dir") {
		t.Fatalf("OS path leaked in Bytes() error: %v", err)
	}

	m := MediaAttachment{Kind: "image", MIMEType: "image/png", Path: "bad.a\"b"}
	if got := m.Filename(1); got != "media-1.png" {
		t.Fatalf("Filename unsafe ext = %q, want media-1.png", got)
	}
	m2 := MediaAttachment{Kind: "image", MIMEType: "image/jpeg", Path: "bad.a\nb"}
	if got := m2.Filename(3); got != "media-3.jpg" {
		t.Fatalf("Filename CRLF ext = %q, want media-3.jpg", got)
	}
}

func TestMediaAttachmentPublicURLPreservedAndOmittedFromJSON(t *testing.T) {
	const signedURL = "https://cdn.example.com/media/asset-1.jpg?exp=1700000300&sig=abc"
	m := MediaAttachment{
		Kind:      "image",
		MIMEType:  "image/jpeg",
		PublicURL: signedURL,
	}
	if m.PublicURL != signedURL {
		t.Fatalf("PublicURL = %q, want %q", m.PublicURL, signedURL)
	}
	pc := PostContent{Text: "hello", Media: []MediaAttachment{m}}
	if len(pc.Media) != 1 || pc.Media[0].PublicURL != signedURL {
		t.Fatalf("PostContent.Media PublicURL = %+v, want %q", pc.Media, signedURL)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(b), "cdn.example.com") || strings.Contains(strings.ToLower(string(b)), "publicurl") {
		t.Fatalf("PublicURL leaked into JSON: %s", b)
	}
}
