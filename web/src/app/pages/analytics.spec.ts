import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { PerformanceReport } from '../core/models';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import {
  AnalyticsPage,
  formatEngagementRate,
  formatPostingSlot,
  formatScore,
  isSafeExternalUrl,
} from './analytics';

const REPORT: PerformanceReport = {
  windowDays: 30,
  platform: '',
  generatedAt: '2026-12-12T10:00:00Z',
  summary: {
    totalPosts: 12,
    totalImpressions: 24500,
    totalLikes: 980,
    totalComments: 120,
    totalShares: 95,
    totalClicks: 410,
    avgEngagementRate: 4.9,
  },
  byPlatform: [
    {
      platform: 'youtube',
      posts: 5,
      impressions: 15000,
      likes: 650,
      comments: 80,
      shares: 60,
      clicks: 240,
      avgScore: 88.4,
      avgEngagementRate: 5.3,
    },
    {
      platform: 'mastodon',
      posts: 7,
      impressions: 9500,
      likes: 330,
      comments: 40,
      shares: 35,
      clicks: 170,
      avgScore: 71.2,
      avgEngagementRate: 4.3,
    },
  ],
  byHookPattern: [
    {
      pattern: 'question',
      label: 'Frage-Hook',
      posts: 6,
      avgScore: 85.1,
      avgEngagementRate: 5.4,
      exampleHook: 'Warum brechen 80 % aller Short-Videos nach 3 Sekunden ab?',
    },
  ],
  byPostingTime: [
    {
      weekday: 2,
      hour: 18,
      posts: 4,
      avgScore: 89.0,
      avgEngagementRate: 5.8,
    },
  ],
  byMediaFormat: [
    {
      format: 'short_video',
      label: '9:16 Video mit Untertiteln',
      posts: 5,
      avgScore: 88.4,
      avgEngagementRate: 5.3,
    },
  ],
  topPosts: [
    {
      publicationId: 'pub-1',
      draftId: 'draft-1',
      platform: 'youtube',
      ideaTitle: '3 Fehler bei YouTube Shorts',
      hookExcerpt: 'Warum brechen 80 % aller Short-Videos nach 3 Sekunden ab?',
      hookPattern: 'Frage-Hook',
      mediaFormat: '9:16 Video',
      publishedAt: '2026-12-10T18:00:00Z',
      externalUrl: 'https://youtube.com/shorts/abc',
      impressions: 8200,
      likes: 410,
      comments: 55,
      shares: 40,
      clicks: 150,
      score: 94.5,
      engagementRate: 6.2,
    },
  ],
  learnings: [
    'Frage-Hooks erzielen auf YouTube Shorts eine um 25 % höhere Engagement-Rate.',
    'Dienstag 18:00 Uhr liefert die höchsten Impressionen.',
  ],
  promptPreview: 'Performance-Learnings:\n- Bevorzuge Frage-Hooks für YouTube Shorts.',
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function setup(routes: Record<string, Responder> = {}) {
  const fake = fakeFetch({
    'GET /api/platforms': () =>
      jsonResponse([
        { id: 'youtube', displayName: 'YouTube Shorts', capabilities: {}, auth: 'oauth' },
        { id: 'mastodon', displayName: 'Mastodon', capabilities: {}, auth: 'oauth' },
      ]),
    'GET /api/analytics/performance': () => jsonResponse(REPORT),
    ...routes,
  });
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  const fixture = TestBed.createComponent(AnalyticsPage);
  await settle(fixture);
  return {
    fixture,
    el: fixture.nativeElement as HTMLElement,
    requests: fake.requests,
  };
}

describe('AnalyticsPage', () => {
  it('formats engagement rates, scores, posting slots, and validates external URLs', () => {
    expect(formatEngagementRate(4.9)).toBe('4,9\u00a0%');
    expect(formatEngagementRate(undefined)).toBe('–');
    expect(formatEngagementRate(Number.POSITIVE_INFINITY)).toBe('–');
    expect(formatScore(88.4)).toBe('88,4');
    expect(formatScore(null)).toBe('–');
    expect(formatScore(Number.NaN)).toBe('–');
    expect(formatPostingSlot(2, 18)).toBe('Dienstag, 18:00\u00a0Uhr');
    expect(formatPostingSlot(0, 9)).toBe('Sonntag, 09:00\u00a0Uhr');
    expect(formatPostingSlot(1, Number.NaN)).toBe('Montag, 00:00\u00a0Uhr');
    expect(isSafeExternalUrl('https://youtube.com/shorts/abc')).toBe(true);
    expect(isSafeExternalUrl('javascript:alert(1)')).toBe(false);
    expect(isSafeExternalUrl(undefined)).toBe(false);
  });

  it('renders KPIs, learnings, prompt preview, breakdowns, and top posts', async () => {
    const { el } = await setup();
    const text = el.textContent ?? '';
    expect(text).toContain('24.500');
    expect(text).toContain('1.195');
    expect(text).toContain('410');
    expect(text).toContain('4,9\u00a0%');

    expect(text).toContain('Top-Learnings für künftige Prompts');
    expect(text).toContain(
      'Frage-Hooks erzielen auf YouTube Shorts eine um 25 % höhere Engagement-Rate.',
    );
    expect(el.querySelector('[data-testid="prompt-preview"]')?.textContent).toContain(
      'Bevorzuge Frage-Hooks für YouTube Shorts.',
    );

    expect(text).toContain('YouTube Shorts');
    expect(text).toContain('Frage-Hook');
    expect(text).toContain('Dienstag, 18:00\u00a0Uhr');
    expect(text).toContain('9:16 Video mit Untertiteln');
    expect(text).toContain('3 Fehler bei YouTube Shorts');

    expect(el.querySelector('a[href="/review/draft-1"]')).toBeTruthy();
    expect(el.querySelector('a[href="https://youtube.com/shorts/abc"]')).toBeTruthy();
  });

  it('reloads performance data when timeframe or platform filter changes', async () => {
    const { fixture, el, requests } = await setup();
    const days = el.querySelector('#analytics-days') as HTMLSelectElement;
    days.value = '90';
    days.dispatchEvent(new Event('change'));
    await settle(fixture);

    const platform = el.querySelector('#analytics-platform') as HTMLSelectElement;
    platform.value = 'youtube';
    platform.dispatchEvent(new Event('change'));
    await settle(fixture);

    const perfCalls = requests
      .filter((r) => r.url.startsWith('/api/analytics/performance'))
      .map((r) => r.url);
    expect(perfCalls).toContain('/api/analytics/performance?days=30');
    expect(perfCalls).toContain('/api/analytics/performance?days=90');
    expect(perfCalls).toContain('/api/analytics/performance?days=90&platform=youtube');
  });

  it('shows empty state when no posts or learnings exist yet', async () => {
    const empty: PerformanceReport = {
      windowDays: 30,
      platform: '',
      generatedAt: '',
      summary: {
        totalPosts: 0,
        totalImpressions: 0,
        totalLikes: 0,
        totalComments: 0,
        totalShares: 0,
        totalClicks: 0,
        avgEngagementRate: 0,
      },
      byPlatform: [],
      byHookPattern: [],
      byPostingTime: [],
      byMediaFormat: [],
      topPosts: [],
      learnings: [],
      promptPreview: '',
    };
    const { el } = await setup({
      'GET /api/analytics/performance': () => jsonResponse(empty),
    });
    expect(el.textContent).toContain('Noch keine Performance-Daten');
    expect(el.querySelector('a[href="/review"]')).toBeTruthy();
  });

  it('handles null arrays from the backend gracefully', async () => {
    const partial = {
      windowDays: 30,
      platform: '',
      generatedAt: '2026-12-12T10:00:00Z',
      summary: {
        totalPosts: 2,
        totalImpressions: 500,
        totalLikes: 20,
        totalComments: 3,
        totalShares: 2,
        totalClicks: 10,
        avgEngagementRate: 5.0,
      },
      byPlatform: null,
      byHookPattern: null,
      byPostingTime: null,
      byMediaFormat: null,
      topPosts: null,
      learnings: null,
      promptPreview: '',
    };
    const { el } = await setup({
      'GET /api/analytics/performance': () => jsonResponse(partial),
    });
    expect(el.textContent).toContain('500');
    expect(el.textContent).toContain('Keine Plattform-Daten');
  });

  it('offers retry when loading performance data fails', async () => {
    let fail = true;
    const { fixture, el } = await setup({
      'GET /api/analytics/performance': () =>
        fail ? jsonResponse({ error: { code: 'internal', message: 'Fehler' } }, 500) : jsonResponse(REPORT),
    });
    expect(el.textContent).toContain('Die Performance-Auswertung ist nicht geladen');
    fail = false;
    const retryBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Erneut versuchen'),
    );
    expect(retryBtn).toBeDefined();
    retryBtn!.click();
    await settle(fixture);
    expect(el.textContent).toContain('24.500');
  });

  it('offers resetting the platform filter when a filtered view is empty', async () => {
    const empty: PerformanceReport = {
      windowDays: 30,
      platform: 'youtube',
      generatedAt: '',
      summary: {
        totalPosts: 0,
        totalImpressions: 0,
        totalLikes: 0,
        totalComments: 0,
        totalShares: 0,
        totalClicks: 0,
        avgEngagementRate: 0,
      },
      byPlatform: [],
      byHookPattern: [],
      byPostingTime: [],
      byMediaFormat: [],
      topPosts: [],
      learnings: [],
      promptPreview: '',
    };
    const { fixture, el } = await setup({
      'GET /api/analytics/performance': (req) =>
        req.url.includes('platform=youtube') ? jsonResponse(empty) : jsonResponse(REPORT),
    });

    const platform = el.querySelector('#analytics-platform') as HTMLSelectElement;
    platform.value = 'youtube';
    platform.dispatchEvent(new Event('change'));
    await settle(fixture);

    expect(el.textContent).toContain('Für YouTube Shorts liegen im gewählten Zeitraum');
    const resetBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alle Plattformen anzeigen'),
    );
    expect(resetBtn).toBeDefined();
    resetBtn!.click();
    await settle(fixture);
    expect(el.textContent).toContain('24.500');
  });

  it('keeps accessible link fallbacks and drops unsafe external URLs in top posts', async () => {
    const custom: PerformanceReport = {
      ...REPORT,
      topPosts: [
        {
          ...REPORT.topPosts[0],
          publicationId: 'pub-fallback',
          draftId: 'draft-2',
          ideaTitle: '',
          hookExcerpt: '',
          externalUrl: 'javascript:alert(1)',
        },
        {
          ...REPORT.topPosts[0],
          publicationId: 'pub-nodraft',
          draftId: '',
          ideaTitle: 'Ohne Draft-ID',
          externalUrl: undefined,
        },
      ],
    };
    const { el } = await setup({
      'GET /api/analytics/performance': () => jsonResponse(custom),
    });
    const draftLink = el.querySelector('a[href="/review/draft-2"]');
    expect(draftLink?.textContent?.trim()).toBe('Entwurf öffnen');
    expect(el.querySelector('a[href^="javascript:"]')).toBeNull();
    expect(el.textContent).toContain('Ohne Draft-ID');
  });
});
