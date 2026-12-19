import { checkPage, expect, test } from './fixtures';

test('Quellen: a status page source is created and edited from its schema', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/sources');
  await page.getByRole('button', { name: 'Quelle anlegen' }).first().click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByLabel('Typ').locator('option')).toHaveText([
    'Changelog / Releases',
    'Kontext-Feed (JSON)',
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
  await expect(dialog.getByText('Fülle „Adresse der Statusseite“ aus.')).toBeVisible();
  await expect(dialog.getByText('Höchstens 200.')).toBeVisible();
  expect(state.requests.filter((r) => r.path === '/sources')).toEqual([]);

  await dialog.getByLabel('Adresse der Statusseite').fill('https://status.example.com');
  await dialog.getByLabel('Höchstens neue Einträge pro Abruf (optional)').fill('50');
  await dialog.getByLabel('Mindest-Schweregrad (optional)').selectOption('major');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Quelle Status Zenit gespeichert')).toBeVisible();
  const created = state.requests.find((r) => r.method === 'POST' && r.path === '/sources')
    ?.body as Record<string, unknown>;
  expect(created['type']).toBe('status');
  expect(created['config']).toEqual({
    url: 'https://status.example.com',
    minImpact: 'major',
    maxItems: 50,
  });
  await expect(page.getByRole('row', { name: /Status Zenit Statusseite/ })).toBeVisible();

  // Editing keeps the type and prefills the config.
  await page.getByRole('button', { name: 'Weitere Aktionen für Status Zenit' }).click();
  await page.getByRole('menuitem', { name: 'Quelle bearbeiten' }).click();
  await expect(dialog.getByLabel('Typ')).toBeDisabled();
  await expect(dialog.getByLabel('Adresse der Statusseite')).toHaveValue(
    'https://status.example.com',
  );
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

test('Quellen: changelog shows all fields and leaves if/then/else to the server', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/sources');
  await page.getByRole('button', { name: 'Quelle anlegen' }).first().click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Typ').selectOption('changelog');
  await expect(dialog.getByLabel('Feed-Adresse (optional)')).toBeVisible();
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

test('Quellen: row actions stay compact and work from the menu', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  state.sources = [
    {
      id: 'src-1',
      type: 'rss',
      name: 'Zenit Blog mit einem ziemlich langen Namen',
      config: { url: 'https://example.org/feed.xml' },
      enabled: true,
      pollInterval: 0,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['mastodon', 'bluesky', 'linkedin'],
    },
  ];
  await page.goto('/sources');
  const name = 'Zenit Blog mit einem ziemlich langen Namen';
  const poll = page.getByRole('button', { name: `Quelle ${name} jetzt abrufen` });
  const more = page.getByRole('button', { name: `Weitere Aktionen für ${name}` });
  await expect(poll).toBeVisible();
  await expect(more).toBeVisible();
  // Both icon buttons sit on one line and stay small, also at 375px.
  const a = (await poll.boundingBox())!;
  const b = (await more.boundingBox())!;
  expect(Math.abs(a.y - b.y)).toBeLessThan(1);
  expect(b.x + b.width - a.x).toBeLessThan(100);
  await checkPage(page, 'Quellen mit Zeilenaktionen');

  await poll.click();
  await expect(page.getByText(`3 neue Einträge aus ${name}`).first()).toBeVisible();
  expect(state.requests.some((r) => r.method === 'POST' && r.path === '/sources/src-1/poll')).toBe(
    true,
  );

  await more.click();
  const menu = page.getByRole('menu');
  await expect(menu.getByRole('menuitem')).toHaveCount(2);
  await expect(menu.getByRole('menuitem', { name: 'Quelle bearbeiten' })).toBeVisible();
  const box = await menu.boundingBox();
  const width = page.viewportSize()!.width;
  expect(box!.x).toBeGreaterThanOrEqual(0);
  expect(box!.x + box!.width).toBeLessThanOrEqual(width);
  await checkPage(page, 'Quellen, Aktionsmenü');
  await menu.getByRole('menuitem', { name: 'Quelle löschen' }).click();
  const dialog = page.getByRole('alertdialog').or(page.getByRole('dialog'));
  await dialog.getByRole('button', { name: 'Quelle löschen' }).click();
  await expect(page.getByText(`Quelle ${name} gelöscht`)).toBeVisible();
  expect(state.sources).toEqual([]);
});

test('Quellen: a context feed keeps its access key write-only and shows its background knowledge', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  await page.goto('/sources');
  await page.getByRole('button', { name: 'Quelle anlegen' }).first().click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Typ').selectOption('context');
  await expect(dialog.getByText(/Format „ZenitCast Kontext-Feed v1“/)).toBeVisible();
  await expect(dialog.getByText('docs/CONTEXT_FEED.md', { exact: true })).toBeVisible();
  const key = dialog.getByLabel('Zugangsschlüssel', { exact: true });
  await expect(key).toHaveAttribute('type', 'password');
  await expect(key).toHaveValue('');
  await checkPage(page, 'Quelle anlegen, Kontext-Feed');

  // A key is only sent over https: checked before the request.
  await dialog.getByLabel('Name').fill('Zenit Hosting');
  await dialog
    .getByLabel('URL des Kontext-Feeds')
    .fill('http://hosting.example.com/zenitcast/context');
  await key.fill('zh-test-schluessel');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog.getByText(/Ein Zugangsschlüssel wird nur über HTTPS gesendet/)).toBeVisible();
  expect(state.requests.filter((r) => r.path === '/sources')).toEqual([]);

  await dialog
    .getByLabel('URL des Kontext-Feeds')
    .fill('https://hosting.example.com/zenitcast/context');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Quelle Zenit Hosting gespeichert')).toBeVisible();
  const created = state.requests.find((r) => r.method === 'POST' && r.path === '/sources')
    ?.body as Record<string, unknown>;
  expect(created['type']).toBe('context');
  expect(created['config']).toEqual({ url: 'https://hosting.example.com/zenitcast/context' });
  expect(created['accessKey']).toBe('zh-test-schluessel');
  expect(state.sourceKeys).toEqual({ 'src-1': 'zh-test-schluessel' });
  const row = page.getByRole('row', { name: /Zenit Hosting/ });
  await expect(row).toContainText('0 Hintergrund-Einträge, noch nicht abgerufen');

  // Editing shows only that a key is stored and leaves it alone when untouched.
  const editSource = async () => {
    await page.getByRole('button', { name: 'Weitere Aktionen für Zenit Hosting' }).click();
    await page.getByRole('menuitem', { name: 'Quelle bearbeiten' }).click();
  };
  const lastPatch = () =>
    state.requests.filter((r) => r.method === 'PATCH' && r.path === '/sources/src-1').at(-1)
      ?.body as Record<string, unknown>;
  await editSource();
  await expect(dialog.getByText('Schlüssel hinterlegt')).toBeVisible();
  await expect(dialog.getByLabel('Zugangsschlüssel', { exact: true })).toHaveCount(0);
  await checkPage(page, 'Quelle bearbeiten, Schlüssel hinterlegt');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog).toBeHidden();
  expect(lastPatch()).not.toHaveProperty('accessKey');

  // Replace: the field starts empty and gets the focus.
  await editSource();
  await dialog.getByRole('button', { name: 'Schlüssel ersetzen' }).click();
  await expect(key).toBeFocused();
  await expect(key).toHaveValue('');
  await key.fill('zh-neuer-schluessel');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog).toBeHidden();
  expect(lastPatch()['accessKey']).toBe('zh-neuer-schluessel');
  expect(state.sourceKeys['src-1']).toBe('zh-neuer-schluessel');

  // Remove: sends null.
  await editSource();
  await dialog.getByRole('button', { name: 'Schlüssel entfernen' }).click();
  await expect(dialog.getByText('Wird beim Speichern entfernt')).toBeVisible();
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog).toBeHidden();
  expect(lastPatch()['accessKey']).toBeNull();
  expect(state.sourceKeys).toEqual({});

  // After a poll the list and the detail panel show the background knowledge.
  await page.getByRole('button', { name: 'Quelle Zenit Hosting jetzt abrufen' }).click();
  await expect(row).toContainText('1 Hintergrund-Eintrag');
  await row.getByRole('button', { name: 'Zenit Hosting', exact: true }).click();
  const panel = page.locator('z-panel', { hasText: 'Letzte Einträge: Zenit Hosting' });
  await expect(panel.getByText('Anzahl Hintergrund-Einträge')).toBeVisible();
  // The table container is only a labelled region while it scrolls, so look in the panel.
  await expect(
    panel.getByRole('row', { name: /Wartungsfenster im Dezember .* Aktiv/ }),
  ).toBeVisible();
  await expect(panel.getByRole('row', { name: /Herbstaktion .* Abgelaufen/ })).toBeVisible();
  await checkPage(page, 'Quellen, Hintergrundwissen');
});

test('Quellen: search and status filter narrow the list and reset cleanly from empty state', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'EDITOR' });
  state.sources = [
    {
      id: 'src-f-1',
      type: 'rss',
      name: 'Zenit News Feed',
      config: { url: 'https://example.org/news.xml' },
      enabled: true,
      pollInterval: 30 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['mastodon'],
    },
    {
      id: 'src-f-2',
      type: 'manual',
      name: 'Redaktions-Notizen',
      config: {},
      enabled: false,
      pollInterval: 30 * 60 * 1e9,
      autoGenerateIdeas: false,
      autoApprove: false,
      targetPlatforms: ['bluesky'],
    },
    {
      id: 'src-f-3',
      type: 'status',
      name: 'Rechenzentrum Status',
      config: { url: 'https://status.example.org' },
      enabled: true,
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['discord'],
      lastError: 'HTTP 503 Service Unavailable',
    },
  ];

  await page.goto('/sources');
  const filterGroup = page.getByRole('group', { name: 'Quellen filtern' });
  await expect(filterGroup).toBeVisible();
  await expect(page.getByRole('row', { name: /Zenit News Feed/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /Redaktions-Notizen/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /Rechenzentrum Status/ })).toBeVisible();

  // Filter by status: error
  await filterGroup.getByLabel('Status', { exact: true }).selectOption('error');
  await expect(page.getByRole('row', { name: /Rechenzentrum Status/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /Zenit News Feed/ })).toHaveCount(0);
  await expect(page.getByRole('row', { name: /Redaktions-Notizen/ })).toHaveCount(0);
  await checkPage(page, 'Quellen gefiltert nach Fehler');

  // Combine with non-matching search query -> empty filter state
  await filterGroup.getByLabel('Suche').fill('nicht-vorhanden');
  await expect(page.getByText('Keine Quelle passt zum Filter')).toBeVisible();
  await checkPage(page, 'Quellen leerer Filter');

  // Reset from empty-state action restores all sources
  await page
    .locator('z-empty-state')
    .getByRole('button', { name: 'Filter zurücksetzen' })
    .click();
  await expect(filterGroup.getByLabel('Suche')).toHaveValue('');
  await expect(filterGroup.getByLabel('Status', { exact: true })).toHaveValue('all');
  await expect(page.getByRole('row', { name: /Zenit News Feed/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /Redaktions-Notizen/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /Rechenzentrum Status/ })).toBeVisible();
});

test('Quellen: load error retry recovers to empty state with accessible create action', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'ADMIN' });
  let listCalls = 0;
  await page.route('**/api/sources', async (route) => {
    if (route.request().method() !== 'GET') {
      await route.fallback();
      return;
    }
    listCalls += 1;
    if (listCalls === 1) {
      await route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({
          error: { code: 'internal', message: 'Quellen konnten nicht geladen werden.' },
        }),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([]),
    });
  });

  await page.goto('/sources');
  await expect(page.getByRole('alert')).toContainText('Quellen konnten nicht geladen werden.');
  await checkPage(page, 'Quellen Ladefehler');

  await page.getByRole('button', { name: 'Erneut versuchen' }).click();
  await expect(page.getByText('Noch keine Quelle')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Quelle anlegen' }).first()).toBeVisible();
  await checkPage(page, 'Quellen leer (Admin)');
});

test('Quellen: toggle enabled status between Aktiv and Pausiert and inspect error details', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'ADMIN' });
  state.sources = [
    {
      id: 'src-rss-1',
      type: 'rss',
      name: 'Zenit News Feed',
      config: { url: 'https://example.org/news.xml' },
      enabled: true,
      pollInterval: 30 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['mastodon'],
      lastPolledAt: '2026-12-07T08:00:00Z',
    },
    {
      id: 'src-status-err',
      type: 'status',
      name: 'Rechenzentrum Status',
      config: { url: 'https://status.example.org' },
      enabled: true,
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['discord'],
      lastError: 'HTTP 503 Service Unavailable',
    },
  ];

  await page.goto('/sources');
  const rssRow = page.getByRole('row', { name: /Zenit News Feed/ });
  const errRow = page.getByRole('row', { name: /Rechenzentrum Status/ });
  await expect(rssRow).toContainText('Aktiv');
  await expect(errRow).toContainText('Fehler');
  await checkPage(page, 'Quellen mit Status-Badges');

  // Toggle enabled off via edit dialog -> Pausiert
  await page.getByRole('button', { name: 'Weitere Aktionen für Zenit News Feed' }).click();
  await page.getByRole('menuitem', { name: 'Quelle bearbeiten' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('switch', { name: 'Aktiv' }).click();
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(dialog).toBeHidden();
  await expect(rssRow).toContainText('Pausiert');
  const patch = state.requests.find((r) => r.method === 'PATCH' && r.path === '/sources/src-rss-1')
    ?.body as Record<string, unknown>;
  expect(patch['enabled']).toBe(false);

  // Inspect error source detail panel
  await errRow.getByRole('button', { name: 'Rechenzentrum Status', exact: true }).click();
  const panel = page.locator('z-panel', { hasText: 'Letzte Einträge: Rechenzentrum Status' });
  await expect(panel.getByText('Letzter Abruf fehlgeschlagen')).toBeVisible();
  await expect(panel.getByText('HTTP 503 Service Unavailable')).toBeVisible();
  await checkPage(page, 'Quellen Fehler-Details');

  await panel.getByRole('button', { name: 'Schließen' }).click();
  await expect(panel).toHaveCount(0);
});

test('Quellen: poll error retry, zero-new-items state, items list and idea generation', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'EDITOR' });
  state.sources = [
    {
      id: 'src-items-1',
      type: 'rss',
      name: 'Release Blog',
      config: { url: 'https://example.org/releases.xml' },
      enabled: true,
      pollInterval: 30 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['mastodon', 'bluesky'],
    },
  ];

  let pollCalls = 0;
  let itemsCalls = 0;
  let ideasRequested = false;

  await page.route('**/api/sources/src-items-1/poll', async (route) => {
    pollCalls += 1;
    if (pollCalls === 1) {
      await route.fulfill({
        status: 502,
        contentType: 'application/json',
        body: JSON.stringify({
          error: { code: 'upstream_error', message: 'Feed-Server antwortet nicht.' },
        }),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ newItems: 0 }),
    });
  });

  await page.route('**/api/sources/src-items-1/items**', async (route) => {
    if (route.request().method() === 'POST' && route.request().url().endsWith('/ideas')) {
      ideasRequested = true;
      await route.fulfill({
        status: 202,
        contentType: 'application/json',
        body: JSON.stringify({ jobId: 'job-ideas-1' }),
      });
      return;
    }
    itemsCalls += 1;
    if (itemsCalls === 1) {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify([]),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        {
          id: 'item-1',
          sourceId: 'src-items-1',
          externalId: 'ext-1',
          title: 'ZenitCast v2.4 veröffentlicht',
          url: 'https://example.org/releases/2-4',
          publishedAt: '2026-12-06T10:00:00Z',
          createdAt: '2026-12-06T10:05:00Z',
        },
      ]),
    });
  });

  await page.goto('/sources');
  await page.getByRole('button', { name: 'Quelle Release Blog jetzt abrufen' }).click();
  await expect(page.getByRole('alert').getByText('Abruf fehlgeschlagen: Release Blog')).toBeVisible();
  await expect(page.getByText('Feed-Server antwortet nicht.').first()).toBeVisible();
  await checkPage(page, 'Quellen Abruf-Fehler');

  // Open detail panel before successful poll -> empty items state
  await page.getByRole('button', { name: 'Release Blog', exact: true }).click();
  const panel = page.locator('z-panel', { hasText: 'Letzte Einträge: Release Blog' });
  await expect(panel.getByText('Keine Einträge')).toBeVisible();

  // Retry poll -> zero new items feedback & populated items loaded
  await page.getByRole('button', { name: 'Erneut abrufen' }).click();
  await expect(
    page.getByText('Keine neuen Einträge in Release Blog (Stand unverändert).').first(),
  ).toBeVisible();
  await expect(panel.getByRole('link', { name: 'ZenitCast v2.4 veröffentlicht' })).toBeVisible();

  await panel
    .getByRole('button', { name: 'Ideen erzeugen ZenitCast v2.4 veröffentlicht' })
    .click();
  await expect(
    page.getByText('Ideen für ZenitCast v2.4 veröffentlicht werden erzeugt'),
  ).toBeVisible();
  expect(ideasRequested).toBe(true);
  await checkPage(page, 'Quellen Einträge und Ideen');
});

test('Quellen: REVIEWER sees read-only list without create, poll, edit or delete actions', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'REVIEWER' });
  state.sources = [
    {
      id: 'src-ro-1',
      type: 'rss',
      name: 'Öffentliches Changelog',
      config: { url: 'https://example.org/changelog.xml' },
      enabled: true,
      pollInterval: 30 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['mastodon'],
    },
  ];
  await page.goto('/sources');
  await expect(page.getByRole('row', { name: /Öffentliches Changelog/ })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Quelle anlegen' })).toHaveCount(0);
  await expect(
    page.getByRole('button', { name: 'Quelle Öffentliches Changelog jetzt abrufen' }),
  ).toHaveCount(0);
  await expect(
    page.getByRole('button', { name: 'Weitere Aktionen für Öffentliches Changelog' }),
  ).toHaveCount(0);
  await checkPage(page, 'Quellen schreibgeschützt (Reviewer)');
});
