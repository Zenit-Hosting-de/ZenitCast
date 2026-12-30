import { checkPage, expect, test } from './fixtures';

const PAGES: [path: string, heading: string][] = [
  ['/', 'Übersicht'],
  ['/sources', 'Quellen'],
  ['/ideas', 'Ideen'],
  ['/review', 'Freigabe'],
  ['/schedule', 'Termine'],
  ['/campaigns', 'Kampagnen'],
  ['/community', 'Community & Interaktion'],
  ['/insights', 'Insights & Autopilot'],
  ['/studio', 'Stil & Autonomie'],
  ['/accounts', 'Konten'],
  ['/llm', 'LLM'],
  ['/media-ai', 'Medien-KI & MCP'],
  ['/settings', 'Einstellungen'],
];

for (const [path, heading] of PAGES) {
  test(`page ${path} is accessible and fits the viewport`, async ({ page, api }) => {
    await api({ loggedIn: true });
    await page.goto(path);
    await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
    await expect(page.locator('app-loading')).toHaveCount(0);
    await checkPage(page, heading);
  });
}

test('navigation: sidebar and mobile selector navigate between core pages', async ({
  page,
  api,
}, testInfo) => {
  await api({ loggedIn: true });
  await page.goto('/');
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

  const skipLink = page.getByRole('link', { name: 'Zum Hauptinhalt springen' });
  await expect(skipLink).toHaveAttribute('href', '#inhalt');
  await expect(page.locator('main#inhalt')).toBeVisible();

  const nav = page.getByRole('navigation', { name: 'Bereiche' });
  const mobileSelect = page.getByRole('combobox', { name: 'Bereiche' });
  const isDesktopNav = testInfo.project.name !== 'mobile';

  const steps: [label: string, urlPattern: RegExp, heading: string][] = [
    ['Quellen', /\/sources$/, 'Quellen'],
    ['Ideen', /\/ideas$/, 'Ideen'],
    ['LLM', /\/llm$/, 'LLM'],
    ['Einstellungen', /\/settings$/, 'Einstellungen'],
  ];

  for (const [label, urlPattern, heading] of steps) {
    if (isDesktopNav) {
      const link = nav.getByRole('link', { name: label, exact: true });
      await link.click();
      await expect(page).toHaveURL(urlPattern);
      await expect(link).toHaveAttribute('aria-current', 'page');
    } else {
      await expect(mobileSelect).toBeVisible();
      await mobileSelect.selectOption({ label });
      await expect(page).toHaveURL(urlPattern);
    }
    await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
    await expect(page.locator('app-loading')).toHaveCount(0);
  }

  await checkPage(page, 'Navigation Zielseite Einstellungen');

  // Header brand link returns to overview.
  await page.getByRole('link', { name: 'ZenitCast' }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();
});

test('navigation: unknown routes redirect to the overview', async ({ page, api }) => {
  await api({ loggedIn: true });
  await page.goto('/unbekannte-seite-xyz');
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();
  await expect(page.locator('app-loading')).toHaveCount(0);
  await checkPage(page, 'Übersicht nach Redirect');
});

test('overview: shows 30-day Performance panel at 360px and navigates to /insights', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, role: 'EDITOR' });
  await page.setViewportSize({ width: 360, height: 800 });
  await page.goto('/');
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

  const perfHeading = page.getByRole('heading', { level: 2, name: 'Performance (30 Tage)' });
  await expect(perfHeading).toBeVisible();
  await expect(page.getByText('4:5 Feed-Post')).toBeVisible();
  await expect(page.getByText('Letzter Abruf:')).toBeVisible();
  await checkPage(page, 'Übersicht mit Performance-Kachel (360px)');

  await page.getByRole('link', { name: 'Insights öffnen' }).click();
  await expect(page).toHaveURL(/\/insights$/);
  await expect(page.getByRole('heading', { level: 1, name: 'Insights & Autopilot' })).toBeVisible();
});
