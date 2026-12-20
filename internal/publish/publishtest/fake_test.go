package publishtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestFake(t *testing.T) {
	f := New("discord")
	f.Errors = []error{publish.Transient(publish.CodeServer, "down", nil)}
	ctx := context.Background()
	if _, err := f.Publish(ctx, publish.Account{}, publish.PostContent{Text: "x"}, "k"); !publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
	a, _ := f.Publish(ctx, publish.Account{}, publish.PostContent{Text: "x"}, "k")
	b, _ := f.Publish(ctx, publish.Account{}, publish.PostContent{Text: "x"}, "k")
	if a != b || f.Published() != 1 || len(f.Calls()) != 3 {
		t.Fatalf("a=%v b=%v published=%d calls=%d", a, b, f.Published(), len(f.Calls()))
	}
}

func TestFakeSaveStateUnlocksAndEmptyKeyMonotonic(t *testing.T) {
	f := New("bluesky")
	f.SaveStates = []json.RawMessage{json.RawMessage(`{"step":1}`)}
	var callsDuringSave int
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{
		Number: 1,
		SaveState: func(context.Context, json.RawMessage) error {
			// Must not deadlock against f.mu.
			callsDuringSave = len(f.Calls())
			return nil
		},
	})
	r1, err := f.Publish(ctx, publish.Account{}, publish.PostContent{Text: "one"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if callsDuringSave != 1 {
		t.Fatalf("callsDuringSave = %d, want 1", callsDuringSave)
	}
	r2, err := f.Publish(context.Background(), publish.Account{}, publish.PostContent{Text: "two"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if r1.ExternalID == r2.ExternalID {
		t.Fatalf("empty keys must produce distinct monotonic ExternalIDs, both got %q", r1.ExternalID)
	}
	if f.Published() != 0 {
		t.Fatalf("empty keys must not be stored in published map, got %d", f.Published())
	}
	r3, err := f.Publish(context.Background(), publish.Account{}, publish.PostContent{Text: "three"}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if r3.ExternalID == r1.ExternalID || r3.ExternalID == r2.ExternalID || f.Published() != 1 {
		t.Fatalf("r1=%v r2=%v r3=%v published=%d", r1, r2, r3, f.Published())
	}
}
