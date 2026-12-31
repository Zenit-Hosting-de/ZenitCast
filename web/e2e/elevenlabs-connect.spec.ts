import { checkPage, expect, expectNoHorizontalScroll, test } from './fixtures';

test.describe('ElevenLabs Direktverbindung auf /media-ai (Desktop 1280×800)', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('verbindet per API-Key, zeigt Kontingent und besteht axe-Prüfung', async ({ page, api }) => {
    const state = await api({ loggedIn: true, role: 'ADMIN' });
    await page.goto('/media-ai');

    const panel = page.locator('app-elevenlabs-panel');
    await expect(panel).toBeVisible();

    const loginLink = panel.getByRole('link', {
      name: /Bei ElevenLabs anmelden & API-Key erstellen/i,
    });
    await expect(loginLink).toBeVisible();
    await expect(loginLink).toHaveAttribute('href', 'https://elevenlabs.io/app/settings/api-keys');

    const keyInput = panel.locator('#elevenlabs-api-key-input');
    await keyInput.fill('sk_e2e_test_key_999');
    await panel.getByRole('button', { name: 'Verbinden & testen' }).click();

    await expect
      .poll(() =>
        state.requests.some(
          (r) => r.method === 'PUT' && r.path === '/media/providers/elevenlabs/key',
        ),
      )
      .toBe(true);

    await expect(panel.getByText(/Konto verbunden/i)).toBeVisible();
    await expect(panel.getByText(/98\.400/)).toBeVisible();
    await expect(panel.getByText(/creator/i)).toBeVisible();

    await checkPage(page, 'Media-AI mit verbundenem ElevenLabs-Konto (Desktop 1280×800)');
  });
});

test.describe('ElevenLabs Direktverbindung (Mobile 375×812)', () => {
  test.use({ viewport: { width: 375, height: 812 } });

  test('rendert ohne Horizontal-Overflow und ohne axe-Verstöße', async ({ page, api }) => {
    await api({ loggedIn: true, role: 'ADMIN' });
    await page.goto('/media-ai');

    const panel = page.locator('app-elevenlabs-panel');
    await expect(panel).toBeVisible();
    await expectNoHorizontalScroll(page);
    await checkPage(page, 'Media-AI ElevenLabs-Panel (Mobile 375×812)');
  });
});
