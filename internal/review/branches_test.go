package review_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// approvedDraftIn creates a draft in status with approved_version = version.
func approvedDraftIn(t *testing.T, st *store.Store, status domain.DraftStatus) *domain.PlatformDraft {
	t.Helper()
	d := newDraft(t, st, status)
	if _, err := st.Pool().Exec(context.Background(),
		`UPDATE platform_draft SET approved_version = version WHERE id = $1`, d.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetDraft(context.Background(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func lastEvent(t *testing.T, st *store.Store, id uuid.UUID) *domain.ReviewEvent {
	t.Helper()
	events, err := st.ListReviewEvents(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 {
		return nil
	}
	return &events[len(events)-1]
}

func TestTransitionErrorMessageAndMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err  *review.TransitionError
		want string
	}{
		{&review.TransitionError{Action: "edit", From: domain.DraftPublished},
			"review: edit not allowed in status PUBLISHED"},
		{&review.TransitionError{Action: "approve", From: domain.DraftDraft, To: domain.DraftApproved},
			"review: approve not allowed: DRAFT -> APPROVED"},
	}
	for _, c := range cases {
		if got := c.err.Error(); got != c.want {
			t.Errorf("Error() = %q, want %q", got, c.want)
		}
		wrapped := errors.Join(errors.New("ctx"), c.err)
		if !errors.Is(wrapped, review.ErrInvalidTransition) {
			t.Errorf("%v does not match ErrInvalidTransition", c.err)
		}
		if errors.Is(c.err, review.ErrNotApproved) {
			t.Errorf("%v must not match ErrNotApproved", c.err)
		}
	}
}

// Every pair of statuses that the status machine does not list must be
// rejected; PUBLISHED is final.
func TestCanTransitionMatrix(t *testing.T) {
	t.Parallel()
	all := []domain.DraftStatus{domain.DraftDraft, domain.DraftInReview, domain.DraftApproved, domain.DraftRejected,
		domain.DraftScheduled, domain.DraftPublishing, domain.DraftFailed, domain.DraftPublished}
	allowed := map[[2]domain.DraftStatus]bool{
		{domain.DraftDraft, domain.DraftInReview}:       true,
		{domain.DraftDraft, domain.DraftApproved}:       true,
		{domain.DraftInReview, domain.DraftApproved}:    true,
		{domain.DraftInReview, domain.DraftRejected}:    true,
		{domain.DraftApproved, domain.DraftScheduled}:   true,
		{domain.DraftApproved, domain.DraftDraft}:       true,
		{domain.DraftApproved, domain.DraftInReview}:    true,
		{domain.DraftRejected, domain.DraftDraft}:       true,
		{domain.DraftScheduled, domain.DraftPublishing}: true,
		{domain.DraftScheduled, domain.DraftDraft}:      true,
		{domain.DraftScheduled, domain.DraftInReview}:   true,
		{domain.DraftScheduled, domain.DraftApproved}:   true,
		{domain.DraftPublishing, domain.DraftPublished}: true,
		{domain.DraftPublishing, domain.DraftFailed}:    true,
		{domain.DraftPublishing, domain.DraftScheduled}: true,
		{domain.DraftFailed, domain.DraftScheduled}:     true,
		{domain.DraftFailed, domain.DraftDraft}:         true,
		{domain.DraftFailed, domain.DraftInReview}:      true,
	}
	for _, from := range all {
		for _, to := range all {
			if got := review.CanTransition(from, to); got != allowed[[2]domain.DraftStatus{from, to}] {
				t.Errorf("CanTransition(%s, %s) = %v", from, to, got)
			}
		}
	}
	if review.CanTransition("UNKNOWN", domain.DraftDraft) {
		t.Error("unknown start status must not transition")
	}
}

func TestMarkUnplanned(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	cases := []struct {
		from    domain.DraftStatus
		wantErr error
	}{
		{domain.DraftScheduled, nil},
		{domain.DraftApproved, review.ErrInvalidTransition},
		{domain.DraftPublishing, review.ErrInvalidTransition},
		{domain.DraftFailed, review.ErrInvalidTransition},
		{domain.DraftDraft, review.ErrInvalidTransition},
	}
	for _, c := range cases {
		d := approvedDraftIn(t, st, c.from)
		got, err := svc.MarkUnplanned(ctx, d.ID, review.ActorScheduler, "Letzter Termin abgesagt")
		if !errors.Is(err, c.wantErr) {
			t.Fatalf("%s: err %v, want %v", c.from, err, c.wantErr)
		}
		if c.wantErr != nil {
			if cur, _ := st.GetDraft(ctx, d.ID); cur.Status != c.from {
				t.Errorf("%s: status changed to %s after rejected transition", c.from, cur.Status)
			}
			continue
		}
		if got.Status != domain.DraftApproved || !review.IsApproved(got) {
			t.Errorf("%s: got %s approved=%v, want APPROVED with approval kept", c.from, got.Status, review.IsApproved(got))
		}
		if ev := lastEvent(t, st, d.ID); ev == nil || ev.Action != review.ActionUnplanned || ev.Comment != "Letzter Termin abgesagt" {
			t.Errorf("%s: event %+v", c.from, ev)
		}
	}
}

func TestFinishPublishingDefaultAction(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	cases := []struct {
		name       string
		from       domain.DraftStatus
		to         domain.DraftStatus
		action     string
		wantAction string
		wantErr    error
	}{
		{"published", domain.DraftPublishing, domain.DraftPublished, "", review.ActionPublished, nil},
		{"failed", domain.DraftPublishing, domain.DraftFailed, "", review.ActionFailed, nil},
		{"requeue", domain.DraftPublishing, domain.DraftScheduled, "", review.ActionRequeue, nil},
		{"explicit action kept", domain.DraftPublishing, domain.DraftScheduled, review.ActionFailed, review.ActionFailed, nil},
		{"not publishing", domain.DraftScheduled, domain.DraftPublished, "", "", review.ErrInvalidTransition},
		{"target not reachable", domain.DraftPublishing, domain.DraftApproved, "", "", review.ErrInvalidTransition},
	}
	for _, c := range cases {
		d := approvedDraftIn(t, st, c.from)
		got, err := svc.FinishPublishing(ctx, d.ID, c.to, c.action, "", map[string]any{"entryId": "x"})
		if !errors.Is(err, c.wantErr) {
			t.Fatalf("%s: err %v, want %v", c.name, err, c.wantErr)
		}
		if c.wantErr != nil {
			if ev := lastEvent(t, st, d.ID); ev != nil {
				t.Errorf("%s: event written for rejected transition: %+v", c.name, ev)
			}
			continue
		}
		if got.Status != c.to {
			t.Errorf("%s: status %s, want %s", c.name, got.Status, c.to)
		}
		ev := lastEvent(t, st, d.ID)
		if ev == nil || ev.Action != c.wantAction || ev.Actor != review.ActorScheduler {
			t.Errorf("%s: event %+v, want action %s", c.name, ev, c.wantAction)
		}
	}
}

func TestMarkScheduledAlreadyScheduled(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()

	// SCHEDULED with a valid approval: unchanged, no new event.
	ok := approvedDraftIn(t, st, domain.DraftScheduled)
	got, err := svc.MarkScheduled(ctx, ok.ID, "rita", nil)
	if err != nil || got.Status != domain.DraftScheduled {
		t.Fatalf("scheduled+approved: %v %+v", err, got)
	}
	if ev := lastEvent(t, st, ok.ID); ev != nil {
		t.Errorf("idempotent MarkScheduled wrote an event: %+v", ev)
	}

	// SCHEDULED without approval of the current version must not accept
	// further entries.
	stale := newDraft(t, st, domain.DraftScheduled)
	if _, err := svc.MarkScheduled(ctx, stale.ID, "rita", nil); !errors.Is(err, review.ErrNotApproved) {
		t.Fatalf("scheduled without approval: %v", err)
	}

	// APPROVED status but approval of an older version.
	old := approvedDraftIn(t, st, domain.DraftApproved)
	if _, err := st.Pool().Exec(ctx, `UPDATE platform_draft SET version = version + 1 WHERE id = $1`, old.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkScheduled(ctx, old.ID, "rita", nil); !errors.Is(err, review.ErrNotApproved) {
		t.Fatalf("approved older version: %v", err)
	}

	if _, err := svc.MarkScheduled(ctx, uuid.New(), "rita", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing draft: %v", err)
	}
}

func TestStartPublishingRequiresApproval(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftScheduled)
	if _, err := svc.StartPublishing(ctx, d.ID, d.Version, nil); !errors.Is(err, review.ErrNotApproved) {
		t.Fatalf("unapproved: %v", err)
	}
	f := newDraft(t, st, domain.DraftFailed)
	if _, err := svc.Retry(ctx, f.ID, "rita", nil); !errors.Is(err, review.ErrNotApproved) {
		t.Fatalf("retry unapproved: %v", err)
	}
}

func TestEditStatusOutcome(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	cases := []struct {
		from     domain.DraftStatus
		approved bool
		want     domain.DraftStatus
		wantErr  error
	}{
		{domain.DraftDraft, false, domain.DraftDraft, nil},
		{domain.DraftInReview, false, domain.DraftInReview, nil},
		// A stale approval on an IN_REVIEW draft is cleared too.
		{domain.DraftInReview, true, domain.DraftInReview, nil},
		{domain.DraftRejected, false, domain.DraftDraft, nil},
		{domain.DraftApproved, true, domain.DraftInReview, nil},
		{domain.DraftScheduled, true, domain.DraftInReview, nil},
		{domain.DraftFailed, true, domain.DraftInReview, nil},
		{domain.DraftPublishing, true, "", review.ErrInvalidTransition},
		{domain.DraftPublished, true, "", review.ErrInvalidTransition},
	}
	for _, c := range cases {
		var d *domain.PlatformDraft
		if c.approved {
			d = approvedDraftIn(t, st, c.from)
		} else {
			d = newDraft(t, st, c.from)
		}
		entry := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now().Add(time.Hour)}
		if err := st.CreateScheduleEntry(ctx, entry); err != nil {
			t.Fatal(err)
		}
		text := "Neu " + string(c.from)
		got, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text, Comment: "fix"}, "alice")
		if !errors.Is(err, c.wantErr) {
			t.Fatalf("%s: err %v, want %v", c.from, err, c.wantErr)
		}
		if c.wantErr != nil {
			cur, _ := st.GetDraft(ctx, d.ID)
			if cur.Version != d.Version || cur.Text != d.Text {
				t.Errorf("%s: rejected edit changed the draft: %+v", c.from, cur)
			}
			continue
		}
		if got.Status != c.want || got.Version != d.Version+1 || got.ApprovedVersion != nil || got.Text != text {
			t.Errorf("%s: got status=%s version=%d approved=%v text=%q", c.from, got.Status, got.Version, got.ApprovedVersion, got.Text)
		}
		e, _ := st.GetScheduleEntry(ctx, entry.ID)
		wantEntry := domain.SchedulePlanned
		if c.from == domain.DraftApproved || c.from == domain.DraftScheduled || c.from == domain.DraftFailed {
			wantEntry = domain.ScheduleCancelled
		}
		if e.Status != wantEntry {
			t.Errorf("%s: entry %s, want %s", c.from, e.Status, wantEntry)
		}
		ev := lastEvent(t, st, d.ID)
		if ev == nil || ev.Action != review.ActionEdit || ev.FromStatus != c.from || ev.ToStatus != c.want ||
			ev.DraftVersion != d.Version+1 || ev.Comment != "fix" {
			t.Errorf("%s: event %+v", c.from, ev)
		}
	}
}

func TestEditFields(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	acc := &domain.PlatformAccount{Platform: "fake", DisplayName: "A"}
	if err := st.CreatePlatformAccount(ctx, acc); err != nil {
		t.Fatal(err)
	}
	svc := review.New(st, review.Options{})

	d := newDraft(t, st, domain.DraftDraft)
	tags := []string{"a", "b"}
	link := "https://example.org/neu"
	media := json.RawMessage(`[{"url":"https://example.org/x.png"}]`)
	warnings := []domain.Warning{{Code: "manual", Message: "m"}}
	got, err := svc.Edit(ctx, d.ID, review.EditInput{Hashtags: &tags, LinkURL: &link, AccountID: &acc.ID,
		Media: &media, Warnings: &warnings}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != d.Text {
		t.Errorf("nil Text changed text to %q", got.Text)
	}
	if len(got.Hashtags) != 2 || got.LinkURL != link || got.AccountID == nil || *got.AccountID != acc.ID ||
		len(got.Media) == 0 || len(got.Warnings) != 1 || got.Warnings[0].Code != "manual" {
		t.Fatalf("fields not applied: %+v", got)
	}
	// The input slice must not be aliased.
	tags[0] = "changed"
	if cur, _ := st.GetDraft(ctx, d.ID); cur.Hashtags[0] != "a" {
		t.Errorf("hashtags aliased: %v", cur.Hashtags)
	}

	// ClearAccount wins over AccountID; other fields stay.
	got, err = svc.Edit(ctx, d.ID, review.EditInput{Version: got.Version, ClearAccount: true, AccountID: &acc.ID}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.AccountID != nil || got.LinkURL != link || len(got.Hashtags) != 2 {
		t.Fatalf("clear account: %+v", got)
	}

	// With a validator, explicitly passed warnings are replaced.
	vsvc := review.New(st, review.Options{Validate: func(context.Context, *domain.PlatformDraft) []domain.Warning {
		return []domain.Warning{{Code: "computed"}}
	}})
	got, err = vsvc.Edit(ctx, d.ID, review.EditInput{Warnings: &warnings}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Warnings) != 1 || got.Warnings[0].Code != "computed" {
		t.Fatalf("validator warnings: %+v", got.Warnings)
	}
}

func TestEditAndSelectInputErrors(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	d := newDraft(t, st, domain.DraftDraft)
	text := "x"
	cases := []struct {
		name string
		call func() error
		want error
	}{
		{"edit without actor", func() error {
			_, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text}, " ")
			return err
		}, review.ErrActorRequired},
		{"edit missing draft", func() error {
			_, err := svc.Edit(ctx, uuid.New(), review.EditInput{Text: &text}, "alice")
			return err
		}, store.ErrNotFound},
		{"edit stale version", func() error {
			_, err := svc.Edit(ctx, d.ID, review.EditInput{Version: d.Version + 5, Text: &text}, "alice")
			return err
		}, store.ErrVersionConflict},
		{"select without actor", func() error {
			_, err := svc.SelectVariant(ctx, d.ID, "")
			return err
		}, review.ErrActorRequired},
		{"select missing draft", func() error {
			_, err := svc.SelectVariant(ctx, uuid.New(), "alice")
			return err
		}, store.ErrNotFound},
		{"transition missing draft", func() error {
			_, err := svc.Submit(ctx, uuid.New(), "alice")
			return err
		}, store.ErrNotFound},
		{"reject draft not in review", func() error {
			_, err := svc.Reject(ctx, d.ID, "rita", "nein")
			return err
		}, review.ErrInvalidTransition},
		{"auto-approve rejected", func() error {
			r := newDraft(t, st, domain.DraftRejected)
			_, err := svc.AutoApprove(ctx, r.ID, "")
			return err
		}, review.ErrInvalidTransition},
	}
	for _, c := range cases {
		if err := c.call(); !errors.Is(err, c.want) {
			t.Errorf("%s: err %v, want %v", c.name, err, c.want)
		}
	}
	if cur, _ := st.GetDraft(ctx, d.ID); cur.Version != d.Version || cur.Status != domain.DraftDraft {
		t.Fatalf("failed calls changed the draft: %+v", cur)
	}
}

func TestSelectVariantRejectsPublishingDraft(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	svc := review.New(st, review.Options{})
	ctx := context.Background()
	for _, status := range []domain.DraftStatus{domain.DraftPublishing, domain.DraftPublished} {
		d := newDraft(t, st, status)
		_, err := svc.SelectVariant(ctx, d.ID, "alice")
		var te *review.TransitionError
		if !errors.As(err, &te) || te.From != status || te.Action != review.ActionSelect {
			t.Fatalf("%s: %v", status, err)
		}
		if cur, _ := st.GetDraft(ctx, d.ID); cur.Selected {
			t.Fatalf("%s: selected despite error", status)
		}
	}
}

func TestPrepareRegenerate(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	open := newDraft(t, st, domain.DraftInReview)
	got, err := svc.PrepareRegenerate(ctx, open.ID, nil, false, "alice", "x")
	if err != nil || got.Status != domain.DraftInReview || got.Version != open.Version {
		t.Fatalf("IN_REVIEW must pass unchanged: %v %+v", err, got)
	}
	if _, err := svc.PrepareRegenerate(ctx, open.ID, nil, false, " ", "x"); !errors.Is(err, review.ErrActorRequired) {
		t.Fatalf("no actor: %v", err)
	}

	d := approvedDraftIn(t, st, domain.DraftScheduled)
	entry := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now().Add(time.Hour)}
	if err := st.CreateScheduleEntry(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareRegenerate(ctx, d.ID, nil, false, "alice", "x"); !errors.Is(err, review.ErrResetRequired) {
		t.Fatalf("without confirmation: %v", err)
	}
	stale := d.Version + 1
	if _, err := svc.PrepareRegenerate(ctx, d.ID, &stale, true, "alice", "x"); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if cur, _ := st.GetDraft(ctx, d.ID); cur.Status != domain.DraftScheduled || !review.IsApproved(cur) {
		t.Fatalf("refused prepare changed the draft: %+v", cur)
	}
	got, err = svc.PrepareRegenerate(ctx, d.ID, &d.Version, true, "alice", "Neu erzeugen")
	if err != nil || got.Status != domain.DraftDraft || got.ApprovedVersion != nil {
		t.Fatalf("confirmed: %v %+v", err, got)
	}
	if e, _ := st.GetScheduleEntry(ctx, entry.ID); e.Status != domain.ScheduleCancelled {
		t.Fatalf("entry must be cancelled: %s", e.Status)
	}
	if ev := lastEvent(t, st, d.ID); ev == nil || ev.Action != review.ActionUnschedule || ev.Comment != "Neu erzeugen" {
		t.Fatalf("event %+v", ev)
	}

	pub := newDraft(t, st, domain.DraftPublished)
	if _, err := svc.PrepareRegenerate(ctx, pub.ID, nil, true, "alice", "x"); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("PUBLISHED: %v", err)
	}
}

// TestRewriteAfterApprovalWithdrawsIt covers a rewrite result that arrives
// after the draft was approved and scheduled again while the job ran: the
// new text becomes a new version back in IN_REVIEW, the approval and the
// plan are withdrawn in the same transaction, and the history says so.
func TestRewriteAfterApprovalWithdrawsIt(t *testing.T) {
	t.Parallel()
	st := storetest.New(t)
	ctx := context.Background()
	svc := review.New(st, review.Options{})

	d := newDraft(t, st, domain.DraftDraft)
	if _, err := svc.PrepareRegenerate(ctx, d.ID, nil, false, "alice", "x"); err != nil {
		t.Fatal(err)
	}
	// While the job runs, the old text is approved and scheduled.
	if _, err := svc.Submit(ctx, d.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Approve(ctx, d.ID, "rita", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkScheduled(ctx, d.ID, "rita", nil); err != nil {
		t.Fatal(err)
	}
	entry := &domain.ScheduleEntry{DraftID: d.ID, PlannedAt: time.Now().Add(time.Hour)}
	if err := st.CreateScheduleEntry(ctx, entry); err != nil {
		t.Fatal(err)
	}
	approved, _ := st.GetDraft(ctx, d.ID)

	text := "Neuer Text"
	got, err := svc.Edit(ctx, d.ID, review.EditInput{Text: &text, Comment: "Neu erzeugt"}, "pipeline")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.DraftInReview || got.ApprovedVersion != nil || got.Version != approved.Version+1 || got.Text != text {
		t.Fatalf("rewrite result: %+v", got)
	}
	if e, _ := st.GetScheduleEntry(ctx, entry.ID); e.Status != domain.ScheduleCancelled {
		t.Fatalf("entry must be cancelled: %s", e.Status)
	}
	// The scheduler still holding the approved version cannot publish it.
	if _, err := svc.StartPublishing(ctx, d.ID, approved.Version, nil); !errors.Is(err, review.ErrInvalidTransition) {
		t.Fatalf("publishing the old version: %v", err)
	}
	var withdrawn bool
	if err := st.Pool().QueryRow(ctx, `SELECT coalesce((details->>'approvalWithdrawn')::bool, false) FROM audit_log
		WHERE target_id = $1 AND action = 'draft.edit' ORDER BY id DESC LIMIT 1`, d.ID.String()).Scan(&withdrawn); err != nil || !withdrawn {
		t.Fatalf("history must note the withdrawn approval: %v %v", err, withdrawn)
	}
}
