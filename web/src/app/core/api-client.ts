import { Injectable, InjectionToken, inject, signal } from '@angular/core';
import { ValidationDetail } from './models';

/** The fetch implementation the client uses. Replaced in tests. */
export const FETCH = new InjectionToken<typeof fetch>('FETCH', {
  providedIn: 'root',
  factory: () => globalThis.fetch.bind(globalThis),
});

/** Base path of the REST API. */
export const API_BASE = new InjectionToken<string>('API_BASE', {
  providedIn: 'root',
  factory: () => '/api',
});

/** Error answer of the API, `{"error": {"code", "message", "details"?}}`. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly details: ValidationDetail[] = [],
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

export type QueryValue = string | number | boolean | undefined | null;

export interface RequestOptions {
  query?: Record<string, QueryValue>;
  body?: unknown;
  /** Multipart body; mutually exclusive with `body`. */
  form?: FormData;
  signal?: AbortSignal;
}

/**
 * Low-level HTTP client: cookie session, CSRF header on every non-GET request,
 * JSON in and out, API errors as {@link ApiError}.
 */
@Injectable({ providedIn: 'root' })
export class ApiClient {
  private readonly fetchFn = inject(FETCH);
  private readonly base = inject(API_BASE);
  private unauthorizedHandler: (() => void) | null = null;

  /** CSRF token from `/api/auth/me` or the login answer. */
  readonly csrfToken = signal<string | null>(null);

  /** Called on every 401 answer, except for the auth endpoints themselves. */
  onUnauthorized(handler: () => void): void {
    this.unauthorizedHandler = handler;
  }

  get<T>(path: string, options: Omit<RequestOptions, 'body' | 'form'> = {}): Promise<T> {
    return this.request<T>('GET', path, options);
  }

  post<T>(path: string, body?: unknown, options: RequestOptions = {}): Promise<T> {
    return this.request<T>('POST', path, { ...options, body });
  }

  put<T>(path: string, body?: unknown, options: RequestOptions = {}): Promise<T> {
    return this.request<T>('PUT', path, { ...options, body });
  }

  patch<T>(path: string, body?: unknown, options: RequestOptions = {}): Promise<T> {
    return this.request<T>('PATCH', path, { ...options, body });
  }

  delete<T = void>(path: string, options: RequestOptions = {}): Promise<T> {
    return this.request<T>('DELETE', path, options);
  }

  /** Builds the URL for a path below the API base, with query parameters. */
  url(path: string, query?: Record<string, QueryValue>): string {
    let url = this.base + path;
    if (query) {
      const params = new URLSearchParams();
      for (const [key, value] of Object.entries(query)) {
        if (value !== undefined && value !== null && value !== '') {
          params.set(key, String(value));
        }
      }
      const text = params.toString();
      if (text) {
        url += (url.includes('?') ? '&' : '?') + text;
      }
    }
    return url;
  }

  async request<T>(method: string, path: string, options: RequestOptions = {}): Promise<T> {
    const upperMethod = method.toUpperCase();
    const headers: Record<string, string> = { Accept: 'application/json' };
    let body: BodyInit | undefined;
    if (options.form) {
      body = options.form;
    } else if (options.body !== undefined) {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(options.body);
    }
    const token = this.csrfToken();
    if (upperMethod !== 'GET' && upperMethod !== 'HEAD' && upperMethod !== 'OPTIONS' && token) {
      headers['X-CSRF-Token'] = token;
    }

    let response: Response;
    try {
      response = await this.fetchFn(this.url(path, options.query), {
        method: upperMethod,
        headers,
        body,
        credentials: 'same-origin',
        signal: options.signal,
      });
    } catch (err) {
      if (isAbortError(err)) {
        throw err;
      }
      throw new ApiError(0, 'network', 'Der Server ist nicht erreichbar. Prüfe deine Verbindung.');
    }

    const cleanPath = path.split('?', 1)[0];
    if (
      response.status === 401 &&
      !cleanPath.startsWith('/auth/') &&
      cleanPath !== '/setup' &&
      !cleanPath.startsWith('/setup/')
    ) {
      this.unauthorizedHandler?.();
    }
    if (!response.ok) {
      throw await toApiError(response);
    }
    if (response.status === 204) {
      return undefined as T;
    }
    const text = await response.text();
    if (!text) {
      return undefined as T;
    }
    try {
      return JSON.parse(text) as T;
    } catch {
      throw new ApiError(
        response.status,
        'invalid_response',
        'Die Antwort des Servers konnte nicht verarbeitet werden.',
      );
    }
  }
}

function isAbortError(err: unknown): boolean {
  return (
    err !== null &&
    typeof err === 'object' &&
    'name' in err &&
    (err as { name?: unknown }).name === 'AbortError'
  );
}

async function toApiError(response: Response): Promise<ApiError> {
  let code = 'http_' + response.status;
  let message = `Anfrage fehlgeschlagen (HTTP ${response.status}).`;
  let details: ValidationDetail[] = [];
  try {
    const payload = (await response.json()) as {
      error?: { code?: string; message?: string; details?: ValidationDetail[] };
    };
    if (payload?.error) {
      code = payload.error.code ?? code;
      message = payload.error.message ?? message;
      details = Array.isArray(payload.error.details) ? payload.error.details : [];
    }
  } catch (err) {
    if (isAbortError(err)) {
      throw err;
    }
    // Body is not JSON; keep the generic message.
  }
  return new ApiError(response.status, code, message, details);
}

/** Readable message for any error thrown by the API layer, including field details. */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    const extra = [...new Set(err.details.map((d) => d.message))].filter(
      (m) => m && m !== err.message,
    );
    return [err.message, ...extra].join(' ');
  }
  if (err instanceof Error) {
    return err.message;
  }
  return 'Unbekannter Fehler.';
}
