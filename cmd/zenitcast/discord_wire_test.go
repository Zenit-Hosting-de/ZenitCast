package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func TestPendingReviewItemsFromDrafts(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	idOldest := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	idTieA := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	idTieB := uuid.MustParse("00000000-0000-0000-0000-000000000003")
	idApproved := uuid.MustParse("00000000-0000-0000-0000-000000000004")

	longText := strings.Repeat("ä", 200)
	drafts := []store.DraftWithContext{
		{
			PlatformDraft: domain.PlatformDraft{
				ID:        idTieB,
				Platform:  "bluesky",
				Status:    domain.DraftInReview,
				Text:      "",
				CreatedAt: t0.Add(time.Minute),
			},
			Idea: domain.Idea{Title: "  Fallback\n\tTitle  "},
		},
		{
			PlatformDraft: domain.PlatformDraft{
				ID:        idApproved,
				Platform:  "x",
				Status:    domain.DraftApproved,
				Text:      "Should be excluded",
				CreatedAt: t0.Add(-time.Minute),
			},
		},
		{
			PlatformDraft: domain.PlatformDraft{
				ID:        idTieA,
				Platform:  "mastodon",
				Status:    domain.DraftInReview,
				Text:      longText,
				CreatedAt: t0.Add(time.Minute),
			},
		},
		{
			PlatformDraft: domain.PlatformDraft{
				ID:        idOldest,
				Platform:  "discord",
				Status:    domain.DraftInReview,
				Text:      "Erster   Entwurf\nmit Umbruch",
				CreatedAt: t0,
			},
		},
	}

	got := pendingReviewItemsFromDrafts(drafts, 2)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].DraftID != idOldest || got[0].Platform != "discord" || got[0].Preview != "Erster Entwurf mit Umbruch" {
		t.Fatalf("item[0] = %+v", got[0])
	}
	if got[1].DraftID != idTieA || got[1].Platform != "mastodon" {
		t.Fatalf("item[1] = %+v, want tie-breaker %s", got[1], idTieA)
	}
	if !strings.HasSuffix(got[1].Preview, "…") || len([]rune(got[1].Preview)) != maxReviewQueuePreviewRunes {
		t.Fatalf("truncated preview runes=%d, preview=%q", len([]rune(got[1].Preview)), got[1].Preview)
	}

	all := pendingReviewItemsFromDrafts(drafts, 0)
	if len(all) != 3 || all[2].DraftID != idTieB || all[2].Preview != "Fallback Title" {
		t.Fatalf("all = %+v", all)
	}
}

func TestReviewQueueAdapterNilSafe(t *testing.T) {
	var nilAdapter *reviewQueueAdapter
	items, err := nilAdapter.ListPendingReview(context.Background(), 5)
	if err != nil || items != nil {
		t.Fatalf("nil adapter = %v, %v", items, err)
	}
	empty := &reviewQueueAdapter{}
	items, err = empty.ListPendingReview(context.Background(), 5)
	if err != nil || items != nil {
		t.Fatalf("nil store adapter = %v, %v", items, err)
	}
}

func TestDraftSubmitNotifier(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	var nilNotifier *draftSubmitNotifier
	nilNotifier.enqueue(context.Background(), &domain.PlatformDraft{ID: uuid.New()})
	nilNotifier.run(context.Background())

	var (
		mu          sync.Mutex
		gotCards    []discordbot.ReviewCard
		titleLooked bool
	)
	done := make(chan struct{}, 1)
	n := &draftSubmitNotifier{
		ch:         make(chan *domain.PlatformDraft, 1),
		configured: func(context.Context) bool { return true },
		loadTitle: func(context.Context, uuid.UUID) string {
			mu.Lock()
			titleLooked = true
			mu.Unlock()
			return "Release-Beitrag"
		},
		notify: func(_ context.Context, card discordbot.ReviewCard) {
			mu.Lock()
			gotCards = append(gotCards, card)
			mu.Unlock()
			select {
			case done <- struct{}{}:
			default:
			}
		},
		publicURL: "https://studio.example/",
		log:       discard,
	}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		n.run(ctx)
	}()

	draft := &domain.PlatformDraft{
		ID:       uuid.New(),
		PostID:   uuid.New(),
		Platform: "mastodon",
		Text:     "Hallo Welt",
	}
	n.enqueue(ctx, draft)
	// Mutate caller's draft immediately to verify value-copy race safety.
	draft.Text = "MUTATED"

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		wg.Wait()
		t.Fatal("timed out waiting for notification")
	}

	mu.Lock()
	cards := append([]discordbot.ReviewCard(nil), gotCards...)
	looked := titleLooked
	mu.Unlock()
	if !looked || len(cards) != 1 {
		t.Fatalf("looked=%v cards=%+v", looked, cards)
	}
	wantURL := "https://studio.example/review/" + draft.ID.String()
	if cards[0].Title != "Release-Beitrag" || cards[0].Excerpt != "Hallo Welt" ||
		cards[0].Author != pipeline.ActorPipeline || cards[0].StudioURL != wantURL {
		t.Fatalf("card = %+v", cards[0])
	}

	// Unconfigured bot skips title lookup and notify cleanly.
	mu.Lock()
	titleLooked = false
	mu.Unlock()
	n.configured = func(context.Context) bool { return false }
	n.deliver(ctx, &domain.PlatformDraft{ID: uuid.New(), PostID: uuid.New()})
	mu.Lock()
	looked = titleLooked
	cardCount := len(gotCards)
	mu.Unlock()
	if looked || cardCount != 1 {
		t.Fatalf("unconfigured path looked=%v count=%d", looked, cardCount)
	}

	// Panic inside notify is recovered cleanly.
	n.configured = func(context.Context) bool { return true }
	n.notify = func(context.Context, discordbot.ReviewCard) { panic("boom") }
	n.deliver(ctx, &domain.PlatformDraft{ID: uuid.New()})

	// Full queue drops without blocking.
	n.ch <- &domain.PlatformDraft{ID: uuid.New()}
	n.enqueue(ctx, &domain.PlatformDraft{ID: uuid.New()})

	cancel()
	wg.Wait()
}
