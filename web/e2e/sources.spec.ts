import { checkPage, expect, test } from './fixtures';

test('Quellen: a status page source is created and edited from its schema', async ({ page, api }) => {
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
  const created = state.requests.find((r) => r.method === 'POST' && r.path === '/sources')?.body as Record<
    string,
    unknown
  >;
  expect(created['type']).toBe('status');
  expect(created['config']).toEqual({ url: 'https://status.example.com', minImpact: 'major', maxItems: 50 });
  await expect(page.getByRole('row', { name: /Status Zenit Statusseite/ })).toBeVisible();

  // Editing keeps the type and prefills the config.
  await page.getByRole('button', { name: 'Weitere Aktionen für Status Zenit' }).click();
  await page.getByRole('menuitem', { name: 'Quelle bearbeiten' }).click();
  await expect(dialog.getByLabel('Typ')).toBeDisabled();
  await expect(dialog.getByLabel('Adresse der Statusseite')).toHaveValue('https://status.example.com');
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
  await expect(page.getByText(`3 neue Einträge aus ${name}`)).toBeVisible();
  expect(state.requests.some((r) => r.method === 'POST' && r.path === '/sources/src-1/poll')).toBe(true);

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

test('Quellen: Zenit-Hosting preset sets defaults and list shows syncHealth metrics', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true });
  state.sources.push({
    id: 'src-degraded',
    type: 'context',
    name: 'Hosting Feed Fallback',
    config: {
      url: 'https://hosting.example.com/context.json',
      fallbackRssUrl: 'https://hosting.example.com/feed.xml',
      autoSuggestCampaigns: true,
    },
    enabled: true,
    pollInterval: 15 * 60_000_000_000,
    autoGenerateIdeas: true,
    autoApprove: false,
    targetPlatforms: ['discord'],
    lastPolledAt: '2026-12-07T09:00:00Z',
    syncHealth: {
      status: 'degraded',
      usingFallback: true,
      consecutiveFailures: 1,
      totalSyncs: 10,
      totalErrors: 1,
      totalFallbackSyncs: 2,
      totalDeduplicated: 4,
      lastSuccessAt: '2026-12-07T08:45:00Z',
      lastFallbackAt: '2026-12-07T09:00:00Z',
      lastDurationMs: 210,
    },
  });

  await page.goto('/sources');
  const degradedRow = page.getByRole('row', { name: /Hosting Feed Fallback/ });
  await expect(degradedRow).toContainText('RSS-Fallback aktiv');
  await expect(degradedRow).toContainText('10 Syncs · 2 Fallback · 4 dedupliziert · 1 Fehler');
  await checkPage(page, 'Quellen mit Sync-Health');

  await page.getByRole('button', { name: 'Quelle anlegen' }).first().click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: 'Vorlage: Zenit-Hosting Kontext-Feed' }).click();
  await expect(dialog.getByText('Vorlage Zenit-Hosting Kontext-Feed aktiv')).toBeVisible();
  await expect(dialog.getByLabel('Name')).toHaveValue('Zenit-Hosting Kontext-Feed');
  await expect(dialog.getByLabel('Abrufintervall in Minuten')).toHaveValue('15');
  await expect(dialog.getByRole('checkbox', { name: 'Kampagnen automatisch vorschlagen' })).toBeChecked();

  await dialog.getByLabel('URL des Kontext-Feeds').fill('https://zenit-hosting.de/api/zenitcast/context.json');
  await dialog.getByLabel('RSS-2.0-Fallback-URL (optional)').fill('https://zenit-hosting.de/feed.xml');
  await dialog.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.getByText('Quelle Zenit-Hosting Kontext-Feed gespeichert')).toBeVisible();
  const created = state.requests.find((r) => r.method === 'POST' && r.path === '/sources')
    ?.body as Record<string, unknown>;
  expect(created['config']).toEqual({
    url: 'https://zenit-hosting.de/api/zenitcast/context.json',
    fallbackRssUrl: 'https://zenit-hosting.de/feed.xml',
    autoSuggestCampaigns: true,
  });
});
