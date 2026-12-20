import { Injectable, computed, inject, signal } from '@angular/core';
import { Router } from '@angular/router';
import { Api } from './api';
import { ApiClient, ApiError } from './api-client';
import { Role, SetupRequest, User } from './models';

/**
 * Ensures a return URL stays on this origin and avoids auth/setup redirect loops.
 * Rejects protocol-relative URLs, backslashes, control characters and absolute URLs.
 */
export function safeReturnUrl(url: string | null | undefined): string {
  if (!url || !url.startsWith('/') || url.startsWith('//') || url.includes('\\')) {
    return '/';
  }
  if (url !== url.trim()) {
    return '/';
  }
  for (let i = 0; i < url.length; i++) {
    const code = url.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return '/';
    }
  }
  try {
    const parsed = new URL(url, 'http://local.invalid');
    if (parsed.origin !== 'http://local.invalid') {
      return '/';
    }
    const firstSegment = (parsed.pathname.split('/')[1] ?? '').split(';')[0];
    if (firstSegment === 'login' || firstSegment === 'setup') {
      return '/';
    }
  } catch {
    return '/';
  }
  return url;
}

/**
 * Holds the logged-in user, the CSRF token and the setup state. Both checks are
 * cached; guards call them on every navigation.
 */
@Injectable({ providedIn: 'root' })
export class Session {
  private readonly api = inject(Api);
  private readonly http = inject(ApiClient);
  private readonly router = inject(Router);

  private userRequest: Promise<User | null> | null = null;
  private setupRequest: Promise<boolean> | null = null;

  /** `undefined` while unknown, `null` when nobody is logged in. */
  readonly user = signal<User | null | undefined>(undefined);
  /** `undefined` while unknown. */
  readonly setupRequired = signal<boolean | undefined>(undefined);
  /** True after a mid-session 401 forced a redirect to /login, so leave guards do not block it. */
  readonly sessionExpired = signal(false);
  readonly role = computed(() => this.user()?.role ?? null);
  readonly isAdmin = computed(() => this.role() === 'ADMIN');

  constructor() {
    this.http.onUnauthorized(() => {
      if (this.user()) {
        this.sessionExpired.set(true);
        this.clear();
        this.userRequest = Promise.resolve(null);
        void this.router.navigate(['/login'], {
          queryParams: { returnUrl: safeReturnUrl(this.router.url) },
        });
      }
    });
  }

  /** Whether the user has one of the roles. Admins may do everything. */
  hasRole(...roles: Role[]): boolean {
    const role = this.role();
    return role === 'ADMIN' || (role !== null && roles.includes(role));
  }

  /** Asks the server once whether setup is still required. */
  checkSetup(force = false): Promise<boolean> {
    if (!force && this.setupRequest) {
      return this.setupRequest;
    }
    const request: Promise<boolean> = this.api.setupStatus().then(
      (status) => {
        if (this.setupRequest !== request) {
          return this.setupRequired() ?? status.setupRequired;
        }
        this.setupRequired.set(status.setupRequired);
        return status.setupRequired;
      },
      (err: unknown) => {
        if (this.setupRequest === request) {
          this.setupRequest = null;
        }
        throw err;
      },
    );
    this.setupRequest = request;
    return request;
  }

  /** Loads the current user once; resolves `null` when not logged in. */
  loadUser(force = false): Promise<User | null> {
    if (!force && this.userRequest) {
      return this.userRequest;
    }
    const request: Promise<User | null> = this.api.me().then(
      (info) => {
        if (this.userRequest !== request) {
          return this.user() ?? null;
        }
        this.sessionExpired.set(false);
        this.http.csrfToken.set(info.csrfToken);
        this.user.set(info.user);
        return info.user;
      },
      (err: unknown) => {
        if (this.userRequest !== request) {
          return this.user() ?? null;
        }
        if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
          this.clear();
          this.userRequest = Promise.resolve(null);
          return null;
        }
        this.userRequest = null;
        throw err;
      },
    );
    this.userRequest = request;
    return request;
  }

  async login(username: string, password: string): Promise<User> {
    const info = await this.api.login(username, password);
    this.sessionExpired.set(false);
    this.http.csrfToken.set(info.csrfToken);
    this.user.set(info.user);
    this.userRequest = Promise.resolve(info.user);
    return info.user;
  }

  /** Completes the first setup; the server logs the new admin in. */
  async completeSetup(body: SetupRequest): Promise<User | null> {
    await this.api.setup(body);
    this.setupRequired.set(false);
    this.setupRequest = Promise.resolve(false);
    return this.loadUser(true);
  }

  async logout(): Promise<void> {
    try {
      await this.api.logout();
    } finally {
      this.clear();
      this.userRequest = Promise.resolve(null);
    }
  }

  private clear(): void {
    this.user.set(null);
    this.http.csrfToken.set(null);
  }
}
