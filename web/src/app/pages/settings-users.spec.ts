import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
import { SettingsUsers } from './settings-users';

const NOW = '2026-12-07T09:00:00Z';

function user(id: string, role: User['role']): User {
  return { id, username: id, displayName: id, role, active: true, createdAt: NOW };
}

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

describe('SettingsUsers', () => {
  it('shows the stored role of every user', async () => {
    const me = user('admin', 'ADMIN');
    const fake = fakeFetch({
      'GET /api/users': () => jsonResponse([me, user('eva', 'EDITOR'), user('rolf', 'REVIEWER')]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(me);
    const fixture = TestBed.createComponent(SettingsUsers);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const roles = [...el.querySelectorAll('tbody select')].map(
      (s) => (s as HTMLSelectElement).value,
    );
    expect(roles).toEqual(['ADMIN', 'EDITOR', 'REVIEWER']);
  });
});
