package events

import (
	"fmt"
	"time"
	_ "time/tzdata" // ensure Europe/Berlin loads in minimal containers
)

var berlinMonths = [...]string{
	"", "Jan.", "Feb.", "März", "Apr.", "Mai", "Juni",
	"Juli", "Aug.", "Sep.", "Okt.", "Nov.", "Dez.",
}

// LoadLocation returns the IANA timezone location or falls back to Europe/Berlin
// and finally UTC.
func LoadLocation(tz string) *time.Location {
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation(DefaultTimezone); err == nil {
		return loc
	}
	return time.UTC
}

// EasterSunday returns the date (00:00 local) of Western (Gregorian) Easter
// Sunday for year using the Meeus-Jones-Butcher Computus algorithm.
func EasterSunday(year int) time.Time {
	loc := LoadLocation(DefaultTimezone)
	a := year % 19
	b := year / 100
	c := year % 100
	d := b / 4
	e := b % 4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i := c / 4
	k := c % 4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := ((h + l - 7*m + 114) % 31) + 1
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, loc)
}

func startOfDay(y int, m time.Month, d int, loc *time.Location) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

func endOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, t.Location())
}

// calendarDaysBetween returns the exact signed number of calendar days from
// from's date to to's date, immune to DST 23h/25h transitions.
func calendarDaysBetween(from, to time.Time) int {
	a := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	return int(b.Sub(a) / (24 * time.Hour))
}

// nthWeekdayOfMonth returns the n-th (1-based) occurrence of wd in month/year.
func nthWeekdayOfMonth(year int, month time.Month, wd time.Weekday, n int, loc *time.Location) time.Time {
	first := startOfDay(year, month, 1, loc)
	offset := (int(wd) - int(first.Weekday()) + 7) % 7
	day := 1 + offset + (n-1)*7
	return startOfDay(year, month, day, loc)
}

func formatDateRangeLabel(startsAt, endsAt time.Time, loc *time.Location) string {
	s := startsAt.In(loc)
	e := endsAt.In(loc)
	if s.Year() == e.Year() && s.Month() == e.Month() && s.Day() == e.Day() {
		return fmt.Sprintf("%d. %s %d", s.Day(), berlinMonths[s.Month()], s.Year())
	}
	if s.Year() == e.Year() && s.Month() == e.Month() {
		return fmt.Sprintf("%d.–%d. %s %d", s.Day(), e.Day(), berlinMonths[s.Month()], s.Year())
	}
	if s.Year() == e.Year() {
		return fmt.Sprintf("%d. %s – %d. %s %d", s.Day(), berlinMonths[s.Month()], e.Day(), berlinMonths[e.Month()], s.Year())
	}
	return fmt.Sprintf("%d. %s %d – %d. %s %d", s.Day(), berlinMonths[s.Month()], s.Year(), e.Day(), berlinMonths[e.Month()], e.Year())
}

// noPromoGuardrail is appended to seasonal angles that have no verified live
// Zenit-Hosting promotion attached.
const noPromoGuardrail = " Wichtig: Erfinde keinen Rabatt, Code oder Bonus, solange keine aktive Zenit-Hosting-Aktion vorliegt."

// SeasonalEventsForYear builds the deterministic DACH seasonal and gaming
// calendar for one calendar year in loc.
func SeasonalEventsForYear(year int, loc *time.Location) []Event {
	if loc == nil {
		loc = LoadLocation(DefaultTimezone)
	}
	easter := EasterSunday(year)
	easterDate := startOfDay(easter.Year(), easter.Month(), easter.Day(), loc)

	// Black Friday: Friday after the 4th Thursday of November through Cyber Monday.
	thanksgiving := nthWeekdayOfMonth(year, time.November, time.Thursday, 4, loc)
	blackFriday := thanksgiving.AddDate(0, 0, 1)
	cyberMonday := blackFriday.AddDate(0, 0, 3)

	// Gamescom-Woche: 3rd Wednesday through Sunday of August.
	gamescomStart := nthWeekdayOfMonth(year, time.August, time.Wednesday, 3, loc)
	gamescomEnd := gamescomStart.AddDate(0, 0, 4)

	// 1.–4. Advent: the 4 Sundays before December 25.
	dec25 := startOfDay(year, time.December, 25, loc)
	daysSinceSun := int(dec25.Weekday())
	if daysSinceSun == 0 {
		daysSinceSun = 7
	}
	advent4 := dec25.AddDate(0, 0, -daysSinceSun)

	build := func(slug, title, theme, accent, mood, badge, summary, angle, topicHint string, tags []string, starts, ends time.Time, leadDays, priority int) Event {
		starts = startOfDay(starts.Year(), starts.Month(), starts.Day(), loc)
		ends = endOfDay(ends.In(loc))
		return Event{
			ID:                 fmt.Sprintf("seasonal:%s-%d", slug, year),
			Slug:               slug,
			Title:              title,
			Source:             SourceSeasonal,
			Kind:               KindHoliday,
			Theme:              theme,
			StartsAt:           starts.UTC(),
			EndsAt:             ends.UTC(),
			LeadDays:           leadDays,
			Priority:           priority,
			Badge:              badge,
			DateLabel:          formatDateRangeLabel(starts, ends, loc),
			VisualAccent:       accent,
			VoiceoverMood:      mood,
			Summary:            summary,
			ContentAngle:       angle + noPromoGuardrail,
			SuggestedTopicHint: topicHint,
			SuggestedHashtags:  tags,
			HasPromo:           false,
		}
	}

	evts := []Event{
		build(
			"neujahr", "Neujahr", ThemeNewYear, "#f5b82e", "optimistisch und frisch", "Neujahr",
			"Start ins neue Gaming-Jahr – frische Welten, neue Modpacks und stabile Server-Projekte.",
			"Neujahrsgruß an die Community mit Fokus auf frische Minecraft-/Gameserver-Projekte, Backups und einen sauberen Start ins neue Jahr.",
			fmt.Sprintf("Frohes neues Jahr %d – frischer Server-Start mit der Community", year),
			[]string{"Neujahr", "ZenitHosting", "Gameserver", "Gaming"},
			startOfDay(year, time.January, 1, loc), startOfDay(year, time.January, 1, loc),
			2, 75,
		),
		build(
			"valentinstag", "Valentinstag", ThemeHoliday, "#fb7185", "locker und sympathisch", "Valentinstag",
			"Co-op-Abend zu zweit: Minecraft, Valheim oder Stardew-Style auf dem eigenen Server.",
			"Sympathischer Co-op-Gaming-Impuls für Paare und Duos, die gemeinsam eine eigene Welt auf einem stabilen Server starten.",
			"Valentinstag im Co-op: Gemeinsam eigene Welten bauen statt Warteschlange",
			[]string{"Valentinstag", "CoopGaming", "ZenitHosting", "Gameserver"},
			startOfDay(year, time.February, 14, loc), startOfDay(year, time.February, 14, loc),
			4, 55,
		),
		build(
			"ostern", "Ostern", ThemeEaster, "#34d399", "frisch, einladend und energiegeladen", "Oster-Wochenende",
			"Vier freie Tage für lange Sessions: Karfreitag bis Ostermontag auf dem eigenen Gameserver.",
			"Perfekter Anlass für lange Oster-Sessions mit Freunden: Community-Events, Bau-Contests, neue Modpacks und schnelle Bereitstellung mit Zenit Flex.",
			fmt.Sprintf("Oster-Wochenende %d: Vier Tage volle Power für deinen Gameserver", year),
			[]string{"Ostern", "Gameserver", "ZenitHosting", "Minecraft"},
			easterDate.AddDate(0, 0, -2), easterDate.AddDate(0, 0, 1),
			10, 90,
		),
		build(
			"tag-der-arbeit", "Tag der Arbeit", ThemeHoliday, "#38bdf8", "entspannt und direkt", "Langes Wochenende",
			"1. Mai – extra Zeit für Projekte, neue Server-Welten oder Wartungs-Check.",
			"Kurzer Community-Impuls für das lange Mai-Wochenende mit Fokus auf entspanntes Spielen ohne Lag und einfache Backups.",
			"1. Mai: Langes Wochenende für dein nächstes Server-Projekt",
			[]string{"ErsterMai", "Gameserver", "ZenitHosting"},
			startOfDay(year, time.May, 1, loc), startOfDay(year, time.May, 1, loc),
			4, 55,
		),
		build(
			"himmelfahrt", "Christi Himmelfahrt", ThemeHoliday, "#38bdf8", "locker und praxisnah", "Brückentag",
			"Beliebtes Brückentag-Wochenende für LAN-Runden und Community-Events.",
			"Impuls für das lange Brückentag-Wochenende: in wenigen Minuten einen privaten Server für die Gruppe starten und flexibel wieder pausieren.",
			"Brückentag zu Himmelfahrt: Server für die Gruppe in Minuten startklar",
			[]string{"Himmelfahrt", "LAN", "Gameserver", "ZenitHosting"},
			easterDate.AddDate(0, 0, 39), easterDate.AddDate(0, 0, 39),
			4, 55,
		),
		build(
			"pfingsten", "Pfingsten", ThemeEaster, "#34d399", "freundlich und lebendig", "Pfingst-Wochenende",
			"Langes Pfingstwochenende – ideale Zeit für frische Seasons und Community-Turniere.",
			"Community-Anlass für Pfingsten: neue Welten, Modpack-Abende und unkomplizierte Server-Skalierung bei mehr Spielern.",
			fmt.Sprintf("Pfingsten %d: Bereit für das lange Gaming-Wochenende", year),
			[]string{"Pfingsten", "Gameserver", "ZenitHosting", "Community"},
			easterDate.AddDate(0, 0, 49), easterDate.AddDate(0, 0, 50),
			6, 70,
		),
		build(
			"sommerstart", "Sommerstart", ThemeSummer, "#f59e0b", "sonnig, leicht und modern", "Sommer",
			"Sommerbeginn – flexible Server-Laufzeiten für Urlaubszeiten und spontane Abende.",
			"Praxistipp zum Sommerstart: mit Zenit Flex nur die Stunden zahlen, in denen die Crew wirklich spielt, und Backups sicher behalten.",
			"Sommerstart: Flexibel spielen ohne für ungenutzte Stunden zu zahlen",
			[]string{"Sommer", "ZenitFlex", "Gameserver", "ZenitHosting"},
			startOfDay(year, time.June, 21, loc), startOfDay(year, time.June, 21, loc),
			5, 55,
		),
		build(
			"gamescom", "Gamescom-Woche", ThemeGaming, "#a855f7", "dynamisch und begeisternd", "Gaming-Woche",
			"Deutschlands größte Gaming-Woche – Zeit für neue Hype-Spiele und frische Community-Server.",
			"Bezug zur Gamescom-Woche: neue Releases, Trailer-Hype und sofort startbare Server für die nächsten Survival- und Co-op-Runden.",
			fmt.Sprintf("Gamescom-Woche %d: Welches Spiel kommt als Nächstes auf euren Server?", year),
			[]string{"Gamescom", "Gaming", "Gameserver", "ZenitHosting"},
			gamescomStart, gamescomEnd,
			7, 85,
		),
		build(
			"tag-der-deutschen-einheit", "Tag der Deutschen Einheit", ThemeHoliday, "#60a5fa", "sachlich und freundlich", "Feiertag",
			"Feiertag am 3. Oktober – mehr Zeit für gemeinsame Gaming-Runden in Deutschland.",
			"Community-Gruß zum 3. Oktober mit Fokus auf niedrige Latenzen am Standort Deutschland und stabile Multiplayer-Abende.",
			"3. Oktober: Zeit für die Community auf stabilen Servern in Deutschland",
			[]string{"TagDerDeutschenEinheit", "Gameserver", "ZenitHosting"},
			startOfDay(year, time.October, 3, loc), startOfDay(year, time.October, 3, loc),
			4, 55,
		),
		build(
			"halloween", "Halloween", ThemeHalloween, "#fb923c", "stimmungsvoll, spannungsgeladen und modern", "Halloween",
			"Horror- und Survival-Nacht: Phasmophobia-, Project-Zomboid-, DayZ- und Modpack-Specials.",
			"Stimmungsvoller Halloween-Beitrag für gruselige Survival- und Co-op-Runden mit der Community auf dem eigenen Server.",
			fmt.Sprintf("Halloween %d: Die besten Survival- und Horror-Welten für deine Crew", year),
			[]string{"Halloween", "Survival", "Gameserver", "ZenitHosting"},
			startOfDay(year, time.October, 31, loc), startOfDay(year, time.October, 31, loc),
			8, 85,
		),
		build(
			"black-friday", "Black Friday & Cyber Monday", ThemeBlackFriday, "#ff2952", "knackig, direkt und aufmerksamkeitsstark", "Peak-Woche",
			"Die stärkste Aktions- und Vergleichswoche des Jahres für Hosting und Gameserver.",
			"Ehrlicher, faktenbasierter Black-Friday-Beitrag rund um transparente Preise, echte Hardware-Eckdaten und nur verifizierte Aktionen.",
			fmt.Sprintf("Black Friday %d: Worauf es bei Gameserver-Deals wirklich ankommt", year),
			[]string{"BlackFriday", "CyberMonday", "Gameserver", "ZenitHosting"},
			blackFriday, cyberMonday,
			8, 95,
		),
		build(
			"nikolaus", "Nikolaus", ThemeChristmas, "#e11d48", "warm und sympathisch", "Nikolaus",
			"6. Dezember – kurze Grüße in der Adventszeit und Tipps für gemütliche Winter-Runden.",
			"Freundlicher Nikolaus-Post mit Community-Frage nach dem aktuellen Lieblings-Winterspiel auf dem Server.",
			"Nikolaus: Welches Spiel läuft gerade bei euch auf dem Server?",
			[]string{"Nikolaus", "Advent", "Gameserver", "ZenitHosting"},
			startOfDay(year, time.December, 6, loc), startOfDay(year, time.December, 6, loc),
			4, 65,
		),
		build(
			"weihnachten", "Weihnachten", ThemeChristmas, "#e11d48", "warm, herzlich und ruhig-festlich", "Weihnachten",
			"Heiligabend bis 2. Weihnachtstag – Zeit mit Familie, Freunden und ruhigen Festtags-Runden.",
			"Herzlicher Weihnachtsgruß an die Community, Dank für das Jahr und ein kleiner Ausblick auf gemeinsame Winter-Projekte.",
			fmt.Sprintf("Frohe Weihnachten %d von Zenit Hosting", year),
			[]string{"Weihnachten", "ZenitHosting", "Community", "Gameserver"},
			startOfDay(year, time.December, 24, loc), startOfDay(year, time.December, 26, loc),
			12, 95,
		),
		build(
			"silvester", "Silvester", ThemeNewYear, "#f5b82e", "energetisch, feierlich und zuversichtlich", "Silvester",
			"Jahreswechsel am 31. Dezember – Rückblick aufs Jahr, Dank an die Community und Blick nach vorn.",
			"Starkes Silvester-Reel mit Jahresrückblick, Dank an alle Server-Admins und Vorfreude auf das nächste Gaming-Jahr.",
			fmt.Sprintf("Silvester %d: Danke für ein starkes Jahr – auf ein stabiles %d!", year, year+1),
			[]string{"Silvester", "Jahreswechsel", "ZenitHosting", "Gameserver"},
			startOfDay(year, time.December, 31, loc), startOfDay(year, time.December, 31, loc),
			6, 95,
		),
	}

	for idx := 1; idx <= 4; idx++ {
		sunday := advent4.AddDate(0, 0, -7*(4-idx))
		saturday := sunday.AddDate(0, 0, -1)
		slug := fmt.Sprintf("advent-%d", idx)
		evts = append(evts, build(
			slug,
			fmt.Sprintf("%d. Advent", idx),
			ThemeChristmas,
			"#f5c542",
			"ruhig, warm und communitynah",
			fmt.Sprintf("%d. Advent", idx),
			fmt.Sprintf("Gemütliches Adventswochenende (%d. Advent) für gemeinsame Winter-Sessions.", idx),
			fmt.Sprintf("Kurzer Impuls zum %d. Advent: gemütliche Winter-Session, Community-Showcase oder ein praktischer Server-Tipp.", idx),
			fmt.Sprintf("%d. Advent: Gemütliche Gaming-Runden für die Winterzeit", idx),
			[]string{"Advent", "ZenitHosting", "Gameserver", "Community"},
			saturday, sunday,
			3, 60,
		))
	}

	return evts
}
