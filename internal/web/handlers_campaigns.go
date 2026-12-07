package web

import (
	"context"
	"net/http"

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
