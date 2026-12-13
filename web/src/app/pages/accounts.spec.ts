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
  platform('tiktok', 'TikTok', 'oauth'),
  platform('x', 'X', 'oauth'),
  platform('youtube', 'YouTube Shorts', 'oauth'),
];

const ACCOUNT: PlatformAccount = {
  id: 'a1',
  platform: 'discord',
  displayName: 'Ankündigungen',
  settings: {},
  status: 'connected',
  createdAt: NOW,
};

const TIKTOK_ACCOUNT: PlatformAccount = {
  id: 'a2',
  platform: 'tiktok',
  displayName: 'Zenit Studio',
  settings: { privacyLevel: 'PUBLIC_TO_EVERYONE' },
  status: 'connected',
  tokenExpiresAt: '2027-06-01T00:00:00Z',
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
    'GET /api/platforms/tiktok/oauth-client': () =>
      jsonResponse({ clientId: '', configured: false, redirectUri: 'https://z/cb/tiktok' }),
    'GET /api/platforms/x/oauth-client': () =>
      jsonResponse({ clientId: '', configured: false, redirectUri: 'https://z/cb/x' }),
    'GET /api/platforms/youtube/oauth-client': () =>
      jsonResponse({
        clientId: '',
        configured: false,
        redirectUri: `${globalThis.location.origin}/api/oauth/youtube/callback`,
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
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find(
      (b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label,
    );
  const choose = (value: string) => {
    const backToStep1 = button('Zurück zur Plattformwahl');
    if (backToStep1) {
      backToStep1.click();
      fixture.detectChanges();
    } else if (button('Zurück')) {
      button('Zurück')!.click();
      fixture.detectChanges();
      button('Zurück zur Plattformwahl')?.click();
      fixture.detectChanges();
    }
    const card = el.querySelector(`button[data-platform="${value}"]`) as HTMLButtonElement;
    card.click();
    fixture.detectChanges();
    button('Weiter zu Schritt 3')!.click();
    fixture.detectChanges();
  };
  const submit = async () => {
    el.querySelector('app-account-wizard form')!.dispatchEvent(
      new Event('submit', { cancelable: true }),
    );
    await settle(fixture);
  };
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url === url);
  const formError = () =>
    el.querySelector('app-account-wizard form [role="alert"]')?.textContent?.trim() ?? '';
  return {
    fixture,
    el,
    field,
    type,
    choose,
    submit,
    button,
    sent,
    formError,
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
    expect(button('Alle prüfen')).toBeUndefined();
    expect(button('Konto Ankündigungen testen')).toBeUndefined();
    expect(button('Konto Ankündigungen trennen')).toBeUndefined();
    expect(el.querySelector('app-account-wizard')).toBeNull();
    expect(el.textContent).not.toContain('OAuth-Apps');
    expect(sent('GET', '/api/platforms/x/oauth-client')).toEqual([]);
  });

  it('validates a webhook account before connecting it', async () => {
    const { choose, type, submit, sent, formError } = await render();
    choose('discord');
    await submit();
    expect(formError()).toBe('Gib einen Anzeigenamen ein.');
    type('acc-name', 'Kanal');
    type('acc-webhook', 'http://discord.example/hook');
    await submit();
    expect(formError()).toBe('Gib die Webhook-Adresse mit https:// ein.');
    expect(sent('POST', '/api/accounts')).toEqual([]);
  });

  it('connects a webhook account with trimmed values and reloads the list', async () => {
    const { choose, type, submit, sent, toast } = await render({
      routes: {
        'POST /api/accounts': () => jsonResponse({ ...ACCOUNT, id: 'a2', displayName: 'Kanal' }),
      },
    });
    choose('discord');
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
    const { choose, type, submit, formError, toast } = await render({
      routes: {
        'POST /api/accounts': () =>
          jsonResponse(
            { error: { code: 'bad_gateway', message: 'Webhook antwortet nicht.' } },
            502,
          ),
      },
    });
    choose('discord');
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
      expect(button('Mit Mastodon verbinden')).toBeDefined();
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
    expect(el.textContent).not.toContain('Schritt 2');
    choose('x');
    expect(el.textContent).toContain('OAuth-App fehlt');
    expect(el.textContent).toContain('Schritt 2');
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
    const xForm = [...el.querySelectorAll('app-oauth-client-form')].find((f) =>
      f.textContent?.includes('App von X speichern'),
    );
    expect(xForm?.textContent).toContain('Nicht geladen');
    fail = false;
    button('Erneut versuchen')!.click();
    await settle(fixture);
    expect(sent('GET', '/api/platforms/x/oauth-client').length).toBe(2);
    expect(el.textContent).not.toContain('OAuth-App nicht geladen');
    expect(xForm?.textContent).toContain('Eingerichtet');
  });

  it('clears the settings and error when another platform is chosen', async () => {
    const { choose, submit, formError } = await render();
    choose('mastodon');
    await submit();
    expect(formError()).not.toBe('');
    choose('discord');
    expect(formError()).toBe('');
  });

  it('reports the account test result and displays health details in the table', async () => {
    const { el, button, fixture, toast } = await render({
      routes: {
        'POST /api/accounts/a1/test': () =>
          jsonResponse({ ok: false, message: '', needsRefresh: true, checkedAt: NOW }),
      },
    });
    button('Konto Ankündigungen testen')!.click();
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith('Konto Ankündigungen antwortet nicht');
    expect(el.textContent).toContain('Token erneuern');
  });

  it('verifies all accounts via the header button and summarizes issues', async () => {
    const { el, button, fixture, sent, toast } = await render({
      routes: {
        'GET /api/accounts': () => jsonResponse([ACCOUNT, TIKTOK_ACCOUNT]),
        'POST /api/accounts/verify-all': () =>
          jsonResponse({
            results: [
              {
                accountId: 'a1',
                platform: 'discord',
                displayName: 'Ankündigungen',
                ok: true,
                message: 'Webhook OK',
                canRefresh: false,
                checkedAt: NOW,
              },
              {
                accountId: 'a2',
                platform: 'tiktok',
                displayName: 'Zenit Studio',
                ok: false,
                message: 'Token läuft bald ab',
                canRefresh: true,
                needsRefresh: true,
                checkedAt: NOW,
              },
            ],
          }),
      },
    });

    button('Alle prüfen')!.click();
    await settle(fixture);

    expect(sent('POST', '/api/accounts/verify-all').length).toBe(1);
    expect(toast.error).toHaveBeenCalledWith('1 erreichbar, 1 mit Problemen');
    expect(el.textContent).toContain('Webhook OK');
    expect(el.textContent).toContain('Token läuft bald ab');
  });

  it('refreshes tokens only for refreshable accounts and reloads the list', async () => {
    const { button, fixture, sent, toast } = await render({
      routes: {
        'GET /api/accounts': () => jsonResponse([ACCOUNT, TIKTOK_ACCOUNT]),
        'POST /api/accounts/a2/refresh': () =>
          jsonResponse({
            ok: true,
            refreshed: true,
            message: 'TikTok-Token erneuert.',
            status: 'connected',
            tokenExpiresAt: '2027-09-01T00:00:00Z',
          }),
      },
    });

    expect(button('Token für Ankündigungen erneuern')).toBeUndefined();
    const refreshBtn = button('Token für Zenit Studio erneuern');
    expect(refreshBtn).toBeDefined();

    refreshBtn!.click();
    await settle(fixture);

    expect(sent('POST', '/api/accounts/a2/refresh').length).toBe(1);
    expect(toast.success).toHaveBeenCalledWith('TikTok-Token erneuert.');
    expect(sent('GET', '/api/accounts').length).toBe(2);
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

  it('shows TikTok connected toast and removes query parameters', async () => {
    const { toast, navigate } = await render({ inputs: { connected: 'tiktok' } });
    expect(toast.success).toHaveBeenCalledWith('Konto bei TikTok verbunden');
    expect(navigate).toHaveBeenCalledWith(
      [],
      expect.objectContaining({ queryParams: {}, replaceUrl: true }),
    );
  });

  it('points admins to the platform picker when no account is connected', async () => {
    const { el, button, fixture } = await render({
      routes: { 'GET /api/accounts': () => jsonResponse([]) },
    });
    const empty = el.querySelector('z-empty-state')?.textContent ?? '';
    expect(empty).toContain('Verbinde ein Konto mit dem Assistenten');
    button('Plattform wählen')!.click();
    await settle(fixture);
    expect(document.activeElement?.getAttribute('data-platform')).toBe('discord');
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
    const origin = globalThis.location.origin;
    const { el, choose, submit, sent } = await render({
      routes: {
        'GET /api/platforms/tiktok/oauth-client': () =>
          jsonResponse({
            clientId: '',
            configured: false,
            redirectUri: `${origin}/api/oauth/tiktok/callback`,
          }),
        'GET /api/platforms/x/oauth-client': () =>
          jsonResponse({ clientId: 'cid', configured: true, redirectUri }),
        'POST /api/accounts/oauth/x/start': () =>
          jsonResponse({ authorizeUrl: 'about:blank#authorize' }),
      },
    });
    choose('x');
    const alerts = [...el.querySelectorAll('z-alert')].map((a) => a.textContent ?? '');
    // One in step 3 of the wizard, one next to the app's redirect URL in "OAuth-Apps".
    expect(alerts.filter((t) => t.includes('Prüfe die Redirect-URL')).length).toBe(2);
    expect(alerts.join(' ')).toContain(
      `Du nutzt ZenitCast unter ${origin}, die Redirect-URL zeigt auf http://zenitcast.internal:8080.`,
    );
    expect(alerts.join(' ')).toContain('LinkedIn, X, Meta und TikTok verlangen HTTPS.');
    const assign = vi.fn();
    vi.stubGlobal('location', { ...globalThis.location, origin, assign });
    try {
      await submit();
    } finally {
      vi.unstubAllGlobals();
    }
    expect(sent('POST', '/api/accounts/oauth/x/start').length).toBe(1);
    expect(assign).toHaveBeenCalledWith('about:blank#authorize');
  });

  it('guides YouTube Shorts through the 1-click OAuth wizard', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const assign = vi.fn();
    vi.stubGlobal('navigator', { ...globalThis.navigator, clipboard: { writeText } });
    vi.stubGlobal('location', { ...globalThis.location, assign });
    try {
      const { el, choose, button, toast } = await render({
        routes: {
          'GET /api/platforms/youtube/oauth-client': () =>
            jsonResponse({
              clientId: '',
              configured: false,
              redirectUri: 'https://z/api/oauth/youtube/callback',
            }),
          'POST /api/accounts/oauth/youtube/start': () =>
            jsonResponse({ authorizeUrl: 'https://accounts.google.com/o/oauth2/auth' }),
        },
      });
      choose('youtube');
      expect(el.textContent).toContain('OAuth-App fehlt');
      expect(button('Mit YouTube Shorts verbinden')?.disabled).toBe(true);

      button('Redirect-URL kopieren')!.click();
      await Promise.resolve();
      expect(writeText).toHaveBeenCalledWith('https://z/api/oauth/youtube/callback');
      expect(toast.success).toHaveBeenCalledWith('Redirect-URL kopiert');

      button('OAuth-App einrichten')!.click();
      expect(document.activeElement?.id).toBe('oauth-youtube-client-id');
    } finally {
      vi.unstubAllGlobals();
    }

    TestBed.resetTestingModule();
    vi.stubGlobal('location', { ...globalThis.location, assign: vi.fn() });
    try {
      const { el, choose, button, type, submit, sent } = await render({
        routes: {
          'GET /api/platforms/youtube/oauth-client': () =>
            jsonResponse({
              clientId: 'yt-client',
              configured: true,
              redirectUri: 'https://z/api/oauth/youtube/callback',
            }),
          'POST /api/accounts/oauth/youtube/start': () =>
            jsonResponse({ authorizeUrl: 'https://accounts.google.com/o/oauth2/auth' }),
        },
      });
      choose('youtube');
      expect(el.querySelector('[data-testid="oauth-step-1"]')?.textContent).toContain(
        'OAuth-App konfiguriert',
      );
      expect(button('Mit YouTube Shorts verbinden')?.disabled).toBe(false);

      const vis = el.querySelector('#acc-set-visibility') as HTMLSelectElement;
      vis.value = 'unlisted';
      vis.dispatchEvent(new Event('change'));
      type('acc-set-categoryId', '28');
      await submit();

      expect(
        JSON.parse(String(sent('POST', '/api/accounts/oauth/youtube/start')[0].body)),
      ).toEqual({
        displayName: '',
        settings: {
          visibility: 'unlisted',
          autoShortsTag: 'true',
          categoryId: '28',
        },
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('shows an error toast when copying the redirect URL without clipboard support', async () => {
    vi.stubGlobal('navigator', { ...globalThis.navigator, clipboard: undefined });
    try {
      const { choose, button, toast } = await render({
        routes: {
          'GET /api/platforms/youtube/oauth-client': () =>
            jsonResponse({
              clientId: '',
              configured: false,
              redirectUri: 'https://z/api/oauth/youtube/callback',
            }),
        },
      });
      choose('youtube');
      button('Redirect-URL kopieren')!.click();
      await Promise.resolve();
      expect(toast.error).toHaveBeenCalledWith('Redirect-URL konnte nicht kopiert werden');
    } finally {
      vi.unstubAllGlobals();
    }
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
      'Die Redirect-URL nutzt http://. LinkedIn, X, Meta und TikTok verlangen HTTPS.',
    );
  });
});
