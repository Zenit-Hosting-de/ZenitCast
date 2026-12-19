import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, ElementRef, computed, inject, signal, viewChild } from '@angular/core';
import {
  ZAlert,
  ZButton,
  ZDialogActions,
  ZDialogLayout,
  ZField,
  ZInput,
  ZSegment,
  ZSegmentOption,
} from 'zenit-ui';
import { Api } from '../core/api';
import { ApiError } from '../core/api-client';
import { formatDateTime, fromLocalInput, platformName, toLocalInput } from '../core/format';
import { ScheduleEntry, ScheduleListItem, TimeSlot } from '../core/models';
import { actionErrorMessage } from '../shared/action-error';
import { DatePreview } from '../shared/date-preview';

const MINUTE = 60 * 1000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

export interface MoveDialogData {
  entry: ScheduleListItem;
  /** The time slots the schedule page loaded. */
  slots: readonly TimeSlot[];
  /** The entries the schedule page shows: planned ones block their slot. */
  entries: readonly ScheduleListItem[];
}

/**
 * Result of the move dialog: the moved entry, or an error the dialog does
 * not handle itself (the page shows it and reloads when the list is stale).
 */
export type MoveResult = { entry: ScheduleEntry } | { error: unknown };

/** Moves a planned entry to a fixed time or to the next free time slot of its platform. */
@Component({
  selector: 'app-move-dialog',
  imports: [DatePreview, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput, ZSegment],
  styles: [
    `
      .move-presets {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }
    `,
  ],
  template: `
    <z-dialog title="Termin verschieben">
      <form
        id="move-form"
        class="app-form"
        novalidate
        [attr.aria-busy]="busy() ? 'true' : null"
        (submit)="$event.preventDefault(); save()"
      >
        <p class="app-text z-muted">
          Aktueller Termin: {{ platformLabel(data.entry.draft.platform) }},
          <span class="z-mono">{{ date(data.entry.plannedAt) }}</span>
        </p>
        @if (error()) {
          <z-alert
            #errorAlert
            tabindex="-1"
            role="alert"
            status="danger"
            title="Nicht verschoben"
            icon="error"
            >{{ error() }}</z-alert
          >
        }
        <div class="move-presets" role="group" aria-label="Schnellwahl">
          <button
            zBtn="secondary"
            size="sm"
            type="button"
            [disabled]="busy()"
            (click)="applyPreset(2 * hourMs)"
          >
            +2 Stunden
          </button>
          <button
            zBtn="secondary"
            size="sm"
            type="button"
            [disabled]="busy()"
            (click)="applyPreset(dayMs)"
          >
            +1 Tag
          </button>
          <button
            zBtn="secondary"
            size="sm"
            type="button"
            [disabled]="busy() || !nextFree()"
            (click)="selectNextFreeSlot()"
          >
            Nächster freier Slot
          </button>
        </div>
        @if (nextFree()) {
          <z-segment
            [options]="modes"
            [value]="mode()"
            [disabled]="busy()"
            ariaLabel="Neuer Zeitpunkt"
            (valueChange)="setMode($event)"
          />
        }
        @if (mode() === 'slot' && nextFree()) {
          <p class="app-text z-muted" data-testid="move-next-slot">
            Nächster freier Zeitslot: <span class="z-mono">{{ date(nextFree()) }}</span>
          </p>
        } @else {
          <z-field
            label="Neuer Zeitpunkt"
            for="move-at"
            hint="In deiner Zeitzone."
            [error]="atError()"
          >
            <input
              #atInput
              zInput
              mono
              id="move-at"
              type="datetime-local"
              aria-describedby="move-at-preview"
              [invalid]="!!atError()"
              [value]="at()"
              (input)="setAt($any($event.target).value)"
            />
            <app-date-preview id="move-at-preview" [value]="at()" />
          </z-field>
          @if (!nextFree()) {
            <p class="app-text z-subtle">
              Für diese Plattform ist in den nächsten Wochen kein freier Zeitslot angelegt.
            </p>
          }
        }
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="move-form" [loading]="busy()">
          Verschieben
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class MoveDialog {
  protected readonly data = inject<MoveDialogData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<MoveResult>>(DialogRef);
  private readonly api = inject(Api);

  protected readonly modes: ZSegmentOption[] = [
    { value: 'fixed', label: 'Fester Zeitpunkt' },
    { value: 'slot', label: 'Nächster freier Zeitslot' },
  ];
  protected readonly mode = signal('fixed');
  protected readonly at = signal(toLocalInput(this.data.entry.plannedAt));
  protected readonly atError = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected readonly hourMs = HOUR;
  protected readonly dayMs = DAY;
  private readonly atInput = viewChild<ElementRef<HTMLInputElement>>('atInput');
  private readonly errorAlert = viewChild<ElementRef<HTMLElement>>('errorAlert');

  /** The next free slot of the entry's platform, from the slots the page loaded. */
  protected readonly nextFree = computed(() =>
    nextFreeSlot(this.data.slots, this.data.entries, this.data.entry, new Date()),
  );

  protected setMode(value: string): void {
    if (this.busy()) {
      return;
    }
    this.mode.set(value);
    this.error.set('');
    this.atError.set('');
  }

  protected applyPreset(offsetMs: number): void {
    if (this.busy()) {
      return;
    }
    const now = Date.now();
    const target = new Date(now + offsetMs);
    target.setSeconds(0, 0);
    if (target.getTime() <= now) {
      target.setMinutes(target.getMinutes() + 1);
    }
    this.mode.set('fixed');
    this.at.set(toLocalInput(target.toISOString()));
    this.error.set('');
    this.atError.set('');
  }

  protected selectNextFreeSlot(): void {
    if (this.busy() || !this.nextFree()) {
      return;
    }
    this.mode.set('slot');
    this.error.set('');
    this.atError.set('');
  }

  protected setAt(value: string): void {
    this.at.set(value);
    if (this.error()) {
      this.error.set('');
    }
    if (this.atError()) {
      this.atError.set(validateFuture(value));
    }
  }

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    let plannedAt: string;
    if (this.mode() === 'slot' && this.nextFree()) {
      plannedAt = this.nextFree();
    } else {
      const problem = validateFuture(this.at());
      this.atError.set(problem);
      if (problem) {
        this.atInput()?.nativeElement.focus();
        return;
      }
      plannedAt = fromLocalInput(this.at());
    }
    // Closing while the request runs would hide a move that is made anyway.
    this.busy.set(true);
    this.ref.disableClose = true;
    this.error.set('');
    try {
      this.ref.close({ entry: await this.api.moveScheduleEntry(this.data.entry.id, plannedAt) });
    } catch (e) {
      if (e instanceof ApiError && e.status === 422) {
        // A time the server refuses: stay open, so it can be corrected.
        this.error.set(actionErrorMessage(e));
        queueMicrotask(() => this.errorAlert()?.nativeElement.focus());
      } else {
        this.ref.disableClose = false;
        this.ref.close({ error: e });
      }
    } finally {
      this.busy.set(false);
      this.ref.disableClose = false;
    }
  }
}

/** Inline message for a datetime-local value, `''` when it is a time in the future. */
export function validateFuture(value: string, now = Date.now()): string {
  const iso = fromLocalInput(value);
  if (!iso) {
    return 'Wähle Datum und Uhrzeit.';
  }
  if (new Date(iso).getTime() <= now) {
    return 'Wähle einen Zeitpunkt in der Zukunft.';
  }
  return '';
}

/** Weeks ahead in which nextFreeSlot looks for a free slot. */
const SLOT_WEEKS = 8;

/**
 * The next occurrence (RFC 3339 UTC) of an active time slot of the entry's
 * platform after now that no other planned entry of the platform takes, or
 * `''` when there is none within SLOT_WEEKS. Slots of another account than
 * the entry's draft are skipped.
 */
export function nextFreeSlot(
  slots: readonly TimeSlot[],
  entries: readonly ScheduleListItem[],
  entry: ScheduleListItem,
  now: Date,
): string {
  const platform = entry.draft.platform;
  const account = entry.draft.accountId;
  const usable = slots.filter(
    (s) =>
      s.active &&
      s.platform === platform &&
      (!s.accountId || !account || s.accountId === account) &&
      /^\d{2}:\d{2}$/.test(s.localTime),
  );
  const taken = new Set(
    entries
      .filter((e) => e.id !== entry.id && e.status === 'PLANNED' && e.draft.platform === platform)
      .map((e) => Math.floor(new Date(e.plannedAt).getTime() / MINUTE)),
  );
  let best = Infinity;
  for (const slot of usable) {
    const [hour, minute] = slot.localTime.split(':').map(Number);
    for (let i = 0; i <= SLOT_WEEKS * 7; i++) {
      const day = calendarDay(new Date(now.getTime() + i * DAY), slot.timezone);
      if (!day || new Date(Date.UTC(day.y, day.m - 1, day.d)).getUTCDay() !== slot.weekday) {
        continue;
      }
      const at = zonedTime(day.y, day.m, day.d, hour, minute, slot.timezone);
      if (at === null || at <= now.getTime() || taken.has(Math.floor(at / MINUTE))) {
        continue;
      }
      best = Math.min(best, at);
      break;
    }
  }
  return Number.isFinite(best) ? new Date(best).toISOString() : '';
}

interface Parts {
  y: number;
  m: number;
  d: number;
  h: number;
  min: number;
}

function partsIn(t: number, timeZone: string): Parts | null {
  try {
    const parts = new Intl.DateTimeFormat('en-US', {
      timeZone,
      hourCycle: 'h23',
      year: 'numeric',
      month: 'numeric',
      day: 'numeric',
      hour: 'numeric',
      minute: 'numeric',
    }).formatToParts(new Date(t));
    const get = (type: string) => Number(parts.find((p) => p.type === type)?.value);
    return { y: get('year'), m: get('month'), d: get('day'), h: get('hour'), min: get('minute') };
  } catch {
    // Unknown time zone.
    return null;
  }
}

function calendarDay(t: Date, timeZone: string): Parts | null {
  return partsIn(t.getTime(), timeZone);
}

/** Milliseconds by which the zone is ahead of UTC at t. */
function offsetAt(t: number, timeZone: string): number | null {
  const p = partsIn(t, timeZone);
  if (!p) {
    return null;
  }
  return Date.UTC(p.y, p.m - 1, p.d, p.h, p.min) - Math.floor(t / MINUTE) * MINUTE;
}

/** The instant of a wall-clock time in a time zone (epoch milliseconds). */
function zonedTime(
  y: number,
  m: number,
  d: number,
  h: number,
  min: number,
  timeZone: string,
): number | null {
  const wall = Date.UTC(y, m - 1, d, h, min);
  const first = offsetAt(wall, timeZone);
  if (first === null) {
    return null;
  }
  const second = offsetAt(wall - first, timeZone);
  return second === null ? null : wall - second;
}
