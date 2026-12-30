import {
  Component,
  DestroyRef,
  ElementRef,
  Injector,
  afterNextRender,
  computed,
  effect,
  inject,
  input,
  output,
  resource,
  signal,
  viewChild,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZDialog,
  ZDisclosure,
  ZEmptyState,
  ZField,
  ZIcon,
  ZInput,
  ZPanel,
  ZSelect,
  ZSpinner,
  ZTabGroup,
  ZTabPanel,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { ApiClient } from '../core/api-client';
import {
  formatDateTime,
  formatDuration,
  formatNumber,
  statusOf,
  BadgeStatus,
} from '../core/format';
import {
  GoogleFlowRequest,
  GoogleOAuthStatus,
  MCPServerStatus,
  MediaActivityEntry,
  MediaAsset,
  MediaAudioMode,
  MediaGenerateRequest,
  MediaKind,
  MediaProviderInfo,
  MediaStatus,
  MediaVoice,
  VisualRealismPreset,
  providerModels,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage } from './action-error';
import { LoadError } from './load-error';
import { Loading } from './loading';
import {
  MediaVoiceoverPanel,
  VoiceoverFeedback,
  VoiceoverSubmitPayload,
} from './media-voiceover-panel';
import { resourceValue } from './resource';

const POLL_INTERVAL_MS = 1500;
const SSE_RELOAD_DEBOUNCE_MS = 150;
const QUICK_TEST_IMAGE_PROMPT =
  'Minimalistisches modernes Technologie-Banner in dunklem Design, ohne Text';
const MAX_ALT_FROM_PROMPT = 200;
const MAX_UPLOAD_BYTES = 100 * 1024 * 1024;
const ALLOWED_UPLOAD_EXT_RE =
  /\.(png|jpe?g|gif|webp|avif|svg|bmp|tiff?|mp4|webm|mov|m4v|ogv|mp3|wav|ogg|m4a|flac|aac|opus)$/i;

const KNOWN_ASPECT_RATIOS: readonly [number, number, string][] = [
  [1, 1, '1:1'],
  [16, 9, '16:9'],
  [9, 16, '9:16'],
  [4, 5, '4:5'],
  [4, 3, '4:3'],
  [3, 2, '3:2'],
];

function gcd(a: number, b: number): number {
  let x = Math.abs(a);
  let y = Math.abs(b);
  while (y !== 0) {
    const t = x % y;
    x = y;
    y = t;
  }
  return x || 1;
}

/** Computes a crisp aspect ratio label (common ratios or simplified W:H). */
export function formatAspectRatio(width?: number, height?: number): string | null {
  if (
    typeof width !== 'number' ||
    typeof height !== 'number' ||
    !Number.isFinite(width) ||
    !Number.isFinite(height) ||
    width <= 0 ||
    height <= 0
  ) {
    return null;
  }
  const w = Math.round(width);
  const h = Math.round(height);
  if (w <= 0 || h <= 0) {
    return null;
  }
  const actual = w / h;
  for (const [rw, rh, label] of KNOWN_ASPECT_RATIOS) {
    const target = rw / rh;
    if (Math.abs(actual - target) / target <= 0.02) {
      return label;
    }
  }
  const d = gcd(w, h);
  return `${w / d}:${h / d}`;
}

/** Derives a clean alt-text draft from a generation prompt, capped at 200 chars. */
export function deriveAltFromPrompt(prompt?: string): string {
  const normalized = (prompt ?? '').trim().replace(/\s+/g, ' ');
  if (!normalized) {
    return '';
  }
  if (normalized.length <= MAX_ALT_FROM_PROMPT) {
    return normalized;
  }
  const sliced = normalized.slice(0, MAX_ALT_FROM_PROMPT);
  const lastSpace = sliced.lastIndexOf(' ');
  const trimmed = (
    lastSpace >= Math.floor(MAX_ALT_FROM_PROMPT * 0.6) ? sliced.slice(0, lastSpace) : sliced
  ).replace(/[\s,.;:!?–—-]+$/u, '');
  return trimmed || sliced;
}

interface ActionableErrorHint {
  message: string;
  linkToSettings: boolean;
}

function resolveErrorHint(error?: string): ActionableErrorHint | null {
  const text = (error ?? '').toLowerCase();
  if (!text) {
    return null;
  }
  if (
    /api[\s_-]?key|oauth|token|unauthori[sz]ed|forbidden|\b401\b|\b403\b|zugangsdaten|nicht verbunden|not configured|authentif/.test(
      text,
    )
  ) {
    return {
      message:
        'Tipp: Prüfe den API-Schlüssel oder die Google-OAuth-Verbindung unter Medien-KI & MCP.',
      linkToSettings: true,
    };
  }
  if (/\b429\b|rate[\s_-]?limit|quota|too many requests|limit erreicht|kontingent/.test(text)) {
    return {
      message:
        'Tipp: Das Anfrage-Limit (Rate Limit / 429) wurde erreicht. Warte kurz und versuche es erneut oder wähle ein anderes Modell.',
      linkToSettings: false,
    };
  }
  if (/disabled|deaktiviert|not enabled|gesperrt/.test(text)) {
    return {
      message:
        'Tipp: Der ausgewählte Anbieter ist deaktiviert. Aktiviere ihn unter Medien-KI & MCP.',
      linkToSettings: true,
    };
  }
  if (/timeout|timed out|zeitüberschreitung|deadline exceeded/.test(text)) {
    return {
      message:
        'Tipp: Die Anfrage hat zu lange gedauert (Timeout). Versuche es erneut oder wähle eine kürzere Dauer bzw. ein schnelleres Modell.',
      linkToSettings: false,
    };
  }
  return null;
}

const STAGE_LABEL: Record<string, string> = {
  queued: 'In Warteschlange',
  starting: 'Verarbeitung gestartet',
  auth: 'Zugangsdaten werden geladen',
  generating: 'Anfrage beim Anbieter läuft',
  keyframe_generating: 'Stufe 1: Keyframe (Nano Banana)',
  keyframe_ready: 'Stufe 1 abgeschlossen',
  video_generating: 'Stufe 2: Video (Veo)',
  muxing: 'Audio-Muxing (ffmpeg)',
  storing: 'Speicherung läuft',
  syncing: 'Entwurf wird aktualisiert',
  ready: 'Fertig',
  failed: 'Fehlgeschlagen',
};

const MEDIA_STATUS: Record<MediaStatus, { label: string; badge: BadgeStatus }> = {
  queued: { label: 'Wartet', badge: 'neutral' },
  generating: { label: 'Wird erstellt', badge: 'info' },
  ready: { label: 'Bereit', badge: 'success' },
  failed: { label: 'Fehler', badge: 'danger' },
};

const MEDIA_KIND_LABEL: Record<MediaKind, string> = {
  image: 'Bild',
  video: 'Video',
  audio: 'Audio',
};

const MEDIA_SOURCE_LABEL: Record<string, string> = {
  ai: 'KI',
  mcp: 'MCP',
  upload: 'Upload',
  mux: 'Mux',
};

const AUDIO_MODE_LABEL: Record<Exclude<MediaAudioMode, 'none'>, string> = {
  tts: 'Sprachausgabe (TTS)',
  sfx: 'Soundeffekt (SFX)',
  music: 'Musik',
};

const DEFAULT_ASPECT_RATIOS = ['1:1', '16:9', '9:16', '4:5', '4:3'];
const SOCIAL_CARD_ASPECT_RATIOS = ['4:5', '1:1', '9:16', '16:9'];
const SOCIAL_CARD_TEMPLATES: { value: string; label: string }[] = [
  { value: 'changelog', label: 'Changelog' },
  { value: 'hardware', label: 'Hardware & Technik' },
  { value: 'pricing', label: 'Preise & Tarife' },
  { value: 'discount', label: 'Rabatt & Aktion' },
  { value: 'tip', label: 'Tipp & Guide' },
  { value: 'status', label: 'Status & Wartung' },
  { value: 'spotlight', label: 'Spotlight / Ankündigung' },
  { value: 'quote', label: 'Zitat' },
];

const DEFAULT_NANO_BANANA_MODELS = [
  'gemini-nano-banana-3',
  'gemini-3-pro-image',
  'gemini-3.1-flash-image',
  'gemini-nano-banana-2.1',
];

const DEFAULT_VEO_MODELS = [
  'veo-3.1-generate-preview',
  'veo-3.1-fast-generate-preview',
  'veo-3.1-lite-generate-preview',
  'gemini-omni-1.2-flash',
];

const VISUAL_PRESETS: readonly { value: VisualRealismPreset; label: string }[] = [
  { value: 'photorealistic', label: 'Fotorealistisch (35mm, natürliches Licht)' },
  { value: 'reel-cinematic', label: 'Reel Cinematic (9:16, Kino-Optik)' },
  { value: 'editorial', label: 'Editorial / Magazin' },
  { value: 'product-studio', label: 'Produkt-Studio (85mm Makro)' },
  { value: 'social-graphic', label: 'Social-Grafik (clean, typografisch)' },
  { value: 'none', label: 'Unverändert (Prompt wie eingegeben)' },
];

type StudioMode = MediaKind | 'google-flow';

interface SelectedTarget {
  type: 'provider' | 'mcp';
  providerId?: string;
  mcpServerId?: string;
  mcpTool?: string;
}

type MediaGenerateRequestWithVoiceover = MediaGenerateRequest & {
  voiceoverScript?: string;
};

type GoogleFlowRequestWithVoiceover = GoogleFlowRequest & {
  voiceoverScript?: string;
  voiceId?: string;
};

interface MediaVoiceoverRequestPayload {
  script?: string;
  voiceId?: string;
  provider?: string;
}

type ApiWithVoiceover = Api & {
  addMediaVoiceover?: (assetId: string, body: MediaVoiceoverRequestPayload) => Promise<MediaAsset>;
};

const DEFAULT_PIPER_VOICE_ID = 'de_DE-thorsten-high';

function parseTarget(raw: string): SelectedTarget | null {
  if (!raw) {
    return null;
  }
  if (raw.startsWith('mcp:')) {
    const rest = raw.slice(4);
    const sep = rest.indexOf(':');
    if (sep <= 0) {
      return null;
    }
    return {
      type: 'mcp',
      mcpServerId: rest.slice(0, sep),
      mcpTool: rest.slice(sep + 1),
    };
  }
  if (raw.startsWith('provider:')) {
    return {
      type: 'provider',
      providerId: raw.slice(9),
    };
  }
  return null;
}

function formatFileSize(bytes: number): string {
  if (!bytes || bytes <= 0) {
    return '–';
  }
  if (bytes < 1024) {
    return `${formatNumber(bytes)}\u00a0B`;
  }
  if (bytes < 1024 * 1024) {
    return `${new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 }).format(bytes / 1024)}\u00a0KB`;
  }
  return `${new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 }).format(bytes / (1024 * 1024))}\u00a0MB`;
}

/**
 * Media Studio embedded in the draft editor: generates images, videos (incl.
 * Image-to-Video) and optional audio via direct AI providers or MCP tools,
 * uploads files, manages alt texts and polls running jobs automatically.
 */
@Component({
  selector: 'app-media-studio',
  imports: [
    LoadError,
    Loading,
    MediaVoiceoverPanel,
    RouterLink,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZCheckbox,
    ZDisclosure,
    ZEmptyState,
    ZField,
    ZIcon,
    ZInput,
    ZPanel,
    ZSelect,
    ZSpinner,
    ZTabGroup,
    ZTabPanel,
    ZToggle,
  ],
  styles: [
    `
      .ms-gallery {
        display: grid;
        gap: var(--space-4);
        grid-template-columns: repeat(auto-fit, minmax(min(100%, 28ch), 1fr));
      }
      .ms-card,
      .ms-mux-row,
      .ms-dropzone,
      .ms-broken-image,
      .ms-pending,
      .ms-progress,
      .ms-error-stack,
      .ms-log-list,
      .ms-log-item {
        display: grid;
      }
      .ms-card {
        gap: var(--space-3);
        align-content: start;
        padding: var(--space-4);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface);
        min-width: 0;
      }
      .ms-card--selected {
        border-color: var(--success);
      }
      .ms-preview,
      .ms-broken-image,
      .ms-source-thumb-fallback {
        display: grid;
        place-items: center;
      }
      .ms-preview {
        min-height: 8rem;
        gap: var(--space-2);
        padding: var(--space-2);
        border-radius: var(--radius-sm);
        background: var(--surface-raised);
        overflow: hidden;
      }
      .ms-preview img,
      .ms-preview video {
        display: block;
        max-width: 100%;
        max-height: 18rem;
        border-radius: var(--radius-sm);
        object-fit: contain;
      }
      .ms-preview audio,
      .ms-broken-image,
      .ms-pending,
      .ms-progress-track {
        inline-size: 100%;
      }
      .ms-broken-image,
      .ms-pending {
        text-align: center;
        color: var(--text-muted);
        gap: var(--space-2);
      }
      .ms-broken-image {
        padding: var(--space-4);
        min-height: 8rem;
        border: 0.0625rem dashed var(--border);
        border-radius: var(--radius-sm);
      }
      .ms-pending {
        justify-items: center;
        padding: var(--space-2);
      }
      .ms-pending-row,
      .ms-progress-meta,
      .ms-card-actions,
      .ms-source-row,
      .ms-dropzone-row,
      .ms-toggle-wrap {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
      }
      .ms-pending-row {
        justify-content: center;
        gap: var(--space-2);
      }
      .ms-progress {
        gap: var(--space-1);
        inline-size: min(100%, 24ch);
      }
      .ms-progress-track {
        block-size: 0.5rem;
        border: 0.0625rem solid var(--border-control);
        border-radius: var(--radius-full);
        background: var(--bg);
        overflow: hidden;
      }
      .ms-progress-fill {
        block-size: 100%;
        border-radius: var(--radius-full);
        background: var(--accent);
      }
      .ms-progress-fill--indeterminate {
        inline-size: 35%;
        opacity: 0.75;
      }
      @media (prefers-reduced-motion: no-preference) {
        .ms-card {
          transition: border-color 0.15s ease;
        }
        .ms-progress-fill {
          transition: inline-size 0.25s ease;
        }
        .ms-progress-fill--indeterminate {
          animation: ms-progress-slide 1.4s ease-in-out infinite;
        }
        .ms-dropzone {
          transition:
            border-color 0.15s ease,
            background-color 0.15s ease,
            color 0.15s ease;
        }
      }
      @keyframes ms-progress-slide {
        0% {
          transform: translateX(-100%);
        }
        100% {
          transform: translateX(300%);
        }
      }
      .ms-progress-meta {
        justify-content: space-between;
        gap: var(--space-2);
      }
      .ms-error-stack,
      .ms-log-item {
        gap: var(--space-1);
      }
      .ms-error-hint,
      .ms-toggle-hint {
        color: var(--text-muted);
      }
      .ms-log-list {
        gap: var(--space-2);
        margin: 0;
        padding: 0;
        list-style: none;
      }
      .ms-log-item {
        padding: var(--space-2);
        background: var(--surface-raised);
        border-radius: var(--radius-sm);
      }
      .ms-log-item--error {
        border-inline-start: 0.25rem solid var(--danger);
      }
      .ms-card-actions,
      .ms-toggle-wrap {
        gap: var(--space-2);
      }
      .ms-source-thumb,
      .ms-source-thumb-fallback {
        width: 3rem;
        height: 3rem;
        border-radius: var(--radius-sm);
      }
      .ms-source-thumb {
        object-fit: cover;
      }
      .ms-source-thumb-fallback {
        border: 0.0625rem dashed var(--border);
        background: var(--surface-raised);
        color: var(--text-muted);
      }
      .ms-source-row,
      .ms-dropzone-row {
        gap: var(--space-3);
      }
      .ms-dropzone {
        gap: var(--space-2);
        padding: var(--space-3) var(--space-4);
        border: 0.125rem dashed var(--border-control);
        border-radius: var(--radius-md);
        background: var(--surface-raised);
        color: var(--text-muted);
      }
      .ms-dropzone:hover:not(.ms-dropzone--uploading) {
        border-color: var(--text-muted);
        color: var(--text);
      }
      .ms-dropzone--active,
      .ms-dropzone--uploading,
      .ms-dropzone--error {
        border-style: solid;
        color: var(--text);
      }
      .ms-dropzone--active {
        border-color: var(--accent);
        background: var(--accent-subtle);
        outline: 0.125rem solid var(--accent);
        outline-offset: 0.125rem;
      }
      .ms-dropzone--uploading {
        border-color: var(--info);
        background: var(--info-subtle);
      }
      .ms-dropzone--error {
        border-color: var(--danger);
        background: var(--danger-subtle);
      }
      .ms-dropzone:focus-within {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
      }
      .ms-dropzone-icon {
        color: var(--accent-text);
        flex-shrink: 0;
      }
      .ms-dropzone-status {
        margin: 0;
        color: var(--text);
      }
      .ms-toggle-wrap {
        display: inline-flex;
      }
      .ms-mux-row {
        gap: var(--space-2);
        padding: var(--space-3);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-sm);
        background: var(--surface-raised);
      }
      .ms-lightbox {
        position: fixed;
        inset: 0;
        z-index: var(--z-overlay);
        display: grid;
        place-items: center;
        padding: var(--space-4);
        background: var(--scrim);
      }
      .ms-lightbox-dialog {
        display: grid;
        gap: var(--space-3);
        width: 100%;
        max-width: min(92vw, 68rem);
        max-height: 92vh;
        padding: var(--space-4);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface);
        color: var(--text);
        box-shadow: var(--shadow-overlay);
        overflow: auto;
      }
      .ms-lightbox-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-3);
      }
      .ms-lightbox-media {
        display: grid;
        place-items: center;
        min-height: 12rem;
        padding: var(--space-2);
        border-radius: var(--radius-sm);
        background: var(--surface-raised);
        overflow: hidden;
      }
      .ms-lightbox-media img {
        display: block;
        max-width: 100%;
        max-height: 65vh;
        border-radius: var(--radius-sm);
        object-fit: contain;
      }
    `,
  ],
  template: `
    <z-panel title="Medien-Studio" headingLevel="2">
      <div class="app-content">
        @if (caps.error()) {
          <app-load-error
            [error]="caps.error()"
            title="Medien-Fähigkeiten konnten nicht geladen werden"
            (retry)="caps.reload()"
          />
        }

        @if (canEdit()) {
          <z-tab-group ariaLabel="Medien-Modus" [value]="mode()" (valueChange)="switchMode($event)">
            <z-tab-panel value="image" label="Bild" />
            <z-tab-panel value="video" label="Video" />
            <z-tab-panel value="audio" label="Audio (optional)" />
            <z-tab-panel value="google-flow" label="Reel & Flow (2-Stufen)" />
          </z-tab-group>

          @if (mode() === 'google-flow') {
            @if (googleStatus(); as g) {
              @if (g.connected) {
                <z-alert
                  status="info"
                  icon="info"
                  [title]="
                    g.authMode === 'oauth'
                      ? 'Google Flow bereit (Verbunden via OAuth)'
                      : 'Google Flow bereit (API-Key aktiv)'
                  "
                >
                  @if (g.email) {
                    Aktives Google-Konto: <strong>{{ g.email }}</strong>.
                  }
                  Erzeugt in einem Schritt ein Keyframe-Bild mit <strong>Nano Banana</strong> und
                  animiert es anschließend mit <strong>Veo</strong> zu einem Video.
                </z-alert>
              } @else {
                <z-alert status="warning" icon="warning" title="Kein Google-Konto verbunden">
                  Verbinde ein einzelnes Google-Konto (OAuth oder AI Studio API-Key) auf der Seite
                  Medien-KI &amp; MCP, um Nano Banana &amp; Veo in einem Schritt zu starten.
                  <a zAlertAction zBtn="secondary" size="sm" routerLink="/media-ai"
                    >Zu Medien-KI &amp; MCP</a
                  >
                </z-alert>
              }
            } @else if (googleRes.error()) {
              <z-alert
                status="warning"
                icon="warning"
                title="Google-Flow-Status konnte nicht geladen werden"
              >
                Die Standardmodelle werden angezeigt. Prüfe die Verbindung auf Medien-KI &amp; MCP.
                <a zAlertAction zBtn="secondary" size="sm" routerLink="/media-ai"
                  >Zu Medien-KI &amp; MCP</a
                >
              </z-alert>
            }

            <div class="app-form">
              <z-field
                label="Keyframe-Bild-Prompt (Nano Banana)"
                for="ms-flow-image-prompt"
                hint="Beschreibt das Ausgangsbild, das Nano Banana zuerst erzeugt."
              >
                <textarea
                  zInput
                  id="ms-flow-image-prompt"
                  rows="3"
                  [value]="flowImagePrompt()"
                  (input)="flowImagePrompt.set($any($event.target).value)"
                ></textarea>
              </z-field>

              <z-field
                label="Video-Bewegungs-Prompt (Veo)"
                for="ms-flow-video-prompt"
                hint="Beschreibt Kamerafahrt, Bewegung und Atmosphäre für Veo."
              >
                <textarea
                  zInput
                  id="ms-flow-video-prompt"
                  rows="3"
                  [value]="flowVideoPrompt()"
                  (input)="flowVideoPrompt.set($any($event.target).value)"
                ></textarea>
              </z-field>

              <z-field
                label="Negativ-Prompt (optional)"
                for="ms-flow-negative"
                hint="Elemente, die weder im Bild noch im Video erscheinen sollen."
              >
                <input
                  zInput
                  id="ms-flow-negative"
                  [value]="flowNegativePrompt()"
                  (input)="flowNegativePrompt.set($any($event.target).value)"
                />
              </z-field>

              <z-field
                label="Alt-Text"
                for="ms-flow-alt"
                hint="Barrierefreie Beschreibung für Keyframe-Bild und Video."
              >
                <input
                  zInput
                  id="ms-flow-alt"
                  [value]="flowAltText()"
                  (input)="flowAltText.set($any($event.target).value)"
                />
              </z-field>

              <div class="app-row app-row--top">
                <z-field label="Keyframe-Anbieter" for="ms-flow-keyframe-provider">
                  <z-select>
                    <select
                      id="ms-flow-keyframe-provider"
                      (change)="setFlowKeyframeProvider($any($event.target).value)"
                    >
                      @for (p of flowImageProviders(); track p.id) {
                        <option
                          [value]="p.id"
                          [selected]="effectiveFlowKeyframeProvider() === p.id"
                          [disabled]="!p.enabled || !p.configured"
                        >
                          {{ p.displayName }}
                          @if (!p.enabled) {
                            (deaktiviert)
                          } @else if (!p.configured) {
                            (nicht konfiguriert)
                          }
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>

                <z-field label="Video-Anbieter" for="ms-flow-video-provider">
                  <z-select>
                    <select
                      id="ms-flow-video-provider"
                      (change)="setFlowVideoProvider($any($event.target).value)"
                    >
                      @for (p of flowVideoProviders(); track p.id) {
                        <option
                          [value]="p.id"
                          [selected]="effectiveFlowVideoProvider() === p.id"
                          [disabled]="!p.enabled || !p.configured"
                        >
                          {{ p.displayName }}
                          @if (!p.enabled) {
                            (deaktiviert)
                          } @else if (!p.configured) {
                            (nicht konfiguriert)
                          }
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>

                <z-field label="Stil-Preset" for="ms-flow-visual-preset">
                  <z-select>
                    <select
                      id="ms-flow-visual-preset"
                      [value]="flowVisualPreset()"
                      (change)="setFlowVisualPreset($any($event.target).value)"
                    >
                      @for (preset of visualPresets; track preset.value) {
                        <option
                          [value]="preset.value"
                          [selected]="flowVisualPreset() === preset.value"
                        >
                          {{ preset.label }}
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>
              </div>

              <div class="z-cluster">
                <z-toggle
                  [checked]="flowReelMode()"
                  ariaLabelledby="ms-flow-reel-mode-label"
                  (checkedChange)="setFlowReelMode($event)"
                />
                <span id="ms-flow-reel-mode-label">Reel-Modus (9:16 · 6 s · Audio)</span>
              </div>

              <div class="app-row app-row--top">
                <z-field label="Bildmodell (Keyframe)" for="ms-flow-image-model">
                  <z-select>
                    <select
                      id="ms-flow-image-model"
                      (change)="flowImageModel.set($any($event.target).value)"
                    >
                      @for (m of flowImageModelOptions(); track $index) {
                        <option [value]="m" [selected]="effectiveFlowImageModel() === m">
                          {{ m }}
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>

                <z-field label="Videomodell" for="ms-flow-video-model">
                  <z-select>
                    <select
                      id="ms-flow-video-model"
                      (change)="flowVideoModel.set($any($event.target).value)"
                    >
                      @for (m of flowVideoModelOptions(); track $index) {
                        <option [value]="m" [selected]="effectiveFlowVideoModel() === m">
                          {{ m }}
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>
              </div>

              <div class="app-row app-row--top">
                <z-field label="Seitenverhältnis" for="ms-flow-aspect">
                  <z-select>
                    <select
                      id="ms-flow-aspect"
                      (change)="flowAspectRatio.set($any($event.target).value)"
                    >
                      @for (ratio of defaultAspectRatios; track $index) {
                        <option [value]="ratio" [selected]="flowAspectRatio() === ratio">
                          {{ ratio }}
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>

                <z-field
                  label="Dauer (Sekunden)"
                  for="ms-flow-duration"
                  hint="Maximal 8&nbsp;Sekunden für Veo."
                >
                  <input
                    zInput
                    id="ms-flow-duration"
                    type="number"
                    min="1"
                    max="8"
                    [value]="flowDurationSeconds()"
                    (input)="updateFlowDuration($any($event.target).value)"
                  />
                </z-field>

                @if (readyImages().length > 0) {
                  <z-field
                    label="Referenzbild (optional)"
                    for="ms-flow-reference-asset"
                    hint="Optionales Stil- oder Motiv-Referenzbild für Nano Banana."
                  >
                    <z-select>
                      <select
                        id="ms-flow-reference-asset"
                        (change)="flowReferenceAssetId.set($any($event.target).value)"
                      >
                        <option value="" [selected]="!flowReferenceAssetId()">
                          Kein Referenzbild
                        </option>
                        @for (img of readyImages(); track img.id) {
                          <option [value]="img.id" [selected]="flowReferenceAssetId() === img.id">
                            {{ img.altText || img.id }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }
              </div>

              <div class="z-cluster">
                <z-toggle
                  [checked]="flowGenerateAudio()"
                  ariaLabelledby="ms-flow-audio-label"
                  (checkedChange)="flowGenerateAudio.set($event)"
                />
                <span id="ms-flow-audio-label">Veo-3-Audio erzeugen (optional)</span>
              </div>

              <div class="z-cluster">
                <z-toggle
                  [checked]="flowVoiceoverEnabled()"
                  ariaLabelledby="ms-flow-voiceover-label"
                  (checkedChange)="flowVoiceoverEnabled.set($event)"
                />
                <span id="ms-flow-voiceover-label">Deutsches Voiceover hinzufügen (optional)</span>
              </div>

              @if (flowVoiceoverEnabled()) {
                <z-field
                  label="Voiceover-Skript (Deutsch)"
                  for="ms-flow-voiceover-script"
                  hint="Sprechtext für das Reel-Voiceover (empfohlen: 25–38 Wörter für 12–15 s)."
                >
                  <textarea
                    zInput
                    id="ms-flow-voiceover-script"
                    rows="3"
                    [value]="flowVoiceoverScript()"
                    (input)="flowVoiceoverScript.set($any($event.target).value)"
                  ></textarea>
                </z-field>

                @if (voiceProviderId()) {
                  <z-field
                    label="Voiceover-Stimme"
                    for="ms-flow-voice"
                    [hint]="voicesLoadingHint()"
                  >
                    <z-select>
                      <select
                        id="ms-flow-voice"
                        [value]="flowVoiceId()"
                        (change)="flowVoiceId.set($any($event.target).value)"
                      >
                        <option value="" [selected]="!flowVoiceId()">Standardstimme</option>
                        @for (v of voiceList(); track v.id) {
                          <option [value]="v.id" [selected]="flowVoiceId() === v.id">
                            {{ v.name }}
                            @if (v.language) {
                              ({{ v.language }})
                            }
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }
              }

              <div class="z-cluster">
                <button
                  zBtn="primary"
                  type="button"
                  [loading]="startingFlow()"
                  [disabled]="startingFlow() || !canStartGoogleFlow()"
                  (click)="startFlow()"
                >
                  Google Flow starten (Nano Banana → Veo)
                </button>
              </div>
            </div>
          } @else {
            @if (mode() === 'audio') {
              <z-alert status="info" icon="info" title="Audio ist vollständig optional">
                Beiträge funktionieren auch ohne Ton. Erzeuge Sprachausgabe (TTS), Soundeffekte oder
                Musik nur, wenn sie den Post sinnvoll ergänzen.
              </z-alert>
            }

            @if (mode() === 'video' && sourceAsset(); as src) {
              <z-alert status="info" icon="movie" title="Aus Bild animieren (Image-to-Video)">
                <div class="ms-source-row">
                  @if (src.status === 'ready') {
                    @if (isImageFailed(src.id)) {
                      <span
                        class="ms-source-thumb-fallback"
                        role="img"
                        aria-label="Bilddatei nicht mehr verfügbar"
                        title="Bilddatei nicht mehr verfügbar"
                      >
                        <z-icon name="broken_image" size="sm" aria-hidden="true" />
                      </span>
                    } @else {
                      <img
                        class="ms-source-thumb"
                        [src]="mediaUrl(src.id)"
                        [alt]="src.altText || 'Ausgangsbild'"
                        (error)="markImageFailed(src.id)"
                      />
                    }
                  }
                  <span>
                    Ausgangsbild:
                    <strong>{{ src.altText || src.id }}</strong>
                  </span>
                  <button zBtn="ghost" size="sm" type="button" (click)="clearSourceAsset()">
                    Ausgangsbild entfernen
                  </button>
                </div>
              </z-alert>
            }

            @if (!hasAnyTarget()) {
              <z-alert
                status="warning"
                icon="warning"
                title="Kein Anbieter für diesen Modus bereit"
              >
                Aktiviere und konfiguriere einen Direkt-Provider oder ein MCP-Server-Tool auf der
                Seite Medien-KI &amp; MCP, um Medien zu erzeugen. Du kannst trotzdem jederzeit
                eigene Dateien hochladen.
                <a zAlertAction zBtn="secondary" size="sm" routerLink="/media-ai"
                  >Zu Medien-KI &amp; MCP</a
                >
              </z-alert>
            }

            <div class="app-form">
              <div class="app-row app-row--top">
                <z-field label="Anbieter oder MCP-Tool" for="ms-target" [hint]="targetHint()">
                  <z-select>
                    <select id="ms-target" (change)="selectTarget($any($event.target).value)">
                      <option value="" [selected]="!effectiveTarget()">Bitte wählen…</option>
                      @if (providersForMode().length > 0) {
                        <optgroup label="Direkt-Provider">
                          @for (p of providersForMode(); track p.id) {
                            <option
                              [value]="'provider:' + p.id"
                              [selected]="effectiveTarget() === 'provider:' + p.id"
                              [disabled]="!p.enabled || !p.configured"
                            >
                              {{ p.displayName }}
                              @if (!p.enabled) {
                                (deaktiviert)
                              } @else if (!p.configured) {
                                (nicht konfiguriert)
                              }
                            </option>
                          }
                        </optgroup>
                      }
                      @if (mcpOptionsForMode().length > 0) {
                        <optgroup label="MCP-Server-Tools">
                          @for (opt of mcpOptionsForMode(); track opt.value) {
                            <option
                              [value]="opt.value"
                              [selected]="effectiveTarget() === opt.value"
                              [disabled]="!opt.enabled"
                            >
                              {{ opt.label }}
                            </option>
                          }
                        </optgroup>
                      }
                    </select>
                  </z-select>
                </z-field>

                @if (activeProviderModels().length > 0) {
                  <z-field label="Modell" for="ms-model">
                    <z-select>
                      <select id="ms-model" (change)="selectedModel.set($any($event.target).value)">
                        @for (m of activeProviderModels(); track $index) {
                          <option [value]="m" [selected]="effectiveModel() === m">
                            {{ modelLabel(m) }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }
              </div>

              <div class="app-row app-row--top">
                <z-field
                  label="Stil-Hinweis (optional)"
                  for="ms-style"
                  hint="Wird vom KI-Assistenten für den Prompt-Vorschlag genutzt."
                >
                  <input
                    zInput
                    id="ms-style"
                    [value]="style()"
                    (input)="style.set($any($event.target).value)"
                    placeholder="z. B. minimalistisch, warmes Licht"
                  />
                </z-field>
                @if (mode() === 'video' || mode() === 'audio') {
                  <z-checkbox
                    [checked]="includeVoiceover()"
                    (checkedChange)="includeVoiceover.set($event)"
                  >
                    Voiceover-Skript mitvorschlagen
                  </z-checkbox>
                }
                <button
                  zBtn="secondary"
                  type="button"
                  [loading]="suggesting()"
                  [disabled]="suggesting() || generating()"
                  (click)="suggestPrompt()"
                >
                  Prompt &amp; Alt-Text aus Entwurf vorschlagen
                </button>
              </div>

              @if (suggesting()) {
                <z-alert status="info" icon="info" title="Prompt-Vorschlag wird erstellt …">
                  Läuft seit <span class="z-mono">{{ suggestElapsedSec() }}</span>&nbsp;s (der
                  KI-Worker benötigt typischerweise 10–20 Sekunden).
                </z-alert>
              }

              <z-field
                [label]="mode() === 'audio' ? 'Audio-Beschreibung oder Sprechtext' : 'Prompt'"
                for="ms-prompt"
                [hint]="
                  mode() === 'audio'
                    ? 'Text für Sprachausgabe oder Beschreibung für Soundeffekt bzw. Musik.'
                    : 'Beschreibe Motiv, Stil, Stimmung und Komposition.'
                "
              >
                <textarea
                  #promptInput
                  zInput
                  id="ms-prompt"
                  rows="3"
                  [value]="prompt()"
                  (input)="prompt.set($any($event.target).value)"
                ></textarea>
              </z-field>

              @if (mode() !== 'audio') {
                <z-field
                  label="Negativ-Prompt (optional)"
                  for="ms-negative"
                  hint="Elemente, die nicht erscheinen sollen."
                >
                  <input
                    zInput
                    id="ms-negative"
                    [value]="negativePrompt()"
                    (input)="negativePrompt.set($any($event.target).value)"
                  />
                </z-field>
              }

              <z-field
                [label]="mode() === 'audio' ? 'Beschreibung / Transkript-Hinweis' : 'Alt-Text'"
                for="ms-alt"
                [hint]="
                  mode() === 'audio'
                    ? 'Barrierefreie Kurzbeschreibung oder Transkript für Screenreader.'
                    : 'Beschreibt das Medium für Screenreader und Suchmaschinen.'
                "
              >
                <input
                  zInput
                  id="ms-alt"
                  [value]="altText()"
                  (input)="altText.set($any($event.target).value)"
                />
              </z-field>

              <div class="app-row app-row--top">
                @if (mode() === 'image' || mode() === 'video') {
                  <z-field label="Bild- / Video-Stil" for="ms-visual-preset">
                    <z-select>
                      <select
                        id="ms-visual-preset"
                        [value]="visualPreset()"
                        (change)="setVisualPreset($any($event.target).value)"
                      >
                        @for (preset of visualPresets; track preset.value) {
                          <option
                            [value]="preset.value"
                            [selected]="visualPreset() === preset.value"
                          >
                            {{ preset.label }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }

                @if (isSocialCardProvider()) {
                  <z-field label="Karten-Vorlage" for="ms-card-template">
                    <z-select>
                      <select
                        id="ms-card-template"
                        [value]="cardTemplate()"
                        (change)="cardTemplate.set($any($event.target).value)"
                      >
                        @for (tpl of socialCardTemplates; track tpl.value) {
                          <option [value]="tpl.value" [selected]="cardTemplate() === tpl.value">
                            {{ tpl.label }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }

                @if (isBrowserReelModel()) {
                  <z-field label="Chrome-Auth-Modus" for="ms-browser-auth">
                    <z-select>
                      <select
                        id="ms-browser-auth"
                        [value]="browserAuthMode()"
                        (change)="browserAuthMode.set($any($event.target).value)"
                      >
                        <option value="auto" [selected]="browserAuthMode() === 'auto'">
                          Automatisch
                        </option>
                        <option value="anonymous" [selected]="browserAuthMode() === 'anonymous'">
                          Nicht eingeloggt (öffentlich)
                        </option>
                        <option
                          value="authenticated"
                          [selected]="browserAuthMode() === 'authenticated'"
                        >
                          Eingeloggter Nutzer (Panel)
                        </option>
                      </select>
                    </z-select>
                  </z-field>
                  <z-field
                    label="Live-Chrome-Routen / URLs"
                    for="ms-browser-urls"
                    hint="Kommagetrennt, z. B. /flex, /preise oder /user/dashboard (max. 3)."
                  >
                    <input
                      zInput
                      id="ms-browser-urls"
                      [value]="browserUrls()"
                      (input)="browserUrls.set($any($event.target).value)"
                      placeholder="/flex, /changelog"
                    />
                  </z-field>
                }

                @if (mode() !== 'audio') {
                  <z-field label="Seitenverhältnis" for="ms-aspect">
                    <z-select>
                      <select
                        id="ms-aspect"
                        [value]="effectiveAspectRatio()"
                        (change)="aspectRatio.set($any($event.target).value)"
                      >
                        @for (ratio of aspectRatioOptions(); track ratio) {
                          <option [value]="ratio" [selected]="effectiveAspectRatio() === ratio">
                            {{ ratio }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }

                @if (mode() === 'video' || (mode() === 'audio' && audioMode() !== 'tts')) {
                  <z-field label="Dauer (Sekunden)" for="ms-duration" [hint]="durationHint()">
                    <input
                      zInput
                      id="ms-duration"
                      type="number"
                      min="1"
                      [max]="maxDuration()"
                      [value]="durationSeconds()"
                      (input)="updateDuration($any($event.target).value)"
                    />
                  </z-field>
                }

                @if (mode() === 'video') {
                  <button zBtn="secondary" size="sm" type="button" (click)="applyReelQuickPreset()">
                    Reel (9:16, 6s)
                  </button>
                }

                @if (mode() === 'image' && readyImages().length > 0) {
                  <z-field
                    label="Referenzbild (optional)"
                    for="ms-image-source-asset"
                    hint="Optionales Stil- oder Motiv-Referenzbild."
                  >
                    <z-select>
                      <select
                        id="ms-image-source-asset"
                        (change)="imageSourceAssetId.set($any($event.target).value)"
                      >
                        <option value="" [selected]="!imageSourceAssetId()">
                          Kein Referenzbild
                        </option>
                        @for (img of readyImages(); track img.id) {
                          <option [value]="img.id" [selected]="imageSourceAssetId() === img.id">
                            {{ img.altText || img.id }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }

                @if (mode() === 'video' && readyImages().length > 0) {
                  <z-field
                    label="Ausgangsbild (optional)"
                    for="ms-source-asset"
                    hint="Für Image-to-Video ein vorhandenes Bild wählen."
                  >
                    <z-select>
                      <select
                        id="ms-source-asset"
                        (change)="sourceAssetId.set($any($event.target).value)"
                      >
                        <option value="" [selected]="!sourceAssetId()">
                          Kein Ausgangsbild (Text-to-Video)
                        </option>
                        @for (img of readyImages(); track img.id) {
                          <option [value]="img.id" [selected]="sourceAssetId() === img.id">
                            {{ img.altText || img.id }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }
              </div>

              @if (mode() === 'audio') {
                <div class="app-row app-row--top">
                  <z-field label="Audio-Modus" for="ms-audio-mode">
                    <z-select>
                      <select
                        id="ms-audio-mode"
                        [value]="audioMode()"
                        (change)="audioMode.set($any($event.target).value)"
                      >
                        @for (opt of audioModeOptions; track opt.value) {
                          <option [value]="opt.value" [selected]="audioMode() === opt.value">
                            {{ opt.label }}
                          </option>
                        }
                      </select>
                    </z-select>
                  </z-field>

                  @if (audioMode() === 'tts' && voiceProviderId()) {
                    <z-field label="Stimme" for="ms-voice" [hint]="voicesLoadingHint()">
                      <z-select>
                        <select
                          id="ms-voice"
                          [value]="voiceId()"
                          (change)="voiceId.set($any($event.target).value)"
                        >
                          <option value="" [selected]="!voiceId()">Standardstimme</option>
                          @for (v of voiceList(); track v.id) {
                            <option [value]="v.id" [selected]="voiceId() === v.id">
                              {{ v.name }}
                              @if (v.language) {
                                ({{ v.language }})
                              }
                            </option>
                          }
                        </select>
                      </z-select>
                    </z-field>
                  }
                </div>
              }

              @if (mode() === 'video') {
                <z-disclosure
                  title="Audio / Voiceover (optional)"
                  [summary]="optionalAudioSummary()"
                  [(open)]="audioSectionOpen"
                >
                  <div class="app-form">
                    <div class="z-cluster">
                      <z-toggle
                        [checked]="audioEnabled()"
                        ariaLabelledby="ms-audio-enable-label"
                        (checkedChange)="audioEnabled.set($event)"
                      />
                      <span id="ms-audio-enable-label">Audio / Voiceover hinzufügen</span>
                    </div>

                    @if (audioEnabled()) {
                      <div class="app-row app-row--top">
                        <z-field label="Audio-Modus" for="ms-opt-audio-mode">
                          <z-select>
                            <select
                              id="ms-opt-audio-mode"
                              [value]="audioMode()"
                              (change)="audioMode.set($any($event.target).value)"
                            >
                              @for (opt of audioModeOptions; track opt.value) {
                                <option [value]="opt.value" [selected]="audioMode() === opt.value">
                                  {{ opt.label }}
                                </option>
                              }
                            </select>
                          </z-select>
                        </z-field>

                        @if (readyAudios().length > 0) {
                          <z-field
                            label="Vorhandenes Audio anhängen"
                            for="ms-attach-audio"
                            hint="Optional statt neuer Audio-Generierung."
                          >
                            <z-select>
                              <select
                                id="ms-attach-audio"
                                [value]="attachAudioAssetId()"
                                (change)="attachAudioAssetId.set($any($event.target).value)"
                              >
                                <option value="" [selected]="!attachAudioAssetId()">Keines</option>
                                @for (aud of readyAudios(); track aud.id) {
                                  <option
                                    [value]="aud.id"
                                    [selected]="attachAudioAssetId() === aud.id"
                                  >
                                    {{ aud.altText || aud.id }}
                                  </option>
                                }
                              </select>
                            </z-select>
                          </z-field>
                        }
                      </div>

                      @if (audioMode() === 'tts') {
                        <z-field
                          label="Voiceover-Skript"
                          for="ms-voiceover-script"
                          hint="Optionaler deutscher Sprechtext für das Video-Voiceover (ca. 25–38 Wörter für 12–15 s)."
                        >
                          <textarea
                            zInput
                            id="ms-voiceover-script"
                            rows="3"
                            [value]="voiceoverScript()"
                            (input)="voiceoverScript.set($any($event.target).value)"
                          ></textarea>
                        </z-field>
                      }

                      @if (audioMode() === 'tts' && voiceProviderId()) {
                        <z-field label="Stimme" for="ms-opt-voice" [hint]="voicesLoadingHint()">
                          <z-select>
                            <select
                              id="ms-opt-voice"
                              [value]="voiceId()"
                              (change)="voiceId.set($any($event.target).value)"
                            >
                              <option value="" [selected]="!voiceId()">Standardstimme</option>
                              @for (v of voiceList(); track v.id) {
                                <option [value]="v.id" [selected]="voiceId() === v.id">
                                  {{ v.name }}
                                  @if (v.language) {
                                    ({{ v.language }})
                                  }
                                </option>
                              }
                            </select>
                          </z-select>
                        </z-field>
                      }

                      @if (!ffmpegAvailable()) {
                        <z-alert
                          status="info"
                          icon="info"
                          title="Zusammenführen (Mux) nicht verfügbar"
                        >
                          ffmpeg ist auf dem Server nicht verfügbar. Audio kann separat erstellt
                          werden, das automatische Zusammenführen mit dem Video ist deaktiviert.
                        </z-alert>
                      }

                      <div class="z-cluster">
                        <z-toggle
                          [checked]="muxWithVideo() && ffmpegAvailable()"
                          [disabled]="!ffmpegAvailable()"
                          ariaLabelledby="ms-mux-label"
                          (checkedChange)="muxWithVideo.set($event)"
                        />
                        <span id="ms-mux-label">Mit Video zusammenführen (Mux)</span>
                      </div>
                    }
                  </div>
                </z-disclosure>
              }

              <div class="z-cluster">
                <button
                  zBtn="primary"
                  type="button"
                  [loading]="generating()"
                  [disabled]="generating() || quickTesting() || !canGenerate()"
                  (click)="generate()"
                >
                  {{ generateButtonLabel() }}
                </button>
                @if (mode() === 'image') {
                  <button
                    zBtn="secondary"
                    type="button"
                    [loading]="quickTesting()"
                    [disabled]="quickTesting() || generating() || !canQuickTestImage()"
                    (click)="quickTestImage()"
                  >
                    Schnelltest-Bild
                  </button>
                }
              </div>
            </div>
          }
          <div
            class="ms-dropzone"
            [class.ms-dropzone--active]="dragActive()"
            [class.ms-dropzone--uploading]="uploading()"
            [class.ms-dropzone--error]="uploadFeedback()?.kind === 'error'"
            [attr.data-drag-active]="dragActive() ? 'true' : null"
            [attr.aria-busy]="uploading() ? 'true' : null"
            role="region"
            aria-label="Mediendatei hochladen oder hier ablegen"
            (dragenter)="onDragEnter($event)"
            (dragover)="onDragOver($event)"
            (dragleave)="onDragLeave($event)"
            (drop)="onDrop($event)"
          >
            <div class="ms-dropzone-row">
              <z-icon
                class="ms-dropzone-icon"
                [name]="dragActive() ? 'cloud_upload' : 'upload_file'"
                size="md"
                aria-hidden="true"
              />
              <button
                zBtn="secondary"
                type="button"
                [loading]="uploading()"
                [disabled]="uploading()"
                aria-describedby="ms-upload-hint"
                (click)="fileInput.click()"
              >
                Datei hochladen
              </button>
              <span id="ms-upload-hint" class="app-text ms-dropzone-hint">
                @if (dragActive()) {
                  <strong>Datei jetzt ablegen, um sie hochzuladen</strong>
                } @else {
                  oder Bild-, Video- bzw. Audiodatei hierher ziehen
                }
              </span>
            </div>
            <p
              class="app-text ms-dropzone-status"
              [class.z-visually-hidden]="!dropzoneStatusText()"
              role="status"
              aria-live="polite"
              aria-atomic="true"
            >
              {{ dropzoneStatusText() }}
            </p>
            <input
              #fileInput
              type="file"
              hidden
              accept="image/*,video/*,audio/*"
              aria-label="Mediendatei auswählen"
              (change)="uploadFile($any($event.target))"
            />
          </div>
        }

        <section class="app-content" aria-labelledby="ms-gallery-heading">
          <div class="app-row">
            <h3 #galleryHeading id="ms-gallery-heading" tabindex="-1" class="app-subheading">
              Medien-Galerie
            </h3>
            @if (selectedCount() > 0) {
              <z-badge status="info">{{ selectedCount() }} ausgewählt für Post</z-badge>
            } @else {
              <z-badge status="neutral">0 ausgewählt</z-badge>
            }
            @if (hasPendingAssets()) {
              <z-badge status="info" dot>{{
                liveStreamActive()
                  ? 'Erstellung läuft (Live-Stream aktiv)'
                  : 'Erstellung läuft (aktualisiert automatisch)'
              }}</z-badge>
            }
            <button
              zBtn="ghost"
              size="sm"
              type="button"
              [loading]="mediaRes.isLoading()"
              (click)="reloadMedia()"
            >
              Aktualisieren
            </button>
          </div>
          <p class="app-text z-subtle">
            Hinweis: Das erste fertige Medium wird für die Veröffentlichung automatisch ausgewählt.
            Über „Für Post verwenden“ kannst du die Auswahl jederzeit anpassen.
          </p>
          <p class="z-visually-hidden" role="status" aria-live="polite" aria-atomic="true">
            {{ statusAnnouncement() }}
          </p>
          <p
            class="z-visually-hidden ms-selection-announcement"
            role="status"
            aria-live="polite"
            aria-atomic="true"
          >
            {{ selectionAnnouncement() }}
          </p>

          @if (mediaRes.error()) {
            <app-load-error
              [error]="mediaRes.error()"
              title="Medien konnten nicht geladen werden"
              (retry)="mediaRes.reload()"
            />
          } @else if (mediaRes.isLoading() && !mediaRes.hasValue()) {
            <app-loading label="Medien werden geladen" [rows]="2" />
          } @else if (assets().length === 0) {
            <z-empty-state title="Noch keine Medien">
              Erzeuge ein Bild, Video oder optionales Audio oder lade eine Datei hoch.
            </z-empty-state>
          } @else {
            <div class="ms-gallery">
              @for (a of assets(); track a.id; let idx = $index) {
                <article
                  class="ms-card"
                  [class.ms-card--selected]="a.status === 'ready' && a.selected"
                  [attr.aria-label]="cardLabel(a)"
                >
                  <div class="ms-preview">
                    @if (a.status === 'ready') {
                      @if (a.kind === 'image') {
                        @if (isImageFailed(a.id)) {
                          <div
                            class="ms-broken-image"
                            role="img"
                            aria-label="Bilddatei nicht mehr verfügbar"
                          >
                            <z-icon name="broken_image" aria-hidden="true" />
                            <span class="app-text">Bilddatei nicht mehr verfügbar</span>
                          </div>
                        } @else {
                          <img
                            [src]="mediaUrl(a.id)"
                            [alt]="a.altText || 'Generiertes Bild ohne Alt-Text'"
                            loading="lazy"
                            (error)="markImageFailed(a.id)"
                          />
                        }
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          [attr.aria-label]="zoomLabel(a)"
                          (click)="openLightbox(a, $event)"
                        >
                          Vergrößern
                        </button>
                      } @else if (a.kind === 'video') {
                        <video
                          controls
                          playsinline
                          preload="metadata"
                          [src]="mediaUrl(a.id)"
                          [attr.aria-label]="a.altText || 'Generiertes Video'"
                        ></video>
                      } @else {
                        <audio
                          controls
                          preload="metadata"
                          [src]="mediaUrl(a.id)"
                          [attr.aria-label]="a.altText || 'Generiertes Audio'"
                        ></audio>
                      }
                    } @else if (a.status === 'queued' || a.status === 'generating') {
                      @let pct = progressPct(a);
                      <div class="ms-pending">
                        <div class="ms-pending-row">
                          <z-spinner size="sm" />
                          <span
                            ><strong>{{ stageLabel(a) }}</strong></span
                          >
                          @if (latestAttempt(a); as attempt) {
                            <z-badge status="neutral">Versuch {{ attempt }}</z-badge>
                          }
                        </div>
                        <div class="ms-progress">
                          @if (pct !== null) {
                            <div
                              class="ms-progress-track"
                              role="progressbar"
                              aria-valuemin="0"
                              aria-valuemax="100"
                              [attr.aria-valuenow]="pct"
                              [attr.aria-valuetext]="progressValueText(a, pct)"
                              [attr.aria-label]="progressLabel(a)"
                            >
                              <div class="ms-progress-fill" [style.inline-size.%]="pct"></div>
                            </div>
                            <div class="ms-progress-meta">
                              <span class="z-mono z-subtle">{{ pct }}&nbsp;%</span>
                              <span class="z-mono z-subtle">
                                Läuft seit {{ elapsedSeconds(a) }}&nbsp;s
                              </span>
                            </div>
                          } @else {
                            <div
                              class="ms-progress-track"
                              role="progressbar"
                              aria-valuemin="0"
                              aria-valuemax="100"
                              [attr.aria-valuetext]="progressValueText(a, null)"
                              [attr.aria-label]="progressLabel(a)"
                            >
                              <div class="ms-progress-fill ms-progress-fill--indeterminate"></div>
                            </div>
                            <span class="z-mono z-subtle">
                              Läuft seit {{ elapsedSeconds(a) }}&nbsp;s
                            </span>
                          }
                        </div>
                        @if (latestEventMessage(a); as msg) {
                          <span class="z-subtle">{{ msg }}</span>
                        }
                      </div>
                    } @else {
                      @let hint = errorHint(a.error);
                      <z-alert status="danger" icon="error" title="Erstellung fehlgeschlagen">
                        <div class="ms-error-stack">
                          <span>{{
                            a.error || 'Unbekannter Fehler bei der Medienerzeugung.'
                          }}</span>
                          @if (hint) {
                            <span class="ms-error-hint">{{ hint.message }}</span>
                          }
                        </div>
                        @if (hint?.linkToSettings) {
                          <a zAlertAction zBtn="secondary" size="sm" routerLink="/media-ai"
                            >Zu Medien-KI &amp; MCP</a
                          >
                        }
                      </z-alert>
                    }
                  </div>

                  <div class="z-cluster">
                    <z-badge [status]="statusBadge(a.status).badge" dot>{{
                      statusBadge(a.status).label
                    }}</z-badge>
                    @if (a.status === 'ready') {
                      @if (a.selected) {
                        <z-badge status="success" dot>Wird mitgesendet</z-badge>
                      } @else {
                        <z-badge status="neutral">Nicht ausgewählt</z-badge>
                      }
                    }
                    <z-badge status="neutral">{{ kindLabel(a.kind) }}</z-badge>
                    <z-badge status="neutral">{{ sourceLabel(a.source) }}</z-badge>
                    @if (aspectRatioLabel(a); as ratio) {
                      <z-badge status="neutral" data-testid="ms-aspect-badge">{{ ratio }}</z-badge>
                    }
                    @if (a.costHint) {
                      <z-badge status="info">{{ a.costHint }}</z-badge>
                    }
                    @if (isMissingAltText(a)) {
                      <z-badge status="warning" dot>Alt-Text fehlt</z-badge>
                    }
                  </div>

                  <p class="app-text z-subtle">
                    <span class="z-mono">{{ originText(a) }}</span>
                    @if (a.sizeBytes > 0) {
                      · {{ fileSize(a.sizeBytes) }}
                    }
                    @if (a.width && a.height) {
                      · {{ a.width }}×{{ a.height }}
                    }
                    @if (a.durationMs) {
                      · {{ duration(a.durationMs) }}
                    }
                  </p>

                  @if (a.kind === 'video' || a.kind === 'audio') {
                    @if (a.transcript) {
                      <p class="app-text z-muted">Transkript: {{ a.transcript }}</p>
                    } @else {
                      <p class="app-text z-subtle">
                        Hinweis: Ergänze für Barrierefreiheit ein Transkript oder Untertitel.
                      </p>
                    }
                  }

                  @if ((a.events ?? []).length > 0 || a.error) {
                    <z-disclosure
                      title="Generierungs-Protokoll"
                      [summary]="logSummary(a)"
                      [open]="
                        a.status === 'queued' || a.status === 'generating' || a.status === 'failed'
                      "
                    >
                      <div class="app-content">
                        @if ((a.events ?? []).length > 0) {
                          <ul class="ms-log-list">
                            @for (ev of a.events ?? []; track $index) {
                              <li
                                class="ms-log-item"
                                [class.ms-log-item--error]="ev.level === 'error'"
                              >
                                <div class="z-cluster">
                                  <span class="z-mono z-subtle">{{ dateTime(ev.timestamp) }}</span>
                                  <z-badge status="neutral">{{ stageName(ev.stage) }}</z-badge>
                                  @if (ev.durationMs) {
                                    <span class="z-mono z-subtle">{{
                                      formatMs(ev.durationMs)
                                    }}</span>
                                  }
                                </div>
                                <span>{{ ev.message }}</span>
                              </li>
                            }
                          </ul>
                        } @else if (a.error) {
                          <p class="app-text z-subtle">{{ a.error }}</p>
                        }
                        <div>
                          <button zBtn="ghost" size="sm" type="button" (click)="copyAssetLog(a)">
                            Protokoll kopieren
                          </button>
                        </div>
                      </div>
                    </z-disclosure>
                  }

                  @if (canEdit()) {
                    <z-field label="Alt-Text" [for]="'ms-alt-' + a.id">
                      <input
                        zInput
                        [id]="'ms-alt-' + a.id"
                        [value]="altDraft(a)"
                        (input)="setAltDraft(a.id, $any($event.target).value)"
                      />
                    </z-field>
                    <div class="ms-card-actions">
                      <button
                        zBtn="secondary"
                        size="sm"
                        type="button"
                        [disabled]="!altDirty(a) || savingAltId() !== null"
                        [loading]="savingAltId() === a.id"
                        (click)="saveAltText(a)"
                      >
                        Alt-Text speichern
                      </button>
                      @if (canApplyPromptAsAlt(a)) {
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          [disabled]="savingAltId() !== null"
                          (click)="applyPromptAsAlt(a)"
                        >
                          Alt-Text aus Prompt übernehmen
                        </button>
                      }
                      <span
                        class="ms-toggle-wrap"
                        [attr.aria-busy]="togglingId() === a.id ? 'true' : null"
                      >
                        <z-checkbox
                          [checked]="a.selected"
                          [disabled]="togglingId() !== null"
                          [ariaLabel]="selectCheckboxLabel(a)"
                          (checkedChange)="toggleSelected(a, $event)"
                        >
                          Für Post verwenden
                        </z-checkbox>
                        @if (togglingId() === a.id) {
                          <span class="app-text ms-toggle-hint">Wird aktualisiert …</span>
                        }
                      </span>
                    </div>
                    <div class="ms-card-actions">
                      @if (a.status === 'failed') {
                        <button zBtn="secondary" size="sm" type="button" (click)="retryAsset(a)">
                          Erneut versuchen
                        </button>
                      }
                      @if (a.kind === 'image' && a.status === 'ready') {
                        <button zBtn="ghost" size="sm" type="button" (click)="animateFromImage(a)">
                          Aus Bild animieren (Image-to-Video)
                        </button>
                      }
                      @if (assets().length >= 2) {
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          [attr.aria-label]="moveLabel(a, 'up')"
                          [disabled]="idx === 0 || reordering()"
                          (click)="moveAsset(idx, -1)"
                        >
                          Nach oben
                        </button>
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          [attr.aria-label]="moveLabel(a, 'down')"
                          [disabled]="idx === assets().length - 1 || reordering()"
                          (click)="moveAsset(idx, 1)"
                        >
                          Nach unten
                        </button>
                      }
                      <button
                        zBtn="ghost"
                        size="sm"
                        type="button"
                        [disabled]="deletingId() !== null"
                        [loading]="deletingId() === a.id"
                        (click)="confirmDelete(a)"
                      >
                        Löschen
                      </button>
                    </div>
                    @if (a.kind === 'video' && a.status === 'ready' && ffmpegAvailable()) {
                      <app-media-voiceover-panel
                        [assetId]="a.id"
                        [voices]="voiceList()"
                        [defaultVoiceId]="a.voiceId || defaultVoiceoverVoiceId()"
                        [defaultScript]="a.transcript || voiceoverScript()"
                        [busy]="voiceoveringId() === a.id"
                        [disabled]="voiceoveringId() !== null && voiceoveringId() !== a.id"
                        [feedback]="voiceoverFeedback()[a.id] ?? null"
                        (panelOpened)="onVoiceoverPanelOpened()"
                        (submitVoiceover)="addVoiceoverToVideo($event)"
                      />
                    }
                    @if (
                      a.kind === 'video' &&
                      a.status === 'ready' &&
                      ffmpegAvailable() &&
                      readyAudios().length > 0
                    ) {
                      <div class="ms-mux-row">
                        <z-field label="Audio zum Zusammenführen" [for]="'ms-mux-audio-' + a.id">
                          <z-select>
                            <select
                              [id]="'ms-mux-audio-' + a.id"
                              [value]="selectedMuxAudio(a.id)"
                              (change)="setMuxAudio(a.id, $any($event.target).value)"
                            >
                              @for (aud of readyAudios(); track aud.id) {
                                <option
                                  [value]="aud.id"
                                  [selected]="selectedMuxAudio(a.id) === aud.id"
                                >
                                  {{ aud.altText || aud.id }}
                                </option>
                              }
                            </select>
                          </z-select>
                        </z-field>
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          [loading]="muxingId() === a.id"
                          [disabled]="muxingId() !== null || !selectedMuxAudio(a.id)"
                          (click)="muxVideoWithAudio(a)"
                        >
                          Mit Audio zusammenführen
                        </button>
                      </div>
                    }
                  } @else {
                    <p class="app-text"><strong>Alt-Text:</strong> {{ a.altText || '–' }}</p>
                    @if (a.status !== 'ready' && a.selected) {
                      <z-badge status="success" dot>Für Post ausgewählt</z-badge>
                    }
                  }
                </article>
              }
            </div>
          }
        </section>
      </div>
    </z-panel>

    @if (lightboxAsset(); as lb) {
      <!-- Keyboard Escape/Tab is handled by the guarded document keydown listener. -->
      <!-- eslint-disable-next-line @angular-eslint/template/click-events-have-key-events -->
      <div
        #lightboxEl
        class="ms-lightbox"
        role="dialog"
        aria-modal="true"
        aria-labelledby="ms-lightbox-title"
        data-testid="ms-lightbox"
        (click)="onLightboxBackdropClick($event)"
      >
        <div class="ms-lightbox-dialog">
          <div class="ms-lightbox-head">
            <h3 id="ms-lightbox-title" class="app-subheading">Bildvorschau</h3>
            <button
              #lightboxCloseBtn
              zBtn="ghost"
              size="sm"
              type="button"
              aria-label="Bildvorschau schließen"
              (click)="closeLightbox()"
            >
              Schließen
            </button>
          </div>
          <div class="ms-lightbox-media">
            @if (isImageFailed(lb.id)) {
              <div class="ms-broken-image" role="img" aria-label="Bilddatei nicht mehr verfügbar">
                <z-icon name="broken_image" aria-hidden="true" />
                <span class="app-text">Bilddatei nicht mehr verfügbar</span>
              </div>
            } @else {
              <img
                [src]="mediaUrl(lb.id)"
                [alt]="lb.altText || 'Generiertes Bild ohne Alt-Text'"
                (error)="markImageFailed(lb.id)"
              />
            }
          </div>
          <div class="z-cluster">
            @if (aspectRatioLabel(lb); as ratio) {
              <z-badge status="neutral" data-testid="ms-lightbox-aspect">{{ ratio }}</z-badge>
            }
            @if (lb.width && lb.height) {
              <z-badge status="neutral">{{ lb.width }}×{{ lb.height }} px</z-badge>
            }
            @if (lb.mimeType) {
              <z-badge status="neutral">{{ lb.mimeType }}</z-badge>
            }
            @if (lb.sizeBytes > 0) {
              <z-badge status="neutral">{{ fileSize(lb.sizeBytes) }}</z-badge>
            }
          </div>
          <p class="app-text"><strong>Alt-Text:</strong> {{ lb.altText || '–' }}</p>
        </div>
      </div>
    }
  `,
})
export class MediaStudio {
  private readonly api = inject(Api);
  private readonly http = inject(ApiClient);
  private readonly dialog = inject(ZDialog);
  private readonly injector = inject(Injector);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);
  private readonly destroyRef = inject(DestroyRef);

  readonly draftId = input.required<string>();
  /** Emitted after media mutations so the draft editor can reload server validation. */
  readonly mediaChanged = output<void>();
  private readonly promptInput = viewChild<ElementRef<HTMLTextAreaElement>>('promptInput');
  private readonly lightboxCloseBtn = viewChild('lightboxCloseBtn', {
    read: ElementRef<HTMLButtonElement>,
  });
  private readonly galleryHeading = viewChild('galleryHeading', {
    read: ElementRef<HTMLElement>,
  });
  private readonly lightboxEl = viewChild('lightboxEl', {
    read: ElementRef<HTMLElement>,
  });
  private lightboxTrigger: HTMLElement | null = null;

  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  protected readonly mode = signal<StudioMode>('image');
  protected readonly defaultAspectRatios = DEFAULT_ASPECT_RATIOS;
  protected readonly socialCardTemplates = SOCIAL_CARD_TEMPLATES;
  protected readonly visualPresets = VISUAL_PRESETS;
  protected readonly cardTemplate = signal('spotlight');
  protected readonly browserAuthMode = signal('auto');
  protected readonly browserUrls = signal('');
  protected readonly visualPreset = signal<VisualRealismPreset>('photorealistic');
  private visualPresetOverridden = false;
  protected readonly targetValue = signal('');
  protected readonly selectedModel = signal('');
  protected readonly style = signal('');
  protected readonly prompt = signal('');
  protected readonly negativePrompt = signal('');
  protected readonly altText = signal('');
  protected readonly aspectRatio = signal('16:9');
  protected readonly durationSeconds = signal(5);
  protected readonly includeVoiceover = signal(false);
  protected readonly sourceAssetId = signal('');
  protected readonly imageSourceAssetId = signal('');

  // Reel & Flow (2-Stufen) form state
  protected readonly flowKeyframeProvider = signal('');
  protected readonly flowVideoProvider = signal('');
  protected readonly flowVisualPreset = signal<VisualRealismPreset>('reel-cinematic');
  protected readonly flowReelMode = signal(true);
  protected readonly flowImagePrompt = signal('');
  protected readonly flowVideoPrompt = signal('');
  protected readonly flowNegativePrompt = signal('');
  protected readonly flowAltText = signal('');
  protected readonly flowImageModel = signal('');
  protected readonly flowVideoModel = signal('');
  protected readonly flowAspectRatio = signal('9:16');
  protected readonly flowDurationSeconds = signal(6);
  protected readonly flowReferenceAssetId = signal('');
  protected readonly flowGenerateAudio = signal(true);
  protected readonly flowVoiceoverEnabled = signal(false);
  protected readonly flowVoiceoverScript = signal('');
  protected readonly flowVoiceId = signal('');
  protected readonly startingFlow = signal(false);

  // Optional audio section — collapsed and disabled by default!
  protected readonly audioSectionOpen = signal(false);
  protected readonly audioEnabled = signal(false);
  protected readonly audioMode = signal<Exclude<MediaAudioMode, 'none'>>('tts');
  protected readonly voiceoverScript = signal('');
  protected readonly voiceId = signal('');
  protected readonly attachAudioAssetId = signal('');
  protected readonly muxWithVideo = signal(false);

  protected readonly audioModeOptions: { value: Exclude<MediaAudioMode, 'none'>; label: string }[] =
    [
      { value: 'tts', label: AUDIO_MODE_LABEL.tts },
      { value: 'sfx', label: AUDIO_MODE_LABEL.sfx },
      { value: 'music', label: AUDIO_MODE_LABEL.music },
    ];

  // Busy guards
  protected readonly suggesting = signal(false);
  protected readonly generating = signal(false);
  protected readonly quickTesting = signal(false);
  protected readonly uploading = signal(false);
  protected readonly dragActive = signal(false);
  protected readonly uploadFeedback = signal<{
    kind: 'info' | 'success' | 'error';
    text: string;
  } | null>(null);
  protected readonly savingAltId = signal<string | null>(null);
  protected readonly togglingId = signal<string | null>(null);
  protected readonly deletingId = signal<string | null>(null);
  protected readonly reordering = signal(false);
  protected readonly muxingId = signal<string | null>(null);
  protected readonly voiceoveringId = signal<string | null>(null);
  protected readonly voiceoverFeedback = signal<Record<string, VoiceoverFeedback>>({});
  private readonly voiceoverPanelActivated = signal(false);
  protected readonly liveStreamActive = signal(false);
  private readonly statusMessage = signal('');
  protected readonly selectionAnnouncement = signal('');

  // Per-asset inline Alt-Text drafts and standalone mux audio selections
  private readonly altDrafts = signal<Record<string, string>>({});
  private readonly muxAudioSelections = signal<Record<string, string>>({});
  protected readonly failedImageIds = signal<Set<string>>(new Set());
  protected readonly lightboxAssetId = signal<string | null>(null);
  protected readonly lightboxAsset = computed<MediaAsset | null>(() => {
    const id = this.lightboxAssetId();
    if (!id) {
      return null;
    }
    return this.assets().find((a) => a.id === id) ?? null;
  });

  private dragDepth = 0;
  private lastPendingCount = 0;
  private pollTimer: ReturnType<typeof setTimeout> | null = null;
  private sseReloadTimer: ReturnType<typeof setTimeout> | null = null;
  private eventSource: EventSource | null = null;
  private sseFailed = false;
  private tickTimer: ReturnType<typeof setInterval> | null = null;
  private suggestTimer: ReturnType<typeof setInterval> | null = null;
  protected readonly nowTick = signal(Date.now());
  protected readonly suggestElapsedSec = signal(0);
  protected readonly dateTime = formatDateTime;
  private destroyed = false;

  protected readonly caps = resource({
    loader: ({ abortSignal }) => this.api.mediaCapabilities(abortSignal),
  });

  protected readonly googleRes = resource({
    loader: ({ abortSignal }) => this.api.googleOAuthStatus(abortSignal),
  });

  protected readonly googleStatus = computed<GoogleOAuthStatus | null>(
    () => resourceValue(this.googleRes) ?? null,
  );

  protected readonly flowImageProviders = computed<MediaProviderInfo[]>(() =>
    (resourceValue(this.caps)?.providers ?? []).filter((p) => p.kinds.includes('image')),
  );

  protected readonly flowVideoProviders = computed<MediaProviderInfo[]>(() =>
    (resourceValue(this.caps)?.providers ?? []).filter((p) => p.kinds.includes('video')),
  );

  protected readonly effectiveFlowKeyframeProvider = computed(() => {
    const current = this.flowKeyframeProvider();
    if (current) {
      return current;
    }
    if (this.googleStatus()?.connected) {
      return 'gemini';
    }
    const imgProviders = this.flowImageProviders();
    const agy = imgProviders.find((p) => p.id === 'antigravity' && p.enabled && p.configured);
    if (agy) {
      return 'antigravity';
    }
    const firstReady = imgProviders.find((p) => p.enabled && p.configured);
    if (firstReady) {
      return firstReady.id;
    }
    return imgProviders[0]?.id ?? 'gemini';
  });

  protected readonly effectiveFlowVideoProvider = computed(() => {
    const current = this.flowVideoProvider();
    if (current) {
      return current;
    }
    if (this.googleStatus()?.connected) {
      return 'gemini';
    }
    const vidProviders = this.flowVideoProviders();
    const firstReady = vidProviders.find(
      (p) => p.enabled && p.configured && (p.id !== 'gemini' || !this.googleRes.hasValue()),
    );
    if (firstReady) {
      return firstReady.id;
    }
    return vidProviders[0]?.id ?? 'gemini';
  });

  protected readonly flowImageModelOptions = computed<string[]>(() => {
    const providerId = this.effectiveFlowKeyframeProvider();
    if (providerId && providerId !== 'gemini') {
      const prov = this.flowImageProviders().find((p) => p.id === providerId);
      const models = providerModels(prov?.models, 'image');
      if (models.length > 0) {
        return models;
      }
    }
    const models = this.googleStatus()?.models?.image ?? [];
    return models.length > 0 ? models : DEFAULT_NANO_BANANA_MODELS;
  });

  protected readonly flowVideoModelOptions = computed<string[]>(() => {
    const providerId = this.effectiveFlowVideoProvider();
    if (providerId && providerId !== 'gemini') {
      const prov = this.flowVideoProviders().find((p) => p.id === providerId);
      const models = providerModels(prov?.models, 'video');
      if (models.length > 0) {
        return models;
      }
    }
    const models = this.googleStatus()?.models?.video ?? [];
    return models.length > 0 ? models : DEFAULT_VEO_MODELS;
  });

  protected readonly effectiveFlowImageModel = computed(() => {
    const opts = this.flowImageModelOptions();
    const current = this.flowImageModel();
    return opts.includes(current) ? current : (opts[0] ?? '');
  });

  protected readonly effectiveFlowVideoModel = computed(() => {
    const opts = this.flowVideoModelOptions();
    const current = this.flowVideoModel();
    return opts.includes(current) ? current : (opts[0] ?? '');
  });

  private isFlowProviderReady(providerId: string, kind: 'image' | 'video'): boolean {
    if (!providerId) {
      return false;
    }
    if (providerId === 'gemini') {
      if (this.googleRes.hasValue()) {
        return Boolean(this.googleStatus()?.connected);
      }
      const gem = (resourceValue(this.caps)?.providers ?? []).find((p) => p.id === 'gemini');
      return gem ? gem.enabled && gem.configured : true;
    }
    const list = kind === 'image' ? this.flowImageProviders() : this.flowVideoProviders();
    const prov = list.find((p) => p.id === providerId);
    return Boolean(prov && prov.enabled && prov.configured);
  }

  protected readonly canStartGoogleFlow = computed(
    () =>
      this.flowImagePrompt().trim().length > 0 &&
      this.flowVideoPrompt().trim().length > 0 &&
      this.isFlowProviderReady(this.effectiveFlowKeyframeProvider(), 'image') &&
      this.isFlowProviderReady(this.effectiveFlowVideoProvider(), 'video'),
  );

  protected readonly mediaRes = resource({
    params: () => this.draftId(),
    loader: ({ params, abortSignal }) => this.api.draftMedia(params, abortSignal),
  });

  protected readonly assets = computed<MediaAsset[]>(() => {
    const items = resourceValue(this.mediaRes)?.items ?? [];
    return [...items].sort((a, b) =>
      a.sortOrder !== b.sortOrder
        ? a.sortOrder - b.sortOrder
        : a.createdAt.localeCompare(b.createdAt),
    );
  });

  protected readonly selectedCount = computed(() => this.assets().filter((a) => a.selected).length);

  protected readonly pendingCount = computed(
    () => this.assets().filter((a) => a.status === 'queued' || a.status === 'generating').length,
  );

  protected readonly hasPendingAssets = computed(() => this.pendingCount() > 0);

  protected readonly statusAnnouncement = computed(() => {
    const pending = this.pendingCount();
    if (pending > 0) {
      return `${pending} ${pending === 1 ? 'Medium wird' : 'Medien werden'} derzeit erstellt.`;
    }
    return this.statusMessage();
  });

  protected readonly dropzoneStatusText = computed(() => {
    if (this.dragActive()) {
      return 'Ablegebereich aktiv – Bild-, Video- oder Audiodatei ablegen.';
    }
    return this.uploadFeedback()?.text ?? '';
  });

  protected readonly ffmpegAvailable = computed(
    () => resourceValue(this.caps)?.ffmpegAvailable ?? false,
  );

  protected readonly providersForMode = computed<MediaProviderInfo[]>(() => {
    const kind = this.mode();
    if (kind === 'google-flow') {
      return [];
    }
    return (resourceValue(this.caps)?.providers ?? []).filter((p) => p.kinds.includes(kind));
  });

  protected readonly mcpOptionsForMode = computed(() => {
    const kind = this.mode();
    if (kind === 'google-flow') {
      return [];
    }
    const servers: MCPServerStatus[] = resourceValue(this.caps)?.mcpServers ?? [];
    const options: { value: string; label: string; enabled: boolean }[] = [];
    for (const s of servers) {
      for (const t of s.tools ?? []) {
        if (t.kind === kind && t.allowed) {
          options.push({
            value: `mcp:${s.id}:${t.name}`,
            label: `${s.name}: ${t.name} (MCP)${!s.enabled ? ' (deaktiviert)' : ''}`,
            enabled: s.enabled,
          });
        }
      }
    }
    return options;
  });

  protected readonly effectiveTarget = computed(() => {
    const current = this.targetValue();
    const parsed = parseTarget(current);
    if (parsed?.type === 'provider') {
      const ok = this.providersForMode().some(
        (p) => p.id === parsed.providerId && p.enabled && p.configured,
      );
      if (ok) {
        return current;
      }
    }
    if (parsed?.type === 'mcp') {
      const ok = this.mcpOptionsForMode().some((o) => o.value === current && o.enabled);
      if (ok) {
        return current;
      }
    }
    const firstProv = this.providersForMode().find((p) => p.enabled && p.configured);
    if (firstProv) {
      return `provider:${firstProv.id}`;
    }
    const firstMcp = this.mcpOptionsForMode().find((o) => o.enabled);
    return firstMcp ? firstMcp.value : '';
  });

  protected readonly hasAnyTarget = computed(() => this.effectiveTarget() !== '');

  protected readonly activeProvider = computed<MediaProviderInfo | null>(() => {
    const parsed = parseTarget(this.effectiveTarget());
    if (parsed?.type !== 'provider') {
      return null;
    }
    return this.providersForMode().find((p) => p.id === parsed.providerId) ?? null;
  });

  protected readonly targetHint = computed(() => {
    const parsed = parseTarget(this.effectiveTarget());
    if (parsed?.type === 'mcp') {
      return `MCP-Tool „${parsed.mcpTool}“ auf Server „${parsed.mcpServerId}“.`;
    }
    const prov = this.activeProvider();
    if (prov?.allowPrivate) {
      return 'Hinweis: Dieser Provider erlaubt private/lokale Adressen.';
    }
    return 'Direkt-Provider oder erlaubtes MCP-Tool für diesen Modus.';
  });

  protected readonly activeProviderModels = computed(() => {
    const prov = this.activeProvider();
    if (!prov) {
      return [];
    }
    return providerModels(prov.models, this.mode());
  });

  protected readonly effectiveModel = computed(() => {
    const models = this.activeProviderModels();
    if (models.length === 0) {
      return '';
    }
    const current = this.selectedModel();
    return models.includes(current) ? current : models[0];
  });

  protected readonly isSocialCardProvider = computed(
    () =>
      (this.mode() === 'image' || this.mode() === 'video') &&
      this.activeProvider()?.id === 'social-card',
  );

  protected readonly isBrowserReelModel = computed(
    () =>
      this.mode() === 'video' &&
      this.activeProvider()?.id === 'social-card' &&
      this.effectiveModel() === 'zenit-browser-reel-v1',
  );

  protected modelLabel(model: string): string {
    switch (model) {
      case 'zenit-card-v1':
        return 'Zenit Social-Card (zenit-card-v1)';
      case 'zenit-reel-v1':
        return 'Zenit Motion Reel 9:16 (zenit-reel-v1)';
      case 'zenit-browser-reel-v1':
        return 'Zenit Live-Chrome Reel 9:16 (zenit-browser-reel-v1)';
      default:
        return model;
    }
  }

  protected readonly aspectRatioOptions = computed(() => {
    const ratios = this.activeProvider()?.aspectRatios ?? [];
    if (ratios.length > 0) {
      return ratios;
    }
    if (this.isSocialCardProvider()) {
      return SOCIAL_CARD_ASPECT_RATIOS;
    }
    return DEFAULT_ASPECT_RATIOS;
  });

  protected readonly effectiveAspectRatio = computed(() => {
    const options = this.aspectRatioOptions();
    const cur = this.aspectRatio();
    if (options.includes(cur)) {
      return cur;
    }
    return options[0] ?? '16:9';
  });

  protected readonly maxDuration = computed(() => {
    const max = this.activeProvider()?.maxDurationSeconds ?? 0;
    return max > 0 ? max : 30;
  });

  protected readonly durationHint = computed(() => `Maximal ${this.maxDuration()}\u00a0Sekunden.`);

  protected readonly readyImages = computed(() =>
    this.assets().filter((a) => a.kind === 'image' && a.status === 'ready'),
  );

  protected readonly readyAudios = computed(() =>
    this.assets().filter((a) => a.kind === 'audio' && a.status === 'ready'),
  );

  protected readonly sourceAsset = computed(() => {
    const id = this.sourceAssetId();
    return id ? (this.assets().find((a) => a.id === id) ?? null) : null;
  });

  /** Voice-capable provider id for loading TTS voices lazily. */
  protected readonly voiceProviderId = computed<string | undefined>(() => {
    const mode = this.mode();
    const needsVoices =
      (mode === 'audio' && this.audioMode() === 'tts') ||
      (mode === 'video' && this.audioEnabled() && this.audioMode() === 'tts') ||
      (mode === 'google-flow' && this.flowVoiceoverEnabled()) ||
      this.voiceoverPanelActivated();
    if (!needsVoices) {
      return undefined;
    }
    if (mode === 'audio') {
      const active = this.activeProvider();
      if (active?.supportsVoices && active.enabled && active.configured) {
        return active.id;
      }
    }
    const providers = resourceValue(this.caps)?.providers ?? [];
    const piper = providers.find(
      (p) => p.id === 'piper' && p.supportsVoices && p.enabled && p.configured,
    );
    if (piper) {
      return piper.id;
    }
    const active = this.activeProvider();
    if (active?.supportsVoices && active.enabled && active.configured) {
      return active.id;
    }
    const audioProv = providers.find((p) => p.supportsVoices && p.enabled && p.configured);
    return audioProv?.id;
  });

  protected readonly defaultVoiceoverVoiceId = computed(() => {
    const voices = this.voiceList();
    if (voices.some((v) => v.id === DEFAULT_PIPER_VOICE_ID)) {
      return DEFAULT_PIPER_VOICE_ID;
    }
    return this.voiceId() || DEFAULT_PIPER_VOICE_ID;
  });

  protected readonly voicesRes = resource({
    params: () => this.voiceProviderId(),
    loader: ({ params, abortSignal }) => this.api.mediaProviderVoices(params, abortSignal),
  });

  protected readonly voiceList = computed<MediaVoice[]>(
    () => resourceValue(this.voicesRes)?.voices ?? [],
  );

  protected readonly voicesLoadingHint = computed(() => {
    if (this.voicesRes.isLoading()) {
      return 'Stimmen werden geladen…';
    }
    if (this.voicesRes.error()) {
      return 'Stimmen konnten nicht geladen werden.';
    }
    return '';
  });

  protected readonly optionalAudioSummary = computed(() => {
    if (!this.audioEnabled()) {
      return 'Deaktiviert (optional)';
    }
    const parts = [AUDIO_MODE_LABEL[this.audioMode()]];
    if (this.muxWithVideo() && this.ffmpegAvailable()) {
      parts.push('Mux aktiv');
    }
    return parts.join(', ');
  });

  protected readonly canGenerate = computed(
    () => this.hasAnyTarget() && this.prompt().trim().length > 0,
  );

  protected readonly quickTestImageProvider = computed<MediaProviderInfo | null>(
    () =>
      (resourceValue(this.caps)?.providers ?? []).find(
        (p) => p.enabled && p.configured && p.kinds.includes('image'),
      ) ?? null,
  );

  protected readonly canQuickTestImage = computed(() => this.quickTestImageProvider() !== null);

  protected readonly generateButtonLabel = computed(() => {
    switch (this.mode()) {
      case 'image':
        return 'Bild erzeugen';
      case 'video':
        return 'Video erzeugen';
      case 'audio':
        return 'Audio erzeugen';
      case 'google-flow':
        return 'Google Flow starten (Nano Banana → Veo)';
    }
  });

  constructor() {
    this.destroyRef.onDestroy(() => {
      this.destroyed = true;
      this.stopLiveUpdates();
      this.stopTickTimer();
      this.stopSuggestTimer();
    });

    const onKeyDown = (event: KeyboardEvent) => {
      if (!this.lightboxAsset()) {
        return;
      }
      const lightbox = this.lightboxEl()?.nativeElement;
      const modals = document.querySelectorAll('[aria-modal="true"], dialog[open]');
      if (modals.length > 1) {
        const active = document.activeElement;
        if (lightbox && active instanceof Element && !lightbox.contains(active)) {
          return;
        }
        const topModal = modals[modals.length - 1];
        if (lightbox && topModal !== lightbox) {
          return;
        }
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        this.closeLightbox();
      } else if (event.key === 'Tab') {
        const btn = this.lightboxCloseBtn()?.nativeElement;
        if (btn) {
          event.preventDefault();
          btn.focus();
        }
      }
    };
    document.addEventListener('keydown', onKeyDown);
    this.destroyRef.onDestroy(() => document.removeEventListener('keydown', onKeyDown));

    let prevDraftId: string | undefined;
    effect(() => {
      const nextDraftId = this.draftId();
      if (prevDraftId !== undefined && nextDraftId !== prevDraftId) {
        prevDraftId = nextDraftId;
        this.sourceAssetId.set('');
        this.imageSourceAssetId.set('');
        this.attachAudioAssetId.set('');
        this.flowReferenceAssetId.set('');
        this.altDrafts.set({});
        this.muxAudioSelections.set({});
        this.voiceoverScript.set('');
        this.flowVoiceoverScript.set('');
        this.voiceoverFeedback.set({});
        this.failedImageIds.set(new Set());
        this.uploadFeedback.set(null);
        this.lastPendingCount = 0;
        this.sseFailed = false;
        this.stopLiveUpdates();
        const hadLightbox = this.lightboxAssetId() !== null;
        this.lightboxAssetId.set(null);
        this.lightboxTrigger = null;
        if (hadLightbox) {
          this.focusGalleryHeading();
        }
        return;
      }
      prevDraftId = nextDraftId;
      const lbId = this.lightboxAssetId();
      if (lbId && this.mediaRes.hasValue() && !this.assets().some((a) => a.id === lbId)) {
        this.lightboxAssetId.set(null);
        this.lightboxTrigger = null;
        this.focusGalleryHeading();
      }
    });

    effect(() => {
      const pending = this.pendingCount();
      if (pending > 0) {
        this.syncLiveUpdates();
        this.startTickTimer();
      } else {
        this.stopLiveUpdates();
        this.sseFailed = false;
        this.stopTickTimer();
      }
      if (this.lastPendingCount > 0 && pending < this.lastPendingCount) {
        this.mediaChanged.emit();
      }
      this.lastPendingCount = pending;
    });
  }

  private startTickTimer(): void {
    if (this.destroyed || this.tickTimer !== null) {
      return;
    }
    this.nowTick.set(Date.now());
    this.tickTimer = setInterval(() => {
      if (!this.destroyed) {
        this.nowTick.set(Date.now());
      }
    }, 1000);
  }

  private stopTickTimer(): void {
    if (this.tickTimer !== null) {
      clearInterval(this.tickTimer);
      this.tickTimer = null;
    }
  }

  private startSuggestTimer(): void {
    this.stopSuggestTimer();
    this.suggestElapsedSec.set(0);
    const started = Date.now();
    this.suggestTimer = setInterval(() => {
      if (!this.destroyed) {
        this.suggestElapsedSec.set(Math.max(0, Math.floor((Date.now() - started) / 1000)));
      }
    }, 1000);
  }

  private stopSuggestTimer(): void {
    if (this.suggestTimer !== null) {
      clearInterval(this.suggestTimer);
      this.suggestTimer = null;
    }
  }

  protected stageName(stage: string): string {
    return STAGE_LABEL[stage] ?? stage;
  }

  protected stageLabel(asset: MediaAsset): string {
    if (asset.stage) {
      return this.stageName(asset.stage);
    }
    return asset.status === 'queued' ? 'In Warteschlange' : 'Wird erstellt…';
  }

  protected elapsedSeconds(asset: MediaAsset): number {
    const start = Date.parse(asset.createdAt);
    if (!Number.isFinite(start)) {
      return 0;
    }
    return Math.max(0, Math.floor((this.nowTick() - start) / 1000));
  }

  protected latestEventMessage(asset: MediaAsset): string {
    const events = asset.events;
    if (!events || events.length === 0) {
      return '';
    }
    return events[events.length - 1].message;
  }

  protected progressPct(asset: MediaAsset): number | null {
    const raw =
      typeof asset.progressPct === 'number' && Number.isFinite(asset.progressPct)
        ? asset.progressPct
        : this.latestEventProgressPct(asset);
    if (raw === null) {
      return null;
    }
    return Math.min(100, Math.max(0, Math.round(raw)));
  }

  private latestEventProgressPct(asset: MediaAsset): number | null {
    const events = asset.events;
    if (!events) {
      return null;
    }
    for (let i = events.length - 1; i >= 0; i--) {
      const p = events[i].progressPct;
      if (typeof p === 'number' && Number.isFinite(p)) {
        return p;
      }
    }
    return null;
  }

  protected latestAttempt(asset: MediaAsset): number | null {
    const events = asset.events;
    if (!events) {
      return null;
    }
    for (let i = events.length - 1; i >= 0; i--) {
      const attempt = events[i].attempt;
      if (typeof attempt === 'number' && Number.isFinite(attempt) && attempt > 0) {
        return Math.round(attempt);
      }
    }
    return null;
  }

  protected progressLabel(asset: MediaAsset): string {
    const subject = asset.altText?.trim()
      ? `${this.kindLabel(asset.kind)} „${asset.altText.trim()}“`
      : this.kindLabel(asset.kind);
    return `Fortschritt für ${subject}: ${this.stageLabel(asset)}`;
  }

  protected progressValueText(asset: MediaAsset, pct: number | null): string {
    if (pct !== null) {
      return `${pct}\u00a0%, ${this.stageLabel(asset)}`;
    }
    return `${this.stageLabel(asset)}, läuft seit ${this.elapsedSeconds(asset)}\u00a0s`;
  }

  protected errorHint(error?: string): ActionableErrorHint | null {
    return resolveErrorHint(error);
  }

  protected logSummary(asset: MediaAsset): string {
    const n = (asset.events ?? []).length;
    if (n > 0) {
      return n === 1 ? '1 Schritt' : `${n} Schritte`;
    }
    return 'Fehlerdetails';
  }

  protected formatMs(ms: number): string {
    return `${(ms / 1000).toFixed(1)} s`;
  }

  protected async copyAssetLog(asset: MediaAsset): Promise<void> {
    const lines = (asset.events ?? []).map(
      (ev) => `[${ev.timestamp}] [${ev.level}] ${ev.stage}: ${ev.message}`,
    );
    if (lines.length === 0 && asset.error) {
      lines.push(`[error] ${asset.error}`);
    }
    try {
      await globalThis.navigator?.clipboard?.writeText(lines.join('\n'));
      this.toast.success('Protokoll kopiert');
    } catch {
      this.toast.error('Protokoll konnte nicht kopiert werden.');
    }
  }

  private syncLiveUpdates(): void {
    if (this.destroyed || !this.hasPendingAssets()) {
      this.stopLiveUpdates();
      return;
    }
    if (this.eventSource !== null) {
      return;
    }
    if (!this.sseFailed && typeof EventSource !== 'undefined') {
      try {
        const es = new EventSource(this.api.mediaLogsStreamUrl(), { withCredentials: true });
        es.addEventListener('media_log', (event) => {
          this.handleMediaLogEvent(event);
        });
        es.onerror = () => {
          this.closeEventSource();
          this.sseFailed = true;
          if (!this.destroyed && this.hasPendingAssets()) {
            this.schedulePoll();
          }
        };
        this.eventSource = es;
        this.liveStreamActive.set(true);
        this.stopPolling();
        return;
      } catch {
        this.closeEventSource();
        this.sseFailed = true;
      }
    }
    this.schedulePoll();
  }

  private handleMediaLogEvent(event: Event): void {
    if (this.destroyed) {
      return;
    }
    let isTerminal = false;
    const raw = (event as MessageEvent<string>).data;
    if (typeof raw === 'string' && raw.length > 0) {
      try {
        const parsed = JSON.parse(raw) as Partial<MediaActivityEntry>;
        if (parsed.draftId && parsed.draftId !== this.draftId()) {
          return;
        }
        isTerminal = parsed.status === 'ready' || parsed.status === 'failed';
      } catch {
        return;
      }
    }
    if (isTerminal || !this.mediaRes.isLoading()) {
      this.clearSseReloadTimer();
      this.mediaRes.reload();
      return;
    }
    if (this.sseReloadTimer === null) {
      this.sseReloadTimer = setTimeout(() => {
        this.sseReloadTimer = null;
        if (!this.destroyed && this.hasPendingAssets()) {
          this.mediaRes.reload();
        }
      }, SSE_RELOAD_DEBOUNCE_MS);
    }
  }

  private closeEventSource(): void {
    if (this.eventSource !== null) {
      this.eventSource.close();
      this.eventSource = null;
    }
    this.liveStreamActive.set(false);
  }

  private clearSseReloadTimer(): void {
    if (this.sseReloadTimer !== null) {
      clearTimeout(this.sseReloadTimer);
      this.sseReloadTimer = null;
    }
  }

  private stopLiveUpdates(): void {
    this.closeEventSource();
    this.clearSseReloadTimer();
    this.stopPolling();
  }

  private schedulePoll(): void {
    if (this.destroyed || this.pollTimer !== null || this.eventSource !== null) {
      return;
    }
    this.pollTimer = setTimeout(() => {
      this.pollTimer = null;
      if (!this.destroyed && this.hasPendingAssets() && this.eventSource === null) {
        this.mediaRes.reload();
        this.schedulePoll();
      }
    }, POLL_INTERVAL_MS);
  }

  private stopPolling(): void {
    if (this.pollTimer !== null) {
      clearTimeout(this.pollTimer);
      this.pollTimer = null;
    }
  }

  protected switchMode(value: string): void {
    if (value !== 'image' && value !== 'video' && value !== 'audio' && value !== 'google-flow') {
      return;
    }
    this.mode.set(value);
    this.targetValue.set('');
    this.selectedModel.set('');
    if (!this.visualPresetOverridden) {
      if (value === 'video') {
        this.visualPreset.set('reel-cinematic');
      } else if (value === 'image') {
        this.visualPreset.set('photorealistic');
      }
    }
  }

  protected setVisualPreset(value: string): void {
    if (VISUAL_PRESETS.some((p) => p.value === value)) {
      this.visualPresetOverridden = true;
      this.visualPreset.set(value as VisualRealismPreset);
    }
  }

  protected applyReelQuickPreset(): void {
    this.aspectRatio.set('9:16');
    this.durationSeconds.set(6);
    this.visualPreset.set('reel-cinematic');
    this.visualPresetOverridden = true;
  }

  protected setFlowKeyframeProvider(providerId: string): void {
    this.flowKeyframeProvider.set(providerId);
    this.flowImageModel.set('');
  }

  protected setFlowVideoProvider(providerId: string): void {
    this.flowVideoProvider.set(providerId);
    this.flowVideoModel.set('');
  }

  protected setFlowVisualPreset(value: string): void {
    if (VISUAL_PRESETS.some((p) => p.value === value)) {
      this.flowVisualPreset.set(value as VisualRealismPreset);
    }
  }

  protected setFlowReelMode(enabled: boolean): void {
    this.flowReelMode.set(enabled);
    if (enabled) {
      this.flowAspectRatio.set('9:16');
      this.flowDurationSeconds.set(6);
      this.flowVisualPreset.set('reel-cinematic');
      this.flowGenerateAudio.set(true);
    }
  }

  protected updateFlowDuration(raw: string): void {
    const n = Number(raw);
    if (Number.isFinite(n) && n >= 1) {
      this.flowDurationSeconds.set(Math.min(Math.round(n), 8));
    }
  }

  protected async startFlow(): Promise<void> {
    if (this.startingFlow() || !this.canStartGoogleFlow()) {
      return;
    }
    const refId = this.flowReferenceAssetId();
    const validRefId =
      refId && this.readyImages().some((img) => img.id === refId) ? refId : undefined;
    const req: GoogleFlowRequestWithVoiceover = {
      imagePrompt: this.flowImagePrompt().trim(),
      videoPrompt: this.flowVideoPrompt().trim(),
      negativePrompt: this.flowNegativePrompt().trim() || undefined,
      altText: this.flowAltText().trim() || undefined,
      imageModel: this.effectiveFlowImageModel() || undefined,
      videoModel: this.effectiveFlowVideoModel() || undefined,
      keyframeProvider: this.effectiveFlowKeyframeProvider() || undefined,
      videoProvider: this.effectiveFlowVideoProvider() || undefined,
      visualPreset: this.flowVisualPreset(),
      reelMode: this.flowReelMode(),
      aspectRatio: this.flowAspectRatio() || undefined,
      durationSeconds: this.flowDurationSeconds(),
      generateAudio: this.flowGenerateAudio(),
      referenceAssetId: validRefId,
    };
    if (this.flowVoiceoverEnabled()) {
      const flowScript = this.flowVoiceoverScript().trim();
      if (flowScript) {
        req.voiceoverScript = flowScript;
      }
      if (this.flowVoiceId()) {
        req.voiceId = this.flowVoiceId();
      }
    }
    const reqDraftId = this.draftId();
    this.startingFlow.set(true);
    try {
      await this.api.startGoogleFlow(reqDraftId, req);
      if (this.destroyed || this.draftId() !== reqDraftId) {
        return;
      }
      this.toast.success('Google Flow gestartet (Keyframe & Video werden erstellt)');
      this.mediaRes.reload();
      this.syncLiveUpdates();
      this.mediaChanged.emit();
    } catch (e) {
      if (!this.destroyed && this.draftId() === reqDraftId) {
        this.toast.error(`Google Flow fehlgeschlagen: ${actionErrorMessage(e)}`);
      }
    } finally {
      if (!this.destroyed) {
        this.startingFlow.set(false);
      }
    }
  }

  protected selectTarget(value: string): void {
    this.targetValue.set(value);
    this.selectedModel.set('');
  }

  protected updateDuration(raw: string): void {
    const n = Number(raw);
    if (Number.isFinite(n) && n >= 1) {
      this.durationSeconds.set(Math.min(Math.round(n), this.maxDuration()));
    }
  }

  protected clearSourceAsset(): void {
    this.sourceAssetId.set('');
  }

  protected animateFromImage(asset: MediaAsset): void {
    this.mode.set('video');
    if (!this.visualPresetOverridden) {
      this.visualPreset.set('reel-cinematic');
    }
    this.sourceAssetId.set(asset.id);
    if (!this.altText().trim() && asset.altText) {
      this.altText.set(`Animiert: ${asset.altText}`);
    }
    this.targetValue.set('');
    this.focusPromptInput();
  }

  protected retryAsset(asset: MediaAsset): void {
    this.mode.set(asset.kind);
    if (!this.visualPresetOverridden) {
      if (asset.kind === 'video') {
        this.visualPreset.set('reel-cinematic');
      } else if (asset.kind === 'image') {
        this.visualPreset.set('photorealistic');
      }
    }
    this.prompt.set(asset.prompt ?? '');
    this.negativePrompt.set(asset.negativePrompt ?? '');
    if (asset.aspectRatio) {
      this.aspectRatio.set(asset.aspectRatio);
    }
    if (asset.altText) {
      this.altText.set(asset.altText);
    }
    if (asset.kind === 'image') {
      this.imageSourceAssetId.set(asset.sourceAssetId ?? '');
      this.sourceAssetId.set('');
    } else {
      this.sourceAssetId.set(asset.sourceAssetId ?? '');
    }
    if (asset.source === 'mcp' && asset.mcpServerId && asset.mcpTool) {
      this.targetValue.set(`mcp:${asset.mcpServerId}:${asset.mcpTool}`);
    } else if (asset.provider) {
      this.targetValue.set(`provider:${asset.provider}`);
    } else {
      this.targetValue.set('');
    }
    this.selectedModel.set(asset.model ?? '');
    if (asset.kind === 'audio' && asset.audioMode && asset.audioMode !== 'none') {
      this.audioMode.set(asset.audioMode);
      if (asset.voiceId) {
        this.voiceId.set(asset.voiceId);
      }
    }
    this.focusPromptInput();
  }

  private focusPromptInput(): void {
    afterNextRender(
      () => {
        if (!this.destroyed) {
          this.promptInput()?.nativeElement.focus();
        }
      },
      { injector: this.injector },
    );
  }

  protected selectedMuxAudio(videoId: string): string {
    const audios = this.readyAudios();
    const chosen = this.muxAudioSelections()[videoId];
    if (chosen && audios.some((a) => a.id === chosen)) {
      return chosen;
    }
    return audios[0]?.id ?? '';
  }

  protected setMuxAudio(videoId: string, audioId: string): void {
    this.muxAudioSelections.update((cur) => ({ ...cur, [videoId]: audioId }));
  }

  protected onVoiceoverPanelOpened(): void {
    this.voiceoverPanelActivated.set(true);
  }

  protected async addVoiceoverToVideo(payload: VoiceoverSubmitPayload): Promise<void> {
    if (this.voiceoveringId() || !this.ffmpegAvailable()) {
      return;
    }
    const reqDraftId = this.draftId();
    const body: MediaVoiceoverRequestPayload = {
      ...(payload.script.trim() ? { script: payload.script.trim() } : {}),
      ...(payload.voiceId ? { voiceId: payload.voiceId } : {}),
    };
    this.voiceoveringId.set(payload.assetId);
    this.voiceoverFeedback.update((cur) => {
      if (!(payload.assetId in cur)) {
        return cur;
      }
      const copy = { ...cur };
      delete copy[payload.assetId];
      return copy;
    });
    try {
      const apiWithVoiceover = this.api as ApiWithVoiceover;
      if (apiWithVoiceover.addMediaVoiceover) {
        await apiWithVoiceover.addMediaVoiceover(payload.assetId, body);
      } else {
        await this.http.post<MediaAsset>(
          `/media/${encodeURIComponent(payload.assetId)}/voiceover`,
          body,
        );
      }
      if (this.destroyed || this.draftId() !== reqDraftId) {
        return;
      }
      this.voiceoverFeedback.update((cur) => ({
        ...cur,
        [payload.assetId]: {
          kind: 'success',
          message: 'Deutsches Voiceover wurde erfolgreich erstellt und dem Video hinzugefügt.',
        },
      }));
      this.toast.success('Voiceover wurde zum Video hinzugefügt');
      this.mediaRes.reload();
      this.syncLiveUpdates();
      this.mediaChanged.emit();
    } catch (e) {
      if (!this.destroyed && this.draftId() === reqDraftId) {
        const msg = actionErrorMessage(e);
        this.voiceoverFeedback.update((cur) => ({
          ...cur,
          [payload.assetId]: { kind: 'error', message: msg },
        }));
        this.toast.error(`Voiceover fehlgeschlagen: ${msg}`);
      }
    } finally {
      if (!this.destroyed) {
        this.voiceoveringId.set(null);
      }
    }
  }

  protected async muxVideoWithAudio(video: MediaAsset): Promise<void> {
    const audioId = this.selectedMuxAudio(video.id);
    if (!audioId || this.muxingId() || !this.ffmpegAvailable()) {
      return;
    }
    this.muxingId.set(video.id);
    try {
      await this.api.generateMedia(this.draftId(), {
        kind: 'video',
        prompt: '',
        sourceAssetId: video.id,
        attachAudioAssetId: audioId,
        muxWithVideo: true,
      });
      this.toast.success('Zusammenführen (Mux) gestartet');
      this.mediaRes.reload();
      this.mediaChanged.emit();
    } catch (e) {
      this.toast.error(`Zusammenführen fehlgeschlagen: ${actionErrorMessage(e)}`);
    } finally {
      this.muxingId.set(null);
    }
  }

  protected async moveAsset(index: number, delta: -1 | 1): Promise<void> {
    const list = this.assets();
    const targetIndex = index + delta;
    if (this.reordering() || index < 0 || targetIndex < 0 || targetIndex >= list.length) {
      return;
    }
    const current = list[index];
    const neighbor = list[targetIndex];
    let nextCurrentOrder = neighbor.sortOrder;
    let nextNeighborOrder = current.sortOrder;
    if (nextCurrentOrder === nextNeighborOrder) {
      nextCurrentOrder = targetIndex;
      nextNeighborOrder = index;
    }
    this.reordering.set(true);
    try {
      await this.api.updateMedia(current.id, { sortOrder: nextCurrentOrder });
      try {
        await this.api.updateMedia(neighbor.id, { sortOrder: nextNeighborOrder });
      } catch (secondErr) {
        try {
          await this.api.updateMedia(current.id, { sortOrder: current.sortOrder });
        } catch {
          // Best-effort rollback; reload below reconciles server state.
        }
        throw secondErr;
      }
      const moveMessage = `${this.kindLabel(current.kind)} nach ${delta < 0 ? 'oben' : 'unten'} verschoben.`;
      this.selectionAnnouncement.set('');
      this.statusMessage.set(moveMessage);
      this.selectionAnnouncement.set(moveMessage);
      this.mediaRes.reload();
      this.mediaChanged.emit();
    } catch (e) {
      this.toast.error(`Reihenfolge nicht geändert: ${actionErrorMessage(e)}`);
      this.mediaRes.reload();
    } finally {
      this.reordering.set(false);
    }
  }

  protected async suggestPrompt(): Promise<void> {
    const reqDraftId = this.draftId();
    const currentMode = this.mode();
    if (this.suggesting() || currentMode === 'google-flow') {
      return;
    }
    this.suggesting.set(true);
    this.startSuggestTimer();
    try {
      const suggestion = await this.api.suggestMediaPrompt(reqDraftId, {
        kind: currentMode,
        includeVoiceover:
          (currentMode === 'video' || currentMode === 'audio') && this.includeVoiceover(),
        style: this.style().trim() || undefined,
      });
      if (this.destroyed || this.draftId() !== reqDraftId || this.mode() !== currentMode) {
        return;
      }
      this.prompt.set(suggestion.prompt);
      if (suggestion.negativePrompt !== undefined) {
        this.negativePrompt.set(suggestion.negativePrompt);
      }
      if (suggestion.altText) {
        this.altText.set(suggestion.altText);
      }
      if (suggestion.aspectRatio) {
        this.aspectRatio.set(suggestion.aspectRatio);
      }
      if (suggestion.durationSeconds && suggestion.durationSeconds > 0) {
        this.durationSeconds.set(
          Math.min(Math.max(1, Math.round(suggestion.durationSeconds)), this.maxDuration()),
        );
      }
      if (suggestion.voiceoverScript) {
        if (this.mode() === 'audio') {
          this.prompt.set(suggestion.voiceoverScript);
        } else if (this.mode() === 'video') {
          this.voiceoverScript.set(suggestion.voiceoverScript);
          this.audioSectionOpen.set(true);
          this.audioEnabled.set(true);
          this.toast.info('Voiceover-Skript vorgeschlagen. Audio-Sektion wurde geöffnet.');
        }
      }
      this.toast.success('Prompt-Vorschlag übernommen');
    } catch (e) {
      if (!this.destroyed && this.draftId() === reqDraftId && this.mode() === currentMode) {
        this.toast.error(`Vorschlag fehlgeschlagen: ${actionErrorMessage(e)}`);
      }
    } finally {
      this.stopSuggestTimer();
      this.suggesting.set(false);
    }
  }

  protected async quickTestImage(): Promise<void> {
    const provider = this.quickTestImageProvider();
    if (this.quickTesting() || this.generating() || !provider) {
      return;
    }
    const req: MediaGenerateRequest = {
      kind: 'image',
      provider: provider.id,
      model: providerModels(provider.models, 'image')[0] || undefined,
      prompt: QUICK_TEST_IMAGE_PROMPT,
      altText: 'Schnelltest-Bild',
      aspectRatio: '1:1',
    };
    const reqDraftId = this.draftId();
    this.quickTesting.set(true);
    try {
      await this.api.generateMedia(reqDraftId, req);
      if (this.destroyed || this.draftId() !== reqDraftId) {
        return;
      }
      this.toast.success('Schnelltest-Bild gestartet');
      this.mediaRes.reload();
      this.mediaChanged.emit();
    } catch (e) {
      if (!this.destroyed && this.draftId() === reqDraftId) {
        this.toast.error(`Schnelltest-Bild fehlgeschlagen: ${actionErrorMessage(e)}`);
      }
    } finally {
      if (!this.destroyed) {
        this.quickTesting.set(false);
      }
    }
  }

  protected async generate(): Promise<void> {
    const currentMode = this.mode();
    if (
      this.generating() ||
      this.quickTesting() ||
      !this.canGenerate() ||
      currentMode === 'google-flow'
    ) {
      return;
    }
    const parsed = parseTarget(this.effectiveTarget());
    if (!parsed) {
      return;
    }
    const req: MediaGenerateRequestWithVoiceover = {
      kind: currentMode,
      prompt: this.prompt().trim(),
      altText: this.altText().trim() || undefined,
    };
    if (parsed.type === 'provider') {
      req.provider = parsed.providerId;
      if (this.effectiveModel()) {
        req.model = this.effectiveModel();
      }
    } else {
      req.mcpServerId = parsed.mcpServerId;
      req.mcpTool = parsed.mcpTool;
    }
    if (currentMode !== 'audio') {
      req.negativePrompt = this.negativePrompt().trim() || undefined;
      req.aspectRatio = this.effectiveAspectRatio() || undefined;
      const params: Record<string, unknown> = {};
      if (this.isSocialCardProvider()) {
        params['cardTemplate'] = this.cardTemplate();
      }
      if (this.isBrowserReelModel()) {
        params['browserAuthMode'] = this.browserAuthMode();
        const urls = this.browserUrls()
          .split(',')
          .map((u) => u.trim())
          .filter((u) => u.length > 0);
        if (urls.length > 0) {
          params['browserUrls'] = urls;
        }
      }
      if (this.visualPreset()) {
        params['visualPreset'] = this.visualPreset();
        if (
          currentMode === 'video' &&
          this.effectiveAspectRatio() === '9:16' &&
          this.visualPreset() === 'reel-cinematic'
        ) {
          params['reelMode'] = true;
        }
      }
      if (Object.keys(params).length > 0) {
        req.params = params;
      }
    }
    if (this.mode() === 'image') {
      const refId = this.imageSourceAssetId();
      if (refId && this.readyImages().some((img) => img.id === refId)) {
        req.sourceAssetId = refId;
      }
    } else if (this.mode() === 'video') {
      req.durationSeconds = Math.min(
        Math.max(1, Math.round(this.durationSeconds())),
        this.maxDuration(),
      );
      const srcId = this.sourceAssetId();
      if (srcId && this.readyImages().some((img) => img.id === srcId)) {
        req.sourceAssetId = srcId;
      }
      if (this.audioEnabled()) {
        req.audioMode = this.audioMode();
        const audioId = this.attachAudioAssetId();
        if (audioId && this.readyAudios().some((aud) => aud.id === audioId)) {
          req.attachAudioAssetId = audioId;
        }
        if (this.audioMode() === 'tts' && this.voiceId()) {
          req.voiceId = this.voiceId();
        }
        const script = this.voiceoverScript().trim();
        if (this.audioMode() === 'tts' && script) {
          req.voiceoverScript = script;
        }
        req.muxWithVideo = this.muxWithVideo() && this.ffmpegAvailable();
      }
    } else if (this.mode() === 'audio') {
      req.audioMode = this.audioMode();
      if (this.audioMode() === 'tts' && this.voiceId()) {
        req.voiceId = this.voiceId();
      } else if (this.audioMode() !== 'tts') {
        req.durationSeconds = Math.min(
          Math.max(1, Math.round(this.durationSeconds())),
          this.maxDuration(),
        );
      }
    }

    const reqDraftId = this.draftId();
    this.generating.set(true);
    try {
      await this.api.generateMedia(reqDraftId, req);
      if (this.destroyed || this.draftId() !== reqDraftId) {
        return;
      }
      this.toast.success('Medienerzeugung gestartet');
      this.mediaRes.reload();
      this.mediaChanged.emit();
    } catch (e) {
      if (!this.destroyed && this.draftId() === reqDraftId) {
        this.toast.error(`Erzeugung fehlgeschlagen: ${actionErrorMessage(e)}`);
      }
    } finally {
      if (!this.destroyed) {
        this.generating.set(false);
      }
    }
  }

  protected onDragEnter(event: DragEvent): void {
    event.preventDefault();
    if (this.uploading()) {
      return;
    }
    if (this.uploadFeedback()?.kind === 'error') {
      this.uploadFeedback.set(null);
    }
    this.dragDepth += 1;
    this.dragActive.set(true);
  }

  protected onDragOver(event: DragEvent): void {
    event.preventDefault();
    if (this.uploading()) {
      if (event.dataTransfer) {
        event.dataTransfer.dropEffect = 'none';
      }
      return;
    }
    if (event.dataTransfer) {
      event.dataTransfer.dropEffect = 'copy';
    }
    if (!this.dragActive()) {
      this.dragActive.set(true);
    }
  }

  protected onDragLeave(event: DragEvent): void {
    event.preventDefault();
    this.dragDepth = Math.max(0, this.dragDepth - 1);
    if (this.dragDepth === 0) {
      this.dragActive.set(false);
    }
  }

  protected async onDrop(event: DragEvent): Promise<void> {
    event.preventDefault();
    this.dragDepth = 0;
    this.dragActive.set(false);
    if (this.uploading()) {
      return;
    }
    const file = event.dataTransfer?.files?.[0];
    if (!file) {
      return;
    }
    await this.uploadBlob(file);
  }

  protected async uploadFile(inputEl: HTMLInputElement): Promise<void> {
    const file = inputEl.files?.[0];
    inputEl.value = '';
    if (!file) {
      return;
    }
    await this.uploadBlob(file);
  }

  private async uploadBlob(file: File): Promise<void> {
    if (this.uploading()) {
      return;
    }
    if (file.size === 0) {
      const msg = `Datei „${file.name}“ ist leer und kann nicht hochgeladen werden.`;
      this.uploadFeedback.set({ kind: 'error', text: msg });
      this.toast.error(msg);
      return;
    }
    if (file.size > MAX_UPLOAD_BYTES) {
      const msg = `Datei „${file.name}“ ist zu groß (maximal ${Math.round(MAX_UPLOAD_BYTES / (1024 * 1024))} MB).`;
      this.uploadFeedback.set({ kind: 'error', text: msg });
      this.toast.error(msg);
      return;
    }
    const mime = file.type.toLowerCase();
    const mimeAllowed =
      mime.startsWith('image/') || mime.startsWith('video/') || mime.startsWith('audio/');
    const extAllowed = !mime && ALLOWED_UPLOAD_EXT_RE.test(file.name);
    if (!mimeAllowed && !extAllowed) {
      const msg = `Dateityp „${file.type || file.name}“ wird nicht unterstützt. Erlaubt sind Bild-, Video- oder Audiodateien.`;
      this.uploadFeedback.set({ kind: 'error', text: msg });
      this.toast.error(msg);
      return;
    }
    const reqDraftId = this.draftId();
    this.uploading.set(true);
    this.uploadFeedback.set({ kind: 'info', text: `Datei „${file.name}“ wird hochgeladen …` });
    try {
      await this.api.uploadMedia(reqDraftId, file, {
        filename: file.name,
        altText: this.altText().trim() || undefined,
      });
      if (this.destroyed || this.draftId() !== reqDraftId) {
        return;
      }
      this.uploadFeedback.set({
        kind: 'success',
        text: `Datei „${file.name}“ wurde hochgeladen.`,
      });
      this.toast.success(`Datei „${file.name}“ hochgeladen`);
      this.mediaRes.reload();
      this.mediaChanged.emit();
    } catch (e) {
      if (!this.destroyed && this.draftId() === reqDraftId) {
        const msg = `Upload fehlgeschlagen: ${actionErrorMessage(e)}`;
        this.uploadFeedback.set({ kind: 'error', text: msg });
        this.toast.error(msg);
      }
    } finally {
      if (!this.destroyed) {
        this.uploading.set(false);
      }
    }
  }

  protected altDraft(asset: MediaAsset): string {
    const drafts = this.altDrafts();
    return asset.id in drafts ? drafts[asset.id] : asset.altText;
  }

  protected setAltDraft(id: string, value: string): void {
    this.altDrafts.update((cur) => ({ ...cur, [id]: value }));
  }

  protected altDirty(asset: MediaAsset): boolean {
    const drafts = this.altDrafts();
    return asset.id in drafts && drafts[asset.id] !== asset.altText;
  }

  protected canApplyPromptAsAlt(asset: MediaAsset): boolean {
    if (asset.kind !== 'image') {
      return false;
    }
    const candidate = deriveAltFromPrompt(asset.prompt);
    return candidate.length > 0 && candidate !== this.altDraft(asset).trim();
  }

  protected applyPromptAsAlt(asset: MediaAsset): void {
    const candidate = deriveAltFromPrompt(asset.prompt);
    if (candidate) {
      this.setAltDraft(asset.id, candidate);
    }
  }

  protected async saveAltText(asset: MediaAsset): Promise<void> {
    if (!this.altDirty(asset) || this.savingAltId()) {
      return;
    }
    const nextAlt = this.altDraft(asset);
    this.savingAltId.set(asset.id);
    try {
      await this.api.updateMedia(asset.id, { altText: nextAlt });
      this.altDrafts.update((cur) => {
        if (cur[asset.id] !== nextAlt) {
          return cur;
        }
        const copy = { ...cur };
        delete copy[asset.id];
        return copy;
      });
      this.toast.success('Alt-Text gespeichert');
      this.mediaRes.reload();
      this.mediaChanged.emit();
    } catch (e) {
      this.toast.error(`Alt-Text nicht gespeichert: ${actionErrorMessage(e)}`);
    } finally {
      this.savingAltId.set(null);
    }
  }

  protected async toggleSelected(asset: MediaAsset, selected: boolean): Promise<void> {
    if (this.togglingId()) {
      return;
    }
    const target = asset.altText?.trim() || asset.id;
    const kind = this.kindLabel(asset.kind);
    this.togglingId.set(asset.id);
    this.selectionAnnouncement.set('');
    try {
      await this.api.updateMedia(asset.id, { selected });
      const message = selected
        ? `${kind} „${target}“ für Post ausgewählt.`
        : `${kind} „${target}“ für Post abgewählt.`;
      this.selectionAnnouncement.set(message);
      this.statusMessage.set(message);
      this.mediaRes.reload();
      this.mediaChanged.emit();
    } catch (e) {
      this.selectionAnnouncement.set(
        `Auswahl für ${kind} „${target}“ konnte nicht geändert werden.`,
      );
      this.toast.error(`Auswahl nicht geändert: ${actionErrorMessage(e)}`);
    } finally {
      this.togglingId.set(null);
    }
  }

  protected confirmDelete(asset: MediaAsset): void {
    if (this.deletingId()) {
      return;
    }
    const reqDraftId = this.draftId();
    this.dialog
      .confirm({
        title: 'Medium löschen?',
        body: 'Das Medium wird dauerhaft vom Entwurf entfernt.',
        confirmLabel: 'Medium löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe(async (ok) => {
        if (!ok || this.destroyed || this.draftId() !== reqDraftId || this.deletingId()) {
          return;
        }
        this.deletingId.set(asset.id);
        try {
          await this.api.deleteMedia(asset.id);
          if (this.destroyed || this.draftId() !== reqDraftId) {
            return;
          }
          if (this.sourceAssetId() === asset.id) {
            this.sourceAssetId.set('');
          }
          if (this.imageSourceAssetId() === asset.id) {
            this.imageSourceAssetId.set('');
          }
          if (this.flowReferenceAssetId() === asset.id) {
            this.flowReferenceAssetId.set('');
          }
          if (this.attachAudioAssetId() === asset.id) {
            this.attachAudioAssetId.set('');
          }
          if (asset.id in this.altDrafts()) {
            this.altDrafts.update((cur) => {
              const copy = { ...cur };
              delete copy[asset.id];
              return copy;
            });
          }
          if (asset.id in this.muxAudioSelections()) {
            this.muxAudioSelections.update((cur) => {
              const copy = { ...cur };
              delete copy[asset.id];
              return copy;
            });
          }
          if (this.failedImageIds().has(asset.id)) {
            this.failedImageIds.update((prev) => {
              const next = new Set(prev);
              next.delete(asset.id);
              return next;
            });
          }
          if (this.lightboxAssetId() === asset.id) {
            this.lightboxAssetId.set(null);
            this.lightboxTrigger = null;
            this.focusGalleryHeading();
          }
          this.toast.success('Medium gelöscht');
          this.mediaRes.reload();
          this.mediaChanged.emit();
        } catch (e) {
          if (!this.destroyed && this.draftId() === reqDraftId) {
            this.toast.error(`Nicht gelöscht: ${actionErrorMessage(e)}`);
          }
        } finally {
          if (!this.destroyed) {
            this.deletingId.set(null);
          }
        }
      });
  }

  protected openLightbox(asset: MediaAsset, event: Event): void {
    if (event.currentTarget instanceof HTMLElement) {
      this.lightboxTrigger = event.currentTarget;
    }
    this.lightboxAssetId.set(asset.id);
    afterNextRender(
      () => {
        if (!this.destroyed && this.lightboxAssetId() === asset.id) {
          this.lightboxCloseBtn()?.nativeElement.focus();
        }
      },
      { injector: this.injector },
    );
  }

  private focusGalleryHeading(): void {
    afterNextRender(
      () => {
        if (!this.destroyed) {
          this.galleryHeading()?.nativeElement.focus();
        }
      },
      { injector: this.injector },
    );
  }

  protected closeLightbox(): void {
    if (this.lightboxAssetId() === null) {
      return;
    }
    this.lightboxAssetId.set(null);
    const trigger = this.lightboxTrigger;
    this.lightboxTrigger = null;
    if (trigger && trigger.isConnected) {
      trigger.focus();
    } else {
      this.focusGalleryHeading();
    }
  }

  protected onLightboxBackdropClick(event: MouseEvent): void {
    if (event.target === event.currentTarget) {
      this.closeLightbox();
    }
  }

  protected zoomLabel(a: MediaAsset): string {
    const target = a.altText?.trim() || a.id;
    return `Bild ${target} vergrößern`;
  }

  protected aspectRatioLabel(a: MediaAsset): string | null {
    return formatAspectRatio(a.width, a.height);
  }

  protected mediaUrl(id: string): string {
    return this.api.mediaUrl(id);
  }
  protected isImageFailed(id: string): boolean {
    return this.failedImageIds().has(id);
  }
  protected markImageFailed(id: string): void {
    this.failedImageIds.update((prev) => {
      if (prev.has(id)) {
        return prev;
      }
      const next = new Set(prev);
      next.add(id);
      return next;
    });
  }
  protected reloadMedia(): void {
    this.failedImageIds.set(new Set());
    this.mediaRes.reload();
  }
  protected statusBadge(s: string) {
    return statusOf(MEDIA_STATUS, s);
  }
  protected kindLabel(k: MediaKind): string {
    return MEDIA_KIND_LABEL[k] ?? k;
  }
  protected sourceLabel(s: string): string {
    return MEDIA_SOURCE_LABEL[s] ?? s;
  }
  protected originText(a: MediaAsset): string {
    if (a.source === 'mcp') {
      return [a.mcpServerId, a.mcpTool].filter(Boolean).join(' / ') || 'MCP';
    }
    if (a.source === 'upload') {
      return 'Eigener Upload';
    }
    return [a.provider, a.model].filter(Boolean).join(' · ') || '–';
  }
  protected cardLabel(a: MediaAsset): string {
    return `${this.kindLabel(a.kind)}: ${a.altText || this.statusBadge(a.status).label}`;
  }
  protected selectCheckboxLabel(a: MediaAsset): string {
    const target = a.altText?.trim() || a.id;
    return `Für Post verwenden: ${this.kindLabel(a.kind)} ${target}`;
  }
  protected isMissingAltText(a: MediaAsset): boolean {
    return a.selected && (a.kind === 'image' || a.kind === 'video') && !(a.altText ?? '').trim();
  }
  protected moveLabel(a: MediaAsset, direction: 'up' | 'down'): string {
    const target = a.altText || a.id;
    return direction === 'up'
      ? `${this.kindLabel(a.kind)} ${target} nach oben verschieben`
      : `${this.kindLabel(a.kind)} ${target} nach unten verschieben`;
  }
  protected readonly fileSize = formatFileSize;
  protected readonly duration = formatDuration;
}
