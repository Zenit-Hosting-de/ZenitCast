import { checkPage, expect, test } from './fixtures';

test('Konten: OAuth callback error is shown once and removed from the URL', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true });
  await page.goto('/accounts?error=Die%20Plattform%20hat%20die%20Anmeldung%20abgelehnt.');
  const alert = page.getByRole('alert').filter({ hasText: 'Das Konto ist nicht verbunden' });
  await expect(alert).toContainText('Die Plattform hat die Anmeldung abgelehnt.');
  await expect(page).toHaveURL(/\/accounts$/);
  await checkPage(page, 'Konten mit OAuth-Fehler');
  await alert.getByRole('button', { name: 'Hinweis schließen' }).click();
  await expect(alert).toBeHidden();
});

test('Konten: Bluesky connects with handle and app password', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/accounts');
  const platform = page.getByLabel('Plattform');
  await expect(platform.locator('option')).toHaveText([
    'Bluesky (App-Passwort)',
    'LinkedIn (OAuth)',
    'Mastodon (OAuth)',
    'Reddit (OAuth)',
    'X (OAuth)',
    'Discord (Bot / Webhook)',
  ]);
  await platform.selectOption('bluesky');
  await expect(
    page.getByText('Einstellungen → Datenschutz und Sicherheit → App-Passwörter'),
  ).toBeVisible();
  await expect(
    page.getByText('docs/USER_GUIDE.md, Abschnitt „10. Plattformen verbinden“, „Bluesky“'),
  ).toBeVisible();
  await checkPage(page, 'Konten, Bluesky');

  // Missing fields are caught locally.
  await page.getByRole('button', { name: 'Konto verbinden' }).click();
  await expect(page.getByText('Gib den Handle des Kontos ein.')).toBeVisible();

  await page.getByLabel('Handle').fill('zenit.bsky.social');
  await page.getByLabel('App-Passwort').fill('falsch');
  await page.getByRole('button', { name: 'Konto verbinden' }).click();
  await expect(
    page.getByRole('alert').filter({ hasText: 'Handle oder App-Passwort ist falsch.' }),
  ).toBeVisible();

  await page.getByLabel('App-Passwort').fill('abcd-efgh-ijkl-mnop');
  await page.getByRole('button', { name: 'Konto verbinden' }).click();
  await expect(page.getByText('Konto zenit.bsky.social verbunden')).toBeVisible();
  await expect(
    page.getByRole('row', { name: /zenit\.bsky\.social Bluesky Verbunden/ }),
  ).toBeVisible();
  expect(state.requests.filter((r) => r.path === '/accounts').at(-1)?.body).toEqual({
    platform: 'bluesky',
    displayName: '',
    settings: {},
    credentials: { identifier: 'zenit.bsky.social', appPassword: 'abcd-efgh-ijkl-mnop' },
  });

  // Test and disconnect with confirmation.
  await page.getByRole('button', { name: 'Konto zenit.bsky.social testen' }).click();
  await expect(page.getByText('Verbindung funktioniert.')).toBeVisible();
  await page.getByRole('button', { name: 'Konto zenit.bsky.social trennen' }).click();
  const dialog = page.getByRole('alertdialog').or(page.getByRole('dialog'));
  await expect(dialog).toContainText('Konto zenit.bsky.social trennen?');
  await checkPage(page, 'Konten, Trennen bestätigen');
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  expect(state.accounts).toHaveLength(1);
  await page.getByRole('button', { name: 'Konto zenit.bsky.social trennen' }).click();
  await dialog.getByRole('button', { name: 'Konto trennen' }).click();
  await expect(page.getByText('Noch kein Konto verbunden')).toBeVisible();
  expect(state.accounts).toEqual([]);
});

test('Konten: OAuth app is stored before connecting LinkedIn', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/accounts');
  const apps = page
    .locator('z-panel')
    .filter({ has: page.getByRole('heading', { name: 'OAuth-Apps' }) });
  // Mastodon registers itself and needs no app.
  await expect(apps.getByRole('heading', { level: 3 })).toHaveText(['LinkedIn', 'Reddit', 'X']);
  await expect(apps.getByLabel('Redirect-URL').first()).toHaveValue(
    'https://cast.example.com/api/oauth/linkedin/callback',
  );

  await page.getByLabel('Plattform').selectOption('linkedin');
  await expect(page.getByText('OAuth-App fehlt')).toBeVisible();
  await checkPage(page, 'Konten, LinkedIn ohne App');

  await page.locator('#oauth-linkedin-client-id').fill('li-client');
  await page.locator('#oauth-linkedin-client-secret').fill('li-secret');
  await page.getByRole('button', { name: 'App von LinkedIn speichern' }).click();
  await expect(page.getByText('App für LinkedIn gespeichert')).toBeVisible();
  await expect(page.getByText('OAuth-App fehlt')).toBeHidden();
  expect(state.requests.find((r) => r.path === '/platforms/linkedin/oauth-client')?.body).toEqual({
    clientId: 'li-client',
    clientSecret: 'li-secret',
  });
  await expect(page.locator('#oauth-linkedin-client-secret')).toHaveValue('');

  // Changing only the client ID keeps the stored secret.
  await page.locator('#oauth-linkedin-client-id').fill('li-client-2');
  await page.getByRole('button', { name: 'App von LinkedIn speichern' }).click();
  await expect
    .poll(
      () =>
        state.requests.filter((r) => r.path === '/platforms/linkedin/oauth-client').at(-1)?.body,
    )
    .toEqual({ clientId: 'li-client-2' });

  await page.getByLabel('Unternehmensseite (optional)').fill('12345');
  await page.getByRole('button', { name: 'Weiter zur Anmeldung bei LinkedIn' }).click();
  await expect(page.getByText('Konto bei LinkedIn verbunden')).toBeVisible();
  await expect(page).toHaveURL(/\/accounts$/);
  await expect(page.getByRole('row', { name: /LinkedIn Verbunden/ })).toBeVisible();
  expect(state.requests.find((r) => r.path === '/accounts/oauth/linkedin/start')?.body).toEqual({
    displayName: '',
    settings: { organizationId: '12345' },
  });
});

test('Konten: Mastodon asks for the instance address', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/accounts');
  await page.getByLabel('Plattform').selectOption('mastodon');
  await checkPage(page, 'Konten, Mastodon');
  await page.getByRole('button', { name: 'Weiter zur Anmeldung bei Mastodon' }).click();
  await expect(page.getByText('Fülle „Instanz-Adresse“ aus.')).toBeVisible();
  await page.getByLabel('Instanz-Adresse').fill('https://mastodon.social');
  await page.getByRole('button', { name: 'Weiter zur Anmeldung bei Mastodon' }).click();
  await expect(page.getByText('Konto bei Mastodon verbunden')).toBeVisible();
  expect(state.requests.find((r) => r.path === '/accounts/oauth/mastodon/start')?.body).toEqual({
    displayName: '',
    settings: { instanceUrl: 'https://mastodon.social' },
  });
});

test('Konten: Reddit sends subreddit and flair settings', async ({ page, api }) => {
  const state = await api({ loggedIn: true });
  await page.goto('/accounts');
  await page.locator('#oauth-reddit-client-id').fill('rd-client');
  await page.locator('#oauth-reddit-client-secret').fill('rd-secret');
  await page.getByRole('button', { name: 'App von Reddit speichern' }).click();
  await expect(page.getByText('App für Reddit gespeichert')).toBeVisible();

  await page.getByLabel('Plattform').selectOption('reddit');
  await page.getByLabel('Subreddit (optional)').fill('r/zenitcast');
  await page.getByLabel('User-Agent').fill('web:de.example.zenitcast:1.0 (by /u/zenit)');
  await page.getByLabel('Flair-ID (optional)').fill('  fl-123 ');
  await page.getByLabel('Flair-Text (optional)').fill('Ankündigung');
  await checkPage(page, 'Konten, Reddit');
  await page.getByRole('button', { name: 'Weiter zur Anmeldung bei Reddit' }).click();
  await expect(page.getByText('Konto bei Reddit verbunden')).toBeVisible();
  expect(state.requests.find((r) => r.path === '/accounts/oauth/reddit/start')?.body).toEqual({
    displayName: '',
    settings: {
      subreddit: 'r/zenitcast',
      userAgent: 'web:de.example.zenitcast:1.0 (by /u/zenit)',
      flairId: 'fl-123',
      flairText: 'Ankündigung',
    },
  });
});

test('Konten: Discord Bot und Legacy Webhook sind klar unterscheidbar und barrierefrei', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, discordBotConfigured: true });
  state.accounts.push(
    {
      id: 'acc-discord-bot',
      platform: 'discord',
      displayName: 'Zenit Hosting Community · #allgemein',
      settings: {
        guildId: '900100200300400501',
        guildName: 'Zenit Hosting Community',
        channelId: '800100200300400001',
        channelName: 'allgemein',
        channelType: 'text',
      },
      status: 'connected',
      createdAt: '2026-12-07T09:00:00Z',
    },
    {
      id: 'acc-discord-webhook',
      platform: 'discord',
      displayName: 'Discord News',
      settings: {},
      status: 'connected',
      createdAt: '2026-12-07T09:05:00Z',
    },
  );

  await page.goto('/accounts');
  await expect(page.getByRole('heading', { level: 1, name: 'Konten' })).toBeVisible();

  const botRow = page.getByRole('row', { name: /#allgemein/ });
  await expect(botRow).toBeVisible();
  await expect(botRow.getByText('Bot', { exact: true })).toBeVisible();
  await expect(botRow).toContainText('#allgemein · Zenit Hosting Community · Text');
  const editSettingsBtn = botRow.getByRole('button', {
    name: 'Einstellungen für Zenit Hosting Community · #allgemein bearbeiten',
  });
  await expect(editSettingsBtn).toBeVisible();

  const webhookRow = page.getByRole('row', { name: /Discord News/ });
  await expect(webhookRow).toBeVisible();
  await expect(webhookRow.getByText('Webhook (Legacy)', { exact: true })).toBeVisible();
  await expect(webhookRow.getByRole('button', { name: /Einstellungen/ })).toHaveCount(0);

  await checkPage(page, 'Konten, Discord Bot und Webhook gemischt');

  await editSettingsBtn.click();
  const settingsPanel = page.getByTestId('discord-settings-panel');
  await expect(settingsPanel).toBeVisible();
  await checkPage(page, 'Konten, Discord Bot Einstellungen Panel');

  await page.keyboard.press('Escape');
  await expect(settingsPanel).toBeHidden();
  await expect(editSettingsBtn).toBeFocused();
});
