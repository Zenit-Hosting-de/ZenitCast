package jobs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// Retry must not leave a job QUEUED that was never published: when the
// current configuration routes the task to no adapter, the job stays
// FAILED.
func TestRetryWithoutAdaptersKeepsJobFailed(t *testing.T) {
	ctx := context.Background()
	sc := &switchableConfig{cfg: testConfig()}
	q, st := newQueue(t), storetest.New(t)
	c, err := jobs.NewClient(jobs.ClientOptions{Queue: q, Store: st, Config: sc.get})
	must(t, err)
	row, err := c.Enqueue(ctx, "ideas", "p", nil, nil)
	must(t, err)
	ds, _ := q.Consume(ctx, "w", 1, time.Second)
	must(t, q.Ack(ctx, ds[0].StreamID))
	rc := jobs.NewResultConsumer(q, st, nil)
	must(t, rc.Handle(ctx, resultMsg(row.ID, domain.JobFailed)))

	sc.set(noAdapterConfig())
	if _, err := c.Retry(ctx, row.ID); !errors.Is(err, jobs.ErrNoAdapters) {
		t.Fatalf("retry err = %v, want ErrNoAdapters", err)
	}
	got, err := st.GetLLMJob(ctx, row.ID)
	must(t, err)
	if got.Status != domain.JobFailed {
		t.Fatalf("job status after failed retry = %s, want FAILED", got.Status)
	}
	if s, _ := q.Stats(ctx); s.Waiting != 0 || s.Delayed != 0 {
		t.Fatalf("job queued: %+v", s)
	}
	// With adapters again, the retry works.
	sc.set(testConfig())
	again, err := c.Retry(ctx, row.ID)
	must(t, err)
	if again.Status != domain.JobQueued {
		t.Fatalf("status = %s", again.Status)
	}
}
