package source

import (
	"os"
	"path/filepath"
	"testing"
)

// TestContextFeedExampleValidates keeps examples/context-feed/example.json
// valid against schema v1 and usable without skipped entries.
func TestContextFeedExampleValidates(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "examples", "context-feed", "example.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := NewContextFeed(HTTPOptions{}).ParseDocument(body)
	if err != nil {
		t.Fatalf("example.json: %v", err)
	}
	if len(doc.Items) == 0 || len(doc.Context) == 0 || doc.SkippedItems != 0 || doc.SkippedContext != 0 {
		t.Fatalf("example.json: %d items, %d context entries, skipped %d/%d",
			len(doc.Items), len(doc.Context), doc.SkippedItems, doc.SkippedContext)
	}
}
