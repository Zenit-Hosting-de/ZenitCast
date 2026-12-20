import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, ElementRef, computed, inject, linkedSignal, resource, signal, viewChild } from '@angular/core';
import { FormField, form, required, submit } from '@angular/forms/signals';
import { Router, RouterLink } from '@angular/router';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZCombobox,
  ZComboOption,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZSegment,
  ZSegmentOption,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { IDEA_STATUS, formatDateTime, platformName, statusOf } from '../core/format';
import { AcceptIdeaResult, Campaign, Idea, IdeaStatus, PlatformInfo } from '../core/models';
import { Session } from '../core/session';
import { sanitizeErrorText } from '../shared/action-error';
import { fieldError } from '../shared/forms';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { PlatformPicker } from '../shared/platform-picker';

const IDEAS_PAGE = 100;
/** The server's maximum for the ideas limit; beyond it the list continues with a cursor. */
const IDEAS_MAX = 500;
/** Maximum number of idea IDs allowed per bulk-discard request. */
const BULK_DISCARD_MAX = 50;

interface AcceptData {
  idea: Idea;
  platforms: PlatformInfo[];
}

/** Accept an idea: choose platforms and whether variants are generated. */
@Component({
  selector: 'app-accept-idea-dialog',
  imports: [PlatformPicker, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZToggle],
  styles: [
    `
      .accept-toggle-row {
        display: flex;
        align-items: center;
        gap: var(--space-3);
        min-width: 0;
      }
      .accept-toggle-row > z-toggle {
        flex: 0 0 auto;
      }
      .accept-toggle-row > span {
        min-width: 0;
        overflow-wrap: anywhere;
      }
    `,
  ],
  template: `
    <z-dialog [title]="'Idee annehmen: ' + data.idea.title">
      <form
        id="accept-idea-form"
        class="app-form"
        novalidate
        (submit)="$event.preventDefault(); accept()"
      >
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht angenommen" icon="error">{{
            error()
          }}</z-alert>
        }
        <p class="app-text z-muted">
          Für jede Plattform entsteht ein Entwurf, den du danach in der Freigabe prüfst. Ohne
          Auswahl gelten die Zielplattformen der Quelle, sonst alle aktiven Plattformen.
        </p>
        <app-platform-picker [platforms]="data.platforms" [(value)]="selected" />
        <div class="accept-toggle-row">
          <z-toggle [(checked)]="variants" ariaLabelledby="accept-idea-variants-label" />
          <span id="accept-idea-variants-label">
            Zusätzlich Varianten von weiteren Adaptern erzeugen
          </span>
        </div>
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="accept-idea-form" [loading]="busy()">
          Entwürfe erzeugen
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class AcceptIdeaDialog {
  protected readonly data = inject<AcceptData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<AcceptIdeaResult>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly selected = signal<string[]>([]);
  protected readonly variants = signal(false);
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected async accept(): Promise<void> {
    if (this.busy()) {
      return;
    }
    this.busy.set(true);
    this.ref.disableClose = true;
    this.error.set('');
    try {
      this.ref.close(
        await this.api.acceptIdea(this.data.idea.id, this.selected(), this.variants()),
      );
    } catch (e) {
      this.error.set(errorMessage(e));
    } finally {
      this.busy.set(false);
      this.ref.disableClose = false;
    }
  }
}

interface NewIdeaData {
  campaigns: Campaign[];
  platforms: PlatformInfo[];
}

interface BulkDiscardAlert {
  status: 'warning' | 'danger';
  title: string;
  detail: string;
  items: { id: string; label: string; message: string }[];
}

/** Manual idea. */
@Component({
  selector: 'app-new-idea-dialog',
  imports: [
    FormField,
    PlatformPicker,
    ZAlert,
    ZButton,
    ZCombobox,
    ZDialogActions,
    ZDialogLayout,
    ZField,
    ZInput,
  ],
  template: `
    <z-dialog title="Idee anlegen">
      <form
        id="new-idea-form"
        class="app-form"
        novalidate
        (submit)="$event.preventDefault(); save()"
      >
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht angelegt" icon="error">{{
            error()
          }}</z-alert>
        }
        <z-field label="Titel" for="idea-title" [error]="err(f.title())">
          <input zInput id="idea-title" [formField]="f.title" />
        </z-field>
        <z-field label="Blickwinkel" for="idea-angle" hint="Worum geht es im Post, für wen?">
          <input zInput id="idea-angle" [formField]="f.angle" />
        </z-field>
        <z-field label="Notizen" for="idea-notes">
          <textarea zInput id="idea-notes" rows="4" [formField]="f.notes"></textarea>
        </z-field>
        <z-field label="Ziel-Link" for="idea-url" hint="Wird mit UTM-Parametern versehen.">
          <input zInput mono id="idea-url" type="url" [formField]="f.targetUrl" />
        </z-field>
        <z-field label="Kampagne" for="idea-campaign" hint="Tippen filtert die Liste.">
          <z-combobox
            inputId="idea-campaign"
            [options]="campaignOptions"
            [(value)]="campaignId"
            emptyText="Keine Kampagne gefunden"
          />
        </z-field>
        <app-platform-picker [platforms]="data.platforms" [(value)]="platforms" />
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="new-idea-form" [loading]="busy()">
          Idee anlegen
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class NewIdeaDialog {
  protected readonly data = inject<NewIdeaData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<Idea>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly err = fieldError;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly campaignId = signal('');
  protected readonly platforms = signal<string[]>([]);
  protected readonly campaignOptions: ZComboOption[] = [
    { value: '', label: 'Keine Kampagne' },
    ...this.data.campaigns.map((c) => ({ value: c.id, label: c.name, note: c.slug })),
  ];
  protected readonly model = signal({ title: '', angle: '', notes: '', targetUrl: '' });
  protected readonly f = form(this.model, (p) => {
    required(p.title, { message: 'Gib der Idee einen Titel.' });
  });

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    await submit(this.f, async () => {
      // Closing while the request runs would hide an idea that is created anyway.
      this.busy.set(true);
      this.ref.disableClose = true;
      this.error.set('');
      try {
        const m = this.model();
        const idea = await this.api.createIdea({
          ...m,
          targetUrl: m.targetUrl || undefined,
          campaignId: this.campaignId() || undefined,
          platforms: this.platforms(),
        });
        this.ref.close(idea);
      } catch (e) {
        this.error.set(errorMessage(e));
      } finally {
        this.busy.set(false);
        this.ref.disableClose = false;
      }
    });
  }
}

/** Ideas: accept, discard, add own ideas. */
@Component({
  selector: 'app-ideas-page',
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
    ZTable,
    ZTableContainer,
  ],
  styles: [
    `
      .ideas-filters {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
        justify-content: space-between;
        min-width: 0;
      }
      .ideas-search {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: end;
        flex: 1 1 24ch;
        min-width: 0;
        max-width: 44ch;
      }
      .ideas-search > z-field {
        flex: 1 1 18ch;
        min-width: 0;
      }
      .ideas-meta {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }
      .ideas-cell-stack {
        display: grid;
        gap: var(--space-1);
        min-width: 14ch;
        overflow-wrap: anywhere;
      }
      .ideas-cell-nowrap {
        white-space: nowrap;
      }
      .ideas-footer {
        display: grid;
        gap: var(--space-2);
        padding: var(--space-4);
        border-block-start: 0.0625rem solid var(--border);
      }
      .ideas-bulk-bar {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-3);
        padding: var(--space-3) var(--space-4);
        background: var(--surface-raised);
        border-block-end: 0.0625rem solid var(--border);
      }
      .ideas-bulk-count {
        font-weight: 600;
        font-variant-numeric: tabular-nums;
      }
      .ideas-bulk-actions {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }
      .ideas-check-col {
        width: 1%;
        white-space: nowrap;
        vertical-align: middle;
      }
      .ideas-alert-body {
        display: grid;
        gap: var(--space-2);
      }
      .ideas-row-selected td {
        background: var(--accent-subtle);
      }
      @media (width < 40rem) {
        .ideas-filters > z-segment,
        .ideas-search {
          flex: 1 1 100%;
          max-width: 100%;
        }
        .ideas-bulk-actions {
          width: 100%;
          justify-content: flex-start;
        }
      }
    `,
  ],
  template: `
    <z-page-header title="Ideen" sub="Vorschläge aus Quellen und eigene Ideen.">
      <button zBtn="ghost" type="button" [loading]="ideas.isLoading()" (click)="refresh()">
        Aktualisieren
      </button>
      @if (canEdit()) {
        <button zBtn="primary" type="button" (click)="create()">Idee anlegen</button>
      }
    </z-page-header>
    <div class="ideas-filters">
      <z-segment
        [options]="filters"
        [value]="status()"
        (valueChange)="setStatus($event)"
        ariaLabel="Status der Ideen"
      />
      <div class="ideas-search" role="search" aria-label="Ideen durchsuchen">
        <z-field label="Suche" for="ideas-search">
          <input
            #searchInput
            zInput
            size="sm"
            id="ideas-search"
            type="search"
            autocomplete="off"
            placeholder="Titel, Blickwinkel oder Kampagne …"
            [value]="query()"
            (input)="setQuery($any($event.target).value)"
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
    @if (ideas.hasValue() && !ideas.error()) {
      <div class="ideas-meta">
        <span
          [class]="hasQuery() ? 'z-muted' : 'z-visually-hidden'"
          role="status"
          aria-live="polite"
          aria-atomic="true"
        >
          @if (hasQuery()) {
            {{ filteredIdeas().length }} von {{ ideaCount() }}
            {{ ideaCount() === 1 ? 'Idee' : 'Ideen' }} angezeigt
          } @else {
            {{ ideaCount() }} {{ ideaCount() === 1 ? 'Idee' : 'Ideen' }} im Status
            {{ currentStatusLabel() }}
          }
        </span>
      </div>
    }
    @if (bulkAlert(); as alert) {
      <z-alert
        role="alert"
        [status]="alert.status"
        [title]="alert.title"
        [icon]="alert.status === 'danger' ? 'error' : 'warning'"
      >
        <div class="ideas-alert-body">
          @if (alert.detail) {
            <p class="app-text">{{ alert.detail }}</p>
          }
          @if (alert.items.length > 0) {
            <ul class="app-list">
              @for (item of alert.items; track item.id) {
                <li>
                  <strong>{{ item.label }}</strong>: {{ item.message }}
                </li>
              }
            </ul>
          }
        </div>
        <button zAlertAction zBtn="ghost" size="sm" type="button" (click)="dismissBulkAlert()">
          Schließen
        </button>
      </z-alert>
    }
    @if (ideas.error()) {
      <app-load-error [error]="ideas.error()" (retry)="refresh()" />
    } @else if (ideas.isLoading() && !ideas.hasValue()) {
      <app-loading label="Ideen werden geladen" />
    } @else {
      <z-panel title="Ideen" headingLevel="2" flush>
        @if (ideaCount() === 0) {
          <z-empty-state title="Keine Ideen mit diesem Status">
            @if (status() === 'NEW') {
              Neue Ideen entstehen, sobald Quellen neue Einträge liefern.
            } @else if (status() === 'ACCEPTED') {
              Angenommene Ideen erscheinen hier, sobald du eine Idee zur Entwurfserstellung
              auswählst.
            } @else {
              Verworfene Ideen erscheinen hier.
            }
            @if (status() === 'NEW' && canEdit()) {
              <button zEmptyAction zBtn="secondary" size="sm" type="button" (click)="create()">
                Idee anlegen
              </button>
            } @else if (status() !== 'NEW') {
              <button
                zEmptyAction
                zBtn="secondary"
                size="sm"
                type="button"
                (click)="setStatus('NEW')"
              >
                Neue Ideen anzeigen
              </button>
            }
          </z-empty-state>
        } @else if (filteredIdeas().length === 0) {
          <z-empty-state title="Keine Treffer für diese Suche">
            Keine Idee in diesem Status passt zu „{{ trimmedQuery() }}“.
            <button zEmptyAction zBtn="secondary" size="sm" type="button" (click)="clearSearch()">
              Suche zurücksetzen
            </button>
          </z-empty-state>
        } @else {
          @if (canBulkDiscard() && selectedCount() > 0) {
            <div class="ideas-bulk-bar" role="region" aria-label="Massenaktionen für ausgewählte Ideen">
              <span class="ideas-bulk-count">{{ selectedCount() }} ausgewählt</span>
              <div class="ideas-bulk-actions">
                <button
                  zBtn="ghost"
                  size="sm"
                  type="button"
                  [disabled]="bulkBusy()"
                  (click)="clearSelection()"
                >
                  Auswahl aufheben
                </button>
                <button
                  zBtn="danger"
                  size="sm"
                  type="button"
                  [loading]="bulkBusy()"
                  (click)="bulkDiscard()"
                >
                  Ausgewählte verwerfen
                </button>
              </div>
            </div>
          }
          <z-table-container ariaLabel="Ideen">
            <table zTable>
              <caption class="z-visually-hidden">
                Ideen ({{ currentStatusLabel() }})
              </caption>
              <thead>
                <tr>
                  @if (canBulkDiscard()) {
                    <th scope="col" class="ideas-check-col">
                      <z-checkbox
                        ariaLabel="Alle sichtbaren auswählen"
                        [checked]="allVisibleSelected()"
                        [indeterminate]="someVisibleSelected()"
                        [disabled]="bulkBusy() || filteredIdeas().length === 0"
                        (checkedChange)="toggleAllVisible($event)"
                      />
                    </th>
                  }
                  <th scope="col">Titel</th>
                  <th scope="col">Kampagne</th>
                  <th scope="col">Herkunft</th>
                  <th scope="col">Status</th>
                  <th scope="col">Erstellt</th>
                  <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (idea of filteredIdeas(); track idea.id) {
                  <tr [class.ideas-row-selected]="canBulkDiscard() && isSelected(idea.id)">
                    @if (canBulkDiscard()) {
                      <td class="ideas-check-col">
                        <z-checkbox
                          [ariaLabel]="'Idee auswählen: ' + idea.title"
                          [checked]="isSelected(idea.id)"
                          [disabled]="bulkBusy() || isDiscarding(idea.id)"
                          (checkedChange)="toggleSelection(idea.id, $event)"
                        />
                      </td>
                    }
                    <td>
                      <div class="ideas-cell-stack">
                        <strong>{{ idea.title }}</strong>
                        @if (idea.angle) {
                          <div class="z-muted">{{ idea.angle }}</div>
                        }
                      </div>
                    </td>
                    <td>{{ campaignName(idea.campaignId) }}</td>
                    <td>
                      <z-badge [status]="idea.origin === 'LLM' ? 'info' : 'neutral'">
                        {{ idea.origin === 'LLM' ? 'LLM' : 'Manuell' }}
                      </z-badge>
                    </td>
                    <td>
                      <z-badge [status]="statusLabel(idea.status).badge" dot>{{
                        statusLabel(idea.status).label
                      }}</z-badge>
                    </td>
                    <td class="z-mono ideas-cell-nowrap">{{ date(idea.createdAt) }}</td>
                    <td>
                      <div class="app-actions">
                        @if (canEdit() && idea.status === 'NEW') {
                          <button
                            zBtn="secondary"
                            size="sm"
                            type="button"
                            [disabled]="isDiscarding(idea.id) || bulkBusy()"
                            (click)="accept(idea)"
                          >
                            Annehmen<span class="z-visually-hidden"> {{ idea.title }}</span>
                          </button>
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [disabled]="bulkBusy()"
                            [loading]="isDiscarding(idea.id)"
                            (click)="discard(idea)"
                          >
                            Verwerfen<span class="z-visually-hidden"> {{ idea.title }}</span>
                          </button>
                        }
                        @if (idea.status === 'ACCEPTED') {
                          <a zBtn="ghost" size="sm" routerLink="/review">
                            Zur Freigabe
                            <span class="z-visually-hidden"> für {{ idea.title }}</span>
                          </a>
                        }
                      </div>
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
        @if (ideaCount() === limit()) {
          <div class="ideas-footer">
            @if (hasQuery()) {
              <p class="app-text z-subtle">
                Die Suche filtert die {{ ideaCount() }} geladenen Ideen.
              </p>
            }
            <div class="app-actions">
              <button
                zBtn="secondary"
                size="sm"
                type="button"
                [loading]="ideas.isLoading()"
                (click)="more()"
              >
                Ältere Ideen laden
              </button>
            </div>
          </div>
        }
      </z-panel>
    }
    <div class="z-visually-hidden" role="status" aria-live="polite" aria-atomic="true">
      {{ bulkAnnouncement() }}
    </div>
  `,
})
export class IdeasPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly router = inject(Router);
  private readonly session = inject(Session);
  private readonly searchInput = viewChild<ElementRef<HTMLInputElement>>('searchInput');

  protected readonly filters: ZSegmentOption[] = [
    { value: 'NEW', label: 'Neu' },
    { value: 'ACCEPTED', label: 'Angenommen' },
    { value: 'DISCARDED', label: 'Verworfen' },
  ];
  protected readonly status = signal<string>('NEW');
  protected readonly query = signal('');
  protected readonly discardingIds = signal<ReadonlySet<string>>(new Set());
  protected readonly selectedIds = signal<ReadonlySet<string>>(new Set());
  protected readonly bulkBusy = signal(false);
  protected readonly bulkAlert = signal<BulkDiscardAlert | null>(null);
  protected readonly bulkAnnouncement = signal('');
  protected readonly trimmedQuery = computed(() => this.query().trim());
  protected readonly hasQuery = computed(() => this.trimmedQuery().length > 0);
  protected readonly currentStatusLabel = computed(
    () => this.filters.find((f) => f.value === this.status())?.label ?? this.status(),
  );
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  protected readonly canBulkDiscard = computed(() => this.canEdit() && this.status() === 'NEW');

  // The list grows by reloading with a larger limit, so accepting or
  // discarding an idea never leaves stale rows behind. Past the server's cap
  // per request the loader continues with a cursor from the last idea, so
  // there is no hidden upper bound. The limit is read in the loader, not in
  // params: a reload keeps the rows on screen.
  protected readonly limit = linkedSignal({ source: this.status, computation: () => IDEAS_PAGE });
  protected readonly ideas = resource({
    params: () => this.status() as IdeaStatus,
    loader: ({ params, abortSignal }) => this.loadIdeas(params, this.limit(), abortSignal),
  });
  protected readonly ideaCount = computed(() =>
    this.ideas.hasValue() ? this.ideas.value().length : 0,
  );
  protected readonly filteredIdeas = computed(() => {
    const list = this.ideas.hasValue() ? this.ideas.value() : [];
    const term = this.trimmedQuery().toLowerCase();
    if (!term) {
      return list;
    }
    return list.filter((idea) => {
      const origin = idea.origin === 'LLM' ? 'llm' : 'manuell';
      const campaign = idea.campaignId ? this.campaignName(idea.campaignId) : '';
      const status = this.statusLabel(idea.status).label;
      return [idea.title, idea.angle, idea.notes, campaign, origin, status].some((field) =>
        (field ?? '').toLowerCase().includes(term),
      );
    });
  });
  protected readonly visibleIds = computed(() =>
    this.canBulkDiscard() ? this.filteredIdeas().map((idea) => idea.id) : [],
  );
  protected readonly selectedVisibleIds = computed(() => {
    if (!this.canBulkDiscard()) {
      return [];
    }
    const sel = this.selectedIds();
    return this.visibleIds().filter((id) => sel.has(id));
  });
  protected readonly selectedCount = computed(() => this.selectedVisibleIds().length);
  protected readonly allVisibleSelected = computed(() => {
    const total = this.visibleIds().length;
    return total > 0 && this.selectedCount() === total;
  });
  protected readonly someVisibleSelected = computed(() => {
    const count = this.selectedCount();
    return count > 0 && count < this.visibleIds().length;
  });
  private readonly campaigns = resource({
    loader: ({ abortSignal }) => this.api.campaigns(abortSignal),
  });
  private readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });

  protected readonly date = formatDateTime;
  protected setStatus(next: string): void {
    if (this.status() === next) {
      return;
    }
    this.status.set(next);
    this.selectedIds.set(new Set());
    this.bulkAlert.set(null);
    this.bulkAnnouncement.set('');
  }
  protected setQuery(next: string): void {
    if (this.query() === next) {
      return;
    }
    this.query.set(next);
    if (this.selectedIds().size > 0) {
      this.selectedIds.set(new Set());
    }
  }
  protected clearSearch(): void {
    this.query.set('');
    if (this.selectedIds().size > 0) {
      this.selectedIds.set(new Set());
    }
    this.searchInput()?.nativeElement.focus();
  }
  protected onSearchEscape(event: Event): void {
    if (!this.hasQuery()) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    this.query.set('');
    if (this.selectedIds().size > 0) {
      this.selectedIds.set(new Set());
    }
  }
  protected isSelected(id: string): boolean {
    return this.selectedIds().has(id);
  }
  protected toggleSelection(id: string, checked: boolean): void {
    if (this.bulkBusy() || !this.canBulkDiscard()) {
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
    if (this.bulkBusy() || !this.canBulkDiscard()) {
      return;
    }
    this.selectedIds.set(checked ? new Set(this.visibleIds()) : new Set());
  }
  protected clearSelection(): void {
    if (this.bulkBusy()) {
      return;
    }
    this.selectedIds.set(new Set());
  }
  protected dismissBulkAlert(): void {
    this.bulkAlert.set(null);
  }
  protected isDiscarding(id: string): boolean {
    return this.discardingIds().has(id);
  }
  protected refresh(): void {
    if (this.ideas.isLoading()) {
      return;
    }
    this.ideas.reload();
  }
  protected more(): void {
    if (this.ideas.isLoading()) {
      return;
    }
    this.limit.update((n) => n + IDEAS_PAGE);
    this.ideas.reload();
  }

  /** Loads up to `limit` ideas in requests of at most IDEAS_MAX each. */
  private async loadIdeas(status: IdeaStatus, limit: number, signal: AbortSignal): Promise<Idea[]> {
    const all: Idea[] = [];
    for (;;) {
      const want = Math.min(limit - all.length, IDEAS_MAX);
      const last = all.at(-1);
      const page = await this.api.ideas(
        status,
        want,
        signal,
        last && { createdAt: last.createdAt, id: last.id },
      );
      all.push(...page);
      if (page.length < want || all.length >= limit) {
        return all;
      }
    }
  }
  protected statusLabel(s: string) {
    return statusOf(IDEA_STATUS, s);
  }
  protected campaignName(id?: string): string {
    if (!id) {
      return '–';
    }
    const campaigns = this.campaigns.hasValue() ? this.campaigns.value() : [];
    return campaigns.find((c) => c.id === id)?.name ?? '–';
  }

  private platformList(): PlatformInfo[] {
    return this.platforms.hasValue() ? this.platforms.value() : [];
  }

  protected accept(idea: Idea): void {
    if (this.isDiscarding(idea.id) || this.bulkBusy()) {
      return;
    }
    this.dialog
      .open<AcceptIdeaResult, AcceptData, AcceptIdeaDialog>(AcceptIdeaDialog, {
        data: { idea, platforms: this.platformList() },
      })
      .closed.subscribe((result) => {
        if (result) {
          // One job per platform; with variants a job yields a draft per adapter.
          const n = result.jobIds.length;
          this.toast.show(
            `Entwürfe für ${n} ${n === 1 ? 'Plattform' : 'Plattformen'} werden erzeugt`,
            {
              status: 'success',
              actionLabel: 'Zur Freigabe',
              action: () => void this.router.navigate(['/review']),
            },
          );
          const skipped = result.skippedPlatforms ?? [];
          if (skipped.length > 0) {
            this.toast.warning(
              `Kein Entwurf für ${skipped.map(platformName).join(', ')}, weil deaktiviert`,
            );
          }
          this.removeFromSelection(idea.id);
          this.ideas.reload();
        }
      });
  }

  protected async discard(idea: Idea): Promise<void> {
    if (this.isDiscarding(idea.id) || this.bulkBusy()) {
      return;
    }
    this.discardingIds.update((prev) => {
      const next = new Set(prev);
      next.add(idea.id);
      return next;
    });
    try {
      await this.api.discardIdea(idea.id);
      this.removeFromSelection(idea.id);
      this.toast.success(`Idee ${idea.title} verworfen`);
      this.ideas.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.discardingIds.update((prev) => {
        const next = new Set(prev);
        next.delete(idea.id);
        return next;
      });
    }
  }

  protected async bulkDiscard(): Promise<void> {
    if (this.bulkBusy() || !this.canBulkDiscard()) {
      return;
    }
    const discarding = this.discardingIds();
    const ids = this.selectedVisibleIds().filter((id) => !discarding.has(id));
    if (ids.length === 0) {
      return;
    }
    const titleById = new Map(this.filteredIdeas().map((idea) => [idea.id, idea.title]));
    this.bulkBusy.set(true);
    this.bulkAlert.set(null);
    this.bulkAnnouncement.set('');
    const discardedIds: string[] = [];
    const failed: { id: string; code: string; message: string }[] = [];
    let processedCount = 0;
    try {
      for (let i = 0; i < ids.length; i += BULK_DISCARD_MAX) {
        const chunk = ids.slice(i, i + BULK_DISCARD_MAX);
        const result = await this.api.bulkDiscardIdeas(chunk);
        if (this.status() !== 'NEW') {
          return;
        }
        discardedIds.push(...(result.discarded ?? []));
        failed.push(...(result.failed ?? []));
        processedCount += chunk.length;
      }
      const discardedCount = discardedIds.length;
      const failedCount = failed.length;
      if (failedCount === 0) {
        this.selectedIds.set(new Set());
        const msg = discardedCount === 1 ? '1 Idee verworfen' : `${discardedCount} Ideen verworfen`;
        this.bulkAnnouncement.set(`${msg}.`);
        this.toast.success(msg);
      } else {
        this.selectedIds.set(new Set(failed.map((f) => f.id)));
        const isPartial = discardedCount > 0;
        const title = isPartial
          ? `${discardedCount} ${discardedCount === 1 ? 'Idee' : 'Ideen'} verworfen, ${failedCount} fehlgeschlagen`
          : `${failedCount} ${failedCount === 1 ? 'Idee konnte' : 'Ideen konnten'} nicht verworfen werden`;
        const detail = isPartial
          ? 'Die fehlgeschlagenen Ideen bleiben ausgewählt.'
          : 'Die betroffenen Ideen bleiben ausgewählt.';
        this.bulkAlert.set({
          status: isPartial ? 'warning' : 'danger',
          title,
          detail,
          items: failed.map((f) => ({
            id: f.id,
            label: titleById.get(f.id) ?? f.id,
            message: sanitizeErrorText(f.message) || 'Verwerfen fehlgeschlagen.',
          })),
        });
        this.bulkAnnouncement.set(`${title}. ${detail}`);
        if (isPartial) {
          this.toast.warning(title);
        } else {
          this.toast.error(title);
        }
      }
      this.ideas.reload();
    } catch (e) {
      if (this.status() !== 'NEW') {
        return;
      }
      const remainingIds = ids.slice(processedCount);
      const keepSelected = new Set([...failed.map((f) => f.id), ...remainingIds]);
      if (processedCount > 0 || failed.length > 0) {
        this.selectedIds.set(keepSelected);
      }
      const msg = sanitizeErrorText(errorMessage(e)) || 'Verwerfen fehlgeschlagen.';
      const discardedCount = discardedIds.length;
      const title =
        discardedCount > 0
          ? `${discardedCount} ${discardedCount === 1 ? 'Idee' : 'Ideen'} verworfen, weitere fehlgeschlagen`
          : 'Ideen konnten nicht verworfen werden';
      const detail =
        discardedCount > 0
          ? `${msg} Die übrigen Ideen bleiben ausgewählt.`
          : msg;
      this.bulkAlert.set({
        status: discardedCount > 0 ? 'warning' : 'danger',
        title,
        detail,
        items: failed.map((f) => ({
          id: f.id,
          label: titleById.get(f.id) ?? f.id,
          message: sanitizeErrorText(f.message) || 'Verwerfen fehlgeschlagen.',
        })),
      });
      this.bulkAnnouncement.set(`${title}: ${detail}`);
      if (discardedCount > 0) {
        this.toast.warning(title);
        this.ideas.reload();
      } else {
        this.toast.error(msg);
      }
    } finally {
      this.bulkBusy.set(false);
    }
  }

  private removeFromSelection(id: string): void {
    if (!this.selectedIds().has(id)) {
      return;
    }
    this.selectedIds.update((prev) => {
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
  }

  protected create(): void {
    this.dialog
      .open<Idea, NewIdeaData, NewIdeaDialog>(NewIdeaDialog, {
        data: {
          campaigns: this.campaigns.hasValue() ? this.campaigns.value() : [],
          platforms: this.platformList(),
        },
      })
      .closed.subscribe((idea) => {
        if (idea) {
          this.toast.success(`Idee ${idea.title} angelegt`);
          if (this.status() === 'ACCEPTED') {
            this.ideas.reload();
          } else {
            this.setStatus('ACCEPTED');
          }
        }
      });
  }
}
