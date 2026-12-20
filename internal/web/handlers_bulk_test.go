package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
)

func TestParseBulkIDs(t *testing.T) {
	id1 := uuid.New()
	id2 := uuid.New()

	if _, err := parseBulkIDs(nil); err == nil {
		t.Fatal("expected error for empty ids")
	}
	tooMany := make([]string, maxBulkIDs+1)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	if _, err := parseBulkIDs(tooMany); err == nil {
		t.Fatal("expected error for > maxBulkIDs")
	}
	if _, err := parseBulkIDs([]string{id1.String(), "not-a-uuid"}); err == nil {
		t.Fatal("expected error for invalid UUID")
	} else if !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("unexpected error: %v", err)
	}

	got, err := parseBulkIDs([]string{" " + id2.String() + " ", id1.String(), id2.String(), id1.String()})
	if err != nil {
		t.Fatalf("parseBulkIDs: %v", err)
	}
	want := []uuid.UUID{id2, id1}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBulkAndPollAllValidationAndUnavailable(t *testing.T) {
	s := &Server{
		opts: Options{
			MaxBodyBytes: DefaultMaxBodyBytes,
			Now:          time.Now,
		},
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux: http.NewServeMux(),
	}
	s.routes()

	serve := func(method, path, body string, role domain.Role) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req = req.WithContext(auth.WithPrincipal(req.Context(), &auth.Principal{
			User: domain.User{ID: uuid.New(), Username: string(role), Role: role},
		}))
		rec := httptest.NewRecorder()
		s.mux.ServeHTTP(rec, req)
		return rec
	}

	// Nil services return 503 unavailable.
	for _, tc := range []struct {
		path string
		role domain.Role
	}{
		{"/api/drafts/bulk-approve", domain.RoleReviewer},
		{"/api/ideas/bulk-discard", domain.RoleEditor},
		{"/api/sources/poll-all", domain.RoleEditor},
	} {
		rec := serve(http.MethodPost, tc.path, `{}`, tc.role)
		assertErrorCode(t, rec, http.StatusServiceUnavailable, "unavailable")
	}

	// Validation errors when pipeline is set (non-nil) for ideas/bulk-discard.
	s.opts.Pipeline = &pipeline.Service{}
	assertErrorCode(t, serve(http.MethodPost, "/api/ideas/bulk-discard", `{"ids":[],"extra":1}`, domain.RoleEditor), http.StatusBadRequest, "bad_request")
	assertErrorCode(t, serve(http.MethodPost, "/api/ideas/bulk-discard", `{"ids":["`+uuid.NewString()+`"],"versions":{}}`, domain.RoleEditor), http.StatusBadRequest, "bad_request")
	assertErrorCode(t, serve(http.MethodPost, "/api/ideas/bulk-discard", `{"ids":[]}`, domain.RoleEditor), http.StatusUnprocessableEntity, "invalid")
	assertErrorCode(t, serve(http.MethodPost, "/api/ideas/bulk-discard", `{"ids":["bad"]}`, domain.RoleEditor), http.StatusUnprocessableEntity, "invalid")
	assertErrorCode(t, serve(http.MethodPost, "/api/ideas/bulk-discard", ``, domain.RoleEditor), http.StatusUnprocessableEntity, "invalid")

	// Poll-all rejects unknown fields when poller is configured.
	s.opts.Poller = &source.Poller{}
	assertErrorCode(t, serve(http.MethodPost, "/api/sources/poll-all", `{"force":true}`, domain.RoleEditor), http.StatusBadRequest, "bad_request")
}

func TestBulkApproveDrafts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	edTok, edCSRF, _ := e.loginAs("bulk-ed", domain.RoleEditor)
	rvTok, rvCSRF, _ := e.loginAs("bulk-rv", domain.RoleReviewer)

	// Two IN_REVIEW drafts and one DRAFT (cannot be approved).
	d1 := e.newDraft("hook")
	d2 := e.newDraft("hook")
	d3 := e.newDraft("hook")
	for _, d := range []*domain.PlatformDraft{d1, d2} {
		if _, err := e.srv.review.Submit(ctx, d.ID, "bulk-ed"); err != nil {
			t.Fatal(err)
		}
	}
	missing := uuid.New()

	// Editor is forbidden.
	if c, _, _ := e.reqAs(edTok, edCSRF, "POST", "/api/drafts/bulk-approve", map[string]any{"ids": []string{d1.ID.String()}}, true); c != http.StatusForbidden {
		t.Fatalf("editor bulk-approve: got %d, want 403", c)
	}

	// Reviewer approves with duplicate ID, one invalid state, one missing UUID.
	c, raw, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/bulk-approve", map[string]any{
		"ids": []string{d1.ID.String(), d2.ID.String(), d1.ID.String(), d3.ID.String(), missing.String()},
	}, true)
	if c != http.StatusOK {
		t.Fatalf("bulk-approve: %d %s", c, raw)
	}
	var out bulkApproveResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	wantApproved := []string{d1.ID.String(), d2.ID.String()}
	if !slices.Equal(out.Approved, wantApproved) {
		t.Fatalf("approved = %v, want %v", out.Approved, wantApproved)
	}
	if len(out.Failed) != 2 {
		t.Fatalf("failed = %+v, want 2", out.Failed)
	}
	if out.Failed[0].ID != d3.ID.String() || out.Failed[0].Code != "invalid_transition" {
		t.Fatalf("failed[0] = %+v", out.Failed[0])
	}
	if out.Failed[1].ID != missing.String() || out.Failed[1].Code != "not_found" {
		t.Fatalf("failed[1] = %+v", out.Failed[1])
	}

	for _, id := range []uuid.UUID{d1.ID, d2.ID} {
		got, err := e.st.GetDraft(ctx, id)
		if err != nil || got.Status != domain.DraftApproved {
			t.Fatalf("draft %s status = %v err = %v", id, got, err)
		}
	}
	auditRows := e.auditRows("draft.bulk_approve")
	if len(auditRows) != 1 {
		t.Fatalf("expected 1 draft.bulk_approve audit row, got %d", len(auditRows))
	}
	var details struct {
		Approved int `json:"approved"`
		Failed   int `json:"failed"`
	}
	if err := json.Unmarshal(auditRows[0].Details, &details); err != nil {
		t.Fatalf("decode audit details %s: %v", auditRows[0].Details, err)
	}
	if details.Approved != 2 || details.Failed != 2 {
		t.Fatalf("unexpected audit details: %s", auditRows[0].Details)
	}
}

func TestBulkApproveDraftsNotSelectedAndVersionCheck(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	rvTok, rvCSRF, _ := e.loginAs("bulk-ver-rv", domain.RoleReviewer)

	// Draft with optimistic version mismatch.
	dVer := e.newDraft("hook")
	if _, err := e.srv.review.Submit(ctx, dVer.ID, "ed"); err != nil {
		t.Fatal(err)
	}
	// Two variants on the same post & platform; select A so B is unselected.
	dSel := e.newDraft("variant A")
	dUns := &domain.PlatformDraft{
		PostID:    dSel.PostID,
		Platform:  dSel.Platform,
		VariantNo: 2,
		Text:      "variant B",
		Status:    domain.DraftInReview,
		Version:   1,
		Selected:  false,
	}
	if err := e.st.CreateDraft(ctx, dUns); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.review.Submit(ctx, dSel.ID, "ed"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SelectDraftVariant(ctx, dSel.ID); err != nil {
		t.Fatal(err)
	}
	// Reload dSel to get its current version.
	dSel, err := e.st.GetDraft(ctx, dSel.ID)
	if err != nil {
		t.Fatal(err)
	}

	c, raw, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/bulk-approve", map[string]any{
		"ids": []string{dVer.ID.String(), dUns.ID.String(), dSel.ID.String()},
		"versions": map[string]int{
			dVer.ID.String(): 999,
			dSel.ID.String(): dSel.Version,
		},
	}, true)
	if c != http.StatusOK {
		t.Fatalf("bulk-approve: %d %s", c, raw)
	}
	var out bulkApproveResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	if !slices.Equal(out.Approved, []string{dSel.ID.String()}) {
		t.Fatalf("approved = %v, want [%s]", out.Approved, dSel.ID)
	}
	if len(out.Failed) != 2 {
		t.Fatalf("failed = %+v, want 2", out.Failed)
	}
	if out.Failed[0].ID != dVer.ID.String() || out.Failed[0].Code != "version_conflict" {
		t.Fatalf("expected version_conflict for stale version, got %+v", out.Failed[0])
	}
	if out.Failed[1].ID != dUns.ID.String() || out.Failed[1].Code != "not_selected" {
		t.Fatalf("expected not_selected for unselected variant, got %+v", out.Failed[1])
	}
}

func TestBulkDiscardIdeas(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	edTok, edCSRF, _ := e.loginAs("idea-ed", domain.RoleEditor)
	rvTok, rvCSRF, _ := e.loginAs("idea-rv", domain.RoleReviewer)

	pipe, err := pipeline.New(pipeline.Options{
		Store: e.st, Jobs: &countingJobs{st: e.st}, Config: e.srv.opts.Settings,
		Review: e.srv.review, Registry: e.srv.opts.Registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Pipeline = pipe

	i1 := &domain.Idea{Title: "Idea 1", Status: domain.IdeaNew, Origin: domain.OriginManual}
	i2 := &domain.Idea{Title: "Idea 2", Status: domain.IdeaNew, Origin: domain.OriginManual}
	iAccepted := &domain.Idea{Title: "Idea Accepted", Status: domain.IdeaAccepted, Origin: domain.OriginManual}
	for _, idea := range []*domain.Idea{i1, i2, iAccepted} {
		if err := e.st.CreateIdea(ctx, idea); err != nil {
			t.Fatal(err)
		}
	}
	missing := uuid.New()

	// Reviewer is forbidden.
	if c, _, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/ideas/bulk-discard", map[string]any{"ids": []string{i1.ID.String()}}, true); c != http.StatusForbidden {
		t.Fatalf("reviewer bulk-discard: got %d, want 403", c)
	}

	c, raw, _ := e.reqAs(edTok, edCSRF, "POST", "/api/ideas/bulk-discard", map[string]any{
		"ids": []string{i1.ID.String(), i2.ID.String(), i1.ID.String(), iAccepted.ID.String(), missing.String()},
	}, true)
	if c != http.StatusOK {
		t.Fatalf("bulk-discard: %d %s", c, raw)
	}
	var out bulkDiscardResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	wantDiscarded := []string{i1.ID.String(), i2.ID.String()}
	if !slices.Equal(out.Discarded, wantDiscarded) {
		t.Fatalf("discarded = %v, want %v", out.Discarded, wantDiscarded)
	}
	if len(out.Failed) != 2 {
		t.Fatalf("failed = %+v, want 2", out.Failed)
	}
	if out.Failed[0].ID != iAccepted.ID.String() || out.Failed[0].Code != "conflict" {
		t.Fatalf("failed[0] = %+v", out.Failed[0])
	}
	if out.Failed[1].ID != missing.String() || out.Failed[1].Code != "not_found" {
		t.Fatalf("failed[1] = %+v", out.Failed[1])
	}
	for _, id := range []uuid.UUID{i1.ID, i2.ID} {
		got, err := e.st.GetIdea(ctx, id)
		if err != nil || got.Status != domain.IdeaDiscarded {
			t.Fatalf("idea %s status = %v err = %v", id, got, err)
		}
	}
	auditRows := e.auditRows("idea.bulk_discard")
	if len(auditRows) != 1 {
		t.Fatalf("expected 1 idea.bulk_discard audit row, got %d", len(auditRows))
	}
}

type fakePollPlugin struct {
	mu      sync.Mutex
	calls   []string
	results map[string][]source.ItemDraft
	errs    map[string]error
}

func (f *fakePollPlugin) Type() string { return "fake" }

func (f *fakePollPlugin) ConfigSchema() *jsonschema.Schema {
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", map[string]any{"type": "object"}); err != nil {
		panic(err)
	}
	return c.MustCompile("schema.json")
}

func (f *fakePollPlugin) Fetch(_ context.Context, cfg json.RawMessage, cur source.Cursor) ([]source.ItemDraft, source.Cursor, error) {
	var c struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(cfg, &c)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c.Key)
	if err := f.errs[c.Key]; err != nil {
		return nil, cur, err
	}
	return f.results[c.Key], cur, nil
}

func TestPollAllSources(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	edTok, edCSRF, _ := e.loginAs("poll-ed", domain.RoleEditor)
	rvTok, rvCSRF, _ := e.loginAs("poll-rv", domain.RoleReviewer)

	const secretPart = "dummy-webhook-secret-999"
	plugin := &fakePollPlugin{
		results: map[string][]source.ItemDraft{
			"ok": {
				{ExternalID: "item-1", Title: "News 1"},
				{ExternalID: "item-2", Title: "News 2"},
			},
		},
		errs: map[string]error{
			"fail": &source.FetchError{
				Message: "upstream https://discord.com/api/webhooks/123456/" + secretPart + " failed",
			},
		},
	}
	reg := source.NewRegistry(plugin)
	poller, err := source.NewPoller(source.PollerOptions{
		Store:    e.st,
		Redis:    e.srv.opts.Redis,
		Prefix:   e.srv.opts.Prefix,
		Registry: reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Poller = poller
	e.srv.opts.Sources = reg

	okSrc := &domain.Source{Type: "fake", Name: "Alpha OK", Config: json.RawMessage(`{"key":"ok"}`), Enabled: true, PollInterval: time.Hour}
	failSrc := &domain.Source{Type: "fake", Name: "Beta Fail", Config: json.RawMessage(`{"key":"fail"}`), Enabled: true, PollInterval: time.Hour}
	offSrc := &domain.Source{Type: "fake", Name: "Gamma Off", Config: json.RawMessage(`{"key":"off"}`), Enabled: false, PollInterval: time.Hour}
	for _, src := range []*domain.Source{okSrc, failSrc, offSrc} {
		if err := e.st.CreateSource(ctx, src); err != nil {
			t.Fatal(err)
		}
	}

	// Reviewer is forbidden.
	if c, _, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/sources/poll-all", nil, true); c != http.StatusForbidden {
		t.Fatalf("reviewer poll-all: got %d, want 403", c)
	}

	// Editor polls all enabled sources with empty body.
	c, raw, _ := e.reqAs(edTok, edCSRF, "POST", "/api/sources/poll-all", `{}`, true)
	if c != http.StatusOK {
		t.Fatalf("poll-all: %d %s", c, raw)
	}
	if strings.Contains(string(raw), secretPart) {
		t.Fatalf("poll-all response leaked secret: %s", raw)
	}
	var out pollAllSourcesResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	if out.Polled != 1 || out.Failed != 1 || out.NewItems != 2 || len(out.Results) != 2 {
		t.Fatalf("unexpected poll-all result: %+v", out)
	}
	if out.Results[0].SourceID != okSrc.ID.String() || out.Results[0].NewItems != 2 || out.Results[0].Error != "" {
		t.Fatalf("results[0] = %+v", out.Results[0])
	}
	if out.Results[1].SourceID != failSrc.ID.String() || out.Results[1].Error == "" || !strings.Contains(out.Results[1].Error, publish.Redacted) {
		t.Fatalf("results[1] = %+v", out.Results[1])
	}

	plugin.mu.Lock()
	called := slices.Clone(plugin.calls)
	plugin.mu.Unlock()
	if !slices.Equal(called, []string{"ok", "fail"}) {
		t.Fatalf("polled keys = %v, want [ok fail]", called)
	}

	auditRows := e.auditRows("source.poll_all")
	if len(auditRows) != 1 {
		t.Fatalf("expected 1 source.poll_all audit row, got %d", len(auditRows))
	}
	if strings.Contains(string(auditRows[0].Details), secretPart) {
		t.Fatalf("audit leaked secret: %s", auditRows[0].Details)
	}
}

func TestBulkApproveDraftsOverLimitAndNormalizedVersions(t *testing.T) {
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

	rvTok, rvCSRF, _ := e.loginAs("bulk-ol-rv", domain.RoleReviewer)
	dLong := e.newDraft("hook")
	longText := strings.Repeat("y", 30)
	if _, err := e.srv.review.Edit(ctx, dLong.ID, review.EditInput{Text: &longText}, "ed"); err != nil {
		t.Fatal(err)
	}
	dVer := e.newDraft("hook")
	shortText := "short ok"
	if _, err := e.srv.review.Edit(ctx, dVer.ID, review.EditInput{Text: &shortText}, "ed"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*domain.PlatformDraft{dLong, dVer} {
		if _, err := e.srv.review.Submit(ctx, d.ID, "ed"); err != nil {
			t.Fatal(err)
		}
	}

	// Malformed version key -> 422 invalid.
	if c, raw, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/bulk-approve", map[string]any{
		"ids":      []string{dVer.ID.String()},
		"versions": map[string]int{"not-a-uuid": 1},
	}, true); c != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"invalid"`) {
		t.Fatalf("malformed versions key: got %d %s, want 422 invalid", c, raw)
	}

	// Negative version -> 422 invalid.
	if c, raw, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/bulk-approve", map[string]any{
		"ids":      []string{dVer.ID.String()},
		"versions": map[string]int{dVer.ID.String(): -1},
	}, true); c != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"invalid"`) {
		t.Fatalf("negative version: got %d %s, want 422 invalid", c, raw)
	}

	// Uppercase UUID key triggers version_conflict; over-limit draft returns over_limit.
	c, raw, _ := e.reqAs(rvTok, rvCSRF, "POST", "/api/drafts/bulk-approve", map[string]any{
		"ids": []string{dLong.ID.String(), dVer.ID.String()},
		"versions": map[string]int{
			strings.ToUpper(dVer.ID.String()): 999,
		},
	}, true)
	if c != http.StatusOK {
		t.Fatalf("bulk-approve: %d %s", c, raw)
	}
	var out bulkApproveResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Approved) != 0 || len(out.Failed) != 2 {
		t.Fatalf("unexpected response: %+v", out)
	}
	if out.Failed[0].ID != dLong.ID.String() || out.Failed[0].Code != "over_limit" {
		t.Fatalf("failed[0] = %+v, want over_limit", out.Failed[0])
	}
	if out.Failed[1].ID != dVer.ID.String() || out.Failed[1].Code != "version_conflict" {
		t.Fatalf("failed[1] = %+v, want version_conflict", out.Failed[1])
	}
}
