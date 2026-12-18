package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

var _ source.IdeaGenerator = (*Service)(nil)

// fakeJobs stores the job rows like jobs.Client does, without Redis.
type fakeJobs struct {
	st    *store.Store
	mu    sync.Mutex
	specs []jobs.Spec
	rows  []*domain.LLMJob
	fail  error // returned before any row is created
}

func (f *fakeJobs) EnqueueSpec(ctx context.Context, s jobs.Spec) (*domain.LLMJob, error) {
	if f.fail != nil {
		return nil, f.fail
	}
	corr, err := json.Marshal(s.Correlation)
	if err != nil {
		return nil, err
	}
	row := &domain.LLMJob{Task: s.Task, Status: domain.JobQueued, Strategy: "primary-fallback", Correlation: corr}
	if err := f.st.CreateLLMJob(ctx, row); err != nil {
		return nil, err
	}
	if s.BeforePublish != nil {
		if err := s.BeforePublish(ctx, row); err != nil {
			res, _ := json.Marshal(jobs.StoredResult{Error: err.Error()})
			if updated, uerr := f.st.UpdateLLMJobStatus(context.WithoutCancel(ctx), row.ID, domain.JobQueued, domain.JobFailed, res); uerr == nil {
				*row = *updated
			}
			return row, err
		}
	}
	f.mu.Lock()
	f.specs = append(f.specs, s)
	f.rows = append(f.rows, row)
	f.mu.Unlock()
	return row, nil
}

type registrar map[string]jobs.Handler

func (r registrar) Register(task string, h jobs.Handler) { r[task] = h }

type fixture struct {
	ctx  context.Context
	st   *store.Store
	jobs *fakeJobs
	svc  *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st := storetest.New(t)
	fj := &fakeJobs{st: st}
	svc, err := New(Options{Store: st, Jobs: fj, Config: testConfig(), Registry: testRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{ctx: context.Background(), st: st, jobs: fj, svc: svc}
}

func (f *fixture) source(t *testing.T, autoApprove bool) (*domain.Source, *domain.SourceItem, *domain.Campaign) {
	t.Helper()
	camp := &domain.Campaign{Slug: "fruehling-2026", Name: "Frühling", Active: true}
	if err := f.st.CreateCampaign(f.ctx, camp); err != nil {
		t.Fatal(err)
	}
	src := &domain.Source{Type: "rss", Name: "Blog", Config: json.RawMessage(`{"url":"https://example.org/feed"}`),
		Enabled: true, PollInterval: time.Hour, AutoGenerateIdeas: true, AutoApprove: autoApprove,
		DefaultCampaignID: &camp.ID, TargetPlatforms: []string{"mastodon", "discord"}}
	if err := f.st.CreateSource(f.ctx, src); err != nil {
		t.Fatal(err)
	}
	item := &domain.SourceItem{SourceID: src.ID, ExternalID: "a1", Title: "Neue Backup-Funktion",
		URL: "https://example.org/blog/backup?ref=feed", Summary: "Backups jetzt stündlich.", Fingerprint: uuid.NewString()}
	if _, err := f.st.InsertSourceItem(f.ctx, item); err != nil {
		t.Fatal(err)
	}
	return src, item, camp
}

func (f *fixture) finish(t *testing.T, row *domain.LLMJob, res jobs.Result) domain.LLMJob {
	t.Helper()
	res.JobID, res.Task = row.ID, row.Task
	if res.Status == "" {
		res.Status = domain.JobDone
	}
	job, err := f.st.UpdateLLMJobStatus(f.ctx, row.ID, domain.JobQueued, res.Status, nil)
	if err != nil {
		t.Fatal(err)
	}
	return *job
}

func TestIdeasFlow(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)
	reg := registrar{}
	f.svc.Register(reg)
	for _, task := range []string{"ideas", "drafts", "draft-variants", "rewrite"} {
		if reg[task] == nil {
			t.Fatalf("no handler for %s", task)
		}
	}

	row, err := f.svc.GenerateIdeas(f.ctx, *item)
	if err != nil {
		t.Fatal(err)
	}
	spec := f.jobs.specs[0]
	if spec.Task != domain.TaskIdeas || !spec.ExpectJSON || len(spec.Schema) == 0 {
		t.Fatalf("spec = %+v", spec)
	}
	for _, want := range []string{"Neue Backup-Funktion", "Frühling", "Mastodon, Discord", "schlage 3"} {
		if !strings.Contains(spec.Prompt, want) {
			t.Errorf("ideas prompt lacks %q", want)
		}
	}

	answer := json.RawMessage(`{"ideas":[{"title":"Stündliche Backups","angle":"Weniger Datenverlust"},` +
		`{"title":"stündliche backups","angle":"Duplikat"},{"title":"Wiederherstellen in 3 Klicks","angle":"Praxis","notes":"Screenshot"}]}`)
	job := f.finish(t, row, jobs.Result{Adapter: "claude", JSON: answer})
	res := jobs.Result{JobID: row.ID, Task: row.Task, Status: domain.JobDone, Adapter: "claude", JSON: answer}
	if err := reg["ideas"](f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.HandleIdeas(f.ctx, job, res); err != nil { // duplicate delivery
		t.Fatal(err)
	}
	ideas, err := f.st.ListIdeas(f.ctx, store.IdeaFilter{SourceItemID: &item.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(ideas) != 2 {
		t.Fatalf("got %d ideas, want 2", len(ideas))
	}
	for _, i := range ideas {
		if i.Status != domain.IdeaNew || i.Origin != domain.OriginLLM || i.LLMJobID == nil || *i.LLMJobID != row.ID ||
			i.CampaignID == nil || *i.CampaignID != camp.ID {
			t.Errorf("idea = %+v", i)
		}
	}

	// A failed job creates nothing.
	row2, _ := f.svc.GenerateIdeas(f.ctx, *item)
	job2 := f.finish(t, row2, jobs.Result{Status: domain.JobFailed, Error: "limit"})
	if err := f.svc.HandleIdeas(f.ctx, job2, jobs.Result{Status: domain.JobFailed}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) idea(t *testing.T, item *domain.SourceItem, camp *domain.Campaign) *domain.Idea {
	t.Helper()
	idea := &domain.Idea{SourceItemID: &item.ID, CampaignID: &camp.ID, Title: "Stündliche Backups",
		Angle: "Weniger Datenverlust", Status: domain.IdeaNew, Origin: domain.OriginLLM, CreatedBy: ActorPipeline}
	if err := f.st.CreateIdea(f.ctx, idea); err != nil {
		t.Fatal(err)
	}
	return idea
}

func TestAcceptAndDrafts(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)
	idea := f.idea(t, item, camp)

	if _, err := f.svc.AcceptIdea(f.ctx, idea.ID, []string{"myspace"}, false, "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown platform: %v", err)
	}
	ar, err := f.svc.AcceptIdea(f.ctx, idea.ID, nil, true, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(ar.JobIDs) != 2 || len(f.jobs.specs) != 2 {
		t.Fatalf("accept result = %+v", ar)
	}
	if _, err := f.svc.AcceptIdea(f.ctx, idea.ID, nil, true, "alice"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second accept: %v", err)
	}
	got, _ := f.st.GetIdea(f.ctx, idea.ID)
	if got.Status != domain.IdeaAccepted {
		t.Fatalf("idea status %s", got.Status)
	}
	post, err := f.st.GetPost(f.ctx, ar.PostID)
	if err != nil || post.TargetURL != item.URL || post.CampaignID == nil {
		t.Fatalf("post = %+v, %v", post, err)
	}
	var mastodonRow, discordRow *domain.LLMJob
	for i, s := range f.jobs.specs {
		if s.Task != domain.TaskDraftVariants {
			t.Fatalf("task = %s", s.Task)
		}
		var c DraftsCorrelation
		_ = json.Unmarshal(f.jobs.rows[i].Correlation, &c)
		switch c.Platform {
		case "mastodon":
			mastodonRow = f.jobs.rows[i]
			if !strings.Contains(s.Prompt, "zählt mit 23 Zeichen") {
				t.Error("mastodon prompt without link length")
			}
		case "discord":
			discordRow = f.jobs.rows[i]
		}
	}

	wantLink := "https://example.org/blog/backup?ref=feed&utm_source=mastodon&utm_medium=social&utm_campaign=fruehling-2026"
	res := jobs.Result{Status: domain.JobDone, Adapter: "claude", Variants: []jobs.Variant{
		{Adapter: "claude", JSON: json.RawMessage(`{"text":"Backups laufen jetzt stündlich. Mehr: {{link}}","hashtags":["Backup","#backup","Hosting","Extra"]}`)},
		{Adapter: "antigravity", JSON: json.RawMessage(`{"text":"Revolutionär: stündliche Backups! https://example.org/blog/backup?ref=feed"}`)},
		{Adapter: "broken", JSON: json.RawMessage(`{"nope":1}`)},
	}}
	job := f.finish(t, mastodonRow, res)
	if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	drafts, err := f.st.ListDraftsByPost(f.ctx, post.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(drafts) != 2 {
		t.Fatalf("got %d drafts, want 2", len(drafts))
	}
	d1, d2 := drafts[0], drafts[1]
	if d1.VariantNo != 1 || d2.VariantNo != 2 || !d1.Selected || d2.Selected {
		t.Errorf("variants: %d/%v %d/%v", d1.VariantNo, d1.Selected, d2.VariantNo, d2.Selected)
	}
	if d1.Adapter != "claude" || d2.Adapter != "antigravity" || d1.Status != domain.DraftInReview || d2.Status != domain.DraftInReview {
		t.Errorf("adapter/status: %s %s %s %s", d1.Adapter, d1.Status, d2.Adapter, d2.Status)
	}
	if d1.LinkURL != wantLink {
		t.Errorf("link = %s", d1.LinkURL)
	}
	if strings.Join(d1.Hashtags, " ") != "#Backup #Hosting" {
		t.Errorf("hashtags = %v", d1.Hashtags)
	}
	if len(d1.Warnings) != 0 {
		t.Errorf("unexpected warnings %v", d1.Warnings)
	}
	if !strings.Contains(d2.Text, "{{link}}") || strings.Contains(d2.Text, "example.org") {
		t.Errorf("literal link not replaced: %q", d2.Text)
	}
	if len(d2.Warnings) != 1 || d2.Warnings[0].Code != "forbidden-phrase" {
		t.Errorf("warnings = %v", d2.Warnings)
	}
	events, _ := f.st.ListReviewEvents(f.ctx, d1.ID)
	if len(events) != 1 || events[0].Action != review.ActionSubmit || events[0].Actor != ActorPipeline {
		t.Errorf("events = %+v", events)
	}

	// Discord: no link, no hashtags, long text warning from the rules.
	res = jobs.Result{Status: domain.JobDone, Adapter: "claude",
		JSON: json.RawMessage(`{"text":"` + strings.Repeat("a", 2100) + ` {{link}}","hashtags":["x"]}`)}
	job = f.finish(t, discordRow, res)
	if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	all, _ := f.st.ListDrafts(f.ctx, store.DraftFilter{Platform: "discord"})
	if len(all) != 1 {
		t.Fatalf("discord drafts = %d", len(all))
	}
	dd := all[0]
	if dd.LinkURL != "" || len(dd.Hashtags) != 0 || !dd.Selected {
		t.Errorf("discord draft = %+v", dd.PlatformDraft)
	}
	if len(dd.Warnings) == 0 || dd.Warnings[0].Code != "too-long" {
		t.Errorf("discord warnings = %v", dd.Warnings)
	}
	for _, w := range dd.Warnings {
		if w.Code == WarningTooManyHashtags {
			t.Errorf("hashtags the pipeline dropped still warn: %v", dd.Warnings)
		}
	}
}

func TestAutoApprove(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, true)
	idea := f.idea(t, item, camp)
	ar, err := f.svc.AcceptIdea(f.ctx, idea.ID, []string{"mastodon"}, false, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if f.jobs.specs[0].Task != domain.TaskDrafts {
		t.Fatalf("task = %s", f.jobs.specs[0].Task)
	}
	res := jobs.Result{Status: domain.JobDone, Adapter: "claude", Text: "```json\n{\"text\":\"Backups stündlich: {{link}}\"}\n```"}
	job := f.finish(t, f.jobs.rows[0], res)
	if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	drafts, _ := f.st.ListDraftsByPost(f.ctx, ar.PostID)
	if len(drafts) != 1 || drafts[0].Status != domain.DraftApproved || !review.IsApproved(&drafts[0]) {
		t.Fatalf("drafts = %+v", drafts)
	}
	events, _ := f.st.ListReviewEvents(f.ctx, drafts[0].ID)
	auto := 0
	for _, e := range events {
		if e.Actor == review.ActorAutoApprove && e.ToStatus == domain.DraftApproved {
			auto++
		}
	}
	if len(events) != 2 || auto != 1 {
		t.Errorf("events = %+v", events)
	}
}

func TestManualIdeaAndRegenerate(t *testing.T) {
	f := newFixture(t)
	if _, _, err := f.svc.CreateManualIdea(f.ctx, ManualIdeaInput{Title: " "}, "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty title: %v", err)
	}
	if _, _, err := f.svc.CreateManualIdea(f.ctx, ManualIdeaInput{Title: "x", TargetURL: "ftp://a"}, "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad url: %v", err)
	}
	idea, ar, err := f.svc.CreateManualIdea(f.ctx, ManualIdeaInput{Title: "Wartung am Sonntag", Angle: "Kurz informieren",
		TargetURL: "https://status.example.org", Platforms: []string{"mastodon"}}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if idea.Status != domain.IdeaAccepted || idea.Origin != domain.OriginManual || idea.CreatedBy != "alice" || len(ar.JobIDs) != 1 {
		t.Fatalf("idea = %+v, result = %+v", idea, ar)
	}
	res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Am Sonntag ist Wartung. {{link}}"}`)}
	job := f.finish(t, f.jobs.rows[0], res)
	if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	drafts, _ := f.st.ListDraftsByPost(f.ctx, ar.PostID)
	d := drafts[0]
	if d.LinkURL != "https://status.example.org?utm_source=mastodon&utm_medium=social" {
		t.Errorf("link = %s", d.LinkURL)
	}
	rv := review.New(f.st, review.Options{})
	if _, err := rv.Reject(f.ctx, d.ID, "bob", "Zu knapp"); err != nil {
		t.Fatal(err)
	}

	row, err := f.svc.Regenerate(f.ctx, d.ID, "Nenne die Uhrzeit", "bob")
	if err != nil {
		t.Fatal(err)
	}
	spec := f.jobs.specs[len(f.jobs.specs)-1]
	if spec.Task != domain.TaskRewrite || !strings.Contains(spec.Prompt, "Nenne die Uhrzeit") ||
		!strings.Contains(spec.Prompt, "Zu knapp") || !strings.Contains(spec.Prompt, "Am Sonntag ist Wartung.") {
		t.Errorf("rewrite prompt:\n%s", spec.Prompt)
	}
	// A second regenerate supersedes the first.
	row2, err := f.svc.Regenerate(f.ctx, d.ID, "Nenne die Uhrzeit", "bob")
	if err != nil {
		t.Fatal(err)
	}
	old := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Veraltet"}`)}
	if err := f.svc.HandleRewrite(f.ctx, f.finish(t, row, old), old); err != nil {
		t.Fatal(err)
	}
	cur, _ := f.st.GetDraft(f.ctx, d.ID)
	if cur.Text != d.Text {
		t.Fatalf("superseded result applied: %q", cur.Text)
	}
	res = jobs.Result{Status: domain.JobDone, Adapter: "antigravity", JSON: json.RawMessage(`{"text":"Am Sonntag von 2 bis 4 Uhr ist Wartung. {{link}}","hashtags":["Wartung"]}`)}
	job2 := f.finish(t, row2, res)
	if err := f.svc.HandleRewrite(f.ctx, job2, res); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.HandleRewrite(f.ctx, job2, res); err != nil {
		t.Fatal(err)
	}
	cur, _ = f.st.GetDraft(f.ctx, d.ID)
	if cur.Status != domain.DraftInReview || cur.Version != d.Version+1 || !strings.Contains(cur.Text, "2 bis 4 Uhr") ||
		cur.Adapter != "antigravity" || cur.LinkURL != d.LinkURL || strings.Join(cur.Hashtags, ",") != "#Wartung" {
		t.Fatalf("draft after rewrite = %+v", cur)
	}

	// Published drafts cannot be regenerated.
	if _, err := f.st.UpdateDraftStatus(f.ctx, d.ID, domain.DraftInReview, domain.DraftPublished, store.DraftStatusUpdate{By: "t"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Regenerate(f.ctx, d.ID, "", "bob"); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("regenerate published: %v", err)
	}
}

// A result without parsed JSON (plain-text answer) still yields the full
// answer object, hashtags included.
func TestAnswersFromPlainText(t *testing.T) {
	text := "Gern:\n{\"text\":\"Hallo {{link}}\",\"hashtags\":[\"#Backup\",\"Hosting\"]}"
	for _, res := range []jobs.Result{
		{Adapter: "fake", Text: text},
		{Adapter: "fake", Text: text, Variants: []jobs.Variant{{Adapter: "fake", Text: text}}},
	} {
		got := answers(res)
		if len(got) != 1 {
			t.Fatalf("answers = %v", got)
		}
		var ans draftAnswer
		if err := json.Unmarshal(got[0].JSON, &ans); err != nil || strings.Join(ans.Hashtags, " ") != "#Backup Hosting" {
			t.Fatalf("answer %s err=%v", got[0].JSON, err)
		}
	}
}

// Result handlers run at least once: a redelivery after a crash between the
// handler and marking the job handled runs them again for the same job.
// Running each handler twice must not create duplicate ideas or drafts nor
// apply a rewrite twice.
func TestResultHandlersIdempotent(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)

	// ideas
	row, err := f.svc.GenerateIdeas(f.ctx, *item)
	if err != nil {
		t.Fatal(err)
	}
	res := jobs.Result{Status: domain.JobDone, Adapter: "claude",
		JSON: json.RawMessage(`{"ideas":[{"title":"Eins"},{"title":"Zwei"}]}`)}
	job := f.finish(t, row, res)
	for range 2 {
		if err := f.svc.HandleIdeas(f.ctx, job, res); err != nil {
			t.Fatal(err)
		}
	}
	if ideas, _ := f.st.ListIdeas(f.ctx, store.IdeaFilter{SourceItemID: &item.ID}); len(ideas) != 2 {
		t.Fatalf("ideas after two runs = %d, want 2", len(ideas))
	}

	// drafts and draft-variants
	idea := f.idea(t, item, camp)
	ar, err := f.svc.AcceptIdea(f.ctx, idea.ID, []string{"mastodon"}, false, "alice")
	if err != nil {
		t.Fatal(err)
	}
	draftsRow := f.jobs.rows[len(f.jobs.rows)-1]
	res = jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Erster Entwurf {{link}}"}`)}
	draftsJob := f.finish(t, draftsRow, res)
	for range 2 {
		if err := f.svc.HandleDrafts(f.ctx, draftsJob, res); err != nil {
			t.Fatal(err)
		}
	}
	idea2 := f.idea(t, item, camp)
	ar2, err := f.svc.AcceptIdea(f.ctx, idea2.ID, []string{"mastodon"}, true, "alice")
	if err != nil {
		t.Fatal(err)
	}
	variantsRow := f.jobs.rows[len(f.jobs.rows)-1]
	if variantsRow.Task != domain.TaskDraftVariants {
		t.Fatalf("task = %s", variantsRow.Task)
	}
	vres := jobs.Result{Status: domain.JobDone, Adapter: "claude", Variants: []jobs.Variant{
		{Adapter: "claude", JSON: json.RawMessage(`{"text":"Variante A {{link}}"}`)},
		{Adapter: "antigravity", JSON: json.RawMessage(`{"text":"Variante B {{link}}"}`)},
	}}
	variantsJob := f.finish(t, variantsRow, vres)
	for range 2 {
		if err := f.svc.HandleDrafts(f.ctx, variantsJob, vres); err != nil {
			t.Fatal(err)
		}
	}
	countDrafts := func(postID uuid.UUID) []domain.PlatformDraft {
		t.Helper()
		ds, err := f.st.ListDraftsByPost(f.ctx, postID)
		if err != nil {
			t.Fatal(err)
		}
		return ds
	}
	if n := len(countDrafts(ar.PostID)); n != 1 {
		t.Fatalf("drafts after two runs = %d, want 1", n)
	}
	if n := len(countDrafts(ar2.PostID)); n != 2 {
		t.Fatalf("draft variants after two runs = %d, want 2", n)
	}

	// rewrite (regenerate)
	d := countDrafts(ar.PostID)[0]
	rewriteRow, err := f.svc.Regenerate(f.ctx, d.ID, "Kürzer", "bob")
	if err != nil {
		t.Fatal(err)
	}
	rres := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Kurz {{link}}"}`)}
	rewriteJob := f.finish(t, rewriteRow, rres)
	for range 2 {
		if err := f.svc.HandleRewrite(f.ctx, rewriteJob, rres); err != nil {
			t.Fatal(err)
		}
	}
	cur, err := f.st.GetDraft(f.ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Version != d.Version+1 || !strings.HasPrefix(cur.Text, "Kurz") {
		t.Fatalf("draft after two rewrite runs: version %d (was %d), text %q", cur.Version, d.Version, cur.Text)
	}
	events, _ := f.st.ListReviewEvents(f.ctx, d.ID)
	edits := 0
	for _, e := range events {
		if e.Action == review.ActionEdit {
			edits++
		}
	}
	if edits != 1 {
		t.Errorf("edit events after two rewrite runs = %d, want 1", edits)
	}

	// The drafts job runs again after its only draft was regenerated (twice),
	// which replaced the draft's llm_job_id: still no duplicate.
	row2, err := f.svc.Regenerate(f.ctx, d.ID, "", "bob")
	if err != nil {
		t.Fatal(err)
	}
	var corr RewriteCorrelation
	if err := json.Unmarshal(row2.Correlation, &corr); err != nil || corr.OriginJobID == nil || *corr.OriginJobID != draftsJob.ID {
		t.Fatalf("rewrite correlation = %+v, %v", corr, err)
	}
	if err := f.svc.HandleDrafts(f.ctx, draftsJob, res); err != nil {
		t.Fatal(err)
	}
	if n := len(countDrafts(ar.PostID)); n != 1 {
		t.Fatalf("drafts after rerun following a regenerate = %d, want 1", n)
	}
}

// The "link missing" warning of a post with an invalid target URL survives
// a regenerate (and any other re-validation).
func TestInvalidTargetURLWarningSurvivesRewrite(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)
	item2 := &domain.SourceItem{SourceID: item.SourceID, ExternalID: "rel", Title: "Relativ", URL: "/blog/relativ",
		Fingerprint: uuid.NewString()}
	if _, err := f.st.InsertSourceItem(f.ctx, item2); err != nil {
		t.Fatal(err)
	}
	idea := f.idea(t, item2, camp)
	if _, err := f.svc.AcceptIdea(f.ctx, idea.ID, []string{"mastodon"}, false, "alice"); err != nil {
		t.Fatal(err)
	}
	hasLinkWarning := func(d *domain.PlatformDraft) bool {
		for _, w := range d.Warnings {
			if w.Code == publish.IssueLink {
				return true
			}
		}
		return false
	}
	res := jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Neu im Blog. {{link}}"}`)}
	job := f.finish(t, f.jobs.rows[len(f.jobs.rows)-1], res)
	if err := f.svc.HandleDrafts(f.ctx, job, res); err != nil {
		t.Fatal(err)
	}
	var corr DraftsCorrelation
	_ = json.Unmarshal(job.Correlation, &corr)
	drafts, _ := f.st.ListDraftsByPost(f.ctx, corr.PostID)
	if len(drafts) != 1 || drafts[0].LinkURL != "" || !hasLinkWarning(&drafts[0]) {
		t.Fatalf("drafts = %+v", drafts)
	}
	row, err := f.svc.Regenerate(f.ctx, drafts[0].ID, "Kürzer", "bob")
	if err != nil {
		t.Fatal(err)
	}
	res = jobs.Result{Status: domain.JobDone, Adapter: "claude", JSON: json.RawMessage(`{"text":"Neu. {{link}}"}`)}
	if err := f.svc.HandleRewrite(f.ctx, f.finish(t, row, res), res); err != nil {
		t.Fatal(err)
	}
	cur, _ := f.st.GetDraft(f.ctx, drafts[0].ID)
	if cur.Text != "Neu. {{link}}" || !hasLinkWarning(cur) {
		t.Fatalf("draft after rewrite = %+v", cur)
	}
	if n := len(cur.Warnings); n != 1 {
		t.Errorf("warnings = %+v", cur.Warnings)
	}
}

func TestAcceptWithoutJobsKeepsIdeaNew(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)
	idea := f.idea(t, item, camp)
	f.jobs.fail = jobs.ErrNoAdapters

	if _, err := f.svc.AcceptIdea(f.ctx, idea.ID, nil, false, "alice"); !errors.Is(err, jobs.ErrNoAdapters) {
		t.Fatalf("accept: %v", err)
	}
	got, err := f.st.GetIdea(f.ctx, idea.ID)
	if err != nil || got.Status != domain.IdeaNew {
		t.Fatalf("idea = %+v, %v", got, err)
	}
	if posts, _ := f.st.ListPostsByIdea(f.ctx, idea.ID); len(posts) != 0 {
		t.Fatalf("posts = %+v", posts)
	}

	// After fixing the configuration the idea can be accepted.
	f.jobs.fail = nil
	ar, err := f.svc.AcceptIdea(f.ctx, idea.ID, nil, false, "alice")
	if err != nil || len(ar.JobIDs) != 2 {
		t.Fatalf("retry accept = %+v, %v", ar, err)
	}
}

func TestManualIdeaWithoutJobsIsNotKept(t *testing.T) {
	f := newFixture(t)
	f.jobs.fail = jobs.ErrNoAdapters

	idea, _, err := f.svc.CreateManualIdea(f.ctx, ManualIdeaInput{Title: "Ohne Adapter"}, "alice")
	if !errors.Is(err, jobs.ErrNoAdapters) || idea != nil {
		t.Fatalf("create = %+v, %v", idea, err)
	}
	ideas, err := f.st.ListIdeas(f.ctx, store.IdeaFilter{})
	if err != nil || len(ideas) != 0 {
		t.Fatalf("ideas = %+v, %v", ideas, err)
	}
}

// pauseInsertPost holds INSERT INTO post until release is closed.
type pauseInsertPost struct {
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *pauseInsertPost) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(strings.TrimSpace(data.SQL), "INSERT INTO post") {
		p.once.Do(func() { close(p.reached) })
		<-p.release
	}
	return ctx
}

func (p *pauseInsertPost) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Accepting an idea while its campaign is deleted must not deadlock: the
// delete locks the campaign and then (ON DELETE SET NULL) the idea, so the
// accept must not lock the idea before the campaign.
func TestAcceptIdeaConcurrentCampaignDeleteNoDeadlock(t *testing.T) {
	ctx := context.Background()
	plain, url := storetest.NewUnmigrated(t)
	if err := plain.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pause := &pauseInsertPost{reached: make(chan struct{}), release: make(chan struct{})}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Tracer = pause
	traced, err := store.OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	svc, err := New(Options{Store: traced, Jobs: &fakeJobs{st: traced}, Config: testConfig(), Registry: testRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{ctx: ctx, st: plain}
	_, item, camp := f.source(t, false)
	idea := f.idea(t, item, camp)

	acceptErr := make(chan error, 1)
	go func() {
		_, err := svc.AcceptIdea(ctx, idea.ID, []string{"mastodon"}, false, "alice")
		acceptErr <- err
	}()
	// Let the delete start once the accept is about to insert the post (or
	// right away if the accept does not get there first) and wait until it
	// blocks on a lock held by the accept transaction.
	select {
	case <-pause.reached:
	case err := <-acceptErr:
		t.Fatalf("accept finished early: %v", err)
	}
	deleteErr := make(chan error, 1)
	go func() { deleteErr <- plain.DeleteCampaign(ctx, camp.ID) }()
	mon, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer mon.Close(ctx)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := mon.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND query LIKE 'DELETE FROM campaign%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("campaign delete did not block")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(pause.release)
	for _, err := range []error{<-acceptErr, <-deleteErr} {
		if err != nil {
			t.Fatalf("concurrent accept/delete: %v", err)
		}
	}
}

// A disabled platform never gets drafts: explicit requests are refused,
// disabled target platforms of the source are skipped and reported.
func TestDisabledPlatformsAreSkipped(t *testing.T) {
	f := newFixture(t)
	src, item, camp := f.source(t, false)
	src.TargetPlatforms = []string{"mastodon", "x"}
	if err := f.st.UpdateSource(f.ctx, src); err != nil {
		t.Fatal(err)
	}

	if _, err := f.svc.AcceptIdea(f.ctx, f.idea(t, item, camp).ID, []string{"x"}, false, "alice"); !errors.Is(err, ErrInvalidInput) ||
		!strings.Contains(err.Error(), "deaktiviert") {
		t.Fatalf("explicit disabled platform: %v", err)
	}
	if _, _, err := f.svc.CreateManualIdea(f.ctx, ManualIdeaInput{Title: "Wartung", Platforms: []string{"x"}}, "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("manual idea on disabled platform: %v", err)
	}

	res, err := f.svc.AcceptIdea(f.ctx, f.idea(t, item, camp).ID, nil, false, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.JobIDs) != 1 || len(res.SkippedPlatforms) != 1 || res.SkippedPlatforms[0] != "x" {
		t.Fatalf("accept with source targets = %+v", res)
	}
	for _, sp := range f.jobs.specs {
		if strings.Contains(string(mustJSON(t, sp.Correlation)), `"platform":"x"`) {
			t.Fatalf("job for disabled platform: %+v", sp.Correlation)
		}
	}

	// Only disabled targets: nothing is accepted.
	src.TargetPlatforms = []string{"x"}
	if err := f.st.UpdateSource(f.ctx, src); err != nil {
		t.Fatal(err)
	}
	idea := f.idea(t, item, camp)
	if _, err := f.svc.AcceptIdea(f.ctx, idea.ID, nil, false, "alice"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("only disabled targets: %v", err)
	}
	if got, _ := f.st.GetIdea(f.ctx, idea.ID); got.Status != domain.IdeaNew {
		t.Fatalf("idea status %s", got.Status)
	}

	// A draft of a disabled platform carries a visible warning.
	ws := f.svc.Validate(f.ctx, &domain.PlatformDraft{Platform: "x", Text: "Hallo"})
	found := false
	for _, w := range ws {
		found = found || w.Code == WarningPlatformDisabled
	}
	if !found {
		t.Fatalf("warnings = %+v", ws)
	}
	for _, w := range f.svc.Validate(f.ctx, &domain.PlatformDraft{Platform: "mastodon", Text: "Hallo"}) {
		if w.Code == WarningPlatformDisabled {
			t.Fatal("warning on an enabled platform")
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A slug change that runs while a drafts job result is stored makes the
// result wait and the drafts carry the new slug, so no draft keeps a
// tracking link with a slug the campaign no longer has.
func TestDraftsWaitForSlugChangeAndUseNewSlug(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)
	idea := f.idea(t, item, camp)
	ar, err := f.svc.AcceptIdea(f.ctx, idea.ID, []string{"mastodon"}, false, "alice")
	if err != nil {
		t.Fatal(err)
	}
	res := jobs.Result{Status: domain.JobDone, Adapter: "claude", Variants: []jobs.Variant{
		{Adapter: "claude", JSON: json.RawMessage(`{"text":"Backups laufen jetzt stündlich. Mehr: {{link}}"}`)}}}
	job := f.finish(t, f.jobs.rows[0], res)

	locked, release := make(chan struct{}), make(chan struct{})
	slugErr := make(chan error, 1)
	go func() {
		slugErr <- f.st.WithTx(f.ctx, func(q *store.Store) error {
			c, err := q.GetCampaignForUpdate(f.ctx, camp.ID)
			if err != nil {
				return err
			}
			close(locked)
			<-release
			c.Slug = "sommer-2026"
			return q.UpdateCampaign(f.ctx, c)
		})
	}()
	<-locked
	done := make(chan error, 1)
	go func() { done <- f.svc.HandleDrafts(f.ctx, job, res) }()
	select {
	case err := <-done:
		close(release)
		<-slugErr
		t.Fatalf("drafts were stored while the slug change held the campaign: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-slugErr; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	drafts, err := f.st.ListDraftsByPost(f.ctx, ar.PostID)
	if err != nil || len(drafts) != 1 {
		t.Fatalf("drafts = %+v, %v", drafts, err)
	}
	if !strings.Contains(drafts[0].LinkURL, "utm_campaign=sommer-2026") {
		t.Fatalf("link = %q, want the new slug", drafts[0].LinkURL)
	}
}

type orderCheckEnqueuer struct {
	st           *store.Store
	draftID      uuid.UUID
	draftJobSeen *uuid.UUID
}

func (o *orderCheckEnqueuer) EnqueueSpec(ctx context.Context, s jobs.Spec) (*domain.LLMJob, error) {
	corr, err := json.Marshal(s.Correlation)
	if err != nil {
		return nil, err
	}
	row := &domain.LLMJob{Task: s.Task, Status: domain.JobQueued, Strategy: "primary-fallback", Correlation: corr}
	if err := o.st.CreateLLMJob(ctx, row); err != nil {
		return nil, err
	}
	if s.BeforePublish != nil {
		if err := s.BeforePublish(ctx, row); err != nil {
			return row, err
		}
	}
	// Simulate publish time: draft.llm_job_id must already point to row.ID.
	d, err := o.st.GetDraft(ctx, o.draftID)
	if err != nil {
		return row, err
	}
	o.draftJobSeen = d.LLMJobID
	return row, nil
}

func TestRegenerateSetsDraftJobBeforePublish(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	idea := &domain.Idea{Title: "I", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "a"}
	if err := st.CreateIdea(ctx, idea); err != nil {
		t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://example.org"}
	if err := st.CreatePost(ctx, post); err != nil {
		t.Fatal(err)
	}
	d := &domain.PlatformDraft{PostID: post.ID, Platform: "mastodon", Text: "alt", Status: domain.DraftInReview, UpdatedBy: "a"}
	if err := st.CreateDraft(ctx, d); err != nil {
		t.Fatal(err)
	}
	enq := &orderCheckEnqueuer{st: st, draftID: d.ID}
	svc, err := New(Options{Store: st, Jobs: enq, Config: testConfig(), Registry: testRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	job, err := svc.Regenerate(ctx, d.ID, "kürzer", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if enq.draftJobSeen == nil || *enq.draftJobSeen != job.ID {
		t.Fatalf("draft llm_job_id at publish time = %v, want %s", enq.draftJobSeen, job.ID)
	}
}
