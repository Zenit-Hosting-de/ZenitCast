import { checkPage, expect, test } from './fixtures';

const EMPTY_INSIGHTS = {
  windowDays: 60,
  generatedAt: '2026-12-07T09:00:00Z',
  totalPosts: 0,
  totalImpressions: 0,
  totalEngagements: 0,
  avgScore: 0,
  topPosts: [],
  byPlatform: [],
  byMediaKind: [],
  byProvider: [],
  topHashtags: [],
  bestTimes: [],
  dailyTrend: [],
  recommendations: [],
};

test('Insights & Autopilot: filter window/platform, view analytics tables, trigger manual autopilot run and pass a11y', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/insights');

  await expect(page.getByRole('heading', { level: 1, name: 'Insights & Autopilot' })).toBeVisible();
  for (const heading of [
    'Empfehlungen („Was am besten funktioniert“)',
    'Beliebteste Beiträge (Top-Posts)',
    'Medientyp-Performance',
    'Plattform-Performance',
    'KI-Provider-Performance',
    'Top-Hashtags',
    'Beste Posting-Zeiten',
    'Täglicher Verlauf',
  ]) {
    await expect(page.getByRole('heading', { level: 2, name: heading })).toBeVisible();
  }
  await expect(page.getByText('Auto-Freigabe: Aus (Sicher)')).toBeVisible();
  await expect(page.getByRole('rowheader', { name: 'Dienstag' })).toBeVisible();

  // Verify KPI overview and metrics tables are readable without NaN/Infinity.
  const kpiSection = page.getByRole('region', { name: 'Kennzahlen-Übersicht' });
  await expect(kpiSection).toContainText('Veröffentlichte Posts');
  await expect(kpiSection).toContainText('Impressionen');
  await expect(kpiSection).toContainText('Interaktionen');
  await expect(kpiSection).toContainText('Ø Beliebtheits-Score');
  await expect(kpiSection).not.toContainText(/NaN|Infinity/);

  // Verify Top-Posts table columns and row content readability.
  const topPostsTable = page.getByRole('table', { name: /Beliebteste veröffentlichte Beiträge/ });
  await expect(topPostsTable.getByRole('columnheader', { name: /Impressionen/ })).toBeVisible();
  await expect(topPostsTable.getByRole('columnheader', { name: /Likes/ })).toBeVisible();
  await expect(topPostsTable.getByRole('columnheader', { name: /Kommentare/ })).toBeVisible();
  await expect(topPostsTable.getByRole('columnheader', { name: /Score/ })).toBeVisible();
  await expect(
    topPostsTable.getByRole('columnheader', { name: /Engagement-Rate/ }),
  ).toBeVisible();
  await expect(
    topPostsTable.getByRole('link', {
      name: 'Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.',
    }),
  ).toBeVisible();
  await checkPage(page, 'Insights & Autopilot (Editor)');

  // Filter window and platform; verify live summary, KPI region, and filtered table rows.
  const filterGroup = page.getByRole('group', { name: 'Insights filtern' });
  await filterGroup.getByRole('button', { name: '30 Tage' }).click();
  await expect(kpiSection).toContainText('letzte 30 Tage');
  await expect(page.getByRole('status').filter({ hasText: 'letzte 30 Tage' })).toBeVisible();
  await filterGroup.getByLabel('Plattform', { exact: true }).selectOption('mastodon');
  await expect(
    page.getByText('Kurzvideo: So beschleunigst du die Redaktionsplanung.'),
  ).toHaveCount(0);
  await expect(kpiSection).toContainText('Mastodon');
  await expect(page.getByRole('status').filter({ hasText: 'Mastodon' })).toBeVisible();
  await expect(filterGroup.getByRole('button', { name: 'Zurücksetzen' })).toBeVisible();

  // Trigger manual autopilot run
  await page.getByLabel('Themen-Hinweis (optional)').fill('S3-Speicher und Performance');
  await page.getByLabel('Medientyp', { exact: true }).selectOption('image');
  await page.getByRole('switch', { name: 'Erzwingen (Tageslimit ignorieren)' }).click();
  await page.getByRole('button', { name: 'Täglichen Post jetzt erzeugen' }).click();
  await expect(
    page
      .getByText('Manueller Lauf zu „S3-Speicher und Performance“ erfolgreich abgeschlossen.')
      .first(),
  ).toBeVisible();
  const runReq = state.requests.find((r) => r.method === 'POST' && r.path === '/autopilot/run');
  expect(runReq?.body).toMatchObject({
    topicHint: 'S3-Speicher und Performance',
    mediaKind: 'image',
    force: true,
    includeAudio: false,
  });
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
  await expect(
    page.getByText('Tagesbeitrag mit Bild erfolgreich als Entwurf erstellt.'),
  ).toBeVisible();
  await expect(page.getByRole('button', { name: 'Täglichen Post jetzt erzeugen' })).toHaveCount(0);
  await expect(page.getByLabel('Themen-Hinweis (optional)')).toHaveCount(0);
  await checkPage(page, 'Insights & Autopilot (Reviewer)');
});

test('Insights: empty period state renders cleanly and resets to 90 days', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  const requestedDays: string[] = [];
  await page.route('**/api/insights/posts**', async (route) => {
    const url = new URL(route.request().url());
    const days = url.searchParams.get('days') ?? '60';
    requestedDays.push(days);
    if (days === '90') {
      await route.fallback();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ ...EMPTY_INSIGHTS, windowDays: Number(days) }),
    });
  });

  await page.goto('/insights');
  await expect(
    page.getByText('Noch keine veröffentlichten Beiträge im gewählten Zeitraum'),
  ).toBeVisible();
  await expect(
    page.getByText(
      'Sobald genügend Beitragsdaten vorliegen, erscheinen hier datenbasierte Empfehlungen',
    ),
  ).toBeVisible();

  const kpiSection = page.getByRole('region', { name: 'Kennzahlen-Übersicht' });
  await expect(kpiSection.locator('z-metric', { hasText: 'Veröffentlichte Posts' })).toContainText(
    '0',
  );
  await expect(kpiSection.locator('z-metric', { hasText: 'Impressionen' })).toContainText('0');
  await expect(kpiSection.locator('z-metric', { hasText: 'Interaktionen' })).toContainText('0');
  await expect(kpiSection.locator('z-metric', { hasText: 'Ø Beliebtheits-Score' })).toContainText(
    '0',
  );
  await expect(kpiSection).not.toContainText(/NaN|Infinity/);
  await checkPage(page, 'Insights leerer Zeitraum');

  await page.getByRole('button', { name: '90 Tage anzeigen' }).click();
  await expect(kpiSection).toContainText('letzte 90 Tage');
  await expect(
    page.getByRole('heading', { level: 2, name: 'Beliebteste Beiträge (Top-Posts)' }),
  ).toBeVisible();
  expect(requestedDays).toContain('90');
  await checkPage(page, 'Insights nach Filter-Reset auf 90 Tage');
});

test('Insights: Discord zero-impression metrics and empty Discord filter reset cleanly', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.route('**/api/insights/posts**', async (route) => {
    const url = new URL(route.request().url());
    const platform = url.searchParams.get('platform') ?? '';
    const days = Number(url.searchParams.get('days') ?? 60);
    if (platform === 'discord') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ ...EMPTY_INSIGHTS, windowDays: days, platform: 'discord' }),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        windowDays: days,
        generatedAt: '2026-12-07T09:00:00Z',
        totalPosts: 1,
        totalImpressions: 0,
        totalEngagements: 20,
        avgScore: null,
        topPosts: [
          {
            publicationId: 'pub-discord-1',
            draftId: 'draft-1',
            platform: 'discord',
            externalUrl: 'https://discord.com/channels/1/2/3',
            publishedAt: '2026-12-06T12:00:00Z',
            textSnippet: 'Discord Community-Update: Neue Wartungsfenster stehen fest.',
            mediaKind: 'none',
            provider: '',
            model: '',
            hashtags: [],
            impressions: 0,
            reach: 0,
            likes: 14,
            shares: 0,
            comments: 6,
            clicks: 0,
            score: 72.4,
            engagementRate: null,
          },
        ],
        byPlatform: [
          {
            platform: 'discord',
            posts: 1,
            impressions: 0,
            engagements: 20,
            avgScore: 72.4,
            avgEngagementRate: null,
          },
        ],
        byMediaKind: [],
        byProvider: [],
        topHashtags: [],
        bestTimes: [],
        dailyTrend: [],
        recommendations: [],
      }),
    });
  });

  await page.goto('/insights');
  await expect(page.getByText('Hinweis zu Discord-Kennzahlen')).toBeVisible();
  const kpiSection = page.getByRole('region', { name: 'Kennzahlen-Übersicht' });
  await expect(kpiSection).toContainText('–');
  await expect(kpiSection).not.toContainText(/NaN|Infinity/);

  const topPostsTable = page.getByRole('table', { name: /Beliebteste veröffentlichte Beiträge/ });
  const row = topPostsTable.getByRole('row', { name: /Discord Community-Update/ });
  await expect(row).toBeVisible();
  await expect(row).toContainText('Reaktionen & Threads');
  await expect(row).toContainText('Nur Text');
  await expect(row).toContainText('–');
  await expect(row).not.toContainText(/NaN|Infinity/);
  await expect(page.getByText('Noch keine Hashtag-Daten im gewählten Zeitraum.')).toBeVisible();
  await expect(page.getByText('Noch keine Medientyp-Daten im gewählten Zeitraum.')).toBeVisible();
  await checkPage(page, 'Insights Discord ohne Impressionen');

  // Filter to Discord with empty response shows Discord-specific empty copy and reset CTA.
  await page.getByLabel('Plattform', { exact: true }).selectOption('discord');
  await expect(
    page.getByText('Für Discord wurden im gewählten Zeitraum keine Kennzahlen gefunden.'),
  ).toBeVisible();
  await checkPage(page, 'Insights Discord leer');

  await page.getByRole('button', { name: 'Filter zurücksetzen' }).click();
  await expect(page.getByLabel('Plattform', { exact: true })).toHaveValue('');
  await expect(kpiSection).toContainText('letzte 90 Tage');
});

test('Insights & Autopilot: load error retry, empty run history, and failed manual run alert', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });

  let insightsCalls = 0;
  await page.route('**/api/insights/posts**', async (route) => {
    insightsCalls += 1;
    if (insightsCalls === 1) {
      await route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({
          error: {
            code: 'internal',
            message: 'Insights-Auswertung vorübergehend nicht erreichbar.',
          },
        }),
      });
      return;
    }
    await route.fallback();
  });

  await page.route('**/api/autopilot/status**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: true,
        dailyTime: '08:30',
        timezone: 'Europe/Berlin',
        lookbackDays: 60,
        maxPostsPerDay: 1,
        targetPlatforms: ['mastodon'],
        preferredMediaKind: 'auto',
        includeAudio: false,
        autoApprove: false,
        autoSchedule: false,
        nextRunAt: '2026-12-08T08:30:00Z',
        recentRuns: [],
      }),
    });
  });

  await page.route('**/api/autopilot/run', async (route) => {
    await route.fulfill({
      status: 500,
      contentType: 'application/json',
      body: JSON.stringify({
        error: { code: 'generation_failed', message: 'Modell-Anbieter antwortet nicht.' },
      }),
    });
  });

  await page.goto('/insights');
  await expect(page.getByText('Die Insights konnten nicht geladen werden')).toBeVisible();
  await expect(page.getByText('Noch keine Autopilot-Läufe')).toBeVisible();
  await checkPage(page, 'Insights Ladefehler und leere Läufe');

  await page.getByRole('button', { name: 'Erneut versuchen' }).click();
  await expect(
    page.getByRole('heading', { level: 2, name: 'Beliebteste Beiträge (Top-Posts)' }),
  ).toBeVisible();

  await page.getByRole('button', { name: 'Täglichen Post jetzt erzeugen' }).click();
  await expect(page.getByText('Autopilot-Lauf fehlgeschlagen')).toBeVisible();
  await expect(page.getByText('Modell-Anbieter antwortet nicht.').first()).toBeVisible();
  await checkPage(page, 'Insights Autopilot-Fehler');
});
