package discord

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func boolPtr(b bool) *bool { return &b }

func TestParsePostOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		want    PostOptions
		wantErr bool
	}{
		{name: "empty", raw: "", want: PostOptions{}},
		{name: "whitespace", raw: "   \n\t ", want: PostOptions{}},
		{name: "null", raw: "null", want: PostOptions{}},
		{
			name: "top-level",
			raw:  `{"autoReactions":["🔥","🚀"],"voucherSlug":"launch-2026","showHelpButton":true,"showFeedbackButton":true,"ctaLabel":"Jetzt holen","threadTitle":"Diskussion","autoThread":true,"useEmbed":true,"forumTagIds":["123"]}`,
			want: PostOptions{
				UseEmbed:           boolPtr(true),
				CTALabel:           "Jetzt holen",
				ThreadTitle:        "Diskussion",
				AutoThread:         true,
				ForumTagIDs:        []string{"123"},
				AutoReactions:      []string{"🔥", "🚀"},
				VoucherSlug:        "launch-2026",
				ShowHelpButton:     true,
				ShowFeedbackButton: true,
			},
		},
		{
			name: "nested discord object",
			raw:  `{"mastodon":{"spoiler":"cw"},"discord":{"autoReactions":["🔥"],"voucherSlug":"vip_10","useEmbed":false}}`,
			want: PostOptions{
				UseEmbed:      boolPtr(false),
				AutoReactions: []string{"🔥"},
				VoucherSlug:   "vip_10",
			},
		},
		{
			name: "non-object discord key falls back to top-level",
			raw:  `{"discord":null,"autoReactions":["👍"]}`,
			want: PostOptions{AutoReactions: []string{"👍"}},
		},
		{
			name:    "invalid json",
			raw:     `{not-json`,
			wantErr: true,
		},
		{
			name:    "top-level array",
			raw:     `["🔥"]`,
			wantErr: true,
		},
		{
			name:    "wrong field type",
			raw:     `{"autoReactions":"🔥"}`,
			wantErr: true,
		},
		{
			name:    "nested wrong field type",
			raw:     `{"discord":{"showHelpButton":"yes"}}`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParsePostOptions(json.RawMessage(tc.raw))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil (opt=%+v)", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParsePostOptions(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestValidatePostOptions(t *testing.T) {
	t.Parallel()

	valid := PostOptions{
		AutoReactions: []string{"🔥", "👍", "🚀"},
		VoucherSlug:   "welcome-2026_v1",
		CTALabel:      strings.Repeat("ä", 80),
		ThreadTitle:   strings.Repeat("ö", 100),
	}
	if errs := ValidatePostOptions(valid); len(errs) != 0 {
		t.Fatalf("expected valid options, got %v", errs)
	}

	if errs := ValidatePostOptions(PostOptions{AutoReactions: make([]string, 11)}); len(errs) != 1 {
		t.Fatalf("expected 1 error for 11 reactions, got %v", errs)
	}

	for _, badSlug := range []string{"UPPER", "has space", "bad/slug", strings.Repeat("a", 65), "äöü"} {
		if errs := ValidatePostOptions(PostOptions{VoucherSlug: badSlug}); len(errs) != 1 {
			t.Fatalf("expected 1 error for slug %q, got %v", badSlug, errs)
		}
	}

	if errs := ValidatePostOptions(PostOptions{CTALabel: strings.Repeat("ä", 81)}); len(errs) != 1 {
		t.Fatalf("expected 1 error for CTALabel > 80 runes, got %v", errs)
	}
	if errs := ValidatePostOptions(PostOptions{ThreadTitle: strings.Repeat("ö", 101)}); len(errs) != 1 {
		t.Fatalf("expected 1 error for ThreadTitle > 100 runes, got %v", errs)
	}
}

func TestBuildInteractiveComponents(t *testing.T) {
	t.Parallel()

	if got := BuildInteractiveComponents("", "", PostOptions{}); got != nil {
		t.Fatalf("expected nil for empty inputs, got %+v", got)
	}

	if got := BuildInteractiveComponents("Klick", "javascript:alert(1)", PostOptions{}); got != nil {
		t.Fatalf("expected nil for non-http URL, got %+v", got)
	}

	// Fallback CTA label
	rows := BuildInteractiveComponents("", "https://example.com/post", PostOptions{})
	if len(rows) != 1 || rows[0].Type != 1 || len(rows[0].Components) != 1 {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	btn := rows[0].Components[0]
	if btn.Type != 2 || btn.Style != 5 || btn.Label != "Mehr erfahren" || btn.URL != "https://example.com/post" || btn.CustomID != "" {
		t.Fatalf("unexpected fallback CTA button: %+v", btn)
	}

	// All 4 interactive buttons in one row
	rows = BuildInteractiveComponents("Details", "https://example.com/deal", PostOptions{
		VoucherSlug:        "summer-20",
		ShowHelpButton:     true,
		ShowFeedbackButton: true,
	})
	if len(rows) != 1 || rows[0].Type != 1 || len(rows[0].Components) != 4 {
		t.Fatalf("expected 1 row with 4 buttons, got %+v", rows)
	}
	want := []ButtonComponent{
		{Type: 2, Style: 5, Label: "Details", URL: "https://example.com/deal"},
		{Type: 2, Style: 3, Label: "Gutschein holen", CustomID: "zc_community:voucher:summer-20"},
		{Type: 2, Style: 2, Label: "Hilfe", CustomID: "zc_community:help:general"},
		{Type: 2, Style: 2, Label: "Feedback", CustomID: "zc_community:feedback:post"},
	}
	if !reflect.DeepEqual(rows[0].Components, want) {
		t.Fatalf("buttons = %+v, want %+v", rows[0].Components, want)
	}
	if len(rows[0].Components) > maxActionRowButtons {
		t.Fatalf("exceeded Discord max action row button limit: %d", len(rows[0].Components))
	}

	// Invalid voucher slug is skipped
	rows = BuildInteractiveComponents("", "", PostOptions{VoucherSlug: "INVALID SLUG"})
	if rows != nil {
		t.Fatalf("expected invalid slug to produce nil components, got %+v", rows)
	}

	// Backward-compatible buildMessageComponents: no CTA label means no link button
	if got := buildMessageComponents(publish.PostContent{LinkURL: "https://example.com"}, Settings{}, PostOptions{}); got != nil {
		t.Fatalf("expected nil without CTA label or community buttons, got %+v", got)
	}
	gotHelpOnly := buildMessageComponents(publish.PostContent{LinkURL: "https://example.com"}, Settings{}, PostOptions{ShowHelpButton: true})
	if len(gotHelpOnly) != 1 || len(gotHelpOnly[0].Components) != 1 || gotHelpOnly[0].Components[0].CustomID != "zc_community:help:general" {
		t.Fatalf("unexpected help-only components: %+v", gotHelpOnly)
	}
}

func TestMergeAndApplyPostOptions(t *testing.T) {
	t.Parallel()

	base := PostOptions{
		UseEmbed:           boolPtr(true),
		CTALabel:           "Base CTA",
		AutoReactions:      []string{"🔥"},
		VoucherSlug:        "base-slug",
		ShowHelpButton:     true,
		ShowFeedbackButton: false,
	}
	override := PostOptions{
		UseEmbed:           boolPtr(false),
		CTALabel:           "Override CTA",
		AutoReactions:      []string{"👍"},
		ShowFeedbackButton: true,
	}
	merged := mergePostOptions(base, override)
	if merged.UseEmbed == nil || *merged.UseEmbed != false {
		t.Fatalf("UseEmbed not overridden: %+v", merged)
	}
	if merged.CTALabel != "Override CTA" || merged.VoucherSlug != "base-slug" || !merged.ShowHelpButton || !merged.ShowFeedbackButton {
		t.Fatalf("unexpected merged options: %+v", merged)
	}
	if !reflect.DeepEqual(merged.AutoReactions, []string{"👍"}) {
		t.Fatalf("unexpected AutoReactions: %+v", merged.AutoReactions)
	}

	st := applyPostOptions(Settings{UseEmbed: true, EmbedColor: "#112233", CTALabel: "Account CTA"}, merged)
	if st.UseEmbed || st.CTALabel != "Override CTA" || st.EmbedColor != "#112233" {
		t.Fatalf("unexpected settings after apply: %+v", st)
	}
}

type fakeReactionAdder struct {
	emojis []string
	err    error
}

func (f *fakeReactionAdder) AddReaction(_ context.Context, _, _, emoji string) error {
	f.emojis = append(f.emojis, emoji)
	return f.err
}

func TestAddAutoReactionsBestEffortAndDedupe(t *testing.T) {
	t.Parallel()

	c := New(Options{})
	ra := &fakeReactionAdder{err: errors.New("missing permissions")}
	c.addAutoReactions(context.Background(), ra, testChannelID, testMsgID, []string{"🔥", " ", "🔥", "🚀", "🚀"})

	want := []string{"🔥", "🚀"}
	if !reflect.DeepEqual(ra.emojis, want) {
		t.Fatalf("added emojis = %v, want %v", ra.emojis, want)
	}
}

func TestPublishBotWithDefaultCommunityOptions(t *testing.T) {
	var (
		mu         sync.Mutex
		gotPayload map[string]any
	)
	c, acc := setupBot(t, Settings{
		GuildID:     testGuildID,
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeText,
		UseEmbed:    false,
	}, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/channels/"+testChannelID+"/messages" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var pl map[string]any
		if err := json.NewDecoder(r.Body).Decode(&pl); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		mu.Lock()
		gotPayload = pl
		mu.Unlock()
		_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
	})
	c.defaultCommunityOptions = func(context.Context) PostOptions {
		return PostOptions{
			UseEmbed:           boolPtr(true),
			CTALabel:           "Zur Aktion",
			VoucherSlug:        "welcome-10",
			ShowHelpButton:     true,
			ShowFeedbackButton: true,
		}
	}

	res, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:    "Community Post\n\nJetzt teilnehmen.",
		LinkURL: "https://zenit.example/aktion",
	}, "k")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != testMsgID {
		t.Fatalf("ExternalID = %q, want %q", res.ExternalID, testMsgID)
	}

	mu.Lock()
	defer mu.Unlock()
	embeds, _ := gotPayload["embeds"].([]any)
	if len(embeds) != 1 {
		t.Fatalf("expected 1 embed from DefaultCommunityOptions, got %v", gotPayload["embeds"])
	}
	rows, _ := gotPayload["components"].([]any)
	if len(rows) != 1 {
		t.Fatalf("expected 1 action row, got %v", gotPayload["components"])
	}
	row := rows[0].(map[string]any)
	comps, _ := row["components"].([]any)
	if len(comps) != 4 {
		t.Fatalf("expected 4 buttons, got %v", comps)
	}
	voucherBtn := comps[1].(map[string]any)
	if voucherBtn["custom_id"] != "zc_community:voucher:welcome-10" {
		t.Fatalf("unexpected voucher button: %v", voucherBtn)
	}
}

func TestValidatePlatformOptions(t *testing.T) {
	t.Parallel()

	c := New(Options{})

	if issues := c.Validate(publish.PostContent{
		Text:            "Hallo",
		PlatformOptions: json.RawMessage(`{"discord":{"autoReactions":["🔥"],"voucherSlug":"ok-1"}}`),
	}); len(issues) != 0 {
		t.Fatalf("expected no issues for valid PlatformOptions, got %+v", issues)
	}

	if issues := c.Validate(publish.PostContent{
		Text:            "Hallo",
		PlatformOptions: json.RawMessage(`{invalid`),
	}); len(issues) != 1 || issues[0].Code != publish.CodeInvalidContent {
		t.Fatalf("expected 1 invalid content issue for malformed JSON, got %+v", issues)
	}

	if issues := c.Validate(publish.PostContent{
		Text:            "Hallo",
		PlatformOptions: json.RawMessage(`{"voucherSlug":"BAD SLUG","autoReactions":["1","2","3","4","5","6","7","8","9","10","11"]}`),
	}); len(issues) != 2 {
		t.Fatalf("expected 2 issues for bad slug and >10 reactions, got %+v", issues)
	}
}

func TestPublishBotPlatformOptionsOverrideAndAutoReactionsBestEffort(t *testing.T) {
	var (
		mu          sync.Mutex
		gotPayload  map[string]any
		reactionReq []string
	)
	c, acc := setupBot(t, Settings{
		GuildID:     testGuildID,
		ChannelID:   testChannelID,
		ChannelType: ChannelTypeText,
		UseEmbed:    false,
		CTALabel:    "Account CTA",
	}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/channels/"+testChannelID+"/messages":
			var pl map[string]any
			if err := json.NewDecoder(r.Body).Decode(&pl); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			mu.Lock()
			gotPayload = pl
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"` + testMsgID + `","channel_id":"` + testChannelID + `"}`))
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/reactions/"):
			mu.Lock()
			reactionReq = append(reactionReq, r.URL.EscapedPath())
			count := len(reactionReq)
			mu.Unlock()
			if count == 1 {
				// Simulate missing permission on first reaction; publish must still succeed.
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"Missing Permissions","code":50013}`))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c.defaultCommunityOptions = func(context.Context) PostOptions {
		return PostOptions{
			UseEmbed:       boolPtr(false),
			CTALabel:       "Default CTA",
			VoucherSlug:    "default-voucher",
			AutoReactions:  []string{"❤️"},
			ShowHelpButton: true,
		}
	}

	res, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:            "Launch\n\nJetzt ansehen.",
		LinkURL:         "https://zenit.example/launch",
		PlatformOptions: json.RawMessage(`{"discord":{"useEmbed":true,"ctaLabel":"Post CTA","voucherSlug":"post-voucher","autoReactions":["🔥","🔥","🚀"]}}`),
	}, "k")
	if err != nil {
		t.Fatalf("expected publish to succeed despite reaction error, got %v", err)
	}
	if res.ExternalID != testMsgID {
		t.Fatalf("ExternalID = %q, want %q", res.ExternalID, testMsgID)
	}

	mu.Lock()
	defer mu.Unlock()
	if embeds, _ := gotPayload["embeds"].([]any); len(embeds) != 1 {
		t.Fatalf("expected PostOptions useEmbed=true override, got %v", gotPayload["embeds"])
	}
	rows, _ := gotPayload["components"].([]any)
	if len(rows) != 1 {
		t.Fatalf("expected 1 action row, got %v", gotPayload["components"])
	}
	comps := rows[0].(map[string]any)["components"].([]any)
	if len(comps) != 3 {
		t.Fatalf("expected 3 buttons (CTA + voucher + inherited help), got %v", comps)
	}
	if comps[0].(map[string]any)["label"] != "Post CTA" {
		t.Fatalf("expected overridden CTA label, got %v", comps[0])
	}
	if comps[1].(map[string]any)["custom_id"] != "zc_community:voucher:post-voucher" {
		t.Fatalf("expected overridden voucher slug, got %v", comps[1])
	}
	if comps[2].(map[string]any)["custom_id"] != "zc_community:help:general" {
		t.Fatalf("expected inherited help button, got %v", comps[2])
	}
	if len(reactionReq) != 2 {
		t.Fatalf("expected 2 deduplicated reaction requests, got %d (%v)", len(reactionReq), reactionReq)
	}
}
