package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	defaultWindowDays = 60
	maxWindowDays     = 365
	recentItemMaxAge  = 14 * 24 * time.Hour
	itemListLimit     = 20
	zenitDefaultColor = "#e11d48"
	statusAccentColor = "#38bdf8"
	releaseColor      = "#a855f7"
)

var (
	publicPromoCodeRe = regexp.MustCompile(`(?i)öffentlicher\s+code:\s*([A-Z0-9][A-Z0-9_-]{2,31})`)
	slugCleanRe       = regexp.MustCompile(`[^a-z0-9-]+`)
)

// ContextLister returns stored context-feed background snapshots.
type ContextLister interface {
	ListSourceContexts(ctx context.Context, enabledOnly bool) ([]domain.SourceContext, error)
}

// SourceItemLister lists configured sources and recent items from each source.
type SourceItemLister interface {
	ListSources(ctx context.Context) ([]domain.Source, error)
	ListSourceItems(ctx context.Context, sourceID uuid.UUID, limit int) ([]domain.SourceItem, error)
}

// CampaignLister lists community/backend campaigns and vouchers.
type CampaignLister interface {
	ListVouchers(ctx context.Context, activeOnly bool) ([]domain.CommunityVoucher, error)
}

// Options configures a Service instance.
type Options struct {
	Contexts  ContextLister
	Items     SourceItemLister
	Campaigns CampaignLister
	Timezone  func() string
	Logger    *slog.Logger
}

// Service merges the deterministic DACH seasonal/gaming calendar with live
// Zenit-Hosting events (promotions, campaigns, broadcasts, game releases, and
// status notices).
type Service struct {
	contexts   ContextLister
	items      SourceItemLister
	campaigns  CampaignLister
	timezoneFn func() string
	logger     *slog.Logger
}

// New constructs an events Service.
func New(opts Options) *Service {
	tzFn := opts.Timezone
	if tzFn == nil {
		tzFn = func() string { return DefaultTimezone }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		contexts:   opts.Contexts,
		items:      opts.Items,
		campaigns:  opts.Campaigns,
		timezoneFn: tzFn,
		logger:     logger,
	}
}

func (s *Service) location() (*time.Location, string) {
	tz := DefaultTimezone
	if s != nil && s.timezoneFn != nil {
		if v := strings.TrimSpace(s.timezoneFn()); v != "" {
			tz = v
		}
	}
	loc := LoadLocation(tz)
	return loc, loc.String()
}

// Upcoming returns merged active and upcoming seasonal and Zenit-Hosting events
// within windowDays of now (clamped to 1..365).
func (s *Service) Upcoming(ctx context.Context, now time.Time, windowDays int) (UpcomingResponse, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if windowDays <= 0 {
		windowDays = defaultWindowDays
	} else if windowDays > maxWindowDays {
		windowDays = maxWindowDays
	}

	loc, tzName := s.location()
	localNow := now.In(loc)
	todayStart := startOfDay(localNow.Year(), localNow.Month(), localNow.Day(), loc)
	windowEnd := endOfDay(todayStart.AddDate(0, 0, windowDays))

	// Collect seasonal calendar entries across year boundaries.
	seasonal := make([]Event, 0, 54)
	for _, y := range []int{localNow.Year() - 1, localNow.Year(), localNow.Year() + 1} {
		for _, ev := range SeasonalEventsForYear(y, loc) {
			if ev.EndsAt.Before(todayStart) || ev.StartsAt.After(windowEnd) {
				continue
			}
			applyLifecycle(&ev, todayStart, localNow, loc)
			seasonal = append(seasonal, ev)
		}
	}

	// Collect live Zenit-Hosting events from context feeds, source items, and backend campaigns.
	liveEvents := s.collectZenitEvents(ctx, now.UTC(), todayStart, windowEnd, loc)

	merged := mergeEvents(seasonal, liveEvents, todayStart, localNow, loc)

	// Sort: active/today first, then by soonest start date, then highest priority, then title.
	sort.SliceStable(merged, func(i, j int) bool {
		ri, rj := statusRank(merged[i].Status), statusRank(merged[j].Status)
		if ri != rj {
			return ri < rj
		}
		if merged[i].DaysUntil != merged[j].DaysUntil {
			return merged[i].DaysUntil < merged[j].DaysUntil
		}
		if merged[i].Priority != merged[j].Priority {
			return merged[i].Priority > merged[j].Priority
		}
		return merged[i].Title < merged[j].Title
	})

	activeCount := 0
	for _, ev := range merged {
		if ev.Status == StatusToday || ev.Status == StatusActive {
			activeCount++
		}
	}

	return UpcomingResponse{
		GeneratedAt: now.UTC(),
		Timezone:    tzName,
		ActiveCount: activeCount,
		Events:      merged,
	}, nil
}

// ActiveNow returns events that are currently today, active, or within their
// editorial lead-time window (e.g. Silvester on Dec 30 with LeadDays=6).
func (s *Service) ActiveNow(ctx context.Context, now time.Time) []Event {
	resp, err := s.Upcoming(ctx, now, 30)
	if err != nil {
		return nil
	}
	var active []Event
	for _, ev := range resp.Events {
		if ev.Status == StatusToday || ev.Status == StatusActive || (ev.LeadDays > 0 && ev.DaysUntil <= ev.LeadDays) {
			active = append(active, ev)
		}
	}
	return active
}

// HasActiveEvent reports whether at least one live Zenit-Hosting event or
// lead-window seasonal event is currently relevant.
func (s *Service) HasActiveEvent(ctx context.Context, now time.Time) bool {
	return len(s.ActiveNow(ctx, now)) > 0
}

// FindByID locates a single event by exact ID (or slug for the soonest matching
// occurrence) across a full 365-day horizon.
func (s *Service) FindByID(ctx context.Context, now time.Time, id string) (*Event, bool) {
	needle := strings.TrimSpace(id)
	if needle == "" {
		return nil, false
	}
	resp, err := s.Upcoming(ctx, now, maxWindowDays)
	if err != nil {
		return nil, false
	}
	for i := range resp.Events {
		if strings.EqualFold(resp.Events[i].ID, needle) {
			ev := resp.Events[i]
			return &ev, true
		}
	}
	for i := range resp.Events {
		if strings.EqualFold(resp.Events[i].Slug, needle) {
			ev := resp.Events[i]
			return &ev, true
		}
	}
	return nil, false
}

// FormatPromptContext renders active events as a concise, grounded German
// context block for LLM prompts (never inventing discounts unless HasPromo=true).
func FormatPromptContext(evts []Event, now time.Time, tz string) string {
	loc := LoadLocation(tz)
	localNow := now.In(loc)
	var b strings.Builder
	fmt.Fprintf(&b, "Aktuelles Datum (%s): %d. %s %d (%s).\n",
		loc.String(), localNow.Day(), berlinMonths[localNow.Month()], localNow.Year(), germanWeekday(localNow.Weekday()))

	if len(evts) == 0 {
		return strings.TrimSpace(b.String())
	}

	b.WriteString("Aktuelle & bevorstehende Anlässe / Zenit-Hosting-Events:\n")
	limit := len(evts)
	if limit > 5 {
		limit = 5
	}
	for _, ev := range evts[:limit] {
		timing := fmt.Sprintf("in %d Tagen", ev.DaysUntil)
		switch ev.Status {
		case StatusToday:
			timing = "heute"
		case StatusActive:
			timing = "läuft gerade"
		default:
			if ev.DaysUntil == 1 {
				timing = "morgen"
			}
		}
		fmt.Fprintf(&b, "- %s (%s, %s, Quelle: %s): %s", ev.Title, ev.DateLabel, timing, ev.Source, ev.ContentAngle)
		if ev.HasPromo {
			if ev.DiscountLabel != "" {
				fmt.Fprintf(&b, " | Verifizierte Aktion: %s", ev.DiscountLabel)
			}
			if ev.PromoCode != "" {
				fmt.Fprintf(&b, " | Öffentlicher Code: %s", ev.PromoCode)
			}
			if ev.URL != "" {
				fmt.Fprintf(&b, " | Link: %s", ev.URL)
			}
		}
		b.WriteByte('\n')
	}
	return strings.TrimSpace(b.String())
}

func (s *Service) collectZenitEvents(ctx context.Context, nowUTC, todayStart, windowEnd time.Time, loc *time.Location) []Event {
	var out []Event

	if s.campaigns != nil {
		vouchers, err := s.campaigns.ListVouchers(ctx, true)
		if err != nil {
			s.logger.Warn("events: failed to load community campaigns", "err", err)
		} else {
			for _, v := range vouchers {
				if !v.Active {
					continue
				}
				starts := nowUTC
				if v.StartsAt != nil {
					starts = v.StartsAt.UTC()
				}
				ends := starts.AddDate(0, 0, 14)
				if v.EndsAt != nil {
					ends = v.EndsAt.UTC()
				}
				if ends.Before(todayStart) || starts.After(windowEnd) {
					continue
				}
				if v.Remaining() == 0 {
					continue
				}
				facts := append([]string(nil), v.KeyPoints...)
				if v.ProductFocus != "" {
					facts = append([]string{"Fokus: " + v.ProductFocus}, facts...)
				}
				if v.DiscountLabel != "" {
					facts = append([]string{v.DiscountLabel}, facts...)
				}
				angle := fmt.Sprintf("Bewirb die verifizierte Zenit-Hosting-Kampagne „%s“.", v.Title)
				if v.DiscountLabel != "" {
					angle += " Vorteil: " + v.DiscountLabel + "."
				}
				if v.ProductFocus != "" {
					angle += " Produktfokus: " + v.ProductFocus + "."
				}
				slug := sanitizeSlug(v.Slug)
				if slug == "" {
					slug = sanitizeSlug(v.Title)
				}
				ev := Event{
					ID:                 "campaign:" + slug,
					Slug:               slug,
					Title:              strings.TrimSpace(v.Title),
					Source:             SourceZenitHosting,
					Kind:               KindCampaign,
					Theme:              detectSeasonalTheme(v.Title+" "+v.Slug+" "+v.Description, ThemeZenitEvent),
					StartsAt:           starts,
					EndsAt:             ends,
					LeadDays:           14,
					Priority:           96,
					Badge:              "Zenit-Kampagne",
					DateLabel:          formatDateRangeLabel(starts, ends, loc),
					VisualAccent:       zenitDefaultColor,
					VoiceoverMood:      "dynamisch, klar und einladend",
					Summary:            firstNonEmpty(strings.TrimSpace(v.Description), strings.TrimSpace(v.DiscountLabel), strings.TrimSpace(v.Title)),
					ContentAngle:       angle,
					SuggestedTopicHint: fmt.Sprintf("Zenit-Hosting Aktion: %s", strings.TrimSpace(v.Title)),
					SuggestedHashtags:  []string{"ZenitHosting", "Aktion", "Gameserver"},
					HasPromo:           true,
					DiscountLabel:      strings.TrimSpace(v.DiscountLabel),
					URL:                strings.TrimSpace(v.RedeemURL),
					CampaignSlug:       strings.TrimSpace(v.Slug),
					Facts:              facts,
				}
				// Never leak SharedCode or CodePool into public event metadata.
				applyLifecycle(&ev, todayStart, nowUTC.In(loc), loc)
				out = append(out, ev)
			}
		}
	}

	if s.contexts != nil {
		contexts, err := s.contexts.ListSourceContexts(ctx, true)
		if err != nil {
			s.logger.Warn("events: failed to load source contexts", "err", err)
		} else {
			for _, sc := range contexts {
				for _, entry := range sc.Entries {
					if !entry.Active(nowUTC) {
						continue
					}
					ev, ok := eventFromContextEntry(entry, nowUTC, todayStart, loc)
					if !ok {
						continue
					}
					if ev.EndsAt.Before(todayStart) || ev.StartsAt.After(windowEnd) {
						continue
					}
					applyLifecycle(&ev, todayStart, nowUTC.In(loc), loc)
					out = append(out, ev)
				}
			}
		}
	}

	if s.items != nil {
		sources, err := s.items.ListSources(ctx)
		if err != nil {
			s.logger.Warn("events: failed to list sources", "err", err)
		} else {
			cutoff := nowUTC.Add(-recentItemMaxAge)
			for _, src := range sources {
				if !src.Enabled {
					continue
				}
				items, ierr := s.items.ListSourceItems(ctx, src.ID, itemListLimit)
				if ierr != nil {
					s.logger.Warn("events: failed to list source items", "source_id", src.ID, "err", ierr)
					continue
				}
				for _, item := range items {
					ev, ok := eventFromSourceItem(item, src.Type, cutoff, nowUTC, loc)
					if !ok {
						continue
					}
					if ev.EndsAt.Before(todayStart) || ev.StartsAt.After(windowEnd) {
						continue
					}
					applyLifecycle(&ev, todayStart, nowUTC.In(loc), loc)
					out = append(out, ev)
				}
			}
		}
	}

	return out
}

func eventFromContextEntry(entry domain.ContextEntry, nowUTC, todayStart time.Time, loc *time.Location) (Event, bool) {
	id := strings.ToLower(strings.TrimSpace(entry.ID))
	title := strings.TrimSpace(entry.Title)
	text := strings.TrimSpace(entry.Text)
	if id == "" || title == "" {
		return Event{}, false
	}

	lowerCombined := strings.ToLower(id + " " + title + " " + text)
	isPromo := id == "promo" || strings.HasPrefix(id, "auto-promo-") || strings.HasPrefix(id, "promo-") ||
		strings.Contains(strings.ToLower(title), "[promo]")
	isStatus := id == "auto-status-aktuell" || strings.Contains(strings.ToLower(title), "[status]")
	isExplicitEvent := strings.HasPrefix(id, "event-") || strings.HasPrefix(id, "auto-event-") ||
		strings.Contains(strings.ToLower(title), "[event]")
	seasonalMatch := matchSeasonalSlug(lowerCombined)

	if !isPromo && !isStatus && !isExplicitEvent && seasonalMatch == "" {
		return Event{}, false
	}

	ends := todayStart.AddDate(0, 0, 7)
	if entry.ValidUntil != nil {
		ends = entry.ValidUntil.UTC()
	}

	kind := KindBroadcast
	badge := "Zenit-Hosting"
	accent := zenitDefaultColor
	priority := 88
	promoCode := ""
	discountLabel := ""

	if isPromo {
		kind = KindPromotion
		badge = "Zenit-Aktion"
		priority = 94
		if m := publicPromoCodeRe.FindStringSubmatch(text); len(m) > 1 {
			promoCode = strings.ToUpper(strings.TrimSpace(m[1]))
		}
		if idx := strings.Index(title, ":"); idx > 0 && idx+1 < len(title) {
			discountLabel = strings.TrimSpace(title[idx+1:])
		}
	} else if isStatus {
		kind = KindStatus
		badge = "Status-Hinweis"
		accent = statusAccentColor
		priority = 80
	}

	slug := sanitizeSlug(id)
	ev := Event{
		ID:                 "context:" + slug,
		Slug:               slug,
		Title:              title,
		Source:             SourceZenitHosting,
		Kind:               kind,
		Theme:              detectSeasonalTheme(lowerCombined, ThemeZenitEvent),
		StartsAt:           nowUTC,
		EndsAt:             ends,
		LeadDays:           14,
		Priority:           priority,
		Badge:              badge,
		DateLabel:          formatDateRangeLabel(nowUTC, ends, loc),
		VisualAccent:       accent,
		VoiceoverMood:      "klar, direkt und informativ",
		Summary:            truncateRunes(text, 240),
		ContentAngle:       fmt.Sprintf("Aktueller Live-Fakt direkt von Zenit-Hosting (%s): %s", title, truncateRunes(text, 220)),
		SuggestedTopicHint: title,
		SuggestedHashtags:  buildEventHashtags(kind, seasonalMatch),
		HasPromo:           isPromo,
		PromoCode:          promoCode,
		DiscountLabel:      discountLabel,
		URL:                strings.TrimSpace(entry.URL),
		Facts:              splitNonEmptyLines(text, 4),
	}
	return ev, true
}

func eventFromSourceItem(item domain.SourceItem, sourceType string, cutoff, nowUTC time.Time, loc *time.Location) (Event, bool) {
	refTime := item.CreatedAt.UTC()
	if item.PublishedAt != nil && !item.PublishedAt.IsZero() {
		refTime = item.PublishedAt.UTC()
	}
	if refTime.Before(cutoff) {
		return Event{}, false
	}

	extID := strings.ToLower(strings.TrimSpace(item.ExternalID))
	tags := extractItemTags(item.Raw)
	lowerText := strings.ToLower(extID + " " + item.Title + " " + item.Summary + " " + strings.Join(tags, " "))

	isPromo := strings.HasPrefix(extID, "event-promo-") || hasAnyTag(tags, "aktion", "rabatt", "promo")
	isBroadcast := strings.HasPrefix(extID, "event-broadcast-") || hasAnyTag(tags, "ankuendigung", "ankündigung", "event")
	isGameRelease := strings.HasPrefix(extID, "event-game-") || hasAnyTag(tags, "release", "gameserver")
	seasonalMatch := matchSeasonalSlug(lowerText)

	if !isPromo && !isBroadcast && !isGameRelease && seasonalMatch == "" {
		return Event{}, false
	}

	kind := KindBroadcast
	badge := "Zenit-Event"
	accent := zenitDefaultColor
	priority := 82
	switch {
	case isPromo:
		kind = KindPromotion
		badge = "Zenit-Aktion"
		priority = 92
	case isGameRelease:
		kind = KindGameRelease
		badge = "Game-Release"
		accent = releaseColor
		priority = 86
	}

	slug := sanitizeSlug(firstNonEmpty(item.ExternalID, item.Title))
	ends := refTime.AddDate(0, 0, 7)
	if ends.Before(nowUTC) {
		ends = nowUTC.AddDate(0, 0, 1)
	}
	summary := truncateRunes(firstNonEmpty(strings.TrimSpace(item.Summary), strings.TrimSpace(item.Content), strings.TrimSpace(item.Title)), 240)
	promoCode := ""
	if isPromo {
		if m := publicPromoCodeRe.FindStringSubmatch(item.Content + " " + item.Summary); len(m) > 1 {
			promoCode = strings.ToUpper(strings.TrimSpace(m[1]))
		}
	}

	return Event{
		ID:                 "item:" + slug,
		Slug:               slug,
		Title:              strings.TrimSpace(item.Title),
		Source:             SourceZenitHosting,
		Kind:               kind,
		Theme:              detectSeasonalTheme(lowerText, ThemeZenitEvent),
		StartsAt:           refTime,
		EndsAt:             ends,
		LeadDays:           7,
		Priority:           priority,
		Badge:              badge,
		DateLabel:          formatDateRangeLabel(refTime, ends, loc),
		VisualAccent:       accent,
		VoiceoverMood:      "aktuell, energiegeladen und klar",
		Summary:            summary,
		ContentAngle:       fmt.Sprintf("Aktuelles Ereignis von Zenit-Hosting: %s. %s", strings.TrimSpace(item.Title), summary),
		SuggestedTopicHint: strings.TrimSpace(item.Title),
		SuggestedHashtags:  buildEventHashtags(kind, seasonalMatch),
		HasPromo:           isPromo,
		PromoCode:          promoCode,
		URL:                strings.TrimSpace(item.URL),
		Facts:              splitNonEmptyLines(summary, 3),
	}, true
}

func mergeEvents(seasonal, live []Event, todayStart, localNow time.Time, loc *time.Location) []Event {
	out := make([]Event, len(seasonal), len(seasonal)+len(live))
	copy(out, seasonal)

	seenStandalone := make(map[string]int, len(live))
	for _, lv := range live {
		matchIdx := findSeasonalMatchIndex(out, lv, loc)
		if matchIdx >= 0 {
			dst := &out[matchIdx]
			dst.Source = SourceMerged
			if lv.HasPromo {
				dst.HasPromo = true
				dst.Kind = KindPromotion
				dst.Priority = max(dst.Priority, lv.Priority+2)
				dst.Badge = "Saison + Aktion"
				if lv.PromoCode != "" && dst.PromoCode == "" {
					dst.PromoCode = lv.PromoCode
				}
				if lv.DiscountLabel != "" && dst.DiscountLabel == "" {
					dst.DiscountLabel = lv.DiscountLabel
				}
				if lv.CampaignSlug != "" && dst.CampaignSlug == "" {
					dst.CampaignSlug = lv.CampaignSlug
				}
				// Replace anti-promo guardrail with verified live action angle.
				dst.ContentAngle = fmt.Sprintf("Saisonales Zenit-Hosting-Special zu %s: %s", dst.Title, lv.Summary)
				if dst.DiscountLabel != "" {
					dst.ContentAngle += " Verifizierter Vorteil: " + dst.DiscountLabel + "."
				}
				if dst.PromoCode != "" {
					dst.ContentAngle += " Öffentlicher Code: " + dst.PromoCode + "."
				}
			} else {
				dst.Priority = max(dst.Priority, lv.Priority)
				dst.ContentAngle = strings.TrimSpace(dst.ContentAngle + " Live-Bezug von Zenit-Hosting: " + lv.Title + ".")
			}
			if lv.URL != "" && dst.URL == "" {
				dst.URL = lv.URL
			}
			dst.Facts = appendUniqueStrings(dst.Facts, lv.Facts...)
			if lv.StartsAt.Before(dst.StartsAt) {
				dst.StartsAt = lv.StartsAt
			}
			if lv.EndsAt.After(dst.EndsAt) {
				dst.EndsAt = lv.EndsAt
			}
			dst.DateLabel = formatDateRangeLabel(dst.StartsAt, dst.EndsAt, loc)
			applyLifecycle(dst, todayStart, localNow, loc)
			continue
		}

		// Deduplicate standalone live events with matching slug/title.
		key := strings.ToLower(strings.TrimSpace(lv.Slug))
		if existingIdx, ok := seenStandalone[key]; ok {
			if lv.Priority > out[existingIdx].Priority || (lv.HasPromo && !out[existingIdx].HasPromo) {
				out[existingIdx] = lv
			}
			continue
		}
		seenStandalone[key] = len(out)
		out = append(out, lv)
	}

	return out
}

func findSeasonalMatchIndex(seasonal []Event, lv Event, loc *time.Location) int {
	text := strings.ToLower(lv.Slug + " " + lv.Title + " " + lv.Summary + " " + lv.CampaignSlug)
	matchedSlug := matchSeasonalSlug(text)
	if matchedSlug == "" {
		return -1
	}

	bestIdx := -1
	bestDiff := 1 << 30
	lvLocal := lv.StartsAt.In(loc)
	for i := range seasonal {
		ev := seasonal[i]
		if matchedSlug == "advent" {
			if !strings.HasPrefix(ev.Slug, "advent-") {
				continue
			}
		} else if ev.Slug != matchedSlug {
			continue
		}
		// Match nearest occurrence within +/- 45 calendar days.
		diff := calendarDaysBetween(ev.StartsAt.In(loc), lvLocal)
		if diff < 0 {
			diff = -diff
		}
		if diff <= 45 && diff < bestDiff {
			bestDiff = diff
			bestIdx = i
		}
	}
	return bestIdx
}

func matchSeasonalSlug(lowerText string) string {
	switch {
	case strings.Contains(lowerText, "ostern") || strings.Contains(lowerText, "oster") || strings.Contains(lowerText, "easter"):
		return "ostern"
	case strings.Contains(lowerText, "weihnacht") || strings.Contains(lowerText, "xmas") || strings.Contains(lowerText, "christmas") || strings.Contains(lowerText, "heiligabend"):
		return "weihnachten"
	case strings.Contains(lowerText, "silvester") || strings.Contains(lowerText, "sylvester") || strings.Contains(lowerText, "jahreswechsel"):
		return "silvester"
	case strings.Contains(lowerText, "neujahr") || strings.Contains(lowerText, "new-year") || strings.Contains(lowerText, "newyear"):
		return "neujahr"
	case strings.Contains(lowerText, "halloween") || strings.Contains(lowerText, "spooky"):
		return "halloween"
	case strings.Contains(lowerText, "black-friday") || strings.Contains(lowerText, "black friday") || strings.Contains(lowerText, "cyber-monday") || strings.Contains(lowerText, "cyber monday") || strings.Contains(lowerText, "blackfriday") || strings.Contains(lowerText, "cybermonday"):
		return "black-friday"
	case strings.Contains(lowerText, "nikolaus"):
		return "nikolaus"
	case strings.Contains(lowerText, "advent-1") || strings.Contains(lowerText, "1. advent") || strings.Contains(lowerText, "1.advent") || strings.Contains(lowerText, "erster advent") || strings.Contains(lowerText, "ersten advent"):
		return "advent-1"
	case strings.Contains(lowerText, "advent-2") || strings.Contains(lowerText, "2. advent") || strings.Contains(lowerText, "2.advent") || strings.Contains(lowerText, "zweiter advent") || strings.Contains(lowerText, "zweiten advent"):
		return "advent-2"
	case strings.Contains(lowerText, "advent-3") || strings.Contains(lowerText, "3. advent") || strings.Contains(lowerText, "3.advent") || strings.Contains(lowerText, "dritter advent") || strings.Contains(lowerText, "dritten advent"):
		return "advent-3"
	case strings.Contains(lowerText, "advent-4") || strings.Contains(lowerText, "4. advent") || strings.Contains(lowerText, "4.advent") || strings.Contains(lowerText, "vierter advent") || strings.Contains(lowerText, "vierten advent"):
		return "advent-4"
	case strings.Contains(lowerText, "advent"):
		return "advent"
	case strings.Contains(lowerText, "pfingst"):
		return "pfingsten"
	case strings.Contains(lowerText, "gamescom"):
		return "gamescom"
	case strings.Contains(lowerText, "valentinstag") || strings.Contains(lowerText, "valentine"):
		return "valentinstag"
	case strings.Contains(lowerText, "himmelfahrt"):
		return "himmelfahrt"
	case strings.Contains(lowerText, "sommerstart") || strings.Contains(lowerText, "summer-sale") || strings.Contains(lowerText, "sommer-aktion"):
		return "sommerstart"
	default:
		return ""
	}
}

func detectSeasonalTheme(lowerText, fallback string) string {
	switch matchSeasonalSlug(lowerText) {
	case "ostern", "pfingsten":
		return ThemeEaster
	case "weihnachten", "nikolaus", "advent", "advent-1", "advent-2", "advent-3", "advent-4":
		return ThemeChristmas
	case "silvester", "neujahr":
		return ThemeNewYear
	case "halloween":
		return ThemeHalloween
	case "black-friday":
		return ThemeBlackFriday
	case "gamescom":
		return ThemeGaming
	case "sommerstart":
		return ThemeSummer
	case "valentinstag", "himmelfahrt":
		return ThemeHoliday
	default:
		return fallback
	}
}

func applyLifecycle(ev *Event, todayStart, _ time.Time, loc *time.Location) {
	sLocal := ev.StartsAt.In(loc)
	eLocal := ev.EndsAt.In(loc)
	sDay := startOfDay(sLocal.Year(), sLocal.Month(), sLocal.Day(), loc)
	eDay := startOfDay(eLocal.Year(), eLocal.Month(), eLocal.Day(), loc)
	if eDay.Before(sDay) {
		eDay = sDay
	}

	if !todayStart.Before(sDay) && !todayStart.After(eDay) {
		ev.DaysUntil = 0
		if sDay.Equal(eDay) {
			ev.Status = StatusToday
		} else {
			ev.Status = StatusActive
		}
		return
	}

	diff := calendarDaysBetween(todayStart, sDay)
	if diff <= 0 {
		ev.DaysUntil = 0
		ev.Status = StatusToday
		return
	}
	ev.DaysUntil = diff
	ev.Status = StatusUpcoming
}

func statusRank(s string) int {
	switch s {
	case StatusToday:
		return 0
	case StatusActive:
		return 1
	default:
		return 2
	}
}

func extractItemTags(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var payload struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	out := make([]string, 0, len(payload.Tags))
	for _, t := range payload.Tags {
		if c := strings.ToLower(strings.TrimSpace(t)); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func hasAnyTag(tags []string, candidates ...string) bool {
	for _, t := range tags {
		for _, c := range candidates {
			if t == c {
				return true
			}
		}
	}
	return false
}

func buildEventHashtags(kind, seasonalSlug string) []string {
	tags := []string{"ZenitHosting", "Gameserver"}
	switch kind {
	case KindPromotion:
		tags = append(tags, "Aktion")
	case KindGameRelease:
		tags = append(tags, "Release")
	case KindStatus:
		tags = append(tags, "Status")
	}
	switch seasonalSlug {
	case "ostern":
		tags = append(tags, "Ostern")
	case "weihnachten":
		tags = append(tags, "Weihnachten")
	case "silvester":
		tags = append(tags, "Silvester")
	case "halloween":
		tags = append(tags, "Halloween")
	case "black-friday":
		tags = append(tags, "BlackFriday")
	case "nikolaus":
		tags = append(tags, "Nikolaus")
	case "pfingsten":
		tags = append(tags, "Pfingsten")
	case "gamescom":
		tags = append(tags, "Gamescom")
	case "advent", "advent-1", "advent-2", "advent-3", "advent-4":
		tags = append(tags, "Advent")
	}
	return tags
}

func germanWeekday(wd time.Weekday) string {
	switch wd {
	case time.Monday:
		return "Montag"
	case time.Tuesday:
		return "Dienstag"
	case time.Wednesday:
		return "Mittwoch"
	case time.Thursday:
		return "Donnerstag"
	case time.Friday:
		return "Freitag"
	case time.Saturday:
		return "Samstag"
	default:
		return "Sonntag"
	}
}

func sanitizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	repl := strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "_", "-", " ", "-")
	s = repl.Replace(s)
	s = slugCleanRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || s == "" {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
}

func splitNonEmptyLines(s string, limit int) []string {
	if strings.TrimSpace(s) == "" || limit <= 0 {
		return nil
	}
	raw := strings.Split(s, "\n")
	out := make([]string, 0, min(len(raw), limit))
	for _, ln := range raw {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		out = append(out, truncateRunes(ln, 140))
		if len(out) >= limit {
			break
		}
	}
	return out
}

func appendUniqueStrings(dst []string, items ...string) []string {
	seen := make(map[string]bool, len(dst))
	for _, s := range dst {
		seen[strings.ToLower(strings.TrimSpace(s))] = true
	}
	for _, it := range items {
		t := strings.TrimSpace(it)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		dst = append(dst, t)
	}
	return dst
}
