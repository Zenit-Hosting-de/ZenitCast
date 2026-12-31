import { TestBed } from '@angular/core/testing';
import { of } from 'rxjs';
import { ZDialog } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { ElevenLabsPanel } from './elevenlabs-panel';

function noContentResponse(): Response {
  return new Response(null, { status: 204 });
}

describe('ElevenLabsPanel', () => {
  afterEach(() => {
    TestBed.resetTestingModule();
  });

  async function setup(
    opts: {
      configured?: boolean;
      enabled?: boolean;
      isAdmin?: boolean;
      routes?: Record<string, Responder>;
    } = {},
  ) {
    const defaultRoutes: Record<string, Responder> = {
      'PUT /api/media/providers/elevenlabs/key': () => noContentResponse(),
      'DELETE /api/media/providers/elevenlabs/key': () => noContentResponse(),
      'POST /api/media/providers/elevenlabs/test': () =>
        jsonResponse({
          provider: 'elevenlabs',
          ok: true,
          authMode: 'api-key',
          latencyMs: 42,
          message: 'OK',
        }),
      'GET /api/media/providers/elevenlabs/account': () =>
        jsonResponse({
          provider: 'elevenlabs',
          connected: true,
          tier: 'creator',
          status: 'active',
          characterCount: 1600,
          characterLimit: 100000,
          remainingChars: 98400,
          nextResetAt: '2027-01-31T00:00:00Z',
          voiceLimit: 30,
        }),
      'GET /api/media/providers/elevenlabs/voices': () =>
        jsonResponse({
          voices: [
            {
              id: 'v-lukas',
              name: 'Lukas',
              language: 'de',
              previewUrl: 'https://example.com/l.mp3',
            },
          ],
        }),
      ...opts.routes,
    };

    const mock = fakeFetch(defaultRoutes);
    const confirmSpy = vi.fn(() => of(true));

    await TestBed.configureTestingModule({
      imports: [ElevenLabsPanel],
      providers: [
        { provide: FETCH, useValue: mock.fetch },
        { provide: ZDialog, useValue: { confirm: confirmSpy } },
      ],
    }).compileComponents();

    const fixture = TestBed.createComponent(ElevenLabsPanel);
    fixture.componentRef.setInput('configured', opts.configured ?? false);
    fixture.componentRef.setInput('enabled', opts.enabled ?? false);
    fixture.componentRef.setInput('isAdmin', opts.isAdmin ?? true);
    fixture.componentRef.setInput('models', ['eleven_v3', 'eleven_flash_v2_5']);
    let changedCount = 0;
    fixture.componentInstance.changed.subscribe(() => {
      changedCount += 1;
    });
    fixture.detectChanges();
    await fixture.whenStable();
    await new Promise((r) => setTimeout(r, 0));
    fixture.detectChanges();

    return {
      fixture,
      el: fixture.nativeElement as HTMLElement,
      requests: mock.requests,
      confirmSpy,
      getChangedCount: () => changedCount,
    };
  }

  it('shows login link and inline API key form when unconfigured for admins', async () => {
    const { el } = await setup({ configured: false, isAdmin: true });
    const link = el.querySelector('a[href="https://elevenlabs.io/app/settings/api-keys"]');
    expect(link).not.toBeNull();
    expect(link?.getAttribute('target')).toBe('_blank');
    expect(el.querySelector('#elevenlabs-api-key-input')).not.toBeNull();
  });

  it('hides connect form and disconnect button for non-admins', async () => {
    const { el } = await setup({ configured: false, isAdmin: false });
    expect(el.querySelector('#elevenlabs-api-key-input')).toBeNull();
    expect(el.textContent).toContain('Noch nicht verbunden');
  });

  it('connects with API key, tests connection, loads account quota and voices, and clears input', async () => {
    const { fixture, el, requests, getChangedCount } = await setup({
      configured: false,
      isAdmin: true,
    });

    const input = el.querySelector('#elevenlabs-api-key-input') as HTMLInputElement;
    input.value = 'sk_test_secret_123';
    input.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    const form = el.querySelector('form') as HTMLFormElement;
    form.dispatchEvent(new Event('submit'));
    await new Promise((r) => setTimeout(r, 0));
    fixture.componentRef.setInput('configured', true);
    fixture.detectChanges();
    await new Promise((r) => setTimeout(r, 0));
    fixture.detectChanges();

    expect(requests.some((r) => r.method === 'PUT' && r.url.endsWith('/elevenlabs/key'))).toBe(
      true,
    );
    expect(requests.some((r) => r.method === 'POST' && r.url.endsWith('/elevenlabs/test'))).toBe(
      true,
    );
    expect(requests.some((r) => r.method === 'GET' && r.url.endsWith('/elevenlabs/account'))).toBe(
      true,
    );
    expect(requests.some((r) => r.method === 'GET' && r.url.endsWith('/elevenlabs/voices'))).toBe(
      true,
    );
    expect(getChangedCount()).toBe(1);
    expect(el.textContent).toContain('98.400');
    expect(el.textContent).toContain('creator');
    expect(input.value).toBe('');
  });

  it('displays scoped-key hint when subscription endpoint is restricted', async () => {
    const { el } = await setup({
      configured: true,
      enabled: true,
      routes: {
        'GET /api/media/providers/elevenlabs/account': () =>
          jsonResponse({
            provider: 'elevenlabs',
            connected: true,
            scopedKey: true,
            status: 'active',
          }),
      },
    });
    expect(el.textContent).toContain('Eingeschränkter API-Schlüssel');
    expect(el.textContent).toContain('Konto verbunden');
  });

  it('disconnects after confirm dialog and emits changed', async () => {
    const { fixture, el, requests, confirmSpy, getChangedCount } = await setup({
      configured: true,
      enabled: true,
      isAdmin: true,
    });

    const btn = Array.from(el.querySelectorAll('button')).find((b) =>
      b.textContent?.includes('Abmelden / Schlüssel entfernen'),
    );
    expect(btn).toBeTruthy();
    btn!.click();
    await new Promise((r) => setTimeout(r, 0));
    fixture.detectChanges();

    expect(confirmSpy).toHaveBeenCalledTimes(1);
    expect(requests.some((r) => r.method === 'DELETE' && r.url.endsWith('/elevenlabs/key'))).toBe(
      true,
    );
    expect(getChangedCount()).toBe(1);
  });
});
