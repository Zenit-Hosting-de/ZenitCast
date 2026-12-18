import { checkPage, expect, test } from './fixtures';

test('Medien-Studio: suggest prompt, generate image, edit alt-text, hand off to Video with optional audio disabled', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/review/draft-1');
  await expect(page.getByRole('heading', { level: 2, name: 'Medien-Studio' })).toBeVisible();
  await checkPage(page, 'Entwurf mit Medien-Studio');

  // Suggest prompt & alt-text
  await page.getByRole('button', { name: 'Prompt & Alt-Text aus Entwurf vorschlagen' }).click();
  await expect(page.getByLabel('Prompt', { exact: true })).toHaveValue(/Redaktionskalender/);
  await expect(page.getByLabel('Alt-Text', { exact: true })).toHaveValue(/Minimalistische Grafik/);

  // Generate image
  await page.getByRole('button', { name: 'Bild erzeugen' }).click();
  await expect(page.getByText('Medienerzeugung gestartet')).toBeVisible();
  await expect(page.getByText('Bereit', { exact: true })).toBeVisible();

  // Edit alt-text inline inside gallery
  const gallery = page.locator('section', {
    has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
  });
  const cardAlt = gallery.getByLabel('Alt-Text');
  await cardAlt.fill('Überarbeiteter Alt-Text für Kalender');
  await gallery.getByRole('button', { name: 'Alt-Text speichern' }).click();
  await expect(page.getByText('Alt-Text gespeichert')).toBeVisible();
  expect(state.media[0].altText).toBe('Überarbeiteter Alt-Text für Kalender');

  // Image-to-Video handoff
  await gallery.getByRole('button', { name: 'Aus Bild animieren (Image-to-Video)' }).click();
  await expect(page.getByText('Ausgangsbild:')).toBeVisible();

  // Optional audio disclosure starts collapsed; mux is disabled when ffmpeg is unavailable
  const audioDisclosure = page.locator('details', { hasText: 'Audio / Voiceover (optional)' });
  await expect(audioDisclosure).not.toHaveAttribute('open', '');
  await audioDisclosure.locator('summary').click();
  await audioDisclosure.getByRole('switch', { name: 'Audio / Voiceover hinzufügen' }).click();
  await expect(page.getByText('ffmpeg ist auf dem Server nicht verfügbar')).toBeVisible();
  await expect(
    audioDisclosure.getByRole('switch', { name: 'Mit Video zusammenführen (Mux)' }),
  ).toBeDisabled();
  await checkPage(page, 'Medien-Studio Video mit optionalem Audio');

  // Optional Audio tab
  await page.getByRole('tab', { name: 'Audio (optional)' }).click();
  await expect(page.getByText('Audio ist vollständig optional')).toBeVisible();
  await checkPage(page, 'Medien-Studio Audio-Tab');
});

test('Medien-KI & MCP: ADMIN manages providers and probes MCP server; EDITOR is read-only', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/media-ai');
  await expect(page.getByRole('heading', { level: 1, name: 'Medien-KI & MCP' })).toBeVisible();
  await expect(page.getByText('OpenAI Media')).toBeVisible();
  await expect(page.getByText('Studio MCP')).toBeVisible();
  await expect(page.getByText('generate_poster')).toBeVisible();
  await checkPage(page, 'Medien-KI & MCP (Admin)');

  await page.getByRole('button', { name: /Verbindung & Tools testen/ }).click();
  await expect(page.getByText(/Studio MCP: erreichbar/)).toBeVisible();
});

test('Medien-KI & MCP: EDITOR cannot see write-only key or probe actions', async ({ page, api }) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/media-ai');
  await expect(page.getByRole('heading', { level: 1, name: 'Medien-KI & MCP' })).toBeVisible();
  await expect(page.getByRole('button', { name: /Verbindung & Tools testen/ })).toHaveCount(0);
  await expect(page.getByText('API-Schlüssel verwalten')).toHaveCount(0);
  await expect(page.getByText('Secret / Zugangsdaten verwalten')).toHaveCount(0);
  await checkPage(page, 'Medien-KI & MCP (Editor)');
});
