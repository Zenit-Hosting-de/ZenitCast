package analytics

import (
	"context"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// AnalyticsProvider reads click numbers of UTM-tagged links from an
// external analytics system (utm_campaign = campaign slug, utm_source =
// platform). Implementations are plugins; the system is not decided yet.
type AnalyticsProvider interface {
	// Name identifies the provider, e.g. "matomo".
	Name() string
	// Clicks returns one row per utm_source for the campaign in [from, to).
	// CampaignID and empty periods are filled in by the caller.
	Clicks(ctx context.Context, campaign domain.Campaign, from, to time.Time) ([]store.AnalyticsSnapshot, error)
}

// NoopProvider is the default provider: it reports no data.
type NoopProvider struct{}

// Name implements AnalyticsProvider.
func (NoopProvider) Name() string { return "none" }

// Clicks implements AnalyticsProvider and returns nothing.
func (NoopProvider) Clicks(context.Context, domain.Campaign, time.Time, time.Time) ([]store.AnalyticsSnapshot, error) {
	return nil, nil
}
