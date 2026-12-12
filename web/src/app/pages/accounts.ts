import {
  Component,
  OnInit,
  computed,
  inject,
  input,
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
  ZEmptyAction,
  ZEmptyState,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZTable,
  ZTableContainer,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { accountStatus, formatDateTime, platformName } from '../core/format';
import { AccountTestResult, OAuthClientInfo, PlatformAccount, PlatformInfo } from '../core/models';
import { Session } from '../core/session';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { platformSetup } from './account-setup';
import { AccountWizard, OAUTH_LOAD_FAILED } from './account-wizard';
import { OAuthClientForm } from './oauth-client-form';

const EXPIRING_SOON_MS = 7 * 24 * 60 * 60 * 1000;

/** Platform accounts: guided connect wizard, OAuth apps, health checks, token refresh and disconnect. */
@Component({
  selector: 'app-accounts-page',
  imports: [
    AccountWizard,
    LoadError,
    Loading,
    OAuthClientForm,
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZTable,
    ZTableContainer,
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
        @if (isAdmin() && (accounts.value() ?? []).length > 0) {
          <button
            zPanelActions
            zBtn="secondary"
            size="sm"
            type="button"
            [loading]="verifyingAll()"
            (click)="verifyAll()"
          >
            Alle prüfen
          </button>
        }
        @if ((accounts.value() ?? []).length === 0) {
          @if (isAdmin()) {
            <z-empty-state title="Noch kein Konto verbunden">
              Verbinde ein Konto mit dem Assistenten, damit ZenitCast veröffentlichen kann. Für
              OAuth-Plattformen hinterlegst du Client-ID und Secret direkt im Assistenten oder unter
              OAuth-Apps.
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
                @for (a of accounts.value(); track a.id) {
                  <tr>
                    <td>{{ a.displayName }}</td>
                    <td>{{ platformLabel(a.platform) }}</td>
                    <td>
                      <div class="app-status-stack">
                        <div class="app-inline-badges">
                          <z-badge [status]="status(a.status).badge" dot>{{
                            status(a.status).label
                          }}</z-badge>
                          @if (needsRefreshBadge(a)) {
                            <z-badge status="warning">Token erneuern</z-badge>
                          }
                        </div>
                        @if (healthCheck(a.id); as check) {
                          <span class="body-sm z-muted">
                            {{ check.message }}
                            @if (check.checkedAt) {
                              · {{ date(check.checkedAt) }}
                            }
                          </span>
                        }
                      </div>
                    </td>
                    <td class="z-mono">
                      {{ a.tokenExpiresAt ? date(a.tokenExpiresAt) : 'kein Ablauf' }}
                    </td>
                    <td>
                      @if (isAdmin()) {
                        <div class="app-actions">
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
                          @if (canRefresh(a)) {
                            <button
                              zBtn="secondary"
                              size="sm"
                              type="button"
                              [attr.aria-label]="'Token für ' + a.displayName + ' erneuern'"
                              [loading]="refreshing() === a.id"
                              (click)="refresh(a)"
                            >
                              Token erneuern
                            </button>
                          }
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
    }

    @if (isAdmin()) {
      <z-panel title="Konto verbinden" headingLevel="2">
        @if (platforms.error()) {
          <app-load-error [error]="platforms.error()" (retry)="platforms.reload()" />
        } @else if (platforms.isLoading() && !platforms.hasValue()) {
          <app-loading label="Plattformen werden geladen" />
        } @else {
          <app-account-wizard
            [platforms]="platforms.hasValue() ? platforms.value() : []"
            [clients]="clients.hasValue() ? clients.value() : undefined"
            (connected)="accounts.reload()"
            (clientSaved)="clientSaved($event.platform, $event.info)"
            (retryClients)="clients.reload()"
          />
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
                  [loadFailed]="clients.value()?.[p.id] === loadFailed"
                  (saved)="clientSaved(p.id, $event)"
                />
              }
            }
          </div>
        </z-panel>
      }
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

  private readonly wizard = viewChild(AccountWizard);

  /** Query parameters set by the OAuth callback redirect; read once, then removed from the URL. */
  readonly error = input<string>();
  readonly connected = input<string>();

  protected readonly callbackError = signal('');
  protected readonly isAdmin = this.session.isAdmin;
  protected readonly testing = signal<string | null>(null);
  protected readonly refreshing = signal<string | null>(null);
  protected readonly verifyingAll = signal(false);
  protected readonly healthChecks = signal<Record<string, AccountTestResult>>({});

  protected readonly accounts = resource({
    loader: ({ abortSignal }) => this.api.accounts(abortSignal),
  });
  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });

  private readonly platformsById = computed(() => {
    const map = new Map<string, PlatformInfo>();
    for (const p of this.platforms.hasValue() ? this.platforms.value() : []) {
      map.set(p.id, p);
    }
    return map;
  });

  /** OAuth platforms that need an app of their own (not Mastodon, which registers itself). */
  protected readonly clientPlatforms = computed(() =>
    (this.platforms.hasValue() ? this.platforms.value() : []).filter(
      (p) => p.auth === 'oauth' && platformSetup(p.id, p.auth).needsClient,
    ),
  );

  protected readonly loadFailed = OAUTH_LOAD_FAILED;

  /** OAuth app per platform id; OAUTH_LOAD_FAILED where it could not be read. Admin only. */
  protected readonly clients = resource({
    params: () => (this.isAdmin() ? this.clientPlatforms().map((p) => p.id) : undefined),
    loader: async ({ params, abortSignal }) => {
      const entries = await Promise.all(
        params.map(
          async (id) =>
            [
              id,
              await this.api.oauthClient(id, abortSignal).catch(() => OAUTH_LOAD_FAILED),
            ] as const,
        ),
      );
      return Object.fromEntries(entries) as Record<
        string,
        OAuthClientInfo | typeof OAUTH_LOAD_FAILED
      >;
    },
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

  /** Moves focus to step 1 of the connect wizard. */
  protected pickPlatform(): void {
    this.wizard()?.focusStepOne();
  }

  protected clientInfo(platform: string): OAuthClientInfo | null {
    const c = this.clients.value()?.[platform];
    return c && c !== OAUTH_LOAD_FAILED ? c : null;
  }

  protected clientSaved(platform: string, info: OAuthClientInfo): void {
    this.clients.update((all) => ({ ...(all ?? {}), [platform]: info }));
  }

  protected healthCheck(accountId: string): AccountTestResult | undefined {
    return this.healthChecks()[accountId];
  }

  protected canRefresh(account: PlatformAccount): boolean {
    const check = this.healthChecks()[account.id];
    if (check?.canRefresh !== undefined) {
      return check.canRefresh;
    }
    const auth = this.platformsById().get(account.platform)?.auth;
    return auth === 'oauth' || auth === 'app-password';
  }

  protected needsRefreshBadge(account: PlatformAccount): boolean {
    if (account.status === 'expired') {
      return false;
    }
    if (this.healthChecks()[account.id]?.needsRefresh) {
      return true;
    }
    if (!account.tokenExpiresAt) {
      return false;
    }
    const expiresMs = Date.parse(account.tokenExpiresAt);
    return !Number.isNaN(expiresMs) && expiresMs - Date.now() <= EXPIRING_SOON_MS;
  }

  protected async verifyAll(): Promise<void> {
    this.verifyingAll.set(true);
    try {
      const { results } = await this.api.verifyAllAccounts();
      const next: Record<string, AccountTestResult> = { ...this.healthChecks() };
      for (const entry of results) {
        next[entry.accountId] = entry;
      }
      this.healthChecks.set(next);
      const okCount = results.filter((r) => r.ok).length;
      const failCount = results.length - okCount;
      if (results.length === 0) {
        this.toast.success('Keine Konten zum Prüfen vorhanden');
      } else if (failCount === 0) {
        this.toast.success(`Alle ${okCount} Konten geprüft: alle erreichbar`);
      } else {
        this.toast.error(`${okCount} erreichbar, ${failCount} mit Problemen`);
      }
      this.accounts.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.verifyingAll.set(false);
    }
  }

  protected async test(account: PlatformAccount): Promise<void> {
    this.testing.set(account.id);
    try {
      const result = await this.api.testAccount(account.id);
      this.healthChecks.update((all) => ({ ...all, [account.id]: result }));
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

  protected async refresh(account: PlatformAccount): Promise<void> {
    this.refreshing.set(account.id);
    try {
      const result = await this.api.refreshAccount(account.id);
      this.healthChecks.update((all) => {
        const prev = all[account.id];
        return {
          ...all,
          [account.id]: {
            ...prev,
            ok: result.ok,
            message: result.message,
            status: result.status ?? prev?.status,
            tokenExpiresAt: result.tokenExpiresAt ?? prev?.tokenExpiresAt,
            needsRefresh: result.ok ? false : prev?.needsRefresh,
            checkedAt: new Date().toISOString(),
          },
        };
      });
      if (result.ok) {
        this.toast.success(result.message || `Token für ${account.displayName} erneuert`);
      } else {
        this.toast.error(
          result.message || `Token für ${account.displayName} konnte nicht erneuert werden`,
        );
      }
      this.accounts.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.refreshing.set(null);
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
          this.toast.success(`Konto ${account.displayName} getrennt`);
          this.accounts.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
