package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func i64(v int64) *int64 { return &v }

// fixture creates idea -> post -> draft with the given status.
func newDraft(t *testing.T, s *store.Store, platform string, status domain.DraftStatus, campaignID *uuid.UUID) *domain.PlatformDraft {
	t.Helper()
	c := ctx(t)
	idea := &domain.Idea{Title: "Idea", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CampaignID: campaignID}
	must(t, s.CreateIdea(c, idea))
	post := &domain.Post{IdeaID: idea.ID, CampaignID: campaignID, TargetURL: "https://example.org/x"}
	must(t, s.CreatePost(c, post))
	d := &domain.PlatformDraft{PostID: post.ID, Platform: platform, VariantNo: 1, Text: "Hallo", Status: status,
		Hashtags: []string{"a"}, Warnings: []domain.Warning{{Code: "too-long", Message: "x"}}}
	must(t, s.CreateDraft(c, d))
	return d
}

func TestMigrateUpDownUp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	v, err := s.SchemaVersion(c)
	must(t, err)
	if v < 1 {
		t.Fatalf("schema version = %d", v)
	}
	must(t, s.Migrate(c)) // idempotent
	must(t, s.MigrateDownAll(c))
	if v, _ := s.SchemaVersion(c); v != 0 {
		t.Fatalf("after down: version %d", v)
	}
	must(t, s.Migrate(c))
	if _, err := s.GetSetupState(c); err != nil {
		t.Fatal(err)
	}
}

func TestUsersSessionsSetup(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	n, err := s.CountUsers(c)
	must(t, err)
	if n != 0 {
		t.Fatalf("CountUsers = %d", n)
	}
	u := &domain.User{Username: "anna", DisplayName: "Anna", PasswordHash: "h", Role: domain.RoleAdmin, Active: true}
	must(t, s.CreateUser(c, u))
	if err := s.CreateUser(c, &domain.User{Username: "anna", PasswordHash: "h", Role: domain.RoleEditor}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate username: %v", err)
	}
	if n, _ := s.CountUsers(c); n != 1 {
		t.Fatalf("CountUsers = %d", n)
	}
	got, err := s.GetUserByUsername(c, "anna")
	must(t, err)
	if got.ID != u.ID || got.Role != domain.RoleAdmin {
		t.Fatalf("got %+v", got)
	}
	if _, err := s.GetUser(c, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing user: %v", err)
	}

	sess := &store.Session{UserID: u.ID, TokenHash: "th", CSRFToken: "csrf", ExpiresAt: time.Now().Add(time.Hour)}
	must(t, s.CreateSession(c, sess))
	gs, err := s.GetSessionByTokenHash(c, "th")
	must(t, err)
	if gs.UserID != u.ID {
		t.Fatal("wrong session user")
	}

	st, err := s.GetSetupState(c)
	must(t, err)
	if st.Completed() {
		t.Fatal("setup completed initially")
	}
	must(t, s.CompleteSetup(c, "anna", time.Now()))
	if err := s.CompleteSetup(c, "anna", time.Now()); err == nil {
		t.Fatal("second CompleteSetup should fail")
	}
}

func TestConfigVersionConflict(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	d, err := s.SaveConfig(c, domain.ConfigBrand, json.RawMessage(`{"a":1}`), 0, "anna", "init")
	must(t, err)
	if d.Version != 1 {
		t.Fatalf("version %d", d.Version)
	}
	if _, err := s.SaveConfig(c, domain.ConfigBrand, json.RawMessage(`{"a":1}`), 0, "anna", ""); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("create twice: %v", err)
	}
	d, err = s.SaveConfig(c, domain.ConfigBrand, json.RawMessage(`{"a":2}`), 1, "bob", "edit")
	must(t, err)
	if d.Version != 2 {
		t.Fatalf("version %d", d.Version)
	}
	if _, err := s.SaveConfig(c, domain.ConfigBrand, json.RawMessage(`{"a":3}`), 1, "carl", "stale"); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("stale save: %v", err)
	}
	hist, err := s.ListConfigHistory(c, domain.ConfigBrand)
	must(t, err)
	if len(hist) != 2 || hist[0].Version != 2 {
		t.Fatalf("history %+v", hist)
	}
	created, err := s.EnsureConfig(c, domain.ConfigBrand, json.RawMessage(`{}`), "system")
	must(t, err)
	if created {
		t.Fatal("EnsureConfig overwrote existing document")
	}
	cur, err := s.GetConfig(c, domain.ConfigBrand)
	must(t, err)
	if string(cur.Data) != `{"a": 2}` && string(cur.Data) != `{"a":2}` {
		t.Fatalf("data %s", cur.Data)
	}
}

func TestSourceItemDuplicates(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	src := &domain.Source{Type: "rss", Name: "Blog", Enabled: true, PollInterval: 30 * time.Minute, TargetPlatforms: []string{"mastodon"}}
	must(t, s.CreateSource(c, src))
	got, err := s.GetSource(c, src.ID)
	must(t, err)
	if got.PollInterval != 30*time.Minute || len(got.TargetPlatforms) != 1 {
		t.Fatalf("source %+v", got)
	}
	it := &domain.SourceItem{SourceID: src.ID, ExternalID: "guid-1", Title: "First"}
	ins, err := s.InsertSourceItem(c, it)
	must(t, err)
	if !ins {
		t.Fatal("first insert not reported")
	}
	dup := &domain.SourceItem{SourceID: src.ID, ExternalID: "guid-1", Title: "Changed"}
	ins, err = s.InsertSourceItem(c, dup)
	must(t, err)
	if ins || dup.ID != it.ID || dup.Title != "First" {
		t.Fatalf("duplicate: inserted=%v %+v", ins, dup)
	}
	items, err := s.ListSourceItems(c, src.ID, 10)
	must(t, err)
	if len(items) != 1 {
		t.Fatalf("items %d", len(items))
	}
}

func TestUpdateDraftStatusConditional(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	d := newDraft(t, s, domain.PlatformMastodon, domain.DraftInReview, nil)

	up, err := s.UpdateDraftStatus(c, d.ID, domain.DraftInReview, domain.DraftApproved,
		store.DraftStatusUpdate{By: "rev", SetApprovedVersion: true})
	must(t, err)
	if up.Status != domain.DraftApproved || up.ApprovedVersion == nil || *up.ApprovedVersion != up.Version {
		t.Fatalf("approved %+v", up)
	}
	if _, err := s.UpdateDraftStatus(c, d.ID, domain.DraftInReview, domain.DraftApproved, store.DraftStatusUpdate{}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale from: %v", err)
	}
	if _, err := s.UpdateDraftStatus(c, uuid.New(), domain.DraftInReview, domain.DraftApproved, store.DraftStatusUpdate{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	v := 99
	if _, err := s.UpdateDraftStatus(c, d.ID, domain.DraftApproved, domain.DraftScheduled, store.DraftStatusUpdate{ExpectVersion: &v}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("version mismatch: %v", err)
	}

	// Concurrent transitions: exactly one wins.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.UpdateDraftStatus(context.Background(), d.ID, domain.DraftApproved, domain.DraftScheduled, store.DraftStatusUpdate{})
			if err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			} else if !errors.Is(err, store.ErrConflict) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("wins = %d", wins)
	}

	// Content update with optimistic version.
	cur, err := s.GetDraft(c, d.ID)
	must(t, err)
	if len(cur.Warnings) != 1 || cur.Hashtags[0] != "a" {
		t.Fatalf("draft %+v", cur)
	}
	if _, err := s.UpdateDraftContent(c, d.ID, cur.Version+1, store.DraftContent{Text: "x"}, "ed"); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("content conflict: %v", err)
	}
	nd, err := s.UpdateDraftContent(c, d.ID, cur.Version, store.DraftContent{Text: "neu"}, "ed")
	must(t, err)
	if nd.Version != cur.Version+1 || nd.Text != "neu" {
		t.Fatalf("content %+v", nd)
	}
}

func TestListDraftsFilters(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	newDraft(t, s, domain.PlatformMastodon, domain.DraftInReview, nil)
	newDraft(t, s, domain.PlatformBluesky, domain.DraftInReview, nil)
	newDraft(t, s, domain.PlatformMastodon, domain.DraftDraft, nil)

	list, err := s.ListDrafts(c, store.DraftFilter{Statuses: []domain.DraftStatus{domain.DraftInReview}, Platform: domain.PlatformMastodon})
	must(t, err)
	if len(list) != 1 || list[0].Idea.Title != "Idea" || list[0].Post.ID != list[0].PostID {
		t.Fatalf("list %+v", list)
	}
	all, err := s.ListDrafts(c, store.DraftFilter{})
	must(t, err)
	if len(all) != 3 {
		t.Fatalf("all %d", len(all))
	}
}

func TestClaimDueConcurrent(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	now := time.Now().UTC().Truncate(time.Second)

	const n = 40
	var want []uuid.UUID
	for i := 0; i < n; i++ {
		d := newDraft(t, s, domain.PlatformDiscord, domain.DraftScheduled, nil)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now.Add(-time.Duration(i) * time.Minute), Status: domain.SchedulePlanned}
		must(t, s.CreateScheduleEntry(c, e))
		want = append(want, e.ID)
	}
	// Not claimable: future entry, draft not SCHEDULED, entry not PLANNED.
	future := newDraft(t, s, domain.PlatformDiscord, domain.DraftScheduled, nil)
	must(t, s.CreateScheduleEntry(c, &domain.ScheduleEntry{DraftID: future.ID, PlannedAt: now.Add(time.Hour), Status: domain.SchedulePlanned}))
	approved := newDraft(t, s, domain.PlatformDiscord, domain.DraftApproved, nil)
	must(t, s.CreateScheduleEntry(c, &domain.ScheduleEntry{DraftID: approved.ID, PlannedAt: now.Add(-time.Hour), Status: domain.SchedulePlanned}))
	cancelled := newDraft(t, s, domain.PlatformDiscord, domain.DraftScheduled, nil)
	must(t, s.CreateScheduleEntry(c, &domain.ScheduleEntry{DraftID: cancelled.ID, PlannedAt: now.Add(-time.Hour), Status: domain.ScheduleCancelled}))

	// A second store on the same schema simulates another app instance.
	var mu sync.Mutex
	claimed := map[uuid.UUID]int{}
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				got, err := s.ClaimDue(context.Background(), now, 3)
				if err != nil {
					t.Error(err)
					return
				}
				if len(got) == 0 {
					return
				}
				for i, e := range got {
					if e.Status != domain.ScheduleDue {
						t.Errorf("status %s", e.Status)
					}
					if i > 0 && e.PlannedAt.Before(got[i-1].PlannedAt) {
						t.Error("not ordered by planned_at")
					}
				}
				mu.Lock()
				for _, e := range got {
					claimed[e.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(claimed) != n {
		t.Fatalf("claimed %d distinct entries, want %d", len(claimed), n)
	}
	for _, id := range want {
		if claimed[id] != 1 {
			t.Fatalf("entry %s claimed %d times", id, claimed[id])
		}
	}

	// Time range listing.
	list, err := s.ListScheduleEntries(c, store.ScheduleFilter{From: now.Add(30 * time.Minute), To: now.Add(2 * time.Hour)})
	must(t, err)
	if len(list) != 1 || list[0].Draft.ID != future.ID || list[0].Publication != nil {
		t.Fatalf("range list %+v", list)
	}
}

func TestClaimDueAcrossInstances(t *testing.T) {
	t.Parallel()
	_, scoped := storetest.NewUnmigrated(t)
	c := ctx(t)
	a, err := store.Open(c, scoped)
	must(t, err)
	defer a.Close()
	must(t, a.Migrate(c))
	b, err := store.Open(c, scoped)
	must(t, err)
	defer b.Close()

	now := time.Now()
	created := make(map[uuid.UUID]bool, 20)
	for i := 0; i < 20; i++ {
		d := newDraft(t, a, domain.PlatformDiscord, domain.DraftScheduled, nil)
		entry := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now.Add(-time.Minute), Status: domain.SchedulePlanned}
		must(t, a.CreateScheduleEntry(c, entry))
		created[entry.ID] = true
	}
	var wg sync.WaitGroup
	claimed := make([][]uuid.UUID, 2)
	for i, st := range []*store.Store{a, b} {
		wg.Add(1)
		go func(i int, st *store.Store) {
			defer wg.Done()
			for {
				got, err := st.ClaimDue(context.Background(), now, 2)
				if err != nil {
					t.Error(err)
					return
				}
				if len(got) == 0 {
					return
				}
				for _, e := range got {
					claimed[i] = append(claimed[i], e.ID)
				}
			}
		}(i, st)
	}
	wg.Wait()
	seen := make(map[uuid.UUID]bool, 20)
	for i, ids := range claimed {
		for _, id := range ids {
			if seen[id] {
				t.Fatalf("entry %s claimed more than once (worker %d)", id, i)
			}
			if !created[id] {
				t.Fatalf("claimed unknown entry %s (worker %d)", id, i)
			}
			seen[id] = true
		}
	}
	if len(seen) != len(created) {
		t.Fatalf("claimed %d distinct entries (counts %d, %d), want %d", len(seen), len(claimed[0]), len(claimed[1]), len(created))
	}
}

func TestPublicationIdempotencyAndReport(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	camp := &domain.Campaign{Slug: "winter", Name: "Winter", Active: true}
	must(t, s.CreateCampaign(c, camp))
	acc := &domain.PlatformAccount{Platform: domain.PlatformMastodon, DisplayName: "M", Settings: json.RawMessage(`{"instanceUrl":"https://m.example"}`), Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))

	publish := func(platform string, likes int64, key string) *domain.Publication {
		d := newDraft(t, s, platform, domain.DraftPublished, &camp.ID)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now(), Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		now := time.Now()
		p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: platform, AccountID: acc.ID,
			IdempotencyKey: key, Status: domain.PublicationPublished, PublishedAt: &now, Attempts: 1}
		must(t, s.CreatePublication(c, p))
		must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: now.Add(-time.Hour), Likes: i64(1)}))
		must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: now, Likes: i64(likes), Clicks: i64(2)}))
		return p
	}
	p1 := publish(domain.PlatformMastodon, 5, "k1")
	publish(domain.PlatformMastodon, 7, "k2")
	publish(domain.PlatformBluesky, 3, "k3")

	dup := *p1
	dup.ID = uuid.Nil
	if err := s.CreatePublication(c, &dup); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate idempotency key: %v", err)
	}
	got, err := s.GetPublicationByIdempotencyKey(c, "k1")
	must(t, err)
	if got.ID != p1.ID {
		t.Fatal("wrong publication by key")
	}

	r, err := s.CampaignReport(c, camp.ID)
	must(t, err)
	if len(r.ByPlatform) != 2 {
		t.Fatalf("byPlatform %+v", r.ByPlatform)
	}
	bs, ma := r.ByPlatform[0], r.ByPlatform[1]
	if bs.Platform != domain.PlatformBluesky || bs.Likes != 3 || bs.Posts != 1 {
		t.Fatalf("bluesky %+v", bs)
	}
	if ma.Platform != domain.PlatformMastodon || ma.Likes != 12 || ma.Posts != 2 || ma.Clicks != 4 {
		t.Fatalf("mastodon %+v", ma)
	}
	if len(r.Posts) != 3 || r.Posts[0].Metrics == nil {
		t.Fatalf("posts %+v", r.Posts)
	}
	if _, err := s.CampaignReport(c, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing campaign: %v", err)
	}

	// Stuck publications.
	d := newDraft(t, s, domain.PlatformMastodon, domain.DraftPublishing, nil)
	e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now(), Status: domain.ScheduleDue}
	must(t, s.CreateScheduleEntry(c, e))
	pending := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: d.Platform, AccountID: acc.ID, IdempotencyKey: "k4"}
	must(t, s.CreatePublication(c, pending))
	stuck, err := s.ListStuckPublications(c, time.Now().Add(time.Minute))
	must(t, err)
	if len(stuck) != 1 || stuck[0].ID != pending.ID {
		t.Fatalf("stuck %+v", stuck)
	}

	dc, err := s.DashboardCounts(c, time.Now().Add(time.Second))
	must(t, err)
	if dc.PublishedLastWeek != 3 || dc.Scheduled != 1 {
		t.Fatalf("dashboard %+v", dc)
	}
	recent, err := s.RecentPublications(c, 2)
	must(t, err)
	if len(recent) != 2 {
		t.Fatalf("recent %d", len(recent))
	}
}

func TestListLLMCallsCursorWithSameTimestamp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	job := &domain.LLMJob{Task: domain.TaskDrafts, Request: json.RawMessage(`{"x":1}`)}
	must(t, s.CreateLLMJob(c, job))
	// Fan-out calls can start in the same microsecond.
	at := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	for range 3 {
		must(t, s.InsertLLMCall(c, &domain.LLMCall{JobID: job.ID, Task: job.Task, Adapter: "claude",
			Status: domain.CallSuccess, CreatedAt: at}))
	}
	first, err := s.ListLLMCalls(c, store.LLMCallFilter{JobID: &job.ID, Limit: 2})
	must(t, err)
	if len(first) != 2 {
		t.Fatalf("first page %d", len(first))
	}
	last := first[len(first)-1]
	rest, err := s.ListLLMCalls(c, store.LLMCallFilter{JobID: &job.ID, Limit: 2, Before: &last.CreatedAt, BeforeID: &last.ID})
	must(t, err)
	if len(rest) != 1 {
		t.Fatalf("second page has %d calls, want the remaining 1", len(rest))
	}
	for _, x := range first {
		if x.ID == rest[0].ID {
			t.Fatalf("call %s listed twice", x.ID)
		}
	}
}

func TestListLLMJobsCursorWithSameTimestamp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	// Jobs created in one transaction share now(); use a task of its own so
	// parallel tests do not interfere.
	at := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	task := "cursor-" + uuid.NewString()
	for range 3 {
		must(t, s.CreateLLMJob(c, &domain.LLMJob{Task: task, Request: json.RawMessage(`{"x":1}`), CreatedAt: at}))
	}
	first, err := s.ListLLMJobs(c, store.LLMJobFilter{Task: task, Limit: 2})
	must(t, err)
	if len(first) != 2 {
		t.Fatalf("first page %d", len(first))
	}
	last := first[len(first)-1]
	rest, err := s.ListLLMJobs(c, store.LLMJobFilter{Task: task, Limit: 2, Before: &last.CreatedAt, BeforeID: &last.ID})
	must(t, err)
	if len(rest) != 1 {
		t.Fatalf("second page has %d jobs, want the remaining 1", len(rest))
	}
	for _, x := range first {
		if x.ID == rest[0].ID {
			t.Fatalf("job %s listed twice", x.ID)
		}
	}
}

func TestLLMJobsCallsStats(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	job := &domain.LLMJob{Task: domain.TaskDrafts, Request: json.RawMessage(`{"x":1}`)}
	must(t, s.CreateLLMJob(c, job))
	if job.Status != domain.JobQueued {
		t.Fatalf("status %s", job.Status)
	}
	if _, err := s.UpdateLLMJobStatus(c, job.ID, domain.JobRunning, domain.JobDone, nil); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("conditional job update: %v", err)
	}
	_, err := s.UpdateLLMJobStatus(c, job.ID, domain.JobQueued, domain.JobRunning, nil)
	must(t, err)
	done, err := s.UpdateLLMJobStatus(c, job.ID, domain.JobRunning, domain.JobFailed, json.RawMessage(`{"error":"x"}`))
	must(t, err)
	if done.FinishedAt == nil || len(done.Result) == 0 {
		t.Fatalf("finished %+v", done)
	}
	re, err := s.RequeueLLMJob(c, job.ID)
	must(t, err)
	if re.Status != domain.JobQueued || re.FinishedAt != nil {
		t.Fatalf("requeued %+v", re)
	}

	now := time.Now()
	add := func(adapter string, st domain.LLMCallStatus, ms int64, age time.Duration) {
		must(t, s.InsertLLMCall(c, &domain.LLMCall{JobID: job.ID, Task: job.Task, Adapter: adapter, Status: st,
			DurationMs: ms, CreatedAt: now.Add(-age)}))
	}
	add("claude", domain.CallSuccess, 100, time.Hour)
	add("claude", domain.CallLimit, 300, time.Hour)
	add("claude", domain.CallTimeout, 200, time.Hour)
	add("claude", domain.CallSuccess, 9999, 10*24*time.Hour) // outside window
	add("agy", domain.CallInvalidJSON, 50, time.Hour)

	stats, err := s.LLMStatsByAdapter(c, now, 7)
	must(t, err)
	if len(stats) != 2 {
		t.Fatalf("stats %+v", stats)
	}
	agy, cl := stats[0], stats[1]
	if agy.Adapter != "agy" || agy.Calls != 1 || agy.Errors != 1 {
		t.Fatalf("agy %+v", agy)
	}
	if cl.Calls != 3 || cl.Success != 1 || cl.Errors != 2 || cl.Limit != 1 || cl.Timeouts != 1 || cl.AvgDurationMs != 200 {
		t.Fatalf("claude %+v", cl)
	}
	calls, err := s.ListLLMCalls(c, store.LLMCallFilter{Adapter: "claude", Status: domain.CallLimit})
	must(t, err)
	if len(calls) != 1 {
		t.Fatalf("calls %d", len(calls))
	}

	must(t, s.PauseAdapter(c, "claude", now.Add(time.Hour), "limit"))
	st, err := s.GetAdapterState(c, "claude")
	must(t, err)
	if st.Health != domain.HealthPaused || st.PausedUntil == nil || st.PauseReason != "limit" {
		t.Fatalf("paused %+v", st)
	}
	must(t, s.SetAdapterHealth(c, "claude", domain.HealthUp, &now))
	st, err = s.GetAdapterState(c, "claude")
	must(t, err)
	if st.Health != domain.HealthUp || st.PausedUntil != nil || st.LastProbeAt == nil {
		t.Fatalf("up %+v", st)
	}
	must(t, s.UpsertAdapterState(c, &domain.AdapterState{Adapter: "agy", InstalledVersion: "1.0", Health: domain.HealthNotLoggedIn}))
	all, err := s.ListAdapterStates(c)
	must(t, err)
	if len(all) != 2 {
		t.Fatalf("states %+v", all)
	}
}

func TestWithTxRollback(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	boom := errors.New("boom")
	err := s.WithTx(c, func(q *store.Store) error {
		if err := q.CreateUser(c, &domain.User{Username: "tx", PasswordHash: "h", Role: domain.RoleEditor}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
	if n, _ := s.CountUsers(c); n != 0 {
		t.Fatal("rollback failed")
	}
}

func TestListPublicationsForMetricsDue(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	acc := &domain.PlatformAccount{Platform: domain.PlatformMastodon, DisplayName: "M", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, acc))
	other := &domain.PlatformAccount{Platform: domain.PlatformBluesky, DisplayName: "B", Status: "connected"}
	must(t, s.CreatePlatformAccount(c, other))

	n := 0
	publish := func(platform string, account uuid.UUID, age time.Duration, lastFetch *time.Duration) *domain.Publication {
		t.Helper()
		n++
		d := newDraft(t, s, platform, domain.DraftPublished, nil)
		e := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: now, Status: domain.ScheduleDone}
		must(t, s.CreateScheduleEntry(c, e))
		at := now.Add(-age)
		p := &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: platform, AccountID: account,
			IdempotencyKey: uuid.NewString(), ExternalPostID: "ext", Status: domain.PublicationPublished, PublishedAt: &at}
		must(t, s.CreatePublication(c, p))
		if lastFetch != nil {
			must(t, s.InsertMetricSnapshot(c, &domain.MetricSnapshot{PublicationID: p.ID, FetchedAt: at.Add(*lastFetch)}))
		}
		return p
	}
	dur := func(d time.Duration) *time.Duration { return &d }
	h := time.Hour

	publish(domain.PlatformMastodon, acc.ID, 30*time.Minute, nil)                  // before 1h: not due
	firstDue := publish(domain.PlatformMastodon, acc.ID, 2*h, nil)                 // 1h due, never fetched
	publish(domain.PlatformMastodon, acc.ID, 3*h, dur(h))                          // 1h done, 24h not yet
	day := publish(domain.PlatformMastodon, acc.ID, 25*h, dur(h))                  // 24h due
	collapsed := publish(domain.PlatformMastodon, acc.ID, 10*24*h, nil)            // 7d due (1h, 24h missed)
	publish(domain.PlatformMastodon, acc.ID, 31*24*h, dur(30*24*h))                // finished
	bluesky := publish(domain.PlatformBluesky, other.ID, 2*h, nil)                 // due, other platform
	excluded := publish(domain.PlatformMastodon, acc.ID, 2*h, dur(30*time.Minute)) // due, but backing off

	ids := func(q store.MetricsQuery) map[uuid.UUID]bool {
		t.Helper()
		q.Now = now
		q.Since = now.Add(-31 * 24 * h)
		q.Checkpoints = []time.Duration{h, 24 * h, 7 * 24 * h, 30 * 24 * h}
		got, err := s.ListPublicationsForMetrics(c, q)
		must(t, err)
		out := map[uuid.UUID]bool{}
		for _, p := range got {
			out[p.ID] = true
		}
		return out
	}
	got := ids(store.MetricsQuery{})
	for _, p := range []*domain.Publication{firstDue, day, collapsed, bluesky, excluded} {
		if !got[p.ID] {
			t.Errorf("due publication %s missing", p.ID)
		}
	}
	if len(got) != 5 {
		t.Fatalf("got %d publications, want 5", len(got))
	}

	got = ids(store.MetricsQuery{Platforms: []string{domain.PlatformMastodon},
		ExcludePublications: []uuid.UUID{excluded.ID}})
	if len(got) != 3 || got[bluesky.ID] || got[excluded.ID] {
		t.Fatalf("filtered: %v", got)
	}
	if got := ids(store.MetricsQuery{ExcludeAccounts: []uuid.UUID{acc.ID}}); len(got) != 1 || !got[bluesky.ID] {
		t.Fatalf("excluded account: %v", got)
	}
	if got := ids(store.MetricsQuery{Platforms: []string{}}); len(got) != 0 {
		t.Fatalf("no metric platforms: %v", got)
	}
	if got := ids(store.MetricsQuery{Limit: 2}); len(got) != 2 {
		t.Fatalf("limit: %v", got)
	}
}

func TestAnalyticsSnapshotUniquePeriod(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	camp := &domain.Campaign{Slug: "spring", Name: "Spring", Active: true}
	must(t, s.CreateCampaign(c, camp))
	from := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	row := func(source string, clicks int64) *store.AnalyticsSnapshot {
		return &store.AnalyticsSnapshot{CampaignID: camp.ID, UTMSource: source, PeriodStart: from,
			PeriodEnd: from.Add(24 * time.Hour), Clicks: i64(clicks)}
	}
	has, err := s.HasAnalyticsPeriod(c, camp.ID, from)
	must(t, err)
	if has {
		t.Fatal("empty campaign has period")
	}
	for i, tc := range []struct {
		row  *store.AnalyticsSnapshot
		want bool
	}{{row("mastodon", 3), true}, {row("mastodon", 9), false}, {row("bluesky", 1), true}} {
		ok, err := s.InsertAnalyticsSnapshot(c, tc.row)
		must(t, err)
		if ok != tc.want {
			t.Fatalf("insert %d: inserted %v, want %v", i, ok, tc.want)
		}
	}
	rows, err := s.ListAnalyticsSnapshots(c, camp.ID)
	must(t, err)
	if len(rows) != 2 || rows[1].UTMSource != "mastodon" || *rows[1].Clicks != 3 {
		t.Fatalf("rows: %+v", rows)
	}
	has, err = s.HasAnalyticsPeriod(c, camp.ID, from)
	must(t, err)
	if !has {
		t.Fatal("period not found")
	}
	if has, _ := s.HasAnalyticsPeriod(c, camp.ID, from.Add(24*time.Hour)); has {
		t.Fatal("next period found")
	}
}

func TestMigrationDedupesAnalyticsSnapshots(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	must(t, s.MigrateTo(c, 1))
	camp := &domain.Campaign{Slug: "dedupe", Name: "Dedupe", Active: true}
	must(t, s.CreateCampaign(c, camp))
	from := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	for _, clicks := range []int64{2, 5, 5} {
		_, err := s.Pool().Exec(c, `INSERT INTO analytics_snapshot (id, campaign_id, utm_source, period_start,
			period_end, clicks) VALUES ($1, $2, 'mastodon', $3, $4, $5)`,
			uuid.New(), camp.ID, from, from.Add(24*time.Hour), clicks)
		must(t, err)
	}
	must(t, s.Migrate(c))
	rows, err := s.ListAnalyticsSnapshots(c, camp.ID)
	must(t, err)
	if len(rows) != 1 || *rows[0].Clicks != 5 {
		t.Fatalf("rows after migration: %+v", rows)
	}
}

// TestCountActiveAdminsSerialisesLastAdminGuard simulates two replicas that
// each demote a different one of the last two admins at the same time: the
// second transaction must wait for the first and then count one admin.
func TestCountActiveAdminsSerialisesLastAdminGuard(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	a := &domain.User{Username: "admina", PasswordHash: "h", Role: domain.RoleAdmin, Active: true}
	b := &domain.User{Username: "adminb", PasswordHash: "h", Role: domain.RoleAdmin, Active: true}
	must(t, s.CreateUser(c, a))
	must(t, s.CreateUser(c, b))

	ready, release := make(chan struct{}), make(chan struct{})
	tx1 := make(chan error, 1)
	go func() {
		tx1 <- s.WithTx(c, func(q *store.Store) error {
			if n, err := q.CountActiveAdmins(c); err != nil || n != 2 {
				return errors.Join(err, errors.New("tx1: unexpected count"))
			}
			u, err := q.GetUser(c, b.ID)
			if err != nil {
				return err
			}
			u.Active = false
			if err := q.UpdateUser(c, u); err != nil {
				return err
			}
			close(ready)
			<-release
			return nil
		})
	}()
	select {
	case <-ready:
	case err := <-tx1:
		t.Fatalf("tx1: %v", err)
	}
	counted := make(chan int, 1)
	tx2 := make(chan error, 1)
	go func() {
		tx2 <- s.WithTx(c, func(q *store.Store) error {
			n, err := q.CountActiveAdmins(c)
			counted <- n
			return err
		})
	}()
	time.Sleep(200 * time.Millisecond)
	close(release)
	must(t, <-tx1)
	must(t, <-tx2)
	if n := <-counted; n != 1 {
		t.Fatalf("second transaction counted %d active admins, want 1", n)
	}
}

// Ideas sharing a timestamp are paged without gaps or repeats, beyond any
// single page limit.
func TestListIdeasCursorWithSameTimestamp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	// A campaign of its own keeps parallel tests apart.
	camp := &domain.Campaign{Slug: "cursor-" + uuid.NewString()[:8], Name: "Cursor"}
	must(t, s.CreateCampaign(c, camp))
	at := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	older := at.Add(-time.Hour)
	want := map[uuid.UUID]bool{}
	for i := range 5 {
		created := at
		if i == 4 {
			created = older
		}
		x := &domain.Idea{Title: "Idee", Status: domain.IdeaNew, Origin: domain.OriginManual, CampaignID: &camp.ID, CreatedAt: created}
		must(t, s.CreateIdea(c, x))
		want[x.ID] = true
	}
	f := store.IdeaFilter{CampaignID: &camp.ID, Limit: 2}
	var got []domain.Idea
	for range 4 {
		page, err := s.ListIdeas(c, f)
		must(t, err)
		got = append(got, page...)
		if len(page) < f.Limit {
			break
		}
		last := page[len(page)-1]
		f.Before, f.BeforeID = &last.CreatedAt, &last.ID
	}
	if len(got) != 5 {
		t.Fatalf("%d ideas paged, want 5", len(got))
	}
	for i, x := range got {
		if !want[x.ID] {
			t.Fatalf("idea %s listed twice or unknown", x.ID)
		}
		delete(want, x.ID)
		if i > 0 && x.CreatedAt.After(got[i-1].CreatedAt) {
			t.Fatalf("idea %d newer than its predecessor", i)
		}
	}
	if !got[4].CreatedAt.Equal(older) {
		t.Fatalf("oldest idea not last: %v", got[4].CreatedAt)
	}
}

func TestLockMethodsRequireTransaction(t *testing.T) {
	t.Parallel()
	s := &store.Store{}
	c := context.Background()
	id := uuid.New()

	tests := []struct {
		name string
		call func() error
	}{
		{"GetDraftForUpdate", func() error { _, err := s.GetDraftForUpdate(c, id); return err }},
		{"LockDraftVariants", func() error { return s.LockDraftVariants(c, id) }},
		{"LockDraftsByAccount", func() error { _, err := s.LockDraftsByAccount(c, id); return err }},
		{"GetCampaignForUpdate", func() error { _, err := s.GetCampaignForUpdate(c, id); return err }},
		{"LockCampaignKey", func() error { return s.LockCampaignKey(c, id) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.call()
			want := "store: " + tc.name + " outside a transaction"
			if err == nil || err.Error() != want {
				t.Fatalf("got err %v, want %q", err, want)
			}
		})
	}
}

func TestUpdateSourceKeepsPollIntervalWhenNonPositive(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	src := &domain.Source{
		Type:         "rss",
		Name:         "Feed",
		Enabled:      true,
		PollInterval: 30 * time.Minute,
	}
	must(t, s.CreateSource(c, src))

	for _, iv := range []time.Duration{0, -10 * time.Minute} {
		src.PollInterval = iv
		must(t, s.UpdateSource(c, src))
		got, err := s.GetSource(c, src.ID)
		must(t, err)
		if got.PollInterval != 30*time.Minute {
			t.Fatalf("after UpdateSource(%v): PollInterval = %v, want 30m", iv, got.PollInterval)
		}
	}

	src.PollInterval = 2 * time.Hour
	must(t, s.UpdateSource(c, src))
	got, err := s.GetSource(c, src.ID)
	must(t, err)
	if got.PollInterval != 2*time.Hour {
		t.Fatalf("after UpdateSource(2h): PollInterval = %v, want 2h", got.PollInterval)
	}
}

func TestListDraftsCursorWithSameTimestamp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	camp := &domain.Campaign{Slug: "draft-cursor-" + uuid.NewString()[:8], Name: "DraftCursor"}
	must(t, s.CreateCampaign(c, camp))

	at := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	older := at.Add(-time.Hour)
	want := map[uuid.UUID]bool{}
	for i := range 5 {
		d := newDraft(t, s, domain.PlatformMastodon, domain.DraftDraft, &camp.ID)
		updated := at
		if i == 4 {
			updated = older
		}
		_, err := s.Pool().Exec(c, `UPDATE platform_draft SET updated_at = $2 WHERE id = $1`, d.ID, updated)
		must(t, err)
		want[d.ID] = true
	}

	f := store.DraftFilter{CampaignID: &camp.ID, Limit: 2}
	var got []store.DraftWithContext
	for range 4 {
		page, err := s.ListDrafts(c, f)
		must(t, err)
		got = append(got, page...)
		if len(page) < f.Limit {
			break
		}
		last := page[len(page)-1]
		f.Before, f.BeforeID = &last.UpdatedAt, &last.ID
	}
	if len(got) != 5 {
		t.Fatalf("%d drafts paged, want 5", len(got))
	}
	for i, x := range got {
		if !want[x.ID] {
			t.Fatalf("draft %s listed twice or unknown", x.ID)
		}
		delete(want, x.ID)
		if i > 0 && x.UpdatedAt.After(got[i-1].UpdatedAt) {
			t.Fatalf("draft %d newer than its predecessor", i)
		}
	}
	if !got[4].UpdatedAt.Equal(older) {
		t.Fatalf("oldest draft not last: %v", got[4].UpdatedAt)
	}
}
