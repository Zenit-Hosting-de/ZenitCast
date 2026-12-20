import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { Responder, emptyResponse, fakeFetch, jsonResponse } from '../core/testing';
import { SetupPage } from './setup';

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

function render(routes: Record<string, Responder>) {
  const fake = fakeFetch(routes);
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const fixture = TestBed.createComponent(SetupPage);
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const type = (id: string, value: string) => {
    const input = el.querySelector(`#${id}`) as HTMLInputElement;
    input.value = value;
    input.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  };
  const click = async (label: string) => {
    [...el.querySelectorAll('button')].find((b) => b.textContent?.includes(label))!.click();
    await settle(fixture);
  };
  const fillAccount = (password = 'sehr-geheim-12', repeat = password) => {
    type('setup-user', 'admin');
    type('setup-name', 'Admin');
    type('setup-pass', password);
    type('setup-pass2', repeat);
  };
  return { fixture, el, type, click, fillAccount, navigate, requests: fake.requests };
}

const done = {
  'POST /api/setup': () => emptyResponse(),
  'GET /api/auth/me': () => jsonResponse({ user: admin, csrfToken: 'c1' }),
};

/** The wizard step whose heading has the given title. */
function step(el: HTMLElement, title: string): Element {
  return [...el.querySelectorAll('z-wizard-step')].find((s) => s.textContent?.includes(title))!;
}

describe('SetupPage', () => {
  it('needs the setup key before the admin step opens', async () => {
    const { el, type, click } = render(done);
    await click('Weiter zum Admin-Konto');
    expect(el.textContent).toContain('Gib den Setup-Key ein.');
    expect(el.querySelector('#setup-user')).toBeNull();

    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    expect(step(el, 'Admin-Konto').querySelector('#setup-user')).not.toBeNull();
    expect(el.querySelector('#setup-key')).toBeNull();
  });

  it('rejects short and mismatching passwords without calling the server', async () => {
    const { el, type, click, fillAccount, requests } = render(done);
    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    fillAccount('kurz', 'anders');
    await click('Einrichtung abschließen');
    expect(el.textContent).toContain('Das Passwort braucht mindestens 12 Zeichen.');
    expect(el.textContent).toContain('Die Passwörter stimmen nicht überein.');
    expect(requests).toEqual([]);
  });

  it('sends key and account without the repetition and opens the overview', async () => {
    const { type, click, fillAccount, navigate, requests } = render(done);
    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    const setup = requests.find((r) => r.url === '/api/setup')!;
    expect(JSON.parse(String(setup.body))).toEqual({
      setupKey: 'schluessel',
      username: 'admin',
      displayName: 'Admin',
      password: 'sehr-geheim-12',
    });
    expect(TestBed.inject(Session).user()).toEqual(admin);
    expect(navigate).toHaveBeenCalledWith(['/']);
  });

  it('checks the username format before calling the server', async () => {
    const { el, type, click, requests } = render(done);
    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    type('setup-user', 'Admin Name');
    type('setup-name', 'Admin');
    type('setup-pass', 'sehr-geheim-12');
    type('setup-pass2', 'sehr-geheim-12');
    await click('Einrichtung abschließen');
    expect(step(el, 'Admin-Konto').querySelector('z-field')?.textContent).toContain(
      'Kleinbuchstaben a–z, Ziffern, Punkt, Binde- und Unterstrich; 2–64 Zeichen.',
    );
    expect(requests).toEqual([]);
  });

  it('clears a previous step-1 error alert when advancing to step 2', async () => {
    const { el, type, click, fillAccount } = render({
      'POST /api/setup': () =>
        jsonResponse(
          { error: { code: 'invalid_setup_key', message: 'Der Setup-Key ist falsch.' } },
          403,
        ),
    });
    type('setup-key', 'falsch');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Der Setup-Key ist falsch.');
    type('setup-key', 'richtig');
    await click('Weiter zum Admin-Konto');
    expect(el.querySelector('[role="alert"]')).toBeNull();
  });

  it('explains where the setup key is', () => {
    const { el } = render(done);
    const text = el.textContent ?? '';
    expect(text).toContain('Das Installationsskript zeigt ihn am Ende an.');
    expect(text).toContain('Wo finde ich den Setup-Key?');
    expect(text).toContain("jsonpath='{.data.setup-key}'");
  });

  it('keeps the account step and marks the username on 422', async () => {
    const { el, type, click, fillAccount, navigate } = render({
      'POST /api/setup': () =>
        jsonResponse(
          {
            error: {
              code: 'invalid',
              message: 'Prüfe deine Eingaben.',
              details: [{ path: 'username', message: 'Der Benutzername ist ungültig.' }],
            },
          },
          422,
        ),
    });
    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    const account = step(el, 'Admin-Konto');
    expect(account.querySelector('#setup-user')).not.toBeNull();
    expect(account.textContent).toContain('Der Benutzername ist ungültig.');
    expect(el.querySelector('#setup-key')).toBeNull();
    expect(navigate).not.toHaveBeenCalled();
  });

  it('keeps the account step when the username is taken (409)', async () => {
    const { el, type, click, fillAccount } = render({
      'POST /api/setup': () =>
        jsonResponse(
          { error: { code: 'conflict', message: 'Dieser Benutzername ist bereits vergeben.' } },
          409,
        ),
    });
    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    const account = step(el, 'Admin-Konto');
    expect(account.querySelector('#setup-user')).not.toBeNull();
    expect(account.textContent).toContain('Dieser Benutzername ist bereits vergeben.');
  });

  it('sends a finished setup to the login', async () => {
    let setupRequired = true;
    const { type, click, fillAccount, navigate } = render({
      'POST /api/setup': () => {
        setupRequired = false;
        return jsonResponse(
          {
            error: {
              code: 'setup_completed',
              message: 'Die Einrichtung ist bereits abgeschlossen.',
            },
          },
          409,
        );
      },
      'GET /api/setup/status': () => jsonResponse({ setupRequired }),
    });
    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    expect(TestBed.inject(Session).setupRequired()).toBe(false);
    expect(navigate).toHaveBeenCalledWith(['/login']);
  });

  it('shows a wrong setup key and returns to the key step', async () => {
    const { el, type, click, fillAccount, navigate } = render({
      'POST /api/setup': () =>
        jsonResponse(
          {
            error: {
              code: 'invalid_setup_key',
              message:
                'Der Setup-Key ist falsch. Kopiere ihn ohne Leerzeichen; Groß-/Kleinschreibung zählt.',
            },
          },
          401,
        ),
    });
    type('setup-key', 'falsch');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Kopiere ihn ohne Leerzeichen',
    );
    expect(step(el, 'Setup-Key').querySelector('#setup-key')).not.toBeNull();
    expect(navigate).not.toHaveBeenCalled();
  });

  it('shows the server error and returns to the key step', async () => {
    const { el, type, click, fillAccount, navigate } = render({
      'POST /api/setup': () =>
        jsonResponse({ error: { code: 'forbidden', message: 'Der Setup-Key stimmt nicht.' } }, 403),
    });
    type('setup-key', 'falsch');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Der Setup-Key stimmt nicht.',
    );
    expect(step(el, 'Setup-Key').querySelector('#setup-key')).not.toBeNull();
    expect(navigate).not.toHaveBeenCalled();
  });

  it('advances from step 1 when submitting the form with Enter', async () => {
    const { el, type, fixture } = render(done);
    type('setup-key', 'schluessel');
    el.querySelector('#setup-step-1')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(fixture);
    expect(step(el, 'Admin-Konto').querySelector('#setup-user')).not.toBeNull();
  });

  it('redirects to login when setupRequired is already false on error', async () => {
    const { type, click, fillAccount, navigate } = render({
      'POST /api/setup': () =>
        jsonResponse({ error: { code: 'forbidden', message: 'Nicht erlaubt.' } }, 403),
    });
    TestBed.inject(Session).setupRequired.set(false);
    type('setup-key', 'schluessel');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    expect(navigate).toHaveBeenCalledWith(['/login']);
  });

  it('routes 422 setupKey errors back to step 1 and surfaces unmapped 422 details', async () => {
    const { el, type, click, fillAccount } = render({
      'POST /api/setup': () =>
        jsonResponse(
          {
            error: {
              code: 'invalid',
              message: 'Prüfe deine Eingaben.',
              details: [{ path: 'setupKey', message: 'Setup-Key zu kurz.' }],
            },
          },
          422,
        ),
    });
    type('setup-key', 'abc');
    await click('Weiter zum Admin-Konto');
    fillAccount();
    await click('Einrichtung abschließen');
    expect(step(el, 'Setup-Key').querySelector('#setup-key')).not.toBeNull();
    expect(step(el, 'Setup-Key').textContent).toContain('Setup-Key zu kurz.');

    TestBed.resetTestingModule();
    const unmapped = render({
      'POST /api/setup': () =>
        jsonResponse(
          {
            error: {
              code: 'invalid',
              message: 'Prüfe deine Eingaben.',
              details: [
                { path: 'username', message: 'Benutzername ungültig.' },
                { path: 'other', message: 'Unbekanntes Detail.' },
              ],
            },
          },
          422,
        ),
    });
    unmapped.type('setup-key', 'schluessel');
    await unmapped.click('Weiter zum Admin-Konto');
    unmapped.fillAccount();
    await unmapped.click('Einrichtung abschließen');
    expect(unmapped.el.querySelector('[role="alert"]')?.textContent).toContain(
      'Unbekanntes Detail.',
    );
    expect(step(unmapped.el, 'Admin-Konto').textContent).toContain('Benutzername ungültig.');
  });
});
