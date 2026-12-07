package pipeline

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func TestCreateManualIdeaValidation(t *testing.T) {
	f := newFixture(t)
	missing := uuid.New()
	tests := []struct {
		name     string
		in       ManualIdeaInput
		wantPath string
	}{
		{"blank title", ManualIdeaInput{Title: " \t\n"}, "title"},
		{"title 201 runes", ManualIdeaInput{Title: strings.Repeat("ü", 201)}, "title"},
		{"relative url", ManualIdeaInput{Title: "x", TargetURL: "/blog/a"}, "targetUrl"},
		{"url without host", ManualIdeaInput{Title: "x", TargetURL: "https://"}, "targetUrl"},
		{"javascript url", ManualIdeaInput{Title: "x", TargetURL: "javascript:alert(1)"}, "targetUrl"},
		{"mailto url", ManualIdeaInput{Title: "x", TargetURL: "mailto:a@example.org"}, "targetUrl"},
		{"unknown campaign", ManualIdeaInput{Title: "x", CampaignID: &missing}, "campaignId"},
		{"unknown platform", ManualIdeaInput{Title: "x", Platforms: []string{"mastodon", "myspace"}}, "platforms.1"},
		{"only blank platforms", ManualIdeaInput{Title: "x", Platforms: []string{" ", ""}}, "platforms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idea, res, err := f.svc.CreateManualIdea(f.ctx, tt.in, "alice")
			var ie *InputError
			if !errors.As(err, &ie) || !errors.Is(err, ErrInvalidInput) || ie.Path != tt.wantPath {
				t.Fatalf("err = %v, want InputError at %q", err, tt.wantPath)
			}
			if idea != nil || res != nil {
				t.Fatalf("idea = %+v, res = %+v on validation error", idea, res)
			}
		})
	}
	// Nothing was stored and nothing enqueued.
	if ideas, err := f.st.ListIdeas(f.ctx, store.IdeaFilter{}); err != nil || len(ideas) != 0 {
		t.Fatalf("ideas after validation errors = %d, %v", len(ideas), err)
	}
	if len(f.jobs.specs) != 0 {
		t.Fatalf("jobs enqueued on validation errors: %d", len(f.jobs.specs))
	}
}

func TestCreateManualIdeaDefaults(t *testing.T) {
	f := newFixture(t)
	_, _, camp := f.source(t, false)
	// 200 multi-byte runes are allowed; title and URL are trimmed; an empty
	// actor becomes the pipeline; duplicate platforms are dropped.
	title := strings.Repeat("ü", 200)
	idea, ar, err := f.svc.CreateManualIdea(f.ctx, ManualIdeaInput{Title: "  " + title + "  ", TargetURL: " https://example.org/a ",
		CampaignID: &camp.ID, Platforms: []string{"mastodon", " mastodon "}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if idea.Title != title || idea.CreatedBy != ActorPipeline || idea.CampaignID == nil || *idea.CampaignID != camp.ID {
		t.Fatalf("idea = %+v", idea)
	}
	if len(ar.JobIDs) != 1 {
		t.Fatalf("jobs = %v", ar.JobIDs)
	}
	post, err := f.st.GetPost(f.ctx, ar.PostID)
	if err != nil || post.TargetURL != "https://example.org/a" || post.IdeaID != idea.ID {
		t.Fatalf("post = %+v, %v", post, err)
	}
	// Without platforms all enabled platforms are used (x is disabled).
	_, ar, err = f.svc.CreateManualIdea(f.ctx, ManualIdeaInput{Title: "Alle"}, "alice")
	if err != nil || len(ar.JobIDs) != 2 {
		t.Fatalf("default platforms: %+v, %v", ar, err)
	}
}

func TestDiscardIdea(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)
	newIdea := f.idea(t, item, camp)
	accepted := f.idea(t, item, camp)
	if _, err := f.st.UpdateIdeaStatus(f.ctx, accepted.ID, domain.IdeaNew, domain.IdeaAccepted); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		id      uuid.UUID
		wantErr error
	}{
		{"new idea", newIdea.ID, nil},
		{"already discarded", newIdea.ID, ErrIdeaState},
		{"accepted idea", accepted.ID, ErrIdeaState},
		{"unknown idea", uuid.New(), store.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.svc.DiscardIdea(f.ctx, tt.id)
			if tt.wantErr == nil {
				if err != nil || got.Status != domain.IdeaDiscarded {
					t.Fatalf("discard = %+v, %v", got, err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) || got != nil {
				t.Fatalf("discard = %+v, %v, want %v", got, err, tt.wantErr)
			}
		})
	}
	// ErrIdeaState is a conflict (409) and never a not-found.
	if _, err := f.svc.DiscardIdea(f.ctx, accepted.ID); !errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		t.Fatalf("discard accepted = %v", err)
	}
	cur, _ := f.st.GetIdea(f.ctx, accepted.ID)
	if cur.Status != domain.IdeaAccepted {
		t.Fatalf("accepted idea changed to %s", cur.Status)
	}
}

func TestAcceptIdeaStatesAndMissingReferences(t *testing.T) {
	f := newFixture(t)
	_, item, camp := f.source(t, false)

	if _, err := f.svc.AcceptIdea(f.ctx, uuid.New(), nil, false, "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown idea: %v", err)
	}
	discarded := f.idea(t, item, camp)
	if _, err := f.svc.DiscardIdea(f.ctx, discarded.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AcceptIdea(f.ctx, discarded.ID, nil, false, "alice"); !errors.Is(err, ErrIdeaState) {
		t.Fatalf("discarded idea: %v", err)
	}

	// An idea without source item (and a campaign deleted in between) is
	// accepted with an empty target URL, no campaign and all enabled
	// platforms.
	camp2 := &domain.Campaign{Slug: "weg", Name: "Weg", Active: true}
	if err := f.st.CreateCampaign(f.ctx, camp2); err != nil {
		t.Fatal(err)
	}
	orphan := &domain.Idea{CampaignID: &camp2.ID, Title: "Ohne Quelle", Status: domain.IdeaNew,
		Origin: domain.OriginLLM, CreatedBy: ActorPipeline}
	if err := f.st.CreateIdea(f.ctx, orphan); err != nil {
		t.Fatal(err)
	}
	if err := f.st.DeleteCampaign(f.ctx, camp2.ID); err != nil {
		t.Fatal(err)
	}
	ar, err := f.svc.AcceptIdea(f.ctx, orphan.ID, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	post, err := f.st.GetPost(f.ctx, ar.PostID)
	if err != nil || post.TargetURL != "" || post.CampaignID != nil || len(ar.JobIDs) != 2 {
		t.Fatalf("post = %+v, result = %+v, %v", post, ar, err)
	}
}

func TestHandleIdeasIgnoresUnusableResults(t *testing.T) {
	f := newFixture(t)
	_, item, _ := f.source(t, false)
	good := json.RawMessage(`{"ideas":[{"title":"Eins"}]}`)
	corr := func(c IdeasCorrelation) json.RawMessage {
		b, _ := json.Marshal(c)
		return b
	}
	gone := uuid.New()
	tests := []struct {
		name string
		corr json.RawMessage
		res  jobs.Result
	}{
		{"failed job", corr(IdeasCorrelation{SourceItemID: item.ID}), jobs.Result{Status: domain.JobFailed, JSON: good}},
		{"malformed correlation", json.RawMessage(`{`), jobs.Result{Status: domain.JobDone, JSON: good}},
		{"correlation without item", corr(IdeasCorrelation{}), jobs.Result{Status: domain.JobDone, JSON: good}},
		{"answer not matching schema", corr(IdeasCorrelation{SourceItemID: item.ID}),
			jobs.Result{Status: domain.JobDone, JSON: json.RawMessage(`{"ideas":"nope"}`)}},
		{"only blank titles", corr(IdeasCorrelation{SourceItemID: item.ID}),
			jobs.Result{Status: domain.JobDone, JSON: json.RawMessage(`{"ideas":[{"title":"  "},{"title":""}]}`)}},
		{"source item gone", corr(IdeasCorrelation{SourceItemID: gone}), jobs.Result{Status: domain.JobDone, JSON: good}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := domain.LLMJob{ID: uuid.New(), Task: domain.TaskIdeas, Correlation: tt.corr}
			if err := f.svc.HandleIdeas(f.ctx, job, tt.res); err != nil {
				t.Fatalf("HandleIdeas = %v (a permanent problem must not be retried)", err)
			}
		})
	}
	if ideas, _ := f.st.ListIdeas(f.ctx, store.IdeaFilter{}); len(ideas) != 0 {
		t.Fatalf("ideas created from unusable results: %+v", ideas)
	}

	// A deleted campaign drops the campaign from the ideas but keeps them;
	// long titles are truncated to 200 runes.
	camp2 := &domain.Campaign{Slug: "alt", Name: "Alt", Active: true}
	if err := f.st.CreateCampaign(f.ctx, camp2); err != nil {
		t.Fatal(err)
	}
	row, err := f.jobs.EnqueueSpec(f.ctx, jobs.Spec{Task: domain.TaskIdeas,
		Correlation: IdeasCorrelation{SourceItemID: item.ID, SourceID: item.SourceID, CampaignID: &camp2.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.DeleteCampaign(f.ctx, camp2.ID); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a", 300)
	res := jobs.Result{Status: domain.JobDone, JSON: json.RawMessage(`{"ideas":[{"title":"` + long + `"}]}`)}
	if err := f.svc.HandleIdeas(f.ctx, *row, res); err != nil {
		t.Fatal(err)
	}
	ideas, _ := f.st.ListIdeas(f.ctx, store.IdeaFilter{SourceItemID: &item.ID})
	if len(ideas) != 1 || ideas[0].CampaignID != nil || len([]rune(ideas[0].Title)) != 200 {
		t.Fatalf("ideas = %+v", ideas)
	}
}
