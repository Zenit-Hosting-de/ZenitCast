import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
import { SchedulePage, SlotDialog } from './schedule';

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
