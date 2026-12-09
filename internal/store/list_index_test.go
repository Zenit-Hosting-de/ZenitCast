package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// queryTracer records the last query whose SQL contains match.
type queryTracer struct {
	mu    sync.Mutex
	match string
	sql   string
	args  []any
}

func (q *queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	q.mu.Lock()
	if q.match != "" && strings.Contains(d.SQL, q.match) {
		q.sql, q.args = d.SQL, d.Args
	}
	q.mu.Unlock()
	return ctx
}

func (q *queryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// tracedStore returns a migrated store whose queries are recorded by the
// returned tracer.
func tracedStore(t *testing.T) (*store.Store, *queryTracer) {
	t.Helper()
	_, url := storetest.NewUnmigrated(t)
	c := ctx(t)
	cfg, err := pgxpool.ParseConfig(url)
	must(t, err)
	tr := &queryTracer{}
	cfg.ConnConfig.Tracer = tr
	s, err := store.OpenConfig(c, cfg)
	must(t, err)
	t.Cleanup(s.Close)
	must(t, s.Migrate(c))
	return s, tr
}

// planOf runs call, then returns the EXPLAIN output of the last query it
// sent that contains match. Sequential and bitmap scans are disabled, so
// the plan shows whether an index yields the rows in the wanted order
// even on the tiny test tables.
func planOf(t *testing.T, s *store.Store, tr *queryTracer, match string, call func() error) string {
	t.Helper()
	c := ctx(t)
	tr.mu.Lock()
	tr.match, tr.sql, tr.args = match, "", nil
	tr.mu.Unlock()
	must(t, call())
	tr.mu.Lock()
	sql, args := tr.sql, tr.args
	tr.match = ""
	tr.mu.Unlock()
	if sql == "" {
		t.Fatalf("no query containing %q", match)
	}
	conn, err := s.Pool().Acquire(c)
	must(t, err)
	defer conn.Release()
	_, err = conn.Exec(c, `SET enable_seqscan = off; SET enable_bitmapscan = off`)
	must(t, err)
	defer func() { _, _ = conn.Exec(c, `RESET enable_seqscan; RESET enable_bitmapscan`) }()
	rows, err := conn.Query(c, "EXPLAIN "+sql, args...)
	must(t, err)
	var plan []string
	for rows.Next() {
		var line string
		must(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	must(t, rows.Err())
	return strings.Join(plan, "\n")
}

// The review list must walk an index in (updated_at DESC, id) order and
// stop at the limit instead of sorting every draft (top-N sort over the
// whole table at 300k drafts: 200 ms).
func TestListDraftsReadsIndexInOrder(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	newDraft(t, s, domain.PlatformMastodon, domain.DraftInReview, nil)
	newDraft(t, s, domain.PlatformBluesky, domain.DraftApproved, nil)
	newDraft(t, s, domain.PlatformMastodon, domain.DraftDraft, nil)
	for _, tc := range []struct {
		name  string
		f     store.DraftFilter
		index string
		want  int
	}{
		{"all", store.DraftFilter{}, "platform_draft_updated_idx", 3},
		{"one status", store.DraftFilter{Statuses: []domain.DraftStatus{domain.DraftInReview}}, "platform_draft_status_idx", 1},
	} {
		var got []store.DraftWithContext
		plan := planOf(t, s, tr, "FROM platform_draft d JOIN post", func() (err error) {
			got, err = s.ListDrafts(c, tc.f)
			return err
		})
		if len(got) != tc.want {
			t.Errorf("%s: %d drafts, want %d", tc.name, len(got), tc.want)
		}
		if !strings.Contains(plan, "using "+tc.index+" on platform_draft") || strings.Contains(plan, "Sort") {
			t.Errorf("%s: drafts not read in list order from %s:\n%s", tc.name, tc.index, plan)
		}
	}
	got, err := s.ListDrafts(c, store.DraftFilter{Statuses: []domain.DraftStatus{domain.DraftInReview, domain.DraftApproved}})
	must(t, err)
	if len(got) != 2 {
		t.Fatalf("two statuses: %d drafts, want 2", len(got))
	}
}

// The unfiltered LLM job list must stop at the limit instead of sorting
// every job (400k jobs: 200 ms).
func TestListLLMJobsReadsIndexInOrder(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	for i := 0; i < 3; i++ {
		must(t, s.CreateLLMJob(c, &domain.LLMJob{Task: domain.TaskDrafts, Request: []byte(`{}`)}))
	}
	var got []domain.LLMJob
	plan := planOf(t, s, tr, "FROM llm_job", func() (err error) {
		got, err = s.ListLLMJobs(c, store.LLMJobFilter{Limit: 2})
		return err
	})
	if len(got) != 2 {
		t.Fatalf("%d jobs, want 2", len(got))
	}
	if !strings.Contains(plan, "using llm_job_created_idx on llm_job") || strings.Contains(plan, "Sort") {
		t.Errorf("jobs not read in list order:\n%s", plan)
	}
}

// The LLM stats must not read the calls from the heap: each row carries
// the prompt and response (480k calls: 240 ms for 30 days).
func TestLLMStatsUseIndexOnlyScan(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	j := &domain.LLMJob{Task: domain.TaskDrafts, Request: []byte(`{}`)}
	must(t, s.CreateLLMJob(c, j))
	must(t, s.InsertLLMCall(c, &domain.LLMCall{JobID: j.ID, Task: j.Task, Adapter: "a", Status: domain.CallSuccess, DurationMs: 10}))
	var got []store.LLMStats
	plan := planOf(t, s, tr, "FROM llm_call", func() (err error) {
		got, err = s.LLMStatsByAdapter(c, time.Now(), 30)
		return err
	})
	if len(got) != 1 || got[0].Calls != 1 {
		t.Fatalf("stats %+v", got)
	}
	if !strings.Contains(plan, "Index Only Scan using llm_call_created_idx on llm_call") {
		t.Errorf("stats read calls from the heap:\n%s", plan)
	}
	plan = planOf(t, s, tr, "FROM llm_call", func() error {
		_, err := s.ListLLMCalls(c, store.LLMCallFilter{Limit: 10})
		return err
	})
	if !strings.Contains(plan, "using llm_call_created_idx on llm_call") || strings.Contains(plan, "Sort") {
		t.Errorf("calls not read in list order:\n%s", plan)
	}
}

// The latest snapshot of a publication must come straight from the index,
// without a sort per lookup (the campaign report does one lookup per
// publication).
func TestLatestMetricSnapshotReadsIndexInOrder(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	plan := planOf(t, s, tr, "FROM metric_snapshot", func() error {
		_, err := s.LatestMetricSnapshot(c, uuid.New())
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	if !strings.Contains(plan, "using metric_snapshot_pub_idx on metric_snapshot") || strings.Contains(plan, "Sort") {
		t.Errorf("latest snapshot not read in order:\n%s", plan)
	}
}

// The ideas of one campaign must come from an index in list order, not
// from a sequential scan of every idea.
func TestListIdeasOfCampaignUsesIndex(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	camp := &domain.Campaign{Slug: "spring", Name: "Spring", Active: true}
	must(t, s.CreateCampaign(c, camp))
	must(t, s.CreateIdea(c, &domain.Idea{Title: "In", Status: domain.IdeaNew, Origin: domain.OriginManual, CampaignID: &camp.ID}))
	must(t, s.CreateIdea(c, &domain.Idea{Title: "Out", Status: domain.IdeaNew, Origin: domain.OriginManual}))
	var got []domain.Idea
	plan := planOf(t, s, tr, "FROM idea", func() (err error) {
		got, err = s.ListIdeas(c, store.IdeaFilter{CampaignID: &camp.ID})
		return err
	})
	if len(got) != 1 || got[0].Title != "In" {
		t.Fatalf("ideas %+v", got)
	}
	if strings.Contains(plan, "Seq Scan on idea") || !strings.Contains(plan, "using idea_campaign_idx on idea") || strings.Contains(plan, "Sort") {
		t.Errorf("ideas of a campaign not read from idea_campaign_idx in list order:\n%s", plan)
	}
}

// The recent publications must be read in list order and stop at the
// limit instead of sorting every publication.
func TestRecentPublicationsReadIndexInOrder(t *testing.T) {
	t.Parallel()
	s, tr := tracedStore(t)
	c := ctx(t)
	plan := planOf(t, s, tr, "FROM publication", func() error {
		_, err := s.RecentPublications(c, 10)
		return err
	})
	if !strings.Contains(plan, "using publication_recent_idx on publication") || strings.Contains(plan, "Sort") {
		t.Errorf("recent publications not read in list order:\n%s", plan)
	}
}
