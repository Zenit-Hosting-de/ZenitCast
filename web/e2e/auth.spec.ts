import { ADMIN_PASSWORD, SETUP_KEY } from './mock-api';
import { checkPage, expect, test } from './fixtures';

test('setup: setup key and first admin lead to the overview', async ({ page, api }) => {
  const state = await api({ setupRequired: true });
  await page.goto('/');
  await expect(page).toHaveURL(/\/setup$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Einrichtung' })).toBeVisible();
  await checkPage(page, 'Einrichtung, Schritt 1');

  // The key is required before the second step opens.
  await page.getByRole('button', { name: 'Weiter zum Admin-Konto' }).click();
  await expect(page.getByText('Gib den Setup-Key ein.')).toBeVisible();
  await checkPage(page, 'Einrichtung mit Fehler');

  await page.getByLabel('Setup-Key').fill(SETUP_KEY);
  await page.getByRole('button', { name: 'Weiter zum Admin-Konto' }).click();
  await page.getByLabel('Benutzername').fill('chefin');
  await page.getByLabel('Anzeigename').fill('Clara Chefin');
  await page.getByLabel('Passwort', { exact: true }).fill(ADMIN_PASSWORD);
  await page.getByLabel('Passwort wiederholen').fill(ADMIN_PASSWORD);
  await checkPage(page, 'Einrichtung, Schritt 2');
  await page.getByRole('button', { name: 'Einrichtung abschließen' }).click();

  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();
  await expect(page.getByText('Clara Chefin')).toBeVisible();
  expect(state.requests.find((r) => r.path === '/setup')?.body).toEqual({
    setupKey: SETUP_KEY,
    username: 'chefin',
    displayName: 'Clara Chefin',
    password: ADMIN_PASSWORD,
  });
  await checkPage(page, 'Übersicht');
});

test('setup: a wrong key shows the server message', async ({ page, api }) => {
  await api({ setupRequired: true });
  await page.goto('/setup');
  await page.getByLabel('Setup-Key').fill('falsch');
  await page.getByRole('button', { name: 'Weiter zum Admin-Konto' }).click();
  await page.getByLabel('Benutzername').fill('chefin');
  await page.getByLabel('Anzeigename').fill('Clara Chefin');
  await page.getByLabel('Passwort', { exact: true }).fill(ADMIN_PASSWORD);
  await page.getByLabel('Passwort wiederholen').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Einrichtung abschließen' }).click();
  // The API answers 401 invalid_setup_key; that must not end the session flow on /login.
  await expect(page.getByText('Der Setup-Key ist falsch.')).toBeVisible();
  await expect(page).toHaveURL(/\/setup$/);
});

test('login: wrong password, then success with return URL', async ({ page, api }) => {
  await api();
  await page.goto('/llm');
  await expect(page).toHaveURL(/\/login\?returnUrl=%2Fllm$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Anmelden' })).toBeVisible();
  await checkPage(page, 'Anmelden');

  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(page.getByText('Gib deinen Benutzernamen ein.')).toBeVisible();
  await checkPage(page, 'Anmelden mit Feldfehlern');

  await page.getByLabel('Benutzername').fill('admin');
  await page.getByLabel('Passwort').fill('falsch');
  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(
    page.getByText('Benutzername oder Passwort stimmen nicht.', { exact: false }),
  ).toBeVisible();
  await checkPage(page, 'Anmelden mit Fehlermeldung');

  await page.getByLabel('Passwort').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(page).toHaveURL(/\/llm$/);
  await expect(page.getByRole('heading', { level: 1, name: 'LLM' })).toBeVisible();
});

test('login: missing password and server error feedback clear on retry', async ({ page, api }) => {
  await api();
  let rateLimited = true;
  await page.route(/\/api\/auth\/login$/, (route) => {
    if (rateLimited) {
      rateLimited = false;
      return route.fulfill({
        status: 429,
        contentType: 'application/json',
        body: JSON.stringify({
          error: { code: 'rate_limited', message: 'Zu viele Versuche. Bitte warte kurz.' },
        }),
      });
    }
    return route.fallback();
  });

  await page.goto('/login');
  await page.getByLabel('Benutzername').fill('admin');
  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(page.getByText('Gib dein Passwort ein.')).toBeVisible();

  await page.getByLabel('Passwort').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Anmelden' }).click();
  const alert = page.getByRole('alert').filter({ hasText: 'Die Anmeldung ist fehlgeschlagen' });
  await expect(alert).toBeVisible();
  await expect(alert).toContainText('Zu viele Versuche. Bitte warte kurz.');
  await checkPage(page, 'Anmelden mit Serverfehler');

  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();
});

test('login: plain login lands on the overview, logout returns to login', async ({ page, api }) => {
  const state = await api();
  await page.goto('/login');
  await page.getByLabel('Benutzername').fill('admin');
  await page.getByLabel('Passwort').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();
  await page.getByRole('button', { name: 'Abmelden' }).click();
  await expect(page).toHaveURL(/\/login$/);
  expect(state.requests.some((r) => r.method === 'POST' && r.path === '/auth/logout')).toBe(true);
  await page.goto('/');
  await expect(page).toHaveURL(/\/login/);
});

test('session: guards protect setup, guest and external returnUrl routes', async ({
  page,
  api,
}) => {
  await api();

  // /setup redirects to /login once initial setup is complete.
  await page.goto('/setup');
  await expect(page).toHaveURL(/\/login$/);

  // Protected route redirects to /login with encoded returnUrl.
  await page.goto('/settings');
  await expect(page).toHaveURL(/\/login\?returnUrl=%2Fsettings$/);

  // Protocol-relative external returnUrl is ignored after login.
  await page.goto('/login?returnUrl=//evil.example');
  await page.getByLabel('Benutzername').fill('admin');
  await page.getByLabel('Passwort').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

  // Logged-in users are redirected away from /login and /setup to /.
  await page.goto('/login');
  await expect(page).toHaveURL(/\/$/);
  await page.goto('/setup');
  await expect(page).toHaveURL(/\/$/);
});

test('roles: EDITOR can edit campaigns and ideas, not admin-only actions', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/campaigns');
  await expect(page.getByText('Eva Editor · Redaktion')).toBeVisible();
  await expect(
    page.locator('z-page-header').getByRole('button', { name: 'Kampagne anlegen' }),
  ).toBeVisible();

  await page.goto('/ideas');
  await expect(
    page.locator('z-page-header').getByRole('button', { name: 'Idee anlegen' }),
  ).toBeVisible();

  await page.goto('/sources');
  await expect(page.getByRole('heading', { level: 1, name: 'Quellen' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Quelle anlegen' })).toHaveCount(0);

  await page.goto('/settings');
  await expect(page.getByRole('heading', { level: 1, name: 'Einstellungen' })).toBeVisible();
  await expect(page.getByRole('tab', { name: 'Benutzer' })).toHaveCount(0);
  await checkPage(page, 'Einstellungen als Editor');
});

test('roles: REVIEWER has read-only access to campaigns, ideas, sources and settings', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'REVIEWER' });
  await page.goto('/campaigns');
  await expect(page.getByText('Rita Reviewer · Freigabe')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Kampagne anlegen' })).toHaveCount(0);

  await page.goto('/ideas');
  await expect(page.getByRole('heading', { level: 1, name: 'Ideen' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Idee anlegen' })).toHaveCount(0);

  await page.goto('/sources');
  await expect(page.getByRole('heading', { level: 1, name: 'Quellen' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Quelle anlegen' })).toHaveCount(0);

  await page.goto('/settings');
  await expect(page.getByRole('heading', { level: 1, name: 'Einstellungen' })).toBeVisible();
  await expect(page.getByRole('tab', { name: 'Benutzer' })).toHaveCount(0);
  await checkPage(page, 'Einstellungen als Reviewer');
});

test('session: mid-session 401 redirects to login even with unsaved draft changes', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/review/draft-1');
  const text = page.getByLabel('Post-Text');
  await expect(text).toBeVisible();
  await text.fill('Ungespeicherte Änderung vor Ablauf der Sitzung.');

  // Simulate session expiry on the server before the next request.
  state.user = null;
  await page.getByRole('button', { name: 'Speichern' }).click();

  await expect(page).toHaveURL(/\/login\?returnUrl=%2Freview%2Fdraft-1$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Anmelden' })).toBeVisible();
});

test('session: mid-session 401 on settings with unsaved config skips confirm dialog', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/settings');
  const retention = page.getByLabel('LLM-Log-Aufbewahrung (Tage)');
  await expect(retention).toBeVisible();
  await retention.fill('120');
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeVisible();

  state.user = null;
  await page.getByRole('button', { name: 'Speichern' }).click();

  await expect(page).toHaveURL(/\/login\?returnUrl=%2Fsettings$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Anmelden' })).toBeVisible();
});
