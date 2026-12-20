import {
  characterLimit,
  countCharacters,
  formatDate,
  formatDateTime,
  formatDuration,
  fromLocalInput,
  platformName,
  splitList,
  statusOf,
  DRAFT_STATUS,
  toLocalInput,
} from './format';

describe('format', () => {
  it('formats dates as 18.09.2026, 15:55', () => {
    expect(formatDateTime(new Date(2026, 8, 18, 15, 55).toISOString())).toBe('18.09.2026, 15:55');
    expect(formatDateTime(undefined)).toBe('–');
    expect(formatDateTime('kaputt')).toBe('–');
  });

  it('round-trips datetime-local values and rejects invalid dates', () => {
    const iso = new Date(2026, 8, 18, 15, 55).toISOString();
    expect(toLocalInput(iso)).toBe('2026-09-18T15:55');
    expect(fromLocalInput('2026-09-18T15:55')).toBe(iso);
    expect(fromLocalInput('')).toBe('');
    expect(fromLocalInput('2026-02-31T10:00')).toBe('');
    expect(fromLocalInput('not-a-date')).toBe('');
    expect(formatDate('2026-09-18')).toBe('18.09.2026');
    expect(formatDate('2026-02-31')).toBe('–');
  });

  it('formats durations with units and handles non-finite and boundary rounding', () => {
    expect(formatDuration(850)).toBe('850\u00a0ms');
    expect(formatDuration(999.4)).toBe('999\u00a0ms');
    expect(formatDuration(999.6)).toBe('1\u00a0s');
    expect(formatDuration(12400)).toBe('12,4\u00a0s');
    expect(formatDuration(Number.NaN)).toBe('–');
    expect(formatDuration(Number.POSITIVE_INFINITY)).toBe('–');
  });

  it('splits comma lists', () => {
    expect(splitList(' a, b ,, c ')).toEqual(['a', 'b', 'c']);
  });

  it('counts emojis as one character', () => {
    expect(countCharacters('Hallo 👋🏽')).toBe(7);
  });

  it('prefers capability limits over defaults', () => {
    expect(characterLimit('mastodon')).toBe(500);
    expect(characterLimit('mastodon', { maxLength: 1000 })).toBe(1000);
    expect(characterLimit('unbekannt')).toBeNull();
  });

  it('labels statuses as words with a neutral fallback and ignores prototype keys', () => {
    expect(statusOf(DRAFT_STATUS, 'IN_REVIEW')).toEqual({ label: 'In Prüfung', badge: 'info' });
    expect(statusOf(DRAFT_STATUS, 'NEU')).toEqual({ label: 'NEU', badge: 'neutral' });
    expect(statusOf(DRAFT_STATUS, 'toString')).toEqual({ label: 'toString', badge: 'neutral' });
    expect(platformName('toString')).toBe('toString');
    expect(characterLimit('constructor')).toBeNull();
  });
});
