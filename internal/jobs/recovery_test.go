package jobs_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
)

func TestRecoverLostJobs(t *testing.T) {
	ctx := context.Background()
	c, q, st := newClient(t)
	old := time.Now().Add(-time.Hour)
	req := json.RawMessage(`{"prompt":"Schreib was","adapters":["claude","agy"]}`)
	mk := func(status domain.LLMJobStatus, created time.Time) uuid.UUID {
		t.Helper()
		row := &domain.LLMJob{Task: "drafts", Status: status, Strategy: "primary-fallback", Request: req, CreatedAt: created}
		if err := st.CreateLLMJob(ctx, row); err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	lost := mk(domain.JobQueued, old)
	lostRunning := mk(domain.JobRunning, old)
	inStream := mk(domain.JobQueued, old)
	delayed := mk(domain.JobQueued, old)
	recent := mk(domain.JobQueued, time.Now())
	mk(domain.JobDone, old)
	must(t, q.Publish(ctx, jobs.Job{ID: inStream, Task: "drafts"}))
	must(t, q.PublishDelayed(ctx, jobs.Job{ID: delayed, Task: "drafts"}, time.Now().Add(time.Hour)))

	ids, err := q.InFlightJobIDs(ctx)
	if _, a := ids[inStream]; err != nil || len(ids) != 2 || !a {
		t.Fatalf("in flight = %v %v", ids, err)
	}

	// First scan only marks the missing jobs as suspect.
	if n, err := c.RecoverLost(ctx, 10*time.Minute); err != nil || n != 0 {
		t.Fatalf("first scan: %d %v", n, err)
	}
	// Second scan resubmits them.
	if n, err := c.RecoverLost(ctx, 10*time.Minute); err != nil || n != 2 {
		t.Fatalf("second scan: %d %v", n, err)
	}
	if row, _ := st.GetLLMJob(ctx, lostRunning); row.Status != domain.JobQueued {
		t.Fatalf("running job status = %s", row.Status)
	}
	ds, err := q.Consume(ctx, "w", 10, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]jobs.Job{}
	for _, d := range ds {
		got[d.Job.ID] = d.Job
	}
	for _, id := range []uuid.UUID{lost, lostRunning} {
		j, ok := got[id]
		if !ok || j.Prompt != "Schreib was" || len(j.Adapters) != 2 || j.Env["claude"]["CLAUDE_CODE_OAUTH_TOKEN"] != "secret" {
			t.Fatalf("resubmitted job %s = %+v (all: %v)", id, j, got)
		}
	}
	if _, ok := got[recent]; ok {
		t.Fatal("recent job resubmitted")
	}
	// Still in Redis (pending): nothing to do.
	if n, err := c.RecoverLost(ctx, 10*time.Minute); err != nil || n != 0 {
		t.Fatalf("third scan: %d %v", n, err)
	}

	// Lost again (acknowledged without a result): the resubmit claim keeps
	// another app instance from publishing it a second time within the TTL.
	for _, d := range ds {
		if d.Job.ID == lost || d.Job.ID == lostRunning {
			must(t, q.Ack(ctx, d.StreamID))
		}
	}
	c2, _, _ := newClientOn(t, q, st)
	for i := 0; i < 2; i++ {
		if n, err := c2.RecoverLost(ctx, 10*time.Minute); err != nil || n != 0 {
			t.Fatalf("claimed job resubmitted again: %d %v", n, err)
		}
	}

	// When resubmit fails (e.g. corrupt stored request JSON), the resubmit
	// claim key is released so the failure does not suppress retries for TTL.
	bad := &domain.LLMJob{Task: "drafts", Status: domain.JobQueued, Strategy: "primary-fallback", Request: json.RawMessage(`"not-an-object"`), CreatedAt: old}
	if err := st.CreateLLMJob(ctx, bad); err != nil {
		t.Fatal(err)
	}
	c3, _, _ := newClientOn(t, q, st)
	_, _ = c3.RecoverLost(ctx, 10*time.Minute)
	if _, err := c3.RecoverLost(ctx, 10*time.Minute); err == nil {
		t.Fatal("expected error for corrupt stored request")
	}
	exists, err := q.Redis().Exists(ctx, q.Keys().Prefix+"llm:resubmit:"+bad.ID.String()).Result()
	must(t, err)
	if exists != 0 {
		t.Fatal("resubmit claim key was not released after error")
	}
}
