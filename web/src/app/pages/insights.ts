import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZInput,
  ZMetric,
  ZMetrics,
  ZNum,
  ZPageHeader,
  ZPanel,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import {
  BadgeStatus,
  StatusLabel,
  WEEKDAYS,
  formatDate,
  formatDateTime,
  formatDuration,
  formatNumber,
  platformName,
  statusOf,
} from '../core/format';
import {
  AutopilotMediaKind,
  AutopilotRun,
  AutopilotRunRequest,
  AutopilotRunStatus,
  AutopilotTrigger,
  CommunityInteractionLog,
  CommunityOverview,
  FormatPerformance,
  HeatmapSlot,
  InsightsBreakdown,
  InsightsExportFormat,
  InsightsFilter,
  InsightsOverview,
  InsightsRecommendations,
  PillarPerformance,
  RecommendationSeverity,
  TopPost,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage, sanitizeErrorText } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';
import { Time } from '../shared/time';

const WINDOW_OPTIONS: ZSegmentOption[] = [
  { value: '7', label: '7T' },
  { value: '30', label: '30T' },
  { value: '90', label: '90T' },
  { value: '365', label: '1J' },
];

const POST_RANKING_OPTIONS: ZSegmentOption[] = [
  { value: 'top', label: 'Top-Beiträge' },
  { value: 'flop', label: 'Flop-Beiträge' },
];

const HEATMAP_WEEKDAYS: ReadonlyArray<{ weekday: number; short: string; full: string }> = [
  { weekday: 1, short: 'Mo', full: 'Montag' },
  { weekday: 2, short: 'Di', full: 'Dienstag' },
  { weekday: 3, short: 'Mi', full: 'Mittwoch' },
  { weekday: 4, short: 'Do', full: 'Donnerstag' },
  { weekday: 5, short: 'Fr', full: 'Freitag' },
  { weekday: 6, short: 'Sa', full: 'Samstag' },
  { weekday: 0, short: 'So', full: 'Sonntag' },
];

const HEATMAP_BLOCKS: ReadonlyArray<{ label: string; startHour: number; endHour: number }> = [
  { label: '00–04', startHour: 0, endHour: 4 },
  { label: '04–08', startHour: 4, endHour: 8 },
  { label: '08–12', startHour: 8, endHour: 12 },
  { label: '12–16', startHour: 12, endHour: 16 },
  { label: '16–20', startHour: 16, endHour: 20 },
  { label: '20–24', startHour: 20, endHour: 24 },
];

const MEDIA_KIND_STATUS: Record<string, StatusLabel> = {
  auto: { label: 'Automatisch', badge: 'info' },
  none: { label: 'Nur Text', badge: 'neutral' },
  text: { label: 'Nur Text', badge: 'neutral' },
  image: { label: 'Bild', badge: 'info' },
  video: { label: 'Video', badge: 'info' },
  audio: { label: 'Audio', badge: 'info' },
};

const FORMAT_LABEL: Record<string, string> = {
  browser_reel: 'Live-Chrome-Reel',
  motion_reel: 'Motion-Reel',
  feed_post: '4:5 Feed-Post',
  video: 'Video / Mux',
  audio: 'Audio',
  text_only: 'Text-Post',
};

const RUN_STATUS: Record<AutopilotRunStatus, StatusLabel> = {
  running: { label: 'Läuft', badge: 'info' },
  completed: { label: 'Abgeschlossen', badge: 'success' },
  skipped: { label: 'Übersprungen', badge: 'neutral' },
  failed: { label: 'Fehlgeschlagen', badge: 'danger' },
};

const TRIGGER_LABEL: Record<AutopilotTrigger, string> = {
  schedule: 'Zeitplan',
  manual: 'Manuell',
};

const COMMUNITY_KIND_LABEL: Record<string, string> = {
  voucher: 'Gutschein',
  help: 'Hilfe & FAQ',
  faq_dm: 'FAQ-DM',
  support: 'Support',
  tariffs: 'Tarife',
};

const COMMUNITY_OUTCOME_STATUS: Record<string, StatusLabel> = {
  ok: { label: 'OK', badge: 'success' },
  dm_sent: { label: 'DM gesendet', badge: 'success' },
  escalated: { label: 'Eskaliert', badge: 'success' },
  dm_fallback: { label: 'Ephemeral-Fallback', badge: 'warning' },
  cooldown: { label: 'Cooldown', badge: 'warning' },
  user_limit: { label: 'Limit erreicht', badge: 'warning' },
  no_match: { label: 'Kein Treffer', badge: 'neutral' },
  disabled: { label: 'Deaktiviert', badge: 'neutral' },
  inactive: { label: 'Inaktiv', badge: 'neutral' },
  exhausted: { label: 'Vergriffen', badge: 'warning' },
  not_found: { label: 'Nicht gefunden', badge: 'neutral' },
  dm_failed: { label: 'DM fehlgeschlagen', badge: 'danger' },
  error: { label: 'Fehler', badge: 'danger' },
};

const RECOMMENDATION_SEVERITY_LABEL: Record<RecommendationSeverity, StatusLabel> = {
  info: { label: 'Hinweis', badge: 'info' },
  success: { label: 'Stärke', badge: 'success' },
  warning: { label: 'Achtung', badge: 'warning' },
};

const AUTOPILOT_TOPIC_PRESETS: ReadonlyArray<{ label: string; value: string }> = [
  {
    label: 'Produkt-Spotlight',
    value: 'Produkt-Spotlight: High-Performance Gameserver & VServer',
  },
  {
    label: 'Community-Gutschein',
    value: 'Community-Aktion mit Rabattgutschein und Discord-Interaktion',
  },
  {
    label: 'Praxistipp & FAQ',
    value: 'Praxistipp & häufige Fragen rund um Server-Setup',
  },
  {
    label: 'DDoS & Performance',
    value: 'DDoS-Schutz, niedrige Latenz und stabile Infrastruktur',
  },
];

const rateFmt = new Intl.NumberFormat('de-DE', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

const scoreFmt = new Intl.NumberFormat('de-DE', {
  maximumFractionDigits: 1,
});

const ratioFmt = new Intl.NumberFormat('de-DE', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

const shortDateFmt = new Intl.DateTimeFormat('de-DE', {
  day: '2-digit',
  month: '2-digit',
});

export type PillarSortKey =
  | 'pillarName'
  | 'posts'
  | 'sharePct'
  | 'reach'
  | 'medianEngagementRate'
  | 'avgEngagementRate'
  | 'avgScore';

type SortDirection = 'asc' | 'desc';

interface FormatBar {
  key: string;
  label: string;
  model?: string;
  ratePct: number;
  reachPct: number;
  rateText: string;
  reachText: string;
  postsText: string;
}

interface TrendSvgBar {
  key: string;
  x: number;
  y: number;
  width: number;
  height: number;
  cx: number;
  cy: number;
  tooltip: string;
}

interface TrendSvgAxisLabel {
  key: string;
  x: number;
  label: string;
}

interface TrendSvgModel {
  bars: TrendSvgBar[];
  polylinePoints: string;
  xLabels: TrendSvgAxisLabel[];
  yGridLines: number[];
  maxReachLabel: string;
  midReachLabel: string;
  maxRateLabel: string;
  midRateLabel: string;
  summaryText: string;
}

interface HeatmapCell {
  key: string;
  weekday: number;
  weekdayShort: string;
  weekdayFull: string;
  blockLabel: string;
  posts: number;
  avgScore: number;
  avgEngagementRate: number;
  avgReach: number;
  level: 0 | 1 | 2 | 3 | 4;
  isBest: boolean;
  valueText: string;
  postsText: string;
  ariaLabel: string;
}

interface HeatmapRow {
  weekday: number;
  short: string;
  full: string;
  cells: HeatmapCell[];
}

interface HeatmapModel {
  rows: HeatmapRow[];
  bestCell: HeatmapCell | null;
  hasData: boolean;
}

interface DeltaBadgeItem {
  key: string;
  label: string;
  text: string;
  status: BadgeStatus;
}

function safeNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '–';
  }
  return formatNumber(value);
}

function finitePositive(value: number | null | undefined): number {
  return value !== null && value !== undefined && Number.isFinite(value) && value > 0
    ? value
    : 0;
}

function finiteOrZero(value: number | null | undefined): number {
  return value !== null && value !== undefined && Number.isFinite(value) ? value : 0;
}

function barPercent(value: number | null | undefined, max: number): number {
  const safeVal = finitePositive(value);
  const safeMax = finitePositive(max);
  if (safeVal === 0 || safeMax === 0) {
    return 0;
  }
  return Math.min(100, Math.max(0, Math.round((safeVal / safeMax) * 1000) / 10));
}

function safeExternalUrl(url: string | null | undefined): string | null {
  if (!url) {
    return null;
  }
  try {
    const parsed = new URL(url);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : null;
  } catch {
    return null;
  }
}

function formatScoreValue(score: number | null | undefined): string {
  return score === null || score === undefined || !Number.isFinite(score)
    ? '–'
    : scoreFmt.format(score);
}

function formatRateValue(rate: number | null | undefined): string {
  if (rate === null || rate === undefined || !Number.isFinite(rate)) {
    return '–';
  }
  return `${rateFmt.format(rate * 100)}\u00a0%`;
}

function formatPercentValue(pct: number | null | undefined): string {
  if (pct === null || pct === undefined || !Number.isFinite(pct)) {
    return '–';
  }
  return `${rateFmt.format(pct)}\u00a0%`;
}

function formatSignedDeltaPct(value: number | null | undefined): string | null {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return null;
  }
  const sign = value > 0 ? '+' : value < 0 ? '-' : '';
  return `${sign}${rateFmt.format(Math.abs(value))}\u00a0%`;
}

function formatSignedDeltaPp(value: number | null | undefined): string | null {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return null;
  }
  const sign = value > 0 ? '+' : value < 0 ? '-' : '';
  return `${sign}${rateFmt.format(Math.abs(value))}\u00a0Pp`;
}

function deltaBadgeStatus(value: number | null | undefined): BadgeStatus {
  if (value === null || value === undefined || !Number.isFinite(value) || value === 0) {
    return 'neutral';
  }
  return value > 0 ? 'success' : 'danger';
}

function formatShortAxisDate(value: string): string {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
  if (match) {
    const d = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]));
    if (!Number.isNaN(d.getTime())) {
      return shortDateFmt.format(d);
    }
  }
  return formatDate(value);
}

function buildTrendSvgModel(overview: InsightsOverview | undefined): TrendSvgModel | null {
  const series = overview?.series ?? [];
  if (series.length === 0) {
    return null;
  }
  const plotLeft = 56;
  const plotRight = 584;
  const plotTop = 20;
  const plotBottom = 196;
  const plotWidth = plotRight - plotLeft;
  const plotHeight = plotBottom - plotTop;

  const maxReach = Math.max(0, ...series.map((p) => finitePositive(p.reach)));
  const maxRate = Math.max(0, ...series.map((p) => finitePositive(p.engagementRate)));
  const slotWidth = plotWidth / series.length;
  const barWidth = Math.min(36, Math.max(4, Math.round(slotWidth * 0.56 * 10) / 10));

  const bars: TrendSvgBar[] = series.map((pt, i) => {
    const reach = finitePositive(pt.reach);
    const rate = finitePositive(pt.engagementRate);
    const h = maxReach > 0 ? Math.round((reach / maxReach) * plotHeight * 10) / 10 : 0;
    const x = Math.round((plotLeft + i * slotWidth + (slotWidth - barWidth) / 2) * 10) / 10;
    const y = Math.round((plotBottom - h) * 10) / 10;
    const cx = Math.round((plotLeft + i * slotWidth + slotWidth / 2) * 10) / 10;
    const cy =
      maxRate > 0
        ? Math.round((plotBottom - (rate / maxRate) * plotHeight) * 10) / 10
        : plotBottom;
    const tooltip = `${formatDate(pt.date)}: Reichweite ${safeNumber(pt.reach)}, Engagement-Rate ${formatRateValue(pt.engagementRate)}, ${safeNumber(pt.posts)} Beiträge`;
    return {
      key: `${i}-${pt.date}`,
      x,
      y,
      width: barWidth,
      height: h,
      cx,
      cy,
      tooltip,
    };
  });

  const polylinePoints =
    bars.length >= 2 ? bars.map((b) => `${b.cx},${b.cy}`).join(' ') : '';

  const maxLabels = 6;
  const labelIndices = new Set<number>();
  if (series.length <= maxLabels) {
    for (let i = 0; i < series.length; i++) {
      labelIndices.add(i);
    }
  } else {
    labelIndices.add(0);
    labelIndices.add(series.length - 1);
    const step = (series.length - 1) / (maxLabels - 1);
    for (let k = 1; k < maxLabels - 1; k++) {
      labelIndices.add(Math.round(k * step));
    }
  }
  const xLabels: TrendSvgAxisLabel[] = [...labelIndices]
    .sort((a, b) => a - b)
    .map((idx) => ({
      key: `${idx}-${series[idx].date}`,
      x: bars[idx].cx,
      label: formatShortAxisDate(series[idx].date),
    }));

  const totalReach = series.reduce((sum, pt) => sum + finitePositive(pt.reach), 0);
  let peakIdx = 0;
  for (let i = 1; i < series.length; i++) {
    if (finitePositive(series[i].reach) > finitePositive(series[peakIdx].reach)) {
      peakIdx = i;
    }
  }
  const peakPoint = series[peakIdx];
  const summaryText = `${series.length} Datenpunkte, Gesamtreichweite ${safeNumber(totalReach)}, höchster Wert am ${formatDate(peakPoint.date)} (${safeNumber(peakPoint.reach)} Reichweite, ${formatRateValue(peakPoint.engagementRate)} Engagement-Rate).`;

  return {
    bars,
    polylinePoints,
    xLabels,
    yGridLines: [
      plotTop,
      Math.round((plotTop + plotHeight / 2) * 10) / 10,
      plotBottom,
    ],
    maxReachLabel: safeNumber(maxReach),
    midReachLabel: safeNumber(Math.round(maxReach / 2)),
    maxRateLabel: formatRateValue(maxRate),
    midRateLabel: formatRateValue(maxRate / 2),
    summaryText,
  };
}

function buildHeatmapModel(slots: HeatmapSlot[]): HeatmapModel {
  const buckets = new Map<
    string,
    { posts: number; scoreSum: number; rateSum: number; reachSum: number }
  >();

  for (const slot of slots) {
    if (!Number.isInteger(slot.weekday) || slot.weekday < 0 || slot.weekday > 6) {
      continue;
    }
    if (!Number.isFinite(slot.hour) || slot.hour < 0 || slot.hour > 23) {
      continue;
    }
    const posts = finitePositive(slot.posts);
    if (posts === 0) {
      continue;
    }
    const blockIdx = Math.min(5, Math.max(0, Math.floor(Math.trunc(slot.hour) / 4)));
    const key = `${slot.weekday}-${blockIdx}`;
    const acc = buckets.get(key) ?? { posts: 0, scoreSum: 0, rateSum: 0, reachSum: 0 };
    acc.posts += posts;
    acc.scoreSum += finitePositive(slot.avgScore) * posts;
    acc.rateSum += finitePositive(slot.avgEngagementRate) * posts;
    acc.reachSum += finitePositive(slot.avgReach) * posts;
    buckets.set(key, acc);
  }

  let maxRate = 0;
  let maxScore = 0;
  let maxPosts = 0;
  for (const acc of buckets.values()) {
    if (acc.posts > 0) {
      maxRate = Math.max(maxRate, acc.rateSum / acc.posts);
      maxScore = Math.max(maxScore, acc.scoreSum / acc.posts);
      maxPosts = Math.max(maxPosts, acc.posts);
    }
  }

  const metricOf = (acc: { posts: number; scoreSum: number; rateSum: number }): number => {
    if (acc.posts <= 0) {
      return 0;
    }
    if (maxRate > 0) {
      return acc.rateSum / acc.posts;
    }
    if (maxScore > 0) {
      return acc.scoreSum / acc.posts;
    }
    return acc.posts;
  };
  const maxMetric = maxRate > 0 ? maxRate : maxScore > 0 ? maxScore : maxPosts;

  let bestKey: string | null = null;
  let bestMetric = -1;
  let bestPosts = -1;
  for (const [key, acc] of buckets.entries()) {
    const val = metricOf(acc);
    if (val > bestMetric || (val === bestMetric && acc.posts > bestPosts)) {
      bestMetric = val;
      bestPosts = acc.posts;
      bestKey = key;
    }
  }

  let bestCell: HeatmapCell | null = null;
  const rows: HeatmapRow[] = HEATMAP_WEEKDAYS.map((day) => {
    const cells: HeatmapCell[] = HEATMAP_BLOCKS.map((block, blockIdx) => {
      const key = `${day.weekday}-${blockIdx}`;
      const acc = buckets.get(key);
      if (!acc || acc.posts === 0) {
        return {
          key,
          weekday: day.weekday,
          weekdayShort: day.short,
          weekdayFull: day.full,
          blockLabel: block.label,
          posts: 0,
          avgScore: 0,
          avgEngagementRate: 0,
          avgReach: 0,
          level: 0,
          isBest: false,
          valueText: '–',
          postsText: '',
          ariaLabel: `${day.full}, ${block.label} Uhr (Europe/Berlin): Keine Beiträge`,
        };
      }
      const avgScore = acc.scoreSum / acc.posts;
      const avgRate = acc.rateSum / acc.posts;
      const avgReach = acc.reachSum / acc.posts;
      const ratio = maxMetric > 0 ? metricOf(acc) / maxMetric : 0;
      const level: 1 | 2 | 3 | 4 =
        ratio > 0.75 ? 4 : ratio > 0.5 ? 3 : ratio > 0.25 ? 2 : 1;
      const isBest = key === bestKey;
      const valueText = maxRate > 0 ? formatRateValue(avgRate) : formatScoreValue(avgScore);
      const cell: HeatmapCell = {
        key,
        weekday: day.weekday,
        weekdayShort: day.short,
        weekdayFull: day.full,
        blockLabel: block.label,
        posts: acc.posts,
        avgScore,
        avgEngagementRate: avgRate,
        avgReach,
        level,
        isBest,
        valueText,
        postsText: `n=${safeNumber(acc.posts)}`,
        ariaLabel: `${day.full}, ${block.label} Uhr (Europe/Berlin): ${safeNumber(acc.posts)} ${acc.posts === 1 ? 'Beitrag' : 'Beiträge'}, Ø Engagement ${formatRateValue(avgRate)}, Ø Score ${formatScoreValue(avgScore)}, Ø Reichweite ${safeNumber(Math.round(avgReach))}${isBest ? ' (Bestes Zeitfenster)' : ''}`,
      };
      if (isBest) {
        bestCell = cell;
      }
      return cell;
    });
    return {
      weekday: day.weekday,
      short: day.short,
      full: day.full,
      cells,
    };
  });

  return {
    rows,
    bestCell,
    hasData: buckets.size > 0,
  };
}

/**
 * Insights & Autopilot page (/insights): social performance analytics
 * (overview, SVG trend chart, format & pillar breakdowns, Berlin heatmap),
 * pipeline health, recommendations/anomalies, top/flop posts, community hub
 * summary, and daily autopilot management.
 */
@Component({
  selector: 'app-insights-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    Time,
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZInput,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  styles: [
    `
      z-panel { min-inline-size: 0; }
      .insights-filters { align-items: flex-end; }
      .insights-filter-select { max-inline-size: 28ch; flex: 1 1 22ch; }
      .insights-filter-status { margin-block-end: var(--space-2); color: var(--text-muted); }
      @media (width < 40rem) {
        .insights-filter-select { max-inline-size: none; inline-size: 100%; flex-basis: 100%; }
      }
      .insights-delta-strip,
      .insights-panel-bar {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        padding: var(--space-3) var(--space-4);
      }
      .insights-delta-strip { border-block-start: thin solid var(--border); }
      .insights-panel-bar { justify-content: space-between; border-block-end: thin solid var(--border); }
      .insights-delta-label,
      .insights-panel-sub,
      .insights-sort-indicator,
      .insights-heatmap-count,
      .insights-rec-detail,
      .insights-col-sub,
      .insights-platform-note,
      .insights-bar-note,
      .insights-bar-sub,
      .insights-heatmap-head,
      .insights-heatmap-day { color: var(--text-muted); }
      .insights-panel-sub,
      .insights-rec-detail { margin: 0; }
      .insights-trend-wrap { display: grid; gap: var(--space-3); }
      .insights-trend-svg { display: block; inline-size: 100%; block-size: auto; overflow: visible; }
      .insights-svg-grid { stroke: var(--border); stroke-dasharray: 0.25rem 0.25rem; }
      .insights-svg-axis-label { fill: var(--text-muted); font-family: var(--font-mono); font-size: 0.6875rem; }
      .insights-svg-bar { fill: var(--chart-1); }
      .insights-svg-line { fill: none; stroke: var(--accent); stroke-width: 0.15625rem; stroke-linecap: round; stroke-linejoin: round; }
      .insights-svg-dot { fill: var(--accent); stroke: var(--surface); stroke-width: 0.09375rem; }
      .insights-chart-block { padding: var(--space-4); border-block-end: thin solid var(--border); }
      .insights-chart-legend,
      .insights-heatmap-legend { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2) var(--space-3); color: var(--text-muted); }
      .insights-heatmap-legend { margin-block-start: var(--space-3); }
      .insights-legend-item,
      .insights-toggle-row { display: inline-flex; align-items: center; gap: var(--space-1); }
      .insights-toggle-row { gap: var(--space-2); }
      .insights-legend-swatch { display: inline-block; inline-size: var(--space-2); block-size: var(--space-2); border-radius: var(--radius-full); background: var(--accent); }
      .insights-legend-swatch--secondary,
      .insights-bar-fill--secondary { background: var(--chart-1); }
      .insights-bars,
      .insights-rec-list { display: grid; gap: var(--space-3); margin: 0; padding: 0; list-style: none; }
      .insights-bars { margin-block-start: var(--space-3); }
      .insights-bar-row { display: grid; grid-template-columns: minmax(12ch, 18ch) minmax(0, 1fr) minmax(11ch, auto); align-items: center; gap: var(--space-2) var(--space-3); }
      .insights-bar-label { min-inline-size: 0; overflow-wrap: anywhere; font-weight: 500; }
      .insights-bar-note,
      .insights-col-sub { display: block; font-weight: 400; }
      .insights-bar-group { display: grid; gap: var(--space-1); min-inline-size: 0; }
      .insights-bar-track { display: block; inline-size: 100%; block-size: var(--space-3); overflow: hidden; border: thin solid var(--border); border-radius: var(--radius-full); background: var(--surface-raised); }
      .insights-bar-fill { display: block; block-size: 100%; border-radius: var(--radius-full); background: var(--accent); }
      .insights-bar-value { text-align: end; white-space: nowrap; font-variant-numeric: tabular-nums; }
      .insights-bar-sub { display: block; }
      @media (width < 40rem) {
        .insights-bar-row { grid-template-columns: minmax(0, 1fr) auto; }
        .insights-bar-label { grid-column: 1 / -1; }
      }
      .insights-sort-btn { display: inline-flex; align-items: center; gap: var(--space-1); padding: 0; border: 0; background: none; color: inherit; font-family: inherit; font-size: inherit; font-weight: inherit; cursor: pointer; }
      .insights-sort-btn:hover { color: var(--text); }
      .insights-sort-btn:focus-visible { outline: 0.125rem solid var(--focus); outline-offset: var(--space-1); border-radius: var(--radius-sm); }
      .insights-heatmap-best { margin: 0 0 var(--space-3); }
      .insights-heatmap-wrap { position: relative; min-inline-size: 0; max-inline-size: 100%; overflow-x: auto; }
      .insights-heatmap-grid { display: grid; gap: var(--space-1); min-inline-size: 31rem; }
      .insights-heatmap-row { display: grid; grid-template-columns: 3.25rem repeat(6, minmax(4.5rem, 1fr)); gap: var(--space-1); }
      .insights-heatmap-head { text-align: center; padding-block: var(--space-1); font-family: var(--font-mono); }
      .insights-heatmap-day { display: flex; align-items: center; font-weight: 600; }
      .insights-heatmap-cell { position: relative; display: grid; place-items: center; min-block-size: var(--control-md); padding: var(--space-1); border: thin solid var(--border); border-radius: var(--radius-sm); text-align: center; font-family: var(--font-mono); font-variant-numeric: tabular-nums; }
      .insights-heatmap-swatch { display: inline-block; inline-size: var(--space-3); block-size: var(--space-3); border: thin solid var(--border); border-radius: var(--radius-sm); }
      [data-level='0'] { background: var(--surface-raised); color: var(--text-subtle); border-color: var(--border); }
      [data-level='1'] { background: var(--surface-hover); color: var(--text-muted); border-color: var(--border); }
      [data-level='2'] { background: var(--info-subtle); color: var(--text); border-color: var(--info); }
      [data-level='3'] { background: var(--success-subtle); color: var(--text); border-color: var(--success); }
      [data-level='4'] { background: var(--accent-subtle); color: var(--text); border-color: var(--accent); }
      [data-best='true'] { outline: 0.125rem solid var(--accent); outline-offset: calc(-1 * var(--space-1)); font-weight: 600; }
      .insights-rec-item { display: grid; gap: var(--space-1); padding: var(--space-3); border: thin solid var(--border); border-radius: var(--radius-md); background: var(--surface-raised); }
      .insights-rec-head,
      .insights-run-links { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); }
      .insights-rec-title { font-weight: 600; }
      .insights-snippet,
      .insights-run-summary { white-space: normal; min-inline-size: 20ch; max-inline-size: 44ch; overflow-wrap: anywhere; }
      .insights-nowrap { white-space: nowrap; }
      .insights-platform-note,
      .insights-meta,
      .insights-presets,
      .insights-run-links { margin-block-start: var(--space-1); }
      .insights-platform-note { white-space: normal; }
      .insights-divider { padding-block-start: var(--space-3); border-block-start: thin solid var(--border); }
    `,
  ],
  template: `
    <z-page-header
      title="Insights &amp; Autopilot"
      sub="Social-Performance, Format- &amp; Pillar-Vergleich, Pipeline-Gesundheit und täglicher Autopilot."
    >
      <button
        zBtn="secondary"
        type="button"
        [loading]="exportingFormat() === 'csv'"
        [disabled]="!canExport()"
        (click)="exportData('csv')"
      >
        CSV exportieren
      </button>
      <button
        zBtn="secondary"
        type="button"
        [loading]="exportingFormat() === 'json'"
        [disabled]="!canExport()"
        (click)="exportData('json')"
      >
        JSON exportieren
      </button>
      <button
        zBtn="ghost"
        type="button"
        [loading]="anyLoading()"
        [disabled]="anyLoading()"
        (click)="refreshAll()"
      >
        Aktualisieren
      </button>
    </z-page-header>
    <span class="z-visually-hidden" role="status" aria-live="polite">{{ exportStatus() }}</span>

    <div class="app-row insights-filters" role="group" aria-label="Insights filtern">
      <z-segment
        [options]="windowOptions"
        [(value)]="windowDays"
        ariaLabel="Auswertungszeitraum"
      />
      <z-field label="Plattform" for="insights-platform" class="insights-filter-select">
        <z-select size="sm">
          <select
            id="insights-platform"
            [value]="platform()"
            (change)="platform.set($any($event.target).value)"
          >
            <option value="">Alle Plattformen</option>
            @for (p of platformOptions(); track p.id) {
              <option [value]="p.id">{{ p.displayName }}</option>
            }
          </select>
        </z-select>
      </z-field>
      @if (hasNonDefaultFilter()) {
        <button zBtn="ghost" size="sm" type="button" (click)="clearFilters()">
          Zurücksetzen
        </button>
      }
    </div>
    <p class="app-text insights-filter-status" role="status" aria-live="polite">
      {{ filterSummary() }}
    </p>

    @if (platforms.error()) {
      <app-load-error
        title="Die Plattformen konnten nicht geladen werden"
        [error]="platforms.error()"
        (retry)="platforms.reload()"
      />
    }

    @if (overview.error()) {
      <app-load-error
        title="Die Insights-Übersicht konnte nicht geladen werden"
        [error]="overview.error()"
        (retry)="overview.reload()"
      />
    } @else if (overview.isLoading() && !overview.hasValue()) {
      <app-loading label="Insights werden geladen" />
    } @else if (overviewData(); as ov) {
      <section aria-label="Kennzahlen-Übersicht" [attr.aria-busy]="overview.isLoading()">
        <z-panel flush>
          <z-metrics>
            <z-metric
              label="Reichweite"
              [value]="num(ov.current.reach)"
              [sub]="reachMetricSub(ov)"
            />
            <z-metric
              label="Engagement-Rate"
              [value]="formatRate(ov.current.engagementRate)"
              [sub]="engagementMetricSub(ov)"
            />
            <z-metric
              label="Veröffentlichte Beiträge"
              [value]="num(ov.current.posts)"
              [sub]="postsMetricSub(ov)"
            />
            <z-metric
              label="Top-Format"
              [value]="ov.topFormat ? ov.topFormat.label : '–'"
              [sub]="topFormatSub(ov.topFormat)"
            />
          </z-metrics>
          @if (deltaBadges().length > 0) {
            <div class="insights-delta-strip" aria-label="Vergleich zur Vorperiode">
              <span class="caption insights-delta-label">ggü. Vorperiode:</span>
              @for (item of deltaBadges(); track item.key) {
                <z-badge [status]="item.status">{{ item.label }} {{ item.text }}</z-badge>
              }
            </div>
          }
        </z-panel>
      </section>

      @if (showLowSampleWarning(ov)) {
        <z-alert
          status="warning"
          icon="warning"
          [title]="lowSampleTitle(ov)"
        >
          Im gewählten Zeitraum liegen weniger als {{ minSampleThreshold() }} ausgewertete Beiträge
          vor. Medianwerte, Perioden-Deltas und Empfehlungen sind daher nur eingeschränkt
          belastbar.
        </z-alert>
      }

      @if (hasDiscordData()) {
        <z-alert status="info" icon="info" title="Hinweis zu Discord-Kennzahlen">
          Bei Discord zählen Reaktionen als Likes und Thread-Nachrichten als Kommentare.
          Impressionen, Klicks und Shares liefert Discord nicht; Kennzahlen werden nur für
          Bot-Konten abgerufen (nicht für Webhooks).
        </z-alert>
      }

      @if (isEmptyOverview(ov)) {
        <z-panel title="Auswertung im Zeitraum" headingLevel="2">
          <z-empty-state title="Noch keine veröffentlichten Beiträge im gewählten Zeitraum">
            @if (platform() === 'discord') {
              Für Discord wurden im gewählten Zeitraum keine Kennzahlen gefunden. Kennzahlen werden
              nur über Bot-Konten erfasst (Webhooks liefern keine Messwerte).
            } @else {
              Wähle einen größeren Zeitraum oder prüfe den Plattform-Filter. Sobald Beiträge
              veröffentlicht und Kennzahlen abgerufen sind, erscheinen hier Verlauf, Vergleiche und
              Empfehlungen.
            }
            @if (canExpandOrReset()) {
              <button
                zEmptyAction
                zBtn="secondary"
                type="button"
                (click)="platform() ? clearFilters() : expandWindow()"
              >
                {{
                  platform()
                    ? 'Filter zurücksetzen'
                    : windowDays() === '90'
                      ? '1 Jahr anzeigen'
                      : '90 Tage anzeigen'
                }}
              </button>
            }
          </z-empty-state>
        </z-panel>
      } @else {
        <z-panel title="Reichweite &amp; Engagement-Verlauf" headingLevel="2">
          @if (trendSvg(); as chart) {
            <div class="insights-trend-wrap">
              <div class="insights-chart-legend caption">
                <span class="insights-legend-item">
                  <span class="insights-legend-swatch insights-legend-swatch--secondary"></span>
                  Reichweite (Balken)
                </span>
                <span class="insights-legend-item">
                  <span class="insights-legend-swatch"></span>
                  Engagement-Rate (Linie)
                </span>
                <span>
                  {{ ov.granularity === 'week' ? 'Wochenwerte' : 'Tageswerte' }} ·
                  {{ ov.timezone || 'Europe/Berlin' }}
                </span>
              </div>
              <svg
                class="insights-trend-svg"
                viewBox="0 0 640 240"
                role="img"
                [attr.aria-label]="trendAriaLabel(ov)"
              >
                <title>{{ trendTitle(ov) }}</title>
                <desc>{{ chart.summaryText }}</desc>
                @for (y of chart.yGridLines; track y) {
                  <line x1="56" [attr.y1]="y" x2="584" [attr.y2]="y" class="insights-svg-grid" />
                }
                <text x="48" y="24" text-anchor="end" class="insights-svg-axis-label">
                  {{ chart.maxReachLabel }}
                </text>
                <text x="48" y="112" text-anchor="end" class="insights-svg-axis-label">
                  {{ chart.midReachLabel }}
                </text>
                <text x="48" y="200" text-anchor="end" class="insights-svg-axis-label">0</text>
                <text x="592" y="24" text-anchor="start" class="insights-svg-axis-label">
                  {{ chart.maxRateLabel }}
                </text>
                <text x="592" y="112" text-anchor="start" class="insights-svg-axis-label">
                  {{ chart.midRateLabel }}
                </text>
                <text x="592" y="200" text-anchor="start" class="insights-svg-axis-label">0 %</text>
                @for (bar of chart.bars; track bar.key) {
                  <rect
                    class="insights-svg-bar"
                    [attr.x]="bar.x"
                    [attr.y]="bar.y"
                    [attr.width]="bar.width"
                    [attr.height]="bar.height"
                    rx="3"
                  >
                    <title>{{ bar.tooltip }}</title>
                  </rect>
                }
                @if (chart.polylinePoints) {
                  <polyline class="insights-svg-line" [attr.points]="chart.polylinePoints" />
                }
                @for (pt of chart.bars; track pt.key) {
                  <circle
                    class="insights-svg-dot"
                    [attr.cx]="pt.cx"
                    [attr.cy]="pt.cy"
                    r="4"
                  >
                    <title>{{ pt.tooltip }}</title>
                  </circle>
                }
                @for (lbl of chart.xLabels; track lbl.key) {
                  <text [attr.x]="lbl.x" y="224" text-anchor="middle" class="insights-svg-axis-label">
                    {{ lbl.label }}
                  </text>
                }
              </svg>
              <p class="z-visually-hidden">{{ chart.summaryText }}</p>
            </div>
          } @else {
            <p class="app-text z-subtle">
              Noch keine Zeitreihen-Daten im gewählten Zeitraum.
            </p>
          }
        </z-panel>
      }
    }

    @if (breakdown.error()) {
      <app-load-error
        title="Die Aufschlüsselungen konnten nicht geladen werden"
        [error]="breakdown.error()"
        (retry)="breakdown.reload()"
      />
    } @else if (breakdownData(); as bd) {
      @if (!isEmptyOverview(overviewData()) || bd.byFormat.length > 0 || bd.byPillar.length > 0 || bd.heatmap.length > 0) {
        <z-panel title="Format-Vergleich" headingLevel="2" flush>
          @if (bd.byFormat.length === 0) {
            <div class="app-panel-inset">
              <p class="app-text z-subtle">Noch keine Format-Daten im gewählten Zeitraum.</p>
            </div>
          } @else {
            <div class="insights-chart-block">
              <div class="insights-chart-legend caption" aria-hidden="true">
                <span class="insights-legend-item">
                  <span class="insights-legend-swatch"></span>
                  Median Engagement-Rate
                </span>
                <span class="insights-legend-item">
                  <span class="insights-legend-swatch insights-legend-swatch--secondary"></span>
                  Ø Reichweite
                </span>
              </div>
              <ul
                class="insights-bars"
                aria-label="Format-Vergleich nach Median Engagement-Rate und Ø Reichweite"
              >
                @for (bar of formatBars(); track bar.key) {
                  <li class="insights-bar-row">
                    <span class="insights-bar-label">
                      {{ bar.label }}
                      @if (bar.model) {
                        <span class="caption z-mono insights-bar-note">{{ bar.model }}</span>
                      }
                    </span>
                    <span class="insights-bar-group" aria-hidden="true">
                      <span class="insights-bar-track">
                        <span
                          class="insights-bar-fill"
                          [style.inline-size.%]="bar.ratePct"
                        ></span>
                      </span>
                      <span class="insights-bar-track">
                        <span
                          class="insights-bar-fill insights-bar-fill--secondary"
                          [style.inline-size.%]="bar.reachPct"
                        ></span>
                      </span>
                    </span>
                    <span class="insights-bar-value z-mono">
                      <span>
                        <span class="z-visually-hidden">Median Engagement-Rate </span>
                        {{ bar.rateText }}
                      </span>
                      <span class="caption insights-bar-sub">
                        Ø {{ bar.reachText }} · {{ bar.postsText }}
                      </span>
                    </span>
                  </li>
                }
              </ul>
            </div>
            <z-table-container ariaLabel="Format-Vergleich">
              <table zTable>
                <caption class="z-visually-hidden">
                  Performance-Vergleich nach Beitragsformat inkl. Median- und Durchschnittswerten
                </caption>
                <thead>
                  <tr>
                    <th scope="col">Format</th>
                    <th scope="col" zNum>n</th>
                    <th scope="col" zNum>Median Engagement</th>
                    <th scope="col" zNum>Ø Engagement</th>
                    <th scope="col" zNum>Median Score</th>
                    <th scope="col" zNum>Ø Score</th>
                    <th scope="col" zNum>Reichweite</th>
                  </tr>
                </thead>
                <tbody>
                  @for (row of bd.byFormat; track row.format + '-' + (row.model || '')) {
                    <tr>
                      <th scope="row">
                        {{ row.label || row.format }}
                        @if (row.model) {
                          <div class="caption z-mono insights-platform-note">{{ row.model }}</div>
                        }
                      </th>
                      <td class="z-mono insights-nowrap" zNum>{{ num(row.posts) }}</td>
                      <td class="z-mono insights-nowrap" zNum>
                        {{ formatRate(row.medianEngagementRate) }}
                      </td>
                      <td class="z-mono insights-nowrap" zNum>
                        {{ formatRate(row.avgEngagementRate) }}
                      </td>
                      <td class="z-mono insights-nowrap" zNum>
                        {{ formatScore(row.medianScore) }}
                      </td>
                      <td class="z-mono insights-nowrap" zNum>{{ formatScore(row.avgScore) }}</td>
                      <td class="z-mono insights-nowrap" zNum>
                        {{ num(row.reach) }}
                        <span class="caption insights-col-sub">
                          Med. {{ num(Math.round(finiteOrZero(row.medianReach))) }}
                        </span>
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>

        <div class="app-columns">
          <z-panel title="Pillar-Performance" headingLevel="2" flush>
            @if (sortedPillars().length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">Noch keine Pillar-Daten im gewählten Zeitraum.</p>
              </div>
            } @else {
              <z-table-container ariaLabel="Pillar-Performance">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Sortierbare Performance-Übersicht nach Content-Pillar
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col" [attr.aria-sort]="pillarAriaSort('pillarName')">
                        <button
                          type="button"
                          class="insights-sort-btn"
                          (click)="togglePillarSort('pillarName')"
                        >
                          Pillar
                          <span class="insights-sort-indicator" aria-hidden="true">{{
                            pillarSortArrow('pillarName')
                          }}</span>
                        </button>
                      </th>
                      <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('posts')">
                        <button
                          type="button"
                          class="insights-sort-btn"
                          (click)="togglePillarSort('posts')"
                        >
                          Beiträge (n)
                          <span class="insights-sort-indicator" aria-hidden="true">{{
                            pillarSortArrow('posts')
                          }}</span>
                        </button>
                      </th>
                      <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('sharePct')">
                        <button
                          type="button"
                          class="insights-sort-btn"
                          (click)="togglePillarSort('sharePct')"
                        >
                          Anteil %
                          <span class="insights-sort-indicator" aria-hidden="true">{{
                            pillarSortArrow('sharePct')
                          }}</span>
                        </button>
                      </th>
                      <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('reach')">
                        <button
                          type="button"
                          class="insights-sort-btn"
                          (click)="togglePillarSort('reach')"
                        >
                          Reichweite
                          <span class="insights-sort-indicator" aria-hidden="true">{{
                            pillarSortArrow('reach')
                          }}</span>
                        </button>
                      </th>
                      <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('medianEngagementRate')">
                        <button
                          type="button"
                          class="insights-sort-btn"
                          (click)="togglePillarSort('medianEngagementRate')"
                        >
                          Median Engagement
                          <span class="insights-sort-indicator" aria-hidden="true">{{
                            pillarSortArrow('medianEngagementRate')
                          }}</span>
                        </button>
                      </th>
                      <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('avgEngagementRate')">
                        <button
                          type="button"
                          class="insights-sort-btn"
                          (click)="togglePillarSort('avgEngagementRate')"
                        >
                          Ø Engagement
                          <span class="insights-sort-indicator" aria-hidden="true">{{
                            pillarSortArrow('avgEngagementRate')
                          }}</span>
                        </button>
                      </th>
                      <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('avgScore')">
                        <button
                          type="button"
                          class="insights-sort-btn"
                          (click)="togglePillarSort('avgScore')"
                        >
                          Ø Score
                          <span class="insights-sort-indicator" aria-hidden="true">{{
                            pillarSortArrow('avgScore')
                          }}</span>
                        </button>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (row of sortedPillars(); track row.pillarId) {
                      <tr>
                        <th scope="row">{{ row.pillarName || row.pillarId }}</th>
                        <td class="z-mono insights-nowrap" zNum>{{ num(row.posts) }}</td>
                        <td class="z-mono insights-nowrap" zNum>
                          {{ formatPercent(row.sharePct) }}
                        </td>
                        <td class="z-mono insights-nowrap" zNum>{{ num(row.reach) }}</td>
                        <td class="z-mono insights-nowrap" zNum>
                          {{ formatRate(row.medianEngagementRate) }}
                        </td>
                        <td class="z-mono insights-nowrap" zNum>
                          {{ formatRate(row.avgEngagementRate) }}
                        </td>
                        <td class="z-mono insights-nowrap" zNum>{{ formatScore(row.avgScore) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>

          <z-panel title="Wochentag × Uhrzeit-Heatmap (Europe/Berlin)" headingLevel="2">
            @if (heatmap(); as hm) {
              @if (!hm.hasData) {
                <p class="app-text z-subtle">
                  Noch keine Zeitfenster-Daten im gewählten Zeitraum.
                </p>
              } @else {
                @if (hm.bestCell; as best) {
                  <p class="app-text insights-heatmap-best">
                    <z-badge status="success" dot>Bestes Zeitfenster</z-badge>
                    {{ best.weekdayFull }}, {{ best.blockLabel }}&nbsp;Uhr ·
                    {{ best.valueText }} · n&nbsp;=&nbsp;{{ num(best.posts) }}
                  </p>
                }
                <div class="insights-heatmap-wrap" tabindex="0">
                  <div
                    class="insights-heatmap-grid"
                    role="grid"
                    aria-label="Wochentag mal Uhrzeit Heatmap in Europe/Berlin"
                  >
                    <div role="row" class="insights-heatmap-row">
                      <div role="columnheader" class="insights-heatmap-head">
                        <span class="z-visually-hidden">Wochentag</span>
                      </div>
                      @for (block of heatmapBlocks; track block.label) {
                        <div role="columnheader" class="insights-heatmap-head caption">
                          {{ block.label }}
                        </div>
                      }
                    </div>
                    @for (row of hm.rows; track row.weekday) {
                      <div role="row" class="insights-heatmap-row">
                        <div role="rowheader" class="insights-heatmap-day" [attr.title]="row.full">
                          {{ row.short }}
                        </div>
                        @for (cell of row.cells; track cell.key) {
                          <div
                            role="gridcell"
                            class="insights-heatmap-cell caption"
                            [attr.data-level]="cell.level"
                            [attr.data-best]="cell.isBest ? 'true' : null"
                            [attr.title]="cell.ariaLabel"
                          >
                            <span class="z-visually-hidden">{{ cell.ariaLabel }}</span>
                            <span aria-hidden="true">{{ cell.valueText }}</span>
                            @if (cell.postsText) {
                              <span class="insights-heatmap-count" aria-hidden="true">{{
                                cell.postsText
                              }}</span>
                            }
                          </div>
                        }
                      </div>
                    }
                  </div>
                </div>
                <div class="insights-heatmap-legend caption" aria-label="Intensitätslegende">
                  <span>Intensität:</span>
                  <span class="insights-legend-item">
                    <span class="insights-heatmap-swatch" data-level="0" aria-hidden="true"></span>
                    Keine
                  </span>
                  <span class="insights-legend-item">
                    <span class="insights-heatmap-swatch" data-level="1" aria-hidden="true"></span>
                    Niedrig
                  </span>
                  <span class="insights-legend-item">
                    <span class="insights-heatmap-swatch" data-level="2" aria-hidden="true"></span>
                    Mittel
                  </span>
                  <span class="insights-legend-item">
                    <span class="insights-heatmap-swatch" data-level="3" aria-hidden="true"></span>
                    Hoch
                  </span>
                  <span class="insights-legend-item">
                    <span class="insights-heatmap-swatch" data-level="4" aria-hidden="true"></span>
                    Top
                  </span>
                </div>
              }
            }
          </z-panel>
        </div>
      }

      <section class="app-content" aria-label="Pipeline- und Produktions-Gesundheit">
        <z-panel title="Pipeline- &amp; Produktions-Gesundheit" headingLevel="2" flush>
          <div class="insights-panel-bar">
            <p class="caption insights-panel-sub">
              Technische Zustell-, Medien- und KI-Kennzahlen — getrennt von der Social-Performance.
            </p>
            <z-badge
              [status]="bd.pipelineHealth.errorRate > 0.1 ? 'warning' : 'success'"
              dot
            >
              {{
                bd.pipelineHealth.errorRate > 0.1 ? 'Erhöhte Fehlerrate' : 'Pipeline stabil'
              }}
            </z-badge>
          </div>
          <z-metrics>
            <z-metric
              label="Erfolgsquote"
              [value]="formatRate(bd.pipelineHealth.successRate)"
              [sub]="
                num(bd.pipelineHealth.publishedCount) +
                ' von ' +
                num(bd.pipelineHealth.totalPublications) +
                ' veröffentlicht · ' +
                num(bd.pipelineHealth.pendingCount) +
                ' ausstehend'
              "
            />
            <z-metric
              label="Fehlerquote"
              [value]="formatRate(bd.pipelineHealth.errorRate)"
              [sub]="num(bd.pipelineHealth.failedCount) + ' fehlgeschlagene Veröffentlichungen'"
            />
            <z-metric
              label="Ø Renderzeit"
              [value]="formatDur(bd.pipelineHealth.avgMediaDurationMs)"
              [sub]="
                num(bd.pipelineHealth.mediaReadyCount) +
                ' bereit · ' +
                num(bd.pipelineHealth.mediaFailedCount) +
                ' fehlgeschlagen'
              "
            />
            <z-metric
              label="LLM-Erfolgsquote"
              [value]="formatRate(bd.pipelineHealth.llmSuccessRate)"
              [sub]="
                'Ø ' +
                formatDur(bd.pipelineHealth.llmAvgDurationMs) +
                ' · ' +
                num(bd.pipelineHealth.llmTotalCalls) +
                ' Aufrufe'
              "
            />
          </z-metrics>
          <div class="app-panel-inset">
            <dl class="app-facts">
              <dt>LLM-Zeichen (Ein / Aus)</dt>
              <dd class="z-mono">
                {{ num(bd.pipelineHealth.llmTotalCharsIn) }} /
                {{ num(bd.pipelineHealth.llmTotalCharsOut) }}
              </dd>
              <dt>Media-Kostenhinweise</dt>
              <dd>
                @if (bd.pipelineHealth.mediaCostHints.length === 0) {
                  <span class="z-subtle">Keine Kostenhinweise im Zeitraum.</span>
                } @else {
                  <span class="z-cluster">
                    @for (
                      hint of bd.pipelineHealth.mediaCostHints;
                      track hint.provider + '-' + hint.costHint
                    ) {
                      <z-badge status="neutral">
                        {{ hint.provider }}: {{ hint.costHint }} ({{ num(hint.count) }})
                      </z-badge>
                    }
                  </span>
                }
              </dd>
            </dl>
          </div>
        </z-panel>
      </section>
    }

    @if (recommendations.error()) {
      <app-load-error
        title="Empfehlungen und Beitrags-Rankings konnten nicht geladen werden"
        [error]="recommendations.error()"
        (retry)="recommendations.reload()"
      />
    } @else if (recommendationsData(); as rec) {
      <section class="app-content" aria-label="Empfehlungen, Ausreißer und Beitrags-Ranking">
        <div class="app-columns">
          <z-panel title="Empfehlungen („Was am besten funktioniert“)" headingLevel="2">
            @if (rec.items.length === 0) {
              <p class="app-text z-subtle">
                Sobald genügend Beitragsdaten vorliegen, erscheinen hier datenbasierte Empfehlungen
                für Format, Pillar und Posting-Zeiten.
              </p>
            } @else {
              <ul class="insights-rec-list">
                @for (item of rec.items; track item.id) {
                  <li class="insights-rec-item">
                    <div class="insights-rec-head">
                      <z-badge [status]="recommendationStatus(item.severity).badge" dot>
                        {{ recommendationStatus(item.severity).label }}
                      </z-badge>
                      <span class="insights-rec-title">{{ item.title }}</span>
                      @if (item.metric) {
                        <z-badge status="neutral">{{ item.metric }}</z-badge>
                      }
                      <span class="caption z-mono z-muted">n = {{ num(item.sampleSize) }}</span>
                    </div>
                    <p class="insights-rec-detail">{{ item.detail }}</p>
                  </li>
                }
              </ul>
            }
          </z-panel>

          <z-panel title="Ausreißer &amp; Anomalien" headingLevel="2" flush>
            @if (rec.anomalies.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">
                  Keine auffälligen Ausreißer im gewählten Zeitraum erkannt.
                </p>
              </div>
            } @else {
              <z-table-container ariaLabel="Ausreißer und Anomalien">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Beiträge mit starker Abweichung vom Median-Score
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Beitrag</th>
                      <th scope="col">Richtung</th>
                      <th scope="col" zNum>Score / Median</th>
                      <th scope="col" zNum>Faktor</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (an of rec.anomalies; track an.publicationId) {
                      <tr>
                        <td class="insights-snippet">
                          <a [routerLink]="['/review', an.draftId]">{{
                            an.textSnippet || '(ohne Text)'
                          }}</a>
                          <div class="z-muted caption insights-meta">
                            {{ platformLabel(an.platform) }} · {{ formatLabel(an.format) }} ·
                            <app-time [value]="an.publishedAt" />
                          </div>
                        </td>
                        <td>
                          <z-badge [status]="an.direction === 'high' ? 'success' : 'warning'" dot>
                            {{ an.direction === 'high' ? 'Positiv' : 'Negativ' }}
                          </z-badge>
                        </td>
                        <td class="z-mono insights-nowrap" zNum>
                          {{ formatScore(an.score) }} / {{ formatScore(an.medianScore) }}
                        </td>
                        <td class="z-mono insights-nowrap" zNum>{{ formatRatio(an.ratio) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>
        </div>

        <z-panel title="Beitrags-Ranking" headingLevel="2" flush>
          <div class="insights-panel-bar">
            <p class="caption insights-panel-sub">
              {{
                postRankingMode() === 'top'
                  ? 'Beste veröffentlichte Beiträge im Zeitraum'
                  : 'Schwächste veröffentlichte Beiträge im Zeitraum'
              }}
            </p>
            <z-segment
              [options]="postRankingOptions"
              [(value)]="postRankingMode"
              ariaLabel="Beitrags-Ranking umschalten"
            />
          </div>
          @if (rankedPosts().length === 0) {
            <z-empty-state
              [title]="
                postRankingMode() === 'top'
                  ? 'Keine Top-Beiträge im Zeitraum'
                  : 'Keine Flop-Beiträge im Zeitraum'
              "
            >
              Für den gewählten Filter wurden keine Beiträge gefunden.
            </z-empty-state>
          } @else {
            <z-table-container
              [ariaLabel]="
                postRankingMode() === 'top' ? 'Top-Beiträge' : 'Flop-Beiträge'
              "
            >
              <table zTable>
                <caption class="z-visually-hidden">
                  {{
                    postRankingMode() === 'top'
                      ? 'Top-Beiträge im Zeitraum von ' + rec.windowDays + ' Tagen'
                      : 'Flop-Beiträge im Zeitraum von ' + rec.windowDays + ' Tagen'
                  }}
                </caption>
                <thead>
                  <tr>
                    <th scope="col">Beitrag</th>
                    <th scope="col">Plattform</th>
                    <th scope="col">Format / Pillar</th>
                    <th scope="col" zNum>Reichweite</th>
                    <th scope="col" zNum>
                      Likes
                      <span class="insights-col-sub caption">/ Reaktionen</span>
                    </th>
                    <th scope="col" zNum>
                      Kommentare
                      <span class="insights-col-sub caption">/ Threads</span>
                    </th>
                    <th scope="col" zNum>Saves</th>
                    <th scope="col" zNum>Shares</th>
                    <th scope="col" zNum>Score</th>
                    <th scope="col" zNum>Engagement-Rate</th>
                  </tr>
                </thead>
                <tbody>
                  @for (post of rankedPosts(); track post.publicationId) {
                    <tr>
                      <td class="insights-snippet">
                        <a [routerLink]="['/review', post.draftId]">{{
                          post.textSnippet || '(ohne Text)'
                        }}</a>
                        <div class="z-muted insights-meta">
                          <app-time [value]="post.publishedAt" />
                          @if (safeUrl(post.externalUrl); as url) {
                            ·
                            <a [href]="url" target="_blank" rel="noopener noreferrer">
                              Original
                              <span class="z-visually-hidden">(öffnet den Post in neuem Tab)</span>
                            </a>
                          }
                        </div>
                      </td>
                      <td>
                        <z-badge status="neutral">{{ platformLabel(post.platform) }}</z-badge>
                        @if (post.platform === 'discord') {
                          <div class="caption insights-platform-note">Reaktionen &amp; Threads</div>
                        }
                      </td>
                      <td>
                        <z-badge [status]="mediaKindStatus(post.mediaKind).badge">
                          {{ post.formatLabel || mediaKindStatus(post.mediaKind).label }}
                        </z-badge>
                        @if (post.pillarName) {
                          <div class="caption insights-platform-note">{{ post.pillarName }}</div>
                        }
                      </td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.reach) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.likes) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.comments) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.saves ?? 0) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.shares) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ formatScore(post.score) }}</td>
                      <td class="z-mono insights-nowrap" zNum>
                        {{ formatRate(post.engagementRate) }}
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>
      </section>
    }

    @if (communityOverview(); as c) {
      <section class="app-content" aria-label="Community-Engagement">
        <z-panel title="Community-Engagement (Discord)" headingLevel="2" flush>
          <div class="insights-panel-bar">
            <p class="caption insights-panel-sub">
              Live-Kennzahlen aus Gutscheinen, Produkt-FAQs, Tarifen und DMs.
            </p>
            <a zBtn="secondary" size="sm" routerLink="/community">Community-Hub öffnen</a>
          </div>
          <z-metrics>
            <z-metric
              label="Interaktionen (24 h)"
              [value]="num(c.interactions24h)"
              sub="Discord-Buttons, Gutscheine, Tarife &amp; FAQs"
            />
            <z-metric
              label="Gutschein-Einlösungen"
              [value]="num(c.totalClaims)"
              [sub]="num(c.claims24h) + ' in den letzten 24 h'"
            />
            <z-metric
              label="DM-Zustellrate"
              [value]="formatRate(c.dmSuccessRate)"
              sub="Direktnachrichten inkl. Fallback"
            />
            <z-metric
              label="Aktive Inhalte"
              [value]="num(c.vouchersActive) + ' / ' + num(c.faqsActive)"
              sub="Gutscheine · FAQs aktiv"
            />
          </z-metrics>
          @if (recentCommunityActivity().length > 0) {
            <z-table-container ariaLabel="Letzte Community-Interaktionen">
              <table zTable>
                <caption class="z-visually-hidden">
                  Letzte 5 Community-Interaktionen aus Discord
                </caption>
                <thead>
                  <tr>
                    <th scope="col">Zeit</th>
                    <th scope="col">Art</th>
                    <th scope="col">Aktion</th>
                    <th scope="col">Ergebnis</th>
                  </tr>
                </thead>
                <tbody>
                  @for (ev of recentCommunityActivity(); track ev.id) {
                    <tr>
                      <td class="z-mono insights-nowrap">
                        <app-time [value]="ev.createdAt" />
                      </td>
                      <td>{{ communityKindLabel(ev.kind) }}</td>
                      <td class="z-mono">{{ ev.action }}</td>
                      <td>
                        <z-badge [status]="communityOutcome(ev.outcome).badge" dot>{{
                          communityOutcome(ev.outcome).label
                        }}</z-badge>
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>
      </section>
    }

    <section class="app-content" aria-labelledby="autopilot-heading">
      <z-panel title="Täglicher Post (Autopilot)" headingLevel="2">
        <span id="autopilot-heading" class="z-visually-hidden">Täglicher Post (Autopilot)</span>
        @if (autopilot.error()) {
          <app-load-error
            title="Der Autopilot-Status konnte nicht geladen werden"
            [error]="autopilot.error()"
            (retry)="autopilot.reload()"
          />
        } @else if (autopilot.isLoading() && !autopilot.hasValue()) {
          <app-loading label="Autopilot-Status wird geladen" />
        } @else if (autopilotStatus(); as ap) {
          <div class="app-content">
            <div class="z-cluster">
              <z-badge [status]="ap.enabled ? 'success' : 'neutral'" dot>{{
                ap.enabled ? 'Aktiv' : 'Pausiert'
              }}</z-badge>
              <z-badge status="info">{{ ap.dailyTime }} ({{ ap.timezone }})</z-badge>
              <z-badge [status]="ap.autoApprove ? 'warning' : 'success'" dot>{{
                ap.autoApprove ? 'Auto-Freigabe: An' : 'Auto-Freigabe: Aus (Sicher)'
              }}</z-badge>
              <z-badge status="neutral">{{
                ap.includeAudio ? 'Audio: Ein' : 'Audio: Optional'
              }}</z-badge>
              @if (ap.autoSchedule) {
                <z-badge status="info">Auto-Planung: An</z-badge>
              }
            </div>

            <dl class="app-facts">
              <dt>Nächster geplanter Lauf</dt>
              <dd class="z-mono">{{ dateTime(ap.nextRunAt) }}</dd>
              <dt>Rückblick-Fenster</dt>
              <dd class="z-mono">{{ num(ap.lookbackDays) }} Tage</dd>
              <dt>Limit pro Tag</dt>
              <dd class="z-mono">{{ num(ap.maxPostsPerDay) }} Post(s)</dd>
              <dt>Zielplattformen</dt>
              <dd>
                @if (ap.targetPlatforms.length === 0) {
                  –
                } @else {
                  <span class="z-cluster">
                    @for (plat of ap.targetPlatforms; track plat) {
                      <z-badge status="neutral">{{ platformLabel(plat) }}</z-badge>
                    }
                  </span>
                }
              </dd>
              <dt>Bevorzugter Medientyp</dt>
              <dd>{{ mediaKindStatus(ap.preferredMediaKind).label }}</dd>
            </dl>

            @if (runError()) {
              <z-alert role="alert" status="danger" icon="error" title="Autopilot-Lauf fehlgeschlagen">
                {{ runError() }}
              </z-alert>
            }

            @if (canEdit()) {
              <form
                class="app-form insights-divider"
                novalidate
                (submit)="$event.preventDefault(); triggerAutopilot()"
              >
                <h3 class="app-subheading">Manuell auslösen</h3>
                <div class="app-row app-row--top">
                  <z-field
                    label="Themen-Hinweis (optional)"
                    for="autopilot-topic"
                    hint="Optionaler Schwerpunkt für den nächsten erzeugten Beitrag."
                  >
                    <input
                      zInput
                      id="autopilot-topic"
                      [value]="topicHint()"
                      (input)="topicHint.set($any($event.target).value)"
                      placeholder="z. B. Produktupdate oder Praxistipp"
                    />
                    <div
                      class="z-cluster insights-presets"
                      role="group"
                      aria-label="Themen-Vorlagen"
                    >
                      @for (preset of topicPresets; track preset.label) {
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          (click)="topicHint.set(preset.value)"
                        >
                          {{ preset.label }}
                        </button>
                      }
                    </div>
                  </z-field>
                  <z-field label="Medientyp" for="autopilot-media-kind">
                    <z-select>
                      <select
                        id="autopilot-media-kind"
                        [value]="mediaKind()"
                        (change)="mediaKind.set($any($event.target).value)"
                      >
                        <option value="auto">Automatisch (aus Insights)</option>
                        <option value="image">Bild</option>
                        <option value="video">Video</option>
                        <option value="audio">Audio</option>
                        <option value="none">Kein Medium (nur Text)</option>
                      </select>
                    </z-select>
                  </z-field>
                </div>

                <div class="z-cluster">
                  <div class="insights-toggle-row">
                    <z-toggle
                      [checked]="includeAudio()"
                      (checkedChange)="includeAudio.set($event)"
                      ariaLabelledby="autopilot-audio-label"
                    />
                    <span id="autopilot-audio-label">Audio / Voiceover einbeziehen</span>
                  </div>
                  <div class="insights-toggle-row">
                    <z-toggle
                      [checked]="force()"
                      (checkedChange)="force.set($event)"
                      ariaLabelledby="autopilot-force-label"
                    />
                    <span id="autopilot-force-label">Erzwingen (Tageslimit ignorieren)</span>
                  </div>
                </div>

                <div class="z-cluster">
                  <button
                    zBtn="primary"
                    type="submit"
                    [loading]="runningAutopilot()"
                    [disabled]="runningAutopilot()"
                  >
                    Täglichen Post jetzt erzeugen
                  </button>
                </div>
              </form>
            } @else {
              <p class="app-text z-subtle">
                Nur Redaktion und Admins können den Autopiloten manuell auslösen. Du siehst hier den
                aktuellen Status und die bisherigen Läufe.
              </p>
            }

            <div class="app-content insights-divider">
              <h3 class="app-subheading">Letzte Läufe</h3>
              @if (ap.recentRuns.length === 0) {
                <z-empty-state title="Noch keine Autopilot-Läufe">
                  Läufe erscheinen hier, sobald der Zeitplan aktiv wird oder ein Lauf manuell
                  gestartet wurde.
                </z-empty-state>
              } @else {
                <z-table-container ariaLabel="Letzte Autopilot-Läufe">
                  <table zTable>
                    <caption class="z-visually-hidden">
                      Historie der letzten Autopilot-Läufe
                    </caption>
                    <thead>
                      <tr>
                        <th scope="col">Datum</th>
                        <th scope="col">Auslöser</th>
                        <th scope="col">Status</th>
                        <th scope="col">Medientyp</th>
                        <th scope="col">Zusammenfassung / Fehler</th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (run of ap.recentRuns; track run.id) {
                        <tr>
                          <td class="z-mono insights-nowrap">{{ runDateLabel(run) }}</td>
                          <td class="insights-nowrap">{{ triggerLabel(run.trigger) }}</td>
                          <td>
                            <z-badge [status]="runStatus(run.status).badge" dot>{{
                              runStatus(run.status).label
                            }}</z-badge>
                          </td>
                          <td>
                            @if (run.selectedMediaKind) {
                              <z-badge [status]="mediaKindStatus(run.selectedMediaKind).badge">{{
                                mediaKindStatus(run.selectedMediaKind).label
                              }}</z-badge>
                            } @else {
                              <span class="z-subtle">–</span>
                            }
                          </td>
                          <td class="insights-run-summary">
                            @if (run.error) {
                              <span>{{ sanitizeError(run.error) }}</span>
                            } @else if (run.summary) {
                              <span>{{ run.summary }}</span>
                            } @else {
                              <span class="z-subtle">–</span>
                            }
                            @if (
                              (run.draftIds && run.draftIds.length > 0) ||
                              (run.mediaAssetIds && run.mediaAssetIds.length > 0)
                            ) {
                              <div class="insights-run-links">
                                @for (draftId of run.draftIds ?? []; track draftId) {
                                  <a [routerLink]="['/review', draftId]">
                                    {{
                                      (run.draftIds?.length ?? 0) === 1
                                        ? 'Entwurf prüfen'
                                        : 'Entwurf ' + ($index + 1)
                                    }}
                                  </a>
                                }
                                @if (run.mediaAssetIds && run.mediaAssetIds.length > 0) {
                                  <z-badge status="neutral">
                                    {{ run.mediaAssetIds.length }}
                                    {{ run.mediaAssetIds.length === 1 ? 'Medium' : 'Medien' }}
                                  </z-badge>
                                }
                              </div>
                            }
                          </td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              }
            </div>
          </div>
        }
      </z-panel>
    </section>
  `,
})
export class InsightsPage {
  private readonly api = inject(Api);
  private readonly session = inject(Session);
  private readonly toast = inject(ZToast);

  protected readonly Math = Math;
  protected readonly windowOptions = WINDOW_OPTIONS;
  protected readonly postRankingOptions = POST_RANKING_OPTIONS;
  protected readonly heatmapBlocks = HEATMAP_BLOCKS;
  protected readonly topicPresets = AUTOPILOT_TOPIC_PRESETS;

  protected readonly windowDays = signal<string>('30');
  protected readonly platform = signal<string>('');
  protected readonly postRankingMode = signal<string>('top');
  protected readonly pillarSortKey = signal<PillarSortKey>('reach');
  protected readonly pillarSortDir = signal<SortDirection>('desc');
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));

  protected readonly insightsFilter = computed<InsightsFilter>(() => ({
    days: Number(this.windowDays()) || 30,
    platform: this.platform() || undefined,
  }));

  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });

  protected readonly overview = resource({
    params: () => this.insightsFilter(),
    loader: ({ params, abortSignal }) => this.api.insightsOverview(params, abortSignal),
  });

  protected readonly breakdown = resource({
    params: () => this.insightsFilter(),
    loader: ({ params, abortSignal }) => this.api.insightsBreakdown(params, abortSignal),
  });

  protected readonly recommendations = resource({
    params: () => this.insightsFilter(),
    loader: ({ params, abortSignal }) => this.api.insightsRecommendations(params, abortSignal),
  });

  protected readonly autopilot = resource({
    loader: ({ abortSignal }) => this.api.autopilotStatus(abortSignal),
  });

  protected readonly community = resource<CommunityOverview | null, undefined>({
    loader: ({ abortSignal }) => this.api.communityOverview(abortSignal).catch(() => null),
  });

  protected readonly platformOptions = computed(() => resourceValue(this.platforms) ?? []);
  protected readonly overviewData = computed<InsightsOverview | undefined>(() =>
    resourceValue(this.overview),
  );
  protected readonly breakdownData = computed<InsightsBreakdown | undefined>(() =>
    resourceValue(this.breakdown),
  );
  protected readonly recommendationsData = computed<InsightsRecommendations | undefined>(() =>
    resourceValue(this.recommendations),
  );
  protected readonly autopilotStatus = computed(() => resourceValue(this.autopilot));
  protected readonly communityOverview = computed(() => resourceValue(this.community) ?? null);
  protected readonly recentCommunityActivity = computed<CommunityInteractionLog[]>(() =>
    (this.communityOverview()?.recentActivity ?? []).slice(0, 5),
  );

  protected readonly anyLoading = computed(
    () =>
      this.overview.isLoading() ||
      this.breakdown.isLoading() ||
      this.recommendations.isLoading() ||
      this.autopilot.isLoading(),
  );

  protected readonly exportingFormat = signal<InsightsExportFormat | null>(null);
  protected readonly exportStatus = signal('');

  protected readonly canExport = computed(() => {
    if (this.exportingFormat() !== null || this.overview.isLoading()) {
      return false;
    }
    const ov = this.overviewData();
    if (!ov) {
      return false;
    }
    return (
      finitePositive(ov.current.posts) > 0 ||
      finitePositive(ov.sampleSize) > 0 ||
      ov.series.length > 0 ||
      (this.breakdownData()?.byFormat.length ?? 0) > 0
    );
  });

  protected readonly deltaBadges = computed<DeltaBadgeItem[]>(() => {
    const ov = this.overviewData();
    if (!ov) {
      return [];
    }
    const d = ov.deltas;
    const out: DeltaBadgeItem[] = [];
    const reach = formatSignedDeltaPct(d.reachPct);
    if (reach) {
      out.push({ key: 'reach', label: 'Reichweite', text: reach, status: deltaBadgeStatus(d.reachPct) });
    }
    const engRate = formatSignedDeltaPp(d.engagementRatePp);
    if (engRate) {
      out.push({
        key: 'rate',
        label: 'Engagement',
        text: engRate,
        status: deltaBadgeStatus(d.engagementRatePp),
      });
    }
    const posts = formatSignedDeltaPct(d.postsPct);
    if (posts) {
      out.push({ key: 'posts', label: 'Beiträge', text: posts, status: deltaBadgeStatus(d.postsPct) });
    }
    const saves = formatSignedDeltaPct(d.savesPct);
    if (saves) {
      out.push({ key: 'saves', label: 'Saves', text: saves, status: deltaBadgeStatus(d.savesPct) });
    }
    return out;
  });

  protected readonly trendSvg = computed<TrendSvgModel | null>(() =>
    buildTrendSvgModel(this.overviewData()),
  );

  protected readonly formatBars = computed<FormatBar[]>(() => {
    const rows = this.breakdownData()?.byFormat ?? [];
    const maxRate = Math.max(0, ...rows.map((r) => finitePositive(r.medianEngagementRate)));
    const maxReach = Math.max(0, ...rows.map((r) => finitePositive(r.avgReach)));
    return rows.map((row, idx) => ({
      key: `${idx}-${row.format}-${row.model ?? ''}`,
      label: row.label || row.format,
      model: row.model,
      ratePct: barPercent(row.medianEngagementRate, maxRate),
      reachPct: barPercent(row.avgReach, maxReach),
      rateText: formatRateValue(row.medianEngagementRate),
      reachText: safeNumber(Math.round(finiteOrZero(row.avgReach))),
      postsText: `n = ${safeNumber(row.posts)}`,
    }));
  });

  protected readonly sortedPillars = computed<PillarPerformance[]>(() => {
    const rows = [...(this.breakdownData()?.byPillar ?? [])];
    const key = this.pillarSortKey();
    const dir = this.pillarSortDir() === 'asc' ? 1 : -1;
    return rows.sort((a, b) => {
      if (key === 'pillarName') {
        return (a.pillarName || a.pillarId).localeCompare(b.pillarName || b.pillarId, 'de') * dir;
      }
      const av = a[key];
      const bv = b[key];
      const aValid = typeof av === 'number' && Number.isFinite(av);
      const bValid = typeof bv === 'number' && Number.isFinite(bv);
      if (!aValid && !bValid) {
        return 0;
      }
      if (!aValid) {
        return 1;
      }
      if (!bValid) {
        return -1;
      }
      return (av - bv) * dir;
    });
  });

  protected readonly heatmap = computed<HeatmapModel>(() =>
    buildHeatmapModel(this.breakdownData()?.heatmap ?? []),
  );

  protected readonly rankedPosts = computed<TopPost[]>(() => {
    const rec = this.recommendationsData();
    if (!rec) {
      return [];
    }
    return this.postRankingMode() === 'flop' ? rec.flopPosts : rec.topPosts;
  });

  protected readonly hasDiscordData = computed(() => {
    if (this.platform() === 'discord') {
      return true;
    }
    const rec = this.recommendationsData();
    if (!rec) {
      return false;
    }
    return (
      rec.topPosts.some((p) => p.platform === 'discord') ||
      rec.flopPosts.some((p) => p.platform === 'discord') ||
      rec.anomalies.some((a) => a.platform === 'discord')
    );
  });

  protected readonly hasNonDefaultFilter = computed(
    () => this.platform() !== '' || this.windowDays() !== '30',
  );

  protected readonly canExpandOrReset = computed(
    () => this.platform() !== '' || this.windowDays() !== '365',
  );

  protected readonly minSampleThreshold = computed(
    () => this.recommendationsData()?.minRecommendedSample || 5,
  );

  protected readonly filterSummary = computed(() => {
    if (this.overview.error()) {
      return 'Insights konnten nicht geladen werden.';
    }
    if (this.overview.isLoading() && !this.overview.hasValue()) {
      return 'Insights werden geladen …';
    }
    const ov = this.overviewData();
    if (!ov) {
      return '';
    }
    const total = safeNumber(ov.current.posts);
    const label = ov.current.posts === 1 ? 'Beitrag' : 'Beiträge';
    const plat = this.overview.isLoading()
      ? ov.platform
        ? platformName(ov.platform)
        : 'Alle Plattformen'
      : this.platformFilterSub();
    const days = this.windowSub(ov.windowDays);
    const prefix = this.overview.isLoading() ? 'Aktualisiert: ' : '';
    return `${prefix}${total} ${label} · ${plat} · ${days}`;
  });

  // Manual autopilot trigger form state
  protected readonly topicHint = signal('');
  protected readonly mediaKind = signal<AutopilotMediaKind>('auto');
  protected readonly includeAudio = signal(false);
  protected readonly force = signal(false);
  protected readonly runningAutopilot = signal(false);
  protected readonly runError = signal('');

  protected readonly num = safeNumber;
  protected readonly finiteOrZero = finiteOrZero;
  protected readonly dateTime = formatDateTime;
  protected readonly formatDur = formatDuration;
  protected readonly platformLabel = platformName;
  protected readonly sanitizeError = sanitizeErrorText;
  protected readonly formatScore = formatScoreValue;
  protected readonly formatRate = formatRateValue;
  protected readonly formatPercent = formatPercentValue;

  protected windowSub(days: number | null | undefined): string {
    if (days === 365) {
      return 'letztes Jahr (365 Tage)';
    }
    return `letzte ${safeNumber(days)} Tage`;
  }

  protected platformFilterSub(): string {
    const plat = this.platform();
    return plat ? platformName(plat) : 'Alle Plattformen';
  }

  protected isEmptyOverview(ov: InsightsOverview | undefined): boolean {
    if (!ov) {
      return false;
    }
    return finitePositive(ov.current.posts) === 0 && finitePositive(ov.sampleSize) === 0;
  }

  protected showLowSampleWarning(ov: InsightsOverview): boolean {
    const sample = Math.max(finitePositive(ov.sampleSize), finitePositive(ov.current.posts));
    if (ov.lowSampleWarning) {
      return true;
    }
    return sample > 0 && sample < 5;
  }

  protected lowSampleTitle(ov: InsightsOverview): string {
    const sample = Math.max(finitePositive(ov.sampleSize), finitePositive(ov.current.posts));
    return `Kleine Stichprobe (n = ${safeNumber(sample)})`;
  }

  protected reachMetricSub(ov: InsightsOverview): string {
    const delta = formatSignedDeltaPct(ov.deltas.reachPct);
    const impr = `Impressionen: ${safeNumber(ov.current.impressions)}`;
    return delta ? `${delta} ggü. Vorperiode · ${impr}` : impr;
  }

  protected engagementMetricSub(ov: InsightsOverview): string {
    const parts: string[] = [];
    const pp = formatSignedDeltaPp(ov.deltas.engagementRatePp);
    if (pp) {
      parts.push(pp);
    }
    parts.push(`${safeNumber(ov.current.engagements)} Interaktionen`);
    parts.push(`${safeNumber(ov.current.saves)} Saves`);
    return parts.join(' · ');
  }

  protected postsMetricSub(ov: InsightsOverview): string {
    const delta = formatSignedDeltaPct(ov.deltas.postsPct);
    const win = this.windowSub(ov.windowDays);
    return delta ? `${delta} ggü. Vorperiode · ${win}` : win;
  }

  protected topFormatSub(fmt: FormatPerformance | undefined): string {
    if (!fmt) {
      return 'Noch keine Formatdaten';
    }
    return `Median ${formatRateValue(fmt.medianEngagementRate)} · n = ${safeNumber(fmt.posts)}`;
  }

  protected trendTitle(ov: InsightsOverview): string {
    return `Reichweite und Engagement-Rate (${this.windowSub(ov.windowDays)})`;
  }

  protected trendAriaLabel(ov: InsightsOverview): string {
    const gran = ov.granularity === 'week' ? 'Wochenverlauf' : 'Tagesverlauf';
    return `${gran} für Reichweite und Engagement-Rate (${this.windowSub(ov.windowDays)})`;
  }

  protected togglePillarSort(key: PillarSortKey): void {
    if (this.pillarSortKey() === key) {
      this.pillarSortDir.update((d) => (d === 'asc' ? 'desc' : 'asc'));
      return;
    }
    this.pillarSortKey.set(key);
    this.pillarSortDir.set(key === 'pillarName' ? 'asc' : 'desc');
  }

  protected pillarAriaSort(key: PillarSortKey): 'ascending' | 'descending' | 'none' {
    if (this.pillarSortKey() !== key) {
      return 'none';
    }
    return this.pillarSortDir() === 'asc' ? 'ascending' : 'descending';
  }

  protected pillarSortArrow(key: PillarSortKey): string {
    if (this.pillarSortKey() !== key) {
      return '↕';
    }
    return this.pillarSortDir() === 'asc' ? '↑' : '↓';
  }

  protected recommendationStatus(severity: RecommendationSeverity): StatusLabel {
    return statusOf(RECOMMENDATION_SEVERITY_LABEL, severity);
  }

  protected formatRatio(ratio: number | null | undefined): string {
    if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) {
      return '–';
    }
    return `${ratioFmt.format(ratio)}×`;
  }

  protected weekdayLabel(weekday: number | null | undefined): string {
    if (weekday === null || weekday === undefined || !Number.isInteger(weekday)) {
      return '–';
    }
    return WEEKDAYS[weekday] ?? '–';
  }

  protected mediaKindStatus(kind: string | undefined): StatusLabel {
    return statusOf(MEDIA_KIND_STATUS, kind ?? 'none');
  }

  protected formatLabel(format: string | null | undefined): string {
    const key = (format ?? '').trim();
    if (!key) {
      return '–';
    }
    return FORMAT_LABEL[key] ?? key;
  }

  protected runStatus(status: AutopilotRunStatus): StatusLabel {
    return statusOf(RUN_STATUS, status);
  }

  protected triggerLabel(trigger: AutopilotTrigger): string {
    return TRIGGER_LABEL[trigger] ?? trigger;
  }

  protected communityKindLabel(kind: string): string {
    return COMMUNITY_KIND_LABEL[kind] ?? kind;
  }

  protected communityOutcome(outcome: string): StatusLabel {
    return COMMUNITY_OUTCOME_STATUS[outcome] ?? { label: outcome || '–', badge: 'neutral' };
  }

  protected runDateLabel(run: AutopilotRun): string {
    return formatDateTime(run.startedAt || run.runDate);
  }

  protected safeUrl(url: string | null | undefined): string | null {
    return safeExternalUrl(url);
  }

  protected async exportData(format: InsightsExportFormat): Promise<void> {
    if (!this.canExport()) {
      return;
    }
    this.exportingFormat.set(format);
    this.exportStatus.set('');
    try {
      const filter = this.insightsFilter();
      const blob = await this.api.exportInsights(format, filter);
      const days = this.overviewData()?.windowDays || filter.days || 30;
      const platSuffix = filter.platform ? `-${filter.platform}` : '';
      const ext = format === 'json' ? 'json' : 'csv';
      const url = URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = url;
      link.download = `insights-${Math.trunc(days)}d${platSuffix}.${ext}`;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      const msg =
        format === 'json' ? 'Insights als JSON exportiert.' : 'Insights als CSV exportiert.';
      this.exportStatus.set(msg);
      this.toast.success(msg);
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.exportStatus.set(msg);
      this.toast.error(msg);
    } finally {
      this.exportingFormat.set(null);
    }
  }

  protected refreshAll(): void {
    this.exportStatus.set('');
    if (this.platforms.error()) {
      this.platforms.reload();
    }
    this.overview.reload();
    this.breakdown.reload();
    this.recommendations.reload();
    this.autopilot.reload();
    this.community.reload();
  }

  protected clearFilters(): void {
    this.exportStatus.set('');
    this.platform.set('');
    this.windowDays.set('30');
  }

  protected expandWindow(): void {
    this.exportStatus.set('');
    this.platform.set('');
    this.windowDays.set(this.windowDays() === '90' ? '365' : '90');
  }

  protected async triggerAutopilot(): Promise<void> {
    if (this.runningAutopilot() || !this.canEdit()) {
      return;
    }
    const body: AutopilotRunRequest = {
      mediaKind: this.mediaKind(),
      includeAudio: this.includeAudio(),
      force: this.force(),
    };
    const hint = this.topicHint().trim();
    if (hint) {
      body.topicHint = hint;
    }
    this.runningAutopilot.set(true);
    this.runError.set('');
    try {
      const { run } = await this.api.runAutopilot(body);
      if (run.status === 'failed') {
        const msg = sanitizeErrorText(run.error ?? '') || 'Der Autopilot-Lauf ist fehlgeschlagen.';
        this.runError.set(msg);
        this.toast.error(msg);
      } else if (run.status === 'skipped') {
        this.toast.show(run.summary || 'Autopilot-Lauf übersprungen (Tageslimit erreicht).', {
          status: 'warning',
        });
      } else {
        this.toast.success(run.summary || 'Täglicher Post wurde angestoßen.');
        this.topicHint.set('');
      }
      this.autopilot.reload();
      this.overview.reload();
      this.breakdown.reload();
      this.recommendations.reload();
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.runError.set(msg);
      this.toast.error(msg);
    } finally {
      this.runningAutopilot.set(false);
    }
  }
}
