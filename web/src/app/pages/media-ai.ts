import {
  Component,
  DestroyRef,
  OnInit,
  computed,
  effect,
  inject,
  resource,
  signal,
} from '@angular/core';
import { ActivatedRoute, Router, RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZDisclosure,
  ZEmptyState,
  ZField,
  ZInput,
  ZMetric,
  ZMetrics,
  ZPageHeader,
  ZPanel,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { formatDateTime, formatNumber } from '../core/format';
import {
  BrowserCaptureStatus,
  BrowserCaptureTestResult,
  GoogleAuthMode,
  GoogleOAuthClientRequest,
  GoogleOAuthStatus,
  MCPServerSecretRequest,
  MCPServerStatus,
  MCPToolInfo,
  MediaActivityEntry,
  MediaKind,
  MediaLogsFilter,
  MediaProviderInfo,
  MediaProviderTestResult,
  MediaStatus,
  MediaVoice,
  PiperStatus,
  PiperVoiceInfo,
  ReelAudioMode,
  StorageBackend,
  StorageCredentialsRequest,
  StorageProbeResult,
  StorageStatus,
  providerModels,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';

const KIND_LABEL: Record<MediaKind, string> = {
  image: 'Bild',
  video: 'Video',
  audio: 'Audio',
};

interface SecretFormState {
  token: string;
  headersJson: string;
  envJson: string;
}

const EMPTY_SECRET: SecretFormState = {
  token: '',
  headersJson: '',
  envJson: '',
};

interface StorageCredentialsFormState {
  accessKeyId: string;
  secretAccessKey: string;
  sessionToken: string;
}

const EMPTY_STORAGE_CREDENTIALS: StorageCredentialsFormState = {
  accessKeyId: '',
  secretAccessKey: '',
  sessionToken: '',
};

const STORAGE_BACKEND_LABEL: Record<StorageBackend, string> = {
  local: 'Lokal',
  s3: 'S3',
  hybrid: 'Hybrid (S3 + lokal)',
};

interface GoogleClientFormState {
  clientId: string;
  clientSecret: string;
  gcpProjectId: string;
  gcpLocation: string;
}

const EMPTY_GOOGLE_CLIENT: GoogleClientFormState = {
  clientId: '',
  clientSecret: '',
  gcpProjectId: '',
  gcpLocation: '',
};

const GOOGLE_AUTH_LABEL: Record<GoogleAuthMode, string> = {
  oauth: 'Verbunden (OAuth)',
  'api-key': 'API-Key aktiv',
  none: 'Nicht verbunden',
};

type LogStatusFilter = 'all' | 'active' | 'ready' | 'failed';
type LogsStreamMode = 'sse' | 'polling';

const LOG_FILTER_OPTIONS: ReadonlyArray<{ value: LogStatusFilter; label: string }> = [
  { value: 'all', label: 'Alle' },
  { value: 'active', label: 'Aktiv' },
  { value: 'ready', label: 'Bereit' },
  { value: 'failed', label: 'Fehler' },
];

const MAX_LIVE_LOGS = 100;
const MAX_TEST_MODEL_CHIPS = 12;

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

function parseStringMap(raw: string, fieldLabel: string): Record<string, string> | undefined {
  const trimmed = raw.trim();
  if (!trimmed) {
    return undefined;
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    throw new Error(`${fieldLabel} muss gültiges JSON sein.`);
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error(`${fieldLabel} muss ein JSON-Objekt (Schlüssel → Wert) sein.`);
  }
  const result: Record<string, string> = {};
  for (const [k, v] of Object.entries(parsed)) {
    if (typeof v !== 'string') {
      throw new Error(`Der Wert für „${k}“ in ${fieldLabel} muss ein Text sein.`);
    }
    result[k] = v;
  }
  return Object.keys(result).length > 0 ? result : undefined;
}

/**
 * AI Media & MCP management page (/media-ai): overview of direct media
 * providers (write-only API keys for ADMIN) and MCP servers (probe, tool
 * discovery and write-only secrets for ADMIN).
 */
@Component({
  selector: 'app-media-ai-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    ZAlert,
    ZBadge,
    ZButton,
    ZDisclosure,
    ZEmptyState,
    ZField,
    ZInput,
    ZMetric,
    ZMetrics,
    ZPageHeader,
    ZPanel,
    ZSelect,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  styles: [
    `
      .mcp-section-header {
        justify-content: space-between;
        align-items: center;
      }

      .metric-badge {
        justify-self: start;
      }

      .tool-filter {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
      }

      .tool-filter > z-field {
        flex: 1 1 20ch;
        min-inline-size: 0;
        max-inline-size: 32ch;
      }

      .schema-cell {
        white-space: normal;
        min-inline-size: 18ch;
      }

      .schema-pre {
        padding: var(--space-3);
        background: var(--surface-raised);
        border-radius: var(--radius-sm);
      }

      .google-redirect-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .google-redirect-row input {
        flex: 1 1 28ch;
        min-inline-size: 0;
      }

      .provider-toggle-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .provider-test-models {
        display: grid;
        gap: var(--space-1);
        margin-block-start: var(--space-2);
        min-inline-size: 0;
        overflow-wrap: anywhere;
      }

      .log-filter-bar {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .log-draft-link {
        color: var(--info);
        text-decoration: underline;
        text-underline-offset: 0.2em;
      }

      .log-draft-link:hover {
        color: var(--text);
      }

      .log-draft-link:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
        border-radius: var(--radius-sm);
      }

      .log-progress {
        display: grid;
        gap: var(--space-1);
      }

      .log-progress__meta {
        display: flex;
        flex-wrap: wrap;
        justify-content: space-between;
        align-items: center;
        gap: var(--space-2);
      }

      .log-progress__track {
        inline-size: 100%;
        block-size: var(--space-2);
        background: var(--surface-hover);
        border-radius: var(--radius-full);
        overflow: hidden;
      }

      .log-progress__bar {
        block-size: 100%;
        background: var(--info);
        border-radius: var(--radius-full);
      }

      .log-list {
        display: grid;
        gap: var(--space-2);
        margin: 0;
        padding: 0;
        list-style: none;
      }

      .log-entry {
        display: grid;
        gap: var(--space-1);
        padding: var(--space-2) var(--space-3);
        background: var(--surface-raised);
        border-radius: var(--radius-sm);
        min-inline-size: 0;
        overflow-wrap: anywhere;
      }

      .log-entry--error {
        border-inline-start: 0.25rem solid var(--danger);
      }

      .piper-preview-player {
        display: grid;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .piper-audio {
        inline-size: 100%;
        max-inline-size: 100%;
      }
    `,
  ],
  template: `
    <z-page-header
      title="Medien-KI &amp; MCP"
      sub="Direkt-Provider für Bild, Video und Audio sowie angebundene MCP-Server-Tools."
    >
      @if (isAdmin()) {
        <a zBtn="secondary" routerLink="/settings">Medien-Konfiguration öffnen</a>
      }
    </z-page-header>

    @if (caps.hasValue() || serversRes.hasValue()) {
      <section aria-label="Status-Übersicht">
        <z-panel flush>
          <z-metrics>
            <z-metric
              label="Aktive Direkt-Provider"
              [value]="caps.hasValue() ? num(activeProvidersCount()) : '–'"
              [unit]="caps.hasValue() ? '/ ' + num(providers().length) : ''"
              [sub]="activeProvidersSub()"
            />
            <z-metric
              label="Konfigurierte MCP-Server"
              [value]="serversRes.hasValue() ? num(enabledServersCount()) : '–'"
              [unit]="serversRes.hasValue() ? '/ ' + num(servers().length) : ''"
              [sub]="healthyServersSub()"
            />
            <z-metric
              label="Freigegebene MCP-Tools"
              [value]="serversRes.hasValue() ? num(allowedToolsCount()) : '–'"
              [unit]="discoveredToolsUnit()"
              [sub]="allowedToolsSub()"
            />
            <div class="z-metric" role="group" aria-label="FFmpeg-Muxing">
              <span class="z-metric__label">FFmpeg-Muxing</span>
              @if (caps.hasValue()) {
                <z-badge
                  class="metric-badge"
                  [status]="ffmpegAvailable() ? 'success' : 'neutral'"
                  dot
                  >{{ ffmpegAvailable() ? 'Verfügbar' : 'Optional (fehlt)' }}</z-badge
                >
                <span class="z-metric__sub">{{
                  ffmpegAvailable()
                    ? 'Video & Audio kombinieren'
                    : 'Separate Spuren weiterhin möglich'
                }}</span>
              } @else {
                <span class="z-metric__value">–</span>
                <span class="z-metric__sub">Status wird geladen</span>
              }
            </div>
          </z-metrics>
        </z-panel>
      </section>
    }

    @if (caps.hasValue() && !ffmpegAvailable()) {
      <z-alert status="info" icon="info" title="ffmpeg ist auf dem Server nicht verfügbar">
        Audio-Spuren können weiterhin separat erzeugt werden. Das automatische Zusammenführen (Mux)
        von Video und Audio ist deaktiviert, bis ffmpeg installiert ist.
      </z-alert>
    }

    <section class="app-content" aria-labelledby="google-flow-heading">
      <div class="app-row mcp-section-header">
        <h2 id="google-flow-heading" class="app-subheading">
          Google Flow (Veo &amp; Nano Banana) — Ein Google-Konto
        </h2>
        <div class="z-cluster">
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [loading]="googleRes.isLoading()"
            [disabled]="startingGoogleOAuth() || disconnectingGoogle()"
            (click)="googleRes.reload()"
          >
            Aktualisieren
          </button>
        </div>
      </div>

      @if (googleRes.error()) {
        <app-load-error
          [error]="googleRes.error()"
          title="Google-Flow-Status konnte nicht geladen werden"
          (retry)="googleRes.reload()"
        />
      } @else if (googleRes.isLoading() && !googleRes.hasValue()) {
        <app-loading label="Google-Flow-Status wird geladen" />
      } @else if (googleStatus(); as g) {
        <z-panel title="Google-Konto-Verbindung" headingLevel="3">
          <div class="app-content">
            <div class="z-cluster">
              <z-badge [status]="googleAuthBadge(g)" dot>{{ googleAuthLabel(g) }}</z-badge>
              <z-badge [status]="g.clientConfigured ? 'success' : 'warning'" dot>{{
                g.clientConfigured ? 'OAuth-Client konfiguriert' : 'OAuth-Client fehlt'
              }}</z-badge>
              @if (g.gcpProjectId) {
                <z-badge status="info">Vertex AI</z-badge>
              }
            </div>

            <z-alert
              status="info"
              icon="info"
              title="Ein einzelnes Google-Konto für Nano Banana &amp; Veo"
            >
              <strong>Ein einzelnes Google-Konto</strong> (OAuth 2.0 + PKCE oder AI Studio API-Key)
              deckt sowohl <strong>Nano Banana</strong> (Bildgenerierung) als auch
              <strong>Veo 2/3/3.1</strong> (Videogenerierung) offiziell über die Gemini API bzw.
              Vertex AI ab.
            </z-alert>

            <dl class="app-facts">
              <dt>Verbundenes Konto</dt>
              <dd>{{ googleAccountLabel(g) }}</dd>
              @if (g.expiresAt) {
                <dt>Token gültig bis</dt>
                <dd class="z-mono">{{ date(g.expiresAt) }}</dd>
              }
              @if (g.gcpProjectId) {
                <dt>GCP-Projekt-ID</dt>
                <dd class="z-mono">{{ g.gcpProjectId }}</dd>
              }
              @if (g.gcpLocation) {
                <dt>GCP-Region / Location</dt>
                <dd class="z-mono">{{ g.gcpLocation }}</dd>
              }
              <dt>Nano Banana (Bild)</dt>
              <dd>
                <span class="z-cluster">
                  @for (m of g.models.image; track $index) {
                    <z-badge status="neutral">{{ m }}</z-badge>
                  } @empty {
                    –
                  }
                </span>
              </dd>
              <dt>Veo (Video)</dt>
              <dd>
                <span class="z-cluster">
                  @for (m of g.models.video; track $index) {
                    <z-badge status="neutral">{{ m }}</z-badge>
                  } @empty {
                    –
                  }
                </span>
              </dd>
            </dl>

            <z-field
              label="Redirect-URI"
              for="google-redirect-uri"
              hint="Trage diese Adresse als autorisierte Weiterleitungs-URI in der Google Cloud Console ein."
            >
              <div class="google-redirect-row">
                <input zInput mono readonly id="google-redirect-uri" [value]="g.redirectUri" />
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [disabled]="!g.redirectUri"
                  (click)="copyGoogleRedirectUri(g.redirectUri)"
                >
                  Kopieren
                </button>
              </div>
            </z-field>

            @if (isAdmin()) {
              <div class="z-cluster">
                <button
                  zBtn="primary"
                  size="sm"
                  type="button"
                  [loading]="startingGoogleOAuth()"
                  [disabled]="!g.clientConfigured || startingGoogleOAuth() || disconnectingGoogle()"
                  (click)="connectGoogleAccount()"
                >
                  Mit Google-Konto verbinden
                </button>
                @if (g.connected && g.authMode === 'oauth') {
                  <button
                    zBtn="ghost"
                    size="sm"
                    type="button"
                    [loading]="disconnectingGoogle()"
                    [disabled]="disconnectingGoogle() || startingGoogleOAuth()"
                    (click)="confirmDisconnectGoogle()"
                  >
                    Verbindung trennen
                  </button>
                }
              </div>

              <z-disclosure
                title="OAuth-Client &amp; Vertex AI konfigurieren"
                [summary]="
                  g.clientConfigured ? 'Konfiguriert (Secret write-only)' : 'Nicht konfiguriert'
                "
              >
                <form
                  class="app-form"
                  novalidate
                  (submit)="$event.preventDefault(); saveGoogleOAuthClient()"
                >
                  @if (googleClientError()) {
                    <z-alert
                      role="alert"
                      status="danger"
                      icon="error"
                      title="OAuth-Client nicht gespeichert"
                    >
                      {{ googleClientError() }}
                    </z-alert>
                  }
                  <p class="app-text z-subtle">
                    Das Client Secret wird verschlüsselt gespeichert und niemals wieder im Klartext
                    angezeigt. Leer lassen, um ein gespeichertes Secret zu behalten.
                  </p>
                  <z-field label="Client ID" for="google-client-id">
                    <input
                      zInput
                      mono
                      type="text"
                      autocomplete="off"
                      id="google-client-id"
                      [value]="googleClientDraft().clientId"
                      (input)="updateGoogleClientDraft('clientId', $any($event.target).value)"
                    />
                  </z-field>
                  <z-field
                    label="Client Secret"
                    for="google-client-secret"
                    [hint]="
                      g.clientConfigured
                        ? 'Gespeichert (write-only). Leer lassen, um es zu behalten.'
                        : 'Wird verschlüsselt gespeichert.'
                    "
                  >
                    <input
                      zInput
                      mono
                      type="password"
                      autocomplete="new-password"
                      id="google-client-secret"
                      [value]="googleClientDraft().clientSecret"
                      (input)="updateGoogleClientDraft('clientSecret', $any($event.target).value)"
                    />
                  </z-field>
                  <z-field
                    label="GCP Project ID (optional)"
                    for="google-gcp-project-id"
                    hint="Optional für Vertex AI."
                  >
                    <input
                      zInput
                      mono
                      type="text"
                      autocomplete="off"
                      id="google-gcp-project-id"
                      [value]="googleClientDraft().gcpProjectId"
                      (input)="updateGoogleClientDraft('gcpProjectId', $any($event.target).value)"
                    />
                  </z-field>
                  <z-field
                    label="Region / Location (optional)"
                    for="google-gcp-location"
                    hint="Optional für Vertex AI, z. B. us-central1 oder europe-west4."
                  >
                    <input
                      zInput
                      mono
                      type="text"
                      autocomplete="off"
                      id="google-gcp-location"
                      [value]="googleClientDraft().gcpLocation"
                      (input)="updateGoogleClientDraft('gcpLocation', $any($event.target).value)"
                    />
                  </z-field>
                  <div class="z-cluster">
                    <button
                      zBtn="primary"
                      size="sm"
                      type="submit"
                      [loading]="savingGoogleClient()"
                      [disabled]="!googleClientDraft().clientId.trim() || savingGoogleClient()"
                    >
                      OAuth-Client speichern
                    </button>
                  </div>
                </form>
              </z-disclosure>
            }
          </div>
        </z-panel>
      }
    </section>

    <section class="app-content" aria-labelledby="media-providers-heading">
      <h2 id="media-providers-heading" class="app-subheading">Direkt-Provider</h2>

      @if (caps.error()) {
        <app-load-error
          [error]="caps.error()"
          title="Direkt-Provider konnten nicht geladen werden"
          (retry)="caps.reload()"
        />
      } @else if (caps.isLoading() && !caps.hasValue()) {
        <app-loading label="Direkt-Provider werden geladen" />
      } @else if (providers().length === 0) {
        <z-panel title="Keine Direkt-Provider" headingLevel="3">
          <z-empty-state title="Kein Medien-Provider konfiguriert">
            Hinterlege Medien-Provider in der Konfiguration, um Bilder, Videos oder Audio direkt zu
            erzeugen.
          </z-empty-state>
        </z-panel>
      } @else {
        <div class="app-columns">
          @for (p of providers(); track p.id) {
            <z-panel [title]="p.displayName" headingLevel="3">
              <div class="app-content">
                <div class="z-cluster">
                  <z-badge [status]="p.enabled ? 'success' : 'neutral'" dot>{{
                    p.enabled ? 'Aktiv' : 'Deaktiviert'
                  }}</z-badge>
                  @if (isCliProvider(p)) {
                    <z-badge [status]="p.configured ? 'success' : 'warning'" dot>{{
                      p.configured ? 'CLI bereit' : 'CLI nicht bereit'
                    }}</z-badge>
                  } @else if (isLocalProvider(p)) {
                    <z-badge [status]="p.configured ? 'success' : 'warning'" dot>{{
                      p.configured ? 'Bereit' : 'Nicht installiert'
                    }}</z-badge>
                    <z-badge status="neutral">Lokal (kein API-Key nötig)</z-badge>
                  } @else {
                    <z-badge [status]="p.configured ? 'success' : 'warning'" dot>{{
                      p.configured ? 'Konfiguriert' : 'Kein Schlüssel'
                    }}</z-badge>
                  }
                  @if (p.allowPrivate) {
                    <z-badge status="warning">Private Adressen erlaubt</z-badge>
                  }
                </div>

                @if (p.error) {
                  @if (isCliProvider(p)) {
                    <z-alert status="warning" icon="warning" title="CLI-Hinweis">
                      {{ p.error }}
                    </z-alert>
                  } @else if (isLocalProvider(p)) {
                    <z-alert status="warning" icon="warning" title="Hinweis des lokalen Anbieters">
                      {{ p.error }}
                    </z-alert>
                  } @else {
                    <z-alert status="danger" icon="error" title="Hinweis des Providers">
                      {{ p.error }}
                    </z-alert>
                  }
                }

                <dl class="app-facts">
                  <dt>ID</dt>
                  <dd class="z-mono">{{ p.id }}</dd>
                  <dt>Medienarten</dt>
                  <dd>
                    <span class="z-cluster">
                      @for (k of p.kinds; track k) {
                        <z-badge status="neutral">{{ kindLabel(k) }}</z-badge>
                      } @empty {
                        –
                      }
                    </span>
                  </dd>
                  <dt>Modelle</dt>
                  <dd class="z-mono">{{ modelsText(p) }}</dd>
                  <dt>Seitenverhältnisse</dt>
                  <dd class="z-mono">
                    {{ p.aspectRatios?.length ? p.aspectRatios.join(', ') : '–' }}
                  </dd>
                  @if ((p.maxDurationSeconds ?? 0) > 0) {
                    <dt>Max. Dauer</dt>
                    <dd class="z-mono">{{ p.maxDurationSeconds }}&nbsp;s</dd>
                  }
                  <dt>Funktionen</dt>
                  <dd>{{ capabilitiesText(p) }}</dd>
                </dl>

                @if (isAdmin()) {
                  <div class="provider-toggle-row">
                    <z-toggle
                      [checked]="p.enabled"
                      [disabled]="togglingProviderId() !== null"
                      [ariaLabelledby]="'provider-enabled-' + p.id"
                      (checkedChange)="toggleProviderEnabled(p, $event)"
                    />
                    <span [id]="'provider-enabled-' + p.id">
                      {{ p.enabled ? 'Anbieter aktiv' : 'Anbieter aktivieren' }}
                    </span>
                  </div>

                  <div class="z-cluster">
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="isTestingProvider(p.id)"
                      [disabled]="isTestingProvider(p.id)"
                      (click)="testProvider(p)"
                    >
                      Verbindung testen<span class="z-visually-hidden"> ({{ p.displayName }})</span>
                    </button>
                  </div>

                  @if (providerTestResult(p.id); as res) {
                    <z-alert
                      [attr.role]="res.ok ? 'status' : 'alert'"
                      [status]="res.ok ? 'success' : 'danger'"
                      [icon]="res.ok ? 'check' : 'error'"
                      [title]="res.ok ? 'Verbindungstest: OK' : 'Verbindungstest: Fehler'"
                    >
                      <div class="z-cluster">
                        <z-badge [status]="res.ok ? 'success' : 'danger'">{{
                          res.ok ? 'OK' : 'Fehler'
                        }}</z-badge>
                        @if (res.authMode) {
                          <span
                            >Auth-Modus: <span class="z-mono">{{ res.authMode }}</span></span
                          >
                        }
                        <span
                          >Latenz:
                          <span class="z-mono">{{ num(res.latencyMs) }}&nbsp;ms</span></span
                        >
                        @if (res.message) {
                          <span>{{ res.message }}</span>
                        }
                      </div>
                      @let testModels = res.models ?? [];
                      @if (testModels.length > 0) {
                        <div class="provider-test-models">
                          <span>
                            {{ num(testModels.length) }}
                            {{ testModels.length === 1 ? 'Modell' : 'Modelle' }} verfügbar:
                          </span>
                          <div class="z-cluster">
                            @for (m of visibleTestModels(testModels); track m) {
                              <z-badge status="neutral">{{ m }}</z-badge>
                            }
                            @if (remainingTestModelsCount(testModels) > 0) {
                              <z-badge status="neutral">
                                +{{ num(remainingTestModelsCount(testModels)) }} weitere
                              </z-badge>
                            }
                          </div>
                        </div>
                      }
                    </z-alert>
                  }

                  @if (isCliProvider(p)) {
                    <z-alert
                      status="info"
                      icon="info"
                      title="Authentifizierung über agy CLI-Sitzung"
                    >
                      Dieser Provider nutzt die bestehende
                      <span class="z-mono">agy</span>-CLI-Sitzung (geteilt mit LLM CLI unter
                      <span class="z-mono">/data/cli-home</span>). Es ist kein API-Schlüssel
                      erforderlich.
                    </z-alert>
                    <div class="z-cluster">
                      <a zBtn="secondary" size="sm" routerLink="/llm"
                        >CLI auf LLM-Seite verwalten</a
                      >
                    </div>
                  } @else if (isLocalProvider(p)) {
                    <z-alert
                      status="info"
                      icon="info"
                      title="Lokaler Anbieter (kein API-Key nötig)"
                    >
                      Dieser Anbieter läuft direkt auf dem Server. Es ist kein API-Schlüssel
                      erforderlich.
                    </z-alert>
                  } @else {
                    <z-disclosure
                      title="API-Schlüssel verwalten"
                      [summary]="p.configured ? 'Hinterlegt (write-only)' : 'Nicht hinterlegt'"
                    >
                      <form
                        class="app-form"
                        novalidate
                        (submit)="$event.preventDefault(); saveProviderKey(p)"
                      >
                        @if (keyError(p.id)) {
                          <z-alert
                            role="alert"
                            status="danger"
                            icon="error"
                            title="Schlüssel nicht gespeichert"
                          >
                            {{ keyError(p.id) }}
                          </z-alert>
                        }
                        <p class="app-text z-subtle">
                          Der Schlüssel wird verschlüsselt gespeichert und niemals wieder angezeigt.
                        </p>
                        <z-field
                          label="API-Schlüssel"
                          [for]="'provider-key-' + p.id"
                          hint="Nur zum Setzen oder Ersetzen."
                        >
                          <input
                            zInput
                            mono
                            type="password"
                            autocomplete="new-password"
                            [id]="'provider-key-' + p.id"
                            [value]="keyDraft(p.id)"
                            (input)="setKeyDraft(p.id, $any($event.target).value)"
                          />
                        </z-field>
                        <div class="z-cluster">
                          <button
                            zBtn="primary"
                            size="sm"
                            type="submit"
                            [disabled]="!keyDraft(p.id).trim() || savingKeyId() !== null"
                            [loading]="savingKeyId() === p.id"
                          >
                            Schlüssel speichern
                          </button>
                          @if (p.configured) {
                            <button
                              zBtn="ghost"
                              size="sm"
                              type="button"
                              [disabled]="deletingKeyId() !== null"
                              [loading]="deletingKeyId() === p.id"
                              (click)="confirmDeleteProviderKey(p)"
                            >
                              Schlüssel löschen
                            </button>
                          }
                        </div>
                      </form>
                    </z-disclosure>
                  }
                }
              </div>
            </z-panel>
          }
        </div>
      }
    </section>

    <section class="app-content" aria-labelledby="media-storage-heading">
      <div class="app-row mcp-section-header">
        <h2 id="media-storage-heading" class="app-subheading">
          S3 Object Storage &amp; 60-Tage-Aufbewahrung
        </h2>
        <div class="z-cluster">
          @if (isAdmin()) {
            <button
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="probingStorage()"
              [disabled]="probingStorage() || !storageRes.hasValue()"
              (click)="probeStorage()"
            >
              S3-Verbindung testen
            </button>
          }
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [loading]="storageRes.isLoading()"
            [disabled]="probingStorage()"
            (click)="refreshStorage()"
          >
            Aktualisieren
          </button>
        </div>
      </div>

      @if (storageRes.error()) {
        <app-load-error
          [error]="storageRes.error()"
          title="Speicherstatus konnte nicht geladen werden"
          (retry)="storageRes.reload()"
        />
      } @else if (storageRes.isLoading() && !storageRes.hasValue()) {
        <app-loading label="Speicherstatus wird geladen" />
      } @else if (storage(); as s) {
        <z-panel title="Speicher-Backend &amp; Aufbewahrung" headingLevel="3">
          <div class="app-content">
            <div class="z-cluster">
              <z-badge [status]="s.backend === 'local' ? 'neutral' : 'info'" dot>{{
                storageBackendLabel(s.backend)
              }}</z-badge>
              <z-badge [status]="storageConfiguredBadge(s)" dot>{{
                s.configured ? 'Konfiguriert' : 'Nicht konfiguriert'
              }}</z-badge>
              <z-badge [status]="storageHealthBadge(s)" dot>{{ storageHealthLabel(s) }}</z-badge>
              <z-badge status="info">{{ storageRetentionLabel(s.retentionDays) }}</z-badge>
            </div>

            <z-alert
              status="info"
              icon="info"
              title="S3-kompatible Speicher &amp; automatische Löschung"
            >
              Unterstützt S3-kompatible Anbieter wie AWS S3, MinIO, Cloudflare R2 und Hetzner Object
              Storage.
              @if (s.retentionDays > 0) {
                Gespeicherte Medien werden nach {{ num(s.retentionDays) }}
                {{ s.retentionDays === 1 ? 'Tag' : 'Tagen' }} automatisch gelöscht.
              } @else {
                Die automatische Löschung ist derzeit deaktiviert (Standard-Empfehlung: 60 Tage).
              }
            </z-alert>

            @if (s.backend === 'local') {
              <z-alert
                status="info"
                icon="info"
                title="Hinweis für Kubernetes: Persistenter Speicher empfohlen"
              >
                Derzeit ist lokaler Speicher aktiv. In Kubernetes empfiehlt sich S3-kompatibler
                Object Storage (oder <span class="z-mono">app.persistence.enabled=true</span> in
                Helm), damit erzeugte Medien bei Pod-Neustarts erhalten bleiben.
              </z-alert>
            }

            @if (storageProbe(); as probe) {
              <z-alert
                [attr.role]="probe.ok ? 'status' : 'alert'"
                [status]="probe.ok ? 'success' : 'warning'"
                [icon]="probe.ok ? 'check' : 'warning'"
                [title]="
                  probe.ok ? 'Verbindungstest erfolgreich' : 'Verbindungstest fehlgeschlagen'
                "
              >
                Backend: <span class="z-mono">{{ probe.backend }}</span> · Latenz:
                <span class="z-mono">{{ num(probe.latencyMs) }}&nbsp;ms</span>
                @if (probe.message) {
                  · {{ probe.message }}
                }
              </z-alert>
            }

            <dl class="app-facts">
              <dt>Bucket</dt>
              <dd class="z-mono">{{ s.bucket || '–' }}</dd>
              <dt>Endpoint</dt>
              <dd class="z-mono">{{ s.endpoint || '–' }}</dd>
              <dt>Region</dt>
              <dd class="z-mono">{{ s.region || '–' }}</dd>
              <dt>Prefix</dt>
              <dd class="z-mono">{{ s.prefix || '–' }}</dd>
              <dt>Lokaler Spiegel</dt>
              <dd>{{ s.localMirror ? 'Aktiv' : 'Aus' }}</dd>
              <dt>Statusmeldung</dt>
              <dd>{{ s.message || '–' }}</dd>
            </dl>

            @if (isAdmin()) {
              <z-disclosure
                title="S3-Zugangsdaten verwalten"
                [summary]="s.configured ? 'Hinterlegt (write-only)' : 'Nicht hinterlegt'"
              >
                <form
                  class="app-form"
                  novalidate
                  (submit)="$event.preventDefault(); saveStorageCredentials()"
                >
                  @if (storageCredsError()) {
                    <z-alert
                      role="alert"
                      status="danger"
                      icon="error"
                      title="S3-Zugangsdaten nicht gespeichert"
                    >
                      {{ storageCredsError() }}
                    </z-alert>
                  }
                  <p class="app-text z-subtle">
                    Access Key ID, Secret Access Key und optionales Session Token werden
                    verschlüsselt gespeichert und niemals wieder im Klartext angezeigt.
                  </p>
                  <z-field label="Access Key ID" for="s3-access-key-id">
                    <input
                      zInput
                      mono
                      type="text"
                      autocomplete="off"
                      id="s3-access-key-id"
                      [value]="storageCredsDraft().accessKeyId"
                      (input)="updateStorageCredsDraft('accessKeyId', $any($event.target).value)"
                    />
                  </z-field>
                  <z-field label="Secret Access Key" for="s3-secret-access-key">
                    <input
                      zInput
                      mono
                      type="password"
                      autocomplete="new-password"
                      id="s3-secret-access-key"
                      [value]="storageCredsDraft().secretAccessKey"
                      (input)="
                        updateStorageCredsDraft('secretAccessKey', $any($event.target).value)
                      "
                    />
                  </z-field>
                  <z-field
                    label="Session Token (optional)"
                    for="s3-session-token"
                    hint="Nur für temporäre STS-Zugangsdaten erforderlich."
                  >
                    <input
                      zInput
                      mono
                      type="password"
                      autocomplete="new-password"
                      id="s3-session-token"
                      [value]="storageCredsDraft().sessionToken"
                      (input)="updateStorageCredsDraft('sessionToken', $any($event.target).value)"
                    />
                  </z-field>
                  @if (storageCredsPartialHint(); as hint) {
                    <p class="app-text z-subtle" role="status" aria-live="polite">{{ hint }}</p>
                  }
                  <div class="z-cluster">
                    <button
                      zBtn="primary"
                      size="sm"
                      type="submit"
                      [disabled]="!canSaveStorageCreds() || savingStorageCreds()"
                      [loading]="savingStorageCreds()"
                    >
                      Zugangsdaten speichern
                    </button>
                    @if (s.configured) {
                      <button
                        zBtn="ghost"
                        size="sm"
                        type="button"
                        [disabled]="deletingStorageCreds()"
                        [loading]="deletingStorageCreds()"
                        (click)="confirmDeleteStorageCredentials()"
                      >
                        Zugangsdaten löschen
                      </button>
                    }
                  </div>
                </form>
              </z-disclosure>
            }
          </div>
        </z-panel>
      }
    </section>

    <section class="app-content" aria-labelledby="browser-capture-heading">
      <div class="app-row mcp-section-header">
        <h2 id="browser-capture-heading" class="app-subheading">Live-Chrome Video-Capture</h2>
      </div>
      @if (browserStatus(); as bc) {
        <z-panel padding="md">
          <div class="app-form">
            <div class="z-cluster">
              <z-badge [status]="bc.cdpConfigured ? 'success' : 'warning'">
                {{ bc.cdpConfigured ? 'Chrome verbunden' : 'Chrome nicht konfiguriert' }}
              </z-badge>
              <z-badge
                [status]="
                  bc.hasSyntheticToken || bc.hasLoginPassword || bc.hasCookieHeader
                    ? 'success'
                    : 'neutral'
                "
              >
                {{
                  bc.hasSyntheticToken
                    ? 'Synthetic-Session aktiv'
                    : bc.hasLoginPassword
                      ? 'Login aktiv'
                      : bc.hasCookieHeader
                        ? 'Cookie aktiv'
                        : 'Nur öffentlich'
                }}
              </z-badge>
              <z-badge status="neutral">Modus: {{ bc.authMode }}</z-badge>
            </div>
            <p class="app-text z-subtle">
              Nimmt echte mobile Seiten auf <span class="z-mono">{{ bc.siteBaseUrl }}</span> als
              9:16-Walkthrough-Reel (<span class="z-mono">zenit-browser-reel-v1</span>) auf, sowohl
              nicht eingeloggt als auch im eingeloggten Kundenpanel.
            </p>
            @if (isAdmin()) {
              <div class="z-cluster">
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="browserTesting()"
                  [disabled]="browserTesting()"
                  (click)="runBrowserTest('anonymous', '/flex')"
                >
                  Gast-Aufruf testen (/flex)
                </button>
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="browserTesting()"
                  [disabled]="browserTesting()"
                  (click)="runBrowserTest('authenticated', '/user/dashboard')"
                >
                  Eingeloggt testen (/user/dashboard)
                </button>
              </div>
              @if (browserTestResult(); as tr) {
                <z-alert
                  [status]="tr.ok ? 'success' : 'danger'"
                  [icon]="tr.ok ? 'check_circle' : 'error'"
                  [title]="tr.ok ? 'Chrome-Aufruf erfolgreich' : 'Chrome-Aufruf fehlgeschlagen'"
                >
                  @if (tr.ok) {
                    <span class="z-mono">{{ tr.displayPath }}</span>
                    ({{ tr.authenticated ? 'eingeloggt' : 'nicht eingeloggt' }}, {{ tr.width }}×{{
                      tr.height
                    }}
                    px, {{ tr.durationMs }} ms)
                  } @else {
                    {{ tr.error }}
                  }
                </z-alert>
              }
              <z-disclosure
                title="Zugangsdaten für eingeloggte Aufnahmen"
                [summary]="
                  bc.hasSyntheticToken || bc.hasLoginPassword || bc.hasCookieHeader
                    ? 'Hinterlegt (write-only)'
                    : 'Nicht hinterlegt'
                "
              >
                <form
                  class="app-form"
                  novalidate
                  (submit)="$event.preventDefault(); saveBrowserCredentials()"
                >
                  <z-field label="Synthetic-Session-Token (zst_…)" for="bc-syn-token">
                    <input
                      zInput
                      id="bc-syn-token"
                      type="password"
                      autocomplete="off"
                      [value]="browserSynToken()"
                      (input)="browserSynToken.set($any($event.target).value)"
                      placeholder="Leer lassen, um gespeicherten Wert zu behalten"
                    />
                  </z-field>
                  <z-field label="Login-Passwort (optional)" for="bc-login-pw">
                    <input
                      zInput
                      id="bc-login-pw"
                      type="password"
                      autocomplete="off"
                      [value]="browserLoginPw()"
                      (input)="browserLoginPw.set($any($event.target).value)"
                      placeholder="Für login_api / login_form"
                    />
                  </z-field>
                  <div class="z-cluster">
                    <button zBtn="primary" size="sm" type="submit" [loading]="browserSaving()">
                      Verschlüsselt speichern
                    </button>
                  </div>
                </form>
              </z-disclosure>
            }
          </div>
        </z-panel>
      }
    </section>

    <section class="app-content" aria-labelledby="piper-tts-heading">
      <div class="app-row mcp-section-header">
        <h2 id="piper-tts-heading" class="app-subheading">Lokale deutsche KI-Stimme (Piper TTS)</h2>
        <div class="z-cluster">
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [loading]="piperRes.isLoading()"
            [disabled]="piperInstalling() || piperPreviewing()"
            (click)="piperRes.reload()"
          >
            Aktualisieren
          </button>
        </div>
      </div>

      @if (piperRes.error()) {
        <app-load-error
          [error]="piperRes.error()"
          title="Piper-TTS-Status konnte nicht geladen werden"
          (retry)="piperRes.reload()"
        />
      } @else if (piperRes.isLoading() && !piperRes.hasValue()) {
        <app-loading label="Piper-TTS-Status wird geladen" />
      } @else if (piperStatus(); as ps) {
        <z-panel title="Piper TTS (Offline-Voiceover)" headingLevel="3">
          <div class="app-form">
            <div class="z-cluster">
              <z-badge [status]="piperStatusBadge(ps)" dot>{{ piperStatusLabel(ps) }}</z-badge>
              @if (ps.arch) {
                <z-badge status="neutral">Architektur: {{ ps.arch }}</z-badge>
              }
              @if (selectedPiperVoice(); as voice) {
                <z-badge [status]="voice.installed ? 'success' : 'neutral'">{{
                  voice.installed ? 'Stimme installiert' : 'Stimme nicht geladen'
                }}</z-badge>
                @if (voice.sizeBytes > 0) {
                  <z-badge status="neutral">Größe: {{ formatVoiceSize(voice.sizeBytes) }}</z-badge>
                }
              }
            </div>

            <p class="app-text z-subtle">
              Erzeugt natürliche deutsche Voiceover direkt auf dem Server — ohne externe API-Kosten
              und ohne API-Schlüssel.
            </p>

            @if (ps.error) {
              <z-alert role="alert" status="warning" icon="warning" title="Piper-Hinweis">
                {{ ps.error }}
              </z-alert>
            }

            @if (piperInstallError()) {
              <z-alert
                role="alert"
                status="danger"
                icon="error"
                title="Installation fehlgeschlagen"
              >
                {{ piperInstallError() }}
              </z-alert>
            }

            @if (piperPreviewError()) {
              <z-alert role="alert" status="danger" icon="error" title="Hörprobe fehlgeschlagen">
                {{ piperPreviewError() }}
              </z-alert>
            }

            @if (ps.binaryPath || ps.defaultVoiceId) {
              <dl class="app-facts">
                @if (ps.binaryPath) {
                  <dt>Binary-Pfad</dt>
                  <dd class="z-mono">{{ ps.binaryPath }}</dd>
                }
                @if (ps.defaultVoiceId) {
                  <dt>Standard-Stimme</dt>
                  <dd class="z-mono">{{ ps.defaultVoiceId }}</dd>
                }
              </dl>
            }

            @if (ps.voices.length > 0) {
              <div class="app-row app-row--top">
                <z-field label="Deutsche Stimme" for="piper-voice-select">
                  <z-select>
                    <select
                      id="piper-voice-select"
                      [value]="selectedPiperVoiceId()"
                      [disabled]="piperInstalling() || piperPreviewing()"
                      (change)="piperVoiceSelection.set($any($event.target).value)"
                    >
                      @for (v of ps.voices; track v.id) {
                        <option [value]="v.id">{{ piperVoiceOptionLabel(v) }}</option>
                      }
                    </select>
                  </z-select>
                </z-field>
              </div>

              @if (selectedPiperVoice(); as voice) {
                @if (voice.description) {
                  <p class="app-text z-subtle">{{ voice.description }}</p>
                }
              }
            }

            @if (canPreviewPiper()) {
              <z-field label="Testtext für Hörprobe" for="piper-preview-text">
                <input
                  zInput
                  id="piper-preview-text"
                  type="text"
                  [value]="piperPreviewText()"
                  [disabled]="piperPreviewing()"
                  (input)="piperPreviewText.set($any($event.target).value)"
                  placeholder="Kurzer deutscher Beispieltext für die Hörprobe …"
                />
              </z-field>
            }

            <div class="z-cluster">
              @if (isAdmin()) {
                <button
                  zBtn="primary"
                  size="sm"
                  type="button"
                  [loading]="piperInstalling() || ps.installing"
                  [disabled]="piperInstalling() || ps.installing"
                  (click)="installPiperVoice()"
                >
                  Stimme installieren
                </button>
              }
              @if (canPreviewPiper()) {
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="piperPreviewing()"
                  [disabled]="
                    piperPreviewing() ||
                    piperInstalling() ||
                    ps.installing ||
                    !canPlaySelectedPiperVoice(ps)
                  "
                  (click)="previewPiperVoice()"
                >
                  Hörprobe
                </button>
              }
            </div>

            @if (piperPreviewUrl(); as audioUrl) {
              <div class="piper-preview-player" role="region" aria-label="Hörprobe">
                @if (piperPreviewVoiceLabel()) {
                  <span class="z-subtle">Hörprobe: {{ piperPreviewVoiceLabel() }}</span>
                }
                <audio class="piper-audio" controls playsinline [src]="audioUrl"></audio>
              </div>
            }
          </div>
        </z-panel>
      }
    </section>

    <section class="app-content" aria-labelledby="elevenlabs-tts-heading">
      <div class="app-row mcp-section-header">
        <h2 id="elevenlabs-tts-heading" class="app-subheading">
          ElevenLabs (Premium-Audio &amp; Stimmen)
        </h2>
        <div class="z-cluster">
          @if (elevenLabsStatusBadge(); as elBadge) {
            <z-badge [status]="elBadge.status" [dot]="true">{{ elBadge.label }}</z-badge>
          }
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [loading]="elevenLabsLoadingVoices()"
            [disabled]="elevenLabsLoadingVoices() || !elevenLabsConfigured()"
            (click)="loadElevenLabsVoices()"
          >
            Stimmen laden
          </button>
        </div>
      </div>

      <z-panel
        title="ElevenLabs Sprachausgabe (TTS &amp; SFX)"
        subtitle="Optionaler Cloud-Audio-Anbieter mit Priorität vor OpenAI und lokalem Piper-Fallback. API-Schlüssel oben unter Direkt-Provider bei ElevenLabs hinterlegen."
      >
        <div class="app-form">
          @if (!elevenLabsConfigured()) {
            <z-alert status="info" icon="info" title="API-Schlüssel erforderlich">
              Hinterlege deinen ElevenLabs-API-Schlüssel (<code>xi-api-key</code>) oben bei den
              Direkt-Providern unter <strong>ElevenLabs</strong>, um Stimmen zu laden und ElevenLabs
              als Standard-Voiceover zu nutzen.
            </z-alert>
          }

          @if (elevenLabsError()) {
            <z-alert role="alert" status="danger" icon="error" title="ElevenLabs-Fehler">
              {{ elevenLabsError() }}
            </z-alert>
          }

          <div class="app-row app-row--top">
            <z-field label="Audio-Modell" for="elevenlabs-model-select">
              <z-select>
                <select
                  id="elevenlabs-model-select"
                  [value]="elevenLabsModel()"
                  [disabled]="elevenLabsSaving()"
                  (change)="elevenLabsModel.set($any($event.target).value)"
                >
                  @for (m of elevenLabsModels(); track m) {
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
                  [value]="elevenLabsVoiceId()"
                  [disabled]="elevenLabsSaving() || elevenLabsLoadingVoices()"
                  (change)="elevenLabsVoiceId.set($any($event.target).value)"
                >
                  <option value="">Automatisch (DE bevorzugt)</option>
                  @for (v of elevenLabsVoices(); track v.id) {
                    <option [value]="v.id">{{ elevenLabsVoiceOptionLabel(v) }}</option>
                  }
                </select>
              </z-select>
            </z-field>
          </div>

          @if (selectedElevenLabsPreviewUrl(); as elPreviewUrl) {
            <div class="piper-preview-player" role="region" aria-label="ElevenLabs Stimmvorschau">
              <span class="z-subtle">Stimmvorschau: {{ selectedElevenLabsVoiceName() }}</span>
              <audio class="piper-audio" controls playsinline [src]="elPreviewUrl"></audio>
            </div>
          }

          @if (isAdmin()) {
            <div class="z-cluster">
              <button
                zBtn="primary"
                size="sm"
                type="button"
                [loading]="elevenLabsSaving()"
                [disabled]="elevenLabsSaving() || !elevenLabsConfigured()"
                (click)="saveElevenLabsConfig()"
              >
                ElevenLabs aktivieren &amp; speichern
              </button>
            </div>
          }
        </div>
      </z-panel>
    </section>

    <section class="app-content" aria-labelledby="reel-audio-heading">
      <div class="app-row mcp-section-header">
        <h2 id="reel-audio-heading" class="app-subheading">Reel-Audio &amp; Studio-Polish</h2>
        <div class="z-cluster">
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [loading]="mediaSettingsRes.isLoading()"
            [disabled]="savingReelAudioMode()"
            (click)="mediaSettingsRes.reload()"
          >
            Aktualisieren
          </button>
        </div>
      </div>

      @if (mediaSettingsRes.error()) {
        <app-load-error
          [error]="mediaSettingsRes.error()"
          title="Reel-Audio-Einstellungen konnten nicht geladen werden"
          (retry)="mediaSettingsRes.reload()"
        />
      } @else if (mediaSettingsRes.isLoading() && !mediaSettingsRes.hasValue()) {
        <app-loading label="Reel-Audio-Einstellungen werden geladen" />
      } @else {
        <z-panel title="Reel-Audio-Standard" headingLevel="3">
          <div class="app-form">
            <div class="z-cluster">
              <z-badge status="info">Studio-Polish (-14 LUFS)</z-badge>
              <z-badge status="neutral">IG-Safe-Zone Untertitel</z-badge>
              @if (selectedReelAudioMode() === 'voiceover_bed') {
                <z-badge status="success" dot>Sidechain-Ducking aktiv</z-badge>
              }
            </div>

            <p class="app-text z-subtle">
              Reels nutzen sprecher-synchrones Timing, automatisches Studio-Polish (<code
                >-14 LUFS</code
              >) und Untertitel in der IG-Safe-Zone. Im Modus
              <strong>Voiceover + Musikbett (Sidechain-Ducking)</strong> wird ein sanft abgeducktes
              Musikbett unter die deutsche Stimme gemischt.
            </p>

            @if (reelAudioModeError()) {
              <z-alert role="alert" status="danger" icon="error" title="Speichern fehlgeschlagen">
                {{ reelAudioModeError() }}
              </z-alert>
            }

            <div class="app-row app-row--top">
              <z-field
                label="Reel-Audio-Standard"
                for="media-ai-reel-audio-mode"
                hint="Standard-Audiomodus für neue Reels und den Autopilot."
              >
                <z-select>
                  <select
                    id="media-ai-reel-audio-mode"
                    [value]="selectedReelAudioMode()"
                    [disabled]="!isAdmin() || savingReelAudioMode()"
                    (change)="onReelAudioModeChange($any($event.target).value)"
                  >
                    <option value="voiceover" [selected]="selectedReelAudioMode() === 'voiceover'">
                      Mit deutscher Stimme (Voiceover)
                    </option>
                    <option
                      value="voiceover_bed"
                      [selected]="selectedReelAudioMode() === 'voiceover_bed'"
                    >
                      Voiceover + Musikbett (Sidechain-Ducking)
                    </option>
                    <option value="silence" [selected]="selectedReelAudioMode() === 'silence'">
                      Stumm (ohne Störton)
                    </option>
                    <option value="ambient" [selected]="selectedReelAudioMode() === 'ambient'">
                      Dezenter Hintergrundton
                    </option>
                  </select>
                </z-select>
              </z-field>
            </div>

            @if (isAdmin()) {
              <div class="z-cluster">
                <button
                  zBtn="primary"
                  size="sm"
                  type="button"
                  [loading]="savingReelAudioMode()"
                  [disabled]="savingReelAudioMode()"
                  (click)="saveReelAudioMode()"
                >
                  Reel-Audio-Standard speichern
                </button>
              </div>
            }
          </div>
        </z-panel>
      }
    </section>

    <section class="app-content" aria-labelledby="mcp-servers-heading">
      <div class="app-row mcp-section-header">
        <h2 id="mcp-servers-heading" class="app-subheading">MCP-Server</h2>
        <div class="z-cluster">
          @if (isAdmin()) {
            <button
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="bulkProbing()"
              [disabled]="anyProbing() || enabledServers().length === 0"
              (click)="probeAllServers()"
            >
              Alle MCP-Server testen
            </button>
          }
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [loading]="serversRes.isLoading()"
            [disabled]="bulkProbing()"
            (click)="refreshServers()"
          >
            Aktualisieren
          </button>
        </div>
      </div>

      @if (serversRes.error()) {
        <app-load-error
          [error]="serversRes.error()"
          title="MCP-Server konnten nicht geladen werden"
          (retry)="serversRes.reload()"
        />
      } @else if (serversRes.isLoading() && !serversRes.hasValue()) {
        <app-loading label="MCP-Server werden geladen" />
      } @else if (servers().length === 0) {
        <z-panel title="Keine MCP-Server" headingLevel="3">
          <z-empty-state title="Kein MCP-Server konfiguriert">
            Konfiguriere MCP-Server in den Einstellungen, um externe Medien-Tools über das Model
            Context Protocol einzubinden.
          </z-empty-state>
        </z-panel>
      } @else {
        @for (s of servers(); track s.id) {
          <z-panel [title]="s.name" headingLevel="3">
            <div class="app-content">
              <div class="z-cluster">
                <z-badge [status]="s.enabled ? 'success' : 'neutral'" dot>{{
                  s.enabled ? 'Aktiv' : 'Deaktiviert'
                }}</z-badge>
                <z-badge [status]="serverHealthBadge(s)" dot>{{ serverHealthLabel(s) }}</z-badge>
                <z-badge status="neutral">{{ s.transport }}</z-badge>
                <z-badge [status]="s.configured ? 'info' : 'neutral'">{{
                  s.configured ? 'Zugangsdaten gesetzt' : 'Keine Zugangsdaten'
                }}</z-badge>
                @if (s.allowPrivate) {
                  <z-badge status="warning">Private Adressen erlaubt</z-badge>
                }
              </div>

              <dl class="app-facts">
                <dt>ID</dt>
                <dd class="z-mono">{{ s.id }}</dd>
                <dt>Zuletzt geprüft</dt>
                <dd class="z-mono">{{ date(s.probedAt) }}</dd>
                <dt>Statusmeldung</dt>
                <dd>{{ s.message || '–' }}</dd>
                <dt>Erlaubte Tools</dt>
                <dd class="z-mono">
                  {{ s.allowedTools?.length ?? 0 }} ({{ s.tools?.length ?? 0 }} entdeckt)
                </dd>
              </dl>

              @if (isAdmin()) {
                <div class="z-cluster">
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [loading]="isProbing(s.id)"
                    [disabled]="isProbing(s.id) || bulkProbing()"
                    (click)="probeServer(s)"
                  >
                    Verbindung &amp; Tools testen<span class="z-visually-hidden">
                      ({{ s.name }})</span
                    >
                  </button>
                </div>
              }

              @if ((s.tools?.length ?? 0) === 0) {
                <p class="app-text z-subtle">
                  Keine Tools entdeckt. Teste die Verbindung, um die verfügbaren Tools per
                  <span class="z-mono">tools/list</span> abzurufen.
                </p>
              } @else {
                <div class="tool-filter">
                  <z-field label="Tools filtern" [for]="'mcp-tool-filter-' + s.id">
                    <input
                      zInput
                      type="search"
                      placeholder="Tools filtern…"
                      [id]="'mcp-tool-filter-' + s.id"
                      [attr.aria-label]="'Tools von ' + s.name + ' filtern'"
                      [value]="toolFilter(s.id)"
                      (input)="setToolFilter(s.id, $any($event.target).value)"
                    />
                  </z-field>
                  <span class="z-subtle" role="status" aria-live="polite">{{
                    filteredToolsCountLabel(s)
                  }}</span>
                </div>
                @let filtered = filteredTools(s);
                @if (filtered.length === 0) {
                  <div class="z-cluster">
                    <p class="app-text z-subtle">
                      Keine Tools entsprechen dem Filter „{{ toolFilter(s.id).trim() }}“.
                    </p>
                    <button zBtn="ghost" size="sm" type="button" (click)="setToolFilter(s.id, '')">
                      Filter zurücksetzen
                    </button>
                  </div>
                } @else {
                  <z-table-container [ariaLabel]="'Entdeckte Tools von ' + s.name">
                    <table zTable>
                      <thead>
                        <tr>
                          <th scope="col">Tool</th>
                          <th scope="col">Beschreibung</th>
                          <th scope="col">Typ</th>
                          <th scope="col">Freigabe</th>
                          <th scope="col">Schema</th>
                        </tr>
                      </thead>
                      <tbody>
                        @for (t of filtered; track t.name) {
                          <tr>
                            <th scope="row" class="z-mono">{{ t.name }}</th>
                            <td>{{ t.description || '–' }}</td>
                            <td>
                              <z-badge status="info">{{ kindLabel(t.kind) }}</z-badge>
                            </td>
                            <td>
                              <z-badge [status]="t.allowed ? 'success' : 'neutral'" dot>{{
                                t.allowed ? 'Erlaubt' : 'Nicht erlaubt'
                              }}</z-badge>
                            </td>
                            <td class="schema-cell">
                              @if (hasSchema(t.inputSchema)) {
                                <z-disclosure
                                  title="inputSchema"
                                  titleMono
                                  [summary]="schemaSummary(t.inputSchema)"
                                >
                                  <pre class="app-pre z-mono schema-pre">{{
                                    formatSchema(t.inputSchema)
                                  }}</pre>
                                </z-disclosure>
                              } @else {
                                <span class="z-subtle">–</span>
                              }
                            </td>
                          </tr>
                        }
                      </tbody>
                    </table>
                  </z-table-container>
                }
              }

              @if (isAdmin()) {
                <z-disclosure
                  title="Secret / Zugangsdaten verwalten"
                  [summary]="s.configured ? 'Hinterlegt (write-only)' : 'Nicht hinterlegt'"
                >
                  <form
                    class="app-form"
                    novalidate
                    (submit)="$event.preventDefault(); saveServerSecret(s)"
                  >
                    @if (secretError(s.id)) {
                      <z-alert
                        role="alert"
                        status="danger"
                        icon="error"
                        title="Secret nicht gespeichert"
                      >
                        {{ secretError(s.id) }}
                      </z-alert>
                    }
                    <p class="app-text z-subtle">
                      Token, HTTP-Header und Umgebungsvariablen werden verschlüsselt gespeichert und
                      nie wieder im Klartext zurückgegeben.
                    </p>
                    <z-field label="Bearer-Token (optional)" [for]="'mcp-token-' + s.id">
                      <input
                        zInput
                        mono
                        type="password"
                        autocomplete="new-password"
                        [id]="'mcp-token-' + s.id"
                        [value]="secretDraft(s.id).token"
                        (input)="updateSecretDraft(s.id, 'token', $any($event.target).value)"
                      />
                    </z-field>
                    <z-field
                      label="Header als JSON (optional)"
                      [for]="'mcp-headers-' + s.id"
                      hint='Beispiel: {"X-Api-Key": "…"}'
                      [error]="secretFieldError(s.id, 'headersJson')"
                    >
                      <textarea
                        zInput
                        mono
                        rows="2"
                        [id]="'mcp-headers-' + s.id"
                        [invalid]="!!secretFieldError(s.id, 'headersJson')"
                        [value]="secretDraft(s.id).headersJson"
                        (input)="updateSecretDraft(s.id, 'headersJson', $any($event.target).value)"
                      ></textarea>
                    </z-field>
                    <z-field
                      label="Umgebungsvariablen (env) als JSON (optional)"
                      [for]="'mcp-env-' + s.id"
                      hint='Beispiel: {"API_KEY": "…"}'
                      [error]="secretFieldError(s.id, 'envJson')"
                    >
                      <textarea
                        zInput
                        mono
                        rows="2"
                        [id]="'mcp-env-' + s.id"
                        [invalid]="!!secretFieldError(s.id, 'envJson')"
                        [value]="secretDraft(s.id).envJson"
                        (input)="updateSecretDraft(s.id, 'envJson', $any($event.target).value)"
                      ></textarea>
                    </z-field>
                    <div class="z-cluster">
                      <button
                        zBtn="primary"
                        size="sm"
                        type="submit"
                        [disabled]="!hasSecretInput(s.id) || savingSecretId() !== null"
                        [loading]="savingSecretId() === s.id"
                      >
                        Secret speichern
                      </button>
                      @if (s.configured) {
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          [disabled]="deletingSecretId() !== null"
                          [loading]="deletingSecretId() === s.id"
                          (click)="confirmDeleteServerSecret(s)"
                        >
                          Secret löschen
                        </button>
                      }
                    </div>
                  </form>
                </z-disclosure>
              }
            </div>
          </z-panel>
        }
      }
    </section>

    <section class="app-content" aria-labelledby="media-logs-heading">
      <div class="app-row mcp-section-header">
        <h2 id="media-logs-heading" class="app-subheading">Live-Status &amp; Generierungs-Logs</h2>
        <div class="z-cluster">
          <z-badge [status]="logsStreamMode() === 'sse' ? 'success' : 'neutral'" dot>{{
            logsStreamMode() === 'sse' ? 'Live (SSE)' : 'Polling (Fallback)'
          }}</z-badge>
          @if (hasActiveLogs()) {
            <z-badge status="info" dot>Erzeugung läuft (aktualisiert automatisch)</z-badge>
          }
          <button
            zBtn="secondary"
            size="sm"
            type="button"
            [disabled]="visibleLogs().length === 0"
            (click)="copyVisibleLogs()"
          >
            {{ logsCopied() ? 'Logs kopiert' : 'Alle Logs kopieren' }}
          </button>
          <button
            zBtn="ghost"
            size="sm"
            type="button"
            [loading]="mediaLogsRes.isLoading()"
            (click)="refreshLogs()"
          >
            Aktualisieren
          </button>
        </div>
      </div>

      <div class="log-filter-bar" role="group" aria-label="Logs nach Status filtern">
        @for (opt of logFilterOptions; track opt.value) {
          <button
            [zBtn]="logStatusFilter() === opt.value ? 'primary' : 'secondary'"
            size="sm"
            type="button"
            [attr.aria-pressed]="logStatusFilter() === opt.value"
            (click)="setLogStatusFilter(opt.value)"
          >
            {{ opt.label }}
          </button>
        }
        <span class="z-subtle" role="status" aria-live="polite">
          @if (logsCopied()) {
            In die Zwischenablage kopiert
          } @else {
            {{ logsCountLabel() }}
          }
        </span>
      </div>

      @if (mediaLogsRes.error() && visibleLogs().length === 0) {
        <app-load-error
          [error]="mediaLogsRes.error()"
          title="Generierungs-Logs konnten nicht geladen werden"
          (retry)="refreshLogs()"
        />
      } @else if (
        mediaLogsRes.isLoading() && !mediaLogsRes.hasValue() && visibleLogs().length === 0
      ) {
        <app-loading label="Generierungs-Logs werden geladen" [rows]="2" />
      } @else if (visibleLogs().length === 0) {
        <z-panel title="Keine Einträge" headingLevel="3">
          @if (logStatusFilter() === 'all') {
            <z-empty-state title="Noch keine Generierungen protokolliert">
              Sobald du ein Bild, Video oder Audio erzeugst, erscheinen hier Live-Status und
              detaillierte Schritte.
            </z-empty-state>
          } @else {
            <z-empty-state [title]="'Keine Logs für „' + activeLogFilterLabel() + '“'">
              Für den ausgewählten Statusfilter liegen derzeit keine Einträge vor.
            </z-empty-state>
            <div class="z-cluster">
              <button zBtn="ghost" size="sm" type="button" (click)="setLogStatusFilter('all')">
                Filter zurücksetzen
              </button>
            </div>
          }
        </z-panel>
      } @else {
        <div class="app-content">
          @for (entry of visibleLogs(); track entry.assetId) {
            <z-panel
              [title]="kindLabel(entry.kind) + ' · ' + (entry.provider || entry.source)"
              headingLevel="3"
            >
              <div class="app-content">
                <div class="z-cluster">
                  <z-badge [status]="activityStatusBadge(entry.status)" dot>{{
                    activityStatusLabel(entry.status)
                  }}</z-badge>
                  @if (entry.stage) {
                    <z-badge status="info">{{ entry.stage }}</z-badge>
                  }
                  @if (entry.model) {
                    <span class="z-mono z-subtle">{{ entry.model }}</span>
                  }
                  @if (entry.draftId) {
                    <a
                      class="z-mono log-draft-link"
                      [routerLink]="['/review', entry.draftId]"
                      [attr.aria-label]="'Entwurf ' + entry.draftId + ' öffnen'"
                      >Entwurf: {{ entry.draftId }}</a
                    >
                  }
                  @if (entry.durationMs) {
                    <span class="z-mono z-subtle">{{ formatMs(entry.durationMs) }}</span>
                  }
                  <span class="z-mono z-subtle">{{ date(entry.updatedAt) }}</span>
                </div>
                @if (hasProgress(entry)) {
                  <div class="log-progress">
                    <div class="log-progress__meta">
                      <span class="z-subtle">Fortschritt</span>
                      <span class="z-mono">{{ clampedProgress(entry.progressPct) }}&nbsp;%</span>
                    </div>
                    <div
                      class="log-progress__track"
                      role="progressbar"
                      [attr.aria-label]="'Fortschritt für ' + kindLabel(entry.kind)"
                      aria-valuemin="0"
                      aria-valuemax="100"
                      [attr.aria-valuenow]="clampedProgress(entry.progressPct)"
                    >
                      <div
                        class="log-progress__bar"
                        [style.width.%]="clampedProgress(entry.progressPct)"
                      ></div>
                    </div>
                  </div>
                }
                @if (entry.error) {
                  <z-alert status="danger" icon="error" title="Fehler">
                    {{ entry.error }}
                  </z-alert>
                }
                @if ((entry.events ?? []).length > 0) {
                  <z-disclosure
                    title="Schritte &amp; Protokoll"
                    [summary]="(entry.events ?? []).length + ' Ereignisse'"
                    [open]="
                      entry.status === 'queued' ||
                      entry.status === 'generating' ||
                      entry.status === 'failed'
                    "
                  >
                    <ul class="log-list">
                      @for (ev of entry.events ?? []; track $index) {
                        <li class="log-entry" [class.log-entry--error]="ev.level === 'error'">
                          <div class="z-cluster">
                            <span class="z-mono z-subtle">{{ date(ev.timestamp) }}</span>
                            <z-badge status="neutral">{{ ev.stage }}</z-badge>
                            @if (ev.durationMs) {
                              <span class="z-mono z-subtle">{{ formatMs(ev.durationMs) }}</span>
                            }
                          </div>
                          <span>{{ ev.message }}</span>
                        </li>
                      }
                    </ul>
                  </z-disclosure>
                }
              </div>
            </z-panel>
          }
        </div>
      }
    </section>
  `,
})
export class MediaAiPage implements OnInit {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);
  private readonly route = inject(ActivatedRoute);
  private readonly router = inject(Router);
  private readonly destroyRef = inject(DestroyRef);

  protected readonly isAdmin = this.session.isAdmin;
  protected readonly canPreviewPiper = computed(() => this.session.hasRole('EDITOR'));
  protected readonly date = formatDateTime;
  protected readonly num = formatNumber;

  protected readonly googleRes = resource({
    loader: ({ abortSignal }) => this.api.googleOAuthStatus(abortSignal),
  });
  protected readonly caps = resource({
    loader: ({ abortSignal }) => this.api.mediaCapabilities(abortSignal),
  });
  protected readonly storageRes = resource({
    loader: ({ abortSignal }) => this.api.mediaStorageStatus(abortSignal),
  });
  protected readonly browserRes = resource({
    loader: ({ abortSignal }) => this.api.mediaBrowserStatus(abortSignal),
  });
  protected readonly browserStatus = computed<BrowserCaptureStatus | null>(
    () => resourceValue(this.browserRes) ?? null,
  );
  protected readonly browserTesting = signal(false);
  protected readonly browserSaving = signal(false);
  protected readonly browserTestResult = signal<BrowserCaptureTestResult | null>(null);
  protected readonly browserSynToken = signal('');
  protected readonly browserLoginPw = signal('');
  protected readonly piperRes = resource({
    loader: ({ abortSignal }) => this.api.mediaPiperStatus(abortSignal),
  });
  protected readonly mediaSettingsRes = resource({
    loader: ({ abortSignal }) => this.api.mediaSettings(abortSignal),
  });
  protected readonly reelAudioModeSelection = signal<ReelAudioMode | null>(null);
  protected readonly savingReelAudioMode = signal(false);
  protected readonly reelAudioModeError = signal('');
  protected readonly selectedReelAudioMode = computed<ReelAudioMode>(() => {
    const picked = this.reelAudioModeSelection();
    if (picked !== null) {
      return picked;
    }
    return resourceValue(this.mediaSettingsRes)?.config?.defaults?.reelAudioMode || 'voiceover';
  });
  protected readonly piperStatus = computed<PiperStatus | null>(
    () => resourceValue(this.piperRes) ?? null,
  );
  protected readonly piperVoiceSelection = signal('');
  protected readonly selectedPiperVoiceId = computed(() => {
    const picked = this.piperVoiceSelection();
    const ps = this.piperStatus();
    if (!ps) {
      return picked;
    }
    if (picked && ps.voices.some((v) => v.id === picked)) {
      return picked;
    }
    return ps.defaultVoiceId || ps.voices[0]?.id || '';
  });
  protected readonly selectedPiperVoice = computed<PiperVoiceInfo | null>(() => {
    const ps = this.piperStatus();
    const id = this.selectedPiperVoiceId();
    return ps?.voices.find((v) => v.id === id) ?? null;
  });
  protected readonly piperPreviewText = signal(
    'Hallo! Das ist eine Hörprobe der lokalen deutschen KI-Stimme für deine ZenitCast-Reels.',
  );
  protected readonly piperInstalling = signal(false);
  protected readonly piperInstallError = signal('');
  protected readonly piperPreviewing = signal(false);
  protected readonly piperPreviewError = signal('');
  protected readonly piperPreviewUrl = signal<string | null>(null);
  protected readonly piperPreviewVoiceLabel = signal('');
  protected readonly elevenLabsModel = signal('eleven_v3');
  protected readonly elevenLabsVoiceId = signal('');
  protected readonly elevenLabsVoices = signal<MediaVoice[]>([]);
  protected readonly elevenLabsLoadingVoices = signal(false);
  protected readonly elevenLabsSaving = signal(false);
  protected readonly elevenLabsError = signal('');
  protected readonly elevenLabsProvider = computed<MediaProviderInfo | null>(() => {
    const providers = resourceValue(this.caps)?.providers ?? [];
    return providers.find((p) => p.id === 'elevenlabs') ?? null;
  });
  protected readonly elevenLabsConfigured = computed(
    () => this.elevenLabsProvider()?.configured ?? false,
  );
  protected readonly elevenLabsModels = computed<string[]>(() => {
    const prov = this.elevenLabsProvider();
    const list = prov ? providerModels(prov.models, 'audio') : [];
    const fallback = [
      'eleven_v3',
      'eleven_multilingual_v2',
      'eleven_flash_v2_5',
      'eleven_turbo_v2_5',
      'eleven_v4',
      'eleven_v4_turbo',
    ];
    return list.length > 0 ? list : fallback;
  });
  protected readonly elevenLabsStatusBadge = computed<{
    status: 'success' | 'warning' | 'neutral';
    label: string;
  }>(() => {
    const p = this.elevenLabsProvider();
    if (!p?.configured) {
      return { status: 'neutral', label: 'API-Key fehlt' };
    }
    if (p.enabled) {
      return { status: 'success', label: 'Bereit & aktiv' };
    }
    return { status: 'warning', label: 'Deaktiviert' };
  });
  protected readonly selectedElevenLabsPreviewUrl = computed<string | null>(() => {
    const id = this.elevenLabsVoiceId();
    if (!id) {
      return null;
    }
    const v = this.elevenLabsVoices().find((item) => item.id === id);
    return safeHttpUrl(v?.previewUrl);
  });
  protected readonly selectedElevenLabsVoiceName = computed(() => {
    const id = this.elevenLabsVoiceId();
    return this.elevenLabsVoices().find((item) => item.id === id)?.name ?? id;
  });
  protected readonly serversRes = resource({
    loader: ({ abortSignal }) => this.api.mcpServers(abortSignal),
  });
  protected readonly logFilterOptions = LOG_FILTER_OPTIONS;
  protected readonly logStatusFilter = signal<LogStatusFilter>('all');
  protected readonly logsStreamMode = signal<LogsStreamMode>('polling');
  protected readonly logsCopied = signal(false);
  private readonly liveLogEntries = signal<Record<string, MediaActivityEntry>>({});

  protected readonly mediaLogsRes = resource({
    loader: ({ abortSignal }) => {
      const filter: MediaLogsFilter = { limit: 50 };
      return this.api.mediaLogs(filter, abortSignal);
    },
  });
  protected readonly mediaLogs = computed<MediaActivityEntry[]>(() => {
    const fetched = resourceValue(this.mediaLogsRes)?.items ?? [];
    const live = this.liveLogEntries();
    const byId = new Map<string, MediaActivityEntry>();
    for (const entry of fetched) {
      byId.set(entry.assetId, entry);
    }
    for (const [assetId, liveEntry] of Object.entries(live)) {
      const existing = byId.get(assetId);
      if (!existing || this.isNewerOrEqualLog(liveEntry, existing)) {
        byId.set(assetId, liveEntry);
      }
    }
    return [...byId.values()].sort((a, b) => this.compareLogDesc(a, b));
  });
  protected readonly visibleLogs = computed<MediaActivityEntry[]>(() => {
    const filter = this.logStatusFilter();
    return this.mediaLogs().filter((entry) => this.matchesLogFilter(entry, filter));
  });
  protected readonly activeLogFilterLabel = computed(
    () => LOG_FILTER_OPTIONS.find((opt) => opt.value === this.logStatusFilter())?.label ?? 'Alle',
  );
  protected readonly hasActiveLogs = computed(() =>
    this.mediaLogs().some((e) => e.status === 'queued' || e.status === 'generating'),
  );
  protected readonly logsCountLabel = computed(() => {
    if (this.mediaLogsRes.isLoading() && !this.mediaLogsRes.hasValue()) {
      return '';
    }
    const count = this.visibleLogs().length;
    return count === 1 ? '1 Log-Eintrag' : `${formatNumber(count)} Log-Einträge`;
  });
  protected readonly togglingProviderId = signal<string | null>(null);
  private readonly testingProviderIds = signal<ReadonlySet<string>>(new Set());
  private readonly providerTestResults = signal<Record<string, MediaProviderTestResult>>({});
  private logsPollTimer: ReturnType<typeof setTimeout> | null = null;
  private logsCopiedTimer: ReturnType<typeof setTimeout> | null = null;
  private logsEventSource: EventSource | null = null;
  private logsDestroyed = false;

  constructor() {
    this.destroyRef.onDestroy(() => {
      this.logsDestroyed = true;
      this.closeLogsStream();
      this.clearLogsPollTimer();
      this.clearLogsCopiedTimer();
      this.revokePiperPreviewUrl();
    });
    effect(() => {
      if (this.logsStreamMode() === 'polling' && this.hasActiveLogs()) {
        this.scheduleLogsPoll();
      } else {
        this.clearLogsPollTimer();
      }
    });
  }

  protected readonly googleStatus = computed<GoogleOAuthStatus | null>(
    () => resourceValue(this.googleRes) ?? null,
  );

  // Live probe overrides keyed by server ID (cleared on manual refresh or secret change)
  private readonly serverOverrides = signal<Record<string, MCPServerStatus>>({});
  private readonly toolFilters = signal<Record<string, string>>({});
  protected readonly storageProbe = signal<StorageProbeResult | null>(null);

  protected readonly storage = computed<StorageStatus | null>(
    () => resourceValue(this.storageRes) ?? null,
  );

  protected readonly providers = computed<MediaProviderInfo[]>(
    () => resourceValue(this.caps)?.providers ?? [],
  );
  protected readonly ffmpegAvailable = computed(
    () => resourceValue(this.caps)?.ffmpegAvailable ?? false,
  );
  protected readonly servers = computed<MCPServerStatus[]>(() =>
    (resourceValue(this.serversRes)?.servers ?? []).map((s) => this.serverOverrides()[s.id] ?? s),
  );
  protected readonly enabledServers = computed<MCPServerStatus[]>(() =>
    this.servers().filter((s) => s.enabled),
  );

  // KPI summary metrics
  protected readonly activeProvidersCount = computed(
    () => this.providers().filter((p) => p.enabled && p.configured).length,
  );
  protected readonly activeProvidersSub = computed(() => {
    if (!this.caps.hasValue()) {
      return 'Status wird geladen';
    }
    return this.providers().length === 0 ? 'Keine konfiguriert' : 'aktiv & konfiguriert';
  });
  protected readonly enabledServersCount = computed(() => this.enabledServers().length);
  protected readonly healthyServersCount = computed(
    () => this.enabledServers().filter((s) => Boolean(s.probedAt) && s.healthy).length,
  );
  protected readonly healthyServersSub = computed(() => {
    if (!this.serversRes.hasValue()) {
      return 'Status wird geladen';
    }
    if (this.servers().length === 0) {
      return 'Keine konfiguriert';
    }
    return `${formatNumber(this.healthyServersCount())} erreichbar`;
  });
  protected readonly allowedToolsCount = computed(() =>
    this.servers().reduce((sum, s) => sum + (s.allowedTools?.length ?? 0), 0),
  );
  protected readonly discoveredToolsCount = computed(() =>
    this.servers().reduce((sum, s) => sum + (s.tools?.length ?? 0), 0),
  );
  protected readonly discoveredToolsUnit = computed(() => {
    if (!this.serversRes.hasValue()) {
      return '';
    }
    const discovered = this.discoveredToolsCount();
    return discovered > 0 ? `/ ${formatNumber(discovered)}` : '';
  });
  protected readonly allowedToolsSub = computed(() => {
    if (!this.serversRes.hasValue()) {
      return 'Status wird geladen';
    }
    const discovered = this.discoveredToolsCount();
    return discovered === 0 ? 'Keine Tools entdeckt' : `${formatNumber(discovered)} entdeckt`;
  });

  // Write-only form drafts (cleared immediately after save)
  protected readonly googleClientDraft = signal<GoogleClientFormState>({
    ...EMPTY_GOOGLE_CLIENT,
  });
  private readonly keyDrafts = signal<Record<string, string>>({});
  private readonly secretDrafts = signal<Record<string, SecretFormState>>({});
  protected readonly storageCredsDraft = signal<StorageCredentialsFormState>({
    ...EMPTY_STORAGE_CREDENTIALS,
  });

  // Busy guards
  protected readonly savingGoogleClient = signal(false);
  protected readonly googleClientError = signal('');
  protected readonly startingGoogleOAuth = signal(false);
  protected readonly disconnectingGoogle = signal(false);
  protected readonly savingKeyId = signal<string | null>(null);
  private readonly keyErrors = signal<Record<string, string>>({});
  protected readonly deletingKeyId = signal<string | null>(null);
  protected readonly probingStorage = signal(false);
  protected readonly savingStorageCreds = signal(false);
  protected readonly storageCredsError = signal('');
  protected readonly deletingStorageCreds = signal(false);
  private readonly probingIds = signal<ReadonlySet<string>>(new Set());
  protected readonly bulkProbing = signal(false);
  protected readonly anyProbing = computed(() => this.bulkProbing() || this.probingIds().size > 0);
  protected readonly savingSecretId = signal<string | null>(null);
  private readonly secretErrors = signal<Record<string, string>>({});
  private readonly secretFieldErrors = signal<
    Record<string, Partial<Record<'headersJson' | 'envJson', string>>>
  >({});
  protected readonly deletingSecretId = signal<string | null>(null);

  ngOnInit(): void {
    const googleParam = this.route.snapshot.queryParamMap.get('google');
    if (googleParam === 'connected') {
      this.toast.success('Google-Konto erfolgreich verbunden (Nano Banana & Veo aktiv).');
      this.googleRes.reload();
      this.caps.reload();
    } else if (googleParam === 'error') {
      const reason = this.route.snapshot.queryParamMap.get('reason');
      this.toast.error(
        reason
          ? `Google-Anmeldung fehlgeschlagen: ${reason}`
          : 'Google-Anmeldung fehlgeschlagen. Bitte prüfe die OAuth-Client-Konfiguration.',
      );
    }
    if (googleParam !== null) {
      void this.router.navigate([], { relativeTo: this.route, queryParams: {}, replaceUrl: true });
    }
    this.connectLogsStream();
  }

  private connectLogsStream(): void {
    this.closeLogsStream();
    if (this.logsDestroyed) {
      return;
    }
    const EventSourceCtor = globalThis.EventSource;
    if (typeof EventSourceCtor !== 'function') {
      this.logsStreamMode.set('polling');
      return;
    }
    try {
      const es = new EventSourceCtor(this.api.mediaLogsStreamUrl(), { withCredentials: true });
      this.logsEventSource = es;
      es.onopen = () => {
        if (!this.logsDestroyed && this.logsEventSource === es) {
          this.logsStreamMode.set('sse');
          this.clearLogsPollTimer();
        }
      };
      es.addEventListener('media_log', (event) => {
        if (this.logsDestroyed || this.logsEventSource !== es) {
          return;
        }
        this.logsStreamMode.set('sse');
        this.clearLogsPollTimer();
        const data = (event as MessageEvent<string>).data;
        if (typeof data !== 'string') {
          return;
        }
        this.handleMediaLogEvent(data);
      });
      es.onerror = () => {
        if (this.logsDestroyed || this.logsEventSource !== es) {
          return;
        }
        this.closeLogsStream();
        this.logsStreamMode.set('polling');
        if (this.hasActiveLogs()) {
          this.scheduleLogsPoll();
        }
      };
    } catch {
      this.closeLogsStream();
      this.logsStreamMode.set('polling');
    }
  }

  private handleMediaLogEvent(raw: string): void {
    let parsed: unknown;
    try {
      parsed = JSON.parse(raw);
    } catch {
      return;
    }
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return;
    }
    const entry = parsed as Partial<MediaActivityEntry>;
    if (typeof entry.assetId !== 'string' || !entry.assetId) {
      return;
    }
    this.liveLogEntries.update((cur) => {
      const incoming = entry as MediaActivityEntry;
      const existing = cur[incoming.assetId];
      if (existing && !this.isNewerOrEqualLog(incoming, existing)) {
        return cur;
      }
      const next: Record<string, MediaActivityEntry> = {
        ...cur,
        [incoming.assetId]: incoming,
      };
      const keys = Object.keys(next);
      if (keys.length > MAX_LIVE_LOGS) {
        const sorted = keys.sort((a, b) => this.compareLogDesc(next[b], next[a]));
        for (const staleKey of sorted.slice(0, keys.length - MAX_LIVE_LOGS)) {
          delete next[staleKey];
        }
      }
      return next;
    });
  }

  private closeLogsStream(): void {
    if (this.logsEventSource) {
      this.logsEventSource.close();
      this.logsEventSource = null;
    }
  }

  private scheduleLogsPoll(): void {
    if (this.logsPollTimer !== null || this.logsDestroyed) {
      return;
    }
    this.logsPollTimer = setTimeout(() => {
      this.logsPollTimer = null;
      if (this.logsDestroyed || this.logsStreamMode() !== 'polling' || !this.hasActiveLogs()) {
        return;
      }
      if (!this.mediaLogsRes.isLoading()) {
        this.mediaLogsRes.reload();
      }
      this.scheduleLogsPoll();
    }, 3000);
  }

  private clearLogsPollTimer(): void {
    if (this.logsPollTimer !== null) {
      clearTimeout(this.logsPollTimer);
      this.logsPollTimer = null;
    }
  }

  private clearLogsCopiedTimer(): void {
    if (this.logsCopiedTimer !== null) {
      clearTimeout(this.logsCopiedTimer);
      this.logsCopiedTimer = null;
    }
  }

  private compareLogDesc(a: MediaActivityEntry, b: MediaActivityEntry): number {
    const tA = Date.parse(a.updatedAt ?? a.createdAt ?? '');
    const tB = Date.parse(b.updatedAt ?? b.createdAt ?? '');
    const validA = Number.isFinite(tA) ? tA : 0;
    const validB = Number.isFinite(tB) ? tB : 0;
    if (validB !== validA) {
      return validB - validA;
    }
    return a.assetId.localeCompare(b.assetId);
  }

  private isNewerOrEqualLog(candidate: MediaActivityEntry, existing: MediaActivityEntry): boolean {
    const tA = Date.parse(candidate.updatedAt ?? candidate.createdAt ?? '');
    const tB = Date.parse(existing.updatedAt ?? existing.createdAt ?? '');
    if (!Number.isFinite(tA) || !Number.isFinite(tB)) {
      return true;
    }
    return tA >= tB;
  }

  private matchesLogFilter(entry: MediaActivityEntry, filter: LogStatusFilter): boolean {
    switch (filter) {
      case 'all':
        return true;
      case 'active':
        return entry.status === 'queued' || entry.status === 'generating';
      case 'ready':
        return entry.status === 'ready';
      case 'failed':
        return entry.status === 'failed';
    }
  }

  protected setLogStatusFilter(filter: LogStatusFilter): void {
    this.logStatusFilter.set(filter);
  }

  protected refreshLogs(): void {
    this.mediaLogsRes.reload();
  }

  protected hasProgress(entry: MediaActivityEntry): boolean {
    return (
      (entry.status === 'queued' || entry.status === 'generating') &&
      typeof entry.progressPct === 'number' &&
      Number.isFinite(entry.progressPct)
    );
  }

  protected clampedProgress(pct: number | undefined): number {
    if (typeof pct !== 'number' || !Number.isFinite(pct)) {
      return 0;
    }
    return Math.min(100, Math.max(0, Math.round(pct)));
  }

  protected formatLogsText(entries: MediaActivityEntry[]): string {
    return entries
      .map((entry) => {
        const headerParts = [
          `[${this.date(entry.updatedAt)}]`,
          this.kindLabel(entry.kind),
          entry.provider || entry.source,
          `Status: ${this.activityStatusLabel(entry.status)}`,
        ];
        if (entry.stage) {
          headerParts.push(`Phase: ${entry.stage}`);
        }
        if (this.hasProgress(entry)) {
          headerParts.push(`Fortschritt: ${this.clampedProgress(entry.progressPct)}%`);
        }
        if (entry.model) {
          headerParts.push(`Modell: ${entry.model}`);
        }
        if (entry.draftId) {
          headerParts.push(`Entwurf: ${entry.draftId}`);
        }
        if (entry.durationMs) {
          headerParts.push(`Dauer: ${this.formatMs(entry.durationMs)}`);
        }
        const lines = [headerParts.join(' · ')];
        if (entry.error) {
          lines.push(`  Fehler: ${entry.error}`);
        }
        for (const ev of entry.events ?? []) {
          const evMeta = [`[${this.date(ev.timestamp)}]`, ev.stage];
          if (ev.level) {
            evMeta.push(ev.level.toUpperCase());
          }
          if (ev.durationMs) {
            evMeta.push(this.formatMs(ev.durationMs));
          }
          lines.push(`  - ${evMeta.join(' ')}: ${ev.message}`);
        }
        return lines.join('\n');
      })
      .join('\n\n');
  }

  protected async copyVisibleLogs(): Promise<void> {
    const entries = this.visibleLogs();
    if (entries.length === 0) {
      return;
    }
    const text = this.formatLogsText(entries);
    try {
      const clipboard = globalThis.navigator?.clipboard;
      if (!clipboard?.writeText) {
        throw new Error('Clipboard unavailable');
      }
      await clipboard.writeText(text);
      this.logsCopied.set(true);
      this.clearLogsCopiedTimer();
      this.logsCopiedTimer = setTimeout(() => {
        this.logsCopiedTimer = null;
        if (!this.logsDestroyed) {
          this.logsCopied.set(false);
        }
      }, 2000);
      this.toast.success('Logs kopiert');
    } catch {
      this.toast.error('Logs konnten nicht kopiert werden.');
    }
  }

  protected isTestingProvider(id: string): boolean {
    return this.testingProviderIds().has(id);
  }

  protected providerTestResult(id: string): MediaProviderTestResult | null {
    return this.providerTestResults()[id] ?? null;
  }

  protected visibleTestModels(models: string[]): string[] {
    return models.slice(0, MAX_TEST_MODEL_CHIPS);
  }

  protected remainingTestModelsCount(models: string[]): number {
    return Math.max(0, models.length - MAX_TEST_MODEL_CHIPS);
  }

  private setTestingProvider(id: string, busy: boolean): void {
    this.testingProviderIds.update((cur) => {
      const next = new Set(cur);
      if (busy) {
        next.add(id);
      } else {
        next.delete(id);
      }
      return next;
    });
  }

  private clearProviderTestResult(id: string): void {
    this.providerTestResults.update((cur) => {
      if (!(id in cur)) {
        return cur;
      }
      const next = { ...cur };
      delete next[id];
      return next;
    });
  }

  protected async testProvider(provider: MediaProviderInfo): Promise<void> {
    if (this.isTestingProvider(provider.id)) {
      return;
    }
    this.setTestingProvider(provider.id, true);
    try {
      const result = await this.api.testMediaProvider(provider.id);
      this.providerTestResults.update((cur) => ({ ...cur, [provider.id]: result }));
      const latency = `${formatNumber(result.latencyMs)} ms`;
      this.toast.show(
        result.ok
          ? `${provider.displayName}: Verbindung OK (${latency})`
          : `${provider.displayName}: Verbindungstest fehlgeschlagen (${latency})`,
        { status: result.ok ? 'success' : 'warning' },
      );
    } catch (e) {
      this.toast.error(`Verbindungstest fehlgeschlagen: ${actionErrorMessage(e)}`);
    } finally {
      this.setTestingProvider(provider.id, false);
    }
  }

  protected googleAuthBadge(g: GoogleOAuthStatus): 'success' | 'info' | 'neutral' {
    if (g.connected && g.authMode === 'oauth') {
      return 'success';
    }
    if (g.connected && g.authMode === 'api-key') {
      return 'info';
    }
    return 'neutral';
  }

  protected googleAuthLabel(g: GoogleOAuthStatus): string {
    if (!g.connected) {
      return GOOGLE_AUTH_LABEL.none;
    }
    return GOOGLE_AUTH_LABEL[g.authMode] ?? GOOGLE_AUTH_LABEL.none;
  }

  protected googleAccountLabel(g: GoogleOAuthStatus): string {
    if (g.displayName && g.email) {
      return `${g.displayName} (${g.email})`;
    }
    return g.email || g.displayName || '–';
  }

  protected updateGoogleClientDraft(field: keyof GoogleClientFormState, value: string): void {
    this.googleClientDraft.update((cur) => ({ ...cur, [field]: value }));
    if (this.googleClientError()) {
      this.googleClientError.set('');
    }
  }

  protected async toggleProviderEnabled(p: MediaProviderInfo, enabled: boolean): Promise<void> {
    if (this.togglingProviderId()) {
      return;
    }
    this.togglingProviderId.set(p.id);
    try {
      const settings = await this.api.mediaSettings();
      const next = structuredClone(settings.config);
      next.providers = next.providers ?? {};
      const existing = next.providers[p.id] ?? { enabled: false };
      next.providers[p.id] = { ...existing, enabled };
      await this.api.saveMediaSettings({ version: settings.version, config: next });
      this.clearProviderTestResult(p.id);
      this.toast.success(enabled ? `${p.displayName} aktiviert` : `${p.displayName} deaktiviert`);
      this.caps.reload();
    } catch (e) {
      this.toast.error(`Status nicht geändert: ${actionErrorMessage(e)}`);
    } finally {
      this.togglingProviderId.set(null);
    }
  }

  protected activityStatusLabel(status: MediaStatus): string {
    switch (status) {
      case 'queued':
        return 'Wartet';
      case 'generating':
        return 'Wird erstellt';
      case 'ready':
        return 'Bereit';
      case 'failed':
        return 'Fehler';
    }
  }

  protected activityStatusBadge(
    status: MediaStatus,
  ): 'success' | 'warning' | 'danger' | 'info' | 'neutral' {
    switch (status) {
      case 'ready':
        return 'success';
      case 'generating':
        return 'info';
      case 'failed':
        return 'danger';
      default:
        return 'neutral';
    }
  }

  protected formatMs(ms: number): string {
    return `${(ms / 1000).toFixed(1)} s`;
  }

  protected async copyGoogleRedirectUri(uri: string): Promise<void> {
    if (!uri) {
      return;
    }
    try {
      if (!globalThis.navigator?.clipboard?.writeText) {
        throw new Error('clipboard unavailable');
      }
      await globalThis.navigator.clipboard.writeText(uri);
      this.toast.success('Redirect-URI kopiert');
    } catch {
      this.toast.error('Redirect-URI konnte nicht kopiert werden.');
    }
  }

  protected async saveGoogleOAuthClient(): Promise<void> {
    const d = this.googleClientDraft();
    const clientId = d.clientId.trim();
    if (!clientId) {
      this.googleClientError.set('Gib eine Google Client ID ein.');
      return;
    }
    if (this.savingGoogleClient()) {
      return;
    }
    const body: GoogleOAuthClientRequest = {
      clientId,
      clientSecret: d.clientSecret.trim() || undefined,
      gcpProjectId: d.gcpProjectId.trim() || undefined,
      gcpLocation: d.gcpLocation.trim() || undefined,
    };
    this.savingGoogleClient.set(true);
    this.googleClientError.set('');
    try {
      await this.api.setGoogleOAuthClient(body);
      this.googleClientDraft.update((cur) => ({ ...cur, clientSecret: '' }));
      this.toast.success('Google OAuth-Client gespeichert');
      this.googleRes.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.googleClientError.set(msg);
      this.toast.error(`OAuth-Client nicht gespeichert: ${msg}`);
    } finally {
      this.savingGoogleClient.set(false);
    }
  }

  protected async connectGoogleAccount(): Promise<void> {
    if (this.startingGoogleOAuth()) {
      return;
    }
    this.startingGoogleOAuth.set(true);
    try {
      const { authorizeUrl } = await this.api.startGoogleOAuth();
      const safeUrl = safeHttpUrl(authorizeUrl);
      if (!safeUrl) {
        throw new Error('Ungültige Anmeldeadresse vom Server.');
      }
      this.navigateToGoogleAuth(safeUrl);
    } catch (e) {
      this.toast.error(`Google-Anmeldung nicht gestartet: ${actionErrorMessage(e)}`);
    } finally {
      this.startingGoogleOAuth.set(false);
    }
  }

  /** Wrapped for unit tests so navigation does not trigger jsdom errors. */
  protected navigateToGoogleAuth(url: string): void {
    const safeUrl = safeHttpUrl(url);
    if (!safeUrl) {
      throw new Error('Ungültige Anmeldeadresse vom Server.');
    }
    globalThis.location.assign(safeUrl);
  }

  protected confirmDisconnectGoogle(): void {
    if (this.disconnectingGoogle()) {
      return;
    }
    this.dialog
      .confirm({
        title: 'Google-Konto trennen?',
        body: 'Die gespeicherte OAuth-Verbindung für Nano Banana & Veo wird entfernt.',
        confirmLabel: 'Verbindung trennen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.disconnectingGoogle()) {
          return;
        }
        this.disconnectingGoogle.set(true);
        try {
          await this.api.disconnectGoogleOAuth();
          this.toast.success('Google-Konto getrennt');
          this.googleRes.reload();
          this.caps.reload();
        } catch (e) {
          this.toast.error(`Verbindung nicht getrennt: ${actionErrorMessage(e)}`);
        } finally {
          this.disconnectingGoogle.set(false);
        }
      });
  }

  protected isProbing(id: string): boolean {
    return this.probingIds().has(id);
  }

  private setProbing(ids: string[], busy: boolean): void {
    this.probingIds.update((cur) => {
      const next = new Set(cur);
      for (const id of ids) {
        if (busy) {
          next.add(id);
        } else {
          next.delete(id);
        }
      }
      return next;
    });
  }

  protected refreshServers(): void {
    this.serverOverrides.set({});
    this.serversRes.reload();
  }

  private clearServerOverride(id: string): void {
    this.serverOverrides.update((cur) => {
      if (!(id in cur)) {
        return cur;
      }
      const next = { ...cur };
      delete next[id];
      return next;
    });
  }

  protected toolFilter(serverId: string): string {
    return this.toolFilters()[serverId] ?? '';
  }

  protected setToolFilter(serverId: string, value: string): void {
    this.toolFilters.update((cur) => ({ ...cur, [serverId]: value }));
  }

  protected filteredTools(server: MCPServerStatus): MCPToolInfo[] {
    const tools = server.tools ?? [];
    const query = this.toolFilter(server.id).trim().toLowerCase();
    if (!query) {
      return tools;
    }
    return tools.filter((tool) => {
      const kind = this.kindLabel(tool.kind).toLowerCase();
      return (
        tool.name.toLowerCase().includes(query) ||
        (tool.description ?? '').toLowerCase().includes(query) ||
        tool.kind.toLowerCase().includes(query) ||
        kind.includes(query)
      );
    });
  }

  protected filteredToolsCountLabel(server: MCPServerStatus): string {
    const total = server.tools?.length ?? 0;
    const shown = this.filteredTools(server).length;
    if (this.toolFilter(server.id).trim().length > 0) {
      return `${formatNumber(shown)} von ${formatNumber(total)} Tools`;
    }
    return total === 1 ? '1 Tool entdeckt' : `${formatNumber(total)} Tools entdeckt`;
  }

  protected hasSchema(schema: unknown): boolean {
    return schema !== undefined && schema !== null;
  }

  protected formatSchema(schema: unknown): string {
    if (schema === undefined || schema === null) {
      return '';
    }
    if (typeof schema === 'string') {
      try {
        return JSON.stringify(JSON.parse(schema), null, 2);
      } catch {
        return schema;
      }
    }
    try {
      return JSON.stringify(schema, null, 2);
    } catch {
      return String(schema);
    }
  }

  protected schemaSummary(schema: unknown): string {
    if (schema && typeof schema === 'object' && !Array.isArray(schema)) {
      const props = (schema as { properties?: unknown }).properties;
      if (props && typeof props === 'object' && !Array.isArray(props)) {
        const count = Object.keys(props).length;
        return count === 1 ? '1 Parameter' : `${formatNumber(count)} Parameter`;
      }
    }
    return '';
  }

  protected kindLabel(kind: MediaKind): string {
    return KIND_LABEL[kind] ?? kind;
  }

  protected isCliProvider(p: MediaProviderInfo): boolean {
    return p.authType === 'cli' || p.id === 'antigravity';
  }

  protected isLocalProvider(p: MediaProviderInfo): boolean {
    return p.authType === 'none';
  }

  protected piperStatusBadge(ps: PiperStatus): 'success' | 'warning' | 'info' {
    if (ps.installing || this.piperInstalling()) {
      return 'info';
    }
    return ps.installed ? 'success' : 'warning';
  }

  protected piperStatusLabel(ps: PiperStatus): string {
    if (ps.installing || this.piperInstalling()) {
      return 'Installation läuft …';
    }
    return ps.installed ? 'Installiert' : 'Nicht installiert';
  }

  protected formatVoiceSize(bytes: number): string {
    if (!Number.isFinite(bytes) || bytes <= 0) {
      return '–';
    }
    const mb = bytes / (1024 * 1024);
    if (mb < 1) {
      return `${formatNumber(Math.max(1, Math.round(bytes / 1024)))}\u00a0KB`;
    }
    return `${new Intl.NumberFormat('de-DE', { maximumFractionDigits: 1 }).format(mb)}\u00a0MB`;
  }

  protected piperVoiceOptionLabel(v: PiperVoiceInfo): string {
    const meta = [v.gender, v.quality].filter(Boolean).join(', ');
    const size = v.sizeBytes > 0 ? ` · ${this.formatVoiceSize(v.sizeBytes)}` : '';
    const tag = v.installed ? ' [Installiert]' : '';
    return meta ? `${v.name} (${meta}${size})${tag}` : `${v.name}${size}${tag}`;
  }

  protected canPlaySelectedPiperVoice(ps: PiperStatus): boolean {
    if (!ps.installed) {
      return false;
    }
    const voice = this.selectedPiperVoice();
    return voice ? voice.installed : true;
  }

  private revokePiperPreviewUrl(): void {
    const prev = this.piperPreviewUrl();
    if (prev) {
      URL.revokeObjectURL(prev);
      this.piperPreviewUrl.set(null);
    }
  }

  protected async installPiperVoice(): Promise<void> {
    if (!this.isAdmin() || this.piperInstalling()) {
      return;
    }
    const voiceId = this.selectedPiperVoiceId();
    this.piperInstalling.set(true);
    this.piperInstallError.set('');
    try {
      const updated = await this.api.installMediaPiper(voiceId ? { voiceId } : {});
      this.piperRes.set(updated);
      this.toast.success(
        updated.installed
          ? 'Piper-Stimme erfolgreich installiert.'
          : 'Piper-Installation gestartet.',
      );
      this.piperRes.reload();
      this.caps.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.piperInstallError.set(msg);
      this.toast.error(`Installation fehlgeschlagen: ${msg}`);
    } finally {
      this.piperInstalling.set(false);
    }
  }

  protected async previewPiperVoice(): Promise<void> {
    if (!this.canPreviewPiper() || this.piperPreviewing()) {
      return;
    }
    const voiceId = this.selectedPiperVoiceId();
    const text = this.piperPreviewText().trim();
    this.piperPreviewing.set(true);
    this.piperPreviewError.set('');
    try {
      const blob = await this.api.previewMediaPiper({
        voiceId: voiceId || undefined,
        text: text || undefined,
      });
      if (this.logsDestroyed) {
        return;
      }
      const nextUrl = URL.createObjectURL(blob);
      this.revokePiperPreviewUrl();
      this.piperPreviewUrl.set(nextUrl);
      this.piperPreviewVoiceLabel.set(this.selectedPiperVoice()?.name ?? voiceId);
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.piperPreviewError.set(msg);
      this.toast.error(`Hörprobe fehlgeschlagen: ${msg}`);
    } finally {
      this.piperPreviewing.set(false);
    }
  }

  protected modelsText(p: MediaProviderInfo): string {
    const models = providerModels(p.models);
    return models.length ? models.join(', ') : '–';
  }

  protected capabilitiesText(p: MediaProviderInfo): string {
    const flags: string[] = [];
    if (p.supportsImageToVideo) {
      flags.push('Image-to-Video');
    }
    if (p.supportsVoices) {
      flags.push('Stimmenauswahl');
    }
    return flags.length ? flags.join(', ') : 'Standard';
  }

  protected serverHealthLabel(s: MCPServerStatus): string {
    if (!s.probedAt) {
      return 'Nicht geprüft';
    }
    return s.healthy ? 'Erreichbar' : 'Nicht erreichbar';
  }

  protected serverHealthBadge(s: MCPServerStatus): 'success' | 'danger' | 'neutral' {
    if (!s.probedAt) {
      return 'neutral';
    }
    return s.healthy ? 'success' : 'danger';
  }

  protected storageBackendLabel(backend: StorageBackend): string {
    return STORAGE_BACKEND_LABEL[backend] ?? backend;
  }

  protected storageConfiguredBadge(s: StorageStatus): 'success' | 'warning' | 'neutral' {
    if (s.configured) {
      return 'success';
    }
    return s.backend === 'local' ? 'neutral' : 'warning';
  }

  protected storageHealthBadge(s: StorageStatus): 'success' | 'danger' | 'neutral' {
    const probe = this.storageProbe();
    if (probe) {
      return probe.ok ? 'success' : 'danger';
    }
    if (s.healthy === undefined) {
      return 'neutral';
    }
    return s.healthy ? 'success' : 'danger';
  }

  protected storageHealthLabel(s: StorageStatus): string {
    const probe = this.storageProbe();
    if (probe) {
      return probe.ok ? `Erreichbar (${formatNumber(probe.latencyMs)} ms)` : 'Nicht erreichbar';
    }
    if (s.healthy === undefined) {
      return 'Nicht geprüft';
    }
    return s.healthy ? 'Erreichbar' : 'Nicht erreichbar';
  }

  protected storageRetentionLabel(days: number): string {
    if (days <= 0) {
      return 'Keine automatische Löschung';
    }
    return `${formatNumber(days)} ${days === 1 ? 'Tag' : 'Tage'} Aufbewahrung`;
  }

  protected refreshStorage(): void {
    this.storageProbe.set(null);
    this.storageRes.reload();
  }

  protected updateStorageCredsDraft(field: keyof StorageCredentialsFormState, value: string): void {
    this.storageCredsDraft.update((cur) => ({ ...cur, [field]: value }));
    if (this.storageCredsError()) {
      this.storageCredsError.set('');
    }
  }

  protected canSaveStorageCreds(): boolean {
    const d = this.storageCredsDraft();
    return !!(d.accessKeyId.trim() && d.secretAccessKey.trim());
  }

  protected storageCredsPartialHint(): string {
    const d = this.storageCredsDraft();
    const hasKey = d.accessKeyId.trim().length > 0;
    const hasSecret = d.secretAccessKey.trim().length > 0;
    if (hasKey && !hasSecret) {
      return 'Bitte gib auch den Secret Access Key ein.';
    }
    if (!hasKey && hasSecret) {
      return 'Bitte gib auch die Access Key ID ein.';
    }
    return '';
  }

  protected async probeStorage(): Promise<void> {
    if (this.probingStorage()) {
      return;
    }
    this.probingStorage.set(true);
    try {
      const result = await this.api.testMediaStorage();
      this.storageProbe.set(result);
      const latency = `${formatNumber(result.latencyMs)} ms`;
      this.toast.show(
        result.ok
          ? `Speicher erreichbar (${latency}): ${result.message || 'OK'}`
          : `Speicher nicht erreichbar (${latency}): ${result.message || 'Fehler'}`,
        { status: result.ok ? 'success' : 'warning' },
      );
      this.storageRes.reload();
    } catch (e) {
      this.toast.error(`Speichertest fehlgeschlagen: ${actionErrorMessage(e)}`);
    } finally {
      this.probingStorage.set(false);
    }
  }

  protected async runBrowserTest(authMode: string, url: string): Promise<void> {
    if (this.browserTesting()) return;
    this.browserTesting.set(true);
    this.browserTestResult.set(null);
    try {
      const res = await this.api.testMediaBrowser({ authMode, url });
      this.browserTestResult.set(res);
    } catch (err) {
      this.browserTestResult.set({
        ok: false,
        url,
        authenticated: authMode === 'authenticated',
        durationMs: 0,
        error: actionErrorMessage(err),
      });
    } finally {
      this.browserTesting.set(false);
    }
  }

  protected async saveBrowserCredentials(): Promise<void> {
    if (this.browserSaving()) return;
    const body: { syntheticToken?: string; loginPassword?: string } = {};
    const tok = this.browserSynToken().trim();
    const pw = this.browserLoginPw().trim();
    if (tok) body.syntheticToken = tok;
    if (pw) body.loginPassword = pw;
    if (!tok && !pw) return;
    this.browserSaving.set(true);
    try {
      await this.api.setMediaBrowserCredentials(body);
      this.browserSynToken.set('');
      this.browserLoginPw.set('');
      this.browserRes.reload();
      this.toast.success('Browser-Zugangsdaten gespeichert.');
    } catch (err) {
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.browserSaving.set(false);
    }
  }

  protected async saveStorageCredentials(): Promise<void> {
    if (this.savingStorageCreds()) {
      return;
    }
    if (!this.canSaveStorageCreds()) {
      this.storageCredsError.set(
        this.storageCredsPartialHint() || 'Bitte gib Access Key ID und Secret Access Key ein.',
      );
      return;
    }
    const d = this.storageCredsDraft();
    const body: StorageCredentialsRequest = {
      accessKeyId: d.accessKeyId.trim(),
      secretAccessKey: d.secretAccessKey.trim(),
      sessionToken: d.sessionToken.trim() || undefined,
    };
    this.savingStorageCreds.set(true);
    this.storageCredsError.set('');
    try {
      await this.api.setMediaStorageCredentials(body);
      this.storageCredsDraft.set({ ...EMPTY_STORAGE_CREDENTIALS });
      this.storageProbe.set(null);
      this.toast.success('S3-Zugangsdaten gespeichert');
      this.storageRes.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.storageCredsError.set(msg);
      this.toast.error(`S3-Zugangsdaten nicht gespeichert: ${msg}`);
    } finally {
      this.savingStorageCreds.set(false);
    }
  }

  protected confirmDeleteStorageCredentials(): void {
    if (this.deletingStorageCreds()) {
      return;
    }
    this.dialog
      .confirm({
        title: 'S3-Zugangsdaten löschen?',
        body: 'Die gespeicherten S3-Zugangsdaten werden entfernt. S3-Uploads und -Abrufe funktionieren erst nach erneuter Eingabe oder über Umgebungsvariablen.',
        confirmLabel: 'Zugangsdaten löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.deletingStorageCreds()) {
          return;
        }
        this.deletingStorageCreds.set(true);
        try {
          await this.api.deleteMediaStorageCredentials();
          this.storageProbe.set(null);
          this.toast.success('S3-Zugangsdaten gelöscht');
          this.storageRes.reload();
        } catch (e) {
          this.toast.error(`S3-Zugangsdaten nicht gelöscht: ${actionErrorMessage(e)}`);
        } finally {
          this.deletingStorageCreds.set(false);
        }
      });
  }

  protected keyDraft(id: string): string {
    return this.keyDrafts()[id] ?? '';
  }

  protected keyError(id: string): string {
    return this.keyErrors()[id] ?? '';
  }

  protected setKeyDraft(id: string, value: string): void {
    this.keyDrafts.update((cur) => ({ ...cur, [id]: value }));
    if (this.keyErrors()[id]) {
      this.keyErrors.update((cur) => ({ ...cur, [id]: '' }));
    }
  }

  protected async saveProviderKey(provider: MediaProviderInfo): Promise<void> {
    const apiKey = this.keyDraft(provider.id).trim();
    if (!apiKey || this.savingKeyId()) {
      return;
    }
    this.savingKeyId.set(provider.id);
    this.keyErrors.update((cur) => ({ ...cur, [provider.id]: '' }));
    try {
      await this.api.setMediaProviderKey(provider.id, apiKey);
      this.setKeyDraft(provider.id, '');
      this.clearProviderTestResult(provider.id);
      this.toast.success(`API-Schlüssel für ${provider.displayName} gespeichert`);
      this.caps.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.keyErrors.update((cur) => ({ ...cur, [provider.id]: msg }));
      this.toast.error(`Schlüssel nicht gespeichert: ${msg}`);
    } finally {
      this.savingKeyId.set(null);
    }
  }

  protected confirmDeleteProviderKey(provider: MediaProviderInfo): void {
    if (this.deletingKeyId()) {
      return;
    }
    this.dialog
      .confirm({
        title: `API-Schlüssel für ${provider.displayName} löschen?`,
        body: 'Der gespeicherte Schlüssel wird entfernt. Neue Generierungen mit diesem Provider sind danach erst nach erneuter Eingabe möglich.',
        confirmLabel: 'Schlüssel löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.deletingKeyId()) {
          return;
        }
        this.deletingKeyId.set(provider.id);
        try {
          await this.api.deleteMediaProviderKey(provider.id);
          this.clearProviderTestResult(provider.id);
          this.toast.success(`API-Schlüssel für ${provider.displayName} gelöscht`);
          this.caps.reload();
        } catch (e) {
          this.toast.error(`Schlüssel nicht gelöscht: ${actionErrorMessage(e)}`);
        } finally {
          this.deletingKeyId.set(null);
        }
      });
  }

  protected async probeServer(server: MCPServerStatus): Promise<void> {
    if (this.isProbing(server.id) || this.bulkProbing()) {
      return;
    }
    this.setProbing([server.id], true);
    try {
      const updated = await this.api.probeMcpServer(server.id);
      this.serverOverrides.update((cur) => ({ ...cur, [server.id]: updated }));
      this.toast.show(
        updated.healthy
          ? `${server.name}: erreichbar (${updated.tools?.length ?? 0} Tools)`
          : `${server.name}: ${updated.message || 'nicht erreichbar'}`,
        { status: updated.healthy ? 'success' : 'warning' },
      );
      this.caps.reload();
    } catch (e) {
      this.toast.error(`Prüfung fehlgeschlagen: ${actionErrorMessage(e)}`);
    } finally {
      this.setProbing([server.id], false);
    }
  }

  protected async probeAllServers(): Promise<void> {
    const targets = this.enabledServers();
    if (this.anyProbing() || targets.length === 0) {
      return;
    }
    this.bulkProbing.set(true);
    this.setProbing(
      targets.map((s) => s.id),
      true,
    );
    try {
      const results = await Promise.allSettled(
        targets.map(async (server) => {
          try {
            const updated = await this.api.probeMcpServer(server.id);
            this.serverOverrides.update((cur) => ({ ...cur, [server.id]: updated }));
            return updated;
          } finally {
            this.setProbing([server.id], false);
          }
        }),
      );
      const healthyCount = results.filter(
        (r) => r.status === 'fulfilled' && r.value.healthy,
      ).length;
      const total = targets.length;
      this.toast.show(`${healthyCount} von ${total} MCP-Servern erreichbar`, {
        status: healthyCount === total ? 'success' : healthyCount > 0 ? 'warning' : 'danger',
      });
      this.caps.reload();
    } finally {
      this.bulkProbing.set(false);
    }
  }

  protected secretDraft(id: string): SecretFormState {
    return this.secretDrafts()[id] ?? EMPTY_SECRET;
  }

  protected secretError(id: string): string {
    return this.secretErrors()[id] ?? '';
  }

  protected secretFieldError(id: string, field: 'headersJson' | 'envJson'): string {
    return this.secretFieldErrors()[id]?.[field] ?? '';
  }

  protected updateSecretDraft(id: string, field: keyof SecretFormState, value: string): void {
    this.secretDrafts.update((cur) => ({
      ...cur,
      [id]: { ...(cur[id] ?? EMPTY_SECRET), [field]: value },
    }));
    if (this.secretErrors()[id]) {
      this.secretErrors.update((cur) => ({ ...cur, [id]: '' }));
    }
    if ((field === 'headersJson' || field === 'envJson') && this.secretFieldErrors()[id]?.[field]) {
      this.secretFieldErrors.update((cur) => ({
        ...cur,
        [id]: { ...(cur[id] ?? {}), [field]: undefined },
      }));
    }
  }

  protected hasSecretInput(id: string): boolean {
    const d = this.secretDraft(id);
    return !!(d.token.trim() || d.headersJson.trim() || d.envJson.trim());
  }

  protected async saveServerSecret(server: MCPServerStatus): Promise<void> {
    if (this.savingSecretId() || !this.hasSecretInput(server.id)) {
      return;
    }
    const draft = this.secretDraft(server.id);
    const fieldErrors: Partial<Record<'headersJson' | 'envJson', string>> = {};
    let headers: Record<string, string> | undefined;
    let env: Record<string, string> | undefined;
    try {
      headers = parseStringMap(draft.headersJson, 'Header');
    } catch (err) {
      fieldErrors.headersJson = err instanceof Error ? err.message : 'Ungültiges JSON.';
    }
    try {
      env = parseStringMap(draft.envJson, 'Umgebungsvariablen');
    } catch (err) {
      fieldErrors.envJson = err instanceof Error ? err.message : 'Ungültiges JSON.';
    }
    if (fieldErrors.headersJson || fieldErrors.envJson) {
      this.secretFieldErrors.update((cur) => ({ ...cur, [server.id]: fieldErrors }));
      const msg = fieldErrors.headersJson ?? fieldErrors.envJson ?? 'Ungültige JSON-Eingabe.';
      this.secretErrors.update((cur) => ({ ...cur, [server.id]: msg }));
      this.toast.error(msg);
      return;
    }
    const token = draft.token.trim() || undefined;
    if (!token && !headers && !env) {
      const msg = 'Gib mindestens ein Secret (Token, Header oder Umgebungsvariablen) ein.';
      this.secretErrors.update((cur) => ({ ...cur, [server.id]: msg }));
      this.toast.error(msg);
      return;
    }
    const body: MCPServerSecretRequest = {
      token,
      headers,
      env,
    };
    this.savingSecretId.set(server.id);
    this.secretErrors.update((cur) => ({ ...cur, [server.id]: '' }));
    this.secretFieldErrors.update((cur) => ({ ...cur, [server.id]: {} }));
    try {
      await this.api.setMcpServerSecret(server.id, body);
      this.secretDrafts.update((cur) => ({ ...cur, [server.id]: { ...EMPTY_SECRET } }));
      this.toast.success(`Secret für ${server.name} gespeichert`);
      this.clearServerOverride(server.id);
      this.serversRes.reload();
      this.caps.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.secretErrors.update((cur) => ({ ...cur, [server.id]: msg }));
      this.toast.error(`Secret nicht gespeichert: ${msg}`);
    } finally {
      this.savingSecretId.set(null);
    }
  }

  protected onReelAudioModeChange(value: string): void {
    const mode = value as ReelAudioMode;
    this.reelAudioModeSelection.set(mode);
    this.reelAudioModeError.set('');
  }

  protected async saveReelAudioMode(): Promise<void> {
    if (!this.isAdmin() || this.savingReelAudioMode()) {
      return;
    }
    this.savingReelAudioMode.set(true);
    this.reelAudioModeError.set('');
    try {
      const settings = await this.api.mediaSettings();
      const next = structuredClone(settings.config);
      next.defaults = next.defaults ?? {
        audioEnabledByDefault: true,
        autoMuxAudioWithVideo: true,
      };
      next.defaults.reelAudioMode = this.selectedReelAudioMode() || 'voiceover';
      const saved = await this.api.saveMediaSettings({
        version: settings.version,
        config: next,
      });
      this.mediaSettingsRes.set({
        ...settings,
        version: saved.version,
        config: saved.config,
      });
      this.reelAudioModeSelection.set(null);
      this.toast.success('Reel-Audio-Standard gespeichert');
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.reelAudioModeError.set(msg);
      this.toast.error(`Reel-Audio-Standard nicht gespeichert: ${msg}`);
    } finally {
      this.savingReelAudioMode.set(false);
    }
  }

  protected elevenLabsVoiceOptionLabel(v: MediaVoice): string {
    return v.language ? `${v.name} (${v.language})` : v.name;
  }

  protected async loadElevenLabsVoices(): Promise<void> {
    if (this.elevenLabsLoadingVoices() || !this.elevenLabsConfigured()) {
      return;
    }
    this.elevenLabsLoadingVoices.set(true);
    this.elevenLabsError.set('');
    try {
      const res = await this.api.mediaProviderVoices('elevenlabs');
      const voices = res.voices ?? [];
      this.elevenLabsVoices.set(voices);
      if (voices.length === 0) {
        this.toast.info('Keine Stimmen im ElevenLabs-Konto gefunden');
      } else {
        this.toast.success(`${formatNumber(voices.length)} ElevenLabs-Stimmen geladen`);
      }
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.elevenLabsError.set(msg);
      this.toast.error(`Stimmen konnten nicht geladen werden: ${msg}`);
    } finally {
      this.elevenLabsLoadingVoices.set(false);
    }
  }

  protected async saveElevenLabsConfig(): Promise<void> {
    if (this.elevenLabsSaving() || !this.isAdmin() || !this.elevenLabsConfigured()) {
      return;
    }
    this.elevenLabsSaving.set(true);
    this.elevenLabsError.set('');
    try {
      const settings = await this.api.mediaSettings();
      const next = structuredClone(settings.config);
      next.providers = next.providers ?? {};
      const existing = next.providers['elevenlabs'] ?? { enabled: false };
      next.providers['elevenlabs'] = {
        ...existing,
        enabled: true,
        defaultAudioModel: this.elevenLabsModel().trim() || 'eleven_v3',
        defaultVoiceId: this.elevenLabsVoiceId().trim() || undefined,
      };
      next.routing = next.routing ?? {};
      const currentTts = next.routing.audioTts ?? [];
      next.routing.audioTts = ['elevenlabs', ...currentTts.filter((id) => id !== 'elevenlabs')];
      await this.api.saveMediaSettings({ version: settings.version, config: next });
      this.clearProviderTestResult('elevenlabs');
      this.toast.success('ElevenLabs aktiviert und als Audio-Standard gespeichert');
      this.caps.reload();
    } catch (e) {
      const msg = actionErrorMessage(e);
      this.elevenLabsError.set(msg);
      this.toast.error(`ElevenLabs nicht gespeichert: ${msg}`);
    } finally {
      this.elevenLabsSaving.set(false);
    }
  }

  protected confirmDeleteServerSecret(server: MCPServerStatus): void {
    if (this.deletingSecretId()) {
      return;
    }
    this.dialog
      .confirm({
        title: `Secret für ${server.name} löschen?`,
        body: 'Gespeicherte Tokens, Header und Umgebungsvariablen dieses MCP-Servers werden entfernt.',
        confirmLabel: 'Secret löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.deletingSecretId()) {
          return;
        }
        this.deletingSecretId.set(server.id);
        try {
          await this.api.deleteMcpServerSecret(server.id);
          this.toast.success(`Secret für ${server.name} gelöscht`);
          this.clearServerOverride(server.id);
          this.serversRes.reload();
          this.caps.reload();
        } catch (e) {
          this.toast.error(`Secret nicht gelöscht: ${actionErrorMessage(e)}`);
        } finally {
          this.deletingSecretId.set(null);
        }
      });
  }
}
