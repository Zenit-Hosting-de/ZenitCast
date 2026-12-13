package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/campaigns"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// checkSlugChange refuses a new slug for a campaign whose links already
// carry the old one (store.CampaignSlugInUse): clicks on drafts and posts
// with the old utm_campaign would silently drop out of the report. q should
// be the transaction that locked the campaign row (GetCampaignForUpdate) and
// writes the new slug, so no draft with a link can appear in between.
func checkSlugChange(ctx context.Context, q *store.Store, c *domain.Campaign, oldSlug string) error {
	if c.Slug == oldSlug {
		return nil
	}
	inUse, err := q.CampaignSlugInUse(ctx, c.ID)
	if err != nil {
		return err
	}
	if !inUse {
		return nil
	}
	msg := "Der Slug steckt schon in Links von Entwürfen oder Posts. Lege für einen neuen Slug eine neue Kampagne an."
	return &apiError{status: http.StatusConflict, code: "slug_in_use", message: msg,
		details: []Detail{{Path: "slug", Message: msg}}}
}

// --- templates & automatic suggestions ----------------------------------------

func (s *Server) listCampaignTemplates(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, campaigns.Templates())
}

type campaignFromTemplateInput struct {
	TemplateID   string       `json:"templateId"`
	Name         *string      `json:"name"`
	Slug         *string      `json:"slug"`
	Description  *string      `json:"description"`
	StartsAt     optionalTime `json:"startsAt"`
	EndsAt       optionalTime `json:"endsAt"`
	Active       *bool        `json:"active"`
	SuggestionID optionalUUID `json:"suggestionId"`
}

type campaignSuggestionOverrideInput struct {
	Name        *string      `json:"name"`
	Slug        *string      `json:"slug"`
	Description *string      `json:"description"`
	StartsAt    optionalTime `json:"startsAt"`
	EndsAt      optionalTime `json:"endsAt"`
	Active      *bool        `json:"active"`
}

func (s *Server) createCampaignFromTemplate(w http.ResponseWriter, r *http.Request) {
	var in campaignFromTemplateInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	tpl, ok := campaigns.GetTemplate(in.TemplateID)
	if !ok {
		s.fail(w, r, invalid("templateId", "Unbekanntes Kampagnen-Template."))
		return
	}

	now := s.now().Truncate(time.Second)
	c := &domain.Campaign{
		Name:        tpl.Name,
		Description: tpl.Description,
		Active:      true,
	}
	if in.Name != nil {
		c.Name = strings.TrimSpace(*in.Name)
	}
	if c.Name == "" || len([]rune(c.Name)) > 200 {
		s.fail(w, r, invalid("name", "Gib einen Namen mit höchstens 200 Zeichen ein."))
		return
	}
	if in.Description != nil {
		c.Description = *in.Description
	}
	if in.Active != nil {
		c.Active = *in.Active
	}
	if err := applyTemplateSchedule(c, in.StartsAt, in.EndsAt, now, tpl.DefaultDurationDays); err != nil {
		s.fail(w, r, err)
		return
	}

	explicitSlug := in.Slug != nil && strings.TrimSpace(*in.Slug) != ""
	var baseSlug string
	if explicitSlug {
		c.Slug = strings.TrimSpace(*in.Slug)
		if !slugRe.MatchString(c.Slug) {
			s.fail(w, r, invalid("slug", "Der Slug besteht aus Kleinbuchstaben, Ziffern, - und _ (höchstens 64 Zeichen)."))
			return
		}
	} else {
		suffix := c.Name
		if strings.EqualFold(suffix, tpl.Name) {
			suffix = now.Format("2006-01-02")
		}
		baseSlug = campaigns.BuildSlug(tpl.SlugPrefix, suffix)
	}

	err := s.st.WithTx(r.Context(), func(q *store.Store) error {
		var sugID *uuid.UUID
		if in.SuggestionID.Set && in.SuggestionID.Value != nil {
			sug, err := q.GetCampaignSuggestionForUpdate(r.Context(), *in.SuggestionID.Value)
			if err != nil {
				return err
			}
			if sug.Status != domain.SuggestionPending {
				return &apiError{status: http.StatusConflict, code: "conflict",
					message: "Der Kampagnen-Vorschlag wurde bereits bearbeitet."}
			}
			sugID = &sug.ID
		}
		if err := createCampaignWithSlug(r.Context(), q, c, explicitSlug, baseSlug); err != nil {
			return err
		}
		if sugID != nil {
			if _, err := q.ResolveCampaignSuggestion(r.Context(), *sugID, domain.SuggestionAccepted, &c.ID, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			s.fail(w, r, &apiError{status: http.StatusConflict, code: "conflict", message: "Diesen Slug gibt es schon.",
				details: []Detail{{Path: "slug", Message: "Diesen Slug gibt es schon."}}})
			return
		}
		s.fail(w, r, err)
		return
	}

	details := map[string]any{"slug": c.Slug, "name": c.Name, "active": c.Active, "templateId": tpl.ID}
	if in.SuggestionID.Set && in.SuggestionID.Value != nil {
		details["suggestionId"] = in.SuggestionID.Value.String()
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionCampaignCreate, audit.TargetCampaign, c.ID.String(), details)
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) listCampaignSuggestions(w http.ResponseWriter, r *http.Request) {
	rawStatus := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	if rawStatus == "" {
		rawStatus = string(domain.SuggestionPending)
	}
	status := domain.CampaignSuggestionStatus(rawStatus)
	switch status {
	case domain.SuggestionPending, domain.SuggestionAccepted, domain.SuggestionDismissed:
	default:
		s.fail(w, r, invalid("status", "Erlaubt sind PENDING, ACCEPTED oder DISMISSED."))
		return
	}
	limit, err := queryInt(r, "limit", 100, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := s.st.ListCampaignSuggestions(r.Context(), status, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if list == nil {
		list = []domain.CampaignSuggestion{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) acceptCampaignSuggestion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in campaignSuggestionOverrideInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	explicitSlug := in.Slug != nil && strings.TrimSpace(*in.Slug) != ""
	if explicitSlug && !slugRe.MatchString(strings.TrimSpace(*in.Slug)) {
		s.fail(w, r, invalid("slug", "Der Slug besteht aus Kleinbuchstaben, Ziffern, - und _ (höchstens 64 Zeichen)."))
		return
	}

	now := s.now().Truncate(time.Second)
	var createdCampaign *domain.Campaign
	var updatedSuggestion *domain.CampaignSuggestion

	err = s.st.WithTx(r.Context(), func(q *store.Store) error {
		sug, err := q.GetCampaignSuggestionForUpdate(r.Context(), id)
		if err != nil {
			return err
		}
		if sug.Status != domain.SuggestionPending {
			return &apiError{status: http.StatusConflict, code: "conflict",
				message: "Der Kampagnen-Vorschlag wurde bereits bearbeitet."}
		}

		durationDays := 14
		if tpl, ok := campaigns.GetTemplate(sug.TemplateID); ok && tpl.DefaultDurationDays > 0 {
			durationDays = tpl.DefaultDurationDays
		}

		c := &domain.Campaign{
			Name:        sug.SuggestedName,
			Description: sug.Description,
			Active:      true,
		}
		if in.Name != nil {
			c.Name = strings.TrimSpace(*in.Name)
		}
		if c.Name == "" || len([]rune(c.Name)) > 200 {
			return invalid("name", "Gib einen Namen mit höchstens 200 Zeichen ein.")
		}
		if in.Description != nil {
			c.Description = *in.Description
		}
		if in.Active != nil {
			c.Active = *in.Active
		}
		if err := applyTemplateSchedule(c, in.StartsAt, in.EndsAt, now, durationDays); err != nil {
			return err
		}

		baseSlug := sug.SuggestedSlug
		if explicitSlug {
			c.Slug = strings.TrimSpace(*in.Slug)
		} else if !slugRe.MatchString(baseSlug) {
			baseSlug = campaigns.BuildSlug("campaign", c.Name)
		}
		if err := createCampaignWithSlug(r.Context(), q, c, explicitSlug, baseSlug); err != nil {
			return err
		}
		resolved, err := q.ResolveCampaignSuggestion(r.Context(), sug.ID, domain.SuggestionAccepted, &c.ID, now)
		if err != nil {
			return err
		}
		createdCampaign = c
		updatedSuggestion = resolved
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			s.fail(w, r, &apiError{status: http.StatusConflict, code: "conflict", message: "Diesen Slug gibt es schon.",
				details: []Detail{{Path: "slug", Message: "Diesen Slug gibt es schon."}}})
			return
		}
		s.fail(w, r, err)
		return
	}

	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionCampaignSuggestionAccept,
		audit.TargetCampaignSuggestion, updatedSuggestion.ID.String(), map[string]any{
			"campaignId": createdCampaign.ID.String(),
			"slug":       createdCampaign.Slug,
			"templateId": updatedSuggestion.TemplateID,
		})
	writeJSON(w, http.StatusCreated, map[string]any{
		"campaign":   createdCampaign,
		"suggestion": updatedSuggestion,
	})
}

func (s *Server) dismissCampaignSuggestion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sug, err := s.st.ResolveCampaignSuggestion(r.Context(), id, domain.SuggestionDismissed, nil, s.now())
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, http.StatusConflict, "conflict", "Der Kampagnen-Vorschlag wurde bereits bearbeitet.", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionCampaignSuggestionDismiss,
		audit.TargetCampaignSuggestion, sug.ID.String(), map[string]any{"templateId": sug.TemplateID})
	writeJSON(w, http.StatusOK, sug)
}

func applyTemplateSchedule(c *domain.Campaign, startsAt, endsAt optionalTime, now time.Time, defaultDays int) error {
	if startsAt.Set {
		c.StartsAt = startsAt.Value
	} else {
		t := now
		c.StartsAt = &t
	}
	if endsAt.Set {
		c.EndsAt = endsAt.Value
	} else if c.StartsAt != nil && defaultDays > 0 {
		t := c.StartsAt.AddDate(0, 0, defaultDays)
		c.EndsAt = &t
	}
	if c.StartsAt != nil && c.EndsAt != nil && c.EndsAt.Before(*c.StartsAt) {
		return invalid("endsAt", "Das Ende liegt vor dem Beginn.")
	}
	return nil
}

// createCampaignWithSlug inserts c inside q. When explicitSlug is true, a
// duplicate slug yields store.ErrConflict; otherwise unique numeric/random
// suffixes are tried using nested savepoints so conflicts never abort the
// outer PostgreSQL transaction.
func createCampaignWithSlug(ctx context.Context, q *store.Store, c *domain.Campaign, explicitSlug bool, baseSlug string) error {
	if explicitSlug {
		return q.CreateCampaign(ctx, c)
	}
	if !slugRe.MatchString(baseSlug) {
		baseSlug = campaigns.BuildSlug("campaign", c.Name)
	}
	for i := 1; i <= 25; i++ {
		candidate := baseSlug
		if i > 1 {
			candidate = campaigns.WithSlugSuffix(baseSlug, i)
		}
		c.ID = uuid.Nil
		c.Slug = candidate
		err := q.WithTx(ctx, func(sp *store.Store) error {
			return sp.CreateCampaign(ctx, c)
		})
		if err == nil {
			return nil
		}
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	// Final fallback with short random UUID suffix.
	suffix := uuid.NewString()[:8]
	c.ID = uuid.Nil
	c.Slug = campaigns.Slugify(baseSlug, campaigns.MaxSlugLength-len(suffix)-1) + "-" + suffix
	return q.CreateCampaign(ctx, c)
}
