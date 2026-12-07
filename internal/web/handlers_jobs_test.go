package web

import (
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
