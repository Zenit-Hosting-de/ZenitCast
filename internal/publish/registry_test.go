package publish_test

import (
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/connectors"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

func TestRegistry(t *testing.T) {
	r := connectors.NewRegistry(connectors.Options{})
	want := []string{"bluesky", "discord", "linkedin", "mastodon", "meta", "reddit", "x"}
	got := r.Platforms()
	if len(got) != len(want) {
		t.Fatalf("platforms = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("platforms = %v", got)
		}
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
	if _, err := r.MustGet("nope"); err == nil || publish.IsTransient(err) {
		t.Fatalf("unknown platform: %v", err)
	}
	info := map[string]publish.PlatformInfo{}
	for _, i := range r.Info() {
		info[i.ID] = i
	}
	if info["discord"].Auth != publish.AuthWebhook || info["mastodon"].Capabilities.MaxLength != 500 || info["mastodon"].DisplayName != "Mastodon" {
		t.Fatalf("info = %+v", info)
	}
}
