import { checkPage, expect, test } from './fixtures';

test('Einstellungen: 422 validation errors are listed by path', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/settings');
  await expect(page.getByRole('heading', { level: 1, name: 'Einstellungen' })).toBeVisible();
  const json = page.getByLabel('JSON');
  await expect(json).toHaveValue(/"maxPostsPerDay": 5/);
  await checkPage(page, 'Einstellungen');

  // Syntax errors are caught locally and never sent.
  await json.fill('{ "maxPostsPerDay": ');
  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Kein gültiges JSON', { exact: false })).toBeVisible();
  expect(state.requests.filter((r) => r.method === 'PUT')).toEqual([]);

  await json.fill(JSON.stringify({ maxPostsPerDay: 0 }, null, 2));
  await page.getByLabel('Kommentar').fill('Limit testen');
  await page.getByRole('button', { name: 'Speichern' }).click();
  const alert = page.getByRole('alert').filter({ hasText: 'Das Dokument ist nicht gültig' });
  await expect(alert).toBeVisible();
  await expect(alert.getByRole('listitem')).toHaveText([
    '/maxPostsPerDay: muss eine ganze Zahl ab 1 sein',
    '/defaultTimezone: fehlt',
  ]);
  expect(state.requests.find((r) => r.method === 'PUT')?.body).toEqual({
    data: { maxPostsPerDay: 0 },
    version: 3,
    comment: 'Limit testen',
  });
  await checkPage(page, 'Einstellungen mit Validierungsfehlern');

  // A valid document saves and the errors disappear.
  await json.fill(JSON.stringify({ defaultTimezone: 'Europe/Berlin', maxPostsPerDay: 3 }, null, 2));
  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('publishing gespeichert, Version 4')).toBeVisible();
  await expect(alert).toBeHidden();
});

test('Einstellungen: the other tabs render accessibly', async ({ page, api }) => {
  await api({ loggedIn: true });
  await page.goto('/settings');
  for (const tab of ['Export und Import', 'Benutzer', 'Audit-Log']) {
    await page.getByRole('tab', { name: tab }).click();
    await expect(page.getByRole('tab', { name: tab })).toHaveAttribute('aria-selected', 'true');
    await checkPage(page, `Einstellungen, ${tab}`);
  }
});
