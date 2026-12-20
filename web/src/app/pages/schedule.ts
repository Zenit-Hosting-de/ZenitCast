import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import {
  Component,
  ElementRef,
  computed,
  inject,
  resource,
  signal,
  viewChild,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { actionErrorMessage, isStaleError, sanitizeErrorText } from '../shared/action-error';
import { MoveDialog, MoveDialogData, MoveResult } from './move-dialog';
import {
  PUBLICATION_STATUS,
  SCHEDULE_STATUS,
  WEEKDAYS,
  formatDateTime,
  fromLocalInput,
  platformName,
  statusOf,
  toLocalInput,
} from '../core/format';
import { PlatformInfo, ScheduleListItem, TimeSlot } from '../core/models';
import { Session } from '../core/session';
import { DatePreview } from '../shared/date-preview';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { excerpt } from '../shared/report';
import { resourceValue } from '../shared/resource';

const DAY = 24 * 60 * 60 * 1000;

const dayHeadingFormat = new Intl.DateTimeFormat('de-DE', {
  weekday: 'long',
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
});

const timeOnlyFormat = new Intl.DateTimeFormat('de-DE', {
  hour: '2-digit',
  minute: '2-digit',
});

function localDayKey(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return 'unknown';
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

function localDayLabel(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? 'Ohne Datum' : dayHeadingFormat.format(d);
}

function localTimeLabel(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? '–' : `${timeOnlyFormat.format(d)} Uhr`;
}

type TimeframeFilter = 'all' | 'today' | 'week';

function matchesTimeframe(iso: string, timeframe: TimeframeFilter, now = new Date()): boolean {
  if (timeframe === 'all') {
    return true;
  }
  const target = new Date(iso);
  if (Number.isNaN(target.getTime())) {
    return false;
  }
  if (timeframe === 'today') {
    return localDayKey(iso) === localDayKey(now.toISOString());
  }
  const startOfToday = new Date(now);
  startOfToday.setHours(0, 0, 0, 0);
  const t = target.getTime();
  return t >= startOfToday.getTime() && t <= now.getTime() + 7 * DAY;
}

interface CalendarDayGroup {
  key: string;
  label: string;
  entries: ScheduleListItem[];
}

/**
 * Entries the page shows at most. It asks for one more, so it can tell the
 * user that the list is cut instead of dropping entries silently.
 */
export const SCHEDULE_LIMIT = 1000;

function safeExternalUrl(raw: string | undefined): string | null {
  const value = (raw ?? '').trim();
  if (!value) {
    return null;
  }
  try {
    const parsed = new URL(value);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.toString() : null;
  } catch {
    return null;
  }
}

interface SlotDialogData {
  platforms: PlatformInfo[];
}

/** New time slot. */
@Component({
  selector: 'app-slot-dialog',
  imports: [DatePreview, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput, ZSelect],
  template: `
    <z-dialog title="Zeitslot anlegen">
      <form
        id="slot-form"
        class="app-form"
        novalidate
        [attr.aria-busy]="busy() ? 'true' : null"
        (submit)="$event.preventDefault(); save()"
      >
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{
            error()
          }}</z-alert>
        }
        <z-field label="Plattform" for="slot-platform">
          <z-select>
            <select
              #platformSelect
              id="slot-platform"
              [value]="platform()"
              (change)="platform.set($any($event.target).value)"
            >
              @for (p of data.platforms; track p.id) {
                <option [value]="p.id">{{ p.displayName }}</option>
              }
            </select>
          </z-select>
        </z-field>
        <z-field label="Wochentag" for="slot-day">
          <z-select>
            <select
              id="slot-day"
              [value]="weekday()"
              (change)="weekday.set($any($event.target).value)"
            >
              @for (d of weekdays; track $index) {
                <option [value]="'' + $index" [selected]="'' + $index === weekday()">
                  {{ d }}
                </option>
              }
            </select>
          </z-select>
        </z-field>
        <z-field label="Uhrzeit" for="slot-time">
          <input
            #timeInput
            zInput
            mono
            id="slot-time"
            type="time"
            aria-describedby="slot-time-preview"
            [value]="time()"
            (input)="time.set($any($event.target).value)"
          />
          <app-date-preview id="slot-time-preview" [value]="time()" />
        </z-field>
        <z-field label="Zeitzone" for="slot-tz" hint="IANA-Name, zum Beispiel Europe/Berlin.">
          <input
            #tzInput
            zInput
            mono
            id="slot-tz"
            [value]="timezone()"
            (input)="timezone.set($any($event.target).value)"
          />
        </z-field>
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="slot-form" [loading]="busy()">
          Zeitslot anlegen
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class SlotDialog {
  protected readonly data = inject<SlotDialogData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<TimeSlot>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly weekdays = WEEKDAYS;
  protected readonly platform = signal(this.data.platforms[0]?.id ?? '');
  protected readonly weekday = signal('1');
  protected readonly time = signal('18:00');
  protected readonly timezone = signal(Intl.DateTimeFormat().resolvedOptions().timeZone);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly platformSelect = viewChild<ElementRef<HTMLSelectElement>>('platformSelect');
  private readonly timeInput = viewChild<ElementRef<HTMLInputElement>>('timeInput');
  private readonly tzInput = viewChild<ElementRef<HTMLInputElement>>('tzInput');

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    const timezone = this.timezone().trim();
    const match = /^(\d{2}):(\d{2})$/.exec(this.time());
    const validTime = !!match && Number(match[1]) < 24 && Number(match[2]) < 60;
    if (!this.platform() || !validTime) {
      this.error.set('Wähle Plattform und Uhrzeit.');
      if (!this.platform()) {
        this.platformSelect()?.nativeElement.focus();
      } else {
        this.timeInput()?.nativeElement.focus();
      }
      return;
    }
    if (!timezone) {
      this.error.set('Gib eine Zeitzone an.');
      this.tzInput()?.nativeElement.focus();
      return;
    }
    this.busy.set(true);
    this.ref.disableClose = true;
    this.error.set('');
    try {
      this.ref.close(
        await this.api.createSlot({
          platform: this.platform(),
          weekday: Number(this.weekday()),
          localTime: this.time(),
          timezone,
          active: true,
        }),
      );
    } catch (e) {
      this.error.set(actionErrorMessage(e));
    } finally {
      this.ref.disableClose = false;
      this.busy.set(false);
    }
  }
}

/** Planned posts as a table or day-grouped calendar view, plus time slots. */
@Component({
  selector: 'app-schedule-page',
  imports: [
    DatePreview,
    LoadError,
    Loading,
    RouterLink,
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZInput,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  styles: [
    `
      .sched-filters > z-field {
        min-width: 0;
      }

      .sched-quickbar {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-3);
        min-width: 0;
      }

      .sched-quickbar__meta {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
      }

      .sched-panel-actions {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
        max-width: 100%;
      }

      .sched-pub {
        display: grid;
        gap: var(--space-1);
        justify-items: start;
        min-width: 0;
      }

      .sched-pub__head {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
      }

      .sched-pub__error {
        margin: 0;
        max-width: min(100%, var(--measure));
        padding: var(--space-1) var(--space-2);
        border-radius: var(--radius-sm);
        background: var(--danger-subtle);
        color: var(--danger);
        overflow-wrap: anywhere;
      }

      .sched-pub__meta {
        color: var(--text-subtle);
      }

      .sched-calendar {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: var(--space-4);
        padding: var(--space-4);
        min-width: 0;
      }

      .sched-day {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: var(--space-3);
        min-width: 0;
      }

      .sched-day + .sched-day {
        padding-block-start: var(--space-4);
        border-top: thin solid var(--border);
      }

      .sched-day__head {
        display: flex;
        flex-wrap: wrap;
        align-items: baseline;
        justify-content: space-between;
        gap: var(--space-2);
        min-width: 0;
      }

      .sched-day__title {
        margin: 0;
        font-family: var(--font-display);
        font-size: inherit;
        font-weight: 600;
        color: var(--text);
      }

      .sched-day__list {
        list-style: none;
        margin: 0;
        padding: 0;
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: var(--space-3);
        min-width: 0;
      }

      .sched-entry {
        display: grid;
        grid-template-columns: minmax(0, 1fr);
        gap: var(--space-2);
        padding: var(--space-3);
        border: thin solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface-raised);
        min-width: 0;
      }

      .sched-entry--failed {
        border-inline-start: 0.25rem solid var(--danger);
      }

      .sched-row--failed > td:first-child {
        border-inline-start: 0.1875rem solid var(--danger);
      }

      .sched-entry__top {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-2);
        min-width: 0;
      }

      .sched-entry__meta {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
        min-width: 0;
      }

      .sched-entry__text {
        margin: 0;
        overflow-wrap: anywhere;
      }

      .sched-entry__actions {
        justify-content: flex-start;
      }

      @media (min-width: 48rem) {
        .sched-entry__actions {
          justify-content: flex-end;
        }
      }
    `,
  ],
  template: `
    <z-page-header
      title="Termine"
      sub="Geplante und veröffentlichte Posts im gewählten Zeitraum."
    />
    <div class="app-row app-row--top sched-filters">
      <z-field label="Von" for="sched-from">
        <input
          zInput
          mono
          id="sched-from"
          type="datetime-local"
          aria-describedby="sched-from-preview"
          [value]="from()"
          (change)="from.set($any($event.target).value)"
        />
        <app-date-preview id="sched-from-preview" [value]="from()" />
      </z-field>
      <z-field
        label="Bis"
        for="sched-to"
        [error]="rangeInvalid() ? 'Das Enddatum darf nicht vor dem Startdatum liegen.' : ''"
      >
        <input
          zInput
          mono
          id="sched-to"
          type="datetime-local"
          aria-describedby="sched-to-preview"
          [invalid]="rangeInvalid()"
          [value]="to()"
          (change)="to.set($any($event.target).value)"
        />
        <app-date-preview id="sched-to-preview" [value]="to()" />
      </z-field>
      <z-field label="Plattform" for="sched-platform">
        <z-select>
          <select
            id="sched-platform"
            [value]="platform()"
            (change)="platform.set($any($event.target).value)"
          >
            <option value="">Alle Plattformen</option>
            @for (p of resourceValue(platforms) ?? []; track p.id) {
              <option [value]="p.id">{{ p.displayName }}</option>
            }
          </select>
        </z-select>
      </z-field>
    </div>

    @if (rangeInvalid()) {
      <z-alert role="alert" status="danger" title="Ungültiger Zeitraum" icon="error">
        Das Startdatum darf nicht nach dem Enddatum liegen.
      </z-alert>
    } @else if (entries.error()) {
      <app-load-error [error]="entries.error()" (retry)="entries.reload()" />
    } @else if (entries.isLoading() && !entries.hasValue()) {
      <app-loading label="Termine werden geladen" />
    } @else {
      @if (truncated()) {
        <z-alert status="warning" title="Nicht alle Termine angezeigt" icon="warning">
          Es werden nur die ersten {{ limit }} Termine im Zeitraum angezeigt. Wähle einen kürzeren
          Zeitraum oder eine Plattform, um die übrigen zu sehen.
        </z-alert>
      }
      <div class="sched-quickbar">
        <z-segment
          [options]="timeframeOptions"
          [(value)]="timeframe"
          ariaLabel="Zeitraum"
        />
        @if (!rangeInvalid() && entries.hasValue() && !entries.error()) {
          <div class="sched-quickbar__meta">
            <span
              [class]="timeframe() !== 'all' ? 'z-muted' : 'z-visually-hidden'"
              role="status"
              aria-live="polite"
              aria-atomic="true"
              data-testid="sched-count"
            >
              @if (timeframe() !== 'all') {
                {{ filtered().length }} von {{ sorted().length }}
                {{ sorted().length === 1 ? 'Termin' : 'Terminen' }} ({{ currentTimeframeLabel() }})
              } @else {
                {{ sorted().length === 1 ? '1 Termin' : sorted().length + ' Termine' }}
              }
            </span>
          </div>
        }
      </div>
      <z-panel title="Termine" headingLevel="2" flush>
        <div zPanelActions class="sched-panel-actions">
          @if (failedCount() > 0) {
            <z-badge status="danger" dot data-testid="sched-failed-badge">
              {{ failedCount() === 1 ? '1 fehlgeschlagen' : failedCount() + ' fehlgeschlagen' }}
            </z-badge>
          }
          <z-segment [options]="viewOptions" [(value)]="view" ariaLabel="Ansicht" />
        </div>
        @if (entries.isLoading() && entries.hasValue()) {
          <p class="z-visually-hidden" role="status">Termine werden aktualisiert</p>
        }
        <div [attr.aria-busy]="entries.isLoading() ? 'true' : null">
          @if (sorted().length === 0) {
            <z-empty-state title="Keine Termine im Zeitraum">
              Gib Entwürfe frei und plane sie in der Freigabe ein, oder wähle einen anderen
              Zeitraum.
            </z-empty-state>
          } @else if (filtered().length === 0) {
            <z-empty-state title="Keine Termine im gewählten Zeitraum">
              Für „{{ currentTimeframeLabel() }}“ gibt es unter den geladenen Terminen keine
              Einträge.
              <div zEmptyAction>
                <button zBtn="secondary" size="sm" type="button" (click)="timeframe.set('all')">
                  Alle Termine anzeigen
                </button>
              </div>
            </z-empty-state>
          } @else if (view() === 'calendar') {
            <div class="sched-calendar" role="region" aria-label="Termine als Kalender">
              @for (day of calendarDays(); track day.key) {
                <section class="sched-day" [attr.aria-labelledby]="'sched-day-' + day.key">
                  <div class="sched-day__head">
                    <h3 class="sched-day__title" [id]="'sched-day-' + day.key">{{ day.label }}</h3>
                    <span class="z-subtle">
                      {{ day.entries.length === 1 ? '1 Termin' : day.entries.length + ' Termine' }}
                    </span>
                  </div>
                  <ul class="sched-day__list">
                    @for (e of day.entries; track e.id) {
                      <li class="sched-entry" [class.sched-entry--failed]="e.status === 'FAILED'">
                        <div class="sched-entry__top">
                          <div class="sched-entry__meta">
                            <span class="z-mono">{{ timeOnly(e.plannedAt) }}</span>
                            <z-badge status="neutral">{{
                              platformLabel(e.draft.platform)
                            }}</z-badge>
                            @if (e.recurrenceId) {
                              <z-badge status="neutral">wiederholt</z-badge>
                            }
                          </div>
                          <div class="sched-entry__meta">
                            <z-badge [status]="scheduleStatus(e.status).badge" dot>{{
                              scheduleStatus(e.status).label
                            }}</z-badge>
                            @if (e.status === 'DUE') {
                              <span class="z-subtle">Wird gesendet</span>
                            }
                          </div>
                        </div>
                        <p class="sched-entry__text">
                          <a [routerLink]="['/review', e.draftId]">{{ excerpt(e.draft.text) }}</a>
                        </p>
                        @if (e.publication; as p) {
                          <div class="sched-pub">
                            <div class="sched-pub__head">
                              <z-badge [status]="publicationStatus(p.status).badge">{{
                                publicationStatus(p.status).label
                              }}</z-badge>
                              @if (safeUrl(p.externalUrl); as url) {
                                <a
                                  zBtn="secondary"
                                  size="sm"
                                  [href]="url"
                                  target="_blank"
                                  rel="noopener noreferrer"
                                >
                                  Beitrag öffnen <span aria-hidden="true">↗</span
                                  ><span class="z-visually-hidden">
                                    {{ rowName(e) }} (öffnet in neuem Tab)</span
                                  >
                                </a>
                              }
                            </div>
                            @if (p.publishedAt) {
                              <div class="sched-pub__meta z-mono">{{ date(p.publishedAt) }}</div>
                            } @else if (p.status === 'FAILED' && p.attempts > 0) {
                              <div class="sched-pub__meta">
                                {{ p.attempts === 1 ? '1 Versuch' : p.attempts + ' Versuche' }}
                              </div>
                            } @else if (p.attempts > 1) {
                              <div class="sched-pub__meta">{{ p.attempts }} Versuche</div>
                            }
                            @if (p.lastError) {
                              <div class="sched-pub__error" role="note">
                                {{ sanitizeError(p.lastError) }}
                              </div>
                            }
                          </div>
                        } @else if (e.status === 'FAILED') {
                          <div class="sched-pub">
                            <div class="sched-pub__error">Nicht an die Plattform gesendet.</div>
                            <div class="z-muted">
                              Den Grund zeigt der
                              <a [routerLink]="['/review', e.draftId]"
                                >Verlauf des Entwurfs<span class="z-visually-hidden">
                                  {{ rowName(e) }}</span
                                ></a
                              >.
                            </div>
                          </div>
                        }
                        @if (canReview() && (e.status === 'PLANNED' || e.status === 'FAILED')) {
                          <div class="app-actions sched-entry__actions">
                            @if (e.status === 'PLANNED') {
                              <button zBtn="ghost" size="sm" type="button" (click)="move(e)">
                                Verschieben<span class="z-visually-hidden"> {{ rowName(e) }}</span>
                              </button>
                              <button zBtn="ghost" size="sm" type="button" (click)="cancel(e)">
                                Absagen<span class="z-visually-hidden"> {{ rowName(e) }}</span>
                              </button>
                            }
                            @if (e.status === 'FAILED') {
                              <button
                                zBtn="secondary"
                                size="sm"
                                type="button"
                                [loading]="retrying() === e.id"
                                [disabled]="retrying() !== null"
                                [attr.aria-busy]="retrying() === e.id ? 'true' : null"
                                (click)="retry(e)"
                              >
                                Erneut versuchen<span class="z-visually-hidden">
                                  {{ rowName(e) }}</span
                                >
                              </button>
                            }
                          </div>
                        }
                      </li>
                    }
                  </ul>
                </section>
              }
            </div>
          } @else {
            <z-table-container ariaLabel="Termine">
              <table zTable>
                <thead>
                  <tr>
                    <th>Termin</th>
                    <th>Plattform</th>
                    <th>Text</th>
                    <th>Status</th>
                    <th>Veröffentlichung</th>
                    <th><span class="z-visually-hidden">Aktionen</span></th>
                  </tr>
                </thead>
                <tbody>
                  @for (e of filtered(); track e.id) {
                    <tr [class.sched-row--failed]="e.status === 'FAILED'">
                      <td class="z-mono">
                        {{ date(e.plannedAt) }}
                        @if (e.recurrenceId) {
                          <div class="z-subtle">wiederholt</div>
                        }
                      </td>
                      <td>{{ platformLabel(e.draft.platform) }}</td>
                      <td>
                        <a [routerLink]="['/review', e.draftId]">{{ excerpt(e.draft.text) }}</a>
                      </td>
                      <td>
                        <z-badge [status]="scheduleStatus(e.status).badge" dot>{{
                          scheduleStatus(e.status).label
                        }}</z-badge>
                        @if (e.status === 'DUE') {
                          <div class="z-subtle">Wird gesendet</div>
                        }
                      </td>
                      <td>
                        @if (e.publication; as p) {
                          <div class="sched-pub">
                            <div class="sched-pub__head">
                              <z-badge [status]="publicationStatus(p.status).badge">{{
                                publicationStatus(p.status).label
                              }}</z-badge>
                              @if (safeUrl(p.externalUrl); as url) {
                                <a
                                  zBtn="secondary"
                                  size="sm"
                                  [href]="url"
                                  target="_blank"
                                  rel="noopener noreferrer"
                                >
                                  Beitrag öffnen <span aria-hidden="true">↗</span
                                  ><span class="z-visually-hidden">
                                    {{ rowName(e) }} (öffnet in neuem Tab)</span
                                  >
                                </a>
                              }
                            </div>
                            @if (p.publishedAt) {
                              <div class="sched-pub__meta z-mono">{{ date(p.publishedAt) }}</div>
                            } @else if (p.status === 'FAILED' && p.attempts > 0) {
                              <div class="sched-pub__meta">
                                {{ p.attempts === 1 ? '1 Versuch' : p.attempts + ' Versuche' }}
                              </div>
                            } @else if (p.attempts > 1) {
                              <div class="sched-pub__meta">{{ p.attempts }} Versuche</div>
                            }
                            @if (p.lastError) {
                              <div class="sched-pub__error" role="note">
                                {{ sanitizeError(p.lastError) }}
                              </div>
                            }
                          </div>
                        } @else if (e.status === 'FAILED') {
                          <!-- Failed before a publication existed (e.g. platform disabled,
                               account missing): the reason is in the draft's history. -->
                          <div class="sched-pub">
                            <div class="sched-pub__error">Nicht an die Plattform gesendet.</div>
                            <div class="z-muted">
                              Den Grund zeigt der
                              <a [routerLink]="['/review', e.draftId]"
                                >Verlauf des Entwurfs<span class="z-visually-hidden">
                                  {{ rowName(e) }}</span
                                ></a
                              >.
                            </div>
                          </div>
                        } @else {
                          <span class="z-subtle">–</span>
                        }
                      </td>
                      <td>
                        @if (canReview()) {
                          <div class="app-actions">
                            @if (e.status === 'PLANNED') {
                              <button zBtn="ghost" size="sm" type="button" (click)="move(e)">
                                Verschieben<span class="z-visually-hidden"> {{ rowName(e) }}</span>
                              </button>
                              <button zBtn="ghost" size="sm" type="button" (click)="cancel(e)">
                                Absagen<span class="z-visually-hidden"> {{ rowName(e) }}</span>
                              </button>
                            }
                            @if (e.status === 'FAILED') {
                              <button
                                zBtn="secondary"
                                size="sm"
                                type="button"
                                [loading]="retrying() === e.id"
                                [disabled]="retrying() !== null"
                                [attr.aria-busy]="retrying() === e.id ? 'true' : null"
                                (click)="retry(e)"
                              >
                                Erneut versuchen<span class="z-visually-hidden">
                                  {{ rowName(e) }}</span
                                >
                              </button>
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
        </div>
      </z-panel>
    }

    <z-panel title="Zeitslots" headingLevel="2" flush>
      @if (isAdmin()) {
        <button zPanelActions zBtn="secondary" size="sm" type="button" (click)="addSlot()">
          Zeitslot anlegen
        </button>
      }
      @if (slots.error()) {
        <app-load-error [error]="slots.error()" (retry)="slots.reload()" />
      } @else if (slots.isLoading() && !slots.hasValue()) {
        <div class="app-panel-inset">
          <app-loading label="Zeitslots werden geladen" [rows]="2" />
        </div>
      } @else if ((resourceValue(slots) ?? []).length === 0) {
        <z-empty-state title="Keine Zeitslots">
          Zeitslots legen fest, wann Posts mit „Nächster Zeitslot“ erscheinen. Ohne aktiven Zeitslot
          nutzt eine Plattform ihre Standard-Slots aus der Konfiguration.
        </z-empty-state>
      } @else {
        <z-table-container ariaLabel="Zeitslots">
          <table zTable>
            <thead>
              <tr>
                <th>Plattform</th>
                <th>Wochentag</th>
                <th>Uhrzeit</th>
                <th>Zeitzone</th>
                <th>Aktiv</th>
                <th><span class="z-visually-hidden">Aktionen</span></th>
              </tr>
            </thead>
            <tbody>
              @for (s of resourceValue(slots) ?? []; track s.id) {
                <tr>
                  <td>{{ platformLabel(s.platform) }}</td>
                  <td>{{ weekdays[s.weekday] }}</td>
                  <td class="z-mono">{{ s.localTime }}</td>
                  <td class="z-mono">{{ s.timezone }}</td>
                  <td>
                    <z-toggle
                      [checked]="s.active"
                      [disabled]="!isAdmin()"
                      [ariaLabel]="slotName(s) + ' aktiv'"
                      (checkedChange)="toggleSlot(s, $event)"
                    />
                  </td>
                  <td>
                    @if (isAdmin()) {
                      <div class="app-actions">
                        <button zBtn="ghost" size="sm" type="button" (click)="deleteSlot(s)">
                          Löschen<span class="z-visually-hidden"> {{ slotName(s) }}</span>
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

    @if (defaultSlots().length > 0) {
      <z-panel title="Standard-Slots" headingLevel="2" flush>
        <z-table-container ariaLabel="Standard-Slots">
          <table zTable>
            <caption class="z-muted">
              Aus dem Konfigurationsdokument „platforms“, nur lesbar. Sie gelten in der Zeitzone der
              Konfiguration und nur für Plattformen ohne aktiven Zeitslot.
            </caption>
            <thead>
              <tr>
                <th>Plattform</th>
                <th>Wochentag</th>
                <th>Uhrzeit</th>
                <th>Verwendet</th>
              </tr>
            </thead>
            <tbody>
              @for (d of defaultSlots(); track $index) {
                <tr>
                  <td>
                    {{ platformLabel(d.platform) }} <z-badge status="neutral">Standard</z-badge>
                  </td>
                  <td>{{ weekdays[d.weekday] }}</td>
                  <td class="z-mono">{{ d.time }}</td>
                  <td>{{ d.used ? 'Ja' : 'Nein, eigene Zeitslots aktiv' }}</td>
                </tr>
              }
            </tbody>
          </table>
        </z-table-container>
      </z-panel>
    }
  `,
})
export class SchedulePage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);

  protected readonly timeframeOptions: ZSegmentOption[] = [
    { value: 'all', label: 'Alle' },
    { value: 'today', label: 'Heute' },
    { value: 'week', label: 'Nächste 7 Tage' },
  ];
  protected readonly timeframe = signal<string>('all');
  protected readonly currentTimeframeLabel = computed(
    () =>
      this.timeframeOptions.find((o) => o.value === this.timeframe())?.label ??
      this.timeframeOptions[0].label,
  );
  protected readonly viewOptions: ZSegmentOption[] = [
    { value: 'list', label: 'Liste' },
    { value: 'calendar', label: 'Kalender' },
  ];
  protected readonly view = signal('list');
  protected readonly resourceValue = resourceValue;
  protected readonly from = signal(toLocalInput(new Date(Date.now() - DAY).toISOString()));
  protected readonly to = signal(toLocalInput(new Date(Date.now() + 30 * DAY).toISOString()));
  protected readonly platform = signal('');
  protected readonly rangeInvalid = computed(() => {
    const from = fromLocalInput(this.from());
    const to = fromLocalInput(this.to());
    return !!from && !!to && Date.parse(from) > Date.parse(to);
  });
  protected readonly retrying = signal<string | null>(null);
  protected readonly weekdays = WEEKDAYS;
  protected readonly canReview = computed(() => this.session.hasRole('REVIEWER'));
  protected readonly isAdmin = this.session.isAdmin;

  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });
  protected readonly slots = resource({ loader: ({ abortSignal }) => this.api.slots(abortSignal) });
  /** Default slots of the "platforms" document (admins only, read-only; empty if unreadable). */
  private readonly platformConfig = resource({
    params: () => (this.isAdmin() ? 'platforms' : undefined),
    loader: ({ params, abortSignal }) =>
      this.api.configDocument(params, abortSignal).catch(() => undefined),
  });
  protected readonly defaultSlots = computed(() => {
    const doc = resourceValue(this.platformConfig)?.data as
      | { platforms?: Record<string, { defaultSlots?: { weekday: number; time: string }[] }> }
      | undefined;
    const active = new Set(
      (resourceValue(this.slots) ?? []).filter((s) => s.active).map((s) => s.platform),
    );
    return Object.entries(doc?.platforms ?? {})
      .sort(([a], [b]) => a.localeCompare(b))
      .flatMap(([platform, rules]) =>
        (rules.defaultSlots ?? []).map((d) => ({ platform, ...d, used: !active.has(platform) })),
      );
  });
  protected readonly entries = resource({
    params: () =>
      this.rangeInvalid()
        ? undefined
        : {
            from: fromLocalInput(this.from()) || undefined,
            to: fromLocalInput(this.to()) || undefined,
            platform: this.platform() || undefined,
            limit: SCHEDULE_LIMIT + 1,
          },
    loader: ({ params, abortSignal }) => this.api.schedule(params, abortSignal),
  });
  protected readonly limit = SCHEDULE_LIMIT;
  /** The server had more entries than the page shows (it sorts by planned time). */
  protected readonly truncated = computed(
    () => (resourceValue(this.entries) ?? []).length > SCHEDULE_LIMIT,
  );
  protected readonly sorted = computed(() =>
    [...(resourceValue(this.entries) ?? [])]
      .sort((a, b) => {
        const ta = Date.parse(a.plannedAt);
        const tb = Date.parse(b.plannedAt);
        const aValid = !Number.isNaN(ta);
        const bValid = !Number.isNaN(tb);
        if (aValid && bValid) {
          return ta - tb;
        }
        if (aValid !== bValid) {
          return aValid ? -1 : 1;
        }
        return a.plannedAt.localeCompare(b.plannedAt);
      })
      .slice(0, SCHEDULE_LIMIT),
  );
  protected readonly filtered = computed(() => {
    const tf = this.timeframe() as TimeframeFilter;
    if (tf === 'all') {
      return this.sorted();
    }
    const now = new Date();
    return this.sorted().filter((entry) => matchesTimeframe(entry.plannedAt, tf, now));
  });
  protected readonly failedCount = computed(
    () => this.filtered().filter((entry) => entry.status === 'FAILED').length,
  );
  protected readonly calendarDays = computed<CalendarDayGroup[]>(() => {
    const groups = new Map<string, CalendarDayGroup>();
    for (const entry of this.filtered()) {
      const key = localDayKey(entry.plannedAt);
      let group = groups.get(key);
      if (!group) {
        group = { key, label: localDayLabel(entry.plannedAt), entries: [] };
        groups.set(key, group);
      }
      group.entries.push(entry);
    }
    return [...groups.values()];
  });

  protected readonly date = formatDateTime;
  protected readonly timeOnly = localTimeLabel;
  protected readonly platformLabel = platformName;
  protected readonly excerpt = excerpt;
  protected readonly safeUrl = safeExternalUrl;
  protected readonly sanitizeError = sanitizeErrorText;
  protected scheduleStatus(s: string) {
    return statusOf(SCHEDULE_STATUS, s);
  }
  protected publicationStatus(s: string) {
    return statusOf(PUBLICATION_STATUS, s);
  }
  /** Names a row for screen readers, which list its buttons without the table. */
  protected rowName(e: ScheduleListItem): string {
    return `Termin ${this.platformLabel(e.draft.platform)} ${this.date(e.plannedAt)}`;
  }
  /** Names a time slot uniquely across platforms for screen readers. */
  protected slotName(s: TimeSlot): string {
    return `Zeitslot ${this.platformLabel(s.platform)} ${this.weekdays[s.weekday]} ${s.localTime}`;
  }

  protected move(entry: ScheduleListItem): void {
    this.dialog
      .open<MoveResult, MoveDialogData, MoveDialog>(MoveDialog, {
        data: {
          entry,
          slots: resourceValue(this.slots) ?? [],
          entries: resourceValue(this.entries) ?? [],
        },
      })
      .closed.subscribe((result) => {
        if (!result) {
          return;
        }
        if ('error' in result) {
          this.actionFailed(result.error);
          return;
        }
        this.toast.success(`Verschoben auf ${formatDateTime(result.entry.plannedAt)}`);
        this.entries.reload();
      });
  }

  protected cancel(entry: ScheduleListItem): void {
    this.dialog
      .confirm({
        title: 'Termin absagen?',
        body: `Der Post am ${formatDateTime(entry.plannedAt)} wird nicht veröffentlicht.`,
        confirmLabel: 'Termin absagen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          await this.api.cancelScheduleEntry(entry.id);
          this.toast.success('Termin abgesagt');
          this.entries.reload();
        } catch (e) {
          this.actionFailed(e);
        }
      });
  }

  /** Shows why an action failed and reloads the entries when the list is outdated. */
  private actionFailed(e: unknown): void {
    this.toast.error(actionErrorMessage(e));
    if (isStaleError(e)) {
      this.entries.reload();
    }
  }

  protected async retry(entry: ScheduleListItem): Promise<void> {
    if (this.retrying()) {
      return;
    }
    this.retrying.set(entry.id);
    try {
      await this.api.retryScheduleEntry(entry.id);
      this.toast.success('Veröffentlichung wird erneut versucht');
      this.entries.reload();
    } catch (e) {
      this.actionFailed(e);
    } finally {
      this.retrying.set(null);
    }
  }

  protected addSlot(): void {
    this.dialog
      .open<TimeSlot, SlotDialogData, SlotDialog>(SlotDialog, {
        data: { platforms: resourceValue(this.platforms) ?? [] },
      })
      .closed.subscribe((slot) => {
        if (slot) {
          this.toast.success('Zeitslot angelegt');
          this.slots.reload();
        }
      });
  }

  protected async toggleSlot(slot: TimeSlot, active: boolean): Promise<void> {
    // Take over what the toggle shows, so the reload after an error switches it back.
    this.slots.update((all) => all?.map((s) => (s.id === slot.id ? { ...s, active } : s)));
    try {
      await this.api.updateSlot(slot.id, { active });
      this.slots.reload();
    } catch (e) {
      this.toast.error(actionErrorMessage(e));
      this.slots.reload();
    }
  }

  protected deleteSlot(slot: TimeSlot): void {
    this.dialog
      .confirm({
        title: 'Zeitslot löschen?',
        body: `${WEEKDAYS[slot.weekday]}, ${slot.localTime} für ${platformName(slot.platform)}. Bereits geplante Posts bleiben bestehen.`,
        confirmLabel: 'Zeitslot löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          await this.api.deleteSlot(slot.id);
          this.slots.reload();
        } catch (e) {
          this.toast.error(actionErrorMessage(e));
        }
      });
  }
}
