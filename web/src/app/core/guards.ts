import { inject } from '@angular/core';
import { CanActivateFn, Router } from '@angular/router';
import { Role } from './models';
import { Session } from './session';

/** Sends every page to /setup while the first setup is not done. */
export const setupGuard: CanActivateFn = async () => {
  const session = inject(Session);
  const router = inject(Router);
  try {
    return (await session.checkSetup()) ? router.createUrlTree(['/setup']) : true;
  } catch {
    // Server not reachable: let the page show its own error.
    return true;
  }
};

/** /setup is only reachable while setup is required. */
export const setupPageGuard: CanActivateFn = async () => {
  const session = inject(Session);
  const router = inject(Router);
  try {
    return (await session.checkSetup()) ? true : router.createUrlTree(['/login']);
  } catch {
    return true;
  }
};

/** Requires a logged-in user, otherwise redirects to /login with the target URL. */
export const authGuard: CanActivateFn = async (_route, state) => {
  const session = inject(Session);
  const router = inject(Router);
  let user = null;
  try {
    user = await session.loadUser();
  } catch {
    user = null;
  }
  return user ? true : router.createUrlTree(['/login'], { queryParams: { returnUrl: state.url } });
};

/** The login page redirects logged-in users to the overview. */
export const guestGuard: CanActivateFn = async () => {
  const session = inject(Session);
  const router = inject(Router);
  try {
    return (await session.loadUser()) ? router.createUrlTree(['/']) : true;
  } catch {
    return true;
  }
};

/** Requires one of the roles (admins always pass). Use after {@link authGuard}. */
export function roleGuard(...roles: Role[]): CanActivateFn {
  return () => {
    const session = inject(Session);
    return session.hasRole(...roles) ? true : inject(Router).createUrlTree(['/']);
  };
}
