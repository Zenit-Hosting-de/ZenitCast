import { DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import {
  RecordedRequest,
  Responder,
  emptyResponse,
  fakeFetch,
  jsonResponse,
} from '../core/testing';
import { SettingsUsers, UserDialog } from './settings-users';

const NOW = '2026-12-07T09:00:00Z';

function user(id: string, role: User['role'], active = true): User {
  return { id, username: id, displayName: id, role, active, createdAt: NOW };
}

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

const me = user('admin', 'ADMIN');

async function render(
  routes: Record<string, Responder> = {},
  dialog: { open?: unknown; confirm?: boolean } = {},
) {
  const fake = fakeFetch({
    'GET /api/users': () => jsonResponse([me, user('eva', 'EDITOR'), user('rolf', 'REVIEWER')]),
    ...routes,
  });
  const toast = { success: vi.fn(), error: vi.fn() };
  const zDialog = {
    open: vi.fn(() => ({ closed: of(dialog.open) })),
    confirm: vi.fn(() => of(dialog.confirm ?? true)),
  };
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
      { provide: ZDialog, useValue: zDialog },
    ],
  });
  TestBed.inject(Session).user.set(me);
  const fixture = TestBed.createComponent(SettingsUsers);
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const row = (name: string) =>
    [...el.querySelectorAll('tbody tr')].find((r) =>
      r.querySelector('td')?.textContent?.includes(name),
    )!;
  const button = (name: string, label: string) =>
    [...row(name).querySelectorAll('button')].find((b) => b.textContent?.includes(label));
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url === url);
  return { fixture, el, row, button, sent, toast, zDialog };
}

describe('SettingsUsers', () => {
  it('shows the stored role of every user', async () => {
    const { el } = await render();
    const roles = [...el.querySelectorAll('tbody select')].map(
      (s) => (s as HTMLSelectElement).value,
    );
    expect(roles).toEqual(['ADMIN', 'EDITOR', 'REVIEWER']);
  });

  it('does not let admins lock, demote or delete themselves', async () => {
    const { row, button } = await render();
    expect((row('admin').querySelector('select') as HTMLSelectElement).disabled).toBe(true);
    expect((row('admin').querySelector('input') as HTMLInputElement).disabled).toBe(true);
    expect(button('admin', 'Löschen')).toBeUndefined();
    expect(button('admin', 'Passwort setzen')).toBeDefined();
    expect((row('eva').querySelector('select') as HTMLSelectElement).disabled).toBe(false);
    expect(button('eva', 'Löschen')).toBeDefined();
  });

  it('changes the role of a user', async () => {
    const { fixture, row, sent, toast } = await render({
      'PATCH /api/users/eva': () => jsonResponse(user('eva', 'REVIEWER')),
    });
    const select = row('eva').querySelector('select') as HTMLSelectElement;
    select.value = 'REVIEWER';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(JSON.parse(String(sent('PATCH', '/api/users/eva')[0].body))).toEqual({
      role: 'REVIEWER',
    });
    expect(toast.success).toHaveBeenCalledWith('Rolle von eva geändert');
    expect(sent('GET', '/api/users').length).toBe(2);
  });

  it('locks a user with the toggle', async () => {
    const { fixture, row, sent, toast } = await render({
      'PATCH /api/users/rolf': () => jsonResponse(user('rolf', 'REVIEWER', false)),
    });
    (row('rolf').querySelector('input') as HTMLInputElement).click();
    await settle(fixture);
    expect(JSON.parse(String(sent('PATCH', '/api/users/rolf')[0].body))).toEqual({
      active: false,
    });
    expect(toast.success).toHaveBeenCalledWith('rolf gesperrt');
  });

  it('switches a rejected lock back on', async () => {
    const { fixture, row, toast } = await render({
      'PATCH /api/users/rolf': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Nicht erlaubt.' } }, 409),
    });
    const toggle = () => row('rolf').querySelector('input') as HTMLInputElement;
    toggle().click();
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith('Nicht erlaubt.');
    expect(toggle().checked).toBe(true);
  });

  it('reports a rejected change', async () => {
    const { fixture, row, toast } = await render({
      'PATCH /api/users/eva': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Letzter Admin.' } }, 409),
    });
    const select = row('eva').querySelector('select') as HTMLSelectElement;
    select.value = 'REVIEWER';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith('Letzter Admin.');
    expect(toast.success).not.toHaveBeenCalled();
    expect((row('eva').querySelector('select') as HTMLSelectElement).value).toBe('EDITOR');
  });

  it('sets the password entered in the dialog', async () => {
    const { fixture, button, sent, toast, zDialog } = await render(
      { 'PATCH /api/users/eva': () => jsonResponse(user('eva', 'EDITOR')) },
      { open: ' neues-passwort ' },
    );
    button('eva', 'Passwort setzen')!.click();
    await settle(fixture);
    expect(zDialog.open).toHaveBeenCalled();
    expect(JSON.parse(String(sent('PATCH', '/api/users/eva')[0].body))).toEqual({
      password: ' neues-passwort ',
    });
    expect(toast.success).toHaveBeenCalledWith('Passwort gesetzt');
  });

  it('changes nothing when the password dialog is cancelled', async () => {
    const { fixture, button, sent } = await render({}, { open: undefined });
    button('eva', 'Passwort setzen')!.click();
    await settle(fixture);
    expect(sent('PATCH', '/api/users/eva')).toEqual([]);
  });

  it('deletes a user after typing the user name', async () => {
    const { fixture, button, sent, toast, zDialog } = await render({
      'DELETE /api/users/rolf': () => emptyResponse(),
    });
    button('rolf', 'Löschen')!.click();
    await settle(fixture);
    expect(zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({ requireText: 'rolf', danger: true }),
    );
    expect(sent('DELETE', '/api/users/rolf').length).toBe(1);
    expect(toast.success).toHaveBeenCalledWith('Benutzer rolf gelöscht');
  });

  it('keeps the user when deleting is cancelled', async () => {
    const { fixture, button, sent } = await render({}, { confirm: false });
    button('rolf', 'Löschen')!.click();
    await settle(fixture);
    expect(sent('DELETE', '/api/users/rolf')).toEqual([]);
  });

  it('reloads the list after a user was created', async () => {
    const { fixture, el, sent, toast } = await render({}, { open: user('neu', 'EDITOR') });
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Benutzer anlegen')!
      .click();
    await settle(fixture);
    expect(toast.success).toHaveBeenCalledWith('Benutzer neu angelegt');
    expect(sent('GET', '/api/users').length).toBe(2);
  });

  it('labels each active toggle via aria-labelledby and filters users cleanly', async () => {
    const { fixture, el } = await render();
    const evaToggle = el.querySelector('tbody tr:nth-child(2) input[type="checkbox"]') as HTMLInputElement;
    const labelledBy = evaToggle.getAttribute('aria-labelledby');
    expect(labelledBy).toBeTruthy();
    const labelEl = el.querySelector(`#${labelledBy}`);
    expect(labelEl?.textContent?.trim()).toBe('eva aktiv');

    const filter = el.querySelector('#users-filter') as HTMLInputElement;
    filter.value = 'freigabe';
    filter.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.querySelectorAll('tbody tr').length).toBe(1);
    expect(el.textContent).toContain('1 von 3 Benutzern');
    expect(el.textContent).toContain('rolf');

    filter.value = 'unbekannt';
    filter.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.querySelectorAll('tbody tr').length).toBe(0);
    expect(el.textContent).toContain('Keine Benutzer für');

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Filter zurücksetzen')!
      .click();
    await settle(fixture);
    expect(el.querySelectorAll('tbody tr').length).toBe(3);
  });

  it('shows a clean empty state when the server returns no users', async () => {
    const { el } = await render({
      'GET /api/users': () => jsonResponse([]),
    });
    expect(el.textContent).toContain('Keine Benutzer');
    expect(el.textContent).not.toContain('Keine Benutzer für');
    expect(el.querySelector('#users-filter')).toBeNull();
  });

  it('disables row controls while updating a user', async () => {
    let finish!: (res: Response) => void;
    const { fixture, row, sent } = await render({
      'PATCH /api/users/eva': () => new Promise<Response>((r) => (finish = r)),
    });
    const select = row('eva').querySelector('select') as HTMLSelectElement;
    select.value = 'REVIEWER';
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();

    expect(select.disabled).toBe(true);
    expect((row('eva').querySelector('input') as HTMLInputElement).disabled).toBe(true);

    // Duplicate change ignored while busy.
    select.value = 'ADMIN';
    select.dispatchEvent(new Event('change'));
    expect(sent('PATCH', '/api/users/eva').length).toBe(1);

    finish(jsonResponse(user('eva', 'REVIEWER')));
    await settle(fixture);
    expect(select.disabled).toBe(false);
  });

  it('reverts the optimistic row change on failure before clearing busy', async () => {
    let rejectPatch!: (res: Response) => void;
    let resolveReload!: (res: Response) => void;
    let usersGetCount = 0;
    const { fixture, row, toast } = await render({
      'GET /api/users': () => {
        usersGetCount += 1;
        if (usersGetCount === 1) {
          return jsonResponse([me, user('eva', 'EDITOR'), user('rolf', 'REVIEWER')]);
        }
        return new Promise<Response>((r) => (resolveReload = r));
      },
      'PATCH /api/users/eva': () => new Promise<Response>((r) => (rejectPatch = r)),
    });
    const select = row('eva').querySelector('select') as HTMLSelectElement;
    select.value = 'REVIEWER';
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    expect(select.disabled).toBe(true);

    rejectPatch(jsonResponse({ error: { code: 'conflict', message: 'Abgelehnt.' } }, 409));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(select.disabled).toBe(false);
    });
    // Even while the reload GET is still pending, the row is already reverted.
    expect(select.value).toBe('EDITOR');
    expect(toast.error).toHaveBeenCalledWith('Abgelehnt.');

    resolveReload(jsonResponse([me, user('eva', 'EDITOR'), user('rolf', 'REVIEWER')]));
    await settle(fixture);
  });
});

describe('UserDialog', () => {
  async function open(routes: Record<string, Responder>) {
    const fake = fakeFetch(routes);
    const ref = { close: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(UserDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const type = (id: string, value: string) => {
      const input = el.querySelector(`#${id}`) as HTMLInputElement;
      input.value = value;
      // Browsers fire both events when a select changes.
      input.dispatchEvent(new Event('input'));
      input.dispatchEvent(new Event('change'));
      fixture.detectChanges();
    };
    const save = async () => {
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim() === 'Benutzer anlegen')!
        .click();
      await settle(fixture);
    };
    return { el, type, save, ref, requests: fake.requests };
  }

  it('validates the fields before creating', async () => {
    const { el, type, save, requests, ref } = await open({});
    await save();
    expect(el.textContent).toContain('Gib einen Benutzernamen ein.');
    expect(el.textContent).toContain('Gib einen Anzeigenamen ein.');
    expect(el.textContent).toContain('Gib ein Passwort ein.');
    type('user-pass', 'zu-kurz');
    await save();
    expect(el.textContent).toContain('Das Passwort braucht mindestens 12 Zeichen.');
    type('user-name', '   ');
    type('user-display', '   ');
    await save();
    expect(el.textContent).toContain('Gib einen Benutzernamen ein.');
    expect(el.textContent).toContain('Gib einen Anzeigenamen ein.');
    expect(requests).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();
  });

  it('creates the user with the chosen role and closes with it', async () => {
    const created = user('neu', 'REVIEWER');
    const { type, save, requests, ref } = await open({
      'POST /api/users': () => jsonResponse(created, 201),
    });
    type('user-name', 'neu');
    type('user-display', 'Neu');
    type('user-role', 'REVIEWER');
    type('user-pass', 'lang-genug-123');
    await save();
    expect(JSON.parse(String(requests[0].body))).toEqual({
      username: 'neu',
      displayName: 'Neu',
      role: 'REVIEWER',
      password: 'lang-genug-123',
    });
    expect(ref.close).toHaveBeenCalledWith(created);
  });

  it('stays open and shows the server error', async () => {
    const { el, type, save, ref } = await open({
      'POST /api/users': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Benutzername ist vergeben.' } }, 409),
    });
    type('user-name', 'eva');
    type('user-display', 'Eva');
    type('user-pass', 'lang-genug-123');
    await save();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Benutzername ist vergeben.');
    expect(ref.close).not.toHaveBeenCalled();
  });

  it('disables close and ignores duplicate submits while creating', async () => {
    let finish: (r: Response) => void = () => undefined;
    const created = user('neu', 'EDITOR');
    const fake = fakeFetch({
      'POST /api/users': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(UserDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const set = (id: string, value: string) => {
      const input = el.querySelector(`#${id}`) as HTMLInputElement;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    set('user-name', 'neu');
    set('user-display', 'Neu');
    set('user-pass', 'lang-genug-123');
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

    finish(jsonResponse(created, 201));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalledWith(created));
    expect(ref.disableClose).toBe(false);
  });
});
