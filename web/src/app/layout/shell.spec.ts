import { Component, inject } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { of } from 'rxjs';
import { Session } from '../core/session';
import { Shell } from './shell';

@Component({ template: '<p>Login</p>' })
class LoginStub {}

describe('Shell.logout', () => {
  it('checks canLeave before logging out and preserves session when cancelled', async () => {
    let leaveCalls = 0;
    @Component({ template: '<p>Dirty</p>' })
    class DirtyPageStub {
      canLeave() {
        leaveCalls += 1;
        return of(false);
      }
    }

    await TestBed.configureTestingModule({
      providers: [
        provideRouter([
          { path: 'login', component: LoginStub },
          {
            path: '',
            component: Shell,
            children: [
              {
                path: 'settings',
                component: DirtyPageStub,
                canDeactivate: [(page: DirtyPageStub) => page.canLeave()],
              },
            ],
          },
        ]),
      ],
    }).compileComponents();

    const router = TestBed.inject(Router);
    const session = TestBed.inject(Session);
    const logoutSpy = vi.spyOn(session, 'logout').mockResolvedValue();

    const harness = await RouterTestingHarness.create('/settings');
    const logoutBtn = [...harness.routeNativeElement!.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Abmelden',
    )!;
    logoutBtn.click();
    await harness.fixture.whenStable();

    expect(leaveCalls).toBe(1);
    expect(logoutSpy).not.toHaveBeenCalled();
    expect(router.url).toBe('/settings');
  });

  it('logs out and navigates to /login once when canLeave allows leaving', async () => {
    let leaveCalls = 0;
    @Component({ template: '<p>Allow</p>' })
    class AllowPageStub {
      private readonly session = inject(Session);
      canLeave() {
        if (this.session.sessionExpired()) {
          return true;
        }
        leaveCalls += 1;
        return of(true);
      }
    }

    await TestBed.configureTestingModule({
      providers: [
        provideRouter([
          { path: 'login', component: LoginStub },
          {
            path: '',
            component: Shell,
            children: [
              {
                path: 'settings',
                component: AllowPageStub,
                canDeactivate: [(page: AllowPageStub) => page.canLeave()],
              },
            ],
          },
        ]),
      ],
    }).compileComponents();

    const router = TestBed.inject(Router);
    const session = TestBed.inject(Session);
    const logoutSpy = vi.spyOn(session, 'logout').mockResolvedValue();

    const harness = await RouterTestingHarness.create('/settings');
    const logoutBtn = [...harness.routeNativeElement!.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Abmelden',
    )!;
    logoutBtn.click();
    await harness.fixture.whenStable();

    expect(leaveCalls).toBe(1);
    expect(logoutSpy).toHaveBeenCalledTimes(1);
    expect(router.url).toBe('/login');
    expect(session.sessionExpired()).toBe(false);
  });
});
