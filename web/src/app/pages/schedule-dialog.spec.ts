import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { fakeFetch, jsonResponse } from '../core/testing';
import { ScheduleDialog } from './schedule-dialog';

describe('ScheduleDialog', () => {
  it('shows the fixed time and the end of a repetition in German beneath the fields', async () => {
    const fake = fakeFetch({ 'GET /api/slots/next': () => jsonResponse({}, 404) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { draft: { id: 'd1', platform: 'x', accountId: 'a' } } },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Fester Zeitpunkt'))!
      .click();
    fixture.detectChanges();

    const at = el.querySelector('#sched-at') as HTMLInputElement;
    at.value = '2026-09-18T15:55';
    at.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(at.getAttribute('aria-describedby')).toContain('sched-at-preview');
    expect(el.querySelector('#sched-at-preview')?.textContent?.trim()).toBe(
      'Fr., 18.09.2026, 15:55 Uhr',
    );

    const rrule = el.querySelector('#sched-rrule') as HTMLSelectElement;
    rrule.value = 'FREQ=DAILY';
    rrule.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    const until = el.querySelector('#sched-until') as HTMLInputElement;
    until.value = '2026-12-31T23:59';
    until.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(until.getAttribute('aria-describedby')).toContain('sched-until-preview');
    expect(el.querySelector('#sched-until-preview')?.textContent?.trim()).toBe(
      'Do., 31.12.2026, 23:59 Uhr',
    );
  });

  it('cannot be closed while the plan is being saved', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'GET /api/slots/next': () => jsonResponse({ plannedAt: '2027-01-20T18:00:00Z' }),
      'POST /api/drafts/d1/schedule': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { draft: { id: 'd1', platform: 'x', accountId: 'a' } } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const buttons = () => [...el.querySelectorAll('button')];
    buttons()
      .find((b) => b.textContent?.trim() === 'Einplanen')!
      .click();
    fixture.detectChanges();
    expect(ref.disableClose).toBe(true);
    const cancel = buttons().find((b) => b.textContent?.trim() === 'Abbrechen')!;
    expect(cancel.disabled).toBe(true);
    cancel.click();
    expect(ref.close).not.toHaveBeenCalled();

    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1);

    finish(jsonResponse([]));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
    expect(ref.close).toHaveBeenCalledWith([]);
    expect(ref.disableClose).toBe(false);
  });

  it('explains that the platform is disabled in the settings', async () => {
    const fake = fakeFetch({
      'GET /api/slots/next': () => jsonResponse({ plannedAt: '2027-01-20T18:00:00Z' }),
      'POST /api/drafts/d1/schedule': () =>
        jsonResponse(
          { error: { code: 'platform_disabled', message: 'Die Plattform ist deaktiviert.' } },
          409,
        ),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { draft: { id: 'd1', platform: 'x', accountId: 'a' } } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Einplanen')!.click();
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(el.querySelector('[role="alert"]')?.textContent).toContain(
        'in den Einstellungen deaktiviert',
      );
    });
    expect(ref.close).not.toHaveBeenCalled();
  });

  it('queues an immediate publish without recurrence controls when Sofort is selected', async () => {
    const fake = fakeFetch({
      'GET /api/slots/next': () => jsonResponse({ plannedAt: '2027-01-20T18:00:00Z' }),
      'POST /api/drafts/d1/schedule': () =>
        jsonResponse([{ id: 'e1', draftId: 'd1', plannedAt: '2027-01-01T00:00:00Z', status: 'DUE' }]),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    const rrule = el.querySelector('#sched-rrule') as HTMLSelectElement;
    rrule.value = 'FREQ=WEEKLY';
    rrule.dispatchEvent(new Event('change'));
    fixture.detectChanges();

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Sofort')!
      .click();
    fixture.detectChanges();

    expect(el.textContent).toContain(
      'Der Beitrag wird sofort zur Veröffentlichung eingereiht (in der Regel innerhalb weniger Sekunden).',
    );
    expect(el.querySelector('#sched-rrule')).toBeNull();
    expect(el.querySelector('#sched-at')).toBeNull();

    const submit = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Jetzt veröffentlichen',
    )!;
    expect(submit).toBeTruthy();
    submit.click();

    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
    const post = fake.requests.find((r) => r.method === 'POST')!;
    expect(JSON.parse(String(post.body))).toEqual({ immediate: true });
    expect(ref.disableClose).toBe(false);
  });

  it('shows a clear alert when immediate publishing fails', async () => {
    const fake = fakeFetch({
      'GET /api/slots/next': () => jsonResponse({ plannedAt: '2027-01-20T18:00:00Z' }),
      'POST /api/drafts/d1/schedule': () =>
        jsonResponse(
          { error: { code: 'platform_disabled', message: 'Die Plattform ist deaktiviert.' } },
          409,
        ),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Sofort')!
      .click();
    fixture.detectChanges();
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Jetzt veröffentlichen')!
      .click();

    await vi.waitFor(() => {
      fixture.detectChanges();
      const alert = el.querySelector('[role="alert"]');
      expect(alert?.textContent).toContain('Nicht veröffentlicht');
      expect(alert?.textContent).toContain('in den Einstellungen deaktiviert');
    });
    expect(ref.close).not.toHaveBeenCalled();
  });
});
