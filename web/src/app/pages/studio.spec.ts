import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import {
  BrandStyleProfile,
  BrandStyleState,
  MediaConfigDoc,
  MediaSettingsResponse,
  SetupGuideResponse,
  User,
} from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { StudioPage } from './studio';

const NOW = '2026-12-18T12:00:00Z';

const admin: User = {
  id: 'u-admin',
  username: 'anna',
  displayName: 'Anna Admin',
  role: 'ADMIN',
  active: true,
  createdAt: NOW,
};

const editor: User = {
  id: 'u-editor',
  username: 'eva',
  displayName: 'Eva Editor',
  role: 'EDITOR',
  active: true,
  createdAt: NOW,
};

const reviewer: User = {
  id: 'u-reviewer',
  username: 'rita',
  displayName: 'Rita Reviewer',
  role: 'REVIEWER',
  active: true,
  createdAt: NOW,
};

const sampleGuide: SetupGuideResponse = {
  readinessPercent: 50,
  completedSteps: 2,
  totalSteps: 4,
  autonomousReady: false,
  steps: [
    {
      id: 'account',
      title: 'Instagram-Konto verbinden',
      status: 'ready',
      summary: 'Instagram Business-Konto @zenit.hosting ist verbunden.',
      route: '/accounts',
    },
    {
      id: 'style',
      title: 'Markenstil importieren',
      status: 'action_needed',
      summary: 'Importiere deinen visuellen Stil aus Instagram.',
      route: '/studio?tab=style',
      optimalDefault: '4:5 Feed-Format, ruhige Technik-Ästhetik',
    },
    {
      id: 'google',
      title: 'Google Flow verbinden',
      status: 'ready',
      summary: 'OAuth 2.0 ist aktiv.',
      route: '/media-ai',
    },
    {
      id: 'autonomous',
      title: 'S3 & Täglicher Autopilot',
      status: 'optional',
      summary: '60-Tage-Aufbewahrung und Review-Queue aktivieren.',
      route: '/studio?tab=settings',
      optimalDefault: '60 Tage, Review-Queue zuerst',
    },
  ],
  requirements: [
    {
      id: 'public-url',
      category: 'infrastructure',
      name: 'Öffentliche Basis-URL',
      required: true,
      configured: true,
      source: 'env',
      keyName: 'ZENITCAST_PUBLIC_URL',
      whereToGet: 'Domain deines Servers (HTTPS).',
      howBackendUsesIt: 'Basis für OAuth-Callbacks und sichere Links.',
      optimalDefault: 'https://cast.zenit.hosting',
    },
    {
      id: 'meta-oauth',
      category: 'instagram',
      name: 'Instagram / Meta OAuth',
      required: true,
      configured: false,
      source: 'oauth',
      keyName: 'META_APP_ID / META_APP_SECRET',
      whereToGet: 'Meta for Developers → App-Dashboard.',
      howBackendUsesIt: 'Verbindet Instagram Business zum Veröffentlichen und Stil-Import.',
      optimalDefault: 'Business-Konto mit Facebook-Seite verknüpft',
      callbackUrl: 'https://cast.zenit.hosting/api/accounts/oauth/meta/callback',
      scopes: ['instagram_basic', 'instagram_content_publish', 'pages_show_list'],
    },
    {
      id: 'google-oauth',
      category: 'google_flow',
      name: 'Google Flow OAuth 2.0',
      required: false,
      configured: true,
      source: 'vault',
      keyName: 'media.google.oauth.client',
      whereToGet: 'Google Cloud Console → OAuth-Client (Webanwendung).',
      howBackendUsesIt: 'Aktiviert Nano Banana (Bild) und Veo (Video) mit einem Konto.',
      callbackUrl: 'https://cast.zenit.hosting/api/media/google/oauth/callback',
      scopes: ['openid', 'email', 'https://www.googleapis.com/auth/cloud-platform'],
    },
    {
      id: 's3-bucket',
      category: 's3_storage',
      name: 'S3-Bucket (60 Tage)',
      required: false,
      configured: false,
      source: 'ui',
      keyName: 'storage.s3.bucket',
      whereToGet: 'AWS S3, Cloudflare R2 oder MinIO.',
      howBackendUsesIt: 'Speichert generierte Medien mit 60-Tage-Aufbewahrung.',
      optimalDefault: 'hybrid mit lokaler Spiegelung',
    },
  ],
};

const importedProfile: BrandStyleProfile = {
  sourceAccountId: 'acc-ig',
  sourcePlatform: 'meta',
  sourceHandle: '@zenit.hosting',
  sampleCount: 12,
  analyzedImages: 10,
  visualStyle: 'Dunkle, kontrastreiche Tech-Ästhetik mit klaren Akzenten.',
  colorPalette: ['#0E0E11', '#E11D48', '#3987E5'],
  lightingMood: 'Dunkel & kontrastreich',
  composition: 'Zentriert mit großzügigem Negativraum',
  preferredAspectRatio: '4:5',
  preferredMediaKind: 'video',
  tone: 'Direkte Du-Ansprache',
  writingStyle: 'Kompakt und praxisnah',
  emojiUsage: 'Sparsam',
  ctaStyle: 'Kurze Rückfrage am Ende',
  signatureHashtags: ['zenitcast', 'hosting'],
  doRules: ['Klare Headlines nutzen', 'Hohen Kontrast wahren'],
  dontRules: ['Keine überladenen Hintergründe'],
  topSamples: [
    {
      id: 's-1',
      mediaType: 'video',
      permalink: 'https://instagram.com/p/abc',
      captionPreview: 'Neues Release mit Veo-Video-Pipeline!',
      likes: 240,
      comments: 18,
      timestamp: NOW,
    },
  ],
  importedAt: NOW,
};

const sampleStyleState: BrandStyleState = {
  brandVisualStyle: 'Standard-Stil',
  accounts: [
    {
      id: 'acc-bsky',
      platform: 'bluesky',
      displayName: 'Zenit Bluesky',
      handle: '@zenit.bsky.social',
      status: 'connected',
      recommended: false,
    },
    {
      id: 'acc-ig',
      platform: 'meta',
      target: 'instagram',
      displayName: 'Zenit Instagram',
      handle: '@zenit.hosting',
      status: 'connected',
      recommended: true,
    },
  ],
};

const currentConfig: MediaConfigDoc = {
  providers: {
    gemini: {
      enabled: true,
      defaultImageModel: 'gemini-nano-banana-3',
      defaultVideoModel: 'veo-3.1-generate-preview',
    },
  },
  mcpServers: [],
  routing: {},
  defaults: {
    audioEnabledByDefault: false,
    autoMuxAudioWithVideo: false,
    maxImageMB: 16,
    maxVideoMB: 200,
    maxAudioMB: 32,
    maxAssetsPerDraft: 12,
    retentionDays: 60,
    brandVisualStyle: 'Alt',
  },
  storage: {
    backend: 'local',
    retentionDays: 60,
    s3: {
      endpoint: '',
      region: 'eu-central-1',
      bucket: '',
      prefix: 'zenitcast/media',
      pathStyle: true,
      allowPrivate: false,
      timeoutSeconds: 60,
      localMirror: true,
    },
  },
  autopilot: {
    enabled: false,
    dailyTime: '09:00',
    lookbackDays: 60,
    maxPostsPerDay: 1,
    preferredMediaKind: 'auto',
    useImportedStyle: true,
    includeAudio: false,
    autoApprove: false,
    autoSchedule: false,
  },
};

const optimalConfig: MediaConfigDoc = {
  ...currentConfig,
  defaults: {
    ...currentConfig.defaults,
    brandVisualStyle: 'Optimaler Markenstil',
    retentionDays: 60,
  },
  storage: {
    backend: 'hybrid',
    retentionDays: 60,
    s3: {
      endpoint: 'https://s3.eu-central-1.amazonaws.com',
      region: 'eu-central-1',
      bucket: 'zenitcast-optimal',
      prefix: 'zenitcast/media',
      pathStyle: true,
      allowPrivate: false,
      timeoutSeconds: 60,
      localMirror: true,
    },
  },
  autopilot: {
    enabled: true,
    dailyTime: '08:30',
    lookbackDays: 60,
    maxPostsPerDay: 1,
    preferredMediaKind: 'auto',
    useImportedStyle: true,
    includeAudio: false,
    autoApprove: false,
    autoSchedule: false,
  },
};

const sampleSettings: MediaSettingsResponse = {
  version: 3,
  config: currentConfig,
  optimalDefaults: optimalConfig,
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

function findButton(el: HTMLElement, text: string): HTMLButtonElement {
  const btn = [...el.querySelectorAll('button')].find(
    (b) => b.textContent?.trim() === text || b.getAttribute('aria-label') === text,
  );
  if (!btn) {
    throw new Error(`Button "${text}" not found`);
  }
  return btn;
}

function clickTab(el: HTMLElement, label: string): void {
  const tab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
    t.textContent?.trim().includes(label),
  ) as HTMLElement | undefined;
  if (!tab) {
    throw new Error(`Tab "${label}" not found`);
  }
  tab.click();
}

async function setup(
  opts: {
    user?: User;
    confirmResult?: boolean;
    guide?: SetupGuideResponse;
    styleState?: BrandStyleState;
    settings?: MediaSettingsResponse;
    routes?: Record<string, Responder>;
  } = {},
) {
  const fake = fakeFetch({
    'GET /api/media/setup-guide': () => jsonResponse(opts.guide ?? sampleGuide),
    'GET /api/media/style': () => jsonResponse(opts.styleState ?? sampleStyleState),
    'GET /api/media/style/presets': () => jsonResponse({ presets: [], configVersion: 1 }),
    'GET /api/media/settings': () => jsonResponse(opts.settings ?? sampleSettings),
    ...opts.routes,
  });
  const toast = { success: vi.fn(), error: vi.fn() };
  const confirm = vi.fn(() => of(opts.confirmResult ?? false));

  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
      { provide: ZDialog, useValue: { confirm } },
    ],
  });
  TestBed.inject(Session).user.set(opts.user ?? admin);

  const fixture = TestBed.createComponent(StudioPage);
  await settle(fixture);
  return {
    fixture,
    el: fixture.nativeElement as HTMLElement,
    requests: fake.requests,
    toast,
    confirm,
  };
}

describe('StudioPage', () => {
  let warnSpy: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
  });

  afterEach(() => {
    const ng0956 = (warnSpy.mock.calls as unknown[][]).filter((call) =>
      call.some((arg) => String(arg).includes('NG0956')),
    );
    warnSpy.mockRestore();
    expect(ng0956).toEqual([]);
  });

  it('renders overview checklist and readiness KPI strip', async () => {
    const { el } = await setup();
    const text = el.textContent ?? '';
    expect(text).toContain('Stil & Autonomie');
    expect(text).toContain('50 %');
    expect(text).toContain('2 / 4');
    expect(text).toContain('60 Tage');
    expect(text).toContain('Instagram-Konto verbinden');
    expect(text).toContain('Markenstil importieren');
    expect(text).toContain('4:5 Feed-Format, ruhige Technik-Ästhetik');
  });

  it('imports Instagram style preview, edits fields, and saves as ADMIN', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'POST /api/media/style/import': () => jsonResponse({ profile: importedProfile }),
        'PUT /api/media/style': (req) => {
          const body = JSON.parse(String(req.body)) as { profile: BrandStyleProfile };
          return jsonResponse({ profile: body.profile, configVersion: 4 });
        },
      },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    expect(el.textContent).toContain('Empfohlen');
    findButton(el, 'Stil aus Konto analysieren').click();
    await settle(fixture);

    const importReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/media/style/import',
    );
    expect(importReq).toBeTruthy();
    expect(JSON.parse(String(importReq?.body))).toEqual({
      accountId: 'acc-ig',
      limit: 12,
      useVision: false,
    });
    expect(el.textContent).toContain('Vorschau (noch nicht gespeichert)');
    expect(el.textContent).toContain('#E11D48');

    const visualInput = el.querySelector('#style-visual-style') as HTMLTextAreaElement;
    visualInput.value = 'Minimalistisch mit klarem Marken-Rot.';
    visualInput.dispatchEvent(new Event('input'));

    const colorInput = el.querySelector('#style-add-color') as HTMLInputElement;
    colorInput.value = '#12AB34';
    colorInput.dispatchEvent(new Event('input'));
    findButton(el, 'Farbe hinzufügen').click();
    await settle(fixture);

    findButton(el, 'Stil speichern & aktivieren').click();
    await settle(fixture);

    const saveReq = requests.find((r) => r.method === 'PUT' && r.url === '/api/media/style');
    expect(saveReq).toBeTruthy();
    const payload = JSON.parse(String(saveReq?.body)) as {
      profile: BrandStyleProfile;
      applyToDefaults: boolean;
      applyToAutopilot: boolean;
    };
    expect(payload.applyToDefaults).toBe(true);
    expect(payload.applyToAutopilot).toBe(true);
    expect(payload.profile.visualStyle).toBe('Minimalistisch mit klarem Marken-Rot.');
    expect(payload.profile.colorPalette).toContain('#12AB34');
    expect(toast.success).toHaveBeenCalled();
  });

  it('supports manual captions import fallback', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/media/style/import': () => jsonResponse({ profile: importedProfile }),
      },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    const textarea = el.querySelector('#style-manual-captions') as HTMLTextAreaElement;
    textarea.value = 'Erster Beispielpost #zenit\nZweiter Post mit Tipp!';
    textarea.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Captions analysieren').click();
    await settle(fixture);

    const importReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/media/style/import',
    );
    expect(JSON.parse(String(importReq?.body))).toEqual({
      manualCaptions: ['Erster Beispielpost #zenit', 'Zweiter Post mit Tipp!'],
    });
  });

  it('loads optimal defaults and saves settings with version check', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'PUT /api/media/settings': () => jsonResponse({ version: 4, config: optimalConfig }),
      },
    });

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);

    findButton(el, 'Optimal-Standard laden').click();
    await settle(fixture);

    expect((el.querySelector('#cfg-s3-bucket') as HTMLInputElement).value).toBe(
      'zenitcast-optimal',
    );
    expect((el.querySelector('#cfg-ap-time') as HTMLInputElement).value).toBe('08:30');

    findButton(el, 'Konfiguration speichern').click();
    await settle(fixture);

    const putReq = requests.find((r) => r.method === 'PUT' && r.url === '/api/media/settings');
    expect(putReq).toBeTruthy();
    const body = JSON.parse(String(putReq?.body)) as { version: number; config: MediaConfigDoc };
    expect(body.version).toBe(3);
    expect(body.config.storage?.backend).toBe('hybrid');
    expect(body.config.storage?.s3?.bucket).toBe('zenitcast-optimal');
    expect(toast.success).toHaveBeenCalled();
  });

  it('shows German 409 conflict toast and reloads settings', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'PUT /api/media/settings': () =>
          jsonResponse({ error: { code: 'version_conflict', message: 'stale' } }, 409),
      },
    });

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    const initialGets = requests.filter((r) => r.url === '/api/media/settings').length;

    findButton(el, 'Konfiguration speichern').click();
    await settle(fixture);

    expect(toast.error).toHaveBeenCalledWith(
      'Die Konfiguration wurde inzwischen von jemand anderem geändert. Die aktuellen Werte werden neu geladen.',
    );
    expect(
      requests.filter((r) => r.method === 'GET' && r.url === '/api/media/settings').length,
    ).toBeGreaterThan(initialGets);
  });

  it('requires ZDialog confirmation before switching autopilot to vollautonom', async () => {
    const { fixture, el, confirm } = await setup({ confirmResult: false });

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);

    const radios = [
      ...el.querySelectorAll('input[name="autopilot-safety-mode"]'),
    ] as HTMLInputElement[];
    const autoRadio = radios.find((r) => r.value === 'autonomous')!;
    autoRadio.click();
    autoRadio.dispatchEvent(new Event('change'));
    await settle(fixture);

    expect(confirm).toHaveBeenCalled();
    expect(autoRadio.checked).toBe(false);
  });

  it('renders grouped backend data requirements with callback URLs and scopes', async () => {
    const { fixture, el } = await setup();

    clickTab(el, 'Backend-Daten & Anleitung');
    await settle(fixture);

    const text = el.textContent ?? '';
    expect(text).toContain('Infrastruktur');
    expect(text).toContain('Instagram / Meta');
    expect(text).toContain('Google Flow');
    expect(text).toContain('S3-Speicher');
    expect(text).toContain('ZENITCAST_PUBLIC_URL');
    expect((el.querySelector('#req-scopes-meta-oauth') as HTMLInputElement).value).toContain(
      'instagram_content_publish',
    );
    expect((el.querySelector('#req-cb-meta-oauth') as HTMLInputElement).value).toBe(
      'https://cast.zenit.hosting/api/accounts/oauth/meta/callback',
    );
  });

  it('enforces read-only guards for EDITOR and REVIEWER', async () => {
    const ed = await setup({
      user: editor,
      styleState: { ...sampleStyleState, profile: importedProfile },
    });
    clickTab(ed.el, 'Stil-Import');
    await settle(ed.fixture);
    expect(ed.el.textContent).toContain('Vorschau-Modus (Redaktion)');
    expect(ed.el.textContent).not.toContain('Stil speichern & aktivieren');

    clickTab(ed.el, 'Optimal-Konfiguration');
    await settle(ed.fixture);
    const buttons = [...ed.el.querySelectorAll('button')].map((b) => b.textContent?.trim());
    expect(buttons).not.toContain('Konfiguration speichern');
    expect((ed.el.querySelector('#cfg-s3-bucket') as HTMLInputElement).readOnly).toBe(true);

    TestBed.resetTestingModule();
    const rev = await setup({ user: reviewer });
    clickTab(rev.el, 'Stil-Import');
    await settle(rev.fixture);
    expect(rev.el.textContent).toContain('Schreibgeschützte Ansicht');
    expect(findButton(rev.el, 'Stil aus Konto analysieren').disabled).toBe(true);
  });

  it('shows inline error for invalid hex color and clears it on input', async () => {
    const { fixture, el } = await setup({
      styleState: { ...sampleStyleState, profile: importedProfile },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    const colorInput = el.querySelector('#style-add-color') as HTMLInputElement;
    colorInput.value = 'not-a-color';
    colorInput.dispatchEvent(new Event('input'));
    findButton(el, 'Farbe hinzufügen').click();
    await settle(fixture);

    expect(el.textContent).toContain(
      'Bitte einen gültigen Hex-Farbcode im Format #RRGGBB eingeben.',
    );
    colorInput.value = '#112233';
    colorInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).not.toContain(
      'Bitte einen gültigen Hex-Farbcode im Format #RRGGBB eingeben.',
    );
  });

  it('shows inline style save error alert when PUT /api/media/style fails', async () => {
    const { fixture, el } = await setup({
      styleState: { ...sampleStyleState, profile: importedProfile },
      routes: {
        'PUT /api/media/style': () =>
          jsonResponse(
            { error: { code: 'internal', message: 'Stil konnte nicht gespeichert werden.' } },
            500,
          ),
      },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);
    findButton(el, 'Stil speichern & aktivieren').click();
    await settle(fixture);

    expect(el.textContent).toContain('Markenstil nicht gespeichert');
    expect(el.textContent).toContain('Stil konnte nicht gespeichert werden.');
  });

  it('tracks unsaved settings changes and displays inline conflict alert on 409', async () => {
    const { fixture, el } = await setup({
      routes: {
        'PUT /api/media/settings': () =>
          jsonResponse({ error: { code: 'version_conflict', message: 'stale' } }, 409),
      },
    });

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    expect(el.textContent).not.toContain('Ungespeicherte Änderungen');

    findButton(el, 'Optimal-Standard laden').click();
    await settle(fixture);
    expect(el.textContent).toContain('Ungespeicherte Änderungen');

    findButton(el, 'Konfiguration speichern').click();
    await settle(fixture);
    expect(el.textContent).toContain('Konfiguration nicht gespeichert');
    expect(el.textContent).toContain(
      'Die Konfiguration wurde inzwischen von jemand anderem geändert. Die aktuellen Werte werden neu geladen.',
    );
  });

  it('exposes descriptive aria-labels on repeated guide copy and overview step buttons', async () => {
    const { fixture, el } = await setup();
    expect(
      el.querySelector('button[aria-label="Instagram-Konto verbinden: Ansehen"]'),
    ).not.toBeNull();
    expect(
      el.querySelector('button[aria-label="Markenstil importieren: Einrichten"]'),
    ).not.toBeNull();

    clickTab(el, 'Backend-Daten & Anleitung');
    await settle(fixture);
    expect(
      el.querySelector('button[aria-label="Callback-URL für Instagram / Meta OAuth kopieren"]'),
    ).not.toBeNull();
    expect(
      el.querySelector('button[aria-label="Scopes kopieren für Instagram / Meta OAuth"]'),
    ).not.toBeNull();
  });

  it('filters backend guide requirements by query and status with live count and reset', async () => {
    const { fixture, el } = await setup();
    clickTab(el, 'Backend-Daten & Anleitung');
    await settle(fixture);

    const status = el.querySelector('p[role="status"][aria-live="polite"]');
    expect(status?.textContent?.trim()).toBe('4 Anforderungen');

    const select = el.querySelector('#guide-status') as HTMLSelectElement;
    select.value = 'missing';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(status?.textContent?.trim()).toBe('1 von 4 Anforderungen');
    expect(el.textContent).toContain('META_APP_ID');
    expect(el.textContent).not.toContain('ZENITCAST_PUBLIC_URL');

    const search = el.querySelector('#guide-search') as HTMLInputElement;
    search.value = 'nichtvorhanden';
    search.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('Keine Anforderung passt zum Filter');

    findButton(el, 'Filter zurücksetzen').click();
    await settle(fixture);
    expect(status?.textContent?.trim()).toBe('4 Anforderungen');
  });

  it('formats non-finite overview metrics safely and filters unsafe sample permalinks', async () => {
    const { fixture, el } = await setup({
      guide: {
        ...sampleGuide,
        readinessPercent: Number.NaN,
        completedSteps: Number.POSITIVE_INFINITY,
        totalSteps: 4,
      },
      styleState: {
        ...sampleStyleState,
        profile: {
          ...importedProfile,
          sampleCount: Number.NaN,
          topSamples: [
            {
              ...importedProfile.topSamples[0],
              id: 'bad-link',
              permalink: 'javascript:alert(1)',
              likes: Number.NaN,
              comments: 0,
            },
          ],
        },
      },
    });
    const text = el.textContent ?? '';
    expect(text).not.toContain('NaN');
    expect(text).not.toContain('Infinity');
    expect(text).not.toContain('∞');

    clickTab(el, 'Stil-Import');
    await settle(fixture);
    expect(el.querySelector('a[href^="javascript:"]')).toBeNull();
    expect(el.textContent).not.toContain('NaN');
  });

  it('shows load error alerts with retry across overview, style, and settings tabs', async () => {
    let guideCalls = 0;
    let styleCalls = 0;
    let settingsCalls = 0;
    const { fixture, el } = await setup({
      routes: {
        'GET /api/media/setup-guide': () => {
          guideCalls++;
          return guideCalls === 1
            ? jsonResponse({ error: { code: 'internal', message: 'Guide down.' } }, 500)
            : jsonResponse(sampleGuide);
        },
        'GET /api/media/style': () => {
          styleCalls++;
          return styleCalls === 1
            ? jsonResponse({ error: { code: 'internal', message: 'Style down.' } }, 500)
            : jsonResponse(sampleStyleState);
        },
        'GET /api/media/settings': () => {
          settingsCalls++;
          return settingsCalls === 1
            ? jsonResponse({ error: { code: 'internal', message: 'Settings down.' } }, 500)
            : jsonResponse(sampleSettings);
        },
      },
    });
    expect(el.textContent).toContain('Guide down.');
    (el.querySelector('app-load-error button') as HTMLButtonElement).click();
    await settle(fixture);
    expect(guideCalls).toBe(2);
    expect(el.textContent).toContain('Instagram-Konto verbinden');

    clickTab(el, 'Stil-Import');
    await settle(fixture);
    expect(el.textContent).toContain('Style down.');
    (el.querySelector('app-load-error button') as HTMLButtonElement).click();
    await settle(fixture);
    expect(styleCalls).toBe(2);

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    expect(el.textContent).toContain('Settings down.');
    (el.querySelector('app-load-error button') as HTMLButtonElement).click();
    await settle(fixture);
    expect(settingsCalls).toBe(2);
    expect(el.textContent).toContain('S3 Object Storage');
  });

  it('marks cleared number input dirty and rejects saving with a validation error', async () => {
    const { fixture, el, requests } = await setup();
    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    const input = el.querySelector('#cfg-storage-retention') as HTMLInputElement;
    input.value = '';
    input.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('Ungespeicherte Änderungen');
    const saveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Konfiguration speichern'),
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(el.textContent).toContain(
      'Aufbewahrungsdauer (Tage) muss eine ganze Zahl zwischen 1 und 3650 sein.',
    );
    expect(requests.some((r) => r.method === 'PUT' && r.url.includes('/settings'))).toBe(false);
  });

  it('validates HH:MM format in autopilot daily time before saving', async () => {
    const { fixture, el, requests } = await setup();
    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    const timeInput = el.querySelector('#cfg-ap-time') as HTMLInputElement;
    timeInput.value = '25:99';
    timeInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    const saveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Konfiguration speichern'),
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(el.textContent).toContain('HH:MM');
    expect(requests.some((r) => r.method === 'PUT' && r.url.includes('/settings'))).toBe(false);
  });

  it('rejects fractional integer settings inputs and sets step=1', async () => {
    const { fixture, el, requests } = await setup();
    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    const input = el.querySelector('#cfg-storage-retention') as HTMLInputElement;
    expect(input.getAttribute('step')).toBe('1');
    input.value = '30.5';
    input.dispatchEvent(new Event('input'));
    await settle(fixture);
    const saveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Konfiguration speichern'),
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(el.textContent).toContain(
      'Aufbewahrungsdauer (Tage) muss eine ganze Zahl zwischen 1 und 3650 sein.',
    );
    expect(requests.some((r) => r.method === 'PUT' && r.url.includes('/settings'))).toBe(false);
  });

  it('restores review radio checked state when canceling autonomous confirmation', async () => {
    const { fixture, el } = await setup({ confirmResult: false });
    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    const reviewRadio = el.querySelector('input[type="radio"][value="review"]') as HTMLInputElement;
    const autoRadio = el.querySelector(
      'input[type="radio"][value="autonomous"]',
    ) as HTMLInputElement;
    expect(reviewRadio.checked).toBe(true);
    autoRadio.checked = true;
    reviewRadio.checked = false;
    autoRadio.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(autoRadio.checked).toBe(false);
    expect(reviewRadio.checked).toBe(true);
  });

  it('cross-guards saveSettings and toggleMediaProvider and updates cached version', async () => {
    let finishToggle: (r: Response) => void = () => undefined;
    const { fixture, el, requests } = await setup({
      routes: {
        'PUT /api/config/media': () => new Promise<Response>((r) => (finishToggle = r)),
      },
    });
    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);
    const toggle = el.querySelector('z-toggle input[role="switch"]') as HTMLInputElement;
    const saveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Konfiguration speichern'),
    )!;
    toggle.click();
    await vi.waitFor(() =>
      expect(requests.some((r) => r.method === 'PUT' && r.url === '/api/config/media')).toBe(true),
    );
    fixture.detectChanges();
    expect(saveBtn.disabled).toBe(true);

    finishToggle(
      jsonResponse({
        key: 'media',
        version: 2,
        data: sampleSettings.config,
        updatedBy: 'admin',
        updatedAt: '2026-12-07T10:00:00Z',
      }),
    );
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(saveBtn.disabled).toBe(false);
    });
    expect(
      requests.filter((r) => r.method === 'GET' && r.url === '/api/media/settings').length,
    ).toBeGreaterThanOrEqual(2);
  });

  it('shows Vision-KI status badge and forwards useVision toggle on account import', async () => {
    const visionProfile: BrandStyleProfile = {
      ...importedProfile,
      visionAnalyzedImages: 8,
      visionProvider: 'gemini',
      imageCount: 6,
      videoCount: 4,
      carouselCount: 2,
    };
    const { fixture, el, requests } = await setup({
      styleState: {
        ...sampleStyleState,
        visionReady: true,
        visionProvider: 'gemini',
      },
      routes: {
        'POST /api/media/style/import': () => jsonResponse({ profile: visionProfile }),
      },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    expect(el.textContent).toContain('Vision-KI bereit (Gemini)');
    const visionToggle = el.querySelector(
      'z-toggle input[aria-labelledby="style-use-vision-label"]',
    ) as HTMLInputElement;
    expect(visionToggle).not.toBeNull();
    expect(visionToggle.disabled).toBe(false);
    expect(visionToggle.checked).toBe(true);

    findButton(el, 'Stil aus Konto analysieren').click();
    await settle(fixture);

    let importReqs = requests.filter(
      (r) => r.method === 'POST' && r.url === '/api/media/style/import',
    );
    expect(JSON.parse(String(importReqs[0]?.body))).toEqual({
      accountId: 'acc-ig',
      limit: 12,
      useVision: true,
    });

    visionToggle.click();
    await settle(fixture);
    expect(visionToggle.checked).toBe(false);

    findButton(el, 'Stil aus Konto analysieren').click();
    await settle(fixture);

    importReqs = requests.filter((r) => r.method === 'POST' && r.url === '/api/media/style/import');
    expect(JSON.parse(String(importReqs[1]?.body))).toEqual({
      accountId: 'acc-ig',
      limit: 12,
      useVision: false,
    });
  });

  it('shows pixel-only badge and disables useVision toggle when vision is not ready', async () => {
    const { fixture, el } = await setup();

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    expect(el.textContent).toContain('Nur Pixel-Analyse (Vision-KI optional)');
    const visionToggle = el.querySelector(
      'z-toggle input[aria-labelledby="style-use-vision-label"]',
    ) as HTMLInputElement;
    expect(visionToggle).not.toBeNull();
    expect(visionToggle.disabled).toBe(true);
  });

  it('renders media mix, color role swatches, design fields, prompt guides, and saves edits', async () => {
    const richProfile: BrandStyleProfile = {
      ...importedProfile,
      imageCount: 6,
      videoCount: 4,
      carouselCount: 2,
      visionAnalyzedImages: 8,
      visionProvider: 'gemini',
      layoutPattern: 'Zentriertes Produktmotiv',
      graphicStyle: 'Flache Vektor-Akzente',
      typographyStyle: 'Geometrische Sans-Serif',
      textOverlayStyle: 'Kurze Headline oben links',
      backgroundStyle: 'Dunkler Verlauf',
      videoStyle: 'Schnelle Schnitte mit Text-Hook',
      visualElements: ['Logo-Badge', 'Akzent-Linie'],
      colorRoles: {
        background: '#0E0E11',
        surface: '#1A1A22',
        accent: '#E11D48',
        text: '#F5F5F7',
      },
      imagePromptGuide: 'Klare Tech-Ästhetik auf dunklem Hintergrund',
      videoPromptGuide: 'Dynamische Kamerafahrt im 9:16-Format',
    };

    const { fixture, el, requests } = await setup({
      styleState: {
        ...sampleStyleState,
        profile: richProfile,
      },
      routes: {
        'PUT /api/media/style': (req) => {
          const body = JSON.parse(String(req.body)) as { profile: BrandStyleProfile };
          return jsonResponse({ profile: body.profile, configVersion: 5 });
        },
      },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    const text = el.textContent ?? '';
    expect(text).toContain('6 Bilder');
    expect(text).toContain('4 Videos');
    expect(text).toContain('2 Karussells');
    expect(text).toContain('Vision-KI: 8 Bilder (Gemini)');
    expect(text).toContain('Hintergrund');
    expect(text).toContain('#0E0E11');
    expect(text).toContain('Akzent');
    expect(text).toContain('#E11D48');

    const layoutInput = el.querySelector('#style-layout-pattern') as HTMLInputElement;
    layoutInput.value = 'Asymmetrisches Split-Layout';
    layoutInput.dispatchEvent(new Event('input'));

    const graphicInput = el.querySelector('#style-graphic-style') as HTMLInputElement;
    graphicInput.value = 'Editorial Minimalismus';
    graphicInput.dispatchEvent(new Event('input'));

    const typoInput = el.querySelector('#style-typography-style') as HTMLInputElement;
    typoInput.value = 'Groteske Display-Schrift';
    typoInput.dispatchEvent(new Event('input'));

    const elementsInput = el.querySelector('#style-visual-elements') as HTMLInputElement;
    elementsInput.value = 'Logo-Badge, Gitternetz, Rahmen';
    elementsInput.dispatchEvent(new Event('input'));

    const imageGuide = el.querySelector('#style-image-prompt-guide') as HTMLTextAreaElement;
    imageGuide.value = 'Neuer Nano-Banana-Leitfaden';
    imageGuide.dispatchEvent(new Event('input'));

    const videoGuide = el.querySelector('#style-video-prompt-guide') as HTMLTextAreaElement;
    videoGuide.value = 'Neuer Veo-3.1-Leitfaden';
    videoGuide.dispatchEvent(new Event('input'));

    const accentInput = el.querySelector('#style-color-role-accent') as HTMLInputElement;
    accentInput.value = '#3987e5';
    accentInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Stil speichern & aktivieren').click();
    await settle(fixture);

    const saveReq = requests.find((r) => r.method === 'PUT' && r.url === '/api/media/style');
    expect(saveReq).toBeTruthy();
    const payload = JSON.parse(String(saveReq?.body)) as { profile: BrandStyleProfile };
    expect(payload.profile.layoutPattern).toBe('Asymmetrisches Split-Layout');
    expect(payload.profile.graphicStyle).toBe('Editorial Minimalismus');
    expect(payload.profile.typographyStyle).toBe('Groteske Display-Schrift');
    expect(payload.profile.visualElements).toEqual(['Logo-Badge', 'Gitternetz', 'Rahmen']);
    expect(payload.profile.imagePromptGuide).toBe('Neuer Nano-Banana-Leitfaden');
    expect(payload.profile.videoPromptGuide).toBe('Neuer Veo-3.1-Leitfaden');
    expect(payload.profile.colorRoles?.accent).toBe('#3987E5');
  });

  it('validates invalid color role hex input and blocks save until fixed', async () => {
    const { fixture, el, requests } = await setup({
      styleState: {
        ...sampleStyleState,
        profile: importedProfile,
      },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    const bgInput = el.querySelector('#style-color-role-background') as HTMLInputElement;
    bgInput.value = 'invalid';
    bgInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect(el.textContent).toContain('Bitte #RRGGBB eingeben oder leer lassen.');

    findButton(el, 'Stil speichern & aktivieren').click();
    await settle(fixture);

    expect(requests.some((r) => r.method === 'PUT' && r.url === '/api/media/style')).toBe(false);
    expect(el.textContent).toContain(
      'Bitte alle Farbrollen als gültigen Hex-Code (#RRGGBB) angeben oder leer lassen.',
    );

    bgInput.value = '';
    bgInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).not.toContain('Bitte #RRGGBB eingeben oder leer lassen.');
  });

  it('shows Reel, aspect ratio, and slide count badges in top samples table', async () => {
    const { fixture, el } = await setup({
      styleState: {
        ...sampleStyleState,
        profile: {
          ...importedProfile,
          topSamples: [
            {
              id: 's-reel',
              mediaType: 'video',
              isReel: true,
              aspectRatio: '9:16',
              captionPreview: 'Reel mit starkem Hook',
              likes: 420,
              comments: 30,
              timestamp: NOW,
            },
            {
              id: 's-carousel',
              mediaType: 'carousel',
              aspectRatio: '4:5',
              slideCount: 5,
              captionPreview: 'Karussell-Guide',
              likes: 180,
              comments: 12,
              timestamp: NOW,
            },
          ],
        },
      },
    });

    clickTab(el, 'Stil-Import');
    await settle(fixture);

    const tableText = el.querySelector('table[zTable]')?.textContent ?? '';
    expect(tableText).toContain('Reel');
    expect(tableText).toContain('9:16');
    expect(tableText).toContain('4:5');
    expect(tableText).toContain('5 Slides');
  });

  it('renders Antigravity provider label in order and CLI source badge in setup guide', async () => {
    const customSettings: MediaSettingsResponse = {
      ...sampleSettings,
      config: {
        ...currentConfig,
        providers: {
          openai: { enabled: true },
          openart: { enabled: false },
          antigravity: { enabled: true },
          gemini: { enabled: true },
        },
      },
    };
    const customGuide: SetupGuideResponse = {
      ...sampleGuide,
      requirements: [
        ...sampleGuide.requirements,
        {
          id: 'agy-cli',
          category: 'providers_mcp',
          name: 'Antigravity CLI',
          required: false,
          configured: true,
          source: 'cli',
          keyName: 'agy',
          whereToGet: 'Lokale Antigravity-CLI-Installation.',
          howBackendUsesIt: 'Erzeugt Medien lokal über die agy CLI.',
        },
      ],
    };

    const { fixture, el } = await setup({
      settings: customSettings,
      guide: customGuide,
    });

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);

    const providerNames = [...el.querySelectorAll('.studio-provider-name')].map((n) =>
      n.textContent?.trim(),
    );
    expect(providerNames).toEqual([
      'Google Flow (Nano Banana & Veo)',
      'Antigravity (agy CLI)',
      'OpenArt',
      'OpenAI & Compatible',
    ]);
    expect(el.querySelector('#studio-prov-antigravity')?.textContent?.trim()).toBe(
      'Antigravity (agy CLI)',
    );

    clickTab(el, 'Backend-Daten & Anleitung');
    await settle(fixture);

    const badges = [...el.querySelectorAll('z-badge')].map((b) => b.textContent?.trim());
    expect(el.textContent).toContain('Antigravity CLI');
    expect(badges).toContain('CLI');
  });

  it('imports website design tokens and surfaces warnings and visionError', async () => {
    const importedWebsite: BrandStyleProfile = {
      ...importedProfile,
      sourcePlatform: 'website',
      sourceHandle: 'zenit-hosting.de',
      colorRoles: { background: '#060608', surface: '#0E0E11', accent: '#E11D48', text: '#F2F2F3' },
    };
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/media/style/import-url': () =>
          jsonResponse({
            profile: importedWebsite,
            warnings: ['og:image konnte nicht geladen werden.'],
            visionError: 'Vision timeout',
          }),
      },
    });

    clickTab(el, 'Stil-Import (Instagram & Konten)');
    await settle(fixture);

    const urlInput = el.querySelector<HTMLInputElement>('#style-import-url')!;
    urlInput.value = 'https://zenit-hosting.de';
    urlInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    const btn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Design-Tokens importieren'),
    )!;
    btn.click();
    await settle(fixture);

    const req = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/media/style/import-url',
    );
    expect(req).toBeTruthy();
    expect(el.textContent).toContain('og:image konnte nicht geladen werden.');
    expect(el.textContent).toContain('Vision timeout');
    expect(el.textContent).toContain('zenit-hosting.de');
  });

  it('validates hashtags against schema regex and resets colorRoleErrors on manual import', async () => {
    const { fixture, el } = await setup({
      styleState: { ...sampleStyleState, profile: importedProfile },
      routes: {
        'POST /api/media/style/import': () => jsonResponse({ profile: importedProfile }),
      },
    });

    clickTab(el, 'Stil-Import (Instagram & Konten)');
    await settle(fixture);

    const accentInput = el.querySelector<HTMLInputElement>('#style-color-role-accent')!;
    accentInput.value = 'invalid-hex';
    accentInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('Bitte #RRGGBB eingeben oder leer lassen.');

    const captionInput = el.querySelector<HTMLTextAreaElement>('#style-manual-captions')!;
    captionInput.value = 'Testcaption #zenit';
    captionInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    const btn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Captions analysieren'),
    )!;
    btn.click();
    await settle(fixture);

    expect(el.textContent).not.toContain('Bitte #RRGGBB eingeben oder leer lassen.');

    const tagInput = el.querySelector<HTMLInputElement>('#style-hashtags')!;
    tagInput.value = 'good_tag, bad-tag!';
    tagInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('Ungültiger Hashtag');
  });

  it('uses updated schema min/max bounds for lookbackDays, maxImageMB, and maxAssetsPerDraft', async () => {
    const { fixture, el } = await setup();

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);

    expect(el.querySelector<HTMLInputElement>('#cfg-ap-lookback')?.min).toBe('7');
    expect(el.querySelector<HTMLInputElement>('#cfg-max-image')?.max).toBe('256');
    expect(el.querySelector<HTMLInputElement>('#cfg-max-assets')?.max).toBe('100');
  });

  it('saves, loads, and deletes style presets', async () => {
    const preset = {
      id: 'zenit-dark',
      name: 'Zenit Dark',
      description: 'Dark-Tech',
      profile: importedProfile,
      createdAt: NOW,
      updatedAt: NOW,
    };
    const { fixture, el, requests } = await setup({
      styleState: { ...sampleStyleState, profile: importedProfile },
      routes: {
        'POST /api/media/style/presets': () =>
          jsonResponse({ preset, presets: [preset], configVersion: 2 }),
        'DELETE /api/media/style/presets/zenit-dark': () =>
          jsonResponse({ presets: [], configVersion: 3 }),
      },
    });

    clickTab(el, 'Stil-Import (Instagram & Konten)');
    await settle(fixture);

    const nameInput = el.querySelector<HTMLInputElement>('#style-preset-name')!;
    nameInput.value = 'Zenit Dark';
    nameInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    const saveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Als Preset speichern'),
    )!;
    saveBtn.click();
    await settle(fixture);

    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/media/style/presets'),
    ).toBe(true);
    expect(el.textContent).toContain('Zenit Dark');

    const delBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Löschen',
    )!;
    delBtn.click();
    await settle(fixture);

    expect(
      requests.some((r) => r.method === 'DELETE' && r.url === '/api/media/style/presets/zenit-dark'),
    ).toBe(true);
  });

  it('renders Piper provider label and saves reelAudioMode setting in Google Flow & Medien-Standards', async () => {
    const settingsWithPiper: MediaSettingsResponse = {
      ...sampleSettings,
      config: {
        ...currentConfig,
        providers: {
          gemini: { enabled: true },
          elevenlabs: { enabled: false },
          piper: { enabled: true },
          custom: { enabled: false },
        },
        defaults: {
          ...currentConfig.defaults,
          reelAudioMode: 'ambient',
        },
      },
    };

    const { fixture, el, requests, toast } = await setup({
      settings: settingsWithPiper,
      routes: {
        'PUT /api/media/settings': (req) => {
          const body = JSON.parse(String(req.body)) as { config: MediaConfigDoc };
          return jsonResponse({ version: 4, config: body.config });
        },
      },
    });

    clickTab(el, 'Optimal-Konfiguration');
    await settle(fixture);

    const providerNames = [...el.querySelectorAll('.studio-provider-name')].map((n) =>
      n.textContent?.trim(),
    );
    expect(providerNames).toEqual([
      'Google Flow (Nano Banana & Veo)',
      'ElevenLabs',
      'Piper (Lokale KI-Stimme)',
      'Custom / ComfyUI / Webhook',
    ]);
    expect(el.querySelector('#studio-prov-piper')?.textContent?.trim()).toBe(
      'Piper (Lokale KI-Stimme)',
    );

    const select = el.querySelector('#cfg-reel-audio-mode') as HTMLSelectElement;
    expect(select).not.toBeNull();
    expect(select.value).toBe('ambient');
    expect([...select.options].map((o) => [o.value, o.textContent?.trim()])).toEqual([
      ['voiceover', 'Mit deutscher Stimme (Voiceover)'],
      ['voiceover_bed', 'Voiceover + sanftes Musikbett (Sidechain-Ducking)'],
      ['silence', 'Stumm (ohne Störton)'],
      ['ambient', 'Dezenter Hintergrundton'],
    ]);

    select.value = 'silence';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(el.textContent).toContain('Ungespeicherte Änderungen');

    findButton(el, 'Konfiguration speichern').click();
    await settle(fixture);

    const putReq = requests.find((r) => r.method === 'PUT' && r.url === '/api/media/settings');
    expect(putReq).toBeTruthy();
    const payload = JSON.parse(String(putReq?.body)) as { config: MediaConfigDoc };
    expect(payload.config.defaults.reelAudioMode).toBe('silence');
    expect(toast.success).toHaveBeenCalled();

    TestBed.resetTestingModule();
    const ed = await setup({ user: editor, settings: settingsWithPiper });
    clickTab(ed.el, 'Optimal-Konfiguration');
    await settle(ed.fixture);
    expect((ed.el.querySelector('#cfg-reel-audio-mode') as HTMLSelectElement).disabled).toBe(true);
  });
});
