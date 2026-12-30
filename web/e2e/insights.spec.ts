import { checkPage, expect, test } from './fixtures';

const EMPTY_KPIS = {
  posts: 0,
  reach: 0,
  impressions: 0,
  likes: 0,
  comments: 0,
  shares: 0,
  saves: 0,
  clicks: 0,
  engagements: 0,
  engagementRate: 0,
  avgScore: 0,
};

function emptyOverview(windowDays = 30, platform?: string) {
  return {
    windowDays,
    platform,
    timezone: 'Europe/Berlin',
    granularity: windowDays > 90 ? 'week' : 'day',
    generatedAt: '2026-12-07T09:00:00Z',
    sampleSize: 0,
    lowSampleWarning: true,
    current: { ...EMPTY_KPIS },
    previous: { ...EMPTY_KPIS },
    deltas: {},
    series: [],
  };
}

function emptyBreakdown(windowDays = 30, platform?: string) {
  return {
    windowDays,
    platform,
    timezone: 'Europe/Berlin',
    generatedAt: '2026-12-07T09:00:00Z',
    byFormat: [],
    byPillar: [],
    byPlatform: [],
    byHashtag: [],
    heatmap: [],
    pipelineHealth: {
      totalPublications: 0,
      publishedCount: 0,
      failedCount: 0,
      pendingCount: 0,
      successRate: 0,
      errorRate: 0,
      avgMediaDurationMs: 0,
      mediaReadyCount: 0,
      mediaFailedCount: 0,
      mediaCostHints: [],
      llmTotalCalls: 0,
      llmSuccessRate: 0,
      llmAvgDurationMs: 0,
      llmTotalCharsIn: 0,
      llmTotalCharsOut: 0,
    },
  };
}

function emptyRecommendations(windowDays = 30, platform?: string) {
  return {
    windowDays,
    platform,
    generatedAt: '2026-12-07T09:00:00Z',
    sampleSize: 0,
    minRecommendedSample: 5,
    lowSampleWarning: true,
    items: [],
    topPosts: [],
    flopPosts: [],
    anomalies: [],
  };
}

test('Insights & Autopilot: filter window/platform, sort pillars, inspect heatmap/ranking, trigger manual autopilot run and pass a11y', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'EDITOR' });
  await page.goto('/insights');

  await expect(page.getByRole('heading', { level: 1, name: 'Insights & Autopilot' })).toBeVisible();
  for (const heading of [
    'Reichweite & Engagement-Verlauf',
    'Format-Vergleich',
    'Plattform-Vergleich',
    'Top-Hashtags',
    'Pillar-Performance',
    'Wochentag × Uhrzeit-Heatmap (Europe/Berlin)',
    'Pipeline- & Produktions-Gesundheit',
    'Empfehlungen („Was am besten funktioniert“)',
    'Ausreißer & Anomalien',
    'Beitrags-Ranking',
  ]) {
    await expect(page.getByRole('heading', { level: 2, name: heading })).toBeVisible();
  }
  await expect(page.getByText('Auto-Freigabe: Aus (Sicher)')).toBeVisible();

  // Verify KPI overview, data freshness, and period-over-period deltas without NaN/Infinity.
  const kpiSection = page.getByRole('region', { name: 'Kennzahlen-Übersicht' });
  await expect(kpiSection).toContainText('Reichweite');
  await expect(kpiSection).toContainText('Engagement-Rate');
  await expect(kpiSection).toContainText('Veröffentlichte Beiträge');
  await expect(kpiSection).toContainText('Top-Format');
  await expect(kpiSection).toContainText('ggü. Vorperiode');
  await expect(kpiSection).toContainText('10 von 12 Beiträgen mit Kennzahlen');
  await expect(kpiSection).toContainText('Letzter Abruf:');
  await expect(kpiSection).not.toContainText(/NaN|Infinity/);

  // Verify Trend SVG, keyboard-focusable trend points, and Heatmap grid arrow navigation.
  await expect(
    page.getByRole('img', { name: /Tagesverlauf für Reichweite und Engagement-Rate/ }),
  ).toBeVisible();
  const trendPoints = page.getByRole('group', {
    name: 'Datenpunkte im Verlauf per Tastatur oder Klick prüfen',
  });
  const activePoint = trendPoints.locator('button[tabindex="0"]');
  await activePoint.focus();
  await expect(activePoint).toBeFocused();
  const trendDetail = page.locator('.insights-trend-detail');
  const initialTrendDetail = await trendDetail.textContent();
  await page.keyboard.press('ArrowLeft');
  await expect(trendDetail).not.toHaveText(initialTrendDetail ?? '');
  await expect(trendPoints.locator('button[tabindex="0"]')).toBeFocused();

  const heatmap = page.getByRole('grid', {
    name: 'Wochentag mal Uhrzeit Heatmap in Europe/Berlin',
  });
  await expect(heatmap).toBeVisible();
  const activeCell = heatmap.locator('[role="gridcell"][tabindex="0"]');
  await activeCell.focus();
  await expect(activeCell).toBeFocused();
  const heatmapDetail = page.locator('.insights-heatmap-detail');
  const detailBeforeRight = await heatmapDetail.textContent();
  await page.keyboard.press('ArrowRight');
  await expect(heatmapDetail).not.toHaveText(detailBeforeRight ?? '');
  const detailBeforeDown = await heatmapDetail.textContent();
  await page.keyboard.press('ArrowDown');
  await expect(heatmapDetail).not.toHaveText(detailBeforeDown ?? '');

  // Verify sortable Plattform-Vergleich table updates aria-sort and row order.
  const platformTable = page.getByRole('table', {
    name: /Performance nach Plattform im gewählten Zeitraum/,
  });
  await expect(platformTable).toContainText('Mastodon');
  await expect(platformTable).toContainText('5/6 erfasst');
  await expect(platformTable).toContainText('Bluesky');
  await expect(platformTable).toContainText('4/4 erfasst');
  const platformRateHeader = platformTable.getByRole('columnheader', {
    name: /Median Engagement/,
  });
  await platformRateHeader.getByRole('button').click();
  await expect(platformRateHeader).toHaveAttribute('aria-sort', 'descending');
  await expect(platformTable.locator('tbody tr').first()).toContainText('Bluesky');
  await platformRateHeader.getByRole('button').click();
  await expect(platformRateHeader).toHaveAttribute('aria-sort', 'ascending');
  await expect(platformTable.locator('tbody tr').first()).toContainText('Mastodon');

  // Verify sortable Top-Hashtags table updates aria-sort and row order.
  const hashtagTable = page.getByRole('table', {
    name: /Häufigste und erfolgreichste Hashtags/,
  });
  await expect(hashtagTable).toContainText('#zenitcast');
  await expect(hashtagTable).toContainText('#release');
  await expect(hashtagTable).toContainText('#social');
  const hashtagHeader = hashtagTable.getByRole('columnheader', { name: /Hashtag/ });
  await hashtagHeader.getByRole('button').click();
  await expect(hashtagHeader).toHaveAttribute('aria-sort', 'ascending');
  await expect(hashtagTable.locator('tbody tr').first()).toContainText('#release');
  await hashtagHeader.getByRole('button').click();
  await expect(hashtagHeader).toHaveAttribute('aria-sort', 'descending');
  await expect(hashtagTable.locator('tbody tr').first()).toContainText('#zenitcast');

  // Verify sortable Pillar table updates aria-sort.
  const pillarTable = page.getByRole('table', { name: /Sortierbare Performance-Übersicht/ });
  const scoreHeader = pillarTable.getByRole('columnheader', { name: /Ø Score/ });
  await scoreHeader.getByRole('button').click();
  await expect(scoreHeader).toHaveAttribute('aria-sort', 'descending');
  await scoreHeader.getByRole('button').click();
  await expect(scoreHeader).toHaveAttribute('aria-sort', 'ascending');

  // Trigger manual metrics sync as EDITOR and verify toast + reload.
  let overviewReloadsAfterSync = 0;
  await page.route('**/api/insights/overview**', async (route) => {
    overviewReloadsAfterSync += 1;
    await route.fallback();
  });
  await page.getByRole('button', { name: 'Kennzahlen synchronisieren' }).click();
  await expect(
    page
      .locator('z-toast-outlet')
      .getByText('Kennzahlen synchronisiert: 10 aktualisiert (12 geprüft).'),
  ).toBeVisible();
  expect(state.requests.some((r) => r.method === 'POST' && r.path === '/insights/sync')).toBe(true);
  await expect.poll(() => overviewReloadsAfterSync).toBeGreaterThanOrEqual(1);
  await page.unroute('**/api/insights/overview**');

  // Verify Top/Flop ranking toggle and links.
  const rankingPanel = page.getByRole('table', { name: /Top-Beiträge/ });
  await expect(
    rankingPanel.getByRole('link', {
      name: 'Mit Zeitslots plant ZenitCast Posts automatisch zur besten Zeit.',
    }),
  ).toBeVisible();
  await checkPage(page, 'Insights & Autopilot (Editor)');

  await page.getByRole('button', { name: 'Flop-Beiträge' }).click();
  await expect(
    page.getByRole('link', { name: 'Kurzer Text-Hinweis zur nächtlichen Wartung.' }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Top-Beiträge' }).click();

  // Verify anomaly format label is humanized (not raw slug).
  await expect(page.getByRole('table', { name: /Beiträge mit starker Abweichung/ })).toContainText(
    '4:5 Feed-Post',
  );

  // Filter window (7T/30T/90T/1J) and platform; verify live summary and KPI updates.
  const filterGroup = page.getByRole('group', { name: 'Insights filtern' });
  await filterGroup.getByRole('button', { name: '90T' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'letzte 90 Tage' })).toBeVisible();
  await filterGroup.getByRole('button', { name: '1J' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'letztes Jahr (365 Tage)' })).toBeVisible();
  await filterGroup.getByRole('button', { name: '7T' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'letzte 7 Tage' })).toBeVisible();
  await filterGroup.getByLabel('Plattform', { exact: true }).selectOption('mastodon');
  await expect(page.getByText('Kurzvideo: So beschleunigst du die Redaktionsplanung.')).toHaveCount(
    0,
  );
  await expect(page.getByRole('status').filter({ hasText: 'Mastodon' })).toBeVisible();
  await expect(filterGroup.getByRole('button', { name: 'Zurücksetzen' })).toBeVisible();

  // Trigger manual autopilot run.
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
  await expect(page.getByRole('button', { name: 'Kennzahlen synchronisieren' })).toHaveCount(0);
  await expect(page.getByLabel('Themen-Hinweis (optional)')).toHaveCount(0);
  await checkPage(page, 'Insights & Autopilot (Reviewer)');
});

test('Insights: fits 360x800 narrow mobile viewport without horizontal overflow or a11y errors', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.setViewportSize({ width: 360, height: 800 });
  await page.goto('/insights');
  await expect(page.getByRole('heading', { level: 1, name: 'Insights & Autopilot' })).toBeVisible();
  await expect(page.getByRole('heading', { level: 2, name: 'Plattform-Vergleich' })).toBeVisible();
  await expect(page.getByRole('heading', { level: 2, name: 'Top-Hashtags' })).toBeVisible();
  await checkPage(page, 'Insights & Autopilot (360px)');
});

test('Insights: empty period state renders cleanly and expands to 90 days', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  const requestedDays: string[] = [];
  await page.route('**/api/insights/overview**', async (route) => {
    const url = new URL(route.request().url());
    const days = url.searchParams.get('days') ?? '30';
    requestedDays.push(days);
    if (days === '90') {
      await route.fallback();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(emptyOverview(Number(days))),
    });
  });
  await page.route('**/api/insights/breakdown**', async (route) => {
    const url = new URL(route.request().url());
    const days = url.searchParams.get('days') ?? '30';
    if (days === '90') {
      await route.fallback();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(emptyBreakdown(Number(days))),
    });
  });
  await page.route('**/api/insights/recommendations**', async (route) => {
    const url = new URL(route.request().url());
    const days = url.searchParams.get('days') ?? '30';
    if (days === '90') {
      await route.fallback();
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(emptyRecommendations(Number(days))),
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
  await expect(kpiSection.locator('z-metric', { hasText: 'Veröffentlichte Beiträge' })).toContainText(
    '0',
  );
  await expect(kpiSection.locator('z-metric', { hasText: 'Reichweite' })).toContainText('0');
  await expect(kpiSection).not.toContainText(/NaN|Infinity/);
  await checkPage(page, 'Insights leerer Zeitraum');

  await page.getByRole('button', { name: '90 Tage anzeigen' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'letzte 90 Tage' })).toBeVisible();
  await expect(
    page.getByRole('heading', { level: 2, name: 'Reichweite & Engagement-Verlauf' }),
  ).toBeVisible();
  expect(requestedDays).toContain('90');
  await checkPage(page, 'Insights nach Erweiterung auf 90 Tage');
});

test('Insights: Discord zero-impression metrics and empty Discord filter reset cleanly', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.route('**/api/insights/overview**', async (route) => {
    const url = new URL(route.request().url());
    const platform = url.searchParams.get('platform') ?? '';
    const days = Number(url.searchParams.get('days') ?? 30);
    if (platform === 'discord') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(emptyOverview(days, 'discord')),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        windowDays: days,
        timezone: 'Europe/Berlin',
        granularity: 'day',
        generatedAt: '2026-12-07T09:00:00Z',
        sampleSize: 1,
        lowSampleWarning: true,
        current: {
          posts: 1,
          reach: 0,
          impressions: 0,
          likes: 14,
          comments: 6,
          shares: 0,
          saves: 0,
          clicks: 0,
          engagements: 20,
          engagementRate: 0,
          avgScore: 72.4,
        },
        previous: { ...EMPTY_KPIS },
        deltas: {},
        series: [],
      }),
    });
  });
  await page.route('**/api/insights/breakdown**', async (route) => {
    const url = new URL(route.request().url());
    const platform = url.searchParams.get('platform') ?? '';
    const days = Number(url.searchParams.get('days') ?? 30);
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(emptyBreakdown(days, platform || undefined)),
    });
  });
  await page.route('**/api/insights/recommendations**', async (route) => {
    const url = new URL(route.request().url());
    const platform = url.searchParams.get('platform') ?? '';
    const days = Number(url.searchParams.get('days') ?? 30);
    if (platform === 'discord') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(emptyRecommendations(days, 'discord')),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        windowDays: days,
        generatedAt: '2026-12-07T09:00:00Z',
        sampleSize: 1,
        minRecommendedSample: 5,
        lowSampleWarning: true,
        items: [],
        topPosts: [
          {
            publicationId: 'pub-discord-1',
            draftId: 'draft-1',
            platform: 'discord',
            externalUrl: 'https://discord.com/channels/1/2/3',
            publishedAt: '2026-12-06T12:00:00Z',
            textSnippet: 'Discord Community-Update: Neue Wartungsfenster stehen fest.',
            mediaKind: 'none',
            format: 'text_only',
            formatLabel: 'Text-Post',
            hashtags: [],
            impressions: 0,
            reach: 0,
            likes: 14,
            shares: 0,
            comments: 6,
            saves: 0,
            clicks: 0,
            score: 72.4,
            engagementRate: 0,
          },
        ],
        flopPosts: [],
        anomalies: [],
      }),
    });
  });

  await page.goto('/insights');
  await expect(page.getByText('Hinweis zu Discord-Kennzahlen')).toBeVisible();
  const kpiSection = page.getByRole('region', { name: 'Kennzahlen-Übersicht' });
  await expect(kpiSection).not.toContainText(/NaN|Infinity/);

  const topPostsTable = page.getByRole('table', { name: /Top-Beiträge/ });
  const row = topPostsTable.getByRole('row', { name: /Discord Community-Update/ });
  await expect(row).toBeVisible();
  await expect(row).toContainText('Reaktionen & Threads');
  await expect(row).toContainText('Text-Post');
  await expect(row).not.toContainText(/NaN|Infinity/);
  await checkPage(page, 'Insights Discord ohne Impressionen');

  // Filter to Discord with empty response shows Discord-specific empty copy and reset CTA.
  await page.getByLabel('Plattform', { exact: true }).selectOption('discord');
  await expect(
    page.getByText('Für Discord wurden im gewählten Zeitraum keine Kennzahlen gefunden.'),
  ).toBeVisible();
  await checkPage(page, 'Insights Discord leer');

  await page.getByRole('button', { name: 'Filter zurücksetzen' }).click();
  await expect(page.getByLabel('Plattform', { exact: true })).toHaveValue('');
  await expect(page.getByRole('status').filter({ hasText: 'letzte 30 Tage' })).toBeVisible();
});

test('Insights & Autopilot: load error retry, empty run history, and failed manual run alert', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });

  let overviewCalls = 0;
  await page.route('**/api/insights/overview**', async (route) => {
    overviewCalls += 1;
    if (overviewCalls === 1) {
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
  await expect(page.getByText('Die Insights-Übersicht konnte nicht geladen werden')).toBeVisible();
  await expect(page.getByText('Noch keine Autopilot-Läufe')).toBeVisible();
  await checkPage(page, 'Insights Ladefehler und leere Läufe');

  await page.getByRole('button', { name: 'Erneut versuchen' }).click();
  await expect(
    page.getByRole('heading', { level: 2, name: 'Reichweite & Engagement-Verlauf' }),
  ).toBeVisible();

  await page.getByRole('button', { name: 'Täglichen Post jetzt erzeugen' }).click();
  await expect(page.getByText('Autopilot-Lauf fehlgeschlagen')).toBeVisible();
  await expect(page.getByText('Modell-Anbieter antwortet nicht.').first()).toBeVisible();
  await checkPage(page, 'Insights Autopilot-Fehler');
});
