import { checkPage, expect, test } from './fixtures';

const TRANSPARENT_PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
  'base64',
);

test('Instagram 1-Klick: ADMIN sees expanded Step 1 with copyable Redirect-URL and Meta client form when unconfigured', async ({
  page,
  api,
}, testInfo) => {
  test.skip(testInfo.project.name === 'mobile', 'Full desktop wizard journey runs on desktop project');
  await api({ loggedIn: true, metaEnabled: true });

  await page.goto('/accounts?platform=meta');
  await expect(page.getByRole('heading', { level: 1, name: 'Konten' })).toBeVisible();

  const wizard = page.getByTestId('instagram-one-click-wizard');
  await expect(wizard).toBeVisible();

  const step1 = wizard.getByTestId('ig-step1');
  await expect(step1).toBeVisible();
  await expect(step1.getByText('Schritt 1 — Meta-App (einmalig)')).toBeVisible();
  await expect(step1.getByText('Nicht eingerichtet', { exact: true })).toBeVisible();

  const redirectInput = step1.locator('#ig-redirect-uri');
  await expect(redirectInput).toHaveValue('https://cast.example.com/api/oauth/meta/callback');
  await expect(step1.getByTestId('ig-copy-redirect-btn')).toBeVisible();

  // Meta OAuth client form is mounted and visible while unconfigured.
  await expect(step1.locator('#oauth-meta-client-id')).toBeVisible();
  await expect(step1.locator('#oauth-meta-client-secret')).toBeVisible();
  await expect(
    step1.getByRole('button', { name: 'App von Meta (Facebook & Instagram) speichern' }),
  ).toBeVisible();

  // 1-Click connect button stays disabled until Meta App credentials are configured.
  const oneClickBtn = wizard.getByTestId('ig-one-click-btn');
  await expect(oneClickBtn).toBeVisible();
  await expect(oneClickBtn).toHaveText(/Mit Instagram \/ Meta verbinden \(1-Klick\)/);
  await expect(oneClickBtn).toBeDisabled();

  await checkPage(page, 'Instagram 1-Klick Wizard, uneingerichtet');
});

test('Instagram 1-Klick: ADMIN configured state collapses Step 1 and triggers discover OAuth navigation', async ({
  page,
  api,
}, testInfo) => {
  test.skip(testInfo.project.name === 'mobile', 'Full desktop wizard journey runs on desktop project');
  const state = await api({ loggedIn: true, metaEnabled: true, metaAppConfigured: true });

  await page.route('https://www.facebook.com/**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'text/html',
      body: '<!doctype html><title>Mock Meta OAuth</title><p>OAuth intercepted</p>',
    });
  });

  await page.goto('/accounts?platform=meta');
  const wizard = page.getByTestId('instagram-one-click-wizard');
  await expect(wizard).toBeVisible();

  // Step 1 auto-collapses when the Meta app is configured.
  const toggleBtn = wizard.getByTestId('ig-toggle-app-form');
  await expect(toggleBtn).toBeVisible();
  await expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
  await expect(wizard.locator('#oauth-meta-client-id')).toHaveCount(0);

  const oneClickBtn = wizard.getByTestId('ig-one-click-btn');
  await expect(oneClickBtn).toBeVisible();
  await expect(oneClickBtn).toBeEnabled();
  await expect(oneClickBtn).toHaveText(/Mit Instagram \/ Meta verbinden \(1-Klick\)/);

  await checkPage(page, 'Instagram 1-Klick Wizard, eingerichtet');

  await oneClickBtn.click();
  await expect(page).toHaveURL(/facebook\.com\/v21\.0\/dialog\/oauth/);
  await expect(page).toHaveURL(/client_id=meta-app-123456/);
  await expect(page).toHaveURL(/auth_type=rerequest/);

  expect(state.requests.some((r) => r.method === 'POST' && r.path === '/meta/instagram/discover/start')).toBe(
    true,
  );
});

test('Instagram 1-Klick: ?igDiscovery loads multi-account picker, strips URL param, preselects unconnected IG and connects', async ({
  page,
  api,
}, testInfo) => {
  test.skip(testInfo.project.name === 'mobile', 'Full desktop wizard journey runs on desktop project');
  const state = await api({
    loggedIn: true,
    metaEnabled: true,
    metaAppConfigured: true,
    metaAccounts: true,
  });

  await page.route('https://cdn.example.org/**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'image/png',
      body: TRANSPARENT_PNG,
    });
  });

  await page.goto('/accounts?igDiscovery=mock-ig-token-123');

  // Transient discovery token must be stripped from the URL.
  await expect(page).not.toHaveURL(/igDiscovery/);

  const wizard = page.getByTestId('instagram-one-click-wizard');
  const step3 = wizard.getByTestId('ig-step3');
  const list = wizard.getByTestId('ig-discovery-list');
  await expect(step3).toBeVisible();
  await expect(list).toBeVisible();

  // Page 1: unconnected IG Business account is preselected and enabled.
  const unconnectedCard = list.locator('[data-page-id="100100200300401"]');
  await expect(unconnectedCard).toContainText('@zenit.hosting');
  const unconnectedIgCheckbox = unconnectedCard.getByRole('checkbox', {
    name: 'Instagram Business @zenit.hosting verbinden',
  });
  await expect(unconnectedIgCheckbox).toBeEnabled();
  await expect(unconnectedIgCheckbox).toBeChecked();

  // Page 2: already-connected IG account shows „Bereits verbunden“ and cannot be selected again.
  const connectedCard = list.locator('[data-page-id="100100200300402"]');
  await expect(connectedCard).toContainText('@zenitcast.app');
  await expect(connectedCard.getByText('Bereits verbunden', { exact: true })).toBeVisible();
  await expect(
    connectedCard.getByRole('checkbox', { name: 'Instagram Business @zenitcast.app verbinden' }),
  ).toBeDisabled();

  // Page 3: Facebook-only page without Instagram Business account.
  const fbOnlyCard = list.locator('[data-page-id="100100200300403"]');
  await expect(fbOnlyCard).toContainText('Zenit Blog Archiv');
  await expect(fbOnlyCard).not.toContainText('Instagram Business');

  await checkPage(page, 'Instagram Multi-Account-Picker');

  const connectBtn = wizard.getByTestId('ig-connect-selected-btn');
  await expect(connectBtn).toHaveText(/Ausgewählte Konten verbinden \(1\)/);
  await connectBtn.click();

  await expect(wizard.getByTestId('ig-connect-summary')).toBeVisible();
  await expect(page.getByRole('row', { name: /@zenit\.hosting/ })).toBeVisible();

  const connectReq = state.requests.find(
    (r) => r.method === 'POST' && r.path === '/meta/instagram/connect',
  );
  expect(connectReq?.body).toEqual({
    discoveryToken: 'mock-ig-token-123',
    items: [
      {
        pageId: '100100200300401',
        target: 'instagram',
        displayName: '@zenit.hosting',
        imageUrl: 'https://cdn.example.org/ig/zenit-hosting.jpg',
      },
    ],
  });
  expect(
    state.accounts.some(
      (a) => a.platform === 'meta' && a.settings['instagramUsername'] === 'zenit.hosting',
    ),
  ).toBe(true);
});

test('Instagram 1-Klick: inline Meta settings panel edits displayName & imageUrl, saves via PATCH and closes on Escape restoring focus', async ({
  page,
  api,
}) => {
  const state = await api({
    loggedIn: true,
    metaEnabled: true,
    metaAppConfigured: true,
    metaAccounts: true,
  });

  await page.goto('/accounts');
  const editTrigger = page.getByRole('button', {
    name: 'Einstellungen für ZenitCast (@zenitcast.app) bearbeiten',
  });
  await expect(editTrigger).toBeVisible();
  await editTrigger.click();

  const panel = page.getByTestId('meta-settings-panel');
  await expect(panel).toBeVisible();

  // Escape closes the inline settings panel and restores focus to the trigger button.
  await panel.locator('#acc-meta-name').press('Escape');
  await expect(panel).toBeHidden();
  await expect(editTrigger).toBeFocused();

  // Re-open, edit displayName & imageUrl, run axe, and save via PATCH /api/meta/accounts/:id.
  await editTrigger.click();
  await expect(panel).toBeVisible();
  await panel.locator('#acc-meta-name').fill('ZenitCast Instagram DE');
  await panel.locator('#acc-meta-image-url').fill('https://cdn.example.org/ig/cover-de.jpg');

  await checkPage(page, 'Meta Konto-Einstellungen Panel');

  await panel.getByRole('button', { name: 'Speichern' }).click();
  await expect(panel).toBeHidden();
  await expect(page.getByRole('row', { name: /ZenitCast Instagram DE/ })).toBeVisible();

  const patchReq = state.requests.find(
    (r) => r.method === 'PATCH' && r.path === '/meta/accounts/acc-meta-existing',
  );
  expect(patchReq?.body).toEqual({
    displayName: 'ZenitCast Instagram DE',
    imageUrl: 'https://cdn.example.org/ig/cover-de.jpg',
  });
  const updated = state.accounts.find((a) => a.id === 'acc-meta-existing');
  expect(updated?.displayName).toBe('ZenitCast Instagram DE');
  expect(updated?.settings['imageUrl']).toBe('https://cdn.example.org/ig/cover-de.jpg');
});

test('Instagram 1-Klick: switching Meta mode to Manuell keeps manual fallback accessible', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, metaEnabled: true, metaAppConfigured: true });

  await page.goto('/accounts?platform=meta');
  await expect(page.getByTestId('instagram-one-click-wizard')).toBeVisible();

  await page.getByRole('button', { name: 'Manuell / OAuth-Dialog', exact: true }).click();
  await expect(page.getByTestId('instagram-one-click-wizard')).toBeHidden();
  await expect(page.locator('#acc-set-target')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Weiter zur Anmeldung bei Meta' })).toBeVisible();

  await checkPage(page, 'Meta Manueller Fallback');
});

test('Instagram 1-Klick: Ctrl+K Command Palette includes shortcut and navigates cleanly', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, metaEnabled: true, metaAppConfigured: true });

  await page.goto('/');
  await expect(page.getByRole('heading', { level: 1, name: 'Übersicht' })).toBeVisible();

  await page.keyboard.press('Control+k');
  const palette = page.getByTestId('command-palette');
  await expect(palette).toBeVisible();

  const input = palette.locator('#cp-input');
  await input.fill('Instagram');
  const listbox = palette.getByRole('listbox', { name: 'Navigationsziele' });
  const igItem = listbox.locator('[data-command-id="admin-instagram-one-click"]');
  await expect(igItem).toBeVisible();
  await expect(igItem).toContainText('Instagram 1-Klick verbinden');

  await igItem.click();
  await expect(palette).toBeHidden();
  await expect(page).toHaveURL(/\/accounts\?platform=meta$/);
  await expect(page.getByTestId('instagram-one-click-wizard')).toBeVisible();
});

test('Instagram RBAC: EDITOR sees read-only status without secrets, 1-Click connect or edit actions', async ({
  page,
  api,
}) => {
  await api({
    loggedIn: true,
    role: 'EDITOR',
    metaEnabled: true,
    metaAppConfigured: true,
    metaAccounts: true,
  });

  await page.goto('/accounts');
  await expect(page.getByRole('heading', { level: 1, name: 'Konten' })).toBeVisible();
  await expect(page.getByRole('row', { name: /ZenitCast \(@zenitcast\.app\)/ })).toBeVisible();

  const readonlyStatus = page.getByTestId('ig-readonly-status');
  await expect(readonlyStatus).toBeVisible();
  await expect(page.getByTestId('instagram-one-click-wizard')).toBeVisible();

  // Strictly no secret inputs, 1-Click connect button, or Meta edit actions for EDITOR.
  await expect(page.locator('#oauth-meta-client-secret')).toHaveCount(0);
  await expect(page.getByTestId('ig-one-click-btn')).toHaveCount(0);
  await expect(
    page.getByRole('button', { name: 'Einstellungen für ZenitCast (@zenitcast.app) bearbeiten' }),
  ).toHaveCount(0);

  await checkPage(page, 'Instagram Konten als EDITOR');
});

test('Instagram 1-Klick: mobile viewport (375px) has no horizontal overflow and passes axe on wizard and discovery picker', async ({
  page,
  api,
}) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await api({
    loggedIn: true,
    metaEnabled: true,
    metaAppConfigured: true,
    metaAccounts: true,
  });

  await page.route('https://cdn.example.org/**', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'image/png',
      body: TRANSPARENT_PNG,
    });
  });

  await page.goto('/accounts?igDiscovery=mobile-ig-token');
  const wizard = page.getByTestId('instagram-one-click-wizard');
  await expect(wizard).toBeVisible();
  await expect(wizard.getByTestId('ig-one-click-btn')).toBeVisible();
  await expect(wizard.getByTestId('ig-discovery-list')).toBeVisible();
  await expect(page).not.toHaveURL(/igDiscovery/);

  await checkPage(page, 'Instagram 1-Klick Wizard & Discovery Picker Mobil 375px');
});
