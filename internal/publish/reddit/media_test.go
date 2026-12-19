package reddit

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestMediaRejectedInValidateAndPublish(t *testing.T) {
	var called atomic.Bool
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.WriteHeader(http.StatusInternalServerError)
	})
	acc := defaultAccount(t)
	pc := publish.PostContent{
		Text:  "Titel\nText",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("png")}},
	}

	issues := f.c.Validate(pc)
	if len(issues) != 1 || issues[0].Code != publish.IssueMediaUnsupported {
		t.Fatalf("Validate issues = %+v", issues)
	}
	if !strings.Contains(issues[0].Message, "Reddit") || !strings.Contains(issues[0].Message, "Medienanhänge") {
		t.Fatalf("unexpected German message: %q", issues[0].Message)
	}

	issuesFor := f.c.ValidateFor(context.Background(), acc, pc)
	if len(issuesFor) != 1 || issuesFor[0].Code != publish.IssueMediaUnsupported {
		t.Fatalf("ValidateFor issues = %+v", issuesFor)
	}

	_, err := f.c.Publish(context.Background(), acc, pc, "reddit-media-1")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || publish.IsTransient(err) {
		t.Fatalf("expected permanent invalid content error, got %v", err)
	}
	if called.Load() {
		t.Fatal("Reddit API must not be called when media is attached")
	}

	// Empty media slice remains valid.
	if issues := f.c.Validate(publish.PostContent{Text: "Titel\nText", Media: []publish.MediaAttachment{}}); len(issues) != 0 {
		t.Fatalf("empty media should be valid, got %+v", issues)
	}
}
