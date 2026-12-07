import { TestBed } from '@angular/core/testing';
import {
  ActivatedRouteSnapshot,
  Router,
  RouterStateSnapshot,
  UrlTree,
  provideRouter,
} from '@angular/router';
import { ApiClient, FETCH } from './api-client';
import { authGuard, guestGuard, roleGuard, setupGuard, setupPageGuard } from './guards';
import { User } from './models';
import { Session } from './session';
import { Responder, fakeFetch, jsonResponse } from './testing';

const admin: User = {
  id: 'u1',
  username: 'admin',
  displayName: 'Admin',
  role: 'ADMIN',
  active: true,
  createdAt: '2026-01-01T00:00:00Z',
};

function setup(routes: Record<string, Responder>) {
  const fake = fakeFetch(routes);
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  return {
    router: TestBed.inject(Router),
    session: TestBed.inject(Session),
    requests: fake.requests,
  };
}

function run(guard: typeof setupGuard, url = '/') {
  return TestBed.runInInjectionContext(() =>
    guard({} as ActivatedRouteSnapshot, { url } as RouterStateSnapshot),
  ) as Promise<boolean | UrlTree>;
}

const unauthorized = () =>
  jsonResponse({ error: { code: 'unauthorized', message: 'Nicht angemeldet' } }, 401);

describe('setupGuard', () => {
  it('redirects to /setup while setup is required', async () => {
    const { router } = setup({
      'GET /api/setup/status': () => jsonResponse({ setupRequired: true }),
    });
    const result = await run(setupGuard);
    expect(router.serializeUrl(result as UrlTree)).toBe('/setup');
  });

  it('lets the navigation pass when setup is done, and caches the answer', async () => {
    const { requests } = setup({
      'GET /api/setup/status': () => jsonResponse({ setupRequired: false }),
    });
    expect(await run(setupGuard)).toBe(true);
    expect(await run(setupGuard)).toBe(true);
    expect(requests.length).toBe(1);
  });

  it('lets the navigation pass when the server is unreachable', async () => {
    setup({ 'GET /api/setup/status': () => new Response('x', { status: 503 }) });
    expect(await run(setupGuard)).toBe(true);
  });
});

describe('setupPageGuard', () => {
  it('allows /setup while required', async () => {
    setup({ 'GET /api/setup/status': () => jsonResponse({ setupRequired: true }) });
    expect(await run(setupPageGuard)).toBe(true);
  });

  it('sends to /login once setup is done', async () => {
    const { router } = setup({
      'GET /api/setup/status': () => jsonResponse({ setupRequired: false }),
    });
    expect(router.serializeUrl((await run(setupPageGuard)) as UrlTree)).toBe('/login');
  });
});

describe('authGuard', () => {
  it('allows logged-in users and stores the CSRF token', async () => {
    const { session } = setup({
      'GET /api/auth/me': () => jsonResponse({ user: admin, csrfToken: 'csrf-1' }),
    });
    expect(await run(authGuard)).toBe(true);
    expect(session.user()).toEqual(admin);
    expect(TestBed.inject(ApiClient).csrfToken()).toBe('csrf-1');
  });

  it('redirects to /login with the target URL', async () => {
    const { router, session } = setup({ 'GET /api/auth/me': unauthorized });
    const result = (await run(authGuard, '/review/42')) as UrlTree;
    expect(router.serializeUrl(result)).toBe('/login?returnUrl=%2Freview%2F42');
    expect(session.user()).toBeNull();
  });
});

describe('guestGuard', () => {
  it('sends logged-in users to the overview', async () => {
    const { router } = setup({
      'GET /api/auth/me': () => jsonResponse({ user: admin, csrfToken: 'c' }),
    });
    expect(router.serializeUrl((await run(guestGuard)) as UrlTree)).toBe('/');
  });

  it('shows the login page to guests', async () => {
    setup({ 'GET /api/auth/me': unauthorized });
    expect(await run(guestGuard)).toBe(true);
  });
});

describe('roleGuard', () => {
  it('lets admins pass every role check', () => {
    const { session } = setup({});
    session.user.set(admin);
    expect(
      TestBed.runInInjectionContext(() => roleGuard('REVIEWER')({} as never, {} as never)),
    ).toBe(true);
  });

  it('redirects users without the role', () => {
    const { session, router } = setup({});
    session.user.set({ ...admin, role: 'EDITOR' });
    const result = TestBed.runInInjectionContext(() =>
      roleGuard('ADMIN')({} as never, {} as never),
    ) as UrlTree;
    expect(router.serializeUrl(result)).toBe('/');
  });
});

describe('Session', () => {
  it('logs in, keeps the CSRF token and clears it on logout', async () => {
    const { session } = setup({
      'POST /api/auth/login': () => jsonResponse({ user: admin, csrfToken: 'c2' }),
      'POST /api/auth/logout': () => new Response(null, { status: 204 }),
    });
    await session.login('admin', 'geheim');
    expect(TestBed.inject(ApiClient).csrfToken()).toBe('c2');
    expect(session.isAdmin()).toBe(true);
    await session.logout();
    expect(session.user()).toBeNull();
    expect(TestBed.inject(ApiClient).csrfToken()).toBeNull();
  });

  it('forgets the cached user when the session expires, so /login is reachable again', async () => {
    let loggedIn = true;
    const { session, router } = setup({
      'GET /api/auth/me': () =>
        loggedIn ? jsonResponse({ user: admin, csrfToken: 'c' }) : unauthorized(),
      'GET /api/overview': unauthorized,
    });
    const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
    expect(await run(authGuard)).toBe(true);
    loggedIn = false;
    await expect(TestBed.inject(ApiClient).get('/overview')).rejects.toBeTruthy();
    expect(session.user()).toBeNull();
    expect(navigate).toHaveBeenCalled();
    expect(await run(guestGuard)).toBe(true);
    expect(await run(authGuard)).not.toBe(true);
  });

  it('marks setup as done after completing it', async () => {
    const { session } = setup({
      'POST /api/setup': () => new Response(null, { status: 204 }),
      'GET /api/auth/me': () => jsonResponse({ user: admin, csrfToken: 'c3' }),
    });
    const user = await session.completeSetup({
      setupKey: 'k',
      username: 'admin',
      displayName: 'Admin',
      password: 'x'.repeat(12),
    });
    expect(user).toEqual(admin);
    expect(session.setupRequired()).toBe(false);
  });
});
