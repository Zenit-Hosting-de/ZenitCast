// Package events combines the DACH seasonal and gaming calendar (Easter,
// Christmas, New Year's Eve, Black Friday, Gamescom, etc.) with live
// Zenit-Hosting events sourced from context feeds, source items, and backend
// marketing campaigns.
package events

import "time"

// Event sources.
const (
	SourceSeasonal     = "seasonal"
	SourceZenitHosting = "zenit-hosting"
	SourceMerged       = "merged"
)

// Event kinds.
const (
	KindHoliday     = "holiday"
	KindPromotion   = "promotion"
	KindCampaign    = "campaign"
	KindBroadcast   = "broadcast"
	KindGameRelease = "game_release"
	KindStatus      = "status"
)

// Visual themes used by card/Reel renderers and the Event-Radar UI.
const (
	ThemeEaster      = "easter"
	ThemeChristmas   = "christmas"
	ThemeNewYear     = "newyear"
	ThemeHalloween   = "halloween"
	ThemeBlackFriday = "blackfriday"
	ThemeSummer      = "summer"
	ThemeGaming      = "gaming"
	ThemeHoliday     = "holiday"
	ThemeZenitEvent  = "zenit-event"
)

// Event lifecycle statuses relative to the query timestamp.
const (
	StatusToday    = "today"
	StatusActive   = "active"
	StatusUpcoming = "upcoming"
)

// DefaultTimezone is the canonical DACH calendar timezone.
const DefaultTimezone = "Europe/Berlin"

// Event describes one seasonal, gaming, or live Zenit-Hosting occasion that
// can drive timely social posts, cards, and voiced Reels.
type Event struct {
	ID                 string    `json:"id"`
	Slug               string    `json:"slug"`
	Title              string    `json:"title"`
	Source             string    `json:"source"` // "seasonal" | "zenit-hosting" | "merged"
	Kind               string    `json:"kind"`   // "holiday" | "promotion" | "campaign" | "broadcast" | "game_release" | "status"
	Theme              string    `json:"theme"`
	Status             string    `json:"status"` // "today" | "active" | "upcoming"
	StartsAt           time.Time `json:"startsAt"`
	EndsAt             time.Time `json:"endsAt"`
	DaysUntil          int       `json:"daysUntil"`
	LeadDays           int       `json:"leadDays"`
	Priority           int       `json:"priority"`
	Badge              string    `json:"badge"`
	DateLabel          string    `json:"dateLabel"`
	VisualAccent       string    `json:"visualAccent"`
	VoiceoverMood      string    `json:"voiceoverMood"`
	Summary            string    `json:"summary"`
	ContentAngle       string    `json:"contentAngle"`
	SuggestedTopicHint string    `json:"suggestedTopicHint"`
	SuggestedHashtags  []string  `json:"suggestedHashtags"`
	HasPromo           bool      `json:"hasPromo"`
	PromoCode          string    `json:"promoCode,omitempty"`
	DiscountLabel      string    `json:"discountLabel,omitempty"`
	URL                string    `json:"url,omitempty"`
	CampaignSlug       string    `json:"campaignSlug,omitempty"`
	Facts              []string  `json:"facts,omitempty"`
}

// UpcomingResponse is returned by GET /api/events/upcoming.
type UpcomingResponse struct {
	GeneratedAt time.Time `json:"generatedAt"`
	Timezone    string    `json:"timezone"`
	ActiveCount int       `json:"activeCount"`
	Events      []Event   `json:"events"`
}
