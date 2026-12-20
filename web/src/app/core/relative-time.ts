const relative = new Intl.RelativeTimeFormat('de', { numeric: 'auto' });

const STEPS: [Intl.RelativeTimeFormatUnit, number][] = [
  ['second', 60],
  ['minute', 60],
  ['hour', 24],
  ['day', 7],
  ['week', 4.35],
  ['month', 12],
  ['year', Number.POSITIVE_INFINITY],
];

/**
 * Time relative to `now` in German: `vor 5 Minuten`, `in 2 Stunden`,
 * `gestern`, `morgen`. Less than a minute reads `gerade eben` (past) or
 * `gleich` (future). `–` for empty or invalid values.
 */
export function formatRelative(value: string | null | undefined, now: Date = new Date()): string {
  if (!value) {
    return '–';
  }
  const t = new Date(value).getTime();
  if (Number.isNaN(t)) {
    return '–';
  }
  const nowMs = now.getTime();
  if (Number.isNaN(nowMs)) {
    return '–';
  }
  let amount = (t - nowMs) / 1000;
  if (Math.abs(amount) < 60) {
    return amount <= 0 ? 'gerade eben' : 'gleich';
  }
  for (const [unit, size] of STEPS) {
    const rounded = Math.round(amount);
    if (Math.abs(rounded) < size) {
      return relative.format(rounded, unit);
    }
    amount /= size;
  }
  return relative.format(Math.round(amount), 'year');
}
