import { TestBed } from '@angular/core/testing';
import { ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import {
  InstagramDiscoverySession,
  InstagramOneClickStatus,
  PlatformAccount,
} from '../core/models';
import { RecordedRequest, Responder, fakeFetch, jsonResponse } from '../core/testing';
import { IG_OAUTH_NAVIGATE, InstagramOneClickWizard } from './instagram-one-click-wizard';

const NOW = '2026-12-19T10:00:00Z';

const STATUS_UNCONFIGURED: InstagramOneClickStatus = {
  appConfigured: false,
  publicMediaReady: false,
  connectedInstagramCount: 0,
  connectedFacebookCount: 0,
  accounts: [],
};

const STATUS_CONFIGURED: InstagramOneClickStatus = {
  appConfigured: true,
  appId: '123456789012345',
  redirectUri: 'https://zenitcast.example/api/oauth/meta/callback',
  publicMediaReady: true,
  publicUrl: 'https://zenitcast.example',
  connectedInstagramCount: 1,
  connectedFacebookCount: 0,
  accounts: [
    {
      id: 'acc-ig-existing',
      displayName: '@existing_brand',
      target: 'instagram',
      pageId: 'page-2',
      pageName: 'Existing Brand Page',
      instagramUserId: 'ig-2',
      instagramUsername: 'existing_brand',
      status: 'connected',
    },
  ],
};

const DISCOVERY_SESSION: InstagramDiscoverySession = {
  expiresAt: '2026-12-19T10:15:00Z',
  pages: [
    {
      pageId: 'page-1',
      pageName: 'Zenit Studio',
      hasInstagram: true,
      instagramUserId: 'ig-1',
      instagramUsername: 'zenit_studio',
      instagramName: 'Zenit Studio DE',
      profilePictureUrl: 'https://cdn.example.com/zenit.jpg',
      followersCount: 12450,
      mediaCount: 84,
      alreadyConnectedInstagram: false,
      alreadyConnectedPage: false,
    },
    {
      pageId: 'page-2',
      pageName: 'Existing Brand Page',
      hasInstagram: true,
      instagramUserId: 'ig-2',
      instagramUsername: 'existing_brand',
      instagramName: 'Existing Brand',
      profilePictureUrl: 'https://cdn.example.com/existing.jpg',
      followersCount: 3200,
      alreadyConnectedInstagram: true,
      alreadyConnectedPage: false,
    },
    {
      pageId: 'page-3',
      pageName: 'Nur Facebook Seite',
      hasInstagram: false,
      alreadyConnectedInstagram: false,
      alreadyConnectedPage: true,
    },
  ],
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 8; i++) {
    await Promise.resolve();
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

interface Options {
  isAdmin?: boolean;
  discoveryToken?: string | null;
  routes?: Record<string, Responder>;
}

async function render(options: Options = {}) {
  const fake = fakeFetch({
    'GET /api/meta/instagram/status': () => jsonResponse(STATUS_UNCONFIGURED),
    ...options.routes,
  });
  const toast = { success: vi.fn(), error: vi.fn() };
  const navigate = vi.fn();
  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
      { provide: IG_OAUTH_NAVIGATE, useValue: navigate },
    ],
  });
  const fixture = TestBed.createComponent(InstagramOneClickWizard);
  fixture.componentRef.setInput('isAdmin', options.isAdmin ?? true);
  if (options.discoveryToken !== undefined) {
    fixture.componentRef.setInput('discoveryToken', options.discoveryToken);
  }
  const connectedEvents: PlatformAccount[][] = [];
  let clearedCount = 0;
  let manualCount = 0;
  fixture.componentInstance.accountsConnected.subscribe((accs) => connectedEvents.push(accs));
  fixture.componentInstance.discoveryCleared.subscribe(() => {
    clearedCount++;
  });
  fixture.componentInstance.openManualFallback.subscribe(() => {
    manualCount++;
  });
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url === url);
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find(
      (b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label,
    );
  return {
    fixture,
    el,
    sent,
    button,
    toast,
    navigate,
    connectedEvents,
    clearedCount: () => clearedCount,
    manualCount: () => manualCount,
  };
}

describe('InstagramOneClickWizard', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('shows expanded Step 1 with copyable Redirect-URL and disabled 1-Click button when unconfigured', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });

    const { fixture, el, button, manualCount } = await render();

    expect(el.querySelector('#ig-step1-body')).not.toBeNull();
    expect(el.querySelector('app-oauth-client-form')).not.toBeNull();
    expect(el.querySelector('[data-testid="ig-public-media-warning"]')).not.toBeNull();

    const redirectInput = el.querySelector('#ig-redirect-uri') as HTMLInputElement;
    expect(redirectInput).not.toBeNull();
    expect(redirectInput.value).toContain('/api/oauth/meta/callback');

    const oneClickBtn = el.querySelector('[data-testid="ig-one-click-btn"]') as HTMLButtonElement;
    expect(oneClickBtn.disabled).toBe(true);

    const copyBtn = el.querySelector('[data-testid="ig-copy-redirect-btn"]') as HTMLButtonElement;
    copyBtn.click();
    await settle(fixture);

    expect(writeText).toHaveBeenCalledWith(redirectInput.value);
    expect(el.textContent).toContain('Redirect-URL kopiert.');

    button('Manuell einrichten')!.click();
    expect(manualCount()).toBe(1);
  });

  it('collapses Step 1 after saving Meta OAuth client and enables 1-Click button', async () => {
    let configured = false;
    const { fixture, el } = await render({
      routes: {
        'GET /api/meta/instagram/status': () =>
          jsonResponse(configured ? STATUS_CONFIGURED : STATUS_UNCONFIGURED),
        'PUT /api/platforms/meta/oauth-client': () => {
          configured = true;
          return jsonResponse({
            clientId: '123456789012345',
            configured: true,
            redirectUri: 'https://zenitcast.example/api/oauth/meta/callback',
          });
        },
      },
    });

    const idInput = el.querySelector('#oauth-meta-client-id') as HTMLInputElement;
    const secretInput = el.querySelector('#oauth-meta-client-secret') as HTMLInputElement;
    idInput.value = '123456789012345';
    idInput.dispatchEvent(new Event('input'));
    secretInput.value = 'super-app-secret';
    secretInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(fixture);

    expect(el.querySelector('#ig-step1-body')).toBeNull();
    const oneClickBtn = el.querySelector('[data-testid="ig-one-click-btn"]') as HTMLButtonElement;
    expect(oneClickBtn.disabled).toBe(false);
  });

  it('collapses Step 1 when configured, toggles app form, starts discover, and blocks unsafe URLs', async () => {
    const { fixture, el, sent, navigate, manualCount } = await render({
      routes: {
        'GET /api/meta/instagram/status': () => jsonResponse(STATUS_CONFIGURED),
        'POST /api/meta/instagram/discover/start': () =>
          jsonResponse({ authorizeUrl: 'https://www.facebook.com/v20.0/dialog/oauth?state=abc' }),
      },
    });

    expect(el.querySelector('#ig-step1-body')).toBeNull();
    expect(el.querySelector('[data-testid="ig-public-media-warning"]')).toBeNull();

    const toggleFormBtn = el.querySelector('[data-testid="ig-toggle-app-form"]') as HTMLButtonElement;
    expect(toggleFormBtn.getAttribute('aria-expanded')).toBe('false');
    toggleFormBtn.click();
    fixture.detectChanges();
    expect(toggleFormBtn.getAttribute('aria-expanded')).toBe('true');
    expect(el.querySelector('#ig-step1-body')).not.toBeNull();

    // Toggle autoConnectSingle off (paired via ariaLabelledby)
    const autoToggle = el.querySelector(
      'z-toggle [aria-labelledby="ig-auto-connect-label"]',
    ) as HTMLElement;
    expect(autoToggle).not.toBeNull();
    autoToggle.click();
    fixture.detectChanges();

    const oneClickBtn = el.querySelector('[data-testid="ig-one-click-btn"]') as HTMLButtonElement;
    expect(oneClickBtn.disabled).toBe(false);
    oneClickBtn.click();
    await settle(fixture);

    expect(JSON.parse(String(sent('POST', '/api/meta/instagram/discover/start')[0].body))).toEqual({
      autoConnectSingle: false,
    });
    expect(navigate).toHaveBeenCalledWith(
      'https://www.facebook.com/v20.0/dialog/oauth?state=abc',
    );

    const manualBtn = el.querySelector('[data-testid="ig-manual-fallback-btn"]') as HTMLButtonElement;
    manualBtn.click();
    expect(manualCount()).toBe(1);
  });

  it('rejects unsafe authorizeUrl without navigating', async () => {
    const { fixture, el, navigate } = await render({
      routes: {
        'GET /api/meta/instagram/status': () => jsonResponse(STATUS_CONFIGURED),
        'POST /api/meta/instagram/discover/start': () =>
          jsonResponse({ authorizeUrl: 'javascript:alert(1)' }),
      },
    });

    (el.querySelector('[data-testid="ig-one-click-btn"]') as HTMLButtonElement).click();
    await settle(fixture);

    expect(navigate).not.toHaveBeenCalled();
    expect(el.textContent).toContain('Die erhaltene Anmelde-URL ist ungültig.');
  });

  it('renders discovery picker with avatar fallback, Bereits verbunden badges, preselected unconnected IG, and connects accounts', async () => {
    const created: PlatformAccount = {
      id: 'acc-ig-1',
      platform: 'meta',
      displayName: '@zenit_studio',
      settings: { target: 'instagram', pageId: 'page-1' },
      status: 'connected',
      createdAt: NOW,
    };
    const { fixture, el, sent, toast, connectedEvents, clearedCount } = await render({
      discoveryToken: 'disc-tok-1',
      routes: {
        'GET /api/meta/instagram/status': () => jsonResponse(STATUS_CONFIGURED),
        'GET /api/meta/instagram/discover/disc-tok-1': () => jsonResponse(DISCOVERY_SESSION),
        'POST /api/meta/instagram/connect': () =>
          jsonResponse({
            accounts: [created],
            skipped: [{ pageId: 'page-2', target: 'instagram', reason: 'already_connected' }],
          }),
      },
    });

    // Focus moved to Step 3 heading
    expect(document.activeElement?.id).toBe('ig-step3-heading');

    // Content & German follower formatting
    expect(el.textContent).toContain('@zenit_studio');
    expect(el.textContent).toContain('12.450 Follower');
    expect(el.textContent).toContain('Nur Facebook Seite');
    expect(el.textContent).toContain('Bereits verbunden');

    // Avatar error fallback swaps broken img for monogram div
    const page1Card = el.querySelector('[data-page-id="page-1"]') as HTMLElement;
    const img = page1Card.querySelector('img.igw-avatar') as HTMLImageElement;
    expect(img).not.toBeNull();
    img.dispatchEvent(new Event('error'));
    fixture.detectChanges();
    expect(page1Card.querySelector('img.igw-avatar')).toBeNull();
    expect(page1Card.querySelector('.igw-avatar-fallback')?.textContent?.trim()).toBe('Z');

    // Pre-selected only unconnected IG (page-1 instagram)
    const connectBtn = el.querySelector(
      '[data-testid="ig-connect-selected-btn"]',
    ) as HTMLButtonElement;
    expect(connectBtn.textContent).toContain('(1)');

    // Already connected checkboxes are disabled
    const page2IgInput = el.querySelector(
      '[data-page-id="page-2"] z-checkbox input',
    ) as HTMLInputElement;
    expect(page2IgInput.disabled).toBe(true);
    const page3PageInput = el.querySelector(
      '[data-page-id="page-3"] z-checkbox input',
    ) as HTMLInputElement;
    expect(page3PageInput.disabled).toBe(true);

    // Also select Facebook page of page-1
    const page1Checkboxes = el.querySelectorAll(
      '[data-page-id="page-1"] z-checkbox input',
    ) as NodeListOf<HTMLInputElement>;
    expect(page1Checkboxes[0].checked).toBe(true);
    expect(page1Checkboxes[1].checked).toBe(false);
    page1Checkboxes[1].click();
    fixture.detectChanges();
    expect(connectBtn.textContent).toContain('(2)');

    connectBtn.click();
    await settle(fixture);

    expect(JSON.parse(String(sent('POST', '/api/meta/instagram/connect')[0].body))).toEqual({
      discoveryToken: 'disc-tok-1',
      items: [
        {
          pageId: 'page-1',
          target: 'instagram',
          displayName: '@zenit_studio',
          imageUrl: 'https://cdn.example.com/zenit.jpg',
        },
        {
          pageId: 'page-1',
          target: 'page',
          displayName: 'Zenit Studio',
        },
      ],
    });
    expect(connectedEvents).toEqual([[created]]);
    expect(clearedCount()).toBe(1);
    expect(toast.success).toHaveBeenCalledWith('1 Konto verbunden, 1 übersprungen.');
    expect(el.querySelector('[data-testid="ig-connect-summary"]')?.textContent).toContain(
      '1 Konto verbunden, 1 übersprungen.',
    );
  });

  it('emits discoveryCleared when cancelling discovery picker', async () => {
    const { el, clearedCount } = await render({
      discoveryToken: 'disc-tok-cancel',
      routes: {
        'GET /api/meta/instagram/status': () => jsonResponse(STATUS_CONFIGURED),
        'GET /api/meta/instagram/discover/disc-tok-cancel': () => jsonResponse(DISCOVERY_SESSION),
      },
    });

    (el.querySelector('[data-testid="ig-cancel-discovery-btn"]') as HTMLButtonElement).click();
    expect(clearedCount()).toBe(1);
  });

  it('shows read-only status for EDITOR without secret inputs or connect actions', async () => {
    const { el, sent } = await render({
      isAdmin: false,
      discoveryToken: 'should-not-load',
      routes: {
        'GET /api/meta/instagram/status': () => jsonResponse(STATUS_CONFIGURED),
      },
    });

    expect(el.querySelector('[data-testid="ig-readonly-status"]')).not.toBeNull();
    expect(el.textContent).toContain('1 Instagram-Konto');
    expect(el.textContent).toContain('Medien-URLs (HTTPS) bereit');
    expect(el.querySelector('input[type="password"]')).toBeNull();
    expect(el.querySelector('app-oauth-client-form')).toBeNull();
    expect(el.querySelector('[data-testid="ig-one-click-btn"]')).toBeNull();
    expect(el.querySelector('[data-testid="igw-stepper"]')).toBeNull();
    expect(sent('GET', '/api/meta/instagram/discover/should-not-load')).toEqual([]);
  });

  it('shows clear expired/invalid discovery error state with retry button', async () => {
    const { fixture, el, button, clearedCount, navigate } = await render({
      discoveryToken: 'expired-tok',
      routes: {
        'GET /api/meta/instagram/status': () => jsonResponse(STATUS_CONFIGURED),
        'GET /api/meta/instagram/discover/expired-tok': () =>
          jsonResponse(
            { error: { code: 'not_found', message: 'Auswahl-Sitzung ist abgelaufen.' } },
            404,
          ),
        'POST /api/meta/instagram/discover/start': () =>
          jsonResponse({ authorizeUrl: 'https://www.facebook.com/dialog/oauth?retry=1' }),
      },
    });

    expect(el.querySelector('[data-testid="ig-discovery-error"]')).not.toBeNull();
    expect(el.textContent).toContain('Auswahl-Sitzung ist abgelaufen.');

    button('Erneut verbinden')!.click();
    await settle(fixture);

    expect(clearedCount()).toBe(1);
    expect(navigate).toHaveBeenCalledWith('https://www.facebook.com/dialog/oauth?retry=1');
  });
});
