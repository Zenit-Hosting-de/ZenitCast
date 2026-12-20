import { StatusLabel, formatDate } from '../core/format';
import { AdapterStats, Campaign, PlatformReport, ReportMetrics, ReportPost } from '../core/models';

export interface ReportTotals {
  posts: number;
  impressions: number;
  clicks: number;
  likes: number;
  shares: number;
  comments: number;
  interactions: number;
}

function safeNum(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

function parseTimestamp(value: string | null | undefined): number | null {
  if (!value) {
    return null;
  }
  const ms = Date.parse(value);
  return Number.isFinite(ms) ? ms : null;
}

/** Validates an external URL and only permits `http:` or `https:` schemes. */
export function safeExternalUrl(url: string | null | undefined): string | null {
  if (typeof url !== 'string') {
    return null;
  }
  const trimmed = url.trim();
  if (!trimmed) {
    return null;
  }
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') {
      return parsed.href;
    }
    return null;
  } catch {
    return null;
  }
}

/** Sums of all platform rows of a campaign report. */
export function reportTotals(rows: readonly PlatformReport[] | null | undefined): ReportTotals {
  const sum: ReportTotals = {
    posts: 0,
    impressions: 0,
    clicks: 0,
    likes: 0,
    shares: 0,
    comments: 0,
    interactions: 0,
  };
  if (!Array.isArray(rows)) {
    return sum;
  }
  for (const p of rows) {
    if (!p) {
      continue;
    }
    sum.posts += safeNum(p.posts);
    sum.impressions += safeNum(p.impressions);
    sum.clicks += safeNum(p.clicks);
    sum.likes += safeNum(p.likes);
    sum.shares += safeNum(p.shares);
    sum.comments += safeNum(p.comments);
  }
  sum.interactions = sum.likes + sum.shares + sum.comments;
  return sum;
}

const percent = new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 });

/** `part` as share of `total` in percent (`12,5 %`), `–` when total is 0 or invalid. */
export function formatPercent(part: number, total: number): string {
  if (!Number.isFinite(total) || total <= 0 || !Number.isFinite(part)) {
    return '–';
  }
  return `${percent.format((part / total) * 100)}\u00a0%`;
}

/** Share of `part` in `total` as a number 0…100 (for meters), null when total is 0 or invalid. */
export function share(part: number, total: number): number | null {
  if (!Number.isFinite(total) || total <= 0 || !Number.isFinite(part)) {
    return null;
  }
  return Math.min(100, Math.max(0, Math.round((part / total) * 1000) / 10));
}

/** Publications of a report sorted newest first (unpublished or invalid dates last). */
export function sortPosts(posts: readonly ReportPost[] | null | undefined): ReportPost[] {
  if (!Array.isArray(posts)) {
    return [];
  }
  const time = (p: ReportPost | null | undefined) => parseTimestamp(p?.publication?.publishedAt) ?? 0;
  return [...posts].sort((a, b) => time(b) - time(a));
}

/** Interactions (likes, shares, comments) of one post, null without metrics. */
export function postInteractions(m: ReportMetrics | null | undefined): number | null {
  if (!m) {
    return null;
  }
  return safeNum(m.likes) + safeNum(m.shares) + safeNum(m.comments);
}

/**
 * Phase of a campaign as word and colour: inactive campaigns are
 * `Pausiert`, otherwise the period decides (`Geplant`, `Läuft`, `Beendet`).
 */
export function campaignPhase(c: Campaign, now: Date = new Date()): StatusLabel {
  const rawNow = now instanceof Date ? now.getTime() : NaN;
  const t = Number.isFinite(rawNow) ? rawNow : Date.now();
  const endsAt = parseTimestamp(c?.endsAt);
  if (endsAt !== null && endsAt <= t) {
    return { label: 'Beendet', badge: 'neutral' };
  }
  if (!c?.active) {
    return { label: 'Pausiert', badge: 'warning' };
  }
  const startsAt = parseTimestamp(c?.startsAt);
  if (startsAt !== null && startsAt > t) {
    return { label: 'Geplant', badge: 'info' };
  }
  return { label: 'Läuft', badge: 'success' };
}

/** Error rate of an LLM adapter in percent, null without calls. */
export function errorRate(
  s: Pick<AdapterStats, 'errors' | 'calls'> | null | undefined,
): number | null {
  if (!s || !Number.isFinite(s.calls) || s.calls <= 0) {
    return null;
  }
  return (safeNum(s.errors) / s.calls) * 100;
}

/**
 * Error rate as word and colour: under 5 % `Unauffällig`, under 20 %
 * `Erhöht`, from 20 % `Hoch`; `Keine Aufrufe` without calls.
 */
export function errorRateLevel(rate: number | null | undefined): StatusLabel {
  if (rate === null || rate === undefined || !Number.isFinite(rate)) {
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
export function statsTotals(rows: readonly AdapterStats[] | null | undefined): StatsTotals {
  const sum: StatsTotals = {
    calls: 0,
    success: 0,
    errors: 0,
    limit: 0,
    timeouts: 0,
    avgDurationMs: null,
  };
  if (!Array.isArray(rows)) {
    return sum;
  }
  let weighted = 0;
  for (const s of rows) {
    if (!s) {
      continue;
    }
    const calls = Math.max(0, safeNum(s.calls));
    sum.calls += calls;
    sum.success += safeNum(s.success);
    sum.errors += safeNum(s.errors);
    sum.limit += safeNum(s.limit);
    sum.timeouts += safeNum(s.timeouts);
    weighted += safeNum(s.avgDurationMs) * calls;
  }
  sum.avgDurationMs = sum.calls > 0 ? weighted / sum.calls : null;
  return sum;
}

/** Text excerpt for tables: at most `max` characters, `(ohne Text)` when empty. */
export function excerpt(text: string | null | undefined, max = 80): string {
  const t = (text ?? '').replace(/\s+/g, ' ').trim();
  if (!t) {
    return '(ohne Text)';
  }
  if (!Number.isFinite(max) || max <= 0) {
    return '';
  }
  const chars = Array.from(t);
  return chars.length > max ? chars.slice(0, max).join('').trimEnd() + '…' : t;
}

/** Period of a campaign: `01.12.2026 bis 24.12.2026`, `ab …`, `bis …` or `Ohne Zeitraum`. */
export function campaignPeriod(
  c: Pick<Campaign, 'startsAt' | 'endsAt'> | null | undefined,
): string {
  const start = parseTimestamp(c?.startsAt) !== null ? formatDate(c?.startsAt) : null;
  const end = parseTimestamp(c?.endsAt) !== null ? formatDate(c?.endsAt) : null;
  if (start && end) {
    return `${start} bis ${end}`;
  }
  if (start) {
    return `ab ${start}`;
  }
  if (end) {
    return `bis ${end}`;
  }
  return 'Ohne Zeitraum';
}

/** Triggers a browser file download for text content and safely revokes its object URL. */
export function downloadBlob(content: string, mimeType: string, filename: string): void {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.style.display = 'none';
  try {
    document.body.appendChild(link);
    link.click();
  } finally {
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
}
