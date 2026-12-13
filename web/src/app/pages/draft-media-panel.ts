import {
  Component,
  computed,
  inject,
  input,
  linkedSignal,
  output,
  resource,
  signal,
} from '@angular/core';
import { firstValueFrom } from 'rxjs';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZEmptyState,
  ZField,
  ZInput,
  ZPanel,
  ZSelect,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import {
  ASPECT_RATIOS,
  ASPECT_RATIO_LABEL,
  MEDIA_CAPABILITY_LABEL,
  formatBytes,
  formatDateTime,
  safeMediaUrl,
  withdrawsDraftApproval,
} from '../core/format';
import {
  AspectRatio,
  MCPServerView,
  MediaAttachment,
  MediaCapability,
  PlatformDraft,
} from '../core/models';
import { actionErrorMessage, isStaleError } from '../shared/action-error';

function defaultAspectRatio(platform: string): AspectRatio {
  switch (platform) {
    case 'tiktok':
      return '9:16';
    case 'instagram':
      return '4:5';
    case 'meta':
      return '1:1';
    case 'youtube':
    case 'linkedin':
      return '16:9';
    default:
      return '1:1';
  }
}

function ratioModifier(ratio: string | undefined): string {
  switch (ratio) {
    case '9:16':
      return 'app-media-frame--9-16';
    case '4:5':
      return 'app-media-frame--4-5';
    case '16:9':
      return 'app-media-frame--16-9';
    default:
      return 'app-media-frame--1-1';
  }
}

function inferCapabilityFromFile(file: File): MediaCapability {
  if (file.type.startsWith('video/')) {
    return 'video';
  }
  if (file.type.startsWith('audio/')) {
    return 'audio';
  }
  const name = file.name.toLowerCase();
  if (/\.(mp4|mov|webm|m4v)$/.test(name)) {
    return 'video';
  }
  if (/\.(mp3|wav|ogg|m4a|aac|flac)$/.test(name)) {
    return 'audio';
  }
  return 'image';
}

/**
 * Displays generated media assets (image, video, audio) and non-fatal errors
 * for a draft, and lets editors adjust prompts/aspect ratio, regenerate via
 * MCP providers, upload/replace files, or delete assets.
 */
@Component({
  selector: 'app-draft-media-panel',
  imports: [
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyState,
    ZField,
    ZInput,
    ZPanel,
    ZSelect,
  ],
  template: `
    <z-panel title="Medien & Multi-Modal" headingLevel="2">
      <div class="app-content">
        @if (errors().length) {
          <z-alert status="warning" title="Hinweise zur Medien-Generierung" icon="warning">
            <ul class="app-list">
              @for (err of errors(); track $index) {
                <li>
                  <strong>{{ capabilityLabel[err.kind] || err.kind }}</strong>
                  @if (err.providerId) {
                    <span class="z-mono">({{ err.providerId }})</span>
                  }
                  : {{ err.message }}
                  @if (err.at) {
                    <span class="z-subtle"> · {{ formatDate(err.at) }}</span>
                  }
                </li>
              }
            </ul>
          </z-alert>
        }

        @if (disabled() && canEdit()) {
          <z-alert status="info" title="Textänderungen noch nicht gespeichert" icon="info">
            Speichere oder verwirf deine Textänderungen, bevor du Medien bearbeitest oder neu
            generierst.
          </z-alert>
        }

        @if (assets().length === 0) {
          <z-empty-state title="Noch keine Medien vorhanden">
            Generiere Bilder, Videos oder Voiceover über die Prompts unten oder lade eine eigene
            Datei hoch.
          </z-empty-state>
        } @else {
          <div class="app-media-grid">
            @for (asset of assets(); track asset.id) {
              <article class="app-media-card" [attr.data-testid]="'media-asset-' + asset.id">
                <div class="app-media-card__header">
                  <div class="z-cluster">
                    <z-badge status="info">{{ capabilityLabel[asset.kind] || asset.kind }}</z-badge>
                    @if (asset.status === 'failed') {
                      <z-badge status="danger" dot>Fehlgeschlagen</z-badge>
                    }
                    @if (asset.providerId) {
                      <z-badge>{{ asset.providerId }}</z-badge>
                    }
                    @if (asset.aspectRatio && asset.kind !== 'audio') {
                      <z-badge>{{ asset.aspectRatio }}</z-badge>
                    }
                  </div>
                  @if (asset.sizeBytes !== undefined) {
                    <span class="z-mono z-subtle">{{ formatSize(asset.sizeBytes) }}</span>
                  }
                </div>

                @if (asset.kind === 'image') {
                  <div [class]="frameClass(asset)">
                    <img
                      class="app-media-visual"
                      [src]="assetUrl(asset)"
                      [alt]="asset.altText || 'Generiertes Bild'"
                    />
                  </div>
                } @else if (asset.kind === 'video') {
                  <div [class]="frameClass(asset)">
                    <video
                      class="app-media-visual"
                      controls
                      playsinline
                      [src]="assetUrl(asset)"
                      [attr.aria-label]="asset.altText || 'Generiertes Video'"
                    ></video>
                  </div>
                } @else {
                  <audio
                    class="app-media-audio"
                    controls
                    [src]="assetUrl(asset)"
                    [attr.aria-label]="asset.altText || 'Generiertes Voiceover'"
                  ></audio>
                }

                @if (asset.error) {
                  <z-alert status="warning" title="Asset-Fehler" icon="warning">
                    {{ asset.error }}
                  </z-alert>
                }

                @if (asset.altText) {
                  <p class="app-text z-muted">{{ asset.altText }}</p>
                }

                @if (canEdit()) {
                  <div class="z-cluster">
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="regenerating() === asset.id"
                      [disabled]="disabled() || busy()"
                      (click)="regenerate(asset.kind, asset.id)"
                    >
                      Neu generieren<span class="z-visually-hidden"> {{ asset.id }}</span>
                    </button>
                    <input
                      #replaceInput
                      type="file"
                      class="z-visually-hidden"
                      [attr.accept]="acceptFor(asset.kind)"
                      [attr.aria-label]="'Datei zum Austauschen für ' + asset.id"
                      (change)="onReplaceSelected($event, asset)"
                    />
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="uploading() === asset.id"
                      [disabled]="disabled() || busy()"
                      (click)="replaceInput.click()"
                    >
                      Austauschen<span class="z-visually-hidden"> {{ asset.id }}</span>
                    </button>
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      [loading]="deleting() === asset.id"
                      [disabled]="disabled() || busy()"
                      (click)="deleteAsset(asset)"
                    >
                      Entfernen<span class="z-visually-hidden"> {{ asset.id }}</span>
                    </button>
                  </div>
                }
              </article>
            }
          </div>
        }

        <div class="app-form">
          <div class="app-row app-row--top">
            <z-field label="Seitenverhältnis" for="media-aspect-ratio">
              <z-select>
                <select
                  id="media-aspect-ratio"
                  [disabled]="!canEdit() || disabled() || busy()"
                  [value]="aspectRatio()"
                  (change)="aspectRatio.set($any($event.target).value)"
                >
                  @for (ratio of aspectRatios; track ratio) {
                    <option [value]="ratio">{{ aspectRatioLabel[ratio] }}</option>
                  }
                </select>
              </z-select>
            </z-field>
          </div>

          <z-field label="Bild-Prompt" for="media-image-prompt">
            <textarea
              zInput
              id="media-image-prompt"
              rows="2"
              [readOnly]="!canEdit()"
              [value]="imagePrompt()"
              (input)="imagePrompt.set($any($event.target).value)"
            ></textarea>
          </z-field>

          <z-field label="Video-Prompt" for="media-video-prompt">
            <textarea
              zInput
              id="media-video-prompt"
              rows="2"
              [readOnly]="!canEdit()"
              [value]="videoPrompt()"
              (input)="videoPrompt.set($any($event.target).value)"
            ></textarea>
          </z-field>

          <z-field label="Voiceover-Skript" for="media-voiceover-script">
            <textarea
              zInput
              id="media-voiceover-script"
              rows="3"
              [readOnly]="!canEdit()"
              [value]="voiceoverScript()"
              (input)="voiceoverScript.set($any($event.target).value)"
            ></textarea>
          </z-field>

          @if (canEdit()) {
            <div class="z-cluster">
              <button
                zBtn="primary"
                size="sm"
                type="button"
                [loading]="savingPrompts()"
                [disabled]="!promptsDirty() || disabled() || busy()"
                (click)="savePrompts()"
              >
                Medien-Prompts speichern
              </button>
              <button
                zBtn="ghost"
                size="sm"
                type="button"
                [disabled]="!promptsDirty() || busy()"
                (click)="discardPrompts()"
              >
                Prompts verwerfen
              </button>
            </div>

            <div class="app-media-actions">
              @for (act of regenActions; track act.kind) {
                <div class="app-media-gen-row">
                  @if (providersFor(act.kind).length > 0) {
                    <z-field [label]="act.providerLabel" [for]="'media-provider-' + act.kind">
                      <z-select size="sm">
                        <select
                          [id]="'media-provider-' + act.kind"
                          [disabled]="disabled() || busy()"
                          [value]="selectedProviders()[act.kind] ?? ''"
                          (change)="setProvider(act.kind, $any($event.target).value)"
                        >
                          <option value="">Automatisch (Fallback)</option>
                          @for (srv of providersFor(act.kind); track srv.id) {
                            <option [value]="srv.id">{{ srv.name }}</option>
                          }
                        </select>
                      </z-select>
                    </z-field>
                  }
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [loading]="regenerating() === act.kind"
                    [disabled]="disabled() || busy()"
                    (click)="regenerate(act.kind)"
                  >
                    {{ act.buttonLabel }}
                  </button>
                </div>
              }

              <div class="app-media-gen-row">
                <input
                  #newUploadInput
                  type="file"
                  accept="image/*,video/*,audio/*"
                  class="z-visually-hidden"
                  aria-label="Mediendatei hochladen"
                  (change)="onNewFileSelected($event)"
                />
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="uploading() === 'new'"
                  [disabled]="disabled() || busy()"
                  (click)="newUploadInput.click()"
                >
                  Datei hochladen
                </button>
              </div>
            </div>
          }
        </div>
      </div>
    </z-panel>
  `,
})
export class DraftMediaPanel {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);

  readonly draft = input.required<PlatformDraft>();
  readonly canEdit = input<boolean>(false);
  readonly disabled = input<boolean>(false);
  readonly draftUpdated = output<PlatformDraft>();

  protected readonly capabilityLabel = MEDIA_CAPABILITY_LABEL;
  protected readonly aspectRatios = ASPECT_RATIOS;
  protected readonly aspectRatioLabel = ASPECT_RATIO_LABEL;
  protected readonly formatSize = formatBytes;
  protected readonly formatDate = formatDateTime;
  protected readonly regenActions: readonly {
    kind: MediaCapability;
    providerLabel: string;
    buttonLabel: string;
  }[] = [
    { kind: 'image', providerLabel: 'Bild-Provider', buttonLabel: 'Bild neu generieren' },
    { kind: 'video', providerLabel: 'Video-Provider', buttonLabel: 'Video neu generieren' },
    { kind: 'audio', providerLabel: 'Audio-Provider', buttonLabel: 'Voiceover neu generieren' },
  ];

  private readonly mcpServers = resource({
    params: () => this.canEdit(),
    loader: async ({ params, abortSignal }): Promise<MCPServerView[]> => {
      if (!params) {
        return [];
      }
      try {
        return await this.api.mcpServers(abortSignal);
      } catch {
        return [];
      }
    },
  });

  protected readonly assets = computed(() => this.draft().media?.assets ?? []);
  protected readonly errors = computed(() => this.draft().media?.errors ?? []);

  protected readonly aspectRatio = linkedSignal<string>(() => this.initialAspectRatio());
  protected readonly imagePrompt = linkedSignal<string>(
    () => this.draft().media?.prompts?.imagePrompt ?? '',
  );
  protected readonly videoPrompt = linkedSignal<string>(
    () => this.draft().media?.prompts?.videoPrompt ?? '',
  );
  protected readonly voiceoverScript = linkedSignal<string>(
    () => this.draft().media?.prompts?.voiceoverScript ?? '',
  );

  protected readonly selectedProviders = signal<Partial<Record<MediaCapability, string>>>({});
  protected readonly savingPrompts = signal(false);
  protected readonly regenerating = signal<string | null>(null);
  protected readonly uploading = signal<string | null>(null);
  protected readonly deleting = signal<string | null>(null);

  protected readonly busy = computed(
    () =>
      this.savingPrompts() ||
      this.regenerating() !== null ||
      this.uploading() !== null ||
      this.deleting() !== null,
  );

  protected readonly promptsDirty = computed(() => {
    const prompts = this.draft().media?.prompts;
    return (
      this.aspectRatio() !== this.initialAspectRatio() ||
      this.imagePrompt() !== (prompts?.imagePrompt ?? '') ||
      this.videoPrompt() !== (prompts?.videoPrompt ?? '') ||
      this.voiceoverScript() !== (prompts?.voiceoverScript ?? '')
    );
  });

  private initialAspectRatio(): string {
    const d = this.draft();
    return d.media?.aspectRatio || d.media?.prompts?.aspectRatio || defaultAspectRatio(d.platform);
  }

  protected providersFor(kind: MediaCapability): MCPServerView[] {
    const list = this.mcpServers.hasValue() ? this.mcpServers.value() : [];
    return list.filter((s) => s.enabled && s.capabilities.includes(kind));
  }

  protected setProvider(kind: MediaCapability, providerId: string): void {
    this.selectedProviders.update((prev) => ({ ...prev, [kind]: providerId }));
  }

  protected assetUrl(asset: MediaAttachment): string {
    return safeMediaUrl(asset.url, this.api.mediaAssetUrl(asset.id));
  }

  protected frameClass(asset: MediaAttachment): string {
    const ratio = asset.aspectRatio || this.aspectRatio();
    return `app-media-frame ${ratioModifier(ratio)}`;
  }

  protected acceptFor(kind: MediaCapability): string {
    return `${kind}/*`;
  }

  protected discardPrompts(): void {
    const prompts = this.draft().media?.prompts;
    this.aspectRatio.set(this.initialAspectRatio());
    this.imagePrompt.set(prompts?.imagePrompt ?? '');
    this.videoPrompt.set(prompts?.videoPrompt ?? '');
    this.voiceoverScript.set(prompts?.voiceoverScript ?? '');
  }

  protected async savePrompts(): Promise<void> {
    if (this.disabled() || this.busy() || !this.promptsDirty()) {
      return;
    }
    const d = this.draft();
    if (!(await this.confirmApprovalWithdrawal(d, 'Medien-Prompts speichern?'))) {
      return;
    }
    this.savingPrompts.set(true);
    try {
      const ratio = this.aspectRatio();
      const updated = await this.api.updateDraft(d.id, {
        version: d.version,
        media: {
          ...d.media,
          aspectRatio: ratio,
          prompts: {
            imagePrompt: this.imagePrompt(),
            videoPrompt: this.videoPrompt(),
            voiceoverScript: this.voiceoverScript(),
            aspectRatio: ratio,
          },
        },
      });
      this.toast.success('Medien-Prompts gespeichert');
      this.draftUpdated.emit(updated);
    } catch (e) {
      this.handleMutationError('Medien-Prompts nicht gespeichert', e);
    } finally {
      this.savingPrompts.set(false);
    }
  }

  protected async regenerate(kind: MediaCapability, replaceAssetId?: string): Promise<void> {
    if (this.disabled() || this.busy()) {
      return;
    }
    const d = this.draft();
    const label = this.capabilityLabel[kind];
    if (!(await this.confirmApprovalWithdrawal(d, `${label} neu generieren?`))) {
      return;
    }
    this.regenerating.set(replaceAssetId ?? kind);
    try {
      const prompt = this.promptFor(kind).trim();
      const providerId = this.selectedProviders()[kind];
      const updated = await this.api.regenerateDraftMedia(d.id, {
        kind,
        prompt: prompt || undefined,
        aspectRatio: kind === 'audio' ? undefined : this.aspectRatio() || undefined,
        providerId: providerId || undefined,
        replaceAssetId,
        version: d.version,
      });
      this.toast.success(`${label} wurde neu generiert`);
      this.draftUpdated.emit(updated);
    } catch (e) {
      this.handleMutationError(`${label} nicht generiert`, e);
    } finally {
      this.regenerating.set(null);
    }
  }

  protected onNewFileSelected(event: Event): void {
    const inputEl = event.target as HTMLInputElement;
    const file = inputEl.files?.[0];
    inputEl.value = '';
    if (!file) {
      return;
    }
    const kind = inferCapabilityFromFile(file);
    void this.uploadFile(file, kind);
  }

  protected onReplaceSelected(event: Event, asset: MediaAttachment): void {
    const inputEl = event.target as HTMLInputElement;
    const file = inputEl.files?.[0];
    inputEl.value = '';
    if (!file) {
      return;
    }
    void this.uploadFile(file, asset.kind, asset);
  }

  private async uploadFile(
    file: File,
    kind: MediaCapability,
    replace?: MediaAttachment,
  ): Promise<void> {
    if (this.disabled() || this.busy()) {
      return;
    }
    const d = this.draft();
    const action = replace ? 'Medium austauschen?' : 'Medium hochladen?';
    if (!(await this.confirmApprovalWithdrawal(d, action))) {
      return;
    }
    this.uploading.set(replace?.id ?? 'new');
    try {
      const updated = await this.api.uploadDraftMedia(d.id, file, {
        kind,
        aspectRatio:
          kind === 'audio' ? undefined : replace?.aspectRatio || this.aspectRatio() || undefined,
        replaceAssetId: replace?.id,
        version: d.version,
      });
      this.toast.success(replace ? 'Medium ausgetauscht' : 'Medium hochgeladen');
      this.draftUpdated.emit(updated);
    } catch (e) {
      this.handleMutationError('Upload fehlgeschlagen', e);
    } finally {
      this.uploading.set(null);
    }
  }

  protected async deleteAsset(asset: MediaAttachment): Promise<void> {
    if (this.disabled() || this.busy()) {
      return;
    }
    const d = this.draft();
    if (!(await this.confirmApprovalWithdrawal(d, 'Medium entfernen?'))) {
      return;
    }
    this.deleting.set(asset.id);
    try {
      const updated = await this.api.deleteDraftMedia(d.id, asset.id, d.version);
      this.toast.success('Medium entfernt');
      this.draftUpdated.emit(updated);
    } catch (e) {
      this.handleMutationError('Medium nicht entfernt', e);
    } finally {
      this.deleting.set(null);
    }
  }

  private promptFor(kind: MediaCapability): string {
    switch (kind) {
      case 'image':
        return this.imagePrompt();
      case 'video':
        return this.videoPrompt();
      case 'audio':
        return this.voiceoverScript();
    }
  }

  private async confirmApprovalWithdrawal(draft: PlatformDraft, actionTitle: string): Promise<boolean> {
    if (!withdrawsDraftApproval(draft.status)) {
      return true;
    }
    return firstValueFrom(
      this.dialog.confirm({
        title: 'Freigabe aufheben?',
        body:
          `${actionTitle} Dadurch wird die Freigabe aufgehoben. ` +
          'Der Entwurf geht zurück in die Prüfung und geplante Termine werden abgesagt.',
        confirmLabel: 'Fortfahren und Freigabe aufheben',
        cancelLabel: 'Abbrechen',
        danger: true,
      }),
    );
  }

  private handleMutationError(prefix: string, err: unknown): void {
    this.toast.error(`${prefix}: ${actionErrorMessage(err)}`);
    if (isStaleError(err)) {
      this.draftUpdated.emit(this.draft());
    }
  }
}
