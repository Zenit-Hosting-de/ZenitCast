import { Component, computed, inject, resource } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZEmptyAction,
  ZEmptyState,
  ZIcon,
  ZMetric,
  ZMetrics,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZRow,
  ZRowMain,
  ZRowMeta,
  ZRowTitle,
  ZRows,
  ZTable,
  ZTableContainer,
} from 'zenit-ui';
import { Api } from '../core/api';
import {
  ADAPTER_HEALTH,
  DRAFT_STATUS,
  PUBLICATION_STATUS,
  formatNumber,
  platformName,
  statusOf,
} from '../core/format';
import { Dashboard } from '../core/models';
import { formatRelative } from '../core/relative-time';
import { Session } from '../core/session';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { excerpt } from '../shared/report';
import { Time } from '../shared/time';

interface SetupStep {
  n: number;
  title: string;
  hint: string;
  link: string;
  extra?: { link: string; label: string };
  done: boolean;
  optional?: boolean;
}

interface QuickAction {
  label: string;
  hint: string;
  link: string;
  icon: string;
}

function safeNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '–';
  }
  return formatNumber(value);
}

function safeUrl(url: string | undefined): string | null {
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

/** The steps from a fresh installation to the first published post. */
function setupSteps(d: Dashboard, adapterUp: boolean): SetupStep[] {
  return [
    {
      n: 1,
      title: 'LLM-CLI installieren und anmelden',
      hint: 'Ohne bereiten Adapter entstehen keine Texte.',
      link: '/llm',
      done: adapterUp,
    },
    {
      n: 2,
      title: 'Plattform-Konto verbinden',
      hint: 'Dorthin veröffentlicht ZenitCast deine Posts.',
      link: '/accounts',
      done: (d.accountsConnected ?? 0) > 0,
    },
    {
      n: 3,
      title: 'Quelle anlegen',
      hint: 'Optional: Feeds und Seiten liefern Ideen automatisch.',
      link: '/sources',
      done: (d.sources ?? 0) > 0,
      optional: true,
    },
    {
      n: 4,
      title: 'Idee annehmen, Entwurf freigeben und planen',
      hint: 'Ein freigegebener Entwurf wird zum geplanten Post.',
      link: '/ideas',
      extra: { link: '/review', label: 'Zur Freigabe' },
      done: d.scheduled > 0 || d.recentPublications.length > 0,
    },
  ];
}

/** Overview: open reviews, next posts, figures and adapter state. */
@Component({
  selector: 'app-overview-page',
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
    ZIcon,
    ZMetric,
    ZMetrics,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZRow,
    ZRowMain,
    ZRowMeta,
    ZRowTitle,
    ZRows,
    ZTable,
    ZTableContainer,
  ],
  styles: [
    `
      .overview-quick-actions {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(min(100%, 13rem), 1fr));
        gap: var(--space-3);
      }

      .overview-quick-link {
        display: flex;
        align-items: center;
        gap: var(--space-3);
        min-width: 0;
        min-height: var(--control-lg);
        padding: var(--space-3) var(--space-4);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
        background-color: var(--surface-raised);
        color: var(--text);
        text-decoration: none;
        transition:
          background-color 0.15s ease,
          border-color 0.15s ease;
      }

      .overview-quick-link:hover {
        background-color: var(--surface-hover);
        border-color: var(--border-control);
      }

      .overview-quick-link:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
      }

      .overview-quick-icon {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        flex: 0 0 auto;
        width: var(--control-sm);
        height: var(--control-sm);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-sm);
        background-color: var(--surface);
        color: var(--text-muted);
      }

      .overview-quick-link:hover .overview-quick-icon,
      .overview-quick-link:hover .overview-quick-arrow {
        color: var(--text);
      }

      .overview-quick-copy {
        display: grid;
        gap: var(--space-1);
        flex: 1 1 auto;
        min-width: 0;
      }

      .overview-quick-title {
        font-weight: 600;
        overflow-wrap: anywhere;
      }

      .overview-quick-hint {
        color: var(--text-muted);
        font-size: 0.875rem;
        line-height: 1.3;
        overflow-wrap: anywhere;
      }

      .overview-quick-arrow {
        flex: 0 0 auto;
        color: var(--text-muted);
      }

      .overview-step-meta {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
        overflow-wrap: anywhere;
      }

      .overview-step-title {
        min-width: 0;
        overflow-wrap: anywhere;
      }

      .overview-cell-wrap {
        min-width: 12ch;
        overflow-wrap: anywhere;
      }

      .overview-cell-nowrap {
        white-space: nowrap;
      }

      .overview-empty-actions {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        justify-content: center;
      }

      .overview-pub-error {
        margin-block-start: var(--space-1);
        color: var(--danger);
        font-size: 0.875rem;
        overflow-wrap: anywhere;
      }

      .overview-adapter-warn {
        border-block-end: 0.0625rem solid var(--border);
      }

      @media (prefers-reduced-motion: reduce) {
        .overview-quick-link {
          transition: none;
        }
      }

      @media (width < 32rem) {
        .overview-quick-actions {
          grid-template-columns: minmax(0, 1fr);
        }

        .overview-quick-link {
          padding: var(--space-3);
        }
      }
    `,
  ],
  template: `
    <z-page-header title="Übersicht" [sub]="sub()">
      <button zBtn="ghost" type="button" [loading]="data.isLoading()" (click)="refresh()">
        Aktualisieren
      </button>
      <a zBtn="secondary" routerLink="/ideas">Zu den Ideen</a>
      <a zBtn="primary" routerLink="/review">Zur Freigabe</a>
    </z-page-header>
    @if (data.error()) {
      <app-load-error
        [error]="data.error()"
        title="Die Übersicht ist nicht geladen"
        (retry)="refresh()"
      />
    } @else if (data.isLoading() && !data.hasValue()) {
      <app-loading label="Übersicht wird geladen" />
    } @else if (data.value(); as d) {
      <p class="z-visually-hidden" role="status" aria-live="polite" aria-atomic="true">
        {{ data.isLoading() ? 'Übersicht wird aktualisiert' : '' }}
      </p>
      <div class="app-content">
        @if (d.workerAlive === false) {
          <z-alert role="alert" status="danger" icon="error" title="Der Worker läuft nicht.">
            Quellen werden nicht abgerufen und geplante Posts nicht veröffentlicht. Prüfe den
            Worker-Container (Logs).
          </z-alert>
        }
        @if (steps(); as list) {
          <z-panel title="Erste Schritte" headingLevel="2" flush>
            <z-rows columns="minmax(0, 1fr) auto">
              @for (step of list; track step.n) {
                <div zRow>
                  <z-row-main [title]="step.title" [thumb]="false">
                    <a zRowTitle class="overview-step-title" [routerLink]="step.link"
                      >{{ step.n }}. {{ step.title }}</a
                    >
                    <div zRowMeta class="overview-step-meta">
                      <span>{{ step.hint }}</span>
                      @if (step.extra; as extra) {
                        <a zBtn="ghost" size="sm" [routerLink]="extra.link">{{ extra.label }}</a>
                      }
                    </div>
                  </z-row-main>
                  <span>
                    @if (step.done) {
                      <z-badge status="success" dot>Erledigt</z-badge>
                    } @else if (step.optional) {
                      <z-badge dot>Optional</z-badge>
                    } @else {
                      <z-badge status="info" dot>Offen</z-badge>
                    }
                  </span>
                </div>
              }
            </z-rows>
          </z-panel>
        }
        <z-panel title="Kennzahlen" headingLevel="2" flush>
          <z-metrics>
            <z-metric
              label="Offene Freigaben"
              [value]="num(d.pendingReview)"
              [sub]="d.pendingReview === 0 ? 'Alles geprüft' : 'Entwürfe warten auf dich'"
            />
            <z-metric label="Geplante Posts" [value]="num(d.scheduled)" [sub]="nextSub()" />
            <z-metric
              label="Fehlgeschlagen"
              [value]="num(d.failed)"
              [sub]="d.failed === 0 ? 'Keine Fehler' : 'Prüfe die Veröffentlichungen'"
            />
            <z-metric
              label="Neue Ideen"
              [value]="num(d.newIdeas ?? 0)"
              [sub]="(d.newIdeas ?? 0) === 0 ? 'Keine neuen Ideen' : 'Unter Ideen prüfen'"
            />
            <z-metric
              label="Adapter bereit"
              [value]="adaptersUp()"
              [unit]="'/ ' + num(d.adapters.length)"
              [sub]="adapterSub()"
            />
          </z-metrics>
        </z-panel>

        <z-panel title="Schnellzugriff" headingLevel="2">
          <nav class="overview-quick-actions" aria-label="Schnellzugriff">
            @for (action of quickActions(); track action.link) {
              <a class="overview-quick-link" [routerLink]="action.link">
                <span class="overview-quick-icon" aria-hidden="true">
                  <z-icon [name]="action.icon" size="sm" />
                </span>
                <span class="overview-quick-copy">
                  <span class="overview-quick-title">{{ action.label }}</span>
                  <span class="overview-quick-hint">{{ action.hint }}</span>
                </span>
                <z-icon
                  class="overview-quick-arrow"
                  name="arrow_forward"
                  size="sm"
                  aria-hidden="true"
                />
              </a>
            }
          </nav>
        </z-panel>

        <z-panel title="Nächste Posts" headingLevel="2" flush>
          <a zPanelActions zBtn="ghost" size="sm" routerLink="/schedule">Zeitplan</a>
          @if (d.scheduledNext.length === 0) {
            <z-empty-state title="Kein Post geplant">
              Gib Entwürfe frei und plane sie direkt für deine Kanäle ein.
              <div zEmptyAction class="overview-empty-actions">
                <a zBtn="secondary" routerLink="/review">Review öffnen</a>
                <a zBtn="ghost" routerLink="/schedule">Zeitplan ansehen</a>
              </div>
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Nächste Posts">
              <table zTable>
                <caption class="z-visually-hidden">
                  Nächste geplante Posts
                </caption>
                <thead>
                  <tr>
                    <th scope="col">Termin</th>
                    <th scope="col">Plattform</th>
                    <th scope="col">Text</th>
                    <th scope="col">Status</th>
                  </tr>
                </thead>
                <tbody>
                  @for (entry of d.scheduledNext; track entry.id) {
                    <tr>
                      <td class="overview-cell-nowrap">
                        <app-time [value]="entry.plannedAt" withDate />
                      </td>
                      <td>{{ platform(entry.draft.platform) }}</td>
                      <td class="overview-cell-wrap">
                        <a [routerLink]="['/review', entry.draft.id]">{{
                          excerpt(entry.draft.text) || '(ohne Text)'
                        }}</a>
                      </td>
                      <td>
                        <z-badge [status]="draftStatus(entry.draft.status).badge" dot>
                          {{ draftStatus(entry.draft.status).label }}
                        </z-badge>
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>

        <div class="app-columns">
          <z-panel title="LLM-Adapter" headingLevel="2" flush>
            <a zPanelActions zBtn="ghost" size="sm" routerLink="/llm">Verwalten</a>
            @if (d.adapters.length === 0) {
              <z-empty-state title="Kein Adapter eingerichtet">
                Installiere eine CLI auf der Seite LLM.
                <a zEmptyAction zBtn="secondary" routerLink="/llm">Zu den Adaptern</a>
              </z-empty-state>
            } @else {
              @if (upCount() === 0) {
                <div class="app-panel-inset overview-adapter-warn">
                  <p class="app-text">
                    Kein Adapter ist bereit, darum entstehen keine Texte.
                    <a routerLink="/llm">Adapter installieren und anmelden</a>
                  </p>
                </div>
              }
              <z-table-container ariaLabel="LLM-Adapter">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Status der LLM-Adapter
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Adapter</th>
                      <th scope="col">Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (a of d.adapters; track a.id) {
                      <tr>
                        <td class="overview-cell-wrap">{{ a.displayName }}</td>
                        <td>
                          <z-badge [status]="health(a.state.health).badge" dot>
                            {{ health(a.state.health).label }}
                          </z-badge>
                        </td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>

          <z-panel title="Letzte Veröffentlichungen" headingLevel="2" flush>
            @if (d.recentPublications.length === 0) {
              <z-empty-state title="Noch nichts veröffentlicht">
                @if ((d.accountsConnected ?? 0) === 0) {
                  Verbinde ein Plattform-Konto, damit geplante Posts erscheinen.
                } @else {
                  Veröffentlichte Posts erscheinen hier direkt mit Link zum Beitrag.
                }
                @if ((d.accountsConnected ?? 0) === 0) {
                  <a zEmptyAction zBtn="secondary" routerLink="/accounts">
                    Discord-Bot &amp; Konten
                  </a>
                } @else {
                  <a zEmptyAction zBtn="secondary" routerLink="/review">Review öffnen</a>
                }
              </z-empty-state>
            } @else {
              <z-table-container ariaLabel="Letzte Veröffentlichungen">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Letzte Veröffentlichungen
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Zeit</th>
                      <th scope="col">Plattform</th>
                      <th scope="col">Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (p of d.recentPublications; track p.id) {
                      <tr>
                        <!-- Unpublished rows (failed, pending) have no publishedAt. -->
                        <td class="overview-cell-nowrap">
                          <app-time [value]="p.publishedAt ?? p.createdAt" />
                        </td>
                        <td>
                          @if (safeUrl(p.externalUrl); as url) {
                            <a [href]="url" target="_blank" rel="noopener noreferrer">
                              {{ platform(p.platform) }}
                              <span class="z-visually-hidden">(öffnet den Post in neuem Tab)</span>
                            </a>
                          } @else {
                            {{ platform(p.platform) }}
                          }
                        </td>
                        <td class="overview-cell-wrap">
                          <z-badge [status]="publication(p.status).badge" dot>
                            {{ publication(p.status).label }}
                          </z-badge>
                          @if (p.status === 'FAILED' && p.lastError) {
                            <div class="overview-pub-error">{{ p.lastError }}</div>
                          }
                        </td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>
        </div>
      </div>
    }
  `,
})
export class OverviewPage {
  private readonly api = inject(Api);
  private readonly session = inject(Session);

  protected readonly data = resource({
    loader: ({ abortSignal }) => this.api.dashboard(abortSignal),
  });

  /** The dashboard, or undefined while loading or after an error (value() throws then). */
  private readonly value = computed(() => (this.data.hasValue() ? this.data.value() : undefined));

  protected readonly sub = computed(() => {
    const n = this.value()?.pendingReview;
    if (n === undefined) {
      return '';
    }
    if (n === 0) {
      return 'Keine Entwürfe warten auf Freigabe.';
    }
    return n === 1
      ? '1 Entwurf wartet auf deine Freigabe.'
      : `${safeNumber(n)} Entwürfe warten auf deine Freigabe.`;
  });

  protected readonly upCount = computed(
    () => this.value()?.adapters.filter((a) => a.state.health === 'UP').length ?? 0,
  );
  protected readonly adaptersUp = computed(() => safeNumber(this.upCount()));
  protected readonly adapterSub = computed(() => {
    const adapters = this.value()?.adapters ?? [];
    if (adapters.length === 0) {
      return 'Kein Adapter eingerichtet';
    }
    const missing = adapters.filter((a) => a.state.health === 'NOT_INSTALLED').length;
    const down = adapters.length - this.upCount() - missing;
    const parts: string[] = [];
    if (down > 0) {
      parts.push(`${safeNumber(down)} nicht bereit`);
    }
    if (missing > 0) {
      parts.push(`${safeNumber(missing)} nicht installiert`);
    }
    return parts.length === 0 ? 'Alle bereit' : parts.join(' · ');
  });

  /** The first-steps checklist for admins, or null when it is done or not for this user. */
  protected readonly steps = computed<SetupStep[] | null>(() => {
    const d = this.value();
    if (!d || !this.session.isAdmin()) {
      return null;
    }
    const list = setupSteps(d, this.upCount() > 0);
    return list.some((s) => !s.done && !s.optional) ? list : null;
  });
  protected readonly nextSub = computed(() => {
    const next = this.value()?.scheduledNext[0];
    return next ? `nächster ${formatRelative(next.plannedAt)}` : 'Nichts geplant';
  });

  protected readonly quickActions = computed<QuickAction[]>(() => {
    const d = this.value();
    const pending = d?.pendingReview ?? 0;
    const scheduled = d?.scheduled ?? 0;
    const accounts = d?.accountsConnected ?? 0;
    const ideas = d?.newIdeas ?? 0;
    return [
      {
        label: 'Review öffnen',
        hint:
          pending === 0
            ? 'Alles geprüft'
            : pending === 1
              ? '1 Entwurf offen'
              : `${safeNumber(pending)} Entwürfe offen`,
        link: '/review',
        icon: 'fact_check',
      },
      {
        label: 'Zeitplan',
        hint:
          scheduled === 0
            ? 'Noch nichts geplant'
            : scheduled === 1
              ? '1 Post geplant'
              : `${safeNumber(scheduled)} Posts geplant`,
        link: '/schedule',
        icon: 'event',
      },
      {
        label: 'Discord-Bot & Konten',
        hint:
          accounts === 0
            ? 'Noch kein Konto verbunden'
            : accounts === 1
              ? '1 Konto verbunden'
              : `${safeNumber(accounts)} Konten verbunden`,
        link: '/accounts',
        icon: 'link',
      },
      {
        label: 'Ideen',
        hint:
          ideas === 0
            ? 'Neue Ideen anlegen'
            : ideas === 1
              ? '1 neue Idee'
              : `${safeNumber(ideas)} neue Ideen`,
        link: '/ideas',
        icon: 'lightbulb',
      },
    ];
  });

  protected readonly num = safeNumber;
  protected readonly platform = platformName;
  protected readonly safeUrl = safeUrl;
  protected refresh(): void {
    if (this.data.isLoading()) {
      return;
    }
    this.data.reload();
  }
  protected draftStatus(s: string) {
    return statusOf(DRAFT_STATUS, s);
  }
  protected health(s: string) {
    return statusOf(ADAPTER_HEALTH, s);
  }
  protected publication(s: string) {
    return statusOf(PUBLICATION_STATUS, s);
  }
  protected excerpt(text: string): string {
    return excerpt(text);
  }
}
