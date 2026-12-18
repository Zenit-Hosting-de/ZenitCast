package x

import (
	"context"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestMediaValidationAndReject(t *testing.T) {
	c := New(Options{})
	pc := publish.PostContent{
		Text:  "Hallo X",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("PNG")}},
	}
	issues := c.Validate(pc)
	if len(issues) != 1 || issues[0].Code != publish.IssueMediaUnsupported {
		t.Fatalf("Validate = %+v", issues)
	}
	_, err := c.Publish(context.Background(), publish.Account{Platform: "x"}, pc, "")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("Publish err = %v", err)
	}
}
