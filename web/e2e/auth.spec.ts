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

test('login: plain login lands on the overview, logout returns to login', async ({ page, api }) => {
  await api();
  await page.goto('/login');
  await page.getByLabel('Benutzername').fill('admin');
  await page.getByLabel('Passwort').fill(ADMIN_PASSWORD);
  await page.getByRole('button', { name: 'Anmelden' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();
  await page.getByRole('button', { name: 'Abmelden' }).click();
  await expect(page).toHaveURL(/\/login$/);
});
