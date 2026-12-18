import { checkPage, expect, test } from './fixtures';

test('Insights & Autopilot: filter window/platform, view analytics, trigger manual autopilot run and pass a11y', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/insights');

  await expect(page.getByRole('heading', { level: 1, name: 'Insights & Autopilot' })).toBeVisible();
  await expect(page.getByText('Empfehlungen („Was am besten funktioniert“)')).toBeVisible();
  await expect(page.getByText('Beliebteste Beiträge (Top-Posts)')).toBeVisible();
  await expect(page.getByText('Medientyp-Performance')).toBeVisible();
  await expect(page.getByText('Auto-Freigabe: Aus (Sicher)')).toBeVisible();
  await expect(page.getByRole('rowheader', { name: 'Dienstag' })).toBeVisible();
  await checkPage(page, 'Insights & Autopilot (Editor)');

  // Filter window and platform
  await page.getByRole('button', { name: '30 Tage' }).click();
  await expect(page.getByText('letzte 30 Tage')).toBeVisible();
  await page.getByLabel('Plattform', { exact: true }).selectOption('mastodon');
  await expect(page.getByText('Kurzvideo: So beschleunigst du die Redaktionsplanung.')).toHaveCount(
    0,
  );

  // Trigger manual autopilot run
  await page.getByLabel('Themen-Hinweis (optional)').fill('S3-Speicher und Performance');
  await page.getByLabel('Medientyp', { exact: true }).selectOption('image');
  await page.getByRole('switch', { name: 'Erzwingen (Tageslimit ignorieren)' }).click();
  await page.getByRole('button', { name: 'Täglichen Post jetzt erzeugen' }).click();
  await expect(
    page.getByText('Manueller Lauf zu „S3-Speicher und Performance“ erfolgreich abgeschlossen.').first(),
  ).toBeVisible();
  await checkPage(page, 'Insights & Autopilot nach manuellem Lauf');
});

test('Insights & Autopilot: REVIEWER sees read-only status without manual trigger controls', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'REVIEWER' });
  await page.goto('/insights');

  await expect(page.getByRole('heading', { level: 1, name: 'Insights & Autopilot' })).toBeVisible();
  await expect(page.getByText('Auto-Freigabe: Aus (Sicher)')).toBeVisible();
  await expect(page.getByText('Tagesbeitrag mit Bild erfolgreich als Entwurf erstellt.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Täglichen Post jetzt erzeugen' })).toHaveCount(0);
  await expect(page.getByLabel('Themen-Hinweis (optional)')).toHaveCount(0);
  await checkPage(page, 'Insights & Autopilot (Reviewer)');
});
