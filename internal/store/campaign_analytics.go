package store

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// CampaignAnalyticsProgress returns, per campaign, the end of the last
// analytics period that was collected (campaign.analytics_collected_until).
// Campaigns that were never collected are missing from the map.
func (s *Store) CampaignAnalyticsProgress(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	rows, err := s.db.Query(ctx, `SELECT id, analytics_collected_until FROM campaign
		WHERE analytics_collected_until IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id uuid.UUID
		var t time.Time
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// SetCampaignAnalyticsCollected records that the analytics periods of the
// campaign up to until (exclusive) are collected. The value never moves
// backwards, so a slower concurrent collector cannot undo progress. A
// missing campaign is ignored.
func (s *Store) SetCampaignAnalyticsCollected(ctx context.Context, campaignID uuid.UUID, until time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE campaign SET analytics_collected_until =
		GREATEST(COALESCE(analytics_collected_until, $2), $2) WHERE id = $1`, campaignID, until)
	return mapErr(err)
}
