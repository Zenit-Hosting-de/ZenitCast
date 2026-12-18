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
});
