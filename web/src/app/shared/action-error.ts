import { ApiError, errorMessage } from '../core/api-client';

/**
 * Clearer texts for conflict and common HTTP/API codes of draft and account
 * actions. Domain-specific codes not listed here (e.g. account_scheduled,
 * account_has_publications) keep the sanitized server message, which already
 * says what to do.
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
  invalid_transition:
    'Diese Aktion ist im aktuellen Zustand nicht möglich. Die Seite zeigt jetzt den aktuellen Stand.',
  unauthorized:
    'Deine Sitzung ist abgelaufen. Melde dich erneut an und versuche es noch einmal.',
  forbidden: 'Du hast keine Berechtigung für diese Aktion.',
  not_found:
    'Der angeforderte Eintrag wurde nicht gefunden. Er wurde möglicherweise bereits gelöscht.',
  rate_limited:
    'Zu viele Anfragen in kurzer Zeit. Warte einen Moment und versuche es erneut.',
  network:
    'Der Server ist nicht erreichbar. Prüfe deine Verbindung und versuche es erneut.',
  invalid_response:
    'Die Antwort des Servers konnte nicht verarbeitet werden. Bitte versuche es erneut.',
  timeout:
    'Die Anfrage hat zu lange gedauert. Bitte versuche es in einem Moment erneut.',
};

/** Codes after which the shown draft is stale and should be reloaded. */
const STALE = new Set(['version_conflict', 'not_selected', 'reset_required', 'invalid_transition']);

const GENERIC_FALLBACK =
  'Die Aktion konnte nicht ausgeführt werden. Bitte versuche es erneut.';
const SERVER_ERROR_FALLBACK =
  'Der Server hat einen internen Fehler gemeldet. Bitte versuche es später erneut.';
const UNAVAILABLE_FALLBACK =
  'Der Dienst ist vorübergehend nicht erreichbar. Bitte versuche es gleich erneut.';

const MAX_ERROR_LENGTH = 400;

const HTML_DOC_PATTERN = /<!doctype\s+html|<html[\s>]|<head[\s>]|<body[\s>]|<script[\s>]|<style[\s>]/i;
const STACK_LINE_PATTERN = /^\s*(at\s+\S+.*\(.*\)|at\s+\S+:\d+:\d+|at\s+(?:async\s+)?\S+\s|Traceback \(most recent call last\):|File\s+"[^"]+",\s+line\s+\d+)/;
const INTERNAL_JS_ERROR_NAMES = new Set([
  'TypeError',
  'ReferenceError',
  'SyntaxError',
  'RangeError',
  'EvalError',
  'URIError',
  'InternalError',
  'AggregateError',
]);
const INTERNAL_JS_ERROR_PATTERN = /^(TypeError|ReferenceError|SyntaxError|RangeError|EvalError|URIError|InternalError|AggregateError):\s*/;
const GENERIC_HTTP_5XX_PATTERN = /^Anfrage fehlgeschlagen \(HTTP 5\d{2}\)\.?$/i;

/** Removes HTML pages, stack traces, server paths, and credentials from error text. */
export function sanitizeErrorText(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed || HTML_DOC_PATTERN.test(trimmed)) {
    return '';
  }

  const keptLines = trimmed
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0 && !STACK_LINE_PATTERN.test(line));

  if (keptLines.length === 0) {
    return '';
  }

  let text = keptLines.join(' ');

  // Redact auth headers, cookies, known token formats, JWTs, Discord tokens, and key=value secrets.
  text = text
    .replace(/\b(Bearer|Basic)\s+[^\s,;]+/gi, '$1 [redigiert]')
    .replace(/\b(Authorization)\s*:\s*[^,;]+/gi, '$1: [redigiert]')
    .replace(/\b(Set-Cookie|Cookie)\s*:\s*.+$/gi, '$1: [redigiert]')
    .replace(/([a-z][a-z0-9+.-]*:\/\/)[^\s/@:]*:[^\s/@]+@/gi, '$1[redigiert]@')
    .replace(/(discord(?:app)?\.com\/api\/webhooks\/\d+\/)[A-Za-z0-9_-]{20,}/gi, '$1[redigiert]')
    .replace(/\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b/g, '[redigiert]')
    .replace(/\b[A-Za-z0-9_-]{20,}\.[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{20,}\b/g, '[redigiert]')
    .replace(/\b(?:sk-[A-Za-z0-9_-]{16,}|AIza[0-9A-Za-z_-]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|glpat-[A-Za-z0-9_-]{16,})\b/g, '[redigiert]')
    .replace(/([?&]?(?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|token|secret|password|passwd)\s*=\s*["']?)([^\s&;,"']+)/gi, '$1[redigiert]')
    .replace(/(\b(?:api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|client[_-]?secret|secret|password|passwd)\s*:\s*["']?)([^\s,;,"']{4,})/gi, '$1[redigiert]')
    .replace(/(?<![A-Za-z0-9])[A-Za-z]:\\(?:[^\\/\s:]+\\)*[^\\/\s:]+(?::\d+){0,2}/g, '[Pfad]')
    .replace(/(?<![A-Za-z0-9])[A-Za-z]:\/(?:[^\\/\s:]+\/)+[^\\/\s:]+(?::\d+){0,2}/g, '[Pfad]')
    .replace(/(?<![A-Za-z0-9:])\/(?:var|srv|app|opt|home|root|etc|usr|tmp|Users|mnt|private)\/[^\s:),]+(?::\d+){0,2}/g, '[Pfad]')
    .replace(/\s+/g, ' ')
    .trim();

  if (!text) {
    return '';
  }

  const chars = Array.from(text);
  if (chars.length > MAX_ERROR_LENGTH) {
    return chars.slice(0, MAX_ERROR_LENGTH).join('').trimEnd() + '…';
  }
  return text;
}

function statusFallback(status: number): string {
  if (status === 401) {
    return TEXTS['unauthorized'];
  }
  if (status === 403) {
    return TEXTS['forbidden'];
  }
  if (status === 404) {
    return TEXTS['not_found'];
  }
  if (status === 429) {
    return TEXTS['rate_limited'];
  }
  if (status === 502 || status === 503 || status === 504) {
    return UNAVAILABLE_FALLBACK;
  }
  if (status >= 500) {
    return SERVER_ERROR_FALLBACK;
  }
  return GENERIC_FALLBACK;
}

/** Readable, safe German message for a failed action without leaking stack traces or tokens. */
export function actionErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    if (Object.prototype.hasOwnProperty.call(TEXTS, err.code)) {
      return TEXTS[err.code];
    }
    const raw = errorMessage(err);
    if (
      err.status >= 500 &&
      (GENERIC_HTTP_5XX_PATTERN.test(raw.trim()) ||
        INTERNAL_JS_ERROR_PATTERN.test(raw.trim()) ||
        STACK_LINE_PATTERN.test(raw.trim()))
    ) {
      return statusFallback(err.status);
    }
    const clean = sanitizeErrorText(raw);
    return clean || statusFallback(err.status);
  }

  if (
    (typeof DOMException !== 'undefined' &&
      err instanceof DOMException &&
      err.name === 'AbortError') ||
    (typeof err === 'object' &&
      err !== null &&
      'name' in err &&
      (err as { name?: unknown }).name === 'AbortError')
  ) {
    return 'Die Anfrage wurde abgebrochen.';
  }

  if (err instanceof Error) {
    if (INTERNAL_JS_ERROR_NAMES.has(err.name) || INTERNAL_JS_ERROR_PATTERN.test(err.message.trim())) {
      return GENERIC_FALLBACK;
    }
    const clean = sanitizeErrorText(err.message);
    return clean || GENERIC_FALLBACK;
  }

  if (typeof err === 'string') {
    return sanitizeErrorText(err) || GENERIC_FALLBACK;
  }

  if (typeof err === 'object' && err !== null && 'message' in err && typeof err.message === 'string') {
    if (INTERNAL_JS_ERROR_PATTERN.test(err.message.trim())) {
      return GENERIC_FALLBACK;
    }
    return sanitizeErrorText(err.message) || GENERIC_FALLBACK;
  }

  return GENERIC_FALLBACK;
}

/** The action failed because the data on screen is outdated; reload it. */
export function isStaleError(err: unknown): boolean {
  return err instanceof ApiError && STALE.has(err.code);
}
