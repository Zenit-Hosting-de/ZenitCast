import { join } from 'node:path';
import { test, expect, waitForAnimations } from './fixtures';

/** Durations in the API are Go nanoseconds. */
const MINUTE_NS = 60_000_000_000;

/**
 * Screenshot generator for the docs (docs/images/*.png), using only the mock API
 * and fictional data. Skipped in the normal e2e run; regenerate with
 *
 *   npm run e2e:build && DOCS_SCREENSHOTS=1 npx playwright test docs-screenshots --project desktop
 */

test.use({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2 });

// eslint-disable-next-line no-empty-pattern -- Playwright requires the first fixture arg to be destructured.
test.beforeEach(({}, testInfo) => {
  test.skip(
    !process.env['DOCS_SCREENSHOTS'],
    'set DOCS_SCREENSHOTS=1 to regenerate the docs images',
  );
  test.skip(testInfo.project.name !== 'desktop', 'docs images use the desktop viewport');
});

test('docs: context feed source dialog and background knowledge', async ({
  page,
  api,
}, testInfo) => {
  // rootDir is the test directory (web/e2e).
  const images = join(testInfo.config.rootDir, '..', '..', 'docs', 'images');
  const state = await api({ loggedIn: true });
  const polled = '2026-12-07T08:45:00Z';
  state.sources.push(
    {
      id: 'src-1',
      type: 'rss',
      name: 'Demo Hosting Blog',
      config: { url: 'https://blog.example.com/feed.xml' },
      enabled: true,
      pollInterval: 60 * MINUTE_NS,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['discord', 'mastodon'],
      lastPolledAt: polled,
    },
    {
      id: 'src-2',
      type: 'context',
      name: 'Demo Hosting Backend',
      config: { url: 'https://backend.example.com/zenitcast/context.json' },
      enabled: true,
      pollInterval: 15 * MINUTE_NS,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: ['discord', 'mastodon'],
      lastPolledAt: polled,
    },
  );
  state.sourceKeys['src-2'] = 'demo-schluessel';
  state.sourceContexts['src-2'] = {
    updatedAt: polled,
    entries: [
      {
        id: 'tarife-2027',
        title: 'Tarife ab Januar 2027',
        text: 'Der Tarif „Start“ kostet ab 1. Januar 4,90 € im Monat und enthält 4 GB RAM.',
        url: 'https://www.example.com/tarife',
      },
      {
        id: 'wartung-dezember',
        title: 'Wartungsfenster im Dezember',
        text: 'Am 14.12. von 02:00 bis 04:00 Uhr werden die Server in Frankfurt gewartet.',
        url: 'https://status.example.com/wartung',
        validUntil: '2099-12-14T04:00:00Z',
      },
      {
        id: 'herbstaktion',
        title: 'Herbstaktion',
        text: '20 % Rabatt auf alle Gameserver bis Ende Oktober.',
        validUntil: '2026-10-31T23:59:59Z',
      },
    ],
  };

  await page.goto('/sources');
  const row = page.getByRole('row', { name: /Demo Hosting Backend/ });
  await expect(row).toContainText('2 Hintergrund-Einträge');

  // Source dialog of a context feed with a stored access key.
  await page.getByRole('button', { name: 'Weitere Aktionen für Demo Hosting Backend' }).click();
  await page.getByRole('menuitem', { name: 'Quelle bearbeiten' }).click();
  const dialog = page.getByRole('dialog');
  const stored = dialog.getByText('Schlüssel hinterlegt');
  await expect(stored).toBeVisible();
  // Show the access key section at the end of the dialog, with the description above it.
  await stored.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await waitForAnimations(page);
  await page.screenshot({ path: join(images, 'context-feed-source.png') });
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();

  // List summary and detail panel with the background knowledge.
  await row.getByRole('button', { name: 'Demo Hosting Backend', exact: true }).click();
  const panel = page.locator('z-panel', { hasText: 'Letzte Einträge: Demo Hosting Backend' });
  await expect(panel.getByRole('row', { name: /Herbstaktion .* Abgelaufen/ })).toBeVisible();
  await waitForAnimations(page);
  await page.screenshot({ path: join(images, 'context-feed-background.png'), fullPage: true });
});
