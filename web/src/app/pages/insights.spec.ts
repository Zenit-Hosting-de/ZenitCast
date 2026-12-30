import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import {
  AutopilotRun,
  AutopilotStatus,
  InsightsBreakdown,
  InsightsOverview,
  InsightsRecommendations,
  InsightsSyncResult,
  PlatformInfo,
  User,
} from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { InsightsPage } from './insights';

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
  { id: 'discord', displayName: 'Discord', capabilities: {}, auth: 'webhook' },
];

const sampleOverview: InsightsOverview = {
  windowDays: 30,
  timezone: 'Europe/Berlin',
  granularity: 'day',
  generatedAt: NOW,
  sampleSize: 18,
  lowSampleWarning: false,
  postsWithMetrics: 16,
  lastMetricFetchedAt: '2026-12-18T11:30:00Z',
  current: {
    posts: 18,
    postsWithMetrics: 16,
    reach: 24500,
    impressions: 31200,
    likes: 820,
    comments: 145,
    shares: 190,
    saves: 142,
    clicks: 283,
    engagements: 1580,
    engagementRate: 0.0645,
    avgScore: 84.2,
  },
  previous: {
    posts: 15,
    postsWithMetrics: 15,
    reach: 20400,
    impressions: 27000,
    likes: 700,
    comments: 120,
    shares: 150,
    saves: 110,
    clicks: 230,
    engagements: 1310,
    engagementRate: 0.0515,
    avgScore: 78.6,
  },
  deltas: {
    postsPct: 20.0,
    reachPct: 20.1,
    impressionsPct: 15.6,
    engagementsPct: 20.6,
    engagementRatePp: 1.3,
    savesPct: 29.1,
  },
  topFormat: {
    format: 'feed_post',
    label: '4:5 Feed-Post',
    model: 'gpt-image-2.6-sunburst',
    posts: 9,
    reach: 14200,
    impressions: 18000,
    engagements: 1020,
    avgScore: 88.4,
    medianScore: 89.2,
    avgEngagementRate: 0.072,
    medianEngagementRate: 0.074,
    avgReach: 1578,
    medianReach: 1520,
  },
  series: [
    {
      date: '2026-12-12',
      posts: 4,
      reach: 5200,
      impressions: 6800,
      engagements: 310,
      engagementRate: 0.06,
      avgScore: 81.5,
    },
    {
      date: '2026-12-15',
      posts: 7,
      reach: 10400,
      impressions: 13100,
      engagements: 720,
      engagementRate: 0.069,
      avgScore: 86.2,
    },
    {
      date: '2026-12-18',
      posts: 7,
      reach: 8900,
      impressions: 11300,
      engagements: 550,
      engagementRate: 0.062,
      avgScore: 84.0,
    },
  ],
};

const emptyOverview: InsightsOverview = {
  windowDays: 30,
  timezone: 'Europe/Berlin',
  granularity: 'day',
  generatedAt: NOW,
  sampleSize: 0,
  lowSampleWarning: false,
  postsWithMetrics: 0,
  current: {
    posts: 0,
    postsWithMetrics: 0,
    reach: 0,
    impressions: 0,
    likes: 0,
    comments: 0,
    shares: 0,
    saves: 0,
    clicks: 0,
    engagements: 0,
    engagementRate: 0,
    avgScore: 0,
  },
  previous: {
    posts: 0,
    postsWithMetrics: 0,
    reach: 0,
    impressions: 0,
    likes: 0,
    comments: 0,
    shares: 0,
    saves: 0,
    clicks: 0,
    engagements: 0,
    engagementRate: 0,
    avgScore: 0,
  },
  deltas: {},
  series: [],
};

const sampleBreakdown: InsightsBreakdown = {
  windowDays: 30,
  timezone: 'Europe/Berlin',
  generatedAt: NOW,
  byFormat: [
    {
      format: 'feed_post',
      label: '4:5 Feed-Post',
      model: 'gpt-image-2.6-sunburst',
      posts: 9,
      reach: 14200,
      impressions: 18000,
      engagements: 1020,
      avgScore: 88.4,
      medianScore: 89.2,
      avgEngagementRate: 0.072,
      medianEngagementRate: 0.074,
      avgReach: 1578,
      medianReach: 1520,
    },
    {
      format: 'browser_reel',
      label: 'Live-Chrome-Reel',
      model: 'zenit-browser-reel-v1',
      posts: 4,
      reach: 6200,
      impressions: 7900,
      engagements: 380,
      avgScore: 84.0,
      medianScore: 85.1,
      avgEngagementRate: 0.061,
      medianEngagementRate: 0.063,
      avgReach: 1550,
      medianReach: 1500,
    },
    {
      format: 'motion_reel',
      label: 'Motion-Reel',
      model: 'zenit-reel-v1',
      posts: 2,
      reach: 2400,
      impressions: 3100,
      engagements: 120,
      avgScore: 79.0,
      medianScore: 79.0,
      avgEngagementRate: 0.05,
      medianEngagementRate: 0.05,
      avgReach: 1200,
      medianReach: 1200,
    },
    {
      format: 'text_only',
      label: 'Text-Post',
      posts: 3,
      reach: 1700,
      impressions: 2200,
      engagements: 60,
      avgScore: 68.5,
      medianScore: 67.0,
      avgEngagementRate: 0.035,
      medianEngagementRate: 0.034,
      avgReach: 567,
      medianReach: 550,
    },
  ],
  byPlatform: [
    {
      platform: 'mastodon',
      posts: 10,
      postsWithMetrics: 9,
      reach: 15200,
      impressions: 19400,
      engagements: 1040,
      avgScore: 87.5,
      medianScore: 89.0,
      avgEngagementRate: 0.068,
      medianEngagementRate: 0.071,
      avgReach: 1520,
      medianReach: 1480,
    },
    {
      platform: 'bluesky',
      posts: 8,
      postsWithMetrics: 7,
      reach: 9300,
      impressions: 11800,
      engagements: 540,
      avgScore: 79.8,
      medianScore: 80.5,
      avgEngagementRate: 0.058,
      medianEngagementRate: 0.059,
      avgReach: 1163,
      medianReach: 1120,
    },
  ],
  byHashtag: [
    {
      tag: '##zenitcast',
      posts: 11,
      reach: 16400,
      impressions: 21000,
      totalEngagements: 1120,
      avgScore: 87.1,
      medianScore: 88.5,
      avgEngagementRate: 0.068,
      medianEngagementRate: 0.07,
    },
    {
      tag: '#hosting',
      posts: 6,
      reach: 8100,
      impressions: 10200,
      engagements: 460,
      avgScore: 81.2,
      medianScore: 82.0,
      avgEngagementRate: 0.056,
      medianEngagementRate: 0.057,
    },
    {
      tag: 'gameserver',
      posts: 4,
      reach: 5400,
      impressions: 6900,
      engagements: 390,
      avgScore: 84.5,
      medianScore: 85.0,
      avgEngagementRate: 0.072,
      medianEngagementRate: 0.074,
    },
  ],
  byPillar: [
    {
      pillarId: 'produkt',
      pillarName: 'Produkt-Spotlight',
      posts: 8,
      sharePct: 44.4,
      reach: 12400,
      impressions: 15600,
      engagements: 890,
      avgScore: 88.2,
      medianScore: 89.0,
      avgEngagementRate: 0.072,
      medianEngagementRate: 0.075,
    },
    {
      pillarId: 'architektur',
      pillarName: 'Architektur & Tipps',
      posts: 6,
      sharePct: 33.3,
      reach: 8200,
      impressions: 10500,
      engagements: 510,
      avgScore: 82.6,
      medianScore: 83.0,
      avgEngagementRate: 0.062,
      medianEngagementRate: 0.064,
    },
    {
      pillarId: 'community',
      pillarName: 'Community-Aktionen',
      posts: 4,
      sharePct: 22.2,
      reach: 3900,
      impressions: 5100,
      engagements: 180,
      avgScore: 75.4,
      medianScore: 76.0,
      avgEngagementRate: 0.046,
      medianEngagementRate: 0.045,
    },
  ],
  heatmap: [
    {
      weekday: 2,
      hour: 9,
      posts: 6,
      avgScore: 89.4,
      medianScore: 90.0,
      avgEngagementRate: 0.078,
      avgReach: 2100,
    },
    {
      weekday: 4,
      hour: 17,
      posts: 4,
      avgScore: 83.2,
      medianScore: 84.0,
      avgEngagementRate: 0.062,
      avgReach: 1650,
    },
    {
      weekday: 0,
      hour: 21,
      posts: 2,
      avgScore: 71.0,
      medianScore: 71.0,
      avgEngagementRate: 0.032,
      avgReach: 900,
    },
  ],
  pipelineHealth: {
    totalPublications: 20,
    publishedCount: 18,
    failedCount: 1,
    pendingCount: 1,
    successRate: 0.9,
    errorRate: 0.05,
    avgMediaDurationMs: 4320,
    mediaReadyCount: 16,
    mediaFailedCount: 2,
    mediaCostHints: [
      { provider: 'openai', costHint: 'medium', count: 9 },
      { provider: 'gemini', costHint: 'low', count: 6 },
    ],
    llmTotalCalls: 54,
    llmSuccessRate: 0.963,
    llmAvgDurationMs: 1450,
    llmTotalCharsIn: 142000,
    llmTotalCharsOut: 38500,
  },
};

const emptyBreakdown: InsightsBreakdown = {
  windowDays: 30,
  timezone: 'Europe/Berlin',
  generatedAt: NOW,
  byFormat: [],
  byPlatform: [],
  byHashtag: [],
  byPillar: [],
  heatmap: [],
  pipelineHealth: {
    totalPublications: 0,
    publishedCount: 0,
    failedCount: 0,
    pendingCount: 0,
    successRate: 0,
    errorRate: 0,
    avgMediaDurationMs: 0,
    mediaReadyCount: 0,
    mediaFailedCount: 0,
    mediaCostHints: [],
    llmTotalCalls: 0,
    llmSuccessRate: 0,
    llmAvgDurationMs: 0,
    llmTotalCharsIn: 0,
    llmTotalCharsOut: 0,
  },
};

const sampleRecommendations: InsightsRecommendations = {
  windowDays: 30,
  generatedAt: NOW,
  sampleSize: 18,
  minRecommendedSample: 5,
  lowSampleWarning: false,
  items: [
    {
      id: 'rec-1',
      category: 'format',
      severity: 'success',
      title: '4:5 Feed-Post erzielt höchste Median-Engagement-Rate',
      detail: '4:5 Feed-Posts liegen mit 7,4 % Median-Engagement klar vor reinen Text-Posts.',
      metric: '7,4 % Median',
      sampleSize: 9,
    },
    {
      id: 'rec-2',
      category: 'timing',
      severity: 'warning',
      title: 'Sonntagabend schwächer ausgelastet',
      detail: 'Veröffentlichungen am Sonntag zwischen 20 und 24 Uhr bleiben hinter dem Median.',
      metric: '3,2 % Engagement',
      sampleSize: 2,
    },
  ],
  topPosts: [
    {
      publicationId: 'pub-top-1',
      draftId: 'draft-top-1',
      platform: 'mastodon',
      externalUrl: 'https://mastodon.example/@zenitcast/1',
      publishedAt: '2026-12-15T09:00:00Z',
      fetchedAt: '2026-12-18T11:30:00Z',
      textSnippet: 'Top-Beitrag: Neue KI-Workflows mit 4:5 Social-Cards.',
      mediaKind: 'image',
      format: 'feed_post',
      formatLabel: '4:5 Feed-Post',
      pillarId: 'produkt',
      pillarName: 'Produkt-Spotlight',
      provider: 'openai',
      model: 'gpt-image-2.6-sunburst',
      hashtags: ['zenitcast', 'ki'],
      impressions: 5200,
      reach: 4100,
      likes: 210,
      shares: 48,
      comments: 29,
      saves: 64,
      clicks: 95,
      score: 94.5,
      engagementRate: 0.078,
    },
  ],
  flopPosts: [
    {
      publicationId: 'pub-flop-1',
      draftId: 'draft-flop-1',
      platform: 'bluesky',
      externalUrl: 'javascript:alert(1)',
      publishedAt: '2026-12-11T21:00:00Z',
      fetchedAt: '2026-12-18T11:00:00Z',
      textSnippet: 'Flop-Beitrag: Kurzer Text-Hinweis ohne Bild.',
      mediaKind: 'none',
      format: 'text_only',
      formatLabel: 'Text-Post',
      pillarId: 'community',
      pillarName: 'Community-Aktionen',
      hashtags: [],
      impressions: 820,
      reach: 620,
      likes: 9,
      shares: 1,
      comments: 1,
      saves: 2,
      clicks: 3,
      score: 42.0,
      engagementRate: 0.026,
    },
  ],
  anomalies: [
    {
      publicationId: 'pub-top-1',
      draftId: 'draft-top-1',
      platform: 'mastodon',
      format: 'feed_post',
      textSnippet: 'Top-Beitrag: Neue KI-Workflows mit 4:5 Social-Cards.',
      direction: 'high',
      score: 94.5,
      medianScore: 76.0,
      ratio: 1.24,
      publishedAt: '2026-12-15T09:00:00Z',
    },
    {
      publicationId: 'pub-flop-1',
      draftId: 'draft-flop-1',
      platform: 'bluesky',
      format: 'text_only',
      textSnippet: 'Flop-Beitrag: Kurzer Text-Hinweis ohne Bild.',
      direction: 'low',
      score: 42.0,
      medianScore: 76.0,
      ratio: 0.55,
      publishedAt: '2026-12-11T21:00:00Z',
    },
  ],
};

const emptyRecommendations: InsightsRecommendations = {
  windowDays: 30,
  generatedAt: NOW,
  sampleSize: 0,
  minRecommendedSample: 5,
  lowSampleWarning: false,
  items: [],
  topPosts: [],
  flopPosts: [],
  anomalies: [],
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
    overview?: InsightsOverview;
    breakdown?: InsightsBreakdown;
    recommendations?: InsightsRecommendations;
    autopilot?: AutopilotStatus;
    routes?: Record<string, Responder>;
  } = {},
) {
  const fake = fakeFetch({
    'GET /api/platforms': () => jsonResponse(samplePlatforms),
    'GET /api/insights/overview': (req) => {
      const url = new URL(req.url, 'http://localhost');
      const days = Number(url.searchParams.get('days') ?? 30);
      const platform = url.searchParams.get('platform') ?? undefined;
      return jsonResponse({ ...(options.overview ?? sampleOverview), windowDays: days, platform });
    },
    'GET /api/insights/breakdown': (req) => {
      const url = new URL(req.url, 'http://localhost');
      const days = Number(url.searchParams.get('days') ?? 30);
      const platform = url.searchParams.get('platform') ?? undefined;
      return jsonResponse({
        ...(options.breakdown ?? sampleBreakdown),
        windowDays: days,
        platform,
      });
    },
    'GET /api/insights/recommendations': (req) => {
      const url = new URL(req.url, 'http://localhost');
      const days = Number(url.searchParams.get('days') ?? 30);
      const platform = url.searchParams.get('platform') ?? undefined;
      return jsonResponse({
        ...(options.recommendations ?? sampleRecommendations),
        windowDays: days,
        platform,
      });
    },
    'GET /api/insights/export': (req) => {
      const url = new URL(req.url, 'http://localhost');
      const format = url.searchParams.get('format') === 'json' ? 'json' : 'csv';
      if (format === 'json') {
        return new Response(JSON.stringify({ ok: true, format: 'json' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json; charset=utf-8' },
        });
      }
      return new Response('\uFEFFSektion;Bezeichnung\r\nÜbersicht;30T\r\n', {
        status: 200,
        headers: { 'Content-Type': 'text/csv; charset=utf-8' },
      });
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

function findTableByCaption(el: HTMLElement, captionPart: string): HTMLTableElement {
  const table = [...el.querySelectorAll('table')].find((t) =>
    t.querySelector('caption')?.textContent?.includes(captionPart),
  );
  if (!table) {
    throw new Error(`Table not found for caption: ${captionPart}`);
  }
  return table;
}

describe('InsightsPage', () => {
  it('renders KPI overview, data freshness, SVG trend, format/platform/hashtag/pillar breakdowns, heatmap, pipeline health, recommendations and autopilot without NG0956', async () => {
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      const { el } = await setup();
      const text = el.textContent ?? '';

      // KPI strip, period-over-period deltas & data freshness
      const kpi = el.querySelector('section[aria-label="Kennzahlen-Übersicht"]');
      expect(kpi?.textContent).toContain('Reichweite');
      expect(kpi?.textContent).toContain('24.500');
      expect(kpi?.textContent).toContain('+20,1\u00a0%');
      expect(kpi?.textContent).toContain('Engagement-Rate');
      expect(kpi?.textContent).toContain('6,5\u00a0%');
      expect(kpi?.textContent).toContain('+1,3\u00a0Pp');
      expect(kpi?.textContent).toContain('142 Saves');
      expect(kpi?.textContent).toContain('Veröffentlichte Beiträge');
      expect(kpi?.textContent).toContain('18');
      expect(kpi?.textContent).toContain('Top-Format');
      expect(kpi?.textContent).toContain('4:5 Feed-Post');
      expect(kpi?.textContent).toContain('Median 7,4\u00a0%');
      expect(kpi?.textContent).toContain('16 von 18 Beiträgen mit Kennzahlen');
      expect(kpi?.textContent).toContain('Letzter Abruf:');
      expect(kpi?.querySelector('time[datetime="2026-12-18T11:30:00Z"]')).toBeTruthy();

      // Duplicate autopilot-heading ID is cleaned up
      expect(el.querySelector('#autopilot-heading')).toBeNull();
      expect(el.querySelector('section[aria-label="Täglicher Post (Autopilot)"]')).toBeTruthy();

      // Low sample warning hidden when sample >= 5 and lowSampleWarning is false
      expect(text).not.toContain('Kleine Stichprobe');

      // SVG Trend chart
      const svg = el.querySelector('svg[role="img"]');
      expect(svg).toBeTruthy();
      expect(svg?.querySelector('title')?.textContent).toContain('Reichweite und Engagement-Rate');
      expect(svg?.querySelectorAll('rect.insights-svg-bar').length).toBe(3);
      expect(svg?.querySelector('polyline.insights-svg-line')).toBeTruthy();
      expect(svg?.querySelectorAll('circle.insights-svg-dot').length).toBe(3);
      expect(svg?.querySelector('line.insights-svg-grid')?.getAttribute('x2')).toBe('568');

      // Format comparison
      expect(text).toContain('Format-Vergleich');
      expect(text).toContain('Live-Chrome-Reel');
      expect(text).toContain('Motion-Reel');
      expect(text).toContain('Text-Post');
      expect(text).toContain('zenit-browser-reel-v1');

      // Platform & Hashtag comparisons
      expect(text).toContain('Plattform-Vergleich');
      expect(text).toContain('Top-Hashtags');
      expect(text).toContain('#zenitcast');
      expect(text).not.toContain('##zenitcast');
      expect(text).toContain('#hosting');
      expect(text).toContain('#gameserver');

      // Pillar table
      expect(text).toContain('Pillar-Performance');
      expect(text).toContain('Produkt-Spotlight');
      expect(text).toContain('Architektur & Tipps');
      expect(text).toContain('44,4\u00a0%');

      // Heatmap (7 weekdays x 6 time blocks = 42 cells)
      const heatmapGrid = el.querySelector('[role="grid"]');
      expect(heatmapGrid).toBeTruthy();
      const cells = [...el.querySelectorAll('.insights-heatmap-cell')];
      expect(cells.length).toBe(42);
      const bestCell = el.querySelector('.insights-heatmap-cell[data-best="true"]');
      expect(bestCell).toBeTruthy();
      expect(bestCell?.getAttribute('data-level')).toBe('4');
      expect(bestCell?.getAttribute('tabindex')).toBe('0');
      expect(bestCell?.querySelector('.z-visually-hidden')?.textContent).toContain(
        'Dienstag, 08–12 Uhr',
      );
      expect(text).toContain('Bestes Zeitfenster');

      // Pipeline & Production Health (separate section)
      const pipeline = el.querySelector('section[aria-label="Pipeline- und Produktions-Gesundheit"]');
      expect(pipeline).toBeTruthy();
      expect(pipeline?.textContent).toContain('90,0\u00a0%');
      expect(pipeline?.textContent).toContain('5,0\u00a0%');
      expect(pipeline?.textContent).toContain('4,3\u00a0s');
      expect(pipeline?.textContent).toContain('96,3\u00a0%');
      expect(pipeline?.textContent).toContain('openai: medium (9)');
      expect(pipeline?.textContent).toContain('gemini: low (6)');

      // Recommendations & Anomalies
      expect(text).toContain('4:5 Feed-Post erzielt höchste Median-Engagement-Rate');
      expect(text).toContain('Ausreißer & Anomalien');
      expect(text).toContain('Positiv');
      expect(text).toContain('Negativ');
      expect(text).toContain('1,2×');

      // Top posts & safe external link
      expect(text).toContain('Top-Beitrag: Neue KI-Workflows');
      const reviewLink = el.querySelector('a[href="/review/draft-top-1"]');
      expect(reviewLink).toBeTruthy();
      const externalLink = el.querySelector('a[href="https://mastodon.example/@zenitcast/1"]');
      expect(externalLink?.getAttribute('rel')).toBe('noopener noreferrer');

      // Autopilot preserved
      expect(text).toContain('Aktiv');
      expect(text).toContain('08:30 (Europe/Berlin)');
      expect(text).toContain('Auto-Freigabe: Aus (Sicher)');

      const ng0956 = warnSpy.mock.calls.filter((args) =>
        args.some((a) => String(a).includes('NG0956')),
      );
      expect(ng0956).toEqual([]);
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('sorts Plattform-Vergleich and Top-Hashtags tables using .z-table__sort and normalizes # prefixes', async () => {
    const { fixture, el } = await setup();

    // Plattform-Vergleich
    const platformTable = findTableByCaption(el, 'Performance nach Plattform');
    const platformRows = () =>
      [...platformTable.querySelectorAll('tbody tr th[scope="row"]')].map((c) =>
        c.textContent?.trim(),
      );
    expect(platformRows()[0]).toContain('Mastodon');
    expect(platformRows()[0]).toContain('9/10 erfasst');
    expect(platformRows()[1]).toContain('Bluesky');
    expect(platformTable.querySelectorAll('button.z-table__sort').length).toBe(6);

    const platNameTh = [...platformTable.querySelectorAll('thead th')].find((th) =>
      th.textContent?.includes('Plattform'),
    )!;
    (platNameTh.querySelector('button.z-table__sort') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(platNameTh.getAttribute('aria-sort')).toBe('ascending');
    expect(platformRows()[0]).toContain('Bluesky');
    expect(platformRows()[1]).toContain('Mastodon');

    // Top-Hashtags
    const hashtagTable = findTableByCaption(el, 'erfolgreichste Hashtags');
    const hashtagRows = () =>
      [...hashtagTable.querySelectorAll('tbody tr th[scope="row"]')].map((c) =>
        c.textContent?.trim(),
      );
    // Default sort: medianScore desc -> #zenitcast (88.5), #gameserver (85.0), #hosting (82.0)
    expect(hashtagRows()).toEqual(['#zenitcast', '#gameserver', '#hosting']);
    // totalEngagements fallback rendered for #zenitcast
    expect(hashtagTable.textContent).toContain('1.120');

    const engTh = [...hashtagTable.querySelectorAll('thead th')].find((th) =>
      th.textContent?.includes('Interaktionen'),
    )!;
    (engTh.querySelector('button.z-table__sort') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(engTh.getAttribute('aria-sort')).toBe('descending');
    expect(hashtagRows()).toEqual(['#zenitcast', '#hosting', '#gameserver']);

    const tagTh = [...hashtagTable.querySelectorAll('thead th')].find((th) =>
      th.textContent?.includes('Hashtag'),
    )!;
    (tagTh.querySelector('button.z-table__sort') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(tagTh.getAttribute('aria-sort')).toBe('ascending');
    expect(hashtagRows()).toEqual(['#gameserver', '#hosting', '#zenitcast']);

    // Empty state for byPlatform / byHashtag when breakdown has format data but empty platform/hashtag arrays
    TestBed.resetTestingModule();
    const emptySub = await setup({
      breakdown: { ...sampleBreakdown, byPlatform: [], byHashtag: [] },
    });
    expect(emptySub.el.textContent).toContain('Noch keine Plattform-Daten im gewählten Zeitraum.');
    expect(emptySub.el.textContent).toContain('Noch keine Hashtag-Daten im gewählten Zeitraum.');
  });

  it('shows info alert when posts exist without metrics (postsWithMetrics === 0) and hides sync CTA for REVIEWER', async () => {
    const noMetricsOverview: InsightsOverview = {
      ...sampleOverview,
      postsWithMetrics: 0,
      lastMetricFetchedAt: undefined,
      current: { ...sampleOverview.current, posts: 5, postsWithMetrics: 0 },
    };

    const ed = await setup({ overview: noMetricsOverview, user: editor });
    expect(ed.el.textContent).toContain('0 von 5 Beiträgen mit Kennzahlen');
    expect(ed.el.textContent).toContain('Noch keine Plattform-Kennzahlen erfasst');
    expect(findButton(ed.el, 'Kennzahlen jetzt synchronisieren')).toBeTruthy();

    TestBed.resetTestingModule();
    const rev = await setup({ overview: noMetricsOverview, user: reviewer });
    expect(rev.el.textContent).toContain('0 von 5 Beiträgen mit Kennzahlen');
    expect(rev.el.textContent).toContain('Noch keine Plattform-Kennzahlen erfasst');
    expect(
      [...rev.el.querySelectorAll('button')].some((b) =>
        b.textContent?.includes('synchronisieren'),
      ),
    ).toBe(false);
  });

  it('triggers POST /api/insights/sync for EDITOR, reloads data on success, handles 429/409/503 gently, and hides button for REVIEWER', async () => {
    const syncRes: InsightsSyncResult = {
      checked: 7,
      stored: 5,
      skipped: 2,
      errors: 0,
      durationMs: 420,
      syncedAt: NOW,
    };
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'POST /api/insights/sync': () => jsonResponse(syncRes),
      },
    });

    const initialOverviewCalls = requests.filter((r) =>
      r.url.startsWith('/api/insights/overview'),
    ).length;

    findButton(el, 'Kennzahlen synchronisieren').click();
    await settle(fixture);

    expect(requests.some((r) => r.method === 'POST' && r.url === '/api/insights/sync')).toBe(true);
    expect(toast.success).toHaveBeenCalledWith(
      'Kennzahlen synchronisiert: 5 aktualisiert (7 geprüft).',
    );
    expect(
      requests.filter((r) => r.url.startsWith('/api/insights/overview')).length,
    ).toBeGreaterThan(initialOverviewCalls);

    // 429 Cooldown -> gentle info toast, not error
    TestBed.resetTestingModule();
    const r429 = await setup({
      routes: {
        'POST /api/insights/sync': () =>
          jsonResponse({ error: { code: 'rate_limited', message: 'Cooldown aktiv' } }, 429),
      },
    });
    findButton(r429.el, 'Kennzahlen synchronisieren').click();
    await settle(r429.fixture);
    expect(r429.toast.info).toHaveBeenCalledWith(
      expect.stringContaining('Synchronisierung kurz pausiert'),
    );
    expect(r429.toast.error).not.toHaveBeenCalled();

    // 409 Already running -> gentle info toast, not error
    TestBed.resetTestingModule();
    const r409 = await setup({
      routes: {
        'POST /api/insights/sync': () =>
          jsonResponse({ error: { code: 'already_running', message: 'Läuft bereits' } }, 409),
      },
    });
    findButton(r409.el, 'Kennzahlen synchronisieren').click();
    await settle(r409.fixture);
    expect(r409.toast.info).toHaveBeenCalledWith(
      expect.stringContaining('läuft bereits'),
    );
    expect(r409.toast.error).not.toHaveBeenCalled();

    // 503 Unavailable -> warning toast, not error
    TestBed.resetTestingModule();
    const r503 = await setup({
      routes: {
        'POST /api/insights/sync': () =>
          jsonResponse({ error: { code: 'unavailable', message: 'Nicht aktiv' } }, 503),
      },
    });
    findButton(r503.el, 'Kennzahlen synchronisieren').click();
    await settle(r503.fixture);
    expect(r503.toast.show).toHaveBeenCalledWith(
      expect.stringContaining('nicht verfügbar'),
      { status: 'warning' },
    );
    expect(r503.toast.error).not.toHaveBeenCalled();

    // REVIEWER cannot see the sync button
    TestBed.resetTestingModule();
    const rev = await setup({ user: reviewer });
    expect(
      [...rev.el.querySelectorAll('button')].some((b) =>
        b.textContent?.includes('Kennzahlen synchronisieren'),
      ),
    ).toBe(false);
  });

  it('supports keyboard arrow/Home/End navigation in the heatmap and updates aria-live detail text', async () => {
    const { fixture, el } = await setup();
    const bestCell = el.querySelector<HTMLElement>('.insights-heatmap-cell[data-best="true"]')!;
    // Tuesday (row 1), 08–12 (col 2)
    expect(bestCell.getAttribute('data-cell-pos')).toBe('1-2');
    expect(bestCell.getAttribute('tabindex')).toBe('0');

    const detail = el.querySelector<HTMLElement>('.insights-heatmap-detail')!;
    expect(detail.getAttribute('aria-live')).toBe('polite');
    expect(detail.textContent).toContain('Dienstag, 08–12 Uhr');

    // ArrowRight -> Tuesday 12–16 (1-3)
    bestCell.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
    fixture.detectChanges();
    const rightCell = el.querySelector<HTMLElement>('[data-cell-pos="1-3"]')!;
    expect(rightCell.getAttribute('tabindex')).toBe('0');
    expect(bestCell.getAttribute('tabindex')).toBe('-1');
    expect(detail.textContent).toContain('Dienstag, 12–16 Uhr');

    // ArrowDown -> Wednesday 12–16 (2-3)
    rightCell.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
    fixture.detectChanges();
    const downCell = el.querySelector<HTMLElement>('[data-cell-pos="2-3"]')!;
    expect(downCell.getAttribute('tabindex')).toBe('0');
    expect(detail.textContent).toContain('Mittwoch, 12–16 Uhr');

    // Home -> Wednesday 00–04 (2-0)
    downCell.dispatchEvent(new KeyboardEvent('keydown', { key: 'Home', bubbles: true }));
    fixture.detectChanges();
    const homeCell = el.querySelector<HTMLElement>('[data-cell-pos="2-0"]')!;
    expect(homeCell.getAttribute('tabindex')).toBe('0');
    expect(detail.textContent).toContain('Mittwoch, 00–04 Uhr');

    // End -> Wednesday 20–24 (2-5)
    homeCell.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
    fixture.detectChanges();
    const endCell = el.querySelector<HTMLElement>('[data-cell-pos="2-5"]')!;
    expect(endCell.getAttribute('tabindex')).toBe('0');
    expect(detail.textContent).toContain('Mittwoch, 20–24 Uhr');

    // ArrowUp -> Tuesday 20–24 (1-5) and ArrowLeft -> Tuesday 16–20 (1-4)
    endCell.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }));
    fixture.detectChanges();
    const upCell = el.querySelector<HTMLElement>('[data-cell-pos="1-5"]')!;
    expect(upCell.getAttribute('tabindex')).toBe('0');

    upCell.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
    fixture.detectChanges();
    const leftCell = el.querySelector<HTMLElement>('[data-cell-pos="1-4"]')!;
    expect(leftCell.getAttribute('tabindex')).toBe('0');
    expect(detail.textContent).toContain('Dienstag, 16–20 Uhr');
  });

  it('shows zero-reach status in trend chart, compacts narrow X-labels to max 4, and supports keyboard point inspection', async () => {
    const zeroReachOverview: InsightsOverview = {
      ...sampleOverview,
      current: { ...sampleOverview.current, reach: 0 },
      series: [
        { date: '2026-12-10', posts: 1, reach: 0, impressions: 0, engagements: 10, engagementRate: 0.04, avgScore: 70 },
        { date: '2026-12-11', posts: 2, reach: 0, impressions: 0, engagements: 22, engagementRate: 0.06, avgScore: 75 },
        { date: '2026-12-12', posts: 1, reach: 0, impressions: 0, engagements: 15, engagementRate: 0.05, avgScore: 72 },
        { date: '2026-12-13', posts: 3, reach: 0, impressions: 0, engagements: 35, engagementRate: 0.08, avgScore: 82 },
        { date: '2026-12-14', posts: 2, reach: 0, impressions: 0, engagements: 18, engagementRate: 0.045, avgScore: 74 },
        { date: '2026-12-15', posts: 1, reach: 0, impressions: 0, engagements: 12, engagementRate: 0.035, avgScore: 68 },
      ],
    };
    const { fixture, el } = await setup({ overview: zeroReachOverview });

    expect(el.textContent).toContain('Keine Reichweiten-Daten im Zeitraum gemeldet');
    expect(el.querySelectorAll('.insights-svg-x-narrow text').length).toBeLessThanOrEqual(4);
    expect(el.querySelectorAll('.insights-svg-x-wide text').length).toBe(6);

    const detail = el.querySelector<HTMLElement>('.insights-trend-detail')!;
    expect(detail.getAttribute('aria-live')).toBe('polite');
    // Peak by engagementRate when reach == 0 is index 3 (2026-12-13)
    const activeBtn = el.querySelector<HTMLButtonElement>('button[data-point-idx="3"]')!;
    expect(activeBtn.getAttribute('aria-pressed')).toBe('true');
    expect(detail.textContent).toContain('13.12.2026');

    activeBtn.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
    fixture.detectChanges();
    expect(el.querySelector('button[data-point-idx="4"]')?.getAttribute('aria-pressed')).toBe('true');
    expect(detail.textContent).toContain('14.12.2026');
  });

  it('reloads overview, breakdown and recommendations when window (7T/30T/90T/1J) or platform changes and resets to 30T', async () => {
    const { fixture, el, requests } = await setup();
    expect(requests.some((r) => r.url === '/api/insights/overview?days=30')).toBe(true);
    expect(requests.some((r) => r.url === '/api/insights/breakdown?days=30')).toBe(true);
    expect(requests.some((r) => r.url === '/api/insights/recommendations?days=30')).toBe(true);

    const filterGroup = el.querySelector('[role="group"][aria-label="Insights filtern"]')!;
    for (const [label, expectedDays] of [
      ['7T', '7'],
      ['90T', '90'],
      ['1J', '365'],
    ] as const) {
      const btn = [...filterGroup.querySelectorAll('z-segment button')].find(
        (b) => b.textContent?.trim() === label,
      ) as HTMLButtonElement | undefined;
      expect(btn).toBeTruthy();
      btn?.click();
      await settle(fixture);
      expect(
        requests.some((r) => r.url === `/api/insights/overview?days=${expectedDays}`),
      ).toBe(true);
      expect(
        requests.some((r) => r.url === `/api/insights/breakdown?days=${expectedDays}`),
      ).toBe(true);
      expect(
        requests.some((r) => r.url === `/api/insights/recommendations?days=${expectedDays}`),
      ).toBe(true);
    }

    const select = el.querySelector('#insights-platform') as HTMLSelectElement;
    select.value = 'mastodon';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);

    expect(
      requests.some((r) => r.url === '/api/insights/overview?days=365&platform=mastodon'),
    ).toBe(true);

    // Reset back to default (30T, all platforms)
    findButton(el, 'Zurücksetzen').click();
    await settle(fixture);
    const lastOverview = requests.filter((r) => r.url.startsWith('/api/insights/overview')).at(-1);
    expect(lastOverview?.url).toBe('/api/insights/overview?days=30');
  });

  it('sorts the Pillar Performance table and updates aria-sort attributes accurately', async () => {
    const { fixture, el } = await setup();
    const table = findTableByCaption(el, 'Content-Pillar');

    const rowNames = () =>
      [...table.querySelectorAll('tbody tr th[scope="row"]')].map((c) => c.textContent?.trim());

    // Default sort: reach descending
    const reachTh = [...table.querySelectorAll('thead th')].find((th) =>
      th.textContent?.includes('Reichweite'),
    )!;
    expect(reachTh.getAttribute('aria-sort')).toBe('descending');
    expect(rowNames()).toEqual(['Produkt-Spotlight', 'Architektur & Tipps', 'Community-Aktionen']);

    // Click Reichweite again -> ascending
    (reachTh.querySelector('button.z-table__sort') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(reachTh.getAttribute('aria-sort')).toBe('ascending');
    expect(rowNames()).toEqual(['Community-Aktionen', 'Architektur & Tipps', 'Produkt-Spotlight']);

    // Click Pillar header -> alphabetical ascending (German locale)
    const pillarTh = [...table.querySelectorAll('thead th')].find((th) =>
      th.textContent?.trim().startsWith('Pillar'),
    )!;
    (pillarTh.querySelector('button.z-table__sort') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(pillarTh.getAttribute('aria-sort')).toBe('ascending');
    expect(reachTh.getAttribute('aria-sort')).toBe('none');
    expect(rowNames()).toEqual(['Architektur & Tipps', 'Community-Aktionen', 'Produkt-Spotlight']);

    // Click Median Engagement -> descending
    const medianTh = [...table.querySelectorAll('thead th')].find((th) =>
      th.textContent?.includes('Median Engagement'),
    )!;
    (medianTh.querySelector('button.z-table__sort') as HTMLButtonElement).click();
    fixture.detectChanges();
    expect(medianTh.getAttribute('aria-sort')).toBe('descending');
    expect(rowNames()).toEqual(['Produkt-Spotlight', 'Architektur & Tipps', 'Community-Aktionen']);
  });

  it('switches between Top-Beiträge and Flop-Beiträge and filters unsafe external URLs', async () => {
    const { fixture, el } = await setup();
    expect(el.textContent).toContain('Top-Beitrag: Neue KI-Workflows');
    expect(el.querySelector('a[href="https://mastodon.example/@zenitcast/1"]')).toBeTruthy();

    const flopBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.trim().includes('Flop-Beiträge'),
    ) as HTMLButtonElement | undefined;
    expect(flopBtn).toBeTruthy();
    flopBtn?.click();
    fixture.detectChanges();

    expect(el.textContent).toContain('Flop-Beitrag: Kurzer Text-Hinweis ohne Bild.');
    expect(el.querySelector('a[href="/review/draft-flop-1"]')).toBeTruthy();
    expect(el.querySelector('a[href^="javascript:"]')).toBeNull();
  });

  it('shows Low-Sample warning when sampleSize < 5 or lowSampleWarning is true', async () => {
    const lowOverview: InsightsOverview = {
      ...sampleOverview,
      sampleSize: 3,
      lowSampleWarning: true,
      current: { ...sampleOverview.current, posts: 3 },
    };
    const { el } = await setup({ overview: lowOverview });
    const alert = el.querySelector('z-alert[status="warning"]');
    expect(alert).toBeTruthy();
    expect(alert?.textContent).toContain('Kleine Stichprobe (n = 3)');
  });

  it('renders clean empty state and disables export buttons when 0 posts exist', async () => {
    const { el } = await setup({
      overview: emptyOverview,
      breakdown: emptyBreakdown,
      recommendations: emptyRecommendations,
      autopilot: { ...sampleAutopilot, enabled: false, autoApprove: true, recentRuns: [] },
    });
    const text = el.textContent ?? '';
    expect(text).toContain('Noch keine veröffentlichten Beiträge im gewählten Zeitraum');
    expect(text).toContain('90 Tage anzeigen');
    expect(text).toContain('Noch keine Autopilot-Läufe');
    expect(text).toContain('Pausiert');
    expect(text).toContain('Auto-Freigabe: An');

    expect(findButton(el, 'CSV exportieren').disabled).toBe(true);
    expect(findButton(el, 'JSON exportieren').disabled).toBe(true);
  });

  it('exports CSV and JSON via /api/insights/export with proper filenames, objectURL cleanup and toast feedback', async () => {
    const capturedDownloads: string[] = [];
    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:insights-export');
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      capturedDownloads.push(this.download);
    });
    try {
      const { fixture, el, requests, toast } = await setup();

      findButton(el, 'CSV exportieren').click();
      await settle(fixture);
      expect(requests.some((r) => r.url === '/api/insights/export?format=csv&days=30')).toBe(true);
      expect(capturedDownloads[0]).toBe('insights-30d.csv');
      expect(toast.success).toHaveBeenCalledWith('Insights als CSV exportiert.');

      // Switch platform to mastodon and export JSON
      const select = el.querySelector('#insights-platform') as HTMLSelectElement;
      select.value = 'mastodon';
      select.dispatchEvent(new Event('change'));
      await settle(fixture);

      vi.useFakeTimers();
      try {
        findButton(el, 'JSON exportieren').click();
        await vi.advanceTimersByTimeAsync(1000);
        fixture.detectChanges();
        expect(
          requests.some(
            (r) => r.url === '/api/insights/export?format=json&days=30&platform=mastodon',
          ),
        ).toBe(true);
        expect(capturedDownloads[1]).toBe('insights-30d-mastodon.json');
        expect(toast.success).toHaveBeenCalledWith('Insights als JSON exportiert.');
        expect(revokeUrl).toHaveBeenCalledWith('blob:insights-export');
      } finally {
        vi.useRealTimers();
      }
    } finally {
      createUrl.mockRestore();
      revokeUrl.mockRestore();
      clickSpy.mockRestore();
    }
  });

  it('shows toast error when export endpoint returns an error', async () => {
    const { fixture, el, toast } = await setup({
      routes: {
        'GET /api/insights/export': () =>
          jsonResponse({ error: { code: 'export_failed', message: 'Export nicht verfügbar.' } }, 500),
      },
    });
    findButton(el, 'CSV exportieren').click();
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith('Export nicht verfügbar.');
  });

  it('handles zero, NaN, and Infinity values safely across overview, platforms, hashtags, trend and heatmap', async () => {
    const edgeOverview: InsightsOverview = {
      ...sampleOverview,
      postsWithMetrics: Number.NaN,
      current: {
        posts: 2,
        postsWithMetrics: Number.POSITIVE_INFINITY,
        reach: Number.NaN,
        impressions: Number.POSITIVE_INFINITY,
        likes: 0,
        comments: 0,
        shares: 0,
        saves: Number.NaN,
        clicks: 0,
        engagements: 0,
        engagementRate: Number.NaN,
        avgScore: Number.POSITIVE_INFINITY,
      },
      deltas: {
        reachPct: Number.NaN,
        engagementRatePp: Number.POSITIVE_INFINITY,
      },
      series: [
        {
          date: '2026-12-15',
          posts: 2,
          reach: Number.NaN,
          impressions: Number.POSITIVE_INFINITY,
          engagements: 0,
          engagementRate: Number.NaN,
          avgScore: Number.NaN,
        },
      ],
    };
    const edgeBreakdown: InsightsBreakdown = {
      ...sampleBreakdown,
      byPlatform: [
        {
          platform: 'mastodon',
          posts: 2,
          postsWithMetrics: Number.NaN,
          reach: Number.NaN,
          impressions: Number.POSITIVE_INFINITY,
          engagements: Number.NaN,
          avgScore: Number.NaN,
          medianScore: Number.POSITIVE_INFINITY,
          avgEngagementRate: Number.NaN,
          medianEngagementRate: Number.NEGATIVE_INFINITY,
          avgReach: Number.NaN,
          medianReach: Number.POSITIVE_INFINITY,
        },
      ],
      byHashtag: [
        {
          tag: '###',
          posts: 1,
          reach: Number.NaN,
          engagements: Number.POSITIVE_INFINITY,
          avgScore: Number.NaN,
          medianScore: Number.NaN,
          medianEngagementRate: Number.POSITIVE_INFINITY,
        },
      ],
      heatmap: [
        {
          weekday: 1,
          hour: 10,
          posts: 2,
          avgScore: Number.NaN,
          medianScore: Number.POSITIVE_INFINITY,
          avgEngagementRate: Number.NaN,
          avgReach: Number.POSITIVE_INFINITY,
        },
      ],
    };
    const { el } = await setup({ overview: edgeOverview, breakdown: edgeBreakdown });
    const text = el.textContent ?? '';
    expect(text).not.toContain('NaN');
    expect(text).not.toContain('Infinity');
    expect(text).not.toContain('∞');
  });

  it('triggers autopilot manually with exact payload for EDITOR, blocks duplicate submissions, and hides form for REVIEWER', async () => {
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

    const presetBtn = findButton(el, 'Produkt-Spotlight');
    presetBtn.click();
    fixture.detectChanges();
    const topicInput = el.querySelector('#autopilot-topic') as HTMLInputElement;
    expect(topicInput.value).toContain('Produkt-Spotlight');

    topicInput.value = 'Winter-Release Tipps';
    topicInput.dispatchEvent(new Event('input'));

    const mediaSelect = el.querySelector('#autopilot-media-kind') as HTMLSelectElement;
    mediaSelect.value = 'video';
    mediaSelect.dispatchEvent(new Event('change'));

    const toggles = [...el.querySelectorAll('z-toggle input[role="switch"]')] as HTMLInputElement[];
    expect(toggles.length).toBe(2);
    toggles[0].click();
    toggles[1].click();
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

    // Verify REVIEWER sees read-only autopilot
    TestBed.resetTestingModule();
    const rev = await setup({ user: reviewer });
    expect(rev.el.querySelector('#autopilot-topic')).toBeNull();
    expect(rev.el.textContent).not.toContain('Täglichen Post jetzt erzeugen');
    expect(rev.el.textContent).toContain('Auto-Freigabe: Aus (Sicher)');
  });

  it('renders community overview panel when available and degrades gracefully otherwise', async () => {
    const plain = await setup();
    expect(plain.el.querySelector('section[aria-label="Community-Engagement"]')).toBeNull();

    TestBed.resetTestingModule();
    const { el } = await setup({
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
    expect(section?.textContent).toContain('85,0\u00a0%');
    expect(section?.textContent).toContain('DM gesendet');
    expect(el.querySelector('a[href="/review/draft-123"]')?.textContent).toContain('Entwurf prüfen');
    expect(el.textContent).toContain('2 Medien');
  });

  it('shows load errors with retry for insights and autopilot endpoints', async () => {
    let overviewCalls = 0;
    let autopilotCalls = 0;
    const { fixture, el } = await setup({
      routes: {
        'GET /api/insights/overview': () => {
          overviewCalls++;
          return overviewCalls === 1
            ? jsonResponse({ error: { code: 'internal', message: 'Insights offline.' } }, 500)
            : jsonResponse(sampleOverview);
        },
        'GET /api/autopilot/status': () => {
          autopilotCalls++;
          return autopilotCalls === 1
            ? jsonResponse({ error: { code: 'internal', message: 'Autopilot offline.' } }, 500)
            : jsonResponse(sampleAutopilot);
        },
      },
    });
    expect(el.textContent).toContain('Die Insights-Übersicht konnte nicht geladen werden');
    expect(el.textContent).toContain('Der Autopilot-Status konnte nicht geladen werden');

    const retryButtons = [...el.querySelectorAll('app-load-error button')] as HTMLButtonElement[];
    expect(retryButtons.length).toBe(2);
    retryButtons[0].click();
    retryButtons[1].click();
    await settle(fixture);

    expect(overviewCalls).toBe(2);
    expect(autopilotCalls).toBe(2);
    expect(el.textContent).toContain('Reichweite & Engagement-Verlauf');
  });
});
