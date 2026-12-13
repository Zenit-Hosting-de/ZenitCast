import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZDisclosure,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZMetric,
  ZMetrics,
  ZNum,
  ZPageHeader,
  ZPanel,
  ZSelect,
  ZTable,
  ZTableContainer,
} from 'zenit-ui';
import { Api } from '../core/api';
import { WEEKDAYS, formatDateTime, formatNumber, platformName } from '../core/format';
import { PerformanceReport, PerformanceSummary, TopPerformancePost } from '../core/models';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { excerpt } from '../shared/report';
import { Time } from '../shared/time';

const DAY_WINDOWS = [
  { value: 7, label: 'Letzte 7 Tage' },
  { value: 30, label: 'Letzte 30 Tage' },
  { value: 90, label: 'Letzte 90 Tage' },
  { value: 365, label: 'Letzte 365 Tage' },
];

const decimal = new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 });

/** Format an engagement rate percentage (`4,2 %`), `–` when absent. */
export function formatEngagementRate(rate: number | null | undefined): string {
  if (rate === null || rate === undefined || !Number.isFinite(rate)) {
    return '–';
  }
  return `${decimal.format(rate)}\u00a0%`;
}

/** Format a numeric performance score (`84,5`), `–` when absent. */
export function formatScore(score: number | null | undefined): string {
  if (score === null || score === undefined || !Number.isFinite(score)) {
    return '–';
  }
  return decimal.format(score);
}

/** Format weekday (0 = Sunday) + hour as `Montag, 09:00 Uhr`. */
export function formatPostingSlot(weekday: number, hour: number): string {
  const day = WEEKDAYS[weekday] ?? `Tag ${weekday}`;
  const safeHour = Number.isFinite(hour) ? Math.max(0, Math.min(23, Math.trunc(hour))) : 0;
  const hh = String(safeHour).padStart(2, '0');
  return `${day}, ${hh}:00\u00a0Uhr`;
}

/** True only for http(s) URLs so untrusted schemes are never rendered as external links. */
export function isSafeExternalUrl(url: string | null | undefined): url is string {
  return typeof url === 'string' && /^https?:\/\//i.test(url.trim());
}

/** Performance KPIs, patterns, best posting times, top posts, and prompt learnings. */
@Component({
  selector: 'app-analytics-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    Time,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZDisclosure,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header
      title="Performance"
      sub="Auswertung veröffentlichter Posts, beste Hook-Muster, Posting-Zeiten und Top-Learnings für künftige Prompts."
    >
      <button zBtn="ghost" type="button" [loading]="report.isLoading()" (click)="report.reload()">
        Aktualisieren
      </button>
    </z-page-header>

    <div class="app-row">
      <z-field label="Zeitraum" for="analytics-days">
        <z-select size="sm">
          <select
            id="analytics-days"
            [value]="days()"
            (change)="days.set(+$any($event.target).value)"
          >
            @for (w of dayWindows; track w.value) {
              <option [value]="w.value" [selected]="w.value === days()">{{ w.label }}</option>
            }
          </select>
        </z-select>
      </z-field>
      <z-field label="Plattform" for="analytics-platform">
        <z-select size="sm">
          <select
            id="analytics-platform"
            [value]="platform()"
            (change)="platform.set($any($event.target).value)"
          >
            <option value="">Alle Plattformen</option>
            @for (p of platformOptions(); track p.id) {
              <option [value]="p.id" [selected]="p.id === platform()">{{ p.label }}</option>
            }
          </select>
        </z-select>
      </z-field>
    </div>

    @if (platforms.error()) {
      <z-alert status="warning" title="Plattformliste konnte nicht geladen werden" icon="warning">
        Die Plattform-Filteroptionen stammen aus den vorliegenden Auswertungsdaten.
        <button zAlertAction zBtn="secondary" size="sm" type="button" (click)="platforms.reload()">
          Erneut versuchen
        </button>
      </z-alert>
    }

    @if (report.error()) {
      <app-load-error
        [error]="report.error()"
        title="Die Performance-Auswertung ist nicht geladen"
        (retry)="report.reload()"
      />
    } @else if (report.isLoading() && !report.hasValue()) {
      <app-loading label="Performance-Daten werden geladen" />
    } @else if (report.value(); as r) {
      @if (isEmpty(r)) {
        <z-panel title="Performance" headingLevel="2" flush>
          @if (platform()) {
            <z-empty-state title="Noch keine Performance-Daten">
              Für {{ platformLabel(platform()) }} liegen im gewählten Zeitraum noch keine
              Performance-Daten vor.
              <button zEmptyAction zBtn="secondary" type="button" (click)="platform.set('')">
                Alle Plattformen anzeigen
              </button>
            </z-empty-state>
          } @else {
            <z-empty-state title="Noch keine Performance-Daten">
              Sobald Posts veröffentlicht und erste Kennzahlen abgerufen wurden, erscheinen hier
              KPIs, Hook-Muster, beste Posting-Zeiten und Top-Learnings.
              <a zEmptyAction zBtn="secondary" routerLink="/review">Zur Freigabe</a>
            </z-empty-state>
          }
        </z-panel>
      } @else {
        <z-panel flush>
          <z-metrics>
            <z-metric
              label="Veröffentlichte Posts"
              [value]="num(r.summary?.totalPosts ?? 0)"
              [sub]="windowSub(r)"
            />
            <z-metric
              label="Impressionen / Views"
              [value]="num(r.summary?.totalImpressions ?? 0)"
            />
            <z-metric
              label="Interaktionen"
              [value]="num(summaryInteractions(r.summary))"
              [sub]="interactionSub(r.summary)"
            />
            <z-metric label="Klicks" [value]="num(r.summary?.totalClicks ?? 0)" />
            <z-metric
              label="Ø Engagement-Rate"
              [value]="rate(r.summary?.avgEngagementRate)"
              [sub]="r.generatedAt ? 'Stand ' + date(r.generatedAt) : ''"
            />
          </z-metrics>
        </z-panel>

        <z-panel title="Top-Learnings für künftige Prompts" headingLevel="2">
          <div class="app-content">
            @if ((r.learnings ?? []).length === 0) {
              <p class="app-text z-muted">
                Noch nicht genug Daten für abgeleitete Prompt-Learnings in diesem Zeitraum.
              </p>
            } @else {
              <ul class="app-list">
                @for (learning of r.learnings ?? []; track $index) {
                  <li>{{ learning }}</li>
                }
              </ul>
            }
            @if (r.promptPreview) {
              <z-disclosure
                title="Injizierter Prompt-Block"
                summary="Vorschau des Kontexts für künftige Content-Generierungen"
              >
                <pre class="app-pre" data-testid="prompt-preview">{{ r.promptPreview }}</pre>
              </z-disclosure>
            }
          </div>
        </z-panel>

        <z-panel title="Plattform-Vergleich" headingLevel="2" flush>
          @if ((r.byPlatform ?? []).length === 0) {
            <z-empty-state title="Keine Plattform-Daten">
              Für den gewählten Filter liegen noch keine Plattform-Auswertungen vor.
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Plattform-Vergleich">
              <table zTable>
                <thead>
                  <tr>
                    <th scope="col">Plattform</th>
                    <th scope="col" zNum>Posts</th>
                    <th scope="col" zNum>Impressionen</th>
                    <th scope="col" zNum>Likes</th>
                    <th scope="col" zNum>Kommentare</th>
                    <th scope="col" zNum>Shares</th>
                    <th scope="col" zNum>Klicks</th>
                    <th scope="col" zNum>Ø Score</th>
                    <th scope="col" zNum>Ø Engagement-Rate</th>
                  </tr>
                </thead>
                <tbody>
                  @for (p of r.byPlatform ?? []; track p.platform + '-' + $index) {
                    <tr>
                      <th scope="row">{{ platformLabel(p.platform) }}</th>
                      <td class="z-mono" zNum>{{ num(p.posts) }}</td>
                      <td class="z-mono" zNum>{{ num(p.impressions) }}</td>
                      <td class="z-mono" zNum>{{ num(p.likes) }}</td>
                      <td class="z-mono" zNum>{{ num(p.comments) }}</td>
                      <td class="z-mono" zNum>{{ num(p.shares) }}</td>
                      <td class="z-mono" zNum>{{ num(p.clicks) }}</td>
                      <td class="z-mono" zNum>{{ score(p.avgScore) }}</td>
                      <td class="z-mono" zNum>{{ rate(p.avgEngagementRate) }}</td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>

        <div class="app-columns">
          <z-panel title="Hook-Muster-Performance" headingLevel="2" flush>
            @if ((r.byHookPattern ?? []).length === 0) {
              <z-empty-state title="Noch keine Hook-Muster">
                Hook-Muster werden aus den Einstiegen veröffentlichter Posts ermittelt.
              </z-empty-state>
            } @else {
              <z-table-container ariaLabel="Hook-Muster-Performance">
                <table zTable>
                  <thead>
                    <tr>
                      <th scope="col">Hook-Muster</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Ø Score</th>
                      <th scope="col" zNum>Ø Engagement</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (h of r.byHookPattern ?? []; track h.pattern + '-' + $index) {
                      <tr>
                        <td>
                          <div>{{ h.label || h.pattern }}</div>
                          @if (h.exampleHook) {
                            <div class="z-muted">„{{ short(h.exampleHook, 70) }}“</div>
                          }
                        </td>
                        <td class="z-mono" zNum>{{ num(h.posts) }}</td>
                        <td class="z-mono" zNum>{{ score(h.avgScore) }}</td>
                        <td class="z-mono" zNum>{{ rate(h.avgEngagementRate) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>

          <z-panel title="Medienformat-Performance" headingLevel="2" flush>
            @if ((r.byMediaFormat ?? []).length === 0) {
              <z-empty-state title="Noch keine Medienformate">
                Sobald Posts mit verschiedenen Medienformaten ausgewertet sind, erscheinen sie hier.
              </z-empty-state>
            } @else {
              <z-table-container ariaLabel="Medienformat-Performance">
                <table zTable>
                  <thead>
                    <tr>
                      <th scope="col">Medienformat</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Ø Score</th>
                      <th scope="col" zNum>Ø Engagement</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (m of r.byMediaFormat ?? []; track m.format + '-' + $index) {
                      <tr>
                        <th scope="row">{{ m.label || m.format }}</th>
                        <td class="z-mono" zNum>{{ num(m.posts) }}</td>
                        <td class="z-mono" zNum>{{ score(m.avgScore) }}</td>
                        <td class="z-mono" zNum>{{ rate(m.avgEngagementRate) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>
        </div>

        <z-panel title="Beste Posting-Zeiten" headingLevel="2" flush>
          @if ((r.byPostingTime ?? []).length === 0) {
            <z-empty-state title="Noch keine Zeitfenster-Daten">
              Sobald genügend veröffentlichte Posts vorliegen, zeigt diese Übersicht die besten
              Wochentage und Uhrzeiten.
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Beste Posting-Zeiten">
              <table zTable>
                <thead>
                  <tr>
                    <th scope="col">Wochentag &amp; Uhrzeit</th>
                    <th scope="col" zNum>Posts</th>
                    <th scope="col" zNum>Ø Score</th>
                    <th scope="col" zNum>Ø Engagement-Rate</th>
                  </tr>
                </thead>
                <tbody>
                  @for (t of r.byPostingTime ?? []; track t.weekday + '-' + t.hour + '-' + $index) {
                    <tr>
                      <th scope="row">{{ slot(t.weekday, t.hour) }}</th>
                      <td class="z-mono" zNum>{{ num(t.posts) }}</td>
                      <td class="z-mono" zNum>{{ score(t.avgScore) }}</td>
                      <td class="z-mono" zNum>{{ rate(t.avgEngagementRate) }}</td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>

        <z-panel title="Top-Posts" headingLevel="2" flush>
          @if ((r.topPosts ?? []).length === 0) {
            <z-empty-state title="Noch keine Top-Posts">
              Veröffentlichte Posts mit abgerufenen Kennzahlen erscheinen hier nach Score sortiert.
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Top-Posts">
              <table zTable>
                <thead>
                  <tr>
                    <th scope="col">Veröffentlicht</th>
                    <th scope="col">Plattform</th>
                    <th scope="col">Beitrag &amp; Hook</th>
                    <th scope="col">Format</th>
                    <th scope="col" zNum>Impressionen</th>
                    <th scope="col" zNum>Interaktionen</th>
                    <th scope="col" zNum>Klicks</th>
                    <th scope="col" zNum>Score</th>
                    <th scope="col" zNum>Engagement</th>
                  </tr>
                </thead>
                <tbody>
                  @for (post of r.topPosts ?? []; track post.publicationId || post.draftId || $index) {
                    <tr>
                      <td><app-time [value]="post.publishedAt" withDate /></td>
                      <td>
                        @if (safeUrl(post.externalUrl)) {
                          <a [href]="post.externalUrl" target="_blank" rel="noopener">
                            {{ platformLabel(post.platform) }}
                            <span class="z-visually-hidden">(öffnet den Post in neuem Tab)</span>
                          </a>
                        } @else {
                          {{ platformLabel(post.platform) }}
                        }
                      </td>
                      <td>
                        @if (post.draftId) {
                          <a [routerLink]="['/review', post.draftId]">{{
                            post.ideaTitle ||
                              (post.hookExcerpt ? short(post.hookExcerpt, 60) : '') ||
                              'Entwurf öffnen'
                          }}</a>
                        } @else {
                          <span>{{
                            post.ideaTitle ||
                              (post.hookExcerpt ? short(post.hookExcerpt, 60) : '') ||
                              'Beitrag'
                          }}</span>
                        }
                        @if (post.hookExcerpt) {
                          <div class="z-muted">{{ short(post.hookExcerpt, 80) }}</div>
                        }
                        @if (post.hookPattern) {
                          <div>
                            <z-badge status="info">{{ post.hookPattern }}</z-badge>
                          </div>
                        }
                      </td>
                      <td>
                        <z-badge status="neutral">{{ post.mediaFormat || '–' }}</z-badge>
                      </td>
                      <td class="z-mono" zNum>{{ num(post.impressions) }}</td>
                      <td class="z-mono" zNum>{{ num(postInteractions(post)) }}</td>
                      <td class="z-mono" zNum>{{ num(post.clicks) }}</td>
                      <td class="z-mono" zNum>{{ score(post.score) }}</td>
                      <td class="z-mono" zNum>{{ rate(post.engagementRate) }}</td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>
      }
    }
  `,
})
export class AnalyticsPage {
  private readonly api = inject(Api);

  protected readonly dayWindows = DAY_WINDOWS;
  protected readonly days = signal(30);
  protected readonly platform = signal('');

  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });

  protected readonly report = resource({
    params: () => ({
      days: this.days(),
      platform: this.platform() || undefined,
    }),
    loader: ({ params, abortSignal }) => this.api.performanceReport(params, abortSignal),
  });

  protected readonly platformOptions = computed(() => {
    const map = new Map<string, string>();
    if (this.platforms.hasValue()) {
      for (const p of this.platforms.value()) {
        map.set(p.id, platformName(p.id) !== p.id ? platformName(p.id) : p.displayName);
      }
    }
    if (this.report.hasValue()) {
      for (const row of this.report.value().byPlatform ?? []) {
        if (!map.has(row.platform)) {
          map.set(row.platform, platformName(row.platform));
        }
      }
    }
    const current = this.platform();
    if (current && !map.has(current)) {
      map.set(current, platformName(current));
    }
    return [...map.entries()].map(([id, label]) => ({ id, label }));
  });

  protected readonly num = formatNumber;
  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected readonly rate = formatEngagementRate;
  protected readonly score = formatScore;
  protected readonly slot = formatPostingSlot;
  protected readonly safeUrl = isSafeExternalUrl;
  protected readonly short = excerpt;

  protected isEmpty(r: PerformanceReport): boolean {
    return (
      (r.summary?.totalPosts ?? 0) === 0 &&
      (r.byPlatform?.length ?? 0) === 0 &&
      (r.byHookPattern?.length ?? 0) === 0 &&
      (r.byPostingTime?.length ?? 0) === 0 &&
      (r.byMediaFormat?.length ?? 0) === 0 &&
      (r.topPosts?.length ?? 0) === 0 &&
      (r.learnings?.length ?? 0) === 0 &&
      !r.promptPreview
    );
  }

  protected windowSub(r: PerformanceReport): string {
    const scope = r.platform ? platformName(r.platform) : 'Alle Plattformen';
    const days = r.windowDays || this.days();
    return `${days} Tage · ${scope}`;
  }

  protected summaryInteractions(s: PerformanceSummary | undefined): number {
    return (s?.totalLikes ?? 0) + (s?.totalComments ?? 0) + (s?.totalShares ?? 0);
  }

  protected interactionSub(s: PerformanceSummary | undefined): string {
    return `${formatNumber(s?.totalLikes ?? 0)} Likes · ${formatNumber(s?.totalComments ?? 0)} Komm. · ${formatNumber(s?.totalShares ?? 0)} Shares`;
  }

  protected postInteractions(p: TopPerformancePost): number {
    return (p.likes ?? 0) + (p.comments ?? 0) + (p.shares ?? 0);
  }
}
