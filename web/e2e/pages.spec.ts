import { checkPage, expect, test } from './fixtures';

const PAGES: [path: string, heading: string][] = [
  ['/', 'Übersicht'],
  ['/sources', 'Quellen'],
  ['/ideas', 'Ideen'],
  ['/review', 'Freigabe'],
  ['/schedule', 'Termine'],
  ['/autopilot', 'Autopilot'],
  ['/campaigns', 'Kampagnen'],
  ['/analytics', 'Performance'],
  ['/accounts', 'Konten'],
  ['/llm', 'LLM'],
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
