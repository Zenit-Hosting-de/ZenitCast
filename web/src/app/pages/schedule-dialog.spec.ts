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
});
