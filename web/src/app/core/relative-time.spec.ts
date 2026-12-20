import { formatRelative } from './relative-time';

describe('formatRelative', () => {
  const now = new Date('2026-12-07T12:00:00Z');
  const at = (ms: number) => new Date(now.getTime() + ms).toISOString();
  const MIN = 60_000;
  const HOUR = 60 * MIN;
  const DAY = 24 * HOUR;

  it('reads short spans as words', () => {
    expect(formatRelative(at(-10_000), now)).toBe('gerade eben');
    expect(formatRelative(at(10_000), now)).toBe('gleich');
  });

  it('formats past and future in German', () => {
    expect(formatRelative(at(-5 * MIN), now)).toBe('vor 5 Minuten');
    expect(formatRelative(at(2 * HOUR + 10 * MIN), now)).toBe('in 2 Stunden');
    expect(formatRelative(at(-DAY), now)).toBe('gestern');
    expect(formatRelative(at(DAY), now)).toBe('morgen');
    expect(formatRelative(at(-3 * DAY), now)).toBe('vor 3 Tagen');
    expect(formatRelative(at(-14 * DAY), now)).toBe('vor 2 Wochen');
    expect(formatRelative(at(-400 * DAY), now)).toBe('letztes Jahr');
    // Rounds to the nearest unit and moves up instead of "vor 60 Minuten".
    expect(formatRelative(at(3 * HOUR - 1000), now)).toBe('in 3 Stunden');
    expect(formatRelative(at(-(59 * MIN + 50_000)), now)).toBe('vor 1 Stunde');
  });

  it('shows a dash for missing or broken values', () => {
    expect(formatRelative(undefined, now)).toBe('–');
    expect(formatRelative('kaputt', now)).toBe('–');
    expect(formatRelative(now.toISOString(), new Date('invalid'))).toBe('–');
  });
});
