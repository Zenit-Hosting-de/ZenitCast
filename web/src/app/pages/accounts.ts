import {
  Component,
  OnInit,
  computed,
  inject,
  input,
  linkedSignal,
  resource,
  signal,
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
  OAuthClientInfo,
  PlatformAccount,
  PlatformInfo,
} from '../core/models';
import { Session } from '../core/session';
import { DiscordBotWizard } from '../shared/discord-bot-wizard';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';
import {
  AUTH_LABELS,
  DISCORD_CONNECT_MODES,
  DiscordConnectMode,
  SetupSetting,
  discordAccountMeta,
  guideRef,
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

/** Platform accounts: connect via webhook, app password or OAuth; OAuth apps; test and disconnect. */

@Component({
  selector: 'app-accounts-page',
  imports: [
    DiscordBotWizard,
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
      }
      .acc-toggle-hint {
        color: var(--text-muted);
        font-size: 0.875rem;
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
            <table zTable>
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Plattform</th>
                  <th>Status</th>
                  <th>Läuft ab</th>
                  <th><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (a of resourceValue(accounts) ?? []; track a.id) {
                  <tr>
                    <td>
                      <div>{{ a.displayName }}</div>
                      @if (a.platform === 'discord') {
                        @let meta = discordMeta(a);
                        <div class="app-row">
                          <z-badge [status]="meta.isBot ? 'info' : 'neutral'">
                            {{ meta.label }}
                          </z-badge>
                          @if (meta.detail) {
                            <span class="z-muted">{{ meta.detail }}</span>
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
                        <div class="app-actions">
                          @if (isDiscordBotAccount(a)) {
                            <button
                              zBtn="secondary"
                              size="sm"
                              type="button"
                              [attr.aria-label]="'Einstellungen für ' + a.displayName + ' bearbeiten'"
                              [attr.aria-expanded]="editingDiscordAccount()?.id === a.id"
                              (click)="openDiscordSettings(a)"
                            >
                              Einstellungen
                            </button>
                          }
                          <button
                            zBtn="secondary"
                            size="sm"
                            type="button"
                            [attr.aria-label]="'Konto ' + a.displayName + ' testen'"
                            [loading]="testing() === a.id"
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
          [title]="'Einstellungen: ' + editAcc.displayName"
          headingLevel="2"
          data-testid="discord-settings-panel"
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
                maxlength="200"
                [invalid]="!!dsFieldErrors()['displayName']"
                [value]="dsDisplayName()"
                (input)="dsDisplayName.set($any($event.target).value); clearDsError('displayName')"
              />
            </z-field>

            <div class="acc-toggle-row">
              <div class="acc-toggle-label">
                <span id="acc-ds-embed-label">Rich Embed</span>
                <span class="acc-toggle-hint">
                  Sendet Beiträge als formatierte Karte mit Titel, Bild und Footer.
                </span>
              </div>
              <z-toggle
                ariaLabelledby="acc-ds-embed-label"
                [checked]="dsUseEmbed()"
                (checkedChange)="dsUseEmbed.set($event)"
              />
            </div>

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
                [invalid]="!!dsFieldErrors()['embedColor']"
                [value]="dsEmbedColor()"
                (input)="dsEmbedColor.set($any($event.target).value); clearDsError('embedColor')"
              />
            </z-field>

            @if (dsChannelType() === 'announcement') {
              <div class="acc-toggle-row">
                <div class="acc-toggle-label">
                  <span id="acc-ds-crosspost-label">Auto-Crosspost</span>
                  <span class="acc-toggle-hint">
                    Veröffentlicht Beiträge in Announcement-Kanälen automatisch an Follower-Server.
                  </span>
                </div>
                <z-toggle
                  ariaLabelledby="acc-ds-crosspost-label"
                  [checked]="dsAutoCrosspost()"
                  (checkedChange)="dsAutoCrosspost.set($event)"
                />
              </div>
            }

            @if (dsChannelType() !== 'forum') {
              <div class="acc-toggle-row">
                <div class="acc-toggle-label">
                  <span id="acc-ds-thread-label">Auto-Thread</span>
                  <span class="acc-toggle-hint">
                    Eröffnet unter jedem Post automatisch einen Diskussions-Thread.
                  </span>
                </div>
                <z-toggle
                  ariaLabelledby="acc-ds-thread-label"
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
                  maxlength="100"
                  [invalid]="!!dsFieldErrors()['threadNameTemplate']"
                  [value]="dsThreadNameTemplate()"
                  (input)="
                    dsThreadNameTemplate.set($any($event.target).value);
                    clearDsError('threadNameTemplate')
                  "
                />
              </z-field>

              <z-field
                label="CTA-Button-Text (optional)"
                for="acc-ds-cta"
                hint="Erscheint als Link-Button, wenn der Post eine URL enthält."
                [error]="dsFieldErrors()['ctaLabel'] ?? ''"
              >
                <input
                  zInput
                  id="acc-ds-cta"
                  maxlength="80"
                  [invalid]="!!dsFieldErrors()['ctaLabel']"
                  [value]="dsCtaLabel()"
                  (input)="dsCtaLabel.set($any($event.target).value); clearDsError('ctaLabel')"
                />
              </z-field>
            </div>

            <div class="acc-toggle-row">
              <div class="acc-toggle-label">
                <span id="acc-ds-everyone-label">Erlaube &#64;everyone/&#64;here</span>
                <span class="acc-toggle-hint">
                  Standardmäßig deaktiviert zum Schutz vor ungewollten Massen-Pings.
                </span>
              </div>
              <z-toggle
                ariaLabelledby="acc-ds-everyone-label"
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
                  [value]="platform()"
                  [attr.aria-invalid]="fieldErrors()['platform'] ? 'true' : null"
                  (change)="selectPlatform($any($event.target).value)"
                >
                  @for (p of resourceValue(platforms) ?? []; track p.id) {
                    <option [value]="p.id" [selected]="p.id === platform()">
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
              }
              @if (p.id === 'discord' && discordMode() === 'bot') {
                <app-discord-bot-wizard
                  [isAdmin]="isAdmin()"
                  (connected)="onDiscordBotConnected($event)"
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

      @if (clientPlatforms().length > 0) {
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
              @for (p of clientPlatforms(); track p.id) {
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
    }
  `,
})
export class AccountsPage implements OnInit {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);
  private readonly router = inject(Router);
  private readonly route = inject(ActivatedRoute);

  /** Query parameters set by the OAuth callback redirect; read once, then removed from the URL. */
  readonly error = input<string>();
  readonly connected = input<string>();

  protected readonly resourceValue = resourceValue;
  protected readonly discordModes = DISCORD_CONNECT_MODES;
  protected readonly discordMode = signal<DiscordConnectMode>('bot');
  protected readonly callbackError = signal('');
  protected readonly isAdmin = this.session.isAdmin;
  protected readonly testing = signal<string | null>(null);
  protected readonly editingDiscordAccount = signal<PlatformAccount | null>(null);
  protected readonly dsChannelType = signal('');
  protected readonly dsDisplayName = signal('');
  protected readonly dsUseEmbed = signal(true);
  protected readonly dsEmbedColor = signal('');
  protected readonly dsAutoCrosspost = signal(false);
  protected readonly dsAutoThread = signal(false);
  protected readonly dsThreadNameTemplate = signal('');
  protected readonly dsCtaLabel = signal('');
  protected readonly dsAllowEveryoneMentions = signal(false);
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

  /** Selected platform, defaulting to the first one. */
  protected readonly platform = linkedSignal(() => resourceValue(this.platforms)?.[0]?.id ?? '');
  protected readonly selected = computed(() =>
    resourceValue(this.platforms)?.find((p) => p.id === this.platform()),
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

  ngOnInit(): void {
    const error = this.error();
    const connected = this.connected();
    if (error) {
      this.callbackError.set(error);
    }
    if (connected) {
      this.toast.success(`Konto bei ${platformName(connected)} verbunden`);
    }
    if (error !== undefined || connected !== undefined) {
      void this.router.navigate([], { relativeTo: this.route, queryParams: {}, replaceUrl: true });
    }
  }

  /** Moves the focus to the platform picker of "Konto verbinden". */
  protected pickPlatform(): void {
    const select = globalThis.document?.getElementById('acc-platform');
    select?.scrollIntoView?.({ block: 'center' });
    select?.focus();
  }

  protected authLabel(p: PlatformInfo): string {
    return AUTH_LABELS[p.auth] ?? p.auth;
  }

  protected discordMeta(account: PlatformAccount) {
    return discordAccountMeta(account.settings);
  }

  protected isDiscordBotAccount(account: PlatformAccount): boolean {
    if (account.platform !== 'discord') {
      return false;
    }
    const channelId = account.settings?.['channelId'];
    return typeof channelId === 'string' && channelId.trim().length > 0;
  }

  protected openDiscordSettings(account: PlatformAccount): void {
    const s = account.settings ?? {};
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
  }

  protected closeDiscordSettings(): void {
    this.editingDiscordAccount.set(null);
    this.dsFormError.set('');
    this.dsFieldErrors.set({});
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
    const embedColor = this.dsEmbedColor().trim();
    const threadNameTemplate = this.dsThreadNameTemplate().trim();
    const ctaLabel = this.dsCtaLabel().trim();
    const errors: Record<string, string> = {};
    if (!displayName) {
      errors['displayName'] = 'Gib einen Anzeigenamen ein.';
    } else if (displayName.length > 200) {
      errors['displayName'] = 'Maximal 200 Zeichen erlaubt.';
    }
    if (embedColor && !/^#?[0-9a-fA-F]{6}$/.test(embedColor)) {
      errors['embedColor'] = 'Nutze das Hex-Format #RRGGBB.';
    }
    if (threadNameTemplate.length > 100) {
      errors['threadNameTemplate'] = 'Maximal 100 Zeichen erlaubt.';
    }
    if (ctaLabel.length > 80) {
      errors['ctaLabel'] = 'Maximal 80 Zeichen erlaubt.';
    }
    if (Object.keys(errors).length > 0) {
      this.dsFieldErrors.set(errors);
      this.dsFormError.set('');
      return;
    }

    const patch: DiscordAccountSettingsPatch = {
      displayName,
      useEmbed: this.dsUseEmbed(),
      embedColor,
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

  protected setDiscordMode(mode: string): void {
    if (mode === 'bot' || mode === 'webhook') {
      this.discordMode.set(mode);
      this.formError.set('');
      this.fieldErrors.set({});
    }
  }

  protected onDiscordBotConnected(accounts: PlatformAccount[]): void {
    if (accounts.length > 0) {
      this.accounts.reload();
    }
  }

  protected selectPlatform(id: string): void {
    this.platform.set(id);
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
      } else if (!isHttpsUrl(this.webhookUrl().trim())) {
        errors['webhookUrl'] = 'Gib die Webhook-Adresse mit https:// ein.';
      }
    } else if (p.auth === 'app-password') {
      if (!this.identifier().trim()) {
        errors['identifier'] = 'Gib den Handle des Kontos ein.';
      } else if (!this.appPassword().trim()) {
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
    this.testing.set(account.id);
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
      this.testing.set(null);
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
            this.closeDiscordSettings();
          }
          this.toast.success(`Konto ${account.displayName} getrennt`);
          this.accounts.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
