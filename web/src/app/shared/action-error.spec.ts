import { ApiError } from '../core/api-client';
import { actionErrorMessage, isStaleError, sanitizeErrorText } from './action-error';

describe('actionErrorMessage', () => {
  it('explains a disabled platform and where to enable it', () => {
    const msg = actionErrorMessage(new ApiError(409, 'platform_disabled', 'Server.'));
    expect(msg).toContain('in den Einstellungen deaktiviert');
    expect(msg).toContain('Einstellungen → Konfiguration');
  });

  it('provides clear German copy for common HTTP and conflict codes', () => {
    expect(actionErrorMessage(new ApiError(409, 'invalid_transition', 'bad'))).toContain(
      'aktuellen Zustand nicht möglich',
    );
    expect(actionErrorMessage(new ApiError(401, 'unauthorized', 'missing'))).toContain(
      'Sitzung ist abgelaufen',
    );
    expect(actionErrorMessage(new ApiError(403, 'forbidden', 'denied'))).toContain(
      'keine Berechtigung',
    );
    expect(actionErrorMessage(new ApiError(404, 'not_found', 'missing'))).toContain(
      'nicht gefunden',
    );
    expect(actionErrorMessage(new ApiError(429, 'rate_limited', 'slow down'))).toContain(
      'Zu viele Anfragen',
    );
    expect(actionErrorMessage(new ApiError(0, 'network', 'fetch failed'))).toContain(
      'nicht erreichbar',
    );
    expect(actionErrorMessage(new ApiError(504, 'timeout', 'timeout'))).toContain(
      'zu lange gedauert',
    );
  });

  it('keeps the server message for domain-specific codes', () => {
    expect(actionErrorMessage(new ApiError(409, 'account_scheduled', 'Noch geplant.'))).toBe(
      'Noch geplant.',
    );
    expect(
      actionErrorMessage(new ApiError(409, 'account_has_publications', 'Schon genutzt.')),
    ).toBe('Schon genutzt.');
  });

  it('redacts tokens, secrets, headers, and stack traces', () => {
    const secretErr = new Error(
      'Request failed: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U\n    at callApi (/app/src/api.ts:42:7)\n    at run (/srv/worker/main.ts:10:3)',
    );
    const msg = actionErrorMessage(secretErr);
    expect(msg).not.toContain('eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9');
    expect(msg).not.toContain('/app/src/api.ts');
    expect(msg).not.toContain('at callApi');
    expect(msg).toContain('[redigiert]');

    const fakeKey = 'sk-' + '1234567890abcdefghijklmnop';
    const keyMsg = sanitizeErrorText(
      `Invalid key ${fakeKey} with token=superSecret123`,
    );
    expect(keyMsg).not.toContain(fakeKey);
    expect(keyMsg).not.toContain('superSecret123');
    expect(keyMsg).toContain('[redigiert]');

    const fakeBot =
      'MTIzNDU2Nzg5MDEyMzQ1Njc4' + '.' + 'AbCdEf' + '.' + '1234567890abcdefghijklmnopqrst';
    const discordMsg = sanitizeErrorText(`Bot ${fakeBot} failed`);
    expect(discordMsg).not.toContain('MTIzNDU2Nzg5MDEyMzQ1Njc4');

    const fakeWebhook =
      'https://discord.com/' +
      'api/webhooks/123456789012345678/' +
      'abcdefghijklmnopqrstuvwxyz123456';
    const webhookAndCredMsg = sanitizeErrorText(
      `Failed postgres://admin:s3cr3t@db.local/app and ${fakeWebhook}`,
    );
    expect(webhookAndCredMsg).not.toContain('s3cr3t');
    expect(webhookAndCredMsg).not.toContain('abcdefghijklmnopqrstuvwxyz123456');

    const pathMsg = sanitizeErrorText(
      'Missing C:/Users/alice/app.ts and C:\\secret.txt and /tmp/run.sock and /Users/alice/key.pem',
    );
    expect(pathMsg).not.toContain('alice');
    expect(pathMsg).not.toContain('secret.txt');
    expect(pathMsg).not.toContain('/tmp/run.sock');
    expect(pathMsg).not.toContain('key.pem');
  });

  it('ignores prototype property names as ApiError codes', () => {
    expect(actionErrorMessage(new ApiError(500, 'toString', 'Interner Testfehler.'))).toBe(
      'Interner Testfehler.',
    );
    expect(actionErrorMessage(new ApiError(400, 'constructor', 'Ungültig.'))).toBe('Ungültig.');
  });

  it('hides raw HTML pages, internal JS errors, and generic 5xx messages', () => {
    expect(
      actionErrorMessage(new ApiError(502, 'http_502', '<!DOCTYPE html><html><body>Bad Gateway</body></html>')),
    ).toContain('vorübergehend nicht erreichbar');
    expect(actionErrorMessage(new ApiError(500, 'http_500', 'Anfrage fehlgeschlagen (HTTP 500).'))).toContain(
      'internen Fehler gemeldet',
    );
    expect(actionErrorMessage(new TypeError("Cannot read properties of undefined (reading 'id')"))).toContain(
      'konnte nicht ausgeführt werden',
    );
  });

  it('handles AbortError and null/undefined/empty values gracefully', () => {
    expect(actionErrorMessage(new DOMException('aborted', 'AbortError'))).toBe(
      'Die Anfrage wurde abgebrochen.',
    );
    expect(actionErrorMessage({ name: 'AbortError' })).toBe('Die Anfrage wurde abgebrochen.');
    expect(actionErrorMessage(null)).toContain('konnte nicht ausgeführt werden');
    expect(actionErrorMessage(undefined)).toContain('konnte nicht ausgeführt werden');
    expect(actionErrorMessage('')).toContain('konnte nicht ausgeführt werden');
    expect(actionErrorMessage({ message: 'Konflikt bei Planung.' })).toBe('Konflikt bei Planung.');
  });

  it('truncates excessively long messages', () => {
    const longMsg = sanitizeErrorText('A'.repeat(500));
    expect(longMsg.endsWith('…')).toBe(true);
    expect(Array.from(longMsg).length).toBeLessThanOrEqual(401);
  });

  it('marks conflicts that need a reload', () => {
    expect(isStaleError(new ApiError(409, 'version_conflict', ''))).toBe(true);
    expect(isStaleError(new ApiError(409, 'reset_required', ''))).toBe(true);
    expect(isStaleError(new ApiError(409, 'not_selected', ''))).toBe(true);
    expect(isStaleError(new ApiError(409, 'invalid_transition', ''))).toBe(true);
    expect(isStaleError(new ApiError(409, 'platform_disabled', ''))).toBe(false);
    expect(isStaleError(new Error('x'))).toBe(false);
  });
});
