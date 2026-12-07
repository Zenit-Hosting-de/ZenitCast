package web

import (
	"context"
	"net/http"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// checkSlugChange refuses a new slug for a campaign whose links already
// carry the old one (store.CampaignSlugInUse): clicks on drafts and posts
// with the old utm_campaign would silently drop out of the report.
func (s *Server) checkSlugChange(ctx context.Context, c *domain.Campaign, oldSlug string) error {
	if c.Slug == oldSlug {
		return nil
	}
	inUse, err := s.st.CampaignSlugInUse(ctx, c.ID)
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
