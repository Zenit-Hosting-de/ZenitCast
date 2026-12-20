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
  await expect(
    page.locator('z-toast-outlet').getByText('Allgemein gespeichert, Version 4'),
  ).toBeVisible();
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
  await expect(page.getByLabel('Dokument', { exact: true })).toBeDisabled();
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeVisible();

  // View-mode toggle switches cleanly while keeping #cfg-json accessible in JSON / Formular + JSON.
  const modeGroup = page.getByRole('group', { name: 'Ansichtsmodus' });
  const formOnlyBtn = modeGroup.getByRole('button', { name: 'Nur Formular' });
  const jsonOnlyBtn = modeGroup.getByRole('button', { name: 'Nur JSON' });
  const bothBtn = modeGroup.getByRole('button', { name: 'Formular + JSON' });

  await expect(bothBtn).toHaveAttribute('aria-pressed', 'true');
  await formOnlyBtn.click();
  await expect(formOnlyBtn).toHaveAttribute('aria-pressed', 'true');
  await expect(bothBtn).toHaveAttribute('aria-pressed', 'false');
  await expect(json).toHaveCount(0);
  await jsonOnlyBtn.click();
  await expect(jsonOnlyBtn).toHaveAttribute('aria-pressed', 'true');
  await expect(formOnlyBtn).toHaveAttribute('aria-pressed', 'false');
  await expect(json).toBeVisible();
  await expect(json).toHaveValue(/"llmLogRetentionDays": 120/);
  await bothBtn.click();
  await expect(bothBtn).toHaveAttribute('aria-pressed', 'true');
  await expect(jsonOnlyBtn).toHaveAttribute('aria-pressed', 'false');
  await expect(json).toBeVisible();

  await page.getByRole('button', { name: 'Verwerfen' }).click();
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);
  await expect(page.getByText('Ungespeicherte Änderungen')).toHaveCount(0);
});

test('Einstellungen: config quick-nav, formatting, history filter and unsaved guard', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true });
  await page.route(/\/api\/config\/general\/history$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        {
          version: 3,
          changedBy: 'admin',
          changedAt: '2026-12-07T09:00:00Z',
          comment: 'Aufbewahrung erhöht',
        },
        {
          version: 2,
          changedBy: 'clara',
          changedAt: '2026-12-05T14:30:00Z',
          comment: 'Sprache gesetzt',
        },
        {
          version: 1,
          changedBy: 'system',
          changedAt: '2026-12-01T08:00:00Z',
          comment: 'Startwert',
        },
      ]),
    }),
  );

  await page.goto('/settings');
  const json = page.getByLabel('JSON');
  await expect(json).toHaveValue(/"llmLogRetentionDays": 90/);

  // History filter narrows rows and handles empty results.
  const historyPanel = page.locator('z-panel', {
    has: page.getByRole('heading', { name: 'Historie' }),
  });
  await expect(historyPanel.getByText('3 Versionen')).toBeVisible();
  const historyFilter = historyPanel.getByRole('searchbox', { name: 'Historie filtern' });
  await historyFilter.fill('clara');
  await expect(historyPanel.getByText('1 von 3 Versionen')).toBeVisible();
  await expect(historyPanel.getByRole('row')).toHaveCount(2);
  await historyFilter.fill('nicht-existent-xyz');
  await expect(
    historyPanel.getByText('Keine Versionen für „nicht-existent-xyz“'),
  ).toBeVisible();
  await historyPanel.getByRole('button', { name: 'Filter zurücksetzen' }).click();
  await expect(historyPanel.getByRole('row')).toHaveCount(4);

  // Formatieren pretty-prints compact JSON.
  await json.fill('{"timezone":"Europe/Berlin","language":"de","llmLogRetentionDays":90}');
  await page.getByRole('button', { name: 'Formatieren' }).click();
  await expect(json).toHaveValue(/"timezone": "Europe\/Berlin"/);

  // Schema disclosure opens cleanly.
  await page.locator('z-disclosure summary', { hasText: 'JSON-Schema' }).click();
  await expect(page.locator('z-disclosure pre')).toContainText('llmLogRetentionDays');
  await checkPage(page, 'Einstellungen mit Historie und Schema');

  // Switching tabs with unsaved changes asks for confirmation.
  await page.getByLabel('LLM-Log-Aufbewahrung (Tage)').fill('120');
  await expect(page.getByText('Ungespeicherte Änderungen')).toBeVisible();
  await page.getByRole('tab', { name: 'Audit-Log' }).click();
  const confirmDialog = page.getByRole('dialog', { name: 'Ungespeicherte Änderungen verwerfen?' });
  await expect(confirmDialog).toBeVisible();
  await confirmDialog.getByRole('button', { name: 'Weiter bearbeiten' }).click();
  await expect(confirmDialog).toBeHidden();
  await expect(page.getByRole('tab', { name: 'Konfiguration' })).toHaveAttribute(
    'aria-selected',
    'true',
  );

  // Discard and switch documents with quick-nav.
  await page.getByRole('button', { name: 'Verwerfen' }).click();
  const quickNav = page.getByRole('group', { name: 'Dokument schnell wählen' });
  await quickNav.getByRole('button', { name: 'LLM-Adapter' }).click();
  await expect(page.getByRole('heading', { level: 2, name: 'LLM-Adapter' })).toBeVisible();
  await expect(json).toHaveValue(/"adapters": \{\}/);
});

test('Einstellungen: users tab supports filtering, self-protection, creation and error recovery', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true });
  let failUsersOnce = true;
  const users = [
    {
      id: 'user-admin',
      username: 'admin',
      displayName: 'Ada Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-01T09:00:00Z',
    },
    {
      id: 'user-editor',
      username: 'editor',
      displayName: 'Eva Editor',
      role: 'EDITOR',
      active: true,
      createdAt: '2026-12-02T10:00:00Z',
    },
    {
      id: 'user-reviewer',
      username: 'reviewer',
      displayName: 'Rita Reviewer',
      role: 'REVIEWER',
      active: false,
      createdAt: '2026-12-03T11:00:00Z',
    },
  ];

  let createdRequest: { body: unknown; csrf: string | null } | undefined;
  await page.route(/\/api\/users$/, async (route) => {
    const req = route.request();
    if (req.method() === 'GET') {
      if (failUsersOnce) {
        failUsersOnce = false;
        return route.fulfill({
          status: 500,
          contentType: 'application/json',
          body: JSON.stringify({
            error: { code: 'server_error', message: 'Benutzerliste vorübergehend nicht erreichbar.' },
          }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(users),
      });
    }
    if (req.method() === 'POST') {
      const payload = req.postDataJSON() as {
        username: string;
        displayName: string;
        role: string;
        password: string;
      };
      createdRequest = {
        body: payload,
        csrf: (await req.headerValue('x-csrf-token')) ?? null,
      };
      const created = {
        id: 'user-new',
        username: payload.username,
        displayName: payload.displayName,
        role: payload.role,
        active: true,
        createdAt: '2026-12-07T09:00:00Z',
      };
      users.push(created);
      return route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify(created),
      });
    }
    return route.fallback();
  });

  await page.goto('/settings');
  await page.getByRole('tab', { name: 'Benutzer' }).click();

  // Error state with retry recovery.
  const loadError = page.getByRole('alert').filter({ hasText: 'Die Daten sind nicht geladen' });
  await expect(loadError).toBeVisible();
  await expect(loadError).toContainText('Benutzerliste vorübergehend nicht erreichbar.');
  await checkPage(page, 'Einstellungen, Benutzer Fehlerzustand');
  await loadError.getByRole('button', { name: 'Erneut versuchen' }).click();

  // Loaded users table & self-protection rules.
  await expect(page.getByText('3 Benutzer')).toBeVisible();
  await expect(page.getByRole('combobox', { name: 'Rolle von Ada Admin' })).toBeDisabled();
  await expect(page.getByRole('switch', { name: 'Ada Admin aktiv' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Löschen Ada Admin' })).toHaveCount(0);
  await expect(page.getByRole('combobox', { name: 'Rolle von Eva Editor' })).toBeEnabled();
  await expect(page.getByRole('button', { name: 'Löschen Eva Editor' })).toBeVisible();
  await expect(page.getByText('Gesperrt', { exact: true })).toBeVisible();
  await checkPage(page, 'Einstellungen, Benutzer befüllt');

  // Filtering & empty search result.
  const filter = page.getByRole('searchbox', { name: 'Benutzer filtern' });
  await filter.fill('Eva');
  await expect(page.getByText('1 von 3 Benutzern')).toBeVisible();
  await expect(page.getByRole('row', { name: /Eva Editor/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /Rita Reviewer/ })).toHaveCount(0);
  await filter.fill('niemand-xyz');
  await expect(page.getByText('Keine Benutzer für „niemand-xyz“')).toBeVisible();
  await page.getByRole('button', { name: 'Filter zurücksetzen' }).click();
  await expect(page.getByText('3 Benutzer')).toBeVisible();

  // Create user dialog with validation then success.
  await page.getByRole('button', { name: 'Benutzer anlegen' }).click();
  const dialog = page.getByRole('dialog', { name: 'Benutzer anlegen' });
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Benutzer anlegen' }).click();
  await expect(dialog.getByText('Gib einen Benutzernamen ein.')).toBeVisible();
  await expect(dialog.getByText('Gib einen Anzeigenamen ein.')).toBeVisible();
  await expect(dialog.getByText('Gib ein Passwort ein.')).toBeVisible();
  await checkPage(page, 'Dialog Benutzer anlegen mit Fehlern');

  await dialog.getByLabel('Benutzername').fill('max');
  await dialog.getByLabel('Anzeigename').fill('Max Mustermann');
  await dialog.getByLabel('Rolle').selectOption('EDITOR');
  await dialog.getByLabel('Passwort').fill('sehr-sicheres-passwort-123');
  await dialog.getByRole('button', { name: 'Benutzer anlegen' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText('Benutzer max angelegt')).toBeVisible();
  await expect(page.getByRole('row', { name: /Max Mustermann/ })).toBeVisible();

  expect(createdRequest).toBeDefined();
  expect(createdRequest?.csrf).toBe('csrf-test-token');
  expect(createdRequest?.body).toEqual({
    username: 'max',
    displayName: 'Max Mustermann',
    role: 'EDITOR',
    password: 'sehr-sicheres-passwort-123',
  });
});

test('Einstellungen: audit log tab supports filtering, empty state and error recovery', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true });
  let failAuditOnce = true;

  await page.route(/\/api\/audit(\?.*)?$/, (route) => {
    if (failAuditOnce) {
      failAuditOnce = false;
      return route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({
          error: { code: 'server_error', message: 'Audit-Log kann gerade nicht geladen werden.' },
        }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        {
          id: 'aud-1',
          actor: 'admin',
          action: 'config.update',
          targetType: 'config',
          targetId: 'general',
          createdAt: '2026-12-07T09:05:00Z',
        },
        {
          id: 'aud-2',
          actor: 'editor',
          action: 'draft.approve',
          targetType: 'draft',
          targetId: 'draft-1',
          createdAt: '2026-12-07T08:45:00Z',
        },
      ]),
    });
  });

  await page.goto('/settings');
  await page.getByRole('tab', { name: 'Audit-Log' }).click();

  const loadError = page.getByRole('alert').filter({ hasText: 'Die Daten sind nicht geladen' });
  await expect(loadError).toBeVisible();
  await expect(loadError).toContainText('Audit-Log kann gerade nicht geladen werden.');
  await checkPage(page, 'Einstellungen, Audit-Log Fehlerzustand');
  await loadError.getByRole('button', { name: 'Erneut versuchen' }).click();

  await expect(page.getByText('2 Einträge geladen')).toBeVisible();
  await expect(page.getByRole('cell', { name: 'config.update' })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'draft.approve' })).toBeVisible();
  await checkPage(page, 'Einstellungen, Audit-Log befüllt');

  const filter = page.getByRole('searchbox', { name: 'Einträge filtern' });
  await filter.fill('draft.approve');
  await expect(page.getByText('1 von 2 Einträgen')).toBeVisible();
  await expect(page.getByRole('cell', { name: 'draft.approve' })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'config.update' })).toHaveCount(0);

  await filter.fill('nonexistent-entry');
  await expect(page.getByText('Keine Treffer für „nonexistent-entry“')).toBeVisible();
  await page.getByRole('button', { name: 'Filter zurücksetzen' }).click();
  await expect(page.getByText('2 Einträge geladen')).toBeVisible();
});

test('Einstellungen: EDITOR only sees Mein Konto and password validation works', async ({
  page,
  api,
}) => {
  const adminHits: string[] = [];
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.route(/\/api\/(config|users|audit)(\/|\?|$)/, (route) => {
    adminHits.push(new URL(route.request().url()).pathname);
    return route.fallback();
  });

  await page.goto('/settings');
  await expect(page.getByRole('heading', { level: 1, name: 'Einstellungen' })).toBeVisible();
  await expect(page.getByText('Dein Konto.')).toBeVisible();
  await expect(page.getByRole('tab', { name: 'Mein Konto' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  for (const hiddenTab of ['Konfiguration', 'Export und Import', 'Benutzer', 'Audit-Log']) {
    await expect(page.getByRole('tab', { name: hiddenTab })).toHaveCount(0);
  }
  expect(adminHits).toEqual([]);
  await checkPage(page, 'Einstellungen als Editor');

  // Password change dialog validates length and confirmation locally.
  await page.getByRole('button', { name: 'Passwort ändern' }).click();
  const dialog = page.getByRole('dialog', { name: 'Passwort ändern' });
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Passwort ändern' }).click();
  await expect(dialog.getByText('Gib dein aktuelles Passwort ein.')).toBeVisible();
  await expect(dialog.getByText('Gib ein neues Passwort ein.')).toBeVisible();

  await dialog.getByLabel('Aktuelles Passwort').fill('altes-passwort-123');
  await dialog.getByLabel('Neues Passwort', { exact: true }).fill('kurz');
  await dialog.getByLabel('Neues Passwort wiederholen').fill('anders');
  await dialog.getByRole('button', { name: 'Passwort ändern' }).click();
  await expect(dialog.getByText('Das Passwort braucht mindestens 12 Zeichen.')).toBeVisible();
  await expect(dialog.getByText('Die Passwörter stimmen nicht überein.')).toBeVisible();
  await checkPage(page, 'Dialog Passwort ändern mit Fehlern');
  await dialog.getByRole('button', { name: 'Abbrechen' }).click();
  await expect(dialog).toBeHidden();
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
