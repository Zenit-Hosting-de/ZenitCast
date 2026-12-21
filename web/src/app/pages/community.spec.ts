import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { Api } from '../core/api';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
import { CommunityPage } from './community';

const NOW = '2026-12-20T18:00:00Z';

const admin: User = {
  id: 'u-admin',
  username: 'admin',
  displayName: 'Ada Admin',
  role: 'ADMIN',
  active: true,
  createdAt: NOW,
};

const sampleSettingsDoc = {
  enabled: true,
  welcomeDmTemplate: 'Hey {{user}}, willkommen bei {{title}}! Infos: {{url}}\n\n{{footer}}',
  discord: {
    enabled: true,
    autoReactionsDefault: ['🔥', '🚀', '❤️'],
    autoThreadDefault: false,
    showHelpButtonDefault: true,
    showFeedbackButtonDefault: true,
    defaultVoucherSlug: 'winter-10',
    helpIntro: 'Hey! Schreib uns kurz dein Anliegen – wir helfen dir weiter.',
    tariffsIntro: 'Alle Infos zu unseren aktuellen Tarifen bei Zenit-Hosting.',
    publicCommandsEnabled: true,
    perUserCooldownSeconds: 15,
    dmFallbackEphemeral: true,
    footerText: 'ZenitCast Community · Zenit-Hosting',
  },
  instagram: {
    enabled: false,
    autoReplyEnabled: false,
    commentKeywords: ['rabatt', 'code', 'gutschein', 'hilfe'],
    dmIntro: 'Hey {{user}}, danke für deinen Kommentar zu {{title}}!',
    optInNotice:
      'Automatische Instagram-Antworten sind ein Opt-in und müssen vor dem Aktivieren ausdrücklich freigegeben werden.',
  },
  dmTemplates: {
    voucher:
      'Hey {{user}}, hier ist dein Gutschein für {{title}}: {{discount}} mit dem Code `{{code}}`.\n{{url}}\n\n{{footer}}',
    faq: 'Hey {{user}}, hier sind die Infos zu {{title}}: {{url}}\n\n{{footer}}',
    welcome: 'Hey {{user}}, willkommen bei {{title}}!\n{{url}}\n\n{{footer}}',
    supportConfirm:
      'Hey {{user}}, wir haben deine Anfrage zu {{title}} erhalten.\n{{url}}\n\n{{footer}}',
  },
  support: {
    enabled: false,
    escalationChannelId: 'ch-support',
    ticketPrefix: 'ZC',
    responseSla: 'in der Regel innerhalb von 24 Stunden',
    supportUrl: 'https://zenit-hosting.de/support',
    includeLiveContext: true,
    includeBrandProducts: true,
  },
  backend: {
    enabled: true,
    baseUrl: '',
    syncIntervalMinutes: 15,
    syncUtmCampaigns: true,
    allowLocalVouchers: true,
    timeoutSeconds: 10,
    allowPrivate: false,
  },
};

const sampleSettingsResponse = {
  version: 2,
  data: sampleSettingsDoc,
};

const sampleVouchers = [
  {
    id: 'v-1',
    slug: 'winter-10',
    title: 'Winter-Aktion 10 %',
    description: 'Rabatt für neue Gameserver-Bestellungen',
    codeMode: 'shared',
    sharedCode: 'WINTER-TEST-10',
    discountLabel: '10 % Rabatt',
    redeemUrl: 'https://zenit-hosting.de/gutschein',
    maxClaims: 100,
    claimedCount: 14,
    perUserLimit: 1,
    cooldownSeconds: 60,
    active: true,
    createdAt: NOW,
    updatedAt: NOW,
  },
  {
    id: 'v-2',
    slug: 'vip-pool',
    title: 'VIP-Code-Pool',
    description: 'Einmalcodes für Community-Events',
    codeMode: 'unique_pool',
    codePool: ['VIP-POOL-1', 'VIP-POOL-2'],
    discountLabel: '15 % Rabatt',
    redeemUrl: 'https://zenit-hosting.de/vip',
    maxClaims: 50,
    claimedCount: 8,
    perUserLimit: 1,
    cooldownSeconds: 0,
    active: false,
    createdAt: NOW,
    updatedAt: NOW,
  },
];

const sampleClaims = [
  {
    id: 'cl-1',
    voucherId: 'v-1',
    voucherSlug: 'winter-10',
    platform: 'discord',
    externalUserId: '123456789',
    username: 'alex_z',
    codeIssued: 'WINTER-TEST-10',
    dmSent: true,
    dmFallback: false,
    createdAt: NOW,
  },
];

const sampleFaqs = [
  {
    id: 'f-1',
    slug: 'server-start',
    topic: 'gameserver',
    question: 'Wie schnell ist mein Gameserver online?',
    answer: 'In der Regel innerhalb weniger Minuten nach Bestellung.',
    keywords: ['start', 'zeit', 'gameserver'],
    actionLabel: 'Zum Support',
    actionUrl: 'https://zenit-hosting.de/support',
    priority: 10,
    active: true,
    hitCount: 27,
    createdAt: NOW,
    updatedAt: NOW,
  },
];

const sampleActivity = [
  {
    id: 'act-1',
    platform: 'discord',
    kind: 'voucher_claim',
    action: 'claim:winter-10',
    externalUserId: '123456789',
    username: 'alex_z',
    channelId: 'ch-deals',
    refId: 'v-1',
    outcome: 'ok',
    detail: 'DM erfolgreich zugestellt',
    latencyMs: 142,
    createdAt: NOW,
  },
  {
    id: 'act-2',
    platform: 'discord',
    kind: 'faq_hit',
    action: 'faq:server-start',
    externalUserId: '987654321',
    username: 'mira_h',
    channelId: 'ch-help',
    refId: 'f-1',
    outcome: 'fallback',
    detail: 'Ephemeral-Fallback genutzt',
    latencyMs: 88,
    createdAt: NOW,
  },
];

const sampleOverview = {
  vouchersTotal: 2,
  vouchersActive: 1,
  totalClaims: 22,
  claims24h: 7,
  faqsActive: 1,
  interactions24h: 41,
  dmSuccessRate: 0.92,
  recentActivity: sampleActivity,
};

type ApiMock = Record<string, ReturnType<typeof vi.fn>>;

function createApiMock(overrides: Partial<ApiMock> = {}): ApiMock {
  return {
    communityOverview: vi.fn().mockResolvedValue(sampleOverview),
    communitySettings: vi.fn().mockResolvedValue(sampleSettingsResponse),
    saveCommunitySettings: vi.fn().mockResolvedValue({
      version: 3,
      data: sampleSettingsDoc,
    }),
    communityDiscordDMTest: vi.fn().mockResolvedValue({
      ok: true,
      dmSent: true,
      message: 'Test-DM versendet',
    }),
    communityDiscordReactTest: vi.fn().mockResolvedValue({
      ok: true,
      message: 'Test-Reaktionen gesetzt',
    }),
    communityVouchers: vi.fn().mockResolvedValue(sampleVouchers),
    createCommunityVoucher: vi.fn().mockImplementation(async (body: Record<string, unknown>) => ({
      ...sampleVouchers[0],
      ...body,
      id: 'v-new',
      claimedCount: 0,
      createdAt: NOW,
      updatedAt: NOW,
    })),
    updateCommunityVoucher: vi
      .fn()
      .mockImplementation(async (id: string, body: Record<string, unknown>) => ({
        ...sampleVouchers[0],
        ...body,
        id,
        updatedAt: NOW,
      })),
    deleteCommunityVoucher: vi.fn().mockResolvedValue(undefined),
    communityVoucherClaims: vi.fn().mockResolvedValue(sampleClaims),
    communityFaqs: vi.fn().mockResolvedValue(sampleFaqs),
    createCommunityFaq: vi.fn().mockImplementation(async (body: Record<string, unknown>) => ({
      ...sampleFaqs[0],
      ...body,
      id: 'f-new',
      hitCount: 0,
      createdAt: NOW,
      updatedAt: NOW,
    })),
    updateCommunityFaq: vi
      .fn()
      .mockImplementation(async (id: string, body: Record<string, unknown>) => ({
        ...sampleFaqs[0],
        ...body,
        id,
        updatedAt: NOW,
      })),
    deleteCommunityFaq: vi.fn().mockResolvedValue(undefined),
    communityActivity: vi.fn().mockResolvedValue(sampleActivity),
    discordBotStatus: vi.fn().mockResolvedValue({
      configured: true,
      interactionsConfigured: true,
      guildCount: 2,
      botUser: { id: 'b-1', username: 'zenitcast', globalName: 'ZenitCast Bot' },
    }),
    syncDiscordCommands: vi.fn().mockResolvedValue({
      ok: true,
      scope: 'global',
      commandCount: 9,
      syncedAt: NOW,
      message: '9 Befehle registriert',
    }),
    instagramStatus: vi.fn().mockResolvedValue({ configured: false, connected: false }),
    communityBackendStatus: vi.fn().mockResolvedValue({
      enabled: true,
      configured: false,
      hasApiKey: false,
      baseUrl: '',
      allowLocalVouchers: true,
      syncUtmCampaigns: true,
      syncIntervalMinutes: 15,
      allowPrivate: false,
      campaignsSynced: 0,
      utmCampaignsSynced: 0,
    }),
    saveCommunityBackendKey: vi.fn().mockResolvedValue({ ok: true, hasApiKey: true }),
    testCommunityBackend: vi.fn().mockResolvedValue({
      ok: true,
      campaignsFound: 2,
      latencyMs: 38,
      message: 'Verbindung erfolgreich',
    }),
    syncCommunityBackend: vi.fn().mockResolvedValue({
      ok: true,
      campaignsSynced: 2,
      utmCampaignsSynced: 2,
      syncedAt: NOW,
      message: '2 Kampagnen synchronisiert',
    }),
    ...overrides,
  };
}

async function settle(fixture: ComponentFixture<CommunityPage>) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

function findButton(el: HTMLElement, text: string): HTMLButtonElement {
  const btn = [...el.querySelectorAll('button')].find((b) => b.textContent?.trim().includes(text));
  if (!btn) {
    throw new Error(`Button not found: ${text}`);
  }
  return btn;
}

function clickTab(el: HTMLElement, label: string): void {
  const candidates = [...el.querySelectorAll('[role="tab"], z-tab, nav button, button')];
  const tab = candidates.find((c) => c.textContent?.trim().includes(label)) as
    HTMLElement | undefined;
  if (!tab) {
    throw new Error(`Tab not found: ${label}`);
  }
  tab.click();
}

function setField(
  el: HTMLElement,
  selector: string,
  value: string,
): HTMLInputElement | HTMLTextAreaElement {
  const input = el.querySelector(selector) as HTMLInputElement | HTMLTextAreaElement | null;
  if (!input) {
    throw new Error(`Field not found: ${selector}`);
  }
  input.value = value;
  input.dispatchEvent(new Event('input'));
  input.dispatchEvent(new Event('change'));
  return input;
}

function setSelect(el: HTMLElement, selector: string, value: string): HTMLSelectElement {
  const select = el.querySelector(selector) as HTMLSelectElement | null;
  if (!select) {
    throw new Error(`Select not found: ${selector}`);
  }
  select.value = value;
  select.dispatchEvent(new Event('change'));
  return select;
}

async function setup(
  options: {
    user?: User;
    apiOverrides?: Partial<ApiMock>;
    confirmResult?: boolean;
  } = {},
) {
  const api = createApiMock(options.apiOverrides);
  const dialog = { confirm: vi.fn(() => of(options.confirmResult ?? true)) };
  const toast = { success: vi.fn(), error: vi.fn(), info: vi.fn(), show: vi.fn() };
  const fake = fakeFetch({
    'GET /api/discord/bot/status': () => jsonResponse({ configured: true, connected: true }),
    'GET /api/meta/instagram/status': () => jsonResponse({ configured: false, connected: false }),
  });

  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      { provide: Api, useValue: api },
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZDialog, useValue: dialog },
      { provide: ZToast, useValue: toast },
    ],
  });
  TestBed.inject(Session).user.set(options.user ?? admin);

  const fixture = TestBed.createComponent(CommunityPage);
  await settle(fixture);
  return {
    fixture,
    el: fixture.nativeElement as HTMLElement,
    api,
    dialog,
    toast,
  };
}

describe('CommunityPage', () => {
  it('loads overview, settings, vouchers, FAQs, and activity initially and renders title + KPIs', async () => {
    const { el, api } = await setup();

    expect(api['communityOverview']).toHaveBeenCalledTimes(1);
    expect(api['communitySettings']).toHaveBeenCalledTimes(1);
    expect(api['communityVouchers']).toHaveBeenCalledTimes(1);
    expect(api['communityFaqs']).toHaveBeenCalledTimes(1);
    // Activity log is lazy-loaded only when switching to its tab.
    expect(api['communityActivity']).toHaveBeenCalledTimes(0);

    const text = el.textContent ?? '';
    expect(text).toContain('Community & Interaktion');

    // Verify all 5 tabs are present.
    expect(text).toContain('Übersicht & Einstellungen');
    expect(text).toContain('Kampagnen & Gutscheine');
    expect(text).toContain('Hilfe & FAQ');
    expect(text).toContain('Instagram & DM-Vorlagen');
    expect(text).toContain('Live-Aktivitätslog');

    // Verify KPI figures from sampleOverview are rendered.
    expect(text).toContain('22');
    expect(text).toContain('41');
    expect(text).toContain('92');

    // Support escalation inputs stay hidden when support module is disabled.
    expect(text).toContain('Support-Modul (optional)');
    expect(el.querySelector('#cm-sup-channel')).toBeNull();
  });

  it('saves community settings and triggers Discord test DM and test reactions', async () => {
    const { fixture, el, api, toast } = await setup();

    const footerInput = el.querySelector('#cm-dc-footer') as HTMLInputElement | null;
    if (footerInput) {
      footerInput.value = 'ZenitCast Community · Aktualisiert';
      footerInput.dispatchEvent(new Event('input'));
      await settle(fixture);
    }

    findButton(el, 'Einstellungen speichern').click();
    await settle(fixture);
    expect(api['saveCommunitySettings']).toHaveBeenCalledTimes(1);
    expect(toast.success).toHaveBeenCalled();

    setField(el, '#cm-diag-dm-user', '123456789012345678');
    setField(el, '#cm-diag-dm-msg', 'Hallo Test-DM!');
    await settle(fixture);

    findButton(el, 'Test-DM senden').click();
    await settle(fixture);
    expect(api['communityDiscordDMTest']).toHaveBeenCalledTimes(1);

    setField(el, '#cm-diag-react-ch', '123456789012345678');
    setField(el, '#cm-diag-react-msg', '987654321098765432');
    setField(el, '#cm-diag-react-emojis', '🔥, ✅');
    await settle(fixture);

    findButton(el, 'Test-Reaktionen testen').click();
    await settle(fixture);
    expect(api['communityDiscordReactTest']).toHaveBeenCalledTimes(1);
  });

  it('creates, edits, deletes a voucher and loads voucher claims', async () => {
    const { fixture, el, api, dialog } = await setup();

    clickTab(el, 'Kampagnen & Gutscheine');
    await settle(fixture);
    expect(el.textContent).toContain('Winter-Aktion 10 %');

    // Load claims for the existing voucher.
    findButton(el, 'Claims ansehen').click();
    await settle(fixture);
    expect(api['communityVoucherClaims']).toHaveBeenCalledWith('v-1', 100);
    expect(el.textContent).toContain('alex_z');

    // Open create form and create a new voucher.
    findButton(el, 'Neuer Gutschein').click();
    await settle(fixture);
    setField(el, '#cm-v-slug', 'fruehling-5');
    setField(el, '#cm-v-title', 'Frühlings-Deal');
    setField(el, '#cm-v-discount', '5 % Rabatt');
    setField(el, '#cm-v-shared-code', 'SPRING-TEST-5');
    await settle(fixture);

    findButton(el, 'Gutschein erstellen').click();
    await settle(fixture);
    expect(api['createCommunityVoucher']).toHaveBeenCalledTimes(1);

    // Edit existing voucher.
    const editBtn = el.querySelector(
      'button[aria-label="Gutschein bearbeiten: Winter-Aktion 10 %"]',
    ) as HTMLButtonElement | null;
    if (!editBtn) throw new Error('Edit button not found');
    editBtn.click();
    await settle(fixture);
    setField(el, '#cm-v-title', 'Winter-Aktion 12 %');
    await settle(fixture);
    findButton(el, 'Änderungen speichern').click();
    await settle(fixture);
    expect(api['updateCommunityVoucher']).toHaveBeenCalledTimes(1);

    // Delete voucher with confirmation.
    const deleteBtn = el.querySelector(
      'button[aria-label="Gutschein löschen: Winter-Aktion 10 %"]',
    ) as HTMLButtonElement | null;
    if (!deleteBtn) throw new Error('Delete button not found');
    deleteBtn.click();
    await settle(fixture);
    expect(dialog.confirm).toHaveBeenCalled();
    expect(api['deleteCommunityVoucher']).toHaveBeenCalledWith('v-1');
  });

  it('creates and deletes an FAQ entry', async () => {
    const { fixture, el, api, dialog } = await setup();

    clickTab(el, 'Hilfe & FAQ');
    await settle(fixture);
    expect(el.textContent).toContain('Wie schnell ist mein Gameserver online?');

    // Create FAQ.
    findButton(el, 'Neue FAQ').click();
    await settle(fixture);
    setField(el, '#cm-f-slug', 'backup-info');
    setField(el, '#cm-f-question', 'Gibt es automatische Backups?');
    setField(el, '#cm-f-answer', 'Ja, tägliche Backups sind inklusive.');
    await settle(fixture);

    findButton(el, 'FAQ erstellen').click();
    await settle(fixture);
    expect(api['createCommunityFaq']).toHaveBeenCalledTimes(1);

    // Delete FAQ with confirmation.
    const deleteBtn = el.querySelector(
      'button[aria-label="FAQ löschen: Wie schnell ist mein Gameserver online?"]',
    ) as HTMLButtonElement | null;
    if (!deleteBtn) throw new Error('FAQ delete button not found');
    deleteBtn.click();
    await settle(fixture);
    expect(dialog.confirm).toHaveBeenCalled();
    expect(api['deleteCommunityFaq']).toHaveBeenCalledWith('f-1');
  });

  it('filters the live activity log by calling communityActivity with filter params', async () => {
    const { fixture, el, api } = await setup();

    clickTab(el, 'Live-Aktivitätslog');
    await settle(fixture);
    expect(el.textContent).toContain('claim:winter-10');

    const initialCalls = api['communityActivity'].mock.calls.length;

    setSelect(el, '#cm-act-platform', 'discord');
    setSelect(el, '#cm-act-kind', 'voucher');
    await settle(fixture);

    expect(api['communityActivity'].mock.calls.length).toBeGreaterThan(initialCalls);
    const lastArgs = api['communityActivity'].mock.calls.at(-1)?.[0] as
      Record<string, unknown> | undefined;
    expect(lastArgs).toMatchObject({
      platform: 'discord',
      kind: 'voucher',
    });
  });

  it('shows an error message without crashing when API calls reject', async () => {
    const { el, toast } = await setup({
      apiOverrides: {
        communityOverview: vi.fn().mockRejectedValue(new Error('Community-API nicht erreichbar')),
        communitySettings: vi.fn().mockRejectedValue(new Error('Einstellungen fehlgeschlagen')),
        communityVouchers: vi.fn().mockRejectedValue(new Error('Gutscheine nicht ladbar')),
        communityFaqs: vi.fn().mockRejectedValue(new Error('FAQs nicht ladbar')),
        communityActivity: vi.fn().mockRejectedValue(new Error('Aktivitätslog nicht ladbar')),
      },
    });

    const text = el.textContent ?? '';
    const hasInlineError =
      el.querySelector('app-load-error, z-alert.z-alert--danger, [role="alert"]') !== null ||
      text.includes('nicht erreichbar') ||
      text.includes('nicht geladen') ||
      text.includes('Fehler');
    const toastedError = toast.error.mock.calls.length > 0;

    expect(hasInlineError || toastedError).toBe(true);
    expect(text).toContain('Community & Interaktion');
  });

  it('displays Discord bot status and syncs slash commands', async () => {
    const { fixture, el, api, toast } = await setup();

    expect(el.textContent).toContain('ZenitCast Bot');
    expect(el.textContent).toContain('Interactions aktiv');

    findButton(el, 'Slash-Commands synchronisieren').click();
    await settle(fixture);
    expect(api['syncDiscordCommands']).toHaveBeenCalledTimes(1);
    expect(toast.success).toHaveBeenCalled();
  });

  it('generates deduplicated unique_pool voucher codes and renders live DM preview', async () => {
    const { fixture, el } = await setup();

    clickTab(el, 'Kampagnen & Gutscheine');
    await settle(fixture);
    findButton(el, 'Neuer Gutschein').click();
    await settle(fixture);

    setSelect(el, '#cm-v-mode', 'unique_pool');
    await settle(fixture);
    setField(el, '#cm-v-gen-prefix', 'ZENIT');
    setField(el, '#cm-v-gen-count', '10');
    await settle(fixture);

    findButton(el, 'Codes generieren').click();
    await settle(fixture);

    const poolTextarea = el.querySelector('#cm-v-code-pool') as HTMLTextAreaElement;
    const lines = poolTextarea.value
      .split('\n')
      .map((l) => l.trim())
      .filter(Boolean);
    expect(lines).toHaveLength(10);
    expect(new Set(lines).size).toBe(10);
    expect(lines.every((l) => /^ZENIT-[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$/.test(l))).toBe(true);

    clickTab(el, 'Instagram & DM-Vorlagen');
    await settle(fixture);
    const preview = el.querySelector('[aria-label="DM-Vorschau"]') as HTMLElement;
    expect(preview.textContent).toContain('Alex');
    expect(preview.textContent).toContain('ZENIT-DEMO-2026');
    expect(preview.textContent).toContain('10 % Rabatt');
  });

  it('renders read-only backend mode when allowLocalVouchers is false and supports key save & sync', async () => {
    const readOnlyDoc = {
      ...sampleSettingsDoc,
      backend: {
        ...sampleSettingsDoc.backend,
        baseUrl: 'https://backend.zenit-hosting.de/api/zenitcast',
        allowLocalVouchers: false,
      },
    };
    const { fixture, el, api } = await setup({
      apiOverrides: {
        communitySettings: vi.fn().mockResolvedValue({ version: 4, data: readOnlyDoc }),
        communityBackendStatus: vi.fn().mockResolvedValue({
          enabled: true,
          configured: true,
          hasApiKey: false,
          baseUrl: 'https://backend.zenit-hosting.de/api/zenitcast',
          allowLocalVouchers: false,
          syncUtmCampaigns: true,
          syncIntervalMinutes: 15,
          allowPrivate: false,
          campaignsSynced: 2,
          utmCampaignsSynced: 2,
        }),
      },
    });

    expect(el.textContent).toContain('Zenit-Hosting Backend (Rabatte & Kampagnen)');
    setField(el, '#cm-be-key', 'zk-test-secret-key');
    await settle(fixture);
    findButton(el, 'API-Key speichern').click();
    await settle(fixture);
    expect(api['saveCommunityBackendKey']).toHaveBeenCalledWith('zk-test-secret-key');

    clickTab(el, 'Kampagnen & Gutscheine');
    await settle(fixture);

    expect(el.textContent).toContain('Schreibgeschützt — verwaltet vom Backend');
    expect(
      [...el.querySelectorAll('button')].some((b) => b.textContent?.includes('Neuer Gutschein')),
    ).toBe(false);
    expect(el.querySelector('button[aria-label^="Gutschein bearbeiten"]')).toBeNull();
    expect(el.querySelector('button[aria-label^="Gutschein löschen"]')).toBeNull();

    findButton(el, 'Jetzt synchronisieren').click();
    await settle(fixture);
    expect(api['syncCommunityBackend']).toHaveBeenCalledTimes(1);
  });
});
