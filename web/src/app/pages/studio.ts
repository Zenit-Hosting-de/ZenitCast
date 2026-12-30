import {
  Component,
  ElementRef,
  OnInit,
  computed,
  effect,
  inject,
  resource,
  signal,
  viewChild,
} from '@angular/core';
import { ActivatedRoute, Router } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZDisclosure,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZInput,
  ZMetric,
  ZMetrics,
  ZNum,
  ZPageHeader,
  ZPanel,
  ZSelect,
  ZTabGroup,
  ZTabPanel,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { ApiError } from '../core/api-client';
import { BadgeStatus, formatDateTime, formatNumber, platformName, splitList } from '../core/format';
import {
  AutopilotMediaKind,
  BackendDataRequirement,
  BrandColorRoles,
  BrandStylePreset,
  BrandStyleProfile,
  MediaConfigDoc,
  MediaProviderConfigDoc,
  ReelAudioMode,
  SetupGuideStep,
  SetupGuideStepStatus,
  StorageBackend,
  StyleImportAccount,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';

type StudioTab = 'overview' | 'style' | 'settings' | 'guide';
type GuideStatusFilter = 'all' | 'ready' | 'missing' | 'optional';

function safeNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '–';
  }
  return formatNumber(value);
}

const VALID_TABS = new Set<StudioTab>(['overview', 'style', 'settings', 'guide']);

const CATEGORY_ORDER: { key: string; label: string }[] = [
  { key: 'infrastructure', label: 'Infrastruktur' },
  { key: 'instagram', label: 'Instagram / Meta' },
  { key: 'google_flow', label: 'Google Flow' },
  { key: 's3_storage', label: 'S3-Speicher' },
  { key: 'providers_mcp', label: 'Optionale Provider & MCP' },
  { key: 'autopilot', label: 'Autopilot & Insights' },
];

const HEX_COLOR_RE = /^#[0-9A-Fa-f]{6}$/;
const HASHTAG_RE = /^#?[\p{L}\p{N}_]+$/u;

const VISION_PROVIDER_LABELS: Record<string, string> = {
  gemini: 'Gemini',
  openai: 'OpenAI',
};

const COLOR_ROLE_FIELDS: { key: keyof BrandColorRoles; label: string; placeholder: string }[] = [
  { key: 'background', label: 'Hintergrund', placeholder: '#0E0E11' },
  { key: 'surface', label: 'Fläche', placeholder: '#1A1A22' },
  { key: 'accent', label: 'Akzent', placeholder: '#E11D48' },
  { key: 'text', label: 'Text', placeholder: '#F5F5F7' },
];

const STEP_STATUS_LABEL: Record<SetupGuideStepStatus, { label: string; badge: BadgeStatus }> = {
  ready: { label: 'Bereit', badge: 'success' },
  action_needed: { label: 'Einrichten', badge: 'warning' },
  optional: { label: 'Optional', badge: 'neutral' },
};

const SOURCE_LABEL: Record<string, string> = {
  env: 'Env',
  vault: 'Vault',
  oauth: 'OAuth',
  cli: 'CLI',
  ui: 'UI',
};

const MEDIA_PROVIDER_ORDER = [
  'gemini',
  'antigravity',
  'openart',
  'openai',
  'elevenlabs',
  'piper',
  'social-card',
  'custom',
];

const MEDIA_PROVIDER_LABELS: Record<string, string> = {
  gemini: 'Google Flow (Nano Banana & Veo)',
  antigravity: 'Antigravity (agy CLI)',
  openart: 'OpenArt',
  openai: 'OpenAI & Compatible',
  elevenlabs: 'ElevenLabs',
  piper: 'Piper (Lokale KI-Stimme)',
  'social-card': 'Social-Card (Zenit)',
  custom: 'Custom / ComfyUI / Webhook',
};

interface MediaProviderToggleRow {
  id: string;
  displayName: string;
  enabled: boolean;
}

const IMAGE_MODELS = [
  'gemini-nano-banana-3',
  'gemini-3-pro-image',
  'gemini-3.1-flash-image',
  'gemini-nano-banana-2.1',
];

const VIDEO_MODELS = [
  'veo-3.1-generate-preview',
  'veo-3.1-fast-generate-preview',
  'veo-3.1-lite-generate-preview',
  'gemini-omni-1.2-flash',
];

interface SettingsFormState {
  storageBackend: StorageBackend;
  s3Endpoint: string;
  s3Region: string;
  s3Bucket: string;
  s3Prefix: string;
  retentionDays: number;
  s3PathStyle: boolean;
  s3AllowPrivate: boolean;
  s3LocalMirror: boolean;
  autopilotEnabled: boolean;
  autopilotDailyTime: string;
  autopilotLookbackDays: number;
  autopilotMaxPostsPerDay: number;
  autopilotMediaKind: AutopilotMediaKind;
  autopilotUseImportedStyle: boolean;
  autopilotIncludeAudio: boolean;
  autopilotAutoApprove: boolean;
  autopilotAutoSchedule: boolean;
  defaultImageModel: string;
  defaultVideoModel: string;
  gcpProjectId: string;
  gcpLocation: string;
  brandVisualStyle: string;
  audioEnabledByDefault: boolean;
  autoMuxAudioWithVideo: boolean;
  reelAudioMode: ReelAudioMode;
  maxImageMB: number;
  maxVideoMB: number;
  maxAudioMB: number;
  maxAssetsPerDraft: number;
}

const DEFAULT_SETTINGS_FORM: SettingsFormState = {
  storageBackend: 'local',
  s3Endpoint: '',
  s3Region: 'eu-central-1',
  s3Bucket: '',
  s3Prefix: 'zenitcast/media',
  retentionDays: 60,
  s3PathStyle: true,
  s3AllowPrivate: false,
  s3LocalMirror: true,
  autopilotEnabled: false,
  autopilotDailyTime: '09:00',
  autopilotLookbackDays: 60,
  autopilotMaxPostsPerDay: 1,
  autopilotMediaKind: 'auto',
  autopilotUseImportedStyle: true,
  autopilotIncludeAudio: false,
  autopilotAutoApprove: false,
  autopilotAutoSchedule: false,
  defaultImageModel: 'gemini-nano-banana-3',
  defaultVideoModel: 'veo-3.1-generate-preview',
  gcpProjectId: '',
  gcpLocation: '',
  brandVisualStyle: '',
  audioEnabledByDefault: false,
  autoMuxAudioWithVideo: false,
  reelAudioMode: 'voiceover',
  maxImageMB: 16,
  maxVideoMB: 200,
  maxAudioMB: 32,
  maxAssetsPerDraft: 12,
};

function formFromConfig(cfg: MediaConfigDoc): SettingsFormState {
  const gemini: Partial<MediaProviderConfigDoc> = cfg.providers?.['gemini'] ?? {};
  const storage = cfg.storage;
  const s3 = storage?.s3;
  const ap = cfg.autopilot;
  const d = cfg.defaults;
  return {
    storageBackend: storage?.backend ?? 'local',
    s3Endpoint: s3?.endpoint ?? '',
    s3Region: s3?.region ?? 'eu-central-1',
    s3Bucket: s3?.bucket ?? '',
    s3Prefix: s3?.prefix ?? '',
    retentionDays: storage?.retentionDays ?? d?.retentionDays ?? 60,
    s3PathStyle: s3?.pathStyle ?? true,
    s3AllowPrivate: s3?.allowPrivate ?? false,
    s3LocalMirror: s3?.localMirror ?? true,
    autopilotEnabled: ap?.enabled ?? false,
    autopilotDailyTime: ap?.dailyTime ?? '09:00',
    autopilotLookbackDays: ap?.lookbackDays ?? 60,
    autopilotMaxPostsPerDay: ap?.maxPostsPerDay ?? 1,
    autopilotMediaKind: ap?.preferredMediaKind ?? 'auto',
    autopilotUseImportedStyle: ap?.useImportedStyle ?? true,
    autopilotIncludeAudio: ap?.includeAudio ?? false,
    autopilotAutoApprove: ap?.autoApprove ?? false,
    autopilotAutoSchedule: ap?.autoSchedule ?? false,
    defaultImageModel: gemini.defaultImageModel ?? 'gemini-nano-banana-3',
    defaultVideoModel: gemini.defaultVideoModel ?? 'veo-3.1-generate-preview',
    gcpProjectId: gemini.gcpProjectId ?? '',
    gcpLocation: gemini.gcpLocation ?? '',
    brandVisualStyle: d?.brandVisualStyle ?? '',
    audioEnabledByDefault: d?.audioEnabledByDefault ?? false,
    autoMuxAudioWithVideo: d?.autoMuxAudioWithVideo ?? false,
    reelAudioMode: d?.reelAudioMode || 'voiceover',
    maxImageMB: d?.maxImageMB ?? 16,
    maxVideoMB: d?.maxVideoMB ?? 200,
    maxAudioMB: d?.maxAudioMB ?? 32,
    maxAssetsPerDraft: d?.maxAssetsPerDraft ?? 12,
  };
}

function mergeFormIntoConfig(base: MediaConfigDoc, f: SettingsFormState): MediaConfigDoc {
  const existingGemini = base.providers?.['gemini'] ?? { enabled: false };
  const nextGemini: MediaProviderConfigDoc = {
    ...existingGemini,
    defaultImageModel: f.defaultImageModel.trim() || undefined,
    defaultVideoModel: f.defaultVideoModel.trim() || undefined,
    gcpProjectId: f.gcpProjectId.trim() || undefined,
    gcpLocation: f.gcpLocation.trim() || undefined,
  };
  return {
    ...base,
    providers: {
      ...(base.providers ?? {}),
      gemini: nextGemini,
    },
    mcpServers: base.mcpServers ?? [],
    routing: base.routing ?? {},
    defaults: {
      ...(base.defaults ?? {}),
      audioEnabledByDefault: f.audioEnabledByDefault,
      autoMuxAudioWithVideo: f.autoMuxAudioWithVideo,
      reelAudioMode: f.reelAudioMode || undefined,
      maxImageMB: f.maxImageMB,
      maxVideoMB: f.maxVideoMB,
      maxAudioMB: f.maxAudioMB,
      maxAssetsPerDraft: f.maxAssetsPerDraft,
      retentionDays: f.retentionDays,
      brandVisualStyle: f.brandVisualStyle.trim() || undefined,
    },
    storage: {
      backend: f.storageBackend,
      retentionDays: f.retentionDays,
      s3: {
        endpoint: f.s3Endpoint.trim() || undefined,
        region: f.s3Region.trim() || undefined,
        bucket: f.s3Bucket.trim() || undefined,
        prefix: f.s3Prefix.trim() || undefined,
        pathStyle: f.s3PathStyle,
        allowPrivate: f.s3AllowPrivate,
        timeoutSeconds: base.storage?.s3?.timeoutSeconds ?? 60,
        localMirror: f.s3LocalMirror,
      },
    },
    autopilot: {
      ...(base.autopilot ?? {}),
      enabled: f.autopilotEnabled,
      dailyTime: f.autopilotDailyTime.trim() || '09:00',
      lookbackDays: f.autopilotLookbackDays,
      maxPostsPerDay: f.autopilotMaxPostsPerDay,
      preferredMediaKind: f.autopilotMediaKind,
      useImportedStyle: f.autopilotUseImportedStyle,
      includeAudio: f.autopilotIncludeAudio,
      autoApprove: f.autopilotAutoApprove,
      autoSchedule: f.autopilotAutoSchedule,
    },
  };
}

function splitLines(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
}

function cloneProfile(p: BrandStyleProfile): BrandStyleProfile {
  return {
    ...p,
    colorPalette: [...(p.colorPalette ?? [])],
    visualElements: [...(p.visualElements ?? [])],
    colorRoles: p.colorRoles ? { ...p.colorRoles } : undefined,
    signatureHashtags: [...(p.signatureHashtags ?? [])],
    doRules: [...(p.doRules ?? [])],
    dontRules: [...(p.dontRules ?? [])],
    topSamples: [...(p.topSamples ?? [])],
  };
}

/**
 * Interactive /studio ("Stil & Autonomie") control center:
 * readiness assistant, Instagram/account brand style importer,
 * visual optimal-settings editor, and live backend data guide.
 */
@Component({
  selector: 'app-studio-page',
  imports: [
    LoadError,
    Loading,
    ZAlert,
    ZBadge,
    ZButton,
    ZDisclosure,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZInput,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZSelect,
    ZTabGroup,
    ZTabPanel,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  styles: [
    `
      .studio-step-grid {
        display: grid;
        gap: var(--space-4);
        grid-template-columns: repeat(auto-fit, minmax(min(100%, 34ch), 1fr));
      }

      .studio-step-card {
        display: grid;
        gap: var(--space-3);
        min-inline-size: 0;
        padding: var(--space-4);
        background: var(--surface-raised);
        border: thin solid var(--border);
        border-radius: var(--radius-md);
        align-content: space-between;
      }

      .studio-card-head {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
        justify-content: space-between;
      }

      .studio-metric-badge {
        justify-self: start;
      }

      .studio-account-list {
        display: grid;
        gap: var(--space-2);
      }

      .studio-account-card {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: center;
        justify-content: space-between;
        padding: var(--space-3);
        background: var(--surface-raised);
        border: thin solid var(--border);
        border-radius: var(--radius-sm);
        cursor: pointer;
      }

      .studio-account-card--selected {
        border-color: var(--accent);
      }

      .studio-account-radio {
        display: inline-flex;
        align-items: center;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .studio-palette-list {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .studio-swatch-item {
        display: inline-flex;
        align-items: center;
        gap: var(--space-2);
        padding: var(--space-1) var(--space-2);
        background: var(--surface-raised);
        border: thin solid var(--border);
        border-radius: var(--radius-sm);
      }

      .studio-swatch {
        inline-size: var(--space-5);
        block-size: var(--space-5);
        border-radius: var(--radius-sm);
        border: thin solid var(--border);
        flex: 0 0 auto;
      }

      .studio-color-input {
        max-inline-size: 16ch;
      }

      .studio-color-roles-grid {
        display: grid;
        gap: var(--space-3);
        grid-template-columns: repeat(auto-fit, minmax(min(100%, 16ch), 1fr));
      }

      .studio-sample-badges {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-1);
        align-items: center;
      }

      .studio-limit-select {
        max-inline-size: 24ch;
      }

      .studio-toggle-row {
        display: inline-flex;
        align-items: center;
        gap: var(--space-2);
      }

      .studio-copy-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .studio-copy-row input {
        flex: 1 1 28ch;
        min-inline-size: 0;
      }

      .studio-radio-group {
        display: grid;
        gap: var(--space-2);
      }

      .studio-radio-option {
        display: flex;
        align-items: flex-start;
        gap: var(--space-2);
        padding: var(--space-3);
        background: var(--surface-raised);
        border: thin solid var(--border);
        border-radius: var(--radius-sm);
        cursor: pointer;
      }

      .studio-radio-option--selected {
        border-color: var(--accent);
      }

      .studio-radio-option input {
        margin-block-start: var(--space-1);
      }

      .studio-disclosure-form {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: var(--space-3);
        min-inline-size: 0;
      }

      .studio-disclosure-form input[type='file'] {
        max-inline-size: 100%;
      }

      .studio-req-grid {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: var(--space-4);
      }

      .studio-req-card {
        display: grid;
        gap: var(--space-3);
        min-inline-size: 0;
        padding: var(--space-4);
        background: var(--surface-raised);
        border: thin solid var(--border);
        border-radius: var(--radius-md);
      }

      .studio-divider {
        padding-block-start: var(--space-3);
        border-block-start: thin solid var(--border);
      }

      .studio-snippet {
        white-space: normal;
        min-inline-size: 20ch;
        max-inline-size: 40ch;
      }

      .studio-provider-list {
        display: grid;
        gap: var(--space-2);
      }

      .studio-provider-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: center;
        justify-content: space-between;
        padding: var(--space-3);
        background: var(--surface-raised);
        border: thin solid var(--border);
        border-radius: var(--radius-sm);
      }

      .studio-provider-meta {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
        min-inline-size: 0;
      }

      .studio-provider-name {
        font-weight: 600;
      }

      .studio-guide-filters {
        display: flex;
        flex-wrap: wrap;
        align-items: flex-end;
        gap: var(--space-3);
      }

      .studio-guide-search {
        flex: 1 1 24ch;
        min-inline-size: 0;
      }

      .studio-guide-status {
        flex: 0 1 22ch;
        min-inline-size: 16ch;
      }

      .studio-guide-filter-count {
        margin: 0;
        color: var(--text-muted);
      }

      .studio-req-card dd,
      .studio-step-card p {
        overflow-wrap: anywhere;
      }

      @media (width < 40rem) {
        .studio-guide-search,
        .studio-guide-status,
        .studio-limit-select,
        .studio-color-input {
          max-inline-size: none;
          inline-size: 100%;
          flex-basis: 100%;
        }

        .studio-copy-row {
          align-items: stretch;
        }

        .studio-copy-row > button {
          justify-content: center;
        }
      }
    `,
  ],
  template: `
    <z-page-header
      title="Stil &amp; Autonomie"
      sub="Einrichtungsassistent, Instagram-/Konto-Stilimport, Optimal-Konfiguration und Backend-Daten-Anleitung."
    >
      <button
        zBtn="ghost"
        type="button"
        [loading]="guideRes.isLoading() || styleRes.isLoading() || settingsRes.isLoading()"
        [disabled]="guideRes.isLoading() || styleRes.isLoading() || settingsRes.isLoading()"
        (click)="reloadAll()"
      >
        Aktualisieren
      </button>
    </z-page-header>

    <z-tab-group
      ariaLabel="Bereiche von Stil & Autonomie"
      [value]="tab()"
      (valueChange)="changeTab($event)"
    >
      <z-tab-panel value="overview" label="Übersicht & Assistent">
        @if (guideRes.error()) {
          <app-load-error
            title="Der Einrichtungsassistent konnte nicht geladen werden"
            [error]="guideRes.error()"
            (retry)="guideRes.reload()"
          />
        } @else if (guideRes.isLoading() && !guideRes.hasValue()) {
          <app-loading label="Einrichtungsstatus wird geladen" />
        } @else if (guide(); as g) {
          <div class="app-content">
            <section aria-label="Bereitschafts-Kennzahlen">
              <z-panel flush>
                <z-metrics>
                  <z-metric
                    label="Bereitschaft"
                    [value]="percentValue(g.readinessPercent)"
                    [sub]="g.autonomousReady ? 'Voll einsatzbereit' : 'Schritte offen'"
                  />
                  <z-metric
                    label="Schritte bereit"
                    [value]="num(g.completedSteps) + ' / ' + num(g.totalSteps)"
                    sub="Einrichtungs-Checkliste"
                  />
                  <div class="z-metric" role="group" aria-label="Autonom-Modus">
                    <span class="z-metric__label">Autonom-Modus</span>
                    <z-badge
                      class="studio-metric-badge"
                      [status]="g.autonomousReady ? 'success' : 'warning'"
                      dot
                      >{{ g.autonomousReady ? 'Bereit' : 'Einrichten' }}</z-badge
                    >
                    <span class="z-metric__sub">{{
                      g.autonomousReady
                        ? 'Täglicher Autopilot startklar'
                        : 'Empfohlene Schritte prüfen'
                    }}</span>
                  </div>
                  <z-metric
                    label="Aufbewahrung"
                    [value]="num(currentRetentionDays()) + ' Tage'"
                    sub="Optimal-Standard: 60 Tage"
                  />
                </z-metrics>
              </z-panel>
            </section>

            <z-panel title="Einrichtungs-Schritte" headingLevel="2">
              @if (g.steps.length === 0) {
                <z-empty-state title="Keine Einrichtungsschritte vorhanden">
                  Der Server hat noch keine Checkliste gemeldet.
                </z-empty-state>
              } @else {
                <div class="studio-step-grid">
                  @for (step of g.steps; track step.id) {
                    <article class="studio-step-card">
                      <div class="app-content">
                        <div class="studio-card-head">
                          <h3 class="app-subheading">{{ step.title }}</h3>
                          <z-badge [status]="stepBadge(step.status).badge" dot>{{
                            stepBadge(step.status).label
                          }}</z-badge>
                        </div>
                        <p class="app-text">{{ step.summary }}</p>
                        @if (step.optimalDefault) {
                          <p class="app-text z-muted">
                            <strong>Optimal-Standard:</strong> {{ step.optimalDefault }}
                          </p>
                        }
                      </div>
                      <div class="z-cluster">
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          [attr.aria-label]="
                            step.title + ': ' + (step.status === 'ready' ? 'Ansehen' : 'Einrichten')
                          "
                          (click)="jumpToStep(step)"
                        >
                          {{ step.status === 'ready' ? 'Ansehen' : 'Einrichten' }}
                        </button>
                      </div>
                    </article>
                  }
                </div>
              }
            </z-panel>
          </div>
        }
      </z-tab-panel>

      <z-tab-panel value="style" label="Stil-Import (Instagram & Konten)">
        @if (styleRes.error()) {
          <app-load-error
            title="Der Markenstil konnte nicht geladen werden"
            [error]="styleRes.error()"
            (retry)="styleRes.reload()"
          />
        } @else if (styleRes.isLoading() && !styleRes.hasValue()) {
          <app-loading label="Markenstil wird geladen" />
        } @else if (styleState(); as st) {
          <div class="app-content">
            @if (!canImport()) {
              <z-alert status="info" icon="info" title="Schreibgeschützte Ansicht">
                Nur Redaktion und Admins können einen Stil aus Konten oder Beispiel-Captions
                analysieren. Das Speichern und Aktivieren erfordert Admin-Rechte.
              </z-alert>
            } @else if (!isAdmin()) {
              <z-alert status="info" icon="info" title="Vorschau-Modus (Redaktion)">
                Du kannst den Markenstil analysieren und in der Vorschau bearbeiten. Zum dauerhaften
                Speichern und Aktivieren sind Admin-Rechte erforderlich.
              </z-alert>
            }

            @if (importError()) {
              <z-alert role="alert" status="danger" icon="error" title="Stil-Import fehlgeschlagen">
                {{ importError() }}
              </z-alert>
            }

            @if (importWarnings().length > 0 || importVisionError()) {
              <z-alert status="warning" icon="warning" title="Hinweise zum Stil-Import">
                @if (importVisionError()) {
                  <p class="app-text">
                    <strong>Vision-KI:</strong> {{ importVisionError() }}
                  </p>
                }
                @for (w of importWarnings(); track $index) {
                  <p class="app-text">{{ w }}</p>
                }
              </z-alert>
            }

            <z-panel title="Aus verbundenem Konto importieren" headingLevel="2">
              <div class="app-content">
                <div class="z-cluster">
                  @if (st.visionReady) {
                    <z-badge status="success" dot>
                      Vision-KI bereit ({{ visionProviderLabel(st.visionProvider) }})
                    </z-badge>
                  } @else {
                    <z-badge status="neutral">Nur Pixel-Analyse (Vision-KI optional)</z-badge>
                  }
                </div>

                @if (st.accounts.length === 0) {
                  <z-empty-state title="Noch kein Konto für den Stil-Import verbunden">
                    Verbinde zuerst ein Instagram- oder Social-Konto unter „Konten“ oder nutze unten
                    den manuellen Stil-Import mit Beispiel-Captions.
                  </z-empty-state>
                } @else {
                  <fieldset class="app-fieldset">
                    <legend>Konto auswählen</legend>
                    <div class="studio-account-list">
                      @for (acc of st.accounts; track acc.id) {
                        <label
                          class="studio-account-card"
                          [class.studio-account-card--selected]="selectedAccountId() === acc.id"
                        >
                          <span class="studio-account-radio">
                            <input
                              type="radio"
                              name="style-import-account"
                              [value]="acc.id"
                              [checked]="selectedAccountId() === acc.id"
                              [disabled]="!canImport()"
                              (change)="selectImportAccount(acc.id)"
                            />
                            <span>
                              <strong>{{ acc.displayName }}</strong>
                              @if (acc.handle) {
                                <span class="z-mono z-muted"> {{ acc.handle }}</span>
                              }
                            </span>
                          </span>
                          <span class="z-cluster">
                            @if (acc.recommended) {
                              <z-badge status="success" dot>Empfohlen</z-badge>
                            }
                            <z-badge status="neutral">{{ accountPlatformLabel(acc) }}</z-badge>
                          </span>
                        </label>
                      }
                    </div>
                  </fieldset>

                  <div class="app-row app-row--top">
                    <z-field
                      label="Anzahl Beiträge"
                      for="style-import-limit"
                      class="studio-limit-select"
                    >
                      <z-select>
                        <select
                          id="style-import-limit"
                          [value]="importLimit()"
                          [disabled]="!canImport()"
                          (change)="importLimit.set(+$any($event.target).value)"
                        >
                          <option value="6">6 Beiträge</option>
                          <option value="12">12 Beiträge (empfohlen)</option>
                          <option value="20">20 Beiträge</option>
                        </select>
                      </z-select>
                    </z-field>
                    <z-field
                      label="Stil-Hinweise (optional)"
                      for="style-import-notes"
                      hint="z. B. Fokus auf ruhige Produktfotos oder lockere Du-Ansprache"
                    >
                      <input
                        zInput
                        id="style-import-notes"
                        [value]="styleNotes()"
                        [disabled]="!canImport()"
                        (input)="styleNotes.set($any($event.target).value)"
                        placeholder="Optionale Hinweise für die Analyse"
                      />
                    </z-field>
                  </div>

                  <div class="studio-toggle-row">
                    <z-toggle
                      [checked]="useVision()"
                      (checkedChange)="useVision.set($event)"
                      [disabled]="!canImport() || !st.visionReady"
                      ariaLabelledby="style-use-vision-label"
                    />
                    <span id="style-use-vision-label">Vision-KI für Bildaufbau nutzen</span>
                  </div>

                  <div class="z-cluster">
                    <button
                      zBtn="primary"
                      type="button"
                      [loading]="importing()"
                      [disabled]="!canImport() || !selectedAccountId() || importing()"
                      (click)="importFromAccount()"
                    >
                      Stil aus Konto analysieren
                    </button>
                  </div>
                }

                <z-disclosure
                  title="Screenshots / Bilder hochladen (Vision-KI)"
                  summary="1–6 PNG-, JPEG- oder WebP-Bilder analysieren (max. 8 MiB je Bild)"
                >
                  <div class="app-form studio-disclosure-form">
                    <z-field
                      label="Screenshots oder Referenzbilder"
                      for="style-upload-images"
                      hint="Erlaubt sind PNG, JPEG und WebP (SVG/HTML wird aus Sicherheitsgründen abgewiesen)."
                    >
                      <input
                        id="style-upload-images"
                        type="file"
                        multiple
                        accept="image/png,image/jpeg,image/webp"
                        [disabled]="!canImport() || importing()"
                        (change)="onUploadFilesSelected($event)"
                      />
                    </z-field>
                    @if (selectedUploadFiles().length > 0) {
                      <p class="app-text z-muted">
                        {{ selectedUploadFiles().length }} Datei(en) ausgewählt:
                        {{ uploadFileNames() }}
                      </p>
                    }
                    <div class="z-cluster">
                      <button
                        zBtn="secondary"
                        type="button"
                        [loading]="importing()"
                        [disabled]="!canImport() || importing() || selectedUploadFiles().length === 0"
                        (click)="importFromImages()"
                      >
                        Bilder analysieren
                      </button>
                    </div>
                  </div>
                </z-disclosure>

                <z-disclosure
                  title="Website &amp; Design-Tokens importieren"
                  summary="CSS-Variablen, Schriften, theme-color und og:image einer Website auslesen"
                >
                  <div class="app-form studio-disclosure-form">
                    <z-field
                      label="Website-URL"
                      for="style-import-url"
                      hint="z. B. https://zenit-hosting.de (private/lokale Adressen werden blockiert)."
                    >
                      <input
                        zInput
                        id="style-import-url"
                        type="url"
                        [value]="styleImportUrl()"
                        [disabled]="!canImport() || importing()"
                        (input)="styleImportUrl.set($any($event.target).value)"
                        placeholder="https://zenit-hosting.de"
                      />
                    </z-field>
                    <div class="z-cluster">
                      <button
                        zBtn="secondary"
                        type="button"
                        [loading]="importing()"
                        [disabled]="!canImport() || importing() || !styleImportUrl().trim()"
                        (click)="importFromWebsite()"
                      >
                        Design-Tokens importieren
                      </button>
                    </div>
                  </div>
                </z-disclosure>

                <z-disclosure
                  title="Manueller Stil-Import (Beispiel-Captions)"
                  summary="Ohne Konto-Zugriff eigene Texte analysieren"
                >
                  <div class="app-form studio-disclosure-form">
                    <z-field
                      label="Beispiel-Captions"
                      for="style-manual-captions"
                      hint="Eine Beispiel-Caption pro Zeile einfügen."
                    >
                      <textarea
                        zInput
                        id="style-manual-captions"
                        rows="5"
                        [value]="manualCaptions()"
                        [disabled]="!canImport()"
                        (input)="updateManualCaptions($any($event.target).value)"
                        placeholder="Willkommen zum neuen Release! #zenitcast #cloud"
                      ></textarea>
                    </z-field>
                    <z-field label="Stil-Hinweise (optional)" for="style-manual-notes">
                      <input
                        zInput
                        id="style-manual-notes"
                        [value]="styleNotes()"
                        [disabled]="!canImport()"
                        (input)="styleNotes.set($any($event.target).value)"
                        placeholder="z. B. Modern, technisch, klare CTAs"
                      />
                    </z-field>
                    <div class="z-cluster">
                      <button
                        zBtn="secondary"
                        type="button"
                        [loading]="importing()"
                        [disabled]="!canImport() || importing()"
                        (click)="importFromManualCaptions()"
                      >
                        Captions analysieren
                      </button>
                    </div>
                  </div>
                </z-disclosure>
              </div>
            </z-panel>

            <z-panel title="Stil-Presets &amp; JSON-Austausch" headingLevel="2">
              <div class="app-content studio-disclosure-form">
                @if (presetsRes.error()) {
                  <app-load-error
                    title="Stil-Presets konnten nicht geladen werden"
                    [error]="presetsRes.error()"
                    (retry)="presetsRes.reload()"
                  />
                }
                @if (presetError()) {
                  <z-alert role="alert" status="danger" icon="error" title="Preset-Fehler">
                    {{ presetError() }}
                  </z-alert>
                }
                @if (presets().length === 0) {
                  <p class="app-text z-subtle">
                    Noch keine Stil-Presets gespeichert. Speichere das aktive Profil unten als
                    wiederverwendbares Preset oder importiere eine JSON-Datei.
                  </p>
                } @else {
                  <div class="studio-account-list">
                    @for (preset of presets(); track preset.id) {
                      <div class="studio-account-card">
                        <span>
                          <strong>{{ preset.name }}</strong>
                          @if (preset.description) {
                            <span class="z-muted"> · {{ preset.description }}</span>
                          }
                        </span>
                        <span class="z-cluster">
                          <button
                            zBtn="secondary"
                            size="sm"
                            type="button"
                            [disabled]="!canImport()"
                            (click)="applyPreset(preset)"
                          >
                            Laden
                          </button>
                          @if (isAdmin()) {
                            <button
                              zBtn="ghost"
                              size="sm"
                              type="button"
                              [disabled]="presetBusy()"
                              (click)="deletePreset(preset)"
                            >
                              Löschen
                            </button>
                          }
                        </span>
                      </div>
                    }
                  </div>
                }

                <div class="app-row app-row--top">
                  @if (isAdmin() && styleDraft()) {
                    <z-field label="Neues Preset-Name" for="style-preset-name">
                      <input
                        zInput
                        id="style-preset-name"
                        [value]="presetName()"
                        (input)="presetName.set($any($event.target).value)"
                        placeholder="z. B. Zenit Dark-Tech"
                      />
                    </z-field>
                    <z-field label="Beschreibung (optional)" for="style-preset-desc">
                      <input
                        zInput
                        id="style-preset-desc"
                        [value]="presetDescription()"
                        (input)="presetDescription.set($any($event.target).value)"
                        placeholder="z. B. Produktupdates & Changelogs"
                      />
                    </z-field>
                    <button
                      zBtn="secondary"
                      type="button"
                      [loading]="presetBusy()"
                      [disabled]="presetBusy() || !presetName().trim()"
                      (click)="saveCurrentAsPreset()"
                    >
                      Als Preset speichern
                    </button>
                  }
                </div>

                <div class="z-cluster">
                  @if (styleDraft()) {
                    <button zBtn="ghost" size="sm" type="button" (click)="exportStyleJson()">
                      Profil als JSON exportieren
                    </button>
                  }
                  @if (canImport()) {
                    <label class="z-muted" for="style-json-import">
                      JSON importieren:
                      <input
                        id="style-json-import"
                        type="file"
                        accept="application/json,.json"
                        (change)="importStyleJson($event)"
                      />
                    </label>
                  }
                </div>
              </div>
            </z-panel>

            <z-panel title="Stil-Profil-Editor" headingLevel="2">
              @if (styleDraft(); as draft) {
                <form
                  class="app-content"
                  novalidate
                  (submit)="$event.preventDefault(); saveStyle()"
                >
                  @if (styleSaveError()) {
                    <z-alert
                      role="alert"
                      status="danger"
                      icon="error"
                      title="Markenstil nicht gespeichert"
                    >
                      {{ styleSaveError() }}
                    </z-alert>
                  }

                  <div class="z-cluster">
                    @if (hasUnsavedStylePreview()) {
                      <z-badge status="warning" dot>Vorschau (noch nicht gespeichert)</z-badge>
                    } @else {
                      <z-badge status="success" dot>Aktiv</z-badge>
                    }
                    @if (draft.sourceHandle) {
                      <z-badge status="info">{{ draft.sourceHandle }}</z-badge>
                    }
                    <span class="z-muted">
                      {{ num(draft.sampleCount) }} Beiträge · {{ num(draft.analyzedImages) }} Bilder
                      analysiert
                      @if (draft.importedAt) {
                        · Stand {{ dateTime(draft.importedAt) }}
                      }
                    </span>
                  </div>

                  <div class="z-cluster" aria-label="Medien-Mix und Analyse-Zusammenfassung">
                    <z-badge status="neutral">{{ num(draft.imageCount ?? 0) }} Bilder</z-badge>
                    <z-badge status="neutral">{{ num(draft.videoCount ?? 0) }} Videos</z-badge>
                    <z-badge status="neutral"
                      >{{ num(draft.carouselCount ?? 0) }} Karussells</z-badge
                    >
                    @if ((draft.visionAnalyzedImages ?? 0) > 0) {
                      <z-badge status="info" dot>
                        Vision-KI: {{ num(draft.visionAnalyzedImages) }} Bilder{{
                          draft.visionProvider
                            ? ' (' + visionProviderLabel(draft.visionProvider) + ')'
                            : ''
                        }}
                      </z-badge>
                    }
                  </div>

                  <fieldset class="app-fieldset">
                    <legend>Farbpalette</legend>
                    <div class="app-content">
                      @if (draft.colorPalette.length === 0) {
                        <p class="app-text z-subtle">Noch keine Farben hinterlegt.</p>
                      } @else {
                        <div class="studio-palette-list">
                          @for (color of draft.colorPalette; track color) {
                            <div class="studio-swatch-item">
                              <span
                                class="studio-swatch"
                                [style.background]="safeHex(color)"
                                [attr.aria-hidden]="true"
                              ></span>
                              <span class="z-mono">{{ color }}</span>
                              @if (canImport()) {
                                <button
                                  zBtn="ghost"
                                  size="sm"
                                  type="button"
                                  [attr.aria-label]="'Farbe ' + color + ' entfernen'"
                                  (click)="removeColor(color)"
                                >
                                  ×
                                </button>
                              }
                            </div>
                          }
                        </div>
                      }
                      @if (canImport()) {
                        <div class="app-row">
                          <z-field
                            label="Farbe hinzufügen (Hex)"
                            for="style-add-color"
                            class="studio-color-input"
                            [error]="colorError()"
                          >
                            <input
                              zInput
                              mono
                              id="style-add-color"
                              [invalid]="!!colorError()"
                              [value]="newColorHex()"
                              (input)="updateNewColorHex($any($event.target).value)"
                              placeholder="#E11D48"
                            />
                          </z-field>
                          <button zBtn="secondary" type="button" (click)="addColor()">
                            Farbe hinzufügen
                          </button>
                        </div>
                      }
                    </div>
                  </fieldset>

                  <fieldset class="app-fieldset">
                    <legend>Farbrollen</legend>
                    <div class="app-content">
                      @if (configuredColorRoles(draft).length > 0) {
                        <div class="studio-palette-list">
                          @for (item of configuredColorRoles(draft); track item.key) {
                            <div
                              class="studio-swatch-item"
                              [attr.aria-label]="item.label + ': ' + item.value"
                            >
                              <span
                                class="studio-swatch"
                                [style.background]="safeHex(item.value)"
                                [attr.aria-hidden]="true"
                              ></span>
                              <span>{{ item.label }}</span>
                              <span class="z-mono">{{ item.value }}</span>
                            </div>
                          }
                        </div>
                      } @else {
                        <p class="app-text z-subtle">Noch keine Farbrollen zugewiesen.</p>
                      }
                      <div class="studio-color-roles-grid">
                        @for (role of colorRoleFields; track role.key) {
                          <z-field
                            [label]="role.label"
                            [for]="'style-color-role-' + role.key"
                            [error]="colorRoleErrors()[role.key] ?? ''"
                          >
                            <input
                              zInput
                              mono
                              [id]="'style-color-role-' + role.key"
                              [value]="draft.colorRoles?.[role.key] ?? ''"
                              [disabled]="!isAdmin()"
                              [invalid]="!!colorRoleErrors()[role.key]"
                              [placeholder]="role.placeholder"
                              (input)="updateColorRole(role.key, $any($event.target).value)"
                            />
                          </z-field>
                        }
                      </div>
                    </div>
                  </fieldset>

                  <div class="app-form">
                    <z-field label="Bildstil (Visual Style)" for="style-visual-style">
                      <textarea
                        zInput
                        id="style-visual-style"
                        rows="3"
                        [value]="draft.visualStyle"
                        [readOnly]="!canImport()"
                        (input)="updateStyleField('visualStyle', $any($event.target).value)"
                      ></textarea>
                    </z-field>

                    <div class="app-row app-row--top">
                      <z-field label="Lichtstimmung" for="style-lighting-mood">
                        <input
                          zInput
                          id="style-lighting-mood"
                          [value]="draft.lightingMood ?? ''"
                          [readOnly]="!canImport()"
                          (input)="updateStyleField('lightingMood', $any($event.target).value)"
                        />
                      </z-field>
                      <z-field label="Komposition" for="style-composition">
                        <input
                          zInput
                          id="style-composition"
                          [value]="draft.composition ?? ''"
                          [readOnly]="!canImport()"
                          (input)="updateStyleField('composition', $any($event.target).value)"
                        />
                      </z-field>
                    </div>

                    <div class="app-row app-row--top">
                      <z-field label="Bevorzugtes Seitenverhältnis" for="style-aspect-ratio">
                        <z-select>
                          <select
                            id="style-aspect-ratio"
                            [value]="draft.preferredAspectRatio || '4:5'"
                            [disabled]="!canImport()"
                            (change)="
                              updateStyleField('preferredAspectRatio', $any($event.target).value)
                            "
                          >
                            <option value="4:5">4:5 (Instagram Feed)</option>
                            <option value="1:1">1:1 (Quadrat)</option>
                            <option value="16:9">16:9 (Querformat)</option>
                            <option value="9:16">9:16 (Reels / Hochformat)</option>
                            <option value="4:3">4:3 (Klassisch)</option>
                          </select>
                        </z-select>
                      </z-field>
                      <z-field label="Bevorzugter Medientyp" for="style-media-kind">
                        <z-select>
                          <select
                            id="style-media-kind"
                            [value]="draft.preferredMediaKind || 'image'"
                            [disabled]="!canImport()"
                            (change)="
                              updateStyleField('preferredMediaKind', $any($event.target).value)
                            "
                          >
                            <option value="image">Bild</option>
                            <option value="video">Video</option>
                            <option value="audio">Audio</option>
                          </select>
                        </z-select>
                      </z-field>
                    </div>

                    <div class="app-row app-row--top">
                      <z-field label="Tonalität / Ansprache" for="style-tone">
                        <input
                          zInput
                          id="style-tone"
                          [value]="draft.tone ?? ''"
                          [readOnly]="!canImport()"
                          (input)="updateStyleField('tone', $any($event.target).value)"
                        />
                      </z-field>
                      <z-field label="Schreibstil" for="style-writing-style">
                        <input
                          zInput
                          id="style-writing-style"
                          [value]="draft.writingStyle ?? ''"
                          [readOnly]="!canImport()"
                          (input)="updateStyleField('writingStyle', $any($event.target).value)"
                        />
                      </z-field>
                    </div>

                    <div class="app-row app-row--top">
                      <z-field label="Emoji-Nutzung" for="style-emoji-usage">
                        <z-select>
                          <select
                            id="style-emoji-usage"
                            [value]="draft.emojiUsage || 'Keine'"
                            [disabled]="!canImport()"
                            (change)="updateStyleField('emojiUsage', $any($event.target).value)"
                          >
                            <option value="Keine">Keine</option>
                            <option value="Sparsam">Sparsam</option>
                            <option value="Ausgewogen">Ausgewogen</option>
                            <option value="Lebendig">Lebendig</option>
                          </select>
                        </z-select>
                      </z-field>
                      <z-field label="CTA-Stil" for="style-cta-style">
                        <input
                          zInput
                          id="style-cta-style"
                          [value]="draft.ctaStyle ?? ''"
                          [readOnly]="!canImport()"
                          (input)="updateStyleField('ctaStyle', $any($event.target).value)"
                        />
                      </z-field>
                    </div>

                    <z-field
                      label="Marken-Hashtags"
                      for="style-hashtags"
                      hint="Kommagetrennt, z. B. zenitcast, cloud, hosting"
                      [error]="hashtagError()"
                    >
                      <input
                        zInput
                        id="style-hashtags"
                        [invalid]="!!hashtagError()"
                        [value]="draft.signatureHashtags.join(', ')"
                        [readOnly]="!canImport()"
                        (input)="updateStyleHashtags($any($event.target).value)"
                      />
                    </z-field>

                    <div class="app-row app-row--top">
                      <z-field label="Do-Regeln" for="style-do-rules" hint="Eine Regel pro Zeile.">
                        <textarea
                          zInput
                          id="style-do-rules"
                          rows="4"
                          [value]="
                            draft.doRules.join(
                              '
'
                            )
                          "
                          [readOnly]="!canImport()"
                          (input)="updateStyleRules('doRules', $any($event.target).value)"
                        ></textarea>
                      </z-field>
                      <z-field
                        label="Don't-Regeln"
                        for="style-dont-rules"
                        hint="Eine Regel pro Zeile."
                      >
                        <textarea
                          zInput
                          id="style-dont-rules"
                          rows="4"
                          [value]="
                            draft.dontRules.join(
                              '
'
                            )
                          "
                          [readOnly]="!canImport()"
                          (input)="updateStyleRules('dontRules', $any($event.target).value)"
                        ></textarea>
                      </z-field>
                    </div>
                    <div class="app-content studio-divider">
                      <h3 class="app-subheading">Bildaufbau &amp; Design-Analyse</h3>
                      <div class="app-form">
                        <div class="app-row app-row--top">
                          <z-field label="Bildaufbau & Layout" for="style-layout-pattern">
                            <input
                              zInput
                              id="style-layout-pattern"
                              [value]="draft.layoutPattern ?? ''"
                              [disabled]="!isAdmin()"
                              (input)="updateStyleField('layoutPattern', $any($event.target).value)"
                            />
                          </z-field>
                          <z-field label="Grafikstil" for="style-graphic-style">
                            <input
                              zInput
                              id="style-graphic-style"
                              [value]="draft.graphicStyle ?? ''"
                              [disabled]="!isAdmin()"
                              (input)="updateStyleField('graphicStyle', $any($event.target).value)"
                            />
                          </z-field>
                        </div>
                        <div class="app-row app-row--top">
                          <z-field label="Typografie" for="style-typography-style">
                            <input
                              zInput
                              id="style-typography-style"
                              [value]="draft.typographyStyle ?? ''"
                              [disabled]="!isAdmin()"
                              (input)="
                                updateStyleField('typographyStyle', $any($event.target).value)
                              "
                            />
                          </z-field>
                          <z-field label="Text-Overlays" for="style-text-overlay-style">
                            <input
                              zInput
                              id="style-text-overlay-style"
                              [value]="draft.textOverlayStyle ?? ''"
                              [disabled]="!isAdmin()"
                              (input)="
                                updateStyleField('textOverlayStyle', $any($event.target).value)
                              "
                            />
                          </z-field>
                        </div>
                        <div class="app-row app-row--top">
                          <z-field label="Hintergrund" for="style-background-style">
                            <input
                              zInput
                              id="style-background-style"
                              [value]="draft.backgroundStyle ?? ''"
                              [disabled]="!isAdmin()"
                              (input)="
                                updateStyleField('backgroundStyle', $any($event.target).value)
                              "
                            />
                          </z-field>
                          <z-field label="Video- & Reel-Stil" for="style-video-style">
                            <input
                              zInput
                              id="style-video-style"
                              [value]="draft.videoStyle ?? ''"
                              [disabled]="!isAdmin()"
                              (input)="updateStyleField('videoStyle', $any($event.target).value)"
                            />
                          </z-field>
                        </div>
                        <z-field
                          label="Wiederkehrende Elemente (Komma-getrennt)"
                          for="style-visual-elements"
                          hint="z. B. Rahmen, Logo-Badge, Schattenverlauf"
                        >
                          <input
                            zInput
                            id="style-visual-elements"
                            [value]="(draft.visualElements ?? []).join(', ')"
                            [disabled]="!isAdmin()"
                            (input)="updateVisualElements($any($event.target).value)"
                          />
                        </z-field>
                      </div>
                    </div>

                    <div class="app-content studio-divider">
                      <h3 class="app-subheading">KI-Prompt-Leitfäden</h3>
                      <div class="app-form">
                        <z-field
                          label="Bild-Prompt-Leitfaden (Nano Banana)"
                          for="style-image-prompt-guide"
                        >
                          <textarea
                            zInput
                            id="style-image-prompt-guide"
                            rows="3"
                            [value]="draft.imagePromptGuide ?? ''"
                            [disabled]="!isAdmin()"
                            (input)="
                              updateStyleField('imagePromptGuide', $any($event.target).value)
                            "
                          ></textarea>
                        </z-field>
                        <z-field
                          label="Video-Prompt-Leitfaden (Veo 3.1)"
                          for="style-video-prompt-guide"
                        >
                          <textarea
                            zInput
                            id="style-video-prompt-guide"
                            rows="3"
                            [value]="draft.videoPromptGuide ?? ''"
                            [disabled]="!isAdmin()"
                            (input)="
                              updateStyleField('videoPromptGuide', $any($event.target).value)
                            "
                          ></textarea>
                        </z-field>
                      </div>
                    </div>
                  </div>

                  @if (draft.topSamples.length > 0) {
                    <div class="app-content studio-divider">
                      <h3 class="app-subheading">Analysierte Top-Beiträge</h3>
                      <z-table-container ariaLabel="Analysierte Top-Beiträge">
                        <table zTable>
                          <caption class="z-visually-hidden">
                            Analysierte Beiträge aus dem Stil-Import
                          </caption>
                          <thead>
                            <tr>
                              <th scope="col">Typ</th>
                              <th scope="col">Caption-Vorschau</th>
                              <th scope="col" zNum>Likes</th>
                              <th scope="col" zNum>Kommentare</th>
                              <th scope="col">Datum</th>
                            </tr>
                          </thead>
                          <tbody>
                            @for (sample of draft.topSamples; track sample.id) {
                              <tr>
                                <td>
                                  <div class="studio-sample-badges">
                                    <z-badge status="neutral">{{ sample.mediaType }}</z-badge>
                                    @if (sample.isReel) {
                                      <z-badge status="info">Reel</z-badge>
                                    }
                                    @if (sample.aspectRatio) {
                                      <z-badge status="neutral">{{ sample.aspectRatio }}</z-badge>
                                    }
                                    @if ((sample.slideCount ?? 0) > 0) {
                                      <z-badge status="neutral">
                                        {{ num(sample.slideCount) }} Slides
                                      </z-badge>
                                    }
                                  </div>
                                </td>
                                <td class="studio-snippet">
                                  @if (safeUrl(sample.permalink); as url) {
                                    <a [href]="url" target="_blank" rel="noopener noreferrer"
                                      >{{ sample.captionPreview || '(ohne Text)'
                                      }}<span class="z-visually-hidden">
                                        (öffnet in neuem Tab)</span
                                      ></a
                                    >
                                  } @else {
                                    {{ sample.captionPreview || '(ohne Text)' }}
                                  }
                                </td>
                                <td class="z-mono" zNum>{{ num(sample.likes ?? 0) }}</td>
                                <td class="z-mono" zNum>{{ num(sample.comments ?? 0) }}</td>
                                <td class="z-mono">{{ dateTime(sample.timestamp) }}</td>
                              </tr>
                            }
                          </tbody>
                        </table>
                      </z-table-container>
                    </div>
                  }

                  <div class="z-cluster studio-divider">
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="applyToDefaults()"
                        (checkedChange)="applyToDefaults.set($event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="style-apply-defaults-label"
                      />
                      <span id="style-apply-defaults-label">Als Standard-Bildstil übernehmen</span>
                    </div>
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="applyToAutopilot()"
                        (checkedChange)="applyToAutopilot.set($event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="style-apply-autopilot-label"
                      />
                      <span id="style-apply-autopilot-label">
                        Für täglichen Autopilot aktivieren
                      </span>
                    </div>
                  </div>

                  @if (isAdmin()) {
                    <div class="z-cluster">
                      <button
                        zBtn="primary"
                        type="submit"
                        [loading]="savingStyle()"
                        [disabled]="savingStyle()"
                      >
                        Stil speichern &amp; aktivieren
                      </button>
                    </div>
                  } @else {
                    <p class="app-text z-subtle">
                      Nur Admins können das Stil-Profil speichern und aktivieren.
                    </p>
                  }
                </form>
              } @else {
                <z-empty-state title="Noch kein Stil-Profil vorhanden">
                  Analysiere oben ein verbundenes Konto (z. B. Instagram) oder füge
                  Beispiel-Captions ein, um ein Markenstil-Profil zu erstellen.
                </z-empty-state>
              }
            </z-panel>
          </div>
        }
      </z-tab-panel>

      <z-tab-panel value="settings" label="Optimal-Konfiguration">
        @if (settingsRes.error()) {
          <app-load-error
            title="Die Medien-Konfiguration konnte nicht geladen werden"
            [error]="settingsRes.error()"
            (retry)="settingsRes.reload()"
          />
        } @else if (settingsRes.isLoading() && !settingsRes.hasValue()) {
          <app-loading label="Optimal-Konfiguration wird geladen" />
        } @else if (settingsData(); as sd) {
          <div class="app-content">
            <div class="z-cluster">
              <z-badge status="info">Version {{ num(sd.version) }}</z-badge>
              @if (settingsDirty()) {
                <z-badge status="warning" dot>Ungespeicherte Änderungen</z-badge>
              }
              @if (isAdmin()) {
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [disabled]="savingSettings()"
                  (click)="loadOptimalDefaults()"
                >
                  Optimal-Standard laden
                </button>
              }
            </div>

            @if (!isAdmin()) {
              <z-alert status="info" icon="info" title="Schreibgeschützte Ansicht">
                Nur Admins können die Optimal-Konfiguration speichern oder auf die Standardwerte
                zurücksetzen.
              </z-alert>
            }

            <z-panel title="Medien-Anbieter aktivieren" headingLevel="2">
              <div class="app-content">
                @if (providerError()) {
                  <z-alert
                    role="alert"
                    status="danger"
                    icon="error"
                    title="Anbieter-Status nicht geändert"
                  >
                    {{ providerError() }}
                  </z-alert>
                }

                @if (mediaProviders().length === 0) {
                  <z-empty-state title="Keine Medien-Anbieter konfiguriert">
                    In der aktuellen Medien-Konfiguration sind noch keine Direkt-Anbieter
                    hinterlegt.
                  </z-empty-state>
                } @else {
                  <div class="studio-provider-list">
                    @for (prov of mediaProviders(); track prov.id) {
                      <div class="studio-provider-row">
                        <div class="studio-provider-meta">
                          <span class="studio-provider-name" [id]="'studio-prov-' + prov.id">{{
                            prov.displayName
                          }}</span>
                          <span class="z-mono z-muted">{{ prov.id }}</span>
                          <z-badge [status]="prov.enabled ? 'success' : 'neutral'" dot>{{
                            prov.enabled ? 'Aktiv' : 'Deaktiviert'
                          }}</z-badge>
                        </div>
                        <div class="studio-toggle-row">
                          @if (togglingProviderId() === prov.id) {
                            <span class="z-subtle">Speichert …</span>
                          }
                          <z-toggle
                            [checked]="prov.enabled"
                            [disabled]="
                              !isAdmin() || togglingProviderId() !== null || savingSettings()
                            "
                            [ariaLabelledby]="'studio-prov-' + prov.id"
                            (checkedChange)="toggleMediaProvider(prov.id, $event)"
                          />
                        </div>
                      </div>
                    }
                  </div>
                }

                @if (!isAdmin()) {
                  <p class="app-text z-subtle">
                    Nur Administratoren können Anbieter aktivieren oder deaktivieren.
                  </p>
                }
              </div>
            </z-panel>

            <form class="app-content" novalidate (submit)="$event.preventDefault(); saveSettings()">
              @if (settingsError()) {
                <z-alert
                  role="alert"
                  status="danger"
                  icon="error"
                  title="Konfiguration nicht gespeichert"
                >
                  {{ settingsError() }}
                </z-alert>
              }

              <z-panel title="S3 Object Storage &amp; 60-Tage-Aufbewahrung" headingLevel="2">
                <div class="app-form">
                  <div class="app-row app-row--top">
                    <z-field label="Speicher-Backend" for="cfg-storage-backend">
                      <z-select>
                        <select
                          id="cfg-storage-backend"
                          [value]="settingsForm().storageBackend"
                          [disabled]="!isAdmin()"
                          (change)="
                            updateSettingsField('storageBackend', $any($event.target).value)
                          "
                        >
                          <option value="local">Lokal (Standard)</option>
                          <option value="hybrid">Hybrid (S3 + lokal, empfohlen mit S3)</option>
                          <option value="s3">Nur S3</option>
                        </select>
                      </z-select>
                    </z-field>
                    <z-field label="Aufbewahrung (Tage)" for="cfg-storage-retention">
                      <input
                        zInput
                        type="number"
                        min="1"
                        max="3650"
                        step="1"
                        id="cfg-storage-retention"
                        [value]="settingsForm().retentionDays"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsNumber('retentionDays', $any($event.target).value)"
                      />
                    </z-field>
                  </div>

                  <div class="app-row app-row--top">
                    <z-field label="S3-Endpoint" for="cfg-s3-endpoint">
                      <input
                        zInput
                        mono
                        id="cfg-s3-endpoint"
                        [value]="settingsForm().s3Endpoint"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsField('s3Endpoint', $any($event.target).value)"
                        placeholder="https://s3.eu-central-1.amazonaws.com"
                      />
                    </z-field>
                    <z-field label="Region" for="cfg-s3-region">
                      <input
                        zInput
                        mono
                        id="cfg-s3-region"
                        [value]="settingsForm().s3Region"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsField('s3Region', $any($event.target).value)"
                      />
                    </z-field>
                  </div>

                  <div class="app-row app-row--top">
                    <z-field label="Bucket" for="cfg-s3-bucket">
                      <input
                        zInput
                        mono
                        id="cfg-s3-bucket"
                        [value]="settingsForm().s3Bucket"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsField('s3Bucket', $any($event.target).value)"
                      />
                    </z-field>
                    <z-field label="Präfix" for="cfg-s3-prefix">
                      <input
                        zInput
                        mono
                        id="cfg-s3-prefix"
                        [value]="settingsForm().s3Prefix"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsField('s3Prefix', $any($event.target).value)"
                      />
                    </z-field>
                  </div>

                  <div class="z-cluster">
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="settingsForm().s3PathStyle"
                        (checkedChange)="updateSettingsField('s3PathStyle', $event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="cfg-s3-pathstyle-label"
                      />
                      <span id="cfg-s3-pathstyle-label">Path-Style-URLs verwenden</span>
                    </div>
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="settingsForm().s3AllowPrivate"
                        (checkedChange)="updateSettingsField('s3AllowPrivate', $event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="cfg-s3-private-label"
                      />
                      <span id="cfg-s3-private-label">Private Netzwerke erlauben</span>
                    </div>
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="settingsForm().s3LocalMirror"
                        (checkedChange)="updateSettingsField('s3LocalMirror', $event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="cfg-s3-mirror-label"
                      />
                      <span id="cfg-s3-mirror-label">Lokale Spiegelung behalten</span>
                    </div>
                  </div>
                </div>
              </z-panel>

              <z-panel title="Täglicher Post (Autopilot)" headingLevel="2">
                <div class="app-form">
                  <div class="studio-toggle-row">
                    <z-toggle
                      [checked]="settingsForm().autopilotEnabled"
                      (checkedChange)="updateSettingsField('autopilotEnabled', $event)"
                      [disabled]="!isAdmin()"
                      ariaLabelledby="cfg-ap-enabled-label"
                    />
                    <span id="cfg-ap-enabled-label">Täglichen Autopilot aktivieren</span>
                  </div>

                  <div class="app-row app-row--top">
                    <z-field label="Tägliche Uhrzeit (HH:MM)" for="cfg-ap-time">
                      <input
                        zInput
                        mono
                        id="cfg-ap-time"
                        [value]="settingsForm().autopilotDailyTime"
                        [readOnly]="!isAdmin()"
                        (input)="
                          updateSettingsField('autopilotDailyTime', $any($event.target).value)
                        "
                      />
                    </z-field>
                    <z-field label="Rückblick-Zeitraum (Tage)" for="cfg-ap-lookback">
                      <input
                        zInput
                        type="number"
                        min="7"
                        max="365"
                        step="1"
                        id="cfg-ap-lookback"
                        [value]="settingsForm().autopilotLookbackDays"
                        [readOnly]="!isAdmin()"
                        (input)="
                          updateSettingsNumber('autopilotLookbackDays', $any($event.target).value)
                        "
                      />
                    </z-field>
                    <z-field label="Max. Posts pro Tag" for="cfg-ap-max-posts">
                      <input
                        zInput
                        type="number"
                        min="1"
                        max="10"
                        step="1"
                        id="cfg-ap-max-posts"
                        [value]="settingsForm().autopilotMaxPostsPerDay"
                        [readOnly]="!isAdmin()"
                        (input)="
                          updateSettingsNumber('autopilotMaxPostsPerDay', $any($event.target).value)
                        "
                      />
                    </z-field>
                    <z-field label="Bevorzugter Medientyp" for="cfg-ap-media-kind">
                      <z-select>
                        <select
                          id="cfg-ap-media-kind"
                          [value]="settingsForm().autopilotMediaKind"
                          [disabled]="!isAdmin()"
                          (change)="
                            updateSettingsField('autopilotMediaKind', $any($event.target).value)
                          "
                        >
                          <option value="auto">Automatisch (aus Insights)</option>
                          <option value="image">Bild</option>
                          <option value="video">Video</option>
                          <option value="audio">Audio</option>
                          <option value="none">Kein Medium (nur Text)</option>
                        </select>
                      </z-select>
                    </z-field>
                  </div>

                  <div class="z-cluster">
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="settingsForm().autopilotUseImportedStyle"
                        (checkedChange)="updateSettingsField('autopilotUseImportedStyle', $event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="cfg-ap-style-label"
                      />
                      <span id="cfg-ap-style-label">Importierten Markenstil nutzen</span>
                    </div>
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="settingsForm().autopilotIncludeAudio"
                        (checkedChange)="updateSettingsField('autopilotIncludeAudio', $event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="cfg-ap-audio-label"
                      />
                      <span id="cfg-ap-audio-label">Audio / Voiceover einbeziehen</span>
                    </div>
                  </div>

                  <fieldset class="app-fieldset">
                    <legend>Sicherheitsmodus</legend>
                    <div class="studio-radio-group">
                      <label
                        class="studio-radio-option"
                        [class.studio-radio-option--selected]="!isAutonomousMode()"
                      >
                        <input
                          #reviewRadio
                          type="radio"
                          name="autopilot-safety-mode"
                          value="review"
                          [checked]="!isAutonomousMode()"
                          [disabled]="!isAdmin()"
                          (change)="selectSafetyMode('review')"
                        />
                        <span>
                          <strong>Review-Queue (Optimal-Start)</strong>
                          <br />
                          <span class="z-muted">
                            Erzeugt Entwürfe inklusive Medien und legt sie sicher zur Prüfung
                            bereit.
                          </span>
                        </span>
                      </label>
                      <label
                        class="studio-radio-option"
                        [class.studio-radio-option--selected]="isAutonomousMode()"
                      >
                        <input
                          type="radio"
                          name="autopilot-safety-mode"
                          value="autonomous"
                          [checked]="isAutonomousMode()"
                          [disabled]="!isAdmin()"
                          (change)="selectSafetyMode('autonomous', $any($event.target))"
                        />
                        <span>
                          <strong>Vollautonom (Auto-Freigabe &amp; Einplanen)</strong>
                          <br />
                          <span class="z-muted">
                            Gibt tägliche Entwürfe automatisch frei und plant sie direkt auf den
                            nächsten Zeitslot ein.
                          </span>
                        </span>
                      </label>
                    </div>
                  </fieldset>
                </div>
              </z-panel>

              <z-panel title="Google Flow &amp; Medien-Standards" headingLevel="2">
                <div class="app-form">
                  <div class="app-row app-row--top">
                    <z-field label="Standard-Bildmodell (Nano Banana)" for="cfg-img-model">
                      <z-select>
                        <select
                          id="cfg-img-model"
                          [value]="settingsForm().defaultImageModel"
                          [disabled]="!isAdmin()"
                          (change)="
                            updateSettingsField('defaultImageModel', $any($event.target).value)
                          "
                        >
                          @for (m of imageModels; track m) {
                            <option [value]="m">{{ m }}</option>
                          }
                        </select>
                      </z-select>
                    </z-field>
                    <z-field label="Standard-Videomodell (Veo)" for="cfg-vid-model">
                      <z-select>
                        <select
                          id="cfg-vid-model"
                          [value]="settingsForm().defaultVideoModel"
                          [disabled]="!isAdmin()"
                          (change)="
                            updateSettingsField('defaultVideoModel', $any($event.target).value)
                          "
                        >
                          @for (m of videoModels; track m) {
                            <option [value]="m">{{ m }}</option>
                          }
                        </select>
                      </z-select>
                    </z-field>
                  </div>

                  <div class="app-row app-row--top">
                    <z-field label="GCP-Projekt-ID (optional)" for="cfg-gcp-project">
                      <input
                        zInput
                        mono
                        id="cfg-gcp-project"
                        [value]="settingsForm().gcpProjectId"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsField('gcpProjectId', $any($event.target).value)"
                      />
                    </z-field>
                    <z-field label="GCP-Region / Location (optional)" for="cfg-gcp-location">
                      <input
                        zInput
                        mono
                        id="cfg-gcp-location"
                        [value]="settingsForm().gcpLocation"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsField('gcpLocation', $any($event.target).value)"
                        placeholder="us-central1"
                      />
                    </z-field>
                  </div>

                  <z-field label="Standard-Bildstil" for="cfg-brand-style">
                    <textarea
                      zInput
                      id="cfg-brand-style"
                      rows="3"
                      [value]="settingsForm().brandVisualStyle"
                      [readOnly]="!isAdmin()"
                      (input)="updateSettingsField('brandVisualStyle', $any($event.target).value)"
                    ></textarea>
                  </z-field>

                  <div class="z-cluster">
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="settingsForm().audioEnabledByDefault"
                        (checkedChange)="updateSettingsField('audioEnabledByDefault', $event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="cfg-default-audio-label"
                      />
                      <span id="cfg-default-audio-label">Audio standardmäßig aktiv</span>
                    </div>
                    <div class="studio-toggle-row">
                      <z-toggle
                        [checked]="settingsForm().autoMuxAudioWithVideo"
                        (checkedChange)="updateSettingsField('autoMuxAudioWithVideo', $event)"
                        [disabled]="!isAdmin()"
                        ariaLabelledby="cfg-default-mux-label"
                      />
                      <span id="cfg-default-mux-label">Audio automatisch mit Video muxen</span>
                    </div>
                  </div>

                  <div class="app-row app-row--top">
                    <z-field label="Reel-Audio-Standard" for="cfg-reel-audio-mode">
                      <z-select>
                        <select
                          id="cfg-reel-audio-mode"
                          [value]="settingsForm().reelAudioMode"
                          [disabled]="!isAdmin()"
                          (change)="
                            updateSettingsField('reelAudioMode', $any($event.target).value)
                          "
                        >
                          <option value="voiceover">Mit deutscher Stimme (Voiceover)</option>
                          <option value="voiceover_bed">
                            Voiceover + sanftes Musikbett (Sidechain-Ducking)
                          </option>
                          <option value="silence">Stumm (ohne Störton)</option>
                          <option value="ambient">Dezenter Hintergrundton</option>
                        </select>
                      </z-select>
                    </z-field>
                  </div>

                  <div class="app-row app-row--top">
                    <z-field label="Max. Bildgröße (MB)" for="cfg-max-image">
                      <input
                        zInput
                        type="number"
                        min="1"
                        max="256"
                        step="1"
                        id="cfg-max-image"
                        [value]="settingsForm().maxImageMB"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsNumber('maxImageMB', $any($event.target).value)"
                      />
                    </z-field>
                    <z-field label="Max. Videogröße (MB)" for="cfg-max-video">
                      <input
                        zInput
                        type="number"
                        min="1"
                        max="2000"
                        step="1"
                        id="cfg-max-video"
                        [value]="settingsForm().maxVideoMB"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsNumber('maxVideoMB', $any($event.target).value)"
                      />
                    </z-field>
                    <z-field label="Max. Audiogröße (MB)" for="cfg-max-audio">
                      <input
                        zInput
                        type="number"
                        min="1"
                        max="500"
                        step="1"
                        id="cfg-max-audio"
                        [value]="settingsForm().maxAudioMB"
                        [readOnly]="!isAdmin()"
                        (input)="updateSettingsNumber('maxAudioMB', $any($event.target).value)"
                      />
                    </z-field>
                    <z-field label="Max. Assets pro Entwurf" for="cfg-max-assets">
                      <input
                        zInput
                        type="number"
                        min="1"
                        max="100"
                        step="1"
                        id="cfg-max-assets"
                        [value]="settingsForm().maxAssetsPerDraft"
                        [readOnly]="!isAdmin()"
                        (input)="
                          updateSettingsNumber('maxAssetsPerDraft', $any($event.target).value)
                        "
                      />
                    </z-field>
                  </div>
                </div>
              </z-panel>

              @if (isAdmin()) {
                <div class="z-cluster">
                  <button
                    zBtn="primary"
                    type="submit"
                    [loading]="savingSettings()"
                    [disabled]="savingSettings() || togglingProviderId() !== null"
                  >
                    Konfiguration speichern
                  </button>
                </div>
              }
            </form>
          </div>
        }
      </z-tab-panel>

      <z-tab-panel value="guide" label="Backend-Daten & Anleitung">
        @if (guideRes.error()) {
          <app-load-error
            title="Die Backend-Daten-Anleitung konnte nicht geladen werden"
            [error]="guideRes.error()"
            (retry)="guideRes.reload()"
          />
        } @else if (guideRes.isLoading() && !guideRes.hasValue()) {
          <app-loading label="Backend-Anforderungen werden geladen" />
        } @else if (allRequirements().length === 0) {
          <z-empty-state title="Keine Backend-Anforderungen gemeldet">
            Prüfe die Verbindung zum Server und aktualisiere die Ansicht.
          </z-empty-state>
        } @else {
          <div class="app-content">
            <div
              class="studio-guide-filters"
              role="group"
              aria-label="Backend-Anforderungen filtern"
            >
              <z-field label="Suche" for="guide-search" class="studio-guide-search">
                <input
                  zInput
                  id="guide-search"
                  type="search"
                  [value]="guideQuery()"
                  (input)="guideQuery.set($any($event.target).value)"
                  placeholder="Name, Schlüssel oder Beschreibung suchen"
                />
              </z-field>
              <z-field label="Status" for="guide-status" class="studio-guide-status">
                <z-select size="sm">
                  <select
                    id="guide-status"
                    [value]="guideStatusFilter()"
                    (change)="guideStatusFilter.set($any($event.target).value)"
                  >
                    <option value="all">Alle Status</option>
                    <option value="ready">Bereit</option>
                    <option value="missing">Fehlt</option>
                    <option value="optional">Optional</option>
                  </select>
                </z-select>
              </z-field>
              @if (hasGuideFilters()) {
                <button zBtn="ghost" size="sm" type="button" (click)="resetGuideFilters()">
                  Filter zurücksetzen
                </button>
              }
            </div>
            <p class="app-text studio-guide-filter-count" role="status" aria-live="polite">
              {{ guideFilterSummary() }}
            </p>
            @if (groupedRequirements().length === 0) {
              <z-empty-state title="Keine Anforderung passt zum Filter">
                Passe Suchbegriff oder Statusfilter an, um Einträge anzuzeigen.
                <button zEmptyAction zBtn="secondary" type="button" (click)="resetGuideFilters()">
                  Filter zurücksetzen
                </button>
              </z-empty-state>
            } @else {
              @for (group of groupedRequirements(); track group.key) {
                <z-panel [title]="group.label" headingLevel="2">
                  <div class="studio-req-grid">
                    @for (req of group.items; track req.id) {
                      <article class="studio-req-card">
                        <div class="studio-card-head">
                          <h3 class="app-subheading">{{ req.name }}</h3>
                          <div class="z-cluster">
                            <z-badge [status]="reqBadge(req).badge" dot>{{
                              reqBadge(req).label
                            }}</z-badge>
                            <z-badge status="neutral">{{ sourceLabel(req.source) }}</z-badge>
                          </div>
                        </div>

                        <dl class="app-facts">
                          <dt>Schlüssel / Variable</dt>
                          <dd class="z-mono">{{ req.keyName }}</dd>
                          <dt>Woher bekomme ich es?</dt>
                          <dd>{{ req.whereToGet }}</dd>
                          <dt>Wie nutzt das Backend es?</dt>
                          <dd>{{ req.howBackendUsesIt }}</dd>
                          @if (req.optimalDefault) {
                            <dt>Optimal-Standard</dt>
                            <dd>{{ req.optimalDefault }}</dd>
                          }
                        </dl>

                        @if (req.callbackUrl) {
                          <z-field label="Callback-URL" [for]="'req-cb-' + req.id">
                            <div class="studio-copy-row">
                              <input
                                zInput
                                mono
                                readonly
                                [id]="'req-cb-' + req.id"
                                [value]="req.callbackUrl"
                              />
                              <button
                                zBtn="secondary"
                                size="sm"
                                type="button"
                                [attr.aria-label]="'Callback-URL für ' + req.name + ' kopieren'"
                                (click)="copyText(req.callbackUrl, 'Callback-URL')"
                              >
                                Kopieren
                              </button>
                            </div>
                          </z-field>
                        }

                        @if (req.scopes && req.scopes.length > 0) {
                          <z-field label="OAuth-Scopes" [for]="'req-scopes-' + req.id">
                            <div class="studio-copy-row">
                              <input
                                zInput
                                mono
                                readonly
                                [id]="'req-scopes-' + req.id"
                                [value]="req.scopes.join(' ')"
                              />
                              <button
                                zBtn="secondary"
                                size="sm"
                                type="button"
                                [attr.aria-label]="'Scopes kopieren für ' + req.name"
                                (click)="copyText(req.scopes.join(' '), 'OAuth-Scopes')"
                              >
                                Scopes kopieren
                              </button>
                            </div>
                          </z-field>
                        }
                      </article>
                    }
                  </div>
                </z-panel>
              }
            }
          </div>
        }
      </z-tab-panel>
    </z-tab-group>
  `,
})
export class StudioPage implements OnInit {
  private readonly api = inject(Api);
  private readonly session = inject(Session);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);

  protected readonly tab = signal<StudioTab>('overview');
  protected readonly isAdmin = computed(() => this.session.hasRole('ADMIN'));
  protected readonly canImport = computed(() => this.session.hasRole('EDITOR'));

  protected readonly guideRes = resource({
    loader: ({ abortSignal }) => this.api.mediaSetupGuide(abortSignal),
  });

  protected readonly styleRes = resource({
    loader: ({ abortSignal }) => this.api.mediaStyle(abortSignal),
  });

  protected readonly settingsRes = resource({
    loader: ({ abortSignal }) => this.api.mediaSettings(abortSignal),
  });

  protected readonly guide = computed(() => resourceValue(this.guideRes));
  protected readonly styleState = computed(() => resourceValue(this.styleRes));
  protected readonly settingsData = computed(() => resourceValue(this.settingsRes));

  // Style import & editor state
  private importGeneration = 0;
  protected readonly selectedAccountId = signal('');
  protected readonly importLimit = signal(12);
  protected readonly useVision = signal(true);
  protected readonly styleNotes = signal('');
  protected readonly manualCaptions = signal('');
  protected readonly selectedUploadFiles = signal<File[]>([]);
  protected readonly styleImportUrl = signal('');
  protected readonly importing = signal(false);
  protected readonly importError = signal('');
  protected readonly importWarnings = signal<string[]>([]);
  protected readonly importVisionError = signal('');
  protected readonly styleSaveError = signal('');
  protected readonly colorError = signal('');
  protected readonly hashtagError = signal('');
  protected readonly colorRoleErrors = signal<Partial<Record<keyof BrandColorRoles, string>>>({});
  protected readonly styleDraft = signal<BrandStyleProfile | null>(null);
  protected readonly hasUnsavedStylePreview = signal(false);
  protected readonly newColorHex = signal('');
  protected readonly applyToDefaults = signal(true);
  protected readonly applyToAutopilot = signal(true);
  protected readonly savingStyle = signal(false);

  // Style presets state
  protected readonly presetsRes = resource({
    loader: ({ abortSignal }) => this.api.listBrandStylePresets(abortSignal),
  });
  protected readonly presets = computed<BrandStylePreset[]>(
    () => resourceValue(this.presetsRes)?.presets ?? [],
  );
  protected readonly presetName = signal('');
  protected readonly presetDescription = signal('');
  protected readonly presetBusy = signal(false);
  protected readonly presetError = signal('');
  protected readonly uploadFileNames = computed(() =>
    this.selectedUploadFiles()
      .map((f) => f.name)
      .join(', '),
  );

  // Settings form state
  protected readonly settingsForm = signal<SettingsFormState>(DEFAULT_SETTINGS_FORM);
  protected readonly settingsDirty = signal(false);
  protected readonly settingsError = signal('');
  protected readonly savingSettings = signal(false);

  // Direct media provider toggle state
  private readonly reviewRadio = viewChild<ElementRef<HTMLInputElement>>('reviewRadio');
  protected readonly togglingProviderId = signal<string | null>(null);
  protected readonly providerOverrides = signal<Record<string, boolean>>({});
  protected readonly providerError = signal('');

  // Guide filter state
  protected readonly guideQuery = signal('');
  protected readonly guideStatusFilter = signal<GuideStatusFilter>('all');

  protected readonly mediaProviders = computed<MediaProviderToggleRow[]>(() => {
    const providers = this.settingsData()?.config.providers ?? {};
    const overrides = this.providerOverrides();
    const rank = new Map(MEDIA_PROVIDER_ORDER.map((id, idx) => [id, idx]));
    const ids = Object.keys(providers).sort((a, b) => {
      const ra = rank.get(a);
      const rb = rank.get(b);
      if (ra !== undefined && rb !== undefined) {
        return ra - rb;
      }
      if (ra !== undefined) {
        return -1;
      }
      if (rb !== undefined) {
        return 1;
      }
      return a.localeCompare(b);
    });
    return ids.map((id) => ({
      id,
      displayName: MEDIA_PROVIDER_LABELS[id] ?? id,
      enabled: id in overrides ? overrides[id] : Boolean(providers[id]?.enabled),
    }));
  });

  protected readonly imageModels = IMAGE_MODELS;
  protected readonly videoModels = VIDEO_MODELS;
  protected readonly colorRoleFields = COLOR_ROLE_FIELDS;
  protected readonly num = safeNumber;
  protected readonly dateTime = formatDateTime;

  protected percentValue(value: number | null | undefined): string {
    return value === null || value === undefined || !Number.isFinite(value)
      ? '–'
      : `${safeNumber(value)} %`;
  }

  protected safeUrl(url: string | null | undefined): string | null {
    if (!url) {
      return null;
    }
    try {
      const parsed = new URL(url);
      return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : null;
    } catch {
      return null;
    }
  }

  protected safeHex(color: string | null | undefined): string | null {
    return color && HEX_COLOR_RE.test(color) ? color : null;
  }

  protected visionProviderLabel(provider: string | null | undefined): string {
    if (!provider) {
      return '';
    }
    return VISION_PROVIDER_LABELS[provider.toLowerCase()] ?? provider;
  }

  protected configuredColorRoles(
    draft: BrandStyleProfile,
  ): { key: keyof BrandColorRoles; label: string; value: string }[] {
    const roles = draft.colorRoles;
    if (!roles) {
      return [];
    }
    return COLOR_ROLE_FIELDS.flatMap((f) => {
      const value = roles[f.key]?.trim();
      return value && HEX_COLOR_RE.test(value)
        ? [{ key: f.key, label: f.label, value: value.toUpperCase() }]
        : [];
    });
  }

  protected readonly allRequirements = computed(() => this.guide()?.requirements ?? []);
  protected readonly hasGuideFilters = computed(
    () => this.guideQuery().trim() !== '' || this.guideStatusFilter() !== 'all',
  );
  protected readonly filteredRequirements = computed(() => {
    const q = this.guideQuery().trim().toLowerCase();
    const status = this.guideStatusFilter();
    return this.allRequirements().filter((r) => {
      if (status === 'ready' && !r.configured) {
        return false;
      }
      if (status === 'missing' && (r.configured || !r.required)) {
        return false;
      }
      if (status === 'optional' && (r.configured || r.required)) {
        return false;
      }
      if (q) {
        const hay = `${r.name} ${r.keyName} ${r.whereToGet} ${r.howBackendUsesIt}`.toLowerCase();
        if (!hay.includes(q)) {
          return false;
        }
      }
      return true;
    });
  });
  protected readonly guideFilterSummary = computed(() => {
    const total = this.allRequirements().length;
    const shown = this.filteredRequirements().length;
    const noun = total === 1 ? 'Anforderung' : 'Anforderungen';
    return this.hasGuideFilters()
      ? `${safeNumber(shown)} von ${safeNumber(total)} ${noun}`
      : `${safeNumber(total)} ${noun}`;
  });

  protected resetGuideFilters(): void {
    this.guideQuery.set('');
    this.guideStatusFilter.set('all');
  }

  protected readonly isAutonomousMode = computed(
    () => this.settingsForm().autopilotAutoApprove || this.settingsForm().autopilotAutoSchedule,
  );

  protected readonly currentRetentionDays = computed(() => {
    const sd = this.settingsData();
    return sd?.config.storage?.retentionDays ?? sd?.config.defaults?.retentionDays ?? 60;
  });

  protected readonly groupedRequirements = computed(() => {
    const reqs = this.filteredRequirements();
    const byCat = new Map<string, BackendDataRequirement[]>();
    for (const r of reqs) {
      const list = byCat.get(r.category) ?? [];
      list.push(r);
      byCat.set(r.category, list);
    }
    const groups: { key: string; label: string; items: BackendDataRequirement[] }[] = [];
    for (const cat of CATEGORY_ORDER) {
      const items = byCat.get(cat.key);
      if (items && items.length > 0) {
        groups.push({ key: cat.key, label: cat.label, items });
        byCat.delete(cat.key);
      }
    }
    for (const [key, items] of byCat.entries()) {
      groups.push({ key, label: key, items });
    }
    return groups;
  });

  constructor() {
    effect(() => {
      const st = this.styleState();
      if (!st) {
        return;
      }
      if (!this.selectedAccountId() && st.accounts.length > 0) {
        const preferred = st.accounts.find((a) => a.recommended) ?? st.accounts[0];
        this.selectedAccountId.set(preferred.id);
      }
      if (!this.hasUnsavedStylePreview() && st.profile) {
        this.styleDraft.set(cloneProfile(st.profile));
      }
    });

    effect(() => {
      const sd = this.settingsData();
      if (!sd) {
        return;
      }
      if (!this.settingsDirty()) {
        this.providerOverrides.set({});
        this.settingsForm.set(formFromConfig(sd.config));
      }
    });
  }

  ngOnInit(): void {
    const initial = this.route.snapshot.queryParamMap.get('tab') as StudioTab | null;
    if (initial && VALID_TABS.has(initial)) {
      this.tab.set(initial);
    }
  }

  protected changeTab(next: string): void {
    if (VALID_TABS.has(next as StudioTab)) {
      this.importError.set('');
      this.importWarnings.set([]);
      this.importVisionError.set('');
      this.presetError.set('');
      this.styleSaveError.set('');
      this.settingsError.set('');
      this.providerError.set('');
      this.tab.set(next as StudioTab);
    }
  }

  protected reloadAll(): void {
    this.providerError.set('');
    this.importError.set('');
    this.styleSaveError.set('');
    this.settingsError.set('');
    this.colorError.set('');
    this.colorRoleErrors.set({});
    this.guideRes.reload();
    this.styleRes.reload();
    this.presetsRes.reload();
    this.settingsRes.reload();
  }

  protected selectImportAccount(id: string): void {
    this.selectedAccountId.set(id);
    this.importError.set('');
  }

  protected updateManualCaptions(value: string): void {
    this.manualCaptions.set(value);
    if (this.importError()) {
      this.importError.set('');
    }
  }

  protected updateNewColorHex(value: string): void {
    this.newColorHex.set(value);
    if (this.colorError()) {
      this.colorError.set('');
    }
  }

  protected stepBadge(status: SetupGuideStepStatus): { label: string; badge: BadgeStatus } {
    return STEP_STATUS_LABEL[status] ?? { label: status, badge: 'neutral' };
  }

  protected reqBadge(req: BackendDataRequirement): { label: string; badge: BadgeStatus } {
    if (req.configured) {
      return { label: 'Bereit', badge: 'success' };
    }
    return req.required
      ? { label: 'Fehlt', badge: 'warning' }
      : { label: 'Optional', badge: 'neutral' };
  }

  protected sourceLabel(source: string): string {
    return SOURCE_LABEL[source.toLowerCase()] ?? source;
  }

  protected accountPlatformLabel(acc: StyleImportAccount): string {
    if (acc.target) {
      return `${platformName(acc.platform)} · ${acc.target === 'instagram' ? 'Instagram' : acc.target}`;
    }
    return platformName(acc.platform);
  }

  protected jumpToStep(step: SetupGuideStep): void {
    if (step.route) {
      if (step.route.startsWith('/studio?tab=')) {
        const target = step.route.slice('/studio?tab='.length);
        if (VALID_TABS.has(target as StudioTab)) {
          this.tab.set(target as StudioTab);
          return;
        }
      }
      void this.router.navigateByUrl(step.route);
      return;
    }
    if (step.id === 'style') {
      this.tab.set('style');
    } else if (step.id === 'autonomous') {
      this.tab.set('settings');
    } else {
      this.tab.set('guide');
    }
  }

  protected async importFromAccount(): Promise<void> {
    const accountId = this.selectedAccountId();
    if (!accountId || this.importing()) {
      return;
    }
    const gen = ++this.importGeneration;
    this.importing.set(true);
    this.importError.set('');
    this.importWarnings.set([]);
    this.importVisionError.set('');
    try {
      const notes = this.styleNotes().trim();
      const res = await this.api.importMediaStyle({
        accountId,
        limit: this.importLimit(),
        styleNotes: notes || undefined,
        useVision: this.styleState()?.visionReady ? this.useVision() : false,
      });
      if (gen !== this.importGeneration) {
        return;
      }
      this.applyImportedStyle(res.profile, res.warnings, res.visionError);
      this.toast.success('Markenstil analysiert. Prüfe die Vorschau und speichere sie.');
    } catch (err) {
      if (gen !== this.importGeneration) {
        return;
      }
      const msg = actionErrorMessage(err);
      this.importError.set(msg);
      this.toast.error(msg);
    } finally {
      if (gen === this.importGeneration) {
        this.importing.set(false);
      }
    }
  }

  protected onUploadFilesSelected(event: Event): void {
    const input = event.target as HTMLInputElement | null;
    const files = input?.files ? Array.from(input.files) : [];
    if (files.length === 0) {
      this.selectedUploadFiles.set([]);
      return;
    }
    if (files.length > 6) {
      this.selectedUploadFiles.set([]);
      this.importError.set(
        `Zu viele Dateien ausgewählt (${files.length}). Maximal 6 Bilder sind erlaubt.`,
      );
      if (input) {
        input.value = '';
      }
      return;
    }
    const allowedExt = /\.(png|jpe?g|webp)$/i;
    const allowedMime = new Set(['image/png', 'image/jpeg', 'image/webp']);
    const maxBytes = 8 * 1024 * 1024;
    for (const file of files) {
      if (file.size <= 0) {
        this.selectedUploadFiles.set([]);
        this.importError.set(`„${file.name}“ ist leer (0 Bytes).`);
        if (input) {
          input.value = '';
        }
        return;
      }
      if (file.size > maxBytes) {
        this.selectedUploadFiles.set([]);
        this.importError.set(`„${file.name}“ überschreitet das Limit von 8 MiB.`);
        if (input) {
          input.value = '';
        }
        return;
      }
      const mimeOk = file.type ? allowedMime.has(file.type.toLowerCase()) : false;
      const extOk = allowedExt.test(file.name);
      if (!mimeOk && !extOk) {
        this.selectedUploadFiles.set([]);
        this.importError.set(
          `„${file.name}“ wird nicht unterstützt. Erlaubt sind nur PNG, JPEG und WebP.`,
        );
        if (input) {
          input.value = '';
        }
        return;
      }
    }
    this.importError.set('');
    this.selectedUploadFiles.set(files);
  }

  protected async importFromImages(): Promise<void> {
    const files = this.selectedUploadFiles();
    if (files.length === 0 || this.importing()) {
      return;
    }
    const gen = ++this.importGeneration;
    this.importing.set(true);
    this.importError.set('');
    this.importWarnings.set([]);
    this.importVisionError.set('');
    try {
      const notes = this.styleNotes().trim();
      const res = await this.api.importBrandStyleImages(files, {
        styleNotes: notes || undefined,
        useVision: this.styleState()?.visionReady ? this.useVision() : false,
      });
      if (gen !== this.importGeneration) {
        return;
      }
      this.applyImportedStyle(res.profile, res.warnings, res.visionError);
      this.toast.success('Bilder analysiert. Prüfe die Vorschau und speichere sie.');
    } catch (err) {
      if (gen !== this.importGeneration) {
        return;
      }
      const msg = actionErrorMessage(err);
      this.importError.set(msg);
      this.toast.error(msg);
    } finally {
      if (gen === this.importGeneration) {
        this.importing.set(false);
      }
    }
  }

  protected async importFromWebsite(): Promise<void> {
    const url = this.styleImportUrl().trim();
    if (!url || this.importing()) {
      return;
    }
    const gen = ++this.importGeneration;
    this.importing.set(true);
    this.importError.set('');
    this.importWarnings.set([]);
    this.importVisionError.set('');
    try {
      const notes = this.styleNotes().trim();
      const res = await this.api.importBrandStyleURL(url, {
        styleNotes: notes || undefined,
        useVision: this.styleState()?.visionReady ? this.useVision() : false,
      });
      if (gen !== this.importGeneration) {
        return;
      }
      this.applyImportedStyle(res.profile, res.warnings, res.visionError);
      this.toast.success('Website-Design-Tokens importiert. Prüfe die Vorschau.');
    } catch (err) {
      if (gen !== this.importGeneration) {
        return;
      }
      const msg = actionErrorMessage(err);
      this.importError.set(msg);
      this.toast.error(msg);
    } finally {
      if (gen === this.importGeneration) {
        this.importing.set(false);
      }
    }
  }

  protected async importFromManualCaptions(): Promise<void> {
    const captions = splitLines(this.manualCaptions());
    if (captions.length === 0) {
      this.importError.set('Bitte mindestens eine Beispiel-Caption einfügen.');
      return;
    }
    if (this.importing()) {
      return;
    }
    const gen = ++this.importGeneration;
    this.importing.set(true);
    this.importError.set('');
    this.importWarnings.set([]);
    this.importVisionError.set('');
    try {
      const notes = this.styleNotes().trim();
      const res = await this.api.importMediaStyle({
        manualCaptions: captions,
        styleNotes: notes || undefined,
      });
      if (gen !== this.importGeneration) {
        return;
      }
      this.applyImportedStyle(res.profile, res.warnings, res.visionError);
      this.toast.success('Beispiel-Captions analysiert. Prüfe die Vorschau.');
    } catch (err) {
      if (gen !== this.importGeneration) {
        return;
      }
      const msg = actionErrorMessage(err);
      this.importError.set(msg);
      this.toast.error(msg);
    } finally {
      if (gen === this.importGeneration) {
        this.importing.set(false);
      }
    }
  }

  private applyImportedStyle(
    profile: BrandStyleProfile,
    warnings?: string[],
    visionError?: string,
  ): void {
    this.styleDraft.set(cloneProfile(profile));
    this.colorRoleErrors.set({});
    this.hashtagError.set('');
    this.importWarnings.set(warnings ?? []);
    this.importVisionError.set(visionError ?? '');
    this.hasUnsavedStylePreview.set(true);
  }

  protected applyPreset(preset: BrandStylePreset): void {
    this.importGeneration++;
    this.importing.set(false);
    this.applyImportedStyle(preset.profile);
    this.toast.success(`Preset „${preset.name}“ in die Vorschau geladen.`);
  }

  protected async saveCurrentAsPreset(): Promise<void> {
    const draft = this.styleDraft();
    const name = this.presetName().trim();
    if (!draft || !name || !this.isAdmin() || this.presetBusy()) {
      return;
    }
    this.presetBusy.set(true);
    this.presetError.set('');
    try {
      const res = await this.api.saveBrandStylePreset({
        name,
        description: this.presetDescription().trim() || undefined,
        profile: draft,
      });
      this.presetName.set('');
      this.presetDescription.set('');
      this.presetsRes.set({ presets: res.presets, configVersion: res.configVersion });
      this.toast.success(`Stil-Preset „${res.preset.name}“ gespeichert.`);
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.presetError.set(msg);
      this.toast.error(msg);
    } finally {
      this.presetBusy.set(false);
    }
  }

  protected async deletePreset(preset: BrandStylePreset): Promise<void> {
    if (!this.isAdmin() || this.presetBusy()) {
      return;
    }
    this.presetBusy.set(true);
    this.presetError.set('');
    try {
      const res = await this.api.deleteBrandStylePreset(preset.id);
      this.presetsRes.set({ presets: res.presets, configVersion: res.configVersion });
      this.toast.success(`Stil-Preset „${preset.name}“ gelöscht.`);
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.presetError.set(msg);
      this.toast.error(msg);
    } finally {
      this.presetBusy.set(false);
    }
  }

  protected exportStyleJson(): void {
    const draft = this.styleDraft();
    if (!draft) {
      return;
    }
    const blob = new Blob([JSON.stringify(draft, null, 2)], { type: 'application/json' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `brandstyle-${(draft.sourceHandle || 'export').replace(/[^a-z0-9_-]/gi, '-')}.json`;
    a.click();
    URL.revokeObjectURL(url);
  }

  protected async importStyleJson(event: Event): Promise<void> {
    const input = event.target as HTMLInputElement | null;
    const file = input?.files?.[0];
    if (!file) {
      return;
    }
    try {
      const text = await file.text();
      const parsed = JSON.parse(text) as BrandStyleProfile;
      if (!parsed || typeof parsed !== 'object' || !Array.isArray(parsed.colorPalette)) {
        throw new Error('Ungültige Stil-JSON-Datei (colorPalette fehlt).');
      }
      this.applyImportedStyle(parsed);
      this.toast.success('Stil-JSON in die Vorschau geladen.');
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.importError.set(msg);
      this.toast.error(msg);
    } finally {
      if (input) {
        input.value = '';
      }
    }
  }

  protected updateStyleField<K extends keyof BrandStyleProfile>(
    field: K,
    value: BrandStyleProfile[K],
  ): void {
    this.importGeneration++;
    this.styleDraft.update((cur) => (cur ? { ...cur, [field]: value } : cur));
    this.hasUnsavedStylePreview.set(true);
  }

  protected updateStyleHashtags(raw: string): void {
    const tags = splitList(raw).map((t) => t.replace(/^#+/, '').toLowerCase());
    const invalid = tags.find((t) => !HASHTAG_RE.test(t));
    this.hashtagError.set(
      invalid
        ? `Ungültiger Hashtag „${invalid}“ (nur Buchstaben, Ziffern und Unterstriche).`
        : '',
    );
    this.updateStyleField('signatureHashtags', tags);
  }

  protected updateStyleRules(field: 'doRules' | 'dontRules', raw: string): void {
    this.updateStyleField(field, splitLines(raw));
  }

  protected updateVisualElements(raw: string): void {
    this.updateStyleField('visualElements', splitList(raw));
  }

  protected updateColorRole(role: keyof BrandColorRoles, raw: string): void {
    const trimmed = raw.trim();
    if (trimmed === '') {
      this.colorRoleErrors.update((cur) => {
        const next = { ...cur };
        delete next[role];
        return next;
      });
      this.styleDraft.update((cur) => {
        if (!cur) {
          return cur;
        }
        const nextRoles: BrandColorRoles = { ...(cur.colorRoles ?? {}) };
        delete nextRoles[role];
        const hasAny = Object.values(nextRoles).some((v) => Boolean(v));
        return { ...cur, colorRoles: hasAny ? nextRoles : undefined };
      });
      this.hasUnsavedStylePreview.set(true);
      return;
    }

    const normalized = trimmed.toUpperCase();
    if (!HEX_COLOR_RE.test(normalized)) {
      this.colorRoleErrors.update((cur) => ({
        ...cur,
        [role]: 'Bitte #RRGGBB eingeben oder leer lassen.',
      }));
      return;
    }

    this.colorRoleErrors.update((cur) => {
      const next = { ...cur };
      delete next[role];
      return next;
    });
    this.styleDraft.update((cur) =>
      cur
        ? {
            ...cur,
            colorRoles: { ...(cur.colorRoles ?? {}), [role]: normalized },
          }
        : cur,
    );
    this.hasUnsavedStylePreview.set(true);
  }

  protected addColor(): void {
    const normalized = this.newColorHex().trim().toUpperCase();
    if (!HEX_COLOR_RE.test(normalized)) {
      const msg = 'Bitte einen gültigen Hex-Farbcode im Format #RRGGBB eingeben.';
      this.colorError.set(msg);
      this.toast.error(msg);
      return;
    }
    this.colorError.set('');
    let added = false;
    this.styleDraft.update((cur) => {
      if (!cur) {
        return cur;
      }
      if (cur.colorPalette.some((c) => c.toUpperCase() === normalized)) {
        return cur;
      }
      added = true;
      return { ...cur, colorPalette: [...cur.colorPalette, normalized] };
    });
    if (added) {
      this.hasUnsavedStylePreview.set(true);
    }
    this.newColorHex.set('');
  }

  protected removeColor(color: string): void {
    let removed = false;
    this.styleDraft.update((cur) => {
      if (!cur || !cur.colorPalette.includes(color)) {
        return cur;
      }
      removed = true;
      return { ...cur, colorPalette: cur.colorPalette.filter((c) => c !== color) };
    });
    if (removed) {
      this.hasUnsavedStylePreview.set(true);
    }
  }

  protected async saveStyle(): Promise<void> {
    const draft = this.styleDraft();
    if (!draft || !this.isAdmin() || this.savingStyle()) {
      return;
    }
    if (Object.keys(this.colorRoleErrors()).length > 0) {
      const msg = 'Bitte alle Farbrollen als gültigen Hex-Code (#RRGGBB) angeben oder leer lassen.';
      this.styleSaveError.set(msg);
      this.toast.error(msg);
      return;
    }
    if (this.hashtagError()) {
      const msg = this.hashtagError();
      this.styleSaveError.set(msg);
      this.toast.error(msg);
      return;
    }
    this.savingStyle.set(true);
    this.styleSaveError.set('');
    try {
      const res = await this.api.saveMediaStyle({
        profile: draft,
        applyToDefaults: this.applyToDefaults(),
        applyToAutopilot: this.applyToAutopilot(),
      });
      this.styleDraft.set(cloneProfile(res.profile));
      this.hasUnsavedStylePreview.set(false);
      this.toast.success(`Markenstil gespeichert und aktiviert (Version ${res.configVersion}).`);
      this.styleRes.reload();
      this.guideRes.reload();
      this.settingsRes.reload();
    } catch (err) {
      const msg = actionErrorMessage(err);
      this.styleSaveError.set(msg);
      this.toast.error(msg);
    } finally {
      this.savingStyle.set(false);
    }
  }

  protected updateSettingsField<K extends keyof SettingsFormState>(
    field: K,
    value: SettingsFormState[K],
  ): void {
    this.settingsForm.update((cur) => ({ ...cur, [field]: value }));
    this.settingsDirty.set(true);
  }

  protected updateSettingsNumber<K extends keyof SettingsFormState>(field: K, raw: string): void {
    if (raw.trim() === '') {
      this.settingsForm.update((cur) => ({ ...cur, [field]: Number.NaN }));
      this.settingsDirty.set(true);
      return;
    }
    const parsed = Number(raw);
    if (Number.isFinite(parsed)) {
      this.settingsForm.update((cur) => ({ ...cur, [field]: parsed }));
      this.settingsDirty.set(true);
    }
  }

  protected selectSafetyMode(mode: 'review' | 'autonomous', input?: HTMLInputElement): void {
    if (!this.isAdmin()) {
      return;
    }
    if (mode === 'review') {
      this.settingsForm.update((cur) => ({
        ...cur,
        autopilotAutoApprove: false,
        autopilotAutoSchedule: false,
      }));
      this.settingsDirty.set(true);
      return;
    }
    if (this.isAutonomousMode()) {
      return;
    }
    // Keep the radio unchecked until the user explicitly confirms.
    if (input) {
      input.checked = false;
    }
    this.dialog
      .confirm({
        title: 'Vollautonom-Modus wirklich aktivieren?',
        body:
          'Im Vollautonom-Modus werden täglich erzeugte Beiträge ohne manuelle Prüfung automatisch ' +
          'freigegeben und direkt auf den nächsten Zeitslot eingeplant. Für den sicheren Einstieg ' +
          'wird die Review-Queue empfohlen.',
        confirmLabel: 'Vollautonom aktivieren',
        cancelLabel: 'Bei Review-Queue bleiben',
        danger: true,
      })
      .subscribe((ok) => {
        if (!ok) {
          const rr = this.reviewRadio()?.nativeElement;
          if (rr) {
            rr.checked = true;
          }
          return;
        }
        this.settingsForm.update((cur) => ({
          ...cur,
          autopilotAutoApprove: true,
          autopilotAutoSchedule: true,
        }));
        this.settingsDirty.set(true);
      });
  }

  protected async toggleMediaProvider(id: string, enabled: boolean): Promise<void> {
    const sd = this.settingsData();
    if (!sd || !this.isAdmin() || this.togglingProviderId() !== null || this.savingSettings()) {
      return;
    }
    const existingRow = this.mediaProviders().find((p) => p.id === id);
    if (existingRow && existingRow.enabled === enabled) {
      return;
    }
    const displayName = existingRow?.displayName ?? MEDIA_PROVIDER_LABELS[id] ?? id;
    this.togglingProviderId.set(id);
    this.providerError.set('');
    this.providerOverrides.update((cur) => ({ ...cur, [id]: enabled }));
    try {
      const base = sd.config;
      const existingCfg = base.providers?.[id] ?? { enabled: false };
      const nextConfig: MediaConfigDoc = {
        ...base,
        providers: {
          ...(base.providers ?? {}),
          [id]: { ...existingCfg, enabled },
        },
        mcpServers: base.mcpServers ?? [],
        routing: base.routing ?? {},
        defaults: base.defaults ?? {
          audioEnabledByDefault: false,
          autoMuxAudioWithVideo: false,
        },
      };
      const comment = `${displayName} ${enabled ? 'aktiviert' : 'deaktiviert'}`;
      const saved = await this.api.saveConfig('media', nextConfig, sd.version, comment);
      this.settingsRes.set({
        ...sd,
        version: saved.version,
        config: nextConfig,
      });
      this.providerOverrides.update((cur) => {
        const next = { ...cur };
        delete next[id];
        return next;
      });
      this.toast.success(
        enabled
          ? `${displayName} aktiviert (Version ${saved.version}).`
          : `${displayName} deaktiviert (Version ${saved.version}).`,
      );
      this.settingsRes.reload();
      this.guideRes.reload();
    } catch (err) {
      this.providerOverrides.update((cur) => {
        const next = { ...cur };
        delete next[id];
        return next;
      });
      if (err instanceof ApiError && (err.status === 409 || err.code === 'version_conflict')) {
        const msg =
          'Die Konfiguration wurde inzwischen von jemand anderem geändert. Die aktuellen Werte werden neu geladen.';
        this.providerError.set(msg);
        this.toast.error(msg);
        this.settingsRes.reload();
      } else {
        const msg = `Anbieter-Status nicht geändert: ${actionErrorMessage(err)}`;
        this.providerError.set(msg);
        this.toast.error(msg);
      }
    } finally {
      this.togglingProviderId.set(null);
    }
  }

  protected loadOptimalDefaults(): void {
    const sd = this.settingsData();
    if (!sd) {
      return;
    }
    this.settingsForm.set(formFromConfig(sd.optimalDefaults));
    this.settingsDirty.set(true);
    this.settingsError.set('');
    this.toast.success(
      'Optimal-Standardwerte in das Formular geladen. Jetzt speichern zum Übernehmen.',
    );
  }

  private validateSettingsForm(form: SettingsFormState): string {
    const time = form.autopilotDailyTime.trim();
    if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(time)) {
      return 'Bitte eine gültige Uhrzeit im Format HH:MM (00:00–23:59) eingeben.';
    }
    const checks: [number, number, number, string][] = [
      [form.retentionDays, 1, 3650, 'Aufbewahrungsdauer (Tage)'],
      [form.autopilotLookbackDays, 7, 365, 'Rückblick-Zeitraum (Tage)'],
      [form.autopilotMaxPostsPerDay, 1, 10, 'Max. Posts pro Tag'],
      [form.maxImageMB, 1, 256, 'Max. Bildgröße (MB)'],
      [form.maxVideoMB, 1, 2000, 'Max. Videogröße (MB)'],
      [form.maxAudioMB, 1, 500, 'Max. Audiogröße (MB)'],
      [form.maxAssetsPerDraft, 1, 100, 'Max. Medien pro Entwurf'],
    ];
    for (const [val, min, max, label] of checks) {
      if (!Number.isFinite(val) || !Number.isInteger(val) || val < min || val > max) {
        return `${label} muss eine ganze Zahl zwischen ${min} und ${max} sein.`;
      }
    }
    return '';
  }

  protected async saveSettings(): Promise<void> {
    const sd = this.settingsData();
    if (!sd || !this.isAdmin() || this.savingSettings() || this.togglingProviderId() !== null) {
      return;
    }
    const validationError = this.validateSettingsForm(this.settingsForm());
    if (validationError) {
      this.settingsError.set(validationError);
      this.toast.error(validationError);
      return;
    }
    this.savingSettings.set(true);
    this.settingsError.set('');
    try {
      const nextConfig = mergeFormIntoConfig(sd.config, this.settingsForm());
      const res = await this.api.saveMediaSettings({
        version: sd.version,
        config: nextConfig,
        comment: 'Über Stil & Autonomie gespeichert',
      });
      this.settingsRes.set({
        ...sd,
        version: res.version,
        config: res.config,
      });
      this.settingsDirty.set(false);
      this.toast.success(`Optimal-Konfiguration gespeichert (Version ${res.version}).`);
      this.settingsRes.reload();
      this.guideRes.reload();
    } catch (err) {
      if (err instanceof ApiError && (err.status === 409 || err.code === 'version_conflict')) {
        const msg =
          'Die Konfiguration wurde inzwischen von jemand anderem geändert. Die aktuellen Werte werden neu geladen.';
        this.settingsError.set(msg);
        this.toast.error(msg);
        this.settingsRes.reload();
      } else {
        const msg = actionErrorMessage(err);
        this.settingsError.set(msg);
        this.toast.error(msg);
      }
    } finally {
      this.savingSettings.set(false);
    }
  }

  protected async copyText(value: string, label: string): Promise<void> {
    try {
      if (!navigator.clipboard?.writeText) {
        this.toast.error(`${label} konnte nicht kopiert werden.`);
        return;
      }
      await navigator.clipboard.writeText(value);
      this.toast.success(`${label} kopiert.`);
    } catch {
      this.toast.error(`${label} konnte nicht kopiert werden.`);
    }
  }
}
