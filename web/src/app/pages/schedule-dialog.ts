import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import {
  ZAlert,
  ZButton,
  ZDialogActions,
  ZDialogLayout,
  ZField,
  ZInput,
  ZSegment,
  ZSegmentOption,
  ZSelect,
} from 'zenit-ui';
import { Api } from '../core/api';
import { actionErrorMessage } from '../shared/action-error';
import { formatDateTime, fromLocalInput } from '../core/format';
import { PlatformDraft, ScheduleEntry, ScheduleRequest } from '../core/models';
import { DatePreview } from '../shared/date-preview';

export interface ScheduleDialogData {
  draft: PlatformDraft;
}

/** Plan an approved draft: immediately, next free slot or a fixed time, optionally repeating. */
@Component({
  selector: 'app-schedule-dialog',
  imports: [
    DatePreview,
    ZAlert,
    ZButton,
    ZDialogActions,
    ZDialogLayout,
    ZField,
    ZInput,
    ZSegment,
    ZSelect,
  ],
  template: `
    <z-dialog title="Post einplanen">
      <form
        id="schedule-form"
        class="app-form"
        novalidate
        (submit)="$event.preventDefault(); save()"
      >
        @if (error()) {
          <z-alert
            role="alert"
            status="danger"
            [title]="mode() === 'now' ? 'Nicht veröffentlicht' : 'Nicht eingeplant'"
            icon="error"
            >{{ error() }}</z-alert
          >
        }
        <z-segment [options]="modes" [(value)]="mode" ariaLabel="Zeitpunkt" />
        @if (mode() === 'now') {
          <p class="app-text z-muted">
            Der Beitrag wird sofort zur Veröffentlichung eingereiht (in der Regel innerhalb weniger
            Sekunden).
          </p>
        } @else if (mode() === 'slot') {
          <p class="app-text z-muted">
            @if (nextSlot()) {
              Nächster freier Zeitslot: <span class="z-mono">{{ nextSlot() }}</span>
            } @else if (noSlot()) {
              Für diese Plattform gibt es keinen freien Zeitslot. Lege unter „Termine“ einen an oder
              wähle einen festen Zeitpunkt.
            } @else {
              Der Post kommt in den nächsten freien Zeitslot der Plattform.
            }
          </p>
        } @else {
          <z-field label="Zeitpunkt" for="sched-at" hint="In deiner Zeitzone." [error]="atError()">
            <input
              zInput
              mono
              id="sched-at"
              type="datetime-local"
              [invalid]="!!atError()"
              aria-describedby="sched-at-preview"
              [value]="at()"
              (input)="at.set($any($event.target).value)"
            />
            <app-date-preview id="sched-at-preview" [value]="at()" />
          </z-field>
        }
        @if (mode() !== 'now') {
          <z-field label="Wiederholung" for="sched-rrule">
            <z-select>
              <select
                id="sched-rrule"
                [value]="rrule()"
                (change)="rrule.set($any($event.target).value)"
              >
                <option value="">Keine</option>
                <option value="FREQ=DAILY">Täglich</option>
                <option value="FREQ=WEEKLY">Wöchentlich</option>
                <option value="FREQ=WEEKLY;INTERVAL=2">Alle zwei Wochen</option>
                <option value="FREQ=MONTHLY">Monatlich</option>
              </select>
            </z-select>
          </z-field>
          @if (rrule()) {
            <div class="app-row">
              <z-field label="Wiederholen bis" for="sched-until">
                <input
                  zInput
                  mono
                  id="sched-until"
                  type="datetime-local"
                  aria-describedby="sched-until-preview"
                  [value]="until()"
                  (input)="until.set($any($event.target).value)"
                />
                <app-date-preview id="sched-until-preview" [value]="until()" />
              </z-field>
              <z-field label="Höchstens so oft" for="sched-count">
                <input
                  zInput
                  mono
                  id="sched-count"
                  type="number"
                  min="1"
                  [value]="maxCount()"
                  (input)="maxCount.set($any($event.target).value)"
                />
              </z-field>
            </div>
          }
        }
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="schedule-form" [loading]="busy()">
          {{ mode() === 'now' ? 'Jetzt veröffentlichen' : 'Einplanen' }}
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class ScheduleDialog {
  protected readonly data = inject<ScheduleDialogData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<ScheduleEntry[]>>(DialogRef);
  private readonly api = inject(Api);

  protected readonly modes: ZSegmentOption[] = [
    { value: 'now', label: 'Sofort' },
    { value: 'slot', label: 'Nächster Zeitslot' },
    { value: 'fixed', label: 'Fester Zeitpunkt' },
  ];
  protected readonly mode = signal('slot');
  protected readonly at = signal('');
  protected readonly rrule = signal('');
  protected readonly until = signal('');
  protected readonly maxCount = signal('');
  protected readonly nextSlot = signal('');
  /** True when the platform has no free slot; the dialog then starts with a fixed time. */
  protected readonly noSlot = signal(false);
  protected readonly atError = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  constructor() {
    this.api.nextSlot(this.data.draft.platform, this.data.draft.accountId).then(
      (r) => this.nextSlot.set(formatDateTime(r.plannedAt)),
      () => {
        this.nextSlot.set('');
        this.noSlot.set(true);
        this.mode.set('fixed');
      },
    );
  }

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    const body: ScheduleRequest & { immediate?: boolean } = {};
    if (this.mode() === 'now') {
      body.immediate = true;
    } else if (this.mode() === 'slot') {
      body.useNextSlot = true;
    } else {
      const plannedAt = fromLocalInput(this.at());
      if (!plannedAt) {
        this.atError.set('Wähle Datum und Uhrzeit.');
        return;
      }
      if (new Date(plannedAt).getTime() < Date.now()) {
        this.atError.set('Der Zeitpunkt liegt in der Vergangenheit. Wähle einen späteren.');
        return;
      }
      body.plannedAt = plannedAt;
    }
    this.atError.set('');
    if (this.mode() !== 'now' && this.rrule()) {
      body.rrule = this.rrule();
      const until = fromLocalInput(this.until());
      if (until) {
        body.until = until;
      }
      const count = Number.parseInt(this.maxCount(), 10);
      if (count > 0) {
        body.maxCount = count;
      }
    }
    // Closing while the request runs would hide a plan that is made anyway.
    this.busy.set(true);
    this.ref.disableClose = true;
    this.error.set('');
    try {
      this.ref.close(await this.api.scheduleDraft(this.data.draft.id, body));
    } catch (e) {
      this.error.set(actionErrorMessage(e));
    } finally {
      this.busy.set(false);
      this.ref.disableClose = false;
    }
  }
}
