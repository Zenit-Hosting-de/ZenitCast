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
  await expect(gallery.getByText('Wird mitgesendet', { exact: true })).toBeVisible();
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

test('Medien-Studio: reorder, retry failed asset, missing alt-text warning and a11y', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  state.media.push(
    {
      id: 'media-1',
      draftId: 'draft-1',
      kind: 'image',
      status: 'ready',
      source: 'ai',
      provider: 'openai',
      model: 'gpt-image-2.6-sunburst',
      altText: '',
      mimeType: 'image/png',
      sizeBytes: 2048,
      width: 1024,
      height: 1024,
      selected: true,
      sortOrder: 0,
      createdAt: '2026-12-07T09:00:00Z',
      updatedAt: '2026-12-07T09:00:00Z',
    },
    {
      id: 'media-2',
      draftId: 'draft-1',
      kind: 'video',
      status: 'failed',
      source: 'ai',
      provider: 'gemini',
      model: 'veo-3.1-generate-preview',
      prompt: 'Ruhige Studio-Kamerafahrt',
      negativePrompt: 'unscharf',
      aspectRatio: '9:16',
      altText: 'Fehlgeschlagenes Video',
      sizeBytes: 0,
      selected: false,
      sortOrder: 1,
      error: 'Zeitüberschreitung beim Anbieter',
      createdAt: '2026-12-07T09:01:00Z',
      updatedAt: '2026-12-07T09:01:00Z',
    },
  );

  await page.goto('/review/draft-1');
  const gallery = page.locator('section', {
    has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
  });
  await expect(gallery.getByText('1 ausgewählt für Post')).toBeVisible();
  await expect(gallery.getByText('Wird mitgesendet', { exact: true })).toBeVisible();
  await expect(gallery.getByText('Alt-Text fehlt')).toBeVisible();

  // Reorder: move first card down
  await gallery.getByRole('button', { name: /Bild media-1 nach unten verschieben/ }).click();
  await expect.poll(() => state.media.find((m) => m.id === 'media-1')?.sortOrder).toBe(1);
  await expect.poll(() => state.media.find((m) => m.id === 'media-2')?.sortOrder).toBe(0);

  // Retry failed asset prefills Video form and focuses prompt
  await gallery.getByRole('button', { name: 'Erneut versuchen' }).click();
  await expect(page.getByLabel('Prompt', { exact: true })).toHaveValue('Ruhige Studio-Kamerafahrt');
  await expect(page.getByLabel('Prompt', { exact: true })).toBeFocused();
  await expect(page.getByLabel('Negativ-Prompt (optional)')).toHaveValue('unscharf');

  await checkPage(page, 'Medien-Studio Reorder & Retry');
});

test('Medien-KI & MCP: ADMIN manages providers and probes MCP server; EDITOR is read-only', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/media-ai');
  await expect(page.getByRole('heading', { level: 1, name: 'Medien-KI & MCP' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'OpenAI Media' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Studio MCP' })).toBeVisible();
  await expect(page.getByText('generate_poster')).toBeVisible();
  await expect(
    page.getByRole('heading', { level: 2, name: 'Live-Status & Generierungs-Logs' }),
  ).toBeVisible();
  await expect(page.getByRole('switch', { name: /Anbieter aktiv/ }).first()).toBeVisible();
  await checkPage(page, 'Medien-KI & MCP (Admin)');

  await page.getByRole('button', { name: /Verbindung & Tools testen/ }).click();
  await expect(page.getByText(/Studio MCP: erreichbar/)).toBeVisible();
  await checkPage(page, 'Medien-KI & MCP nach Probe (Admin)');
});

test('Medien-KI & MCP: EDITOR cannot see write-only key or probe actions', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/media-ai');
  await expect(page.getByRole('heading', { level: 1, name: 'Medien-KI & MCP' })).toBeVisible();
  await expect(page.getByRole('button', { name: /Verbindung & Tools testen/ })).toHaveCount(0);
  await expect(page.getByText('API-Schlüssel verwalten')).toHaveCount(0);
  await expect(page.getByText('Secret / Zugangsdaten verwalten')).toHaveCount(0);
  await expect(page.getByText('OAuth-Client & Vertex AI konfigurieren')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Mit Google-Konto verbinden' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: /^Verbindung testen/ })).toHaveCount(0);
  await checkPage(page, 'Medien-KI & MCP (Editor)');
});

test('Medien-KI & MCP: live logs console, status filters, and provider connection test', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'ADMIN' });
  state.media.push(
    {
      id: 'media-log-1',
      draftId: 'draft-1',
      kind: 'image',
      status: 'ready',
      source: 'ai',
      provider: 'openai',
      model: 'gpt-image-2.6-sunburst',
      altText: 'Fertiges Testbild',
      mimeType: 'image/png',
      sizeBytes: 2048,
      selected: true,
      sortOrder: 0,
      stage: 'ready',
      progressPct: 100,
      createdAt: '2026-12-07T09:00:00Z',
      updatedAt: '2026-12-07T09:00:05Z',
    },
    {
      id: 'media-log-2',
      draftId: 'draft-1',
      kind: 'video',
      status: 'failed',
      source: 'ai',
      provider: 'gemini',
      model: 'veo-3.1-generate-preview',
      altText: 'Fehlgeschlagenes Video',
      sizeBytes: 0,
      selected: false,
      sortOrder: 1,
      stage: 'failed',
      progressPct: 0,
      error: 'Anbieter-Timeout beim Rendern',
      createdAt: '2026-12-07T09:01:00Z',
      updatedAt: '2026-12-07T09:01:10Z',
    },
  );

  await page.goto('/media-ai');
  const logsSection = page.locator('section', {
    has: page.getByRole('heading', { level: 2, name: 'Live-Status & Generierungs-Logs' }),
  });
  await expect(logsSection).toBeVisible();
  await expect(
    logsSection.getByText('Anbieter-Timeout beim Rendern', { exact: true }),
  ).toBeVisible();
  await expect(logsSection.getByText(/gpt-image-2.6-sunburst/)).toBeVisible();

  // Status filters
  const failedFilter = logsSection.getByRole('button', { name: 'Fehler', exact: true });
  const allFilter = logsSection.getByRole('button', { name: 'Alle', exact: true });
  await failedFilter.click();
  await expect(failedFilter).toHaveAttribute('aria-pressed', 'true');
  await expect(
    logsSection.getByText('Anbieter-Timeout beim Rendern', { exact: true }),
  ).toBeVisible();
  await expect(logsSection.getByText(/gpt-image-2.6-sunburst/)).toHaveCount(0);
  await allFilter.click();
  await expect(logsSection.getByText(/gpt-image-2.6-sunburst/)).toBeVisible();

  // Provider connection test button (ADMIN)
  const providersSection = page.locator('section', {
    has: page.getByRole('heading', { level: 2, name: 'Direkt-Provider' }),
  });
  await providersSection
    .getByRole('button', { name: /Verbindung testen/ })
    .first()
    .click();
  await expect
    .poll(() =>
      state.requests.some(
        (r) => r.method === 'POST' && /^\/media\/providers\/[^/]+\/test$/.test(r.path),
      ),
    )
    .toBe(true);
  await expect(providersSection.getByText('Verbindungstest: OK')).toBeVisible();

  await checkPage(page, 'Medien-KI & MCP mit Live-Logs');
});

test('Medien-KI & MCP: ADMIN manages Google Flow single-account OAuth status and MediaStudio 1-click flow', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/media-ai?google=connected');
  await expect(
    page.getByText('Google-Konto erfolgreich verbunden (Nano Banana & Veo aktiv).'),
  ).toBeVisible();
  await expect(
    page.getByRole('heading', { level: 2, name: /Google Flow \(Veo & Nano Banana\)/ }),
  ).toBeVisible();
  await expect(page.getByText('Verbunden (OAuth)')).toBeVisible();
  await expect(page.getByText('Zenit Flow (flow@example.org)')).toBeVisible();
  await checkPage(page, 'Google Flow auf Medien-KI & MCP');

  await page.goto('/review/draft-1');
  await page.getByRole('tab', { name: 'Reel & Flow (2-Stufen)' }).click();
  await expect(page.getByText('Google Flow bereit (Verbunden via OAuth)')).toBeVisible();
  const veoAudioSwitch = page.getByRole('switch', { name: 'Veo-3-Audio erzeugen (optional)' });
  await expect(veoAudioSwitch).toBeChecked();

  await page.getByLabel('Keyframe-Bild-Prompt (Nano Banana)').fill('Helles Editorial-Studio');
  await page.getByLabel('Video-Bewegungs-Prompt (Veo)').fill('Langsame Kamerafahrt nach vorne');
  await page.getByLabel('Alt-Text', { exact: true }).fill('Studio-Keyframe und Clip');
  await page.getByRole('button', { name: 'Google Flow starten (Nano Banana → Veo)' }).click();
  await expect(
    page.getByText('Google Flow gestartet (Keyframe & Video werden erstellt)'),
  ).toBeVisible();
  expect(state.media.map((m) => m.kind)).toEqual(['image', 'video']);
  const flowReq = state.requests.find(
    (r) => r.method === 'POST' && r.path === '/drafts/draft-1/media/google-flow',
  );
  expect(flowReq?.body).toMatchObject({
    imagePrompt: 'Helles Editorial-Studio',
    videoPrompt: 'Langsame Kamerafahrt nach vorne',
    altText: 'Studio-Keyframe und Clip',
  });
  await checkPage(page, 'Medien-Studio Google Flow Tab');
});

test('Medien-Studio: auto-selects first ready asset and toggles Wird mitgesendet / Nicht ausgewählt badges', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });

  // Local override simulating backend auto-select: only the first ready asset is selected automatically.
  await page.route(/\/api\/drafts\/draft-1\/media\/generate$/, async (route) => {
    const body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
    const id = `media-${state.media.length + 1}`;
    const hasSelectedReady = state.media.some(
      (m) => m.draftId === 'draft-1' && m.status === 'ready' && m.selected,
    );
    const ts = `2026-12-07T09:0${state.media.length}:00Z`;
    const asset = {
      id,
      draftId: 'draft-1',
      kind: (body['kind'] as 'image' | 'video' | 'audio') ?? 'image',
      status: 'ready' as const,
      source: 'ai' as const,
      provider: body['provider'] ? String(body['provider']) : 'openai',
      model: body['model'] ? String(body['model']) : 'gpt-image-2.6-sunburst',
      prompt: body['prompt'] ? String(body['prompt']) : undefined,
      altText: body['altText'] ? String(body['altText']) : '',
      aspectRatio: body['aspectRatio'] ? String(body['aspectRatio']) : undefined,
      mimeType: 'image/png',
      sizeBytes: 4096,
      width: 1280,
      height: 720,
      selected: !hasSelectedReady,
      sortOrder: state.media.length,
      jobId: `job-${id}`,
      createdAt: ts,
      updatedAt: ts,
    };
    state.media.push(asset);
    await route.fulfill({
      status: 202,
      contentType: 'application/json',
      body: JSON.stringify({ asset, jobId: asset.jobId }),
    });
  });

  await page.goto('/review/draft-1');
  const gallery = page.locator('section', {
    has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
  });
  await expect(gallery.getByText('0 ausgewählt', { exact: true })).toBeVisible();
  await expect(
    gallery.getByText(
      /Das erste fertige Medium wird für die Veröffentlichung automatisch ausgewählt/,
    ),
  ).toBeVisible();

  // First generated image is auto-selected
  await page.getByLabel('Prompt', { exact: true }).fill('Erstes Key-Visual für Zeitslots');
  await page.locator('#ms-alt').fill('Erstes Bild');
  await page.getByRole('button', { name: 'Bild erzeugen' }).click();

  const card1 = gallery.getByRole('article', { name: 'Bild: Erstes Bild' });
  await expect(card1).toBeVisible();
  await expect(card1.getByText('Wird mitgesendet', { exact: true })).toBeVisible();
  await expect(card1.getByText('Nicht ausgewählt', { exact: true })).toHaveCount(0);
  await expect(card1).toHaveClass(/ms-card--selected/);
  await expect(gallery.getByText('1 ausgewählt für Post')).toBeVisible();
  const checkbox1 = card1.getByRole('checkbox', { name: 'Für Post verwenden: Bild Erstes Bild' });
  await expect(checkbox1).toBeChecked();

  // Second generated image stays unselected by default
  await page.getByLabel('Prompt', { exact: true }).fill('Zweites Key-Visual für Zeitslots');
  await page.locator('#ms-alt').fill('Zweites Bild');
  await page.getByRole('button', { name: 'Bild erzeugen' }).click();

  const card2 = gallery.getByRole('article', { name: 'Bild: Zweites Bild' });
  await expect(card2).toBeVisible();
  await expect(card2.getByText('Nicht ausgewählt', { exact: true })).toBeVisible();
  await expect(card2.getByText('Wird mitgesendet', { exact: true })).toHaveCount(0);
  await expect(card2).not.toHaveClass(/ms-card--selected/);
  await expect(gallery.getByText('1 ausgewählt für Post')).toBeVisible();
  const checkbox2 = card2.getByRole('checkbox', { name: 'Für Post verwenden: Bild Zweites Bild' });
  await expect(checkbox2).not.toBeChecked();

  await checkPage(page, 'Medien-Studio Auswahl-Badges (gemischt)');

  // Toggle second image ON -> Wird mitgesendet
  await checkbox2.click();
  await expect(card2.getByText('Wird mitgesendet', { exact: true })).toBeVisible();
  await expect(card2.getByText('Nicht ausgewählt', { exact: true })).toHaveCount(0);
  await expect(card2).toHaveClass(/ms-card--selected/);
  await expect(gallery.getByText('2 ausgewählt für Post')).toBeVisible();
  await expect(gallery.locator('.ms-selection-announcement')).toContainText(
    'Bild „Zweites Bild“ für Post ausgewählt.',
  );
  expect(state.media.find((m) => m.id === 'media-2')?.selected).toBe(true);

  // Toggle first image OFF -> Nicht ausgewählt
  await checkbox1.click();
  await expect(card1.getByText('Nicht ausgewählt', { exact: true })).toBeVisible();
  await expect(card1.getByText('Wird mitgesendet', { exact: true })).toHaveCount(0);
  await expect(card1).not.toHaveClass(/ms-card--selected/);
  await expect(gallery.getByText('1 ausgewählt für Post')).toBeVisible();
  await expect(gallery.locator('.ms-selection-announcement')).toContainText(
    'Bild „Erstes Bild“ für Post abgewählt.',
  );
  expect(state.media.find((m) => m.id === 'media-1')?.selected).toBe(false);

  // Toggle second image OFF -> 0 ausgewählt
  await checkbox2.click();
  await expect(gallery.getByText('0 ausgewählt', { exact: true })).toBeVisible();
  await expect(gallery.getByText('Wird mitgesendet', { exact: true })).toHaveCount(0);
  await expect(gallery.getByText('Nicht ausgewählt', { exact: true })).toHaveCount(2);
  expect(state.requests.some((r) => r.method === 'PATCH' && r.path === '/media/media-1')).toBe(
    true,
  );
  expect(state.requests.some((r) => r.method === 'PATCH' && r.path === '/media/media-2')).toBe(
    true,
  );
});

test('Medien-Studio: broken image HTTP 404 renders graceful fallback in gallery and Image-to-Video', async ({
  page,
  api,
}) => {
  const pageErrors: Error[] = [];
  page.on('pageerror', (err) => pageErrors.push(err));

  const state = await api({ loggedIn: true });
  state.media.push(
    {
      id: 'media-ok',
      draftId: 'draft-1',
      kind: 'image',
      status: 'ready',
      source: 'ai',
      provider: 'openai',
      model: 'gpt-image-2.6-sunburst',
      altText: 'Intaktes Bild',
      mimeType: 'image/png',
      sizeBytes: 2048,
      width: 1024,
      height: 1024,
      selected: true,
      sortOrder: 0,
      createdAt: '2026-12-07T09:00:00Z',
      updatedAt: '2026-12-07T09:00:00Z',
    },
    {
      id: 'media-missing',
      draftId: 'draft-1',
      kind: 'image',
      status: 'ready',
      source: 'ai',
      provider: 'openai',
      model: 'gpt-image-2.6-sunburst',
      altText: 'Fehlendes Bild',
      mimeType: 'image/png',
      sizeBytes: 2048,
      width: 1024,
      height: 1024,
      selected: false,
      sortOrder: 1,
      createdAt: '2026-12-07T09:01:00Z',
      updatedAt: '2026-12-07T09:01:00Z',
    },
  );

  let failMissing = true;
  await page.route(/\/api\/media\/media-missing$/, async (route) => {
    if (route.request().method() === 'GET' && failMissing) {
      await route.fulfill({
        status: 404,
        contentType: 'application/json',
        body: JSON.stringify({ error: { code: 'not_found', message: 'Datei fehlt' } }),
      });
      return;
    }
    await route.fallback();
  });

  await page.goto('/review/draft-1');
  const gallery = page.locator('section', {
    has: page.getByRole('heading', { level: 3, name: 'Medien-Galerie' }),
  });

  const okCard = gallery.getByRole('article', { name: 'Bild: Intaktes Bild' });
  const brokenCard = gallery.getByRole('article', { name: 'Bild: Fehlendes Bild' });
  await expect(okCard).toBeVisible();
  await expect(brokenCard).toBeVisible();

  // Scroll into view so loading="lazy" triggers both image requests on mobile viewports too.
  await okCard.scrollIntoViewIfNeeded();
  await expect(okCard.locator('img')).toBeVisible();
  await expect
    .poll(() => okCard.locator('img').evaluate((el: HTMLImageElement) => el.naturalWidth))
    .toBeGreaterThan(0);

  await brokenCard.scrollIntoViewIfNeeded();
  const brokenFallback = brokenCard.locator('.ms-broken-image');
  await expect(brokenFallback).toBeVisible();
  await expect(brokenFallback).toHaveAttribute('role', 'img');
  await expect(brokenFallback).toHaveAttribute('aria-label', 'Bilddatei nicht mehr verfügbar');
  await expect(brokenFallback.getByText('Bilddatei nicht mehr verfügbar')).toBeVisible();
  await expect(brokenCard.locator('img')).toHaveCount(0);

  await checkPage(page, 'Medien-Studio Broken-Image-Fallback (Galerie)');

  // Image-to-Video handoff uses the graceful thumbnail fallback instead of a broken <img>.
  await brokenCard.getByRole('button', { name: 'Aus Bild animieren (Image-to-Video)' }).click();
  await expect(page.getByText('Ausgangsbild:')).toBeVisible();
  const thumbFallback = page.locator('.ms-source-thumb-fallback');
  await expect(thumbFallback).toBeVisible();
  await expect(thumbFallback).toHaveAttribute('role', 'img');
  await expect(thumbFallback).toHaveAttribute('aria-label', 'Bilddatei nicht mehr verfügbar');
  await expect(page.locator('.ms-source-thumb')).toHaveCount(0);

  await checkPage(page, 'Medien-Studio Broken-Image-Fallback (Image-to-Video)');

  // Recovery: once the asset is available again, clicking Aktualisieren clears failedImageIds.
  failMissing = false;
  await gallery.getByRole('button', { name: 'Aktualisieren' }).click();
  await brokenCard.scrollIntoViewIfNeeded();
  await expect(brokenCard.locator('.ms-broken-image')).toHaveCount(0);
  await expect(brokenCard.locator('img')).toBeVisible();
  await expect
    .poll(() => brokenCard.locator('img').evaluate((el: HTMLImageElement) => el.naturalWidth))
    .toBeGreaterThan(0);

  expect(pageErrors).toEqual([]);
});

test('Medien-KI & MCP / Medien-Studio: Antigravity (agy CLI) provider card, test and image generation', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/media-ai');

  const antigravityCard = page.locator('z-panel', {
    has: page.getByRole('heading', { level: 3, name: 'Antigravity (agy CLI)' }),
  });
  await expect(antigravityCard).toBeVisible();
  await expect(antigravityCard.getByText('CLI bereit')).toBeVisible();
  await expect(antigravityCard.getByText('API-Schlüssel verwalten')).toHaveCount(0);

  const llmLink = antigravityCard.getByRole('link', { name: 'CLI auf LLM-Seite verwalten' });
  await expect(llmLink).toBeVisible();
  await expect(llmLink).toHaveAttribute('href', '/llm');

  await antigravityCard.getByRole('button', { name: /Verbindung testen/ }).click();
  await expect
    .poll(() =>
      state.requests.some(
        (r) => r.method === 'POST' && r.path === '/media/providers/antigravity/test',
      ),
    )
    .toBe(true);
  await expect(antigravityCard.getByText('Verbindungstest: OK')).toBeVisible();

  await page.goto('/review/draft-1');
  await expect(page.getByRole('heading', { level: 2, name: 'Medien-Studio' })).toBeVisible();
  await page.locator('#ms-target').selectOption('provider:antigravity');
  await expect(page.locator('#ms-target')).toHaveValue('provider:antigravity');
  await page.getByLabel('Prompt', { exact: true }).fill('Minimalistisches Editorial-Poster');
  await page.getByLabel('Alt-Text', { exact: true }).fill('Antigravity Testbild');
  await page.getByRole('button', { name: 'Bild erzeugen' }).click();
  await expect(page.getByText('Medienerzeugung gestartet')).toBeVisible();

  const genReq = state.requests.find(
    (r) => r.method === 'POST' && r.path === '/drafts/draft-1/media/generate',
  );
  expect(genReq?.body).toMatchObject({ provider: 'antigravity', kind: 'image' });
  expect(state.media[0]?.provider).toBe('antigravity');
});

test('Medien-Studio: Reel & Flow (2-Stufen) supports Antigravity keyframe provider and 9:16 Reel-Mode', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'ADMIN' });
  await page.goto('/review/draft-1');
  await expect(page.getByRole('heading', { level: 2, name: 'Medien-Studio' })).toBeVisible();

  await page.getByRole('tab', { name: 'Reel & Flow (2-Stufen)' }).click();
  await page.locator('#ms-flow-keyframe-provider').selectOption('antigravity');
  await expect(page.locator('#ms-flow-keyframe-provider')).toHaveValue('antigravity');

  const reelSwitch = page.getByRole('switch', { name: /Reel-Mod/i });
  if (!(await reelSwitch.isChecked())) {
    await reelSwitch.click();
  }
  await expect(reelSwitch).toBeChecked();
  await expect(page.locator('#ms-flow-aspect')).toHaveValue('9:16');

  await page.locator('#ms-flow-image-prompt').fill('Photorealistische Studio-Szene im Hochformat');
  await page.locator('#ms-flow-video-prompt').fill('Sanfte vertikale Kamerafahrt');
  await page.locator('#ms-flow-alt').fill('Reel Keyframe und Clip mit Antigravity');
  await page.getByRole('button', { name: /Flow starten|Reel.*starten/i }).click();

  await expect
    .poll(() =>
      state.requests.some(
        (r) => r.method === 'POST' && r.path === '/drafts/draft-1/media/google-flow',
      ),
    )
    .toBe(true);
  const flowReq = state.requests.find(
    (r) => r.method === 'POST' && r.path === '/drafts/draft-1/media/google-flow',
  );
  expect(flowReq?.body).toMatchObject({
    keyframeProvider: 'antigravity',
    reelMode: true,
    imagePrompt: 'Photorealistische Studio-Szene im Hochformat',
    videoPrompt: 'Sanfte vertikale Kamerafahrt',
    altText: 'Reel Keyframe und Clip mit Antigravity',
  });
  expect(state.media[0]?.provider).toBe('antigravity');
  expect(state.media[0]?.aspectRatio).toBe('9:16');
  expect(state.media[1]?.aspectRatio).toBe('9:16');
});
