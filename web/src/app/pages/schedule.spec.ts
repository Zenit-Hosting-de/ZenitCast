import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { ApiError, FETCH } from '../core/api-client';
import { Role, ScheduleListItem, TimeSlot, User } from '../core/models';
import { Session } from '../core/session';
import {
  RecordedRequest,
  Responder,
  emptyResponse,
  fakeFetch,
  jsonResponse,
} from '../core/testing';
import { MoveDialog } from './move-dialog';
import { SCHEDULE_LIMIT, SchedulePage, SlotDialog } from './schedule';

const admin: User = {
  id: 'u1',
  username: 'admin',
  displayName: 'Admin',
  role: 'ADMIN',
  active: true,
  createdAt: '2026-12-07T09:00:00Z',
};

describe('SlotDialog', () => {
  it('shows the weekday it will save', async () => {
    const fake = fakeFetch({ 'POST /api/slots': () => jsonResponse({ id: 's1' }) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { platforms: [{ id: 'x', displayName: 'X' }] } },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(SlotDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;
    const day = el.querySelector('#slot-day') as HTMLSelectElement;
    const shown = day.selectedOptions[0]?.textContent?.trim();

    const save = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Zeitslot anlegen'),
    );
    save!.click();
    await fixture.whenStable();
    const body = JSON.parse(String(fake.requests.find((r) => r.method === 'POST')?.body));
    expect(shown).toBe(day.options[body.weekday].textContent?.trim());
  });
});

describe('SchedulePage', () => {
  it('shows the entries when the platforms fail to load', async () => {
    const fake = fakeFetch({
      'GET /api/schedule': () => jsonResponse([]),
      'GET /api/slots': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(admin);
    const fixture = TestBed.createComponent(SchedulePage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    expect(el.textContent).not.toContain('Termine werden geladen');
  });

  it('names the entry in its row actions', async () => {
    const fake = fakeFetch({
      'GET /api/schedule': () =>
        jsonResponse([
          {
            id: 's1',
            draftId: 'd1',
            plannedAt: '2026-12-08T09:00:00Z',
            status: 'PLANNED',
            draft: { id: 'd1', platform: 'mastodon', text: 'Hallo', status: 'SCHEDULED' },
          },
        ]),
      'GET /api/slots': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(admin);
    const fixture = TestBed.createComponent(SchedulePage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    const cancel = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Absagen'),
    )!;
    expect(cancel.textContent?.replace(/\s+/g, ' ').trim()).toMatch(/^Absagen Termin Mastodon \S/);
  });
});

function scheduled(id: string, status: ScheduleListItem['status']): ScheduleListItem {
  return {
    id,
    draftId: `d-${id}`,
    plannedAt: '2026-12-08T09:00:00Z',
    status,
    draft: { id: `d-${id}`, platform: 'mastodon', text: `Text ${id}`, status: 'SCHEDULED' },
  } as ScheduleListItem;
}

const SLOT: TimeSlot = {
  id: 'slot1',
  platform: 'x',
  weekday: 1,
  localTime: '18:00',
  timezone: 'Europe/Berlin',
  active: true,
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function renderPage(
  role: Role,
  routes: Record<string, Responder> = {},
  dialog: { open?: unknown; confirm?: boolean } = {},
) {
  const fake = fakeFetch({
    'GET /api/schedule': () =>
      jsonResponse([scheduled('p1', 'PLANNED'), scheduled('f1', 'FAILED')]),
    'GET /api/slots': () => jsonResponse([SLOT]),
    'GET /api/platforms': () => jsonResponse([]),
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
  TestBed.inject(Session).user.set({ ...admin, role });
  const fixture = TestBed.createComponent(SchedulePage);
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const buttons = (label: string) =>
    [...el.querySelectorAll('button')].filter((b) => b.textContent?.trim().startsWith(label));
  const click = async (label: string) => {
    buttons(label)[0].click();
    await settle(fixture);
  };
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url.split('?')[0] === url);
  const toggle = () =>
    el.querySelector('input[aria-label="Zeitslot X Montag 18:00 aktiv"]') as HTMLInputElement;
  return { fixture, el, buttons, click, sent, toggle, toast, zDialog };
}

describe('SchedulePage actions', () => {
  it('shows no actions to editors and locks the time slots', async () => {
    const { buttons, toggle } = await renderPage('EDITOR');
    expect(buttons('Verschieben')).toEqual([]);
    expect(buttons('Absagen')).toEqual([]);
    expect(buttons('Erneut versuchen')).toEqual([]);
    expect(buttons('Zeitslot anlegen')).toEqual([]);
    expect(buttons('Löschen')).toEqual([]);
    expect(toggle().disabled).toBe(true);
  });

  it('lets reviewers move, cancel and retry entries, but not edit slots', async () => {
    const { buttons, toggle } = await renderPage('REVIEWER');
    expect(buttons('Verschieben').length).toBe(1);
    expect(buttons('Absagen').length).toBe(1);
    expect(buttons('Erneut versuchen').length).toBe(1);
    expect(buttons('Zeitslot anlegen')).toEqual([]);
    expect(toggle().disabled).toBe(true);
  });

  it('moves an entry in the move dialog with the loaded slots and entries', async () => {
    const plannedAt = '2026-12-10T09:30:00Z';
    const { click, sent, toast, zDialog } = await renderPage(
      'REVIEWER',
      {},
      {
        open: { entry: { id: 'p1', plannedAt } },
      },
    );
    await click('Verschieben');
    expect(zDialog.open).toHaveBeenCalledWith(
      MoveDialog,
      expect.objectContaining({
        data: expect.objectContaining({
          entry: expect.objectContaining({ id: 'p1' }),
          slots: [SLOT],
          entries: expect.arrayContaining([expect.objectContaining({ id: 'f1' })]),
        }),
      }),
    );
    // The dialog sends the move itself.
    expect(sent('PATCH', '/api/schedule/p1')).toEqual([]);
    expect(toast.success).toHaveBeenCalledWith(expect.stringContaining('Verschoben auf'));
    expect(sent('GET', '/api/schedule').length).toBe(2);
  });

  it('does not reload when the move dialog is cancelled', async () => {
    const { click, sent, toast } = await renderPage('REVIEWER', {}, { open: undefined });
    await click('Verschieben');
    expect(sent('GET', '/api/schedule').length).toBe(1);
    expect(toast.success).not.toHaveBeenCalled();
  });

  it('reloads the entries when a move fails because the entry changed', async () => {
    const stale = new ApiError(409, 'invalid_transition', 'Der Termin kann nicht geändert werden.');
    const { click, sent, toast } = await renderPage('REVIEWER', {}, { open: { error: stale } });
    await click('Verschieben');
    expect(toast.error).toHaveBeenCalledWith(
      'Diese Aktion ist im aktuellen Zustand nicht möglich. Die Seite zeigt jetzt den aktuellen Stand.',
    );
    expect(sent('GET', '/api/schedule').length).toBe(2);
  });

  it('keeps the list when a move fails for another reason', async () => {
    const other = new ApiError(500, 'internal', 'Kaputt.');
    const { click, sent, toast } = await renderPage('REVIEWER', {}, { open: { error: other } });
    await click('Verschieben');
    expect(toast.error).toHaveBeenCalledWith('Kaputt.');
    expect(sent('GET', '/api/schedule').length).toBe(1);
  });

  it('reloads the entries when a cancel fails because the entry changed', async () => {
    const { click, sent, toast } = await renderPage('REVIEWER', {
      'DELETE /api/schedule/p1': () =>
        jsonResponse(
          { error: { code: 'invalid_transition', message: 'Schon veröffentlicht.' } },
          409,
        ),
    });
    await click('Absagen');
    expect(toast.error).toHaveBeenCalledWith(
      'Diese Aktion ist im aktuellen Zustand nicht möglich. Die Seite zeigt jetzt den aktuellen Stand.',
    );
    expect(sent('GET', '/api/schedule').length).toBe(2);
  });

  it('cancels an entry only after confirmation', async () => {
    const declined = await renderPage('REVIEWER', {}, { confirm: false });
    await declined.click('Absagen');
    expect(declined.sent('DELETE', '/api/schedule/p1')).toEqual([]);
    TestBed.resetTestingModule();

    const { click, sent, toast } = await renderPage('REVIEWER', {
      'DELETE /api/schedule/p1': () => emptyResponse(),
    });
    await click('Absagen');
    expect(sent('DELETE', '/api/schedule/p1').length).toBe(1);
    expect(toast.success).toHaveBeenCalledWith('Termin abgesagt');
  });

  it('retries a failed entry and reports errors', async () => {
    const { click, sent, toast } = await renderPage('REVIEWER', {
      'POST /api/schedule/f1/retry': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Läuft schon.' } }, 409),
    });
    await click('Erneut versuchen');
    expect(sent('POST', '/api/schedule/f1/retry').length).toBe(1);
    expect(toast.error).toHaveBeenCalledWith('Läuft schon.');
  });

  it('points a failed entry without publication to the draft history', async () => {
    const { el } = await renderPage('REVIEWER');
    const rows = [...el.querySelectorAll('tbody tr')];
    const failed = rows.find((r) => r.textContent?.includes('Text f1'))!;
    expect(failed.textContent).toContain('Nicht an die Plattform gesendet');
    const link = [...failed.querySelectorAll('a')].find((a) =>
      a.textContent?.includes('Verlauf des Entwurfs'),
    )!;
    expect(link.getAttribute('href')).toBe('/review/d-f1');
    const planned = rows.find((r) => r.textContent?.includes('Text p1'))!;
    expect(planned.textContent).not.toContain('Nicht an die Plattform gesendet');
  });

  it('switches a time slot off', async () => {
    const { fixture, toggle, sent } = await renderPage('ADMIN', {
      'PATCH /api/slots/slot1': () => jsonResponse({ ...SLOT, active: false }),
    });
    toggle().click();
    await settle(fixture);
    expect(JSON.parse(String(sent('PATCH', '/api/slots/slot1')[0].body))).toEqual({
      active: false,
    });
  });

  it('switches a rejected slot change back', async () => {
    const { fixture, toggle, toast } = await renderPage('ADMIN', {
      'PATCH /api/slots/slot1': () =>
        jsonResponse({ error: { code: 'internal', message: 'Nicht gespeichert.' } }, 500),
    });
    toggle().click();
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith('Nicht gespeichert.');
    expect(toggle().checked).toBe(true);
  });

  it('deletes a time slot after confirmation', async () => {
    const { buttons, click, sent, zDialog } = await renderPage('ADMIN', {
      'DELETE /api/slots/slot1': () => emptyResponse(),
    });
    expect(buttons('Löschen')[0].textContent?.replace(/\s+/g, ' ').trim()).toBe(
      'Löschen Zeitslot X Montag 18:00',
    );
    await click('Löschen');
    expect(zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({ title: 'Zeitslot löschen?' }),
    );
    expect(sent('DELETE', '/api/slots/slot1').length).toBe(1);
    expect(sent('GET', '/api/slots').length).toBe(2);
  });
});

describe('SlotDialog validation', () => {
  function open(routes: Record<string, Responder>, platforms = [{ id: 'x', displayName: 'X' }]) {
    const fake = fakeFetch(routes);
    const ref = { close: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { platforms } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(SlotDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const type = (id: string, value: string) => {
      const input = el.querySelector(`#${id}`) as HTMLInputElement;
      input.value = value;
      input.dispatchEvent(new Event('input'));
      input.dispatchEvent(new Event('change'));
      fixture.detectChanges();
    };
    const save = async () => {
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim() === 'Zeitslot anlegen')!
        .click();
      await settle(fixture);
    };
    return { el, type, save, ref, requests: fake.requests };
  }

  it('needs a platform, a time, and a non-empty timezone', async () => {
    const noPlatform = open({}, []);
    await noPlatform.save();
    expect(noPlatform.el.textContent).toContain('Wähle Plattform und Uhrzeit.');
    expect(noPlatform.requests).toEqual([]);
    TestBed.resetTestingModule();

    const noTime = open({});
    noTime.type('slot-time', '');
    await noTime.save();
    expect(noTime.el.textContent).toContain('Wähle Plattform und Uhrzeit.');
    expect(noTime.requests).toEqual([]);
    TestBed.resetTestingModule();

    const badHour = open({});
    // Set invalid hour/minute directly to bypass browser time input sanitization.
    const badTimeFixture = TestBed.createComponent(SlotDialog);
    badTimeFixture.detectChanges();
    (badTimeFixture.componentInstance as unknown as { time: { set(v: string): void } }).time.set(
      '24:00',
    );
    await (badTimeFixture.componentInstance as unknown as { save(): Promise<void> }).save();
    badTimeFixture.detectChanges();
    expect(badTimeFixture.nativeElement.textContent).toContain('Wähle Plattform und Uhrzeit.');
    (badTimeFixture.componentInstance as unknown as { time: { set(v: string): void } }).time.set(
      '12:60',
    );
    await (badTimeFixture.componentInstance as unknown as { save(): Promise<void> }).save();
    badTimeFixture.detectChanges();
    expect(badTimeFixture.nativeElement.textContent).toContain('Wähle Plattform und Uhrzeit.');
    expect(badHour.requests).toEqual([]);
    TestBed.resetTestingModule();

    const { el, type, save, requests } = open({});
    type('slot-tz', '   ');
    await save();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Gib eine Zeitzone an.');
    expect(requests).toEqual([]);
  });

  it('creates an active slot with the entered values', async () => {
    const { type, save, ref, requests } = open({
      'POST /api/slots': () => jsonResponse(SLOT, 201),
    });
    type('slot-day', '5');
    type('slot-time', '07:30');
    type('slot-tz', 'Europe/Vienna');
    await save();
    expect(JSON.parse(String(requests[0].body))).toEqual({
      platform: 'x',
      weekday: 5,
      localTime: '07:30',
      timezone: 'Europe/Vienna',
      active: true,
    });
    expect(ref.close).toHaveBeenCalledWith(SLOT);
  });

  it('stays open with the server error', async () => {
    const { el, type, save, ref } = open({
      'POST /api/slots': () =>
        jsonResponse({ error: { code: 'validation', message: 'Unbekannte Zeitzone.' } }, 400),
    });
    type('slot-tz', 'Mars/Olympus');
    await save();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Unbekannte Zeitzone.');
    expect(ref.close).not.toHaveBeenCalled();
  });

  it('disables closing and ignores duplicate submits while saving', async () => {
    let resolveReq!: (res: Response) => void;
    const fake = fakeFetch({
      'POST /api/slots': () => new Promise<Response>((r) => (resolveReq = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { platforms: [{ id: 'x', displayName: 'X' }] } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(SlotDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const form = el.querySelector('form')!;
    form.dispatchEvent(new Event('submit', { cancelable: true }));
    fixture.detectChanges();
    expect(ref.disableClose).toBe(true);
    form.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1);
    resolveReq(jsonResponse(SLOT, 201));
    await settle(fixture);
    expect(ref.disableClose).toBe(false);
    expect(ref.close).toHaveBeenCalledWith(SLOT);
  });
});

describe('SchedulePage validation and retry guard', () => {
  it('shows an error and skips loading when from is after to', async () => {
    const { fixture, el, sent } = await renderPage('REVIEWER');
    const from = el.querySelector('#sched-from') as HTMLInputElement;
    const to = el.querySelector('#sched-to') as HTMLInputElement;
    from.value = '2026-12-20T10:00';
    from.dispatchEvent(new Event('change'));
    to.value = '2026-12-10T10:00';
    to.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(el.textContent).toContain('Ungültiger Zeitraum');
    expect(to.getAttribute('aria-invalid')).toBe('true');
    expect(sent('GET', '/api/schedule').length).toBe(1);
  });

  it('guards retry against duplicate clicks while in flight', async () => {
    let resolveReq!: (res: Response) => void;
    const { fixture, buttons, sent } = await renderPage('REVIEWER', {
      'POST /api/schedule/f1/retry': () => new Promise<Response>((r) => (resolveReq = r)),
    });
    const retryBtn = buttons('Erneut versuchen')[0];
    retryBtn.click();
    fixture.detectChanges();
    expect(retryBtn.disabled).toBe(true);
    retryBtn.click();
    expect(sent('POST', '/api/schedule/f1/retry').length).toBe(1);
    resolveReq(jsonResponse({ id: 'f1' }));
    await settle(fixture);
    await vi.waitFor(() => expect(sent('GET', '/api/schedule').length).toBe(2));
  });
});

describe('SchedulePage limit', () => {
  it('asks for one entry more than it shows and says when the list is cut', async () => {
    const many = Array.from({ length: SCHEDULE_LIMIT + 1 }, (_, i) =>
      scheduled(`e${i}`, 'PLANNED'),
    );
    const { el, sent } = await renderPage('ADMIN', {
      'GET /api/schedule': () => jsonResponse(many),
    });
    const url = new URL(sent('GET', '/api/schedule')[0].url, 'http://x');
    expect(url.searchParams.get('limit')).toBe(String(SCHEDULE_LIMIT + 1));
    expect(el.textContent).toContain('Nicht alle Termine angezeigt');
    expect(el.textContent).toContain(`nur die ersten ${SCHEDULE_LIMIT} Termine`);
    expect(el.querySelectorAll('table[zTable]')[0].querySelectorAll('tbody tr').length).toBe(
      SCHEDULE_LIMIT,
    );
  });

  it('shows no hint when everything fits', async () => {
    const { el } = await renderPage('ADMIN');
    expect(el.textContent).not.toContain('Nicht alle Termine angezeigt');
  });
});

describe('SchedulePage default slots', () => {
  const platformsDoc = {
    key: 'platforms',
    version: 1,
    updatedBy: 'admin',
    updatedAt: '2026-12-07T09:00:00Z',
    data: {
      platforms: {
        x: { defaultSlots: [{ weekday: 2, time: '09:00' }] },
        mastodon: { defaultSlots: [{ weekday: 3, time: '12:30' }] },
      },
    },
  };

  it('shows the default slots read-only to admins and marks which ones apply', async () => {
    const { el } = await renderPage('ADMIN', {
      'GET /api/config/platforms': () => jsonResponse(platformsDoc),
    });
    const text = el.textContent?.replace(/\s+/g, ' ') ?? '';
    expect(text).toContain('Standard-Slots');
    expect(text).toContain('12:30');
    // x has the active slot SLOT, so its default is not used.
    expect(text).toContain('Nein, eigene Zeitslots aktiv');
    expect(text).toContain('Ja');
  });

  it('hides them from reviewers and when the document cannot be read', async () => {
    const reviewer = await renderPage('REVIEWER', {
      'GET /api/config/platforms': () => jsonResponse(platformsDoc),
    });
    expect(reviewer.el.textContent).not.toContain('Standard-Slots');
    expect(reviewer.sent('GET', '/api/config/platforms')).toEqual([]);
    TestBed.resetTestingModule();
    const admin = await renderPage('ADMIN');
    expect(admin.el.textContent).not.toContain('Standard-Slots');
  });
});

describe('SchedulePage publication links and errors', () => {
  it('shows a validated Beitrag öffnen link for published entries and rejects unsafe URLs', async () => {
    const validEntry = {
      ...scheduled('pub1', 'DONE'),
      publication: {
        id: 'p-1',
        scheduleEntryId: 'pub1',
        draftId: 'd-pub1',
        platform: 'discord',
        accountId: 'a1',
        status: 'PUBLISHED' as const,
        attempts: 1,
        externalUrl: 'https://discord.com/channels/1/2/3',
        publishedAt: '2026-12-08T09:05:00Z',
        createdAt: '2026-12-08T09:00:00Z',
      },
    };
    const unsafeEntry = {
      ...scheduled('pub2', 'DONE'),
      publication: {
        id: 'p-2',
        scheduleEntryId: 'pub2',
        draftId: 'd-pub2',
        platform: 'discord',
        accountId: 'a1',
        status: 'PUBLISHED' as const,
        attempts: 1,
        externalUrl: 'javascript:alert(1)',
        createdAt: '2026-12-08T09:00:00Z',
      },
    };
    const { el } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([validEntry, unsafeEntry]),
    });
    const rows = [...el.querySelectorAll('table[zTable]')[0].querySelectorAll('tbody tr')];
    const validRow = rows.find((r) => r.textContent?.includes('Text pub1'))!;
    const openLink = validRow.querySelector('a[href="https://discord.com/channels/1/2/3"]')!;
    expect(openLink).toBeTruthy();
    expect(openLink.textContent).toContain('Beitrag öffnen');
    expect(openLink.getAttribute('target')).toBe('_blank');
    expect(openLink.getAttribute('rel')).toBe('noopener noreferrer');

    const unsafeRow = rows.find((r) => r.textContent?.includes('Text pub2'))!;
    expect(unsafeRow.textContent).not.toContain('Beitrag öffnen');
    expect(unsafeRow.querySelector('a[href^="javascript:"]')).toBeNull();
  });

  it('shows attempts and lastError clearly for failed publications', async () => {
    const failedEntry = {
      ...scheduled('fail1', 'FAILED'),
      publication: {
        id: 'p-f',
        scheduleEntryId: 'fail1',
        draftId: 'd-fail1',
        platform: 'discord',
        accountId: 'a1',
        status: 'FAILED' as const,
        attempts: 3,
        lastError: 'Kanal nicht erreichbar.',
        createdAt: '2026-12-08T09:00:00Z',
      },
    };
    const { el } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([failedEntry]),
    });
    const row = el.querySelector('table[zTable] tbody tr')!;
    expect(row.textContent).toContain('3 Versuche');
    expect(row.querySelector('[role="note"]')?.textContent?.trim()).toBe('Kanal nicht erreichbar.');
  });

  it('explains that DUE entries are being sent', async () => {
    const { el } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([scheduled('due1', 'DUE')]),
    });
    const row = el.querySelector('table[zTable] tbody tr')!;
    expect(row.textContent).toContain('Fällig');
    expect(row.textContent).toContain('Wird gesendet');
  });
});

describe('SchedulePage calendar view and loading/error states', () => {
  it('switches between list and day-grouped calendar views with accessible sections and actions', async () => {
    const first = {
      ...scheduled('cal1', 'PLANNED'),
      plannedAt: '2026-12-08T09:00:00Z',
      recurrenceId: 'rec-1',
    };
    const second = {
      ...scheduled('cal2', 'FAILED'),
      plannedAt: '2026-12-09T14:30:00Z',
      publication: {
        id: 'pub-cal2',
        scheduleEntryId: 'cal2',
        draftId: 'd-cal2',
        platform: 'mastodon',
        accountId: 'a1',
        status: 'FAILED' as const,
        attempts: 2,
        lastError: 'Rate Limit erreicht.',
        createdAt: '2026-12-09T14:30:00Z',
      },
    };
    const { fixture, el, buttons } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([first, second]),
    });

    const terminePanel = el.querySelector('z-panel')!;
    expect(terminePanel.querySelector('table[zTable]')).toBeTruthy();
    expect(el.querySelector('.sched-calendar')).toBeNull();

    buttons('Kalender')[0].click();
    await settle(fixture);

    expect(terminePanel.querySelector('table[zTable]')).toBeNull();
    const calendar = el.querySelector('[role="region"][aria-label="Termine als Kalender"]')!;
    expect(calendar).toBeTruthy();

    const sections = [...calendar.querySelectorAll('section.sched-day')];
    expect(sections.length).toBe(2);
    for (const section of sections) {
      const labelledBy = section.getAttribute('aria-labelledby');
      expect(labelledBy).toBeTruthy();
      expect(section.querySelector(`#${labelledBy}`)?.tagName).toBe('H3');
    }

    const text = calendar.textContent?.replace(/\s+/g, ' ') ?? '';
    expect(text).toContain('wiederholt');
    expect(text).toContain('Geplant');
    expect(text).toContain('Fehlgeschlagen');
    expect(text).toContain('Rate Limit erreicht.');
    expect(text).toContain('Verschieben');
    expect(text).toContain('Absagen');
    expect(text).toContain('Erneut versuchen');

    buttons('Liste')[0].click();
    await settle(fixture);
    expect(terminePanel.querySelector('table[zTable]')).toBeTruthy();
  });

  it('shows accessible loading states for entries and slots without flashing empty state', async () => {
    let resolveSchedule!: (r: Response) => void;
    let resolveSlots!: (r: Response) => void;
    const fake = fakeFetch({
      'GET /api/schedule': () => new Promise<Response>((r) => (resolveSchedule = r)),
      'GET /api/slots': () => new Promise<Response>((r) => (resolveSlots = r)),
      'GET /api/platforms': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(admin);
    const fixture = TestBed.createComponent(SchedulePage);
    fixture.detectChanges();
    await Promise.resolve();
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    const statuses = [...el.querySelectorAll('[role="status"]')].map((n) => n.textContent?.trim());
    expect(statuses).toContain('Termine werden geladen');
    expect(statuses).toContain('Zeitslots werden geladen');
    expect(el.textContent).not.toContain('Keine Zeitslots');

    resolveSchedule(jsonResponse([]));
    resolveSlots(jsonResponse([]));
    await settle(fixture);
    expect(el.textContent).toContain('Keine Termine im Zeitraum');
    expect(el.textContent).toContain('Keine Zeitslots');
  });

  it('shows a retryable error state when entries fail to load', async () => {
    let failedOnce = true;
    const { fixture, el, sent } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => {
        if (failedOnce) {
          failedOnce = false;
          return jsonResponse({ error: { code: 'internal', message: 'Datenbank offline.' } }, 500);
        }
        return jsonResponse([scheduled('ok1', 'PLANNED')]);
      },
    });

    const alert = el.querySelector('[role="alert"]');
    expect(alert?.textContent).toContain('Datenbank offline.');
    const retryBtn = [...alert!.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Erneut versuchen'),
    )!;
    retryBtn.click();
    await settle(fixture);

    expect(sent('GET', '/api/schedule').length).toBe(2);
    expect(el.querySelector('[role="alert"]')).toBeNull();
    expect(el.textContent).toContain('Text ok1');
  });
});

describe('SchedulePage timeframe quick-filter and failed badge', () => {
  function entryAt(
    id: string,
    status: ScheduleListItem['status'],
    plannedAt: string,
  ): ScheduleListItem {
    return {
      ...scheduled(id, status),
      plannedAt,
    };
  }

  function localDayIso(dayOffset: number, hour: number): string {
    const d = new Date();
    d.setHours(hour, 0, 0, 0);
    d.setDate(d.getDate() + dayOffset);
    return d.toISOString();
  }

  it('filters list and calendar views by Alle, Heute, and Nächste 7 Tage with live-region count', async () => {
    const todayEntry = entryAt('today1', 'PLANNED', localDayIso(0, 12));
    const weekEntry = entryAt('week1', 'FAILED', localDayIso(3, 15));
    const laterEntry = entryAt('later1', 'FAILED', localDayIso(12, 10));

    const { fixture, el, buttons } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([todayEntry, weekEntry, laterEntry]),
    });

    const timeframeGroup = el.querySelector('z-segment[aria-label="Zeitraum"], [aria-label="Zeitraum"]');
    expect(timeframeGroup).toBeTruthy();

    const count = () => el.querySelector('[data-testid="sched-count"]')!;
    expect(count().getAttribute('role')).toBe('status');
    expect(count().getAttribute('aria-live')).toBe('polite');
    expect(count().textContent?.replace(/\s+/g, ' ').trim()).toBe('3 Termine');
    expect(el.querySelector('[data-testid="sched-failed-badge"]')?.textContent?.trim()).toBe(
      '2 fehlgeschlagen',
    );
    expect(el.querySelectorAll('table[zTable]')[0].querySelectorAll('tbody tr').length).toBe(3);

    // Filter to Nächste 7 Tage: keeps today + day 3, hides day 12.
    buttons('Nächste 7 Tage')[0].click();
    await settle(fixture);
    expect(count().textContent?.replace(/\s+/g, ' ').trim()).toBe(
      '2 von 3 Terminen (Nächste 7 Tage)',
    );
    expect(el.querySelector('[data-testid="sched-failed-badge"]')?.textContent?.trim()).toBe(
      '1 fehlgeschlagen',
    );
    const weekText = el.querySelectorAll('table[zTable]')[0].textContent ?? '';
    expect(weekText).toContain('Text today1');
    expect(weekText).toContain('Text week1');
    expect(weekText).not.toContain('Text later1');
    expect(el.querySelectorAll('tr.sched-row--failed').length).toBe(1);

    // Switching to calendar preserves the timeframe filter.
    buttons('Kalender')[0].click();
    await settle(fixture);
    const calendar = el.querySelector('[role="region"][aria-label="Termine als Kalender"]')!;
    expect(calendar.querySelectorAll('section.sched-day').length).toBe(2);
    expect(calendar.querySelectorAll('li.sched-entry--failed').length).toBe(1);
    expect(calendar.textContent).not.toContain('Text later1');

    // Filter to Heute: keeps only today, badge disappears because today is PLANNED.
    buttons('Heute')[0].click();
    await settle(fixture);
    expect(count().textContent?.replace(/\s+/g, ' ').trim()).toBe('1 von 3 Terminen (Heute)');
    expect(el.querySelector('[data-testid="sched-failed-badge"]')).toBeNull();
    expect(calendar.querySelectorAll('section.sched-day').length).toBe(1);
    expect(calendar.textContent).toContain('Text today1');
    expect(calendar.textContent).not.toContain('Text week1');

    // Back to Alle restores all entries in calendar view.
    buttons('Alle')[0].click();
    await settle(fixture);
    expect(count().textContent?.replace(/\s+/g, ' ').trim()).toBe('3 Termine');
    expect(calendar.querySelectorAll('section.sched-day').length).toBe(3);
  });

  it('shows an empty state with a reset button when no entries match the timeframe filter', async () => {
    const laterEntry = entryAt('later1', 'PLANNED', localDayIso(14, 10));
    const { fixture, el, buttons } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([laterEntry]),
    });

    buttons('Heute')[0].click();
    await settle(fixture);
    expect(el.textContent).toContain('Keine Termine im gewählten Zeitraum');
    expect(el.querySelector('[data-testid="sched-count"]')?.textContent?.replace(/\s+/g, ' ').trim()).toBe(
      '0 von 1 Termin (Heute)',
    );

    const resetBtn = buttons('Alle Termine anzeigen')[0];
    expect(resetBtn).toBeTruthy();
    resetBtn.click();
    await settle(fixture);
    expect(el.textContent).not.toContain('Keine Termine im gewählten Zeitraum');
    expect(el.textContent).toContain('Text later1');
  });

  it('marks the retry button aria-busy while retrying a failed entry', async () => {
    let resolveReq!: (res: Response) => void;
    const { fixture, buttons, sent } = await renderPage('REVIEWER', {
      'POST /api/schedule/f1/retry': () => new Promise<Response>((r) => (resolveReq = r)),
    });

    const retryBtn = buttons('Erneut versuchen')[0];
    expect(retryBtn.getAttribute('aria-busy')).toBeNull();
    retryBtn.click();
    fixture.detectChanges();
    expect(retryBtn.getAttribute('aria-busy')).toBe('true');

    resolveReq(jsonResponse({ id: 'f1' }));
    await settle(fixture);
    await vi.waitFor(() => expect(sent('GET', '/api/schedule').length).toBe(2));
  });

  it('sorts entries chronologically across timezones with invalid timestamps last', async () => {
    const tzLater = { ...scheduled('later-utc', 'PLANNED'), plannedAt: '2026-12-08T10:00:00Z' };
    const tzEarlier = {
      ...scheduled('earlier-utc', 'PLANNED'),
      plannedAt: '2026-12-08T11:30:00+02:00',
    }; // 09:30Z
    const invalidDate = { ...scheduled('bad-date', 'PLANNED'), plannedAt: 'invalid-date' };
    const { el } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([invalidDate, tzLater, tzEarlier]),
    });
    const texts = [...el.querySelectorAll('table[zTable] tbody tr')].map((r) => r.textContent ?? '');
    expect(texts[0]).toContain('Text earlier-utc');
    expect(texts[1]).toContain('Text later-utc');
    expect(texts[2]).toContain('Text bad-date');
  });

  it('sanitizes publication lastError in both list and calendar views', async () => {
    const rawSecret = 'https://discord.com/api/webhooks/123456789/super-secret-token-value';
    const entry = {
      ...scheduled('sec1', 'FAILED'),
      publication: {
        id: 'p-sec',
        scheduleEntryId: 'sec1',
        draftId: 'd-sec1',
        platform: 'discord',
        accountId: 'a1',
        status: 'FAILED' as const,
        attempts: 1,
        lastError: `Fehler bei ${rawSecret}`,
        createdAt: '2026-12-08T09:00:00Z',
      },
    };
    const { fixture, el, buttons } = await renderPage('REVIEWER', {
      'GET /api/schedule': () => jsonResponse([entry]),
    });
    const listError = el.querySelector('.sched-pub__error')?.textContent ?? '';
    expect(listError).not.toContain('super-secret-token-value');

    buttons('Kalender')[0].click();
    await settle(fixture);
    const calError = el.querySelector('.sched-pub__error')?.textContent ?? '';
    expect(calError).not.toContain('super-secret-token-value');
  });
});
