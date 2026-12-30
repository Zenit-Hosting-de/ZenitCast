import { Component, computed, effect, input, output, signal } from '@angular/core';
import { ZAlert, ZBadge, ZButton, ZDisclosure, ZField, ZInput, ZSelect } from 'zenit-ui';

export type VoiceoverAudioMode = 'voiceover' | 'voiceover_bed';

export interface VoiceoverVoiceOption {
  id: string;
  name: string;
  language?: string;
}

export interface VoiceoverProviderOption {
  id: string;
  label: string;
}

export interface VoiceoverSubmitPayload {
  assetId: string;
  script: string;
  voiceId: string;
  provider?: string;
  audioMode: VoiceoverAudioMode;
}

export interface VoiceoverFeedback {
  kind: 'success' | 'error';
  message: string;
}

const DEFAULT_VOICE_ID = 'de_DE-thorsten-high';
const MIN_RECOMMENDED_WORDS = 25;
const MAX_RECOMMENDED_WORDS = 38;

const FALLBACK_VOICES: readonly VoiceoverVoiceOption[] = [
  {
    id: DEFAULT_VOICE_ID,
    name: 'Thorsten — Studio-Qualität',
    language: 'de',
  },
];

export function countVoiceoverWords(text: string): number {
  const trimmed = text.trim();
  if (!trimmed) {
    return 0;
  }
  return trimmed.split(/\s+/).length;
}

/**
 * Self-contained German voiceover re-dub panel rendered on ready video cards
 * inside MediaStudio. Keeps all scoped styles out of MediaStudio's CSS budget.
 */
@Component({
  selector: 'app-media-voiceover-panel',
  imports: [ZAlert, ZBadge, ZButton, ZDisclosure, ZField, ZInput, ZSelect],
  styles: [
    `
      .mvp-wrap {
        min-width: 0;
      }
      .mvp-form {
        display: grid;
        gap: var(--space-3);
        min-width: 0;
      }
      .mvp-counter-row {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-2);
        min-width: 0;
      }
      .mvp-counter-hint {
        color: var(--text-muted);
        overflow-wrap: anywhere;
      }
      .mvp-actions {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
      }
    `,
  ],
  template: `
    <div class="mvp-wrap">
      <z-disclosure
        title="Stimme hinzufügen / Neu vertonen"
        [summary]="disclosureSummary()"
        [open]="panelOpen()"
        (openChange)="onOpenChange($event)"
      >
        <div class="mvp-form">
          <z-field
            label="Voiceover-Skript (Deutsch)"
            [for]="scriptInputId()"
            hint="Leer lassen für ein automatisches Skript aus dem Entwurf, oder eigenen deutschen Sprechtext eingeben."
          >
            <textarea
              zInput
              [id]="scriptInputId()"
              rows="3"
              [disabled]="disabled() || busy()"
              [value]="script()"
              placeholder="z. B. Schnellere Deployments ohne Stress – mit Zenit Hosting startest du in Sekunden."
              (input)="onScriptInput($any($event.target).value)"
            ></textarea>
          </z-field>

          <div class="mvp-counter-row" aria-live="polite" aria-atomic="true">
            <z-badge [status]="wordCountBadgeStatus()">{{ wordCountLabel() }}</z-badge>
            <span class="app-text mvp-counter-hint">
              Richtwert: 25–38 Wörter für 12–15&nbsp;s Reel
            </span>
          </div>

          @if (providers().length > 0) {
            <z-field label="Audio-Anbieter" [for]="providerSelectId()">
              <z-select>
                <select
                  [id]="providerSelectId()"
                  [disabled]="disabled() || busy()"
                  [value]="selectedProvider()"
                  (change)="onProviderChange($any($event.target).value)"
                >
                  <option value="">Automatisch (ElevenLabs → OpenAI → Piper)</option>
                  @for (p of providers(); track p.id) {
                    <option [value]="p.id" [selected]="selectedProvider() === p.id">
                      {{ p.label }}
                    </option>
                  }
                </select>
              </z-select>
            </z-field>
          }

          <z-field label="Stimme" [for]="voiceSelectId()">
            <z-select>
              <select
                [id]="voiceSelectId()"
                [disabled]="disabled() || busy()"
                [value]="effectiveVoiceId()"
                (change)="onVoiceChange($any($event.target).value)"
              >
                @for (v of voiceOptions(); track v.id) {
                  <option [value]="v.id" [selected]="effectiveVoiceId() === v.id">
                    {{ v.name }}
                    @if (v.language) {
                      ({{ v.language }})
                    }
                  </option>
                }
              </select>
            </z-select>
          </z-field>

          <z-field label="Audio-Modus" [for]="audioModeSelectId()" [hint]="audioModeHint()">
            <z-select>
              <select
                [id]="audioModeSelectId()"
                [disabled]="disabled() || busy()"
                [value]="selectedAudioMode()"
                (change)="onAudioModeChange($any($event.target).value)"
              >
                <option value="voiceover" [selected]="selectedAudioMode() === 'voiceover'">
                  Nur Studio-Voiceover (-14 LUFS)
                </option>
                <option value="voiceover_bed" [selected]="selectedAudioMode() === 'voiceover_bed'">
                  Voiceover + sanftes Musikbett (Ducking)
                </option>
              </select>
            </z-select>
          </z-field>

          @if (feedback(); as fb) {
            <z-alert
              [attr.role]="fb.kind === 'error' ? 'alert' : 'status'"
              [status]="fb.kind === 'error' ? 'danger' : 'success'"
              [icon]="fb.kind === 'error' ? 'error' : 'check'"
              [title]="fb.kind === 'error' ? 'Vertonung fehlgeschlagen' : 'Voiceover hinzugefügt'"
            >
              {{ fb.message }}
            </z-alert>
          }

          <div class="mvp-actions">
            <button
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="busy()"
              [disabled]="disabled() || busy()"
              [attr.aria-label]="submitAriaLabel()"
              (click)="onSubmit()"
            >
              Stimme hinzufügen / Neu vertonen
            </button>
          </div>
        </div>
      </z-disclosure>
    </div>
  `,
})
export class MediaVoiceoverPanel {
  readonly assetId = input.required<string>();
  readonly providers = input<readonly VoiceoverProviderOption[]>([]);
  readonly defaultProvider = input<string>('');
  readonly voices = input<readonly VoiceoverVoiceOption[]>([]);
  readonly defaultVoiceId = input<string>(DEFAULT_VOICE_ID);
  readonly defaultAudioMode = input<VoiceoverAudioMode>('voiceover');
  readonly defaultScript = input<string>('');
  readonly disabled = input<boolean>(false);
  readonly busy = input<boolean>(false);
  readonly feedback = input<VoiceoverFeedback | null>(null);

  readonly submitVoiceover = output<VoiceoverSubmitPayload>();
  readonly providerChange = output<string>();
  readonly panelOpened = output<void>();

  protected readonly panelOpen = signal(false);
  protected readonly script = signal('');
  protected readonly selectedProvider = signal('');
  protected readonly selectedVoiceId = signal('');
  protected readonly selectedAudioMode = signal<VoiceoverAudioMode>('voiceover');

  private scriptDirty = false;
  private voiceDirty = false;
  private providerDirty = false;
  private audioModeDirty = false;
  private lastAssetId = '';

  protected readonly scriptInputId = computed(() => `mvp-script-${this.assetId()}`);
  protected readonly providerSelectId = computed(() => `mvp-provider-${this.assetId()}`);
  protected readonly voiceSelectId = computed(() => `mvp-voice-${this.assetId()}`);
  protected readonly audioModeSelectId = computed(() => `mvp-audio-mode-${this.assetId()}`);

  protected readonly audioModeHint = computed(() =>
    this.selectedAudioMode() === 'voiceover_bed'
      ? 'Sprecher-synchrones Timing, Studio-Polish (-14 LUFS) und sanft abgeducktes Musikbett (Sidechain-Ducking).'
      : 'Sprecher-synchrones Timing und Studio-Polish (-14 LUFS) ohne Hintergrundmusik.',
  );

  protected readonly voiceOptions = computed<readonly VoiceoverVoiceOption[]>(() => {
    const incoming = this.voices();
    if (incoming.length > 0) {
      return incoming;
    }
    const prov = this.selectedProvider().trim();
    if (prov && prov !== 'piper') {
      return [{ id: '', name: 'Standardstimme des Anbieters' }];
    }
    const defId = this.defaultVoiceId().trim();
    if (defId && defId !== DEFAULT_VOICE_ID) {
      return [{ id: defId, name: defId, language: 'de' }, ...FALLBACK_VOICES];
    }
    return FALLBACK_VOICES;
  });

  protected readonly effectiveVoiceId = computed(() => {
    const opts = this.voiceOptions();
    const chosen = this.selectedVoiceId().trim();
    if (chosen && opts.some((v) => v.id === chosen)) {
      return chosen;
    }
    const defId = this.defaultVoiceId().trim();
    if (defId && opts.some((v) => v.id === defId)) {
      return defId;
    }
    const prov = this.selectedProvider().trim();
    if (!prov || prov === 'piper') {
      const thorsten = opts.find((v) => v.id === DEFAULT_VOICE_ID);
      if (thorsten) {
        return thorsten.id;
      }
    }
    return opts[0]?.id ?? '';
  });

  protected readonly wordCount = computed(() => countVoiceoverWords(this.script()));

  protected readonly wordCountBadgeStatus = computed<'neutral' | 'info' | 'success' | 'warning'>(
    () => {
      const count = this.wordCount();
      if (count === 0) {
        return 'neutral';
      }
      if (count < MIN_RECOMMENDED_WORDS) {
        return 'info';
      }
      if (count <= MAX_RECOMMENDED_WORDS) {
        return 'success';
      }
      return 'warning';
    },
  );

  protected readonly wordCountLabel = computed(() => {
    const count = this.wordCount();
    const unit = count === 1 ? 'Wort' : 'Wörter';
    if (count === 0) {
      return '0 Wörter · Auto-Skript';
    }
    if (count < MIN_RECOMMENDED_WORDS) {
      return `${count} ${unit} · Kurz`;
    }
    if (count <= MAX_RECOMMENDED_WORDS) {
      return `${count} ${unit} · Optimal (12–15 s)`;
    }
    return `${count} ${unit} · Etwas lang`;
  });

  protected readonly disclosureSummary = computed(() => {
    const count = this.wordCount();
    const modeTag = this.selectedAudioMode() === 'voiceover_bed' ? ' · Musikbett' : '';
    if (count > 0) {
      return `${count} ${count === 1 ? 'Wort' : 'Wörter'}${modeTag}`;
    }
    return `Deutsches Voiceover${modeTag}`;
  });

  protected readonly submitAriaLabel = computed(
    () => `Stimme hinzufügen / Neu vertonen für Video ${this.assetId()}`,
  );

  constructor() {
    effect(() => {
      const nextId = this.assetId();
      const nextScript = this.defaultScript();
      const nextVoice = this.defaultVoiceId();
      const nextProvider = this.defaultProvider();
      const nextAudioMode = this.defaultAudioMode();
      if (nextId !== this.lastAssetId) {
        this.lastAssetId = nextId;
        this.scriptDirty = false;
        this.voiceDirty = false;
        this.providerDirty = false;
        this.audioModeDirty = false;
        this.script.set(nextScript);
        this.selectedVoiceId.set(nextVoice);
        this.selectedProvider.set(nextProvider);
        this.selectedAudioMode.set(nextAudioMode);
        return;
      }
      if (!this.scriptDirty) {
        this.script.set(nextScript);
      }
      if (!this.voiceDirty) {
        this.selectedVoiceId.set(nextVoice);
      }
      if (!this.providerDirty) {
        this.selectedProvider.set(nextProvider);
      }
      if (!this.audioModeDirty) {
        this.selectedAudioMode.set(nextAudioMode);
      }
    });
  }

  protected onOpenChange(open: boolean): void {
    this.panelOpen.set(open);
    if (open) {
      this.panelOpened.emit();
    }
  }

  protected onScriptInput(value: string): void {
    this.scriptDirty = true;
    this.script.set(value);
  }

  protected onProviderChange(providerId: string): void {
    this.providerDirty = true;
    this.voiceDirty = false;
    this.selectedProvider.set(providerId);
    this.selectedVoiceId.set('');
    this.providerChange.emit(providerId);
  }

  protected onVoiceChange(voiceId: string): void {
    this.voiceDirty = true;
    this.selectedVoiceId.set(voiceId);
  }

  protected onAudioModeChange(mode: string): void {
    this.audioModeDirty = true;
    this.selectedAudioMode.set(mode === 'voiceover_bed' ? 'voiceover_bed' : 'voiceover');
  }

  protected onSubmit(): void {
    if (this.disabled() || this.busy()) {
      return;
    }
    const prov = this.selectedProvider().trim();
    this.submitVoiceover.emit({
      assetId: this.assetId(),
      script: this.script().trim(),
      voiceId: this.effectiveVoiceId(),
      audioMode: this.selectedAudioMode(),
      ...(prov ? { provider: prov } : {}),
    });
  }
}
