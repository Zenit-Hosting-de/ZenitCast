import { TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { PlatformAccount, PlatformInfo, Role } from '../core/models';
import { Session } from '../core/session';
import {
  RecordedRequest,
  Responder,
  emptyResponse,
  fakeFetch,
  jsonResponse,
} from '../core/testing';
import { AccountsPage } from './accounts';
import { redirectWarning } from './oauth-client-form';

const NOW = '2026-12-07T09:00:00Z';

function platform(id: string, displayName: string, auth: PlatformInfo['auth']): PlatformInfo {
  return { id, displayName, capabilities: {}, auth };
}

const PLATFORMS = [
  platform('discord', 'Discord', 'webhook'),
  platform('bluesky', 'Bluesky', 'app-password'),
  platform('mastodon', 'Mastodon', 'oauth'),
  platform('x', 'X', 'oauth'),
  platform('meta', 'Meta', 'oauth'),
];

const ACCOUNT: PlatformAccount = {
  id: 'a1',
  platform: 'discord',
  displayName: 'Ankündigungen',
  settings: {},
  status: 'connected',
  createdAt: NOW,
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

interface Options {
  role?: Role;
  routes?: Record<string, Responder>;
  confirm?: boolean;
  inputs?: Record<string, string>;
}

async function render(options: Options = {}) {
  const fake = fakeFetch({
    'GET /api/accounts': () => jsonResponse([ACCOUNT]),
    'GET /api/platforms': () => jsonResponse(PLATFORMS),
    'GET /api/discord/bot/status': () =>
      jsonResponse({ configured: false, interactionsConfigured: false }),
    'GET /api/meta/instagram/status': () =>
      jsonResponse({
        appConfigured: false,
        publicMediaReady: true,
        connectedInstagramCount: 0,
        connectedFacebookCount: 0,
        accounts: [],
      }),
    'GET /api/platforms/x/oauth-client': () =>
      jsonResponse({ clientId: '', configured: false, redirectUri: 'https://z/cb' }),
    'GET /api/platforms/meta/oauth-client': () =>
      jsonResponse({
        clientId: '',
        configured: false,
        redirectUri: `${globalThis.location.origin}/api/oauth/meta/callback`,
      }),
    ...options.routes,
  });
  const toast = { success: vi.fn(), error: vi.fn() };
  const confirm = vi.fn(() => of(options.confirm ?? true));
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
      { provide: ZDialog, useValue: { confirm } },
    ],
  });
  TestBed.inject(Session).user.set({
    id: 'u1',
    username: 'u',
    displayName: 'U',
    role: options.role ?? 'ADMIN',
    active: true,
    createdAt: NOW,
  });
  const navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const fixture = TestBed.createComponent(AccountsPage);
  for (const [name, value] of Object.entries(options.inputs ?? {})) {
    fixture.componentRef.setInput(name, value);
  }
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const field = (id: string) => el.querySelector(`#${id}`) as HTMLInputElement;
  const type = (id: string, value: string) => {
    field(id).value = value;
    field(id).dispatchEvent(new Event('input'));
    fixture.detectChanges();
  };
  const choose = (value: string) => {
    const select = field('acc-platform') as unknown as HTMLSelectElement;
    select.value = value;
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();
  };
  const submit = async () => {
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(fixture);
  };
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find(
      (b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label,
    );
  const useWebhookMode = async () => {
    const legacyBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('Einfacher Webhook'),
    ) as HTMLButtonElement | undefined;
    legacyBtn?.click();
    await settle(fixture);
  };
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url === url);
  const formError = () =>
    el.querySelector('form [role="alert"], form .z-field__error')?.textContent?.trim() ?? '';
  const fieldError = (id: string) => el.querySelector(`#${id}-error`)?.textContent?.trim() ?? '';
  return {
    fixture,
    el,
    field,
    type,
    choose,
    submit,
    button,
    useWebhookMode,
    sent,
    formError,
    fieldError,
    toast,
    confirm,
    navigate,
  };
}

describe('AccountsPage', () => {
  it('offers a retry when the platforms fail to load', async () => {
    const { el } = await render({ routes: { 'GET /api/platforms': () => jsonResponse({}, 500) } });
    expect(el.querySelectorAll('app-load-error').length).toBeGreaterThan(0);
  });

  it('shows accounts read-only to non-admins', async () => {
    const { el, button, sent } = await render({ role: 'EDITOR' });
    expect(el.textContent).toContain('Ankündigungen');
    expect(el.textContent).toContain('Verbunden');
    expect(button('Konto Ankündigungen testen')).toBeUndefined();
    expect(button('Konto Ankündigungen trennen')).toBeUndefined();
    expect(el.querySelector('form')).toBeNull();
    expect(el.textContent).not.toContain('OAuth-Apps');
    expect(el.querySelector('app-instagram-one-click-wizard')).not.toBeNull();
    expect(el.querySelector('[data-testid="ig-one-click-btn"]')).toBeNull();
    expect(sent('GET', '/api/platforms/x/oauth-client')).toEqual([]);
  });

  it('opens Discord in bot mode by default and labels it as Bot / Webhook', async () => {
    const { el } = await render();
    expect(el.querySelector('app-discord-bot-wizard')).not.toBeNull();
    expect(el.querySelector('#acc-webhook')).toBeNull();
    const discordOption = el.querySelector('#acc-platform option[value="discord"]');
    expect(discordOption?.textContent?.trim()).toBe('Discord (Bot / Webhook)');
  });

  it('edits connected Discord Bot account settings inline and reloads accounts', async () => {
    const botAccount: PlatformAccount = {
      id: 'd-bot-1',
      platform: 'discord',
      displayName: 'Produkt-News',
      settings: {
        guildId: '111222333444555666',
        guildName: 'Zenit',
        channelId: '100000000000000001',
        channelName: 'news',
        channelType: 'announcement',
        useEmbed: true,
        embedColor: '#5865F2',
        autoCrosspost: true,
        autoThread: false,
        threadNameTemplate: 'Diskussion: {{title}}',
        ctaLabel: 'Lesen',
        allowEveryoneMentions: false,
      },
      status: 'connected',
      createdAt: NOW,
    };
    const { fixture, el, type, button, sent, toast } = await render({
      routes: {
        'GET /api/accounts': () => jsonResponse([ACCOUNT, botAccount]),
        'PATCH /api/discord/bot/accounts/d-bot-1': () =>
          jsonResponse({
            ...botAccount,
            settings: { ...botAccount.settings, ctaLabel: 'Mehr erfahren' },
          }),
      },
    });

    // Legacy webhook account has no Einstellungen button; bot account has one.
    expect(button('Einstellungen für Ankündigungen bearbeiten')).toBeUndefined();
    const editBtn = button('Einstellungen für Produkt-News bearbeiten');
    expect(editBtn).toBeDefined();
    editBtn!.click();
    await settle(fixture);

    expect(el.querySelector('[data-testid="discord-settings-panel"]')).not.toBeNull();
    expect(el.querySelector('#acc-ds-crosspost-label')).not.toBeNull();
    expect(el.querySelector('#acc-ds-thread-label')).not.toBeNull();

    // Every toggle pairs aria-labelledby and aria-describedby with existing elements.
    const toggles = [
      ...el.querySelectorAll('[data-testid="discord-settings-panel"] [role="switch"]'),
    ];
    expect(toggles).toHaveLength(4);
    for (const toggle of toggles) {
      const labelledBy = toggle.getAttribute('aria-labelledby');
      const describedBy = toggle.getAttribute('aria-describedby');
      expect(labelledBy).toBeTruthy();
      expect(describedBy).toBeTruthy();
      expect(el.querySelector(`#${labelledBy}`)).not.toBeNull();
      expect(el.querySelector(`#${describedBy}`)).not.toBeNull();
    }

    type('acc-ds-cta', 'Mehr erfahren');
    button('Speichern')!.click();
    await settle(fixture);

    const patchReqs = sent('PATCH', '/api/discord/bot/accounts/d-bot-1');
    expect(patchReqs).toHaveLength(1);
    expect(JSON.parse(String(patchReqs[0].body))).toEqual({
      displayName: 'Produkt-News',
      useEmbed: true,
      embedColor: '#5865F2',
      autoCrosspost: true,
      autoThread: false,
      threadNameTemplate: 'Diskussion: {{title}}',
      ctaLabel: 'Mehr erfahren',
      allowEveryoneMentions: false,
    });
    expect(toast.success).toHaveBeenCalledWith('Einstellungen für Produkt-News gespeichert');
    expect(el.querySelector('[data-testid="discord-settings-panel"]')).toBeNull();
    expect(document.activeElement?.id).toBe('acc-ds-btn-d-bot-1');
    expect(sent('GET', '/api/accounts').length).toBe(2);
  });

  it('manages focus and Escape closing for the inline Discord settings panel', async () => {
    const botAccount: PlatformAccount = {
      id: 'd-bot-2',
      platform: 'discord',
      displayName: 'Updates',
      settings: {
        channelId: '100000000000000002',
        channelName: 'updates',
        guildName: 'Zenit',
        channelType: 'text',
      },
      status: 'connected',
      createdAt: NOW,
    };
    const { fixture, el, button } = await render({
      routes: {
        'GET /api/accounts': () => jsonResponse([ACCOUNT, botAccount]),
      },
    });

    const editBtn = button('Einstellungen für Updates bearbeiten')!;
    expect(editBtn.getAttribute('aria-expanded')).toBe('false');
    expect(editBtn.getAttribute('aria-controls')).toBeNull();
    expect(
      el.querySelector('table.acc-table .acc-name-cell .acc-meta-detail')?.textContent,
    ).toContain('#updates · Zenit · Text');
    expect(el.querySelector('.acc-table-actions')).not.toBeNull();

    // Open moves focus to display name input and connects aria-controls.
    editBtn.click();
    await settle(fixture);
    const panel = el.querySelector('[data-testid="discord-settings-panel"]')!;
    expect(panel.id).toBe('acc-ds-panel');
    expect(editBtn.getAttribute('aria-expanded')).toBe('true');
    expect(editBtn.getAttribute('aria-controls')).toBe('acc-ds-panel');
    expect(document.activeElement?.id).toBe('acc-ds-name');

    // Pressing Escape closes the panel and restores focus to the trigger button.
    panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    await settle(fixture);
    expect(el.querySelector('[data-testid="discord-settings-panel"]')).toBeNull();
    expect(editBtn.getAttribute('aria-expanded')).toBe('false');
    expect(document.activeElement?.id).toBe('acc-ds-btn-d-bot-2');

    // Re-open and close via Abbrechen restores focus to the trigger button.
    editBtn.click();
    await settle(fixture);
    expect(document.activeElement?.id).toBe('acc-ds-name');
    button('Abbrechen')!.click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="discord-settings-panel"]')).toBeNull();
    expect(document.activeElement?.id).toBe('acc-ds-btn-d-bot-2');
  });

  it('shows live inline embedColor hint and ctaLabel counter and normalizes color on save', async () => {
    const botAccount: PlatformAccount = {
      id: 'd-bot-3',
      platform: 'discord',
      displayName: 'Releases',
      settings: {
        channelId: '100000000000000003',
        channelName: 'releases',
        guildName: 'Zenit',
        channelType: 'text',
        embedColor: '',
        ctaLabel: 'Lesen',
      },
      status: 'connected',
      createdAt: NOW,
    };
    const { fixture, el, field, type, button, fieldError, sent } = await render({
      routes: {
        'GET /api/accounts': () => jsonResponse([botAccount]),
        'PATCH /api/discord/bot/accounts/d-bot-3': () => jsonResponse(botAccount),
      },
    });

    button('Einstellungen für Releases bearbeiten')!.click();
    await settle(fixture);

    const colorHint = el.querySelector('[data-testid="ds-embed-color-hint"]')!;
    const ctaCounter = el.querySelector('[data-testid="ds-cta-counter"]')!;
    expect(colorHint.textContent?.trim()).toBe('');
    expect(ctaCounter.textContent?.trim()).toBe('5 / 80 Zeichen');

    // Invalid embed color gives immediate inline feedback and blocks submit with focus.
    type('acc-ds-color', 'not-hex');
    expect(colorHint.textContent?.trim()).toBe(
      'Ungültiges Format – erwartet wird #RRGGBB (z. B. #5865F2).',
    );
    expect(colorHint.classList.contains('acc-field-feedback--invalid')).toBe(true);
    expect(field('acc-ds-color').getAttribute('aria-invalid')).toBe('true');

    button('Speichern')!.click();
    await settle(fixture);
    expect(fieldError('acc-ds-color')).toBe('Nutze das Hex-Format #RRGGBB.');
    expect(document.activeElement?.id).toBe('acc-ds-color');
    expect(sent('PATCH', '/api/discord/bot/accounts/d-bot-3')).toEqual([]);

    // Valid color without leading # shows normalized preview and submits uppercase #RRGGBB.
    type('acc-ds-color', '5865f2');
    expect(colorHint.textContent?.trim()).toBe('Gültige Farbe: #5865F2');
    expect(colorHint.classList.contains('acc-field-feedback--valid')).toBe(true);
    expect(field('acc-ds-color').getAttribute('aria-invalid')).toBeNull();

    // CTA counter shows warning state near limit and invalid state above limit.
    type('acc-ds-cta', 'a'.repeat(70));
    expect(ctaCounter.textContent?.trim()).toBe('70 / 80 Zeichen');
    expect(ctaCounter.classList.contains('acc-field-feedback--warning')).toBe(true);
    expect(ctaCounter.classList.contains('acc-field-feedback--invalid')).toBe(false);

    type('acc-ds-cta', 'a'.repeat(85));
    expect(ctaCounter.textContent?.trim()).toBe('85 / 80 Zeichen');
    expect(ctaCounter.classList.contains('acc-field-feedback--invalid')).toBe(true);
    button('Speichern')!.click();
    await settle(fixture);
    expect(fieldError('acc-ds-cta')).toBe('Maximal 80 Zeichen erlaubt.');
    expect(document.activeElement?.id).toBe('acc-ds-cta');
    expect(sent('PATCH', '/api/discord/bot/accounts/d-bot-3')).toEqual([]);

    // Valid CTA submits normalized embed color.
    type('acc-ds-cta', 'Details');
    button('Speichern')!.click();
    await settle(fixture);
    const patchReqs = sent('PATCH', '/api/discord/bot/accounts/d-bot-3');
    expect(patchReqs).toHaveLength(1);
    expect(JSON.parse(String(patchReqs[0].body))).toMatchObject({
      embedColor: '#5865F2',
      ctaLabel: 'Details',
    });
  });

  it('closes the inline Discord settings panel cleanly when the edited account is disconnected', async () => {
    const botAccount: PlatformAccount = {
      id: 'd-bot-del',
      platform: 'discord',
      displayName: 'Alt-Kanal',
      settings: {
        channelId: '100000000000000009',
        channelName: 'alt',
        guildName: 'Zenit',
        channelType: 'text',
      },
      status: 'connected',
      createdAt: NOW,
    };
    const { fixture, el, button, toast } = await render({
      routes: {
        'GET /api/accounts': () => jsonResponse([botAccount]),
        'DELETE /api/accounts/d-bot-del': () => emptyResponse(),
      },
    });

    button('Einstellungen für Alt-Kanal bearbeiten')!.click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="discord-settings-panel"]')).not.toBeNull();

    button('Konto Alt-Kanal trennen')!.click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="discord-settings-panel"]')).toBeNull();
    expect(toast.success).toHaveBeenCalledWith('Konto Alt-Kanal getrennt');
  });

  it('validates a webhook account before connecting it', async () => {
    const { field, type, submit, useWebhookMode, sent, fieldError } = await render();
    await useWebhookMode();
    await submit();
    expect(fieldError('acc-name')).toBe('Gib einen Anzeigenamen ein.');
    expect(field('acc-name').getAttribute('aria-invalid')).toBe('true');
    type('acc-name', 'Kanal');
    type('acc-webhook', 'http://discord.example/hook');
    await submit();
    expect(fieldError('acc-webhook')).toBe('Gib die Webhook-Adresse mit https:// ein.');
    expect(field('acc-webhook').getAttribute('aria-invalid')).toBe('true');
    type('acc-webhook', 'https://');
    await submit();
    expect(fieldError('acc-webhook')).toBe('Gib die Webhook-Adresse mit https:// ein.');
    expect(sent('POST', '/api/accounts')).toEqual([]);
  });

  it('connects a webhook account with trimmed values and resets the form', async () => {
    const { field, type, submit, useWebhookMode, sent, toast } = await render({
      routes: {
        'POST /api/accounts': () => jsonResponse({ ...ACCOUNT, id: 'a2', displayName: 'Kanal' }),
      },
    });
    await useWebhookMode();
    type('acc-name', ' Kanal ');
    type('acc-webhook', ' https://discord.example/hook ');
    await submit();
    expect(JSON.parse(String(sent('POST', '/api/accounts')[0].body))).toEqual({
      platform: 'discord',
      displayName: 'Kanal',
      settings: {},
      credentials: { webhookUrl: 'https://discord.example/hook' },
    });
    expect(toast.success).toHaveBeenCalledWith('Konto Kanal verbunden');
    expect(field('acc-name').value).toBe('');
    expect(field('acc-webhook').value).toBe('');
    expect(sent('GET', '/api/accounts').length).toBe(2);
  });

  it('connects an app-password account with handle, password and optional server', async () => {
    const { choose, type, submit, sent, formError } = await render({
      routes: { 'POST /api/accounts': () => jsonResponse({ ...ACCOUNT, platform: 'bluesky' }) },
    });
    choose('bluesky');
    await submit();
    expect(formError()).toBe('Gib den Handle des Kontos ein.');
    type('acc-identifier', 'name.bsky.social');
    await submit();
    expect(formError()).toBe('Gib ein App-Passwort ein.');
    type('acc-app-password', 'abcd-efgh');
    type('acc-set-service', 'pds.example.com');
    await submit();
    expect(formError()).toBe('Gib bei „Server (optional)“ eine Adresse mit https:// ein.');
    type('acc-set-service', 'https://pds.example.com');
    await submit();
    expect(JSON.parse(String(sent('POST', '/api/accounts')[0].body))).toEqual({
      platform: 'bluesky',
      displayName: '',
      settings: { service: 'https://pds.example.com' },
      credentials: { identifier: 'name.bsky.social', appPassword: 'abcd-efgh' },
    });
  });

  it('shows the server error when connecting fails', async () => {
    const { type, submit, useWebhookMode, formError, toast } = await render({
      routes: {
        'POST /api/accounts': () =>
          jsonResponse(
            { error: { code: 'bad_gateway', message: 'Webhook antwortet nicht.' } },
            502,
          ),
      },
    });
    await useWebhookMode();
    type('acc-name', 'Kanal');
    type('acc-webhook', 'https://discord.example/hook');
    await submit();
    expect(formError()).toBe('Webhook antwortet nicht.');
    expect(toast.success).not.toHaveBeenCalled();
  });

  it('requires the Mastodon instance and starts the OAuth flow with it', async () => {
    const assign = vi.fn();
    vi.stubGlobal('location', { ...globalThis.location, assign });
    try {
      const { choose, type, submit, sent, formError, button } = await render({
        routes: {
          'POST /api/accounts/oauth/mastodon/start': () =>
            jsonResponse({ authorizeUrl: 'https://mastodon.social/oauth/authorize?x=1' }),
        },
      });
      choose('mastodon');
      expect(button('Weiter zur Anmeldung bei Mastodon')).toBeDefined();
      await submit();
      expect(formError()).toBe('Fülle „Instanz-Adresse“ aus.');
      type('acc-set-instanceUrl', 'https://mastodon.social');
      await submit();
      expect(
        JSON.parse(String(sent('POST', '/api/accounts/oauth/mastodon/start')[0].body)),
      ).toEqual({ displayName: '', settings: { instanceUrl: 'https://mastodon.social' } });
      expect(assign).toHaveBeenCalledWith('https://mastodon.social/oauth/authorize?x=1');
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('warns about a missing OAuth app only for platforms that need one', async () => {
    const { el, choose } = await render();
    choose('mastodon');
    expect(el.textContent).not.toContain('OAuth-App fehlt');
    choose('x');
    expect(el.textContent).toContain('OAuth-App fehlt');
    expect(el.querySelector('app-oauth-client-form')).not.toBeNull();
  });

  it('tells a failed OAuth app load apart from a missing app and retries it', async () => {
    let fail = true;
    const { el, choose, button, fixture, sent } = await render({
      routes: {
        'GET /api/platforms/x/oauth-client': () =>
          fail
            ? jsonResponse({ error: { code: 'internal', message: 'Interner Fehler.' } }, 500)
            : jsonResponse({ clientId: 'cid', configured: true, redirectUri: 'https://z/cb' }),
      },
    });
    choose('x');
    expect(el.textContent).toContain('OAuth-App nicht geladen');
    expect(el.textContent).not.toContain('OAuth-App fehlt');
    expect(el.querySelector('app-oauth-client-form')?.textContent).toContain('Nicht geladen');
    fail = false;
    button('Erneut versuchen')!.click();
    await settle(fixture);
    expect(sent('GET', '/api/platforms/x/oauth-client').length).toBe(2);
    expect(el.textContent).not.toContain('OAuth-App nicht geladen');
    expect(el.querySelector('app-oauth-client-form')?.textContent).toContain('Eingerichtet');
  });

  it('clears the webhook URL when switching from legacy webhook back to bot mode', async () => {
    const { el, field, type, useWebhookMode, fixture } = await render();
    await useWebhookMode();
    type('acc-webhook', 'https://discord.example/secret-hook');
    const botBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('Discord Bot'),
    ) as HTMLButtonElement;
    botBtn.click();
    await settle(fixture);
    await useWebhookMode();
    expect(field('acc-webhook').value).toBe('');
  });

  it('allows safe same-origin relative OAuth authorize URLs', async () => {
    const assign = vi.fn();
    vi.stubGlobal('location', { ...globalThis.location, assign });
    try {
      const { choose, submit, formError } = await render({
        routes: {
          'GET /api/platforms/x/oauth-client': () =>
            jsonResponse({
              clientId: 'cid',
              configured: true,
              redirectUri: 'https://z/api/oauth/x/callback',
            }),
          'POST /api/accounts/oauth/x/start': () =>
            jsonResponse({ authorizeUrl: '/accounts?connected=linkedin' }),
        },
      });
      choose('x');
      await submit();
      expect(formError()).toBe('');
      expect(assign).toHaveBeenCalledWith('/accounts?connected=linkedin');
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('blocks unsafe OAuth authorize URLs before navigating', async () => {
    for (const badUrl of [
      'javascript:alert(1)',
      'http://evil.example/oauth',
      '//evil.example',
      '/\\evil.example',
      '/accounts\nredirect',
      'not-a-url',
    ]) {
      TestBed.resetTestingModule();
      const assign = vi.fn();
      vi.stubGlobal('location', { ...globalThis.location, assign });
      try {
        const { choose, submit, formError } = await render({
          routes: {
            'GET /api/platforms/x/oauth-client': () =>
              jsonResponse({
                clientId: 'cid',
                configured: true,
                redirectUri: 'https://z/api/oauth/x/callback',
              }),
            'POST /api/accounts/oauth/x/start': () => jsonResponse({ authorizeUrl: badUrl }),
          },
        });
        choose('x');
        await submit();
        expect(assign).not.toHaveBeenCalled();
        expect(formError()).toBe(
          'Die Weiterleitungs-URL des Anbieters ist ungültig oder unsicher.',
        );
      } finally {
        vi.unstubAllGlobals();
      }
    }
  });

  it('clears credentials, settings and error when another platform is chosen', async () => {
    const { field, type, choose, submit, useWebhookMode, formError } = await render();
    await useWebhookMode();
    type('acc-webhook', 'https://discord.example/secret-hook');
    choose('bluesky');
    type('acc-identifier', 'name.bsky.social');
    type('acc-app-password', 'secret-password');
    choose('mastodon');
    await submit();
    expect(formError()).not.toBe('');
    choose('discord');
    expect(formError()).toBe('');
    expect(field('acc-webhook').value).toBe('');
    choose('bluesky');
    expect(field('acc-identifier').value).toBe('');
    expect(field('acc-app-password').value).toBe('');
  });

  it('reports the account test result', async () => {
    const { button, fixture, toast } = await render({
      routes: {
        'POST /api/accounts/a1/test': () => jsonResponse({ ok: false, message: '' }),
      },
    });
    button('Konto Ankündigungen testen')!.click();
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith('Konto Ankündigungen antwortet nicht');
  });

  it('disconnects an account only after confirmation', async () => {
    const declined = await render({ confirm: false });
    declined.button('Konto Ankündigungen trennen')!.click();
    await settle(declined.fixture);
    expect(declined.confirm).toHaveBeenCalled();
    expect(declined.sent('DELETE', '/api/accounts/a1')).toEqual([]);
    TestBed.resetTestingModule();

    const { button, fixture, sent, toast } = await render({
      routes: { 'DELETE /api/accounts/a1': () => emptyResponse() },
    });
    button('Konto Ankündigungen trennen')!.click();
    await settle(fixture);
    expect(sent('DELETE', '/api/accounts/a1').length).toBe(1);
    expect(toast.success).toHaveBeenCalledWith('Konto Ankündigungen getrennt');
  });

  it('keeps an account with scheduled posts and shows why', async () => {
    const message =
      'Für dieses Konto sind noch Posts geplant. Nimm sie zuerst aus der Planung, dann trenne das Konto.';
    const { button, fixture, confirm, toast } = await render({
      routes: {
        'DELETE /api/accounts/a1': () =>
          jsonResponse({ error: { code: 'account_scheduled', message } }, 409),
      },
    });
    button('Konto Ankündigungen trennen')!.click();
    await settle(fixture);
    const asked = JSON.stringify(confirm.mock.calls);
    expect(asked).toContain('Nimm sie zuerst unter Termine aus der Planung.');
    expect(asked).toContain('gehen ohne Konto zurück in die Prüfung');
    expect(toast.error).toHaveBeenCalledWith(message);
    expect(toast.success).not.toHaveBeenCalled();
  });

  it('keeps an account with publications and shows the server reason', async () => {
    const message = 'Über dieses Konto wurde schon veröffentlicht.';
    const { button, fixture, toast } = await render({
      routes: {
        'DELETE /api/accounts/a1': () =>
          jsonResponse({ error: { code: 'account_has_publications', message } }, 409),
      },
    });
    button('Konto Ankündigungen trennen')!.click();
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith(message);
    expect(toast.success).not.toHaveBeenCalled();
  });

  it('shows the OAuth callback error and removes the query parameters', async () => {
    const { el, navigate } = await render({ inputs: { error: 'Zugriff verweigert.' } });
    expect(el.textContent).toContain('Das Konto ist nicht verbunden');
    expect(el.textContent).toContain('Zugriff verweigert.');
    expect(navigate).toHaveBeenCalledWith(
      [],
      expect.objectContaining({ queryParams: {}, replaceUrl: true }),
    );
  });

  it('points admins to the platform picker when no account is connected', async () => {
    const { el, button } = await render({
      routes: { 'GET /api/accounts': () => jsonResponse([]) },
    });
    const empty = el.querySelector('z-empty-state')?.textContent ?? '';
    expect(empty).toContain('Für OAuth-Plattformen legst du zuerst unter OAuth-Apps die App an');
    expect(empty).toContain('Redirect-URL');
    button('Plattform wählen')!.click();
    expect(document.activeElement?.id).toBe('acc-platform');
  });

  it('asks non-admins to have an account connected', async () => {
    const { el, button } = await render({
      role: 'EDITOR',
      routes: { 'GET /api/accounts': () => jsonResponse([]) },
    });
    expect(el.textContent).toContain('Bitte einen Admin, ein Konto zu verbinden.');
    expect(button('Plattform wählen')).toBeUndefined();
  });

  it('warns about a redirect URL that does not fit the browser address, without blocking', async () => {
    const redirectUri = 'http://zenitcast.internal:8080/api/oauth/x/callback';
    const { el, choose, submit, sent } = await render({
      routes: {
        'GET /api/platforms/x/oauth-client': () =>
          jsonResponse({ clientId: 'cid', configured: true, redirectUri }),
        'POST /api/accounts/oauth/x/start': () =>
          jsonResponse({ authorizeUrl: 'https://x.com/i/oauth2/authorize?state=1' }),
      },
    });
    choose('x');
    const alerts = [...el.querySelectorAll('z-alert')].map((a) => a.textContent ?? '');
    const origin = globalThis.location.origin;
    // One in "Konto verbinden", one next to the app's redirect URL.
    expect(alerts.filter((t) => t.includes('Prüfe die Redirect-URL')).length).toBe(2);
    expect(alerts.join(' ')).toContain(
      `Du nutzt ZenitCast unter ${origin}, die Redirect-URL zeigt auf http://zenitcast.internal:8080.`,
    );
    expect(alerts.join(' ')).toContain('LinkedIn, X und Meta verlangen HTTPS.');
    const assign = vi.fn();
    vi.stubGlobal('location', { ...globalThis.location, origin, assign });
    try {
      await submit();
    } finally {
      vi.unstubAllGlobals();
    }
    expect(sent('POST', '/api/accounts/oauth/x/start').length).toBe(1);
    expect(assign).toHaveBeenCalledWith('https://x.com/i/oauth2/authorize?state=1');
  });

  it('switches Meta between 1-Klick wizard (default) and manual OAuth form', async () => {
    const { el, choose, fixture } = await render();
    choose('meta');
    await settle(fixture);
    const metaOption = el.querySelector('#acc-platform option[value="meta"]');
    expect(metaOption?.textContent?.trim()).toBe('Meta (1-Klick / OAuth)');
    expect(el.querySelector('app-instagram-one-click-wizard')).not.toBeNull();
    expect(el.querySelector('#acc-set-target')).toBeNull();
    // Avoid duplicate OAuth client form IDs while the 1-Click wizard embeds the Meta form.
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(el.querySelectorAll('#oauth-meta-client-id')).toHaveLength(1);
    });

    const manualBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('Manuell'),
    ) as HTMLButtonElement;
    manualBtn.click();
    await settle(fixture);
    expect(el.querySelector('app-instagram-one-click-wizard')).toBeNull();
    expect(el.querySelector('#acc-set-target')).not.toBeNull();
    expect(el.querySelectorAll('#oauth-meta-client-id')).toHaveLength(1);
  });

  it('handles ?igDiscovery query param, opens Meta wizard, and strips transient params', async () => {
    const { el, navigate, sent } = await render({
      inputs: { igDiscovery: 'disc-tok-1' },
      routes: {
        'GET /api/meta/instagram/discover/disc-tok-1': () =>
          jsonResponse({ expiresAt: '2026-12-20T10:00:00Z', pages: [] }),
      },
    });
    expect(el.querySelector('app-instagram-one-click-wizard')).not.toBeNull();
    expect(sent('GET', '/api/meta/instagram/discover/disc-tok-1')).toHaveLength(1);
    expect(navigate).toHaveBeenCalledWith(
      [],
      expect.objectContaining({
        queryParams: { igDiscovery: null, connected: null, account: null },
        queryParamsHandling: 'merge',
        replaceUrl: true,
      }),
    );
  });

  it('refreshes accounts and shows toast on ?connected=instagram', async () => {
    const { fixture, toast, sent, navigate } = await render();
    expect(sent('GET', '/api/accounts')).toHaveLength(1);
    fixture.componentRef.setInput('connected', 'instagram');
    fixture.componentRef.setInput('account', 'ig-42');
    await settle(fixture);
    expect(toast.success).toHaveBeenCalledWith('Instagram-Konto erfolgreich verbunden.');
    expect(sent('GET', '/api/accounts')).toHaveLength(2);
    expect(navigate).toHaveBeenCalledWith(
      [],
      expect.objectContaining({
        queryParams: { igDiscovery: null, connected: null, account: null },
        queryParamsHandling: 'merge',
        replaceUrl: true,
      }),
    );
  });

  it('pre-selects Meta in 1-Klick mode on ?platform=meta', async () => {
    const { el } = await render({ inputs: { platform: 'meta' } });
    expect((el.querySelector('#acc-platform') as HTMLSelectElement).value).toBe('meta');
    expect(el.querySelector('app-instagram-one-click-wizard')).not.toBeNull();
  });

  it('edits Meta account settings inline, updates list locally, validates imageUrl, and handles Escape focus restore', async () => {
    const igAccount: PlatformAccount = {
      id: 'meta-1',
      platform: 'meta',
      displayName: 'Zenit IG',
      settings: {
        target: 'instagram',
        instagramUsername: 'zenit',
        pageId: '12345',
        pageName: 'Zenit GmbH',
        imageUrl: 'https://cdn.example/old.jpg',
      },
      status: 'connected',
      createdAt: NOW,
    };
    const fbAccount: PlatformAccount = {
      id: 'meta-2',
      platform: 'meta',
      displayName: 'Zenit FB',
      settings: {
        target: 'page',
        pageId: '67890',
        pageName: 'Zenit News',
      },
      status: 'connected',
      createdAt: NOW,
    };
    const { fixture, el, type, button, fieldError, sent, toast } = await render({
      routes: {
        'GET /api/accounts': () => jsonResponse([ACCOUNT, igAccount, fbAccount]),
        'PATCH /api/meta/accounts/meta-1': () =>
          jsonResponse({
            ...igAccount,
            displayName: 'Zenit Instagram',
            settings: { ...igAccount.settings, imageUrl: 'https://cdn.example/new.jpg' },
          }),
      },
    });

    expect(el.textContent).toContain('Instagram');
    expect(el.textContent).toContain('@zenit · Zenit GmbH · 12345');
    expect(el.textContent).toContain('Facebook-Seite');
    expect(el.textContent).toContain('Zenit News · 67890');

    const editBtn = button('Einstellungen für Zenit IG bearbeiten')!;
    expect(editBtn.getAttribute('aria-expanded')).toBe('false');
    editBtn.click();
    await settle(fixture);

    const panel = el.querySelector('[data-testid="meta-settings-panel"]')!;
    expect(panel.id).toBe('acc-meta-panel');
    expect(editBtn.getAttribute('aria-expanded')).toBe('true');
    expect(document.activeElement?.id).toBe('acc-meta-name');

    // Escape closes and restores focus to trigger button.
    panel.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    await settle(fixture);
    expect(el.querySelector('[data-testid="meta-settings-panel"]')).toBeNull();
    expect(document.activeElement?.id).toBe('acc-meta-btn-meta-1');

    // Re-open, validate invalid imageUrl, then save valid values.
    editBtn.click();
    await settle(fixture);
    type('acc-meta-image-url', 'http://insecure.example/img.jpg');
    button('Speichern')!.click();
    await settle(fixture);
    expect(fieldError('acc-meta-image-url')).toBe(
      'Gib eine Adresse mit https:// ein oder lass das Feld leer.',
    );
    expect(sent('PATCH', '/api/meta/accounts/meta-1')).toEqual([]);

    type('acc-meta-name', 'Zenit Instagram');
    type('acc-meta-image-url', 'https://cdn.example/new.jpg');
    button('Speichern')!.click();
    await settle(fixture);

    const patchReqs = sent('PATCH', '/api/meta/accounts/meta-1');
    expect(patchReqs).toHaveLength(1);
    expect(JSON.parse(String(patchReqs[0].body))).toEqual({
      displayName: 'Zenit Instagram',
      imageUrl: 'https://cdn.example/new.jpg',
    });
    expect(toast.success).toHaveBeenCalledWith('Einstellungen für Zenit Instagram gespeichert');
    expect(el.querySelector('[data-testid="meta-settings-panel"]')).toBeNull();
    expect(document.activeElement?.id).toBe('acc-meta-btn-meta-1');
    expect(el.textContent).toContain('Zenit Instagram');
    // Updated locally without reloading GET /api/accounts.
    expect(sent('GET', '/api/accounts')).toHaveLength(1);
  });

  it('resets handled callback markers when inputs become undefined so identical params fire again', async () => {
    const { fixture, toast, sent } = await render();
    expect(sent('GET', '/api/accounts')).toHaveLength(1);

    fixture.componentRef.setInput('connected', 'mastodon');
    await settle(fixture);
    expect(toast.success).toHaveBeenCalledTimes(1);
    expect(sent('GET', '/api/accounts')).toHaveLength(2);

    fixture.componentRef.setInput('connected', undefined);
    await settle(fixture);
    fixture.componentRef.setInput('connected', 'mastodon');
    await settle(fixture);
    expect(toast.success).toHaveBeenCalledTimes(2);
    expect(sent('GET', '/api/accounts')).toHaveLength(3);

    fixture.componentRef.setInput('error', 'access_denied');
    await settle(fixture);
    fixture.componentRef.setInput('error', undefined);
    await settle(fixture);
    fixture.componentRef.setInput('error', 'access_denied');
    await settle(fixture);
    expect(fixture.nativeElement.textContent).toContain('access_denied');
  });

  it('reports webhookUrl and appPassword errors independently instead of short-circuiting', async () => {
    const { type, useWebhookMode, choose, submit, fieldError } = await render();
    await useWebhookMode();
    type('acc-name', '');
    type('acc-webhook', 'http://insecure.example/hook');
    await submit();
    expect(fieldError('acc-name')).toBe('Gib einen Anzeigenamen ein.');
    expect(fieldError('acc-webhook')).toBe('Gib die Webhook-Adresse mit https:// ein.');

    // Switch to Bluesky (app-password) and submit with both fields empty.
    choose('bluesky');
    await submit();
    expect(fieldError('acc-identifier')).toBe('Gib den Handle des Kontos ein.');
    expect(fieldError('acc-app-password')).toBe('Gib ein App-Passwort ein.');
  });
});

describe('redirectWarning', () => {
  const cb = '/api/oauth/linkedin/callback';
  it('is silent when the redirect URL fits the browser', () => {
    expect(redirectWarning('https://zc.example.org' + cb, 'https://zc.example.org')).toBe('');
    expect(redirectWarning('http://localhost:8080' + cb, 'http://localhost:8080')).toBe('');
    expect(redirectWarning('http://127.0.0.1:8080' + cb, 'http://127.0.0.1:8080')).toBe('');
    expect(redirectWarning('kaputt', 'https://zc.example.org')).toBe('');
  });

  it('names both addresses on a mismatch', () => {
    expect(redirectWarning('https://zc.example.org' + cb, 'https://zenitcast.example.org')).toBe(
      'Du nutzt ZenitCast unter https://zenitcast.example.org, die Redirect-URL zeigt auf https://zc.example.org. ' +
        'Setz ZENITCAST_PUBLIC_URL bzw. publicUrl auf die Adresse, die du im Browser nutzt.',
    );
  });

  it('asks for HTTPS outside localhost', () => {
    expect(redirectWarning('http://zc.lan' + cb, 'http://zc.lan')).toBe(
      'Die Redirect-URL nutzt http://. LinkedIn, X und Meta verlangen HTTPS.',
    );
  });
});
