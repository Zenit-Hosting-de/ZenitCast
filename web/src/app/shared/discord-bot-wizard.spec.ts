import { TestBed } from '@angular/core/testing';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { DiscordBotStatus, DiscordChannel, DiscordGuild, PlatformAccount } from '../core/models';
import {
  RecordedRequest,
  Responder,
  emptyResponse,
  fakeFetch,
  jsonResponse,
} from '../core/testing';
import { DiscordBotWizard } from './discord-bot-wizard';

const NOW = '2026-12-19T00:00:00Z';

const BOT_STATUS_EMPTY: DiscordBotStatus = {
  configured: false,
  interactionsConfigured: false,
};

const BOT_STATUS_CONFIGURED: DiscordBotStatus = {
  configured: true,
  applicationId: '123456789012345678',
  interactionsConfigured: true,
  inviteUrl:
    'https://discord.com/oauth2/authorize?client_id=123456789012345678&scope=bot%20applications.commands&permissions=274878221376',
  guildCount: 2,
  commandsSyncedAt: NOW,
  botUser: {
    id: '999000111222333444',
    username: 'zenitcast-bot',
    globalName: 'ZenitCast Bot',
    avatarUrl: 'https://cdn.discordapp.com/avatars/999000111222333444/abc.png',
  },
};

const GUILDS: DiscordGuild[] = [
  { id: '111222333444555666', name: 'Zenit Community' },
  { id: '777888999000111222', name: 'Beta Server' },
];

const CHANNELS: DiscordChannel[] = [
  {
    id: '100000000000000001',
    name: 'news',
    type: 'announcement',
    parentName: 'Infos',
    topic: 'Produkt-Updates',
    canSend: true,
    canEmbed: true,
    canAttachFiles: true,
    canCreateThreads: true,
    canCrosspost: false,
    missingPermissions: ['MANAGE_MESSAGES'],
  },
  {
    id: '100000000000000002',
    name: 'ideen',
    type: 'forum',
    parentName: 'Community',
    topic: 'Feature-Wünsche',
    canSend: true,
    canEmbed: true,
    canAttachFiles: true,
    canCreateThreads: true,
    canCrosspost: false,
    missingPermissions: [],
    availableTags: [
      { id: 'tag-1', name: 'Release', emoji: '🚀' },
      { id: 'tag-2', name: 'Frage' },
    ],
  },
  {
    id: '100000000000000003',
    name: 'archiv',
    type: 'text',
    canSend: false,
    canEmbed: false,
    canAttachFiles: false,
    canCreateThreads: false,
    canCrosspost: false,
    missingPermissions: ['SEND_MESSAGES'],
  },
];

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 8; i++) {
    await Promise.resolve();
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

interface Options {
  isAdmin?: boolean;
  confirm?: boolean;
  routes?: Record<string, Responder>;
}

async function render(options: Options = {}) {
  const fake = fakeFetch({
    'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_EMPTY),
    'GET /api/discord/bot/guilds': () => jsonResponse({ guilds: GUILDS }),
    'GET /api/discord/bot/guilds/111222333444555666/channels': () =>
      jsonResponse({ channels: CHANNELS }),
    ...options.routes,
  });
  const toast = { success: vi.fn(), error: vi.fn() };
  const confirm = vi.fn(() => of(options.confirm ?? true));
  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
      { provide: ZDialog, useValue: { confirm } },
    ],
  });
  const fixture = TestBed.createComponent(DiscordBotWizard);
  fixture.componentRef.setInput('isAdmin', options.isAdmin ?? true);
  const connectedEvents: PlatformAccount[][] = [];
  fixture.componentInstance.connected.subscribe((accs) => connectedEvents.push(accs));
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const field = (id: string) => el.querySelector(`#${id}`) as HTMLInputElement | null;
  const type = (id: string, value: string) => {
    const input = field(id)!;
    input.value = value;
    input.dispatchEvent(new Event('input'));
    fixture.detectChanges();
  };
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find(
      (b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label,
    );
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url === url);
  return { fixture, el, field, type, button, sent, toast, confirm, connectedEvents };
}

describe('DiscordBotWizard', () => {
  it('renders read-only bot status for non-admins without token/key inputs or save/delete buttons', async () => {
    const { el, field, button, sent } = await render({
      isAdmin: false,
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
      },
    });
    expect(el.textContent).toContain('ZenitCast Bot');
    expect(el.textContent).toContain('2 Server');
    expect(el.textContent).toContain('Interactions aktiv');
    expect(field('dbw-app-id')).toBeNull();
    expect(field('dbw-bot-token')).toBeNull();
    expect(field('dbw-public-key')).toBeNull();
    expect(button('Speichern & prüfen')).toBeUndefined();
    expect(button('Bot-Konfiguration entfernen')).toBeUndefined();
    expect(el.querySelector('[data-testid="dbw-stepper"]')).toBeNull();
    expect(sent('GET', '/api/discord/bot/guilds')).toEqual([]);
  });

  it('validates and saves bot config, then loads guilds and channels', async () => {
    const { fixture, el, type, button, sent, toast } = await render({
      routes: {
        'PUT /api/discord/bot/config': () => jsonResponse(BOT_STATUS_CONFIGURED),
      },
    });
    button('Speichern & prüfen')!.click();
    await settle(fixture);
    expect(el.textContent).toContain('Gib die Application ID ein.');
    expect(el.textContent).toContain('Gib das Bot-Token ein.');
    expect(sent('PUT', '/api/discord/bot/config')).toEqual([]);

    type('dbw-app-id', '123456789012345678');
    type('dbw-bot-token', 'secret-token');
    type('dbw-public-key', 'abcd');
    button('Speichern & prüfen')!.click();
    await settle(fixture);

    expect(JSON.parse(String(sent('PUT', '/api/discord/bot/config')[0].body))).toEqual({
      applicationId: '123456789012345678',
      botToken: 'secret-token',
      publicKey: 'abcd',
    });
    expect(el.textContent).toContain('ZenitCast Bot');
    expect(el.textContent).toContain('2 Server');
    expect(el.textContent).toContain('news');
    expect(el.textContent).toContain('MANAGE_MESSAGES');
    expect(el.textContent).toContain('Senden nicht möglich');
    expect(toast.success).toHaveBeenCalledWith('Discord-Bot „ZenitCast Bot“ verbunden');
  });

  it('selects channels, toggles options & forum tags, connects and emits accounts', async () => {
    const created: PlatformAccount = {
      id: 'acc-discord-1',
      platform: 'discord',
      displayName: '#ideen',
      settings: {
        guildId: '111222333444555666',
        guildName: 'Zenit Community',
        channelId: '100000000000000002',
        channelName: 'ideen',
        channelType: 'forum',
      },
      status: 'connected',
      createdAt: NOW,
    };
    const { fixture, el, type, button, sent, connectedEvents } = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
        'POST /api/discord/bot/connect-channels': () =>
          jsonResponse({
            accounts: [created],
            skipped: [{ channelId: '100000000000000001', reason: 'bereits verbunden' }],
          }),
      },
    });

    // Disabled channel checkbox cannot be used
    const disabledCheckbox = el.querySelector(
      '[data-channel-id="100000000000000003"] z-checkbox input',
    ) as HTMLInputElement;
    expect(disabledCheckbox.disabled).toBe(true);

    // Select announcement + forum channel
    (
      el.querySelector(
        '[data-channel-id="100000000000000001"] z-checkbox input',
      ) as HTMLInputElement
    ).click();
    (
      el.querySelector(
        '[data-channel-id="100000000000000002"] z-checkbox input',
      ) as HTMLInputElement
    ).click();
    fixture.detectChanges();

    // Toggle forum tag & set CTA text
    const releaseTag = [...el.querySelectorAll('.dbw-tag-chip')].find((b) =>
      b.textContent?.includes('Release'),
    ) as HTMLButtonElement;
    expect(releaseTag).toBeDefined();
    releaseTag.click();
    type('dbw-opt-cta', 'Mehr lesen');
    fixture.detectChanges();

    // Click Auto-Crosspost toggle (paired via ariaLabelledby)
    const crosspostSwitch = el.querySelector(
      'z-toggle [aria-labelledby="dbw-opt-crosspost"]',
    ) as HTMLElement;
    expect(crosspostSwitch).not.toBeNull();
    crosspostSwitch.click();
    fixture.detectChanges();

    button('Ausgewählte Kanäle verbinden (2)')!.click();
    await settle(fixture);

    const payload = JSON.parse(String(sent('POST', '/api/discord/bot/connect-channels')[0].body));
    expect(payload.guildId).toBe('111222333444555666');
    expect(payload.guildName).toBe('Zenit Community');
    expect(payload.channels).toHaveLength(2);
    expect(payload.channels[0]).toMatchObject({
      channelId: '100000000000000001',
      autoCrosspost: true,
      ctaLabel: 'Mehr lesen',
    });
    expect(payload.channels[1]).toMatchObject({
      channelId: '100000000000000002',
      channelType: 'forum',
      forumTagIds: ['tag-1'],
      ctaLabel: 'Mehr lesen',
    });
    expect(el.textContent).toContain('1 Kanal verbunden.');
    expect(el.textContent).toContain('1 übersprungen (bereits verbunden).');
    expect(connectedEvents).toEqual([[created]]);
    const summaryEl = el.querySelector('[data-testid="dbw-connect-summary"]');
    expect(summaryEl).not.toBeNull();
    expect(summaryEl?.getAttribute('tabindex')).toBe('-1');
    expect(document.activeElement).toBe(summaryEl);
    expect(el.querySelector('[data-testid="dbw-stepper"]')?.textContent).toContain('1 verbunden');
  });

  it('sends a channel test message and syncs slash commands', async () => {
    const { fixture, el, button, sent } = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
        'POST /api/discord/bot/channels/100000000000000001/test-message': () =>
          jsonResponse({
            ok: true,
            messageId: 'm1',
            url: 'https://discord.com/channels/1/2/3',
            latencyMs: 120,
            message: 'Test-Nachricht gesendet.',
          }),
        'POST /api/discord/bot/commands/sync': () =>
          jsonResponse({
            ok: true,
            scope: 'global',
            commandCount: 4,
            syncedAt: '2026-12-19T01:00:00Z',
            message: 'Commands synchronisiert.',
          }),
      },
    });

    button('Test-Nachricht an news senden')!.click();
    await settle(fixture);
    expect(el.textContent).toContain('Test-Nachricht gesendet.');
    expect(el.querySelector('a[href="https://discord.com/channels/1/2/3"]')).not.toBeNull();

    button('Slash-Commands (/zenitcast) synchronisieren')!.click();
    await settle(fixture);
    expect(JSON.parse(String(sent('POST', '/api/discord/bot/commands/sync')[0].body))).toEqual({});
    expect(el.textContent).toContain('Commands synchronisiert.');
    expect(el.textContent).toContain('4 Commands');
  });

  it('deletes bot configuration only after confirmation', async () => {
    const declined = await render({
      confirm: false,
      routes: { 'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED) },
    });
    declined.button('Bot-Konfiguration entfernen')!.click();
    await settle(declined.fixture);
    expect(declined.confirm).toHaveBeenCalled();
    expect(declined.sent('DELETE', '/api/discord/bot/config')).toEqual([]);
    TestBed.resetTestingModule();

    const accepted = await render({
      confirm: true,
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
        'DELETE /api/discord/bot/config': () => emptyResponse(),
      },
    });
    accepted.button('Bot-Konfiguration entfernen')!.click();
    await settle(accepted.fixture);
    expect(accepted.sent('DELETE', '/api/discord/bot/config')).toHaveLength(1);
    expect(accepted.el.textContent).toContain('Noch kein Discord-Bot verbunden');
    expect(accepted.el.textContent).toContain('Bot-Konfiguration wurde entfernt.');
    expect(document.activeElement).toBe(accepted.field('dbw-app-id'));
  });

  it('deletes a sent channel test message and reports deletion errors inline', async () => {
    let failDelete = true;
    const { fixture, el, button, sent } = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
        'POST /api/discord/bot/channels/100000000000000001/test-message': () =>
          jsonResponse({
            ok: true,
            messageId: '987654321',
            url: 'https://discord.com/channels/1/2/987654321',
            latencyMs: 90,
            message: 'Test-Nachricht gesendet.',
          }),
        'DELETE /api/discord/bot/channels/100000000000000001/messages/987654321': () =>
          failDelete
            ? jsonResponse({ error: { code: 'bad_gateway', message: 'Löschen fehlgeschlagen.' } }, 502)
            : emptyResponse(),
      },
    });

    button('Test-Nachricht an news senden')!.click();
    await settle(fixture);
    expect(el.querySelector('a[href="https://discord.com/channels/1/2/987654321"]')).not.toBeNull();
    const deleteBtn = button('Test-Nachricht in news löschen');
    expect(deleteBtn).toBeDefined();

    // Error keeps the result and shows inline error.
    deleteBtn!.click();
    await settle(fixture);
    expect(el.textContent).toContain('Löschen fehlgeschlagen.');
    expect(el.querySelector('a[href="https://discord.com/channels/1/2/987654321"]')).not.toBeNull();

    // Retry succeeds and clears messageId/url.
    failDelete = false;
    button('Test-Nachricht in news löschen')!.click();
    await settle(fixture);
    expect(
      sent('DELETE', '/api/discord/bot/channels/100000000000000001/messages/987654321'),
    ).toHaveLength(2);
    expect(el.textContent).toContain('Test-Nachricht gelöscht');
    expect(el.querySelector('a[href="https://discord.com/channels/1/2/987654321"]')).toBeNull();
    expect(button('Test-Nachricht in news löschen')).toBeUndefined();
  });

  it('sends a test review card from Bot-Extras when reviewChannelId is set', async () => {
    const empty = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
      },
    });
    expect(empty.button('Test-Review-Karte senden')).toBeUndefined();
    TestBed.resetTestingModule();

    let fail = false;
    const { fixture, el, button, sent } = await render({
      routes: {
        'GET /api/discord/bot/status': () =>
          jsonResponse({ ...BOT_STATUS_CONFIGURED, reviewChannelId: '100000000000000001' }),
        'POST /api/discord/bot/review/test': () =>
          fail
            ? jsonResponse({ error: { code: 'bad_gateway', message: 'Review-Kanal nicht erreichbar.' } }, 502)
            : jsonResponse({
                ok: true,
                messageId: 'rev-1',
                url: 'https://discord.com/channels/1/2/rev-1',
                latencyMs: 145,
                message: 'Test-Review-Karte gesendet.',
              }),
      },
    });

    const reviewBtn = button('Test-Review-Karte senden');
    expect(reviewBtn).toBeDefined();
    reviewBtn!.click();
    await settle(fixture);
    expect(sent('POST', '/api/discord/bot/review/test')).toHaveLength(1);
    expect(el.textContent).toContain('Test-Review-Karte gesendet.');
    expect(el.querySelector('a[href="https://discord.com/channels/1/2/rev-1"]')).not.toBeNull();

    fail = true;
    button('Test-Review-Karte senden')!.click();
    await settle(fixture);
    expect(el.textContent).toContain('Review-Kanal nicht erreichbar.');
  });

  it('shows clear empty state and refresh action when a guild returns zero channels', async () => {
    let callCount = 0;
    const { fixture, el, button, field, sent } = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
        'GET /api/discord/bot/guilds/111222333444555666/channels': () => {
          callCount += 1;
          return jsonResponse({ channels: callCount === 1 ? [] : CHANNELS });
        },
      },
    });

    expect(el.querySelector('[data-testid="dbw-empty-channels"]')).not.toBeNull();
    expect(el.textContent).toContain('Keine beschreibbaren Kanäle auf diesem Server gefunden');
    expect(field('dbw-channel-search')).toBeNull();
    expect(button('Ausgewählte Kanäle verbinden (0)')).toBeUndefined();

    button('Kanäle aktualisieren')!.click();
    await settle(fixture);
    expect(sent('GET', '/api/discord/bot/guilds/111222333444555666/channels')).toHaveLength(2);
    expect(el.querySelector('[data-testid="dbw-empty-channels"]')).toBeNull();
    expect(field('dbw-channel-search')).not.toBeNull();
  });

  it('shows warning state when guild has only unpublishable channels and keeps permissions visible', async () => {
    const blockedOnly: DiscordChannel[] = [
      {
        id: '200000000000000001',
        name: 'nur-lesen',
        type: 'text',
        canSend: false,
        canEmbed: false,
        canAttachFiles: false,
        canCreateThreads: false,
        canCrosspost: false,
        missingPermissions: ['SEND_MESSAGES', 'VIEW_CHANNEL'],
      },
    ];
    const { fixture, el, button, sent } = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
        'GET /api/discord/bot/guilds/111222333444555666/channels': () =>
          jsonResponse({ channels: blockedOnly }),
      },
    });

    const alert = el.querySelector('[data-testid="dbw-no-publishable-alert"]');
    expect(alert).not.toBeNull();
    expect(alert?.textContent).toContain('0 beschreibbare Kanäle');
    expect(el.querySelector('[data-testid="dbw-channel-progress"]')).toBeNull();
    expect(button('Ausgewählte Kanäle verbinden (0)')).toBeUndefined();
    expect(el.textContent).toContain('nur-lesen');
    expect(el.textContent).toContain('SEND_MESSAGES, VIEW_CHANNEL');

    button('Kanäle aktualisieren')!.click();
    await settle(fixture);
    expect(sent('GET', '/api/discord/bot/guilds/111222333444555666/channels')).toHaveLength(2);
  });

  it('shows channel readiness progress bar and resets empty search filters with focus return', async () => {
    const { fixture, el, type, button, field } = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
      },
    });

    const progress = el.querySelector('[data-testid="dbw-channel-progress"]');
    expect(progress).not.toBeNull();
    expect(progress?.textContent).toContain('2 von 3 Kanälen bereit');
    expect(progress?.textContent).toContain('1 ohne Sende-Rechte');
    const bar = progress?.querySelector('[role="progressbar"]');
    expect(bar?.getAttribute('aria-valuenow')).toBe('67');
    expect(bar?.getAttribute('aria-valuemin')).toBe('0');
    expect(bar?.getAttribute('aria-valuemax')).toBe('100');

    type('dbw-channel-search', 'does-not-exist');
    await settle(fixture);
    expect(el.querySelector('[data-testid="dbw-empty-filtered"]')).not.toBeNull();

    button('Filter zurücksetzen')!.click();
    await settle(fixture);
    expect(field('dbw-channel-search')?.value).toBe('');
    expect(document.activeElement).toBe(field('dbw-channel-search'));
    expect(el.querySelector('[data-testid="dbw-empty-filtered"]')).toBeNull();
  });

  it('lists all 9 /zenitcast slash commands in Bot-Extras before syncing', async () => {
    const { el } = await render({
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
      },
    });

    const list = el.querySelector('[data-testid="dbw-slash-commands"]');
    expect(list).not.toBeNull();
    expect(list?.getAttribute('aria-label')).toBe('Registrierte Slash-Commands');
    const items = [...(list?.querySelectorAll('li') ?? [])];
    expect(items).toHaveLength(9);
    const commands = items.map((li) => li.querySelector('code')?.textContent?.trim());
    expect(commands).toEqual([
      '/zenitcast status',
      '/zenitcast queue',
      '/zenitcast next',
      '/zenitcast idea',
      '/zenitcast help',
      '/zenitcast hilfe',
      '/zenitcast gutschein',
      '/zenitcast tarife',
      '/zenitcast support',
    ]);
  });

  it('clears stale channel filters and shows step 1 active after deleting config', async () => {
    const { fixture, el, type, button } = await render({
      confirm: true,
      routes: {
        'GET /api/discord/bot/status': () => jsonResponse(BOT_STATUS_CONFIGURED),
        'DELETE /api/discord/bot/config': () => emptyResponse(),
      },
    });

    expect(el.querySelector('[data-testid="dbw-stepper"] [aria-current="step"]')?.textContent).toContain(
      'Kanäle verbinden',
    );
    type('dbw-channel-search', 'news');
    button('Bot-Konfiguration entfernen')!.click();
    await settle(fixture);

    expect(el.querySelector('[data-testid="dbw-stepper"] [aria-current="step"]')?.textContent).toContain(
      'Bot verbinden',
    );
    expect(el.querySelector('[data-testid="dbw-channel-progress"]')).toBeNull();
  });
});
