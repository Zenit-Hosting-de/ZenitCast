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
        jsonResponse([
          { id: 'e1', draftId: 'd1', plannedAt: '2027-01-01T00:00:00Z', status: 'DUE' },
        ]),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } },
        },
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

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Sofort')!.click();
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
        {
          provide: DIALOG_DATA,
          useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } },
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Sofort')!.click();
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

  it('sends strictly { immediate: true } even when fixed time and recurrence were filled first', async () => {
    const fake = fakeFetch({
      'GET /api/slots/next': () => jsonResponse({ plannedAt: '2027-01-20T18:00:00Z' }),
      'POST /api/drafts/d1/schedule': () =>
        jsonResponse([
          { id: 'e1', draftId: 'd1', plannedAt: '2027-01-01T00:00:00Z', status: 'DUE' },
        ]),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } },
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Fester Zeitpunkt')!
      .click();
    fixture.detectChanges();
    const at = el.querySelector('#sched-at') as HTMLInputElement;
    at.value = '2028-06-01T12:00';
    at.dispatchEvent(new Event('input'));
    const rrule = el.querySelector('#sched-rrule') as HTMLSelectElement;
    rrule.value = 'FREQ=WEEKLY';
    rrule.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    const until = el.querySelector('#sched-until') as HTMLInputElement;
    until.value = '2028-12-31T12:00';
    until.dispatchEvent(new Event('input'));
    const count = el.querySelector('#sched-count') as HTMLInputElement;
    count.value = '4';
    count.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Sofort')!.click();
    fixture.detectChanges();
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Jetzt veröffentlichen')!
      .click();

    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
    const post = fake.requests.find((r) => r.method === 'POST')!;
    const body = JSON.parse(String(post.body));
    expect(body).toEqual({ immediate: true });
    expect(Object.keys(body)).toEqual(['immediate']);
  });

  it('guards immediate publish against double submit and locks mode switching while in flight', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'GET /api/slots/next': () => jsonResponse({ plannedAt: '2027-01-20T18:00:00Z' }),
      'POST /api/drafts/d1/schedule': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } },
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Sofort')!.click();
    fixture.detectChanges();

    const submit = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Jetzt veröffentlichen',
    )!;
    submit.click();
    fixture.detectChanges();

    expect(ref.disableClose).toBe(true);
    expect(el.querySelector('form')?.getAttribute('aria-busy')).toBe('true');
    const fixedBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Fester Zeitpunkt',
    )!;
    expect(fixedBtn.disabled).toBe(true);

    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1);

    finish(
      jsonResponse([{ id: 'e1', draftId: 'd1', plannedAt: '2027-01-01T00:00:00Z', status: 'DUE' }]),
    );
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
    expect(ref.disableClose).toBe(false);
  });

  it('validates fixed time and maxCount inline and clears errors on edit', async () => {
    const fake = fakeFetch({ 'GET /api/slots/next': () => jsonResponse({}, 404) });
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
    const el = fixture.nativeElement as HTMLElement;
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(el.querySelector('#sched-at')).not.toBeNull();
    });

    const submit = () =>
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim() === 'Einplanen')!
        .click();

    submit();
    fixture.detectChanges();
    expect(el.textContent).toContain('Wähle Datum und Uhrzeit.');
    expect(fake.requests.filter((r) => r.method === 'POST')).toEqual([]);

    const at = el.querySelector('#sched-at') as HTMLInputElement;
    expect(document.activeElement).toBe(at);
    at.value = '2020-01-01T10:00';
    at.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.textContent).toContain('liegt in der Vergangenheit');

    at.value = '2030-01-01T10:00';
    at.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.textContent).not.toContain('liegt in der Vergangenheit');

    const rrule = el.querySelector('#sched-rrule') as HTMLSelectElement;
    rrule.value = 'FREQ=DAILY';
    rrule.dispatchEvent(new Event('change'));
    fixture.detectChanges();

    const count = el.querySelector('#sched-count') as HTMLInputElement;
    count.value = '0';
    count.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    submit();
    fixture.detectChanges();
    expect(el.textContent).toContain('Gib eine ganze Zahl ab 1 ein.');
    expect(document.activeElement).toBe(count);
    expect(fake.requests.filter((r) => r.method === 'POST')).toEqual([]);
  });

  it('shows slot lookup loading state and does not override Sofort if nextSlot fails later', async () => {
    let rejectSlot!: (r: Response) => void;
    const fake = fakeFetch({
      'GET /api/slots/next': () => new Promise<Response>((r) => (rejectSlot = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } },
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.textContent).toContain('Nächster freier Zeitslot wird ermittelt…');

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Sofort')!.click();
    fixture.detectChanges();
    expect(el.textContent).toContain('Jetzt veröffentlichen');

    rejectSlot(jsonResponse({}, 404));
    await fixture.whenStable();
    fixture.detectChanges();
    // User chose Sofort explicitly; late 404 must not pull them back to fixed mode.
    expect(el.querySelector('#sched-at')).toBeNull();
    expect(el.textContent).toContain('Jetzt veröffentlichen');
  });

  it('clears stale server errors when switching modes', async () => {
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
        {
          provide: DIALOG_DATA,
          useValue: { draft: { id: 'd1', platform: 'discord', accountId: 'a' } },
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(ScheduleDialog);
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Sofort')!.click();
    fixture.detectChanges();
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Jetzt veröffentlichen')!
      .click();

    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(el.querySelector('[role="alert"]')?.textContent).toContain('Nicht veröffentlicht');
    });

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Fester Zeitpunkt')!
      .click();
    fixture.detectChanges();
    expect(el.querySelector('[role="alert"]')).toBeNull();
  });

  it('validates recurrence until for unparseable, past, and before-start dates and clears on mode or rrule reset', async () => {
    const fake = fakeFetch({ 'GET /api/slots/next': () => jsonResponse({}, 404) });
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
    const el = fixture.nativeElement as HTMLElement;
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(el.querySelector('#sched-at')).not.toBeNull();
    });

    const at = el.querySelector('#sched-at') as HTMLInputElement;
    at.value = '2030-06-10T12:00';
    at.dispatchEvent(new Event('input'));
    const rrule = el.querySelector('#sched-rrule') as HTMLSelectElement;
    rrule.value = 'FREQ=DAILY';
    rrule.dispatchEvent(new Event('change'));
    fixture.detectChanges();

    const submit = () => {
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim() === 'Einplanen')!
        .click();
      fixture.detectChanges();
    };
    const until = () => el.querySelector('#sched-until') as HTMLInputElement;

    // Unparseable non-empty value (bypass browser datetime-local sanitization).
    (fixture.componentInstance as unknown as { until: { set(v: string): void } }).until.set(
      'nicht-parsebar',
    );
    fixture.detectChanges();
    submit();
    expect(el.textContent).toContain('Wähle ein gültiges Enddatum.');
    expect(until().getAttribute('aria-invalid')).toBe('true');
    expect(document.activeElement).toBe(until());

    // Past timestamp.
    until().value = '2020-01-01T10:00';
    until().dispatchEvent(new Event('input'));
    fixture.detectChanges();
    submit();
    expect(el.textContent).toContain('Enddatum liegt in der Vergangenheit');
    expect(until().getAttribute('aria-invalid')).toBe('true');

    // Before fixed start time.
    until().value = '2030-06-09T12:00';
    until().dispatchEvent(new Event('input'));
    fixture.detectChanges();
    submit();
    expect(el.textContent).toContain('darf nicht vor dem gewählten Zeitpunkt liegen');
    expect(fake.requests.filter((r) => r.method === 'POST')).toEqual([]);

    // Clearing rrule clears untilError.
    rrule.value = '';
    rrule.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    rrule.value = 'FREQ=DAILY';
    rrule.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    expect(el.textContent).not.toContain('darf nicht vor dem gewählten Zeitpunkt liegen');

    // Trigger error again and switch mode to clear it.
    submit();
    expect(el.textContent).toContain('darf nicht vor dem gewählten Zeitpunkt liegen');
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Nächster Zeitslot')!
      .click();
    fixture.detectChanges();
    expect(el.textContent).not.toContain('darf nicht vor dem gewählten Zeitpunkt liegen');
  });
});
