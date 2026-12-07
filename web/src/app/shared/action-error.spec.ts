import { ApiError } from '../core/api-client';
import { actionErrorMessage, isStaleError } from './action-error';

describe('actionErrorMessage', () => {
  it('explains a disabled platform and where to enable it', () => {
    const msg = actionErrorMessage(new ApiError(409, 'platform_disabled', 'Server.'));
    expect(msg).toContain('in den Einstellungen deaktiviert');
    expect(msg).toContain('Einstellungen → Konfiguration');
  });

  it('keeps the server message for other codes', () => {
    expect(actionErrorMessage(new ApiError(409, 'account_scheduled', 'Noch geplant.'))).toBe(
      'Noch geplant.',
    );
    expect(
      actionErrorMessage(new ApiError(409, 'account_has_publications', 'Schon genutzt.')),
    ).toBe('Schon genutzt.');
  });

  it('marks conflicts that need a reload', () => {
    expect(isStaleError(new ApiError(409, 'version_conflict', ''))).toBe(true);
    expect(isStaleError(new ApiError(409, 'reset_required', ''))).toBe(true);
    expect(isStaleError(new ApiError(409, 'not_selected', ''))).toBe(true);
    expect(isStaleError(new ApiError(409, 'platform_disabled', ''))).toBe(false);
    expect(isStaleError(new Error('x'))).toBe(false);
  });
});
