import { checkPage, expect, test } from './fixtures';

test('Einstellungen: 422 validation errors are listed by path', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/settings');
  await expect(page.getByRole('heading', { level: 1, name: 'Einstellungen' })).toBeVisible();
  const json = page.getByLabel('JSON');
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);
  // Visual config form edits sync straight into JSON.
  await page.getByLabel('LLM-Log-Aufbewahrung (Tage)').fill('120');
  await expect(json).toHaveValue(/"llmLogRetentionDays": 120/);
  await page.getByLabel('LLM-Log-Aufbewahrung (Tage)').fill('90');
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);
  await checkPage(page, 'Einstellungen');

  // Syntax errors are caught locally and never sent.
  await json.fill('{ "llmLogRetentionDays": ');
  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Kein gültiges JSON', { exact: false })).toBeVisible();
  expect(state.requests.filter((r) => r.method === 'PUT')).toEqual([]);

  await json.fill(JSON.stringify({ llmLogRetentionDays: 0, maxPostsPerDay: 5 }, null, 2));
  await page.getByLabel('Kommentar').fill('Aufbewahrung testen');
  await page.getByRole('button', { name: 'Speichern' }).click();
  const alert = page.getByRole('alert').filter({ hasText: 'Das Dokument ist nicht gültig' });
  await expect(alert).toBeVisible();
  // The server reports dotted paths (settings.FieldError).
  await expect(alert.getByRole('listitem')).toHaveText([
    'llmLogRetentionDays: Muss mindestens 1 sein.',
    'maxPostsPerDay: Unbekanntes Feld.',
  ]);
  expect(state.requests.find((r) => r.method === 'PUT')?.body).toEqual({
    data: { llmLogRetentionDays: 0, maxPostsPerDay: 5 },
    version: 3,
    comment: 'Aufbewahrung testen',
  });
  await checkPage(page, 'Einstellungen mit Validierungsfehlern');

  // A valid document saves and the errors disappear.
  await json.fill(
    JSON.stringify({ timezone: 'Europe/Berlin', language: 'de', llmLogRetentionDays: 30 }, null, 2),
  );
  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('general gespeichert, Version 4')).toBeVisible();
  await expect(alert).toBeHidden();
});

test('Einstellungen: a 409 version conflict offers to reload', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/settings');
  const json = page.getByLabel('JSON');
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);

  // Someone else saves a newer version meanwhile.
  const doc = state.configs.find((c) => c.key === 'general')!;
  doc.version = 4;
  doc.data = { timezone: 'Europe/Vienna', language: 'de', llmLogRetentionDays: 90 };

  await json.fill(
    JSON.stringify({ timezone: 'Europe/Berlin', language: 'de', llmLogRetentionDays: 30 }, null, 2),
  );
  await page.getByRole('button', { name: 'Speichern' }).click();
  const alert = page
    .getByRole('alert')
    .filter({ hasText: 'Das Dokument wurde inzwischen geändert' });
  await expect(alert).toBeVisible();
  await alert.getByRole('button', { name: 'Neu laden' }).click();
  await expect(alert).toBeHidden();
  await expect(json).toHaveValue(/Europe\/Vienna/);
});

test('Einstellungen: visual config search coexists cleanly with JSON editor', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true });
  await page.goto('/settings');
  const json = page.getByLabel('JSON');
  await expect(json).toBeVisible();
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);

  // Filter visual config fields without altering the JSON document.
  const search = page.getByRole('searchbox', { name: 'Felder durchsuchen' });
  await expect(search).toBeVisible();
  await search.fill('aufbewahrung');
  await expect(page.getByLabel('LLM-Log-Aufbewahrung (Tage)')).toBeVisible();
  await expect(page.getByLabel('Zeitzone')).toHaveCount(0);
  await expect(page.getByText(/passende?s? Feld/)).toBeVisible();
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);

  // Empty search state keeps JSON editor visible and intact.
  await search.fill('nicht-vorhandenes-feld-xyz');
  await expect(page.getByText('Keine passenden Felder gefunden.')).toBeVisible();
  await expect(json).toBeVisible();
  await checkPage(page, 'Einstellungen mit Feldsuche');

  // Clearing restores all visual fields.
  await page.getByRole('button', { name: 'Suche leeren' }).click();
  await expect(page.getByLabel('Zeitzone')).toBeVisible();

  // Editing marks document dirty and shows the unsaved badge.
  const retention = page.getByLabel('LLM-Log-Aufbewahrung (Tage)');
  await retention.fill('120');
  await expect(json).toHaveValue(/"llmLogRetentionDays": 120/);
  await expect(page.getByRole('button', { name: 'Speichern' })).toBeEnabled();
  await expect(page.getByLabel('Dokument')).toBeDisabled();
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeVisible();

  // View-mode toggle switches cleanly while keeping #cfg-json accessible in JSON / Formular + JSON.
  await page.getByRole('radio', { name: 'Nur Formular' }).or(page.getByRole('button', { name: 'Nur Formular' })).first().click();
  await expect(json).toHaveCount(0);
  await page.getByRole('radio', { name: 'Nur JSON' }).or(page.getByRole('button', { name: 'Nur JSON' })).first().click();
  await expect(json).toBeVisible();
  await expect(json).toHaveValue(/"llmLogRetentionDays": 120/);
  await page.getByRole('radio', { name: 'Formular + JSON' }).or(page.getByRole('button', { name: 'Formular + JSON' })).first().click();
  await expect(json).toBeVisible();

  await page.getByRole('button', { name: 'Verwerfen' }).click();
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);
  await expect(page.getByText('Ungespeicherte Änderungen')).toHaveCount(0);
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
