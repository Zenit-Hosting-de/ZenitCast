package web

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// TestCampaignSlugLockedOnceLinksExist checks that the slug (utm_campaign)
// cannot change once a draft of the campaign carries a link, while the
// other fields still can.
func TestCampaignSlugLockedOnceLinksExist(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c, raw, _ := e.req("POST", "/api/campaigns", map[string]any{"slug": "winter", "name": "Winter"}, true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var camp domain.Campaign
	if err := json.Unmarshal(raw, &camp); err != nil {
		t.Fatal(err)
	}
	// No drafts yet: the slug may still change.
	if c, raw, _ := e.req("PATCH", "/api/campaigns/"+camp.ID.String(), map[string]any{"slug": "winter-26"}, true); c != 200 {
		t.Fatalf("rename without links: %d %s", c, raw)
	}

	idea := &domain.Idea{Title: "Idee", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CampaignID: &camp.ID}
	if err := e.st.CreateIdea(ctx, idea); err != nil {
		t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID, CampaignID: &camp.ID, TargetURL: "https://example.org/x"}
	if err := e.st.CreatePost(ctx, post); err != nil {
		t.Fatal(err)
	}
	d := &domain.PlatformDraft{PostID: post.ID, Platform: "hook", VariantNo: 1, Text: "x", Status: domain.DraftInReview,
		LinkURL: "https://example.org/x?utm_campaign=winter-26"}
	if err := e.st.CreateDraft(ctx, d); err != nil {
		t.Fatal(err)
	}

	c, raw, _ = e.req("PATCH", "/api/campaigns/"+camp.ID.String(), map[string]any{"slug": "winter-27"}, true)
	if c != 409 {
		t.Fatalf("rename with links: %d %s", c, raw)
	}
	var body struct {
		Error struct {
			Code    string   `json:"code"`
			Details []Detail `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Error.Code != "slug_in_use" ||
		len(body.Error.Details) != 1 || body.Error.Details[0].Path != "slug" {
		t.Fatalf("error body: %s", raw)
	}
	got, err := e.st.GetCampaign(ctx, camp.ID)
	if err != nil || got.Slug != "winter-26" {
		t.Fatalf("slug after refused rename: %+v %v", got, err)
	}
	// Same slug and other fields are still accepted.
	if c, raw, _ := e.req("PATCH", "/api/campaigns/"+camp.ID.String(), map[string]any{"slug": "winter-26", "name": "Winter 26"}, true); c != 200 {
		t.Fatalf("rename name only: %d %s", c, raw)
	}
}

// TestCampaignReportPageParams checks the paging parameters of the report.
func TestCampaignReportPageParams(t *testing.T) {
	e := newEnv(t)
	c, raw, _ := e.req("POST", "/api/campaigns", map[string]any{"slug": "seiten", "name": "Seiten"}, true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var camp domain.Campaign
	if err := json.Unmarshal(raw, &camp); err != nil {
		t.Fatal(err)
	}
	var rep struct {
		TotalPosts int64 `json:"totalPosts"`
		Offset     int   `json:"offset"`
		Limit      int   `json:"limit"`
	}
	c, raw, _ = e.req("GET", "/api/campaigns/"+camp.ID.String()+"/report?limit=5000&offset=10", nil, false)
	if c != 200 || json.Unmarshal(raw, &rep) != nil || rep.Limit != 200 || rep.Offset != 10 || rep.TotalPosts != 0 {
		t.Fatalf("report: %d %s", c, raw)
	}
	if c, raw, _ := e.req("GET", "/api/campaigns/"+camp.ID.String()+"/report?offset=-1", nil, false); c != 422 {
		t.Fatalf("negative offset: %d %s", c, raw)
	}
}
