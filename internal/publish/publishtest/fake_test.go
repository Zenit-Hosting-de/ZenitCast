package publishtest

import (
	"context"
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
