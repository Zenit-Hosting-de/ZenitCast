package publish_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/connectors"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

func TestRegistry(t *testing.T) {
	r := connectors.NewRegistry(connectors.Options{})
	want := []string{"bluesky", "discord", "linkedin", "mastodon", "meta", "reddit", "tiktok", "x", "youtube"}
	got := r.Platforms()
	if len(got) != len(want) {
		t.Fatalf("platforms = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("platforms = %v", got)
		}
	}
	for _, p := range want {
		if _, ok := r.Verifier(p); !ok {
			t.Fatalf("%s must implement ConnectionVerifier", p)
		}
		if _, ok := r.Refresher(p); !ok {
			t.Fatalf("%s must implement TokenRefresher", p)
		}
	}
	if _, ok := r.OAuth("mastodon"); !ok {
		t.Fatal("mastodon must support oauth")
	}
	if _, ok := r.OAuth("tiktok"); !ok {
		t.Fatal("tiktok must support oauth")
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
	if info["bluesky"].Auth != publish.AuthAppPassword {
		t.Fatalf("bluesky auth = %q", info["bluesky"].Auth)
	}
	if _, ok := r.AppPassword("bluesky"); !ok {
		t.Fatal("bluesky must support app passwords")
	}
	if _, ok := r.AppPassword("mastodon"); ok {
		t.Fatal("mastodon must not support app passwords")
	}
}

// limited reports the account's maxLength setting as its limit.
type limited struct{ *publishtest.Fake }

func (l limited) CapabilitiesFor(_ context.Context, acc publish.Account) publish.Capabilities {
	caps := l.Capabilities()
	var st struct {
		MaxLength int `json:"maxLength"`
	}
	_ = acc.DecodeSettings(&st)
	caps.MaxLength = st.MaxLength
	return caps
}

func (l limited) ValidateFor(_ context.Context, _ publish.Account, pc publish.PostContent) []publish.Issue {
	return l.Validate(pc)
}

func TestRegistryInfoFor(t *testing.T) {
	a := limited{publishtest.New("a")}
	a.Caps.MaxLength = 500
	b := limited{publishtest.New("b")}
	b.Caps.MaxLength = 300
	r := publish.NewRegistry(a, b)
	acc := &publish.Account{Platform: "a", Settings: json.RawMessage(`{"maxLength":1000}`)}
	got := map[string]int{}
	for _, i := range r.InfoFor(context.Background(), acc) {
		got[i.ID] = i.Capabilities.MaxLength
	}
	if got["a"] != 1000 || got["b"] != 300 {
		t.Fatalf("InfoFor = %v", got)
	}
	for _, i := range r.Info() {
		if i.ID == "a" && i.Capabilities.MaxLength != 500 {
			t.Fatalf("Info must be static: %+v", i)
		}
	}
}
