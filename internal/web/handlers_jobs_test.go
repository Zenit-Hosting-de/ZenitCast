package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// Retrying a job whose task has no adapter any more is a state problem the
// user can fix (409 with a German message), not a server error.
func TestRetryJobWithoutAdapters(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg := llm.Config{Adapters: map[string]llm.AdapterConfig{}}
	cfg.ApplyDefaults()
	cfg.Routing.Default.Adapters = nil
	q := jobs.NewQueue(e.srv.opts.Redis, e.srv.opts.Prefix)
	client, err := jobs.NewClient(jobs.ClientOptions{Queue: q, Store: e.st, Config: func() llm.Config { return cfg }})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Jobs = client
	job := &domain.LLMJob{Task: "ideas", Status: domain.JobFailed, Request: json.RawMessage(`{"prompt":"p","adapters":[]}`)}
	if err := e.st.CreateLLMJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	c, raw, _ := e.req("POST", "/api/llm/jobs/"+job.ID.String()+"/retry", nil, true)
	var body ErrorBody
	_ = json.Unmarshal(raw, &body)
	if c != http.StatusConflict || body.Error.Code != "no_adapters" || body.Error.Message == "" {
		t.Fatalf("retry without adapters: %d %s", c, raw)
	}
	got, err := e.st.GetLLMJob(ctx, job.ID)
	if err != nil || got.Status != domain.JobFailed {
		t.Fatalf("job after refused retry: %v %+v", err, got)
	}
}

func TestLLMJobsRedactsPromptAndResultForNonAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	edTok, edCSRF, _ := e.loginAs("jobs-ed", domain.RoleEditor)
	rvTok, rvCSRF, _ := e.loginAs("jobs-rv", domain.RoleReviewer)

	job := &domain.LLMJob{
		Task:    "draft",
		Status:  domain.JobDone,
		Request: json.RawMessage(`{"prompt":"secret-system-prompt"}`),
		Result:  json.RawMessage(`{"text":"secret-llm-output"}`),
	}
	if err := e.st.CreateLLMJob(ctx, job); err != nil {
		t.Fatal(err)
	}

	// Admin receives request and result.
	c, raw, _ := e.req("GET", "/api/llm/jobs", nil, false)
	if c != http.StatusOK || !json.Valid(raw) {
		t.Fatalf("admin GET /api/llm/jobs: %d %s", c, raw)
	}
	var adminJobs []domain.LLMJob
	if err := json.Unmarshal(raw, &adminJobs); err != nil || len(adminJobs) != 1 {
		t.Fatalf("decode admin jobs: %v len=%d", err, len(adminJobs))
	}
	if len(adminJobs[0].Request) == 0 || len(adminJobs[0].Result) == 0 {
		t.Fatalf("expected admin to see request and result, got %+v", adminJobs[0])
	}

	// Editor and Reviewer must receive metadata only (no prompt/output).
	for name, creds := range map[string]struct{ tok, csrf string }{
		"editor":   {edTok, edCSRF},
		"reviewer": {rvTok, rvCSRF},
	} {
		c, raw, _ := e.reqAs(creds.tok, creds.csrf, "GET", "/api/llm/jobs", nil, false)
		if c != http.StatusOK {
			t.Fatalf("%s GET /api/llm/jobs: %d %s", name, c, raw)
		}
		if bytes.Contains(raw, []byte("secret-system-prompt")) || bytes.Contains(raw, []byte("secret-llm-output")) {
			t.Fatalf("%s leaked prompt/result: %s", name, raw)
		}
		var jobsList []domain.LLMJob
		if err := json.Unmarshal(raw, &jobsList); err != nil || len(jobsList) != 1 {
			t.Fatalf("%s decode jobs: %v len=%d", name, err, len(jobsList))
		}
		if jobsList[0].ID != job.ID || jobsList[0].Task != "draft" || jobsList[0].Status != domain.JobDone {
			t.Fatalf("%s missing metadata: %+v", name, jobsList[0])
		}
		if len(jobsList[0].Request) != 0 || len(jobsList[0].Result) != 0 {
			t.Fatalf("%s expected cleared request/result, got %+v", name, jobsList[0])
		}
	}
}
