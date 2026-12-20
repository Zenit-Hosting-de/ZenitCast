package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func (s *Server) listDrafts(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 100, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	post, err := queryUUID(r, "postId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	campaign, err := queryUUID(r, "campaignId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := store.DraftFilter{Platform: r.URL.Query().Get("platform"), PostID: post, CampaignID: campaign, Limit: limit}
	for _, st := range r.URL.Query()["status"] {
		if st != "" {
			f.Statuses = append(f.Statuses, domain.DraftStatus(st))
		}
	}
	summary := r.URL.Query().Get("view") == "summary"
	if summary {
		f.Limit = limit + 1 // one more tells whether there are more
	}
	list, err := s.st.ListDrafts(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !summary {
		writeJSON(w, http.StatusOK, list)
		return
	}
	page := draftSummaryPage{Items: make([]draftSummary, 0, len(list)), HasMore: len(list) > limit}
	if page.HasMore {
		list = list[:limit]
	}
	for i := range list {
		sum := summarizeDraft(&list[i])
		sum.OverLimit = tooLong(s.draftSummaryValidation(r.Context(), &list[i]))
		page.Items = append(page.Items, sum)
	}
	writeJSON(w, http.StatusOK, page)
}

// draftSummary is one row of GET /api/drafts?view=summary: what the review
// list shows, without the full text, post and idea (the full list was
// several hundred kilobytes for 200 drafts).
type draftSummary struct {
	ID           uuid.UUID          `json:"id"`
	PostID       uuid.UUID          `json:"postId"`
	Platform     string             `json:"platform"`
	VariantNo    int                `json:"variantNo"`
	Adapter      string             `json:"adapter"`
	Status       domain.DraftStatus `json:"status"`
	Version      int                `json:"version"`
	Selected     bool               `json:"selected"`
	Excerpt      string             `json:"excerpt"`
	WarningCount int                `json:"warningCount"`
	// OverLimit is true when the saved text is longer than the platform
	// (or the draft's account) allows, by the same validation as
	// GET /api/drafts/{id}: such a draft cannot be approved.
	OverLimit bool      `json:"overLimit"`
	UpdatedAt time.Time `json:"updatedAt"`
	IdeaID    uuid.UUID `json:"ideaId"`
	IdeaTitle string    `json:"ideaTitle"`
}

// draftSummaryPage is the answer of GET /api/drafts?view=summary. HasMore
// is true when more drafts match than limit; the list is never cut off
// without saying so.
type draftSummaryPage struct {
	Items   []draftSummary `json:"items"`
	HasMore bool           `json:"hasMore"`
}

// excerptLen is the length of draftSummary.Excerpt in characters.
const excerptLen = 100

func summarizeDraft(d *store.DraftWithContext) draftSummary {
	excerpt := d.Text
	if r := []rune(excerpt); len(r) > excerptLen {
		excerpt = string(r[:excerptLen]) + "…"
	}
	return draftSummary{ID: d.ID, PostID: d.PostID, Platform: d.Platform, VariantNo: d.VariantNo, Adapter: d.Adapter,
		Status: d.Status, Version: d.Version, Selected: d.Selected, Excerpt: excerpt, WarningCount: len(d.Warnings),
		UpdatedAt: d.UpdatedAt, IdeaID: d.Idea.ID, IdeaTitle: d.Idea.Title}
}

// draftDetail is the answer of GET /api/drafts/{id}.
type draftDetail struct {
	Draft        domain.PlatformDraft   `json:"draft"`
	Post         domain.Post            `json:"post"`
	Idea         domain.Idea            `json:"idea"`
	Variants     []domain.PlatformDraft `json:"variants"`
	Events       []domain.ReviewEvent   `json:"events"`
	Validation   []domain.Warning       `json:"validation"`
	PublishedURL string                 `json:"publishedUrl,omitempty"`
}

func (s *Server) getDraft(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx := r.Context()
	d, err := s.st.GetDraft(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	post, err := s.st.GetPost(ctx, d.PostID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	idea, err := s.st.GetIdea(ctx, post.IdeaID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	siblings, err := s.st.ListDraftsByPost(ctx, d.PostID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	variants := []domain.PlatformDraft{}
	for _, v := range siblings {
		if v.Platform == d.Platform && v.ID != d.ID {
			variants = append(variants, v)
		}
	}
	events, err := s.st.ListReviewEvents(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	validation := s.draftValidation(ctx, d)
	var publishedURL string
	if pubs, err := s.st.ListPublications(ctx, store.PublicationFilter{
		Status:  domain.PublicationPublished,
		DraftID: &id,
		Limit:   10,
	}); err == nil {
		for _, p := range pubs {
			if u := strings.TrimSpace(p.ExternalURL); u != "" {
				publishedURL = u
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, draftDetail{Draft: *d, Post: *post, Idea: *idea, Variants: variants,
		Events: events, Validation: validation, PublishedURL: publishedURL})
}

// draftValidation returns the findings for the saved version of d: the
// pipeline's validation (platform rules and the limits of the draft's
// account) or, without a pipeline, the warnings stored on the draft. The
// result is never nil.
func (s *Server) draftValidation(ctx context.Context, d *domain.PlatformDraft) []domain.Warning {
	validation := d.Warnings
	if s.opts.Pipeline != nil {
		validation = s.opts.Pipeline.Validate(ctx, d)
	}
	if validation == nil {
		validation = []domain.Warning{}
	}
	return validation
}

// draftSummaryValidation computes local validation findings for a draft list
// row using the already-loaded post, avoiding N+1 account/post lookups and
// remote HTTP calls.
func (s *Server) draftSummaryValidation(ctx context.Context, d *store.DraftWithContext) []domain.Warning {
	validation := d.Warnings
	if s.opts.Pipeline != nil {
		validation = s.opts.Pipeline.ValidateWithOptions(ctx, &d.PlatformDraft, pipeline.ValidateOptions{
			LocalOnly: true,
			Post:      &d.Post,
		})
	}
	if validation == nil {
		validation = []domain.Warning{}
	}
	return validation
}

// tooLong reports whether the findings include a text over the length limit.
func tooLong(ws []domain.Warning) bool {
	for _, w := range ws {
		if w.Code == publish.IssueTooLong {
			return true
		}
	}
	return false
}

func (s *Server) patchDraft(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Text      *string          `json:"text"`
		Hashtags  *[]string        `json:"hashtags"`
		LinkURL   *string          `json:"linkUrl"`
		AccountID optionalUUID     `json:"accountId"`
		Media     *json.RawMessage `json:"media"`
		Options   *json.RawMessage `json:"options"`
		Version   int              `json:"version"`
		Comment   string           `json:"comment"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	edit := review.EditInput{Version: in.Version, Text: in.Text, Hashtags: in.Hashtags, LinkURL: in.LinkURL,
		Media: in.Media, Options: in.Options, Comment: in.Comment}
	if in.AccountID.Set {
		if in.AccountID.Value == nil {
			edit.ClearAccount = true
		} else {
			d, err := s.st.GetDraft(r.Context(), id)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			acc, err := s.st.GetPlatformAccount(r.Context(), *in.AccountID.Value)
			if err != nil || acc.Platform != d.Platform {
				s.fail(w, r, invalid("accountId", "Dieses Konto passt nicht zur Plattform des Entwurfs."))
				return
			}
			edit.AccountID = in.AccountID.Value
		}
	}
	if in.Hashtags != nil && *in.Hashtags == nil {
		empty := []string{}
		edit.Hashtags = &empty
	}
	d, err := s.review.Edit(r.Context(), id, edit, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

type commentBody struct {
	Comment string `json:"comment"`
	Version *int   `json:"version"`
}

func (s *Server) draftAction(w http.ResponseWriter, r *http.Request, fn func(id uuid.UUID, actor string, body commentBody) (*domain.PlatformDraft, error)) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in commentBody
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := fn(id, auth.Actor(r.Context()), in)
	if err != nil {
		s.fail(w, r, draftError(err))
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// errNotSelected answers approve, schedule and retry of a variant that is
// not the selected one of its post and platform.
var errNotSelected = newError(http.StatusConflict, "not_selected",
	"Nur die gewählte Variante kann freigegeben und eingeplant werden. Wähle sie zuerst.")

// errResetRequired answers a regenerate of an approved or planned draft
// without resetApproval.
var errResetRequired = newError(http.StatusConflict, "reset_required",
	"Neu erzeugen hebt die Freigabe und die Planung auf. Bestätige das ausdrücklich.")

// errOverLimit answers approve of a draft whose text exceeds the platform limit.
var errOverLimit = newError(http.StatusConflict, "over_limit",
	"Der Entwurf überschreitet das Zeichenlimit der Plattform. Kürze den Text vor der Freigabe.")

// draftError maps review errors that have no general mapping in fail.
func draftError(err error) error {
	if errors.Is(err, review.ErrNotSelected) {
		return errNotSelected
	}
	return err
}

const discordNotifyTimeout = 10 * time.Second

func (s *Server) submitDraft(w http.ResponseWriter, r *http.Request) {
	s.draftAction(w, r, func(id uuid.UUID, actor string, _ commentBody) (*domain.PlatformDraft, error) {
		d, err := s.review.Submit(r.Context(), id, actor)
		if err != nil {
			return nil, err
		}
		if s.opts.DiscordBot != nil {
			s.notifyDiscordDraftReady(*d, actor)
		}
		return d, nil
	})
}

func (s *Server) notifyDiscordDraftReady(d domain.PlatformDraft, actor string) {
	bot := s.opts.DiscordBot
	if bot == nil {
		return
	}
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	if s.bgClosed {
		return
	}
	publicURL := strings.TrimRight(strings.TrimSpace(s.opts.PublicURL), "/")
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		ctx, cancel := context.WithTimeout(s.bgCtx, discordNotifyTimeout)
		defer cancel()

		title := "Entwurf zur Freigabe"
		if post, err := s.st.GetPost(ctx, d.PostID); err == nil && post != nil {
			if idea, err := s.st.GetIdea(ctx, post.IdeaID); err == nil && idea != nil {
				if t := strings.TrimSpace(idea.Title); t != "" {
					title = t
				}
			}
		}

		var studioURL string
		if publicURL != "" {
			studioURL = publicURL + "/review/" + d.ID.String()
		}

		bot.NotifyDraftReady(ctx, discordbot.ReviewCard{
			DraftID:   d.ID,
			Platform:  d.Platform,
			Title:     title,
			Excerpt:   d.Text,
			Author:    actor,
			StudioURL: studioURL,
		})
	}()
}

func (s *Server) approveDraft(w http.ResponseWriter, r *http.Request) {
	s.draftAction(w, r, func(id uuid.UUID, actor string, b commentBody) (*domain.PlatformDraft, error) {
		ctx := r.Context()
		d, err := s.st.GetDraft(ctx, id)
		if err != nil {
			return nil, err
		}
		if b.Version != nil && d.Version != *b.Version {
			return nil, store.ErrVersionConflict
		}
		if tooLong(s.draftValidation(ctx, d)) {
			return nil, errOverLimit
		}
		ver := d.Version
		return s.review.ApproveVersion(ctx, id, &ver, actor, b.Comment)
	})
}

func (s *Server) rejectDraft(w http.ResponseWriter, r *http.Request) {
	s.draftAction(w, r, func(id uuid.UUID, actor string, b commentBody) (*domain.PlatformDraft, error) {
		return s.review.RejectVersion(r.Context(), id, b.Version, actor, b.Comment)
	})
}

func (s *Server) selectDraft(w http.ResponseWriter, r *http.Request) {
	s.draftAction(w, r, func(id uuid.UUID, actor string, _ commentBody) (*domain.PlatformDraft, error) {
		return s.review.SelectVariant(r.Context(), id, actor)
	})
}

func (s *Server) unscheduleDraft(w http.ResponseWriter, r *http.Request) {
	s.draftAction(w, r, func(id uuid.UUID, actor string, b commentBody) (*domain.PlatformDraft, error) {
		return s.review.UnscheduleVersion(r.Context(), id, b.Version, actor, b.Comment)
	})
}

func (s *Server) regenerateDraft(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Hint string `json:"hint"`
		// ResetApproval confirms that regenerating an APPROVED, SCHEDULED
		// or FAILED draft withdraws its approval and plan right away.
		ResetApproval bool `json:"resetApproval"`
		Version       *int `json:"version"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len([]rune(in.Hint)) > 2000 {
		s.fail(w, r, invalid("hint", "Der Hinweis darf höchstens 2000 Zeichen lang sein."))
		return
	}
	if s.opts.Pipeline == nil {
		// Nothing changes here; answer as a regenerate with a pipeline
		// would, then report that none is available.
		d, err := s.st.GetDraft(r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		reset := d.Status == domain.DraftApproved || d.Status == domain.DraftScheduled || d.Status == domain.DraftFailed
		if reset && !in.ResetApproval {
			s.fail(w, r, errResetRequired)
			return
		}
		s.fail(w, r, errUnavailable)
		return
	}
	// The old text must not go out while the new one is written: the
	// approval and the plan of an APPROVED, SCHEDULED or FAILED draft are
	// withdrawn before the job starts, only on explicit confirmation, and
	// checked with the draft row locked so a concurrent approve or schedule
	// cannot slip past it. A result that arrives after a new approval goes
	// back to IN_REVIEW with that approval withdrawn (review.Edit).
	if _, err := s.review.PrepareRegenerate(r.Context(), id, in.Version, in.ResetApproval, auth.Actor(r.Context()),
		"Neu erzeugen: Freigabe und Planung aufgehoben"); err != nil {
		if errors.Is(err, review.ErrResetRequired) {
			err = errResetRequired
		}
		s.fail(w, r, err)
		return
	}
	job, err := s.opts.Pipeline.Regenerate(r.Context(), id, in.Hint, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]uuid.UUID{"jobId": job.ID})
}

func (s *Server) scheduleDraft(w http.ResponseWriter, r *http.Request) {
	if s.opts.Schedule == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in schedule.Request
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.MaxCount != nil && *in.MaxCount < 1 {
		s.fail(w, r, invalid("maxCount", "Die Anzahl muss mindestens 1 sein."))
		return
	}
	entries, err := s.opts.Schedule.Schedule(r.Context(), id, in, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, draftError(err))
		return
	}
	if entries == nil {
		entries = []domain.ScheduleEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}
