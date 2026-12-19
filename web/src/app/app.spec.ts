import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { App } from './app';
import { FETCH } from './core/api-client';
import { Session } from './core/session';
import { Shell } from './layout/shell';
import { fakeFetch, jsonResponse } from './core/testing';

@Component({
  selector: 'app-dummy-page',
  template: '<h1>Übersicht</h1>',
})
class DummyPage {}

describe('App root and shell landmarks', () => {
  it('renders router-outlet and toast outlet without duplicate main or skip-link landmarks', () => {
    TestBed.configureTestingModule({
      providers: [provideRouter([])],
    });
    const fixture = TestBed.createComponent(App);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('router-outlet')).not.toBeNull();
    expect(el.querySelector('z-toast-outlet')).not.toBeNull();
    expect(el.querySelector('app-command-palette')).not.toBeNull();
    expect(el.querySelectorAll('main').length).toBe(0);
    expect(el.querySelectorAll('a[href="#inhalt"]').length).toBe(0);
  });

  it('provides a single skip-link and top-level main landmark with the toast outlet outside main', async () => {
    const fake = fakeFetch({
      'GET /api/auth/me': () => jsonResponse({ error: { code: 'unauthorized' } }, 401),
    });
    TestBed.configureTestingModule({
      providers: [
        provideRouter([
          {
            path: '',
            component: Shell,
            children: [{ path: '', component: DummyPage }],
          },
        ]),
        { provide: FETCH, useValue: fake.fetch },
      ],
    });
    const fixture = TestBed.createComponent(App);
    await TestBed.inject(Router).navigateByUrl('/');
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();

    const el = fixture.nativeElement as HTMLElement;
    const mains = el.querySelectorAll('main');
    expect(mains.length).toBe(1);
    expect(mains[0].id).toBe('inhalt');
    expect(mains[0].getAttribute('tabindex')).toBe('-1');

    const skipLinks = el.querySelectorAll('a[href="#inhalt"]');
    expect(skipLinks.length).toBe(1);
    expect(skipLinks[0].textContent?.trim()).toBe('Zum Hauptinhalt springen');

    const toastOutlet = el.querySelector('z-toast-outlet');
    expect(toastOutlet).not.toBeNull();
    expect(mains[0].contains(toastOutlet)).toBe(false);

    const palette = el.querySelector('app-command-palette');
    expect(palette).not.toBeNull();
    expect(mains[0].contains(palette)).toBe(false);

    // Ctrl+K opens command palette when authenticated.
    TestBed.inject(Session).user.set({
      id: 'u-admin',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-01-01T00:00:00Z',
    });
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, cancelable: true }));
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="command-palette"]')).not.toBeNull();
  });
});
