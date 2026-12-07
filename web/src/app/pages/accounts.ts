import { Component, computed, inject, input, linkedSignal, resource, signal } from '@angular/core';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZEmptyState,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { accountStatus, formatDateTime, platformName } from '../core/format';
import { PlatformAccount } from '../core/models';
import { Session } from '../core/session';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

/** Platform accounts: connect via webhook or OAuth, status, expiry. */
@Component({
  selector: 'app-accounts-page',
  imports: [
    LoadError,
    Loading,
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyState,
    ZField,
    ZInput,
    ZPageHeader,
    ZPanel,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header title="Konten" sub="Plattform-Konten, auf denen ZenitCast veröffentlicht." />
    @if (error()) {
      <z-alert role="alert" status="danger" title="Das Konto ist nicht verbunden" icon="error">
        {{ error() }} Versuche es erneut oder prüfe die OAuth-Einstellungen der Plattform.
      </z-alert>
    } @else if (connected()) {
      <z-alert status="success" title="Konto verbunden" icon="check_circle">
        Das Konto steht jetzt für Posts bereit.
      </z-alert>
    }
    @if (accounts.error()) {
      <app-load-error [error]="accounts.error()" (retry)="accounts.reload()" />
    } @else if (accounts.isLoading() && !accounts.hasValue()) {
      <app-loading label="Konten werden geladen" />
    } @else {
      <z-panel title="Verbundene Konten" headingLevel="2" flush>
        @if ((accounts.value() ?? []).length === 0) {
          <z-empty-state title="Noch kein Konto verbunden">
            Verbinde einen Discord-Webhook oder ein Mastodon-Konto.
          </z-empty-state>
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
                @for (a of accounts.value(); track a.id) {
                  <tr>
                    <td>{{ a.displayName }}</td>
                    <td>{{ platformLabel(a.platform) }}</td>
                    <td>
                      <z-badge [status]="status(a.status).badge" dot>{{ status(a.status).label }}</z-badge>
                    </td>
                    <td class="z-mono">{{ a.tokenExpiresAt ? date(a.tokenExpiresAt) : 'kein Ablauf' }}</td>
                    <td>
                      @if (isAdmin()) {
                        <div class="app-actions">
                          <button zBtn="secondary" size="sm" type="button" [loading]="testing() === a.id" (click)="test(a)">
                            Testen
                          </button>
                          <button zBtn="ghost" size="sm" type="button" (click)="remove(a)">Trennen</button>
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
    }

    @if (isAdmin()) {
      <z-panel title="Konto verbinden" headingLevel="2">
        <form class="app-form" novalidate (submit)="$event.preventDefault(); connect()">
          <z-field label="Plattform" for="acc-platform">
            <z-select>
              <select id="acc-platform" [value]="platform()" (change)="platform.set($any($event.target).value)">
                @for (p of platforms.value() ?? []; track p.id) {
                  <option [value]="p.id">{{ p.displayName }} ({{ p.auth === 'oauth' ? 'OAuth' : 'Webhook' }})</option>
                }
              </select>
            </z-select>
          </z-field>
          <z-field label="Anzeigename" for="acc-name" hint="Zum Beispiel der Kanal oder das Profil.">
            <input zInput id="acc-name" [value]="displayName()" (input)="displayName.set($any($event.target).value)" />
          </z-field>
          @if (authType() === 'webhook') {
            <z-field label="Webhook-Adresse" for="acc-webhook" hint="Wird verschlüsselt gespeichert und nie wieder angezeigt.">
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
          } @else if (authType() === 'oauth') {
            <z-field label="Instanz-Adresse" for="acc-instance" hint="Zum Beispiel https://mastodon.social. Danach meldest du dich dort an.">
              <input
                zInput
                mono
                id="acc-instance"
                type="url"
                [value]="instanceUrl()"
                (input)="instanceUrl.set($any($event.target).value)"
              />
            </z-field>
          }
          @if (formError()) {
            <span class="z-field__error" role="alert">{{ formError() }}</span>
          }
          <div>
            <button zBtn="primary" type="submit" [loading]="busy()">
              {{ authType() === 'oauth' ? 'Weiter zur Anmeldung' : 'Konto verbinden' }}
            </button>
          </div>
        </form>
      </z-panel>
    }
  `,
})
export class AccountsPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);

  /** Query parameters set by the OAuth callback redirect. */
  readonly error = input<string>();
  readonly connected = input<string>();

  protected readonly isAdmin = this.session.isAdmin;
  protected readonly testing = signal<string | null>(null);
  protected readonly busy = signal(false);
  protected readonly formError = signal('');
  protected readonly displayName = signal('');
  protected readonly webhookUrl = signal('');
  protected readonly instanceUrl = signal('');

  protected readonly accounts = resource({ loader: ({ abortSignal }) => this.api.accounts(abortSignal) });
  protected readonly platforms = resource({ loader: ({ abortSignal }) => this.api.platforms(abortSignal) });

  /** Selected platform, defaulting to the first one. */
  protected readonly platform = linkedSignal(() => this.platforms.value()?.[0]?.id ?? '');

  protected readonly authType = computed(() => this.platforms.value()?.find((p) => p.id === this.platform())?.auth);

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected readonly status = accountStatus;

  protected async connect(): Promise<void> {
    const platform = this.platform();
    const displayName = this.displayName().trim();
    if (!platform || !displayName) {
      this.formError.set('Wähle eine Plattform und gib einen Anzeigenamen ein.');
      return;
    }
    this.formError.set('');
    this.busy.set(true);
    try {
      if (this.authType() === 'oauth') {
        const instanceUrl = this.instanceUrl().trim();
        const { authorizeUrl } = await this.api.startOAuth(platform, { displayName, settings: { instanceUrl } });
        globalThis.location.assign(authorizeUrl);
        return;
      }
      const webhookUrl = this.webhookUrl().trim();
      if (!/^https:\/\//.test(webhookUrl)) {
        this.formError.set('Gib die Webhook-Adresse mit https:// ein.');
        return;
      }
      await this.api.createWebhookAccount({ platform, displayName, settings: {}, credentials: { webhookUrl } });
      this.toast.success(`Konto ${displayName} verbunden`);
      this.displayName.set('');
      this.webhookUrl.set('');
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
        body: 'Die gespeicherten Zugangsdaten werden gelöscht. Geplante Posts für dieses Konto schlagen fehl.',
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
          this.toast.success(`Konto ${account.displayName} getrennt`);
          this.accounts.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
