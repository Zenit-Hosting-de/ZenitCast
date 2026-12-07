package store

import (
	"context"

	"github.com/google/uuid"
)

// CampaignSlugInUse reports whether a platform draft of the campaign has a
// link. Links carry the slug as utm_campaign from the moment the draft is
// generated, so once such a draft exists (in review, scheduled or
// published) the slug must not change: clicks on those links would no
// longer be counted for the campaign.
func (s *Store) CampaignSlugInUse(ctx context.Context, campaignID uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform_draft d
		JOIN post po ON po.id = d.post_id
		WHERE po.campaign_id = $1 AND d.link_url <> '')`, campaignID).Scan(&ok)
	return ok, err
}
