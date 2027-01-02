import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZAlertAction,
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
import { ApiError } from '../core/api-client';
import {
  BadgeStatus,
  StatusLabel,
  WEEKDAYS,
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
  HashtagBreakdown,
  InsightsBreakdown,
  InsightsExportFormat,
  InsightsFilter,
  InsightsOverview,
  InsightsRecommendations,
  PillarPerformance,
  PlatformBreakdown,
  RecommendationSeverity,
  TopPost,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage, sanitizeErrorText } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';
import { Time } from '../shared/time';
import { InsightsHeatmap } from './insights-heatmap';
import { InsightsTrendChart } from './insights-trend-chart';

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

export type PillarSortKey =
  | 'pillarName'
  | 'posts'
  | 'sharePct'
  | 'reach'
  | 'medianEngagementRate'
  | 'avgEngagementRate'
  | 'avgScore';

export type PlatformSortKey =
  | 'platform'
  | 'posts'
  | 'reach'
  | 'medianEngagementRate'
  | 'avgEngagementRate'
  | 'medianScore'
  | 'avgScore';

export type HashtagSortKey =
  | 'tag'
  | 'posts'
  | 'reach'
  | 'engagements'
  | 'medianEngagementRate'
  | 'medianScore'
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

function compareFiniteNumbers(
  av: number | null | undefined,
  bv: number | null | undefined,
  dir: 1 | -1,
): number {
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

function normalizeHashtag(tag: string | null | undefined): string {
  const cleaned = (tag ?? '').trim().replace(/^#+/, '');
  return cleaned ? `#${cleaned}` : '–';
}

function hashtagEngagementsValue(row: HashtagBreakdown): number | undefined {
  return row.engagements ?? row.totalEngagements;
}

/**
 * Insights & Autopilot page (/insights): social performance analytics
 * (overview, data freshness/sync, SVG trend chart, format/platform/hashtag/pillar
 * breakdowns, Berlin heatmap), pipeline health, recommendations/anomalies,
 * top/flop posts, community hub summary, and daily autopilot management.
 */
@Component({
  selector: 'app-insights-page',
  imports: [
    InsightsHeatmap,
    InsightsTrendChart,
    LoadError,
    Loading,
    RouterLink,
    Time,
    ZAlert,
    ZAlertAction,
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
      .insights-filter-status { margin-block-end: var(--space-2); }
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
      .insights-freshness,
      .insights-panel-bar { justify-content: space-between; }
      .insights-panel-bar { border-block-end: thin solid var(--border); }
      .insights-panel-sub,
      .insights-rec-detail { margin: 0; }
      .insights-chart-block { padding: var(--space-4); border-block-end: thin solid var(--border); }
      .insights-chart-legend { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2) var(--space-3); }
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
      .insights-rec-item { display: grid; gap: var(--space-1); padding: var(--space-3); border: thin solid var(--border); border-radius: var(--radius-md); background: var(--surface-raised); }
      .insights-rec-head,
      .insights-run-links { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); }
      .insights-rec-title { font-weight: 600; }
      .insights-snippet,
      .insights-run-summary { white-space: normal; min-inline-size: 20ch; max-inline-size: 44ch; overflow-wrap: anywhere; }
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
    <span class="z-visually-hidden" role="status" aria-live="polite">{{ syncStatus() }}</span>
    <span class="z-visually-hidden" role="status" aria-live="polite">{{ sortStatus() }}</span>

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
    <p class="app-text z-muted insights-filter-status" role="status" aria-live="polite">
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
              <span class="caption z-muted">ggü. Vorperiode:</span>
              @for (item of deltaBadges(); track item.key) {
                <z-badge [status]="item.status">{{ item.label }} {{ item.text }}</z-badge>
              }
            </div>
          }
          <div class="insights-delta-strip insights-freshness" aria-label="Datenaktualität">
            <div class="z-cluster caption z-muted">
              @if (coverageCount(ov) !== null) {
                <span>
                  <span class="z-mono">{{ num(coverageCount(ov)) }}</span> von
                  <span class="z-mono">{{ num(ov.current.posts) }}</span> Beiträgen mit Kennzahlen
                </span>
              }
              @if (ov.lastMetricFetchedAt) {
                <span>
                  Letzter Abruf: <app-time [value]="ov.lastMetricFetchedAt" withDate />
                </span>
              } @else if (ov.generatedAt) {
                <span>Stand: <app-time [value]="ov.generatedAt" withDate /></span>
              }
            </div>
            @if (canEdit()) {
              <button
                zBtn="secondary"
                size="sm"
                type="button"
                [loading]="syncingMetrics()"
                [disabled]="syncingMetrics()"
                (click)="syncMetrics()"
              >
                Kennzahlen synchronisieren
              </button>
            }
          </div>
        </z-panel>
      </section>

      @if (showNoMetricsAlert(ov)) {
        <z-alert status="info" icon="info" title="Noch keine Plattform-Kennzahlen erfasst">
          Für {{ num(ov.current.posts) }}
          {{ ov.current.posts === 1 ? 'veröffentlichten Beitrag' : 'veröffentlichte Beiträge' }}
          liegen im gewählten Zeitraum noch keine abgerufenen Kennzahlen vor.
          @if (canEdit()) {
            <button
              zAlertAction
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="syncingMetrics()"
              [disabled]="syncingMetrics()"
              (click)="syncMetrics()"
            >
              Kennzahlen jetzt synchronisieren
            </button>
          }
        </z-alert>
      }

      @if (showLowSampleWarning(ov)) {
        <z-alert status="warning" icon="warning" [title]="lowSampleTitle(ov)">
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
          <app-insights-trend-chart [overview]="ov" />
        </z-panel>
      }
    }

    @if (breakdown.error()) {
      <app-load-error
        title="Die Aufschlüsselungen konnten nicht geladen werden"
        [error]="breakdown.error()"
        (retry)="breakdown.reload()"
      />
    } @else if (breakdown.isLoading() && !breakdown.hasValue()) {
      <app-loading label="Aufschlüsselungen werden geladen" />
    } @else if (breakdownData(); as bd) {
      @if (hasBreakdownContent(bd)) {
        <section
          class="app-content"
          aria-label="Performance-Aufschlüsselung"
          [attr.aria-busy]="breakdown.isLoading()"
        >
          <z-panel title="Format-Vergleich" headingLevel="2" flush>
            @if (bd.byFormat.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">Noch keine Format-Daten im gewählten Zeitraum.</p>
              </div>
            } @else {
              <div class="insights-chart-block">
                <div class="insights-chart-legend caption z-muted" aria-hidden="true">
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
                          <span class="caption z-mono z-muted insights-bar-note">{{
                            bar.model
                          }}</span>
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
                        <span class="caption z-muted insights-bar-sub">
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
                            <div class="caption z-mono z-muted insights-platform-note">
                              {{ row.model }}
                            </div>
                          }
                        </th>
                        <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                        <td class="z-mono" zNum>{{ formatRate(row.medianEngagementRate) }}</td>
                        <td class="z-mono" zNum>{{ formatRate(row.avgEngagementRate) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(row.medianScore) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(row.avgScore) }}</td>
                        <td class="z-mono" zNum>
                          {{ num(row.reach) }}
                          <span class="caption z-muted insights-col-sub">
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
            <z-panel title="Plattform-Vergleich" headingLevel="2" flush>
              @if (platform()) {
                <div class="insights-panel-bar">
                  <p class="caption z-muted insights-panel-sub">
                    Aktiver Filter: {{ platformLabel(platform()) }}.
                  </p>
                  <button zBtn="ghost" size="sm" type="button" (click)="platform.set('')">
                    Alle Plattformen
                  </button>
                </div>
              }
              @if (sortedPlatforms().length === 0) {
                <div class="app-panel-inset">
                  <p class="app-text z-subtle">Noch keine Plattform-Daten im gewählten Zeitraum.</p>
                </div>
              } @else {
                <z-table-container ariaLabel="Plattform-Vergleich">
                  <table zTable>
                    <caption class="z-visually-hidden">
                      Performance nach Plattform im gewählten Zeitraum
                    </caption>
                    <thead>
                      <tr>
                        <th scope="col" [attr.aria-sort]="platformAriaSort('platform')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePlatformSort('platform')"
                          >
                            Plattform
                            <span class="z-muted" aria-hidden="true">{{
                              platformSortArrow('platform')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="platformAriaSort('posts')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePlatformSort('posts')"
                          >
                            Beiträge (n)
                            <span class="z-muted" aria-hidden="true">{{
                              platformSortArrow('posts')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="platformAriaSort('reach')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePlatformSort('reach')"
                          >
                            Reichweite
                            <span class="z-muted" aria-hidden="true">{{
                              platformSortArrow('reach')
                            }}</span>
                          </button>
                        </th>
                        <th
                          scope="col"
                          zNum
                          [attr.aria-sort]="platformAriaSort('medianEngagementRate')"
                        >
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePlatformSort('medianEngagementRate')"
                          >
                            Median Engagement
                            <span class="z-muted" aria-hidden="true">{{
                              platformSortArrow('medianEngagementRate')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="platformAriaSort('medianScore')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePlatformSort('medianScore')"
                          >
                            Median Score
                            <span class="z-muted" aria-hidden="true">{{
                              platformSortArrow('medianScore')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="platformAriaSort('avgScore')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePlatformSort('avgScore')"
                          >
                            Ø Score
                            <span class="z-muted" aria-hidden="true">{{
                              platformSortArrow('avgScore')
                            }}</span>
                          </button>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (row of sortedPlatforms(); track row.platform) {
                        <tr>
                          <th scope="row">
                            {{ platformLabel(row.platform) }}
                            @if (row.postsWithMetrics !== undefined) {
                              <span class="caption z-muted insights-col-sub">
                                {{ num(row.postsWithMetrics) }}/{{ num(row.posts) }} erfasst
                              </span>
                            }
                          </th>
                          <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                          <td class="z-mono" zNum>
                            {{ num(row.reach ?? 0) }}
                            @if (row.medianReach !== undefined) {
                              <span class="caption z-muted insights-col-sub">
                                Med. {{ num(Math.round(finiteOrZero(row.medianReach))) }}
                              </span>
                            }
                          </td>
                          <td class="z-mono" zNum>
                            {{ formatRate(row.medianEngagementRate ?? row.avgEngagementRate) }}
                          </td>
                          <td class="z-mono" zNum>
                            {{ formatScore(row.medianScore ?? row.avgScore) }}
                          </td>
                          <td class="z-mono" zNum>{{ formatScore(row.avgScore) }}</td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              }
            </z-panel>

            <z-panel title="Top-Hashtags" headingLevel="2" flush>
              @if (sortedHashtags().length === 0) {
                <div class="app-panel-inset">
                  <p class="app-text z-subtle">Noch keine Hashtag-Daten im gewählten Zeitraum.</p>
                </div>
              } @else {
                <z-table-container ariaLabel="Top-Hashtags">
                  <table zTable>
                    <caption class="z-visually-hidden">
                      Häufigste und erfolgreichste Hashtags im gewählten Zeitraum
                    </caption>
                    <thead>
                      <tr>
                        <th scope="col" [attr.aria-sort]="hashtagAriaSort('tag')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="toggleHashtagSort('tag')"
                          >
                            Hashtag
                            <span class="z-muted" aria-hidden="true">{{
                              hashtagSortArrow('tag')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="hashtagAriaSort('posts')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="toggleHashtagSort('posts')"
                          >
                            Beiträge (n)
                            <span class="z-muted" aria-hidden="true">{{
                              hashtagSortArrow('posts')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="hashtagAriaSort('reach')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="toggleHashtagSort('reach')"
                          >
                            Reichweite
                            <span class="z-muted" aria-hidden="true">{{
                              hashtagSortArrow('reach')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="hashtagAriaSort('engagements')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="toggleHashtagSort('engagements')"
                          >
                            Interaktionen
                            <span class="z-muted" aria-hidden="true">{{
                              hashtagSortArrow('engagements')
                            }}</span>
                          </button>
                        </th>
                        <th
                          scope="col"
                          zNum
                          [attr.aria-sort]="hashtagAriaSort('medianEngagementRate')"
                        >
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="toggleHashtagSort('medianEngagementRate')"
                          >
                            Median Engagement
                            <span class="z-muted" aria-hidden="true">{{
                              hashtagSortArrow('medianEngagementRate')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="hashtagAriaSort('medianScore')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="toggleHashtagSort('medianScore')"
                          >
                            Median Score
                            <span class="z-muted" aria-hidden="true">{{
                              hashtagSortArrow('medianScore')
                            }}</span>
                          </button>
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (row of sortedHashtags(); track row.tag) {
                        <tr>
                          <th scope="row" class="z-mono">{{ formatHashtag(row.tag) }}</th>
                          <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                          <td class="z-mono" zNum>{{ num(row.reach ?? 0) }}</td>
                          <td class="z-mono" zNum>{{ num(hashtagEngagements(row) ?? 0) }}</td>
                          <td class="z-mono" zNum>
                            {{ formatRate(row.medianEngagementRate ?? row.avgEngagementRate) }}
                          </td>
                          <td class="z-mono" zNum>
                            {{ formatScore(row.medianScore ?? row.avgScore) }}
                          </td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              }
            </z-panel>
          </div>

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
                            class="z-table__sort"
                            (click)="togglePillarSort('pillarName')"
                          >
                            Pillar
                            <span class="z-muted" aria-hidden="true">{{
                              pillarSortArrow('pillarName')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('posts')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePillarSort('posts')"
                          >
                            Beiträge (n)
                            <span class="z-muted" aria-hidden="true">{{
                              pillarSortArrow('posts')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('sharePct')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePillarSort('sharePct')"
                          >
                            Anteil %
                            <span class="z-muted" aria-hidden="true">{{
                              pillarSortArrow('sharePct')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('reach')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePillarSort('reach')"
                          >
                            Reichweite
                            <span class="z-muted" aria-hidden="true">{{
                              pillarSortArrow('reach')
                            }}</span>
                          </button>
                        </th>
                        <th
                          scope="col"
                          zNum
                          [attr.aria-sort]="pillarAriaSort('medianEngagementRate')"
                        >
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePillarSort('medianEngagementRate')"
                          >
                            Median Engagement
                            <span class="z-muted" aria-hidden="true">{{
                              pillarSortArrow('medianEngagementRate')
                            }}</span>
                          </button>
                        </th>
                        <th
                          scope="col"
                          zNum
                          [attr.aria-sort]="pillarAriaSort('avgEngagementRate')"
                        >
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePillarSort('avgEngagementRate')"
                          >
                            Ø Engagement
                            <span class="z-muted" aria-hidden="true">{{
                              pillarSortArrow('avgEngagementRate')
                            }}</span>
                          </button>
                        </th>
                        <th scope="col" zNum [attr.aria-sort]="pillarAriaSort('avgScore')">
                          <button
                            type="button"
                            class="z-table__sort"
                            (click)="togglePillarSort('avgScore')"
                          >
                            Ø Score
                            <span class="z-muted" aria-hidden="true">{{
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
                          <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                          <td class="z-mono" zNum>{{ formatPercent(row.sharePct) }}</td>
                          <td class="z-mono" zNum>{{ num(row.reach) }}</td>
                          <td class="z-mono" zNum>{{ formatRate(row.medianEngagementRate) }}</td>
                          <td class="z-mono" zNum>{{ formatRate(row.avgEngagementRate) }}</td>
                          <td class="z-mono" zNum>{{ formatScore(row.avgScore) }}</td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              }
            </z-panel>

            <z-panel title="Wochentag × Uhrzeit-Heatmap (Europe/Berlin)" headingLevel="2">
              <app-insights-heatmap [slots]="bd.heatmap" />
            </z-panel>
          </div>
        </section>
      }

      <section
        class="app-content"
        aria-label="Pipeline- und Produktions-Gesundheit"
        [attr.aria-busy]="breakdown.isLoading()"
      >
        <z-panel title="Pipeline- &amp; Produktions-Gesundheit" headingLevel="2" flush>
          <div class="insights-panel-bar">
            <p class="caption z-muted insights-panel-sub">
              Technische Zustell-, Medien- und KI-Kennzahlen — getrennt von der Social-Performance.
            </p>
            <z-badge [status]="bd.pipelineHealth.errorRate > 0.1 ? 'warning' : 'success'" dot>
              {{ bd.pipelineHealth.errorRate > 0.1 ? 'Erhöhte Fehlerrate' : 'Pipeline stabil' }}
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
    } @else if (recommendations.isLoading() && !recommendations.hasValue()) {
      <app-loading label="Empfehlungen und Rankings werden geladen" />
    } @else if (recommendationsData(); as rec) {
      <section
        class="app-content"
        aria-label="Empfehlungen, Ausreißer und Beitrags-Ranking"
        [attr.aria-busy]="recommendations.isLoading()"
      >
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
                    <p class="z-muted insights-rec-detail">{{ item.detail }}</p>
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
                        <td class="z-mono" zNum>
                          {{ formatScore(an.score) }} / {{ formatScore(an.medianScore) }}
                        </td>
                        <td class="z-mono" zNum>{{ formatRatio(an.ratio) }}</td>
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
            <p class="caption z-muted insights-panel-sub">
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
              [ariaLabel]="postRankingMode() === 'top' ? 'Top-Beiträge' : 'Flop-Beiträge'"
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
                      <span class="z-muted insights-col-sub caption">/ Reaktionen</span>
                    </th>
                    <th scope="col" zNum>
                      Kommentare
                      <span class="z-muted insights-col-sub caption">/ Threads</span>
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
                          <div class="caption z-muted insights-platform-note">
                            Reaktionen &amp; Threads
                          </div>
                        }
                      </td>
                      <td>
                        <z-badge [status]="mediaKindStatus(post.mediaKind).badge">
                          {{ post.formatLabel || mediaKindStatus(post.mediaKind).label }}
                        </z-badge>
                        @if (post.pillarName) {
                          <div class="caption z-muted insights-platform-note">
                            {{ post.pillarName }}
                          </div>
                        }
                      </td>
                      <td class="z-mono" zNum>{{ num(post.reach) }}</td>
                      <td class="z-mono" zNum>{{ num(post.likes) }}</td>
                      <td class="z-mono" zNum>{{ num(post.comments) }}</td>
                      <td class="z-mono" zNum>{{ num(post.saves ?? 0) }}</td>
                      <td class="z-mono" zNum>{{ num(post.shares) }}</td>
                      <td class="z-mono" zNum>{{ formatScore(post.score) }}</td>
                      <td class="z-mono" zNum>{{ formatRate(post.engagementRate) }}</td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>
      </section>
    }

    @if (community.error()) {
      <app-load-error
        title="Die Community-Kennzahlen konnten nicht geladen werden"
        [error]="community.error()"
        (retry)="community.reload()"
      />
    } @else if (community.isLoading() && !community.hasValue()) {
      <app-loading label="Community-Kennzahlen werden geladen" />
    } @else if (communityOverview(); as c) {
      <section class="app-content" aria-label="Community-Engagement">
        <z-panel title="Community-Engagement (Discord)" headingLevel="2" flush>
          <div class="insights-panel-bar">
            <p class="caption z-muted insights-panel-sub">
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
                      <td class="z-mono">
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

    <section class="app-content" aria-label="Täglicher Post (Autopilot)">
      <z-panel title="Täglicher Post (Autopilot)" headingLevel="2">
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
                          <td class="z-mono">{{ runDateLabel(run) }}</td>
                          <td>{{ triggerLabel(run.trigger) }}</td>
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
  protected readonly topicPresets = AUTOPILOT_TOPIC_PRESETS;

  protected readonly windowDays = signal<string>('30');
  protected readonly platform = signal<string>('');
  protected readonly postRankingMode = signal<string>('top');
  protected readonly pillarSortKey = signal<PillarSortKey>('reach');
  protected readonly pillarSortDir = signal<SortDirection>('desc');
  protected readonly platformSortKey = signal<PlatformSortKey>('medianScore');
  protected readonly platformSortDir = signal<SortDirection>('desc');
  protected readonly hashtagSortKey = signal<HashtagSortKey>('medianScore');
  protected readonly hashtagSortDir = signal<SortDirection>('desc');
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
    loader: async ({ abortSignal }) => {
      try {
        return await this.api.communityOverview(abortSignal);
      } catch (err) {
        if (err instanceof ApiError && (err.status === 403 || err.status === 404)) {
          return null;
        }
        throw err;
      }
    },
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
  protected readonly syncingMetrics = signal(false);
  protected readonly syncStatus = signal('');
  protected readonly sortStatus = signal('');

  protected readonly canExport = computed(() => {
    if (this.exportingFormat() !== null || this.overview.isLoading()) {
      return false;
    }
    const ov = this.overviewData();
    if (!ov) {
      return false;
    }
    const bd = this.breakdownData();
    return (
      finitePositive(ov.current.posts) > 0 ||
      finitePositive(ov.sampleSize) > 0 ||
      ov.series.length > 0 ||
      (bd?.byFormat.length ?? 0) > 0 ||
      (bd?.byPlatform?.length ?? 0) > 0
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
      out.push({
        key: 'reach',
        label: 'Reichweite',
        text: reach,
        status: deltaBadgeStatus(d.reachPct),
      });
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
      out.push({
        key: 'posts',
        label: 'Beiträge',
        text: posts,
        status: deltaBadgeStatus(d.postsPct),
      });
    }
    const saves = formatSignedDeltaPct(d.savesPct);
    if (saves) {
      out.push({
        key: 'saves',
        label: 'Saves',
        text: saves,
        status: deltaBadgeStatus(d.savesPct),
      });
    }
    return out;
  });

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

  protected readonly sortedPlatforms = computed<PlatformBreakdown[]>(() => {
    const rows = [...(this.breakdownData()?.byPlatform ?? [])];
    const key = this.platformSortKey();
    const dir: 1 | -1 = this.platformSortDir() === 'asc' ? 1 : -1;
    return rows.sort((a, b) => {
      if (key === 'platform') {
        return platformName(a.platform).localeCompare(platformName(b.platform), 'de') * dir;
      }
      if (key === 'medianScore') {
        return compareFiniteNumbers(a.medianScore ?? a.avgScore, b.medianScore ?? b.avgScore, dir);
      }
      if (key === 'medianEngagementRate') {
        return compareFiniteNumbers(
          a.medianEngagementRate ?? a.avgEngagementRate,
          b.medianEngagementRate ?? b.avgEngagementRate,
          dir,
        );
      }
      return compareFiniteNumbers(a[key], b[key], dir);
    });
  });

  protected readonly sortedHashtags = computed<HashtagBreakdown[]>(() => {
    const rows = [...(this.breakdownData()?.byHashtag ?? [])];
    const key = this.hashtagSortKey();
    const dir: 1 | -1 = this.hashtagSortDir() === 'asc' ? 1 : -1;
    return rows.sort((a, b) => {
      if (key === 'tag') {
        return normalizeHashtag(a.tag).localeCompare(normalizeHashtag(b.tag), 'de') * dir;
      }
      if (key === 'engagements') {
        return compareFiniteNumbers(hashtagEngagementsValue(a), hashtagEngagementsValue(b), dir);
      }
      if (key === 'medianScore') {
        return compareFiniteNumbers(a.medianScore ?? a.avgScore, b.medianScore ?? b.avgScore, dir);
      }
      if (key === 'medianEngagementRate') {
        return compareFiniteNumbers(
          a.medianEngagementRate ?? a.avgEngagementRate,
          b.medianEngagementRate ?? b.avgEngagementRate,
          dir,
        );
      }
      return compareFiniteNumbers(a[key], b[key], dir);
    });
  });

  protected readonly sortedPillars = computed<PillarPerformance[]>(() => {
    const rows = [...(this.breakdownData()?.byPillar ?? [])];
    const key = this.pillarSortKey();
    const dir: 1 | -1 = this.pillarSortDir() === 'asc' ? 1 : -1;
    return rows.sort((a, b) => {
      if (key === 'pillarName') {
        return (a.pillarName || a.pillarId).localeCompare(b.pillarName || b.pillarId, 'de') * dir;
      }
      return compareFiniteNumbers(a[key], b[key], dir);
    });
  });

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
    if (this.breakdownData()?.byPlatform?.some((p) => p.platform === 'discord')) {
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
  protected readonly formatHashtag = normalizeHashtag;
  protected readonly hashtagEngagements = hashtagEngagementsValue;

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

  protected coverageCount(ov: InsightsOverview): number | null {
    const raw = ov.postsWithMetrics ?? ov.current.postsWithMetrics;
    if (typeof raw !== 'number' || !Number.isFinite(raw) || raw < 0) {
      return null;
    }
    return Math.trunc(raw);
  }

  protected showNoMetricsAlert(ov: InsightsOverview): boolean {
    return finitePositive(ov.current.posts) > 0 && this.coverageCount(ov) === 0;
  }

  protected hasBreakdownContent(bd: InsightsBreakdown): boolean {
    return (
      !this.isEmptyOverview(this.overviewData()) ||
      bd.byFormat.length > 0 ||
      bd.byPillar.length > 0 ||
      (bd.byPlatform?.length ?? 0) > 0 ||
      (bd.byHashtag?.length ?? 0) > 0 ||
      bd.heatmap.length > 0
    );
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

  protected togglePillarSort(key: PillarSortKey): void {
    const nextDir: SortDirection =
      this.pillarSortKey() === key
        ? this.pillarSortDir() === 'asc'
          ? 'desc'
          : 'asc'
        : key === 'pillarName'
          ? 'asc'
          : 'desc';
    this.pillarSortKey.set(key);
    this.pillarSortDir.set(nextDir);
    this.sortStatus.set(
      `Pillar-Performance sortiert (${nextDir === 'asc' ? 'aufsteigend' : 'absteigend'}).`,
    );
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

  protected togglePlatformSort(key: PlatformSortKey): void {
    const nextDir: SortDirection =
      this.platformSortKey() === key
        ? this.platformSortDir() === 'asc'
          ? 'desc'
          : 'asc'
        : key === 'platform'
          ? 'asc'
          : 'desc';
    this.platformSortKey.set(key);
    this.platformSortDir.set(nextDir);
    this.sortStatus.set(
      `Plattform-Vergleich sortiert (${nextDir === 'asc' ? 'aufsteigend' : 'absteigend'}).`,
    );
  }

  protected platformAriaSort(key: PlatformSortKey): 'ascending' | 'descending' | 'none' {
    if (this.platformSortKey() !== key) {
      return 'none';
    }
    return this.platformSortDir() === 'asc' ? 'ascending' : 'descending';
  }

  protected platformSortArrow(key: PlatformSortKey): string {
    if (this.platformSortKey() !== key) {
      return '↕';
    }
    return this.platformSortDir() === 'asc' ? '↑' : '↓';
  }

  protected toggleHashtagSort(key: HashtagSortKey): void {
    const nextDir: SortDirection =
      this.hashtagSortKey() === key
        ? this.hashtagSortDir() === 'asc'
          ? 'desc'
          : 'asc'
        : key === 'tag'
          ? 'asc'
          : 'desc';
    this.hashtagSortKey.set(key);
    this.hashtagSortDir.set(nextDir);
    this.sortStatus.set(
      `Top-Hashtags sortiert (${nextDir === 'asc' ? 'aufsteigend' : 'absteigend'}).`,
    );
  }

  protected hashtagAriaSort(key: HashtagSortKey): 'ascending' | 'descending' | 'none' {
    if (this.hashtagSortKey() !== key) {
      return 'none';
    }
    return this.hashtagSortDir() === 'asc' ? 'ascending' : 'descending';
  }

  protected hashtagSortArrow(key: HashtagSortKey): string {
    if (this.hashtagSortKey() !== key) {
      return '↕';
    }
    return this.hashtagSortDir() === 'asc' ? '↑' : '↓';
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

  protected async syncMetrics(): Promise<void> {
    if (this.syncingMetrics() || !this.canEdit()) {
      return;
    }
    this.syncingMetrics.set(true);
    this.syncStatus.set('');
    try {
      const res = await this.api.syncInsights();
      const cooldown = finitePositive(res.cooldownSeconds);
      if (cooldown > 0 && finitePositive(res.stored) === 0 && finitePositive(res.checked) === 0) {
        const msg = `Kennzahlen wurden gerade erst synchronisiert. Bitte warte ${safeNumber(Math.ceil(cooldown))} Sekunden.`;
        this.syncStatus.set(msg);
        this.toast.info(msg);
        return;
      }
      const checked = finitePositive(res.checked);
      const stored = finitePositive(res.stored);
      const errors = finitePositive(res.errors);
      let msg: string;
      if (stored > 0) {
        msg = `Kennzahlen synchronisiert: ${safeNumber(stored)} aktualisiert (${safeNumber(checked)} geprüft).`;
        if (errors > 0) {
          msg += ` ${safeNumber(errors)} Fehler.`;
        }
        this.toast.success(msg);
      } else if (errors > 0) {
        msg = `Synchronisierung abgeschlossen: ${safeNumber(checked)} geprüft, ${safeNumber(errors)} Fehler.`;
        this.toast.show(msg, { status: 'warning' });
      } else {
        msg = `Kennzahlen sind aktuell (${safeNumber(checked)} geprüft).`;
        this.toast.success(msg);
      }
      this.syncStatus.set(msg);
      this.overview.reload();
      this.breakdown.reload();
      this.recommendations.reload();
    } catch (err) {
      let msg: string;
      if (err instanceof ApiError && err.status === 429) {
        msg =
          'Synchronisierung kurz pausiert (Cooldown). Bitte versuche es in wenigen Sekunden erneut.';
        this.toast.info(msg);
      } else if (err instanceof ApiError && err.status === 409) {
        msg = 'Eine Kennzahlen-Synchronisierung läuft bereits. Bitte warte einen Moment.';
        this.toast.info(msg);
      } else if (err instanceof ApiError && err.status === 503) {
        msg = 'Kennzahlen-Synchronisierung ist derzeit nicht verfügbar oder nicht konfiguriert.';
        this.toast.show(msg, { status: 'warning' });
      } else {
        msg = actionErrorMessage(err);
        this.toast.error(msg);
      }
      this.syncStatus.set(msg);
    } finally {
      this.syncingMetrics.set(false);
    }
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
    this.syncStatus.set('');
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
