package publish_test

import (
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/connectors"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

func TestRegistry(t *testing.T) {
	r := connectors.NewRegistry(connectors.Options{})
	if got := r.Platforms(); len(got) != 2 || got[0] != "discord" || got[1] != "mastodon" {
		t.Fatalf("platforms = %v", got)
	}
	if _, ok := r.OAuth("mastodon"); !ok {
		t.Fatal("mastodon must support oauth")
	}
	if _, ok := r.OAuth("discord"); ok {
		t.Fatal("discord must not support oauth")
	}
	if err := r.Register(publishtest.New("discord")); err == nil {
		t.Fatal("duplicate registration must fail")
	}
	if _, err := r.MustGet("x"); err == nil || publish.IsTransient(err) {
		t.Fatalf("unknown platform: %v", err)
	}
	info := r.Info()
	if info[0].Auth != publish.AuthWebhook || info[1].Capabilities.MaxLength != 500 || info[1].DisplayName != "Mastodon" {
		t.Fatalf("info = %+v", info)
	}
}
