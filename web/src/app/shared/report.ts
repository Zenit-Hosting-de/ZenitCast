import { StatusLabel, formatDate } from '../core/format';
import { AdapterStats, Campaign, PlatformReport, Publication } from '../core/models';

/** Latest metric snapshot of a publication (fields missing when the platform does not report them). */
export interface ReportMetrics {
  fetchedAt: string;
  impressions?: number;
  reach?: number;
  likes?: number;
  shares?: number;
  comments?: number;
  clicks?: number;
}

/** One published post of a campaign report (`CampaignReport.posts`). */
export interface ReportPost {
  publication: Publication;
  draftText: string;
  ideaTitle: string;
  metrics?: ReportMetrics;
}

export interface ReportTotals {
  posts: number;
  impressions: number;
  clicks: number;
  likes: number;
  shares: number;
  comments: number;
  interactions: number;
}

/** Sums of all platform rows of a campaign report. */
export function reportTotals(rows: readonly PlatformReport[]): ReportTotals {
  const sum: ReportTotals = {
    posts: 0,
    impressions: 0,
    clicks: 0,
    likes: 0,
    shares: 0,
    comments: 0,
    interactions: 0,
  };
  for (const p of rows) {
    sum.posts += p.posts;
    sum.impressions += p.impressions;
    sum.clicks += p.clicks;
    sum.likes += p.likes;
    sum.shares += p.shares;
    sum.comments += p.comments;
  }
  sum.interactions = sum.likes + sum.shares + sum.comments;
  return sum;
}

const percent = new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 });

/** `part` as share of `total` in percent (`12,5 %`), `–` when total is 0. */
export function formatPercent(part: number, total: number): string {
  if (!total) {
    return '–';
  }
  return `${percent.format((part / total) * 100)}\u00a0%`;
}

/** Share of `part` in `total` as a number 0…100 (for meters), null when total is 0. */
export function share(part: number, total: number): number | null {
  return total ? Math.round((part / total) * 1000) / 10 : null;
}

/** Publications of a report sorted newest first (unpublished last). */
export function sortPosts(posts: readonly ReportPost[]): ReportPost[] {
  const time = (p: ReportPost) =>
    p.publication.publishedAt ? Date.parse(p.publication.publishedAt) : 0;
  return [...posts].sort((a, b) => time(b) - time(a));
}

/** Interactions (likes, shares, comments) of one post, null without metrics. */
export function postInteractions(m: ReportMetrics | undefined): number | null {
  if (!m) {
    return null;
  }
  return (m.likes ?? 0) + (m.shares ?? 0) + (m.comments ?? 0);
}

/**
 * Phase of a campaign as word and colour: inactive campaigns are
 * `Pausiert`, otherwise the period decides (`Geplant`, `Läuft`, `Beendet`).
 */
export function campaignPhase(c: Campaign, now: Date = new Date()): StatusLabel {
  const t = now.getTime();
  if (c.endsAt && Date.parse(c.endsAt) <= t) {
    return { label: 'Beendet', badge: 'neutral' };
  }
  if (!c.active) {
    return { label: 'Pausiert', badge: 'warning' };
  }
  if (c.startsAt && Date.parse(c.startsAt) > t) {
    return { label: 'Geplant', badge: 'info' };
  }
  return { label: 'Läuft', badge: 'success' };
}

/** Error rate of an LLM adapter in percent, null without calls. */
export function errorRate(s: Pick<AdapterStats, 'errors' | 'calls'>): number | null {
  return s.calls ? (s.errors / s.calls) * 100 : null;
}

/**
 * Error rate as word and colour: under 5 % `Unauffällig`, under 20 %
 * `Erhöht`, from 20 % `Hoch`; `Keine Aufrufe` without calls.
 */
export function errorRateLevel(rate: number | null): StatusLabel {
  if (rate === null) {
    return { label: 'Keine Aufrufe', badge: 'neutral' };
  }
  if (rate < 5) {
    return { label: 'Unauffällig', badge: 'success' };
  }
  if (rate < 20) {
    return { label: 'Erhöht', badge: 'warning' };
  }
  return { label: 'Hoch', badge: 'danger' };
}

export interface StatsTotals {
  calls: number;
  success: number;
  errors: number;
  limit: number;
  timeouts: number;
  /** Mean duration weighted by calls, null without calls. */
  avgDurationMs: number | null;
}

/** Sums over all adapters of the LLM statistics. */
export function statsTotals(rows: readonly AdapterStats[]): StatsTotals {
  const sum: StatsTotals = {
    calls: 0,
    success: 0,
    errors: 0,
    limit: 0,
    timeouts: 0,
    avgDurationMs: null,
  };
  let weighted = 0;
  for (const s of rows) {
    sum.calls += s.calls;
    sum.success += s.success;
    sum.errors += s.errors;
    sum.limit += s.limit;
    sum.timeouts += s.timeouts;
    weighted += s.avgDurationMs * s.calls;
  }
  sum.avgDurationMs = sum.calls ? weighted / sum.calls : null;
  return sum;
}

/** Text excerpt for tables: at most `max` characters, `(ohne Text)` when empty. */
export function excerpt(text: string | null | undefined, max = 80): string {
  const t = (text ?? '').trim();
  if (!t) {
    return '(ohne Text)';
  }
  const chars = Array.from(t);
  return chars.length > max ? chars.slice(0, max).join('').trimEnd() + '…' : t;
}

/** Period of a campaign: `01.12.2026 bis 24.12.2026`, `ab …`, `bis …` or `Ohne Zeitraum`. */
export function campaignPeriod(c: Pick<Campaign, 'startsAt' | 'endsAt'>): string {
  if (c.startsAt && c.endsAt) {
    return `${formatDate(c.startsAt)} bis ${formatDate(c.endsAt)}`;
  }
  if (c.startsAt) {
    return `ab ${formatDate(c.startsAt)}`;
  }
  if (c.endsAt) {
    return `bis ${formatDate(c.endsAt)}`;
  }
  return 'Ohne Zeitraum';
}
