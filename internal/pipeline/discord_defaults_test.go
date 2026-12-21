package pipeline

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestHandleDraftsAppliesDefaultDiscordOptionsOnlyForDiscord(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	idea := &domain.Idea{Title: "Marketing-Post", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "tester"}
	if err := st.CreateIdea(ctx, idea); err != nil {
		t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID, TargetURL: "https://zenit-hosting.de"}
	if err := st.CreatePost(ctx, post); err != nil {
		t.Fatal(err)
	}

	wantOpts := json.RawMessage(`{"discord":{"useEmbed":true,"voucherSlug":"dev-welcome-10","showHelpButton":true,"showFeedbackButton":false,"autoReactions":["🔥","🚀"]}}`)
	svc, err := New(Options{
		Store:    st,
		Jobs:     &orderCheckEnqueuer{st: st},
		Config:   testConfig(),
		Registry: testRegistry(),
		DefaultDiscordOptions: func(context.Context) json.RawMessage {
			return wantOpts
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	runDraftJob := func(platform string) domain.PlatformDraft {
		t.Helper()
		corr, _ := json.Marshal(DraftsCorrelation{PostID: post.ID, Platform: platform})
		job := &domain.LLMJob{Task: domain.TaskDrafts, Request: []byte(`{}`), Correlation: corr}
		if err := st.CreateLLMJob(ctx, job); err != nil {
			t.Fatal(err)
		}
		res := jobs.Result{
			Status:  domain.JobDone,
			Adapter: "antigravity",
			JSON:    json.RawMessage(`{"text":"Starke Gameserver mit NVMe und DDoS-Schutz!","hashtags":["#ZenitHosting"]}`),
		}
		if err := svc.HandleDrafts(ctx, *job, res); err != nil {
			t.Fatalf("HandleDrafts(%s): %v", platform, err)
		}
		drafts, err := st.ListDraftsByPost(ctx, post.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range drafts {
			if d.Platform == platform {
				return d
			}
		}
		t.Fatalf("no draft created for platform %s", platform)
		return domain.PlatformDraft{ID: uuid.Nil}
	}

	dc := runDraftJob(domain.PlatformDiscord)
	var gotMap, wantMap map[string]any
	if err := json.Unmarshal(dc.Options, &gotMap); err != nil {
		t.Fatalf("unmarshal discord draft options %q: %v", dc.Options, err)
	}
	if err := json.Unmarshal(wantOpts, &wantMap); err != nil {
		t.Fatalf("unmarshal wantOpts: %v", err)
	}
	if !reflect.DeepEqual(gotMap, wantMap) {
		t.Fatalf("discord draft options = %v, want %v", gotMap, wantMap)
	}

	ms := runDraftJob("mastodon")
	if len(ms.Options) != 0 {
		t.Fatalf("expected mastodon draft to have empty options, got %s", ms.Options)
	}
}
