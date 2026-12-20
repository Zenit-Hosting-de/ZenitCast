import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { LoginPage } from './login';

const admin: User = {
  id: 'u1',
  username: 'admin',
  displayName: 'Admin',
  role: 'ADMIN',
  active: true,
  createdAt: '2026-01-01T00:00:00Z',
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

function render(routes: Record<string, Responder>, returnUrl?: string) {
  const fake = fakeFetch(routes);
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  const navigate = vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
  const fixture = TestBed.createComponent(LoginPage);
  if (returnUrl !== undefined) {
    fixture.componentRef.setInput('returnUrl', returnUrl);
  }
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const type = (id: string, value: string) => {
    const input = el.querySelector(`#${id}`) as HTMLInputElement;
    input.value = value;
    input.dispatchEvent(new Event('input'));
  };
  const submit = async () => {
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(fixture);
  };
  return { fixture, el, type, submit, navigate, requests: fake.requests };
}

const ok = () => jsonResponse({ user: admin, csrfToken: 'c1' });

describe('LoginPage', () => {
  it('asks for both fields without calling the server', async () => {
    const { el, submit, requests } = render({ 'POST /api/auth/login': ok });
    await submit();
    expect(requests).toEqual([]);
    expect(el.textContent).toContain('Gib deinen Benutzernamen ein.');
    expect(el.textContent).toContain('Gib dein Passwort ein.');
  });

  it('logs in with the entered credentials and goes to the return URL', async () => {
    const { type, submit, navigate, requests } = render(
      { 'POST /api/auth/login': ok },
      '/review?status=open',
    );
    type('login-user', 'admin');
    type('login-pass', 'geheim');
    await submit();
    expect(requests.map((r) => [r.method, r.url, JSON.parse(String(r.body))])).toEqual([
      ['POST', '/api/auth/login', { username: 'admin', password: 'geheim' }],
    ]);
    expect(TestBed.inject(Session).user()).toEqual(admin);
    expect(navigate).toHaveBeenCalledWith('/review?status=open');
  });

  it.each([
    '//evil.example',
    'https://evil.example',
    '',
    '/\\evil.example',
    '/login',
    '/setup',
    ' /overview',
    '/review\n//evil',
  ])('ignores the return URL %j that leaves the app or loops auth', async (target) => {
    const { type, submit, navigate } = render({ 'POST /api/auth/login': ok }, target);
    type('login-user', 'admin');
    type('login-pass', 'geheim');
    await submit();
    expect(navigate).toHaveBeenCalledWith('/');
  });

  it('explains wrong credentials and stays on the page', async () => {
    const { el, type, submit, navigate } = render({
      'POST /api/auth/login': () =>
        jsonResponse({ error: { code: 'unauthorized', message: 'invalid credentials' } }, 401),
    });
    type('login-user', 'admin');
    type('login-pass', 'falsch');
    await submit();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Benutzername oder Passwort stimmen nicht.',
    );
    expect(navigate).not.toHaveBeenCalled();
    expect(TestBed.inject(Session).user()).toBeUndefined();
  });

  it('shows the server message for other failures', async () => {
    const { el, type, submit } = render({
      'POST /api/auth/login': () =>
        jsonResponse({ error: { code: 'rate_limited', message: 'Zu viele Versuche.' } }, 429),
    });
    type('login-user', 'admin');
    type('login-pass', 'geheim');
    await submit();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Zu viele Versuche.');
  });
});
