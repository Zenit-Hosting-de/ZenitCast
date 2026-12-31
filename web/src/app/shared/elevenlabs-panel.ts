import { Component, computed, effect, inject, input, output, signal } from '@angular/core';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZField,
  ZInput,
  ZPanel,
  ZSelect,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { formatDateTime, formatNumber } from '../core/format';
import { MediaProviderAccountInfo, MediaVoice } from '../core/models';
import { actionErrorMessage } from './action-error';

const DEFAULT_ELEVENLABS_MODELS = [
  'eleven_v3',
  'eleven_multilingual_v2',
  'eleven_flash_v2_5',
  'eleven_turbo_v2_5',
  'eleven_v4',
  'eleven_v4_turbo',
];

function safeHttpUrl(raw: string | undefined): string | null {
  const value = raw?.trim();
  if (!value) {
    return null;
  }
  try {
    const parsed = new URL(value);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : null;
  } catch {
    return null;
  }
}

@Component({
  selector: 'app-elevenlabs-panel',
  standalone: true,
  imports: [ZAlert, ZBadge, ZButton, ZField, ZInput, ZPanel, ZSelect],
  styles: [
    `
      :host {
        display: block;
      }

      .el-header {
        display: flex;
        flex-wrap: wrap;
        justify-content: space-between;
        align-items: center;
        gap: var(--space-3);
      }

      .el-connect-box,
      .el-account-box {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: var(--space-3);
        padding: var(--space-3);
        border: 1px solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface-raised);
        box-sizing: border-box;
        min-inline-size: 0;
        max-inline-size: 100%;
        overflow-wrap: anywhere;
      }

      .el-connect-steps {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .el-connect-link {
        white-space: normal;
        max-inline-size: 100%;
      }

      .el-quota {
        display: grid;
        gap: var(--space-1);
      }

      .el-quota__meta {
        display: flex;
        flex-wrap: wrap;
        justify-content: space-between;
        align-items: center;
        gap: var(--space-2);
      }

      .el-quota__track {
        inline-size: 100%;
        block-size: var(--space-2);
        background: var(--surface-hover);
        border-radius: var(--radius-full);
        overflow: hidden;
      }

      .el-quota__bar {
        block-size: 100%;
        background: var(--info);
        border-radius: var(--radius-full);
      }

      .el-quota__bar--low {
        background: var(--warning);
      }

      .el-preview {
        display: grid;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .el-audio {
        inline-size: 100%;
        max-inline-size: 100%;
      }
    `,
  ],
  template: `
    <section class="app-content" aria-labelledby="elevenlabs-tts-heading">
      <div class="el-header">
        <h2 id="elevenlabs-tts-heading" class="app-subheading">
          ElevenLabs (Premium-Audio &amp; Stimmen)
        </h2>
        <div class="z-cluster">
          <z-badge [status]="statusBadge().status" [dot]="true">{{ statusBadge().label }}</z-badge>
          @if (configured()) {
            <button
              zBtn="ghost"
              size="sm"
              type="button"
              [loading]="loadingVoices()"
              [disabled]="loadingVoices() || busy()"
              (click)="loadVoices()"
            >
              Stimmen laden
            </button>
          }
        </div>
      </div>

      <z-panel
        title="ElevenLabs Sprachausgabe (TTS &amp; SFX)"
        subtitle="Optionaler Cloud-Audio-Anbieter mit Priorität vor OpenAI und lokalem Piper-Fallback."
      >
        <div class="app-form">
          @if (errorMsg()) {
            <z-alert role="alert" status="danger" icon="error" title="ElevenLabs-Fehler">
              {{ errorMsg() }}
            </z-alert>
          }

          @if (configured()) {
            <div class="el-account-box" role="region" aria-label="ElevenLabs-Kontostatus">
              <div class="el-quota__meta">
                <div class="z-cluster">
                  <z-badge status="success" [dot]="true">Konto verbunden</z-badge>
                  @if (accountInfo(); as acc) {
                    @if (acc.scopedKey) {
                      <z-badge status="info">Eingeschränkter API-Schlüssel</z-badge>
                    } @else if (acc.tier) {
                      <z-badge status="info">Tarif: {{ acc.tier }}</z-badge>
                    }
                  }
                </div>
                @if (accountInfo()?.nextResetAt; as resetAt) {
                  <span class="z-subtle">Reset: {{ formatReset(resetAt) }}</span>
                }
              </div>

              @if (loadingAccount()) {
                <p class="app-text z-subtle">Kontostatus wird geladen …</p>
              } @else if (accountInfo(); as acc) {
                @if (acc.characterLimit && acc.characterLimit > 0) {
                  <div class="el-quota">
                    <div class="el-quota__meta">
                      <span class="app-text">
                        <strong>{{ fmtNum(acc.remainingChars ?? 0) }}</strong> von
                        {{ fmtNum(acc.characterLimit) }} Zeichen frei
                      </span>
                      <span class="z-subtle">{{ quotaRemainingPct() }} % verfügbar</span>
                    </div>
                    <div
                      class="el-quota__track"
                      role="progressbar"
                      aria-label="Verbleibendes ElevenLabs-Zeichenkontingent"
                      [attr.aria-valuenow]="quotaRemainingPct()"
                      aria-valuemin="0"
                      aria-valuemax="100"
                    >
                      <div
                        class="el-quota__bar"
                        [class.el-quota__bar--low]="quotaRemainingPct() < 15"
                        [style.inline-size.%]="quotaRemainingPct()"
                      ></div>
                    </div>
                  </div>
                } @else if (acc.scopedKey) {
                  <p class="app-text z-subtle">
                    Verbunden über eingeschränkten API-Schlüssel (ohne Leserecht für
                    Kontingentdetails). Stimmen und TTS sind einsatzbereit.
                  </p>
                }
              }

              @if (isAdmin()) {
                <div class="z-cluster">
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [loading]="testing()"
                    [disabled]="busy()"
                    (click)="testConnection()"
                  >
                    Verbindung prüfen
                  </button>
                  <button
                    zBtn="ghost"
                    size="sm"
                    type="button"
                    [disabled]="busy()"
                    (click)="toggleEditKey()"
                  >
                    {{ editingKey() ? 'Abbrechen' : 'Schlüssel ändern' }}
                  </button>
                  <button
                    zBtn="danger"
                    size="sm"
                    type="button"
                    [loading]="disconnecting()"
                    [disabled]="busy()"
                    (click)="confirmDisconnect()"
                  >
                    Abmelden / Schlüssel entfernen
                  </button>
                </div>
              }
            </div>
          }

          @if (showConnectForm()) {
            <form
              class="el-connect-box"
              (submit)="$event.preventDefault(); connectWithKey()"
              aria-label="Mit ElevenLabs verbinden"
            >
              <p class="app-text z-subtle">
                ElevenLabs nutzt für Self-Hosted-Apps keinen öffentlichen OAuth-Login, sondern
                deinen persönlichen <code>xi-api-key</code>. Melde dich bei ElevenLabs an, erstelle
                einen Schlüssel und füge ihn hier direkt ein — er wird verschlüsselt im Vault
                gespeichert und sofort geprüft.
              </p>

              <div class="el-connect-steps">
                <a
                  zBtn="secondary"
                  size="sm"
                  class="el-connect-link"
                  href="https://elevenlabs.io/app/settings/api-keys"
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  Bei ElevenLabs anmelden &amp; API-Key erstellen
                </a>
              </div>

              <z-field
                label="ElevenLabs API-Schlüssel (xi-api-key)"
                for="elevenlabs-api-key-input"
                hint="Der Schlüssel wird nur verschlüsselt gespeichert und niemals im Klartext angezeigt."
              >
                <input
                  zInput
                  mono
                  id="elevenlabs-api-key-input"
                  type="password"
                  autocomplete="off"
                  placeholder="sk_…"
                  [value]="apiKeyInput()"
                  [disabled]="connecting()"
                  (input)="apiKeyInput.set($any($event.target).value)"
                />
              </z-field>

              <div class="z-cluster">
                <button
                  zBtn="primary"
                  size="sm"
                  type="submit"
                  [loading]="connecting()"
                  [disabled]="connecting() || !apiKeyInput().trim()"
                >
                  Verbinden &amp; testen
                </button>
              </div>
            </form>
          } @else if (!configured() && !isAdmin()) {
            <z-alert status="info" icon="info" title="Noch nicht verbunden">
              Ein Admin kann dein ElevenLabs-Konto hier direkt per API-Schlüssel verbinden.
            </z-alert>
          }

          <div class="app-row app-row--top">
            <z-field label="Audio-Modell" for="elevenlabs-model-select">
              <z-select>
                <select
                  id="elevenlabs-model-select"
                  [value]="selectedModel()"
                  [disabled]="saving()"
                  (change)="selectedModel.set($any($event.target).value)"
                >
                  @for (m of effectiveModels(); track m) {
                    <option [value]="m">{{ m }}</option>
                  }
                </select>
              </z-select>
            </z-field>

            <z-field
              label="Standard-Stimme"
              for="elevenlabs-voice-select"
              hint="Ohne Auswahl wird automatisch eine deutsche Stimme (oder die erste Konto-Stimme) gewählt."
            >
              <z-select>
                <select
                  id="elevenlabs-voice-select"
                  [value]="selectedVoiceId()"
                  [disabled]="saving() || loadingVoices()"
                  (change)="selectedVoiceId.set($any($event.target).value)"
                >
                  <option value="">Automatisch (DE bevorzugt)</option>
                  @for (v of voices(); track v.id) {
                    <option [value]="v.id">{{ voiceOptionLabel(v) }}</option>
                  }
                </select>
              </z-select>
            </z-field>
          </div>

          @if (selectedPreviewUrl(); as previewUrl) {
            <div class="el-preview" role="region" aria-label="ElevenLabs Stimmvorschau">
              <span class="z-subtle">Stimmvorschau: {{ selectedVoiceName() }}</span>
              <audio class="el-audio" controls playsinline [src]="previewUrl"></audio>
            </div>
          }

          @if (isAdmin()) {
            <div class="z-cluster">
              <button
                zBtn="primary"
                size="sm"
                type="button"
                [loading]="saving()"
                [disabled]="saving() || !configured()"
                (click)="saveConfig()"
              >
                ElevenLabs aktivieren &amp; speichern
              </button>
            </div>
          }
        </div>
      </z-panel>
    </section>
  `,
})
export class ElevenLabsPanel {
  private readonly api = inject(Api);
  private readonly toast = inject(ZToast);
  private readonly dialog = inject(ZDialog);

  readonly configured = input(false);
  readonly enabled = input(false);
  readonly isAdmin = input(false);
  readonly models = input<string[]>([]);

  readonly changed = output<void>();

  protected readonly apiKeyInput = signal('');
  protected readonly editingKey = signal(false);
  protected readonly connecting = signal(false);
  protected readonly testing = signal(false);
  protected readonly disconnecting = signal(false);
  protected readonly loadingAccount = signal(false);
  protected readonly loadingVoices = signal(false);
  protected readonly saving = signal(false);
  protected readonly errorMsg = signal('');
  protected readonly accountInfo = signal<MediaProviderAccountInfo | null>(null);
  protected readonly voices = signal<MediaVoice[]>([]);
  protected readonly selectedModel = signal('eleven_v3');
  protected readonly selectedVoiceId = signal('');

  protected readonly busy = computed(
    () => this.connecting() || this.testing() || this.disconnecting() || this.saving(),
  );
  protected readonly showConnectForm = computed(
    () => this.isAdmin() && (!this.configured() || this.editingKey()),
  );
  protected readonly effectiveModels = computed<string[]>(() => {
    const list = this.models();
    return list.length > 0 ? list : DEFAULT_ELEVENLABS_MODELS;
  });
  protected readonly statusBadge = computed<{
    status: 'success' | 'warning' | 'neutral';
    label: string;
  }>(() => {
    if (!this.configured()) {
      return { status: 'neutral', label: 'Nicht verbunden' };
    }
    if (this.enabled()) {
      return { status: 'success', label: 'Verbunden & aktiv' };
    }
    return { status: 'warning', label: 'Verbunden (deaktiviert)' };
  });
  protected readonly quotaRemainingPct = computed(() => {
    const acc = this.accountInfo();
    if (!acc?.characterLimit || acc.characterLimit <= 0) {
      return 0;
    }
    const rem = Math.max(0, acc.remainingChars ?? 0);
    return Math.min(100, Math.round((rem / acc.characterLimit) * 100));
  });
  protected readonly selectedPreviewUrl = computed<string | null>(() => {
    const id = this.selectedVoiceId();
    if (!id) {
      return null;
    }
    const v = this.voices().find((item) => item.id === id);
    return safeHttpUrl(v?.previewUrl);
  });
  protected readonly selectedVoiceName = computed(() => {
    const id = this.selectedVoiceId();
    return this.voices().find((item) => item.id === id)?.name ?? id;
  });

  private loadedForConfigured = false;

  constructor() {
    effect(() => {
      const isConf = this.configured();
      if (isConf && !this.loadedForConfigured) {
        this.loadedForConfigured = true;
        void this.loadAccount();
      } else if (!isConf) {
        this.loadedForConfigured = false;
        this.accountInfo.set(null);
        this.voices.set([]);
      }
    });
  }

  protected fmtNum(n: number): string {
    return formatNumber(n);
  }

  protected formatReset(iso: string): string {
    return formatDateTime(iso);
  }

  protected voiceOptionLabel(v: MediaVoice): string {
    return v.language ? `${v.name} (${v.language})` : v.name;
  }

  protected toggleEditKey(): void {
    this.errorMsg.set('');
    this.apiKeyInput.set('');
    this.editingKey.update((v) => !v);
  }

  protected async loadAccount(): Promise<void> {
    if (this.loadingAccount() || !this.configured()) {
      return;
    }
    this.loadingAccount.set(true);
    try {
      const info = await this.api.mediaProviderAccount('elevenlabs');
      this.accountInfo.set(info);
    } catch (e) {
      this.errorMsg.set(actionErrorMessage(e));
    } finally {
      this.loadingAccount.set(false);
    }
  }

  protected async loadVoices(): Promise<void> {
    if (this.loadingVoices() || !this.configured()) {
      return;
    }
    this.loadingVoices.set(true);
    this.errorMsg.set('');
    try {
      const res = await this.api.mediaProviderVoices('elevenlabs');
      const list = res.voices ?? [];
      this.voices.set(list);
      if (list.length === 0) {
        this.toast.info('Keine Stimmen im ElevenLabs-Konto gefunden');
      } else {
        this.toast.success(`${formatNumber(list.length)} ElevenLabs-Stimmen geladen`);
      }
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.errorMsg.set(msg);
      this.toast.error(`Stimmen konnten nicht geladen werden: ${msg}`);
    } finally {
      this.loadingVoices.set(false);
    }
  }

  protected async connectWithKey(): Promise<void> {
    const key = this.apiKeyInput().trim();
    if (!key || this.connecting() || !this.isAdmin()) {
      return;
    }
    this.connecting.set(true);
    this.errorMsg.set('');
    try {
      await this.api.setMediaProviderKey('elevenlabs', key);
      this.apiKeyInput.set('');
      const test = await this.api.testMediaProvider('elevenlabs');
      if (!test.ok) {
        this.errorMsg.set(test.message || 'ElevenLabs-Verbindung konnte nicht bestätigt werden.');
        this.toast.error('ElevenLabs-Schlüssel ungültig oder abgelehnt');
        this.changed.emit();
        return;
      }
      this.editingKey.set(false);
      this.loadedForConfigured = true;
      const [acc, voicesRes] = await Promise.all([
        this.api.mediaProviderAccount('elevenlabs').catch(() => null),
        this.api.mediaProviderVoices('elevenlabs').catch(() => ({ voices: [] as MediaVoice[] })),
      ]);
      if (acc) {
        this.accountInfo.set(acc);
      }
      this.voices.set(voicesRes.voices ?? []);
      this.toast.success('ElevenLabs verbunden und erfolgreich geprüft');
      this.changed.emit();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.errorMsg.set(msg);
      this.toast.error(`Verbindung fehlgeschlagen: ${msg}`);
    } finally {
      this.connecting.set(false);
    }
  }

  protected async testConnection(): Promise<void> {
    if (this.testing() || !this.isAdmin() || !this.configured()) {
      return;
    }
    this.testing.set(true);
    this.errorMsg.set('');
    try {
      const res = await this.api.testMediaProvider('elevenlabs');
      if (!res.ok) {
        this.errorMsg.set(res.message || 'Verbindungstest fehlgeschlagen.');
        this.toast.error('ElevenLabs-Verbindungstest fehlgeschlagen');
        return;
      }
      await this.loadAccount();
      this.toast.success('ElevenLabs-Verbindung erfolgreich geprüft');
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.errorMsg.set(msg);
      this.toast.error(`Verbindungstest fehlgeschlagen: ${msg}`);
    } finally {
      this.testing.set(false);
    }
  }

  protected confirmDisconnect(): void {
    if (this.disconnecting() || !this.isAdmin()) {
      return;
    }
    this.dialog
      .confirm({
        title: 'ElevenLabs abmelden?',
        body: 'Der gespeicherte ElevenLabs-API-Schlüssel wird aus dem Vault entfernt. Reels nutzen danach automatisch den lokalen Piper-Fallback oder OpenAI.',
        confirmLabel: 'Abmelden & entfernen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.disconnecting()) {
          return;
        }
        this.disconnecting.set(true);
        this.errorMsg.set('');
        try {
          await this.api.deleteMediaProviderKey('elevenlabs');
          this.accountInfo.set(null);
          this.voices.set([]);
          this.selectedVoiceId.set('');
          this.editingKey.set(false);
          this.apiKeyInput.set('');
          this.loadedForConfigured = false;
          this.toast.success('ElevenLabs abgemeldet und Schlüssel entfernt');
          this.changed.emit();
        } catch (e) {
          const msg = actionErrorMessage(e);
          this.errorMsg.set(msg);
          this.toast.error(`Abmelden fehlgeschlagen: ${msg}`);
        } finally {
          this.disconnecting.set(false);
        }
      });
  }

  protected async saveConfig(): Promise<void> {
    if (this.saving() || !this.isAdmin() || !this.configured()) {
      return;
    }
    this.saving.set(true);
    this.errorMsg.set('');
    try {
      const settings = await this.api.mediaSettings();
      const next = structuredClone(settings.config);
      next.providers = next.providers ?? {};
      const existing = next.providers['elevenlabs'] ?? { enabled: false };
      next.providers['elevenlabs'] = {
        ...existing,
        enabled: true,
        defaultAudioModel: this.selectedModel().trim() || 'eleven_v3',
        defaultVoiceId: this.selectedVoiceId().trim() || undefined,
      };
      next.routing = next.routing ?? {};
      const currentTts = next.routing.audioTts ?? [];
      next.routing.audioTts = ['elevenlabs', ...currentTts.filter((id) => id !== 'elevenlabs')];
      await this.api.saveMediaSettings({ version: settings.version, config: next });
      this.toast.success('ElevenLabs aktiviert und als Audio-Standard gespeichert');
      this.changed.emit();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.errorMsg.set(msg);
      this.toast.error(`ElevenLabs nicht gespeichert: ${msg}`);
    } finally {
      this.saving.set(false);
    }
  }
}
