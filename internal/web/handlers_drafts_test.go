package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
)

// newDraft stores an idea, a post and one DRAFT for platform.
func (e *testEnv) newDraft(platform string) *domain.PlatformDraft {
	e.t.Helper()
	ctx := context.Background()
	idea := &domain.Idea{Title: "Idee", Status: domain.IdeaAccepted, Origin: domain.OriginManual}
	if err := e.st.CreateIdea(ctx, idea); err != nil {
		e.t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID}
	if err := e.st.CreatePost(ctx, post); err != nil {
		e.t.Fatal(err)
	}
	d := &domain.PlatformDraft{PostID: post.ID, Platform: platform, Text: "Hallo Welt", Status: domain.DraftDraft}
	if err := e.st.CreateDraft(ctx, d); err != nil {
		e.t.Fatal(err)
	}
	return d
}

func draftFrom(t *testing.T, raw []byte) domain.PlatformDraft {
	t.Helper()
	var d domain.PlatformDraft
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("no draft: %s", raw)
	}
	return d
}

func TestDraftReviewWorkflowEndpoints(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	edTok, edCSRF, _ := e.loginAs("eddi", domain.RoleEditor)
	rvTok, rvCSRF, _ := e.loginAs("rita", domain.RoleReviewer)
	d := e.newDraft("hook")
	base := "/api/drafts/" + d.ID.String()

	hookAcc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Hook-Konto"}
	otherAcc := &domain.PlatformAccount{Platform: "fakeoauth", DisplayName: "Anderes"}
	for _, a := range []*domain.PlatformAccount{hookAcc, otherAcc} {
		if err := e.st.CreatePlatformAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	// Detail view.
	c, raw, _ := e.reqAs(rvTok, rvCSRF, "GET", base, nil, false)
	var det struct {
		Draft      domain.PlatformDraft `json:"draft"`
		Variants   []any                `json:"variants"`
		Events     []any                `json:"events"`
		Validation []any                `json:"validation"`
	}
	if c != 200 || json.Unmarshal(raw, &det) != nil || det.Draft.ID != d.ID || det.Variants == nil || det.Validation == nil {
		t.Fatalf("detail: %d %s", c, raw)
	}

	type step struct {
		name         string
		tok, csrf    string
		method, path string
		body         any
		status       int
		code         string
	}
	ed := func(name, method, path string, body any, status int, code string) step {
		return step{name, edTok, edCSRF, method, path, body, status, code}
	}
	rv := func(name, method, path string, body any, status int, code string) step {
		return step{name, rvTok, rvCSRF, method, path, body, status, code}
	}
	steps := []step{
		ed("get unknown draft", "GET", "/api/drafts/00000000-0000-0000-0000-000000000001", nil, 404, "not_found"),
		ed("get bad id", "GET", "/api/drafts/xyz", nil, 404, "not_found"),
		ed("account of another platform", "PATCH", base, map[string]any{"accountId": otherAcc.ID, "version": d.Version}, 422, "invalid"),
		ed("unknown account", "PATCH", base, map[string]any{"accountId": "00000000-0000-0000-0000-000000000001", "version": d.Version}, 422, "invalid"),
		ed("malformed account id", "PATCH", base, map[string]any{"accountId": "nope", "version": d.Version}, 400, "bad_request"),
		ed("stale version", "PATCH", base, map[string]any{"text": "neu", "version": d.Version + 3}, 409, "version_conflict"),
		ed("account for unknown draft", "PATCH", "/api/drafts/00000000-0000-0000-0000-000000000001", map[string]any{"accountId": hookAcc.ID, "version": 1}, 404, "not_found"),
		ed("edit with matching account", "PATCH", base, map[string]any{"text": "Neuer Text", "accountId": hookAcc.ID, "hashtags": nil, "version": d.Version}, 200, ""),
		rv("reviewer cannot edit", "PATCH", base, map[string]any{"text": "x", "version": d.Version + 1}, 403, "forbidden"),
		rv("approve before submit", "POST", base+"/approve", map[string]any{}, 409, "invalid_transition"),
		rv("reviewer cannot submit", "POST", base+"/submit", nil, 403, "forbidden"),
		ed("submit", "POST", base+"/submit", nil, 200, ""),
		ed("submit twice", "POST", base+"/submit", nil, 409, "invalid_transition"),
		ed("editor cannot approve", "POST", base+"/approve", map[string]any{}, 403, "forbidden"),
		rv("reject without comment", "POST", base+"/reject", map[string]any{"comment": ""}, 422, "invalid"),
		rv("reject a version that is not current", "POST", base+"/reject", map[string]any{"comment": "nein", "version": d.Version}, 409, "version_conflict"),
		rv("approve a version that is not current", "POST", base+"/approve", map[string]any{"version": d.Version}, 409, "version_conflict"),
		rv("approve current version", "POST", base+"/approve", map[string]any{"version": d.Version + 1, "comment": "passt"}, 200, ""),
		rv("reject after approval", "POST", base+"/reject", map[string]any{"comment": "doch nicht"}, 409, "invalid_transition"),
		rv("unschedule a version that is not current", "POST", base+"/unschedule", map[string]any{"version": d.Version}, 409, "version_conflict"),
		rv("unschedule unknown draft", "POST", "/api/drafts/00000000-0000-0000-0000-000000000001/unschedule", map[string]any{}, 404, "not_found"),
		ed("regenerate approved draft without confirmation", "POST", base+"/regenerate", map[string]any{"hint": "kürzer"}, 409, "reset_required"),
		ed("regenerate without pipeline", "POST", base+"/regenerate", map[string]any{"hint": "kürzer", "resetApproval": true}, 503, "unavailable"),
		rv("schedule without scheduler", "POST", base+"/schedule", map[string]any{}, 503, "unavailable"),
		ed("action body with unknown field", "POST", base+"/select", map[string]any{"force": true}, 400, "bad_request"),
	}
	for _, s := range steps {
		c, raw, _ := e.reqAs(s.tok, s.csrf, s.method, s.path, s.body, true)
		if c != s.status {
			t.Fatalf("%s: %d %s", s.name, c, raw)
		}
		if s.code != "" {
			if cd, _ := code(t, raw); cd != s.code {
				t.Fatalf("%s: code %q %s", s.name, cd, raw)
			}
		}
	}

	got, err := e.st.GetDraft(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.DraftApproved || got.Text != "Neuer Text" || got.AccountID == nil || *got.AccountID != hookAcc.ID {
		t.Fatalf("draft after workflow: %+v", got)
	}
	if got.Hashtags == nil || len(got.Hashtags) != 0 {
		t.Fatalf("hashtags null must become an empty list: %#v", got.Hashtags)
	}

	// The review events record who did what.
	c, raw, _ = e.reqAs(rvTok, rvCSRF, "GET", base, nil, false)
	if c != 200 || !strings.Contains(string(raw), `"eddi"`) || !strings.Contains(string(raw), `"rita"`) {
		t.Fatalf("events: %d %s", c, raw)
	}

	// Unschedule returns an approved draft to the editors; clearing the
	// account with null works on the way.
	c, raw, _ = e.reqAs(rvTok, rvCSRF, "POST", base+"/unschedule", map[string]any{"comment": "später", "version": got.Version}, true)
	if c != 200 {
		t.Fatalf("unschedule: %d %s", c, raw)
	}
	un := draftFrom(t, raw)
	c, raw, _ = e.reqAs(edTok, edCSRF, "PATCH", base, map[string]any{"accountId": nil, "version": un.Version}, true)
	if c != 200 || draftFrom(t, raw).AccountID != nil {
		t.Fatalf("clear account: %d %s", c, raw)
	}
}

func TestDraftListFilters(t *testing.T) {
	e := newEnv(t)
	d := e.newDraft("hook")
	e.newDraft("fakeoauth")

	cases := []struct {
		path   string
		status int
		ids    int // number of drafts in the answer (status 200)
	}{
		{"/api/drafts", 200, 2},
		{"/api/drafts?platform=hook", 200, 1},
		{"/api/drafts?status=DRAFT&status=", 200, 2},
		{"/api/drafts?status=APPROVED", 200, 0},
		{"/api/drafts?postId=" + d.PostID.String(), 200, 1},
		{"/api/drafts?limit=1", 200, 1},
		{"/api/drafts?limit=-5", 422, 0},
		{"/api/drafts?postId=kaputt", 422, 0},
		{"/api/drafts?campaignId=kaputt", 422, 0},
	}
	for _, tc := range cases {
		c, raw, _ := e.req("GET", tc.path, nil, false)
		if c != tc.status {
			t.Errorf("%s: %d %s", tc.path, c, raw)
			continue
		}
		if c == 200 {
			var list []domain.PlatformDraft
			if err := json.Unmarshal(raw, &list); err != nil || len(list) != tc.ids {
				t.Errorf("%s: %d drafts (%v): %s", tc.path, len(list), err, raw)
			}
		}
	}
}

func TestDraftApproveOnlySelectedVariant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rvTok, rvCSRF, _ := e.loginAs("rita", domain.RoleReviewer)
	a := e.newDraft("hook")
	b := &domain.PlatformDraft{PostID: a.PostID, Platform: a.Platform, VariantNo: 2, Text: "B", Status: domain.DraftInReview, Selected: true}
	if err := e.st.CreateDraft(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Pool().Exec(ctx, `UPDATE platform_draft SET status = 'IN_REVIEW' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	c, raw, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/"+a.ID.String()+"/approve", map[string]any{}, true)
	if cd, _ := code(t, raw); c != 409 || cd != "not_selected" {
		t.Fatalf("approve unselected variant: %d %s", c, raw)
	}
	c, raw, _ = e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/"+b.ID.String()+"/approve", map[string]any{}, true)
	if c != 200 {
		t.Fatalf("approve selected variant: %d %s", c, raw)
	}
}

// countingJobs records enqueued LLM jobs.
type countingJobs struct {
	st interface {
		CreateLLMJob(context.Context, *domain.LLMJob) error
	}
	jobs int
}

func (c *countingJobs) EnqueueSpec(ctx context.Context, s jobs.Spec) (*domain.LLMJob, error) {
	corr, err := json.Marshal(s.Correlation)
	if err != nil {
		return nil, err
	}
	row := &domain.LLMJob{Task: s.Task, Status: domain.JobQueued, Strategy: "primary-fallback", Correlation: corr}
	if err := c.st.CreateLLMJob(ctx, row); err != nil {
		return nil, err
	}
	c.jobs++
	return row, nil
}

func TestDraftRegenerateWithdrawsApproval(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	edTok, edCSRF, _ := e.loginAs("eddi", domain.RoleEditor)
	enq := &countingJobs{st: e.st}
	pipe, err := pipeline.New(pipeline.Options{Store: e.st, Jobs: enq, Config: e.srv.opts.Settings,
		Review: e.srv.review, Registry: e.srv.opts.Registry})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Pipeline = pipe
	d := e.newDraft("hook")
	if _, err := e.st.Pool().Exec(ctx, `UPDATE platform_draft SET status = 'SCHEDULED', approved_version = version WHERE id = $1`, d.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/drafts/" + d.ID.String() + "/regenerate"

	c, raw, _ := e.reqAs(edTok, edCSRF, "POST", base, map[string]any{}, true)
	if cd, _ := code(t, raw); c != 409 || cd != "reset_required" || enq.jobs != 0 {
		t.Fatalf("without confirmation: %d %s (jobs %d)", c, raw, enq.jobs)
	}
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", base, map[string]any{"resetApproval": true, "version": d.Version + 1}, true)
	if cd, _ := code(t, raw); c != 409 || cd != "version_conflict" || enq.jobs != 0 {
		t.Fatalf("stale version: %d %s (jobs %d)", c, raw, enq.jobs)
	}
	if got, _ := e.st.GetDraft(ctx, d.ID); got.Status != domain.DraftScheduled {
		t.Fatalf("refused regenerate changed the draft: %s", got.Status)
	}
	c, raw, _ = e.reqAs(edTok, edCSRF, "POST", base, map[string]any{"resetApproval": true, "version": d.Version}, true)
	if c != 200 || enq.jobs != 1 {
		t.Fatalf("confirmed: %d %s (jobs %d)", c, raw, enq.jobs)
	}
	got, err := e.st.GetDraft(ctx, d.ID)
	if err != nil || got.Status != domain.DraftDraft || got.ApprovedVersion != nil {
		t.Fatalf("approval must be withdrawn before the job runs: %v %+v", err, got)
	}
}

func TestDraftListSummary(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	d := e.newDraft("hook")
	long := strings.Repeat("ä", 150)
	if _, err := e.st.Pool().Exec(ctx, `UPDATE platform_draft SET text = $2,
		warnings = '[{"code":"A","message":"a"},{"code":"B","message":"b"}]' WHERE id = $1`, d.ID, long); err != nil {
		t.Fatal(err)
	}
	e.newDraft("fakeoauth")

	type page struct {
		Items []map[string]any `json:"items"`
		More  bool             `json:"hasMore"`
	}
	get := func(path string) page {
		t.Helper()
		c, raw, _ := e.req("GET", path, nil, false)
		var p page
		if c != 200 || json.Unmarshal(raw, &p) != nil || p.Items == nil {
			t.Fatalf("%s: %d %s", path, c, raw)
		}
		return p
	}
	all := get("/api/drafts?view=summary")
	if len(all.Items) != 2 || all.More {
		t.Fatalf("all: %+v", all)
	}
	first := get("/api/drafts?view=summary&limit=1")
	if len(first.Items) != 1 || !first.More {
		t.Fatalf("limit 1 must say there are more: %+v", first)
	}
	hook := get("/api/drafts?view=summary&platform=hook").Items
	if len(hook) != 1 {
		t.Fatalf("hook: %+v", hook)
	}
	it := hook[0]
	if it["id"] != d.ID.String() || it["ideaTitle"] != "Idee" || it["warningCount"] != float64(2) {
		t.Fatalf("summary fields: %+v", it)
	}
	if ex, _ := it["excerpt"].(string); ex != strings.Repeat("ä", 100)+"…" {
		t.Fatalf("excerpt must be cut at 100 characters: %q", ex)
	}
	for _, k := range []string{"text", "post", "idea", "warnings", "hashtags", "media"} {
		if _, ok := it[k]; ok {
			t.Fatalf("summary must not contain %q: %+v", k, it)
		}
	}
}

// The review list flags drafts that are too long by the same validation as
// GET /api/drafts/{id}, so the reviewer sees them before opening each one.
func TestDraftListSummaryOverLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conn, _ := e.srv.opts.Registry.Get("hook")
	fake, ok := conn.(*publishtest.Fake)
	if !ok {
		t.Fatalf("hook connector is %T", conn)
	}
	fake.Caps.MaxLength = 20
	pipe, err := pipeline.New(pipeline.Options{Store: e.st, Jobs: &countingJobs{st: e.st}, Config: e.srv.opts.Settings,
		Review: e.srv.review, Registry: e.srv.opts.Registry})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Pipeline = pipe
	short := e.newDraft("hook")
	long := e.newDraft("hook")
	if _, err := e.st.Pool().Exec(ctx, `UPDATE platform_draft SET text = $2 WHERE id = $1`,
		long.ID, strings.Repeat("x", 30)); err != nil {
		t.Fatal(err)
	}

	c, raw, _ := e.req("GET", "/api/drafts?view=summary&platform=hook", nil, false)
	var page struct {
		Items []struct {
			ID        string `json:"id"`
			OverLimit *bool  `json:"overLimit"`
		} `json:"items"`
	}
	if c != 200 || json.Unmarshal(raw, &page) != nil || len(page.Items) != 2 {
		t.Fatalf("summary: %d %s", c, raw)
	}
	for _, it := range page.Items {
		if it.OverLimit == nil {
			t.Fatalf("overLimit missing: %s", raw)
		}
		want := it.ID == long.ID.String()
		if *it.OverLimit != want {
			t.Fatalf("draft %s (short %s, long %s): overLimit %v", it.ID, short.ID, long.ID, *it.OverLimit)
		}
	}

	// The detail of the long draft reports the same finding.
	c, raw, _ = e.req("GET", "/api/drafts/"+long.ID.String(), nil, false)
	var detail struct {
		Validation []domain.Warning `json:"validation"`
	}
	if c != 200 || json.Unmarshal(raw, &detail) != nil || !tooLong(detail.Validation) {
		t.Fatalf("detail: %d %s", c, raw)
	}
}

func TestDraftDetailPublishedURL(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	d := e.newDraft("hook")
	base := "/api/drafts/" + d.ID.String()

	getPublishedURL := func() (string, bool) {
		t.Helper()
		c, raw, _ := e.req("GET", base, nil, false)
		if c != 200 {
			t.Fatalf("GET %s: %d %s", base, c, raw)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("decode detail: %v (%s)", err, raw)
		}
		v, ok := m["publishedUrl"]
		if !ok {
			return "", false
		}
		s, _ := v.(string)
		return s, true
	}

	// Without publications, publishedUrl is omitted.
	if got, ok := getPublishedURL(); ok || got != "" {
		t.Fatalf("expected omitted publishedUrl, got %q (present=%v)", got, ok)
	}

	acc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Hook-Konto"}
	if err := e.st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	addPub := func(key string, status domain.PublicationStatus, publishedAt time.Time, url string) {
		t.Helper()
		entry := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: publishedAt, Status: domain.ScheduleDone}
		if err := e.st.CreateScheduleEntry(ctx, entry); err != nil {
			t.Fatal(err)
		}
		pub := &domain.Publication{
			ScheduleEntryID: entry.ID,
			DraftID:         d.ID,
			Platform:        "hook",
			AccountID:       acc.ID,
			IdempotencyKey:  key,
			ExternalURL:     url,
			Status:          status,
			PublishedAt:     &publishedAt,
		}
		if err := e.st.CreatePublication(ctx, pub); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	addPub("k-old", domain.PublicationPublished, t0, "https://example.com/old")
	addPub("k-latest", domain.PublicationPublished, t0.Add(time.Hour), "https://example.com/latest")
	addPub("k-failed", domain.PublicationFailed, t0.Add(2*time.Hour), "https://example.com/failed")

	if got, ok := getPublishedURL(); !ok || got != "https://example.com/latest" {
		t.Fatalf("publishedUrl = %q (present=%v), want https://example.com/latest", got, ok)
	}

	// A newer published row without externalUrl falls back to the latest non-empty URL.
	addPub("k-empty", domain.PublicationPublished, t0.Add(3*time.Hour), "   ")
	if got, ok := getPublishedURL(); !ok || got != "https://example.com/latest" {
		t.Fatalf("publishedUrl with newer empty row = %q (present=%v), want https://example.com/latest", got, ok)
	}
}

func TestApproveDraftRejectsOverLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conn, _ := e.srv.opts.Registry.Get("hook")
	fake, ok := conn.(*publishtest.Fake)
	if !ok {
		t.Fatalf("hook connector is %T", conn)
	}
	fake.Caps.MaxLength = 20
	pipe, err := pipeline.New(pipeline.Options{
		Store: e.st, Jobs: &countingJobs{st: e.st}, Config: e.srv.opts.Settings,
		Review: e.srv.review, Registry: e.srv.opts.Registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Pipeline = pipe

	rvTok, rvCSRF, _ := e.loginAs("overlimit-rv", domain.RoleReviewer)
	d := e.newDraft("hook")
	longText := strings.Repeat("x", 30)
	if _, err := e.srv.review.Edit(ctx, d.ID, review.EditInput{Text: &longText}, "ed"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.review.Submit(ctx, d.ID, "ed"); err != nil {
		t.Fatal(err)
	}
	c, raw, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/"+d.ID.String()+"/approve", map[string]any{}, true)
	if c != 409 || !strings.Contains(string(raw), `"over_limit"`) {
		t.Fatalf("approve over-limit draft: got %d %s, want 409 over_limit", c, raw)
	}
	got, err := e.st.GetDraft(ctx, d.ID)
	if err != nil || got.Status != domain.DraftInReview {
		t.Fatalf("draft status = %v err = %v, want IN_REVIEW", got, err)
	}
}
