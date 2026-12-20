import { DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Observable, of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { Role } from '../core/models';
import { Session } from '../core/session';
import { Responder, emptyResponse, fakeFetch, jsonResponse } from '../core/testing';
import { PasswordDialog, SettingsPage } from './settings';

function signIn(role: Role): void {
  TestBed.inject(Session).user.set({
    id: 'u1',
    username: 'u1',
    displayName: 'U1',
    role,
    active: true,
    createdAt: '2026-12-07T09:00:00Z',
  });
}

describe('SettingsPage', () => {
  it('reports only the documents the import actually changed', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([]),
      'POST /api/config/import': () => jsonResponse({ changed: ['general'] }),
    });
    const toast = { success: vi.fn(), error: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZDialog, useValue: { confirm: () => of(true) } },
        { provide: ZToast, useValue: toast },
      ],
    });
    signIn('ADMIN');
    const fixture = TestBed.createComponent(SettingsPage);
    fixture.detectChanges();
    const file = new File(
      [JSON.stringify({ documents: { general: {}, llm: {}, publishing: {} } })],
      'config.json',
    );
    const input = { files: [file], value: 'config.json' } as unknown as HTMLInputElement;
    await (
      fixture.componentInstance as unknown as { pick(i: HTMLInputElement): Promise<void> }
    ).pick(input);
    await vi.waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(toast.success).toHaveBeenCalledWith('1 von 3 Dokumenten geändert: general');
  });
});

describe('SettingsPage import', () => {
  async function importFile(
    content: string,
    options: { confirm?: boolean; response?: () => Response } = {},
  ) {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([]),
      ...(options.response ? { 'POST /api/config/import': options.response } : {}),
    });
    const toast = { success: vi.fn(), error: vi.fn() };
    const confirm = vi.fn(() => of(options.confirm ?? true));
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZDialog, useValue: { confirm } },
        { provide: ZToast, useValue: toast },
      ],
    });
    signIn('ADMIN');
    const fixture = TestBed.createComponent(SettingsPage);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('[role="tab"]')]
      .find((t) => t.textContent?.includes('Export und Import'))!
      .dispatchEvent(new MouseEvent('click', { bubbles: true }));
    fixture.detectChanges();
    const input = el.querySelector('input[type="file"]') as HTMLInputElement;
    Object.defineProperty(input, 'files', { value: [new File([content], 'config.json')] });
    input.dispatchEvent(new Event('change'));
    for (let i = 0; i < 6; i++) {
      await fixture.whenStable();
      await new Promise((r) => setTimeout(r));
      fixture.detectChanges();
    }
    const problems = () =>
      [...el.querySelectorAll('[role="alert"] li')].map((li) => li.textContent?.trim());
    const imports = fake.requests.filter((r) => r.url === '/api/config/import');
    return { problems, imports, toast, confirm };
  }

  it('rejects a file that is not JSON without asking', async () => {
    const { problems, confirm, imports } = await importFile('{kaputt');
    expect(problems()[0]).toMatch(/^\/: Kein gültiges JSON \(Zeile \d+, Spalte \d+\)\.$/);
    expect(confirm).not.toHaveBeenCalled();
    expect(imports).toEqual([]);
  });

  it('rejects JSON without documents', async () => {
    const { problems, confirm } = await importFile('{"documents": null}');
    expect(problems()).toEqual([
      '/: Die Datei braucht ein Objekt "documents" mit einem Eintrag pro Dokument.',
    ]);
    expect(confirm).not.toHaveBeenCalled();
  });

  it('rejects JSON where documents is an array', async () => {
    const { problems, confirm } = await importFile('{"documents": []}');
    expect(problems()).toEqual([
      '/: Die Datei braucht ein Objekt "documents" mit einem Eintrag pro Dokument.',
    ]);
    expect(confirm).not.toHaveBeenCalled();
  });

  it('rejects JSON with an empty documents object without asking', async () => {
    const { problems, confirm, imports } = await importFile('{"documents": {}}');
    expect(problems()).toEqual([
      'documents: Die Datei enthält keine Dokumente zum Importieren.',
    ]);
    expect(confirm).not.toHaveBeenCalled();
    expect(imports).toEqual([]);
  });

  it('announces export completion and ignores duplicate exports while busy', async () => {
    let resolveExport!: (r: Response) => void;
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([]),
      'GET /api/config/export': () => new Promise<Response>((r) => (resolveExport = r)),
    });
    const toast = { success: vi.fn(), error: vi.fn() };
    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:test');
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => undefined);
    try {
      TestBed.configureTestingModule({
        providers: [
          provideRouter([]),
          { provide: FETCH, useValue: fake.fetch },
          { provide: ZDialog, useValue: { confirm: () => of(true) } },
          { provide: ZToast, useValue: toast },
        ],
      });
      signIn('ADMIN');
      const fixture = TestBed.createComponent(SettingsPage);
      fixture.detectChanges();
      const el = fixture.nativeElement as HTMLElement;
      [...el.querySelectorAll('[role="tab"]')]
        .find((t) => t.textContent?.includes('Export und Import'))!
        .dispatchEvent(new MouseEvent('click', { bubbles: true }));
      fixture.detectChanges();

      const btn = [...el.querySelectorAll('button')].find((b) =>
        b.textContent?.includes('Konfiguration exportieren'),
      )!;
      btn.click();
      btn.click();
      expect(fake.requests.filter((r) => r.url === '/api/config/export').length).toBe(1);

      resolveExport(jsonResponse({ documents: { general: {} } }));
      await vi.waitFor(() => expect(toast.success).toHaveBeenCalledWith('Konfiguration exportiert'));
      expect(createUrl).toHaveBeenCalled();
      expect(clickSpy).toHaveBeenCalled();
    } finally {
      createUrl.mockRestore();
      revokeUrl.mockRestore();
      clickSpy.mockRestore();
    }
  });

  it('reports file read errors without throwing', async () => {
    const fake = fakeFetch({ 'GET /api/config': () => jsonResponse([]) });
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZDialog, useValue: { confirm: () => of(true) } },
        { provide: ZToast, useValue: { success: vi.fn(), error: vi.fn() } },
      ],
    });
    signIn('ADMIN');
    const fixture = TestBed.createComponent(SettingsPage);
    fixture.detectChanges();
    const file = new File(['{}'], 'config.json');
    vi.spyOn(file, 'text').mockRejectedValue(new Error('Lesefehler'));
    const input = { files: [file], value: 'config.json' } as unknown as HTMLInputElement;
    await (
      fixture.componentInstance as unknown as { pick(i: HTMLInputElement): Promise<void> }
    ).pick(input);
    fixture.detectChanges();
    expect(
      (
        fixture.componentInstance as unknown as { importProblems(): { message: string }[] }
      ).importProblems()[0].message,
    ).toContain('Lesefehler');
  });

  it('names the documents in the confirmation and imports nothing on cancel', async () => {
    const { confirm, imports } = await importFile('{"documents": {"general": {}}}', {
      confirm: false,
    });
    expect(confirm).toHaveBeenCalledWith(
      expect.objectContaining({
        title: '1 Dokument importieren?',
        body: expect.stringContaining('Überschrieben werden: general.'),
      }),
    );
    expect(imports).toEqual([]);
  });

  it('sends the file content and reports when nothing changed', async () => {
    const documents = { general: { name: 'ZenitCast' } };
    const { imports, toast } = await importFile(JSON.stringify({ documents }), {
      response: () => jsonResponse({ changed: [] }),
    });
    expect(JSON.parse(String(imports[0].body))).toEqual({ documents });
    expect(toast.success).toHaveBeenCalledWith(
      'Keine Änderungen: Alle Dokumente entsprechen schon der Datei.',
    );
  });

  it('lists the validation problems of a rejected import', async () => {
    const { problems, toast } = await importFile('{"documents": {"llm": {}}}', {
      response: () =>
        jsonResponse(
          {
            error: {
              code: 'validation',
              message: 'Ungültig.',
              details: [{ path: '/llm/model', message: 'fehlt' }],
            },
          },
          422,
        ),
    });
    expect(problems()).toEqual(['/llm/model: fehlt']);
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('shows other import errors as a toast', async () => {
    const { problems, toast } = await importFile('{"documents": {"llm": {}}}', {
      response: () => jsonResponse({ error: { code: 'internal', message: 'Kaputt.' } }, 500),
    });
    expect(problems()).toEqual([]);
    expect(toast.error).toHaveBeenCalledWith('Kaputt.');
  });
});

describe('SettingsPage own account', () => {
  async function renderPage(role: Role, closed: unknown) {
    const toast = { success: vi.fn(), error: vi.fn() };
    const open = vi.fn(() => ({ closed: of(closed) }));
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        {
          provide: FETCH,
          useValue: fakeFetch({ 'GET /api/config': () => jsonResponse([]) }).fetch,
        },
        { provide: ZDialog, useValue: { open, confirm: () => of(true) } },
        { provide: ZToast, useValue: toast },
      ],
    });
    signIn(role);
    const fixture = TestBed.createComponent(SettingsPage);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const tabs = () => [...el.querySelectorAll('[role="tab"]')].map((t) => t.textContent?.trim());
    return { fixture, el, tabs, toast, open };
  }

  for (const role of ['EDITOR', 'REVIEWER'] as Role[]) {
    it(`shows only the own account to ${role}`, async () => {
      const { el, tabs } = await renderPage(role, undefined);
      expect(tabs()).toEqual(['Mein Konto']);
      expect(el.textContent).toContain('Passwort ändern');
    });
  }

  it('offers the password change to admins too and confirms it', async () => {
    const { fixture, el, tabs, toast, open } = await renderPage('ADMIN', true);
    expect(tabs()).toContain('Mein Konto');
    [...el.querySelectorAll('[role="tab"]')]
      .find((t) => t.textContent?.includes('Mein Konto'))!
      .dispatchEvent(new MouseEvent('click', { bubbles: true }));
    fixture.detectChanges();
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Passwort ändern'))!
      .click();
    expect(open).toHaveBeenCalledWith(PasswordDialog);
    expect(toast.success).toHaveBeenCalledWith(
      'Passwort geändert. Andere Sitzungen wurden abgemeldet.',
    );
  });

  it('shows no toast when the dialog is cancelled', async () => {
    const { el, toast } = await renderPage('EDITOR', undefined);
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Passwort ändern'))!
      .click();
    expect(toast.success).not.toHaveBeenCalled();
  });
});

describe('SettingsPage unsaved config guards', () => {
  async function renderDirtyConfig(confirmResult: boolean) {
    const fake = fakeFetch({
      'GET /api/config': () =>
        jsonResponse([
          {
            key: 'llm',
            version: 1,
            data: { a: 1 },
            updatedBy: 'admin',
            updatedAt: '2026-12-07T09:00:00Z',
          },
        ]),
      'GET /api/config/llm/history': () => jsonResponse([]),
      'GET /api/config/llm/schema': () => jsonResponse({}),
    });
    const confirm = vi.fn(() => of(confirmResult));
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZDialog, useValue: { confirm } },
      ],
    });
    signIn('ADMIN');
    const fixture = TestBed.createComponent(SettingsPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    ta.value = '{"a": 2}';
    ta.dispatchEvent(new Event('input'));
    for (let i = 0; i < 2; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    return { fixture, el, confirm };
  }

  it('guards tab switching when config is dirty and keeps the tab on cancel', async () => {
    const { fixture, el, confirm } = await renderDirtyConfig(false);
    const tabs = [...el.querySelectorAll('[role="tab"]')];
    tabs
      .find((t) => t.textContent?.includes('Mein Konto'))!
      .dispatchEvent(new MouseEvent('click', { bubbles: true }));
    fixture.detectChanges();
    expect(confirm).toHaveBeenCalled();
    expect(el.querySelector('#cfg-json')).not.toBeNull();
    const activeTab = tabs.find((t) => t.getAttribute('aria-selected') === 'true');
    expect(activeTab?.textContent?.trim()).toBe('Konfiguration');
  });

  it('blocks canLeave and warns beforeunload when dirty, unless sessionExpired', async () => {
    const { fixture, confirm } = await renderDirtyConfig(false);
    const dirtyUnload = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(dirtyUnload);
    expect(dirtyUnload.defaultPrevented).toBe(true);

    let leave: boolean | undefined;
    const result = fixture.componentInstance.canLeave();
    expect(result).not.toBe(true);
    (result as Observable<boolean>).subscribe((v) => (leave = v));
    expect(leave).toBe(false);
    expect(confirm).toHaveBeenCalled();

    TestBed.inject(Session).sessionExpired.set(true);
    expect(fixture.componentInstance.canLeave()).toBe(true);
    const expiredUnload = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(expiredUnload);
    expect(expiredUnload.defaultPrevented).toBe(false);
  });
});

describe('PasswordDialog', () => {
  async function renderDialog(response: Responder) {
    const fake = fakeFetch({ 'POST /api/auth/password': response });
    const ref = { close: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(PasswordDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const type = (id: string, value: string) => {
      const input = el.querySelector(`#${id}`) as HTMLInputElement;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    const save = async () => {
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.includes('Passwort ändern'))!
        .click();
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        await new Promise((r) => setTimeout(r));
        fixture.detectChanges();
      }
    };
    const calls = () => fake.requests.filter((r) => r.url === '/api/auth/password');
    return { el, type, save, ref, calls };
  }

  it('has the three password fields', async () => {
    const { el } = await renderDialog(() => emptyResponse());
    const labels = [...el.querySelectorAll('label')].map((l) => l.textContent?.trim());
    expect(labels).toEqual(
      expect.arrayContaining([
        'Aktuelles Passwort',
        'Neues Passwort',
        'Neues Passwort wiederholen',
      ]),
    );
  });

  it('sends current and new password and closes with true', async () => {
    const { type, save, ref, calls } = await renderDialog(() => emptyResponse());
    type('pw-current', 'altes-passwort-1');
    type('pw-new', 'neues-passwort-12');
    type('pw-repeat', 'neues-passwort-12');
    await save();
    expect(calls().length).toBe(1);
    expect(JSON.parse(String(calls()[0].body))).toEqual({
      currentPassword: 'altes-passwort-1',
      newPassword: 'neues-passwort-12',
    });
    expect(ref.close).toHaveBeenCalledWith(true);
  });

  it('does not send when the repetition differs', async () => {
    const { el, type, save, ref, calls } = await renderDialog(() => emptyResponse());
    type('pw-current', 'altes-passwort-1');
    type('pw-new', 'neues-passwort-12');
    type('pw-repeat', 'neues-passwort-13');
    await save();
    expect(calls()).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();
    expect(el.textContent).toContain('Die Passwörter stimmen nicht überein.');
  });

  it('shows a wrong current password and stays open', async () => {
    const { el, type, save, ref } = await renderDialog(() =>
      jsonResponse(
        {
          error: {
            code: 'invalid_password',
            message: 'Das aktuelle Passwort stimmt nicht.',
            details: [{ path: 'currentPassword', message: 'Das aktuelle Passwort stimmt nicht.' }],
          },
        },
        422,
      ),
    );
    type('pw-current', 'falsches-passwort');
    type('pw-new', 'neues-passwort-12');
    type('pw-repeat', 'neues-passwort-12');
    await save();
    expect(ref.close).not.toHaveBeenCalled();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Das aktuelle Passwort stimmt nicht.',
    );
  });

  it('disables close/cancel and ignores duplicate submits while saving', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'POST /api/auth/password': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(PasswordDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const set = (id: string, value: string) => {
      const input = el.querySelector(`#${id}`) as HTMLInputElement;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    set('pw-current', 'altes-passwort-1');
    set('pw-new', 'neues-passwort-12');
    set('pw-repeat', 'neues-passwort-12');
    fixture.detectChanges();

    const form = el.querySelector('form')!;
    form.dispatchEvent(new Event('submit', { cancelable: true }));
    await vi.waitFor(() => expect(fake.requests.length).toBe(1));
    fixture.detectChanges();
    expect(ref.disableClose).toBe(true);
    const cancel = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Abbrechen',
    )!;
    expect(cancel.disabled).toBe(true);

    form.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(fake.requests.length).toBe(1);

    finish(emptyResponse());
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalledWith(true));
    expect(ref.disableClose).toBe(false);
  });
});
