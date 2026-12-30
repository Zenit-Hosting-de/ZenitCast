import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { Role, UpcomingEvent, UpcomingEventsResponse } from '../core/models';
import { Session } from '../core/session';
import { RecordedRequest, Responder, fakeFetch, jsonResponse } from '../core/testing';
import { EventRadar } from './event-radar';

function makeEvent(overrides: Partial<UpcomingEvent> = {}): UpcomingEvent {
  return {
    id: 'ev-silvester',
    slug: 'silvester-2026',
    title: 'Silvester 2026',
    source: 'seasonal',
    kind: 'holiday',
    theme: 'newyear',
    status: 'upcoming',
    startsAt: '2026-12-31T00:00:00Z',
    endsAt: '2026-12-31T23:59:59Z',
    daysUntil: 1,
    leadDays: 7,
    priority: 90,
    badge: 'Saison',
    dateLabel: '31. Dezember 2026',
    visualAccent: 'gold',
    voiceoverMood: 'festive',
    summary: 'Jahreswechsel-Gruss für die Hosting-Community.',
    contentAngle: 'Rückblick auf Uptime und Ausblick auf 2027.',
    suggestedTopicHint: 'Silvester 2026 bei Zenit-Hosting',
    suggestedHashtags: ['#Silvester', '#ZenitHosting'],
    hasPromo: false,
    ...overrides,
  };
}

function makeResponse(events: UpcomingEvent[]): UpcomingEventsResponse {
  return {
    generatedAt: '2026-12-30T10:00:00Z',
    timezone: 'Europe/Berlin',
    activeCount: events.filter((e) => e.status === 'today' || e.status === 'active').length,
    events,
  };
}

const SAMPLE_EVENTS: UpcomingEvent[] = [
  makeEvent({
    id: 'ev-today',
    slug: 'launch-day',
    title: 'Zenit Game-Release',
    source: 'zenit-hosting',
    kind: 'game_release',
    status: 'today',
    daysUntil: 0,
    dateLabel: '30. Dezember 2026',
    summary: 'Neuer Gameserver-Support ab sofort verfügbar.',
    contentAngle: '1-Klick-Setup im Panel zeigen.',
    suggestedTopicHint: 'Neuer Gameserver Release live',
    hasPromo: false,
  }),
  makeEvent({
    id: 'ev-active-promo',
    slug: 'ostern-2026',
    title: 'Zenit-Hosting Oster-Aktion',
    source: 'merged',
    kind: 'promotion',
    status: 'active',
    daysUntil: 0,
    dateLabel: '30. März – 6. April 2026',
    summary: 'Verifizierte Oster-Kampagne für Gameserver.',
    contentAngle: 'Rabattcode klar im Hook und CTA nennen.',
    suggestedTopicHint: 'Oster-Aktion mit Code OSTERN26',
    hasPromo: true,
    promoCode: 'OSTERN26',
    discountLabel: '20 % Rabatt',
  }),
  makeEvent({
    id: 'ev-tomorrow',
    slug: 'silvester-2026',
    title: 'Silvester',
    source: 'seasonal',
    kind: 'holiday',
    status: 'upcoming',
    daysUntil: 1,
    dateLabel: '31. Dezember 2026',
    summary: 'Ruhiger Jahreswechsel ohne Downtime.',
    contentAngle: 'DDoS-Schutz läuft auch um Mitternacht.',
    suggestedTopicHint: 'Silvester 2026 Community Reel',
    hasPromo: false,
  }),
  makeEvent({
    id: 'ev-future',
    slug: 'gamescom-2026',
    title: 'Gamescom 2026',
    source: 'seasonal',
    kind: 'holiday',
    status: 'upcoming',
    daysUntil: 14,
    dateLabel: '19. – 23. August 2026',
    summary: 'Größtes Gaming-Event in Europa.',
    contentAngle: 'Server-Tipps für neue Releases direkt von der Messe.',
    suggestedTopicHint: 'Gamescom 2026 Server-Empfehlungen',
    hasPromo: false,
  }),
];

async function settle(fixture: {
  whenStable(): Promise<unknown>;
  detectChanges(): void;
}): Promise<void> {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function setup(
  options: {
    events?: Responder;
    runAutopilot?: Responder;
    role?: Role | null;
  } = {},
) {
  const routes: Record<string, Responder> = {
    'GET /api/events/upcoming': options.events ?? (() => jsonResponse(makeResponse(SAMPLE_EVENTS))),
  };
  if (options.runAutopilot) {
    routes['POST /api/autopilot/run'] = options.runAutopilot;
  }
  const fake = fakeFetch(routes);
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  const role = options.role === undefined ? 'EDITOR' : options.role;
  if (role) {
    TestBed.inject(Session).user.set({
      id: 'u1',
      username: 'editor',
      displayName: 'Editor',
      role,
      active: true,
      createdAt: '2026-01-01T00:00:00Z',
    });
  }
  const fixture = TestBed.createComponent(EventRadar);
  await settle(fixture);
  return { fixture, el: fixture.nativeElement as HTMLElement, requests: fake.requests };
}

function filterButton(el: HTMLElement, label: string): HTMLButtonElement {
  const btn = [...el.querySelectorAll<HTMLButtonElement>('.er-filters button')].find((b) =>
    b.textContent?.includes(label),
  );
  if (!btn) {
    throw new Error(`Filter button not found: ${label}`);
  }
  return btn;
}

describe('EventRadar', () => {
  it('requests 90 days of upcoming events and renders loading state initially', () => {
    const fake = fakeFetch({
      'GET /api/events/upcoming': () => new Promise<Response>(() => undefined),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(EventRadar);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[role="status"]')?.textContent).toContain(
      'Anstehende Events werden geladen',
    );
    expect(fake.requests[0]?.url).toContain('/api/events/upcoming?days=90');
  });

  it('renders countdown labels, source badges, date labels, and promo vs non-promo cards', async () => {
    const { el } = await setup();
    const cards = [...el.querySelectorAll<HTMLElement>('article.er-card')];
    expect(cards.length).toBe(4);

    // Card 0: today + zenit-hosting + no promo
    expect(cards[0].textContent).toContain('Heute');
    expect(cards[0].textContent).toContain('Zenit-Hosting');
    expect(cards[0].textContent).not.toContain('Zenit-Hosting + Saison');
    expect(cards[0].textContent).toContain('30. Dezember 2026');
    expect(cards[0].querySelector('.er-promo')).toBeNull();

    // Card 1: active + merged + verified promo with discountLabel & promoCode
    expect(cards[1].textContent).toContain('Läuft gerade');
    expect(cards[1].textContent).toContain('Zenit-Hosting + Saison');
    const promo = cards[1].querySelector('.er-promo');
    expect(promo).toBeTruthy();
    expect(promo?.textContent).toContain('20 % Rabatt');
    expect(promo?.querySelector('.er-promo-code')?.textContent?.trim()).toBe('OSTERN26');

    // Card 2: tomorrow + seasonal + no promo
    expect(cards[2].textContent).toContain('Morgen');
    expect(cards[2].textContent).toContain('Saison');
    expect(cards[2].querySelector('.er-promo')).toBeNull();

    // Card 3: In 14 Tagen
    expect(cards[3].textContent).toContain('In 14 Tagen');
    expect(cards[3].textContent).toContain('Gamescom 2026');
    expect(cards[3].textContent).toContain('Server-Tipps für neue Releases');
  });

  it('filters events with accessible aria-pressed chips and supports filter reset', async () => {
    const { fixture, el } = await setup();

    const allBtn = filterButton(el, 'Alle');
    const zenitBtn = filterButton(el, 'Zenit-Hosting');
    const seasonalBtn = filterButton(el, 'Saison & Feiertage');
    const promoBtn = filterButton(el, 'Mit Aktion');

    expect(allBtn.getAttribute('aria-pressed')).toBe('true');
    expect(zenitBtn.getAttribute('aria-pressed')).toBe('false');
    expect(el.querySelectorAll('article.er-card').length).toBe(4);

    // Filter: Zenit-Hosting (matches zenit-hosting + merged)
    zenitBtn.click();
    fixture.detectChanges();
    expect(zenitBtn.getAttribute('aria-pressed')).toBe('true');
    expect(allBtn.getAttribute('aria-pressed')).toBe('false');
    const zenitTitles = [...el.querySelectorAll('.er-title')].map((n) => n.textContent?.trim());
    expect(zenitTitles).toEqual(['Zenit Game-Release', 'Zenit-Hosting Oster-Aktion']);

    // Filter: Saison & Feiertage (matches seasonal + merged)
    seasonalBtn.click();
    fixture.detectChanges();
    expect(seasonalBtn.getAttribute('aria-pressed')).toBe('true');
    const seasonalTitles = [...el.querySelectorAll('.er-title')].map((n) => n.textContent?.trim());
    expect(seasonalTitles).toEqual(['Zenit-Hosting Oster-Aktion', 'Silvester', 'Gamescom 2026']);

    // Filter: Mit Aktion (only hasPromo: true)
    promoBtn.click();
    fixture.detectChanges();
    expect(promoBtn.getAttribute('aria-pressed')).toBe('true');
    const promoTitles = [...el.querySelectorAll('.er-title')].map((n) => n.textContent?.trim());
    expect(promoTitles).toEqual(['Zenit-Hosting Oster-Aktion']);

    // Back to Alle
    allBtn.click();
    fixture.detectChanges();
    expect(el.querySelectorAll('article.er-card').length).toBe(4);
  });

  it('shows filter empty state with reset action when a filter matches 0 events', async () => {
    const { fixture, el } = await setup({
      events: () => jsonResponse(makeResponse([makeEvent({ hasPromo: false })])),
    });
    filterButton(el, 'Mit Aktion').click();
    fixture.detectChanges();
    expect(el.textContent).toContain('Keine passenden Events');
    const resetBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alle Events anzeigen'),
    )!;
    resetBtn.click();
    fixture.detectChanges();
    expect(el.querySelectorAll('article.er-card').length).toBe(1);
  });

  it('triggers 1-click Event-Reel mit Stimme with eventId and topicHint and shows /review link', async () => {
    let capturedBody: unknown = null;
    const { fixture, el } = await setup({
      role: 'ADMIN',
      runAutopilot: (req: RecordedRequest) => {
        capturedBody = JSON.parse(String(req.body));
        return jsonResponse({
          run: {
            id: 'run-1',
            runDate: '2026-12-30',
            trigger: 'manual',
            status: 'completed',
            summary: 'Oster-Reel mit Voiceover erstellt.',
            startedAt: '2026-12-30T10:05:00Z',
          },
        });
      },
    });

    const promoCard = [...el.querySelectorAll<HTMLElement>('article.er-card')].find((c) =>
      c.textContent?.includes('Zenit-Hosting Oster-Aktion'),
    )!;
    const reelBtn = [...promoCard.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Event-Reel mit Stimme'),
    )!;
    expect(reelBtn.getAttribute('aria-label')).toContain('Zenit-Hosting Oster-Aktion');

    reelBtn.click();
    await settle(fixture);

    expect(capturedBody).toEqual({
      force: true,
      mediaKind: 'video',
      includeAudio: true,
      eventId: 'ev-active-promo',
      topicHint: 'Oster-Aktion mit Code OSTERN26',
    });

    const alert = el.querySelector('z-alert');
    expect(alert?.textContent).toContain('Oster-Reel mit Voiceover erstellt.');
    expect(alert?.querySelector('a[href="/review"]')?.textContent).toContain('Zur Freigabe');
  });

  it('triggers 1-click Event-Beitrag with image mediaKind and eventId', async () => {
    let capturedBody: unknown = null;
    const { fixture, el } = await setup({
      role: 'EDITOR',
      runAutopilot: (req: RecordedRequest) => {
        capturedBody = JSON.parse(String(req.body));
        return jsonResponse({
          run: {
            id: 'run-2',
            runDate: '2026-12-30',
            trigger: 'manual',
            status: 'completed',
            startedAt: '2026-12-30T10:06:00Z',
          },
        });
      },
    });

    const silvesterCard = [...el.querySelectorAll<HTMLElement>('article.er-card')].find((c) =>
      c.textContent?.includes('Silvester'),
    )!;
    const postBtn = [...silvesterCard.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Event-Beitrag'),
    )!;
    postBtn.click();
    await settle(fixture);

    expect(capturedBody).toEqual({
      force: true,
      mediaKind: 'image',
      eventId: 'ev-tomorrow',
      topicHint: 'Silvester 2026 Community Reel',
    });
    expect(el.querySelector('z-alert a[href="/review"]')).toBeTruthy();
  });

  it('hides 1-click action buttons for reviewers', async () => {
    const { el } = await setup({ role: 'REVIEWER' });
    expect(el.querySelectorAll('article.er-card').length).toBe(4);
    expect(el.querySelector('.er-actions')).toBeNull();
  });

  it('surfaces load errors with a working retry button and never swallows failures', async () => {
    let calls = 0;
    const { fixture, el } = await setup({
      events: () => {
        calls++;
        if (calls === 1) {
          return jsonResponse({ error: { code: 'internal', message: 'Kalenderfehler' } }, 500);
        }
        return jsonResponse(makeResponse(SAMPLE_EVENTS));
      },
    });

    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Event-Radar konnte nicht geladen werden',
    );
    const retry = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Erneut versuchen'),
    )!;
    retry.click();
    await settle(fixture);

    expect(calls).toBe(2);
    expect(el.querySelectorAll('article.er-card').length).toBe(4);
  });

  it('surfaces autopilot HTTP errors and failed runs in an alert without swallowing them', async () => {
    const { fixture, el } = await setup({
      runAutopilot: () =>
        jsonResponse({ error: { code: 'forbidden', message: 'Keine Berechtigung' } }, 403),
    });

    const btn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Event-Reel mit Stimme'),
    )!;
    btn.click();
    await settle(fixture);

    const alert = el.querySelector('z-alert[role="alert"]');
    expect(alert).toBeTruthy();
    expect(alert?.textContent).toContain('Event-Reel mit Stimme fehlgeschlagen');
    expect(alert?.textContent).toContain('Du hast keine Berechtigung');
    expect(alert?.querySelector('a[href="/review"]')).toBeNull();
  });

  it('handles failed and skipped autopilot runs and fallback verified promo label', async () => {
    let runCalls = 0;
    const { fixture, el } = await setup({
      events: () =>
        jsonResponse(
          makeResponse([
            makeEvent({
              id: 'ev-promo-fallback',
              title: 'Flash-Aktion',
              source: 'zenit-hosting',
              hasPromo: true,
              discountLabel: undefined,
              promoCode: undefined,
            }),
          ]),
        ),
      runAutopilot: () => {
        runCalls++;
        return jsonResponse({
          run: {
            id: `run-${runCalls}`,
            runDate: '2026-12-30',
            trigger: 'manual',
            status: runCalls === 1 ? 'failed' : 'skipped',
            error: runCalls === 1 ? 'Adapter nicht bereit' : undefined,
            summary: runCalls === 2 ? 'Tageslimit erreicht.' : undefined,
            startedAt: '2026-12-30T10:07:00Z',
          },
        });
      },
    });

    expect(el.querySelector('.er-promo')?.textContent).toContain('Verifizierte Aktion');

    const reelBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Event-Reel mit Stimme'),
    )!;
    reelBtn.click();
    await settle(fixture);
    expect(el.querySelector('z-alert[role="alert"]')?.textContent).toContain(
      'Adapter nicht bereit',
    );

    const postBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Event-Beitrag'),
    )!;
    postBtn.click();
    await settle(fixture);
    const skippedAlert = el.querySelector('z-alert[role="status"]');
    expect(skippedAlert?.textContent).toContain('Tageslimit erreicht.');
    expect(skippedAlert?.querySelector('a[href="/review"]')).toBeTruthy();
  });

  it('shows empty state when no upcoming events exist', async () => {
    const { el } = await setup({
      events: () => jsonResponse(makeResponse([])),
    });
    expect(el.textContent).toContain('Keine anstehenden Events');
    expect(el.querySelectorAll('article.er-card').length).toBe(0);
  });
});
