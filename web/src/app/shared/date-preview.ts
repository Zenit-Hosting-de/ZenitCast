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
  const time = /^(\d{2}):(\d{2})(?::\d{2}(?:\.\d+)?)?$/.exec(value);
  if (time) {
    return Number(time[1]) < 24 && Number(time[2]) < 60 ? `${time[1]}:${time[2]} Uhr` : '';
  }
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/.test(value)) {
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
