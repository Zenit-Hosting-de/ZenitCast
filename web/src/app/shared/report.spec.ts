import { AdapterStats, Campaign, PlatformReport, Publication, ReportPost } from '../core/models';
import {
  campaignPeriod,
  campaignPhase,
  errorRate,
  errorRateLevel,
  excerpt,
  formatPercent,
  postInteractions,
  reportTotals,
  safeExternalUrl,
  share,
  sortPosts,
  statsTotals,
} from './report';

const row = (platform: string, n: number): PlatformReport => ({
  platform,
  posts: n,
  impressions: 100 * n,
  clicks: 10 * n,
  likes: n,
  shares: n,
  comments: n,
});

const campaign = (over: Partial<Campaign>): Campaign => ({
  id: 'c1',
  slug: 'winter',
  name: 'Winter',
  description: '',
  active: true,
  ...over,
});

describe('report helpers', () => {
  it('sums platform rows and ignores null/invalid entries', () => {
    expect(reportTotals([row('x', 1), row('mastodon', 2)])).toEqual({
      posts: 3,
      impressions: 300,
      clicks: 30,
      likes: 3,
      shares: 3,
      comments: 3,
      interactions: 9,
    });
    expect(reportTotals([]).posts).toBe(0);
    expect(reportTotals(null).interactions).toBe(0);
    expect(
      reportTotals([
        {
          platform: 'x',
          posts: Number.NaN,
          impressions: Number.POSITIVE_INFINITY,
          clicks: 2,
          likes: 1,
          shares: undefined as unknown as number,
          comments: 3,
        },
      ]),
    ).toEqual({
      posts: 0,
      impressions: 0,
      clicks: 2,
      likes: 1,
      shares: 0,
      comments: 3,
      interactions: 4,
    });
  });

  it('formats shares in percent and guards non-positive or non-finite totals', () => {
    expect(formatPercent(1, 8)).toBe('12,5\u00a0%');
    expect(formatPercent(1, 0)).toBe('–');
    expect(formatPercent(1, -5)).toBe('–');
    expect(formatPercent(Number.NaN, 10)).toBe('–');
    expect(share(1, 3)).toBe(33.3);
    expect(share(1, 0)).toBeNull();
    expect(share(1, -3)).toBeNull();
    expect(share(200, 100)).toBe(100);
    expect(share(-5, 100)).toBe(0);
  });

  it('validates safe external URLs', () => {
    expect(safeExternalUrl('https://example.com/path?a=1')).toBe('https://example.com/path?a=1');
    expect(safeExternalUrl('  http://localhost:3000/hook  ')).toBe('http://localhost:3000/hook');
    expect(safeExternalUrl('javascript:alert(1)')).toBeNull();
    expect(safeExternalUrl('data:text/html,<script>alert(1)</script>')).toBeNull();
    expect(safeExternalUrl('/relative/path')).toBeNull();
    expect(safeExternalUrl('not a url')).toBeNull();
    expect(safeExternalUrl('')).toBeNull();
    expect(safeExternalUrl(null)).toBeNull();
  });

  it('names the campaign phase as a word and ignores invalid dates', () => {
    const now = new Date('2026-12-07T12:00:00Z');
    expect(campaignPhase(campaign({}), now)).toEqual({ label: 'Läuft', badge: 'success' });
    expect(campaignPhase(campaign({ startsAt: '2026-12-24T00:00:00Z' }), now).label).toBe(
      'Geplant',
    );
    expect(campaignPhase(campaign({ endsAt: '2026-12-01T00:00:00Z' }), now).label).toBe('Beendet');
    expect(campaignPhase(campaign({ active: false }), now).label).toBe('Pausiert');
    expect(
      campaignPhase(campaign({ active: false, endsAt: '2026-12-01T00:00:00Z' }), now).label,
    ).toBe('Beendet');
    expect(campaignPhase(campaign({ startsAt: 'invalid', endsAt: 'invalid' }), now).label).toBe(
      'Läuft',
    );
  });

  it('rates LLM error rates', () => {
    expect(errorRate({ errors: 1, calls: 4 })).toBe(25);
    expect(errorRate({ errors: 0, calls: 0 })).toBeNull();
    expect(errorRate({ errors: 1, calls: -2 })).toBeNull();
    expect(errorRate(null)).toBeNull();
    expect(errorRateLevel(null).label).toBe('Keine Aufrufe');
    expect(errorRateLevel(Number.NaN).label).toBe('Keine Aufrufe');
    expect(errorRateLevel(2).badge).toBe('success');
    expect(errorRateLevel(10)).toEqual({ label: 'Erhöht', badge: 'warning' });
    expect(errorRateLevel(25)).toEqual({ label: 'Hoch', badge: 'danger' });
  });

  it('weights the mean duration by calls and guards empty or malformed rows', () => {
    const t = statsTotals([
      { adapter: 'a', calls: 3, success: 3, errors: 0, limit: 0, timeouts: 0, avgDurationMs: 1000 },
      { adapter: 'b', calls: 1, success: 0, errors: 1, limit: 1, timeouts: 0, avgDurationMs: 5000 },
    ]);
    expect(t.calls).toBe(4);
    expect(t.errors).toBe(1);
    expect(t.avgDurationMs).toBe(2000);
    expect(statsTotals([]).avgDurationMs).toBeNull();
    expect(statsTotals(undefined).avgDurationMs).toBeNull();
    expect(
      statsTotals([
        {
          adapter: 'bad',
          calls: -1,
          success: 0,
          errors: 0,
          limit: 0,
          timeouts: 0,
          avgDurationMs: Number.NaN,
        } as AdapterStats,
      ]).avgDurationMs,
    ).toBeNull();
  });

  it('sorts posts newest first, tolerates invalid dates, and counts interactions', () => {
    const post = (id: string, publishedAt?: string): ReportPost => ({
      publication: { id, publishedAt } as Publication,
      draftText: '',
      ideaTitle: '',
    });
    const sorted = sortPosts([
      post('a', '2026-12-01T00:00:00Z'),
      post('b'),
      post('d', 'not-a-date'),
      post('c', '2026-12-05T00:00:00Z'),
    ]);
    expect(sorted.map((p) => p.publication.id)).toEqual(['c', 'a', 'b', 'd']);
    expect(sortPosts(null)).toEqual([]);
    expect(postInteractions(undefined)).toBeNull();
    expect(postInteractions(null)).toBeNull();
    expect(postInteractions({ fetchedAt: '', likes: 2, comments: 1 })).toBe(3);
  });

  it('shortens text by characters and collapses whitespace', () => {
    expect(excerpt('')).toBe('(ohne Text)');
    expect(excerpt(null)).toBe('(ohne Text)');
    expect(excerpt('kurz\n\tmit   Abstand')).toBe('kurz mit Abstand');
    expect(excerpt('a'.repeat(100), 10)).toBe('a'.repeat(10) + '…');
    expect(excerpt('abc', 0)).toBe('');
  });

  it('describes the campaign period and handles invalid dates', () => {
    expect(campaignPeriod({})).toBe('Ohne Zeitraum');
    expect(campaignPeriod(null)).toBe('Ohne Zeitraum');
    expect(campaignPeriod({ startsAt: 'invalid', endsAt: 'invalid' })).toBe('Ohne Zeitraum');
    expect(campaignPeriod({ startsAt: '2026-12-01T12:00:00Z' })).toBe('ab 01.12.2026');
    expect(campaignPeriod({ endsAt: '2026-12-24T12:00:00Z' })).toBe('bis 24.12.2026');
    expect(campaignPeriod({ startsAt: 'invalid', endsAt: '2026-12-24T12:00:00Z' })).toBe(
      'bis 24.12.2026',
    );
    expect(
      campaignPeriod({ startsAt: '2026-12-01T12:00:00Z', endsAt: '2026-12-24T12:00:00Z' }),
    ).toBe('01.12.2026 bis 24.12.2026');
  });
});
