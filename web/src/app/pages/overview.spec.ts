import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Api } from '../core/api';
import { FETCH } from '../core/api-client';
import { Role } from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { OverviewPage } from './overview';

interface ExtraRoutes {
  discordBot?: Responder;
  storage?: Responder;
  insightsOverview?: Responder;
  upcomingEvents?: Responder;
}

const EMPTY_EVENTS_RESPONSE = {
  generatedAt: '2026-12-30T10:00:00Z',
  timezone: 'Europe/Berlin',
  activeCount: 0,
  events: [],
};

async function setup(dashboard: Responder, role?: Role, extra: ExtraRoutes = {}) {
  const routes: Record<string, Responder> = {
    'GET /api/dashboard': dashboard,
    'GET /api/events/upcoming': extra.upcomingEvents ?? (() => jsonResponse(EMPTY_EVENTS_RESPONSE)),
  };
  if (extra.discordBot) {
    routes['GET /api/discord/bot/status'] = extra.discordBot;
  }
  if (extra.storage) {
    routes['GET /api/media/storage/status'] = extra.storage;
  }
  if (extra.insightsOverview) {
    routes['GET /api/insights/overview'] = extra.insightsOverview;
  }
  const fake = fakeFetch(routes);
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  if (role) {
    TestBed.inject(Session).user.set({
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role,
      active: true,
      createdAt: '2026-01-01T00:00:00Z',
    });
  }
  const fixture = TestBed.createComponent(OverviewPage);
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
  return fixture.nativeElement as HTMLElement;
}

const inHours = (h: number) => new Date(Date.now() + h * 3_600_000).toISOString();

describe('OverviewPage', () => {
  it('shows figures, relative times and status words', async () => {
    const el = await setup(() =>
      jsonResponse({
        pendingReview: 1,
        scheduled: 12,
        failed: 2,
        scheduledNext: [
          {
            id: 's1',
            draftId: 'd1',
            plannedAt: inHours(3),
            status: 'PLANNED',
            draft: { id: 'd1', platform: 'mastodon', text: 'Hallo Welt', status: 'SCHEDULED' },
          },
        ],
        adapters: [
          { id: 'claude', displayName: 'Claude', state: { health: 'UP' } },
          { id: 'codex', displayName: 'Codex', state: { health: 'NOT_LOGGED_IN' } },
        ],
        recentPublications: [
          {
            id: 'p1',
            platform: 'x',
            status: 'FAILED',
            lastError: 'Token abgelaufen',
            createdAt: inHours(-2),
          },
        ],
      }),
    );
    const text = el.textContent ?? '';
    expect(text).toContain('1 Entwurf wartet auf deine Freigabe.');
    expect(text).toContain('nächster in 3 Stunden');
    const planned = [...el.querySelectorAll('z-metric')].find((m) =>
      m.textContent?.includes('Geplante Posts'),
    );
    expect(planned?.textContent).toContain('12');
    expect(text).toContain('1 nicht bereit');
    expect(text).toContain('Geplant');
    expect(text).toContain('Nicht angemeldet');
    expect(text).toContain('vor 2 Stunden');
    expect(text).toContain('Token abgelaufen');
    const time = el.querySelector('time');
    expect(time?.getAttribute('datetime')).toBeTruthy();
    expect(time?.getAttribute('title')).toMatch(/^\d\d\.\d\d\.\d{4}, \d\d:\d\d$/);
  });

  it('shows empty states with a next step', async () => {
    const el = await setup(() =>
      jsonResponse({
        pendingReview: 0,
        scheduled: 0,
        failed: 0,
        scheduledNext: [],
        adapters: [],
        recentPublications: [],
      }),
    );
    const text = el.textContent ?? '';
    expect(text).toContain('Keine Entwürfe warten auf Freigabe.');
    expect(text).toContain('Kein Post geplant');
    expect(text).toContain('Kein Adapter eingerichtet');
    expect(text).toContain('Noch nichts veröffentlicht');
  });

  const fresh = {
    pendingReview: 0,
    scheduled: 0,
    failed: 0,
    scheduledNext: [],
    adapters: [
      { id: 'claude', displayName: 'Claude', state: { health: 'NOT_INSTALLED' } },
      { id: 'codex', displayName: 'Codex', state: { health: 'NOT_INSTALLED' } },
      { id: 'gemini', displayName: 'Gemini', state: { health: 'NOT_LOGGED_IN' } },
    ],
    recentPublications: [],
    workerAlive: true,
    runningJobs: 0,
    failedJobs: 0,
    newIdeas: 3,
    accountsConnected: 0,
    sources: 0,
  };

  it('guides an admin through the first steps on a fresh installation', async () => {
    const el = await setup(() => jsonResponse(fresh), 'ADMIN');
    const panel = [...el.querySelectorAll('z-panel')].find((p) =>
      p.textContent?.includes('Erste Schritte'),
    );
    expect(panel).toBeTruthy();
    const links = [...(panel?.querySelectorAll('a') ?? [])].map((a) => a.getAttribute('href'));
    expect(links).toEqual(['/llm', '/accounts', '/sources', '/ideas', '/review']);
    const text = panel?.textContent ?? '';
    expect(text).toContain('LLM-CLI installieren und anmelden');
    expect(text).toContain('Plattform-Konto verbinden');
    expect(text).toContain('Quelle anlegen');
    expect(text).toContain('Idee annehmen, Entwurf freigeben und planen');
    expect(text).toContain('Offen');
    expect(text).toContain('Optional');
    expect(text).not.toContain('Erledigt');
    const all = el.textContent ?? '';
    expect(all).toContain('1 nicht bereit · 2 nicht installiert');
    expect(all).toContain('Kein Adapter ist bereit');
    const ideas = [...el.querySelectorAll('z-metric')].find((m) =>
      m.textContent?.includes('Neue Ideen'),
    );
    expect(ideas?.textContent).toContain('3');
    expect(el.querySelector('a[href="/ideas"]')).toBeTruthy();
    expect(el.querySelector('z-alert')).toBeNull();
  });

  it('hides the first steps from editors', async () => {
    const el = await setup(() => jsonResponse(fresh), 'EDITOR');
    expect(el.textContent).not.toContain('Erste Schritte');
  });

  it('hides the first steps once everything is done', async () => {
    const el = await setup(
      () =>
        jsonResponse({
          ...fresh,
          scheduled: 1,
          adapters: [{ id: 'claude', displayName: 'Claude', state: { health: 'UP' } }],
          accountsConnected: 1,
          sources: 0,
        }),
      'ADMIN',
    );
    const text = el.textContent ?? '';
    expect(text).not.toContain('Erste Schritte');
    expect(text).not.toContain('Kein Adapter ist bereit');
    expect(text).toContain('Alle bereit');
  });

  it('marks finished steps as done', async () => {
    const el = await setup(
      () =>
        jsonResponse({
          ...fresh,
          adapters: [{ id: 'claude', displayName: 'Claude', state: { health: 'UP' } }],
          accountsConnected: 2,
        }),
      'ADMIN',
    );
    const badges = [...el.querySelectorAll('z-panel z-rows z-badge')].map((b) =>
      b.textContent?.trim(),
    );
    expect(badges).toEqual(['Erledigt', 'Erledigt', 'Optional', 'Offen']);
  });

  it('warns when the worker is not running', async () => {
    const el = await setup(() => jsonResponse({ ...fresh, workerAlive: false }), 'ADMIN');
    const alert = el.querySelector('z-alert');
    expect(alert?.getAttribute('class')).toContain('z-alert--danger');
    expect(alert?.textContent).toContain('Der Worker läuft nicht.');
    expect(alert?.textContent).toContain('Prüfe den Worker-Container (Logs).');
  });

  it('offers a retry when loading fails', async () => {
    const el = await setup(() =>
      jsonResponse({ error: { code: 'internal', message: 'Datenbank nicht erreichbar' } }, 500),
    );
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Die Übersicht ist nicht geladen',
    );
    expect(
      [...el.querySelectorAll('button')].some((b) => b.textContent?.includes('Erneut versuchen')),
    ).toBe(true);
  });

  it('shows quick-action links with dynamic count hints', async () => {
    const el = await setup(() =>
      jsonResponse({
        ...fresh,
        pendingReview: 2,
        scheduled: 1,
        accountsConnected: 3,
        newIdeas: 1,
      }),
    );
    const nav = el.querySelector('nav[aria-label="Schnellzugriff"]');
    expect(nav).toBeTruthy();
    const links = [...(nav?.querySelectorAll('a') ?? [])];
    expect(links.map((a) => a.getAttribute('href'))).toEqual([
      '/review',
      '/schedule',
      '/accounts',
      '/ideas',
    ]);
    const text = nav?.textContent ?? '';
    expect(text).toContain('Review öffnen');
    expect(text).toContain('2 Entwürfe offen');
    expect(text).toContain('Zeitplan');
    expect(text).toContain('1 Post geplant');
    expect(text).toContain('Discord-Bot & Konten');
    expect(text).toContain('3 Konten verbunden');
    expect(text).toContain('Ideen');
    expect(text).toContain('1 neue Idee');
  });

  it('adapts publication empty state action based on connected accounts', async () => {
    const noAccounts = await setup(() =>
      jsonResponse({
        pendingReview: 0,
        scheduled: 0,
        failed: 0,
        scheduledNext: [],
        adapters: [],
        recentPublications: [],
        accountsConnected: 0,
      }),
    );
    const pubPanelEmpty = [...noAccounts.querySelectorAll('z-panel')].find((p) =>
      p.textContent?.includes('Letzte Veröffentlichungen'),
    );
    expect(pubPanelEmpty?.querySelector('a[href="/accounts"]')?.textContent).toContain(
      'Discord-Bot & Konten',
    );
    const nextPanel = [...noAccounts.querySelectorAll('z-panel')].find((p) =>
      p.textContent?.includes('Nächste Posts'),
    );
    expect(nextPanel?.querySelector('a[href="/schedule"]')).toBeTruthy();
    expect(nextPanel?.querySelector('a[href="/review"]')).toBeTruthy();

    TestBed.resetTestingModule();
    const withAccounts = await setup(() =>
      jsonResponse({
        pendingReview: 0,
        scheduled: 0,
        failed: 0,
        scheduledNext: [],
        adapters: [],
        recentPublications: [],
        accountsConnected: 2,
      }),
    );
    const pubPanelReady = [...withAccounts.querySelectorAll('z-panel')].find((p) =>
      p.textContent?.includes('Letzte Veröffentlichungen'),
    );
    expect(pubPanelReady?.querySelector('a[href="/review"]')?.textContent).toContain(
      'Review öffnen',
    );
  });

  it('renders only http(s) publication links with safe rel attributes', async () => {
    const el = await setup(() =>
      jsonResponse({
        ...fresh,
        recentPublications: [
          {
            id: 'p1',
            platform: 'discord',
            status: 'PUBLISHED',
            externalUrl: 'https://discord.com/channels/1/2/3',
            publishedAt: inHours(-1),
            createdAt: inHours(-1),
          },
          {
            id: 'p2',
            platform: 'x',
            status: 'PUBLISHED',
            externalUrl: 'javascript:alert(1)',
            publishedAt: inHours(-2),
            createdAt: inHours(-2),
          },
        ],
      }),
    );
    const pubPanel = [...el.querySelectorAll('z-panel')].find((p) =>
      p.textContent?.includes('Letzte Veröffentlichungen'),
    );
    const anchors = [...(pubPanel?.querySelectorAll('table a') ?? [])];
    expect(anchors.length).toBe(1);
    expect(anchors[0].getAttribute('href')).toBe('https://discord.com/channels/1/2/3');
    expect(anchors[0].getAttribute('target')).toBe('_blank');
    expect(anchors[0].getAttribute('rel')).toBe('noopener noreferrer');
  });

  it('shows a loading live region before the dashboard responds', () => {
    const fake = fakeFetch({ 'GET /api/dashboard': () => new Promise<Response>(() => undefined) });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(OverviewPage);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[role="status"]')?.textContent).toContain('Übersicht wird geladen');
    const refreshBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Aktualisieren'),
    );
    expect(refreshBtn?.getAttribute('aria-disabled')).toBe('true');
  });

  it('retries loading the dashboard when clicking retry after an error', async () => {
    let calls = 0;
    const fake = fakeFetch({
      'GET /api/dashboard': () => {
        calls++;
        return calls === 1
          ? jsonResponse({ error: { code: 'internal', message: 'Fehler' } }, 500)
          : jsonResponse({ ...fresh, pendingReview: 4 });
      },
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(OverviewPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[role="alert"]')).toBeTruthy();
    const retry = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Erneut versuchen'),
    )!;
    retry.click();
    await settle();
    expect(calls).toBe(2);
    expect(el.textContent).toContain('4 Entwürfe warten auf deine Freigabe.');
  });

  it('refreshes the dashboard and status strip on demand and guards duplicate clicks', async () => {
    let finishSecond: (r: Response) => void = () => undefined;
    let calls = 0;
    let botCalls = 0;
    let storageCalls = 0;
    let insightsCalls = 0;
    let eventsCalls = 0;
    const fake = fakeFetch({
      'GET /api/dashboard': () => {
        calls++;
        if (calls === 1) {
          return jsonResponse({ ...fresh, pendingReview: 0 });
        }
        return new Promise<Response>((r) => (finishSecond = r));
      },
      'GET /api/events/upcoming': () => {
        eventsCalls++;
        return jsonResponse(EMPTY_EVENTS_RESPONSE);
      },
      'GET /api/discord/bot/status': () => {
        botCalls++;
        return jsonResponse({ configured: true, interactionsConfigured: true, guildCount: 2 });
      },
      'GET /api/media/storage/status': () => {
        storageCalls++;
        return jsonResponse({ backend: 's3', configured: true, retentionDays: 60, healthy: true });
      },
      'GET /api/insights/overview': () => {
        insightsCalls++;
        return jsonResponse({
          windowDays: 30,
          timezone: 'Europe/Berlin',
          granularity: 'day',
          generatedAt: '2026-12-07T09:00:00Z',
          sampleSize: 4,
          lowSampleWarning: true,
          postsWithMetrics: 4,
          lastMetricFetchedAt: '2026-12-07T08:45:00Z',
          current: {
            posts: 4,
            reach: 4200,
            impressions: 5100,
            likes: 120,
            comments: 20,
            shares: 10,
            saves: 15,
            clicks: 30,
            engagements: 195,
            engagementRate: 0.046,
            avgScore: 81,
          },
          previous: {
            posts: 2,
            reach: 2000,
            impressions: 2400,
            likes: 50,
            comments: 10,
            shares: 5,
            saves: 8,
            clicks: 12,
            engagements: 85,
            engagementRate: 0.042,
            avgScore: 76,
          },
          deltas: { reachPct: 110, engagementRatePp: 0.4 },
          series: [],
        });
      },
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(OverviewPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    const refreshBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Aktualisieren'),
    )!;
    refreshBtn.click();
    await vi.waitFor(() => expect(calls).toBe(2));
    fixture.detectChanges();
    expect(botCalls).toBe(2);
    expect(storageCalls).toBe(2);
    expect(insightsCalls).toBe(2);
    expect(eventsCalls).toBe(2);
    expect(refreshBtn.getAttribute('aria-disabled')).toBe('true');
    expect(el.querySelector('[role="status"]')?.textContent).toContain(
      'Übersicht wird aktualisiert',
    );
    refreshBtn.click();
    expect(calls).toBe(2);

    finishSecond(jsonResponse({ ...fresh, pendingReview: 2 }));
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    expect(refreshBtn.getAttribute('aria-disabled')).toBeNull();
    expect(el.textContent).toContain('2 Entwürfe warten auf deine Freigabe.');
  });

  it('adds alert role, table captions, hidden decorative arrows, and empty-text fallback', async () => {
    const el = await setup(() =>
      jsonResponse({
        ...fresh,
        workerAlive: false,
        scheduledNext: [
          {
            id: 's1',
            draftId: 'd1',
            plannedAt: inHours(2),
            status: 'PLANNED',
            draft: { id: 'd1', platform: 'mastodon', text: '', status: 'SCHEDULED' },
          },
        ],
        recentPublications: [
          {
            id: 'p1',
            platform: 'mastodon',
            status: 'PUBLISHED',
            publishedAt: inHours(-1),
            createdAt: inHours(-1),
          },
        ],
      }),
    );
    expect(el.querySelector('z-alert')?.getAttribute('role')).toBe('alert');
    const captions = [...el.querySelectorAll('table caption')].map((c) => c.textContent?.trim());
    expect(captions).toEqual([
      'Nächste geplante Posts',
      'Status der LLM-Adapter',
      'Letzte Veröffentlichungen',
    ]);
    expect(el.querySelector('a[href="/review/d1"]')?.textContent?.trim()).toBe('(ohne Text)');
    const arrows = [...el.querySelectorAll('z-icon.overview-quick-arrow')];
    expect(arrows.length).toBe(4);
    expect(arrows.every((a) => a.getAttribute('aria-hidden') === 'true')).toBe(true);
    const headings = [...el.querySelectorAll('h2')].map((h) => h.textContent?.trim());
    expect(headings).toContain('Kennzahlen');
  });

  it('guards NaN and Infinity dashboard metrics safely', async () => {
    const fake = fakeFetch({});
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    vi.spyOn(TestBed.inject(Api), 'dashboard').mockResolvedValue({
      ...fresh,
      pendingReview: Number.NaN,
      scheduled: Number.POSITIVE_INFINITY,
      failed: Number.NEGATIVE_INFINITY,
      newIdeas: Number.NaN,
      accountsConnected: Number.POSITIVE_INFINITY,
      workerAlive: true,
      runningJobs: 0,
      failedJobs: 0,
      sources: 0,
      scheduledNext: [],
      recentPublications: [],
      adapters: [],
    });
    const fixture = TestBed.createComponent(OverviewPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const text = (fixture.nativeElement as HTMLElement).textContent ?? '';
    expect(text).not.toContain('NaN');
    expect(text).not.toContain('Infinity');
    expect(text).not.toContain('∞');
  });

  it('renders the system status strip with connected Discord bot, S3 storage and shortcut chip', async () => {
    const el = await setup(() => jsonResponse(fresh), 'ADMIN', {
      discordBot: () =>
        jsonResponse({
          configured: true,
          interactionsConfigured: true,
          guildCount: 3,
        }),
      storage: () =>
        jsonResponse({
          backend: 's3',
          configured: true,
          retentionDays: 60,
          healthy: true,
        }),
    });
    const bar = el.querySelector('section[aria-label="Systemstatus"]');
    expect(bar).toBeTruthy();
    const botLink = bar?.querySelector('a[href="/accounts"]');
    expect(botLink?.textContent).toContain('Discord-Bot');
    expect(botLink?.textContent).toContain('Verbunden · 3 Server');
    expect(botLink?.querySelector('z-badge')?.getAttribute('class')).toContain('z-badge--success');

    const storageLink = bar?.querySelector('a[href="/media-ai"]');
    expect(storageLink?.textContent).toContain('Medienspeicher');
    expect(storageLink?.textContent).toContain('S3');
    expect(storageLink?.querySelector('z-badge')?.getAttribute('class')).toContain(
      'z-badge--success',
    );

    const kbdTexts = [...(bar?.querySelectorAll('kbd') ?? [])].map((k) => k.textContent?.trim());
    expect(bar?.textContent).toContain('Schnellsuche');
    expect(kbdTexts).toEqual(['Strg+K', '⌘K']);
  });

  it('handles Discord bot warning, omitted guild count, and non-fatal 403/500 errors', async () => {
    const warnEl = await setup(() => jsonResponse(fresh), 'ADMIN', {
      discordBot: () =>
        jsonResponse({
          configured: true,
          interactionsConfigured: true,
          lastError: 'Token widerrufen',
        }),
      storage: () => jsonResponse({ backend: 'hybrid', configured: true, retentionDays: 60 }),
    });
    const warnBar = warnEl.querySelector('section[aria-label="Systemstatus"]');
    expect(warnBar?.querySelector('a[href="/accounts"]')?.textContent).toContain(
      'Verbunden · Fehler prüfen',
    );
    expect(warnBar?.querySelector('a[href="/accounts"] z-badge')?.getAttribute('class')).toContain(
      'z-badge--warning',
    );
    expect(warnBar?.querySelector('a[href="/media-ai"]')?.textContent).toContain('Hybrid');

    TestBed.resetTestingModule();
    const noCountEl = await setup(() => jsonResponse(fresh), 'ADMIN', {
      discordBot: () => jsonResponse({ configured: true, interactionsConfigured: false }),
      storage: () => jsonResponse({ backend: 'local', configured: true, retentionDays: 60 }),
    });
    const noCountBar = noCountEl.querySelector('section[aria-label="Systemstatus"]');
    expect(noCountBar?.querySelector('a[href="/accounts"]')?.textContent).toContain('Verbunden');
    expect(noCountBar?.querySelector('a[href="/accounts"]')?.textContent).not.toContain('Server');
    expect(noCountBar?.querySelector('a[href="/media-ai"]')?.textContent).toContain('Lokal');
    expect(noCountBar?.querySelector('a[href="/media-ai"]')?.textContent).toContain(
      'K8s: S3 empfohlen',
    );
    expect(
      noCountBar?.querySelector('a[href="/media-ai"] z-badge')?.getAttribute('class'),
    ).toContain('z-badge--warning');

    TestBed.resetTestingModule();
    const errEl = await setup(() => jsonResponse(fresh), 'EDITOR', {
      discordBot: () => jsonResponse({ error: { code: 'forbidden', message: '403' } }, 403),
      storage: () => jsonResponse({ error: { code: 'internal', message: 'boom' } }, 500),
    });
    const errBar = errEl.querySelector('section[aria-label="Systemstatus"]');
    expect(errBar?.querySelector('a[href="/accounts"]')?.textContent).toContain('Nicht verfügbar');
    expect(errBar?.querySelector('a[href="/media-ai"]')?.textContent).toContain('Nicht verfügbar');
    expect(errEl.textContent).toContain('Kennzahlen');
  });

  it('shows storage danger and incomplete states accurately', async () => {
    const unhealthyEl = await setup(() => jsonResponse(fresh), 'ADMIN', {
      storage: () =>
        jsonResponse({
          backend: 's3',
          configured: true,
          retentionDays: 60,
          healthy: false,
        }),
    });
    const unhealthyStorage = unhealthyEl.querySelector(
      'section[aria-label="Systemstatus"] a[href="/media-ai"]',
    );
    expect(unhealthyStorage?.textContent).toContain('S3 · Fehler');
    expect(unhealthyStorage?.querySelector('z-badge')?.getAttribute('class')).toContain(
      'z-badge--danger',
    );

    TestBed.resetTestingModule();
    const incompleteEl = await setup(() => jsonResponse(fresh), 'ADMIN', {
      storage: () =>
        jsonResponse({
          backend: 'hybrid',
          configured: false,
          retentionDays: 60,
        }),
    });
    const incompleteStorage = incompleteEl.querySelector(
      'section[aria-label="Systemstatus"] a[href="/media-ai"]',
    );
    expect(incompleteStorage?.textContent).toContain('Hybrid · Unvollständig');
    expect(incompleteStorage?.querySelector('z-badge')?.getAttribute('class')).toContain(
      'z-badge--warning',
    );

    TestBed.resetTestingModule();
    const unhealthyLocalEl = await setup(() => jsonResponse(fresh), 'ADMIN', {
      storage: () =>
        jsonResponse({
          backend: 'local',
          configured: true,
          retentionDays: 60,
          healthy: false,
        }),
    });
    const unhealthyLocalStorage = unhealthyLocalEl.querySelector(
      'section[aria-label="Systemstatus"] a[href="/media-ai"]',
    );
    expect(unhealthyLocalStorage?.textContent).toContain('Lokal · Fehler');
    expect(unhealthyLocalStorage?.querySelector('z-badge')?.getAttribute('class')).toContain(
      'z-badge--danger',
    );
  });

  it('shows actionable warning banner linking to /schedule when publications failed', async () => {
    const oneEl = await setup(() => jsonResponse({ ...fresh, failed: 1 }));
    const oneAlert = oneEl.querySelector('z-alert');
    expect(oneAlert?.getAttribute('class')).toContain('z-alert--warning');
    expect(oneAlert?.textContent).toContain('1 Veröffentlichung ist fehlgeschlagen.');
    const oneLink = oneAlert?.querySelector('a[href="/schedule"]');
    expect(oneLink?.textContent).toContain('Prüfen & erneut senden');

    TestBed.resetTestingModule();
    const manyEl = await setup(() => jsonResponse({ ...fresh, workerAlive: false, failed: 3 }));
    const alerts = [...manyEl.querySelectorAll('z-alert')];
    expect(alerts.length).toBe(2);
    expect(alerts[0].getAttribute('class')).toContain('z-alert--danger');
    expect(alerts[0].textContent).toContain('Der Worker läuft nicht.');
    expect(alerts[1].getAttribute('class')).toContain('z-alert--warning');
    expect(alerts[1].textContent).toContain('3 Veröffentlichungen sind fehlgeschlagen.');
    expect(alerts[1].querySelector('a[href="/schedule"]')).toBeTruthy();
  });

  const sampleInsights = {
    windowDays: 30,
    timezone: 'Europe/Berlin',
    granularity: 'day' as const,
    generatedAt: '2026-12-07T09:00:00Z',
    sampleSize: 12,
    lowSampleWarning: false,
    postsWithMetrics: 10,
    lastMetricFetchedAt: '2026-12-07T08:45:00Z',
    current: {
      posts: 12,
      postsWithMetrics: 10,
      reach: 28400,
      impressions: 36900,
      likes: 1120,
      comments: 240,
      shares: 310,
      saves: 164,
      clicks: 306,
      engagements: 2140,
      engagementRate: 0.075,
      avgScore: 84.5,
    },
    previous: {
      posts: 10,
      reach: 25000,
      impressions: 33200,
      likes: 950,
      comments: 210,
      shares: 260,
      saves: 130,
      clicks: 270,
      engagements: 1820,
      engagementRate: 0.067,
      avgScore: 79.1,
    },
    deltas: {
      postsPct: 20,
      reachPct: 13.6,
      engagementRatePp: 0.8,
    },
    topFormat: {
      format: 'feed_post',
      label: '4:5 Feed-Post',
      posts: 7,
      reach: 16800,
      impressions: 21400,
      engagements: 1340,
      avgScore: 88.4,
      medianScore: 89.0,
      avgEngagementRate: 0.079,
      medianEngagementRate: 0.081,
      avgReach: 2400,
      medianReach: 2350,
    },
    series: [],
  };

  it('renders the 30-day Performance panel with metrics, deltas, freshness and Insights link', async () => {
    const el = await setup(() => jsonResponse(fresh), 'EDITOR', {
      insightsOverview: () => jsonResponse(sampleInsights),
    });
    const panels = [...el.querySelectorAll('z-panel')];
    const headings = panels.map((p) => p.querySelector('h2')?.textContent?.trim());
    expect(headings.indexOf('Performance (30 Tage)')).toBe(headings.indexOf('Kennzahlen') + 1);

    const perfPanel = panels.find((p) =>
      p.querySelector('h2')?.textContent?.includes('Performance (30 Tage)'),
    );
    expect(perfPanel).toBeTruthy();
    expect(perfPanel?.querySelector('a[href="/insights"]')?.textContent).toContain(
      'Insights öffnen',
    );
    const metrics = [...(perfPanel?.querySelectorAll('z-metric') ?? [])];
    expect(metrics.length).toBe(4);
    expect(metrics[0].textContent).toContain('Reichweite');
    expect(metrics[0].textContent).toContain('28.400');
    expect(metrics[0].textContent).toContain('+13,6');
    expect(metrics[1].textContent).toContain('Engagement-Rate');
    expect(metrics[1].textContent).toContain('7,5');
    expect(metrics[1].textContent).toContain('+0,8');
    expect(metrics[1].textContent).toContain('Pp');
    expect(metrics[2].textContent).toContain('Mit Kennzahlen');
    expect(metrics[2].textContent).toContain('10');
    expect(metrics[2].textContent).toContain('/ 12');
    expect(metrics[3].textContent).toContain('Top-Format');
    expect(metrics[3].textContent).toContain('4:5 Feed-Post');
    expect(metrics[3].textContent).toContain('Median 8,1');

    const footer = perfPanel?.querySelector('.overview-perf-footer');
    expect(footer?.textContent).toContain('Letzter Abruf:');
    expect(footer?.querySelector('time')?.getAttribute('datetime')).toBe('2026-12-07T08:45:00Z');
    expect(footer?.querySelector('z-badge')).toBeNull();
  });

  it('shows the no-metrics hint badge when posts exist but postsWithMetrics is 0', async () => {
    const el = await setup(() => jsonResponse(fresh), 'EDITOR', {
      insightsOverview: () =>
        jsonResponse({
          ...sampleInsights,
          postsWithMetrics: 0,
          lastMetricFetchedAt: undefined,
          current: { ...sampleInsights.current, postsWithMetrics: 0 },
        }),
    });
    const perfPanel = [...el.querySelectorAll('z-panel')].find((p) =>
      p.querySelector('h2')?.textContent?.includes('Performance (30 Tage)'),
    );
    const footer = perfPanel?.querySelector('.overview-perf-footer');
    expect(footer?.textContent).toContain('Stand:');
    expect(footer?.querySelector('time')?.getAttribute('datetime')).toBe('2026-12-07T09:00:00Z');
    expect(footer?.querySelector('z-badge')?.textContent).toContain(
      'Noch keine Kennzahlen erfasst',
    );
  });

  it('renders a compact one-liner with /insights link when 30-day posts count is 0', async () => {
    const el = await setup(() => jsonResponse(fresh), 'EDITOR', {
      insightsOverview: () =>
        jsonResponse({
          ...sampleInsights,
          sampleSize: 0,
          postsWithMetrics: 0,
          current: { ...sampleInsights.current, posts: 0, postsWithMetrics: 0, reach: 0 },
          topFormat: undefined,
        }),
    });
    const perfPanel = [...el.querySelectorAll('z-panel')].find((p) =>
      p.querySelector('h2')?.textContent?.includes('Performance (30 Tage)'),
    );
    expect(perfPanel).toBeTruthy();
    expect(perfPanel?.querySelectorAll('z-metric').length).toBe(0);
    const inset = perfPanel?.querySelector('.app-panel-inset');
    expect(inset?.textContent).toContain('Noch keine veröffentlichten Beiträge');
    expect(inset?.querySelector('a[href="/insights"]')).toBeTruthy();
  });

  it('hides the Performance panel gracefully on non-fatal 403 and 500 insights errors', async () => {
    const el403 = await setup(() => jsonResponse(fresh), 'REVIEWER', {
      insightsOverview: () => jsonResponse({ error: { code: 'forbidden', message: '403' } }, 403),
    });
    expect(el403.textContent).toContain('Kennzahlen');
    expect(el403.textContent).not.toContain('Performance (30 Tage)');

    TestBed.resetTestingModule();
    const el500 = await setup(() => jsonResponse(fresh), 'EDITOR', {
      insightsOverview: () => jsonResponse({ error: { code: 'internal', message: '500' } }, 500),
    });
    expect(el500.textContent).toContain('Kennzahlen');
    expect(el500.textContent).not.toContain('Performance (30 Tage)');
  });

  it('guards NaN and Infinity insights metrics safely', async () => {
    const fake = fakeFetch({ 'GET /api/dashboard': () => jsonResponse(fresh) });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    vi.spyOn(TestBed.inject(Api), 'insightsOverview').mockResolvedValue({
      ...sampleInsights,
      postsWithMetrics: Number.NaN,
      current: {
        ...sampleInsights.current,
        posts: Number.POSITIVE_INFINITY,
        postsWithMetrics: Number.NaN,
        reach: Number.NaN,
        impressions: Number.NEGATIVE_INFINITY,
        engagements: Number.NaN,
        engagementRate: Number.POSITIVE_INFINITY,
      },
      deltas: {
        reachPct: Number.NaN,
        engagementRatePp: Number.NEGATIVE_INFINITY,
      },
      topFormat: {
        ...sampleInsights.topFormat,
        posts: Number.NaN,
        medianEngagementRate: Number.POSITIVE_INFINITY,
      },
    });
    const fixture = TestBed.createComponent(OverviewPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    expect(el.textContent).toContain('Performance (30 Tage)');
    expect(el.textContent).not.toContain('NaN');
    expect(el.textContent).not.toContain('Infinity');
    expect(el.textContent).not.toContain('∞');
  });

  it('mounts the Event-Radar widget with upcoming events', async () => {
    const el = await setup(() => jsonResponse(fresh), 'EDITOR', {
      upcomingEvents: () =>
        jsonResponse({
          generatedAt: '2026-12-30T10:00:00Z',
          timezone: 'Europe/Berlin',
          activeCount: 1,
          events: [
            {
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
              summary: 'Jahreswechsel-Gruss für die Community.',
              contentAngle: 'DDoS-Schutz rund um die Uhr.',
              suggestedTopicHint: 'Silvester 2026 Reel',
              suggestedHashtags: ['#Silvester'],
              hasPromo: false,
            },
          ],
        }),
    });
    const radar = el.querySelector('zc-event-radar');
    expect(radar).toBeTruthy();
    expect(radar?.textContent).toContain('Event-Radar');
    expect(radar?.textContent).toContain('Silvester 2026');
    expect(radar?.textContent).toContain('Morgen');
  });
});
