import {
  Component,
  ElementRef,
  computed,
  effect,
  inject,
  linkedSignal,
  resource,
  signal,
  viewChild,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZCheckbox,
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
import { DraftStatus, DraftSummary } from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage, sanitizeErrorText } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

type DraftSummaryWithMedia = DraftSummary & {
  mediaCount?: number;
  hasMedia?: boolean;
  media?: unknown;
};

interface BulkFailureView {
  id: string;
  label: string;
  message: string;
}

interface BulkFeedback {
  status: 'success' | 'warning' | 'danger';
  title: string;
  detail: string;
  failed: BulkFailureView[];
}

/** Review: drafts by status. */
@Component({
  selector: 'app-review-list-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZCheckbox,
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
      .review-bulk-bar {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: center;
        justify-content: space-between;
        padding: var(--space-3) var(--space-4);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface-raised);
      }
      .review-bulk-count {
        font-weight: 600;
        font-variant-numeric: tabular-nums;
      }
      .review-bulk-actions {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }
      .review-bulk-failures {
        display: grid;
        gap: var(--space-1);
        margin: var(--space-2) 0 0;
        padding-inline-start: var(--space-5);
      }
      .review-select-col {
        width: 1%;
        white-space: nowrap;
      }
      .review-row-selected td {
        background: var(--accent-subtle);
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
        .review-bulk-bar {
          align-items: stretch;
        }
        .review-bulk-actions {
          width: 100%;
          justify-content: flex-end;
        }
      }
    `,
  ],
  template: `
    <z-page-header title="Freigabe" sub="Entwürfe prüfen, bearbeiten, freigeben und einplanen.">
      <button
        zBtn="ghost"
        type="button"
        [loading]="drafts.isLoading()"
        [disabled]="bulkApproving()"
        (click)="refresh()"
      >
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
    @if (bulkAnnouncement()) {
      <span
        class="z-visually-hidden"
        role="status"
        aria-live="polite"
        aria-atomic="true"
        data-testid="bulk-status"
      >
        {{ bulkAnnouncement() }}
      </span>
    }
    @if (bulkFeedback(); as feedback) {
      <z-alert
        [attr.role]="feedback.status === 'success' ? null : 'alert'"
        [status]="feedback.status"
        [title]="feedback.title"
        [icon]="feedback.status === 'success' ? 'check_circle' : 'error'"
        data-testid="bulk-approve-alert"
      >
        @if (feedback.detail) {
          <p class="app-text">{{ feedback.detail }}</p>
        }
        @if (feedback.failed.length > 0) {
          <ul class="review-bulk-failures">
            @for (item of feedback.failed; track item.id) {
              <li>
                <strong>{{ item.label }}</strong
                >: {{ item.message }}
              </li>
            }
          </ul>
        }
        <button zAlertAction zBtn="ghost" size="sm" type="button" (click)="clearBulkFeedback()">
          Schließen
        </button>
      </z-alert>
    }
    @if (canBulkApprove() && (selectedVisibleIds().length > 0 || bulkApproving())) {
      <div
        class="review-bulk-bar"
        role="region"
        aria-label="Sammelfreigabe"
        data-testid="bulk-bar"
      >
        <div class="z-cluster">
          <span class="review-bulk-count">{{ selectedVisibleIds().length }} ausgewählt</span>
          @if (selectedVisibleIds().length > maxBulkApprove) {
            <span class="z-muted"
              >Maximal {{ maxBulkApprove }} Entwürfe gleichzeitig freigeben.</span
            >
          }
        </div>
        <div class="review-bulk-actions">
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [disabled]="bulkApproving()"
            (click)="clearSelection()"
          >
            Auswahl aufheben
          </button>
          <button
            zBtn="primary"
            size="sm"
            type="button"
            [loading]="bulkApproving()"
            [disabled]="bulkApproving() || !canSubmitBulk()"
            (click)="bulkApprove()"
          >
            Ausgewählte freigeben
          </button>
        </div>
      </div>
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
                  @if (canBulkApprove()) {
                    <th scope="col" class="review-select-col">
                      <span class="z-visually-hidden">Auswahl</span>
                      <z-checkbox
                        ariaLabel="Alle sichtbaren auswählen"
                        [checked]="allVisibleSelected()"
                        [indeterminate]="someVisibleSelected()"
                        [disabled]="bulkApproving()"
                        (checkedChange)="toggleAllVisible($event)"
                      />
                    </th>
                  }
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
                  <tr [class.review-row-selected]="canBulkApprove() && selectedIds().has(d.id)">
                    @if (canBulkApprove()) {
                      <td class="review-select-col">
                        <z-checkbox
                          [ariaLabel]="rowSelectLabel(d)"
                          [checked]="selectedIds().has(d.id)"
                          [disabled]="bulkApproving()"
                          (checkedChange)="toggleRow(d.id, $event)"
                        />
                      </td>
                    }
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
                      @if (d.overLimit || d.warningCount || mediaInfo(d)) {
                        <div class="review-badges">
                          @if (mediaInfo(d); as media) {
                            <z-badge status="info" data-testid="media-badge">{{
                              media.label
                            }}</z-badge>
                          }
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
                    [disabled]="bulkApproving()"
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
  private readonly session = inject(Session);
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
  protected readonly canBulkApprove = computed(
    () => this.status() === 'IN_REVIEW' && this.session.hasRole('REVIEWER'),
  );
  protected readonly maxBulkApprove = 50;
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
  protected readonly selectedIds = linkedSignal({
    source: () => [this.status(), this.platform(), this.canBulkApprove()],
    computation: () => new Set<string>(),
  });
  protected readonly bulkFeedback = linkedSignal<unknown[], BulkFeedback | null>({
    source: () => [this.status(), this.platform()],
    computation: () => null,
  });
  protected readonly bulkAnnouncement = signal('');
  protected readonly bulkApproving = signal(false);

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

  constructor() {
    effect(() => {
      if (
        !this.drafts.hasValue() ||
        this.drafts.isLoading() ||
        this.drafts.error() ||
        this.bulkApproving()
      ) {
        return;
      }
      const loadedIds = new Set(this.items().map((d) => d.id));
      const current = this.selectedIds();
      if (current.size === 0) {
        return;
      }
      let changed = false;
      const next = new Set<string>();
      for (const id of current) {
        if (loadedIds.has(id)) {
          next.add(id);
        } else {
          changed = true;
        }
      }
      if (changed) {
        this.selectedIds.set(next);
      }
    });
  }
  protected readonly filteredItems = computed(() => {
    const list = this.items();
    const term = this.trimmedQuery().toLowerCase();
    if (!term) {
      return list;
    }
    return list.filter((d) => {
      const variantState = d.selected ? 'gewählt' : 'alternative';
      const status = this.statusLabel(d.status).label;
      const media = this.mediaInfo(d);
      return [
        d.ideaTitle,
        d.excerpt,
        d.platform,
        this.platformLabel(d.platform),
        d.adapter,
        status,
        variantState,
        media ? 'medien' : '',
        media?.label ?? '',
      ].some((field) => (field ?? '').toLowerCase().includes(term));
    });
  });
  protected readonly selectedVisibleIds = computed(() => {
    const selected = this.selectedIds();
    return this.filteredItems()
      .filter((d) => selected.has(d.id))
      .map((d) => d.id);
  });
  protected readonly allVisibleSelected = computed(() => {
    const visible = this.filteredItems();
    const selected = this.selectedIds();
    return visible.length > 0 && visible.every((d) => selected.has(d.id));
  });
  protected readonly someVisibleSelected = computed(() => {
    const visible = this.filteredItems();
    const selected = this.selectedIds();
    const count = visible.filter((d) => selected.has(d.id)).length;
    return count > 0 && count < visible.length;
  });
  protected readonly canSubmitBulk = computed(() => {
    const count = this.selectedVisibleIds().length;
    return count > 0 && count <= this.maxBulkApprove;
  });
  protected readonly hasMore = computed(
    () => this.drafts.hasValue() && this.drafts.value().hasMore,
  );

  protected mediaInfo(d: DraftSummary): { count: number | null; label: string } | null {
    const extra = d as DraftSummaryWithMedia;
    if (typeof extra.mediaCount === 'number' && Number.isFinite(extra.mediaCount) && extra.mediaCount > 0) {
      return {
        count: extra.mediaCount,
        label: extra.mediaCount === 1 ? '1 Medium' : `${extra.mediaCount} Medien`,
      };
    }
    if (Array.isArray(extra.media) && extra.media.length > 0) {
      return {
        count: extra.media.length,
        label: extra.media.length === 1 ? '1 Medium' : `${extra.media.length} Medien`,
      };
    }
    if (extra.hasMedia === true) {
      return { count: null, label: 'Mit Medien' };
    }
    return null;
  }

  protected rowSelectLabel(d: DraftSummary): string {
    const title = d.ideaTitle || '(ohne Titel)';
    return `${title} (${this.platformLabel(d.platform)}, Variante ${d.variantNo}) auswählen`;
  }

  protected toggleRow(id: string, checked: boolean): void {
    if (this.bulkApproving()) {
      return;
    }
    this.selectedIds.update((prev) => {
      const next = new Set(prev);
      if (checked) {
        next.add(id);
      } else {
        next.delete(id);
      }
      return next;
    });
  }

  protected toggleAllVisible(checked: boolean): void {
    if (this.bulkApproving()) {
      return;
    }
    const visibleIds = this.filteredItems().map((d) => d.id);
    this.selectedIds.update((prev) => {
      const next = new Set(prev);
      for (const id of visibleIds) {
        if (checked) {
          next.add(id);
        } else {
          next.delete(id);
        }
      }
      return next;
    });
  }

  protected clearSelection(): void {
    if (this.bulkApproving()) {
      return;
    }
    this.selectedIds.set(new Set());
  }

  protected clearBulkFeedback(): void {
    this.bulkFeedback.set(null);
    this.bulkAnnouncement.set('');
  }

  protected async bulkApprove(): Promise<void> {
    if (this.bulkApproving() || !this.canBulkApprove() || !this.canSubmitBulk()) {
      return;
    }
    const startStatus = this.status();
    const startPlatform = this.platform();
    const ids = this.selectedVisibleIds();
    const snapshot = new Map(this.items().map((d) => [d.id, d]));
    const versions: Record<string, number> = {};
    for (const id of ids) {
      const draft = snapshot.get(id);
      if (draft !== undefined) {
        versions[id] = draft.version;
      }
    }
    this.bulkApproving.set(true);
    this.bulkFeedback.set(null);
    try {
      const res = await this.api.bulkApproveDrafts(ids, versions);
      if (this.status() !== startStatus || this.platform() !== startPlatform) {
        return;
      }
      const approved = res.approved ?? [];
      const failed = res.failed ?? [];
      const failedIds = new Set(failed.map((f) => f.id));
      const approvedIds = new Set(approved);
      this.selectedIds.update((prev) => {
        const next = new Set(prev);
        for (const id of ids) {
          if (!failedIds.has(id)) {
            next.delete(id);
          }
        }
        for (const id of approvedIds) {
          next.delete(id);
        }
        return next;
      });
      if (failed.length === 0) {
        const message =
          approved.length === 1
            ? '1 Entwurf freigegeben.'
            : `${approved.length} Entwürfe freigegeben.`;
        this.bulkFeedback.set({
          status: 'success',
          title: 'Sammelfreigabe abgeschlossen',
          detail: message,
          failed: [],
        });
        this.bulkAnnouncement.set(message);
      } else {
        const approvedText =
          approved.length === 1 ? '1 Entwurf freigegeben' : `${approved.length} Entwürfe freigegeben`;
        const failedText =
          failed.length === 1
            ? '1 Entwurf konnte nicht freigegeben werden.'
            : `${failed.length} Entwürfe konnten nicht freigegeben werden.`;
        const summary = `${approvedText}, ${failedText}`;
        const failedViews: BulkFailureView[] = failed.map((f) => ({
          id: f.id,
          label: this.formatDraftLabel(f.id, snapshot),
          message: sanitizeErrorText(f.message) || f.code || 'Freigabe fehlgeschlagen.',
        }));
        this.bulkFeedback.set({
          status: approved.length > 0 ? 'warning' : 'danger',
          title:
            approved.length > 0
              ? 'Sammelfreigabe teilweise fehlgeschlagen'
              : 'Sammelfreigabe fehlgeschlagen',
          detail: summary,
          failed: failedViews,
        });
        this.bulkAnnouncement.set(summary);
      }
      this.drafts.reload();
    } catch (err) {
      if (this.status() !== startStatus || this.platform() !== startPlatform) {
        return;
      }
      const message = actionErrorMessage(err);
      this.bulkFeedback.set({
        status: 'danger',
        title: 'Sammelfreigabe fehlgeschlagen',
        detail: message,
        failed: [],
      });
      this.bulkAnnouncement.set(`Sammelfreigabe fehlgeschlagen: ${message}`);
    } finally {
      this.bulkApproving.set(false);
    }
  }

  private formatDraftLabel(id: string, snapshot: Map<string, DraftSummary>): string {
    const draft = snapshot.get(id);
    if (!draft) {
      return id;
    }
    const title = draft.ideaTitle || '(ohne Titel)';
    return `${title} (${this.platformLabel(draft.platform)}, Variante ${draft.variantNo})`;
  }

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
    if (this.drafts.isLoading() || this.bulkApproving()) {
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
    if (this.bulkApproving() || this.drafts.isLoading() || this.limit() >= this.maxLimit) {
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
