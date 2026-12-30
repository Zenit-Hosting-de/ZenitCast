import { checkPage, expect, expectNoHorizontalScroll, test } from './fixtures';

test.describe('KI-Kommentar pro Beitrag auf /review/:id (Desktop 1280×800)', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('sendet KI-Kommentar für neues Bild, protokolliert im Verlauf und besteht axe-Prüfung', async ({
    page,
    api,
  }) => {
    const state = await api({ loggedIn: true, role: 'EDITOR' });
    await page.goto('/review/draft-1');

    const panel = page.locator('app-draft-ai-comment');
    await expect(panel).toBeVisible();
    await expect(
      panel.getByRole('heading', { name: 'KI-Kommentar für diesen Beitrag' }),
    ).toBeVisible();

    const textarea = panel.locator('#draft-ai-comment-input');
    await textarea.fill('Anderes Bild: dunkle Minecraft-Welt bei Nacht statt Textkarte');

    await panel.getByRole('button', { name: 'Neues Bild erstellen' }).click();

    await expect
      .poll(() =>
        state.requests.some((r) => r.method === 'POST' && r.path === '/drafts/draft-1/ai-comment'),
      )
      .toBe(true);

    const req = state.requests.find(
      (r) => r.method === 'POST' && r.path === '/drafts/draft-1/ai-comment',
    );
    expect(req?.body).toMatchObject({
      comment: 'Anderes Bild: dunkle Minecraft-Welt bei Nacht statt Textkarte',
      target: 'image',
    });

    await expect(
      panel.getByText(/Neues Bild wird mit deinem KI-Kommentar erstellt/i),
    ).toBeVisible();
    await expect(
      panel.getByText(/dunkle Minecraft-Welt bei Nacht statt Textkarte/i).first(),
    ).toBeVisible();

    await checkPage(page, 'Review-Editor mit KI-Kommentar (Desktop 1280×800)');
  });
});

test.describe('KI-Kommentar pro Beitrag (Mobile 375×812)', () => {
  test.use({ viewport: { width: 375, height: 812 } });

  test('rendert ohne Horizontal-Overflow und ohne axe-Verstöße', async ({ page, api }) => {
    await api({ loggedIn: true, role: 'EDITOR' });
    await page.goto('/review/draft-1');

    const panel = page.locator('app-draft-ai-comment');
    await expect(panel).toBeVisible();
    await expectNoHorizontalScroll(page);
    await checkPage(page, 'Review-Editor mit KI-Kommentar (Mobile 375×812)');
  });
});
