import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { PlatformAccount, PlatformInfo, Role } from '../core/models';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
import {
  AUTH_LABELS,
  DISCORD_CONNECT_MODES,
  discordAccountMeta,
  guideRef,
  platformSetup,
} from './account-setup';
import { AccountsPage } from './accounts';

describe('platformSetup', () => {
  it('knows platform specific texts and settings', () => {
    const mastodon = platformSetup('mastodon', 'oauth');
    expect(mastodon.needsClient).toBe(false);
    expect(mastodon.settings.map((s) => [s.key, s.required])).toEqual([['instanceUrl', true]]);
    expect(platformSetup('x', 'oauth').needsClient).toBe(true);
  });

  it('describes the default Reddit user agent', () => {
    const ua = platformSetup('reddit', 'oauth').settings.find((s) => s.key === 'userAgent');
    expect(ua?.required).toBeFalsy();
    expect(ua?.hint).toBe(
      'Optional; Standard: web:<Host>:zenitcast:<Version>. Mit (by /u/deinname) bevorzugt Reddit eigene Angaben.',
    );
  });

  it('falls back to the texts of the auth kind for unknown platforms', () => {
    expect(platformSetup('neu', 'oauth').needsClient).toBe(true);
    expect(platformSetup('neu', 'app-password').intro).toContain('App-Passwort');
    expect(platformSetup('neu', 'webhook').settings).toEqual([]);
  });

  it('falls back to webhook for an unknown auth kind', () => {
    expect(platformSetup('neu', 'magic' as never)).toBe(platformSetup('neu', 'webhook'));
  });
});

describe('guideRef', () => {
  it('names the subsection when there is one', () => {
    expect(guideRef(platformSetup('bluesky', 'app-password'))).toMatch(/„Bluesky“$/);
    expect(guideRef(platformSetup('neu', 'webhook'))).toBe(
      'docs/USER_GUIDE.md, Abschnitt „10. Plattformen verbinden“',
    );
  });

  it('labels every auth kind', () => {
    expect(Object.keys(AUTH_LABELS).sort()).toEqual(['app-password', 'oauth', 'webhook']);
  });
});

describe('discord setup helpers', () => {
  it('exposes bot and legacy webhook connect modes', () => {
    expect(DISCORD_CONNECT_MODES.map((m) => m.value)).toEqual(['bot', 'webhook']);
  });

  it('distinguishes bot-connected Discord accounts from legacy webhooks', () => {
    expect(discordAccountMeta({})).toEqual({
      isBot: false,
      label: 'Webhook (Legacy)',
      detail: '',
    });
    expect(
      discordAccountMeta({
        channelId: '100',
        channelName: 'news',
        guildName: 'Zenit',
        channelType: 'announcement',
      }),
    ).toEqual({
      isBot: true,
      label: 'Bot',
      detail: '📢news · Zenit · Announcement',
    });
  });

  it('switches between Discord Bot wizard and Legacy Webhook form in AccountsPage', async () => {
    const platforms: PlatformInfo[] = [
      { id: 'discord', displayName: 'Discord', capabilities: {}, auth: 'webhook' },
    ];
    const accounts: PlatformAccount[] = [
      {
        id: 'd-bot',
        platform: 'discord',
        displayName: 'Updates',
        settings: {
          channelId: '100',
          channelName: 'updates',
          guildName: 'Zenit',
          channelType: 'text',
        },
        status: 'connected',
        createdAt: '2026-12-19T00:00:00Z',
      },
    ];
    const fake = fakeFetch({
      'GET /api/platforms': () => jsonResponse(platforms),
      'GET /api/accounts': () => jsonResponse(accounts),
      'GET /api/discord/bot/status': () =>
        jsonResponse({ configured: false, interactionsConfigured: false }),
    });
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZToast, useValue: { success: vi.fn(), error: vi.fn() } },
        { provide: ZDialog, useValue: { confirm: () => of(false) } },
      ],
    });
    TestBed.inject(Session).user.set({
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN' as Role,
      active: true,
      createdAt: '2026-12-19T00:00:00Z',
    });
    const fixture = TestBed.createComponent(AccountsPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;

    // Shows Bot badge + channel subtitle in account list
    expect(el.textContent).toContain('#updates · Zenit · Text');
    // Legacy webhook form is visible initially (preserving existing behavior)
    expect(el.querySelector('#acc-webhook')).not.toBeNull();
    expect(el.querySelector('app-discord-bot-wizard')).toBeNull();

    // Switch to Discord Bot mode
    const botBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('Discord Bot'),
    ) as HTMLButtonElement;
    botBtn.click();
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    expect(el.querySelector('app-discord-bot-wizard')).not.toBeNull();
    expect(el.querySelector('#acc-webhook')).toBeNull();

    // Switch back to Legacy Webhook mode
    const legacyBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('Einfacher Webhook'),
    ) as HTMLButtonElement;
    legacyBtn.click();
    fixture.detectChanges();
    expect(el.querySelector('#acc-webhook')).not.toBeNull();
    expect(el.querySelector('app-discord-bot-wizard')).toBeNull();
  });
});
