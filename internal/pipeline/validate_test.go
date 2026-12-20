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

type trackingAccountLimited struct {
	*publishtest.Fake
	remoteCalls int
	localCalls  int
}

func (c *trackingAccountLimited) CapabilitiesFor(context.Context, publish.Account) publish.Capabilities {
	c.remoteCalls++
	caps := c.Capabilities()
	caps.MaxLength = 10
	return caps
}

func (c *trackingAccountLimited) Validate(pc publish.PostContent) []publish.Issue {
	c.localCalls++
	return c.Fake.Validate(pc)
}

func (c *trackingAccountLimited) ValidateFor(context.Context, publish.Account, publish.PostContent) []publish.Issue {
	c.remoteCalls++
	return nil
}

func TestValidateLocalAndOptions(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	conn := &trackingAccountLimited{Fake: publishtest.New("mastodon")}
	conn.Caps = publish.Capabilities{DisplayName: "Mastodon", MaxLength: 500}
	svc, err := New(Options{Store: st, Jobs: &fakeJobs{st: st}, Config: testConfig(), Registry: publish.NewRegistry(conn)})
	if err != nil {
		t.Fatal(err)
	}
	idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "a"}
	if err := st.CreateIdea(ctx, idea); err != nil {
		t.Fatal(err)
	}
	badPost := &domain.Post{IdeaID: idea.ID, TargetURL: "relative/not-a-url"}
	if err := st.CreatePost(ctx, badPost); err != nil {
		t.Fatal(err)
	}
	acc := &domain.PlatformAccount{Platform: "mastodon", DisplayName: "a", Settings: json.RawMessage(`{}`)}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	d := &domain.PlatformDraft{PostID: badPost.ID, Platform: "mastodon", AccountID: &acc.ID, Text: "Hallo Welt"}

	// ValidateLocal must not call remote account-specific methods or query Post.
	ws := svc.ValidateLocal(ctx, d)
	if conn.remoteCalls != 0 {
		t.Fatalf("ValidateLocal made %d remote calls", conn.remoteCalls)
	}
	if conn.localCalls == 0 {
		t.Fatal("ValidateLocal did not call local Validate")
	}
	for _, w := range ws {
		if w.Code == publish.IssueLink {
			t.Fatalf("ValidateLocal queried store for post link: %+v", ws)
		}
	}

	// ValidateWithOptions with explicit Post checks link without querying store.
	svcNoStore := &Service{opts: Options{Config: testConfig(), Registry: publish.NewRegistry(conn)}}
	ws = svcNoStore.ValidateWithOptions(ctx, d, ValidateOptions{LocalOnly: true, Post: badPost, SkipStore: true})
	foundLink := false
	for _, w := range ws {
		if w.Code == publish.IssueLink {
			foundLink = true
		}
	}
	if !foundLink {
		t.Fatalf("expected missing-link warning with opts.Post, got %+v", ws)
	}
	if conn.remoteCalls != 0 {
		t.Fatalf("LocalOnly made %d remote calls", conn.remoteCalls)
	}
}

func TestValidateNilDraftAndDisallowedHashtagsMessage(t *testing.T) {
	ctx := context.Background()
	cfg := testConfig()
	svc := &Service{opts: Options{Config: cfg, Registry: testRegistry()}}

	if ws := svc.ValidateWithOptions(ctx, nil, ValidateOptions{LocalOnly: true, SkipStore: true}); ws == nil || len(ws) != 0 {
		t.Fatalf("ValidateWithOptions(nil) = %#v, want empty non-nil slice", ws)
	}

	// Force a platform rule where Allowed() is false despite Max > 0.
	p := cfg.PlatformsDoc
	r := p.Platforms["discord"]
	r.Hashtags.Max = 5
	r.Hashtags.Position = "none"
	p.Platforms["discord"] = r
	cfg.PlatformsDoc = p
	svc2 := &Service{opts: Options{Config: cfg, Registry: testRegistry()}}
	ws := svc2.ValidateLocal(ctx, &domain.PlatformDraft{Platform: "discord", Text: "Neu #Tag"})
	found := false
	for _, w := range ws {
		if w.Code == WarningTooManyHashtags {
			found = true
			if !strings.Contains(w.Message, "erlaubt sind 0.") {
				t.Fatalf("unexpected hashtag limit message: %q", w.Message)
			}
		}
	}
	if !found {
		t.Fatalf("expected %s warning, got %+v", WarningTooManyHashtags, ws)
	}
}

func TestValidateRuleMaxLengthPopulatesDisplayName(t *testing.T) {
	ctx := context.Background()
	cfg := testConfig()
	reg := testRegistry()
	svc := &Service{opts: Options{
		Config:   cfg,
		Registry: reg,
		Prompts:  &PromptBuilder{Registry: reg},
	}}
	// mastodon rule max length (400) < connector max length (500).
	longText := strings.Repeat("a", 410)
	ws := svc.ValidateLocal(ctx, &domain.PlatformDraft{Platform: "mastodon", Text: longText})
	found := false
	for _, w := range ws {
		if w.Code == publish.IssueTooLong {
			found = true
			if !strings.Contains(w.Message, "Mastodon") {
				t.Fatalf("expected platform DisplayName in message, got %q", w.Message)
			}
		}
	}
	if !found {
		t.Fatalf("expected %s warning, got %+v", publish.IssueTooLong, ws)
	}
}
