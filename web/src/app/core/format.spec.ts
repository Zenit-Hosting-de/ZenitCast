import {
  ACCOUNT_HEALTH,
  accountStatus,
  characterLimit,
  countCharacters,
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

  it('round-trips datetime-local values', () => {
    const iso = new Date(2026, 8, 18, 15, 55).toISOString();
    expect(toLocalInput(iso)).toBe('2026-09-18T15:55');
    expect(fromLocalInput('2026-09-18T15:55')).toBe(iso);
    expect(fromLocalInput('')).toBe('');
  });

  it('formats durations with units', () => {
    expect(formatDuration(850)).toBe('850\u00a0ms');
    expect(formatDuration(12400)).toBe('12,4\u00a0s');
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

  it('labels statuses as words with a neutral fallback', () => {
    expect(statusOf(DRAFT_STATUS, 'IN_REVIEW')).toEqual({ label: 'In Prüfung', badge: 'info' });
    expect(statusOf(DRAFT_STATUS, 'NEU')).toEqual({ label: 'NEU', badge: 'neutral' });
  });

  it('maps account health states and tiktok platform name', () => {
    expect(statusOf(ACCOUNT_HEALTH, 'connected')).toEqual({ label: 'Verbunden', badge: 'success' });
    expect(accountStatus('expiring')).toEqual({ label: 'Läuft bald ab', badge: 'warning' });
    expect(accountStatus('expired')).toEqual({ label: 'Abgelaufen', badge: 'danger' });
    expect(accountStatus('error')).toEqual({ label: 'Fehler', badge: 'danger' });
    expect(platformName('tiktok')).toBe('TikTok');
  });
});
