import { Component, computed, inject, input, linkedSignal, resource, signal } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZEmptyState,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZSegment,
  ZSegmentOption,
  ZTab,
  ZTable,
  ZTableContainer,
  ZTabs,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import {
  DRAFT_STATUS,
  characterLimit,
  countCharacters,
  formatDateTime,
  formatNumber,
  platformName,
  splitList,
  statusOf,
} from '../core/format';
import { DraftListItem, PlatformDraft, ScheduleEntry, Warning } from '../core/models';
import { Session } from '../core/session';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { TextDialog, TextDialogData } from '../shared/text-dialog';
import { ScheduleDialog, ScheduleDialogData } from './schedule-dialog';

interface EditorModel {
  text: string;
  hashtags: string;
  linkUrl: string;
}

/** Draft editor: tabs per platform, variants, text with counter, warnings, review actions. */
@Component({
  selector: 'app-review-editor-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyState,
    ZField,
    ZInput,
    ZPageHeader,
    ZPanel,
    ZSegment,
    ZTab,
    ZTable,
    ZTableContainer,
    ZTabs,
  ],
  template: `
    @if (detail.error()) {
      <z-page-header title="Entwurf" />
      <app-load-error [error]="detail.error()" (retry)="detail.reload()" />
    } @else if (detail.isLoading() && !detail.hasValue()) {
      <z-page-header title="Entwurf" />
      <app-loading label="Entwurf wird geladen" />
    } @else if (detail.value(); as d) {
      <z-page-header [title]="d.idea.title || 'Entwurf'" [sub]="sub()">
        <a zBtn="ghost" routerLink="/review">Zur Liste</a>
        @if (canEdit() && (d.draft.status === 'DRAFT' || d.draft.status === 'REJECTED')) {
          <button zBtn="secondary" type="button" [disabled]="dirty()" (click)="run('submit')">Zur Prüfung einreichen</button>
        }
        @if (canReview() && d.draft.status === 'IN_REVIEW') {
          <button zBtn="secondary" type="button" [disabled]="dirty()" (click)="reject()">Ablehnen</button>
          <button zBtn="primary" type="button" [disabled]="dirty()" (click)="approve()">Freigeben</button>
        }
        @if (canReview() && d.draft.status === 'APPROVED') {
          <button zBtn="primary" type="button" [disabled]="dirty()" (click)="schedule()">Einplanen</button>
        }
        @if (canReview() && d.draft.status === 'SCHEDULED') {
          <button zBtn="secondary" type="button" (click)="unschedule()">Planung aufheben</button>
        }
      </z-page-header>

      @if (platformTabs().length > 1) {
        <nav zTabs aria-label="Plattformen">
          @for (tab of platformTabs(); track tab.platform) {
            <a zTab [routerLink]="['/review', tab.id]" [active]="tab.platform === d.draft.platform">
              {{ platformLabel(tab.platform) }}
            </a>
          }
        </nav>
      }

      @if (dirty()) {
        <z-alert status="info" title="Ungespeicherte Änderungen" icon="info">
          Speichere den Text, bevor du ihn einreichst, freigibst oder einplanst.
        </z-alert>
      }

      @if (allWarnings().length) {
        <z-alert status="warning" title="Hinweise zum Entwurf" icon="warning">
          <ul class="app-list">
            @for (w of allWarnings(); track $index) {
              <li>{{ w.message }} <span class="z-mono z-subtle">{{ w.code }}</span></li>
            }
          </ul>
        </z-alert>
      }

      <div class="app-columns">
        <z-panel title="Text" headingLevel="2">
          <div class="app-form">
            @if (variantOptions().length > 1) {
              <z-segment
                [options]="variantOptions()"
                [value]="d.draft.id"
                (valueChange)="openVariant($event)"
                ariaLabel="Variante"
              />
              <div class="app-row">
                @if (d.draft.selected) {
                  <z-badge status="success" dot>Gewählte Variante</z-badge>
                } @else if (canEdit()) {
                  <button zBtn="secondary" size="sm" type="button" (click)="run('select')">Diese Variante wählen</button>
                }
              </div>
            }
            <z-field label="Post-Text" for="draft-text" [hint]="counterText()" [error]="counterError()">
              <textarea
                zInput
                id="draft-text"
                rows="10"
                [readOnly]="!canEdit()"
                [invalid]="!!counterError()"
                [value]="model().text"
                (input)="update('text', $any($event.target).value)"
              ></textarea>
            </z-field>
            <z-field label="Hashtags" for="draft-tags" hint="Kommagetrennt, ohne #.">
              <input
                zInput
                mono
                id="draft-tags"
                [readOnly]="!canEdit()"
                [value]="model().hashtags"
                (input)="update('hashtags', $any($event.target).value)"
              />
            </z-field>
            <z-field label="Link" for="draft-link" hint="Mit UTM-Parametern, erzeugt vom Server.">
              <input
                zInput
                mono
                id="draft-link"
                type="url"
                [readOnly]="!canEdit()"
                [value]="model().linkUrl"
                (input)="update('linkUrl', $any($event.target).value)"
              />
            </z-field>
            @if (canEdit()) {
              <div class="z-cluster">
                <button zBtn="primary" type="button" [disabled]="!dirty()" [loading]="saving()" (click)="save()">
                  Speichern
                </button>
                <button zBtn="ghost" type="button" [disabled]="!dirty()" (click)="discard()">Verwerfen</button>
                <button zBtn="ghost" type="button" (click)="regenerate()">Neu erzeugen</button>
              </div>
            }
          </div>
        </z-panel>

        <z-panel title="Vorschau" headingLevel="2">
          <div class="app-content">
            <p class="app-pre app-preview">{{ model().text }}</p>
            @if (hashtagList().length) {
              <p class="app-text">
                @for (tag of hashtagList(); track tag) {
                  <span class="z-mono">#{{ tag }} </span>
                }
              </p>
            }
            @if (model().linkUrl) {
              <p class="app-text z-mono">{{ model().linkUrl }}</p>
            }
            <p class="app-text z-subtle">
              Version {{ d.draft.version }}
              @if (d.draft.approvedVersion) {
                · freigegeben in Version {{ d.draft.approvedVersion }}
              }
              · zuletzt geändert {{ date(d.draft.updatedAt) }} von {{ d.draft.updatedBy || '–' }}
            </p>
          </div>
        </z-panel>
      </div>

      <z-panel title="Verlauf" headingLevel="2" flush>
        @if (d.events.length === 0) {
          <z-empty-state title="Noch kein Verlauf">Einreichen, Freigeben und Ablehnen erscheinen hier.</z-empty-state>
        } @else {
          <z-table-container ariaLabel="Verlauf">
            <table zTable>
              <thead>
                <tr>
                  <th>Zeit</th>
                  <th>Person</th>
                  <th>Aktion</th>
                  <th>Status</th>
                  <th>Kommentar</th>
                </tr>
              </thead>
              <tbody>
                @for (e of d.events; track e.id) {
                  <tr>
                    <td class="z-mono">{{ date(e.createdAt) }}</td>
                    <td>{{ e.actor }}</td>
                    <td class="z-mono">{{ e.action }}</td>
                    <td>{{ statusLabel(e.fromStatus).label }} → {{ statusLabel(e.toStatus).label }}</td>
                    <td>{{ e.comment || '–' }}</td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
      </z-panel>
    }
  `,
})
export class ReviewEditorPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly router = inject(Router);
  private readonly session = inject(Session);

  /** Route parameter. */
  readonly id = input.required<string>();

  protected readonly saving = signal(false);

  protected readonly detail = resource({
    params: () => this.id(),
    loader: ({ params, abortSignal }) => this.api.draft(params, abortSignal),
  });
  private readonly siblings = resource({
    params: () => this.detail.value()?.post.id,
    loader: async ({ params, abortSignal }): Promise<DraftListItem[]> =>
      (await this.api.drafts({ limit: 500 }, abortSignal)).filter((d) => d.postId === params),
  });
  private readonly platforms = resource({ loader: ({ abortSignal }) => this.api.platforms(abortSignal) });

  protected readonly model = linkedSignal<EditorModel>(() => toModel(this.detail.value()?.draft));
  private readonly original = computed(() => toModel(this.detail.value()?.draft));
  protected readonly dirty = computed(() => {
    const a = this.model();
    const b = this.original();
    return a.text !== b.text || a.hashtags !== b.hashtags || a.linkUrl !== b.linkUrl;
  });

  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  protected readonly canReview = computed(() => this.session.hasRole('REVIEWER'));

  protected readonly sub = computed(() => {
    const d = this.detail.value();
    if (!d) {
      return '';
    }
    return `${platformName(d.draft.platform)} · ${statusOf(DRAFT_STATUS, d.draft.status).label} · Adapter ${d.draft.adapter || '–'}`;
  });

  protected readonly hashtagList = computed(() => splitList(this.model().hashtags).map((t) => t.replace(/^#/, '')));

  protected readonly limit = computed(() => {
    const d = this.detail.value();
    if (!d) {
      return null;
    }
    const caps = this.platforms.value()?.find((p) => p.id === d.draft.platform)?.capabilities;
    return characterLimit(d.draft.platform, caps);
  });

  protected readonly length = computed(() => countCharacters(this.model().text));

  protected readonly counterText = computed(() => {
    const limit = this.limit();
    const used = formatNumber(this.length());
    if (limit === null) {
      return `${used} Zeichen`;
    }
    const rest = limit - this.length();
    return rest <= limit * 0.1
      ? `${used} / ${formatNumber(limit)} Zeichen, noch ${formatNumber(rest)} frei`
      : `${used} / ${formatNumber(limit)} Zeichen`;
  });

  protected readonly counterError = computed(() => {
    const limit = this.limit();
    if (limit !== null && this.length() > limit) {
      return `${formatNumber(this.length())} / ${formatNumber(limit)} Zeichen: kürze den Text um ${formatNumber(this.length() - limit)} Zeichen.`;
    }
    return '';
  });

  protected readonly allWarnings = computed<Warning[]>(() => {
    const d = this.detail.value();
    if (!d) {
      return [];
    }
    const seen = new Set<string>();
    return [...(d.draft.warnings ?? []), ...(d.validation ?? [])].filter((w) => {
      const key = w.code + w.message;
      if (seen.has(key)) {
        return false;
      }
      seen.add(key);
      return true;
    });
  });

  protected readonly variantOptions = computed<ZSegmentOption[]>(() => {
    const d = this.detail.value();
    if (!d) {
      return [];
    }
    const all = [d.draft, ...d.variants.filter((v) => v.id !== d.draft.id)].sort((a, b) => a.variantNo - b.variantNo);
    return all.map((v) => ({ value: v.id, label: `Variante ${v.variantNo} · ${v.adapter}` }));
  });

  protected readonly platformTabs = computed(() => {
    const byPlatform = new Map<string, PlatformDraft>();
    for (const d of this.siblings.value() ?? []) {
      const current = byPlatform.get(d.platform);
      if (!current || (d.selected && !current.selected) || d.id === this.id()) {
        byPlatform.set(d.platform, d);
      }
    }
    return [...byPlatform.values()].map((d) => ({ platform: d.platform, id: d.id }));
  });

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected statusLabel(s: string) {
    return statusOf(DRAFT_STATUS, s);
  }

  protected update(field: keyof EditorModel, value: string): void {
    this.model.update((m) => ({ ...m, [field]: value }));
  }

  protected discard(): void {
    this.model.set(this.original());
  }

  protected openVariant(id: string): void {
    if (id && id !== this.id()) {
      void this.router.navigate(['/review', id]);
    }
  }

  protected async save(): Promise<void> {
    const m = this.model();
    this.saving.set(true);
    try {
      await this.api.updateDraft(this.id(), {
        text: m.text,
        hashtags: splitList(m.hashtags).map((t) => t.replace(/^#/, '')),
        linkUrl: m.linkUrl,
      });
      this.toast.success('Entwurf gespeichert');
      this.detail.reload();
    } catch (e) {
      this.toast.error(`Nicht gespeichert: ${errorMessage(e)}`);
    } finally {
      this.saving.set(false);
    }
  }

  protected async run(action: 'submit' | 'select'): Promise<void> {
    try {
      if (action === 'submit') {
        await this.api.submitDraft(this.id());
        this.toast.success('Entwurf zur Prüfung eingereicht');
      } else {
        await this.api.selectDraft(this.id());
        this.toast.success('Variante gewählt');
      }
      this.detail.reload();
      this.siblings.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    }
  }

  protected approve(): void {
    this.textDialog({
      title: 'Entwurf freigeben?',
      body: 'Nach der Freigabe kann der Post eingeplant werden. Spätere Änderungen setzen ihn zurück in die Prüfung.',
      label: 'Kommentar (optional)',
      confirmLabel: 'Freigeben',
      multiline: true,
    }).subscribe(async (comment) => {
      if (comment === undefined) {
        return;
      }
      try {
        await this.api.approveDraft(this.id(), comment || undefined);
        this.toast.success('Entwurf freigegeben');
        this.detail.reload();
      } catch (e) {
        this.toast.error(errorMessage(e));
      }
    });
  }

  protected reject(): void {
    this.textDialog({
      title: 'Entwurf ablehnen?',
      label: 'Begründung',
      hint: 'Die Redaktion sieht die Begründung im Verlauf.',
      confirmLabel: 'Ablehnen',
      requiredMessage: 'Schreib kurz, was geändert werden soll.',
      multiline: true,
      danger: true,
    }).subscribe(async (comment) => {
      if (!comment) {
        return;
      }
      try {
        await this.api.rejectDraft(this.id(), comment);
        this.toast.success('Entwurf abgelehnt');
        this.detail.reload();
      } catch (e) {
        this.toast.error(errorMessage(e));
      }
    });
  }

  protected regenerate(): void {
    this.textDialog({
      title: 'Text neu erzeugen?',
      body: 'Das LLM schreibt eine neue Fassung. Der aktuelle Text bleibt im Verlauf.',
      label: 'Hinweis an das LLM (optional)',
      confirmLabel: 'Neu erzeugen',
      multiline: true,
    }).subscribe(async (hint) => {
      if (hint === undefined) {
        return;
      }
      try {
        await this.api.regenerateDraft(this.id(), hint || undefined);
        this.toast.success('Neue Fassung wird erzeugt. Lade die Seite in einigen Sekunden neu.');
      } catch (e) {
        this.toast.error(errorMessage(e));
      }
    });
  }

  protected schedule(): void {
    const draft = this.detail.value()?.draft;
    if (!draft) {
      return;
    }
    this.dialog
      .open<ScheduleEntry[], ScheduleDialogData, ScheduleDialog>(ScheduleDialog, { data: { draft } })
      .closed.subscribe((entries) => {
        if (entries?.length) {
          this.toast.success(`Eingeplant für ${formatDateTime(entries[0].plannedAt)}`);
          this.detail.reload();
        }
      });
  }

  protected unschedule(): void {
    this.dialog
      .confirm({
        title: 'Planung aufheben?',
        body: 'Alle geplanten Termine dieses Entwurfs werden abgesagt. Der Entwurf geht zurück in den Status Entwurf.',
        confirmLabel: 'Planung aufheben',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          await this.api.unscheduleDraft(this.id());
          this.toast.success('Planung aufgehoben');
          this.detail.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }

  private textDialog(data: TextDialogData) {
    return this.dialog.open<string, TextDialogData, TextDialog>(TextDialog, { data }).closed;
  }
}

function toModel(draft: PlatformDraft | undefined): EditorModel {
  return {
    text: draft?.text ?? '',
    hashtags: (draft?.hashtags ?? []).join(', '),
    linkUrl: draft?.linkUrl ?? '',
  };
}
