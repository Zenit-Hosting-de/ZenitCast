package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// accountLimited is a connector whose length limit comes from the account
// settings ({"maxLength": n}), like the Mastodon instance limit.
type accountLimited struct {
	*publishtest.Fake
	sawCredentials bool
}

func (c *accountLimited) CapabilitiesFor(_ context.Context, acc publish.Account) publish.Capabilities {
	caps := c.Capabilities()
	var st struct {
		MaxLength int `json:"maxLength"`
	}
	if acc.DecodeSettings(&st) == nil && st.MaxLength > 0 {
		caps.MaxLength = st.MaxLength
	}
	if len(acc.Credentials) > 0 {
		c.sawCredentials = true
	}
	return caps
}

func (c *accountLimited) ValidateFor(ctx context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	return publish.ValidateLength(pc.Render(), c.CapabilitiesFor(ctx, acc))
}

func TestValidateUsesAccountCapabilities(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	conn := &accountLimited{Fake: publishtest.New("mastodon")}
	conn.Caps = publish.Capabilities{DisplayName: "Mastodon", MaxLength: 500}
	svc, err := New(Options{Store: st, Jobs: &fakeJobs{st: st}, Config: testConfig(), Registry: publish.NewRegistry(conn)})
	if err != nil {
		t.Fatal(err)
	}
	small := &domain.PlatformAccount{Platform: "mastodon", DisplayName: "klein", Settings: json.RawMessage(`{"maxLength":100}`),
		CredentialsEnc: []byte("x"), Nonce: []byte("n"), KeyVersion: 1}
	if err := st.CreatePlatformAccount(ctx, small); err != nil {
		t.Fatal(err)
	}
	other := &domain.PlatformAccount{Platform: "discord", DisplayName: "fremd", Settings: json.RawMessage(`{"maxLength":10}`)}
	if err := st.CreatePlatformAccount(ctx, other); err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("a", 200) // within the rules (400) and the static limit (500)
	hasTooLong := func(ws []domain.Warning) bool {
		for _, w := range ws {
			if w.Code == publish.IssueTooLong {
				return true
			}
		}
		return false
	}

	d := &domain.PlatformDraft{Platform: "mastodon", Text: text}
	if ws := svc.Validate(ctx, d); hasTooLong(ws) {
		t.Fatalf("without account: %+v", ws)
	}
	d.AccountID = &small.ID
	ws := svc.Validate(ctx, d)
	if !hasTooLong(ws) {
		t.Fatalf("with account limit 100: %+v", ws)
	}
	if !strings.Contains(ws[0].Message, "100") {
		t.Fatalf("message should name the account limit: %+v", ws)
	}
	if conn.sawCredentials {
		t.Fatal("validation must not hand credentials to the connector")
	}
	// Unknown accounts and accounts of another platform fall back to the
	// static limits.
	missing := uuid.New()
	d.AccountID = &missing
	if ws := svc.Validate(ctx, d); hasTooLong(ws) {
		t.Fatalf("unknown account: %+v", ws)
	}
	d.AccountID = &other.ID
	if ws := svc.Validate(ctx, d); hasTooLong(ws) {
		t.Fatalf("account of another platform: %+v", ws)
	}
}

// A URL the model wrote that continues the target URL (trailing slash,
// sub-page, anchor) is replaced as a whole, so no leftover path ends up
// glued to the UTM parameters.
func TestCleanTextReplacesWholeURL(t *testing.T) {
	s := &Service{}
	const target = "https://zenit.de/vserver"
	const link = target + "?utm_source=mastodon&utm_medium=social"
	cases := []struct{ in, want string }{
		{"Alle Details: https://zenit.de/vserver – jetzt testen.", "Alle Details: {{link}} – jetzt testen."},
		{"Alle Details: https://zenit.de/vserver/ – jetzt testen.", "Alle Details: {{link}} – jetzt testen."},
		{"Preise: https://zenit.de/vserver/preise.", "Preise: {{link}}."},
		{"Mehr (https://zenit.de/vserver#faq)!", "Mehr ({{link}})!"},
		{"Hier: " + link + "&x=1 und " + target + "/", "Hier: {{link}} und"},
		{"Ohne Link.", "Ohne Link."},
	}
	for _, c := range cases {
		if got := s.cleanText(c.in, target, link); got != c.want {
			t.Errorf("cleanText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Hashtags the model wrote into the text count towards the platform's
// hashtag limit, together with the hashtags field.
func TestValidateCountsHashtagsInText(t *testing.T) {
	s := &Service{opts: Options{Config: testConfig(), Registry: testRegistry()}}
	tooMany := func(d *domain.PlatformDraft) bool {
		for _, w := range s.Validate(context.Background(), d) {
			if w.Code == WarningTooManyHashtags {
				return true
			}
		}
		return false
	}
	cases := []struct {
		d    domain.PlatformDraft
		want bool
	}{
		{domain.PlatformDraft{Platform: "discord", Text: "Neu: #Hosting und #Cloud"}, true},
		{domain.PlatformDraft{Platform: "discord", Text: "Platz #1, siehe https://e.org/#faq und a#b"}, false},
		{domain.PlatformDraft{Platform: "mastodon", Text: "#Hosting #Cloud", Hashtags: []string{"#Server"}}, true},
		{domain.PlatformDraft{Platform: "mastodon", Text: "#Hosting neu", Hashtags: []string{"#hosting", "#Cloud"}}, false},
		{domain.PlatformDraft{Platform: "mastodon", Text: "Neu", Hashtags: []string{"#A", "#B", "#C"}}, true},
		// Fullwidth "＃" starts a tag on Bluesky and Mastodon as well.
		{domain.PlatformDraft{Platform: "mastodon", Text: "Neu ＃Hosting ＃Cloud ＃Backup"}, true},
		{domain.PlatformDraft{Platform: "mastodon", Text: "＃Hosting #hosting ＃Cloud"}, false},
		{domain.PlatformDraft{Platform: "discord", Text: "Neu ＃Hosting"}, true},
	}
	for _, c := range cases {
		if got := tooMany(&c.d); got != c.want {
			t.Errorf("%s %q %v: too many = %v, want %v", c.d.Platform, c.d.Text, c.d.Hashtags, got, c.want)
		}
	}
}
