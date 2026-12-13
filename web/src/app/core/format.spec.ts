import {
  ACCOUNT_HEALTH,
  accountStatus,
  characterLimit,
  countCharacters,
  formatBytes,
  formatDateTime,
  formatDuration,
  fromLocalInput,
  platformName,
  safeMediaUrl,
  splitList,
  statusOf,
  DRAFT_STATUS,
  toLocalInput,
  withdrawsDraftApproval,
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
    expect(characterLimit('tiktok')).toBe(2200);
    expect(characterLimit('mastodon', { maxLength: 1000 })).toBe(1000);
    expect(characterLimit('youtube')).toBe(5000);
    expect(characterLimit('unbekannt')).toBeNull();
  });

  it('names known platforms including TikTok and YouTube Shorts', () => {
    expect(platformName('tiktok')).toBe('TikTok');
    expect(platformName('youtube')).toBe('YouTube Shorts');
    expect(platformName('meta')).toBe('Meta');
    expect(platformName('mastodon')).toBe('Mastodon');
    expect(platformName('custom')).toBe('custom');
  });

  it('labels statuses as words with a neutral fallback', () => {
    expect(statusOf(DRAFT_STATUS, 'IN_REVIEW')).toEqual({ label: 'In Prüfung', badge: 'info' });
    expect(statusOf(DRAFT_STATUS, 'NEU')).toEqual({ label: 'NEU', badge: 'neutral' });
  });

  it('names and limits tiktok, instagram and youtube', () => {
    expect(platformName('tiktok')).toBe('TikTok');
    expect(platformName('instagram')).toBe('Instagram');
    expect(platformName('youtube')).toBe('YouTube Shorts');
    expect(characterLimit('tiktok')).toBe(2200);
    expect(characterLimit('instagram')).toBe(2200);
    expect(characterLimit('youtube')).toBe(5000);
  });

  it('formats byte sizes with units', () => {
    expect(formatBytes(undefined)).toBe('–');
    expect(formatBytes(512)).toBe('512\u00a0B');
    expect(formatBytes(1536)).toBe('1,5\u00a0KB');
    expect(formatBytes(2.5 * 1024 * 1024)).toBe('2,5\u00a0MB');
  });

  it('validates media urls and approval withdrawal statuses', () => {
    expect(safeMediaUrl('/api/media/assets/a1', '/fallback')).toBe('/api/media/assets/a1');
    expect(safeMediaUrl('javascript:alert(1)', '/fallback')).toBe('/fallback');
    expect(withdrawsDraftApproval('APPROVED')).toBe(true);
    expect(withdrawsDraftApproval('SCHEDULED')).toBe(true);
    expect(withdrawsDraftApproval('FAILED')).toBe(true);
    expect(withdrawsDraftApproval('IN_REVIEW')).toBe(false);
  });

  it('maps account health states and tiktok platform name', () => {
    expect(statusOf(ACCOUNT_HEALTH, 'connected')).toEqual({ label: 'Verbunden', badge: 'success' });
    expect(accountStatus('expiring')).toEqual({ label: 'Läuft bald ab', badge: 'warning' });
    expect(accountStatus('expired')).toEqual({ label: 'Abgelaufen', badge: 'danger' });
    expect(accountStatus('error')).toEqual({ label: 'Fehler', badge: 'danger' });
    expect(platformName('tiktok')).toBe('TikTok');
  });
});
