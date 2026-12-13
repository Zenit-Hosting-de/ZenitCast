import { checkPage, expect, test } from './fixtures';

test('Kampagnen: templates create campaigns and feed suggestions can be accepted or dismissed', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/campaigns');

  for (const name of [
    'GameServer-Launch',
    'Promo/Rabatt',
    'Feature-Release',
    'Tech-Tipp',
    'Status/Uptime-Highlight',
  ]) {
    await expect(page.getByRole('heading', { level: 3, name })).toBeVisible();
  }
  await expect(page.getByRole('heading', { level: 3, name: 'Hytale Dedicated Server Launch' })).toBeVisible();
  await checkPage(page, 'Kampagnen mit Templates und Vorschlägen');

  // Create campaign from template.
  await page.getByRole('button', { name: /Template verwenden \(Promo\/Rabatt\)/ }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByText('Vorlage: Promo/Rabatt')).toBeVisible();
  await dialog.getByLabel('Name').fill('Winter-Rabatt');
  await dialog.getByLabel('Slug').fill('promo-winter');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Kampagne Winter-Rabatt gespeichert')).toBeVisible();
  await expect(page.getByRole('row', { name: /Winter-Rabatt/ })).toBeVisible();

  // Slug conflict when reusing the same slug.
  await page.getByRole('button', { name: /Template verwenden \(Promo\/Rabatt\)/ }).click();
  await dialog.getByLabel('Slug').fill('promo-winter');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog.getByText('Dieser Slug wird bereits verwendet.')).toBeVisible();
  await dialog.getByRole('button', { name: 'Abbrechen' }).click();
  await expect(dialog).toBeHidden();

  // Accept suggestion from hosting feed.
  await page.getByRole('button', { name: /Übernehmen Hytale Dedicated Server Launch/ }).click();
  await expect(
    page.getByText('Kampagne Hytale Dedicated Server Launch aus Vorschlag übernommen'),
  ).toBeVisible();
  await expect(page.getByRole('row', { name: /Hytale Dedicated Server Launch/ })).toBeVisible();
  expect(state.campaignSuggestions[0].status).toBe('ACCEPTED');
});

test('Kampagnen: feed suggestions can be dismissed', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/campaigns');
  await expect(page.getByRole('heading', { level: 3, name: 'Hytale Dedicated Server Launch' })).toBeVisible();
  await page.getByRole('button', { name: /Verwerfen Hytale Dedicated Server Launch/ }).click();
  await expect(page.getByText('Vorschlag Hytale Dedicated Server Launch verworfen')).toBeVisible();
  await expect(page.getByText('Keine offenen Vorschläge')).toBeVisible();
  expect(state.campaignSuggestions[0].status).toBe('DISMISSED');
});
