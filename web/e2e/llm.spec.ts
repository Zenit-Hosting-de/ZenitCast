import { checkPage, expect, test } from './fixtures';

test('LLM: installing requires accepting the vendor terms', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/llm');
  await expect(page.getByRole('heading', { level: 1, name: 'LLM' })).toBeVisible();
  const panel = page.locator('z-panel', {
    has: page.getByRole('heading', { name: 'Claude Code' }),
  });
  await expect(panel.getByText('Nicht installiert')).toBeVisible();
  await checkPage(page, 'LLM');

  await panel.getByRole('button', { name: 'Installieren' }).click();
  const dialog = page.getByRole('dialog', { name: 'Claude Code installieren?' });
  await expect(dialog).toBeVisible();
  const confirm = dialog.getByRole('button', { name: 'Installieren' });
  await expect(confirm).toBeDisabled();
  await expect(
    dialog.getByRole('link', { name: 'Nutzungsbedingungen von Anthropic' }),
  ).toHaveAttribute('href', 'https://example.org/terms');
  await checkPage(page, 'Dialog Installieren');

  // Cancel does not install.
  await dialog.getByRole('button', { name: 'Abbrechen' }).click();
  await expect(dialog).toBeHidden();
  expect(state.requests.filter((r) => r.path.endsWith('/install'))).toEqual([]);

  await panel.getByRole('button', { name: 'Installieren' }).click();
  await expect(confirm).toBeDisabled();
  await dialog.getByRole('checkbox', { name: /akzeptiere sie/ }).check();
  await expect(confirm).toBeEnabled();
  await checkPage(page, 'Dialog Installieren, Bedingungen akzeptiert');
  await confirm.click();
  await expect(dialog).toBeHidden();

  expect(state.requests.find((r) => r.path === '/llm/adapters/claude/install')?.body).toEqual({
    acceptTerms: true,
  });
  await expect(page.getByRole('heading', { name: 'Installation: Claude Code' })).toBeVisible();
  await expect(page.getByText('Installiert: Version 1.0.0')).toBeVisible();
  await expect(page.getByText('Beendet', { exact: true })).toBeVisible();
  await checkPage(page, 'LLM mit Installationssitzung');
});

test('LLM: renders all adapter health states, probe and unpause actions', async ({ page, api }) => {
  await api({ loggedIn: true });
  const now = '2026-12-07T09:00:00Z';
  const adapters = [
    {
      id: 'codex',
      displayName: 'Codex CLI',
      preset: 'codex',
      enabled: true,
      state: {
        adapter: 'codex',
        health: 'UP',
        installedVersion: '1.2.3',
        lastProbeAt: now,
        updatedAt: now,
      },
      vendor: { name: 'OpenAI', termsUrl: 'https://example.org/terms-codex' },
    },
    {
      id: 'claude',
      displayName: 'Claude Code',
      preset: 'claude-code',
      enabled: true,
      state: {
        adapter: 'claude',
        health: 'NOT_LOGGED_IN',
        installedVersion: '2.0.1',
        lastProbeAt: now,
        lastProbeMessage: 'Sitzung abgelaufen',
        updatedAt: now,
      },
      vendor: { name: 'Anthropic', termsUrl: 'https://example.org/terms' },
    },
    {
      id: 'gemini',
      displayName: 'Gemini CLI',
      preset: 'gemini',
      enabled: true,
      state: {
        adapter: 'gemini',
        health: 'PAUSED',
        installedVersion: '0.9.0',
        pausedUntil: '2026-12-07T12:00:00Z',
        pauseReason: 'Tageslimit erreicht',
        lastProbeMessage: 'Rate-Limit HTTP 429',
        updatedAt: now,
      },
      vendor: { name: 'Google', termsUrl: 'https://example.org/terms-gemini' },
    },
    {
      id: 'local',
      displayName: 'Local CLI',
      preset: 'custom',
      enabled: true,
      state: {
        adapter: 'local',
        health: 'UNREACHABLE',
        installedVersion: '1.0.0',
        lastProbeMessage: 'Prozess antwortet nicht',
        updatedAt: now,
      },
      vendor: { name: 'Self-hosted', termsUrl: 'https://example.org/terms-local' },
    },
    {
      id: 'legacy',
      displayName: 'Legacy Adapter',
      preset: 'legacy',
      enabled: false,
      state: {
        adapter: 'legacy',
        health: 'UP',
        installedVersion: '0.1.0',
        updatedAt: now,
      },
      vendor: { name: 'Legacy Corp', termsUrl: 'https://example.org/terms-legacy' },
    },
  ];

  await page.route(/\/api\/llm\/adapters$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(adapters),
    }),
  );
  await page.route(/\/api\/llm\/adapters\/codex\/probe$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        adapter: 'codex',
        health: 'UP',
        installedVersion: '1.2.3',
        lastProbeAt: now,
        updatedAt: now,
      }),
    }),
  );
  await page.route(/\/api\/llm\/adapters\/gemini\/unpause$/, (route) => {
    const gemini = adapters.find((a) => a.id === 'gemini')!;
    gemini.state = {
      ...gemini.state,
      health: 'UP',
      pausedUntil: undefined,
      pauseReason: undefined,
      lastProbeMessage: undefined,
    };
    return route.fulfill({ status: 204, body: '' });
  });

  await page.goto('/llm');
  await expect(page.getByText('1 von 5 Adaptern bereit (1 deaktiviert)')).toBeVisible();
  await expect(page.getByText('Sitzung abgelaufen')).toBeVisible();
  await expect(page.getByText('Tageslimit erreicht')).toBeVisible();
  await expect(page.getByText('Prozess antwortet nicht')).toBeVisible();
  await expect(page.getByText('Deaktiviert', { exact: true })).toBeVisible();
  await checkPage(page, 'LLM mit allen Provider-Status');

  await page.getByRole('button', { name: 'Prüfen Codex CLI' }).click();
  await expect(page.getByText('Codex CLI: Bereit')).toBeVisible();

  await page.getByRole('button', { name: 'Pause aufheben Gemini CLI' }).click();
  await expect(page.getByText('Pause von Gemini CLI aufgehoben')).toBeVisible();
  await expect(page.getByText('2 von 5 Adaptern bereit (1 deaktiviert)')).toBeVisible();
});

test('LLM: empty adapter list shows role-appropriate guidance', async ({ page, api }) => {
  await api({ loggedIn: true });
  await page.route(/\/api\/llm\/adapters$/, (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: '[]' }),
  );

  await page.goto('/llm');
  await expect(page.getByText('Kein Adapter konfiguriert')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Zu den Einstellungen' })).toHaveAttribute(
    'href',
    '/settings',
  );
  await checkPage(page, 'LLM leer als Admin');
});

test('LLM: EDITOR gets read-only view when no adapter is ready or configured', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  let empty = false;
  await page.route(/\/api\/llm\/adapters$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(
        empty
          ? []
          : [
              {
                id: 'claude',
                displayName: 'Claude Code',
                preset: 'claude-code',
                enabled: true,
                state: {
                  adapter: 'claude',
                  health: 'NOT_INSTALLED',
                  updatedAt: '2026-12-07T09:00:00Z',
                },
                vendor: { name: 'Anthropic', termsUrl: 'https://example.org/terms' },
              },
            ],
      ),
    }),
  );

  await page.goto('/llm');
  await expect(page.getByText('Noch ist kein Adapter bereit.')).toBeVisible();
  await expect(page.getByText(/Bitte einen Admin, einen LLM-Adapter/)).toBeVisible();
  await expect(page.getByRole('button', { name: /Installieren/ })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Aufruf-Log' })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Nutzung' })).toBeVisible();
  await checkPage(page, 'LLM schreibgeschützt als Editor');

  empty = true;
  await page.reload();
  await expect(page.getByText('Kein Adapter konfiguriert')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Zu den Einstellungen' })).toHaveCount(0);
  await checkPage(page, 'LLM leer als Editor');
});

test('LLM: adapter and stats error states recover cleanly on retry', async ({ page, api }) => {
  await api({ loggedIn: true });
  let failAdaptersOnce = true;
  let failStatsOnce = true;

  await page.route(/\/api\/llm\/adapters$/, (route) => {
    if (failAdaptersOnce) {
      failAdaptersOnce = false;
      return route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({
          error: { code: 'server_error', message: 'Adapter-Status nicht erreichbar.' },
        }),
      });
    }
    return route.fallback();
  });

  await page.route(/\/api\/llm\/stats(\?.*)?$/, (route) => {
    if (failStatsOnce) {
      failStatsOnce = false;
      return route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({
          error: { code: 'server_error', message: 'Nutzungsdaten nicht verfügbar.' },
        }),
      });
    }
    return route.fallback();
  });

  await page.goto('/llm');
  const adaptersError = page
    .getByRole('alert')
    .filter({ hasText: 'Adapter-Status nicht erreichbar.' });
  const statsError = page
    .getByRole('alert')
    .filter({ hasText: 'Die Nutzung ist nicht geladen' });
  await expect(adaptersError).toBeVisible();
  await expect(statsError).toBeVisible();
  await checkPage(page, 'LLM mit Ladefehlern');

  await adaptersError.getByRole('button', { name: 'Erneut versuchen' }).click();
  await expect(page.getByRole('heading', { name: 'Claude Code' })).toBeVisible();
  await expect(statsError).toBeVisible();

  await statsError.getByRole('button', { name: 'Erneut versuchen' }).click();
  await expect(page.locator('z-metrics').getByText('Aufrufe', { exact: true })).toBeVisible();
  await checkPage(page, 'LLM nach Fehlerbehebung');
});

test('LLM: failed jobs, usage period switching and call log filtering', async ({ page, api }) => {
  await api({ loggedIn: true });
  const seenDays: string[] = [];
  const calls = [
    {
      id: 'call-1',
      adapter: 'codex',
      task: 'idea.generate',
      status: 'SUCCESS',
      model: 'gpt-5-codex',
      durationMs: 1200,
      attempt: 1,
      isCorrection: false,
      prompt: 'Erstelle eine Idee für Zeitslots.',
      responseRaw: '{"title":"Zeitslots"}',
      createdAt: '2026-12-07T09:10:00Z',
    },
    {
      id: 'call-2',
      adapter: 'claude',
      task: 'draft.write',
      status: 'ERROR',
      model: 'claude-sonnet',
      durationMs: 4200,
      attempt: 2,
      isCorrection: true,
      error: 'CLI exited with code 1',
      prompt: 'Schreibe einen Mastodon-Beitrag.',
      responseRaw: '',
      stderrExcerpt: 'Error: rate limit exceeded',
      createdAt: '2026-12-07T09:05:00Z',
    },
  ];

  await page.route(/\/api\/llm\/stats(\?.*)?$/, (route) => {
    const url = new URL(route.request().url());
    seenDays.push(url.searchParams.get('days') ?? '');
    return route.fallback();
  });
  await page.route(/\/api\/llm\/jobs(\?.*)?$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        {
          id: 'job-fail-1',
          task: 'draft.write',
          strategy: 'fallback',
          status: 'FAILED',
          createdAt: '2026-12-07T08:50:00Z',
        },
      ]),
    }),
  );
  let retried = false;
  await page.route(/\/api\/llm\/jobs\/job-fail-1\/retry$/, (route) => {
    retried = true;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        id: 'job-fail-1',
        task: 'draft.write',
        strategy: 'fallback',
        status: 'QUEUED',
        createdAt: '2026-12-07T08:50:00Z',
      }),
    });
  });
  await page.route(/\/api\/llm\/calls(\?.*)?$/, (route) => {
    const url = new URL(route.request().url());
    const adapter = url.searchParams.get('adapter');
    const status = url.searchParams.get('status');
    const filtered = calls.filter(
      (c) => (!adapter || c.adapter === adapter) && (!status || c.status === status),
    );
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(filtered),
    });
  });

  await page.goto('/llm');
  await expect(page.getByText('2 Aufrufe angezeigt')).toBeVisible();

  // Usage period segment updates the query parameter.
  await page
    .getByRole('radio', { name: '30 Tage' })
    .or(page.getByRole('button', { name: '30 Tage' }))
    .first()
    .click();
  await expect(page.locator('z-metrics').getByText('in den letzten 30 Tagen')).toBeVisible();
  expect(seenDays).toContain('30');

  // Failed job retry triggers POST and toast.
  await page.getByRole('button', { name: 'Erneut versuchen (draft.write)' }).click();
  await expect(page.getByText('Job wird erneut ausgeführt')).toBeVisible();
  await expect.poll(() => retried).toBe(true);

  // Expand error call disclosure to inspect prompt/stderr.
  await page.locator('z-disclosure summary', { hasText: 'claude · draft.write' }).click();
  await expect(page.getByText('Schreibe einen Mastodon-Beitrag.')).toBeVisible();
  await expect(page.getByText('Error: rate limit exceeded')).toBeVisible();
  await checkPage(page, 'LLM mit Jobs und Aufruf-Log');

  // Filter call log by status and reset.
  await page.getByLabel('Status').selectOption('ERROR');
  await expect(page.getByText('1 Aufruf angezeigt')).toBeVisible();
  await page.getByRole('button', { name: 'Filter zurücksetzen' }).click();
  await expect(page.getByText('2 Aufrufe angezeigt')).toBeVisible();
});
