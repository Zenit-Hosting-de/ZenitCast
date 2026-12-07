import { checkPage, expect, test } from './fixtures';

test('Quellen: a status page source is created and edited from its schema', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/sources');
  await page.getByRole('button', { name: 'Quelle anlegen' }).first().click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('Typ').locator('option')).toHaveText([
    'Changelog / Releases',
    'Manuelle Ideen',
    'Angebote (JSON)',
    'RSS- oder Atom-Feed',
    'Statusseite',
  ]);

  await dialog.getByLabel('Typ').selectOption('status');
  await expect(dialog.getByText('Erzeugt Einträge für neue und behobene Störungen.')).toBeVisible();
  await expect(dialog.getByLabel('Mindest-Schweregrad (optional)')).toHaveValue('none');
  await expect(dialog.getByRole('checkbox', { name: 'Behobene Störungen melden' })).toBeChecked();
  await checkPage(page, 'Quelle anlegen, Statusseite');

  // Local checks from the schema: required field and range.
  await dialog.getByLabel('Name').fill('Status Zenit');
  await dialog.getByLabel('Höchstens neue Einträge pro Abruf (optional)').fill('500');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog.getByText('Fülle „URL der Statusseite“ aus.')).toBeVisible();
  await expect(dialog.getByText('Höchstens 200.')).toBeVisible();
  expect(state.requests.filter((r) => r.path === '/sources')).toEqual([]);

  await dialog.getByLabel('URL der Statusseite').fill('https://status.example.com');
  await dialog.getByLabel('Höchstens neue Einträge pro Abruf (optional)').fill('50');
  await dialog.getByLabel('Mindest-Schweregrad (optional)').selectOption('major');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Quelle Status Zenit gespeichert')).toBeVisible();
  const created = state.requests.find((r) => r.method === 'POST' && r.path === '/sources')?.body as Record<
    string,
    unknown
  >;
  expect(created['type']).toBe('status');
  expect(created['config']).toEqual({ url: 'https://status.example.com', minImpact: 'major', maxItems: 50 });
  await expect(page.getByRole('row', { name: /Status Zenit Statusseite/ })).toBeVisible();

  // Editing keeps the type and prefills the config.
  await page.getByRole('row', { name: /Status Zenit/ }).getByRole('button', { name: 'Bearbeiten' }).click();
  await expect(dialog.getByLabel('Typ')).toBeDisabled();
  await expect(dialog.getByLabel('URL der Statusseite')).toHaveValue('https://status.example.com');
  await expect(dialog.getByLabel('Mindest-Schweregrad (optional)')).toHaveValue('major');
  await dialog.getByRole('checkbox', { name: 'Behobene Störungen melden' }).uncheck();
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog).toBeHidden();
  const patch = state.requests.find((r) => r.method === 'PATCH')?.body as Record<string, unknown>;
  expect(patch).not.toHaveProperty('type');
  expect(patch['config']).toEqual({
    url: 'https://status.example.com',
    minImpact: 'major',
    maxItems: 50,
    includeResolved: false,
  });
});

test('Quellen: changelog shows all fields and leaves if/then/else to the server', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/sources');
  await page.getByRole('button', { name: 'Quelle anlegen' }).first().click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Typ').selectOption('changelog');
  await expect(dialog.getByLabel('Feed-URL (optional)')).toBeVisible();
  await dialog.getByLabel('Name').fill('Go Releases');
  await dialog.getByLabel('Art (optional)').selectOption('github');
  await dialog.getByLabel('GitHub-Repository (optional)').fill('kein repo');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog.getByText('Das Format passt nicht.')).toBeVisible();
  await dialog.getByLabel('GitHub-Repository (optional)').fill('golang/go');
  await checkPage(page, 'Quelle anlegen, Changelog');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog).toBeHidden();
  expect(state.sources[0].config).toEqual({ mode: 'github', repository: 'golang/go' });
});

test('Quellen: manual sources need no config', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/sources');
  await page.getByRole('button', { name: 'Quelle anlegen' }).first().click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Typ').selectOption('manual');
  await expect(dialog.locator('[id^="src-cfg-"]')).toHaveCount(0);
  await dialog.getByLabel('Name').fill('Redaktion');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog).toBeHidden();
  expect(state.sources[0]).toMatchObject({ type: 'manual', config: {} });
});
