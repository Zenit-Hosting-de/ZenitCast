package publish

import (
	"os"
	"path/filepath"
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
