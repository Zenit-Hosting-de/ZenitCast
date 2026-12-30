import { checkPage, expect, expectNoHorizontalScroll, test } from './fixtures';

test.describe('Event-Radar auf der Übersicht (Desktop 1280×800)', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('zeigt Silvester & Zenit-Hosting Oster-Aktion, filtert per Chips und startet Event-Reel mit eventId', async ({
    page,
    api,
  }) => {
    const state = await api({ loggedIn: true, role: 'EDITOR' });
    await page.goto('/overview');
    await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

    const radar = page.locator('zc-event-radar');
    await expect(radar).toBeVisible();

    // Renders seasonal Silvester and merged Zenit-Hosting Oster-Aktion with verified promo details.
    await expect(radar.getByText('Silvester', { exact: false }).first()).toBeVisible();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Oster-Aktion', exact: true })).toBeVisible();
    await expect(radar.getByText('OSTERN26', { exact: true })).toBeVisible();
    await expect(radar.getByText(/20 % Rabatt/).first()).toBeVisible();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Game-Release: Minecraft 1.22', exact: true })).toBeVisible();

    // 1-click production buttons are available for editors.
    await expect(
      radar.getByRole('button', { name: /Event-Reel mit Stimme/i }).first(),
    ).toBeVisible();
    await expect(radar.getByRole('button', { name: /Event-Beitrag/i }).first()).toBeVisible();

    // Filter chip: Mit Aktion — only verified promo events remain.
    const filterPromo = radar.getByRole('button', { name: /^Mit Aktion/i });
    const filterZenit = radar.getByRole('button', { name: /^Zenit-Hosting/i });
    const filterSeasonal = radar.getByRole('button', { name: /^Saison & Feiertage/i });
    const filterAll = radar.getByRole('button', { name: /^Alle/i });

    await filterPromo.click();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Oster-Aktion', exact: true })).toBeVisible();
    await expect(radar.getByText('Silvester', { exact: true })).toHaveCount(0);
    await expect(radar.getByText('Zenit-Hosting Game-Release: Minecraft 1.22')).toHaveCount(0);

    // Filter chip: Zenit-Hosting — merged & standalone Zenit-Hosting events remain.
    await filterZenit.click();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Oster-Aktion', exact: true })).toBeVisible();
    await expect(radar.getByText('Zenit-Hosting Game-Release: Minecraft 1.22')).toBeVisible();
    await expect(radar.getByText('Weihnachten', { exact: true })).toHaveCount(0);

    // Filter chip: Saison & Feiertage — seasonal holidays visible, standalone game release hidden.
    await filterSeasonal.click();
    await expect(radar.getByText('Silvester', { exact: false }).first()).toBeVisible();
    await expect(radar.getByText('Weihnachten', { exact: false }).first()).toBeVisible();
    await expect(radar.getByText('Zenit-Hosting Game-Release: Minecraft 1.22')).toHaveCount(0);

    // Filter chip: Alle — full list restored.
    await filterAll.click();
    await expect(radar.getByText('Silvester', { exact: false }).first()).toBeVisible();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Oster-Aktion', exact: true })).toBeVisible();
    await expect(radar.getByText('Zenit-Hosting Game-Release: Minecraft 1.22')).toBeVisible();

    await checkPage(page, 'Übersicht Event-Radar (Desktop 1280×800)');

    // Isolate Oster-Aktion via "Mit Aktion" and trigger 1-click "Event-Reel mit Stimme".
    await filterPromo.click();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Oster-Aktion', exact: true })).toBeVisible();

    await radar
      .getByRole('button', { name: /Event-Reel mit Stimme/i })
      .first()
      .click();
    await expect
      .poll(() => state.requests.some((r) => r.method === 'POST' && r.path === '/autopilot/run'))
      .toBe(true);

    const runReq = state.requests.find((r) => r.method === 'POST' && r.path === '/autopilot/run');
    expect(runReq?.body).toMatchObject({
      eventId: 'merged:ostern-2027',
      mediaKind: 'video',
      includeAudio: true,
    });
    expect(state.autopilotRuns[0]?.eventId).toBe('merged:ostern-2027');

    await checkPage(page, 'Übersicht Event-Radar nach Event-Reel-Start (Desktop 1280×800)');
  });
});

test.describe('Event-Radar auf der Übersicht (Mobile 375×812)', () => {
  test.use({ viewport: { width: 375, height: 812 } });

  test('rendert ohne Horizontal-Overflow (overflowX: false) und ohne axe-Verstöße', async ({
    page,
    api,
  }) => {
    await api({ loggedIn: true, role: 'EDITOR' });
    await page.goto('/overview');
    await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

    const radar = page.locator('zc-event-radar');
    await expect(radar).toBeVisible();
    await expect(radar.getByText('Silvester', { exact: false }).first()).toBeVisible();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Oster-Aktion', exact: true })).toBeVisible();

    const overflowX = await page.evaluate(
      () => document.documentElement.scrollWidth > document.documentElement.clientWidth,
    );
    expect(overflowX).toBe(false);
    await expectNoHorizontalScroll(page);

    await radar.getByRole('button', { name: /^Mit Aktion/i }).click();
    await expect(radar.getByRole('heading', { name: 'Zenit-Hosting Oster-Aktion', exact: true })).toBeVisible();
    await radar.getByRole('button', { name: /^Alle/i }).click();

    await checkPage(page, 'Übersicht Event-Radar (Mobile 375×812)');
  });
});
