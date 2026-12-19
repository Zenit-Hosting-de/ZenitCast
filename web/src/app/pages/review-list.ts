import { Component, ElementRef, computed, inject, linkedSignal, resource, signal, viewChild } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZBadge,
  ZButton,
  ZEmptyState,
  ZField,
  ZInput,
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
    ZInput,
    ZPageHeader,
    ZPanel,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  styles: [
    `
      .review-filters {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
      }
      .review-filters > z-field {
        flex: 0 1 22ch;
      }
      .review-search {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: end;
        flex: 1 1 24ch;
        max-width: 44ch;
      }
      .review-search > z-field {
        flex: 1 1 20ch;
      }
      .review-cell-stack {
        display: grid;
        gap: var(--space-1);
      }
      .review-badges {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-1);
        align-items: center;
      }
    `,
  ],
  template: `
    <z-page-header title="Freigabe" sub="Entwürfe prüfen, bearbeiten, freigeben und einplanen." />
    <div class="review-filters">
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
      <div class="review-search" role="search" aria-label="Entwürfe durchsuchen">
        <z-field label="Suche" for="review-search">
          <input
            #searchInput
            zInput
            size="sm"
            id="review-search"
            type="search"
            autocomplete="off"
            placeholder="Idee, Textauszug, Adapter …"
            [value]="query()"
            (input)="query.set($any($event.target).value)"
            (keydown.escape)="onSearchEscape($event)"
          />
        </z-field>
        @if (hasQuery()) {
          <button zBtn="ghost" size="sm" type="button" (click)="clearSearch()">
            Zurücksetzen
          </button>
        }
      </div>
    </div>
    @if (hasQuery() && drafts.hasValue()) {
      <span class="z-muted" role="status" aria-live="polite">
        {{ filteredItems().length }} von {{ items().length }}
        {{ items().length === 1 ? 'Entwurf' : 'Entwürfen' }} angezeigt
      </span>
    }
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
            @if (platform()) {
              <button zEmptyAction zBtn="secondary" size="sm" type="button" (click)="platform.set('')">
                Alle Plattformen anzeigen
              </button>
            }
          </z-empty-state>
        } @else if (filteredItems().length === 0) {
          <z-empty-state title="Keine Treffer für diese Suche">
            Kein geladener Entwurf passt zu „{{ trimmedQuery() }}“.
            <button zEmptyAction zBtn="secondary" size="sm" type="button" (click)="clearSearch()">
              Suche zurücksetzen
            </button>
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Entwürfe">
            <table zTable>
              <caption class="z-visually-hidden">
                Entwürfe ({{ currentStatusLabel() }})
              </caption>
              <thead>
                <tr>
                  <th scope="col">Idee</th>
                  <th scope="col">Plattform</th>
                  <th scope="col">Variante</th>
                  <th scope="col">Status</th>
                  <th scope="col">Hinweise</th>
                  <th scope="col">Geändert</th>
                </tr>
              </thead>
              <tbody>
                @for (d of filteredItems(); track d.id) {
                  <tr>
                    <td>
                      <div class="review-cell-stack">
                        <a [routerLink]="['/review', d.id]">
                          {{ d.ideaTitle || '(ohne Titel)' }}
                          <span class="z-visually-hidden">
                            ({{ platformLabel(d.platform) }}, Variante {{ d.variantNo }})
                          </span>
                        </a>
                        <div class="z-muted">{{ d.excerpt }}</div>
                      </div>
                    </td>
                    <td>
                      <z-badge status="neutral">{{ platformLabel(d.platform) }}</z-badge>
                    </td>
                    <td>
                      <div class="review-cell-stack">
                        <span class="z-mono">{{ d.variantNo }} · {{ d.adapter }}</span>
                        @if (d.selected) {
                          <div><z-badge status="success" dot>Gewählt</z-badge></div>
                        } @else {
                          <div class="z-subtle">Alternative – wird nicht veröffentlicht</div>
                        }
                      </div>
                    </td>
                    <td>
                      <z-badge [status]="statusLabel(d.status).badge" dot>{{
                        statusLabel(d.status).label
                      }}</z-badge>
                    </td>
                    <td>
                      @if (d.overLimit || d.warningCount) {
                        <div class="review-badges">
                          @if (d.overLimit) {
                            <z-badge status="danger" dot>Zu lang</z-badge>
                          }
                          @if (d.warningCount) {
                            <z-badge status="warning"
                              >{{ d.warningCount }}
                              {{ d.warningCount === 1 ? 'Hinweis' : 'Hinweise' }}</z-badge
                            >
                          }
                        </div>
                      } @else {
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
                  @if (hasQuery()) {
                    Die Suche filtert die geladenen Einträge.
                  }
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
  private readonly searchInput = viewChild<ElementRef<HTMLInputElement>>('searchInput');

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
  protected readonly query = signal('');
  protected readonly trimmedQuery = computed(() => this.query().trim());
  protected readonly hasQuery = computed(() => this.trimmedQuery().length > 0);
  protected readonly currentStatusLabel = computed(
    () => this.filters.find((f) => f.value === this.status())?.label ?? this.status(),
  );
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
  protected readonly filteredItems = computed(() => {
    const list = this.items();
    const term = this.trimmedQuery().toLowerCase();
    if (!term) {
      return list;
    }
    return list.filter((d) => {
      const variantState = d.selected ? 'gewählt' : 'alternative';
      const status = this.statusLabel(d.status).label;
      return [
        d.ideaTitle,
        d.excerpt,
        d.platform,
        this.platformLabel(d.platform),
        d.adapter,
        status,
        variantState,
      ].some((field) => (field ?? '').toLowerCase().includes(term));
    });
  });
  protected readonly hasMore = computed(
    () => this.drafts.hasValue() && this.drafts.value().hasMore,
  );

  protected clearSearch(): void {
    this.query.set('');
    this.searchInput()?.nativeElement.focus();
  }
  protected onSearchEscape(event: Event): void {
    if (!this.hasQuery()) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    this.query.set('');
  }
  protected showMore(): void {
    this.limit.update((l) => Math.min(l + this.pageSize, this.maxLimit));
  }

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected statusLabel(s: string) {
    return statusOf(DRAFT_STATUS, s);
  }
}
