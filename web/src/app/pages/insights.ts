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
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage } from '../shared/action-error';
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

const rateFmt = new Intl.NumberFormat('de-DE', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

const scoreFmt = new Intl.NumberFormat('de-DE', {
  maximumFractionDigits: 1,
});

function safeNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '–';
  }
  return formatNumber(value);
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
    `,
  ],
  template: `
    <z-page-header
      title="Insights &amp; Autopilot"
      sub="Performance-Auswertung veröffentlichter Beiträge und Steuerung der täglichen Beitragserstellung."
    >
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
              <button zEmptyAction zBtn="secondary" type="button" (click)="resetFilters()">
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
              <z-badge status="neutral">Audio: Optional</z-badge>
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
                              <span>{{ run.error }}</span>
                            } @else if (run.summary) {
                              <span>{{ run.summary }}</span>
                            } @else {
                              <span class="z-subtle">–</span>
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

  protected readonly platformOptions = computed(() => resourceValue(this.platforms) ?? []);
  protected readonly report = computed(() => resourceValue(this.insights));
  protected readonly autopilotStatus = computed(() => resourceValue(this.autopilot));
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
    const plat = this.platformFilterSub();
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

  protected readonly num = safeNumber;
  protected readonly dateTime = formatDateTime;
  protected readonly platformLabel = platformName;

  protected windowSub(days: number | null | undefined): string {
    return `letzte ${safeNumber(days)} Tage`;
  }

  protected platformFilterSub(): string {
    const plat = this.platform();
    return plat ? platformName(plat) : 'Alle Plattformen';
  }

  protected formatScore(score: number | null | undefined): string {
    return score === null || score === undefined || !Number.isFinite(score)
      ? '–'
      : scoreFmt.format(score);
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
    if (weekday === null || weekday === undefined || !Number.isInteger(weekday)) {
      return '–';
    }
    return WEEKDAYS[weekday] ?? '–';
  }

  protected formatHour(hour: number | null | undefined): string {
    if (hour === null || hour === undefined || !Number.isFinite(hour)) {
      return '–';
    }
    const clamped = Math.max(0, Math.min(23, Math.trunc(hour)));
    return `${String(clamped).padStart(2, '0')}:00\u00a0Uhr`;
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

  protected runDateLabel(run: AutopilotRun): string {
    return formatDateTime(run.startedAt || run.runDate);
  }

  protected refreshAll(): void {
    if (this.platforms.error()) {
      this.platforms.reload();
    }
    this.insights.reload();
    this.autopilot.reload();
  }

  protected clearFilters(): void {
    this.platform.set('');
    this.windowDays.set('60');
  }

  protected resetFilters(): void {
    this.platform.set('');
    this.windowDays.set('90');
  }

  protected safeUrl(url: string | null | undefined): string | null {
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
        const msg = run.error || 'Der Autopilot-Lauf ist fehlgeschlagen.';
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
