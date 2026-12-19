import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, ElementRef, computed, inject, linkedSignal, resource, signal, viewChild } from '@angular/core';
import { FormField, form, required, submit } from '@angular/forms/signals';
import { Router, RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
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
import { fieldError } from '../shared/forms';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { PlatformPicker } from '../shared/platform-picker';

const IDEAS_PAGE = 100;
/** The server's maximum for the ideas limit; beyond it the list continues with a cursor. */
const IDEAS_MAX = 500;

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
    ZBadge,
    ZButton,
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
      @media (width < 40rem) {
        .ideas-filters > z-segment,
        .ideas-search {
          flex: 1 1 100%;
          max-width: 100%;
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
      <z-segment [options]="filters" [(value)]="status" ariaLabel="Status der Ideen" />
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
                (click)="status.set('NEW')"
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
          <z-table-container ariaLabel="Ideen">
            <table zTable>
              <caption class="z-visually-hidden">
                Ideen ({{ currentStatusLabel() }})
              </caption>
              <thead>
                <tr>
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
                  <tr>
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
                            [disabled]="isDiscarding(idea.id)"
                            (click)="accept(idea)"
                          >
                            Annehmen<span class="z-visually-hidden"> {{ idea.title }}</span>
                          </button>
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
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
        }
      </z-panel>
    }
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
  protected readonly trimmedQuery = computed(() => this.query().trim());
  protected readonly hasQuery = computed(() => this.trimmedQuery().length > 0);
  protected readonly currentStatusLabel = computed(
    () => this.filters.find((f) => f.value === this.status())?.label ?? this.status(),
  );
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));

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
  private readonly campaigns = resource({
    loader: ({ abortSignal }) => this.api.campaigns(abortSignal),
  });
  private readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });

  protected readonly date = formatDateTime;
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
    if (this.isDiscarding(idea.id)) {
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
          this.ideas.reload();
        }
      });
  }

  protected async discard(idea: Idea): Promise<void> {
    if (this.isDiscarding(idea.id)) {
      return;
    }
    this.discardingIds.update((prev) => {
      const next = new Set(prev);
      next.add(idea.id);
      return next;
    });
    try {
      await this.api.discardIdea(idea.id);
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
          this.status.set('ACCEPTED');
          this.ideas.reload();
        }
      });
  }
}
