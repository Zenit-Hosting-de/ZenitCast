import {
  Component,
  ElementRef,
  computed,
  inject,
  input,
  linkedSignal,
  output,
  signal,
  viewChildren,
} from '@angular/core';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZField,
  ZInput,
  ZSelect,
  ZStepper,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { OAuthClientInfo, PlatformAccount, PlatformInfo } from '../core/models';
import {
  AUTH_LABELS,
  PlatformSetup,
  SetupSetting,
  guideRef,
  platformFeatureTags,
  platformSetup,
} from './account-setup';
import { OAuthClientForm, browserOrigin, redirectWarning } from './oauth-client-form';

/** Sentinel indicating an OAuth app status could not be loaded (distinct from missing). */
export const OAUTH_LOAD_FAILED = 'load-failed';

type ReadinessState = 'ready' | 'needs-client' | 'unknown' | 'direct';

/** Guided 3-step assistant for connecting a platform account with inline OAuth app setup. */
@Component({
  selector: 'app-account-wizard',
  imports: [
    OAuthClientForm,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZField,
    ZInput,
    ZSelect,
    ZStepper,
  ],
  template: `
    <div class="app-content">
      <z-stepper
        [steps]="['Plattform wählen', 'Vorbereitung & App', '1-Klick verbinden']"
        [current]="step() - 1"
      />

      @if (step() === 1) {
        <p class="app-text">
          Wähle die Plattform aus, für die du ein neues Konto verbinden möchtest.
        </p>
        <div class="app-platform-grid" role="list">
          @for (p of platforms(); track p.id) {
            <div role="listitem">
              <button
                #platformCard
                type="button"
                class="app-platform-card"
                [class.app-platform-card--selected]="p.id === platform()"
                [attr.aria-pressed]="p.id === platform()"
                [attr.data-platform]="p.id"
                (click)="choosePlatform(p.id)"
              >
                <div class="app-platform-card__head">
                  <span class="app-platform-card__title">{{ p.displayName }}</span>
                  @switch (readiness(p)) {
                    @case ('ready') {
                      <z-badge status="success" dot>Bereit</z-badge>
                    }
                    @case ('needs-client') {
                      <z-badge status="warning" dot>OAuth-App nötig</z-badge>
                    }
                    @case ('unknown') {
                      <z-badge status="neutral" dot>Nicht geladen</z-badge>
                    }
                    @default {
                      <z-badge status="info" dot>Direkt verbindbar</z-badge>
                    }
                  }
                </div>
                <div class="app-platform-card__meta">
                  <z-badge>{{ authLabel(p) }}</z-badge>
                  @for (tag of featureTags(p); track tag) {
                    <z-badge>{{ tag }}</z-badge>
                  }
                </div>
                <span class="body-sm z-muted">{{ setupFor(p).portalHint }}</span>
              </button>
            </div>
          }
        </div>
        @if (selected(); as p) {
          <div class="app-wizard-actions">
            <span class="body-sm z-muted">Ausgewählt: {{ p.displayName }}</span>
            <button zBtn="secondary" type="button" (click)="goToStep(2)">
              Weiter mit {{ p.displayName }}
            </button>
          </div>
        }
      } @else if (step() === 2 && selected(); as p) {
        <div class="app-wizard-head">
          <h3 class="app-subheading">Schritt 2: {{ p.displayName }} vorbereiten</h3>
          <div class="app-inline-badges">
            <z-badge>{{ authLabel(p) }}</z-badge>
            @for (tag of featureTags(p); track tag) {
              <z-badge>{{ tag }}</z-badge>
            }
          </div>
        </div>
        <p class="app-text">{{ setup().intro }}</p>
        @if (setup().checklist.length > 0) {
          <ol class="app-checklist">
            @for (item of setup().checklist; track item) {
              <li>{{ item }}</li>
            }
          </ol>
        }
        <p class="app-text z-muted">
          Anleitung: <span class="z-mono">{{ guide() }}</span>
        </p>

        @if (p.auth === 'oauth' && setup().needsClient) {
          @if (clientUnknown()) {
            <z-alert status="warning" title="OAuth-App nicht geladen" icon="warning">
              Ob eine {{ p.displayName }}-App hinterlegt ist, ließ sich nicht laden.
              <button
                zAlertAction
                zBtn="secondary"
                size="sm"
                type="button"
                (click)="retryClients.emit()"
              >
                Erneut versuchen
              </button>
            </z-alert>
          } @else if (clientMissing()) {
            <z-alert status="warning" title="OAuth-App nötig" icon="warning">
              Hinterlege Client-ID und Client-Secret deiner {{ p.displayName }}-App direkt hier, um
              anschließend mit 1 Klick zu verbinden.
            </z-alert>
            <app-oauth-client-form
              idPrefix="wizard-oauth"
              [platform]="p"
              [client]="selectedClientInfo()"
              [loadFailed]="false"
              (saved)="onClientSaved(p.id, $event)"
            />
          } @else {
            <z-alert status="success" title="OAuth-App bereit" icon="check_circle">
              Deine {{ p.displayName }}-App ist eingerichtet. Du kannst direkt im nächsten Schritt
              mit 1 Klick verbinden.
              <button
                zAlertAction
                zBtn="ghost"
                size="sm"
                type="button"
                (click)="editingClient.set(!editingClient())"
              >
                {{ editingClient() ? 'Formular schließen' : 'OAuth-App anpassen' }}
              </button>
            </z-alert>
            @if (redirectHint(); as hint) {
              <z-alert status="warning" title="Prüfe die Redirect-URL" icon="warning">
                {{ hint }}
              </z-alert>
            }
            @if (editingClient()) {
              <app-oauth-client-form
                idPrefix="wizard-oauth"
                [platform]="p"
                [client]="selectedClientInfo()"
                [loadFailed]="false"
                (saved)="onClientSaved(p.id, $event)"
              />
            }
          }
        } @else {
          <z-alert status="info" title="Direkt verbindbar" icon="info">
            Für {{ p.displayName }} ist keine separate OAuth-App nötig.
          </z-alert>
        }

        <div class="app-wizard-actions">
          <button zBtn="ghost" type="button" (click)="goToStep(1)">Zurück zur Plattformwahl</button>
          <button
            [zBtn]="clientMissing() ? 'secondary' : 'primary'"
            type="button"
            (click)="goToStep(3)"
          >
            Weiter zu Schritt 3
          </button>
        </div>
      } @else if (selected(); as p) {
        <div class="app-wizard-head">
          <h3 class="app-subheading">Schritt 3: Mit {{ p.displayName }} verbinden</h3>
          <div class="app-inline-badges">
            <z-badge>{{ authLabel(p) }}</z-badge>
            @if (readiness(p) === 'ready') {
              <z-badge status="success" dot>OAuth-App bereit</z-badge>
            } @else if (readiness(p) === 'needs-client') {
              <z-badge status="warning" dot>OAuth-App nötig</z-badge>
            }
          </div>
        </div>

        @if (p.auth === 'oauth' && setup().needsClient && clientMissing()) {
          <z-alert status="warning" title="OAuth-App fehlt" icon="warning">
            Hinterlege zuerst Client-ID und Client-Secret deiner {{ p.displayName }}-App in Schritt
            2 oder unter „OAuth-Apps“.
            <button zAlertAction zBtn="secondary" size="sm" type="button" (click)="goToStep(2)">
              Zurück zu Schritt 2
            </button>
          </z-alert>
        } @else if (p.auth === 'oauth' && setup().needsClient && clientUnknown()) {
          <z-alert status="warning" title="OAuth-App nicht geladen" icon="warning">
            Ob eine {{ p.displayName }}-App hinterlegt ist, ließ sich nicht laden.
            <button
              zAlertAction
              zBtn="secondary"
              size="sm"
              type="button"
              (click)="retryClients.emit()"
            >
              Erneut versuchen
            </button>
          </z-alert>
        } @else if (p.auth === 'oauth' && redirectHint(); as hint) {
          <z-alert status="warning" title="Prüfe die Redirect-URL" icon="warning">
            {{ hint }}
          </z-alert>
        }

        <form class="app-form" novalidate (submit)="$event.preventDefault(); connect()">
          <z-field
            [label]="p.auth === 'webhook' ? 'Anzeigename' : 'Anzeigename (optional)'"
            for="acc-name"
            [hint]="
              p.auth === 'webhook'
                ? 'Zum Beispiel der Kanal.'
                : 'Leer lassen, um den Namen des Kontos zu übernehmen.'
            "
          >
            <input
              zInput
              id="acc-name"
              [value]="displayName()"
              (input)="displayName.set($any($event.target).value)"
            />
          </z-field>
          @if (p.auth === 'webhook') {
            <z-field
              label="Webhook-Adresse"
              for="acc-webhook"
              hint="Wird verschlüsselt gespeichert und nie wieder angezeigt."
            >
              <input
                zInput
                mono
                id="acc-webhook"
                type="url"
                autocomplete="off"
                [value]="webhookUrl()"
                (input)="webhookUrl.set($any($event.target).value)"
              />
            </z-field>
          } @else if (p.auth === 'app-password') {
            <z-field label="Handle" for="acc-identifier" hint="Zum Beispiel name.bsky.social.">
              <input
                zInput
                mono
                id="acc-identifier"
                autocomplete="username"
                [value]="identifier()"
                (input)="identifier.set($any($event.target).value)"
              />
            </z-field>
            <z-field
              label="App-Passwort"
              for="acc-app-password"
              hint="Nicht dein Hauptpasswort. Wird verschlüsselt gespeichert und nie wieder angezeigt."
            >
              <input
                zInput
                mono
                id="acc-app-password"
                type="password"
                autocomplete="new-password"
                [value]="appPassword()"
                (input)="appPassword.set($any($event.target).value)"
              />
            </z-field>
          }
          @for (s of setup().settings; track s.key) {
            <z-field [label]="s.label" [for]="'acc-set-' + s.key" [hint]="s.hint">
              @if (s.kind === 'select') {
                <z-select>
                  <select
                    [id]="'acc-set-' + s.key"
                    [value]="setting(s)"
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
                  [value]="setting(s)"
                  (input)="setSetting(s.key, $any($event.target).value)"
                />
              }
            </z-field>
          }
          @if (formError()) {
            <span class="z-field__error" role="alert">{{ formError() }}</span>
          }
          <div class="app-wizard-actions">
            <button zBtn="ghost" type="button" (click)="goToStep(2)">Zurück</button>
            <button zBtn="primary" type="submit" [loading]="busy()">
              {{ p.auth === 'oauth' ? 'Mit ' + p.displayName + ' verbinden' : 'Konto verbinden' }}
            </button>
          </div>
        </form>
      }
    </div>
  `,
})
export class AccountWizard {
  private readonly api = inject(Api);
  private readonly toast = inject(ZToast);

  readonly platforms = input.required<PlatformInfo[]>();
  readonly clients = input<Record<string, OAuthClientInfo | typeof OAUTH_LOAD_FAILED> | undefined>(
    undefined,
  );
  readonly connected = output<PlatformAccount>();
  readonly clientSaved = output<{ platform: string; info: OAuthClientInfo }>();
  readonly retryClients = output<void>();

  private readonly platformCards = viewChildren<ElementRef<HTMLButtonElement>>('platformCard');

  protected readonly step = signal<1 | 2 | 3>(1);
  protected readonly editingClient = signal(false);
  protected readonly busy = signal(false);
  protected readonly formError = signal('');
  protected readonly displayName = signal('');
  protected readonly webhookUrl = signal('');
  protected readonly identifier = signal('');
  protected readonly appPassword = signal('');
  protected readonly settings = signal<Record<string, string>>({});

  /** Selected platform, defaulting to the first available platform. */
  protected readonly platform = linkedSignal(() => this.platforms()[0]?.id ?? '');
  protected readonly selected = computed(() =>
    this.platforms().find((p) => p.id === this.platform()),
  );
  protected readonly setup = computed(() => {
    const p = this.selected();
    return platformSetup(p?.id ?? '', p?.auth ?? 'webhook');
  });
  protected readonly guide = computed(() => guideRef(this.setup()));

  private readonly selectedClient = computed(() => {
    const p = this.selected();
    return p ? this.clients()?.[p.id] : undefined;
  });
  protected readonly clientMissing = computed(() => {
    const c = this.selectedClient();
    return c !== undefined && c !== OAUTH_LOAD_FAILED && !c.configured;
  });
  protected readonly clientUnknown = computed(() => this.selectedClient() === OAUTH_LOAD_FAILED);
  protected readonly redirectHint = computed(() => {
    const c = this.selectedClient();
    return c && c !== OAUTH_LOAD_FAILED && c.redirectUri
      ? redirectWarning(c.redirectUri, browserOrigin())
      : '';
  });

  /** Resets to Step 1 and moves focus to the first platform card. */
  focusStepOne(): void {
    this.step.set(1);
    this.formError.set('');
    this.editingClient.set(false);
    queueMicrotask(() => {
      const first = this.platformCards()[0]?.nativeElement;
      first?.scrollIntoView?.({ block: 'center' });
      first?.focus();
    });
  }

  protected authLabel(p: PlatformInfo): string {
    return AUTH_LABELS[p.auth] ?? p.auth;
  }

  protected setupFor(p: PlatformInfo): PlatformSetup {
    return platformSetup(p.id, p.auth);
  }

  protected featureTags(p: PlatformInfo): string[] {
    return platformFeatureTags(p, this.setupFor(p));
  }

  protected readiness(p: PlatformInfo): ReadinessState {
    if (p.auth !== 'oauth' || !this.setupFor(p).needsClient) {
      return 'direct';
    }
    const client = this.clients()?.[p.id];
    if (client === OAUTH_LOAD_FAILED) {
      return 'unknown';
    }
    if (client?.configured) {
      return 'ready';
    }
    return 'needs-client';
  }

  protected selectedClientInfo(): OAuthClientInfo | null {
    const c = this.selectedClient();
    return c && c !== OAUTH_LOAD_FAILED ? c : null;
  }

  protected choosePlatform(id: string): void {
    if (this.platform() !== id) {
      this.platform.set(id);
      this.settings.set({});
    }
    this.formError.set('');
    this.editingClient.set(false);
    this.step.set(2);
  }

  protected goToStep(next: 1 | 2 | 3): void {
    this.formError.set('');
    this.step.set(next);
  }

  protected onClientSaved(platform: string, info: OAuthClientInfo): void {
    this.editingClient.set(false);
    this.clientSaved.emit({ platform, info });
  }

  protected setting(s: SetupSetting): string {
    return this.settings()[s.key] ?? (s.kind === 'select' ? (s.options?.[0]?.value ?? '') : '');
  }

  protected setSetting(key: string, value: string): void {
    this.settings.update((all) => ({ ...all, [key]: value }));
  }

  /** Non-empty settings of the selected platform, trimmed. Returns an error message for missing or invalid values. */
  private collectSettings(): { settings: Record<string, string>; error?: string } {
    const settings: Record<string, string> = {};
    for (const s of this.setup().settings) {
      const v = this.setting(s).trim();
      if (!v) {
        if (s.required) {
          return { settings, error: `Fülle „${s.label}“ aus.` };
        }
        continue;
      }
      if (s.kind === 'url' && !/^https:\/\/\S+$/.test(v)) {
        return { settings, error: `Gib bei „${s.label}“ eine Adresse mit https:// ein.` };
      }
      settings[s.key] = v;
    }
    return { settings };
  }

  protected async connect(): Promise<void> {
    const p = this.selected();
    const displayName = this.displayName().trim();
    if (!p) {
      this.formError.set('Wähle eine Plattform.');
      return;
    }
    const { settings, error } = this.collectSettings();
    if (error) {
      this.formError.set(error);
      return;
    }
    let invalid = '';
    if (p.auth === 'webhook') {
      if (!displayName) {
        invalid = 'Gib einen Anzeigenamen ein.';
      } else if (!/^https:\/\//.test(this.webhookUrl().trim())) {
        invalid = 'Gib die Webhook-Adresse mit https:// ein.';
      }
    } else if (p.auth === 'app-password') {
      if (!this.identifier().trim()) {
        invalid = 'Gib den Handle des Kontos ein.';
      } else if (!this.appPassword().trim()) {
        invalid = 'Gib ein App-Passwort ein.';
      }
    }
    if (invalid) {
      this.formError.set(invalid);
      return;
    }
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
      this.step.set(1);
      this.connected.emit(account);
    } catch (e) {
      this.formError.set(errorMessage(e));
    } finally {
      this.busy.set(false);
    }
  }
}
