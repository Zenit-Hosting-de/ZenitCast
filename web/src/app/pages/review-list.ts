import { Component, ElementRef, computed, inject, linkedSignal, resource, signal, viewChild } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZBadge,
  ZButton,
  ZEmptyAction,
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
    ZEmptyAction,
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
        min-width: 0;
      }
      .review-filters > z-field {
        flex: 0 1 22ch;
        min-width: 0;
      }
      .review-search {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: end;
        flex: 1 1 24ch;
        min-width: 0;
        max-width: 44ch;
      }
      .review-search > z-field {
        flex: 1 1 18ch;
        min-width: 0;
      }
      .review-cell-stack {
        display: grid;
        gap: var(--space-1);
        min-width: 14ch;
        overflow-wrap: anywhere;
      }
      .review-cell-nowrap {
        white-space: nowrap;
      }
      .review-badges {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-1);
        align-items: center;
      }
      .review-footer {
        display: grid;
        gap: var(--space-2);
        padding: var(--space-4);
        border-block-start: 0.0625rem solid var(--border);
      }
      .review-empty-actions {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        justify-content: center;
      }
      @media (width < 40rem) {
        .review-filters > z-segment,
        .review-filters > z-field,
        .review-search {
          flex: 1 1 100%;
          max-width: 100%;
        }
      }
    `,
  ],
  template: `
    <z-page-header title="Freigabe" sub="Entwürfe prüfen, bearbeiten, freigeben und einplanen.">
      <button zBtn="ghost" type="button" [loading]="drafts.isLoading()" (click)="refresh()">
        Aktualisieren
      </button>
    </z-page-header>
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
    @if (drafts.hasValue() && !drafts.error()) {
      <span
        [class]="hasQuery() ? 'z-muted' : 'z-visually-hidden'"
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        @if (hasQuery()) {
          {{ filteredItems().length }} von {{ items().length }}
          {{ items().length === 1 ? 'Entwurf' : 'Entwürfen' }} angezeigt
        } @else {
          {{ items().length }} {{ items().length === 1 ? 'Entwurf' : 'Entwürfe' }} im Status
          {{ currentStatusLabel()
          }}{{ platform() ? ' für ' + selectedPlatformLabel() : '' }}
        }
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
      <app-load-error [error]="drafts.error()" (retry)="refresh()" />
    } @else if (drafts.isLoading() && !drafts.hasValue()) {
      <app-loading label="Entwürfe werden geladen" />
    } @else {
      <z-panel title="Entwürfe" headingLevel="2" flush>
        @if (items().length === 0) {
          <z-empty-state title="Keine Entwürfe mit diesem Status">
            Nimm auf der Seite Ideen eine Idee an, damit Entwürfe entstehen.
            <div zEmptyAction class="review-empty-actions">
              @if (platform()) {
                <button zBtn="secondary" size="sm" type="button" (click)="platform.set('')">
                  Alle Plattformen anzeigen
                </button>
              } @else if (status() !== 'IN_REVIEW') {
                <button zBtn="secondary" size="sm" type="button" (click)="status.set('IN_REVIEW')">
                  In Prüfung anzeigen
                </button>
              }
              <a zBtn="ghost" size="sm" routerLink="/ideas">Zu den Ideen</a>
            </div>
          </z-empty-state>
        } @else if (filteredItems().length === 0) {
          <z-empty-state title="Keine Treffer für diese Suche">
            Kein geladener Entwurf passt zu „{{ trimmedQuery() }}“.
            <div zEmptyAction class="review-empty-actions">
              <button zBtn="secondary" size="sm" type="button" (click)="clearSearch()">
                Suche zurücksetzen
              </button>
              @if (platform()) {
                <button zBtn="ghost" size="sm" type="button" (click)="resetFilters()">
                  Alle Filter zurücksetzen
                </button>
              }
            </div>
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Entwürfe">
            <table zTable>
              <caption class="z-visually-hidden">
                Entwürfe ({{ currentStatusLabel()
                }}{{ platform() ? ', ' + selectedPlatformLabel() : '' }})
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
                    <td class="z-mono review-cell-nowrap">{{ date(d.updatedAt) }}</td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
          @if (hasMore()) {
            <div class="review-footer">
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
  protected readonly selectedPlatformLabel = computed(() => {
    const id = this.platform();
    if (!id) {
      return '';
    }
    const list = this.platforms.hasValue() ? this.platforms.value() : [];
    return list.find((p) => p.id === id)?.displayName ?? platformName(id);
  });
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
    }),
    loader: ({ params, abortSignal }) =>
      this.api.draftSummaries({ ...params, limit: this.limit() }, abortSignal),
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
  protected resetFilters(): void {
    this.platform.set('');
    this.query.set('');
    this.searchInput()?.nativeElement.focus();
  }
  protected refresh(): void {
    if (this.drafts.isLoading()) {
      return;
    }
    this.drafts.reload();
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
    if (this.drafts.isLoading() || this.limit() >= this.maxLimit) {
      return;
    }
    this.limit.update((l) => Math.min(l + this.pageSize, this.maxLimit));
    this.drafts.reload();
  }

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected statusLabel(s: string) {
    return statusOf(DRAFT_STATUS, s);
  }
}
