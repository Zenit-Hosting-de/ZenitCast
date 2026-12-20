import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZDisclosure,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZMetric,
  ZMetrics,
  ZNum,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import {
  ADAPTER_HEALTH,
  CALL_STATUS,
  JOB_STATUS,
  formatDateTime,
  formatDuration,
  formatNumber,
  statusOf,
} from '../core/format';
import { Adapter, AdapterHealth, AdapterStats, LLMCall, LLMJob } from '../core/models';
import { Session } from '../core/session';
import { CliSession } from '../shared/cli-session';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { errorRate, errorRateLevel, formatPercent, statsTotals } from '../shared/report';
import { resourceValue } from '../shared/resource';
import { Time } from '../shared/time';
import { TextDialog, TextDialogData } from '../shared/text-dialog';

/** Allows only absolute http(s) URLs for external links. */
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

/** Terms confirmation before a CLI is installed. Closes with `true` when accepted. */
@Component({
  selector: 'app-install-dialog',
  imports: [ZButton, ZCheckbox, ZDialogActions, ZDialogLayout],
  template: `
    <z-dialog [title]="data.displayName + ' installieren?'">
      <div class="app-content">
        <p class="app-text">
          Die CLI wird direkt bei {{ data.vendor.name }} heruntergeladen und auf dem Volume des
          Workers installiert. ZenitCast liefert sie nicht mit. Für die Nutzung gelten die
          Bedingungen des Anbieters.
        </p>
        @if (termsUrl(); as url) {
          <p class="app-text">
            <a [href]="url" target="_blank" rel="noopener noreferrer"
              >Nutzungsbedingungen von {{ data.vendor.name
              }}<span class="z-visually-hidden"> (öffnet in neuem Tab)</span></a
            >
          </p>
        }
        <z-checkbox [(checked)]="accepted">
          Ich habe die Nutzungsbedingungen von {{ data.vendor.name }} gelesen und akzeptiere sie.
        </z-checkbox>
      </div>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" (click)="ref.close()">Abbrechen</button>
        <button zBtn="primary" type="button" [disabled]="!accepted()" (click)="ref.close(true)">
          Installieren
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class InstallDialog {
  protected readonly data = inject<Adapter>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
  protected readonly accepted = signal(false);
  protected readonly termsUrl = computed(() => safeHttpUrl(this.data.vendor.termsUrl));
}

/** Next step for an admin per adapter state. */
const HEALTH_HINT: Partial<Record<AdapterHealth, string>> = {
  NOT_INSTALLED: 'Klick auf Installieren; danach meldest du die CLI an.',
  NOT_LOGGED_IN: 'Klick auf Anmelden oder hinterlege ein Token.',
  UNREACHABLE: 'Die CLI antwortet nicht. Lies die letzte Prüfung und prüfe die Logs des Workers.',
  PAUSED: 'Das Nutzungslimit ist erreicht. Der Adapter läuft nach der Pause von selbst weiter.',
  DISABLED: 'Der Adapter ist im Konfigurationsdokument llm unter Einstellungen deaktiviert.',
};

interface ActiveSession {
  id: string;
  title: string;
}

/** LLM adapters: install, login, token, credentials, pause, statistics and call log. */
@Component({
  selector: 'app-llm-page',
  imports: [
    CliSession,
    LoadError,
    Loading,
    RouterLink,
    Time,
    ZAlert,
    ZBadge,
    ZButton,
    ZDisclosure,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header
      title="LLM"
      sub="CLI-Adapter, mit denen ZenitCast Ideen und Entwürfe schreibt."
    />

    @if (active(); as s) {
      <app-cli-session
        [sessionId]="s.id"
        [title]="s.title"
        (exited)="adapters.reload()"
        (closed)="active.set(null)"
      />
    }

    @if (adapters.error()) {
      <app-load-error [error]="adapters.error()" (retry)="adapters.reload()" />
    } @else if (adapters.isLoading() && !adapters.hasValue()) {
      <app-loading label="Adapter werden geladen" />
    } @else if ((adapters.value() ?? []).length === 0) {
      <z-panel title="Adapter" headingLevel="2">
        @if (isAdmin()) {
          <z-empty-state title="Kein Adapter konfiguriert">
            Lege Adapter im Konfigurationsdokument llm unter Einstellungen an.
            <a zEmptyAction zBtn="secondary" routerLink="/settings">Zu den Einstellungen</a>
          </z-empty-state>
        } @else {
          <z-empty-state title="Kein Adapter konfiguriert">
            Bitte einen Admin, einen Adapter im Konfigurationsdokument llm anzulegen.
          </z-empty-state>
        }
      </z-panel>
    } @else {
      @if (noneUp()) {
        @if (isAdmin()) {
          <z-alert status="info" icon="info" title="Noch ist kein Adapter bereit.">
            Klick zuerst bei einem Adapter auf Installieren und danach auf Anmelden (oder hinterlege
            ein Token). Sobald die Prüfung „Bereit“ meldet, schreibt ZenitCast Ideen und Entwürfe.
          </z-alert>
        } @else {
          <z-alert status="info" icon="info" title="Noch ist kein Adapter bereit.">
            Bitte einen Admin, einen LLM-Adapter zu installieren und anzumelden. Sobald mindestens
            ein Adapter „Bereit“ meldet, schreibt ZenitCast Ideen und Entwürfe.
          </z-alert>
        }
      }
      <p class="app-text z-subtle" role="status" aria-live="polite">
        {{ readinessSummary() }}
      </p>
      <div class="app-columns">
        @for (a of adapters.value(); track a.id) {
          <z-panel [title]="a.displayName" headingLevel="2">
            <div class="app-content">
              <div class="z-cluster">
                @if (!a.enabled) {
                  <z-badge status="neutral" dot>Deaktiviert</z-badge>
                } @else {
                  <z-badge [status]="health(a).badge" dot>{{ health(a).label }}</z-badge>
                }
              </div>
              <dl class="app-facts">
                <dt>Anbieter</dt>
                <dd>{{ a.vendor.name || '–' }}</dd>
                <dt>Vorlage</dt>
                <dd class="z-mono">{{ a.preset || '–' }}</dd>
                <dt>Version</dt>
                <dd class="z-mono">{{ a.state.installedVersion || '–' }}</dd>
                <dt>Zuletzt geprüft</dt>
                <dd class="z-mono">{{ date(a.state.lastProbeAt) }}</dd>
                @if (!a.enabled) {
                  <dt>Letzter Prüfstatus</dt>
                  <dd>{{ health(a).label }}</dd>
                }
                @if (
                  a.state.health === 'NOT_LOGGED_IN' ||
                  a.state.health === 'UNREACHABLE' ||
                  (a.state.health === 'PAUSED' && a.state.lastProbeMessage)
                ) {
                  <dt>Letzte Prüfung</dt>
                  <dd>{{ a.state.lastProbeMessage || '–' }}</dd>
                }
                @if (a.state.health === 'PAUSED') {
                  <dt>Pausiert bis</dt>
                  <dd class="z-mono">{{ date(a.state.pausedUntil) }}</dd>
                  <dt>Grund</dt>
                  <dd>{{ a.state.pauseReason || '–' }}</dd>
                }
                @if (a.state.installConfirmedBy) {
                  <dt>Bedingungen bestätigt</dt>
                  <dd>
                    {{ a.state.installConfirmedBy }},
                    <span class="z-mono">{{ date(a.state.installConfirmedAt) }}</span>
                  </dd>
                }
              </dl>
              @if (isAdmin() && hint(a); as text) {
                <p class="app-text">{{ text }}</p>
              }
              @if (isAdmin()) {
                <div class="z-cluster">
                  @if (a.state.health === 'NOT_INSTALLED') {
                    <button
                      zBtn="primary"
                      size="sm"
                      type="button"
                      [loading]="installing().has(a.id)"
                      [disabled]="installing().has(a.id)"
                      (click)="install(a)"
                    >
                      Installieren<span class="z-visually-hidden"> {{ a.displayName }}</span>
                    </button>
                  } @else {
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [loading]="loggingIn().has(a.id)"
                      [disabled]="loggingIn().has(a.id)"
                      (click)="login(a)"
                    >
                      Anmelden<span class="z-visually-hidden"> {{ a.displayName }}</span>
                    </button>
                    <button zBtn="ghost" size="sm" type="button" (click)="token(a)">
                      Token hinterlegen<span class="z-visually-hidden"> {{ a.displayName }}</span>
                    </button>
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      [loading]="uploadingFor().has(a.id)"
                      [disabled]="uploadingFor().has(a.id)"
                      (click)="uploadFor.set(a); upload.click()"
                    >
                      Zugangsdaten hochladen<span class="z-visually-hidden">
                        {{ a.displayName }}</span
                      >
                    </button>
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      [loading]="probing().has(a.id)"
                      [disabled]="probing().has(a.id)"
                      (click)="probe(a)"
                    >
                      Prüfen<span class="z-visually-hidden"> {{ a.displayName }}</span>
                    </button>
                    @if (a.state.health === 'PAUSED') {
                      <button
                        zBtn="secondary"
                        size="sm"
                        type="button"
                        [loading]="unpausing().has(a.id)"
                        [disabled]="unpausing().has(a.id)"
                        (click)="unpause(a)"
                      >
                        Pause aufheben<span class="z-visually-hidden"> {{ a.displayName }}</span>
                      </button>
                    }
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      [loading]="installing().has(a.id)"
                      [disabled]="installing().has(a.id) || uninstalling().has(a.id)"
                      (click)="install(a)"
                    >
                      Aktualisieren<span class="z-visually-hidden"> {{ a.displayName }}</span>
                    </button>
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      [loading]="uninstalling().has(a.id)"
                      [disabled]="uninstalling().has(a.id) || installing().has(a.id)"
                      (click)="uninstall(a)"
                    >
                      Entfernen<span class="z-visually-hidden"> {{ a.displayName }}</span>
                    </button>
                  }
                </div>
              }
            </div>
          </z-panel>
        }
      </div>
      <input
        #upload
        type="file"
        hidden
        accept=".tar.gz,.tgz,.zip,application/gzip,application/zip"
        (change)="uploadFile($any($event.target))"
      />
    }

    <z-panel title="Nutzung" headingLevel="2" flush>
      <span zPanelActions>
        <z-segment [options]="dayOptions" [(value)]="days" ariaLabel="Zeitraum" />
      </span>
      @if (stats.error()) {
        <app-load-error
          [error]="stats.error()"
          title="Die Nutzung ist nicht geladen"
          (retry)="stats.reload()"
        />
      } @else if (stats.isLoading() && !stats.hasValue()) {
        <app-loading label="Nutzung wird geladen" [rows]="2" />
      } @else if (statsTotal().calls === 0) {
        <z-empty-state title="Keine Aufrufe im Zeitraum">
          Aufrufe erscheinen, sobald Jobs laufen. Wähle einen längeren Zeitraum, um ältere Aufrufe
          zu sehen.
        </z-empty-state>
      } @else {
        <z-metrics>
          <z-metric label="Aufrufe" [value]="num(statsTotal().calls)" [sub]="periodLabel()" />
          <z-metric
            label="Fehlerquote"
            [value]="rate(statsTotal().errors, statsTotal().calls)"
            [sub]="rateLevel(statsTotal()).label + ', ' + num(statsTotal().errors) + ' Fehler'"
          />
          <z-metric
            label="Limit erreicht"
            [value]="num(statsTotal().limit)"
            sub="Aufrufe mit Nutzungslimit"
          />
          <z-metric
            label="Dauer im Schnitt"
            [value]="duration(statsTotal().avgDurationMs)"
            sub="über alle Adapter"
          />
        </z-metrics>
        <z-table-container ariaLabel="Nutzung pro Adapter">
          <table zTable>
            <caption class="z-visually-hidden">
              Nutzung pro Adapter,
              {{
                periodLabel()
              }}
            </caption>
            <thead>
              <tr>
                <th scope="col">Adapter</th>
                <th scope="col" zNum>Aufrufe</th>
                <th scope="col" zNum>Erfolgreich</th>
                <th scope="col" zNum>Fehler</th>
                <th scope="col" zNum>Fehlerquote</th>
                <th scope="col">Bewertung</th>
                <th scope="col" zNum>Limit</th>
                <th scope="col" zNum>Zeitüberschreitung</th>
                <th scope="col" zNum>Dauer im Schnitt</th>
              </tr>
            </thead>
            <tbody>
              @for (s of stats.value(); track s.adapter) {
                <tr>
                  <th scope="row" class="z-mono">{{ adapterName(s.adapter) }}</th>
                  <td zNum class="z-mono">{{ num(s.calls) }}</td>
                  <td zNum class="z-mono">{{ num(s.success) }}</td>
                  <td zNum class="z-mono">{{ num(s.errors) }}</td>
                  <td zNum class="z-mono">{{ rate(s.errors, s.calls) }}</td>
                  <td>
                    <z-badge [status]="rateLevel(s).badge" dot>{{ rateLevel(s).label }}</z-badge>
                  </td>
                  <td zNum class="z-mono">{{ num(s.limit) }}</td>
                  <td zNum class="z-mono">{{ num(s.timeouts) }}</td>
                  <td zNum class="z-mono">{{ duration(s.avgDurationMs) }}</td>
                </tr>
              }
            </tbody>
          </table>
        </z-table-container>
      }
    </z-panel>

    <z-panel title="Fehlgeschlagene Jobs" headingLevel="2" flush>
      @if (jobs.error()) {
        <app-load-error
          [error]="jobs.error()"
          title="Die Jobs sind nicht geladen"
          (retry)="jobs.reload()"
        />
      } @else if (jobs.isLoading() && !jobs.hasValue()) {
        <app-loading label="Jobs werden geladen" [rows]="2" />
      } @else if ((jobs.value() ?? []).length === 0) {
        <z-empty-state title="Kein fehlgeschlagener Job"
          >Alle Jobs sind durchgelaufen.</z-empty-state
        >
      } @else {
        <z-table-container ariaLabel="Fehlgeschlagene Jobs">
          <table zTable>
            <caption class="z-visually-hidden">
              Fehlgeschlagene Jobs
            </caption>
            <thead>
              <tr>
                <th scope="col">Erstellt</th>
                <th scope="col">Aufgabe</th>
                <th scope="col">Strategie</th>
                <th scope="col">Status</th>
                <th><span class="z-visually-hidden">Aktionen</span></th>
              </tr>
            </thead>
            <tbody>
              @for (j of jobs.value(); track j.id) {
                <tr>
                  <td><app-time [value]="j.createdAt" /></td>
                  <td class="z-mono">{{ j.task }}</td>
                  <td class="z-mono">{{ j.strategy }}</td>
                  <td>
                    <z-badge [status]="jobStatus(j.status).badge" dot>{{
                      jobStatus(j.status).label
                    }}</z-badge>
                  </td>
                  <td>
                    @if (canEdit()) {
                      <div class="app-actions">
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          [loading]="retrying().has(j.id)"
                          [disabled]="retrying().has(j.id)"
                          (click)="retry(j)"
                        >
                          Erneut versuchen<span class="z-visually-hidden"> ({{ j.task }})</span>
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

    @if (isAdmin()) {
      <z-panel title="Aufruf-Log" headingLevel="2">
        <div class="app-content">
          <div class="app-row">
            <z-field label="Adapter" for="calls-adapter">
              <z-select size="sm">
                <select
                  id="calls-adapter"
                  [value]="callAdapter()"
                  (change)="setCallFilter('adapter', $any($event.target).value)"
                >
                  <option value="">Alle Adapter</option>
                  @for (a of adapters.hasValue() ? adapters.value() : []; track a.id) {
                    <option [value]="a.id">{{ a.displayName }}</option>
                  }
                </select>
              </z-select>
            </z-field>
            <z-field label="Status" for="calls-status">
              <z-select size="sm">
                <select
                  id="calls-status"
                  [value]="callStatus()"
                  (change)="setCallFilter('status', $any($event.target).value)"
                >
                  <option value="">Alle Status</option>
                  @for (s of callStatuses; track s.value) {
                    <option [value]="s.value">{{ s.label }}</option>
                  }
                </select>
              </z-select>
            </z-field>
            @if (hasCallFilter()) {
              <button zBtn="ghost" size="sm" type="button" (click)="resetCallFilters()">
                Filter zurücksetzen
              </button>
            }
          </div>
          <span class="z-subtle" role="status" aria-live="polite">{{ callCountLabel() }}</span>
          @if (calls.error() && callList().length === 0) {
            <app-load-error [error]="calls.error()" (retry)="calls.reload()" />
          } @else if (calls.isLoading() && callList().length === 0) {
            <app-loading label="Aufrufe werden geladen" />
          } @else if (callList().length === 0) {
            <z-empty-state title="Keine Aufrufe"
              >Es gibt keine Aufrufe mit diesem Filter.</z-empty-state
            >
          } @else {
            @for (c of callList(); track c.id) {
              <z-disclosure
                [title]="date(c.createdAt) + ' · ' + c.adapter + ' · ' + c.task"
                [summary]="
                  callStatusLabel(c.status).label +
                  ', ' +
                  duration(c.durationMs) +
                  ', Versuch ' +
                  c.attempt +
                  (c.isCorrection ? ', Korrektur' : '')
                "
                titleMono
              >
                <div class="app-content">
                  @if (c.error) {
                    <p class="app-text">
                      Fehler: <span class="z-mono">{{ c.error }}</span>
                    </p>
                  }
                  @if (c.model) {
                    <p class="app-text">
                      Modell: <span class="z-mono">{{ c.model }}</span>
                    </p>
                  }
                  <h3 class="app-subheading">Prompt</h3>
                  <pre class="app-pre">{{ c.prompt }}</pre>
                  <h3 class="app-subheading">Antwort</h3>
                  <pre class="app-pre">{{ c.responseRaw || '–' }}</pre>
                  @if (c.stderrExcerpt) {
                    <h3 class="app-subheading">Fehlerausgabe</h3>
                    <pre class="app-pre">{{ c.stderrExcerpt }}</pre>
                  }
                </div>
              </z-disclosure>
            }
            @if (calls.error()) {
              <app-load-error
                [error]="calls.error()"
                title="Ältere Aufrufe konnten nicht geladen werden"
                (retry)="calls.reload()"
              />
            } @else if (hasMoreCalls()) {
              <div>
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="calls.isLoading()"
                  [disabled]="calls.isLoading()"
                  (click)="olderCalls()"
                >
                  Ältere Aufrufe laden
                </button>
              </div>
            }
          }
        </div>
      </z-panel>
    }
  `,
})
export class LlmPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);

  private static readonly PAGE = 50;

  protected readonly isAdmin = this.session.isAdmin;
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  /** Adapters exist, but none of them is enabled and UP. */
  protected readonly readyCount = computed(() => {
    const list = this.adapters.hasValue() ? this.adapters.value() : [];
    return list.filter((a) => a.enabled && a.state.health === 'UP').length;
  });
  protected readonly noneUp = computed(() => {
    const list = this.adapters.hasValue() ? this.adapters.value() : [];
    return list.length > 0 && this.readyCount() === 0;
  });
  protected readonly readinessSummary = computed(() => {
    const list = this.adapters.hasValue() ? this.adapters.value() : [];
    const total = list.length;
    const ready = this.readyCount();
    const disabled = list.filter((a) => !a.enabled).length;
    const base = `${ready} von ${total} Adaptern bereit`;
    return disabled > 0 ? `${base} (${disabled} deaktiviert)` : base;
  });
  protected readonly active = signal<ActiveSession | null>(null);
  protected readonly installing = signal<ReadonlySet<string>>(new Set());
  protected readonly uninstalling = signal<ReadonlySet<string>>(new Set());
  protected readonly probing = signal<ReadonlySet<string>>(new Set());
  protected readonly loggingIn = signal<ReadonlySet<string>>(new Set());
  protected readonly unpausing = signal<ReadonlySet<string>>(new Set());
  protected readonly uploadingFor = signal<ReadonlySet<string>>(new Set());
  protected readonly uploadFor = signal<Adapter | null>(null);

  protected readonly dayOptions: ZSegmentOption[] = [
    { value: '1', label: '24 Stunden' },
    { value: '7', label: '7 Tage' },
    { value: '30', label: '30 Tage' },
  ];
  protected readonly days = signal('7');
  protected readonly callStatuses = Object.entries(CALL_STATUS).map(([value, s]) => ({
    value,
    label: s.label,
  }));
  protected readonly callAdapter = signal('');
  protected readonly callStatus = signal('');
  protected readonly hasCallFilter = computed(
    () => Boolean(this.callAdapter() || this.callStatus()),
  );
  protected readonly callCountLabel = computed(() => {
    const count = this.callList().length;
    if (this.calls.isLoading() && count === 0) {
      return '';
    }
    return count === 1 ? '1 Aufruf angezeigt' : `${formatNumber(count)} Aufrufe angezeigt`;
  });
  private readonly callBefore = signal<{ createdAt: string; id: string } | undefined>(undefined);
  private readonly olderPages = signal<LLMCall[]>([]);

  protected readonly adapters = resource({
    loader: ({ abortSignal }) => this.api.adapters(abortSignal),
  });
  protected readonly stats = resource({
    params: () => Number(this.days()),
    loader: ({ params, abortSignal }) => this.api.llmStats(params, abortSignal),
  });
  protected readonly jobs = resource({
    loader: ({ abortSignal }) => this.api.llmJobs({ status: 'FAILED', limit: 50 }, abortSignal),
  });
  protected readonly calls = resource({
    params: () =>
      this.isAdmin()
        ? {
            adapter: this.callAdapter() || undefined,
            status: this.callStatus() || undefined,
            before: this.callBefore()?.createdAt,
            beforeId: this.callBefore()?.id,
            limit: LlmPage.PAGE,
          }
        : undefined,
    loader: ({ params, abortSignal }) => this.api.llmCalls(params, abortSignal),
  });
  private readonly callItems = computed(() => resourceValue(this.calls) ?? []);
  protected readonly callList = computed(() => [...this.olderPages(), ...this.callItems()]);
  protected readonly hasMoreCalls = computed(() => this.callItems().length === LlmPage.PAGE);

  protected readonly date = formatDateTime;
  protected readonly num = formatNumber;
  protected readonly duration = formatDuration;
  protected health(a: Adapter) {
    return statusOf(ADAPTER_HEALTH, a.state.health);
  }
  /** What an admin does next for an adapter in its state, or '' when nothing is needed. */
  protected hint(a: Adapter): string {
    return a.enabled ? (HEALTH_HINT[a.state.health] ?? '') : (HEALTH_HINT.DISABLED ?? '');
  }
  protected jobStatus(s: string) {
    return statusOf(JOB_STATUS, s);
  }
  protected callStatusLabel(s: string) {
    return statusOf(CALL_STATUS, s);
  }
  protected readonly rate = formatPercent;
  protected rateLevel(s: Pick<AdapterStats, 'errors' | 'calls'>) {
    return errorRateLevel(errorRate(s));
  }
  protected readonly statsTotal = computed(() =>
    statsTotals(this.stats.hasValue() ? this.stats.value() : []),
  );
  protected readonly periodLabel = computed(() =>
    this.days() === '1' ? 'in den letzten 24 Stunden' : `in den letzten ${this.days()} Tagen`,
  );
  /** Display name of an adapter id from the stats, falling back to the id. */
  protected adapterName(id: string): string {
    return (
      (this.adapters.hasValue() ? this.adapters.value() : []).find((a) => a.id === id)
        ?.displayName ?? id
    );
  }

  protected setCallFilter(kind: 'adapter' | 'status', value: string): void {
    this.olderPages.set([]);
    this.callBefore.set(undefined);
    (kind === 'adapter' ? this.callAdapter : this.callStatus).set(value);
  }

  protected resetCallFilters(): void {
    this.olderPages.set([]);
    this.callBefore.set(undefined);
    this.callAdapter.set('');
    this.callStatus.set('');
  }

  protected olderCalls(): void {
    if (this.calls.isLoading()) {
      return;
    }
    const current = this.callItems();
    const last = current[current.length - 1];
    if (last) {
      this.olderPages.update((old) => [...old, ...current]);
      this.callBefore.set({ createdAt: last.createdAt, id: last.id });
    }
  }

  protected install(adapter: Adapter): void {
    if (this.installing().has(adapter.id)) {
      return;
    }
    this.dialog
      .open<boolean, Adapter, InstallDialog>(InstallDialog, { data: adapter })
      .closed.subscribe(async (accepted) => {
        if (!accepted || this.installing().has(adapter.id)) {
          return;
        }
        this.setBusy(this.installing, adapter.id, true);
        try {
          const { sessionId } = await this.api.installAdapter(adapter.id);
          this.active.set({ id: sessionId, title: `Installation: ${adapter.displayName}` });
        } catch (e) {
          this.toast.error(errorMessage(e));
        } finally {
          this.setBusy(this.installing, adapter.id, false);
        }
      });
  }

  private setBusy(
    target: { update: (fn: (prev: ReadonlySet<string>) => ReadonlySet<string>) => void },
    id: string,
    busy: boolean,
  ): void {
    target.update((prev) => {
      const next = new Set(prev);
      if (busy) {
        next.add(id);
      } else {
        next.delete(id);
      }
      return next;
    });
  }

  protected async login(adapter: Adapter): Promise<void> {
    if (this.loggingIn().has(adapter.id)) {
      return;
    }
    this.setBusy(this.loggingIn, adapter.id, true);
    try {
      const { sessionId } = await this.api.loginAdapter(adapter.id);
      this.active.set({ id: sessionId, title: `Anmeldung: ${adapter.displayName}` });
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.setBusy(this.loggingIn, adapter.id, false);
    }
  }

  protected uninstall(adapter: Adapter): void {
    if (this.uninstalling().has(adapter.id)) {
      return;
    }
    this.dialog
      .confirm({
        title: `${adapter.displayName} entfernen?`,
        body: 'Die CLI wird vom Volume des Workers gelöscht. Anmeldung und Token bleiben gespeichert.',
        confirmLabel: 'CLI entfernen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.uninstalling().has(adapter.id)) {
          return;
        }
        this.setBusy(this.uninstalling, adapter.id, true);
        try {
          const { sessionId } = await this.api.uninstallAdapter(adapter.id);
          this.active.set({ id: sessionId, title: `Entfernen: ${adapter.displayName}` });
        } catch (e) {
          this.toast.error(errorMessage(e));
        } finally {
          this.setBusy(this.uninstalling, adapter.id, false);
        }
      });
  }

  protected token(adapter: Adapter): void {
    this.dialog
      .open<string, TextDialogData, TextDialog>(TextDialog, {
        data: {
          title: `Token für ${adapter.displayName}`,
          body: 'Das Token wird verschlüsselt gespeichert und nicht wieder angezeigt.',
          label: 'Token',
          confirmLabel: 'Token speichern',
          inputType: 'password',
          mono: true,
          requiredMessage: 'Füge das Token ein.',
        },
      })
      .closed.subscribe(async (value) => {
        if (!value) {
          return;
        }
        try {
          await this.api.setAdapterToken(adapter.id, value);
          this.toast.success('Token gespeichert');
          this.adapters.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }

  protected async uploadFile(input: HTMLInputElement): Promise<void> {
    const file = input.files?.[0];
    const adapter = this.uploadFor();
    this.uploadFor.set(null);
    input.value = '';
    if (!file || !adapter || this.uploadingFor().has(adapter.id)) {
      return;
    }
    this.setBusy(this.uploadingFor, adapter.id, true);
    try {
      await this.api.uploadCredentials(adapter.id, file, file.name);
      this.toast.success(`Zugangsdaten für ${adapter.displayName} hochgeladen`);
      this.adapters.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.setBusy(this.uploadingFor, adapter.id, false);
    }
  }

  protected async probe(adapter: Adapter): Promise<void> {
    if (this.probing().has(adapter.id)) {
      return;
    }
    this.setBusy(this.probing, adapter.id, true);
    try {
      const state = await this.api.probeAdapter(adapter.id);
      const label = `${adapter.displayName}: ${statusOf(ADAPTER_HEALTH, state.health).label}`;
      const reason = state.health !== 'UP' ? state.lastProbeMessage : '';
      this.toast.show(reason ? `${label} – ${reason}` : label, {
        status: state.health === 'UP' ? 'success' : 'warning',
      });
      this.adapters.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.setBusy(this.probing, adapter.id, false);
    }
  }

  protected async unpause(adapter: Adapter): Promise<void> {
    if (this.unpausing().has(adapter.id)) {
      return;
    }
    this.setBusy(this.unpausing, adapter.id, true);
    try {
      await this.api.unpauseAdapter(adapter.id);
      this.toast.success(`Pause von ${adapter.displayName} aufgehoben`);
      this.adapters.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.setBusy(this.unpausing, adapter.id, false);
    }
  }

  protected readonly retrying = signal<ReadonlySet<string>>(new Set());

  protected async retry(job: LLMJob): Promise<void> {
    if (this.retrying().has(job.id)) {
      return;
    }
    this.setBusy(this.retrying, job.id, true);
    try {
      await this.api.retryJob(job.id);
      this.toast.success('Job wird erneut ausgeführt');
      this.jobs.reload();
      this.stats.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.setBusy(this.retrying, job.id, false);
    }
  }
}
