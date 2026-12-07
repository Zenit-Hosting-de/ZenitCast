import { Campaign, PlatformReport, Publication } from '../core/models';
import {
  ReportPost,
  campaignPeriod,
  campaignPhase,
  errorRate,
  errorRateLevel,
  excerpt,
  formatPercent,
  postInteractions,
  reportTotals,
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
  it('sums platform rows', () => {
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
  });

  it('formats shares in percent', () => {
    expect(formatPercent(1, 8)).toBe('12,5\u00a0%');
    expect(formatPercent(1, 0)).toBe('–');
    expect(share(1, 3)).toBe(33.3);
    expect(share(1, 0)).toBeNull();
  });

  it('names the campaign phase as a word', () => {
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
  });

  it('rates LLM error rates', () => {
    expect(errorRate({ errors: 1, calls: 4 })).toBe(25);
    expect(errorRate({ errors: 0, calls: 0 })).toBeNull();
    expect(errorRateLevel(null).label).toBe('Keine Aufrufe');
    expect(errorRateLevel(2).badge).toBe('success');
    expect(errorRateLevel(10)).toEqual({ label: 'Erhöht', badge: 'warning' });
    expect(errorRateLevel(25)).toEqual({ label: 'Hoch', badge: 'danger' });
  });

  it('weights the mean duration by calls', () => {
    const t = statsTotals([
      { adapter: 'a', calls: 3, success: 3, errors: 0, limit: 0, timeouts: 0, avgDurationMs: 1000 },
      { adapter: 'b', calls: 1, success: 0, errors: 1, limit: 1, timeouts: 0, avgDurationMs: 5000 },
    ]);
    expect(t.calls).toBe(4);
    expect(t.errors).toBe(1);
    expect(t.avgDurationMs).toBe(2000);
    expect(statsTotals([]).avgDurationMs).toBeNull();
  });

  it('sorts posts newest first and counts interactions', () => {
    const post = (id: string, publishedAt?: string): ReportPost => ({
      publication: { id, publishedAt } as Publication,
      draftText: '',
      ideaTitle: '',
    });
    const sorted = sortPosts([
      post('a', '2026-12-01T00:00:00Z'),
      post('b'),
      post('c', '2026-12-05T00:00:00Z'),
    ]);
    expect(sorted.map((p) => p.publication.id)).toEqual(['c', 'a', 'b']);
    expect(postInteractions(undefined)).toBeNull();
    expect(postInteractions({ fetchedAt: '', likes: 2, comments: 1 })).toBe(3);
  });

  it('shortens text by characters', () => {
    expect(excerpt('')).toBe('(ohne Text)');
    expect(excerpt('kurz')).toBe('kurz');
    expect(excerpt('a'.repeat(100), 10)).toBe('a'.repeat(10) + '…');
  });

  it('describes the campaign period', () => {
    expect(campaignPeriod({})).toBe('Ohne Zeitraum');
    expect(campaignPeriod({ startsAt: '2026-12-01T12:00:00Z' })).toBe('ab 01.12.2026');
    expect(campaignPeriod({ endsAt: '2026-12-24T12:00:00Z' })).toBe('bis 24.12.2026');
    expect(
      campaignPeriod({ startsAt: '2026-12-01T12:00:00Z', endsAt: '2026-12-24T12:00:00Z' }),
    ).toBe('01.12.2026 bis 24.12.2026');
  });
});
