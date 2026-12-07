import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { fakeFetch, jsonResponse } from '../core/testing';
import { SlotDialog } from './schedule';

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
