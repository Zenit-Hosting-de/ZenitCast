package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestCleanHashtagsAndCountHashtagsNormalization(t *testing.T) {
	s := &Service{opts: Options{Config: testConfig(), Registry: testRegistry()}}

	// cleanHashtags strips empty, whitespace, ASCII/fullwidth hash-only inputs,
	// normalizes fullwidth and spaced hashes, deduplicates case-insensitively,
	// and respects platform limits.
	got := s.cleanHashtags("mastodon", []string{
		"",
		"   ",
		"\t\n",
		"#",
		"###",
		"# #",
		"  #  #  ",
		"＃",
		"＃ #",
		"＃Hosting",
		"#hosting",
		"# #Hosting",
		"  Go Lang  ",
		"#Extra",
	})
	want := []string{"#Hosting", "#GoLang"}
	if !equalStrings(got, want) {
		t.Fatalf("cleanHashtags(mastodon) = %#v, want %#v", got, want)
	}

	// Nil input produces non-nil empty slice.
	if empty := s.cleanHashtags("mastodon", nil); empty == nil || len(empty) != 0 {
		t.Fatalf("cleanHashtags(nil) = %#v, want non-nil empty slice", empty)
	}

	// Platform forbidding hashtags always yields non-nil empty slice.
	if disc := s.cleanHashtags("discord", []string{"#Hosting", "＃Cloud"}); disc == nil || len(disc) != 0 {
		t.Fatalf("cleanHashtags(discord) = %#v, want non-nil empty slice", disc)
	}

	// countHashtags ignores empty, hash-only, fullwidth hash-only, and pure-number tags,
	// and deduplicates fullwidth vs ASCII hash tags.
	if n := countHashtags("Platz #1 und Test", []string{"", "   ", "#", "# #", "＃", "＃ #", "#1", "2026"}); n != 0 {
		t.Fatalf("countHashtags(empty/numeric) = %d, want 0", n)
	}
	if n := countHashtags("Neu #HOSTING", []string{"＃Hosting", "#hosting", "# #Hosting", "#Cloud"}); n != 2 {
		t.Fatalf("countHashtags(dedup) = %d, want 2", n)
	}

	// ValidateLocal must not emit too-many-hashtags on discord for empty/hash-only/numeric tags.
	d := &domain.PlatformDraft{
		Platform: "discord",
		Text:     "Ohne echte Hashtags, nur Platz #1",
		Hashtags: []string{"", "   ", "#", "# #", "＃", "#1"},
	}
	for _, w := range s.ValidateLocal(context.Background(), d) {
		if w.Code == WarningTooManyHashtags {
			t.Fatalf("unexpected %s warning for empty/numeric tags: %+v", WarningTooManyHashtags, w)
		}
	}
}

func TestCleanTextAndUTMLinkNormalization(t *testing.T) {
	s := &Service{opts: Options{Config: testConfig(), Registry: testRegistry()}}

	// Whitespace-only link or targetURL must never replace spaces in text with {{link}}.
	if got := s.cleanText("Hallo   Welt   hier", "   ", "\t "); got != "Hallo   Welt   hier" {
		t.Fatalf("cleanText whitespace URL corrupted text: %q", got)
	}
	// Unicode whitespace (NBSP, ideographic space) ends the matched URL.
	const target = "https://zenit.de/vserver"
	if got := s.cleanText("Details: "+target+"\u00a0und mehr", target, ""); got != "Details: {{link}}\u00a0und mehr" {
		t.Fatalf("cleanText NBSP boundary = %q", got)
	}
	if got := s.cleanText("Details: "+target+"\u3000mehr", target, ""); got != "Details: {{link}}\u3000mehr" {
		t.Fatalf("cleanText ideographic space boundary = %q", got)
	}

	// UTM normalization edge cases.
	for _, empty := range []string{"", "   ", "\t\n"} {
		got, err := BuildUTM(empty, "mastodon", "camp")
		if err != nil || got != "" {
			t.Fatalf("BuildUTM(%q) = %q, %v; want \"\", nil", empty, got, err)
		}
	}
	got, err := UTMBuilder{Medium: "   "}.Build("HTTPS://example.org/post?", "  ", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://example.org/post?utm_medium=social" {
		t.Fatalf("BuildUTM whitespace medium/platform/slug = %q, want https://example.org/post?utm_medium=social", got)
	}
	onlyOld, err := BuildUTM("https://example.org/p?utm_source=old&utm_campaign=old&&", "mastodon", "")
	if err != nil || onlyOld != "https://example.org/p?utm_source=mastodon&utm_medium=social" {
		t.Fatalf("BuildUTM strip old utm params = %q, %v", onlyOld, err)
	}

	// Whitespace-only LinkURL counts as missing link when post target URL is invalid.
	badPost := &domain.Post{TargetURL: "/relative/only"}
	ws := s.ValidateWithOptions(context.Background(), &domain.PlatformDraft{
		Platform: "mastodon",
		Text:     "Hallo",
		LinkURL:  "   ",
	}, ValidateOptions{LocalOnly: true, SkipStore: true, Post: badPost})
	foundLink := false
	for _, w := range ws {
		if w.Code == publish.IssueLink {
			foundLink = true
		}
	}
	if !foundLink {
		t.Fatalf("expected %s warning for whitespace-only LinkURL, got %+v", publish.IssueLink, ws)
	}
}

type hookValidateConnector struct {
	*publishtest.Fake
	mu      sync.Mutex
	onCheck func()
}

func (c *hookValidateConnector) Validate(pc publish.PostContent) []publish.Issue {
	c.mu.Lock()
	fn := c.onCheck
	c.onCheck = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
	return c.Fake.Validate(pc)
}

func TestRegenerateDraftWithMediaPreservesMediaAndHandlesStates(t *testing.T) {
	ctx := context.Background()

	t.Run("rejected draft with media forwards reject comment and preserves media and distinct warnings", func(t *testing.T) {
		f := newFixture(t)
		idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
		if err := f.st.CreateIdea(ctx, idea); err != nil {
			t.Fatal(err)
		}
		post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org/artikel"}
		if err := f.st.CreatePost(ctx, post); err != nil {
			t.Fatal(err)
		}
		media := []domain.MediaAttachment{
			{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/png", AltText: ""},
			{AssetID: uuid.New(), Kind: domain.MediaKindImage, MIMEType: "image/jpeg", AltText: "Serverrack"},
			{AssetID: uuid.New(), Kind: domain.MediaKindVideo, MIMEType: "video/mp4", AltText: "   "},
		}
		mediaRaw := mustMarshalMedia(t, media)
		d := &domain.PlatformDraft{
			PostID: post.ID, Platform: "mastodon", Text: "Alt {{link}}",
			LinkURL: "   ", Media: mediaRaw, Status: domain.DraftInReview, UpdatedBy: "alice",
		}
		if err := f.st.CreateDraft(ctx, d); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.opts.Review.Reject(ctx, d.ID, "rita", "Bitte sachlicher formulieren"); err != nil {
			t.Fatal(err)
		}
		jobRow, err := f.svc.Regenerate(ctx, d.ID, "", "alice")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(f.jobs.specs[len(f.jobs.specs)-1].Prompt, "Bitte sachlicher formulieren") {
			t.Fatalf("expected reject comment in rewrite prompt")
		}
		gotPrompt := f.jobs.specs[len(f.jobs.specs)-1].Prompt
		if !strings.Contains(gotPrompt, "Link: Setze genau einmal den Platzhalter {{link}}.") || strings.Contains(gotPrompt, "enthält keinen Link") {
			t.Fatalf("expected whitespace LinkURL to fall back to draftLink in prompt, got:\n%s", gotPrompt)
		}

		res := jobs.Result{Status: domain.JobDone, Adapter: "openai", JSON: json.RawMessage(`{"text":"Sachlicher Text {{link}}","hashtags":["＃Cloud","#cloud","# #"]}`)}
		job := f.finish(t, jobRow, res)
		if err := f.svc.HandleRewrite(ctx, job, res); err != nil {
			t.Fatal(err)
		}
		got, err := f.st.GetDraft(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != domain.DraftInReview || got.Adapter != "openai" {
			t.Fatalf("draft status=%s adapter=%s, want IN_REVIEW openai", got.Status, got.Adapter)
		}
		if !equalStrings(got.Hashtags, []string{"#Cloud"}) {
			t.Fatalf("hashtags = %#v, want [#Cloud]", got.Hashtags)
		}
		gotMedia := decodeDraftMedia(got.Media)
		if len(gotMedia) != 3 || gotMedia[0].AssetID != media[0].AssetID || gotMedia[1].AltText != "Serverrack" || gotMedia[2].AssetID != media[2].AssetID {
			t.Fatalf("media changed during rewrite: %+v", gotMedia)
		}
		altCount := 0
		for _, w := range got.Warnings {
			if w.Code == WarningMissingAltText {
				altCount++
			}
		}
		if altCount != 2 {
			t.Fatalf("missing-alt-text count = %d, want 2 (warnings=%+v)", altCount, got.Warnings)
		}
	})

	t.Run("scheduled draft with media rewritten withdraws approval and keeps media", func(t *testing.T) {
		f := newFixture(t)
		idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
		if err := f.st.CreateIdea(ctx, idea); err != nil {
			t.Fatal(err)
		}
		post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org/artikel"}
		if err := f.st.CreatePost(ctx, post); err != nil {
			t.Fatal(err)
		}
		mediaRaw := mustMarshalMedia(t, []domain.MediaAttachment{
			{AssetID: uuid.New(), Kind: domain.MediaKindVideo, MIMEType: "video/mp4", AltText: ""},
		})
		d := &domain.PlatformDraft{
			PostID: post.ID, Platform: "mastodon", Text: "Alt {{link}}",
			LinkURL: "https://example.org/artikel?utm_source=mastodon&utm_medium=social",
			Media:   mediaRaw, Status: domain.DraftInReview, UpdatedBy: "alice",
		}
		if err := f.st.CreateDraft(ctx, d); err != nil {
			t.Fatal(err)
		}
		jobRow, err := f.svc.Regenerate(ctx, d.ID, "neu", "alice")
		if err != nil {
			t.Fatal(err)
		}
		// While rewrite runs, draft is approved and scheduled.
		if _, err := f.svc.opts.Review.Approve(ctx, d.ID, "rita", "ok"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.opts.Review.MarkScheduled(ctx, d.ID, "rita", nil); err != nil {
			t.Fatal(err)
		}
		entry := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now().Add(time.Hour)}
		if err := f.st.CreateScheduleEntry(ctx, entry); err != nil {
			t.Fatal(err)
		}

		res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Neu {{link}}"}`)}
		job := f.finish(t, jobRow, res)
		if err := f.svc.HandleRewrite(ctx, job, res); err != nil {
			t.Fatal(err)
		}
		got, err := f.st.GetDraft(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != domain.DraftInReview || got.ApprovedVersion != nil || len(decodeDraftMedia(got.Media)) != 1 {
			t.Fatalf("unexpected draft after rewrite of scheduled draft: %+v", got)
		}
		e, err := f.st.GetScheduleEntry(ctx, entry.ID)
		if err != nil || e.Status != domain.ScheduleCancelled {
			t.Fatalf("schedule entry = %+v, %v; want CANCELLED", e, err)
		}
		altFound := false
		for _, w := range got.Warnings {
			if w.Code == WarningMissingAltText {
				altFound = true
			}
		}
		if !altFound {
			t.Fatalf("expected %s warning after rewrite, got %+v", WarningMissingAltText, got.Warnings)
		}
	})

	t.Run("concurrent media edit during HandleRewrite re-validates against latest cur.Media", func(t *testing.T) {
		st := storetest.New(t)
		fj := &fakeJobs{st: st}
		conn := &hookValidateConnector{Fake: publishtest.New("mastodon")}
		svc, err := New(Options{Store: st, Jobs: fj, Config: testConfig(), Registry: publish.NewRegistry(conn)})
		if err != nil {
			t.Fatal(err)
		}
		idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
		if err := st.CreateIdea(ctx, idea); err != nil {
			t.Fatal(err)
		}
		post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org/artikel"}
		if err := st.CreatePost(ctx, post); err != nil {
			t.Fatal(err)
		}
		d := &domain.PlatformDraft{
			PostID: post.ID, Platform: "mastodon", Text: "Alt {{link}}",
			LinkURL: "https://example.org/artikel?utm_source=mastodon&utm_medium=social",
			Status:  domain.DraftInReview, UpdatedBy: "alice",
		}
		if err := st.CreateDraft(ctx, d); err != nil {
			t.Fatal(err)
		}
		jobRow, err := svc.Regenerate(ctx, d.ID, "update", "alice")
		if err != nil {
			t.Fatal(err)
		}
		addedVideo := mustMarshalMedia(t, []domain.MediaAttachment{
			{AssetID: uuid.New(), Kind: domain.MediaKindVideo, MIMEType: "video/mp4", AltText: ""},
		})
		conn.onCheck = func() {
			if _, err := svc.opts.Review.Edit(ctx, d.ID, review.EditInput{Media: &addedVideo}, "bob"); err != nil {
				t.Errorf("concurrent media edit failed: %v", err)
			}
		}
		res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Neu nach Video {{link}}"}`)}
		if _, err := st.Pool().Exec(ctx, `UPDATE llm_job SET status = 'DONE' WHERE id = $1`, jobRow.ID); err != nil {
			t.Fatal(err)
		}
		job := *jobRow
		job.Status = domain.JobDone
		if err := svc.HandleRewrite(ctx, job, res); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetDraft(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		atts := decodeDraftMedia(got.Media)
		if len(atts) != 1 || atts[0].Kind != domain.MediaKindVideo {
			t.Fatalf("concurrently added video was lost: %+v", atts)
		}
		altFound := false
		for _, w := range got.Warnings {
			if w.Code == WarningMissingAltText && strings.Contains(w.Message, "Video") {
				altFound = true
			}
		}
		if !altFound {
			t.Fatalf("expected Video %s warning after concurrent edit, got %+v", WarningMissingAltText, got.Warnings)
		}
	})
}
