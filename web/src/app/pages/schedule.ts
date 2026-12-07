import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, computed, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZEmptyState,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { actionErrorMessage } from '../shared/action-error';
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
import { TextDialog, TextDialogData } from '../shared/text-dialog';

const DAY = 24 * 60 * 60 * 1000;

/**
 * Entries the page shows at most. It asks for one more, so it can tell the
 * user that the list is cut instead of dropping entries silently.
 */
export const SCHEDULE_LIMIT = 1000;

interface SlotDialogData {
  platforms: PlatformInfo[];
}

/** New time slot. */
@Component({
  selector: 'app-slot-dialog',
  imports: [DatePreview, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput, ZSelect],
  template: `
    <z-dialog title="Zeitslot anlegen">
      <div class="app-form">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{
            error()
          }}</z-alert>
        }
        <z-field label="Plattform" for="slot-platform">
          <z-select>
            <select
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
            zInput
            mono
            id="slot-tz"
            [value]="timezone()"
            (input)="timezone.set($any($event.target).value)"
          />
        </z-field>
      </div>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" (click)="ref.close()">Abbrechen</button>
        <button zBtn="primary" type="button" [loading]="busy()" (click)="save()">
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

  protected async save(): Promise<void> {
    if (!this.platform() || !/^\d{2}:\d{2}$/.test(this.time())) {
      this.error.set('Wähle Plattform und Uhrzeit.');
      return;
    }
    this.busy.set(true);
    this.error.set('');
    try {
      this.ref.close(
        await this.api.createSlot({
          platform: this.platform(),
          weekday: Number(this.weekday()),
          localTime: this.time(),
          timezone: this.timezone(),
          active: true,
        }),
      );
    } catch (e) {
      this.error.set(errorMessage(e));
    } finally {
      this.busy.set(false);
    }
  }
}

/** Planned posts as a table (zenit-ui has no calendar yet) and time slots. */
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
    ZEmptyState,
    ZField,
    ZInput,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZSelect,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  template: `
    <z-page-header
      title="Termine"
      sub="Geplante und veröffentlichte Posts im gewählten Zeitraum."
    />
    <div class="app-row app-row--top">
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
      <z-field label="Bis" for="sched-to">
        <input
          zInput
          mono
          id="sched-to"
          type="datetime-local"
          aria-describedby="sched-to-preview"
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
            @for (p of platforms.hasValue() ? platforms.value() : []; track p.id) {
              <option [value]="p.id">{{ p.displayName }}</option>
            }
          </select>
        </z-select>
      </z-field>
    </div>

    @if (entries.error()) {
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
      <z-panel title="Termine" headingLevel="2" flush>
        @if (sorted().length === 0) {
          <z-empty-state title="Keine Termine im Zeitraum">
            Gib Entwürfe frei und plane sie in der Freigabe ein, oder wähle einen anderen Zeitraum.
          </z-empty-state>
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
                @for (e of sorted(); track e.id) {
                  <tr>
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
                    </td>
                    <td>
                      @if (e.publication; as p) {
                        <z-badge [status]="publicationStatus(p.status).badge">{{
                          publicationStatus(p.status).label
                        }}</z-badge>
                        @if (p.externalUrl) {
                          <a [href]="p.externalUrl" target="_blank" rel="noopener"
                            >Ansehen<span class="z-visually-hidden">
                              {{ rowName(e) }} (öffnet den Post in neuem Tab)</span
                            ></a
                          >
                        }
                        @if (p.lastError) {
                          <div class="z-muted">{{ p.lastError }}</div>
                        }
                      } @else if (e.status === 'FAILED') {
                        <!-- Failed before a publication existed (e.g. platform disabled,
                             account missing): the reason is in the draft's history. -->
                        <div class="z-muted">
                          Nicht an die Plattform gesendet. Den Grund zeigt der
                          <a [routerLink]="['/review', e.draftId]"
                            >Verlauf des Entwurfs<span class="z-visually-hidden">
                              {{ rowName(e) }}</span
                            ></a
                          >.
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
                            <button zBtn="secondary" size="sm" type="button" (click)="retry(e)">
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
      } @else if ((slots.value() ?? []).length === 0) {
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
              @for (s of slots.value(); track s.id) {
                <tr>
                  <td>{{ platformLabel(s.platform) }}</td>
                  <td>{{ weekdays[s.weekday] }}</td>
                  <td class="z-mono">{{ s.localTime }}</td>
                  <td class="z-mono">{{ s.timezone }}</td>
                  <td>
                    <z-toggle
                      [checked]="s.active"
                      [disabled]="!isAdmin()"
                      [ariaLabel]="'Zeitslot ' + weekdays[s.weekday] + ' ' + s.localTime + ' aktiv'"
                      (checkedChange)="toggleSlot(s, $event)"
                    />
                  </td>
                  <td>
                    @if (isAdmin()) {
                      <div class="app-actions">
                        <button zBtn="ghost" size="sm" type="button" (click)="deleteSlot(s)">
                          Löschen<span class="z-visually-hidden">
                            Zeitslot {{ weekdays[s.weekday] }} {{ s.localTime }}</span
                          >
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

  protected readonly from = signal(toLocalInput(new Date(Date.now() - DAY).toISOString()));
  protected readonly to = signal(toLocalInput(new Date(Date.now() + 30 * DAY).toISOString()));
  protected readonly platform = signal('');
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
    const doc = this.platformConfig.value()?.data as
      | { platforms?: Record<string, { defaultSlots?: { weekday: number; time: string }[] }> }
      | undefined;
    const active = new Set(
      (this.slots.value() ?? []).filter((s) => s.active).map((s) => s.platform),
    );
    return Object.entries(doc?.platforms ?? {})
      .sort(([a], [b]) => a.localeCompare(b))
      .flatMap(([platform, rules]) =>
        (rules.defaultSlots ?? []).map((d) => ({ platform, ...d, used: !active.has(platform) })),
      );
  });
  protected readonly entries = resource({
    params: () => ({
      from: fromLocalInput(this.from()) || undefined,
      to: fromLocalInput(this.to()) || undefined,
      platform: this.platform() || undefined,
      limit: SCHEDULE_LIMIT + 1,
    }),
    loader: ({ params, abortSignal }) => this.api.schedule(params, abortSignal),
  });
  protected readonly limit = SCHEDULE_LIMIT;
  /** The server had more entries than the page shows (it sorts by planned time). */
  protected readonly truncated = computed(
    () => (this.entries.value() ?? []).length > SCHEDULE_LIMIT,
  );
  protected readonly sorted = computed(() =>
    [...(this.entries.value() ?? [])]
      .sort((a, b) => a.plannedAt.localeCompare(b.plannedAt))
      .slice(0, SCHEDULE_LIMIT),
  );

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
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
  protected excerpt(text: string): string {
    return text.length > 80 ? text.slice(0, 80) + '…' : text || '(ohne Text)';
  }

  protected move(entry: ScheduleListItem): void {
    this.dialog
      .open<string, TextDialogData, TextDialog>(TextDialog, {
        data: {
          title: 'Termin verschieben',
          label: 'Neuer Zeitpunkt',
          hint: 'In deiner Zeitzone.',
          confirmLabel: 'Verschieben',
          inputType: 'datetime-local',
          mono: true,
          initial: toLocalInput(entry.plannedAt),
          requiredMessage: 'Wähle Datum und Uhrzeit.',
        },
      })
      .closed.subscribe(async (value) => {
        const plannedAt = value ? fromLocalInput(value) : '';
        if (!plannedAt) {
          return;
        }
        try {
          await this.api.moveScheduleEntry(entry.id, plannedAt);
          this.toast.success(`Verschoben auf ${formatDateTime(plannedAt)}`);
          this.entries.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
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
          this.toast.error(errorMessage(e));
        }
      });
  }

  protected async retry(entry: ScheduleListItem): Promise<void> {
    try {
      await this.api.retryScheduleEntry(entry.id);
      this.toast.success('Veröffentlichung wird erneut versucht');
      this.entries.reload();
    } catch (e) {
      this.toast.error(actionErrorMessage(e));
    }
  }

  protected addSlot(): void {
    this.dialog
      .open<TimeSlot, SlotDialogData, SlotDialog>(SlotDialog, {
        data: { platforms: this.platforms.hasValue() ? this.platforms.value() : [] },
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
      this.toast.error(errorMessage(e));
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
          this.toast.error(errorMessage(e));
        }
      });
  }
}
