import { Component, computed, inject, linkedSignal, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZBadge,
  ZButton,
  ZEmptyState,
  ZField,
  ZPageHeader,
  ZPanel,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZTable,
  ZTableContainer,
} from 'zenit-ui';
import { Api } from '../core/api';
import { DRAFT_STATUS, formatDateTime, platformName, statusOf } from '../core/format';
import { DraftStatus } from '../core/models';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

/** Review: drafts by status. */
@Component({
  selector: 'app-review-list-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    ZBadge,
    ZButton,
    ZEmptyState,
    ZField,
    ZPageHeader,
    ZPanel,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header title="Freigabe" sub="Entwürfe prüfen, bearbeiten, freigeben und einplanen." />
    <div class="app-row">
      <z-segment [options]="filters" [(value)]="status" ariaLabel="Status der Entwürfe" />
      <z-field label="Plattform" for="review-platform">
        <z-select size="sm">
          <select
            id="review-platform"
            [value]="platform()"
            (change)="platform.set($any($event.target).value)"
          >
            <option value="">Alle Plattformen</option>
            @for (p of platforms.hasValue() ? platforms.value() : []; track p.id) {
              <option [value]="p.id">{{ p.displayName }}</option>
            }
          </select>
        </z-select>
      </z-field>
    </div>
    @if (platforms.error()) {
      <app-load-error
        title="Die Plattformen sind nicht geladen"
        [error]="platforms.error()"
        (retry)="platforms.reload()"
      />
    }
    @if (drafts.error()) {
      <app-load-error [error]="drafts.error()" (retry)="drafts.reload()" />
    } @else if (drafts.isLoading() && !drafts.hasValue()) {
      <app-loading label="Entwürfe werden geladen" />
    } @else {
      <z-panel title="Entwürfe" headingLevel="2" flush>
        @if (items().length === 0) {
          <z-empty-state title="Keine Entwürfe mit diesem Status">
            Nimm auf der Seite Ideen eine Idee an, damit Entwürfe entstehen.
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Entwürfe">
            <table zTable>
              <thead>
                <tr>
                  <th>Idee</th>
                  <th>Plattform</th>
                  <th>Variante</th>
                  <th>Status</th>
                  <th>Hinweise</th>
                  <th>Geändert</th>
                </tr>
              </thead>
              <tbody>
                @for (d of items(); track d.id) {
                  <tr>
                    <td>
                      <a [routerLink]="['/review', d.id]">{{ d.ideaTitle || '(ohne Titel)' }}</a>
                      <div class="z-muted">{{ d.excerpt }}</div>
                    </td>
                    <td>{{ platformLabel(d.platform) }}</td>
                    <td>
                      <span class="z-mono">{{ d.variantNo }} · {{ d.adapter }}</span>
                      @if (d.selected) {
                        <div><z-badge status="success" dot>Gewählt</z-badge></div>
                      } @else {
                        <div class="z-subtle">Alternative – wird nicht veröffentlicht</div>
                      }
                    </td>
                    <td>
                      <z-badge [status]="statusLabel(d.status).badge" dot>{{
                        statusLabel(d.status).label
                      }}</z-badge>
                    </td>
                    <td>
                      @if (d.overLimit) {
                        <z-badge status="danger" dot>Zu lang</z-badge>
                      }
                      @if (d.warningCount) {
                        <z-badge status="warning"
                          >{{ d.warningCount }}
                          {{ d.warningCount === 1 ? 'Hinweis' : 'Hinweise' }}</z-badge
                        >
                      } @else if (!d.overLimit) {
                        <span class="z-subtle">keine</span>
                      }
                    </td>
                    <td class="z-mono">{{ date(d.updatedAt) }}</td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
          @if (hasMore()) {
            <div class="app-content">
              @if (limit() < maxLimit) {
                <p class="app-text z-subtle">
                  Es werden die {{ items().length }} zuletzt geänderten Entwürfe angezeigt.
                </p>
                <div class="z-cluster">
                  <button
                    zBtn="secondary"
                    type="button"
                    [loading]="drafts.isLoading()"
                    (click)="showMore()"
                  >
                    Weitere Entwürfe anzeigen
                  </button>
                </div>
              } @else {
                <p class="app-text z-subtle">
                  Es werden die {{ items().length }} zuletzt geänderten Entwürfe angezeigt. Grenze
                  die Liste mit Status oder Plattform ein, um ältere Entwürfe zu sehen.
                </p>
              }
            </div>
          }
        }
      </z-panel>
    }
  `,
})
export class ReviewListPage {
  private readonly api = inject(Api);

  protected readonly filters: ZSegmentOption[] = [
    { value: 'IN_REVIEW', label: 'In Prüfung' },
    { value: 'DRAFT', label: 'Entwurf' },
    { value: 'APPROVED', label: 'Freigegeben' },
    { value: 'SCHEDULED', label: 'Geplant' },
    { value: 'PUBLISHED', label: 'Veröffentlicht' },
    { value: 'REJECTED', label: 'Abgelehnt' },
    { value: 'FAILED', label: 'Fehlgeschlagen' },
  ];
  protected readonly status = signal<string>('IN_REVIEW');
  protected readonly platform = signal('');
  /** Page size; "Weitere Entwürfe anzeigen" raises it up to maxLimit (the server cap). */
  protected readonly pageSize = 100;
  protected readonly maxLimit = 500;
  /** Resets to one page whenever the filter changes. */
  protected readonly limit = linkedSignal({
    source: () => [this.status(), this.platform()],
    computation: () => this.pageSize,
  });

  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });
  protected readonly drafts = resource({
    params: () => ({
      status: this.status() as DraftStatus,
      platform: this.platform() || undefined,
      limit: this.limit(),
    }),
    loader: ({ params, abortSignal }) => this.api.draftSummaries(params, abortSignal),
  });
  protected readonly items = computed(() =>
    this.drafts.hasValue() ? this.drafts.value().items : [],
  );
  protected readonly hasMore = computed(
    () => this.drafts.hasValue() && this.drafts.value().hasMore,
  );

  protected showMore(): void {
    this.limit.update((l) => Math.min(l + this.pageSize, this.maxLimit));
  }

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected statusLabel(s: string) {
    return statusOf(DRAFT_STATUS, s);
  }
}
