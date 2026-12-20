import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { ScheduleListItem, TimeSlot } from '../core/models';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { MoveDialog, MoveDialogData, nextFreeSlot, validateFuture } from './move-dialog';

function entry(over: Partial<ScheduleListItem> = {}): ScheduleListItem {
  return {
    id: 'e1',
    draftId: 'd1',
    plannedAt: '2026-12-08T09:00:00Z',
    status: 'PLANNED',
    createdAt: '2026-12-01T09:00:00Z',
    draft: { id: 'd1', platform: 'x', text: 'Hallo', status: 'SCHEDULED' },
    ...over,
  } as ScheduleListItem;
}

function slot(over: Partial<TimeSlot> = {}): TimeSlot {
  return {
    id: 's1',
    platform: 'x',
    weekday: 1,
    localTime: '18:00',
    timezone: 'Europe/Berlin',
    active: true,
    ...over,
  };
}

// Monday, 7 December 2026, 10:00 in Berlin.
const MONDAY = new Date('2026-12-07T09:00:00Z');

describe('nextFreeSlot', () => {
  it('finds the next occurrence of a slot in its time zone', () => {
    expect(nextFreeSlot([slot()], [], entry(), MONDAY)).toBe('2026-12-07T17:00:00.000Z');
  });

  it('respects summer time', () => {
    const july = new Date('2027-07-05T09:00:00Z'); // a Monday
    expect(nextFreeSlot([slot()], [], entry(), july)).toBe('2027-07-05T16:00:00.000Z');
  });

  it('skips a slot that another planned entry of the platform takes', () => {
    const other = entry({ id: 'e2', plannedAt: '2026-12-07T17:00:00Z' });
    expect(nextFreeSlot([slot()], [other], entry(), MONDAY)).toBe('2026-12-14T17:00:00.000Z');
    // A cancelled entry or one of another platform does not block it.
    const cancelled = { ...other, status: 'CANCELLED' } as ScheduleListItem;
    const elsewhere = entry({
      id: 'e3',
      plannedAt: '2026-12-07T17:00:00Z',
      draft: { ...other.draft, platform: 'mastodon' },
    });
    expect(nextFreeSlot([slot()], [cancelled, elsewhere], entry(), MONDAY)).toBe(
      '2026-12-07T17:00:00.000Z',
    );
  });

  it('does not count the entry being moved as taken', () => {
    const self = entry({ plannedAt: '2026-12-07T17:00:00Z' });
    expect(nextFreeSlot([slot()], [self], self, MONDAY)).toBe('2026-12-07T17:00:00.000Z');
  });

  it('picks the earliest of several slots and ignores past times today', () => {
    const slots = [
      slot({ id: 'a', weekday: 1, localTime: '08:00' }), // already past today
      slot({ id: 'b', weekday: 3, localTime: '09:00' }),
    ];
    expect(nextFreeSlot(slots, [], entry(), MONDAY)).toBe('2026-12-09T08:00:00.000Z');
  });

  it('finds nothing without an active slot of the platform', () => {
    const slots = [
      slot({ active: false }),
      slot({ platform: 'mastodon' }),
      slot({ timezone: 'Nowhere/Invalid' }),
    ];
    expect(nextFreeSlot(slots, [], entry(), MONDAY)).toBe('');
  });

  it('ignores slots of another account', () => {
    const own = entry({ draft: { ...entry().draft, accountId: 'acc1' } });
    expect(nextFreeSlot([slot({ accountId: 'acc2' })], [], own, MONDAY)).toBe('');
    expect(nextFreeSlot([slot({ accountId: 'acc1' })], [], own, MONDAY)).toBe(
      '2026-12-07T17:00:00.000Z',
    );
  });

  it('does not block a slot with a planned entry from a different account', () => {
    const own = entry({ draft: { ...entry().draft, accountId: 'acc1' } });
    const otherAccount = entry({
      id: 'e-other-acc',
      plannedAt: '2026-12-07T17:00:00Z',
      draft: { ...entry().draft, accountId: 'acc2' },
    });
    expect(nextFreeSlot([slot()], [otherAccount], own, MONDAY)).toBe('2026-12-07T17:00:00.000Z');
  });

  it('steps across DST spring-forward transitions without skipping a calendar day', () => {
    // Europe/Berlin springs forward on Sunday 2026-03-29 (02:00 -> 03:00).
    const beforeDst = new Date('2026-03-28T12:00:00Z');
    const sundaySlot = slot({
      weekday: 0,
      localTime: '18:00',
      timezone: 'Europe/Berlin',
    });
    expect(nextFreeSlot([sundaySlot], [], entry(), beforeDst)).toBe('2026-03-29T16:00:00.000Z');
  });
  it('ignores slots with invalid hours or minutes', () => {
    const slots = [
      slot({ id: 'h24', localTime: '24:00' }),
      slot({ id: 'h99', localTime: '99:15' }),
      slot({ id: 'm60', localTime: '12:60' }),
    ];
    expect(nextFreeSlot(slots, [], entry(), MONDAY)).toBe('');
  });
});

describe('validateFuture', () => {
  const now = new Date('2026-12-07T10:00').getTime();
  it('needs a time in the future', () => {
    expect(validateFuture('', now)).toBe('Wähle Datum und Uhrzeit.');
    expect(validateFuture('2026-12-07T09:59', now)).toBe('Wähle einen Zeitpunkt in der Zukunft.');
    expect(validateFuture('2026-12-07T10:01', now)).toBe('');
  });
});

describe('MoveDialog', () => {
  /** A slot tomorrow at 12:00 UTC, whatever day the test runs. */
  function tomorrowSlot(): { slot: TimeSlot; at: string } {
    const t = new Date(Date.now() + 24 * 60 * 60 * 1000);
    t.setUTCHours(12, 0, 0, 0);
    return {
      slot: slot({ weekday: t.getUTCDay(), localTime: '12:00', timezone: 'UTC' }),
      at: t.toISOString(),
    };
  }

  async function open(data: Partial<MoveDialogData> = {}, routes: Record<string, Responder> = {}) {
    const fake = fakeFetch(routes);
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: { entry: entry(), slots: [], entries: [], ...data },
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(MoveDialog);
    const settle = async () => {
      for (let i = 0; i < 3; i++) {
        fixture.detectChanges();
        await fixture.whenStable();
        // The fake fetch answers in later tasks.
        await new Promise((resolve) => setTimeout(resolve));
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const input = () => el.querySelector('#move-at') as HTMLInputElement | null;
    const setAt = async (value: string) => {
      input()!.value = value;
      input()!.dispatchEvent(new Event('input'));
      await settle();
    };
    const button = (label: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;
    const submit = async () => {
      button('Verschieben').click();
      await settle();
    };
    return { el, ref, fake, input, setAt, button, submit, settle };
  }

  function localInput(d: Date): string {
    const pad = (n: number) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
  }

  it('refuses a time in the past inline and sends nothing', async () => {
    const { el, ref, fake, setAt, submit } = await open();
    await setAt(localInput(new Date(Date.now() - 60 * 60 * 1000)));
    await submit();
    expect(el.textContent).toContain('Wähle einen Zeitpunkt in der Zukunft.');
    expect(fake.requests.filter((r) => r.method === 'PATCH')).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();
  });

  it('moves to the chosen time and closes with the entry', async () => {
    const moved = { id: 'e1', plannedAt: '2030-01-02T10:00:00Z' };
    const { ref, fake, setAt, submit } = await open(
      {},
      { 'PATCH /api/schedule/e1': () => jsonResponse(moved) },
    );
    const at = new Date(Date.now() + 2 * 24 * 60 * 60 * 1000);
    at.setSeconds(0, 0);
    await setAt(localInput(at));
    await submit();
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(JSON.parse(String(patch?.body))).toEqual({ plannedAt: at.toISOString() });
    expect(ref.close).toHaveBeenCalledWith({ entry: moved });
  });

  it('stays open with the server message on 422', async () => {
    const { el, ref, setAt, submit } = await open(
      {},
      {
        'PATCH /api/schedule/e1': () =>
          jsonResponse(
            { error: { code: 'invalid', message: 'Der Zeitpunkt liegt in der Vergangenheit.' } },
            422,
          ),
      },
    );
    await setAt(localInput(new Date(Date.now() + 60 * 60 * 1000)));
    await submit();
    expect(ref.close).not.toHaveBeenCalled();
    expect(el.querySelector('z-alert')?.textContent).toContain(
      'Der Zeitpunkt liegt in der Vergangenheit.',
    );
  });

  it('closes with other errors so the page can reload', async () => {
    const { ref, setAt, submit } = await open(
      {},
      {
        'PATCH /api/schedule/e1': () =>
          jsonResponse({ error: { code: 'invalid_transition', message: 'Geändert.' } }, 409),
      },
    );
    await setAt(localInput(new Date(Date.now() + 60 * 60 * 1000)));
    await submit();
    expect(ref.close).toHaveBeenCalledWith({ error: expect.objectContaining({ status: 409 }) });
  });

  it('offers the next free slot of the platform and moves there', async () => {
    const { slot: free, at } = tomorrowSlot();
    const { el, fake, button, submit, settle } = await open(
      { slots: [free] },
      { 'PATCH /api/schedule/e1': () => jsonResponse({ id: 'e1', plannedAt: at }) },
    );
    button('Nächster freier Zeitslot').click();
    await settle();
    expect(el.querySelector('[data-testid="move-next-slot"]')).not.toBeNull();
    await submit();
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(JSON.parse(String(patch?.body))).toEqual({ plannedAt: at });
  });

  it('offers no slot choice when the platform has no free slot', async () => {
    const { el, input } = await open({ slots: [slot({ platform: 'mastodon' })] });
    expect(el.querySelector('z-segment')).toBeNull();
    expect(input()).not.toBeNull();
    expect(el.textContent).toContain('kein freier Zeitslot');
  });

  it('disables close and ignores duplicate submits while saving', async () => {
    let finish: (r: Response) => void = () => undefined;
    const moved = { id: 'e1', plannedAt: '2030-01-02T10:00:00Z' };
    const { el, ref, fake, setAt, button, settle } = await open(
      {},
      { 'PATCH /api/schedule/e1': () => new Promise<Response>((r) => (finish = r)) },
    );
    await setAt(localInput(new Date(Date.now() + 2 * 24 * 60 * 60 * 1000)));
    const form = el.querySelector('form')!;
    form.dispatchEvent(new Event('submit', { cancelable: true }));
    await vi.waitFor(() =>
      expect(fake.requests.filter((r) => r.method === 'PATCH').length).toBe(1),
    );
    await settle();
    expect(ref.disableClose).toBe(true);
    expect(button('Abbrechen').disabled).toBe(true);

    form.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(fake.requests.filter((r) => r.method === 'PATCH').length).toBe(1);

    finish(jsonResponse(moved));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalledWith({ entry: moved }));
    expect(ref.disableClose).toBe(false);
  });

  it('populates +2 Stunden and +1 Tag presets in fixed mode without auto-submitting', async () => {
    const { el, ref, fake, input, button, settle } = await open();
    const presets = el.querySelector('[role="group"][aria-label="Schnellwahl"]')!;
    expect(presets).toBeTruthy();

    const plus2h = button('+2 Stunden');
    const plus1d = button('+1 Tag');
    expect(plus2h.getAttribute('type')).toBe('button');
    expect(plus1d.getAttribute('type')).toBe('button');

    const before2h = Date.now();
    plus2h.click();
    await settle();
    const val2h = new Date(input()!.value).getTime();
    const diff2h = val2h - before2h;
    expect(diff2h).toBeGreaterThan(110 * 60 * 1000);
    expect(diff2h).toBeLessThan(130 * 60 * 1000);
    expect(fake.requests.filter((r) => r.method === 'PATCH')).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();

    const before1d = Date.now();
    plus1d.click();
    await settle();
    const val1d = new Date(input()!.value).getTime();
    const diff1d = val1d - before1d;
    expect(diff1d).toBeGreaterThan(23 * 60 * 60 * 1000);
    expect(diff1d).toBeLessThan(25 * 60 * 60 * 1000);
    expect(fake.requests.filter((r) => r.method === 'PATCH')).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();
  });

  it('selects the next free slot via quick preset without auto-submitting and switches back on +1 Tag', async () => {
    const { slot: free, at } = tomorrowSlot();
    const { el, ref, fake, input, button, submit, settle } = await open(
      { slots: [free] },
      { 'PATCH /api/schedule/e1': () => jsonResponse({ id: 'e1', plannedAt: at }) },
    );

    const presetSlot = button('Nächster freier Slot');
    expect(presetSlot.disabled).toBe(false);
    expect(presetSlot.getAttribute('type')).toBe('button');

    presetSlot.click();
    await settle();
    expect(el.querySelector('[data-testid="move-next-slot"]')).not.toBeNull();
    expect(fake.requests.filter((r) => r.method === 'PATCH')).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();

    // Switching to +1 Tag returns to fixed mode and fills #move-at.
    button('+1 Tag').click();
    await settle();
    expect(el.querySelector('[data-testid="move-next-slot"]')).toBeNull();
    expect(input()).not.toBeNull();
    expect(fake.requests.filter((r) => r.method === 'PATCH')).toEqual([]);

    // Re-select slot preset and submit manually.
    presetSlot.click();
    await settle();
    await submit();
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(JSON.parse(String(patch?.body))).toEqual({ plannedAt: at });
  });

  it('disables Nächster freier Slot when no free slot exists and disables all presets while saving', async () => {
    let finish: (r: Response) => void = () => undefined;
    const { el, fake, setAt, button, settle } = await open(
      { slots: [slot({ platform: 'mastodon' })] },
      { 'PATCH /api/schedule/e1': () => new Promise<Response>((r) => (finish = r)) },
    );

    expect(button('Nächster freier Slot').disabled).toBe(true);
    expect(button('+2 Stunden').disabled).toBe(false);
    expect(button('+1 Tag').disabled).toBe(false);

    await setAt(localInput(new Date(Date.now() + 2 * 24 * 60 * 60 * 1000)));
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await vi.waitFor(() =>
      expect(fake.requests.filter((r) => r.method === 'PATCH').length).toBe(1),
    );
    await settle();
    expect(button('+2 Stunden').disabled).toBe(true);
    expect(button('+1 Tag').disabled).toBe(true);
    expect(button('Nächster freier Slot').disabled).toBe(true);

    finish(jsonResponse({ id: 'e1', plannedAt: '2030-01-02T10:00:00Z' }));
    await settle();
  });

  it('refreshes now on save in slot mode and aborts if the displayed slot expired', async () => {
    vi.useFakeTimers();
    const start = new Date('2026-12-07T16:50:00Z'); // Monday 17:50 Berlin
    vi.setSystemTime(start);
    const mondaySlot = slot({ weekday: 1, localTime: '18:00', timezone: 'Europe/Berlin' });
    const fake = fakeFetch({
      'PATCH /api/schedule/e1': () =>
        jsonResponse({ id: 'e1', plannedAt: '2026-12-14T17:00:00.000Z' }),
    });
    const ref = { close: vi.fn(), disableClose: false };
    try {
      TestBed.configureTestingModule({
        providers: [
          { provide: FETCH, useValue: fake.fetch },
          {
            provide: DIALOG_DATA,
            useValue: { entry: entry(), slots: [mondaySlot], entries: [] },
          },
          { provide: DialogRef, useValue: ref },
        ],
      });
      const fixture = TestBed.createComponent(MoveDialog);
      fixture.detectChanges();
      const el = fixture.nativeElement as HTMLElement;
      const btn = (label: string) =>
        [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;

      btn('Nächster freier Zeitslot').click();
      fixture.detectChanges();
      expect(el.querySelector('[data-testid="move-next-slot"]')?.textContent).toContain(
        '07.12.2026',
      );

      // Advance clock past 18:00 Berlin so the displayed slot is now in the past.
      vi.setSystemTime(new Date('2026-12-07T17:05:00Z'));
      btn('Verschieben').click();
      fixture.detectChanges();

      expect(fake.requests.filter((r) => r.method === 'PATCH')).toEqual([]);
      expect(ref.close).not.toHaveBeenCalled();
      expect(el.querySelector('[role="alert"]')?.textContent).toContain('inzwischen in der Vergangenheit');
      expect(el.querySelector('[data-testid="move-next-slot"]')?.textContent).toContain(
        '14.12.2026',
      );
    } finally {
      vi.useRealTimers();
    }
  });
});
