import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import {
  AutopilotRun,
  AutopilotStatus,
  PlatformInfo,
  PostInsightsReport,
  User,
} from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { InsightsPage, buildInsightsCsv, formatCsvCell } from './insights';

const NOW = '2026-12-18T12:00:00Z';

const editor: User = {
  id: 'u-editor',
  username: 'eva',
  displayName: 'Eva Editor',
  role: 'EDITOR',
  active: true,
  createdAt: NOW,
};

const reviewer: User = {
  id: 'u-reviewer',
  username: 'rita',
  displayName: 'Rita Reviewer',
  role: 'REVIEWER',
  active: true,
  createdAt: NOW,
};

const samplePlatforms: PlatformInfo[] = [
  { id: 'mastodon', displayName: 'Mastodon', capabilities: {}, auth: 'oauth' },
  { id: 'bluesky', displayName: 'Bluesky', capabilities: {}, auth: 'app-password' },
];

const sampleReport: PostInsightsReport = {
  windowDays: 60,
  generatedAt: NOW,
  totalPosts: 18,
  totalImpressions: 24500,
  totalEngagements: 1580,
  avgScore: 82.4,
  topPosts: [
    {
      publicationId: 'pub-1',
      draftId: 'draft-1',
      platform: 'mastodon',
      externalUrl: 'https://mastodon.example/@zenitcast/1',
      publishedAt: '2026-12-15T09:00:00Z',
      textSnippet: 'Neue KI-Workflows für Redaktionen mit Zeitslots und Bildern.',
      mediaKind: 'image',
      provider: 'openai',
      model: 'gpt-image-2.6-sunburst',
      hashtags: ['zenitcast', 'ki'],
      impressions: 5200,
      reach: 4100,
      likes: 210,
      shares: 48,
      comments: 29,
      clicks: 95,
      score: 94.5,
      engagementRate: 0.073,
    },
    {
      publicationId: 'pub-2',
      draftId: 'draft-2',
      platform: 'bluesky',
      externalUrl: '',
      publishedAt: '2026-12-12T17:00:00Z',
      textSnippet: 'Kurzes Release-Video zu den neuen Medien-Tools.',
      mediaKind: 'video',
      provider: 'gemini',
      model: 'veo-3',
      hashtags: ['release'],
      impressions: 3800,
      reach: 3200,
      likes: 150,
      shares: 30,
      comments: 18,
      clicks: 62,
      score: 88.2,
      engagementRate: 0.068,
    },
  ],
  byPlatform: [
    {
      platform: 'mastodon',
      posts: 11,
      impressions: 15000,
      engagements: 980,
      avgScore: 84.1,
      avgEngagementRate: 0.065,
    },
    {
      platform: 'bluesky',
      posts: 7,
      impressions: 9500,
      engagements: 600,
      avgScore: 79.8,
      avgEngagementRate: 0.063,
    },
  ],
  byMediaKind: [
    {
      mediaKind: 'image',
      posts: 10,
      impressions: 14500,
      engagements: 990,
      avgScore: 87.3,
      avgEngagementRate: 0.068,
    },
    {
      mediaKind: 'video',
      posts: 5,
      impressions: 7200,
      engagements: 450,
      avgScore: 81.5,
      avgEngagementRate: 0.062,
    },
    {
      mediaKind: 'none',
      posts: 3,
      impressions: 2800,
      engagements: 140,
      avgScore: 68.0,
      avgEngagementRate: 0.05,
    },
  ],
  byProvider: [
    {
      provider: 'openai',
      posts: 10,
      impressions: 14500,
      engagements: 990,
      avgScore: 87.3,
    },
    {
      provider: 'gemini',
      posts: 5,
      impressions: 7200,
      engagements: 450,
      avgScore: 81.5,
    },
  ],
  topHashtags: [
    { tag: 'zenitcast', posts: 12, avgScore: 86.2, totalEngagements: 1120 },
    { tag: '#release', posts: 5, avgScore: 83.0, totalEngagements: 460 },
  ],
  bestTimes: [
    { weekday: 2, hour: 9, posts: 6, avgScore: 89.4 },
    { weekday: 4, hour: 17, posts: 4, avgScore: 84.0 },
  ],
  dailyTrend: [
    {
      date: '2026-12-15',
      posts: 2,
      impressions: 5200,
      engagements: 382,
      avgScore: 91.0,
    },
  ],
  recommendations: [
    'Beiträge mit Bild erreichen aktuell den höchsten Ø Beliebtheits-Score (87,3).',
    'Dienstags um 09:00 Uhr erzielen Posts überdurchschnittliche Interaktionen.',
  ],
};

const emptyReport: PostInsightsReport = {
  windowDays: 60,
  generatedAt: NOW,
  totalPosts: 0,
  totalImpressions: 0,
  totalEngagements: 0,
  avgScore: 0,
  topPosts: [],
  byPlatform: [],
  byMediaKind: [],
  byProvider: [],
  topHashtags: [],
  bestTimes: [],
  dailyTrend: [],
  recommendations: [],
};

const sampleAutopilot: AutopilotStatus = {
  enabled: true,
  dailyTime: '08:30',
  timezone: 'Europe/Berlin',
  lookbackDays: 60,
  maxPostsPerDay: 1,
  targetPlatforms: ['mastodon', 'bluesky'],
  preferredMediaKind: 'auto',
  includeAudio: false,
  autoApprove: false,
  autoSchedule: false,
  nextRunAt: '2026-12-19T07:30:00Z',
  recentRuns: [
    {
      id: 'run-1',
      runDate: '2026-12-18',
      trigger: 'schedule',
      status: 'completed',
      selectedMediaKind: 'image',
      summary: 'Entwurf mit Bild für Mastodon und Bluesky erstellt.',
      startedAt: '2026-12-18T07:30:00Z',
      finishedAt: '2026-12-18T07:31:12Z',
    },
    {
      id: 'run-2',
      runDate: '2026-12-17',
      trigger: 'manual',
      status: 'failed',
      selectedMediaKind: 'video',
      error: 'Provider-Limit erreicht.',
      startedAt: '2026-12-17T10:00:00Z',
      finishedAt: '2026-12-17T10:00:25Z',
    },
  ],
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function setup(
  options: {
    user?: User;
    report?: PostInsightsReport;
    autopilot?: AutopilotStatus;
    routes?: Record<string, Responder>;
  } = {},
) {
  const fake = fakeFetch({
    'GET /api/platforms': () => jsonResponse(samplePlatforms),
    'GET /api/insights/posts': (req) => {
      const url = new URL(req.url, 'http://localhost');
      const days = Number(url.searchParams.get('days') ?? 60);
      const platform = url.searchParams.get('platform') ?? undefined;
      return jsonResponse({ ...(options.report ?? sampleReport), windowDays: days, platform });
    },
    'GET /api/autopilot/status': () => jsonResponse(options.autopilot ?? sampleAutopilot),
    ...options.routes,
  });
  const toast = { success: vi.fn(), error: vi.fn(), info: vi.fn(), show: vi.fn() };

  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
    ],
  });
  TestBed.inject(Session).user.set(options.user ?? editor);
  const fixture = TestBed.createComponent(InsightsPage);
  await settle(fixture);
  return { fixture, el: fixture.nativeElement as HTMLElement, requests: fake.requests, toast };
}

function findButton(el: HTMLElement, text: string): HTMLButtonElement {
  const btn = [...el.querySelectorAll('button')].find((b) => b.textContent?.trim().includes(text));
  if (!btn) {
    throw new Error(`Button not found: ${text}`);
  }
  return btn;
}

describe('InsightsPage', () => {
  it('renders KPI strip, recommendations, top posts, comparisons and German weekdays without NG0956 warnings', async () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      const { el } = await setup();
      const text = el.textContent ?? '';

      // KPI strip
      const kpi = el.querySelector('section[aria-label="Kennzahlen-Übersicht"]');
      expect(kpi?.textContent).toContain('Veröffentlichte Posts');
      expect(kpi?.textContent).toContain('18');
      expect(kpi?.textContent).toContain('24.500');
      expect(kpi?.textContent).toContain('1.580');
      expect(kpi?.textContent).toContain('82,4');
      expect(kpi?.textContent).toContain('Reaktionen');
      expect(kpi?.textContent).toContain('Threads');

      // Discord note stays hidden when no Discord data is present
      expect(text).not.toContain('Hinweis zu Discord-Kennzahlen');

      // Recommendations
      expect(text).toContain('Empfehlungen („Was am besten funktioniert“)');
      expect(text).toContain('Beiträge mit Bild erreichen aktuell den höchsten');

      // Top posts
      expect(text).toContain('Beliebteste Beiträge (Top-Posts)');
      expect(text).toContain('Neue KI-Workflows für Redaktionen');
      expect(text).toContain('openai');
      expect(text).toContain('7,3\u00a0%');
      const externalLink = el.querySelector('a[href="https://mastodon.example/@zenitcast/1"]');
      expect(externalLink?.getAttribute('rel')).toBe('noopener noreferrer');

      // Media-kind comparison
      expect(text).toContain('Medientyp-Performance');
      expect(text).toContain('Nur Text');
      expect(text).toContain('87,3');

      // Hashtags (normalized single #) and German weekday names
      expect(text).toContain('#zenitcast');
      expect(text).toContain('#release');
      expect(text).not.toContain('##release');
      expect(text).toContain('Dienstag');
      expect(text).toContain('Donnerstag');
      expect(text).toContain('09:00\u00a0Uhr');

      // Autopilot badges and run history
      expect(text).toContain('Aktiv');
      expect(text).toContain('08:30 (Europe/Berlin)');
      expect(text).toContain('Auto-Freigabe: Aus (Sicher)');
      expect(text).toContain('Audio: Optional');
      expect(text).toContain('Entwurf mit Bild für Mastodon und Bluesky erstellt.');
      expect(text).toContain('Provider-Limit erreicht.');

      const ng0956 = warnSpy.mock.calls.filter((args) =>
        args.some((a) => String(a).includes('NG0956')),
      );
      expect(ng0956).toEqual([]);
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('reloads insights when the window selector or platform filter changes', async () => {
    const { fixture, el, requests } = await setup();
    const initialCalls = requests.filter((r) => r.url.startsWith('/api/insights/posts')).length;
    expect(requests.some((r) => r.url.includes('days=60'))).toBe(true);

    // Click 30 Tage segment option
    const btn30 = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('30 Tage'),
    ) as HTMLButtonElement | undefined;
    expect(btn30).toBeTruthy();
    btn30?.click();
    await settle(fixture);

    expect(
      requests.some((r) => r.url.startsWith('/api/insights/posts') && r.url.includes('days=30')),
    ).toBe(true);

    // Select Mastodon platform filter
    const select = el.querySelector('#insights-platform') as HTMLSelectElement;
    select.value = 'mastodon';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);

    const lastCall = requests.filter((r) => r.url.startsWith('/api/insights/posts')).at(-1);
    expect(requests.filter((r) => r.url.startsWith('/api/insights/posts')).length).toBeGreaterThan(
      initialCalls,
    );
    expect(lastCall?.url).toContain('days=30');
    expect(lastCall?.url).toContain('platform=mastodon');
  });

  it('triggers autopilot manually with exact payload for EDITOR and refreshes status', async () => {
    const createdRun: AutopilotRun = {
      id: 'run-new',
      runDate: '2026-12-18',
      trigger: 'manual',
      status: 'completed',
      selectedMediaKind: 'video',
      summary: 'Neuer täglicher Video-Beitrag erzeugt.',
      startedAt: NOW,
      finishedAt: NOW,
    };
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'POST /api/autopilot/run': () => jsonResponse({ run: createdRun }, 202),
      },
    });

    const topicInput = el.querySelector('#autopilot-topic') as HTMLInputElement;
    topicInput.value = 'Winter-Release Tipps';
    topicInput.dispatchEvent(new Event('input'));

    const mediaSelect = el.querySelector('#autopilot-media-kind') as HTMLSelectElement;
    mediaSelect.value = 'video';
    mediaSelect.dispatchEvent(new Event('change'));

    const toggles = [...el.querySelectorAll('z-toggle input[role="switch"]')] as HTMLInputElement[];
    expect(toggles.length).toBe(2);
    toggles[0].click(); // Audio / Voiceover einbeziehen
    toggles[1].click(); // Erzwingen
    await settle(fixture);

    findButton(el, 'Täglichen Post jetzt erzeugen').click();
    await settle(fixture);

    const postReq = requests.find((r) => r.method === 'POST' && r.url === '/api/autopilot/run');
    expect(postReq).toBeTruthy();
    expect(JSON.parse(String(postReq?.body))).toEqual({
      mediaKind: 'video',
      includeAudio: true,
      force: true,
      topicHint: 'Winter-Release Tipps',
    });
    expect(toast.success).toHaveBeenCalledWith('Neuer täglicher Video-Beitrag erzeugt.');
    expect(topicInput.value).toBe('');
  });

  it('hides manual autopilot trigger form for REVIEWER while showing read-only status and runs', async () => {
    const { el } = await setup({ user: reviewer });
    expect(el.querySelector('#autopilot-topic')).toBeNull();
    expect(el.querySelector('#autopilot-media-kind')).toBeNull();
    expect(el.textContent).not.toContain('Täglichen Post jetzt erzeugen');
    expect(el.textContent).toContain('Auto-Freigabe: Aus (Sicher)');
    expect(el.textContent).toContain('Entwurf mit Bild für Mastodon und Bluesky erstellt.');
  });

  it('renders clean empty states when no posts or autopilot runs exist', async () => {
    const { el } = await setup({
      report: emptyReport,
      autopilot: { ...sampleAutopilot, enabled: false, autoApprove: true, recentRuns: [] },
    });
    const text = el.textContent ?? '';
    expect(text).toContain('Noch keine veröffentlichten Beiträge im gewählten Zeitraum');
    expect(text).toContain('90 Tage anzeigen');
    expect(text).toContain('Noch keine Autopilot-Läufe');
    expect(text).toContain('Pausiert');
    expect(text).toContain('Auto-Freigabe: An');
  });

  it('shows Discord engagement labels, note, and filters unsafe external URLs', async () => {
    const discordReport: PostInsightsReport = {
      ...sampleReport,
      topPosts: [
        {
          ...sampleReport.topPosts[0],
          publicationId: 'pub-discord',
          platform: 'discord',
          externalUrl: 'javascript:alert(1)',
          textSnippet: 'Discord Announcement zum Winter-Release',
          likes: 42,
          comments: 9,
          shares: 0,
          clicks: 0,
        },
      ],
      byPlatform: [
        {
          platform: 'discord',
          posts: 1,
          impressions: 0,
          engagements: 51,
          avgScore: 72.5,
          avgEngagementRate: 0,
        },
      ],
    };
    const { el } = await setup({ report: discordReport });
    const text = el.textContent ?? '';
    expect(text).toContain('Hinweis zu Discord-Kennzahlen');
    expect(text).toContain('Reaktionen als Likes');
    expect(text).toContain('Thread-Nachrichten als Kommentare');
    expect(text).toContain('/ Reaktionen');
    expect(text).toContain('/ Threads');
    expect(text).toContain('Reaktionen & Threads');
    expect(el.querySelector('a[href^="javascript:"]')).toBeNull();
  });

  it('shows Discord bot-only empty state and resets filters via action button', async () => {
    const { fixture, el, requests } = await setup({
      report: emptyReport,
      routes: {
        'GET /api/platforms': () =>
          jsonResponse([
            ...samplePlatforms,
            { id: 'discord', displayName: 'Discord', capabilities: {}, auth: 'bot' },
          ]),
      },
    });
    const select = el.querySelector('#insights-platform') as HTMLSelectElement;
    select.value = 'discord';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);

    expect(el.textContent).toContain('Hinweis zu Discord-Kennzahlen');
    expect(el.textContent).toContain('Bot-Konten');
    expect(el.textContent).toContain('Filter zurücksetzen');

    findButton(el, 'Filter zurücksetzen').click();
    await settle(fixture);

    const lastCall = requests.filter((r) => r.url.startsWith('/api/insights/posts')).at(-1);
    expect(lastCall?.url).toContain('days=60');
    expect(lastCall?.url).not.toContain('platform=');
  });

  it('links autopilot toggles via aria-labelledby to visible labels', async () => {
    const { el } = await setup();
    const toggles = [...el.querySelectorAll('z-toggle input[role="switch"]')];
    expect(toggles.length).toBe(2);
    for (const toggle of toggles) {
      const labelledBy = toggle.getAttribute('aria-labelledby');
      expect(labelledBy).toBeTruthy();
      expect(el.querySelector(`#${labelledBy}`)?.textContent?.trim().length).toBeGreaterThan(0);
    }
  });

  it('formats zero, null, NaN, and Infinity metrics safely without NaN or Infinity text', async () => {
    const edgeReport: PostInsightsReport = {
      ...sampleReport,
      totalPosts: 0,
      totalImpressions: Number.NaN,
      totalEngagements: Number.POSITIVE_INFINITY,
      avgScore: Number.NaN,
      topPosts: [
        {
          ...sampleReport.topPosts[0],
          publicationId: 'pub-edge',
          textSnippet: 'Edge-Case Post',
          impressions: 0,
          likes: Number.NaN,
          comments: 0,
          shares: Number.POSITIVE_INFINITY,
          clicks: 0,
          score: null as unknown as number,
          engagementRate: Number.NaN,
        },
      ],
      bestTimes: [{ weekday: 99, hour: Number.NaN, posts: 0, avgScore: Number.POSITIVE_INFINITY }],
      recommendations: [],
    };
    const { el } = await setup({ report: edgeReport });
    const text = el.textContent ?? '';
    expect(text).not.toContain('NaN');
    expect(text).not.toContain('Infinity');
    expect(text).not.toContain('∞');
    const kpi = el.querySelector('section[aria-label="Kennzahlen-Übersicht"]');
    expect(kpi?.textContent).toContain('0');
    expect(kpi?.textContent).toContain('–');
  });

  it('announces filter results via aria-live and resets non-default filter back to 60 days', async () => {
    const { fixture, el, requests } = await setup();
    const status = el.querySelector('p[role="status"][aria-live="polite"]');
    expect(status?.textContent).toContain('18 Beiträge');
    expect(status?.textContent).toContain('Alle Plattformen');
    expect(status?.textContent).toContain('letzte 60 Tage');

    const select = el.querySelector('#insights-platform') as HTMLSelectElement;
    select.value = 'mastodon';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(status?.textContent).toContain('Mastodon');

    findButton(el, 'Zurücksetzen').click();
    await settle(fixture);
    const lastCall = requests.filter((r) => r.url.startsWith('/api/insights/posts')).at(-1);
    expect(lastCall?.url).toContain('days=60');
    expect(lastCall?.url).not.toContain('platform=');
  });

  it('shows load errors with retry for insights and autopilot endpoints', async () => {
    let insightsCalls = 0;
    let autopilotCalls = 0;
    const { fixture, el } = await setup({
      routes: {
        'GET /api/insights/posts': () => {
          insightsCalls++;
          return insightsCalls === 1
            ? jsonResponse({ error: { code: 'internal', message: 'Insights offline.' } }, 500)
            : jsonResponse(sampleReport);
        },
        'GET /api/autopilot/status': () => {
          autopilotCalls++;
          return autopilotCalls === 1
            ? jsonResponse({ error: { code: 'internal', message: 'Autopilot offline.' } }, 500)
            : jsonResponse(sampleAutopilot);
        },
      },
    });
    expect(el.textContent).toContain('Die Insights konnten nicht geladen werden');
    expect(el.textContent).toContain('Der Autopilot-Status konnte nicht geladen werden');

    const retryButtons = [...el.querySelectorAll('app-load-error button')] as HTMLButtonElement[];
    expect(retryButtons.length).toBe(2);
    retryButtons[0].click();
    retryButtons[1].click();
    await settle(fixture);

    expect(insightsCalls).toBe(2);
    expect(autopilotCalls).toBe(2);
    expect(el.textContent).toContain('Beliebteste Beiträge (Top-Posts)');
    expect(el.textContent).toContain('Täglicher Post (Autopilot)');
  });

  it('ignores duplicate manual autopilot submissions while a run is in flight', async () => {
    let finish: (r: Response) => void = () => undefined;
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/autopilot/run': () => new Promise<Response>((r) => (finish = r)),
      },
    });
    const form = el.querySelector('form')!;
    form.dispatchEvent(new Event('submit', { cancelable: true }));
    await vi.waitFor(() =>
      expect(
        requests.filter((r) => r.method === 'POST' && r.url === '/api/autopilot/run').length,
      ).toBe(1),
    );
    fixture.detectChanges();
    const submitBtn = findButton(el, 'Täglichen Post jetzt erzeugen');
    expect(submitBtn.disabled).toBe(true);
    form.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(
      requests.filter((r) => r.method === 'POST' && r.url === '/api/autopilot/run').length,
    ).toBe(1);
    finish(
      jsonResponse(
        {
          run: {
            ...sampleAutopilot.recentRuns[0],
            id: 'run-dup',
            summary: 'Fertig.',
          },
        },
        202,
      ),
    );
    await settle(fixture);
  });

  it('renders accessible horizontal bar charts for platforms and best posting times', async () => {
    const { el } = await setup();

    const platformList = el.querySelector(
      'ul[aria-label="Plattform-Verteilung nach Ø Beliebtheits-Score und Interaktionen"]',
    );
    expect(platformList).toBeTruthy();
    const platformItems = [...(platformList?.querySelectorAll('li') ?? [])];
    expect(platformItems.length).toBe(2);
    expect(platformItems[0].textContent).toContain('Mastodon');
    expect(platformItems[0].textContent).toContain('84,1');
    expect(platformItems[0].textContent).toContain('980');
    const mastodonFills = [
      ...platformItems[0].querySelectorAll('.insights-bar-fill'),
    ] as HTMLElement[];
    expect(mastodonFills.length).toBe(2);
    expect(mastodonFills[0].style.inlineSize).toBe('100%');
    expect(mastodonFills[1].style.inlineSize).toBe('100%');

    const blueskyFills = [
      ...platformItems[1].querySelectorAll('.insights-bar-fill'),
    ] as HTMLElement[];
    expect(blueskyFills[0].style.inlineSize).toBe('94.9%');
    expect(blueskyFills[1].style.inlineSize).toBe('61.2%');

    const bestTimesList = el.querySelector(
      'ul[aria-label="Beste Posting-Zeiten nach Ø Beliebtheits-Score"]',
    );
    expect(bestTimesList).toBeTruthy();
    const timeItems = [...(bestTimesList?.querySelectorAll('li') ?? [])];
    expect(timeItems.length).toBe(2);
    expect(timeItems[0].textContent).toContain('Dienstag');
    expect(timeItems[0].textContent).toContain('09:00\u00a0Uhr');
    expect(timeItems[0].textContent).toContain('89,4');
    expect(timeItems[0].textContent).toContain('6 Posts');
    const firstTimeFill = timeItems[0].querySelector('.insights-bar-fill') as HTMLElement;
    expect(firstTimeFill.style.inlineSize).toBe('100%');
    const secondTimeFill = timeItems[1].querySelector('.insights-bar-fill') as HTMLElement;
    expect(secondTimeFill.style.inlineSize).toBe('94%');
  });

  it('guards bar chart widths against all-zero, NaN, and Infinity values', async () => {
    const zeroReport: PostInsightsReport = {
      ...sampleReport,
      byPlatform: [
        {
          platform: 'mastodon',
          posts: 2,
          impressions: 0,
          engagements: 0,
          avgScore: 0,
          avgEngagementRate: 0,
        },
        {
          platform: 'bluesky',
          posts: 1,
          impressions: Number.NaN,
          engagements: Number.POSITIVE_INFINITY,
          avgScore: Number.NaN,
          avgEngagementRate: 0,
        },
      ],
      bestTimes: [
        { weekday: 1, hour: 10, posts: 1, avgScore: 0 },
        { weekday: 2, hour: Number.NaN, posts: 0, avgScore: Number.POSITIVE_INFINITY },
      ],
      dailyTrend: [
        {
          date: '2026-12-15',
          posts: 1,
          impressions: 0,
          engagements: 0,
          avgScore: Number.NaN,
        },
      ],
    };
    const { el } = await setup({ report: zeroReport });
    const fills = [...el.querySelectorAll('.insights-bar-fill')] as HTMLElement[];
    expect(fills.length).toBe(8);
    for (const fill of fills) {
      expect(fill.style.inlineSize).toBe('0%');
    }
    expect(el.textContent).not.toContain('NaN');
    expect(el.textContent).not.toContain('Infinity');
  });

  it('disables CSV export button when report is empty', async () => {
    const { el } = await setup({ report: emptyReport });
    const exportBtn = findButton(el, 'CSV exportieren');
    expect(exportBtn.disabled).toBe(true);
  });

  it('exports formula-safe UTF-8 BOM CSV and announces completion via live region', async () => {
    let capturedBlob: Blob | undefined;
    let capturedDownload = '';
    const createUrl = vi.spyOn(URL, 'createObjectURL').mockImplementation((obj) => {
      capturedBlob = obj as Blob;
      return 'blob:insights-csv';
    });
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      capturedDownload = this.download;
    });
    try {
      const dangerousReport: PostInsightsReport = {
        ...sampleReport,
        windowDays: 30,
        topPosts: [
          {
            ...sampleReport.topPosts[0],
            externalUrl: 'javascript:alert(1)',
            textSnippet: '=SUM(A1:A2); "quote"\nline2',
          },
        ],
        recommendations: ["+cmd|' /C calc'!A0"],
      };
      const { fixture, el, toast } = await setup({ report: dangerousReport });
      const btn30 = [...el.querySelectorAll('z-segment button')].find((b) =>
        b.textContent?.includes('30 Tage'),
      ) as HTMLButtonElement;
      btn30.click();
      await settle(fixture);

      const exportBtn = findButton(el, 'CSV exportieren');
      expect(exportBtn.disabled).toBe(false);
      exportBtn.click();
      fixture.detectChanges();

      expect(createUrl).toHaveBeenCalledTimes(1);
      expect(capturedDownload).toBe('insights-30d.csv');
      expect(capturedBlob?.type).toBe('text/csv;charset=utf-8;');

      const bytes = new Uint8Array(await capturedBlob!.arrayBuffer());
      expect([...bytes.slice(0, 3)]).toEqual([0xef, 0xbb, 0xbf]);
      const csvText = new TextDecoder('utf-8', { ignoreBOM: true }).decode(bytes);
      expect(csvText.startsWith('\uFEFF')).toBe(true);
      expect(csvText).toContain('Sektion;Bezeichnung;Plattform;');
      expect(csvText).toContain('"\'=SUM(A1:A2); ""quote""\nline2"');
      expect(csvText).toContain("'+cmd|' /C calc'!A0");
      expect(csvText).not.toContain('javascript:alert(1)');

      expect(clickSpy).toHaveBeenCalledTimes(1);
      expect(revokeUrl).not.toHaveBeenCalled();
      expect(toast.success).toHaveBeenCalledWith('Insights als CSV exportiert.');

      const liveRegions = [...el.querySelectorAll('[role="status"][aria-live="polite"]')];
      expect(liveRegions.some((r) => r.textContent?.includes('Insights als CSV exportiert.'))).toBe(
        true,
      );

      vi.useFakeTimers();
      try {
        exportBtn.click();
        fixture.detectChanges();
        vi.advanceTimersByTime(1000);
        expect(revokeUrl).toHaveBeenCalledWith('blob:insights-csv');
      } finally {
        vi.useRealTimers();
      }
    } finally {
      createUrl.mockRestore();
      revokeUrl.mockRestore();
      clickSpy.mockRestore();
    }
  });

  it('neutralizes CSV formula injection prefixes and applies RFC-4180 quoting', () => {
    expect(formatCsvCell('=1+1')).toBe("'=1+1");
    expect(formatCsvCell('+SUM(A1)')).toBe("'+SUM(A1)");
    expect(formatCsvCell('-cmd|calc')).toBe("'-cmd|calc");
    expect(formatCsvCell('@SUM(1,2)')).toBe("'@SUM(1,2)");
    expect(formatCsvCell('\t=1+1')).toBe("'\t=1+1");
    expect(formatCsvCell('\r=1+1')).toBe('"\'\r=1+1"');
    expect(formatCsvCell('  =1+1')).toBe("'  =1+1");
    expect(formatCsvCell('|cmd')).toBe("'|cmd");
    expect(formatCsvCell('  |cmd')).toBe("'  |cmd");
    expect(formatCsvCell(' \n=1+1')).toBe('"\' \n=1+1"');
    expect(formatCsvCell('a;b"c')).toBe('"a;b""c"');
    expect(formatCsvCell(-5)).toBe("'-5");
    expect(formatCsvCell(42)).toBe('42');
    expect(formatCsvCell(Number.NaN)).toBe('');
    expect(formatCsvCell(Number.POSITIVE_INFINITY)).toBe('');
    expect(formatCsvCell(null)).toBe('');

    const csv = buildInsightsCsv(sampleReport);
    expect(csv.startsWith('\uFEFF')).toBe(true);
    expect(csv).toContain('Top-Post;pub-1;Mastodon;Bild;openai;gpt-image-2.6-sunburst;');
    expect(csv).toContain('Plattform;Mastodon;Mastodon;');
    expect(csv).toContain('Beste Zeit;Dienstag 09:00\u00a0Uhr;');
    expect(csv.endsWith('\r\n')).toBe(true);

    const csvWithCommunity = buildInsightsCsv(sampleReport, {
      vouchersTotal: 2,
      vouchersActive: 2,
      totalClaims: 5,
      claims24h: 2,
      faqsActive: 3,
      interactions24h: 12,
      dmSuccessRate: 0.75,
      recentActivity: [],
    });
    expect(csvWithCommunity).toContain('Community;Discord Community;Discord;');
    expect(csvWithCommunity).toContain('75,0 %');
  });

  it('degrades gracefully when community overview endpoint is unavailable', async () => {
    const { el } = await setup();
    expect(el.querySelector('section[aria-label="Community-Engagement"]')).toBeNull();
  });

  it('renders community overview panel, daily trend bars, draft links and topic presets', async () => {
    const { el, fixture } = await setup({
      autopilot: {
        ...sampleAutopilot,
        recentRuns: [
          {
            ...sampleAutopilot.recentRuns[0],
            draftIds: ['draft-123'],
            mediaAssetIds: ['media-1', 'media-2'],
          },
        ],
      },
      routes: {
        'GET /api/community/overview': () =>
          jsonResponse({
            vouchersTotal: 2,
            vouchersActive: 2,
            totalClaims: 7,
            claims24h: 3,
            faqsActive: 4,
            interactions24h: 15,
            dmSuccessRate: 0.85,
            recentActivity: [
              {
                id: 'act-1',
                platform: 'discord',
                kind: 'voucher',
                action: 'claim',
                externalUserId: '1',
                username: 'tester',
                channelId: '2',
                refId: 'dev-welcome-10',
                outcome: 'dm_sent',
                detail: 'dm_sent',
                latencyMs: 120,
                createdAt: NOW,
              },
            ],
          }),
      },
    });
    const section = el.querySelector('section[aria-label="Community-Engagement"]');
    expect(section).toBeTruthy();
    expect(section?.textContent).toContain('Community-Engagement (Discord)');
    expect(section?.textContent).toContain('15');
    expect(section?.textContent).toContain('85,0\u00a0%');
    expect(section?.textContent).toContain('2 / 4');
    expect(section?.textContent).toContain('DM gesendet');
    expect(el.querySelector('a[href="/review/draft-123"]')?.textContent).toContain('Entwurf prüfen');
    expect(el.textContent).toContain('2 Medien');

    const presetBtn = findButton(el, 'Produkt-Spotlight');
    presetBtn.click();
    fixture.detectChanges();
    const topicInput = el.querySelector('#autopilot-topic') as HTMLInputElement;
    expect(topicInput.value).toContain('Produkt-Spotlight');

    const trendList = el.querySelector(
      'ul[aria-label="Täglicher Verlauf der letzten 14 Tage nach Ø Score und Interaktionen"]',
    );
    expect(trendList).toBeTruthy();
  });
});
