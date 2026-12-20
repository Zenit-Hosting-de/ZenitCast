import {
  Component,
  DestroyRef,
  booleanAttribute,
  computed,
  inject,
  input,
  signal,
} from '@angular/core';
import { formatDateTime } from '../core/format';
import { formatRelative } from '../core/relative-time';

/** Shared minute clock, so many relative times re-render together. */
const minute = signal(new Date());
let timer: ReturnType<typeof setInterval> | undefined;
let users = 0;

function subscribeClock(destroy: DestroyRef): void {
  users++;
  if (!timer) {
    minute.set(new Date());
    timer = setInterval(() => minute.set(new Date()), 60_000);
  }
  destroy.onDestroy(() => {
    users--;
    if (users === 0 && timer) {
      clearInterval(timer);
      timer = undefined;
    }
  });
}

/**
 * A point in time as relative text (`vor 5 Minuten`) inside a `<time>`
 * element; the exact date is in `datetime` and in the tooltip, and with
 * `withDate` also visible after the relative text.
 */
@Component({
  selector: 'app-time',
  template: `@if (valid()) {
      <time class="z-mono" [attr.datetime]="value()" [attr.title]="absolute()">{{ text() }}</time>
    } @else {
      –
    }`,
})
export class Time {
  readonly value = input<string | null | undefined>();
  readonly withDate = input(false, { transform: booleanAttribute });

  protected readonly valid = computed(() => {
    const v = this.value();
    return !!v && !Number.isNaN(Date.parse(v));
  });
  protected readonly absolute = computed(() => formatDateTime(this.value()));
  protected readonly text = computed(() => {
    const now = new Date(Math.max(minute().getTime(), Date.now()));
    const rel = formatRelative(this.value(), now);
    return this.withDate() ? `${rel} (${this.absolute()})` : rel;
  });

  constructor() {
    subscribeClock(inject(DestroyRef));
  }
}
