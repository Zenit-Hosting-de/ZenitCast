import type { Download } from '@playwright/test';
import { checkPage, expect, test } from './fixtures';

async function readDownload(download: Download): Promise<string> {
  const stream = await download.createReadStream();
  if (!stream) {
    throw new Error('Download stream unavailable');
  }
  const chunks: Buffer[] = [];
  for await (const chunk of stream) {
    chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk));
  }
  return Buffer.concat(chunks).toString('utf8');
}

const TRANSPARENT_PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
  'base64',
);

const NOW = '2026-12-07T09:00:00Z';

test('Command Palette: Ctrl+K opens, filters German keywords, navigates via Enter and restores focus on Escape', async ({
  page,
  api,
}) => {
  // Verify ADMIN destinations first (including admin-only entries).
  await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/');
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

  const brandLink = page.getByRole('link', { name: 'ZenitCast' });
  await brandLink.focus();
  await expect(brandLink).toBeFocused();

  await page.keyboard.press('Control+k');
  const palette = page.getByTestId('command-palette');
  await expect(palette).toBeVisible();
  await expect(palette).toHaveAttribute('role', 'dialog');
  await expect(palette).toHaveAttribute('aria-modal', 'true');

  const input = palette.locator('#cp-input');
  await expect(input).toBeFocused();
  const listbox = palette.getByRole('listbox', { name: 'Navigationsziele' });
  await expect(listbox.locator('[data-command-id="admin-discord-bot"]')).toBeVisible();
  await expect(listbox.locator('[data-command-id="admin-audit"]')).toBeVisible();
  await checkPage(page, 'Command Palette (Admin)');

  // Filter by keyword "discord" -> shows Discord-related destinations.
  await input.fill('discord');
  await expect(listbox.locator('[data-command-id="review"]')).toBeVisible();
  await expect(listbox.locator('[data-command-id="accounts"]')).toBeVisible();
  await expect(listbox.locator('[data-command-id="admin-discord-bot"]')).toBeVisible();
  await expect(listbox.locator('[data-command-id="sources"]')).toHaveCount(0);

  // Escape closes the palette and restores focus to the trigger element.
  await page.keyboard.press('Escape');
  await expect(palette).toBeHidden();
  await expect(brandLink).toBeFocused();

  // Re-open, filter by "plan" and navigate to /schedule via Enter.
  await page.keyboard.press('Control+k');
  await expect(palette).toBeVisible();
  await input.fill('plan');
  const scheduleOpt = listbox.locator('[data-command-id="schedule"]');
  await expect(scheduleOpt).toBeVisible();
  await expect(scheduleOpt).toHaveAttribute('aria-selected', 'true');
  await input.press('Enter');
  await expect(palette).toBeHidden();
  await expect(page).toHaveURL(/\/schedule$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Termine' })).toBeVisible();
});

test('Command Palette: EDITOR does not see admin-only destinations', async ({ page, api }) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/');
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

  await page.keyboard.press('Control+k');
  const palette = page.getByTestId('command-palette');
  await expect(palette).toBeVisible();
  const listbox = palette.getByRole('listbox', { name: 'Navigationsziele' });
  await expect(listbox.locator('[data-command-id="ideas"]')).toBeVisible();
  await expect(listbox.locator('[data-command-id="review"]')).toBeVisible();
  await expect(listbox.locator('[data-command-id="admin-discord-bot"]')).toHaveCount(0);
  await expect(listbox.locator('[data-command-id="admin-users"]')).toHaveCount(0);
  await expect(listbox.locator('[data-command-id="admin-audit"]')).toHaveCount(0);
  await expect(listbox.locator('[data-command-id="admin-transfer"]')).toHaveCount(0);

  await palette.locator('#cp-input').fill('discord');
  await expect(listbox.locator('[data-command-id="accounts"]')).toBeVisible();
  await expect(listbox.locator('[data-command-id="admin-discord-bot"]')).toHaveCount(0);
  await checkPage(page, 'Command Palette (Editor)');

  await page.keyboard.press('Escape');
  await expect(palette).toBeHidden();
});

test('Platform Preview & Copy: Mastodon draft renders app-platform-preview, unselected-media warning and copies text', async ({
  page,
  api,
}) => {
  await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
  await api({ loggedIn: true, role: 'EDITOR' });

  const mediaId = 'media-mastodon-unsel';
  const asset = {
    id: mediaId,
    draftId: 'draft-1',
    kind: 'image' as const,
    status: 'ready' as const,
    source: 'upload' as const,
    altText: 'Zeitslots Vorschaugrafik',
    mimeType: 'image/png',
    sizeBytes: 2048,
    width: 1200,
    height: 675,
    selected: false,
    sortOrder: 0,
    createdAt: NOW,
    updatedAt: NOW,
  };

  await page.route('**/api/drafts/draft-1/media', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ items: [asset] }),
      });
      return;
    }
    await route.fallback();
  });

  await page.route(`**/api/media/${mediaId}`, async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'image/png',
        body: TRANSPARENT_PNG,
      });
      return;
    }
    await route.fallback();
  });

  await page.goto('/review/draft-1');
  await expect(
    page.getByRole('heading', { level: 1, name: 'Neue Funktion: Zeitslots' }),
  ).toBeVisible();

  const preview = page.locator('app-platform-preview');
  await expect(preview).toBeVisible();
  await expect(preview.getByTestId('platform-header')).toContainText('Mastodon');
  await expect(preview.getByTestId('platform-text')).toContainText(
    'Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.',
  );
  await expect(preview.getByTestId('platform-hashtags')).toContainText('#zenitcast');
  await expect(preview.getByTestId('platform-link-card')).toBeVisible();

  const warning = preview.getByTestId('platform-unselected-media-warning');
  await expect(warning).toBeVisible();
  await expect(warning).toContainText('Medien noch nicht ausgewählt');
  await checkPage(page, 'Multi-Platform Preview mit Medienwarnung');

  // 1-click copy writes draft text and triggers toast + polite live region feedback.
  const copyBtn = page.getByTestId('copy-text-btn');
  await expect(copyBtn).toHaveText(/Text kopieren/);
  await copyBtn.click();
  await expect(page.locator('z-toast-outlet').getByText('Text kopiert.')).toBeVisible();
  await expect(page.getByTestId('action-status')).toHaveText('Text kopiert.');
  const copied = await page.evaluate(() => navigator.clipboard.readText());
  expect(copied).toContain('Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.');
  expect(copied).toContain('#zenitcast');
});

test('Review Bulk Approve: REVIEWER selects multiple IN_REVIEW drafts, posts payload and handles partial failure', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'REVIEWER' });

  let approvedSet = false;
  let capturedPayload: unknown = null;

  const makeDraft = (id: string, platform: string, title: string, excerpt: string) => ({
    id,
    postId: `post-${id}`,
    platform,
    variantNo: 1,
    adapter: 'claude',
    status: 'IN_REVIEW',
    version: 1,
    selected: true,
    excerpt,
    warningCount: 0,
    updatedAt: NOW,
    ideaId: `idea-${id}`,
    ideaTitle: title,
  });

  const initialDrafts = [
    makeDraft('draft-bulk-1', 'mastodon', 'Release Zeitslots', 'Automatische Planung für Teams.'),
    makeDraft('draft-bulk-2', 'bluesky', 'Bluesky Tipps', 'Kurze Beiträge mit Mehrwert.'),
    makeDraft('draft-bulk-3', 'x', 'X Ankündigung', 'Version veraltet beim Speichern.'),
  ];

  await page.route(/\/api\/drafts(\?.*)?$/, async (route) => {
    if (route.request().method() !== 'GET') {
      await route.fallback();
      return;
    }
    const items = approvedSet ? [initialDrafts[2]] : initialDrafts;
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ items, hasMore: false }),
    });
  });

  await page.route(/\/api\/drafts\/bulk-approve$/, async (route) => {
    capturedPayload = route.request().postDataJSON();
    approvedSet = true;
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        approved: ['draft-bulk-1', 'draft-bulk-2'],
        failed: [
          {
            id: 'draft-bulk-3',
            code: 'invalid_transition',
            message: 'Entwurf wurde inzwischen geändert.',
          },
        ],
      }),
    });
  });

  await page.goto('/review');
  await expect(page.getByRole('heading', { level: 1, name: 'Freigabe' })).toBeVisible();

  const cb1 = page.getByRole('checkbox', {
    name: 'Release Zeitslots (Mastodon, Variante 1) auswählen',
  });
  const cb2 = page.getByRole('checkbox', { name: 'Bluesky Tipps (Bluesky, Variante 1) auswählen' });
  const cb3 = page.getByRole('checkbox', { name: 'X Ankündigung (X, Variante 1) auswählen' });
  await cb1.check();
  await cb2.check();
  await cb3.check();

  await expect(page.getByText('3 ausgewählt')).toBeVisible();
  await checkPage(page, 'Freigabe-Liste mit Bulk-Auswahl');

  await page.getByRole('button', { name: 'Ausgewählte freigeben' }).click();

  const alert = page
    .getByRole('alert')
    .filter({ hasText: '2 Entwürfe freigegeben, 1 Entwurf konnte nicht freigegeben werden.' });
  await expect(alert).toBeVisible();
  await expect(alert).toContainText('Entwurf wurde inzwischen geändert.');
  await expect
    .poll(() => capturedPayload)
    .toEqual({
      ids: ['draft-bulk-1', 'draft-bulk-2', 'draft-bulk-3'],
      versions: { 'draft-bulk-1': 1, 'draft-bulk-2': 1, 'draft-bulk-3': 1 },
    });

  // Only the failed draft remains listed and stays checked for retry.
  await expect(page.getByRole('link', { name: /Release Zeitslots/ })).toHaveCount(0);
  await expect(page.getByRole('link', { name: /X Ankündigung/ })).toBeVisible();
  await expect(cb3).toBeChecked();
  await checkPage(page, 'Freigabe-Liste nach Teil-Fehler bei Bulk-Freigabe');
});

test('Ideas Bulk Discard: EDITOR selects multiple NEW ideas and posts bulk-discard payload', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });

  let capturedPayload: unknown = null;
  let ideas = [
    {
      id: 'idea-b-1',
      title: 'Zeitslots Blogserie',
      angle: 'Praxisbeispiele für Agenturen',
      notes: '',
      status: 'NEW',
      origin: 'LLM',
      createdBy: 'system',
      createdAt: NOW,
    },
    {
      id: 'idea-b-2',
      title: 'Podcast Ankündigung',
      angle: 'Folge 12 zu Automatisierung',
      notes: '',
      status: 'NEW',
      origin: 'MANUAL',
      createdBy: 'editor',
      createdAt: NOW,
    },
    {
      id: 'idea-b-3',
      title: 'Sommeraktion Rückblick',
      angle: 'Zahlen und Learnings',
      notes: '',
      status: 'NEW',
      origin: 'LLM',
      createdBy: 'system',
      createdAt: NOW,
    },
  ];

  await page.route(/\/api\/ideas(\?.*)?$/, async (route) => {
    if (route.request().method() !== 'GET') {
      await route.fallback();
      return;
    }
    const url = new URL(route.request().url());
    const status = url.searchParams.get('status') ?? 'NEW';
    const matching = ideas.filter((i) => i.status === status);
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(matching),
    });
  });

  await page.route(/\/api\/ideas\/bulk-discard$/, async (route) => {
    const body = route.request().postDataJSON() as { ids: string[] };
    capturedPayload = body;
    const discardSet = new Set(body.ids);
    ideas = ideas.map((i) => (discardSet.has(i.id) ? { ...i, status: 'DISCARDED' } : i));
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ discarded: body.ids, failed: [] }),
    });
  });

  await page.goto('/ideas');
  await expect(page.getByRole('heading', { level: 1, name: 'Ideen' })).toBeVisible();

  await page.getByRole('checkbox', { name: 'Idee auswählen: Zeitslots Blogserie' }).check();
  await page.getByRole('checkbox', { name: 'Idee auswählen: Podcast Ankündigung' }).check();

  const bulkBar = page.getByRole('region', { name: 'Massenaktionen für ausgewählte Ideen' });
  await expect(bulkBar).toContainText('2 ausgewählt');
  await checkPage(page, 'Ideen-Liste mit Bulk-Auswahl');

  await bulkBar.getByRole('button', { name: 'Ausgewählte verwerfen' }).click();

  await expect(page.locator('z-toast-outlet').getByText('2 Ideen verworfen')).toBeVisible();
  await expect.poll(() => capturedPayload).toEqual({ ids: ['idea-b-1', 'idea-b-2'] });
  await expect(page.getByRole('row', { name: /Zeitslots Blogserie/ })).toHaveCount(0);
  await expect(page.getByRole('row', { name: /Podcast Ankündigung/ })).toHaveCount(0);
  await expect(page.getByRole('row', { name: /Sommeraktion Rückblick/ })).toBeVisible();
  await checkPage(page, 'Ideen-Liste nach Bulk-Verwerfen');
});

test('Sources Health Pills & Poll All: filters by aria-pressed health pill and shows poll-all summary', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'EDITOR' });
  state.sources = [
    {
      id: 'src-p-1',
      type: 'rss',
      name: 'Zenit Blog',
      config: { url: 'https://example.org/blog.xml' },
      enabled: true,
      pollInterval: 30 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['mastodon'],
    },
    {
      id: 'src-p-2',
      type: 'status',
      name: 'Status Monitor',
      config: { url: 'https://status.example.org' },
      enabled: true,
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['discord'],
      lastError: 'HTTP 503 Service Unavailable',
    },
    {
      id: 'src-p-3',
      type: 'manual',
      name: 'Archiv Ideen',
      config: {},
      enabled: false,
      pollInterval: 0,
      autoGenerateIdeas: false,
      autoApprove: false,
      targetPlatforms: ['bluesky'],
    },
  ];

  let pollAllCalled = false;
  await page.route(/\/api\/sources\/poll-all$/, async (route) => {
    pollAllCalled = true;
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        polled: 2,
        failed: 1,
        newItems: 4,
        results: [
          { sourceId: 'src-p-1', name: 'Zenit Blog', newItems: 4 },
          {
            sourceId: 'src-p-2',
            name: 'Status Monitor',
            newItems: 0,
            error: 'HTTP 503 Service Unavailable',
          },
        ],
      }),
    });
  });

  await page.goto('/sources');
  await expect(page.getByRole('heading', { level: 1, name: 'Quellen' })).toBeVisible();

  const healthBar = page.getByRole('group', { name: 'Status-Übersicht' });
  await expect(healthBar).toBeVisible();
  const errorPill = healthBar.getByRole('button', { name: /^Fehler/ });
  const allPill = healthBar.getByRole('button', { name: /^Alle/ });
  await expect(allPill).toHaveAttribute('aria-pressed', 'true');
  await expect(errorPill).toHaveAttribute('aria-pressed', 'false');

  await errorPill.click();
  await expect(errorPill).toHaveAttribute('aria-pressed', 'true');
  await expect(allPill).toHaveAttribute('aria-pressed', 'false');
  await expect(page.getByRole('row', { name: /Status Monitor/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /Zenit Blog/ })).toHaveCount(0);
  await checkPage(page, 'Quellen Health-Pill Fehler');

  await allPill.click();
  await expect(page.getByRole('row', { name: /Zenit Blog/ })).toBeVisible();

  await page.getByRole('button', { name: 'Alle abrufen' }).click();
  await expect(page.getByText('Abruf teilweise fehlgeschlagen')).toBeVisible();
  await expect(
    page.getByText('2 Quellen abgerufen, 1 fehlgeschlagen (4 neue Einträge).').first(),
  ).toBeVisible();
  await expect.poll(() => pollAllCalled).toBe(true);
  await checkPage(page, 'Quellen nach Alle abrufen');
});

test('Media Lightbox & Alt-Text from Prompt: applies prompt as alt text, opens dialog and closes with Escape', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'EDITOR' });
  const mediaId = 'media-lb-1';
  const promptText = 'Helles Redaktionsstudio mit großem Kalender';
  state.media.push({
    id: mediaId,
    draftId: 'draft-1',
    kind: 'image',
    status: 'ready',
    source: 'ai',
    provider: 'openai',
    model: 'gpt-image-2.6-sunburst',
    prompt: promptText,
    altText: '',
    mimeType: 'image/png',
    sizeBytes: 4096,
    width: 1280,
    height: 720,
    selected: true,
    sortOrder: 0,
    createdAt: NOW,
    updatedAt: NOW,
  });

  await page.route(`**/api/media/${mediaId}`, async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'image/png',
        body: TRANSPARENT_PNG,
      });
      return;
    }
    await route.fallback();
  });

  await page.goto('/review/draft-1');
  const gallery = page.locator('section', {
    has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
  });
  const card = gallery.locator('.ms-card').first();
  await card.scrollIntoViewIfNeeded();
  await expect(card.locator('img')).toBeVisible();

  // Alt-Text from Prompt populates the draft alt-text field.
  await card.getByRole('button', { name: 'Alt-Text aus Prompt übernehmen' }).click();
  await expect(card.getByLabel('Alt-Text')).toHaveValue(promptText);

  // Open Lightbox via "Vergrößern" button and verify dialog + metadata.
  const zoomBtn = card.getByRole('button', { name: /vergrößern/i });
  await zoomBtn.click();

  const lightbox = page.getByTestId('ms-lightbox');
  await expect(lightbox).toBeVisible();
  await expect(lightbox).toHaveAttribute('role', 'dialog');
  await expect(lightbox).toHaveAttribute('aria-modal', 'true');
  await expect(lightbox.getByTestId('ms-lightbox-aspect')).toHaveText('16:9');
  await expect(lightbox).toContainText('1280×720 px');
  await checkPage(page, 'Medien-Studio Lightbox geöffnet');

  // Escape closes the lightbox and restores focus to the trigger button.
  await page.keyboard.press('Escape');
  await expect(lightbox).toBeHidden();
  await expect(zoomBtn).toBeFocused();
});

test('Insights Charts & Exports: renders SVG trend, format bars, heatmap, and triggers CSV and JSON downloads', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/insights');
  await expect(page.getByRole('heading', { level: 1, name: 'Insights & Autopilot' })).toBeVisible();

  const trendChart = page.getByRole('img', { name: /Tagesverlauf für Reichweite und Engagement-Rate/ });
  await expect(trendChart).toBeVisible();
  const trendPoints = page.getByRole('group', {
    name: 'Datenpunkte im Verlauf per Tastatur oder Klick prüfen',
  });
  const activePoint = trendPoints.locator('button[tabindex="0"]');
  await activePoint.focus();
  await expect(activePoint).toBeFocused();
  await page.keyboard.press('ArrowLeft');
  await expect(trendPoints.locator('button[tabindex="0"]')).toBeFocused();

  const formatChart = page.getByRole('list', {
    name: 'Format-Vergleich nach Median Engagement-Rate und Ø Reichweite',
  });
  await expect(formatChart).toBeVisible();
  await expect(formatChart).toContainText('4:5 Feed-Post');
  await expect(formatChart).not.toContainText(/NaN|Infinity/);

  const heatmap = page.getByRole('grid', {
    name: 'Wochentag mal Uhrzeit Heatmap in Europe/Berlin',
  });
  await expect(heatmap).toBeVisible();
  await expect(heatmap).not.toContainText(/NaN|Infinity/);
  const activeCell = heatmap.locator('[role="gridcell"][tabindex="0"]');
  await activeCell.focus();
  await expect(activeCell).toBeFocused();
  const heatmapDetail = page.locator('.insights-heatmap-detail');
  const initialDetail = await heatmapDetail.textContent();
  await page.keyboard.press('ArrowRight');
  await expect(heatmapDetail).not.toHaveText(initialDetail ?? '');
  await checkPage(page, 'Insights mit Trend-SVG, Format-Balken und Heatmap');

  const csvDownloadPromise = page.waitForEvent('download');
  await page.getByRole('button', { name: 'CSV exportieren' }).click();
  const csvDownload = await csvDownloadPromise;
  expect(csvDownload.suggestedFilename()).toMatch(/^insights-\d+d\.csv$/);
  const insightsCsv = await readDownload(csvDownload);
  expect(insightsCsv.startsWith('\uFEFF')).toBe(true);
  expect(insightsCsv).toContain('Sektion;Bezeichnung;Plattform;');
  expect(insightsCsv).toContain('Übersicht;');
  expect(insightsCsv).toContain('Mastodon');
  await expect(
    page.locator('z-toast-outlet').getByText('Insights als CSV exportiert.'),
  ).toBeVisible();

  const jsonDownloadPromise = page.waitForEvent('download');
  await page.getByRole('button', { name: 'JSON exportieren' }).click();
  const jsonDownload = await jsonDownloadPromise;
  expect(jsonDownload.suggestedFilename()).toMatch(/^insights-\d+d\.json$/);
  await expect(
    page.locator('z-toast-outlet').getByText('Insights als JSON exportiert.'),
  ).toBeVisible();
});

test('Audit Category Chips & Export: filters by category chip and triggers CSV and JSON downloads', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'ADMIN' });

  await page.route(/\/api\/audit(\?.*)?$/, async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        {
          id: 'aud-1',
          actor: 'admin',
          action: 'discord.review.send',
          targetType: 'draft',
          targetId: 'draft-discord',
          createdAt: '2026-12-07T09:10:00Z',
        },
        {
          id: 'aud-2',
          actor: 'reviewer',
          action: 'draft.approve',
          targetType: 'draft',
          targetId: 'draft-1',
          createdAt: '2026-12-07T09:05:00Z',
        },
        {
          id: 'aud-3',
          actor: 'admin',
          action: 'config.update',
          targetType: 'config',
          targetId: 'general',
          createdAt: '2026-12-07T09:00:00Z',
        },
        {
          id: 'aud-4',
          actor: 'admin',
          action: 'user.create',
          targetType: 'user',
          targetId: 'user-editor',
          createdAt: '2026-12-07T08:55:00Z',
        },
      ]),
    });
  });

  await page.goto('/settings');
  await page.getByRole('tab', { name: 'Audit-Log' }).click();
  await expect(page.getByText('4 Einträge geladen')).toBeVisible();

  const chipGroup = page.getByRole('group', { name: 'Nach Kategorie filtern' });
  const discordChip = chipGroup.getByRole('button', { name: /^Discord\b/ });
  const allChip = chipGroup.getByRole('button', { name: /^Alle\b/ });
  await expect(allChip).toHaveAttribute('aria-pressed', 'true');

  await discordChip.click();
  await expect(discordChip).toHaveAttribute('aria-pressed', 'true');
  await expect(allChip).toHaveAttribute('aria-pressed', 'false');
  await expect(page.getByRole('cell', { name: 'discord.review.send' })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'draft.approve' })).toHaveCount(0);
  await checkPage(page, 'Audit-Log gefiltert nach Discord');

  const csvPromise = page.waitForEvent('download');
  await page.getByRole('button', { name: 'CSV exportieren' }).click();
  const csvDownload = await csvPromise;
  expect(csvDownload.suggestedFilename()).toMatch(/^zenitcast-audit-\d{4}-\d{2}-\d{2}\.csv$/);
  const auditCsv = await readDownload(csvDownload);
  expect(
    auditCsv.startsWith('\uFEFFid,createdAt,actor,action,targetType,targetId,details\r\n'),
  ).toBe(true);
  expect(auditCsv).toContain('discord.review.send');
  expect(auditCsv).not.toContain('draft.approve');
  await expect(
    page.locator('z-toast-outlet').getByText('1 Eintrag als CSV exportiert.'),
  ).toBeVisible();

  const jsonPromise = page.waitForEvent('download');
  await page.getByRole('button', { name: 'JSON exportieren' }).click();
  const jsonDownload = await jsonPromise;
  expect(jsonDownload.suggestedFilename()).toMatch(/^zenitcast-audit-\d{4}-\d{2}-\d{2}\.json$/);
  const auditJson = JSON.parse(await readDownload(jsonDownload)) as {
    id: string;
    action: string;
  }[];
  expect(auditJson).toHaveLength(1);
  expect(auditJson[0]).toMatchObject({ id: 'aud-1', action: 'discord.review.send' });
  await expect(
    page.locator('z-toast-outlet').getByText('1 Eintrag als JSON exportiert.'),
  ).toBeVisible();

  await allChip.click();
  await expect(page.getByRole('cell', { name: 'draft.approve' })).toBeVisible();
});
