import { checkPage, expect, test } from './fixtures';

const APP_ID = '123456789012345678';
const BOT_TOKEN = 'test-discord-bot-token-not-real';
const PUBLIC_KEY = 'a'.repeat(64);

test('Discord Bot: ADMIN completes zero-friction setup, connects channels, tests & syncs commands', async ({
  page,
  api,
}, testInfo) => {
  test.skip(
    testInfo.project.name === 'mobile',
    'Full desktop wizard journey runs on desktop project',
  );
  const state = await api({ loggedIn: true });

  await page.goto('/accounts');
  await expect(page.getByRole('heading', { level: 1, name: 'Konten' })).toBeVisible();

  // Select Discord: Bot mode (recommended) is active by default without switching.
  await page.getByLabel('Plattform').selectOption('discord');

  const wizard = page.getByTestId('discord-bot-wizard');
  await expect(wizard).toBeVisible();
  await expect(page.getByRole('button', { name: /Discord Bot/ })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await expect(page.getByRole('button', { name: /Einfacher Webhook \(Legacy\)/ })).toHaveAttribute(
    'aria-pressed',
    'false',
  );
  await expect(wizard.getByText('Schritt 1 — Bot einmalig verbinden (~30 Sek.)')).toBeVisible();
  await expect(wizard.getByText('Noch kein Discord-Bot verbunden')).toBeVisible();
  await checkPage(page, 'Discord Bot Wizard, uneingerichtet');

  // Enter credentials and save + verify.
  await wizard.locator('#dbw-app-id').fill(APP_ID);
  await wizard.locator('#dbw-bot-token').fill(BOT_TOKEN);
  await wizard.locator('#dbw-public-key').fill(PUBLIC_KEY);
  await wizard.getByRole('button', { name: 'Speichern & prüfen' }).click();

  const statusCard = wizard.getByTestId('discord-bot-status-card');
  await expect(statusCard).toContainText('ZenitCast');
  await expect(statusCard).toContainText('2 Server');
  await expect(statusCard).toContainText('Interactions aktiv');

  // Write-only secret fields must be cleared after saving.
  await expect(wizard.locator('#dbw-bot-token')).toHaveValue('');
  await expect(wizard.locator('#dbw-public-key')).toHaveValue('');

  // Invite URL link points to Discord OAuth2 least-privilege authorize URL.
  const inviteLink = wizard.getByRole('link', { name: 'Bot auf Discord-Server einladen' });
  await expect(inviteLink).toBeVisible();
  await expect(inviteLink).toHaveAttribute('href', /discord\.com\/oauth2\/authorize/);
  await expect(inviteLink).toHaveAttribute('href', new RegExp(`client_id=${APP_ID}`));

  // Live bot connection test.
  await wizard.getByRole('button', { name: 'Verbindung testen' }).click();
  await expect(wizard.getByText(/Bot „ZenitCast Bot“ erreichbar/)).toBeVisible();

  // Select guild and inspect channel types + permission warnings.
  const guildSelect = wizard.locator('#dbw-guild');
  await expect(guildSelect).toBeVisible();
  await guildSelect.selectOption('900100200300400501');

  const channelList = wizard.getByRole('list', { name: 'Verfügbare Discord-Kanäle' });
  await expect(channelList).toContainText('allgemein');
  await expect(channelList).toContainText('ankuendigungen');
  await expect(channelList).toContainText('Manage Messages');
  await expect(channelList).toContainText('produkt-updates');
  await expect(channelList).toContainText('archiv-gesperrt');

  // Locked channel without Send Messages cannot be selected.
  const lockedCheckbox = channelList.getByRole('checkbox', {
    name: 'Kanal archiv-gesperrt auswählen',
  });
  await expect(lockedCheckbox).toBeDisabled();

  await checkPage(page, 'Discord Bot Wizard, Kanäle geladen');

  // Multi-select a text channel and a forum channel; verify forum tags appear.
  await channelList.getByRole('checkbox', { name: 'Kanal allgemein auswählen' }).check();
  await channelList.getByRole('checkbox', { name: 'Kanal produkt-updates auswählen' }).check();
  await expect(wizard.getByText('Standard-Forum-Tags für ausgewählte Forum-Kanäle')).toBeVisible();
  await wizard.getByRole('button', { name: /Release/ }).click();

  await wizard.getByRole('button', { name: 'Ausgewählte Kanäle verbinden (2)' }).click();
  await expect(wizard.getByText('Kanäle verarbeitet')).toBeVisible();

  // Both connected Discord Bot channels appear in the accounts table.
  await expect(page.getByRole('row', { name: /#allgemein/ })).toBeVisible();
  await expect(page.getByRole('row', { name: /#produkt-updates/ })).toBeVisible();
  expect(state.accounts).toHaveLength(2);
  expect(state.accounts.some((a) => a.settings['channelType'] === 'forum')).toBe(true);

  // Send inline test message on #allgemein and delete it in 1 click.
  await channelList.getByRole('button', { name: 'Test-Nachricht an allgemein senden' }).click();
  await expect(channelList.getByText(/Test-Nachricht erfolgreich gesendet\./)).toBeVisible();
  await channelList.getByRole('button', { name: 'Test-Nachricht in allgemein löschen' }).click();
  await expect(channelList.getByText('Test-Nachricht gelöscht')).toBeVisible();

  // Edit inline settings of the connected Discord Bot account (#allgemein).
  await page
    .getByRole('button', {
      name: 'Einstellungen für Zenit Hosting Community · #allgemein bearbeiten',
    })
    .click();
  const settingsPanel = page.getByTestId('discord-settings-panel');
  await expect(settingsPanel).toBeVisible();
  await settingsPanel.locator('#acc-ds-cta').fill('Jetzt lesen');
  await checkPage(page, 'Discord Bot Konto-Einstellungen Panel');
  await settingsPanel.getByRole('button', { name: 'Speichern' }).click();
  await expect(settingsPanel).toBeHidden();
  await expect(
    page.getByText('Einstellungen für Zenit Hosting Community · #allgemein gespeichert'),
  ).toBeVisible();
  expect(
    state.accounts.find((a) => a.settings['channelName'] === 'allgemein')?.settings['ctaLabel'],
  ).toBe('Jetzt lesen');

  // Open Bot-Extras, save a Review-Kanal-ID, send a test review card, and sync slash commands.
  await wizard.getByText('Bot-Extras (Slash-Commands & Team-Review)').click();
  await wizard.locator('#dbw-extra-channel').fill('800100200300400001');
  await wizard.getByRole('button', { name: 'Bot-Extras speichern' }).click();
  await expect(wizard.getByText('Bot-Extras gespeichert.')).toBeVisible();
  await wizard.getByRole('button', { name: 'Test-Review-Karte senden' }).click();
  await expect(wizard.getByText(/Test-Review-Karte gesendet/)).toBeVisible();

  await wizard.getByRole('button', { name: 'Slash-Commands (/zenitcast) synchronisieren' }).click();
  await expect(wizard.getByText(/Slash-Command \/zenitcast global synchronisiert\./)).toBeVisible();

  // Confirm no write-only secret leaked into response-driven UI or state.
  const domText = await page.locator('body').innerText();
  expect(domText).not.toContain(BOT_TOKEN);
  expect(domText).not.toContain(PUBLIC_KEY);
  const serializedAccounts = JSON.stringify(state.accounts);
  expect(serializedAccounts).not.toContain(BOT_TOKEN);
  expect(serializedAccounts).not.toContain(PUBLIC_KEY);
  expect(state.requests.find((r) => r.path === '/discord/bot/config')?.method).toBe('PUT');
  expect(state.requests.some((r) => r.method === 'DELETE' && /\/messages\//.test(r.path))).toBe(
    true,
  );
  expect(
    state.requests.some((r) => r.method === 'PATCH' && /^\/discord\/bot\/accounts\//.test(r.path)),
  ).toBe(true);
  expect(
    state.requests.some((r) => r.method === 'POST' && r.path === '/discord/bot/review/test'),
  ).toBe(true);
  await checkPage(page, 'Discord Bot Wizard, abgeschlossen mit Extras');
});

test('Discord Webhook (Legacy): still connects cleanly via switcher', async ({ page, api }) => {
  const state = await api({ loggedIn: true });

  await page.goto('/accounts');
  await page.getByLabel('Plattform').selectOption('discord');
  await page.getByRole('button', { name: /Einfacher Webhook \(Legacy\)/ }).click();

  await page.getByLabel('Anzeigename').fill('Discord News');
  await page
    .getByLabel('Webhook-Adresse')
    .fill('https://discord.example/api/webhooks/123456789/mock-webhook-placeholder');
  await page.getByRole('button', { name: 'Konto verbinden' }).click();

  await expect(page.getByText('Konto Discord News verbunden')).toBeVisible();
  const webhookRow = page.getByRole('row', { name: /Discord News/ });
  await expect(webhookRow).toBeVisible();
  await expect(webhookRow.getByText('Webhook (Legacy)', { exact: true })).toBeVisible();
  await expect(webhookRow.getByRole('button', { name: /Einstellungen/ })).toHaveCount(0);
  expect(state.accounts.at(-1)?.platform).toBe('discord');
  const connectReq = state.requests.find((r) => r.method === 'POST' && r.path === '/accounts');
  expect(connectReq?.body).toMatchObject({
    platform: 'discord',
    displayName: 'Discord News',
    credentials: {
      webhookUrl: 'https://discord.example/api/webhooks/123456789/mock-webhook-placeholder',
    },
  });
  await checkPage(page, 'Discord Legacy Webhook verbunden');
});

test('Discord RBAC: EDITOR sees read-only Bot status without Bot-Token, Public Key, Save or Delete', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, role: 'EDITOR', discordBotConfigured: true });
  state.accounts.push({
    id: 'acc-discord-1',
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
  });

  await page.goto('/accounts');
  await expect(page.getByRole('heading', { level: 1, name: 'Konten' })).toBeVisible();
  await expect(page.getByRole('row', { name: /#allgemein/ })).toBeVisible();
  await expect(page.getByText('Bot', { exact: true }).first()).toBeVisible();

  // Read-only Discord Bot status panel/wizard is visible with bot metadata.
  await expect(page.getByRole('heading', { level: 2, name: 'Discord-Bot' })).toBeVisible();
  const wizard = page.getByTestId('discord-bot-wizard');
  await expect(wizard).toBeVisible();
  await expect(wizard.getByText('Verbunden', { exact: true })).toBeVisible();
  const statusCard = wizard.getByTestId('discord-bot-status-card');
  await expect(statusCard).toContainText('ZenitCast');
  await expect(statusCard).toContainText('2 Server');
  await expect(statusCard).toContainText('Interactions aktiv');

  // Strictly no secret inputs, channel/guild selectors or admin mutation actions for EDITOR.
  await expect(page.locator('#dbw-bot-token')).toHaveCount(0);
  await expect(page.locator('#dbw-public-key')).toHaveCount(0);
  await expect(page.locator('#dbw-guild')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Speichern & prüfen' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Bot-Konfiguration entfernen' })).toHaveCount(0);

  await checkPage(page, 'Discord Konten als EDITOR');
});

test('Discord Bot Wizard: mobile viewport (375x812) has no horizontal overflow and passes axe', async ({
  page,
  api,
}) => {
  await page.setViewportSize({ width: 375, height: 812 });
  await api({ loggedIn: true, discordBotConfigured: true });

  await page.goto('/accounts');
  await page.getByLabel('Plattform').selectOption('discord');

  const wizard = page.getByTestId('discord-bot-wizard');
  await expect(wizard.getByTestId('discord-bot-status-card')).toContainText('ZenitCast');
  await expect(wizard.getByRole('list', { name: 'Verfügbare Discord-Kanäle' })).toContainText(
    'ankuendigungen',
  );

  await checkPage(page, 'Discord Bot Wizard Mobil 375x812');
});

test('Review-Editor: Discord draft renders live Discord preview with embed, badges & passes axe', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, discordBotConfigured: true, discordDraft: true });

  await page.goto('/review/draft-discord');
  await expect(
    page.getByRole('heading', { level: 1, name: 'Neue Funktion: Zeitslots' }),
  ).toBeVisible();

  const preview = page.getByTestId('discord-preview');
  await expect(preview).toBeVisible();
  await expect(preview.getByTestId('discord-embed')).toBeVisible();
  await expect(preview).toContainText('ankuendigungen');
  await expect(preview).toContainText('ZenitCast');
  await expect(preview.getByTestId('discord-cta-button')).toContainText('Mehr erfahren');
  await expect(preview.getByTestId('discord-crosspost-badge')).toBeVisible();
  await expect(preview.getByTestId('discord-autothread-badge')).toBeVisible();
  await expect(preview.getByLabel('Bot-Konto')).toBeVisible();
  await expect(preview.getByTestId('discord-quick-options')).toBeVisible();

  await checkPage(page, 'Review-Editor Discord Preview');
});

test('Review-Editor: Discord preview warns on unselected ready media and clears once selected', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, discordBotConfigured: true, discordDraft: true });

  const mediaId = 'media-discord-unsel';
  const altText = 'Release-Grafik Zeitslots';
  let selected = false;
  const makeAsset = () => ({
    id: mediaId,
    draftId: 'draft-discord',
    kind: 'image' as const,
    status: 'ready' as const,
    source: 'upload' as const,
    altText,
    mimeType: 'image/png',
    sizeBytes: 1024,
    width: 1200,
    height: 675,
    selected,
    sortOrder: 0,
    createdAt: '2026-12-07T09:00:00Z',
    updatedAt: '2026-12-07T09:00:00Z',
  });
  const transparentPng = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
    'base64',
  );

  // Local route overrides keep mock-api.ts untouched and make state transitions deterministic.
  await page.route('**/api/drafts/draft-discord/media', async (route) => {
    if (route.request().method() === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ items: [makeAsset()] }),
      });
      return;
    }
    await route.fallback();
  });

  await page.route(`**/api/media/${mediaId}`, async (route) => {
    const method = route.request().method();
    if (method === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'image/png',
        body: transparentPng,
      });
      return;
    }
    if (method === 'PATCH') {
      const body = route.request().postDataJSON() as { selected?: boolean };
      if (typeof body.selected === 'boolean') {
        selected = body.selected;
      }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(makeAsset()),
      });
      return;
    }
    await route.fallback();
  });

  await page.goto('/review/draft-discord');
  const preview = page.getByTestId('discord-preview');
  await expect(preview).toBeVisible();

  const warning = preview.getByTestId('discord-unselected-media-warning');
  await expect(warning).toBeVisible();
  await expect(warning).toContainText('Medien noch nicht ausgewählt');
  await expect(preview.locator(`img[alt="${altText}"]`)).toHaveCount(0);

  await checkPage(page, 'Review-Editor Discord Warnung bei nicht ausgewählten Medien');

  const selectCheckbox = page.getByRole('checkbox', {
    name: new RegExp(`Für Post verwenden:.*${altText}`),
  });
  await selectCheckbox.check();

  await expect(warning).toBeHidden();
  await expect(preview.locator(`img[alt="${altText}"]`)).toBeVisible();
  await expect(preview.getByTestId('discord-alt-badge')).toContainText('Alt-Text vorhanden');
  await checkPage(page, 'Review-Editor Discord Vorschau mit ausgewähltem Medium');
});

test('Review-Editor: Discord Legacy Webhook preview omits Bot badges and quick options', async ({
  page,
  api,
}) => {
  const state = await api({ loggedIn: true, discordBotConfigured: false, discordDraft: true });
  state.accounts.push({
    id: 'acc-discord-webhook',
    platform: 'discord',
    displayName: 'Discord News Webhook',
    settings: {},
    status: 'connected',
    createdAt: '2026-12-07T09:00:00Z',
  });
  const discordDraft = state.drafts.find((d) => d.id === 'draft-discord');
  expect(discordDraft).toBeDefined();
  discordDraft!.accountId = 'acc-discord-webhook';

  await page.goto('/review/draft-discord');
  const preview = page.getByTestId('discord-preview');
  await expect(preview).toBeVisible();
  await expect(preview).toContainText('Discord News Webhook');
  await expect(preview.getByLabel('Bot-Konto')).toHaveCount(0);
  await expect(preview.getByTestId('discord-quick-options')).toHaveCount(0);
  await expect(preview.getByTestId('discord-crosspost-badge')).toHaveCount(0);
  await expect(preview.getByTestId('discord-autothread-badge')).toHaveCount(0);
  await expect(preview.getByTestId('discord-cta-button')).toHaveCount(0);
  await expect(preview.getByTestId('discord-embed')).toBeVisible();

  await checkPage(page, 'Review-Editor Discord Legacy Webhook Vorschau');
});

test('Review-Editor: interactive Discord options persist across save and reload', async ({
  page,
  api,
}, testInfo) => {
  test.skip(
    testInfo.project.name === 'mobile',
    'Full interactive options persistence test runs on desktop project',
  );
  await api({ loggedIn: true, discordBotConfigured: true, discordDraft: true });

  await page.goto('/review/draft-discord');
  const preview = page.getByTestId('discord-preview');
  await expect(preview).toBeVisible();

  await preview.getByTestId('discord-auto-reactions-input').fill('🔥, 🚀');
  const voucherSelect = preview.getByTestId('discord-voucher-select');
  if ((await voucherSelect.count()) > 0) {
    await voucherSelect.selectOption({ index: 1 });
  } else {
    await preview.getByTestId('discord-voucher-input').fill('winter-2026');
  }
  await preview.getByTestId('discord-help-toggle').click();
  await preview.getByTestId('discord-feedback-toggle').click();

  await expect(preview.getByTestId('discord-action-row')).toBeVisible();
  await expect(preview.getByTestId('discord-voucher-button')).toBeVisible();
  await expect(preview.getByTestId('discord-help-button')).toBeVisible();
  await expect(preview.getByTestId('discord-feedback-button')).toBeVisible();
  await expect(preview.getByTestId('discord-reaction-pill')).toHaveCount(2);

  await checkPage(page, 'Review-Editor Discord interaktive Optionen vor Speichern');

  await page.getByRole('button', { name: 'Speichern' }).click();
  await expect(page.locator('z-toast-outlet').getByText('Entwurf gespeichert')).toBeVisible();

  await page.reload();
  const reloadedPreview = page.getByTestId('discord-preview');
  await expect(reloadedPreview).toBeVisible();
  await expect(reloadedPreview.getByTestId('discord-auto-reactions-input')).toHaveValue('🔥, 🚀');
  await expect(reloadedPreview.getByTestId('discord-voucher-button')).toBeVisible();
  await expect(reloadedPreview.getByTestId('discord-help-button')).toBeVisible();
  await expect(reloadedPreview.getByTestId('discord-feedback-button')).toBeVisible();
  await expect(reloadedPreview.getByTestId('discord-reaction-pill')).toHaveCount(2);
});
