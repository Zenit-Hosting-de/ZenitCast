import {
  Component,
  Injector,
  afterNextRender,
  computed,
  effect,
  inject,
  input,
  linkedSignal,
  resource,
  signal,
  untracked,
} from '@angular/core';
import { ActivatedRoute, Router } from '@angular/router';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZDialog,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZSegment,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { accountStatus, formatDateTime, platformName } from '../core/format';
import {
  DiscordAccountSettingsPatch,
  MetaAccountPatch,
  OAuthClientInfo,
  PlatformAccount,
  PlatformInfo,
} from '../core/models';
import { Session } from '../core/session';
import { DiscordBotWizard } from '../shared/discord-bot-wizard';
import { InstagramOneClickWizard } from '../shared/instagram-one-click-wizard';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';
import {
  AUTH_LABELS,
  DISCORD_CONNECT_MODES,
  DISCORD_CTA_LABEL_MAX,
  DISCORD_CTA_LABEL_WARN_AT,
  DISCORD_DISPLAY_NAME_MAX,
  DISCORD_THREAD_TEMPLATE_MAX,
  DiscordConnectMode,
  META_CONNECT_MODES,
  META_DISPLAY_NAME_MAX,
  MetaConnectMode,
  SetupSetting,
  discordAccountMeta,
  discordEmbedColorFeedback,
  guideRef,
  metaAccountMeta,
  normalizeDiscordEmbedColor,
  platformSetup,
} from './account-setup';
import { OAuthClientForm, browserOrigin, redirectWarning } from './oauth-client-form';

/** Marks an OAuth app whose state could not be loaded (not the same as "not configured"). */
const LOAD_FAILED = 'load-failed';

function isHttpsUrl(value: string): boolean {
  try {
    const parsed = new URL(value);
    return parsed.protocol === 'https:' && parsed.hostname.length > 0;
  } catch {
    return false;
  }
}

function isSafeOAuthUrl(value: string): boolean {
  if (!value || value.trim() !== value) {
    return false;
  }
  if (value.startsWith('/')) {
    if (value.startsWith('//') || value.includes('\\')) {
      return false;
    }
    for (let i = 0; i < value.length; i++) {
      const code = value.charCodeAt(i);
      if (code <= 0x1f || code === 0x7f) {
        return false;
      }
    }
    return true;
  }
  try {
    const parsed = new URL(value);
    if (parsed.protocol === 'https:') {
      return parsed.hostname.length > 0;
    }
    if (parsed.protocol === 'http:') {
      return (
        parsed.hostname === 'localhost' ||
        parsed.hostname === '127.0.0.1' ||
        parsed.hostname === '[::1]'
      );
    }
    return false;
  } catch {
    return false;
  }
}

/** Platform accounts: connect via webhook, app password or OAuth; OAuth apps; test and disconnect. */

@Component({
  selector: 'app-accounts-page',
  imports: [
    DiscordBotWizard,
    InstagramOneClickWizard,
    LoadError,
    Loading,
    OAuthClientForm,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZInput,
    ZPageHeader,
    ZPanel,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  styles: [
    `
      .acc-meta {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-1) var(--space-2);
        margin-block-start: var(--space-1);
      }
      .acc-meta-detail {
        min-width: 0;
        overflow-wrap: anywhere;
      }
      table.acc-table .acc-name-cell {
        white-space: normal;
        min-width: 12ch;
      }
      .acc-account-name {
        overflow-wrap: anywhere;
      }
      .acc-table-actions {
        justify-content: flex-end;
      }
      .acc-field-stack {
        display: grid;
        min-width: 0;
        flex: 1 1 24ch;
      }
      .acc-field-feedback {
        margin: 0;
        color: var(--text-muted);
      }
      .acc-field-feedback--spaced {
        margin-block-start: var(--space-1);
      }
      .acc-field-feedback--valid {
        color: var(--success);
      }
      .acc-field-feedback--warning {
        color: var(--warning);
      }
      .acc-field-feedback--invalid {
        color: var(--danger);
      }
      .acc-toggle-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-3);
        flex-wrap: wrap;
      }
      .acc-toggle-label {
        display: grid;
        gap: var(--space-1);
        color: var(--text);
        min-width: 0;
        flex: 1 1 20ch;
      }
      .acc-toggle-hint {
        color: var(--text-muted);
      }
      @media (max-width: 40rem) {
        table.acc-table th,
        table.acc-table td {
          padding: var(--space-2) var(--space-3);
        }
        table.acc-table td {
          vertical-align: top;
        }
        .acc-table-actions button {
          min-height: var(--control-md);
        }
      }
    `,
  ],
  template: `
    <z-page-header title="Konten" sub="Plattform-Konten, auf denen ZenitCast veröffentlicht." />
    @if (callbackError()) {
      <z-alert role="alert" status="danger" title="Das Konto ist nicht verbunden" icon="error">
        {{ callbackError() }} Versuche es erneut oder prüfe die OAuth-App der Plattform.
        <div>
          <button zBtn="ghost" size="sm" type="button" (click)="callbackError.set('')">
            Hinweis schließen
          </button>
        </div>
      </z-alert>
    }
    @if (accounts.error()) {
      <app-load-error [error]="accounts.error()" (retry)="accounts.reload()" />
    } @else if (accounts.isLoading() && !accounts.hasValue()) {
      <app-loading label="Konten werden geladen" />
    } @else {
      <z-panel title="Verbundene Konten" headingLevel="2" flush>
        @if ((resourceValue(accounts) ?? []).length === 0) {
          @if (isAdmin()) {
            <z-empty-state title="Noch kein Konto verbunden">
              Verbinde ein Konto, damit ZenitCast veröffentlichen kann. Für OAuth-Plattformen legst
              du zuerst unter OAuth-Apps die App an; dort steht auch die Redirect-URL zum Kopieren.
              <button zEmptyAction zBtn="secondary" type="button" (click)="pickPlatform()">
                Plattform wählen
              </button>
            </z-empty-state>
          } @else {
            <z-empty-state title="Noch kein Konto verbunden">
              Bitte einen Admin, ein Konto zu verbinden.
            </z-empty-state>
          }
        } @else {
          <z-table-container ariaLabel="Konten">
            <table zTable class="acc-table">
              <caption class="z-visually-hidden">Verbundene Konten</caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Plattform</th>
                  <th scope="col">Status</th>
                  <th scope="col">Läuft ab</th>
                  <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (a of resourceValue(accounts) ?? []; track a.id) {
                  <tr>
                    <td class="acc-name-cell">
                      <div class="acc-account-name">{{ a.displayName }}</div>
                      @if (a.platform === 'discord') {
                        @let meta = discordMeta(a);
                        <div class="acc-meta">
                          <z-badge [status]="meta.isBot ? 'info' : 'neutral'">
                            {{ meta.label }}
                          </z-badge>
                          @if (meta.detail) {
                            <span class="z-muted acc-meta-detail">{{ meta.detail }}</span>
                          }
                        </div>
                      } @else if (a.platform === 'meta') {
                        @let meta = metaMeta(a);
                        <div class="acc-meta">
                          <z-badge [status]="meta.isInstagram ? 'info' : 'neutral'">
                            {{ meta.label }}
                          </z-badge>
                          @if (meta.detail) {
                            <span class="z-muted acc-meta-detail">{{ meta.detail }}</span>
                          }
                        </div>
                      }
                    </td>
                    <td>{{ platformLabel(a.platform) }}</td>
                    <td>
                      <z-badge [status]="status(a.status).badge" dot>{{
                        status(a.status).label
                      }}</z-badge>
                    </td>
                    <td class="z-mono">
                      {{ a.tokenExpiresAt ? date(a.tokenExpiresAt) : 'kein Ablauf' }}
                    </td>
                    <td>
                      @if (isAdmin()) {
                        <div class="app-actions acc-table-actions">
                          @if (isDiscordBotAccount(a)) {
                            <button
                              zBtn="secondary"
                              size="sm"
                              type="button"
                              [id]="'acc-ds-btn-' + a.id"
                              [attr.aria-label]="
                                'Einstellungen für ' + a.displayName + ' bearbeiten'
                              "
                              [attr.aria-expanded]="editingDiscordAccount()?.id === a.id"
                              [attr.aria-controls]="
                                editingDiscordAccount()?.id === a.id ? 'acc-ds-panel' : null
                              "
                              (click)="openDiscordSettings(a)"
                            >
                              Einstellungen
                            </button>
                          } @else if (a.platform === 'meta') {
                            <button
                              zBtn="secondary"
                              size="sm"
                              type="button"
                              [id]="'acc-meta-btn-' + a.id"
                              [attr.aria-label]="
                                'Einstellungen für ' + a.displayName + ' bearbeiten'
                              "
                              [attr.aria-expanded]="editingMetaAccount()?.id === a.id"
                              [attr.aria-controls]="
                                editingMetaAccount()?.id === a.id ? 'acc-meta-panel' : null
                              "
                              (click)="openMetaSettings(a)"
                            >
                              Einstellungen
                            </button>
                          }
                          <button
                            zBtn="secondary"
                            size="sm"
                            type="button"
                            [attr.aria-label]="'Konto ' + a.displayName + ' testen'"
                            [loading]="testing().has(a.id)"
                            [disabled]="testing().has(a.id)"
                            (click)="test(a)"
                          >
                            Testen
                          </button>
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [attr.aria-label]="'Konto ' + a.displayName + ' trennen'"
                            (click)="remove(a)"
                          >
                            Trennen
                          </button>
                        </div>
                      }
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
      </z-panel>

      @if (isAdmin() && editingDiscordAccount(); as editAcc) {
        <z-panel
          id="acc-ds-panel"
          [title]="'Einstellungen: ' + editAcc.displayName"
          headingLevel="2"
          data-testid="discord-settings-panel"
          (keydown.escape)="onDiscordSettingsEscape($event)"
        >
          <form
            class="app-form"
            novalidate
            (submit)="$event.preventDefault(); saveDiscordSettings()"
          >
            <z-field
              label="Anzeigename"
              for="acc-ds-name"
              [error]="dsFieldErrors()['displayName'] ?? ''"
            >
              <input
                zInput
                id="acc-ds-name"
                [attr.maxlength]="displayNameMax"
                [invalid]="!!dsFieldErrors()['displayName']"
                [value]="dsDisplayName()"
                (input)="dsDisplayName.set($any($event.target).value); clearDsError('displayName')"
              />
            </z-field>

            <div class="acc-toggle-row">
              <div class="acc-toggle-label">
                <span id="acc-ds-embed-label">Rich Embed</span>
                <span id="acc-ds-embed-hint" class="acc-toggle-hint body-sm">
                  Sendet Beiträge als formatierte Karte mit Titel, Bild und Footer.
                </span>
              </div>
              <z-toggle
                ariaLabelledby="acc-ds-embed-label"
                ariaDescribedby="acc-ds-embed-hint"
                [checked]="dsUseEmbed()"
                (checkedChange)="dsUseEmbed.set($event)"
              />
            </div>

            <div class="acc-field-stack">
              <z-field
                label="Embed-Farbe (optional)"
                for="acc-ds-color"
                hint="Hex-Format #RRGGBB, leer lassen für den Standard."
                [error]="dsFieldErrors()['embedColor'] ?? ''"
              >
                <input
                  zInput
                  mono
                  id="acc-ds-color"
                  placeholder="#5865F2"
                  autocomplete="off"
                  spellcheck="false"
                  [invalid]="
                    !!dsFieldErrors()['embedColor'] || dsEmbedColorState().status === 'invalid'
                  "
                  [value]="dsEmbedColor()"
                  (input)="dsEmbedColor.set($any($event.target).value); clearDsError('embedColor')"
                />
              </z-field>
              <p
                class="acc-field-feedback caption"
                [class.acc-field-feedback--spaced]="
                  !dsFieldErrors()['embedColor'] && !!dsEmbedColorState().message
                "
                [class.acc-field-feedback--valid]="dsEmbedColorState().status === 'valid'"
                [class.acc-field-feedback--invalid]="dsEmbedColorState().status === 'invalid'"
                aria-live="polite"
                data-testid="ds-embed-color-hint"
              >
                @if (!dsFieldErrors()['embedColor'] && dsEmbedColorState().message) {
                  {{ dsEmbedColorState().message }}
                }
              </p>
            </div>

            @if (dsChannelType() === 'announcement') {
              <div class="acc-toggle-row">
                <div class="acc-toggle-label">
                  <span id="acc-ds-crosspost-label">Auto-Crosspost</span>
                  <span id="acc-ds-crosspost-hint" class="acc-toggle-hint body-sm">
                    Veröffentlicht Beiträge in Announcement-Kanälen automatisch an Follower-Server.
                  </span>
                </div>
                <z-toggle
                  ariaLabelledby="acc-ds-crosspost-label"
                  ariaDescribedby="acc-ds-crosspost-hint"
                  [checked]="dsAutoCrosspost()"
                  (checkedChange)="dsAutoCrosspost.set($event)"
                />
              </div>
            }

            @if (dsChannelType() !== 'forum') {
              <div class="acc-toggle-row">
                <div class="acc-toggle-label">
                  <span id="acc-ds-thread-label">Auto-Thread</span>
                  <span id="acc-ds-thread-hint" class="acc-toggle-hint body-sm">
                    Eröffnet unter jedem Post automatisch einen Diskussions-Thread.
                  </span>
                </div>
                <z-toggle
                  ariaLabelledby="acc-ds-thread-label"
                  ariaDescribedby="acc-ds-thread-hint"
                  [checked]="dsAutoThread()"
                  (checkedChange)="dsAutoThread.set($event)"
                />
              </div>
            }

            <div class="app-row app-row--top">
              <z-field
                label="Thread-Namensvorlage (optional)"
                for="acc-ds-thread-tpl"
                hint="Platzhalter: {{ '{{title}}' }}, {{ '{{date}}' }}."
                [error]="dsFieldErrors()['threadNameTemplate'] ?? ''"
              >
                <input
                  zInput
                  id="acc-ds-thread-tpl"
                  [attr.maxlength]="threadTemplateMax"
                  [invalid]="!!dsFieldErrors()['threadNameTemplate']"
                  [value]="dsThreadNameTemplate()"
                  (input)="
                    dsThreadNameTemplate.set($any($event.target).value);
                    clearDsError('threadNameTemplate')
                  "
                />
              </z-field>

              <div class="acc-field-stack">
                <z-field
                  label="CTA-Button-Text (optional)"
                  for="acc-ds-cta"
                  hint="Erscheint als Link-Button, wenn der Post eine URL enthält."
                  [error]="dsFieldErrors()['ctaLabel'] ?? ''"
                >
                  <input
                    zInput
                    id="acc-ds-cta"
                    [attr.maxlength]="ctaLabelMax"
                    [invalid]="!!dsFieldErrors()['ctaLabel']"
                    [value]="dsCtaLabel()"
                    (input)="dsCtaLabel.set($any($event.target).value); clearDsError('ctaLabel')"
                  />
                </z-field>
                <p
                  class="acc-field-feedback acc-field-feedback--spaced caption z-mono"
                  [class.acc-field-feedback--warning]="
                    dsCtaLabelLength() >= ctaLabelWarnAt && dsCtaLabelLength() <= ctaLabelMax
                  "
                  [class.acc-field-feedback--invalid]="dsCtaLabelLength() > ctaLabelMax"
                  aria-live="polite"
                  data-testid="ds-cta-counter"
                >
                  {{ dsCtaLabelLength() }} / {{ ctaLabelMax }} Zeichen
                </p>
              </div>
            </div>

            <div class="acc-toggle-row">
              <div class="acc-toggle-label">
                <span id="acc-ds-everyone-label">Erlaube &#64;everyone/&#64;here</span>
                <span id="acc-ds-everyone-hint" class="acc-toggle-hint body-sm">
                  Standardmäßig deaktiviert zum Schutz vor ungewollten Massen-Pings.
                </span>
              </div>
              <z-toggle
                ariaLabelledby="acc-ds-everyone-label"
                ariaDescribedby="acc-ds-everyone-hint"
                [checked]="dsAllowEveryoneMentions()"
                (checkedChange)="dsAllowEveryoneMentions.set($event)"
              />
            </div>

            @if (dsFormError()) {
              <span class="z-field__error" role="alert">{{ dsFormError() }}</span>
            }

            <div class="app-row">
              <button zBtn="primary" type="submit" [loading]="dsSaving()">Speichern</button>
              <button
                zBtn="secondary"
                type="button"
                [disabled]="dsSaving()"
                (click)="closeDiscordSettings()"
              >
                Abbrechen
              </button>
            </div>
          </form>
        </z-panel>
      }

      @if (isAdmin() && editingMetaAccount(); as editMeta) {
        <z-panel
          id="acc-meta-panel"
          [title]="'Einstellungen: ' + editMeta.displayName"
          headingLevel="2"
          data-testid="meta-settings-panel"
          (keydown.escape)="onMetaSettingsEscape($event)"
        >
          <form
            class="app-form"
            novalidate
            (submit)="$event.preventDefault(); saveMetaSettings()"
          >
            <z-field
              label="Anzeigename"
              for="acc-meta-name"
              [error]="metaFieldErrors()['displayName'] ?? ''"
            >
              <input
                zInput
                id="acc-meta-name"
                [attr.maxlength]="metaDisplayNameMax"
                [invalid]="!!metaFieldErrors()['displayName']"
                [value]="metaDisplayName()"
                (input)="
                  metaDisplayName.set($any($event.target).value); clearMetaError('displayName')
                "
              />
            </z-field>

            <z-field
              label="Bild-URL (optional)"
              for="acc-meta-image-url"
              hint="Leer lassen oder öffentliche https://-Adresse eines JPEG-Bilds."
              [error]="metaFieldErrors()['imageUrl'] ?? ''"
            >
              <input
                zInput
                mono
                id="acc-meta-image-url"
                type="url"
                autocomplete="off"
                placeholder="https://..."
                [invalid]="!!metaFieldErrors()['imageUrl']"
                [value]="metaImageUrl()"
                (input)="metaImageUrl.set($any($event.target).value); clearMetaError('imageUrl')"
              />
            </z-field>

            @if (metaFormError()) {
              <span class="z-field__error" role="alert">{{ metaFormError() }}</span>
            }

            <div class="app-row">
              <button zBtn="primary" type="submit" [loading]="metaSaving()">Speichern</button>
              <button
                zBtn="secondary"
                type="button"
                [disabled]="metaSaving()"
                (click)="closeMetaSettings()"
              >
                Abbrechen
              </button>
            </div>
          </form>
        </z-panel>
      }
    }

    @if (isAdmin()) {
      <z-panel title="Konto verbinden" headingLevel="2">
        @if (platforms.error()) {
          <app-load-error [error]="platforms.error()" (retry)="platforms.reload()" />
        } @else {
          <div class="app-content">
            <z-field label="Plattform" for="acc-platform" [error]="fieldErrors()['platform'] ?? ''">
              <z-select>
                <select
                  id="acc-platform"
                  [value]="selectedPlatformId()"
                  [attr.aria-invalid]="fieldErrors()['platform'] ? 'true' : null"
                  (change)="selectPlatform($any($event.target).value)"
                >
                  @for (p of resourceValue(platforms) ?? []; track p.id) {
                    <option [value]="p.id" [selected]="p.id === selectedPlatformId()">
                      {{ p.displayName }} ({{ authLabel(p) }})
                    </option>
                  }
                </select>
              </z-select>
            </z-field>
            @if (selected(); as p) {
              @if (p.id === 'discord') {
                <z-segment
                  [options]="discordModes"
                  [value]="discordMode()"
                  (valueChange)="setDiscordMode($event)"
                  ariaLabel="Verbindungsmodus für Discord"
                />
              } @else if (p.id === 'meta') {
                <z-segment
                  [options]="metaModes"
                  [value]="metaMode()"
                  (valueChange)="setMetaMode($event)"
                  ariaLabel="Verbindungsmodus für Meta und Instagram"
                />
              }
              @if (p.id === 'discord' && discordMode() === 'bot') {
                <app-discord-bot-wizard
                  [isAdmin]="isAdmin()"
                  (connected)="onDiscordBotConnected($event)"
                />
              } @else if (p.id === 'meta' && metaMode() === 'oneclick') {
                <app-instagram-one-click-wizard
                  [isAdmin]="isAdmin()"
                  [discoveryToken]="igDiscoveryToken()"
                  (oauthClientSaved)="clientSaved('meta', $event)"
                  (accountsConnected)="onIgAccountsConnected($event)"
                  (discoveryCleared)="clearIgDiscovery()"
                  (openManualFallback)="setMetaMode('manual')"
                />
              } @else {
                <form class="app-form" novalidate (submit)="$event.preventDefault(); connect()">
                  <p class="app-text">{{ setup().intro }}</p>
                  <p class="app-text z-muted">
                    Anleitung: <span class="z-mono">{{ guide() }}</span>
                  </p>
                  @if (p.auth === 'oauth' && setup().needsClient && clientMissing()) {
                    <z-alert status="warning" title="OAuth-App fehlt" icon="warning">
                      Hinterlege zuerst Client-ID und Client-Secret deiner {{ p.displayName }}-App
                      unter „OAuth-Apps“.
                    </z-alert>
                  } @else if (p.auth === 'oauth' && setup().needsClient && clientUnknown()) {
                    <z-alert status="warning" title="OAuth-App nicht geladen" icon="warning">
                      Ob eine {{ p.displayName }}-App hinterlegt ist, ließ sich nicht laden.
                      <button
                        zAlertAction
                        zBtn="secondary"
                        size="sm"
                        type="button"
                        (click)="clients.reload()"
                      >
                        Erneut versuchen
                      </button>
                    </z-alert>
                  } @else if (p.auth === 'oauth' && redirectHint(); as hint) {
                    <z-alert status="warning" title="Prüfe die Redirect-URL" icon="warning">
                      {{ hint }}
                    </z-alert>
                  }
                  <z-field
                    [label]="p.auth === 'webhook' ? 'Anzeigename' : 'Anzeigename (optional)'"
                    for="acc-name"
                    [hint]="
                      p.auth === 'webhook'
                        ? 'Zum Beispiel der Kanal.'
                        : 'Leer lassen, um den Namen des Kontos zu übernehmen.'
                    "
                    [error]="fieldErrors()['displayName'] ?? ''"
                  >
                    <input
                      zInput
                      id="acc-name"
                      [invalid]="!!fieldErrors()['displayName']"
                      [value]="displayName()"
                      (input)="
                        displayName.set($any($event.target).value); clearFieldError('displayName')
                      "
                    />
                  </z-field>
                  @if (p.auth === 'webhook') {
                    <z-field
                      label="Webhook-Adresse"
                      for="acc-webhook"
                      hint="Wird verschlüsselt gespeichert und nie wieder angezeigt."
                      [error]="fieldErrors()['webhookUrl'] ?? ''"
                    >
                      <input
                        zInput
                        mono
                        id="acc-webhook"
                        type="url"
                        autocomplete="off"
                        [invalid]="!!fieldErrors()['webhookUrl']"
                        [value]="webhookUrl()"
                        (input)="
                          webhookUrl.set($any($event.target).value); clearFieldError('webhookUrl')
                        "
                      />
                    </z-field>
                  } @else if (p.auth === 'app-password') {
                    <z-field
                      label="Handle"
                      for="acc-identifier"
                      hint="Zum Beispiel name.bsky.social."
                      [error]="fieldErrors()['identifier'] ?? ''"
                    >
                      <input
                        zInput
                        mono
                        id="acc-identifier"
                        autocomplete="username"
                        [invalid]="!!fieldErrors()['identifier']"
                        [value]="identifier()"
                        (input)="
                          identifier.set($any($event.target).value); clearFieldError('identifier')
                        "
                      />
                    </z-field>
                    <z-field
                      label="App-Passwort"
                      for="acc-app-password"
                      hint="Nicht dein Hauptpasswort. Wird verschlüsselt gespeichert und nie wieder angezeigt."
                      [error]="fieldErrors()['appPassword'] ?? ''"
                    >
                      <input
                        zInput
                        mono
                        id="acc-app-password"
                        type="password"
                        autocomplete="new-password"
                        [invalid]="!!fieldErrors()['appPassword']"
                        [value]="appPassword()"
                        (input)="
                          appPassword.set($any($event.target).value); clearFieldError('appPassword')
                        "
                      />
                    </z-field>
                  }
                  @for (s of setup().settings; track s.key) {
                    <z-field
                      [label]="s.label"
                      [for]="'acc-set-' + s.key"
                      [hint]="s.hint"
                      [error]="fieldErrors()[s.key] ?? ''"
                    >
                      @if (s.kind === 'select') {
                        <z-select>
                          <select
                            [id]="'acc-set-' + s.key"
                            [value]="setting(s)"
                            [attr.aria-invalid]="fieldErrors()[s.key] ? 'true' : null"
                            (change)="setSetting(s.key, $any($event.target).value)"
                          >
                            @for (o of s.options ?? []; track o.value) {
                              <option [value]="o.value" [selected]="o.value === setting(s)">
                                {{ o.label }}
                              </option>
                            }
                          </select>
                        </z-select>
                      } @else {
                        <input
                          zInput
                          mono
                          [id]="'acc-set-' + s.key"
                          [type]="s.kind === 'url' ? 'url' : 'text'"
                          autocomplete="off"
                          [invalid]="!!fieldErrors()[s.key]"
                          [value]="setting(s)"
                          (input)="setSetting(s.key, $any($event.target).value)"
                        />
                      }
                    </z-field>
                  }
                  @if (formError()) {
                    <span class="z-field__error" role="alert">{{ formError() }}</span>
                  }
                  <div>
                    <button zBtn="primary" type="submit" [loading]="busy()">
                      {{
                        p.auth === 'oauth'
                          ? 'Weiter zur Anmeldung bei ' + p.displayName
                          : 'Konto verbinden'
                      }}
                    </button>
                  </div>
                </form>
              }
            }
          </div>
        }
      </z-panel>

      @if (oauthAppListPlatforms().length > 0) {
        <z-panel title="OAuth-Apps" headingLevel="2">
          <div class="app-content">
            <p class="app-text">
              Für diese Plattformen registrierst du deine eigene App beim Anbieter und trägst hier
              Client-ID und Client-Secret ein. ZenitCast bringt keine App mit.
            </p>
            @if (clients.error()) {
              <app-load-error [error]="clients.error()" (retry)="clients.reload()" />
            } @else if (clients.isLoading() && !clients.hasValue()) {
              <app-loading label="OAuth-Apps werden geladen" />
            } @else {
              @for (p of oauthAppListPlatforms(); track p.id) {
                <app-oauth-client-form
                  [platform]="p"
                  [client]="clientInfo(p.id)"
                  [loadFailed]="resourceValue(clients)?.[p.id] === loadFailed"
                  (saved)="clientSaved(p.id, $event)"
                />
              }
            }
          </div>
        </z-panel>
      }
    } @else {
      <z-panel title="Discord-Bot" headingLevel="2">
        <app-discord-bot-wizard [isAdmin]="false" />
      </z-panel>
      <z-panel title="Instagram / Meta" headingLevel="2">
        <app-instagram-one-click-wizard [isAdmin]="false" />
      </z-panel>
    }
  `,
})
export class AccountsPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly injector = inject(Injector);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);
  private dsTriggerAccountId: string | null = null;
  private metaTriggerAccountId: string | null = null;
  private lastHandledError: string | undefined;
  private lastHandledConnected: string | undefined;
  private lastHandledDiscovery: string | undefined;
  private lastHandledPlatform: string | undefined;

  /** Query parameters set by OAuth callbacks or navigation shortcuts; transient tokens are stripped. */
  readonly error = input<string>();
  readonly connected = input<string>();
  readonly account = input<string>();
  readonly igDiscovery = input<string>();
  readonly platform = input<string>();

  protected readonly resourceValue = resourceValue;
  protected readonly discordModes = DISCORD_CONNECT_MODES;
  protected readonly discordMode = signal<DiscordConnectMode>('bot');
  protected readonly metaModes = META_CONNECT_MODES;
  protected readonly metaMode = signal<MetaConnectMode>('oneclick');
  protected readonly igDiscoveryToken = signal<string | null>(null);
  private readonly preferredPlatform = signal<string | null>(null);
  protected readonly callbackError = signal('');
  protected readonly isAdmin = this.session.isAdmin;
  protected readonly testing = signal<ReadonlySet<string>>(new Set());
  protected readonly editingDiscordAccount = signal<PlatformAccount | null>(null);
  protected readonly editingMetaAccount = signal<PlatformAccount | null>(null);
  protected readonly metaDisplayName = signal('');
  protected readonly metaImageUrl = signal('');
  protected readonly metaDisplayNameMax = META_DISPLAY_NAME_MAX;
  protected readonly metaSaving = signal(false);
  protected readonly metaFormError = signal('');
  protected readonly metaFieldErrors = signal<Record<string, string>>({});
  protected readonly dsChannelType = signal('');
  protected readonly dsDisplayName = signal('');
  protected readonly dsUseEmbed = signal(true);
  protected readonly dsEmbedColor = signal('');
  protected readonly dsAutoCrosspost = signal(false);
  protected readonly dsAutoThread = signal(false);
  protected readonly dsThreadNameTemplate = signal('');
  protected readonly dsCtaLabel = signal('');
  protected readonly dsAllowEveryoneMentions = signal(false);
  protected readonly displayNameMax = DISCORD_DISPLAY_NAME_MAX;
  protected readonly threadTemplateMax = DISCORD_THREAD_TEMPLATE_MAX;
  protected readonly ctaLabelMax = DISCORD_CTA_LABEL_MAX;
  protected readonly ctaLabelWarnAt = DISCORD_CTA_LABEL_WARN_AT;
  protected readonly dsEmbedColorState = computed(() =>
    discordEmbedColorFeedback(this.dsEmbedColor()),
  );
  protected readonly dsCtaLabelLength = computed(() => this.dsCtaLabel().length);
  protected readonly dsSaving = signal(false);
  protected readonly dsFormError = signal('');
  protected readonly dsFieldErrors = signal<Record<string, string>>({});
  protected readonly busy = signal(false);
  protected readonly formError = signal('');
  protected readonly fieldErrors = signal<Record<string, string>>({});
  protected readonly displayName = signal('');
  protected readonly webhookUrl = signal('');
  protected readonly identifier = signal('');
  protected readonly appPassword = signal('');
  protected readonly settings = signal<Record<string, string>>({});

  protected readonly accounts = resource({
    loader: ({ abortSignal }) => this.api.accounts(abortSignal),
  });
  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });

  /** OAuth platforms that need an app of their own (not Mastodon, which registers itself). */
  protected readonly clientPlatforms = computed(() =>
    (resourceValue(this.platforms) ?? []).filter(
      (p) => p.auth === 'oauth' && platformSetup(p.id, p.auth).needsClient,
    ),
  );

  /** OAuth platforms shown in the bottom OAuth-Apps panel (excludes Meta while its 1-Click wizard embeds the form). */
  protected readonly oauthAppListPlatforms = computed(() =>
    this.clientPlatforms().filter(
      (p) => !(p.id === 'meta' && this.selectedPlatformId() === 'meta' && this.metaMode() === 'oneclick'),
    ),
  );

  protected readonly loadFailed = LOAD_FAILED;

  /** OAuth app per platform id; LOAD_FAILED where it could not be read. Admin only. */
  protected readonly clients = resource({
    params: () => (this.isAdmin() ? this.clientPlatforms().map((p) => p.id) : undefined),
    loader: async ({ params, abortSignal }) => {
      const entries = await Promise.all(
        params.map(
          async (id) =>
            [id, await this.api.oauthClient(id, abortSignal).catch(() => LOAD_FAILED)] as const,
        ),
      );
      return Object.fromEntries(entries) as Record<string, OAuthClientInfo | typeof LOAD_FAILED>;
    },
  });

  /** Selected platform, honoring `?platform=` / `?igDiscovery=` before falling back to the first one. */
  protected readonly selectedPlatformId = linkedSignal(() => {
    const list = resourceValue(this.platforms) ?? [];
    const preferred = this.preferredPlatform();
    if (preferred && list.some((p) => p.id === preferred)) {
      return preferred;
    }
    return list[0]?.id ?? '';
  });
  protected readonly selected = computed(() =>
    resourceValue(this.platforms)?.find((p) => p.id === this.selectedPlatformId()),
  );
  protected readonly setup = computed(() => {
    const p = this.selected();
    return platformSetup(p?.id ?? '', p?.auth ?? 'webhook');
  });
  protected readonly guide = computed(() => guideRef(this.setup()));
  /** The app is known to be missing; a failed load is not "missing". */
  protected readonly clientMissing = computed(() => {
    const c = this.selectedClient();
    return c !== undefined && c !== LOAD_FAILED && !c.configured;
  });
  protected readonly clientUnknown = computed(() => this.selectedClient() === LOAD_FAILED);
  /** Warning about the redirect URI of the selected platform's app; never blocks connecting. */
  protected readonly redirectHint = computed(() => {
    const c = this.selectedClient();
    return c && c !== LOAD_FAILED && c.redirectUri
      ? redirectWarning(c.redirectUri, browserOrigin())
      : '';
  });
  private readonly selectedClient = computed(() => {
    const p = this.selected();
    return p ? resourceValue(this.clients)?.[p.id] : undefined;
  });

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected readonly status = accountStatus;

  constructor() {
    effect(() => {
      const error = this.error();
      const connected = this.connected();
      const account = this.account();
      const igDiscovery = this.igDiscovery();
      const targetPlatform = this.platform();

      untracked(() => {
        if (error === undefined) {
          this.lastHandledError = undefined;
        } else if (error && error !== this.lastHandledError) {
          this.lastHandledError = error;
          this.callbackError.set(error);
        }
        if (connected === undefined) {
          this.lastHandledConnected = undefined;
        } else if (connected && connected !== this.lastHandledConnected) {
          this.lastHandledConnected = connected;
          this.accounts.reload();
          if (connected === 'instagram') {
            this.toast.success('Instagram-Konto erfolgreich verbunden.');
          } else {
            this.toast.success(`Konto bei ${platformName(connected)} verbunden`);
          }
        }
        if (igDiscovery === undefined) {
          this.lastHandledDiscovery = undefined;
        } else if (igDiscovery && igDiscovery !== this.lastHandledDiscovery) {
          this.lastHandledDiscovery = igDiscovery;
          this.preferredPlatform.set('meta');
          this.metaMode.set('oneclick');
          this.igDiscoveryToken.set(igDiscovery);
        }
        if (targetPlatform === undefined) {
          this.lastHandledPlatform = undefined;
        } else if (targetPlatform && targetPlatform !== this.lastHandledPlatform) {
          this.lastHandledPlatform = targetPlatform;
          this.preferredPlatform.set(targetPlatform);
          if (targetPlatform === 'meta') {
            this.metaMode.set('oneclick');
          }
          if (!igDiscovery && this.isAdmin()) {
            afterNextRender(
              () => {
                const select = globalThis.document?.getElementById('acc-platform');
                select?.scrollIntoView?.({ block: 'center' });
              },
              { injector: this.injector },
            );
          }
        }

        if (error !== undefined) {
          void this.router.navigate([], {
            relativeTo: this.route,
            queryParams: {},
            replaceUrl: true,
          });
        } else if (
          igDiscovery !== undefined ||
          connected !== undefined ||
          account !== undefined ||
          targetPlatform !== undefined
        ) {
          void this.router.navigate([], {
            relativeTo: this.route,
            queryParams: { igDiscovery: null, connected: null, account: null, platform: null },
            queryParamsHandling: 'merge',
            replaceUrl: true,
          });
        }
      });
    });
  }

  /** Moves the focus to the platform picker of "Konto verbinden". */
  protected pickPlatform(): void {
    const select = globalThis.document?.getElementById('acc-platform');
    select?.scrollIntoView?.({ block: 'center' });
    select?.focus();
  }

  protected authLabel(p: PlatformInfo): string {
    if (p.id === 'discord') {
      return 'Bot / Webhook';
    }
    if (p.id === 'meta') {
      return '1-Klick / OAuth';
    }
    return AUTH_LABELS[p.auth] ?? p.auth;
  }

  protected discordMeta(account: PlatformAccount) {
    return discordAccountMeta(account.settings);
  }

  protected metaMeta(account: PlatformAccount) {
    return metaAccountMeta(account.settings);
  }

  protected isDiscordBotAccount(account: PlatformAccount): boolean {
    if (account.platform !== 'discord') {
      return false;
    }
    const channelId = account.settings?.['channelId'];
    return typeof channelId === 'string' && channelId.trim().length > 0;
  }

  protected openDiscordSettings(account: PlatformAccount): void {
    if (this.editingMetaAccount()) {
      this.closeMetaSettings(false);
    }
    const s = account.settings ?? {};
    this.dsTriggerAccountId = account.id;
    this.editingDiscordAccount.set(account);
    this.dsChannelType.set(typeof s['channelType'] === 'string' ? s['channelType'].trim() : '');
    this.dsDisplayName.set(account.displayName);
    this.dsUseEmbed.set(typeof s['useEmbed'] === 'boolean' ? s['useEmbed'] : true);
    this.dsEmbedColor.set(typeof s['embedColor'] === 'string' ? s['embedColor'] : '');
    this.dsAutoCrosspost.set(Boolean(s['autoCrosspost']));
    this.dsAutoThread.set(Boolean(s['autoThread']));
    this.dsThreadNameTemplate.set(
      typeof s['threadNameTemplate'] === 'string' ? s['threadNameTemplate'] : '',
    );
    this.dsCtaLabel.set(typeof s['ctaLabel'] === 'string' ? s['ctaLabel'] : '');
    this.dsAllowEveryoneMentions.set(Boolean(s['allowEveryoneMentions']));
    this.dsFormError.set('');
    this.dsFieldErrors.set({});
    afterNextRender(
      () => {
        const inputEl = globalThis.document?.getElementById('acc-ds-name');
        inputEl?.scrollIntoView?.({ block: 'nearest' });
        inputEl?.focus();
      },
      { injector: this.injector },
    );
  }

  protected closeDiscordSettings(restoreFocus = true): void {
    const returnAccountId = this.dsTriggerAccountId;
    this.dsTriggerAccountId = null;
    this.editingDiscordAccount.set(null);
    this.dsFormError.set('');
    this.dsFieldErrors.set({});
    if (restoreFocus && returnAccountId) {
      afterNextRender(
        () => {
          globalThis.document?.getElementById(`acc-ds-btn-${returnAccountId}`)?.focus();
        },
        { injector: this.injector },
      );
    }
  }

  protected onDiscordSettingsEscape(event: Event): void {
    if (this.dsSaving()) {
      return;
    }
    event.stopPropagation();
    this.closeDiscordSettings(true);
  }

  protected clearDsError(key: string): void {
    if (this.dsFieldErrors()[key]) {
      this.dsFieldErrors.update((all) => {
        const next = { ...all };
        delete next[key];
        return next;
      });
    }
  }

  protected async saveDiscordSettings(): Promise<void> {
    const account = this.editingDiscordAccount();
    if (!account || this.dsSaving()) {
      return;
    }
    const displayName = this.dsDisplayName().trim();
    const normalizedColor = normalizeDiscordEmbedColor(this.dsEmbedColor());
    const threadNameTemplate = this.dsThreadNameTemplate().trim();
    const ctaLabel = this.dsCtaLabel().trim();
    const errors: Record<string, string> = {};
    if (!displayName) {
      errors['displayName'] = 'Gib einen Anzeigenamen ein.';
    } else if (displayName.length > DISCORD_DISPLAY_NAME_MAX) {
      errors['displayName'] = `Maximal ${DISCORD_DISPLAY_NAME_MAX} Zeichen erlaubt.`;
    }
    if (normalizedColor === null) {
      errors['embedColor'] = 'Nutze das Hex-Format #RRGGBB.';
    }
    if (threadNameTemplate.length > DISCORD_THREAD_TEMPLATE_MAX) {
      errors['threadNameTemplate'] = `Maximal ${DISCORD_THREAD_TEMPLATE_MAX} Zeichen erlaubt.`;
    }
    if (ctaLabel.length > DISCORD_CTA_LABEL_MAX) {
      errors['ctaLabel'] = `Maximal ${DISCORD_CTA_LABEL_MAX} Zeichen erlaubt.`;
    }
    if (Object.keys(errors).length > 0) {
      this.dsFieldErrors.set(errors);
      this.dsFormError.set('');
      const firstInvalidId = errors['displayName']
        ? 'acc-ds-name'
        : errors['embedColor']
          ? 'acc-ds-color'
          : errors['threadNameTemplate']
            ? 'acc-ds-thread-tpl'
            : 'acc-ds-cta';
      globalThis.document?.getElementById(firstInvalidId)?.focus();
      return;
    }

    const patch: DiscordAccountSettingsPatch = {
      displayName,
      useEmbed: this.dsUseEmbed(),
      embedColor: normalizedColor ?? '',
      threadNameTemplate,
      ctaLabel,
      allowEveryoneMentions: this.dsAllowEveryoneMentions(),
    };
    if (this.dsChannelType() === 'announcement') {
      patch.autoCrosspost = this.dsAutoCrosspost();
    }
    if (this.dsChannelType() !== 'forum') {
      patch.autoThread = this.dsAutoThread();
    }

    this.dsFieldErrors.set({});
    this.dsFormError.set('');
    this.dsSaving.set(true);
    try {
      const updated = await this.api.updateDiscordAccountSettings(account.id, patch);
      this.toast.success(`Einstellungen für ${updated.displayName} gespeichert`);
      this.closeDiscordSettings();
      this.accounts.reload();
    } catch (e) {
      this.dsFormError.set(errorMessage(e));
    } finally {
      this.dsSaving.set(false);
    }
  }

  protected openMetaSettings(account: PlatformAccount): void {
    if (this.editingDiscordAccount()) {
      this.closeDiscordSettings(false);
    }
    const s = account.settings ?? {};
    this.metaTriggerAccountId = account.id;
    this.editingMetaAccount.set(account);
    this.metaDisplayName.set(account.displayName);
    this.metaImageUrl.set(typeof s['imageUrl'] === 'string' ? s['imageUrl'] : '');
    this.metaFormError.set('');
    this.metaFieldErrors.set({});
    afterNextRender(
      () => {
        const inputEl = globalThis.document?.getElementById('acc-meta-name');
        inputEl?.scrollIntoView?.({ block: 'nearest' });
        inputEl?.focus();
      },
      { injector: this.injector },
    );
  }

  protected closeMetaSettings(restoreFocus = true): void {
    const returnAccountId = this.metaTriggerAccountId;
    this.metaTriggerAccountId = null;
    this.editingMetaAccount.set(null);
    this.metaFormError.set('');
    this.metaFieldErrors.set({});
    if (restoreFocus && returnAccountId) {
      afterNextRender(
        () => {
          globalThis.document?.getElementById(`acc-meta-btn-${returnAccountId}`)?.focus();
        },
        { injector: this.injector },
      );
    }
  }

  protected onMetaSettingsEscape(event: Event): void {
    if (this.metaSaving()) {
      return;
    }
    event.stopPropagation();
    this.closeMetaSettings(true);
  }

  protected clearMetaError(key: string): void {
    if (this.metaFieldErrors()[key]) {
      this.metaFieldErrors.update((all) => {
        const next = { ...all };
        delete next[key];
        return next;
      });
    }
  }

  protected async saveMetaSettings(): Promise<void> {
    const account = this.editingMetaAccount();
    if (!account || this.metaSaving()) {
      return;
    }
    const displayName = this.metaDisplayName().trim();
    const imageUrl = this.metaImageUrl().trim();
    const errors: Record<string, string> = {};
    if (!displayName) {
      errors['displayName'] = 'Gib einen Anzeigenamen ein.';
    } else if (displayName.length > META_DISPLAY_NAME_MAX) {
      errors['displayName'] = `Maximal ${META_DISPLAY_NAME_MAX} Zeichen erlaubt.`;
    }
    if (imageUrl && !isHttpsUrl(imageUrl)) {
      errors['imageUrl'] = 'Gib eine Adresse mit https:// ein oder lass das Feld leer.';
    }
    if (Object.keys(errors).length > 0) {
      this.metaFieldErrors.set(errors);
      this.metaFormError.set('');
      const firstInvalidId = errors['displayName'] ? 'acc-meta-name' : 'acc-meta-image-url';
      globalThis.document?.getElementById(firstInvalidId)?.focus();
      return;
    }

    const patch: MetaAccountPatch = { displayName, imageUrl };
    this.metaFieldErrors.set({});
    this.metaFormError.set('');
    this.metaSaving.set(true);
    try {
      const updated = await this.api.patchMetaAccount(account.id, patch);
      this.accounts.update((list) =>
        list ? list.map((item) => (item.id === updated.id ? updated : item)) : list,
      );
      this.toast.success(`Einstellungen für ${updated.displayName} gespeichert`);
      this.closeMetaSettings();
    } catch (e) {
      this.metaFormError.set(errorMessage(e));
    } finally {
      this.metaSaving.set(false);
    }
  }

  protected setDiscordMode(mode: string): void {
    if (mode === 'bot' || mode === 'webhook') {
      this.discordMode.set(mode);
      if (mode === 'bot') {
        this.webhookUrl.set('');
      }
      this.formError.set('');
      this.fieldErrors.set({});
    }
  }

  protected setMetaMode(mode: string): void {
    if (mode === 'oneclick' || mode === 'manual') {
      this.metaMode.set(mode);
      this.formError.set('');
      this.fieldErrors.set({});
    }
  }

  protected onDiscordBotConnected(accounts: PlatformAccount[]): void {
    if (accounts.length > 0) {
      this.accounts.reload();
    }
  }

  protected onIgAccountsConnected(accounts: PlatformAccount[]): void {
    if (accounts.length > 0) {
      this.accounts.reload();
    }
  }

  protected clearIgDiscovery(): void {
    this.igDiscoveryToken.set(null);
  }

  protected selectPlatform(id: string): void {
    this.preferredPlatform.set(null);
    this.selectedPlatformId.set(id);
    this.webhookUrl.set('');
    this.identifier.set('');
    this.appPassword.set('');
    this.settings.set({});
    this.formError.set('');
    this.fieldErrors.set({});
  }

  protected clearFieldError(key: string): void {
    if (this.fieldErrors()[key]) {
      this.fieldErrors.update((all) => {
        const next = { ...all };
        delete next[key];
        return next;
      });
    }
  }

  protected setting(s: SetupSetting): string {
    return this.settings()[s.key] ?? (s.kind === 'select' ? (s.options?.[0]?.value ?? '') : '');
  }

  protected setSetting(key: string, value: string): void {
    this.settings.update((all) => ({ ...all, [key]: value }));
    this.clearFieldError(key);
  }

  protected clientInfo(platform: string): OAuthClientInfo | null {
    const c = resourceValue(this.clients)?.[platform];
    return c && c !== LOAD_FAILED ? c : null;
  }

  protected clientSaved(platform: string, info: OAuthClientInfo): void {
    this.clients.update((all) => ({ ...(all ?? {}), [platform]: info }));
  }

  /** Non-empty settings of the selected platform, trimmed. Returns an error message for missing or invalid values. */
  private collectSettings(): { settings: Record<string, string>; field?: string; error?: string } {
    const settings: Record<string, string> = {};
    for (const s of this.setup().settings) {
      const v = this.setting(s).trim();
      if (!v) {
        if (s.required) {
          return { settings, field: s.key, error: `Fülle „${s.label}“ aus.` };
        }
        continue;
      }
      if (s.kind === 'url' && !isHttpsUrl(v)) {
        return {
          settings,
          field: s.key,
          error: `Gib bei „${s.label}“ eine Adresse mit https:// ein.`,
        };
      }
      settings[s.key] = v;
    }
    return { settings };
  }

  protected async connect(): Promise<void> {
    if (this.busy()) {
      return;
    }
    const p = this.selected();
    const displayName = this.displayName().trim();
    if (!p) {
      this.fieldErrors.set({ platform: 'Wähle eine Plattform.' });
      this.formError.set('');
      return;
    }
    const { settings, field, error } = this.collectSettings();
    if (error && field) {
      this.fieldErrors.set({ [field]: error });
      this.formError.set('');
      return;
    }
    const errors: Record<string, string> = {};
    if (p.auth === 'webhook') {
      if (!displayName) {
        errors['displayName'] = 'Gib einen Anzeigenamen ein.';
      }
      if (!isHttpsUrl(this.webhookUrl().trim())) {
        errors['webhookUrl'] = 'Gib die Webhook-Adresse mit https:// ein.';
      }
    } else if (p.auth === 'app-password') {
      if (!this.identifier().trim()) {
        errors['identifier'] = 'Gib den Handle des Kontos ein.';
      }
      if (!this.appPassword().trim()) {
        errors['appPassword'] = 'Gib ein App-Passwort ein.';
      }
    }
    if (Object.keys(errors).length > 0) {
      this.fieldErrors.set(errors);
      this.formError.set('');
      return;
    }
    this.fieldErrors.set({});
    this.formError.set('');
    this.busy.set(true);
    try {
      if (p.auth === 'oauth') {
        const { authorizeUrl } = await this.api.startOAuth(p.id, { displayName, settings });
        if (!isSafeOAuthUrl(authorizeUrl)) {
          this.formError.set('Die Weiterleitungs-URL des Anbieters ist ungültig oder unsicher.');
          return;
        }
        globalThis.location.assign(authorizeUrl);
        return;
      }
      const account =
        p.auth === 'app-password'
          ? await this.api.createAppPasswordAccount({
              platform: p.id,
              displayName,
              settings,
              credentials: {
                identifier: this.identifier().trim(),
                appPassword: this.appPassword().trim(),
              },
            })
          : await this.api.createWebhookAccount({
              platform: p.id,
              displayName,
              settings,
              credentials: { webhookUrl: this.webhookUrl().trim() },
            });
      this.toast.success(`Konto ${account.displayName} verbunden`);
      this.displayName.set('');
      this.webhookUrl.set('');
      this.identifier.set('');
      this.appPassword.set('');
      this.settings.set({});
      this.fieldErrors.set({});
      this.accounts.reload();
    } catch (e) {
      this.formError.set(errorMessage(e));
    } finally {
      this.busy.set(false);
    }
  }

  protected async test(account: PlatformAccount): Promise<void> {
    if (this.testing().has(account.id)) {
      return;
    }
    this.testing.update((prev) => {
      const next = new Set(prev);
      next.add(account.id);
      return next;
    });
    try {
      const result = await this.api.testAccount(account.id);
      if (result.ok) {
        this.toast.success(result.message || `Konto ${account.displayName} funktioniert`);
      } else {
        this.toast.error(result.message || `Konto ${account.displayName} antwortet nicht`);
      }
      this.accounts.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.testing.update((prev) => {
        const next = new Set(prev);
        next.delete(account.id);
        return next;
      });
    }
  }

  protected remove(account: PlatformAccount): void {
    this.dialog
      .confirm({
        title: `Konto ${account.displayName} trennen?`,
        body:
          'Die gespeicherten Zugangsdaten werden gelöscht. Freigegebene und fehlgeschlagene Entwürfe dieses Kontos verlieren ihre Freigabe und gehen ohne Konto zurück in die Prüfung. ' +
          'Sind für dieses Konto noch Posts geplant, lässt es sich nicht trennen: Nimm sie zuerst unter Termine aus der Planung. Ein Konto, über das schon veröffentlicht wurde, lässt sich nicht trennen.',
        confirmLabel: 'Konto trennen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          await this.api.deleteAccount(account.id);
          if (this.editingDiscordAccount()?.id === account.id) {
            this.closeDiscordSettings(false);
          }
          if (this.editingMetaAccount()?.id === account.id) {
            this.closeMetaSettings(false);
          }
          this.toast.success(`Konto ${account.displayName} getrennt`);
          this.accounts.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
