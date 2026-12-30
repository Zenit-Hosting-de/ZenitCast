import {
  Component,
  DestroyRef,
  ElementRef,
  computed,
  inject,
  input,
  linkedSignal,
  resource,
  signal,
  viewChild,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { Observable, firstValueFrom } from 'rxjs';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZDialog,
  ZEmptyState,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZSelect,
  ZTab,
  ZTable,
  ZTableContainer,
  ZTabs,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { actionErrorMessage, isStaleError } from '../shared/action-error';
import {
  DRAFT_STATUS,
  formatDateTime,
  formatNumber,
  platformName,
  splitList,
  statusOf,
} from '../core/format';
import {
  CommunityVoucher,
  DiscordAccountSettings,
  DiscordBotStatus,
  DiscordChannelType,
  DiscordPostOptions,
  DraftListItem,
  DraftPatch,
  DraftStatus,
  MediaAsset,
  PlatformAccount,
  PlatformDraft,
  ScheduleEntry,
  Warning,
} from '../core/models';
import { PostCount, countPost, linkLengthFor, renderPost } from '../core/post-text';
import { Session } from '../core/session';
import { DiscordPreview } from '../shared/discord-preview';
import { DraftAIComment } from '../shared/draft-ai-comment';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { MediaStudio } from '../shared/media-studio';
import { PlatformPreviewComponent } from '../shared/platform-preview';
import { resourceValue } from '../shared/resource';
import { TextDialog, TextDialogData } from '../shared/text-dialog';
import { discordAccountMeta } from './account-setup';
import { ScheduleDialog, ScheduleDialogData } from './schedule-dialog';

interface DiscordOptionsModel {
  useEmbed: boolean | undefined;
  ctaLabel: string | undefined;
  threadTitle: string;
  forumTagIds: string[] | undefined;
  autoReactions: string[];
  voucherSlug: string;
  showHelpButton: boolean;
  showFeedbackButton: boolean;
}

interface EditorModel {
  text: string;
  hashtags: string;
  linkUrl: string;
  accountId: string;
  discord: DiscordOptionsModel;
}

/** One variant in the side-by-side comparison. */
interface VariantView {
  draft: PlatformDraft;
  current: boolean;
  rendered: string;
  count: PostCount;
}

/**
 * Draft editor: tabs per platform, text with a live character counter, server
 * validation, variants side by side, review actions.
 */
@Component({
  selector: 'app-review-editor-page',
  host: {
    '(window:beforeunload)': 'warnBeforeUnload($event)',
    '(document:keydown)': 'saveShortcut($event)',
  },
  imports: [
    DiscordPreview,
    DraftAIComment,
    LoadError,
    Loading,
    MediaStudio,
    PlatformPreviewComponent,
    RouterLink,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZEmptyState,
    ZField,
    ZInput,
    ZPageHeader,
    ZPanel,
    ZSelect,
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
    } @else if (resourceValue(detail); as d) {
      <z-page-header [title]="d.idea.title || 'Entwurf'" [sub]="sub()">
        <a zBtn="ghost" routerLink="/review">Zur Liste</a>
        @if (canEdit() && (d.draft.status === 'DRAFT' || d.draft.status === 'REJECTED')) {
          <button
            zBtn="secondary"
            type="button"
            [attr.aria-describedby]="hasUnsavedChanges() ? 'unsaved-alert' : null"
            [disabled]="dirty() || actionBusy()"
            [loading]="busyAction() === 'submit'"
            (click)="submit()"
          >
            Zur Prüfung einreichen
          </button>
        }
        @if (canReview() && d.draft.status === 'IN_REVIEW') {
          <button
            zBtn="secondary"
            type="button"
            [attr.aria-describedby]="hasUnsavedChanges() ? 'unsaved-alert' : null"
            [disabled]="dirty() || actionBusy()"
            [loading]="busyAction() === 'reject'"
            (click)="reject()"
          >
            Ablehnen
          </button>
          <button
            zBtn="primary"
            type="button"
            [attr.aria-describedby]="approveDisabledReason()"
            [disabled]="dirty() || overLimit() || notSelected() || actionBusy()"
            [loading]="busyAction() === 'approve'"
            (click)="approve()"
          >
            Freigeben
          </button>
        }
        @if (canReview() && d.draft.status === 'APPROVED') {
          <button
            zBtn="primary"
            type="button"
            [attr.aria-describedby]="scheduleDisabledReason()"
            [disabled]="dirty() || notSelected() || actionBusy()"
            (click)="schedule()"
          >
            Einplanen
          </button>
        }
        @if (canReview() && d.draft.status === 'SCHEDULED') {
          <button
            zBtn="secondary"
            type="button"
            [attr.aria-describedby]="hasUnsavedChanges() ? 'unsaved-alert' : null"
            [disabled]="dirty() || actionBusy()"
            [loading]="busyAction() === 'unschedule'"
            (click)="unschedule()"
          >
            Planung aufheben
          </button>
        }
      </z-page-header>

      @if (platformTabs().length > 1) {
        <nav
          zTabs
          aria-label="Plattformen"
          [attr.aria-describedby]="hasUnsavedChanges() ? 'unsaved-alert' : null"
        >
          @for (tab of platformTabs(); track tab.platform) {
            <a
              zTab
              [routerLink]="['/review', tab.id]"
              [active]="tab.platform === d.draft.platform"
              [attr.aria-current]="tab.platform === d.draft.platform ? 'page' : null"
            >
              {{ platformLabel(tab.platform) }}
            </a>
          }
        </nav>
      }

      @if (publishedUrl(); as url) {
        <z-alert
          status="success"
          title="Auf Plattform veröffentlicht"
          icon="check_circle"
          data-testid="published-alert"
        >
          Dieser Beitrag wurde veröffentlicht und ist live abrufbar.
          <a
            zAlertAction
            zBtn="secondary"
            size="sm"
            [href]="url"
            target="_blank"
            rel="noopener noreferrer"
          >
            Auf Plattform öffnen <span aria-hidden="true">↗</span>
            <span class="z-visually-hidden"> (öffnet in neuem Tab)</span>
          </a>
        </z-alert>
      }

      @if (hasUnsavedChanges()) {
        <z-alert
          status="info"
          title="Ungespeicherte Änderungen"
          icon="info"
          id="unsaved-alert"
          data-testid="unsaved-alert"
        >
          Speichere den Text (Strg+S / ⌘S), bevor du ihn einreichst, freigibst oder einplanst. Beim
          Verlassen oder Wechseln des Entwurfs wirst du vorher gefragt.
        </z-alert>
      }

      @if (notSelected() && (d.draft.status === 'IN_REVIEW' || d.draft.status === 'APPROVED')) {
        <z-alert
          status="info"
          title="Nicht die gewählte Variante"
          icon="info"
          id="not-selected-alert"
        >
          Nur die gewählte Variante wird freigegeben, eingeplant und veröffentlicht. Wähle diese
          Variante unter „Varianten vergleichen“, um sie freizugeben.
        </z-alert>
      }

      @if (overLimit() && canReview() && d.draft.status === 'IN_REVIEW') {
        <z-alert status="danger" title="Freigabe gesperrt" icon="error" id="over-limit-alert">
          Der Text ist länger, als {{ platformLabel(d.draft.platform) }} erlaubt. Kürze ihn und
          speichere, dann kannst du ihn freigeben.
        </z-alert>
      }

      @if (validation().length) {
        <z-alert
          status="danger"
          title="Prüfung für {{ platformLabel(d.draft.platform) }}"
          icon="error"
        >
          <ul class="app-list">
            @for (w of validation(); track $index) {
              <li>
                {{ w.message }} <span class="z-mono z-subtle">{{ w.code }}</span>
              </li>
            }
          </ul>
          @if (hasUnsavedChanges()) {
            <p class="app-text" data-testid="unsaved-validation-hint">
              Die Prüfung bezieht sich auf die gespeicherte Fassung. Speichere, um sie zu
              aktualisieren.
            </p>
          }
        </z-alert>
      }

      @if (warnings().length) {
        <z-alert status="warning" title="Hinweise zum Entwurf" icon="warning">
          <ul class="app-list">
            @for (w of warnings(); track $index) {
              <li>
                {{ w.message }} <span class="z-mono z-subtle">{{ w.code }}</span>
              </li>
            }
          </ul>
        </z-alert>
      }

      <div class="app-columns">
        <z-panel title="Text" headingLevel="2">
          <div class="app-form">
            @if (dirty() && withdrawsApproval(d.draft.status)) {
              <z-alert
                status="warning"
                title="Speichern hebt die Freigabe auf"
                icon="warning"
                data-testid="withdraw-warning"
              >
                Wenn du speicherst, geht der Text zurück in die Prüfung. Geplante Termine werden
                abgesagt.
              </z-alert>
            }
            <z-field
              label="Post-Text"
              for="draft-text"
              [hint]="counterHint()"
              [error]="counterError()"
            >
              <textarea
                #draftText
                zInput
                id="draft-text"
                rows="10"
                [readOnly]="!canEdit() || saving()"
                [invalid]="!!counterError()"
                [value]="model().text"
                (input)="update('text', $any($event.target).value)"
              ></textarea>
            </z-field>
            <div class="app-counter">
              <span class="z-mono" data-testid="draft-counter">{{ counterLabel(count()) }}</span>
              @if (count().level === 'warning') {
                <z-badge status="warning" dot>Fast am Limit</z-badge>
              } @else if (count().level === 'error') {
                <z-badge status="danger" dot>Zu lang</z-badge>
              }
            </div>
            <p class="z-visually-hidden" role="status" aria-live="polite" aria-atomic="true">
              {{ counterAnnouncement() }}
            </p>
            <p
              class="z-visually-hidden"
              role="status"
              aria-live="polite"
              aria-atomic="true"
              data-testid="action-status"
            >
              {{ statusAnnouncement() }}
            </p>
            <p
              class="z-visually-hidden"
              role="alert"
              aria-live="assertive"
              aria-atomic="true"
              data-testid="action-error"
            >
              {{ errorAnnouncement() }}
            </p>
            <z-field label="Hashtags" for="draft-tags" hint="Kommagetrennt, ohne #.">
              <input
                zInput
                mono
                id="draft-tags"
                [readOnly]="!canEdit() || saving()"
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
                [readOnly]="!canEdit() || saving()"
                [value]="model().linkUrl"
                (input)="update('linkUrl', $any($event.target).value)"
              />
            </z-field>
            @if (d.draft.platform === 'discord' && discordAccounts().length > 0) {
              <z-field
                label="Discord-Zielkonto"
                for="draft-account"
                hint="Bot-Kanäle unterstützen Embeds, Threads, Crossposting und Dateianhänge."
                [error]="
                  discordAccountMissing()
                    ? 'Das gewählte Konto wurde nicht gefunden. Bitte wähle ein anderes Konto.'
                    : ''
                "
              >
                <z-select>
                  <select
                    id="draft-account"
                    data-testid="draft-account-select"
                    [disabled]="!canEdit() || saving()"
                    [value]="model().accountId"
                    (change)="update('accountId', $any($event.target).value)"
                  >
                    @if (!model().accountId) {
                      <option value="">Kein Konto gewählt</option>
                    } @else if (discordAccountMissing()) {
                      <option [value]="model().accountId" selected>
                        Unbekanntes Konto ({{ model().accountId }})
                      </option>
                    }
                    @for (acc of discordAccounts(); track acc.id) {
                      <option [value]="acc.id" [selected]="acc.id === model().accountId">
                        {{ formatAccountOption(acc) }}
                      </option>
                    }
                  </select>
                </z-select>
              </z-field>
            }
            <div class="z-cluster">
              @if (canEdit()) {
                <button
                  zBtn="primary"
                  type="button"
                  aria-keyshortcuts="Control+S Meta+S"
                  [attr.aria-describedby]="dirty() ? 'unsaved-alert' : null"
                  [disabled]="!dirty()"
                  [loading]="saving()"
                  (click)="save()"
                >
                  Speichern
                </button>
                <button zBtn="ghost" type="button" [disabled]="!dirty()" (click)="discard()">
                  Verwerfen
                </button>
                <button
                  zBtn="ghost"
                  type="button"
                  [attr.aria-describedby]="dirty() ? 'unsaved-alert' : null"
                  [disabled]="dirty() || actionBusy()"
                  [loading]="busyAction() === 'regenerate'"
                  (click)="regenerate()"
                >
                  Neu erzeugen
                </button>
              }
              <button
                zBtn="secondary"
                type="button"
                data-testid="copy-text-btn"
                [disabled]="!copyPayload()"
                (click)="copyText()"
              >
                Text kopieren
              </button>
              @if (canEdit() && dirty()) {
                <span class="z-cluster" data-testid="dirty-indicator">
                  <z-badge status="warning" dot>Ungespeichert</z-badge>
                  <span class="z-subtle">Strg+S / ⌘S</span>
                </span>
              }
            </div>
          </div>
        </z-panel>

        <z-panel title="Vorschau" headingLevel="2">
          <div class="app-content">
            @if (d.draft.platform === 'discord') {
              <app-discord-preview
                [text]="model().text"
                [hashtags]="hashtagList()"
                [linkUrl]="model().linkUrl"
                [media]="draftMedia()"
                [botName]="discordBotName()"
                [botAvatarUrl]="discordBotAvatarUrl()"
                [channelName]="discordSettings().channelName || ''"
                [channelType]="discordChannelType()"
                [guildName]="discordSettings().guildName || ''"
                [isBotAccount]="discordIsBot()"
                [availableVouchers]="communityVouchers()"
                [useEmbed]="discordUseEmbed()"
                [autoCrosspost]="discordSettings().autoCrosspost ?? false"
                [autoThread]="discordSettings().autoThread ?? false"
                [ctaLabel]="discordCtaLabel()"
                [threadTitle]="discordThreadTitle()"
                [selectedTagIds]="discordSelectedTagIds()"
                [autoReactions]="discordAutoReactions()"
                [voucherSlug]="discordVoucherSlug()"
                [showHelpButton]="discordShowHelpButton()"
                [showFeedbackButton]="discordShowFeedbackButton()"
                (useEmbedChange)="updateDiscord({ useEmbed: $event })"
                (ctaLabelChange)="updateDiscord({ ctaLabel: $event })"
                (threadTitleChange)="updateDiscord({ threadTitle: $event })"
                (selectedTagIdsChange)="updateDiscord({ forumTagIds: $event })"
                (autoReactionsChange)="updateDiscord({ autoReactions: $event })"
                (voucherSlugChange)="updateDiscord({ voucherSlug: $event })"
                (showHelpButtonChange)="updateDiscord({ showHelpButton: $event })"
                (showFeedbackButtonChange)="updateDiscord({ showFeedbackButton: $event })"
              />
            } @else {
              <app-platform-preview
                [platform]="d.draft.platform"
                [text]="model().text"
                [hashtags]="hashtagList()"
                [linkUrl]="model().linkUrl"
                [maxChars]="maxChars()"
                [media]="draftMedia()"
                [hasUnselectedReadyMedia]="hasUnselectedReadyMedia()"
              />
            }
            <p class="app-text z-subtle" data-testid="preview-meta">
              Version {{ d.draft.version }}
              @if (d.draft.approvedVersion) {
                · freigegeben in Version {{ d.draft.approvedVersion }}
              }
              · zuletzt geändert {{ date(d.draft.updatedAt) }} von {{ d.draft.updatedBy || '–' }}
            </p>
          </div>
        </z-panel>
      </div>

      <app-draft-ai-comment
        [draftId]="d.draft.id"
        [draftVersion]="d.draft.version"
        [draftStatus]="d.draft.status"
        [canEdit]="canEdit()"
        [events]="d.events"
        (commentApplied)="onAICommentApplied()"
      />

      <app-media-studio
        [draftId]="d.draft.id"
        [refreshToken]="mediaRefreshToken()"
        (mediaChanged)="reloadAfterMediaChange()"
      />

      @if (variants().length > 1) {
        <section class="app-content" aria-labelledby="variants-heading">
          <h2 id="variants-heading" class="app-subheading">Varianten vergleichen</h2>
          <div class="app-compare">
            @for (v of variants(); track v.draft.id) {
              <z-panel [title]="'Variante ' + v.draft.variantNo" headingLevel="3">
                <div class="app-content">
                  <p class="app-row" [id]="'variant-meta-' + v.draft.id">
                    <span class="z-mono">{{ v.draft.adapter || '–' }}</span>
                    @if (v.draft.selected) {
                      <z-badge status="success" dot>Gewählt</z-badge>
                    }
                    @if (v.current) {
                      <z-badge status="info">Im Editor</z-badge>
                    }
                    @if (v.count.level === 'error') {
                      <z-badge status="danger" dot>Zu lang</z-badge>
                    }
                  </p>
                  <p class="app-pre app-preview">{{ v.rendered }}</p>
                  <p class="app-text z-mono z-subtle">{{ counterLabel(v.count) }}</p>
                  @if (canEdit() || !v.current) {
                    <div class="z-cluster">
                      @if (canEdit() && !v.draft.selected) {
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          [attr.aria-describedby]="
                            'variant-meta-' +
                            v.draft.id +
                            (hasUnsavedChanges() ? ' unsaved-alert' : '')
                          "
                          [loading]="selecting() === v.draft.id"
                          [disabled]="dirty()"
                          (click)="select(v.draft)"
                        >
                          Diese Variante wählen
                        </button>
                      }
                      @if (!v.current) {
                        <a
                          zBtn="ghost"
                          size="sm"
                          [routerLink]="['/review', v.draft.id]"
                          [attr.aria-describedby]="hasUnsavedChanges() ? 'unsaved-alert' : null"
                        >
                          Variante {{ v.draft.variantNo }} bearbeiten
                        </a>
                      }
                    </div>
                  }
                </div>
              </z-panel>
            }
          </div>
        </section>
      }

      <z-panel title="Verlauf" headingLevel="2" flush>
        @if (d.events.length === 0) {
          <z-empty-state title="Noch kein Verlauf"
            >Einreichen, Freigeben und Ablehnen erscheinen hier.</z-empty-state
          >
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
                    <td>
                      {{ statusLabel(e.fromStatus).label }} → {{ statusLabel(e.toStatus).label }}
                    </td>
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
  private readonly destroyRef = inject(DestroyRef);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);

  /** Route parameter. */
  readonly id = input.required<string>();

  protected readonly resourceValue = resourceValue;
  protected readonly saving = signal(false);
  protected readonly busyAction = signal<
    'submit' | 'approve' | 'reject' | 'regenerate' | 'unschedule' | null
  >(null);
  protected readonly actionBusy = computed(() => this.busyAction() !== null);
  protected readonly statusAnnouncement = signal('');
  protected readonly errorAnnouncement = signal('');
  protected readonly mediaRefreshToken = signal(0);
  private readonly draftTextRef = viewChild<ElementRef<HTMLTextAreaElement>>('draftText');
  private destroyed = false;
  private conflictAbort: AbortController | null = null;
  private mediaRefreshAbort: AbortController | null = null;
  private mediaRefreshSeq = 0;

  constructor() {
    this.destroyRef.onDestroy(() => {
      this.destroyed = true;
      this.conflictAbort?.abort();
      this.mediaRefreshAbort?.abort();
    });
  }

  protected readonly detail = resource({
    params: () => this.id(),
    loader: ({ params, abortSignal }) => this.api.draft(params, abortSignal),
  });
  private readonly siblings = resource({
    params: () => resourceValue(this.detail)?.post.id,
    loader: async ({ params, abortSignal }): Promise<DraftListItem[]> =>
      (await this.api.drafts({ postId: params, limit: 500 }, abortSignal)).filter(
        (d) => d.postId === params,
      ),
  });
  /** Limits as the server validates them: those of the draft's selected account, if it has one. */
  private readonly platforms = resource({
    params: () => {
      const d = resourceValue(this.detail);
      return d ? this.model().accountId || d.draft.accountId || '' : undefined;
    },
    loader: ({ params, abortSignal }) => this.api.platforms(abortSignal, params || undefined),
  });
  /** Draft media preview assets loaded for all platforms. */
  private readonly draftMediaRes = resource({
    params: () => {
      const d = resourceValue(this.detail)?.draft;
      return d && d.id === this.id() ? d.id : undefined;
    },
    loader: async ({ params, abortSignal }): Promise<MediaAsset[]> => {
      try {
        return (await this.api.draftMedia(params, abortSignal)).items ?? [];
      } catch (e) {
        if (abortSignal.aborted || isAbortError(e)) {
          throw e;
        }
        return [];
      }
    },
  });
  private readonly discordBotStatusRes = resource({
    params: () => {
      const d = resourceValue(this.detail)?.draft;
      return d?.platform === 'discord' ? d.id : undefined;
    },
    loader: async ({ abortSignal }): Promise<DiscordBotStatus | undefined> => {
      try {
        return await this.api.discordBotStatus(abortSignal);
      } catch (e) {
        if (abortSignal.aborted || isAbortError(e)) {
          throw e;
        }
        return undefined;
      }
    },
  });
  private readonly discordAccountsRes = resource({
    params: () => {
      const d = resourceValue(this.detail)?.draft;
      return d?.platform === 'discord' ? d.id : undefined;
    },
    loader: async ({ abortSignal }): Promise<PlatformAccount[]> => {
      try {
        return await this.api.accounts(abortSignal);
      } catch (e) {
        if (abortSignal.aborted || isAbortError(e)) {
          throw e;
        }
        return [];
      }
    },
  });
  private readonly communityVouchersRes = resource({
    params: () => {
      const d = resourceValue(this.detail)?.draft;
      return d?.platform === 'discord' ? d.id : undefined;
    },
    loader: async ({ abortSignal }): Promise<CommunityVoucher[]> => {
      try {
        const res = await this.api.communityVouchers(true, abortSignal);
        return Array.isArray(res) ? res : [];
      } catch (e) {
        if (abortSignal.aborted || isAbortError(e)) {
          throw e;
        }
        return [];
      }
    },
  });

  protected readonly draftMedia = computed<MediaAsset[]>(() => {
    const d = resourceValue(this.detail)?.draft;
    if (!d || d.id !== this.id() || this.draftMediaRes.error()) {
      return [];
    }
    return resourceValue(this.draftMediaRes) ?? [];
  });
  protected readonly hasUnselectedReadyMedia = computed(() => {
    const media = this.draftMedia();
    const hasSelectedReady = media.some((m) => m.status === 'ready' && m.selected);
    return !hasSelectedReady && media.some((m) => m.status === 'ready' && !m.selected);
  });
  protected readonly discordAccounts = computed<PlatformAccount[]>(() =>
    (resourceValue(this.discordAccountsRes) ?? []).filter((a) => a.platform === 'discord'),
  );
  protected readonly discordAccountMissing = computed(() => {
    const accountId = this.model().accountId;
    if (!accountId || !this.discordAccountsRes.hasValue()) {
      return false;
    }
    return !this.discordAccounts().some((a) => a.id === accountId);
  });
  private readonly discordAccount = computed<PlatformAccount | undefined>(() => {
    const accountId = this.model().accountId || resourceValue(this.detail)?.draft.accountId;
    if (!accountId) {
      return undefined;
    }
    return this.discordAccounts().find((a) => a.id === accountId);
  });
  protected readonly discordSettings = computed<DiscordAccountSettings>(
    () => (this.discordAccount()?.settings ?? {}) as DiscordAccountSettings,
  );
  protected readonly discordChannelType = computed<DiscordChannelType>(() => {
    const t = this.discordSettings().channelType;
    return t === 'announcement' || t === 'forum' ? t : 'text';
  });
  protected readonly discordIsBot = computed(() => {
    const st = this.discordSettings();
    if (this.discordAccount()) {
      return Boolean(st.channelId || st.guildId);
    }
    return Boolean(resourceValue(this.discordBotStatusRes)?.configured);
  });
  protected readonly discordBotName = computed(() => {
    const st = this.discordSettings();
    const bot = resourceValue(this.discordBotStatusRes)?.botUser;
    if (this.discordIsBot()) {
      return bot?.globalName || bot?.username || st.username || 'ZenitCast Bot';
    }
    return st.username || this.discordAccount()?.displayName || 'ZenitCast';
  });
  protected readonly discordBotAvatarUrl = computed(() => {
    const st = this.discordSettings();
    const bot = resourceValue(this.discordBotStatusRes)?.botUser;
    return this.discordIsBot() ? bot?.avatarUrl || st.avatarUrl : st.avatarUrl;
  });
  protected readonly communityVouchers = computed<CommunityVoucher[]>(() => {
    if (this.communityVouchersRes.error()) {
      return [];
    }
    return resourceValue(this.communityVouchersRes) ?? [];
  });
  protected readonly discordUseEmbed = computed(
    () => this.model().discord.useEmbed ?? this.discordSettings().useEmbed ?? true,
  );
  protected readonly discordCtaLabel = computed(
    () => this.model().discord.ctaLabel ?? this.discordSettings().ctaLabel ?? '',
  );
  protected readonly discordThreadTitle = computed(() => this.model().discord.threadTitle);
  protected readonly discordSelectedTagIds = computed(
    () => this.model().discord.forumTagIds ?? this.discordSettings().forumTagIds ?? [],
  );
  protected readonly discordAutoReactions = computed(() => this.model().discord.autoReactions);
  protected readonly discordVoucherSlug = computed(() => this.model().discord.voucherSlug);
  protected readonly discordShowHelpButton = computed(() => this.model().discord.showHelpButton);
  protected readonly discordShowFeedbackButton = computed(
    () => this.model().discord.showFeedbackButton,
  );

  protected readonly model = linkedSignal<EditorModel>(() =>
    toModel(resourceValue(this.detail)?.draft),
  );
  private readonly original = computed(() => toModel(resourceValue(this.detail)?.draft));
  protected readonly dirty = computed(() => !modelsEqual(this.model(), this.original()));
  protected readonly hasUnsavedChanges = computed(() => this.dirty() && this.canEdit());
  protected readonly approveDisabledReason = computed(() => {
    const ids: string[] = [];
    if (this.hasUnsavedChanges()) {
      ids.push('unsaved-alert');
    }
    if (this.overLimit()) {
      ids.push('over-limit-alert');
    }
    if (this.notSelected()) {
      ids.push('not-selected-alert');
    }
    return ids.length ? ids.join(' ') : null;
  });
  protected readonly scheduleDisabledReason = computed(() => {
    const ids: string[] = [];
    if (this.hasUnsavedChanges()) {
      ids.push('unsaved-alert');
    }
    if (this.notSelected()) {
      ids.push('not-selected-alert');
    }
    return ids.length ? ids.join(' ') : null;
  });

  /** Validated external URL of the published post, if present. */
  protected readonly publishedUrl = computed(() =>
    safeHttpUrl(resourceValue(this.detail)?.publishedUrl),
  );

  protected readonly formatAccountOption = formatDiscordAccountOption;

  /** Another variant of this post and platform is the one that goes out. */
  protected readonly notSelected = computed(() => {
    const d = resourceValue(this.detail);
    return !!d && !d.draft.selected && d.variants.length > 0;
  });

  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  protected readonly canReview = computed(() => this.session.hasRole('REVIEWER'));

  protected readonly sub = computed(() => {
    const d = resourceValue(this.detail);
    if (!d) {
      return '';
    }
    return `${platformName(d.draft.platform)} · ${statusOf(DRAFT_STATUS, d.draft.status).label} · Adapter ${d.draft.adapter || '–'}`;
  });

  protected readonly hashtagList = computed(() =>
    splitList(this.model().hashtags).map((t) => t.replace(/^#/, '')),
  );

  private readonly capabilities = computed(() => {
    const platform = resourceValue(this.detail)?.draft.platform;
    const platforms = resourceValue(this.platforms) ?? [];
    return platforms.find((p) => p.id === platform)?.capabilities;
  });

  /** Plain post text with normalized hashtags (without appending the link) for 1-click copy. */
  protected readonly copyPayload = computed(() =>
    renderPost(this.model().text, this.hashtagList(), ''),
  );

  protected readonly maxChars = computed(() => this.count().limit ?? 0);

  protected readonly count = computed<PostCount>(() => {
    const m = this.model();
    return countPost(resourceValue(this.detail)?.draft.platform ?? '', this.capabilities(), {
      text: m.text,
      hashtags: this.hashtagList(),
      linkUrl: m.linkUrl,
    });
  });

  protected readonly overLimit = computed(() => this.count().level === 'error');

  protected counterLabel(c: PostCount): string {
    return c.limit === null
      ? `${formatNumber(c.used)} Zeichen`
      : `${formatNumber(c.used)} / ${formatNumber(c.limit)}`;
  }

  protected readonly counterHint = computed(() => {
    const c = this.count();
    const platform = resourceValue(this.detail)?.draft.platform ?? '';
    const links = linkLengthFor(platform, this.capabilities());
    const base = links
      ? `Gezählt wird der fertige Post mit Link und Hashtags. Links zählen pauschal ${links} Zeichen.`
      : 'Gezählt wird der fertige Post mit Link und Hashtags.';
    if (c.level === 'warning' && c.remaining !== null) {
      return `Fast am Limit: noch ${formatNumber(c.remaining)} Zeichen frei. ${base}`;
    }
    return base;
  });

  protected readonly counterError = computed(() => {
    const c = this.count();
    if (c.level !== 'error' || c.remaining === null) {
      return '';
    }
    return `Dein Post ist ${formatNumber(-c.remaining)} Zeichen zu lang. Kürze ihn, bevor du ihn freigibst.`;
  });

  /** Screen reader message; changes only when the level changes, not on every key press. */
  protected readonly counterAnnouncement = computed(() => {
    switch (this.count().level) {
      case 'warning':
        return 'Der Post ist fast am Zeichenlimit.';
      case 'error':
        return 'Der Post ist zu lang. Freigeben ist erst nach dem Kürzen möglich.';
      default:
        return '';
    }
  });

  /** Findings of the server for the saved version (GET /api/drafts/{id} "validation"). */
  protected readonly validation = computed<Warning[]>(() =>
    dedupe(resourceValue(this.detail)?.validation ?? []),
  );

  /** Hints stored on the draft that the server validation does not repeat. */
  protected readonly warnings = computed<Warning[]>(() => {
    const known = new Set(this.validation().map(key));
    return dedupe(resourceValue(this.detail)?.draft.warnings ?? []).filter(
      (w) => !known.has(key(w)),
    );
  });

  protected readonly selecting = signal<string | null>(null);

  /** All variants of this post and platform, ordered by number; the open one shows the live text. */
  protected readonly variants = computed<VariantView[]>(() => {
    const d = resourceValue(this.detail);
    if (!d) {
      return [];
    }
    const all = [d.draft, ...d.variants.filter((v) => v.id !== d.draft.id)].sort(
      (a, b) => a.variantNo - b.variantNo,
    );
    return all.map((v) => {
      const current = v.id === d.draft.id;
      const content = current
        ? { text: this.model().text, hashtags: this.hashtagList(), linkUrl: this.model().linkUrl }
        : { text: v.text, hashtags: v.hashtags ?? [], linkUrl: v.linkUrl ?? '' };
      return {
        draft: v,
        current,
        rendered: renderPost(content.text, content.hashtags, content.linkUrl),
        count: countPost(v.platform, this.capabilities(), content),
      };
    });
  });

  protected readonly platformTabs = computed(() => {
    const byPlatform = new Map<string, PlatformDraft>();
    for (const d of resourceValue(this.siblings) ?? []) {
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

  /**
   * CanDeactivate (app.routes.ts): leaving with unsaved text asks first, so a
   * click on another variant, platform or page does not lose the edit.
   */
  canLeave(): boolean | Observable<boolean> {
    if (this.session.sessionExpired() || !this.dirty() || !this.canEdit()) {
      return true;
    }
    return this.dialog.confirm({
      title: 'Ungespeicherte Änderungen verwerfen?',
      body: 'Du hast den Text geändert, aber nicht gespeichert. Wenn du die Seite verlässt, gehen die Änderungen verloren.',
      confirmLabel: 'Verwerfen und verlassen',
      cancelLabel: 'Weiter bearbeiten',
      danger: true,
    });
  }

  /** Reload or closing the tab: the browser shows its own warning. */
  protected warnBeforeUnload(event: BeforeUnloadEvent): void {
    if (!this.session.sessionExpired() && this.dirty() && this.canEdit()) {
      event.preventDefault();
    }
  }

  protected update(field: Exclude<keyof EditorModel, 'discord'>, value: string): void {
    this.model.update((m) => ({ ...m, [field]: value }));
  }

  protected updateDiscord(patch: Partial<DiscordOptionsModel>): void {
    this.model.update((m) => ({
      ...m,
      discord: {
        ...m.discord,
        ...patch,
        ...(patch.forumTagIds !== undefined ? { forumTagIds: [...patch.forumTagIds] } : {}),
        ...(patch.autoReactions !== undefined ? { autoReactions: [...patch.autoReactions] } : {}),
      },
    }));
  }

  protected discard(): void {
    this.model.set(this.original());
    this.announceStatus('Änderungen verworfen.');
    this.focusEditor();
  }

  protected async copyText(): Promise<void> {
    const content = this.copyPayload();
    if (!content) {
      return;
    }
    try {
      if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(content);
      } else {
        throw new Error('Clipboard API unavailable');
      }
      if (this.destroyed) {
        return;
      }
      const message = 'Text kopiert.';
      this.toast.success(message);
      this.announceStatus(message);
    } catch {
      if (this.destroyed) {
        return;
      }
      const message = 'Text konnte nicht kopiert werden.';
      this.toast.error(message);
      this.announceError(message);
    }
  }

  /** Saving these withdraws the approval: the draft goes back to review. */
  protected withdrawsApproval(status: DraftStatus | undefined): boolean {
    return status === 'APPROVED' || status === 'SCHEDULED' || status === 'FAILED';
  }

  /** Ctrl+S or Cmd+S saves unsaved text instead of saving the page. */
  protected saveShortcut(event: KeyboardEvent): void {
    if (
      event.defaultPrevented ||
      event.repeat ||
      !(event.ctrlKey || event.metaKey) ||
      event.altKey ||
      event.shiftKey ||
      event.key.toLowerCase() !== 's'
    ) {
      return;
    }
    if (this.dirty() && this.canEdit()) {
      event.preventDefault();
      void this.save();
    }
  }

  /** True while a save, with its confirmations, is under way. */
  private saveInFlight = false;

  /**
   * Saves the text. On an approved, planned or failed draft this withdraws
   * the approval, so it asks first. confirmedWithdraw skips that question
   * when it was already answered for this save (after a version conflict).
   */
  protected async save(confirmedWithdraw = false): Promise<void> {
    if (this.saveInFlight || !this.dirty() || !this.canEdit()) {
      return;
    }
    this.saveInFlight = true;
    try {
      await this.saveFlow(confirmedWithdraw);
    } finally {
      this.saveInFlight = false;
    }
  }

  private async saveFlow(confirmedWithdraw: boolean): Promise<void> {
    const draftId = this.id();
    const draft = resourceValue(this.detail)?.draft;
    const withdraws = this.withdrawsApproval(draft?.status);
    if (withdraws && !confirmedWithdraw) {
      const ok = await firstValueFrom(
        this.dialog.confirm({
          title: 'Freigabe aufheben?',
          body: 'Freigabe aufheben und speichern? Der Text geht zurück in die Prüfung. Geplante Termine werden abgesagt.',
          confirmLabel: 'Speichern und Freigabe aufheben',
          cancelLabel: 'Abbrechen',
          danger: true,
        }),
      );
      if (!ok || this.destroyed || this.id() !== draftId) {
        return;
      }
    }
    const m = this.model();
    const accountChanged = Boolean(m.accountId && m.accountId !== (draft?.accountId ?? ''));
    const patch: DraftPatch = {
      text: m.text,
      hashtags: splitList(m.hashtags).map((t) => t.replace(/^#/, '')),
      linkUrl: m.linkUrl,
      version: draft?.version,
    };
    if (accountChanged) {
      patch.accountId = m.accountId;
    }
    if (draft?.platform === 'discord') {
      const existingOptions =
        draft.options && typeof draft.options === 'object' ? draft.options : {};
      patch.options = {
        ...existingOptions,
        discord: this.toDiscordOptionsPayload(m.discord),
      };
    }
    const focusedOnButton = document.activeElement?.tagName === 'BUTTON';
    this.errorAnnouncement.set('');
    this.saving.set(true);
    try {
      const saved = await this.api.updateDraft(draftId, patch);
      if (this.destroyed || this.id() !== draftId) {
        return;
      }
      const current = this.model();
      const editedInFlight = !modelsEqual(current, m);
      const existing = resourceValue(this.detail);
      if (existing) {
        this.detail.set({ ...existing, draft: saved });
        if (editedInFlight) {
          this.model.set(current);
        }
      }
      const message = withdraws
        ? 'Gespeichert – Freigabe aufgehoben, Entwurf ist wieder in Prüfung'
        : 'Entwurf gespeichert';
      this.toast.success(message);
      this.announceStatus(message);
      if (editedInFlight) {
        try {
          const latest = await this.api.draft(draftId);
          if (!this.destroyed && this.id() === draftId) {
            const preserved = this.model();
            this.detail.set(latest);
            this.model.set(preserved);
          }
        } catch {
          // Keep the user's in-flight edits untouched in the editor.
        }
      } else {
        this.detail.reload();
      }
      if (withdraws || accountChanged) {
        this.siblings.reload();
      }
      if (focusedOnButton) {
        this.focusEditor();
      }
    } catch (e) {
      this.saving.set(false);
      if (this.destroyed || this.id() !== draftId) {
        return;
      }
      if (isStaleError(e)) {
        await this.resolveConflict(draftId, m, withdraws);
      } else {
        const message = `Nicht gespeichert: ${actionErrorMessage(e)}`;
        this.toast.error(message);
        this.announceError(message);
      }
    } finally {
      this.saving.set(false);
    }
  }

  /**
   * The draft changed since it was loaded: load the current state but keep
   * the user's text, then let them save it over the new version. Cancel,
   * Escape and a click outside the dialog all keep the text unsaved in the
   * editor; only the toast action (or "Verwerfen") takes the current state.
   */
  private async resolveConflict(
    draftId: string,
    mine: EditorModel,
    confirmedWithdraw: boolean,
  ): Promise<void> {
    this.conflictAbort?.abort();
    const controller = new AbortController();
    this.conflictAbort = controller;
    let latest;
    try {
      latest = await this.api.draft(draftId, controller.signal);
    } catch (e) {
      if (isAbortError(e) || this.destroyed || this.id() !== draftId) {
        return;
      }
      const message = `Nicht gespeichert: ${actionErrorMessage(e)}`;
      this.toast.error(message);
      this.announceError(message);
      return;
    } finally {
      if (this.conflictAbort === controller) {
        this.conflictAbort = null;
      }
    }
    if (this.destroyed || this.id() !== draftId) {
      return;
    }
    this.detail.set(latest);
    this.siblings.reload();
    // The reload resets the editor to the current state; show the user's text again.
    this.model.set(mine);
    const keep = await firstValueFrom(
      this.dialog.confirm({
        title: 'Entwurf wurde geändert',
        body:
          'Der Entwurf wurde inzwischen geändert. Deinen Text darüber speichern? ' +
          'Wenn nicht, bleibt dein Text ungespeichert im Editor.',
        confirmLabel: 'Meinen Text speichern',
        cancelLabel: 'Nicht speichern',
      }),
    );
    if (this.destroyed || this.id() !== draftId) {
      return;
    }
    if (!keep) {
      // Keep the text: it stays dirty, so the leave guard still warns.
      this.model.set(mine);
      const message = 'Nicht gespeichert – dein Text ist noch im Editor.';
      this.announceStatus(message);
      this.toast.show(message, {
        status: 'info',
        actionLabel: 'Aktuellen Stand übernehmen',
        action: () => {
          if (!this.destroyed && this.id() === draftId) {
            this.discard();
          }
        },
      });
      return;
    }
    this.model.set(mine);
    if (!this.dirty()) {
      // The current state already has this text.
      return;
    }
    // Ask again if the draft was approved meanwhile and the first save did not confirm it.
    const status = resourceValue(this.detail)?.draft.status;
    await this.saveFlow(confirmedWithdraw && this.withdrawsApproval(status));
  }

  protected async submit(): Promise<void> {
    if (this.busyAction()) {
      return;
    }
    const draftId = this.id();
    this.errorAnnouncement.set('');
    this.busyAction.set('submit');
    try {
      await this.api.submitDraft(draftId);
      if (this.destroyed || this.id() !== draftId) {
        return;
      }
      const message = 'Entwurf zur Prüfung eingereicht';
      this.toast.success(message);
      this.announceStatus(message);
      this.detail.reload();
      this.siblings.reload();
    } catch (e) {
      if (this.destroyed || this.id() !== draftId) {
        return;
      }
      this.actionFailed(e);
    } finally {
      this.busyAction.set(null);
    }
  }

  /** Marks a variant as the one to publish (POST /api/drafts/{id}/select). */
  protected async select(variant: PlatformDraft): Promise<void> {
    if (this.selecting()) {
      return;
    }
    const draftId = this.id();
    this.errorAnnouncement.set('');
    this.selecting.set(variant.id);
    try {
      await this.api.selectDraft(variant.id);
      if (this.destroyed || this.id() !== draftId) {
        return;
      }
      const message = `Variante ${variant.variantNo} gewählt`;
      this.toast.success(message);
      this.announceStatus(message);
      this.detail.reload();
      this.siblings.reload();
    } catch (e) {
      if (this.destroyed || this.id() !== draftId) {
        return;
      }
      const message = `Variante nicht gewählt: ${actionErrorMessage(e)}`;
      this.toast.error(message);
      this.announceError(message);
      if (isStaleError(e)) {
        this.detail.reload();
        this.siblings.reload();
      }
    } finally {
      this.selecting.set(null);
    }
  }

  protected approve(): void {
    if (this.busyAction()) {
      return;
    }
    const draftId = this.id();
    // The version on screen: the server refuses the approval if it changed meanwhile.
    const version = resourceValue(this.detail)?.draft.version;
    this.textDialog({
      title: 'Entwurf freigeben?',
      body: 'Nach der Freigabe kann der Post eingeplant werden. Spätere Änderungen setzen ihn zurück in die Prüfung.',
      label: 'Kommentar (optional)',
      confirmLabel: 'Freigeben',
      multiline: true,
    }).subscribe(async (comment) => {
      if (comment === undefined || this.busyAction() || this.destroyed || this.id() !== draftId) {
        return;
      }
      this.errorAnnouncement.set('');
      this.busyAction.set('approve');
      try {
        await this.api.approveDraft(draftId, comment || undefined, version);
        if (this.destroyed || this.id() !== draftId) {
          return;
        }
        const message = 'Entwurf freigegeben';
        this.toast.success(message);
        this.announceStatus(message);
        this.detail.reload();
      } catch (e) {
        if (this.destroyed || this.id() !== draftId) {
          return;
        }
        this.actionFailed(e);
      } finally {
        this.busyAction.set(null);
      }
    });
  }

  protected reject(): void {
    if (this.busyAction()) {
      return;
    }
    const draftId = this.id();
    // The version on screen: the server refuses the rejection if it changed meanwhile.
    const version = resourceValue(this.detail)?.draft.version;
    this.textDialog({
      title: 'Entwurf ablehnen?',
      label: 'Begründung',
      hint: 'Die Redaktion sieht die Begründung im Verlauf.',
      confirmLabel: 'Ablehnen',
      requiredMessage: 'Schreib kurz, was geändert werden soll.',
      multiline: true,
      danger: true,
    }).subscribe(async (comment) => {
      if (!comment || this.busyAction() || this.destroyed || this.id() !== draftId) {
        return;
      }
      this.errorAnnouncement.set('');
      this.busyAction.set('reject');
      try {
        await this.api.rejectDraft(draftId, comment, version);
        if (this.destroyed || this.id() !== draftId) {
          return;
        }
        const message = 'Entwurf abgelehnt';
        this.toast.success(message);
        this.announceStatus(message);
        this.detail.reload();
      } catch (e) {
        if (this.destroyed || this.id() !== draftId) {
          return;
        }
        this.actionFailed(e);
      } finally {
        this.busyAction.set(null);
      }
    });
  }

  protected regenerate(): void {
    if (this.busyAction()) {
      return;
    }
    const draftId = this.id();
    const draft = resourceValue(this.detail)?.draft;
    const status = draft?.status;
    const resets = status === 'APPROVED' || status === 'SCHEDULED' || status === 'FAILED';
    this.textDialog({
      title: resets ? 'Freigabe aufheben und neu erzeugen?' : 'Text neu erzeugen?',
      body:
        'Das LLM schreibt eine neue Fassung und ersetzt damit den aktuellen Text. Der bisherige Text wird nicht aufbewahrt.' +
        (resets
          ? ' Die Freigabe wird sofort aufgehoben und geplante Termine werden abgesagt, auch wenn die neue Fassung nicht gelingt. Die neue Fassung geht zurück in die Prüfung.'
          : ''),
      label: 'Hinweis an das LLM (optional)',
      confirmLabel: resets ? 'Freigabe aufheben und neu erzeugen' : 'Neu erzeugen',
      multiline: true,
      danger: resets,
    }).subscribe(async (hint) => {
      if (hint === undefined || this.busyAction() || this.destroyed || this.id() !== draftId) {
        return;
      }
      this.errorAnnouncement.set('');
      this.busyAction.set('regenerate');
      try {
        await this.api.regenerateDraft(
          draftId,
          hint || undefined,
          resets ? { resetApproval: true, version: draft?.version } : undefined,
        );
        if (this.destroyed || this.id() !== draftId) {
          return;
        }
        const message = 'Neue Fassung wird erzeugt. Lade die Seite in einigen Sekunden neu.';
        this.toast.success(message);
        this.announceStatus(message);
        if (resets) {
          this.detail.reload();
        }
      } catch (e) {
        if (this.destroyed || this.id() !== draftId) {
          return;
        }
        this.actionFailed(e);
      } finally {
        this.busyAction.set(null);
      }
    });
  }

  protected schedule(): void {
    const draft = resourceValue(this.detail)?.draft;
    if (!draft) {
      return;
    }
    const draftId = this.id();
    this.dialog
      .open<ScheduleEntry[], ScheduleDialogData, ScheduleDialog>(ScheduleDialog, {
        data: { draft },
      })
      .closed.subscribe((entries) => {
        if (!entries || this.destroyed || this.id() !== draftId) {
          return;
        }
        // A recurring plan may have no entry within the horizon yet; it is planned anyway.
        const message = entries.length
          ? `Eingeplant für ${formatDateTime(entries[0].plannedAt)}`
          : 'Serie eingeplant. Die Termine werden rechtzeitig angelegt.';
        this.toast.success(message);
        this.announceStatus(message);
        this.detail.reload();
      });
  }

  protected unschedule(): void {
    if (this.busyAction()) {
      return;
    }
    const draftId = this.id();
    const version = resourceValue(this.detail)?.draft.version;
    this.dialog
      .confirm({
        title: 'Planung aufheben?',
        body: 'Alle geplanten Termine dieses Entwurfs werden abgesagt. Der Entwurf geht zurück in den Status Entwurf.',
        confirmLabel: 'Planung aufheben',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.busyAction() || this.destroyed || this.id() !== draftId) {
          return;
        }
        this.errorAnnouncement.set('');
        this.busyAction.set('unschedule');
        try {
          await this.api.unscheduleDraft(draftId, version);
          if (this.destroyed || this.id() !== draftId) {
            return;
          }
          const message = 'Planung aufgehoben';
          this.toast.success(message);
          this.announceStatus(message);
          this.detail.reload();
        } catch (e) {
          if (this.destroyed || this.id() !== draftId) {
            return;
          }
          this.actionFailed(e);
        } finally {
          this.busyAction.set(null);
        }
      });
  }

  /** Shows why an action failed and reloads the draft when the screen is outdated. */
  private actionFailed(e: unknown): void {
    const message = actionErrorMessage(e);
    this.toast.error(message);
    this.announceError(message);
    if (isStaleError(e)) {
      this.detail.reload();
      this.siblings.reload();
    }
  }

  protected onAICommentApplied(): void {
    this.mediaRefreshToken.update((n) => n + 1);
    this.reloadAfterMediaChange();
  }

  /** Reloads draft detail and draft media after media changes, guarding against stale responses. */
  protected reloadAfterMediaChange(): void {
    this.draftMediaRes.reload();
    const draftId = this.id();
    this.mediaRefreshAbort?.abort();
    const controller = new AbortController();
    this.mediaRefreshAbort = controller;
    const seq = ++this.mediaRefreshSeq;
    this.api
      .draft(draftId, controller.signal)
      .then((latest) => {
        if (seq !== this.mediaRefreshSeq || this.destroyed || this.id() !== draftId) {
          return;
        }
        const wasDirty = this.dirty();
        const currentUnsaved = this.model();
        this.detail.set(latest);
        if (wasDirty) {
          this.model.set(currentUnsaved);
        }
      })
      .catch(() => {
        // Ignore abort and transient refresh failures; the draft stays editable.
      })
      .finally(() => {
        if (this.mediaRefreshAbort === controller) {
          this.mediaRefreshAbort = null;
        }
      });
  }

  private announceStatus(message: string): void {
    this.errorAnnouncement.set('');
    if (this.statusAnnouncement() === message) {
      this.statusAnnouncement.set('');
      queueMicrotask(() => {
        if (!this.destroyed) {
          this.statusAnnouncement.set(message);
        }
      });
      return;
    }
    this.statusAnnouncement.set(message);
  }

  private announceError(message: string): void {
    this.statusAnnouncement.set('');
    if (this.errorAnnouncement() === message) {
      this.errorAnnouncement.set('');
      queueMicrotask(() => {
        if (!this.destroyed) {
          this.errorAnnouncement.set(message);
        }
      });
      return;
    }
    this.errorAnnouncement.set(message);
  }

  private focusEditor(): void {
    if (!this.destroyed && this.canEdit()) {
      this.draftTextRef()?.nativeElement.focus();
    }
  }

  private toDiscordOptionsPayload(d: DiscordOptionsModel): DiscordPostOptions {
    const st = this.discordSettings();
    return {
      useEmbed: d.useEmbed ?? st.useEmbed ?? true,
      ctaLabel: d.ctaLabel ?? st.ctaLabel ?? '',
      threadTitle: d.threadTitle,
      forumTagIds: [...(d.forumTagIds ?? st.forumTagIds ?? [])],
      autoReactions: [...d.autoReactions],
      voucherSlug: d.voucherSlug,
      showHelpButton: d.showHelpButton,
      showFeedbackButton: d.showFeedbackButton,
    };
  }

  private textDialog(data: TextDialogData) {
    return this.dialog.open<string, TextDialogData, TextDialog>(TextDialog, { data }).closed;
  }
}

function readDiscordOptions(draft: PlatformDraft | undefined): DiscordOptionsModel {
  const rawOptions = draft?.options;
  const rawDiscord =
    rawOptions && typeof rawOptions === 'object' && 'discord' in rawOptions
      ? (rawOptions as { discord?: unknown }).discord
      : undefined;
  const discord =
    rawDiscord && typeof rawDiscord === 'object' ? (rawDiscord as DiscordPostOptions) : undefined;
  return {
    useEmbed: typeof discord?.useEmbed === 'boolean' ? discord.useEmbed : undefined,
    ctaLabel: typeof discord?.ctaLabel === 'string' ? discord.ctaLabel : undefined,
    threadTitle: typeof discord?.threadTitle === 'string' ? discord.threadTitle : '',
    forumTagIds: Array.isArray(discord?.forumTagIds) ? [...discord.forumTagIds] : undefined,
    autoReactions: Array.isArray(discord?.autoReactions) ? [...discord.autoReactions] : [],
    voucherSlug: typeof discord?.voucherSlug === 'string' ? discord.voucherSlug : '',
    showHelpButton: discord?.showHelpButton === true,
    showFeedbackButton: discord?.showFeedbackButton === true,
  };
}

function stringArraysEqual(
  a: readonly string[] | undefined,
  b: readonly string[] | undefined,
): boolean {
  if (a === b) {
    return true;
  }
  if (!a || !b || a.length !== b.length) {
    return false;
  }
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) {
      return false;
    }
  }
  return true;
}

function modelsEqual(a: EditorModel, b: EditorModel): boolean {
  return (
    a.text === b.text &&
    a.hashtags === b.hashtags &&
    a.linkUrl === b.linkUrl &&
    a.accountId === b.accountId &&
    a.discord.useEmbed === b.discord.useEmbed &&
    a.discord.ctaLabel === b.discord.ctaLabel &&
    a.discord.threadTitle === b.discord.threadTitle &&
    stringArraysEqual(a.discord.forumTagIds, b.discord.forumTagIds) &&
    stringArraysEqual(a.discord.autoReactions, b.discord.autoReactions) &&
    a.discord.voucherSlug === b.discord.voucherSlug &&
    a.discord.showHelpButton === b.discord.showHelpButton &&
    a.discord.showFeedbackButton === b.discord.showFeedbackButton
  );
}

function toModel(draft: PlatformDraft | undefined): EditorModel {
  return {
    text: draft?.text ?? '',
    hashtags: (draft?.hashtags ?? []).join(', '),
    linkUrl: draft?.linkUrl ?? '',
    accountId: draft?.accountId ?? '',
    discord: readDiscordOptions(draft),
  };
}

function safeHttpUrl(value: string | undefined): string | null {
  if (!value) {
    return null;
  }
  const trimmed = value.trim();
  if (!trimmed) {
    return null;
  }
  try {
    const parsed = new URL(trimmed);
    return (parsed.protocol === 'https:' || parsed.protocol === 'http:') &&
      parsed.hostname.length > 0
      ? parsed.href
      : null;
  } catch {
    return null;
  }
}

export function formatDiscordAccountOption(account: PlatformAccount): string {
  const meta = discordAccountMeta(account.settings);
  const st = (account.settings ?? {}) as DiscordAccountSettings;
  const isBot = meta.isBot || Boolean(st.guildId?.trim());
  if (!isBot) {
    return `${account.displayName} (Webhook · Legacy)`;
  }
  const rawChannel = st.channelName?.trim() || st.channelId?.trim() || '';
  const channel = rawChannel ? `#${rawChannel.replace(/^#/, '')}` : '';
  return `${account.displayName} (${channel ? `Bot · ${channel}` : 'Bot'})`;
}

function isAbortError(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
}

function key(w: Warning): string {
  return `${w.code}\u0000${w.message}`;
}

function dedupe(list: readonly Warning[]): Warning[] {
  const seen = new Set<string>();
  return list.filter((w) => {
    const k = key(w);
    if (seen.has(k)) {
      return false;
    }
    seen.add(k);
    return true;
  });
}
