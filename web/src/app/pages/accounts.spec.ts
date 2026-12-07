import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
import { AccountsPage } from './accounts';

describe('AccountsPage', () => {
  it('offers a retry when the platforms fail to load', async () => {
    const fake = fakeFetch({ 'GET /api/accounts': () => jsonResponse([]) });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set({
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    });
    const fixture = TestBed.createComponent(AccountsPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelectorAll('app-load-error').length).toBeGreaterThan(0);
    expect(el.textContent).toContain('no route GET /api/platforms');
  });
});
