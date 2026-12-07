import { Component, computed, inject, resource } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZBadge,
  ZButton,
  ZEmptyAction,
  ZEmptyState,
  ZMetric,
  ZMetrics,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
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
import { formatRelative } from '../core/relative-time';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { excerpt } from '../shared/report';
import { Time } from '../shared/time';

/** Overview: open reviews, next posts, figures and adapter state. */
@Component({
  selector: 'app-overview-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    Time,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZMetric,
    ZMetrics,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header title="Übersicht" [sub]="sub()">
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

        <div class="app-columns">
          <z-panel title="LLM-Adapter" headingLevel="2" flush>
            <a zPanelActions zBtn="ghost" size="sm" routerLink="/llm">Verwalten</a>
            @if (d.adapters.length === 0) {
              <z-empty-state title="Kein Adapter eingerichtet">
                Installiere eine CLI auf der Seite LLM.
                <a zEmptyAction zBtn="secondary" routerLink="/llm">Zu den Adaptern</a>
              </z-empty-state>
            } @else {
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
      </div>
    }
  `,
})
export class OverviewPage {
  private readonly api = inject(Api);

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
      : `${formatNumber(n)} Entwürfe warten auf deine Freigabe.`;
  });

  private readonly upCount = computed(
    () => this.value()?.adapters.filter((a) => a.state.health === 'UP').length ?? 0,
  );
  protected readonly adaptersUp = computed(() => formatNumber(this.upCount()));
  protected readonly adapterSub = computed(() => {
    const total = this.value()?.adapters.length ?? 0;
    if (total === 0) {
      return 'Kein Adapter eingerichtet';
    }
    const down = total - this.upCount();
    return down === 0 ? 'Alle bereit' : `${formatNumber(down)} nicht bereit`;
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
}
