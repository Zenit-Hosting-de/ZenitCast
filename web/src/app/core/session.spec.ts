import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { ApiClient, ApiError, FETCH } from './api-client';
import { User } from './models';
import { Session } from './session';
import { Responder, fakeFetch, jsonResponse } from './testing';

const editor: User = {
  id: 'u2',
  username: 'eva',
  displayName: 'Eva',
  role: 'EDITOR',
  active: true,
  createdAt: '2026-01-01T00:00:00Z',
};

function setup(routes: Record<string, Responder>) {
  const fake = fakeFetch(routes);
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  return { session: TestBed.inject(Session), requests: fake.requests };
}

const failure = (status: number) => () =>
  jsonResponse({ error: { code: 'x', message: `HTTP ${status}` } }, status);

describe('Session roles', () => {
  it('grants only the listed roles, admins everything and guests nothing', () => {
    const { session } = setup({});
    expect(session.hasRole('EDITOR')).toBe(false);
    session.user.set(editor);
    expect(session.hasRole('EDITOR', 'REVIEWER')).toBe(true);
    expect(session.hasRole('REVIEWER')).toBe(false);
    expect(session.isAdmin()).toBe(false);
    session.user.set({ ...editor, role: 'ADMIN' });
    expect(session.hasRole('REVIEWER')).toBe(true);
  });
});

describe('Session.loadUser', () => {
  it('asks the server once and reuses the answer', async () => {
    const { session, requests } = setup({
      'GET /api/auth/me': () => jsonResponse({ user: editor, csrfToken: 't' }),
    });
    await Promise.all([session.loadUser(), session.loadUser()]);
    expect(await session.loadUser()).toEqual(editor);
    expect(requests.length).toBe(1);
    await session.loadUser(true);
    expect(requests.length).toBe(2);
  });

  it('treats 403 as logged out', async () => {
    const { session } = setup({ 'GET /api/auth/me': failure(403) });
    expect(await session.loadUser()).toBeNull();
    expect(session.user()).toBeNull();
  });

  it('does not cache server errors, so the next call tries again', async () => {
    let fail = true;
    const { session, requests } = setup({
      'GET /api/auth/me': () =>
        fail ? failure(500)() : jsonResponse({ user: editor, csrfToken: 't' }),
    });
    await expect(session.loadUser()).rejects.toBeInstanceOf(ApiError);
    expect(session.user()).toBeUndefined();
    fail = false;
    expect(await session.loadUser()).toEqual(editor);
    expect(requests.length).toBe(2);
  });
});

describe('Session.checkSetup', () => {
  it('caches the answer but retries after an error', async () => {
    let fail = true;
    const { session, requests } = setup({
      'GET /api/setup/status': () =>
        fail ? failure(502)() : jsonResponse({ setupRequired: true }),
    });
    await expect(session.checkSetup()).rejects.toBeInstanceOf(ApiError);
    fail = false;
    expect(await session.checkSetup()).toBe(true);
    expect(await session.checkSetup()).toBe(true);
    expect(session.setupRequired()).toBe(true);
    expect(requests.length).toBe(2);
  });
});

describe('Session.logout', () => {
  it('forgets the user and token even when the server call fails', async () => {
    const { session } = setup({
      'POST /api/auth/login': () => jsonResponse({ user: editor, csrfToken: 't' }),
      'POST /api/auth/logout': failure(500),
    });
    await session.login('eva', 'geheim');
    await expect(session.logout()).rejects.toBeInstanceOf(ApiError);
    expect(session.user()).toBeNull();
    expect(TestBed.inject(ApiClient).csrfToken()).toBeNull();
    expect(await session.loadUser()).toBeNull();
  });
});

describe('Session expiry', () => {
  it('sends a logged-in user to /login with the current URL on a 401 and marks sessionExpired', async () => {
    const { session } = setup({
      'GET /api/drafts': failure(401),
      'POST /api/auth/login': () => jsonResponse({ user: editor, csrfToken: 't2' }),
    });
    session.user.set(editor);
    const router = TestBed.inject(Router);
    vi.spyOn(router, 'url', 'get').mockReturnValue('/review');
    const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
    await expect(TestBed.inject(ApiClient).get('/drafts')).rejects.toBeInstanceOf(ApiError);
    expect(session.sessionExpired()).toBe(true);
    expect(navigate).toHaveBeenCalledWith(['/login'], { queryParams: { returnUrl: '/review' } });
    await session.login('eva', 'geheim');
    expect(session.sessionExpired()).toBe(false);
  });

  it('ignores 401 answers while nobody is logged in', async () => {
    const { session } = setup({ 'GET /api/drafts': failure(401) });
    session.user.set(null);
    const navigate = vi.spyOn(TestBed.inject(Router), 'navigate');
    await expect(TestBed.inject(ApiClient).get('/drafts')).rejects.toBeInstanceOf(ApiError);
    expect(session.sessionExpired()).toBe(false);
    expect(navigate).not.toHaveBeenCalled();
  });

  it('sanitizes the returnUrl on session expiry redirect', async () => {
    const { session } = setup({ 'GET /api/drafts': failure(401) });
    session.user.set(editor);
    const router = TestBed.inject(Router);
    vi.spyOn(router, 'url', 'get').mockReturnValue('//evil.example/steal');
    const navigate = vi.spyOn(router, 'navigate').mockResolvedValue(true);
    await expect(TestBed.inject(ApiClient).get('/drafts')).rejects.toBeInstanceOf(ApiError);
    expect(navigate).toHaveBeenCalledWith(['/login'], { queryParams: { returnUrl: '/' } });
  });
});

describe('Session stale request guards', () => {
  it('ignores stale loadUser response after login', async () => {
    let resolveMe!: (res: Response) => void;
    const { session } = setup({
      'GET /api/auth/me': () =>
        new Promise<Response>((resolve) => {
          resolveMe = resolve;
        }),
      'POST /api/auth/login': () => jsonResponse({ user: editor, csrfToken: 'fresh' }),
    });
    const pendingMe = session.loadUser();
    await session.login('eva', 'geheim');
    resolveMe(failure(401)());
    await pendingMe;
    expect(session.user()).toEqual(editor);
    expect(TestBed.inject(ApiClient).csrfToken()).toBe('fresh');
  });

  it('ignores stale checkSetup response after a newer force call', async () => {
    const resolvers: ((res: Response) => void)[] = [];
    const { session } = setup({
      'GET /api/setup/status': () =>
        new Promise<Response>((resolve) => {
          resolvers.push(resolve);
        }),
    });
    const first = session.checkSetup();
    const second = session.checkSetup(true);
    resolvers[1](jsonResponse({ setupRequired: false }));
    await second;
    resolvers[0](jsonResponse({ setupRequired: true }));
    await first;
    expect(session.setupRequired()).toBe(false);
  });
});
