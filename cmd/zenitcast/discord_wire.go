package main

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

const (
	defaultReviewQueueLimit    = 5
	minReviewQueueFetch        = 100
	maxReviewQueueFetch        = 500
	maxReviewQueuePreviewRunes = 160

	discordDraftNotifyTimeout = 10 * time.Second
	discordDraftNotifyBuffer  = 64
	defaultReviewCardTitle    = "Entwurf zur Freigabe"
)

// reviewQueueAdapter exposes pending IN_REVIEW drafts from store.Store to the
// Discord bot's /zenitcast queue and /zenitcast status commands.
type reviewQueueAdapter struct {
	st *store.Store
}

// ListPendingReview returns up to limit IN_REVIEW drafts sorted by creation
// time (oldest first so waiting drafts do not starve).
//
// Because store.ListDrafts orders by updated_at DESC, this adapter fetches a
// bounded window (at least 100, at most 500) and sorts by CreatedAt locally.
func (a *reviewQueueAdapter) ListPendingReview(ctx context.Context, limit int) ([]discordbot.PendingReviewItem, error) {
	if a == nil || a.st == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultReviewQueueLimit
	}
	fetchLimit := limit
	if fetchLimit < minReviewQueueFetch {
		fetchLimit = minReviewQueueFetch
	}
	if fetchLimit > maxReviewQueueFetch {
		fetchLimit = maxReviewQueueFetch
	}
	drafts, err := a.st.ListDrafts(ctx, store.DraftFilter{
		Statuses: []domain.DraftStatus{domain.DraftInReview},
		Limit:    fetchLimit,
	})
	if err != nil {
		return nil, err
	}
	return pendingReviewItemsFromDrafts(drafts, limit), nil
}

func pendingReviewItemsFromDrafts(drafts []store.DraftWithContext, limit int) []discordbot.PendingReviewItem {
	if limit <= 0 {
		limit = defaultReviewQueueLimit
	}
	filtered := make([]store.DraftWithContext, 0, len(drafts))
	for _, d := range drafts {
		if d.Status != domain.DraftInReview {
			continue
		}
		filtered = append(filtered, d)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].CreatedAt.Equal(filtered[j].CreatedAt) {
			return filtered[i].CreatedAt.Before(filtered[j].CreatedAt)
		}
		return filtered[i].ID.String() < filtered[j].ID.String()
	})
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	out := make([]discordbot.PendingReviewItem, 0, len(filtered))
	for _, d := range filtered {
		preview := collapseWhitespace(d.Text)
		if preview == "" {
			preview = collapseWhitespace(d.Idea.Title)
		}
		out = append(out, discordbot.PendingReviewItem{
			DraftID:   d.ID,
			Platform:  d.Platform,
			Preview:   truncatePreviewRunes(preview, maxReviewQueuePreviewRunes),
			CreatedAt: d.CreatedAt,
		})
	}
	return out
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncatePreviewRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

// draftSubmitNotifier delivers best-effort Discord review cards for drafts
// submitted by the pipeline without blocking draft generation.
type draftSubmitNotifier struct {
	ch         chan *domain.PlatformDraft
	configured func(ctx context.Context) bool
	loadTitle  func(ctx context.Context, postID uuid.UUID) string
	notify     func(ctx context.Context, card discordbot.ReviewCard)
	publicURL  string
	log        *slog.Logger
}

func newDiscordDraftNotifier(st *store.Store, vault *web.Vault, bot *discordbot.Service, publicURL string, log *slog.Logger) *draftSubmitNotifier {
	if log == nil {
		log = slog.Default()
	}
	n := &draftSubmitNotifier{
		ch:        make(chan *domain.PlatformDraft, discordDraftNotifyBuffer),
		publicURL: strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		log:       log,
	}
	if vault != nil {
		n.configured = func(ctx context.Context) bool {
			cfg, err := vault.LoadDiscordBot(ctx)
			if err != nil {
				return false
			}
			return strings.TrimSpace(cfg.BotToken) != "" && strings.TrimSpace(cfg.ReviewChannelID) != ""
		}
	}
	if st != nil {
		n.loadTitle = func(ctx context.Context, postID uuid.UUID) string {
			post, err := st.GetPost(ctx, postID)
			if err != nil || post == nil {
				return ""
			}
			idea, err := st.GetIdea(ctx, post.IdeaID)
			if err != nil || idea == nil {
				return ""
			}
			return strings.TrimSpace(idea.Title)
		}
	}
	if bot != nil {
		n.notify = bot.NotifyDraftReady
	}
	return n
}

// enqueue copies draft by value and schedules a best-effort notification. It
// never blocks and is safe to call when the notifier or draft is nil.
func (n *draftSubmitNotifier) enqueue(_ context.Context, draft *domain.PlatformDraft) {
	if n == nil || n.notify == nil || draft == nil || draft.ID == uuid.Nil {
		return
	}
	cp := *draft
	select {
	case n.ch <- &cp:
	default:
		n.log.Warn("discord bot: dropping draft review notification because queue is full",
			"draft_id", cp.ID.String())
	}
}

// run processes queued notifications until ctx is cancelled.
func (n *draftSubmitNotifier) run(ctx context.Context) {
	if n == nil || n.notify == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case d := <-n.ch:
			n.deliver(ctx, d)
		}
	}
}

func (n *draftSubmitNotifier) deliver(ctx context.Context, d *domain.PlatformDraft) {
	if n == nil || n.notify == nil || d == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			n.log.Warn("discord bot: panic while dispatching draft notification",
				"draft_id", d.ID.String())
		}
	}()
	nctx, cancel := context.WithTimeout(ctx, discordDraftNotifyTimeout)
	defer cancel()

	if n.configured != nil && !n.configured(nctx) {
		return
	}
	title := defaultReviewCardTitle
	if n.loadTitle != nil && d.PostID != uuid.Nil {
		if t := strings.TrimSpace(n.loadTitle(nctx, d.PostID)); t != "" {
			title = t
		}
	}
	author := strings.TrimSpace(d.UpdatedBy)
	if author == "" {
		author = pipeline.ActorPipeline
	}
	var studioURL string
	if base := strings.TrimRight(strings.TrimSpace(n.publicURL), "/"); base != "" {
		studioURL = base + "/review/" + d.ID.String()
	}
	n.notify(nctx, discordbot.ReviewCard{
		DraftID:   d.ID,
		Platform:  d.Platform,
		Title:     title,
		Excerpt:   d.Text,
		Author:    author,
		StudioURL: studioURL,
	})
}
