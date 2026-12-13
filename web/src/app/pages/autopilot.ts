import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZInput,
  ZMetric,
  ZMetrics,
  ZNum,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZRow,
  ZRowMain,
  ZRowMeta,
  ZRowTitle,
  ZRows,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import {
  ACCOUNT_HEALTH,
  BadgeStatus,
  formatDateTime,
  formatNumber,
  platformName,
  statusOf,
} from '../core/format';
import {
  AutopilotStatus,
  CrosspostResult,
  FailedPublicationItem,
  PlatformHealthItem,
} from '../core/models';
import { Session } from '../core/session';
import { actionErrorMessage } from '../shared/action-error';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { PlatformPicker } from '../shared/platform-picker';
import { Time } from '../shared/time';

const VERTICAL_PLATFORMS = new Set(['tiktok', 'meta']);

/** Returns the expected media profile label and badge for a platform during crossposting. */
export function crosspostFormatHint(platform: string): { label: string; badge: BadgeStatus } {
  return VERTICAL_PLATFORMS.has(platform)
    ? { label: '9:16 Video/Reel', badge: 'info' }
    : { label: 'Feed-Post', badge: 'neutral' };
}

/** Autopilot overview: token health, smart-retry queue, failed publications and crossposting. */
@Component({
  selector: 'app-autopilot-page',
  imports: [
    LoadError,
    Loading,
    PlatformPicker,
    RouterLink,
    Time,
    ZAlert,
    ZBadge,
    ZButton,
    ZCheckbox,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZInput,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZRow,
    ZRowMain,
    ZRowMeta,
    ZRowTitle,
    ZRows,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header title="Autopilot" [sub]="headerSub()">
      <button zBtn="secondary" type="button" [loading]="status.isLoading()" (click)="reloadAll()">
        Aktualisieren
      </button>
    </z-page-header>

    @if (status.error()) {
      <app-load-error
        [error]="status.error()"
        title="Autopilot-Status ist nicht geladen"
        (retry)="status.reload()"
      />
    } @else if (status.isLoading() && !status.hasValue()) {
      <app-loading label="Autopilot-Status wird geladen" />
    } @else if (status.value(); as s) {
      <div class="app-content">
        @if (!s.workerAlive) {
          <z-alert status="danger" icon="error" title="Der Worker läuft nicht.">
            Token-Refreshes, Smart-Retries und geplante Veröffentlichungen werden aktuell nicht
            ausgeführt.
          </z-alert>
        } @else if (!s.schedulerRunning) {
          <z-alert status="warning" icon="warning" title="Der Scheduler pausiert.">
            Geplante Posts und automatische Retries warten, bis der Scheduler wieder läuft.
          </z-alert>
        } @else if (!s.enabled) {
          <z-alert status="info" icon="info" title="Autopilot ist deaktiviert.">
            Aktiviere den Autopilot in den Einstellungen, damit Token-Refresh und Auto-Retry im
            Hintergrund laufen.
          </z-alert>
        }

        <z-panel flush>
          <z-metrics>
            <z-metric
              label="Worker & Scheduler"
              [value]="s.workerAlive && s.schedulerRunning ? 'Bereit' : 'Eingeschränkt'"
              [sub]="workerSub(s)"
            />
            <z-metric
              label="Konten gesund"
              [value]="num(s.summary.healthyAccounts)"
              [sub]="accountsHealthSub(s)"
            />
            <z-metric
              label="Geplante Posts"
              [value]="num(s.summary.scheduledCount)"
              sub="Warten auf Termin"
            />
            <z-metric
              label="Smart-Retries"
              [value]="num(s.summary.retryQueueCount)"
              [sub]="rateLimitSub(s)"
            />
            <z-metric
              label="Fehlgeschlagen"
              [value]="num(s.summary.failedCount)"
              [sub]="s.summary.failedCount === 0 ? 'Keine Fehler' : 'Manuelle Prüfung nötig'"
            />
          </z-metrics>
        </z-panel>

        <z-panel title="Plattform-Health & Token-Refresh" headingLevel="2" flush>
          @if (isAdmin()) {
            <button
              zPanelActions
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="refreshingAll()"
              (click)="refreshDueTokens()"
            >
              Fällige Tokens erneuern
            </button>
          }
          <div class="app-panel-inset">
            <div class="z-cluster">
              <z-badge [status]="s.tokenRefresh.enabled ? 'success' : 'neutral'" dot>
                {{ s.tokenRefresh.enabled ? 'Token-Refresh aktiv' : 'Token-Refresh aus' }}
              </z-badge>
              <span class="z-muted">Vorlauf: {{ leadTimeText(s.tokenRefresh.leadTimeSeconds) }}</span>
              <span class="z-muted">
                Letzter Lauf:
                @if (s.tokenRefresh.lastRunAt) {
                  <app-time [value]="s.tokenRefresh.lastRunAt" withDate />
                } @else {
                  noch kein Lauf
                }
              </span>
              <span class="z-muted">
                {{ num(s.tokenRefresh.refreshedCount) }} erneuert ·
                {{ num(s.tokenRefresh.expiringSoonCount) }} bald fällig ·
                {{ num(s.tokenRefresh.failedCount) }} fehlgeschlagen
              </span>
            </div>
          </div>
          @if (s.platformHealth.length === 0) {
            <z-empty-state title="Keine Konten verbunden">
              Verbinde Plattform-Konten, um Token-Ablauf und Verbindungsstatus zu überwachen.
              <a zEmptyAction zBtn="secondary" routerLink="/accounts">Zu den Konten</a>
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Plattform-Health">
              <table zTable>
                <thead>
                  <tr>
                    <th scope="col">Konto</th>
                    <th scope="col">Plattform</th>
                    <th scope="col">Status</th>
                    <th scope="col">Token-Ablauf</th>
                    <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                  </tr>
                </thead>
                <tbody>
                  @for (item of s.platformHealth; track item.accountId) {
                    <tr>
                      <td>{{ item.displayName }}</td>
                      <td>{{ platformLabel(item.platform) }}</td>
                      <td>
                        <z-badge [status]="accountHealth(item.status).badge" dot>
                          {{ accountHealth(item.status).label }}
                        </z-badge>
                        @if (item.rateLimitedUntil) {
                          <div class="z-muted">
                            Rate-Limit bis <app-time [value]="item.rateLimitedUntil" withDate />
                          </div>
                        }
                        @if (item.lastError) {
                          <div class="z-muted">{{ item.lastError }}</div>
                        }
                      </td>
                      <td>
                        @if (item.tokenExpiresAt) {
                          <app-time [value]="item.tokenExpiresAt" withDate />
                        } @else {
                          <span class="z-subtle">kein Ablauf</span>
                        }
                        @if (item.lastRefreshedAt) {
                          <div class="z-subtle">
                            Erneuert: <app-time [value]="item.lastRefreshedAt" />
                          </div>
                        }
                      </td>
                      <td>
                        @if (isAdmin()) {
                          <div class="app-actions">
                            @if (item.refreshSupported) {
                              <button
                                zBtn="secondary"
                                size="sm"
                                type="button"
                                [loading]="refreshingAccount() === item.accountId"
                                [attr.aria-label]="'Token für ' + item.displayName + ' erneuern'"
                                (click)="refreshAccountToken(item)"
                              >
                                Token erneuern
                              </button>
                            } @else {
                              <span class="z-subtle">Kein Refresh</span>
                            }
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

        <z-panel title="Fehlgeschlagene Veröffentlichungen" headingLevel="2" flush>
          @if (canReview() && retryableFailedCount() > 0) {
            <button
              zPanelActions
              zBtn="primary"
              size="sm"
              type="button"
              [loading]="retryingAll()"
              (click)="retryAllFailed()"
            >
              Alle erneut versuchen
            </button>
          }
          @if (s.failedPublications.length === 0) {
            <z-empty-state title="Keine fehlgeschlagenen Veröffentlichungen">
              Alle bisherigen Veröffentlichungen wurden zugestellt oder warten in der Retry-Queue.
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Fehlgeschlagene Veröffentlichungen">
              <table zTable>
                <thead>
                  <tr>
                    <th scope="col">Plattform</th>
                    <th scope="col">Text</th>
                    <th scope="col">Termin</th>
                    <th scope="col" zNum>Versuche</th>
                    <th scope="col">Fehler</th>
                    <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                  </tr>
                </thead>
                <tbody>
                  @for (item of s.failedPublications; track item.entryId) {
                    <tr>
                      <td>{{ platformLabel(item.platform) }}</td>
                      <td>
                        <a [routerLink]="['/review', item.draftId]">{{
                          item.excerpt || '(ohne Text)'
                        }}</a>
                      </td>
                      <td><app-time [value]="item.plannedAt" withDate /></td>
                      <td zNum class="z-mono">{{ num(item.attempts) }}</td>
                      <td>{{ item.lastError }}</td>
                      <td>
                        @if (canReview()) {
                          <div class="app-actions">
                            @if (item.canRetry) {
                              <button
                                zBtn="secondary"
                                size="sm"
                                type="button"
                                [loading]="retryingEntry() === item.entryId"
                                [attr.aria-label]="
                                  'Veröffentlichung ' +
                                  platformLabel(item.platform) +
                                  ' erneut versuchen'
                                "
                                (click)="retryFailedEntry(item)"
                              >
                                Erneut versuchen
                              </button>
                            } @else {
                              <span class="z-subtle">Nicht wiederholbar</span>
                            }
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

        <z-panel title="Smart-Retry- & Rate-Limit-Queue" headingLevel="2" flush>
          @if (s.rateLimits.length > 0) {
            <z-rows columns="minmax(0, 1fr) auto">
              @for (limit of s.rateLimits; track limit.platform + ':' + limit.accountId) {
                <div zRow>
                  <z-row-main [title]="platformLabel(limit.platform)" [thumb]="false">
                    <span zRowTitle>{{ platformLabel(limit.platform) }}</span>
                    <div zRowMeta>
                      Konto <span class="z-mono">{{ limit.accountId }}</span> · Pausiert bis
                      <app-time [value]="limit.until" withDate />
                    </div>
                  </z-row-main>
                  <span><z-badge status="warning" dot>Rate-Limit</z-badge></span>
                </div>
              }
            </z-rows>
          }
          @if (s.retryQueue.length === 0 && s.rateLimits.length === 0) {
            <z-empty-state title="Keine aktiven Retries oder Rate-Limits">
              Aktuell stehen keine automatischen Wiederholungsversuche oder Plattform-Pausen an.
            </z-empty-state>
          } @else if (s.retryQueue.length === 0) {
            <p class="app-panel-inset z-muted">
              Keine Beiträge in der automatischen Retry-Queue.
            </p>
          } @else {
            <z-table-container ariaLabel="Smart-Retry-Queue">
              <table zTable>
                <thead>
                  <tr>
                    <th scope="col">Plattform</th>
                    <th scope="col">Text</th>
                    <th scope="col" zNum>Versuch</th>
                    <th scope="col">Nächster Versuch</th>
                    <th scope="col">Status & Grund</th>
                  </tr>
                </thead>
                <tbody>
                  @for (q of s.retryQueue; track q.entryId) {
                    <tr>
                      <td>{{ platformLabel(q.platform) }}</td>
                      <td>
                        <a [routerLink]="['/review', q.draftId]">{{
                          q.excerpt || '(ohne Text)'
                        }}</a>
                      </td>
                      <td zNum class="z-mono">{{ num(q.attempt) }} / {{ num(q.maxAttempts) }}</td>
                      <td><app-time [value]="q.nextRetryAt" withDate /></td>
                      <td>
                        @if (q.rateLimited) {
                          <z-badge status="warning" dot>Rate-Limit</z-badge>
                        } @else {
                          <z-badge status="info" dot>Backoff</z-badge>
                        }
                        <div class="z-muted">
                          {{ q.errorCode ? q.errorCode + ': ' : '' }}{{ q.lastError }}
                        </div>
                      </td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>

        @if (canEdit()) {
          <z-panel title="Multi-Plattform-Crossposting" headingLevel="2">
            <form
              class="app-form"
              novalidate
              (submit)="$event.preventDefault(); submitCrosspost()"
            >
              @if (crosspostError()) {
                <z-alert
                  role="alert"
                  status="danger"
                  title="Crossposting fehlgeschlagen"
                  icon="error"
                >
                  {{ crosspostError() }}
                </z-alert>
              }
              @if (crosspostResult(); as res) {
                <z-alert status="success" icon="check_circle" title="Crossposting gestartet">
                  <div>
                    {{ num(res.jobIds.length) }} Generierungs-Jobs gestartet
                    @if (res.autoApprove) {
                      · Auto-Freigabe nach Qualitäts-Check aktiv
                    }
                    @if (res.autoSchedule) {
                      · Automatisches Einplanen aktiv
                    }
                  </div>
                  @if (res.platforms.length > 0) {
                    <div class="z-cluster">
                      @for (p of res.platforms; track p.platform) {
                        <z-badge [status]="p.mediaFormat === 'vertical-9x16' ? 'info' : 'neutral'">
                          {{ platformLabel(p.platform) }}:
                          {{
                            p.mediaFormat === 'vertical-9x16' ? '9:16 Video/Reel' : 'Feed-Post'
                          }}{{ p.aspectRatio ? ' (' + p.aspectRatio + ')' : '' }}
                        </z-badge>
                      }
                    </div>
                  }
                  @if (res.skippedPlatforms?.length) {
                    <div class="z-muted">
                      Übersprungen (deaktiviert):
                      {{ formatPlatformList(res.skippedPlatforms ?? []) }}
                    </div>
                  }
                  <div class="z-cluster">
                    <a zBtn="secondary" size="sm" routerLink="/review">Zur Freigabe</a>
                    <a zBtn="ghost" size="sm" routerLink="/ideas">Zu den Ideen</a>
                    @if (res.autoSchedule) {
                      <a zBtn="ghost" size="sm" routerLink="/schedule">Zu den Terminen</a>
                    }
                  </div>
                </z-alert>
              }

              <z-field label="Titel" for="cp-title" hint="Thema oder Aufhänger für alle Kanäle.">
                <input
                  zInput
                  id="cp-title"
                  [value]="cpTitle()"
                  (input)="cpTitle.set($any($event.target).value)"
                />
              </z-field>
              <z-field
                label="Blickwinkel"
                for="cp-angle"
                hint="Optional: Zielgruppe oder gewünschte Tonalität."
              >
                <input
                  zInput
                  id="cp-angle"
                  [value]="cpAngle()"
                  (input)="cpAngle.set($any($event.target).value)"
                />
              </z-field>
              <z-field label="Notizen" for="cp-notes">
                <textarea
                  zInput
                  id="cp-notes"
                  rows="3"
                  [value]="cpNotes()"
                  (input)="cpNotes.set($any($event.target).value)"
                ></textarea>
              </z-field>
              <div class="app-row app-row--top">
                <z-field label="Ziel-URL" for="cp-url" hint="Optional: Link für UTM-Tracking.">
                  <input
                    zInput
                    mono
                    id="cp-url"
                    type="url"
                    [value]="cpTargetUrl()"
                    (input)="cpTargetUrl.set($any($event.target).value)"
                  />
                </z-field>
                @if (availableCampaigns().length > 0) {
                  <z-field label="Kampagne" for="cp-campaign">
                    <z-select>
                      <select
                        id="cp-campaign"
                        [value]="cpCampaignId()"
                        (change)="cpCampaignId.set($any($event.target).value)"
                      >
                        <option value="">Keine Kampagne</option>
                        @for (c of availableCampaigns(); track c.id) {
                          <option [value]="c.id">{{ c.name }}</option>
                        }
                      </select>
                    </z-select>
                  </z-field>
                }
              </div>

              <app-platform-picker
                [platforms]="availablePlatforms()"
                [(value)]="cpPlatforms"
                legend="Zielplattformen"
              />
              <p class="app-text z-muted">
                Format-Profile: TikTok &amp; Meta erzeugen automatisch „9:16 Video/Reel“, LinkedIn,
                X, Bluesky &amp; weitere erzeugen „Feed-Post“.
              </p>
              @if (cpPlatforms().length > 0) {
                <div class="z-cluster" aria-label="Gewählte Medienformate">
                  @for (p of cpPlatforms(); track p) {
                    <z-badge [status]="formatHint(p).badge">
                      {{ platformLabel(p) }}: {{ formatHint(p).label }}
                    </z-badge>
                  }
                </div>
              }

              <div class="app-content">
                <z-checkbox [(checked)]="cpAutoApprove">
                  Auto-Freigabe nach Qualitäts-Check
                </z-checkbox>
                <z-checkbox [(checked)]="cpAutoSchedule">
                  Automatisch einplanen
                </z-checkbox>
              </div>

              <div class="z-cluster">
                <button zBtn="primary" type="submit" [loading]="crossposting()">
                  Crossposting starten
                </button>
              </div>
            </form>
          </z-panel>
        }
      </div>
    }
  `,
})
export class AutopilotPage {
  private readonly api = inject(Api);
  private readonly session = inject(Session);
  private readonly toast = inject(ZToast);

  protected readonly status = resource({
    loader: ({ abortSignal }) => this.api.autopilotStatus(abortSignal),
  });
  private readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal).catch(() => []),
  });
  private readonly campaigns = resource({
    loader: ({ abortSignal }) => this.api.campaigns(abortSignal).catch(() => []),
  });

  protected readonly isAdmin = this.session.isAdmin;
  protected readonly canReview = computed(() => this.session.hasRole('REVIEWER'));
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));

  protected readonly refreshingAll = signal(false);
  protected readonly refreshingAccount = signal<string | null>(null);
  protected readonly retryingAll = signal(false);
  protected readonly retryingEntry = signal<string | null>(null);

  protected readonly cpTitle = signal('');
  protected readonly cpAngle = signal('');
  protected readonly cpNotes = signal('');
  protected readonly cpTargetUrl = signal('');
  protected readonly cpCampaignId = signal('');
  protected readonly cpPlatforms = signal<string[]>([]);
  protected readonly cpAutoApprove = signal(false);
  protected readonly cpAutoSchedule = signal(false);
  protected readonly crossposting = signal(false);
  protected readonly crosspostError = signal('');
  protected readonly crosspostResult = signal<CrosspostResult | null>(null);

  protected readonly availablePlatforms = computed(() =>
    this.platforms.hasValue() ? this.platforms.value() : [],
  );
  protected readonly availableCampaigns = computed(() =>
    this.campaigns.hasValue() ? this.campaigns.value() : [],
  );

  private readonly value = computed(() =>
    this.status.hasValue() ? this.status.value() : undefined,
  );

  protected readonly retryableFailedCount = computed(
    () => this.value()?.failedPublications.filter((f) => f.canRetry).length ?? 0,
  );

  protected readonly headerSub = computed(() => {
    const s = this.value();
    if (!s) {
      return 'Token-Health, Smart-Retry-Queue und Multi-Plattform-Crossposting.';
    }
    const mode = s.enabled ? 'Autopilot aktiv' : 'Autopilot deaktiviert';
    const worker = s.workerAlive ? 'Worker läuft' : 'Worker gestoppt';
    const scheduler = s.schedulerRunning ? 'Scheduler läuft' : 'Scheduler pausiert';
    return `${mode} · ${worker} · ${scheduler} · Stand ${formatDateTime(s.updatedAt)}`;
  });

  protected readonly num = formatNumber;
  protected readonly platformLabel = platformName;
  protected readonly formatHint = crosspostFormatHint;

  protected accountHealth(status: string) {
    return statusOf(ACCOUNT_HEALTH, status);
  }

  protected formatPlatformList(platforms: string[]): string {
    return platforms.map((p) => platformName(p)).join(', ');
  }

  protected workerSub(s: AutopilotStatus): string {
    const w = s.workerAlive ? 'Worker aktiv' : 'Worker inaktiv';
    const sc = s.schedulerRunning ? 'Scheduler aktiv' : 'Scheduler pausiert';
    return `${w} · ${sc}`;
  }

  protected accountsHealthSub(s: AutopilotStatus): string {
    const parts: string[] = [];
    if (s.summary.expiringAccounts > 0) {
      parts.push(`${formatNumber(s.summary.expiringAccounts)} laufen bald ab`);
    }
    if (s.summary.expiredOrErrorAccounts > 0) {
      parts.push(`${formatNumber(s.summary.expiredOrErrorAccounts)} fehlerhaft`);
    }
    return parts.length === 0 ? 'Alle Konten bereit' : parts.join(' · ');
  }

  protected rateLimitSub(s: AutopilotStatus): string {
    return s.summary.activeRateLimits > 0
      ? `${formatNumber(s.summary.activeRateLimits)} Rate-Limits aktiv`
      : 'Keine Rate-Limits';
  }

  protected leadTimeText(seconds: number): string {
    if (seconds <= 0) {
      return '–';
    }
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) {
      return `${formatNumber(minutes)}\u00a0Min.`;
    }
    const hours = Math.round(minutes / 60);
    return `${formatNumber(hours)}\u00a0Std.`;
  }

  protected reloadAll(): void {
    this.status.reload();
  }

  protected async refreshDueTokens(): Promise<void> {
    this.refreshingAll.set(true);
    try {
      const res = await this.api.triggerTokenRefresh({});
      if (res.failed > 0) {
        const failedMsg = res.results.find((r) => r.status === 'failed')?.message;
        this.toast.error(
          failedMsg
            ? `Token-Refresh: ${formatNumber(res.failed)} fehlgeschlagen (${failedMsg})`
            : `Token-Refresh: ${formatNumber(res.failed)} fehlgeschlagen`,
        );
      } else if (res.refreshed > 0) {
        this.toast.success(`${formatNumber(res.refreshed)} Tokens erneuert`);
      } else {
        this.toast.info(`Geprüft (${formatNumber(res.checked)}): Keine fälligen Tokens`);
      }
      this.status.reload();
    } catch (err) {
      this.toast.error(errorMessage(err));
    } finally {
      this.refreshingAll.set(false);
    }
  }

  protected async refreshAccountToken(item: PlatformHealthItem): Promise<void> {
    this.refreshingAccount.set(item.accountId);
    try {
      const res = await this.api.triggerTokenRefresh({ accountId: item.accountId, force: true });
      const first = res.results[0];
      if (res.failed > 0 || first?.status === 'failed') {
        this.toast.error(first?.message || `Token-Refresh für ${item.displayName} fehlgeschlagen`);
      } else if (first?.status === 'unsupported') {
        this.toast.warning(first.message || `${item.displayName} unterstützt keinen Token-Refresh`);
      } else if (res.refreshed > 0 || first?.status === 'refreshed') {
        this.toast.success(`Token für ${item.displayName} erneuert`);
      } else {
        this.toast.info(first?.message || `Token für ${item.displayName} geprüft`);
      }
      this.status.reload();
    } catch (err) {
      this.toast.error(errorMessage(err));
    } finally {
      this.refreshingAccount.set(null);
    }
  }

  protected async retryFailedEntry(item: FailedPublicationItem): Promise<void> {
    this.retryingEntry.set(item.entryId);
    try {
      const res = await this.api.retryFailedPublications({ entryIds: [item.entryId] });
      if (res.failed.length > 0) {
        this.toast.error(res.failed[0].error || 'Wiederholung fehlgeschlagen');
      } else {
        this.toast.success('Veröffentlichung wird erneut versucht');
      }
      this.status.reload();
    } catch (err) {
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.retryingEntry.set(null);
    }
  }

  protected async retryAllFailed(): Promise<void> {
    this.retryingAll.set(true);
    try {
      const res = await this.api.retryFailedPublications({ all: true });
      if (res.failed.length === 0) {
        this.toast.success(
          `${formatNumber(res.retried.length)} Veröffentlichungen erneut eingereiht`,
        );
      } else if (res.retried.length > 0) {
        this.toast.warning(
          `${formatNumber(res.retried.length)} erneut eingereiht, ${formatNumber(res.failed.length)} fehlgeschlagen`,
        );
      } else {
        this.toast.error(res.failed[0]?.error || 'Wiederholung fehlgeschlagen');
      }
      this.status.reload();
    } catch (err) {
      this.toast.error(actionErrorMessage(err));
    } finally {
      this.retryingAll.set(false);
    }
  }

  protected async submitCrosspost(): Promise<void> {
    const title = this.cpTitle().trim();
    const notes = this.cpNotes().trim();
    const platforms = this.cpPlatforms();
    if (!title && !notes) {
      this.crosspostError.set('Gib mindestens einen Titel oder Notizen an.');
      return;
    }
    if (platforms.length === 0) {
      this.crosspostError.set('Wähle mindestens eine Zielplattform.');
      return;
    }

    this.crossposting.set(true);
    this.crosspostError.set('');
    this.crosspostResult.set(null);
    try {
      const res = await this.api.startCrosspost({
        title: title || undefined,
        angle: this.cpAngle().trim() || undefined,
        notes: notes || undefined,
        targetUrl: this.cpTargetUrl().trim() || undefined,
        campaignId: this.cpCampaignId() || undefined,
        platforms,
        autoApprove: this.cpAutoApprove(),
        autoSchedule: this.cpAutoSchedule(),
      });
      this.crosspostResult.set(res);
      this.toast.success(`Crossposting für ${formatNumber(res.platforms.length)} Plattformen gestartet`);
      this.cpTitle.set('');
      this.cpAngle.set('');
      this.cpNotes.set('');
      this.cpTargetUrl.set('');
      this.status.reload();
    } catch (err) {
      this.crosspostError.set(errorMessage(err));
    } finally {
      this.crossposting.set(false);
    }
  }
}
