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
  DISCORD_CTA_LABEL_MAX,
  DISCORD_CTA_LABEL_WARN_AT,
  DISCORD_DISPLAY_NAME_MAX,
  DISCORD_THREAD_TEMPLATE_MAX,
  META_CONNECT_MODES,
  META_DISPLAY_NAME_MAX,
  discordAccountMeta,
  discordEmbedColorFeedback,
  guideRef,
  metaAccountMeta,
  normalizeDiscordEmbedColor,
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
    const discordIntro = platformSetup('discord', 'webhook').intro;
    expect(discordIntro).toContain('Legacy-Webhook');
    expect(discordIntro).toContain('Discord Bot');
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
      detail: '#news · Zenit · Announcement',
    });
    expect(
      discordAccountMeta({
        channelId: '101',
        channelName: 'ideas',
        guildName: 'Zenit',
        channelType: 'forum',
      }),
    ).toEqual({
      isBot: true,
      label: 'Bot',
      detail: '#ideas · Zenit · Forum',
    });
  });

  it('exposes consistent Discord inline settings limits', () => {
    expect(DISCORD_DISPLAY_NAME_MAX).toBe(200);
    expect(DISCORD_THREAD_TEMPLATE_MAX).toBe(100);
    expect(DISCORD_CTA_LABEL_MAX).toBe(80);
    expect(DISCORD_CTA_LABEL_WARN_AT).toBe(64);
  });

  it('normalizes and validates optional Discord embed colors', () => {
    expect(normalizeDiscordEmbedColor('')).toBe('');
    expect(normalizeDiscordEmbedColor('   ')).toBe('');
    expect(normalizeDiscordEmbedColor('#5865f2')).toBe('#5865F2');
    expect(normalizeDiscordEmbedColor('  ff00aa ')).toBe('#FF00AA');
    expect(normalizeDiscordEmbedColor('#123')).toBeNull();
    expect(normalizeDiscordEmbedColor('#GGGGGG')).toBeNull();
    expect(normalizeDiscordEmbedColor('blue')).toBeNull();
    expect(normalizeDiscordEmbedColor('#1234567')).toBeNull();
  });

  it('returns clear inline feedback for Discord embed colors', () => {
    expect(discordEmbedColorFeedback('')).toEqual({
      status: 'empty',
      normalized: '',
      message: '',
    });
    expect(discordEmbedColorFeedback('5865f2')).toEqual({
      status: 'valid',
      normalized: '#5865F2',
      message: 'Gültige Farbe: #5865F2',
    });
    expect(discordEmbedColorFeedback('nope')).toEqual({
      status: 'invalid',
      normalized: '',
      message: 'Ungültiges Format – erwartet wird #RRGGBB (z. B. #5865F2).',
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
    // Discord Bot wizard is visible by default
    expect(el.querySelector('app-discord-bot-wizard')).not.toBeNull();
    expect(el.querySelector('#acc-webhook')).toBeNull();

    // Switch to Legacy Webhook mode
    const legacyBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('Einfacher Webhook'),
    ) as HTMLButtonElement;
    legacyBtn.click();
    fixture.detectChanges();
    expect(el.querySelector('#acc-webhook')).not.toBeNull();
    expect(el.querySelector('app-discord-bot-wizard')).toBeNull();

    // Switch back to Discord Bot mode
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
  });
});

describe('meta setup helpers', () => {
  it('exposes oneclick and manual connect modes and display name limit', () => {
    expect(META_CONNECT_MODES.map((m) => m.value)).toEqual(['oneclick', 'manual']);
    expect(META_CONNECT_MODES[0].label).toContain('1-Klick');
    expect(META_DISPLAY_NAME_MAX).toBe(200);
  });

  it('distinguishes Instagram Business accounts from Facebook pages', () => {
    expect(
      metaAccountMeta({
        target: 'instagram',
        instagramUsername: '@zenithosting',
        pageName: 'Zenit Hosting',
        pageId: '12345',
      }),
    ).toEqual({
      isInstagram: true,
      label: 'Instagram',
      detail: '@zenithosting · Zenit Hosting · 12345',
    });

    expect(
      metaAccountMeta({
        target: 'page',
        pageName: 'Zenit News',
        pageId: '98765',
      }),
    ).toEqual({
      isInstagram: false,
      label: 'Facebook-Seite',
      detail: 'Zenit News · 98765',
    });

    expect(metaAccountMeta({})).toEqual({
      isInstagram: false,
      label: 'Facebook-Seite',
      detail: '',
    });
  });

  it('switches between Instagram 1-Click wizard and manual Meta OAuth form in AccountsPage', async () => {
    const platforms: PlatformInfo[] = [
      { id: 'meta', displayName: 'Meta', capabilities: {}, auth: 'oauth' },
    ];
    const accounts: PlatformAccount[] = [
      {
        id: 'ig-1',
        platform: 'meta',
        displayName: 'Zenit IG',
        settings: {
          target: 'instagram',
          instagramUsername: 'zenit',
          pageId: '42',
          pageName: 'Zenit Page',
        },
        status: 'connected',
        createdAt: '2026-12-19T00:00:00Z',
      },
    ];
    const fake = fakeFetch({
      'GET /api/platforms': () => jsonResponse(platforms),
      'GET /api/accounts': () => jsonResponse(accounts),
      'GET /api/platforms/meta/oauth-client': () =>
        jsonResponse({ clientId: '', configured: false, redirectUri: 'https://z/api/oauth/meta/callback' }),
      'GET /api/meta/instagram/status': () =>
        jsonResponse({
          appConfigured: false,
          publicMediaReady: true,
          connectedInstagramCount: 1,
          connectedFacebookCount: 0,
          accounts: [],
        }),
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

    expect(el.textContent).toContain('Instagram');
    expect(el.textContent).toContain('@zenit · Zenit Page · 42');
    expect(el.querySelector('app-instagram-one-click-wizard')).not.toBeNull();
    expect(el.querySelector('#acc-set-target')).toBeNull();

    const manualBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('Manuell'),
    ) as HTMLButtonElement;
    manualBtn.click();
    fixture.detectChanges();
    expect(el.querySelector('app-instagram-one-click-wizard')).toBeNull();
    expect(el.querySelector('#acc-set-target')).not.toBeNull();

    const oneClickBtn = [...el.querySelectorAll('z-segment button')].find((b) =>
      b.textContent?.includes('1-Klick'),
    ) as HTMLButtonElement;
    oneClickBtn.click();
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    expect(el.querySelector('app-instagram-one-click-wizard')).not.toBeNull();
    expect(el.querySelector('#acc-set-target')).toBeNull();
  });
});
