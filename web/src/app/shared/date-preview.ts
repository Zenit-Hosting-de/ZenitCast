import { Component, computed, input } from '@angular/core';

const dateTime = new Intl.DateTimeFormat('de-DE', {
  weekday: 'short',
  day: '2-digit',
  month: '2-digit',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
});

/**
 * German text for the value of a native `datetime-local` or `time` input:
 * `Fr., 18.09.2026, 15:55 Uhr` or `15:55 Uhr`; `''` when empty or invalid.
 */
export function formatInputPreview(value: string | null | undefined): string {
  if (!value) {
    return '';
  }
  const time = /^(\d{2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?$/.exec(value);
  if (time) {
    const secOk = time[3] === undefined || Number(time[3]) < 60;
    return Number(time[1]) < 24 && Number(time[2]) < 60 && secOk
      ? `${time[1]}:${time[2]} Uhr`
      : '';
  }
  const match =
    /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.\d+)?)?(Z|[+-]\d{2}:\d{2})?$/.exec(
      value,
    );
  if (!match) {
    return '';
  }
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const hour = Number(match[4]);
  const minute = Number(match[5]);
  const second = match[6] ? Number(match[6]) : 0;
  const tz = match[7];
  if (!tz) {
    const local = new Date(year, month - 1, day, hour, minute, second);
    if (
      Number.isNaN(local.getTime()) ||
      local.getFullYear() !== year ||
      local.getMonth() !== month - 1 ||
      local.getDate() !== day ||
      local.getHours() !== hour ||
      local.getMinutes() !== minute ||
      local.getSeconds() !== second
    ) {
      return '';
    }
    return `${dateTime.format(local)} Uhr`;
  }
  const checkDate = new Date(Date.UTC(year, month - 1, day));
  if (
    checkDate.getUTCFullYear() !== year ||
    checkDate.getUTCMonth() !== month - 1 ||
    checkDate.getUTCDate() !== day
  ) {
    return '';
  }
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? '' : `${dateTime.format(d)} Uhr`;
}

/**
 * The value of a native date or time input in German format, beneath the field.
 * Browsers draw these inputs in their own UI language (for example
 * `12/06/2026, 03:39 PM`), whatever the page language is, so this line states
 * the value unambiguously. Put it inside the `z-field` after the input, give it
 * an `id` and point the input's `aria-describedby` at that id.
 */
@Component({
  selector: 'app-date-preview',
  host: { class: 'z-field__hint' },
  template: `{{ text() }}`,
})
export class DatePreview {
  /** Value of the input, as `input[type=datetime-local]` or `input[type=time]` writes it. */
  readonly value = input<string | null | undefined>('');
  protected readonly text = computed(() => formatInputPreview(this.value()));
}
