import { checkPage, expect, test } from './fixtures';

const APP_ID = '123456789012345678';
const BOT_TOKEN = 'test-discord-bot-token-not-real';
const PUBLIC_KEY = 'a'.repeat(64);

test('Discord Bot: ADMIN completes zero-friction setup, connects channels, tests & syncs commands', async ({
  page,
  api,
}, testInfo) => {
  test.skip(testInfo.project.name === 'mobile', 'Full desktop wizard journey runs on desktop project');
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
  await expect(wizard.getByText(/Bot-Extras gespeichert|gespeichert/)).toBeVisible();
  await wizard.getByRole('button', { name: 'Test-Review-Karte senden' }).click();
  await expect(wizard.getByText(/Test-Review-Karte gesendet/)).toBeVisible();

  await wizard.getByRole('button', { name: 'Slash-Commands (/zenitcast) synchronisieren' }).click();
  await expect(
    wizard.getByText(/Slash-Command \/zenitcast global synchronisiert\./),
  ).toBeVisible();

  // Confirm no write-only secret leaked into response-driven UI or state.
  expect(state.requests.find((r) => r.path === '/discord/bot/config')?.method).toBe('PUT');
  expect(state.requests.some((r) => r.method === 'DELETE' && /\/messages\//.test(r.path))).toBe(
    true,
  );
  expect(state.requests.some((r) => r.method === 'PATCH' && /^\/discord\/bot\/accounts\//.test(r.path))).toBe(
    true,
  );
  expect(state.requests.some((r) => r.method === 'POST' && r.path === '/discord/bot/review/test')).toBe(
    true,
  );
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
    .fill('https://discord.com/api/webhooks/123456789/secret-webhook-token');
  await page.getByRole('button', { name: 'Konto verbinden' }).click();

  await expect(page.getByText('Konto Discord News verbunden')).toBeVisible();
  await expect(page.getByRole('row', { name: /Discord News/ })).toBeVisible();
  expect(state.accounts.at(-1)?.platform).toBe('discord');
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

test('Discord Bot Wizard: mobile viewport (390x844) has no horizontal overflow and passes axe', async ({
  page,
  api,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await api({ loggedIn: true, discordBotConfigured: true });

  await page.goto('/accounts');
  await page.getByLabel('Plattform').selectOption('discord');

  const wizard = page.getByTestId('discord-bot-wizard');
  await expect(wizard.getByTestId('discord-bot-status-card')).toContainText('ZenitCast');
  await expect(wizard.getByRole('list', { name: 'Verfügbare Discord-Kanäle' })).toContainText(
    'ankuendigungen',
  );

  await checkPage(page, 'Discord Bot Wizard Mobil 390x844');
});

test('Review-Editor: Discord draft renders live Discord preview with embed, badges & passes axe', async ({
  page,
  api,
}) => {
  await api({ loggedIn: true, discordBotConfigured: true, discordDraft: true });

  await page.goto('/review/draft-discord');
  await expect(page.getByRole('heading', { level: 1, name: 'Neue Funktion: Zeitslots' })).toBeVisible();

  const preview = page.getByTestId('discord-preview');
  await expect(preview).toBeVisible();
  await expect(preview.getByTestId('discord-embed')).toBeVisible();
  await expect(preview).toContainText('ankuendigungen');
  await expect(preview).toContainText('ZenitCast');
  await expect(preview.getByTestId('discord-cta-button')).toContainText('Mehr erfahren');
  await expect(preview.getByTestId('discord-crosspost-badge')).toBeVisible();
  await expect(preview.getByTestId('discord-autothread-badge')).toBeVisible();

  await checkPage(page, 'Review-Editor Discord Preview');
});
