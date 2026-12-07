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

const NOW = '2026-12-07T09:00:00Z';

function platform(id: string, displayName: string, auth: PlatformInfo['auth']): PlatformInfo {
  return { id, displayName, capabilities: {}, auth };
}

const PLATFORMS = [
  platform('discord', 'Discord', 'webhook'),
  platform('bluesky', 'Bluesky', 'app-password'),
  platform('mastodon', 'Mastodon', 'oauth'),
  platform('x', 'X', 'oauth'),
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
    'GET /api/platforms/x/oauth-client': () =>
      jsonResponse({ clientId: '', configured: false, redirectUri: 'https://z/cb' }),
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
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url === url);
  const formError = () => el.querySelector('form [role="alert"]')?.textContent?.trim() ?? '';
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
    expect(button('Konto Ankündigungen testen')).toBeUndefined();
    expect(button('Konto Ankündigungen trennen')).toBeUndefined();
    expect(el.querySelector('form')).toBeNull();
    expect(el.textContent).not.toContain('OAuth-Apps');
    expect(sent('GET', '/api/platforms/x/oauth-client')).toEqual([]);
  });

  it('validates a webhook account before connecting it', async () => {
    const { type, submit, sent, formError } = await render();
    await submit();
    expect(formError()).toBe('Gib einen Anzeigenamen ein.');
    type('acc-name', 'Kanal');
    type('acc-webhook', 'http://discord.example/hook');
    await submit();
    expect(formError()).toBe('Gib die Webhook-Adresse mit https:// ein.');
    expect(sent('POST', '/api/accounts')).toEqual([]);
  });

  it('connects a webhook account with trimmed values and resets the form', async () => {
    const { field, type, submit, sent, toast } = await render({
      routes: {
        'POST /api/accounts': () => jsonResponse({ ...ACCOUNT, id: 'a2', displayName: 'Kanal' }),
      },
    });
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
    const { type, submit, formError, toast } = await render({
      routes: {
        'POST /api/accounts': () =>
          jsonResponse(
            { error: { code: 'bad_gateway', message: 'Webhook antwortet nicht.' } },
            502,
          ),
      },
    });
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

  it('clears the settings and error when another platform is chosen', async () => {
    const { choose, submit, formError } = await render();
    choose('mastodon');
    await submit();
    expect(formError()).not.toBe('');
    choose('discord');
    expect(formError()).toBe('');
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
});
