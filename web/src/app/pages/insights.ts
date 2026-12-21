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
  StatusLabel,
  WEEKDAYS,
  formatDate,
  formatDateTime,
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
  PostInsightsReport,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage, sanitizeErrorText } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';
import { Time } from '../shared/time';

const WINDOW_OPTIONS: ZSegmentOption[] = [
  { value: '14', label: '14 Tage' },
  { value: '30', label: '30 Tage' },
  { value: '60', label: '60 Tage (2 Monate)' },
  { value: '90', label: '90 Tage' },
];

const MEDIA_KIND_STATUS: Record<string, StatusLabel> = {
  auto: { label: 'Automatisch', badge: 'info' },
  none: { label: 'Nur Text', badge: 'neutral' },
  text: { label: 'Nur Text', badge: 'neutral' },
  image: { label: 'Bild', badge: 'info' },
  video: { label: 'Video', badge: 'info' },
  audio: { label: 'Audio', badge: 'info' },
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

const CSV_FORMULA_PREFIX = /^\s*[=+\-@|]|^\s*[\t\r\n]/;

interface PlatformBar {
  key: string;
  label: string;
  note?: string;
  scorePct: number;
  engagementsPct: number;
  scoreText: string;
  engagementsText: string;
}

interface BestTimeBar {
  key: string;
  label: string;
  scorePct: number;
  scoreText: string;
  postsText: string;
}

interface DailyTrendBar {
  key: string;
  label: string;
  scorePct: number;
  engagementsPct: number;
  scoreText: string;
  engagementsText: string;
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

function formatWeekday(weekday: number | null | undefined): string {
  if (weekday === null || weekday === undefined || !Number.isInteger(weekday)) {
    return '–';
  }
  return WEEKDAYS[weekday] ?? '–';
}

function formatSlotHour(hour: number | null | undefined): string {
  if (hour === null || hour === undefined || !Number.isFinite(hour)) {
    return '–';
  }
  const clamped = Math.max(0, Math.min(23, Math.trunc(hour)));
  return `${String(clamped).padStart(2, '0')}:00\u00a0Uhr`;
}

function formatScoreValue(score: number | null | undefined): string {
  return score === null || score === undefined || !Number.isFinite(score)
    ? '–'
    : scoreFmt.format(score);
}

/**
 * Neutralizes spreadsheet formula injection (CWE-1236) and applies
 * RFC-4180 quoting for semicolon-delimited CSV cells.
 */
export function formatCsvCell(value: string | number | null | undefined): string {
  if (value === null || value === undefined) {
    return '';
  }
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) {
      return '';
    }
    const numText = String(value);
    return CSV_FORMULA_PREFIX.test(numText) ? `'${numText}` : numText;
  }
  const sanitized = CSV_FORMULA_PREFIX.test(value) ? `'${value}` : value;
  if (/[;"\r\n]/.test(sanitized)) {
    return `"${sanitized.replace(/"/g, '""')}"`;
  }
  return sanitized;
}

/**
 * Builds a UTF-8 BOM, semicolon-delimited, RFC-4180 compliant CSV export
 * for the current insights report with formula-injection neutralization.
 */
export function buildInsightsCsv(
  report: PostInsightsReport,
  community?: CommunityOverview | null,
): string {
  const header: Array<string | number> = [
    'Sektion',
    'Bezeichnung',
    'Plattform',
    'Medientyp',
    'Provider',
    'Modell',
    'Datum',
    'Wochentag',
    'Uhrzeit',
    'Posts',
    'Impressionen',
    'Interaktionen',
    'Likes',
    'Kommentare',
    'Shares',
    'Klicks',
    'Score',
    'Engagement-Rate',
    'URL',
    'Text',
  ];

  const rows: Array<Array<string | number | null | undefined>> = [header];

  rows.push([
    'Übersicht',
    `Letzte ${safeNumber(report.windowDays)} Tage`,
    report.platform ? platformName(report.platform) : 'Alle Plattformen',
    '',
    '',
    '',
    report.generatedAt,
    '',
    '',
    report.totalPosts,
    report.totalImpressions,
    report.totalEngagements,
    '',
    '',
    '',
    '',
    report.avgScore,
    '',
    '',
    '',
  ]);

  for (const post of report.topPosts) {
    rows.push([
      'Top-Post',
      post.publicationId,
      platformName(post.platform),
      statusOf(MEDIA_KIND_STATUS, post.mediaKind || 'none').label,
      post.provider,
      post.model,
      post.publishedAt,
      '',
      '',
      1,
      post.impressions,
      '',
      post.likes,
      post.comments,
      post.shares,
      post.clicks,
      post.score,
      post.engagementRate,
      safeExternalUrl(post.externalUrl) ?? '',
      post.textSnippet,
    ]);
  }

  for (const row of report.byPlatform) {
    rows.push([
      'Plattform',
      platformName(row.platform),
      platformName(row.platform),
      '',
      '',
      '',
      '',
      '',
      '',
      row.posts,
      row.impressions,
      row.engagements,
      '',
      '',
      '',
      '',
      row.avgScore,
      row.avgEngagementRate,
      '',
      '',
    ]);
  }

  for (const row of report.byMediaKind) {
    rows.push([
      'Medientyp',
      statusOf(MEDIA_KIND_STATUS, row.mediaKind || 'none').label,
      '',
      statusOf(MEDIA_KIND_STATUS, row.mediaKind || 'none').label,
      '',
      '',
      '',
      '',
      '',
      row.posts,
      row.impressions,
      row.engagements,
      '',
      '',
      '',
      '',
      row.avgScore,
      row.avgEngagementRate,
      '',
      '',
    ]);
  }

  for (const row of report.byProvider) {
    rows.push([
      'Provider',
      row.provider,
      '',
      '',
      row.provider,
      '',
      '',
      '',
      '',
      row.posts,
      row.impressions,
      row.engagements,
      '',
      '',
      '',
      '',
      row.avgScore,
      '',
      '',
      '',
    ]);
  }

  for (const row of report.topHashtags) {
    const tag = row.tag.startsWith('#') ? row.tag : `#${row.tag}`;
    rows.push([
      'Hashtag',
      tag,
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      row.posts,
      '',
      row.totalEngagements,
      '',
      '',
      '',
      '',
      row.avgScore,
      '',
      '',
      '',
    ]);
  }

  for (const slot of report.bestTimes) {
    rows.push([
      'Beste Zeit',
      `${formatWeekday(slot.weekday)} ${formatSlotHour(slot.hour)}`,
      '',
      '',
      '',
      '',
      '',
      formatWeekday(slot.weekday),
      formatSlotHour(slot.hour),
      slot.posts,
      '',
      '',
      '',
      '',
      '',
      '',
      slot.avgScore,
      '',
      '',
      '',
    ]);
  }

  for (const pt of report.dailyTrend) {
    rows.push([
      'Tagesverlauf',
      pt.date,
      '',
      '',
      '',
      '',
      pt.date,
      '',
      '',
      pt.posts,
      pt.impressions,
      pt.engagements,
      '',
      '',
      '',
      '',
      pt.avgScore,
      '',
      '',
      '',
    ]);
  }

  for (const rec of report.recommendations) {
    rows.push([
      'Empfehlung',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      rec,
    ]);
  }

  if (community) {
    rows.push([
      'Community',
      'Discord Community',
      'Discord',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      '',
      community.interactions24h,
      '',
      '',
      '',
      community.totalClaims,
      '',
      community.dmSuccessRate,
      '',
      `Interaktionen (24 h): ${safeNumber(community.interactions24h)}, Gutschein-Einlösungen: ${safeNumber(community.totalClaims)}, DM-Zustellrate: ${rateFmt.format((Number.isFinite(community.dmSuccessRate) ? community.dmSuccessRate : 0) * 100)} %`,
    ]);
  }

  return `\uFEFF${rows.map((row) => row.map(formatCsvCell).join(';')).join('\r\n')}\r\n`;
}

/**
 * Insights & Autopilot page (/insights): performance analytics over published
 * posts, data-driven recommendations, and daily autopilot status/triggering.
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
      .insights-filters {
        align-items: flex-end;
      }

      .insights-filter-select {
        max-inline-size: 28ch;
        flex: 1 1 22ch;
      }

      .insights-filter-status {
        margin-block-end: var(--space-2);
        color: var(--text-muted);
      }

      @media (width < 40rem) {
        .insights-filter-select {
          max-inline-size: none;
          inline-size: 100%;
          flex-basis: 100%;
        }
      }

      .insights-snippet {
        white-space: normal;
        min-inline-size: 20ch;
        max-inline-size: 42ch;
        overflow-wrap: anywhere;
      }

      .insights-run-summary {
        white-space: normal;
        min-inline-size: 20ch;
        max-inline-size: 48ch;
        overflow-wrap: anywhere;
      }

      .insights-nowrap {
        white-space: nowrap;
      }

      .insights-col-sub {
        display: block;
        font-weight: 400;
        color: var(--text-muted);
      }

      .insights-platform-note {
        margin-block-start: var(--space-1);
        color: var(--text-muted);
        white-space: normal;
      }

      .insights-meta {
        margin-block-start: var(--space-1);
      }

      .insights-divider {
        padding-block-start: var(--space-3);
        border-block-start: thin solid var(--border);
      }

      .insights-toggle-row {
        display: inline-flex;
        align-items: center;
        gap: var(--space-2);
      }

      .insights-community-header {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-2);
        padding: var(--space-3) var(--space-4);
        border-block-end: thin solid var(--border);
      }

      .insights-community-sub {
        margin: 0;
        color: var(--text-muted);
      }

      .insights-presets {
        margin-block-start: var(--space-1);
      }

      .insights-run-links {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        margin-block-start: var(--space-1);
      }

      .insights-chart-block {
        padding: var(--space-4);
        border-block-end: thin solid var(--border);
      }

      .insights-chart-caption {
        margin: 0 0 var(--space-3);
        color: var(--text-muted);
      }

      .insights-chart-legend {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        margin-block-end: var(--space-3);
        color: var(--text-muted);
      }

      .insights-legend-item {
        display: inline-flex;
        align-items: center;
        gap: var(--space-1);
      }

      .insights-legend-swatch {
        display: inline-block;
        inline-size: var(--space-2);
        block-size: var(--space-2);
        border-radius: var(--radius-full);
        background: var(--accent);
      }

      .insights-legend-swatch--secondary {
        background: var(--chart-1);
      }

      .insights-bars {
        display: grid;
        gap: var(--space-3);
        margin: 0;
        padding: 0;
        list-style: none;
      }

      .insights-bar-row {
        display: grid;
        grid-template-columns: minmax(10ch, 16ch) minmax(0, 1fr) minmax(9ch, auto);
        align-items: center;
        gap: var(--space-2) var(--space-3);
      }

      .insights-bar-label {
        min-inline-size: 0;
        overflow-wrap: anywhere;
        font-weight: 500;
      }

      .insights-bar-note {
        display: block;
        font-weight: 400;
        color: var(--text-muted);
      }

      .insights-bar-group {
        display: grid;
        gap: var(--space-1);
        min-inline-size: 0;
      }

      .insights-bar-track {
        display: block;
        inline-size: 100%;
        block-size: var(--space-3);
        overflow: hidden;
        border: thin solid var(--border);
        border-radius: var(--radius-full);
        background: var(--surface-raised);
      }

      .insights-bar-fill {
        display: block;
        block-size: 100%;
        border-radius: var(--radius-full);
        background: var(--accent);
      }

      .insights-bar-fill--secondary {
        background: var(--chart-1);
      }

      .insights-bar-value {
        text-align: end;
        white-space: nowrap;
        font-variant-numeric: tabular-nums;
      }

      .insights-bar-sub {
        display: block;
        color: var(--text-muted);
      }

      @media (width < 40rem) {
        .insights-bar-row {
          grid-template-columns: minmax(0, 1fr) auto;
        }

        .insights-bar-label {
          grid-column: 1 / -1;
        }
      }
    `,
  ],
  template: `
    <z-page-header
      title="Insights &amp; Autopilot"
      sub="Performance-Auswertung veröffentlichter Beiträge und Steuerung der täglichen Beitragserstellung."
    >
      <button
        zBtn="secondary"
        type="button"
        [disabled]="!canExportCsv()"
        (click)="exportCsv()"
      >
        CSV exportieren
      </button>
      <button
        zBtn="ghost"
        type="button"
        [loading]="insights.isLoading() || autopilot.isLoading()"
        [disabled]="insights.isLoading() || autopilot.isLoading()"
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

    @if (insights.error()) {
      <app-load-error
        title="Die Insights konnten nicht geladen werden"
        [error]="insights.error()"
        (retry)="insights.reload()"
      />
    } @else if (insights.isLoading() && !insights.hasValue()) {
      <app-loading label="Insights werden geladen" />
    } @else if (report(); as r) {
      <section aria-label="Kennzahlen-Übersicht" [attr.aria-busy]="insights.isLoading()">
        <z-panel flush>
          <z-metrics>
            <z-metric
              label="Veröffentlichte Posts"
              [value]="num(r.totalPosts)"
              [sub]="windowSub(r.windowDays)"
            />
            <z-metric
              label="Impressionen"
              [value]="num(r.totalImpressions)"
              [sub]="platformFilterSub()"
            />
            <z-metric
              label="Interaktionen"
              [value]="num(r.totalEngagements)"
              sub="Likes / Reaktionen, Shares, Kommentare / Threads, Klicks"
            />
            <z-metric
              label="Ø Beliebtheits-Score"
              [value]="formatScore(r.avgScore)"
              [sub]="'Stand ' + dateTime(r.generatedAt)"
            />
          </z-metrics>
        </z-panel>
      </section>

      @if (hasDiscordData()) {
        <z-alert status="info" icon="info" title="Hinweis zu Discord-Kennzahlen">
          Bei Discord zählen Reaktionen als Likes und Thread-Nachrichten als Kommentare.
          Impressionen, Klicks und Shares liefert Discord nicht; Kennzahlen werden nur für
          Bot-Konten abgerufen (nicht für Webhooks).
        </z-alert>
      }

      <z-panel title="Empfehlungen („Was am besten funktioniert“)" headingLevel="2">
        @if (r.recommendations.length === 0) {
          <p class="app-text z-subtle">
            Sobald genügend Beitragsdaten vorliegen, erscheinen hier datenbasierte Empfehlungen für
            Medientyp, Zeiten und Themen.
          </p>
        } @else {
          <ul class="app-list">
            @for (rec of r.recommendations; track $index) {
              <li>{{ rec }}</li>
            }
          </ul>
        }
      </z-panel>

      @if (r.totalPosts === 0 && r.topPosts.length === 0) {
        <z-panel title="Auswertung im Zeitraum" headingLevel="2">
          <z-empty-state title="Noch keine veröffentlichten Beiträge im gewählten Zeitraum">
            @if (platform() === 'discord') {
              Für Discord wurden im gewählten Zeitraum keine Kennzahlen gefunden. Kennzahlen werden
              nur über Bot-Konten erfasst (Webhooks liefern keine Messwerte).
            } @else {
              Wähle einen größeren Zeitraum oder prüfe den Filter. Sobald Beiträge veröffentlicht
              und Kennzahlen abgerufen sind, erscheinen hier Top-Posts und Vergleiche.
            }
            @if (canResetFilter()) {
              <button
                zEmptyAction
                zBtn="secondary"
                type="button"
                (click)="platform() ? clearFilters() : resetFilters()"
              >
                {{ platform() ? 'Filter zurücksetzen' : '90 Tage anzeigen' }}
              </button>
            }
          </z-empty-state>
        </z-panel>
      } @else {
        <z-panel title="Beliebteste Beiträge (Top-Posts)" headingLevel="2" flush>
          @if (r.topPosts.length === 0) {
            <z-empty-state title="Keine Top-Posts im Zeitraum">
              Für den gewählten Filter wurden keine Beiträge gefunden.
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Beliebteste Beiträge">
              <table zTable>
                <caption class="z-visually-hidden">
                  Beliebteste veröffentlichte Beiträge im Zeitraum von
                  {{
                    r.windowDays
                  }}
                  Tagen
                </caption>
                <thead>
                  <tr>
                    <th scope="col">Beitrag</th>
                    <th scope="col">Plattform</th>
                    <th scope="col">Medientyp</th>
                    <th scope="col">Provider</th>
                    <th scope="col" zNum>Impressionen</th>
                    <th scope="col" zNum>
                      Likes
                      <span class="insights-col-sub caption">/ Reaktionen</span>
                    </th>
                    <th scope="col" zNum>
                      Kommentare
                      <span class="insights-col-sub caption">/ Threads</span>
                    </th>
                    <th scope="col" zNum>Shares</th>
                    <th scope="col" zNum>Klicks</th>
                    <th scope="col" zNum>Score</th>
                    <th scope="col" zNum>Engagement-Rate</th>
                  </tr>
                </thead>
                <tbody>
                  @for (post of r.topPosts; track post.publicationId) {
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
                        <z-badge [status]="mediaKindStatus(post.mediaKind).badge">{{
                          mediaKindStatus(post.mediaKind).label
                        }}</z-badge>
                      </td>
                      <td>
                        <span class="z-mono">{{ post.provider || '–' }}</span>
                        @if (post.model) {
                          <div class="z-subtle z-mono">{{ post.model }}</div>
                        }
                      </td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.impressions) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.likes) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.comments) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.shares) }}</td>
                      <td class="z-mono insights-nowrap" zNum>{{ num(post.clicks) }}</td>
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

        <div class="app-columns">
          <z-panel title="Medientyp-Performance" headingLevel="2" flush>
            @if (r.byMediaKind.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">
                  Noch keine Medientyp-Daten im gewählten Zeitraum.
                </p>
              </div>
            } @else {
              <z-table-container ariaLabel="Performance nach Medientyp">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Performance-Vergleich nach Medientyp
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Medientyp</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Impressionen</th>
                      <th scope="col" zNum>Interaktionen</th>
                      <th scope="col" zNum>Ø Score</th>
                      <th scope="col" zNum>Ø Engagement</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (row of r.byMediaKind; track row.mediaKind) {
                      <tr>
                        <th scope="row">
                          <z-badge [status]="mediaKindStatus(row.mediaKind).badge">{{
                            mediaKindStatus(row.mediaKind).label
                          }}</z-badge>
                        </th>
                        <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(row.impressions) }}</td>
                        <td class="z-mono" zNum>{{ num(row.engagements) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(row.avgScore) }}</td>
                        <td class="z-mono" zNum>{{ formatRate(row.avgEngagementRate) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>

          <z-panel title="Plattform-Performance" headingLevel="2" flush>
            @if (r.byPlatform.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">
                  Noch keine Plattform-Daten im gewählten Zeitraum.
                </p>
              </div>
            } @else {
              <div class="insights-chart-block">
                <div class="insights-chart-legend caption" aria-hidden="true">
                  <span class="insights-legend-item">
                    <span class="insights-legend-swatch"></span>
                    Ø Score
                  </span>
                  <span class="insights-legend-item">
                    <span class="insights-legend-swatch insights-legend-swatch--secondary"></span>
                    Interaktionen
                  </span>
                </div>
                <ul
                  class="insights-bars"
                  aria-label="Plattform-Verteilung nach Ø Beliebtheits-Score und Interaktionen"
                >
                  @for (bar of platformBars(); track bar.key) {
                    <li class="insights-bar-row">
                      <span class="insights-bar-label">
                        {{ bar.label }}
                        @if (bar.note) {
                          <span class="caption insights-bar-note">{{ bar.note }}</span>
                        }
                      </span>
                      <span class="insights-bar-group" aria-hidden="true">
                        <span class="insights-bar-track">
                          <span
                            class="insights-bar-fill"
                            [style.inline-size.%]="bar.scorePct"
                          ></span>
                        </span>
                        <span class="insights-bar-track">
                          <span
                            class="insights-bar-fill insights-bar-fill--secondary"
                            [style.inline-size.%]="bar.engagementsPct"
                          ></span>
                        </span>
                      </span>
                      <span class="insights-bar-value z-mono">
                        <span>
                          <span class="z-visually-hidden">Ø Score </span>{{ bar.scoreText }}
                        </span>
                        <span class="caption insights-bar-sub">
                          {{ bar.engagementsText }}
                          <span aria-hidden="true">Int.</span>
                          <span class="z-visually-hidden">Interaktionen</span>
                        </span>
                      </span>
                    </li>
                  }
                </ul>
              </div>
              <z-table-container ariaLabel="Performance nach Plattform">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Performance-Vergleich nach Plattform
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Plattform</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Impressionen</th>
                      <th scope="col" zNum>Interaktionen</th>
                      <th scope="col" zNum>Ø Score</th>
                      <th scope="col" zNum>Ø Engagement</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (row of r.byPlatform; track row.platform) {
                      <tr>
                        <th scope="row">
                          {{ platformLabel(row.platform) }}
                          @if (row.platform === 'discord') {
                            <div class="caption insights-platform-note">
                              Reaktionen &amp; Threads
                            </div>
                          }
                        </th>
                        <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(row.impressions) }}</td>
                        <td class="z-mono" zNum>{{ num(row.engagements) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(row.avgScore) }}</td>
                        <td class="z-mono" zNum>{{ formatRate(row.avgEngagementRate) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>
        </div>

        <div class="app-columns">
          <z-panel title="KI-Provider-Performance" headingLevel="2" flush>
            @if (r.byProvider.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">
                  Noch keine Provider-Daten im gewählten Zeitraum.
                </p>
              </div>
            } @else {
              <z-table-container ariaLabel="Performance nach KI-Provider">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Performance-Vergleich nach KI-Provider
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Provider</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Impressionen</th>
                      <th scope="col" zNum>Interaktionen</th>
                      <th scope="col" zNum>Ø Score</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (row of r.byProvider; track row.provider) {
                      <tr>
                        <th scope="row" class="z-mono">{{ row.provider || '–' }}</th>
                        <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(row.impressions) }}</td>
                        <td class="z-mono" zNum>{{ num(row.engagements) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(row.avgScore) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>

          <z-panel title="Top-Hashtags" headingLevel="2" flush>
            @if (r.topHashtags.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">
                  Noch keine Hashtag-Daten im gewählten Zeitraum.
                </p>
              </div>
            } @else {
              <z-table-container ariaLabel="Erfolgreichste Hashtags">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Erfolgreichste Hashtags nach Score
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Hashtag</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Interaktionen</th>
                      <th scope="col" zNum>Ø Score</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (row of r.topHashtags; track row.tag) {
                      <tr>
                        <th scope="row" class="z-mono">{{ formatTag(row.tag) }}</th>
                        <td class="z-mono" zNum>{{ num(row.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(row.totalEngagements) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(row.avgScore) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>
        </div>

        <div class="app-columns">
          <z-panel title="Beste Posting-Zeiten" headingLevel="2" flush>
            @if (r.bestTimes.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">
                  Noch keine Zeitfenster-Daten im gewählten Zeitraum.
                </p>
              </div>
            } @else {
              <div class="insights-chart-block">
                <p class="caption insights-chart-caption">Ø Beliebtheits-Score nach Zeitfenster</p>
                <ul
                  class="insights-bars"
                  aria-label="Beste Posting-Zeiten nach Ø Beliebtheits-Score"
                >
                  @for (bar of bestTimeBars(); track bar.key) {
                    <li class="insights-bar-row">
                      <span class="insights-bar-label">{{ bar.label }}</span>
                      <span class="insights-bar-track" aria-hidden="true">
                        <span
                          class="insights-bar-fill"
                          [style.inline-size.%]="bar.scorePct"
                        ></span>
                      </span>
                      <span class="insights-bar-value z-mono">
                        <span>
                          <span class="z-visually-hidden">Ø Score </span>{{ bar.scoreText }}
                        </span>
                        <span class="caption insights-bar-sub">{{ bar.postsText }}</span>
                      </span>
                    </li>
                  }
                </ul>
              </div>
              <z-table-container ariaLabel="Beste Posting-Zeiten">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Beste Wochentage und Uhrzeiten nach Ø Beliebtheits-Score
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Wochentag</th>
                      <th scope="col">Uhrzeit</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Ø Score</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (slot of r.bestTimes; track slot.weekday + '-' + slot.hour) {
                      <tr>
                        <th scope="row">{{ weekdayLabel(slot.weekday) }}</th>
                        <td class="z-mono">{{ formatHour(slot.hour) }}</td>
                        <td class="z-mono" zNum>{{ num(slot.posts) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(slot.avgScore) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>

          <z-panel title="Täglicher Verlauf" headingLevel="2" flush>
            @if (r.dailyTrend.length === 0) {
              <div class="app-panel-inset">
                <p class="app-text z-subtle">
                  Noch kein Tagesverlauf im gewählten Zeitraum.
                </p>
              </div>
            } @else {
              <div class="insights-chart-block">
                <div class="insights-chart-legend caption" aria-hidden="true">
                  <span class="insights-legend-item">
                    <span class="insights-legend-swatch"></span>
                    Ø Score
                  </span>
                  <span class="insights-legend-item">
                    <span class="insights-legend-swatch insights-legend-swatch--secondary"></span>
                    Interaktionen
                  </span>
                </div>
                <ul
                  class="insights-bars"
                  aria-label="Täglicher Verlauf der letzten 14 Tage nach Ø Score und Interaktionen"
                >
                  @for (bar of dailyTrendBars(); track bar.key) {
                    <li class="insights-bar-row">
                      <span class="insights-bar-label z-mono">{{ bar.label }}</span>
                      <span class="insights-bar-group" aria-hidden="true">
                        <span class="insights-bar-track">
                          <span
                            class="insights-bar-fill"
                            [style.inline-size.%]="bar.scorePct"
                          ></span>
                        </span>
                        <span class="insights-bar-track">
                          <span
                            class="insights-bar-fill insights-bar-fill--secondary"
                            [style.inline-size.%]="bar.engagementsPct"
                          ></span>
                        </span>
                      </span>
                      <span class="insights-bar-value z-mono">
                        <span>
                          <span class="z-visually-hidden">Ø Score </span>{{ bar.scoreText }}
                        </span>
                        <span class="caption insights-bar-sub">
                          {{ bar.engagementsText }}
                          <span aria-hidden="true">Int.</span>
                          <span class="z-visually-hidden">Interaktionen</span>
                        </span>
                      </span>
                    </li>
                  }
                </ul>
              </div>
              <z-table-container ariaLabel="Täglicher Verlauf">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Täglicher Verlauf der Kennzahlen
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Datum</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Impressionen</th>
                      <th scope="col" zNum>Interaktionen</th>
                      <th scope="col" zNum>Ø Score</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (pt of r.dailyTrend; track pt.date) {
                      <tr>
                        <th scope="row" class="z-mono">{{ formatTrendDate(pt.date) }}</th>
                        <td class="z-mono" zNum>{{ num(pt.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(pt.impressions) }}</td>
                        <td class="z-mono" zNum>{{ num(pt.engagements) }}</td>
                        <td class="z-mono" zNum>{{ formatScore(pt.avgScore) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>
        </div>
      }
    }

    @if (communityOverview(); as c) {
      <section class="app-content" aria-label="Community-Engagement">
        <z-panel title="Community-Engagement (Discord)" headingLevel="2" flush>
          <div class="insights-community-header">
            <p class="caption insights-community-sub">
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
              <z-badge status="neutral">{{ ap.includeAudio ? 'Audio: Ein' : 'Audio: Optional' }}</z-badge>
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
                    <div class="z-cluster insights-presets" role="group" aria-label="Themen-Vorlagen">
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

  protected readonly windowOptions = WINDOW_OPTIONS;
  protected readonly topicPresets = AUTOPILOT_TOPIC_PRESETS;
  protected readonly windowDays = signal<string>('60');
  protected readonly platform = signal<string>('');
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));

  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });

  protected readonly insights = resource({
    params: () => ({
      days: Number(this.windowDays()) || 60,
      platform: this.platform() || undefined,
      limit: 15,
    }),
    loader: ({ params, abortSignal }) => this.api.postInsights(params, abortSignal),
  });

  protected readonly autopilot = resource({
    loader: ({ abortSignal }) => this.api.autopilotStatus(abortSignal),
  });

  protected readonly community = resource<CommunityOverview | null, undefined>({
    loader: ({ abortSignal }) => this.api.communityOverview(abortSignal).catch(() => null),
  });

  protected readonly platformOptions = computed(() => resourceValue(this.platforms) ?? []);
  protected readonly report = computed(() => resourceValue(this.insights));
  protected readonly autopilotStatus = computed(() => resourceValue(this.autopilot));
  protected readonly communityOverview = computed(() => resourceValue(this.community) ?? null);
  protected readonly recentCommunityActivity = computed<CommunityInteractionLog[]>(() =>
    (this.communityOverview()?.recentActivity ?? []).slice(0, 5),
  );
  protected readonly canExportCsv = computed(() => {
    const r = this.report();
    if (!r || this.insights.isLoading()) {
      return false;
    }
    return (
      r.totalPosts > 0 ||
      r.topPosts.length > 0 ||
      r.byPlatform.length > 0 ||
      r.byMediaKind.length > 0 ||
      r.byProvider.length > 0 ||
      r.topHashtags.length > 0 ||
      r.bestTimes.length > 0 ||
      r.dailyTrend.length > 0
    );
  });
  protected readonly platformBars = computed<PlatformBar[]>(() => {
    const rows = this.report()?.byPlatform ?? [];
    const maxScore = Math.max(0, ...rows.map((row) => finitePositive(row.avgScore)));
    const maxEngagements = Math.max(0, ...rows.map((row) => finitePositive(row.engagements)));
    return rows.map((row, index) => ({
      key: `${index}-${row.platform}`,
      label: platformName(row.platform),
      note: row.platform === 'discord' ? 'Reaktionen & Threads' : undefined,
      scorePct: barPercent(row.avgScore, maxScore),
      engagementsPct: barPercent(row.engagements, maxEngagements),
      scoreText: formatScoreValue(row.avgScore),
      engagementsText: safeNumber(row.engagements),
    }));
  });
  protected readonly bestTimeBars = computed<BestTimeBar[]>(() => {
    const slots = this.report()?.bestTimes ?? [];
    const maxScore = Math.max(0, ...slots.map((slot) => finitePositive(slot.avgScore)));
    return slots.map((slot, index) => ({
      key: `${index}-${slot.weekday}-${Number.isFinite(slot.hour) ? slot.hour : 'na'}`,
      label: `${formatWeekday(slot.weekday)} · ${formatSlotHour(slot.hour)}`,
      scorePct: barPercent(slot.avgScore, maxScore),
      scoreText: formatScoreValue(slot.avgScore),
      postsText: `${safeNumber(slot.posts)} ${slot.posts === 1 ? 'Post' : 'Posts'}`,
    }));
  });
  protected readonly dailyTrendBars = computed<DailyTrendBar[]>(() => {
    const points = (this.report()?.dailyTrend ?? []).slice(-14);
    const maxScore = Math.max(0, ...points.map((pt) => finitePositive(pt.avgScore)));
    const maxEngagements = Math.max(0, ...points.map((pt) => finitePositive(pt.engagements)));
    return points.map((pt, index) => ({
      key: `${index}-${pt.date}`,
      label: formatDate(pt.date),
      scorePct: barPercent(pt.avgScore, maxScore),
      engagementsPct: barPercent(pt.engagements, maxEngagements),
      scoreText: formatScoreValue(pt.avgScore),
      engagementsText: safeNumber(pt.engagements),
    }));
  });
  protected readonly hasDiscordData = computed(() => {
    if (this.platform() === 'discord') {
      return true;
    }
    const r = this.report();
    if (!r) {
      return false;
    }
    return (
      r.byPlatform.some((row) => row.platform === 'discord') ||
      r.topPosts.some((post) => post.platform === 'discord')
    );
  });
  protected readonly canResetFilter = computed(
    () => this.platform() !== '' || this.windowDays() !== '90',
  );
  protected readonly hasNonDefaultFilter = computed(
    () => this.platform() !== '' || this.windowDays() !== '60',
  );
  protected readonly filterSummary = computed(() => {
    if (this.insights.error()) {
      return 'Insights konnten nicht geladen werden.';
    }
    if (this.insights.isLoading() && !this.insights.hasValue()) {
      return 'Insights werden geladen …';
    }
    const r = this.report();
    if (!r) {
      return '';
    }
    const total = safeNumber(r.totalPosts);
    const label = r.totalPosts === 1 ? 'Beitrag' : 'Beiträge';
    const plat = this.insights.isLoading()
      ? r.platform
        ? platformName(r.platform)
        : 'Alle Plattformen'
      : this.platformFilterSub();
    const days = this.windowSub(r.windowDays);
    const prefix = this.insights.isLoading() ? 'Aktualisiert: ' : '';
    return `${prefix}${total} ${label} · ${plat} · ${days}`;
  });

  // Manual trigger form state
  protected readonly topicHint = signal('');
  protected readonly mediaKind = signal<AutopilotMediaKind>('auto');
  protected readonly includeAudio = signal(false);
  protected readonly force = signal(false);
  protected readonly runningAutopilot = signal(false);
  protected readonly runError = signal('');
  protected readonly exportStatus = signal('');

  protected readonly num = safeNumber;
  protected readonly dateTime = formatDateTime;
  protected readonly platformLabel = platformName;
  protected readonly sanitizeError = sanitizeErrorText;

  protected windowSub(days: number | null | undefined): string {
    return `letzte ${safeNumber(days)} Tage`;
  }

  protected platformFilterSub(): string {
    const plat = this.platform();
    return plat ? platformName(plat) : 'Alle Plattformen';
  }

  protected formatScore(score: number | null | undefined): string {
    return formatScoreValue(score);
  }

  /** Engagement rate formatted as German percent (ratio 0..1 from API -> e.g. `6,5 %`). */
  protected formatRate(rate: number | null | undefined): string {
    if (rate === null || rate === undefined || !Number.isFinite(rate)) {
      return '–';
    }
    return `${rateFmt.format(rate * 100)}\u00a0%`;
  }

  protected formatTag(tag: string): string {
    return tag.startsWith('#') ? tag : `#${tag}`;
  }

  protected weekdayLabel(weekday: number | null | undefined): string {
    return formatWeekday(weekday);
  }

  protected formatHour(hour: number | null | undefined): string {
    return formatSlotHour(hour);
  }

  protected formatTrendDate(value: string): string {
    return formatDate(value);
  }

  protected mediaKindStatus(kind: string | undefined): StatusLabel {
    return statusOf(MEDIA_KIND_STATUS, kind ?? 'none');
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

  protected exportCsv(): void {
    const r = this.report();
    if (!r || !this.canExportCsv()) {
      return;
    }
    const days =
      Number.isFinite(r.windowDays) && r.windowDays > 0
        ? Math.trunc(r.windowDays)
        : Number(this.windowDays()) || 60;
    const csv = buildInsightsCsv(r, this.communityOverview());
    const blob = new Blob([csv], { type: 'text/csv;charset=utf-8;' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = `insights-${days}d.csv`;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    this.exportStatus.set('Insights als CSV exportiert.');
    this.toast.success('Insights als CSV exportiert.');
  }

  protected refreshAll(): void {
    this.exportStatus.set('');
    if (this.platforms.error()) {
      this.platforms.reload();
    }
    this.insights.reload();
    this.autopilot.reload();
    this.community.reload();
  }

  protected clearFilters(): void {
    this.exportStatus.set('');
    this.platform.set('');
    this.windowDays.set('60');
  }

  protected resetFilters(): void {
    this.exportStatus.set('');
    this.platform.set('');
    this.windowDays.set('90');
  }

  protected safeUrl(url: string | null | undefined): string | null {
    return safeExternalUrl(url);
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
      this.insights.reload();
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.runError.set(msg);
      this.toast.error(msg);
    } finally {
      this.runningAutopilot.set(false);
    }
  }
}
