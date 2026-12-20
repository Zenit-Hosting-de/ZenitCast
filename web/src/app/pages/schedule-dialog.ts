import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import {
  Component,
  ElementRef,
  Injector,
  afterNextRender,
  inject,
  signal,
  viewChild,
} from '@angular/core';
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
        [attr.aria-busy]="busy() ? 'true' : null"
        (submit)="$event.preventDefault(); save()"
      >
        @if (error()) {
          <z-alert
            #errorAlert
            tabindex="-1"
            role="alert"
            status="danger"
            [title]="mode() === 'now' ? 'Nicht veröffentlicht' : 'Nicht eingeplant'"
            icon="error"
            >{{ error() }}</z-alert
          >
        }
        <z-segment
          [options]="modes"
          [value]="mode()"
          [disabled]="busy()"
          ariaLabel="Zeitpunkt"
          (valueChange)="setMode($event)"
        />
        @if (mode() === 'now') {
          <p class="app-text z-muted" role="status" aria-live="polite">
            Der Beitrag wird sofort zur Veröffentlichung eingereiht (in der Regel innerhalb weniger
            Sekunden).
          </p>
        } @else if (mode() === 'slot') {
          <p class="app-text z-muted" role="status" aria-live="polite">
            @if (slotLoading()) {
              Nächster freier Zeitslot wird ermittelt…
            } @else if (nextSlot()) {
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
              #atInput
              zInput
              mono
              id="sched-at"
              type="datetime-local"
              [invalid]="!!atError()"
              aria-describedby="sched-at-preview"
              [value]="at()"
              (input)="setAt($any($event.target).value)"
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
                (change)="setRrule($any($event.target).value)"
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
            <div class="app-row app-row--top">
              <z-field label="Wiederholen bis" for="sched-until" [error]="untilError()">
                <input
                  #untilInput
                  zInput
                  mono
                  id="sched-until"
                  type="datetime-local"
                  [invalid]="!!untilError()"
                  aria-describedby="sched-until-preview"
                  [value]="until()"
                  (input)="setUntil($any($event.target).value)"
                />
                <app-date-preview id="sched-until-preview" [value]="until()" />
              </z-field>
              <z-field label="Höchstens so oft" for="sched-count" [error]="maxCountError()">
                <input
                  #maxCountInput
                  zInput
                  mono
                  id="sched-count"
                  type="number"
                  min="1"
                  step="1"
                  [invalid]="!!maxCountError()"
                  [value]="maxCount()"
                  (input)="setMaxCount($any($event.target).value)"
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
  private readonly injector = inject(Injector);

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
  protected readonly slotLoading = signal(true);
  /** True when the platform has no free slot; the dialog then starts with a fixed time. */
  protected readonly noSlot = signal(false);
  protected readonly atError = signal('');
  protected readonly untilError = signal('');
  protected readonly maxCountError = signal('');
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  private readonly userSelectedMode = signal(false);
  private readonly atInput = viewChild<ElementRef<HTMLInputElement>>('atInput');
  private readonly untilInput = viewChild<ElementRef<HTMLInputElement>>('untilInput');
  private readonly maxCountInput = viewChild<ElementRef<HTMLInputElement>>('maxCountInput');
  private readonly errorAlert = viewChild('errorAlert', { read: ElementRef<HTMLElement> });

  constructor() {
    this.api.nextSlot(this.data.draft.platform, this.data.draft.accountId).then(
      (r) => {
        this.nextSlot.set(formatDateTime(r.plannedAt));
        this.slotLoading.set(false);
      },
      () => {
        this.nextSlot.set('');
        this.noSlot.set(true);
        this.slotLoading.set(false);
        if (!this.userSelectedMode() && this.mode() === 'slot' && !this.busy()) {
          this.mode.set('fixed');
        }
      },
    );
  }

  protected setMode(value: string): void {
    if (this.busy()) {
      return;
    }
    this.userSelectedMode.set(true);
    this.mode.set(value);
    this.error.set('');
    this.atError.set('');
    this.untilError.set('');
    this.maxCountError.set('');
  }

  protected setAt(value: string): void {
    this.at.set(value);
    if (this.error()) {
      this.error.set('');
    }
    if (this.atError()) {
      this.atError.set(this.validateAt(value));
    }
    if (this.untilError()) {
      this.untilError.set(this.validateUntil(this.until()));
    }
  }

  protected setUntil(value: string): void {
    this.until.set(value);
    if (this.untilError()) {
      this.untilError.set(this.validateUntil(value));
    }
  }

  protected setRrule(value: string): void {
    this.rrule.set(value);
    if (!value) {
      this.untilError.set('');
      this.maxCountError.set('');
    }
  }

  protected setMaxCount(value: string): void {
    this.maxCount.set(value);
    if (this.maxCountError()) {
      this.maxCountError.set(this.validateMaxCount(value));
    }
  }

  private validateAt(value: string): string {
    const plannedAt = fromLocalInput(value);
    if (!plannedAt) {
      return 'Wähle Datum und Uhrzeit.';
    }
    if (new Date(plannedAt).getTime() < Date.now()) {
      return 'Der Zeitpunkt liegt in der Vergangenheit. Wähle einen späteren.';
    }
    return '';
  }

  private validateUntil(value: string): string {
    if (!value.trim()) {
      return '';
    }
    const untilIso = fromLocalInput(value);
    if (!untilIso) {
      return 'Wähle ein gültiges Enddatum.';
    }
    const untilMs = new Date(untilIso).getTime();
    if (untilMs < Date.now()) {
      return 'Das Enddatum liegt in der Vergangenheit. Wähle ein späteres.';
    }
    if (this.mode() === 'fixed') {
      const atIso = fromLocalInput(this.at());
      if (atIso && untilMs < new Date(atIso).getTime()) {
        return 'Das Enddatum darf nicht vor dem gewählten Zeitpunkt liegen.';
      }
    }
    return '';
  }

  private validateMaxCount(value: string): string {
    const trimmed = value.trim();
    if (!trimmed) {
      return '';
    }
    if (!/^\d+$/.test(trimmed) || Number.parseInt(trimmed, 10) < 1) {
      return 'Gib eine ganze Zahl ab 1 ein.';
    }
    return '';
  }

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    // Backend uses DisallowUnknownFields: 'now' must strictly send { immediate: true }.
    let body: ScheduleRequest;
    if (this.mode() === 'now') {
      body = { immediate: true };
      this.atError.set('');
      this.untilError.set('');
      this.maxCountError.set('');
    } else {
      body = {};
      if (this.mode() === 'slot') {
        body.useNextSlot = true;
        this.atError.set('');
      } else {
        const problem = this.validateAt(this.at());
        this.atError.set(problem);
        if (problem) {
          this.atInput()?.nativeElement.focus();
          return;
        }
        body.plannedAt = fromLocalInput(this.at());
      }
      if (this.rrule()) {
        const untilProblem = this.validateUntil(this.until());
        this.untilError.set(untilProblem);
        if (untilProblem) {
          this.untilInput()?.nativeElement.focus();
          return;
        }
        const countError = this.validateMaxCount(this.maxCount());
        this.maxCountError.set(countError);
        if (countError) {
          this.maxCountInput()?.nativeElement.focus();
          return;
        }
        body.rrule = this.rrule();
        const until = fromLocalInput(this.until());
        if (until) {
          body.until = until;
        }
        const trimmedCount = this.maxCount().trim();
        if (trimmedCount) {
          body.maxCount = Number.parseInt(trimmedCount, 10);
        }
      } else {
        this.untilError.set('');
        this.maxCountError.set('');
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
      afterNextRender(() => this.errorAlert()?.nativeElement.focus(), {
        injector: this.injector,
      });
    } finally {
      this.busy.set(false);
      this.ref.disableClose = false;
    }
  }
}
