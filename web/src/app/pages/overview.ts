import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZEmptyAction,
  ZEmptyState,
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
  ZToast,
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
import { Dashboard, FailedPublicationItem } from '../core/models';
import { formatRelative } from '../core/relative-time';
import { Session } from '../core/session';
import { actionErrorMessage } from '../shared/action-error';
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
  template: `
    <z-page-header title="Übersicht" [sub]="sub()">
      <a zBtn="secondary" routerLink="/ideas">Zu den Ideen</a>
      <a zBtn="primary" routerLink="/review">Zur Freigabe</a>
    </z-page-header>
    @if (data.error()) {
      <app-load-error
        [error]="data.error()"
        title="Die Übersicht ist nicht geladen"
        (retry)="data.reload()"
      />
    } @else if (data.isLoading() && !data.hasValue()) {
      <app-loading label="Übersicht wird geladen" />
    } @else if (data.value(); as d) {
      <div class="app-content">
        @if (d.workerAlive === false) {
          <z-alert status="danger" icon="error" title="Der Worker läuft nicht.">
            Quellen werden nicht abgerufen und geplante Posts nicht veröffentlicht. Prüfe den
            Worker-Container (Logs).
          </z-alert>
        }
        @if (steps(); as list) {
          <z-panel title="Erste Schritte" headingLevel="2" flush>
            <z-rows columns="minmax(0, 1fr) 112px">
              @for (step of list; track step.n) {
                <div zRow>
                  <z-row-main [title]="step.title" [thumb]="false">
                    <a zRowTitle [routerLink]="step.link">{{ step.n }}. {{ step.title }}</a>
                    <div zRowMeta>
                      {{ step.hint }}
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
        <z-panel flush>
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

        <z-panel title="Nächste Posts" headingLevel="2" flush>
          @if (d.scheduledNext.length === 0) {
            <z-empty-state title="Kein Post geplant">
              Gib Entwürfe frei und plane sie in der Freigabe ein.
              <a zEmptyAction zBtn="secondary" routerLink="/review">Zur Freigabe</a>
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Nächste Posts">
              <table zTable>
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
                      <td><app-time [value]="entry.plannedAt" withDate /></td>
                      <td>{{ platform(entry.draft.platform) }}</td>
                      <td>
                        <a [routerLink]="['/review', entry.draft.id]">{{
                          excerpt(entry.draft.text)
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

        @if (autopilotValue(); as ap) {
          <z-panel title="Plattform-Health & Autopilot" headingLevel="2" flush>
            <a zPanelActions zBtn="ghost" size="sm" routerLink="/autopilot">Autopilot öffnen</a>
            <div class="app-panel-inset">
              <div class="z-cluster">
                <z-badge [status]="ap.enabled ? 'success' : 'neutral'" dot>
                  {{ ap.enabled ? 'Autopilot aktiv' : 'Autopilot deaktiviert' }}
                </z-badge>
                <z-badge status="success" dot>
                  {{ num(ap.summary.healthyAccounts) }} verbunden
                </z-badge>
                @if (ap.summary.expiringAccounts > 0) {
                  <z-badge status="warning" dot>
                    {{ num(ap.summary.expiringAccounts) }} Tokens laufen bald ab
                  </z-badge>
                }
                @if (ap.summary.expiredOrErrorAccounts > 0) {
                  <z-badge status="danger" dot>
                    {{ num(ap.summary.expiredOrErrorAccounts) }} fehlerhaft
                  </z-badge>
                }
                @if (ap.summary.retryQueueCount > 0) {
                  <z-badge status="info" dot>
                    {{ num(ap.summary.retryQueueCount) }} aktive Retries
                  </z-badge>
                }
                @if (ap.summary.activeRateLimits > 0) {
                  <z-badge status="warning" dot>
                    {{ num(ap.summary.activeRateLimits) }} Rate-Limits
                  </z-badge>
                }
              </div>
              @if (
                ap.summary.expiringAccounts > 0 ||
                ap.summary.expiredOrErrorAccounts > 0 ||
                ap.summary.retryQueueCount > 0
              ) {
                <p class="app-text z-muted">
                  @if (ap.summary.expiringAccounts > 0 || ap.summary.expiredOrErrorAccounts > 0) {
                    Prüfe ablaufende oder fehlerhafte Plattform-Tokens im Autopilot.
                  }
                  @if (ap.summary.retryQueueCount > 0) {
                    {{ num(ap.summary.retryQueueCount) }} Veröffentlichungen warten in der
                    Smart-Retry-Queue.
                  }
                </p>
              }
            </div>
            @if (ap.failedPublications.length > 0) {
              <z-table-container ariaLabel="Fehlgeschlagene Veröffentlichungen im Autopilot">
                <table zTable>
                  <thead>
                    <tr>
                      <th scope="col">Plattform</th>
                      <th scope="col">Text</th>
                      <th scope="col">Fehler</th>
                      <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (item of ap.failedPublications; track item.entryId) {
                      <tr>
                        <td>{{ platform(item.platform) }}</td>
                        <td>
                          <a [routerLink]="['/review', item.draftId]">{{
                            item.excerpt || '(ohne Text)'
                          }}</a>
                        </td>
                        <td>{{ item.lastError }}</td>
                        <td>
                          @if (canReview() && item.canRetry) {
                            <div class="app-actions">
                              <button
                                zBtn="secondary"
                                size="sm"
                                type="button"
                                [loading]="retryingEntry() === item.entryId"
                                [attr.aria-label]="
                                  'Veröffentlichung ' +
                                  platform(item.platform) +
                                  ' erneut versuchen'
                                "
                                (click)="retryFailedEntry(item)"
                              >
                                Erneut versuchen
                              </button>
                            </div>
                          }
                        </td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
          </z-panel>
        }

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
                <p class="app-text">
                  Kein Adapter ist bereit, darum entstehen keine Texte.
                  <a routerLink="/llm">Adapter installieren und anmelden</a>
                </p>
              }
              <z-table-container ariaLabel="LLM-Adapter">
                <table zTable>
                  <thead>
                    <tr>
                      <th scope="col">Adapter</th>
                      <th scope="col">Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (a of d.adapters; track a.id) {
                      <tr>
                        <td>{{ a.displayName }}</td>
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
            <a zPanelActions zBtn="ghost" size="sm" routerLink="/analytics">Performance</a>
            @if (d.recentPublications.length === 0) {
              <z-empty-state title="Noch nichts veröffentlicht">
                Veröffentlichte Posts erscheinen hier mit Link.
              </z-empty-state>
            } @else {
              <z-table-container ariaLabel="Letzte Veröffentlichungen">
                <table zTable>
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
                        <td><app-time [value]="p.publishedAt ?? p.createdAt" /></td>
                        <td>
                          @if (p.externalUrl) {
                            <a [href]="p.externalUrl" target="_blank" rel="noopener">
                              {{ platform(p.platform) }}
                              <span class="z-visually-hidden">(öffnet den Post in neuem Tab)</span>
                            </a>
                          } @else {
                            {{ platform(p.platform) }}
                          }
                        </td>
                        <td>
                          <z-badge [status]="publication(p.status).badge" dot>
                            {{ publication(p.status).label }}
                          </z-badge>
                          @if (p.status === 'FAILED' && p.lastError) {
                            <div class="app-text">{{ p.lastError }}</div>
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

        <z-panel title="Performance &amp; Learnings" headingLevel="2">
          <a zPanelActions zBtn="secondary" size="sm" routerLink="/analytics">
            Performance öffnen
          </a>
          <p class="app-text">
            Auswertung nach Plattform, Hook-Muster, Posting-Zeit und Medienformat sowie
            Top-Learnings für künftige Prompts.
          </p>
        </z-panel>
      </div>
    }
  `,
})
export class OverviewPage {
  private readonly api = inject(Api);
  private readonly session = inject(Session);
  private readonly toast = inject(ZToast);

  protected readonly data = resource({
    loader: ({ abortSignal }) => this.api.dashboard(abortSignal),
  });
  /** Loaded independently so an unavailable autopilot endpoint never breaks the overview. */
  protected readonly autopilot = resource({
    loader: ({ abortSignal }) => this.api.autopilotStatus(abortSignal).catch(() => undefined),
  });

  protected readonly canReview = computed(() => this.session.hasRole('REVIEWER'));
  protected readonly retryingEntry = signal<string | null>(null);

  /** The dashboard, or undefined while loading or after an error (value() throws then). */
  private readonly value = computed(() => (this.data.hasValue() ? this.data.value() : undefined));
  protected readonly autopilotValue = computed(() =>
    this.autopilot.hasValue() ? this.autopilot.value() : undefined,
  );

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
      : `${formatNumber(n)} Entwürfe warten auf deine Freigabe.`;
  });

  protected readonly upCount = computed(
    () => this.value()?.adapters.filter((a) => a.state.health === 'UP').length ?? 0,
  );
  protected readonly adaptersUp = computed(() => formatNumber(this.upCount()));
  protected readonly adapterSub = computed(() => {
    const adapters = this.value()?.adapters ?? [];
    if (adapters.length === 0) {
      return 'Kein Adapter eingerichtet';
    }
    const missing = adapters.filter((a) => a.state.health === 'NOT_INSTALLED').length;
    const down = adapters.length - this.upCount() - missing;
    const parts: string[] = [];
    if (down > 0) {
      parts.push(`${formatNumber(down)} nicht bereit`);
    }
    if (missing > 0) {
      parts.push(`${formatNumber(missing)} nicht installiert`);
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

  protected readonly num = formatNumber;
  protected readonly platform = platformName;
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

  protected async retryFailedEntry(item: FailedPublicationItem): Promise<void> {
    this.retryingEntry.set(item.entryId);
    try {
      const res = await this.api.retryFailedPublications({ entryIds: [item.entryId] });
      if (res.failed.length > 0) {
        this.toast.error(res.failed[0].error || 'Wiederholung fehlgeschlagen');
      } else {
        this.toast.success('Veröffentlichung wird erneut versucht');
      }
      this.autopilot.reload();
      this.data.reload();
    } catch (err) {
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.retryingEntry.set(null);
    }
  }
}
