import { ApiError, errorMessage } from '../core/api-client';

/**
 * Clearer texts for conflict codes of draft and account actions. Codes not
 * listed here (e.g. account_scheduled, account_has_publications) keep the
 * server message, which already says what to do.
 */
const TEXTS: Record<string, string> = {
  platform_disabled:
    'Die Plattform ist in den Einstellungen deaktiviert (Einstellungen → Konfiguration → platforms). ' +
    'Ein Admin muss sie dort aktivieren, bevor der Entwurf eingeplant oder veröffentlicht werden kann.',
  version_conflict:
    'Der Entwurf wurde inzwischen geändert. Die Seite zeigt jetzt den aktuellen Stand. Prüf ihn und versuche es erneut.',
  not_selected:
    'Nur die gewählte Variante kann freigegeben und eingeplant werden. Wähle diese Variante unter „Varianten vergleichen“ und versuche es erneut.',
  reset_required:
    'Der Entwurf wurde inzwischen freigegeben oder eingeplant. Die Seite zeigt jetzt den aktuellen Stand. ' +
    'Erzeuge ihn erneut neu, um die Freigabe ausdrücklich aufzuheben.',
};

/** Codes after which the shown draft is stale and should be reloaded. */
const STALE = new Set(['version_conflict', 'not_selected', 'reset_required', 'invalid_transition']);

/** Readable message for a failed action, with clearer texts for known conflict codes. */
export function actionErrorMessage(err: unknown): string {
  if (err instanceof ApiError && TEXTS[err.code]) {
    return TEXTS[err.code];
  }
  return errorMessage(err);
}

/** The action failed because the data on screen is outdated; reload it. */
export function isStaleError(err: unknown): boolean {
  return err instanceof ApiError && STALE.has(err.code);
}
