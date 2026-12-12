import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { OAuthClientInfo, PlatformAccount, PlatformInfo } from '../core/models';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { AccountWizard, OAUTH_LOAD_FAILED } from './account-wizard';

function platform(
  id: string,
  displayName: string,
  auth: PlatformInfo['auth'],
  capabilities: Record<string, unknown> = {},
): PlatformInfo {
  return { id, displayName, capabilities, auth };
}

const PLATFORMS: PlatformInfo[] = [
  platform('tiktok', 'TikTok', 'oauth', { supportsMetrics: true }),
  platform('meta', 'Meta', 'oauth'),
  platform('mastodon', 'Mastodon', 'oauth'),
  platform('bluesky', 'Bluesky', 'app-password'),
  platform('discord', 'Discord', 'webhook'),
];

@Component({
  imports: [AccountWizard],
  template: `
    <app-account-wizard
      [platforms]="platforms()"
      [clients]="clients()"
      (connected)="onConnected($event)"
      (clientSaved)="onClientSaved($event)"
      (retryClients)="retried.set(retried() + 1)"
    />
  `,
})
class WizardHost {
  readonly platforms = signal<PlatformInfo[]>(PLATFORMS);
  readonly clients = signal<Record<string, OAuthClientInfo | typeof OAUTH_LOAD_FAILED> | undefined>(
    {
      tiktok: { clientId: '', configured: false, redirectUri: 'https://cast.example/cb/tiktok' },
      meta: { clientId: 'meta-id', configured: true, redirectUri: 'https://cast.example/cb/meta' },
    },
  );
  readonly connectedAccounts: PlatformAccount[] = [];
  readonly retried = signal(0);

  onConnected(account: PlatformAccount): void {
    this.connectedAccounts.push(account);
  }

  onClientSaved(event: { platform: string; info: OAuthClientInfo }): void {
    this.clients.update((all) => ({ ...(all ?? {}), [event.platform]: event.info }));
  }
}

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function render(
  routes: Record<string, Responder> = {},
  clients?: Record<string, OAuthClientInfo | typeof OAUTH_LOAD_FAILED>,
) {
  const fake = fakeFetch(routes);
  const toast = { success: vi.fn(), error: vi.fn() };
  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
    ],
  });
  const fixture = TestBed.createComponent(WizardHost);
  if (clients !== undefined) {
    fixture.componentInstance.clients.set(clients);
  }
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const card = (id: string) =>
    el.querySelector(`button[data-platform="${id}"]`) as HTMLButtonElement;
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
  const input = (id: string) => el.querySelector(`#${id}`) as HTMLInputElement;
  const type = (id: string, value: string) => {
    input(id).value = value;
    input(id).dispatchEvent(new Event('input'));
    fixture.detectChanges();
  };
  const select = (id: string, value: string) => {
    const sel = el.querySelector(`#${id}`) as HTMLSelectElement;
    sel.value = value;
    sel.dispatchEvent(new Event('change'));
    fixture.detectChanges();
  };
  return {
    fixture,
    host: fixture.componentInstance,
    el,
    card,
    button,
    input,
    type,
    select,
    toast,
    requests: fake.requests,
  };
}

describe('AccountWizard', () => {
  it('shows all platforms in step 1 with readiness, auth and feature badges', async () => {
    const { card } = await render();
    expect(card('tiktok').textContent).toContain('OAuth-App nötig');
    expect(card('tiktok').textContent).toContain('Video & Foto');
    expect(card('tiktok').textContent).toContain('Metriken');
    expect(card('meta').textContent).toContain('Bereit');
    expect(card('meta').textContent).toContain('Reels & Carousel');
    expect(card('mastodon').textContent).toContain('Direkt verbindbar');
    expect(card('discord').textContent).toContain('Webhook');
  });

  it('configures a missing OAuth app inline in step 2 and advances to step 3', async () => {
    const assign = vi.fn();
    vi.stubGlobal('location', { ...globalThis.location, assign });
    try {
      const { card, type, button, el, fixture, requests } = await render({
        'PUT /api/platforms/tiktok/oauth-client': () =>
          jsonResponse({
            clientId: 'tt-key',
            configured: true,
            redirectUri: 'https://cast.example/cb/tiktok',
          }),
        'POST /api/accounts/oauth/tiktok/start': () =>
          jsonResponse({ authorizeUrl: 'https://www.tiktok.com/v2/auth/authorize/?x=1' }),
      });

      card('tiktok').click();
      fixture.detectChanges();
      expect(el.textContent).toContain('Schritt 2: TikTok vorbereiten');
      expect(el.textContent).toContain('Content Posting API');
      expect(el.querySelector('#wizard-oauth-tiktok-redirect')).not.toBeNull();

      type('wizard-oauth-tiktok-client-id', 'tt-key');
      type('wizard-oauth-tiktok-client-secret', 'tt-secret');
      button('App von TikTok speichern')!.click();
      await settle(fixture);

      expect(el.textContent).toContain('OAuth-App bereit');
      button('Weiter zu Schritt 3')!.click();
      fixture.detectChanges();

      expect(el.textContent).toContain('Schritt 3: Mit TikTok verbinden');
      const selectEl = el.querySelector('#acc-set-privacyLevel') as HTMLSelectElement;
      selectEl.value = 'SELF_ONLY';
      selectEl.dispatchEvent(new Event('change'));
      fixture.detectChanges();

      button('Mit TikTok verbinden')!.click();
      await settle(fixture);

      const startReq = requests.find((r) => r.url === '/api/accounts/oauth/tiktok/start');
      expect(JSON.parse(String(startReq?.body))).toEqual({
        displayName: '',
        settings: { privacyLevel: 'SELF_ONLY' },
      });
      expect(assign).toHaveBeenCalledWith('https://www.tiktok.com/v2/auth/authorize/?x=1');
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('allows editing an already configured OAuth app in step 2', async () => {
    const { card, button, el, fixture } = await render();
    card('meta').click();
    fixture.detectChanges();
    expect(el.textContent).toContain('OAuth-App bereit');
    expect(el.querySelector('app-oauth-client-form')).toBeNull();

    button('OAuth-App anpassen')!.click();
    fixture.detectChanges();
    expect(el.querySelector('#wizard-oauth-meta-client-id')).not.toBeNull();
  });

  it('emits retryClients when OAuth app status could not be loaded', async () => {
    const { card, button, el, fixture, host } = await render(
      {},
      {
        tiktok: OAUTH_LOAD_FAILED,
        meta: OAUTH_LOAD_FAILED,
      },
    );
    expect(card('tiktok').textContent).toContain('Nicht geladen');
    card('tiktok').click();
    fixture.detectChanges();
    expect(el.textContent).toContain('OAuth-App nicht geladen');
    button('Erneut versuchen')!.click();
    expect(host.retried()).toBe(1);
  });

  it('connects a webhook account through step 3 and resets back to step 1', async () => {
    const created: PlatformAccount = {
      id: 'acc-9',
      platform: 'discord',
      displayName: 'Releases',
      settings: {},
      status: 'connected',
      createdAt: '2026-12-12T10:00:00Z',
    };
    const { card, button, type, el, fixture, host, toast } = await render({
      'POST /api/accounts': () => jsonResponse(created, 201),
    });

    card('discord').click();
    fixture.detectChanges();
    expect(el.textContent).toContain('Direkt verbindbar');

    button('Weiter zu Schritt 3')!.click();
    fixture.detectChanges();
    type('acc-name', 'Releases');
    type('acc-webhook', 'https://discord.com/api/webhooks/1/abc');
    button('Konto verbinden')!.click();
    await settle(fixture);

    expect(toast.success).toHaveBeenCalledWith('Konto Releases verbunden');
    expect(host.connectedAccounts).toEqual([created]);
    expect(el.textContent).toContain('Wähle die Plattform aus');
  });
});
