import { TestBed } from '@angular/core/testing';
import { ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { OAuthClientInfo, PlatformInfo } from '../core/models';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { OAuthClientForm, redirectWarning } from './oauth-client-form';

const x: PlatformInfo = { id: 'x', displayName: 'X', capabilities: {}, auth: 'oauth' };
const stored: OAuthClientInfo = {
  clientId: 'alt-id',
  configured: true,
  redirectUri: 'https://zenitcast.example/api/accounts/oauth/x/callback',
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

function render(client: OAuthClientInfo | null, routes: Record<string, Responder> = {}) {
  const fake = fakeFetch(routes);
  const toast = { success: vi.fn(), error: vi.fn() };
  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
    ],
  });
  const fixture = TestBed.createComponent(OAuthClientForm);
  fixture.componentRef.setInput('platform', x);
  fixture.componentRef.setInput('client', client);
  const saved: OAuthClientInfo[] = [];
  fixture.componentInstance.saved.subscribe((info) => saved.push(info));
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const input = (part: string) => el.querySelector(`#oauth-x-${part}`) as HTMLInputElement;
  const type = (part: string, value: string) => {
    input(part).value = value;
    input(part).dispatchEvent(new Event('input'));
    fixture.detectChanges();
  };
  const submit = async () => {
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(fixture);
  };
  return { fixture, el, input, type, submit, toast, saved, requests: fake.requests };
}

describe('OAuthClientForm', () => {
  it('shows the redirect URL and the stored client ID, never a secret', () => {
    const { el, input } = render(stored);
    expect(input('redirect').value).toBe(stored.redirectUri);
    expect(input('client-id').value).toBe('alt-id');
    expect(input('client-secret').value).toBe('');
    expect(el.textContent).toContain('Eingerichtet');
    expect(el.textContent).toContain('Leer lassen, um es zu behalten.');
  });

  it('requires client ID and, for a new app, the secret', async () => {
    const { el, type, submit, requests } = render(null);
    expect(el.textContent).toContain('Fehlt');
    await submit();
    expect(el.textContent).toContain('Gib die Client-ID deiner App ein.');

    type('client-id', 'neu');
    await submit();
    expect(el.textContent).toContain('Gib das Client-Secret deiner App ein.');
    expect(el.textContent).not.toContain('Gib die Client-ID deiner App ein.');
    expect(requests).toEqual([]);
  });

  it('keeps the stored secret when the field stays empty', async () => {
    const { submit, saved, toast, requests } = render(stored, {
      'PUT /api/platforms/x/oauth-client': () => jsonResponse(stored),
    });
    await submit();
    expect(JSON.parse(String(requests[0].body))).toEqual({ clientId: 'alt-id' });
    expect(saved).toEqual([stored]);
    expect(toast.success).toHaveBeenCalledWith('App für X gespeichert');
  });

  it('sends trimmed values and clears the secret after saving', async () => {
    const { input, type, submit, requests } = render(stored, {
      'PUT /api/platforms/x/oauth-client': () => jsonResponse({ ...stored, clientId: 'neu' }),
    });
    type('client-id', '  neu ');
    type('client-secret', ' s3cret ');
    await submit();
    expect(JSON.parse(String(requests[0].body))).toEqual({
      clientId: 'neu',
      clientSecret: 's3cret',
    });
    expect(input('client-secret').value).toBe('');
  });

  it('shows the server error and keeps the entered secret', async () => {
    const { el, input, type, submit, saved } = render(null, {
      'PUT /api/platforms/x/oauth-client': () =>
        jsonResponse({ error: { code: 'validation', message: 'Client-ID ist ungültig.' } }, 400),
    });
    type('client-id', 'neu');
    type('client-secret', 's3cret');
    await submit();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Client-ID ist ungültig.');
    expect(input('client-secret').value).toBe('s3cret');
    expect(saved).toEqual([]);
  });

  it('copies the redirect URL with 1 click and shows a toast', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('navigator', { ...globalThis.navigator, clipboard: { writeText } });
    try {
      const { el, fixture, toast } = render(stored);
      const copyBtn = el.querySelector(
        'button[aria-label="Redirect-URL für X kopieren"]',
      ) as HTMLButtonElement;
      expect(copyBtn).not.toBeNull();
      copyBtn.click();
      await settle(fixture);
      expect(writeText).toHaveBeenCalledWith(stored.redirectUri);
      expect(toast.success).toHaveBeenCalledWith('Redirect-URL kopiert');
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('warns on http redirect URLs for LinkedIn, X, Meta and TikTok', () => {
    expect(redirectWarning('http://zc.lan/cb', 'http://zc.lan')).toContain(
      'LinkedIn, X, Meta und TikTok verlangen HTTPS.',
    );
  });
});
