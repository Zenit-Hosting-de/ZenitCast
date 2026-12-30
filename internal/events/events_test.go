package events

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

type fakeContexts struct {
	entries []domain.SourceContext
}

func (f fakeContexts) ListSourceContexts(_ context.Context, _ bool) ([]domain.SourceContext, error) {
	return f.entries, nil
}

type fakeItems struct {
	sources []domain.Source
	byID    map[uuid.UUID][]domain.SourceItem
}

func (f fakeItems) ListSources(_ context.Context) ([]domain.Source, error) {
	return f.sources, nil
}

func (f fakeItems) ListSourceItems(_ context.Context, id uuid.UUID, _ int) ([]domain.SourceItem, error) {
	return f.byID[id], nil
}

type fakeCampaigns struct {
	vouchers []domain.CommunityVoucher
}

func (f fakeCampaigns) ListVouchers(_ context.Context, _ bool) ([]domain.CommunityVoucher, error) {
	return f.vouchers, nil
}

func TestEasterSundayComputus(t *testing.T) {
	want := map[int]string{
		2025: "2025-04-20",
		2026: "2026-04-05",
		2027: "2027-03-28",
		2028: "2028-04-16",
	}
	for year, expected := range want {
		got := EasterSunday(year).Format("2006-01-02")
		if got != expected {
			t.Errorf("EasterSunday(%d) = %s, want %s", year, got, expected)
		}
	}
}

func TestSeasonalCalendarDec30Wraparound(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)
	now := time.Date(2026, time.December, 30, 18, 0, 0, 0, loc)
	svc := New(Options{})

	resp, err := svc.Upcoming(context.Background(), now, 10)
	if err != nil {
		t.Fatalf("Upcoming: %v", err)
	}

	var silvester, neujahr *Event
	for i := range resp.Events {
		ev := &resp.Events[i]
		switch ev.ID {
		case "seasonal:silvester-2026":
			silvester = ev
		case "seasonal:neujahr-2027":
			neujahr = ev
		}
	}
	if silvester == nil {
		t.Fatalf("expected Silvester 2026 in %+v", resp.Events)
	}
	if silvester.DaysUntil != 1 {
		t.Errorf("Silvester DaysUntil = %d, want 1", silvester.DaysUntil)
	}
	if silvester.HasPromo {
		t.Errorf("Silvester without live promo must have HasPromo=false")
	}
	if !strings.Contains(silvester.ContentAngle, "Erfinde keinen Rabatt") {
		t.Errorf("Silvester without promo missing anti-hallucination guardrail: %q", silvester.ContentAngle)
	}
	if neujahr == nil {
		t.Fatalf("expected Neujahr 2027 in wraparound window")
	}
	if neujahr.DaysUntil != 2 {
		t.Errorf("Neujahr 2027 DaysUntil = %d, want 2", neujahr.DaysUntil)
	}

	active := svc.ActiveNow(context.Background(), now)
	foundSilvester := false
	for _, ev := range active {
		if ev.Slug == "silvester" {
			foundSilvester = true
		}
	}
	if !foundSilvester {
		t.Errorf("expected Silvester in ActiveNow on Dec 30 (within LeadDays=6)")
	}
}

func TestBlackFridayAndAdventDates(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)
	evts := SeasonalEventsForYear(2026, loc)
	bySlug := map[string]Event{}
	for _, ev := range evts {
		bySlug[ev.Slug] = ev
	}
	bf, ok := bySlug["black-friday"]
	if !ok {
		t.Fatalf("missing black-friday")
	}
	if got := bf.StartsAt.In(loc).Format("2006-01-02"); got != "2026-11-27" {
		t.Errorf("Black Friday 2026 start = %s, want 2026-11-27", got)
	}
	if got := bf.EndsAt.In(loc).Format("2006-01-02"); got != "2026-11-30" {
		t.Errorf("Black Friday 2026 end = %s, want 2026-11-30", got)
	}
	adv4, ok := bySlug["advent-4"]
	if !ok {
		t.Fatalf("missing advent-4")
	}
	if got := adv4.EndsAt.In(loc).Format("2006-01-02"); got != "2026-12-20" {
		t.Errorf("4. Advent 2026 Sunday = %s, want 2026-12-20", got)
	}
}

func TestMergeZenitHostingPromoAndStandaloneEvents(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)
	now := time.Date(2026, time.April, 1, 10, 0, 0, 0, loc)
	validUntil := time.Date(2026, time.April, 7, 23, 59, 0, 0, loc).UTC()
	srcID := uuid.New()

	svc := New(Options{
		Contexts: fakeContexts{
			entries: []domain.SourceContext{{
				SourceID:   srcID,
				SourceName: "Zenit-Hosting",
				Entries: []domain.ContextEntry{{
					ID:         "auto-promo-oster-special",
					Title:      "Aktion: Oster-Special 2026",
					Text:       "20 % Rabatt auf alle Flex-Server. Öffentlicher Code: OSTERN26",
					URL:        "https://zenit-hosting.de/aktion/oster-special",
					ValidUntil: &validUntil,
				}},
			}},
		},
		Items: fakeItems{
			sources: []domain.Source{{ID: srcID, Type: "context", Name: "Zenit-Hosting", Enabled: true}},
			byID: map[uuid.UUID][]domain.SourceItem{
				srcID: {{
					ID:         uuid.New(),
					SourceID:   srcID,
					ExternalID: "event-game-satisfactory",
					Title:      "Satisfactory Server Hosting",
					Summary:    "Die neue Spieleseite für Satisfactory ist jetzt online.",
					URL:        "https://zenit-hosting.de/spiele/satisfactory",
					Raw:        json.RawMessage(`{"tags":["gameserver","release"]}`),
					CreatedAt:  now.Add(-2 * time.Hour).UTC(),
				}},
			},
		},
		Campaigns: fakeCampaigns{
			vouchers: []domain.CommunityVoucher{{
				ID:            uuid.New(),
				Slug:          "fruehlings-boost",
				Title:         "Frühlings-Boost",
				DiscountLabel: "15 % Rabatt",
				SharedCode:    "SECRET-MUST-NOT-LEAK",
				CodeMode:      domain.VoucherModeShared,
				Active:        true,
				StartsAt:      ptrTime(now.Add(-24 * time.Hour).UTC()),
				EndsAt:        ptrTime(now.Add(10 * 24 * time.Hour).UTC()),
				RedeemURL:     "https://zenit-hosting.de/aktion/fruehlings-boost",
			}},
		},
	})

	resp, err := svc.Upcoming(context.Background(), now, 30)
	if err != nil {
		t.Fatalf("Upcoming: %v", err)
	}

	var easter, gameRel, spring *Event
	for i := range resp.Events {
		ev := &resp.Events[i]
		switch {
		case ev.Slug == "ostern":
			easter = ev
		case ev.Kind == KindGameRelease:
			gameRel = ev
		case ev.CampaignSlug == "fruehlings-boost":
			spring = ev
		}
	}

	if easter == nil {
		t.Fatalf("expected merged Easter event")
	}
	if easter.Source != SourceMerged {
		t.Errorf("Easter source = %q, want %q", easter.Source, SourceMerged)
	}
	if !easter.HasPromo || easter.PromoCode != "OSTERN26" {
		t.Errorf("Easter promo mismatch: hasPromo=%v code=%q", easter.HasPromo, easter.PromoCode)
	}
	if strings.Contains(easter.ContentAngle, "Erfinde keinen Rabatt") {
		t.Errorf("merged promo event should replace no-promo guardrail: %q", easter.ContentAngle)
	}

	if gameRel == nil || gameRel.Source != SourceZenitHosting {
		t.Fatalf("expected standalone game release event, got %+v", gameRel)
	}
	if spring == nil {
		t.Fatalf("expected standalone spring campaign event")
	}
	if spring.PromoCode != "" {
		t.Errorf("community voucher SharedCode must never be exposed in Event.PromoCode, got %q", spring.PromoCode)
	}
	if !spring.HasPromo || spring.DiscountLabel != "15 % Rabatt" {
		t.Errorf("unexpected campaign event: %+v", spring)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func findEventByID(evts []Event, id string) *Event {
	for i := range evts {
		if evts[i].ID == id {
			return &evts[i]
		}
	}
	return nil
}

func findEventBySlug(evts []Event, slug string) *Event {
	for i := range evts {
		if evts[i].Slug == slug {
			return &evts[i]
		}
	}
	return nil
}

func TestLeapYear2028FebAndEaster(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)
	evts := SeasonalEventsForYear(2028, loc)
	bySlug := map[string]Event{}
	for _, ev := range evts {
		bySlug[ev.Slug] = ev
	}

	easter := bySlug["ostern"]
	if got := easter.StartsAt.In(loc).Format("2006-01-02"); got != "2028-04-14" {
		t.Errorf("Karfreitag 2028 = %s, want 2028-04-14", got)
	}
	if got := easter.EndsAt.In(loc).Format("2006-01-02"); got != "2028-04-17" {
		t.Errorf("Ostermontag 2028 = %s, want 2028-04-17", got)
	}
	if got := bySlug["himmelfahrt"].StartsAt.In(loc).Format("2006-01-02"); got != "2028-05-25" {
		t.Errorf("Himmelfahrt 2028 = %s, want 2028-05-25", got)
	}
	if got := bySlug["pfingsten"].StartsAt.In(loc).Format("2006-01-02"); got != "2028-06-04" {
		t.Errorf("Pfingstsonntag 2028 = %s, want 2028-06-04", got)
	}
	if got := bySlug["pfingsten"].EndsAt.In(loc).Format("2006-01-02"); got != "2028-06-05" {
		t.Errorf("Pfingstmontag 2028 = %s, want 2028-06-05", got)
	}

	svc := New(Options{})

	// Feb 28, 2028 -> Karfreitag Apr 14, 2028: includes Feb 29 (leap day) and crosses DST on Mar 26, 2028.
	// Exact calendar days: 1 (Feb 29) + 31 (Mar) + 14 (Apr) = 46 days.
	feb28 := time.Date(2028, time.February, 28, 12, 0, 0, 0, loc)
	resp28, err := svc.Upcoming(context.Background(), feb28, 50)
	if err != nil {
		t.Fatalf("Upcoming(2028-02-28): %v", err)
	}
	ev28 := findEventByID(resp28.Events, "seasonal:ostern-2028")
	if ev28 == nil {
		t.Fatalf("expected seasonal:ostern-2028 from 2028-02-28 with 50d window")
	}
	if ev28.DaysUntil != 46 {
		t.Errorf("2028-02-28 -> Ostern 2028 DaysUntil = %d, want 46", ev28.DaysUntil)
	}

	// Leap day itself: Feb 29, 2028 -> Apr 14, 2028 = 45 days.
	feb29 := time.Date(2028, time.February, 29, 9, 30, 0, 0, loc)
	resp29, err := svc.Upcoming(context.Background(), feb29, 50)
	if err != nil {
		t.Fatalf("Upcoming(2028-02-29): %v", err)
	}
	ev29 := findEventByID(resp29.Events, "seasonal:ostern-2028")
	if ev29 == nil {
		t.Fatalf("expected seasonal:ostern-2028 on leap day 2028-02-29")
	}
	if ev29.DaysUntil != 45 || ev29.Status != StatusUpcoming {
		t.Errorf("2028-02-29 -> Ostern 2028 = (days=%d, status=%s), want (45, upcoming)", ev29.DaysUntil, ev29.Status)
	}
}

func TestDec31ToJan1TransitionInBerlin(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)
	svc := New(Options{})

	// 2026-12-31 23:30 CET (= 22:30 UTC): Silvester is today, Neujahr 2027 is in 1 day.
	lateDec31 := time.Date(2026, time.December, 31, 23, 30, 0, 0, loc)
	respBefore, err := svc.Upcoming(context.Background(), lateDec31, 5)
	if err != nil {
		t.Fatalf("Upcoming(Dec 31 23:30 CET): %v", err)
	}
	silv := findEventByID(respBefore.Events, "seasonal:silvester-2026")
	if silv == nil || silv.Status != StatusToday || silv.DaysUntil != 0 {
		t.Fatalf("Dec 31 23:30 CET Silvester = %+v, want today/0", silv)
	}
	neuj := findEventByID(respBefore.Events, "seasonal:neujahr-2027")
	if neuj == nil || neuj.Status != StatusUpcoming || neuj.DaysUntil != 1 {
		t.Fatalf("Dec 31 23:30 CET Neujahr 2027 = %+v, want upcoming/1", neuj)
	}

	// Sub-second right before midnight: 2026-12-31 23:59:59.500 CET -> Silvester still today.
	nearMidnight := time.Date(2026, time.December, 31, 23, 59, 59, 500_000_000, loc)
	respMidnight, err := svc.Upcoming(context.Background(), nearMidnight, 5)
	if err != nil {
		t.Fatalf("Upcoming(Dec 31 23:59:59.5 CET): %v", err)
	}
	if silvMid := findEventByID(respMidnight.Events, "seasonal:silvester-2026"); silvMid == nil || silvMid.Status != StatusToday || silvMid.DaysUntil != 0 {
		t.Fatalf("Dec 31 23:59:59.5 CET Silvester = %+v, want today/0", silvMid)
	}

	// 2026-12-31 23:30 UTC == 2027-01-01 00:30 CET: UTC is still Dec 31, Berlin is already Jan 1!
	earlyJan1UTC := time.Date(2026, time.December, 31, 23, 30, 0, 0, time.UTC)
	respAfter, err := svc.Upcoming(context.Background(), earlyJan1UTC, 5)
	if err != nil {
		t.Fatalf("Upcoming(Jan 1 00:30 CET): %v", err)
	}
	if oldSilv := findEventByID(respAfter.Events, "seasonal:silvester-2026"); oldSilv != nil {
		t.Fatalf("expected Silvester 2026 expired on Jan 1 00:30 CET, got %+v", oldSilv)
	}
	neujNow := findEventByID(respAfter.Events, "seasonal:neujahr-2027")
	if neujNow == nil || neujNow.Status != StatusToday || neujNow.DaysUntil != 0 {
		t.Fatalf("Jan 1 00:30 CET Neujahr 2027 = %+v, want today/0", neujNow)
	}
}

func TestEuropeBerlinDSTBoundaries(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)

	// Spring-forward in Europe/Berlin: Sunday 2026-03-29 (02:00 CET -> 03:00 CEST, 23h day).
	// A campaign starting on 2026-03-30 is exactly 1 calendar day after 2026-03-29 (only 23h apart).
	mar30Start := time.Date(2026, time.March, 30, 0, 0, 0, 0, loc).UTC()
	mar30End := time.Date(2026, time.March, 30, 23, 59, 59, 0, loc).UTC()
	springSvc := New(Options{
		Campaigns: fakeCampaigns{
			vouchers: []domain.CommunityVoucher{{
				ID:            uuid.New(),
				Slug:          "post-dst-launch",
				Title:         "Post-DST Launch",
				DiscountLabel: "10 % Rabatt",
				Active:        true,
				StartsAt:      &mar30Start,
				EndsAt:        &mar30End,
			}},
		},
	})

	// Before spring-forward: 2026-03-28 12:00 CET -> Karfreitag 2026-04-03 = 6 days.
	respMar28, err := springSvc.Upcoming(context.Background(), time.Date(2026, time.March, 28, 12, 0, 0, 0, loc), 14)
	if err != nil {
		t.Fatalf("Upcoming(Mar 28): %v", err)
	}
	if ev := findEventByID(respMar28.Events, "seasonal:ostern-2026"); ev == nil || ev.DaysUntil != 6 {
		t.Fatalf("Mar 28 -> Ostern 2026 = %+v, want DaysUntil=6", ev)
	}

	// On spring-forward day both before (01:30 CET) and after (03:30 CEST) the jump:
	// - post-dst-launch (Mar 30) MUST have DaysUntil=1 and Status=upcoming (NOT 0/today!).
	// - Ostern (Apr 3) MUST have DaysUntil=5 (NOT 4!).
	for _, ts := range []time.Time{
		time.Date(2026, time.March, 29, 1, 30, 0, 0, loc),
		time.Date(2026, time.March, 29, 3, 30, 0, 0, loc),
	} {
		resp, err := springSvc.Upcoming(context.Background(), ts, 14)
		if err != nil {
			t.Fatalf("Upcoming(%v): %v", ts, err)
		}
		if ev := findEventBySlug(resp.Events, "post-dst-launch"); ev == nil || ev.DaysUntil != 1 || ev.Status != StatusUpcoming {
			t.Errorf("at %v post-dst-launch = %+v, want DaysUntil=1 status=upcoming", ts, ev)
		}
		if ev := findEventByID(resp.Events, "seasonal:ostern-2026"); ev == nil || ev.DaysUntil != 5 || ev.Status != StatusUpcoming {
			t.Errorf("at %v Ostern 2026 = %+v, want DaysUntil=5 status=upcoming", ts, ev)
		}
	}

	// Fall-back in Europe/Berlin: Sunday 2026-10-25 (03:00 CEST -> 02:00 CET, 25h day).
	oct26Start := time.Date(2026, time.October, 26, 0, 0, 0, 0, loc).UTC()
	oct26End := time.Date(2026, time.October, 26, 23, 59, 59, 0, loc).UTC()
	fallSvc := New(Options{
		Campaigns: fakeCampaigns{
			vouchers: []domain.CommunityVoucher{{
				ID:            uuid.New(),
				Slug:          "autumn-update",
				Title:         "Autumn Update",
				DiscountLabel: "10 % Rabatt",
				Active:        true,
				StartsAt:      &oct26Start,
				EndsAt:        &oct26End,
			}},
		},
	})

	// 2026-10-25 00:30 UTC == 02:30 CEST (pre-fallback), 02:30 UTC == 03:30 CET (post-fallback).
	for _, ts := range []time.Time{
		time.Date(2026, time.October, 25, 0, 30, 0, 0, time.UTC),
		time.Date(2026, time.October, 25, 2, 30, 0, 0, time.UTC),
	} {
		resp, err := fallSvc.Upcoming(context.Background(), ts, 14)
		if err != nil {
			t.Fatalf("Upcoming(%v): %v", ts, err)
		}
		if ev := findEventBySlug(resp.Events, "autumn-update"); ev == nil || ev.DaysUntil != 1 || ev.Status != StatusUpcoming {
			t.Errorf("at %v autumn-update = %+v, want DaysUntil=1 status=upcoming", ts, ev)
		}
		if ev := findEventByID(resp.Events, "seasonal:halloween-2026"); ev == nil || ev.DaysUntil != 6 || ev.Status != StatusUpcoming {
			t.Errorf("at %v Halloween 2026 = %+v, want DaysUntil=6 status=upcoming", ts, ev)
		}
	}
}

func TestMergeZenitHostingSeasonalMatrix(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)
	srcID := uuid.New()

	type mergeCase struct {
		name          string
		now           time.Time
		windowDays    int
		wantSlug      string
		wantHasPromo  bool
		wantPromoCode string
		wantDiscount  string
		wantTheme     string
		wantInAngle   string
		contexts      []domain.ContextEntry
		items         []domain.SourceItem
		vouchers      []domain.CommunityVoucher
	}

	valid := func(y int, m time.Month, d int) *time.Time {
		tm := time.Date(y, m, d, 23, 59, 0, 0, loc).UTC()
		return &tm
	}

	cases := []mergeCase{
		{
			name:          "ostern_promo_merge",
			now:           time.Date(2026, time.March, 30, 10, 0, 0, 0, loc),
			windowDays:    20,
			wantSlug:      "ostern",
			wantHasPromo:  true,
			wantPromoCode: "OSTERN26",
			wantDiscount:  "Oster-Special 2026",
			wantTheme:     ThemeEaster,
			contexts: []domain.ContextEntry{{
				ID:         "auto-promo-ostern-2026",
				Title:      "Aktion: Oster-Special 2026",
				Text:       "20 % Rabatt auf Minecraft-Server. Öffentlicher Code: OSTERN26",
				ValidUntil: valid(2026, time.April, 8),
			}},
		},
		{
			name:         "weihnachten_campaign_merge",
			now:          time.Date(2026, time.December, 18, 10, 0, 0, 0, loc),
			windowDays:   20,
			wantSlug:     "weihnachten",
			wantHasPromo: true,
			wantDiscount: "25 % Weihnachtsrabatt",
			wantTheme:    ThemeChristmas,
			vouchers: []domain.CommunityVoucher{{
				ID:            uuid.New(),
				Slug:          "weihnachts-special-2026",
				Title:         "Weihnachts-Special 2026",
				Description:   "Festlicher Rabatt auf alle Gameserver.",
				DiscountLabel: "25 % Weihnachtsrabatt",
				Active:        true,
				StartsAt:      ptrTime(time.Date(2026, time.December, 18, 0, 0, 0, 0, loc).UTC()),
				EndsAt:        valid(2026, time.December, 27),
			}},
		},
		{
			name:         "silvester_broadcast_merge",
			now:          time.Date(2026, time.December, 28, 10, 0, 0, 0, loc),
			windowDays:   10,
			wantSlug:     "silvester",
			wantHasPromo: false,
			wantTheme:    ThemeNewYear,
			wantInAngle:  "Silvester Community-Countdown",
			items: []domain.SourceItem{{
				ID:         uuid.New(),
				SourceID:   srcID,
				ExternalID: "event-broadcast-silvester-2026",
				Title:      "Silvester Community-Countdown",
				Summary:    "Gemeinsamer Jahreswechsel-Stream auf unserem Server.",
				Raw:        json.RawMessage(`{"tags":["ankuendigung","event"]}`),
				CreatedAt:  time.Date(2026, time.December, 28, 8, 0, 0, 0, loc).UTC(),
			}},
		},
		{
			name:          "sylvester_spelling_promo_merge",
			now:           time.Date(2026, time.December, 29, 10, 0, 0, 0, loc),
			windowDays:    10,
			wantSlug:      "silvester",
			wantHasPromo:  true,
			wantPromoCode: "SYLVESTER26",
			wantTheme:     ThemeNewYear,
			contexts: []domain.ContextEntry{{
				ID:         "promo-sylvester-2026",
				Title:      "Aktion: Sylvester-Special",
				Text:       "Starte stabil ins neue Jahr. Öffentlicher Code: SYLVESTER26",
				ValidUntil: valid(2027, time.January, 2),
			}},
		},
		{
			name:         "halloween_game_release_merge",
			now:          time.Date(2026, time.October, 27, 10, 0, 0, 0, loc),
			windowDays:   10,
			wantSlug:     "halloween",
			wantHasPromo: false,
			wantTheme:    ThemeHalloween,
			wantInAngle:  "Halloween Horror-Modpack Release",
			items: []domain.SourceItem{{
				ID:         uuid.New(),
				SourceID:   srcID,
				ExternalID: "event-game-halloween-horror",
				Title:      "Halloween Horror-Modpack Release",
				Summary:    "Neues Survival-Horror-Modpack ab sofort mit 1-Klick-Installer.",
				Raw:        json.RawMessage(`{"tags":["gameserver","release"]}`),
				CreatedAt:  time.Date(2026, time.October, 26, 15, 0, 0, 0, loc).UTC(),
			}},
		},
		{
			name:          "black_friday_promo_merge",
			now:           time.Date(2026, time.November, 24, 10, 0, 0, 0, loc),
			windowDays:    14,
			wantSlug:      "black-friday",
			wantHasPromo:  true,
			wantPromoCode: "BF2026",
			wantTheme:     ThemeBlackFriday,
			contexts: []domain.ContextEntry{{
				ID:         "auto-promo-black-friday",
				Title:      "Aktion: Black Friday Deals",
				Text:       "30 % Rabatt auf Ryzen-Server. Öffentlicher Code: BF2026",
				ValidUntil: valid(2026, time.December, 1),
			}},
		},
		{
			name:         "cyber_monday_campaign_merge",
			now:          time.Date(2026, time.November, 28, 10, 0, 0, 0, loc),
			windowDays:   10,
			wantSlug:     "black-friday",
			wantHasPromo: true,
			wantDiscount: "Cyber Monday Bonus",
			wantTheme:    ThemeBlackFriday,
			vouchers: []domain.CommunityVoucher{{
				ID:            uuid.New(),
				Slug:          "cyber-monday-2026",
				Title:         "Cyber Monday Verlängerung",
				DiscountLabel: "Cyber Monday Bonus",
				Active:        true,
				StartsAt:      ptrTime(time.Date(2026, time.November, 28, 0, 0, 0, 0, loc).UTC()),
				EndsAt:        valid(2026, time.December, 1),
			}},
		},
		{
			name:         "gamescom_game_release_merge",
			now:          time.Date(2026, time.August, 18, 10, 0, 0, 0, loc),
			windowDays:   14,
			wantSlug:     "gamescom",
			wantHasPromo: false,
			wantTheme:    ThemeGaming,
			wantInAngle:  "Gamescom Survival-Showcase",
			items: []domain.SourceItem{{
				ID:         uuid.New(),
				SourceID:   srcID,
				ExternalID: "event-game-gamescom-showcase",
				Title:      "Gamescom Survival-Showcase",
				Summary:    "Neue Spiele-Templates pünktlich zur Gamescom.",
				Raw:        json.RawMessage(`{"tags":["gameserver","release"]}`),
				CreatedAt:  time.Date(2026, time.August, 18, 8, 0, 0, 0, loc).UTC(),
			}},
		},
		{
			name:          "pfingsten_promo_merge",
			now:           time.Date(2026, time.May, 20, 10, 0, 0, 0, loc),
			windowDays:    14,
			wantSlug:      "pfingsten",
			wantHasPromo:  true,
			wantPromoCode: "PFINGSTEN26",
			wantTheme:     ThemeEaster,
			contexts: []domain.ContextEntry{{
				ID:         "promo-pfingsten",
				Title:      "Aktion: Pfingst-Boost",
				Text:       "Mehr RAM fürs lange Wochenende. Öffentlicher Code: PFINGSTEN26",
				ValidUntil: valid(2026, time.May, 26),
			}},
		},
		{
			name:         "nikolaus_campaign_merge_precedes_advent",
			now:          time.Date(2026, time.December, 3, 10, 0, 0, 0, loc),
			windowDays:   10,
			wantSlug:     "nikolaus",
			wantHasPromo: true,
			wantDiscount: "Nikolaus-Stiefel Bonus",
			wantTheme:    ThemeChristmas,
			vouchers: []domain.CommunityVoucher{{
				ID:            uuid.New(),
				Slug:          "nikolaus-2026",
				Title:         "Nikolaus-Überraschung in der Adventszeit",
				DiscountLabel: "Nikolaus-Stiefel Bonus",
				Active:        true,
				StartsAt:      ptrTime(time.Date(2026, time.December, 3, 0, 0, 0, 0, loc).UTC()),
				EndsAt:        valid(2026, time.December, 7),
			}},
		},
		{
			name:          "advent_specific_2_promo_merge",
			now:           time.Date(2026, time.December, 3, 10, 0, 0, 0, loc),
			windowDays:    14,
			wantSlug:      "advent-2",
			wantHasPromo:  true,
			wantPromoCode: "ADVENT2",
			wantTheme:     ThemeChristmas,
			contexts: []domain.ContextEntry{{
				ID:         "promo-2-advent",
				Title:      "Aktion: 2. Advent Special",
				Text:       "Gemütliche Winter-Server. Öffentlicher Code: ADVENT2",
				ValidUntil: valid(2026, time.December, 7),
			}},
		},
		{
			name:         "advent_generic_broadcast_merges_nearest_advent",
			now:          time.Date(2026, time.December, 10, 10, 0, 0, 0, loc),
			windowDays:   14,
			wantSlug:     "advent-3",
			wantHasPromo: false,
			wantTheme:    ThemeChristmas,
			wantInAngle:  "Zenit Advents-Community-Abend",
			items: []domain.SourceItem{{
				ID:         uuid.New(),
				SourceID:   srcID,
				ExternalID: "event-broadcast-advent",
				Title:      "Zenit Advents-Community-Abend",
				Summary:    "Gemeinsames Bau-Event im Advent.",
				Raw:        json.RawMessage(`{"tags":["ankuendigung","event"]}`),
				CreatedAt:  time.Date(2026, time.December, 10, 8, 0, 0, 0, loc).UTC(),
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var opts Options
			if len(tc.contexts) > 0 {
				opts.Contexts = fakeContexts{entries: []domain.SourceContext{{
					SourceID:   srcID,
					SourceName: "Zenit-Hosting",
					Entries:    tc.contexts,
				}}}
			}
			if len(tc.items) > 0 {
				opts.Items = fakeItems{
					sources: []domain.Source{{ID: srcID, Type: "context", Name: "Zenit-Hosting", Enabled: true}},
					byID:    map[uuid.UUID][]domain.SourceItem{srcID: tc.items},
				}
			}
			if len(tc.vouchers) > 0 {
				opts.Campaigns = fakeCampaigns{vouchers: tc.vouchers}
			}

			svc := New(opts)
			resp, err := svc.Upcoming(context.Background(), tc.now, tc.windowDays)
			if err != nil {
				t.Fatalf("Upcoming: %v", err)
			}

			ev := findEventBySlug(resp.Events, tc.wantSlug)
			if ev == nil {
				t.Fatalf("expected merged event with slug %q in %+v", tc.wantSlug, resp.Events)
			}
			if ev.Source != SourceMerged {
				t.Errorf("slug %q Source = %q, want %q", tc.wantSlug, ev.Source, SourceMerged)
			}
			if ev.HasPromo != tc.wantHasPromo {
				t.Errorf("slug %q HasPromo = %v, want %v", tc.wantSlug, ev.HasPromo, tc.wantHasPromo)
			}
			if tc.wantPromoCode != "" && ev.PromoCode != tc.wantPromoCode {
				t.Errorf("slug %q PromoCode = %q, want %q", tc.wantSlug, ev.PromoCode, tc.wantPromoCode)
			}
			if tc.wantDiscount != "" && ev.DiscountLabel != tc.wantDiscount {
				t.Errorf("slug %q DiscountLabel = %q, want %q", tc.wantSlug, ev.DiscountLabel, tc.wantDiscount)
			}
			if tc.wantTheme != "" && ev.Theme != tc.wantTheme {
				t.Errorf("slug %q Theme = %q, want %q", tc.wantSlug, ev.Theme, tc.wantTheme)
			}
			if tc.wantHasPromo {
				if strings.Contains(ev.ContentAngle, "Erfinde keinen Rabatt") {
					t.Errorf("merged promo event must replace anti-promo guardrail: %q", ev.ContentAngle)
				}
			} else {
				if !strings.Contains(ev.ContentAngle, "Erfinde keinen Rabatt") {
					t.Errorf("non-promo merged event must preserve anti-promo guardrail: %q", ev.ContentAngle)
				}
			}
			if tc.wantInAngle != "" && !strings.Contains(ev.ContentAngle, tc.wantInAngle) {
				t.Errorf("ContentAngle %q missing %q", ev.ContentAngle, tc.wantInAngle)
			}
		})
	}
}

func TestZeroSharedCodeOrCodePoolLeaks(t *testing.T) {
	loc := LoadLocation(DefaultTimezone)
	now := time.Date(2026, time.December, 20, 10, 0, 0, 0, loc)
	start := now.Add(-24 * time.Hour).UTC()
	end := now.Add(10 * 24 * time.Hour).UTC()

	secrets := []string{
		"TOPSECRET-SHARED-STANDALONE-999",
		"TOPSECRET-SHARED-MERGED-XMAS-888",
		"POOL-SECRET-ALPHA-111",
		"POOL-SECRET-BETA-222",
		"POOL-SECRET-MERGED-333",
		"POOL-SECRET-MERGED-444",
	}

	svc := New(Options{
		Campaigns: fakeCampaigns{
			vouchers: []domain.CommunityVoucher{
				{
					ID:            uuid.New(),
					Slug:          "standalone-shared-promo",
					Title:         "Winter-Booster",
					Description:   "Exklusive Community-Aktion.",
					DiscountLabel: "15 % Rabatt",
					CodeMode:      domain.VoucherModeShared,
					SharedCode:    secrets[0],
					Active:        true,
					StartsAt:      &start,
					EndsAt:        &end,
					RedeemURL:     "https://zenit-hosting.de/aktion/winter-booster",
				},
				{
					ID:            uuid.New(),
					Slug:          "weihnachten-shared-promo",
					Title:         "Weihnachts-Shared-Kampagne",
					Description:   "Weihnachtsaktion für die Community.",
					DiscountLabel: "20 % Weihnachtsrabatt",
					CodeMode:      domain.VoucherModeShared,
					SharedCode:    secrets[1],
					Active:        true,
					StartsAt:      &start,
					EndsAt:        &end,
				},
				{
					ID:            uuid.New(),
					Slug:          "standalone-pool-promo",
					Title:         "VIP-Server-Pool",
					Description:   "Einmal-Codes über Discord.",
					DiscountLabel: "10 EUR Guthaben",
					CodeMode:      domain.VoucherModeUniquePool,
					CodePool:      []string{secrets[2], secrets[3]},
					Active:        true,
					StartsAt:      &start,
					EndsAt:        &end,
				},
				{
					ID:            uuid.New(),
					Slug:          "silvester-pool-promo",
					Title:         "Silvester-Code-Pool",
					Description:   "Jahreswechsel-Codes für aktive Mitglieder.",
					DiscountLabel: "5 EUR Silvester-Bonus",
					CodeMode:      domain.VoucherModeUniquePool,
					CodePool:      []string{secrets[4], secrets[5]},
					Active:        true,
					StartsAt:      &start,
					EndsAt:        &end,
				},
			},
		},
	})

	resp, err := svc.Upcoming(context.Background(), now, 30)
	if err != nil {
		t.Fatalf("Upcoming: %v", err)
	}

	// Verify all 4 campaigns actually appeared (2 standalone + 2 merged into weihnachten & silvester).
	for _, slug := range []string{"standalone-shared-promo", "standalone-pool-promo", "weihnachten", "silvester"} {
		ev := findEventBySlug(resp.Events, slug)
		if ev == nil {
			t.Fatalf("expected event %q in response", slug)
		}
		if !ev.HasPromo {
			t.Errorf("event %q expected HasPromo=true", slug)
		}
		if ev.PromoCode != "" {
			t.Errorf("event %q must NEVER expose voucher secret in PromoCode, got %q", slug, ev.PromoCode)
		}
	}

	// Full JSON serialization + LLM prompt context must contain ZERO secrets.
	rawJSON, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	promptCtx := FormatPromptContext(resp.Events, now, DefaultTimezone)

	for _, secret := range secrets {
		if strings.Contains(string(rawJSON), secret) {
			t.Errorf("UpcomingResponse JSON leaked secret %q", secret)
		}
		if strings.Contains(promptCtx, secret) {
			t.Errorf("FormatPromptContext leaked secret %q", secret)
		}
	}
}
