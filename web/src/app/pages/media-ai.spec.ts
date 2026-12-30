import { EnvironmentProviders, Provider } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ActivatedRoute, Router, convertToParamMap, provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { Api } from '../core/api';
import { ApiClient, FETCH } from '../core/api-client';
import {
  GoogleOAuthStatus,
  MCPServerStatus,
  MediaActivityEntry,
  MediaCapabilities,
  MediaSettingsResponse,
  PiperStatus,
  StorageStatus,
  User,
} from '../core/models';
import { Session } from '../core/session';
import { Responder, emptyResponse, fakeFetch, jsonResponse } from '../core/testing';
import { MediaAiPage } from './media-ai';

const NOW = '2026-12-18T12:00:00Z';

const admin: User = {
  id: 'u-admin',
  username: 'admin',
  displayName: 'Ada Admin',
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

const samplePiperStatus: PiperStatus = {
  installed: true,
  binaryPath: '/data/piper/piper',
  arch: 'linux/amd64',
  defaultVoiceId: 'de_DE-thorsten-high',
  installing: false,
  voices: [
    {
      id: 'de_DE-thorsten-high',
      name: 'Thorsten (Hoch)',
      language: 'de_DE',
      gender: 'männlich',
      quality: 'high',
      description: 'Klare männliche Studio-Stimme für deutschsprachige Reels.',
      installed: true,
      sizeBytes: 66_000_000,
    },
    {
      id: 'de_DE-eva_k-x_low',
      name: 'Eva K.',
      language: 'de_DE',
      gender: 'weiblich',
      quality: 'medium',
      description: 'Natürliche weibliche Stimme.',
      installed: false,
      sizeBytes: 42_500_000,
    },
  ],
};

const sampleCaps: MediaCapabilities = {
  ffmpegAvailable: true,
  providers: [
    {
      id: 'openai',
      displayName: 'OpenAI Media',
      enabled: true,
      configured: true,
      kinds: ['image', 'audio'],
      models: ['gpt-image-2.6-sunburst'],
      aspectRatios: ['1:1', '16:9'],
      maxDurationSeconds: 0,
      supportsImageToVideo: false,
      supportsVoices: true,
      allowPrivate: false,
    },
    {
      id: 'custom',
      displayName: 'Local ComfyUI',
      enabled: true,
      configured: false,
      kinds: ['image', 'video'],
      models: ['flux-dev'],
      aspectRatios: ['1:1'],
      maxDurationSeconds: 10,
      supportsImageToVideo: true,
      supportsVoices: false,
      allowPrivate: true,
    },
  ],
  mcpServers: [],
};

const sampleServers: MCPServerStatus[] = [
  {
    id: 'mcp-media',
    name: 'Studio MCP',
    enabled: true,
    transport: 'http',
    configured: true,
    healthy: true,
    message: 'Verbunden',
    probedAt: NOW,
    tools: [
      {
        name: 'gen_img',
        description: 'Bild erstellen',
        kind: 'image',
        allowed: true,
        inputSchema: {
          type: 'object',
          properties: {
            prompt: { type: 'string' },
            width: { type: 'number' },
          },
          required: ['prompt'],
        },
      },
      { name: 'gen_vid', description: 'Video erstellen', kind: 'video', allowed: false },
    ],
    allowedTools: ['gen_img'],
    allowPrivate: true,
  },
];

const sampleStorage: StorageStatus = {
  backend: 'hybrid',
  configured: true,
  bucket: 'zenitcast-media',
  endpoint: 'https://fsn1.your-objectstorage.com',
  region: 'fsn1',
  prefix: 'media/',
  retentionDays: 60,
  localMirror: true,
  healthy: true,
  message: 'S3 bereit',
};

const sampleGoogleStatus: GoogleOAuthStatus = {
  connected: true,
  email: 'flow@example.org',
  displayName: 'Zenit Flow',
  authMode: 'oauth',
  clientConfigured: true,
  redirectUri: 'https://cast.example.org/api/media/google/oauth/callback',
  gcpProjectId: 'zenit-gcp-prod',
  gcpLocation: 'us-central1',
  expiresAt: NOW,
  models: {
    image: ['gemini-nano-banana-3', 'gemini-3-pro-image'],
    video: ['veo-3.1-generate-preview', 'veo-3.1-fast-generate-preview'],
  },
};

const sampleLogs: MediaActivityEntry[] = [
  {
    assetId: 'log-1',
    draftId: 'd1',
    kind: 'image',
    status: 'ready',
    source: 'ai',
    stage: 'ready',
    progressPct: 100,
    provider: 'openai',
    model: 'gpt-image-2.6-sunburst',
    durationMs: 4200,
    createdAt: NOW,
    updatedAt: NOW,
    events: [
      {
        timestamp: NOW,
        stage: 'ready',
        level: 'info',
        progressPct: 100,
        message: 'Fertiggestellt in 4.2 s',
        durationMs: 4200,
      },
    ],
  },
  {
    assetId: 'log-2',
    draftId: 'd1',
    kind: 'video',
    status: 'failed',
    source: 'ai',
    stage: 'failed',
    progressPct: 0,
    provider: 'gemini',
    model: 'veo-3',
    error: 'Provider-Timeout',
    createdAt: NOW,
    updatedAt: NOW,
    events: [
      {
        timestamp: NOW,
        stage: 'failed',
        level: 'error',
        progressPct: 0,
        message: 'Fehlgeschlagen: Provider-Timeout',
      },
    ],
  },
];

const sampleMediaSettings: MediaSettingsResponse = {
  version: 3,
  config: {
    providers: {},
    mcpServers: [],
    routing: {},
    defaults: {
      audioEnabledByDefault: true,
      autoMuxAudioWithVideo: true,
      reelAudioMode: 'voiceover',
    },
  },
  optimalDefaults: {
    providers: {},
    mcpServers: [],
    routing: {},
    defaults: {
      audioEnabledByDefault: true,
      autoMuxAudioWithVideo: true,
      reelAudioMode: 'voiceover',
    },
  },
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function setup(
  options: {
    user?: User;
    caps?: MediaCapabilities;
    storage?: StorageStatus;
    google?: GoogleOAuthStatus;
    piper?: PiperStatus;
    mediaSettings?: MediaSettingsResponse;
    servers?: MCPServerStatus[];
    logs?: MediaActivityEntry[];
    routes?: Record<string, Responder>;
    confirm?: boolean;
    queryParams?: Record<string, string>;
  } = {},
) {
  const fake = fakeFetch({
    'GET /api/media/google/oauth/status': () => jsonResponse(options.google ?? sampleGoogleStatus),
    'GET /api/media/capabilities': () => jsonResponse(options.caps ?? sampleCaps),
    'GET /api/media/storage/status': () => jsonResponse(options.storage ?? sampleStorage),
    'GET /api/media/browser/status': () =>
      jsonResponse({
        enabled: false,
        cdpConfigured: false,
        authMode: 'synthetic_session',
        siteBaseUrl: 'https://zenit-hosting.de',
        apiBaseUrl: 'https://api.zenit-hosting.de/api/v1',
        allowPrivate: false,
        allowedHosts: [],
        maskPii: true,
        hasSyntheticToken: false,
        hasLoginPassword: false,
        hasCookieHeader: false,
      }),
    'GET /api/media/tts/piper/status': () => jsonResponse(options.piper ?? samplePiperStatus),
    'GET /api/media/settings': () => jsonResponse(options.mediaSettings ?? sampleMediaSettings),
    'GET /api/mcp/servers': () => jsonResponse({ servers: options.servers ?? sampleServers }),
    'GET /api/media/logs': () => jsonResponse({ items: options.logs ?? sampleLogs }),
    ...options.routes,
  });
  const dialog = { confirm: vi.fn(() => of(options.confirm ?? true)) };
  const toast = { success: vi.fn(), error: vi.fn(), info: vi.fn(), show: vi.fn() };
  const providers: (Provider | EnvironmentProviders)[] = [
    provideRouter([]),
    { provide: FETCH, useValue: fake.fetch },
    { provide: ZDialog, useValue: dialog },
    { provide: ZToast, useValue: toast },
  ];
  if (options.queryParams) {
    providers.push({
      provide: ActivatedRoute,
      useValue: {
        snapshot: {
          queryParamMap: convertToParamMap(options.queryParams),
        },
      },
    });
  }

  TestBed.configureTestingModule({ providers });
  const router = TestBed.inject(Router);
  vi.spyOn(router, 'navigate').mockResolvedValue(true);
  TestBed.inject(Session).user.set(options.user ?? admin);
  const fixture = TestBed.createComponent(MediaAiPage);
  await settle(fixture);
  return {
    fixture,
    el: fixture.nativeElement as HTMLElement,
    requests: fake.requests,
    dialog,
    toast,
    router,
  };
}

function findButton(el: HTMLElement, text: string): HTMLButtonElement {
  const btn = [...el.querySelectorAll('button')].find((b) => b.textContent?.trim().includes(text));
  if (!btn) {
    throw new Error(`Button not found: ${text}`);
  }
  return btn;
}

describe('MediaAiPage', () => {
  it('renders providers with badges, models and allowPrivate warnings', async () => {
    const { el } = await setup();
    const text = el.textContent ?? '';
    expect(text).toContain('OpenAI Media');
    expect(text).toContain('gpt-image-2.6-sunburst');
    expect(text).toContain('Local ComfyUI');
    expect(text).toContain('Private Adressen erlaubt');
    expect(text).toContain('Image-to-Video');
  });

  it('shows MCP servers, tools with kind badges, and lets ADMIN probe them', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/mcp/servers/mcp-media/probe': () =>
          jsonResponse({ ...sampleServers[0], message: 'Probe OK' }),
      },
    });
    const text = el.textContent ?? '';
    expect(text).toContain('Studio MCP');
    expect(text).toContain('gen_img');
    expect(text).toContain('Bild');
    expect(text).toContain('gen_vid');
    expect(text).toContain('Video');
    expect(text).toContain('Nicht erlaubt');

    findButton(el, 'Verbindung & Tools testen').click();
    await settle(fixture);
    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/mcp/servers/mcp-media/probe'),
    ).toBe(true);
  });

  it('allows ADMIN to save and delete write-only provider API keys', async () => {
    const { fixture, el, requests, dialog } = await setup({
      routes: {
        'PUT /api/media/providers/openai/key': () => emptyResponse(204),
        'DELETE /api/media/providers/openai/key': () => emptyResponse(204),
      },
    });
    const keyInput = el.querySelector('#provider-key-openai') as HTMLInputElement;
    expect(keyInput.type).toBe('password');
    keyInput.value = 'sk-test-secret';
    keyInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Schlüssel speichern').click();
    await settle(fixture);

    const putReq = requests.find(
      (r) => r.method === 'PUT' && r.url === '/api/media/providers/openai/key',
    );
    expect(JSON.parse(String(putReq?.body))).toEqual({ apiKey: 'sk-test-secret' });
    expect(keyInput.value).toBe(''); // cleared after save

    findButton(el, 'Schlüssel löschen').click();
    await settle(fixture);
    expect(dialog.confirm).toHaveBeenCalled();
    expect(
      requests.some((r) => r.method === 'DELETE' && r.url === '/api/media/providers/openai/key'),
    ).toBe(true);
  });

  it('allows ADMIN to save write-only MCP server secrets with JSON headers', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'PUT /api/mcp/servers/mcp-media/secret': () => emptyResponse(204),
      },
    });
    const tokenInput = el.querySelector('#mcp-token-mcp-media') as HTMLInputElement;
    tokenInput.value = 'tok-123';
    tokenInput.dispatchEvent(new Event('input'));
    const headersArea = el.querySelector('#mcp-headers-mcp-media') as HTMLTextAreaElement;
    headersArea.value = '{"X-Custom":"abc"}';
    headersArea.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Secret speichern').click();
    await settle(fixture);

    const putReq = requests.find(
      (r) => r.method === 'PUT' && r.url === '/api/mcp/servers/mcp-media/secret',
    );
    expect(JSON.parse(String(putReq?.body))).toEqual({
      token: 'tok-123',
      headers: { 'X-Custom': 'abc' },
    });
    expect(tokenInput.value).toBe('');
  });

  it('renders KPI summary values and FFmpeg available badge', async () => {
    const { el } = await setup();
    const kpi = el.querySelector('section[aria-label="Status-Übersicht"]');
    expect(kpi).not.toBeNull();
    const text = kpi?.textContent ?? '';
    expect(text).toContain('Aktive Direkt-Provider');
    expect(text).toContain('1');
    expect(text).toContain('/ 2');
    expect(text).toContain('Konfigurierte MCP-Server');
    expect(text).toContain('1 erreichbar');
    expect(text).toContain('Freigegebene MCP-Tools');
    expect(text).toContain('2 entdeckt');
    expect(text).toContain('FFmpeg-Muxing');
    expect(text).toContain('Verfügbar');
    const badge = kpi?.querySelector('.z-badge--success');
    expect(badge?.textContent?.trim()).toBe('Verfügbar');
  });

  it('shows Optional (fehlt) neutral FFmpeg badge when ffmpeg is unavailable', async () => {
    const { el } = await setup({ caps: { ...sampleCaps, ffmpegAvailable: false } });
    const kpi = el.querySelector('section[aria-label="Status-Übersicht"]');
    const badge = kpi?.querySelector('z-badge.z-badge');
    expect(badge?.textContent?.trim()).toBe('Optional (fehlt)');
    expect(badge?.classList.contains('z-badge--success')).toBe(false);
    expect(badge?.classList.contains('z-badge--warning')).toBe(false);
    expect(badge?.classList.contains('z-badge--danger')).toBe(false);
    expect(badge?.classList.contains('z-badge--info')).toBe(false);
  });

  it('shows ADMIN-only quick link to media configuration', async () => {
    const { el } = await setup({ user: admin });
    const link = [...el.querySelectorAll('a')].find((a) =>
      a.textContent?.includes('Medien-Konfiguration öffnen'),
    );
    expect(link).toBeTruthy();
    expect(link?.getAttribute('href')).toBe('/settings');
  });

  it('probes all enabled MCP servers in bulk and shows a summary toast', async () => {
    const servers: MCPServerStatus[] = [
      { ...sampleServers[0], id: 'mcp-a', name: 'Server A', enabled: true, healthy: false },
      { ...sampleServers[0], id: 'mcp-b', name: 'Server B', enabled: true, healthy: false },
      { ...sampleServers[0], id: 'mcp-off', name: 'Server Off', enabled: false, healthy: false },
    ];
    const { fixture, el, requests, toast } = await setup({
      servers,
      routes: {
        'POST /api/mcp/servers/mcp-a/probe': () =>
          jsonResponse({ ...servers[0], healthy: true, probedAt: NOW, message: 'OK A' }),
        'POST /api/mcp/servers/mcp-b/probe': () =>
          jsonResponse({ ...servers[1], healthy: false, probedAt: NOW, message: 'Timeout B' }),
      },
    });

    findButton(el, 'Alle MCP-Server testen').click();
    await settle(fixture);

    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/mcp/servers/mcp-a/probe'),
    ).toBe(true);
    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/mcp/servers/mcp-b/probe'),
    ).toBe(true);
    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/mcp/servers/mcp-off/probe'),
    ).toBe(false);
    expect(toast.show).toHaveBeenCalledWith('1 von 2 MCP-Servern erreichbar', {
      status: 'warning',
    });
    expect(el.textContent).toContain('OK A');
    expect(el.textContent).toContain('Timeout B');
  });

  it('disables bulk probe button when no MCP servers are enabled', async () => {
    const { el } = await setup({
      servers: [{ ...sampleServers[0], enabled: false }],
    });
    expect(findButton(el, 'Alle MCP-Server testen').disabled).toBe(true);
  });

  it('filters MCP tools by name, description, or kind and resets cleanly', async () => {
    const { fixture, el } = await setup();
    const filter = el.querySelector('#mcp-tool-filter-mcp-media') as HTMLInputElement;
    expect(filter).not.toBeNull();

    filter.value = 'video';
    filter.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect(el.textContent).not.toContain('gen_img');
    expect(el.textContent).toContain('gen_vid');

    filter.value = 'bild';
    filter.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect(el.textContent).toContain('gen_img');
    expect(el.textContent).not.toContain('gen_vid');

    filter.value = 'nonexistent-tool';
    filter.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect(el.textContent).toContain('Keine Tools entsprechen dem Filter');
    findButton(el, 'Filter zurücksetzen').click();
    await settle(fixture);

    expect(el.textContent).toContain('gen_img');
    expect(el.textContent).toContain('gen_vid');
  });

  it('expands inputSchema inspector disclosure and renders formatted JSON', async () => {
    const { fixture, el } = await setup();
    const summary = [...el.querySelectorAll('summary')].find((s) =>
      s.textContent?.includes('inputSchema'),
    );
    expect(summary).toBeTruthy();
    expect(summary?.textContent).toContain('2 Parameter');

    summary?.click();
    await settle(fixture);

    const details = summary?.closest('details');
    expect(details?.open).toBe(true);
    const pre = details?.querySelector('pre.z-mono');
    expect(pre?.textContent).toContain('"prompt": {');
    expect(pre?.textContent).toContain('"type": "string"');
  });

  it('hides write-only key/secret controls, probe buttons, and config link from non-ADMIN users', async () => {
    const { el } = await setup({ user: editor });
    expect(el.querySelector('#provider-key-openai')).toBeNull();
    expect(el.querySelector('#mcp-token-mcp-media')).toBeNull();
    expect(el.querySelector('#s3-access-key-id')).toBeNull();
    expect(el.querySelector('#s3-secret-access-key')).toBeNull();
    expect(el.querySelector('#s3-session-token')).toBeNull();
    expect(el.textContent).not.toContain('Verbindung & Tools testen');
    expect(el.textContent).not.toContain('Alle MCP-Server testen');
    expect(el.textContent).not.toContain('S3-Verbindung testen');
    expect(el.textContent).not.toContain('Medien-Konfiguration öffnen');
    expect(el.textContent).not.toContain('Schlüssel speichern');
    expect(el.textContent).not.toContain('Secret speichern');
    expect(el.textContent).not.toContain('Zugangsdaten speichern');
    expect(el.textContent).not.toContain('Zugangsdaten löschen');
  });

  it('renders S3/Hybrid storage status panel with metadata, retention badge, and provider hint', async () => {
    const { el } = await setup();
    const section = el.querySelector('section[aria-labelledby="media-storage-heading"]');
    expect(section).not.toBeNull();
    const text = section?.textContent ?? '';
    expect(text).toContain('S3 Object Storage & 60-Tage-Aufbewahrung');
    expect(text).toContain('Hybrid (S3 + lokal)');
    expect(text).toContain('Konfiguriert');
    expect(text).toContain('Erreichbar');
    expect(text).toContain('60 Tage Aufbewahrung');
    expect(text).toContain('zenitcast-media');
    expect(text).toContain('https://fsn1.your-objectstorage.com');
    expect(text).toContain('fsn1');
    expect(text).toContain('media/');
    expect(text).toContain('Aktiv');
    expect(text).toContain('S3 bereit');
    expect(text).toContain('AWS S3, MinIO, Cloudflare R2 und Hetzner Object');
    expect(text).not.toContain('app.persistence.enabled=true');
  });

  it('renders local storage backend, dynamic retention badge, and Kubernetes persistence hint', async () => {
    const { el } = await setup({
      storage: {
        backend: 'local',
        configured: false,
        retentionDays: 30,
        localMirror: false,
        message: 'Lokaler Datenträger',
      },
    });
    const section = el.querySelector('section[aria-labelledby="media-storage-heading"]');
    const text = section?.textContent ?? '';
    expect(text).toContain('Lokal');
    expect(text).toContain('Nicht konfiguriert');
    expect(text).toContain('Nicht geprüft');
    expect(text).toContain('30 Tage Aufbewahrung');
    expect(text).toContain('Aus');
    expect(text).toContain('Lokaler Datenträger');
    const infoAlerts = [...(section?.querySelectorAll('z-alert.z-alert--info') ?? [])];
    const k8sAlert = infoAlerts.find((a) =>
      a.textContent?.includes('app.persistence.enabled=true'),
    );
    expect(k8sAlert).toBeTruthy();
    expect(k8sAlert?.textContent).toContain('S3-kompatibler');
    expect(k8sAlert?.textContent).toContain('Pod-Neustarts');
  });

  it('allows ADMIN to test storage connection and shows latency toast and alert', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'POST /api/media/storage/test': () =>
          jsonResponse({
            ok: true,
            backend: 'hybrid',
            latencyMs: 42,
            message: 'HeadBucket OK',
          }),
      },
    });

    findButton(el, 'S3-Verbindung testen').click();
    await settle(fixture);

    expect(requests.some((r) => r.method === 'POST' && r.url === '/api/media/storage/test')).toBe(
      true,
    );
    expect(toast.show).toHaveBeenCalledWith('Speicher erreichbar (42 ms): HeadBucket OK', {
      status: 'success',
    });
    const text =
      el.querySelector('section[aria-labelledby="media-storage-heading"]')?.textContent ?? '';
    expect(text).toContain('Verbindungstest erfolgreich');
    expect(text).toContain('42');
    expect(text).toContain('HeadBucket OK');
  });

  it('allows ADMIN to save write-only S3 credentials (clearing inputs) and delete with confirmation', async () => {
    const { fixture, el, requests, dialog, toast } = await setup({
      routes: {
        'PUT /api/media/storage/credentials': () => emptyResponse(204),
        'DELETE /api/media/storage/credentials': () => emptyResponse(204),
      },
    });

    const accessKey = el.querySelector('#s3-access-key-id') as HTMLInputElement;
    const secretKey = el.querySelector('#s3-secret-access-key') as HTMLInputElement;
    const sessionToken = el.querySelector('#s3-session-token') as HTMLInputElement;
    expect(secretKey.type).toBe('password');
    expect(sessionToken.type).toBe('password');

    accessKey.value = 'AKIAEXAMPLE';
    accessKey.dispatchEvent(new Event('input'));
    secretKey.value = 'super-secret-key';
    secretKey.dispatchEvent(new Event('input'));
    sessionToken.value = 'sts-token-1';
    sessionToken.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Zugangsdaten speichern').click();
    await settle(fixture);

    const putReq = requests.find(
      (r) => r.method === 'PUT' && r.url === '/api/media/storage/credentials',
    );
    expect(JSON.parse(String(putReq?.body))).toEqual({
      accessKeyId: 'AKIAEXAMPLE',
      secretAccessKey: 'super-secret-key',
      sessionToken: 'sts-token-1',
    });
    expect(accessKey.value).toBe('');
    expect(secretKey.value).toBe('');
    expect(sessionToken.value).toBe('');
    expect(toast.success).toHaveBeenCalledWith('S3-Zugangsdaten gespeichert');

    const statusLoadsAfterSave = requests.filter(
      (r) => r.method === 'GET' && r.url === '/api/media/storage/status',
    ).length;
    expect(statusLoadsAfterSave).toBeGreaterThanOrEqual(2);

    findButton(el, 'Zugangsdaten löschen').click();
    await settle(fixture);
    expect(dialog.confirm).toHaveBeenCalled();
    expect(
      requests.some((r) => r.method === 'DELETE' && r.url === '/api/media/storage/credentials'),
    ).toBe(true);
    expect(toast.success).toHaveBeenCalledWith('S3-Zugangsdaten gelöscht');
  });

  it('shows read-only storage metadata for non-ADMIN users', async () => {
    const { el } = await setup({ user: editor });
    const section = el.querySelector('section[aria-labelledby="media-storage-heading"]');
    const text = section?.textContent ?? '';
    expect(text).toContain('zenitcast-media');
    expect(text).toContain('fsn1');
    expect(text).toContain('60 Tage Aufbewahrung');
    expect(el.querySelector('#s3-access-key-id')).toBeNull();
    expect(el.textContent).not.toContain('S3-Verbindung testen');
    expect(el.textContent).not.toContain('Zugangsdaten speichern');
    expect(el.textContent).not.toContain('Zugangsdaten löschen');
  });

  it('renders Google Flow OAuth status, API-Key mode, and disconnected mode', async () => {
    const oauth = await setup({ google: sampleGoogleStatus });
    const oauthText =
      oauth.el.querySelector('section[aria-labelledby="google-flow-heading"]')?.textContent ?? '';
    expect(oauthText).toContain('Google Flow (Veo & Nano Banana) — Ein Google-Konto');
    expect(oauthText).toContain('Verbunden (OAuth)');
    expect(oauthText).toContain('Zenit Flow (flow@example.org)');
    expect(oauthText).toContain('zenit-gcp-prod');
    expect(oauthText).toContain('us-central1');
    expect(oauthText).toContain('gemini-nano-banana-3');
    expect(oauthText).toContain('veo-3.1-generate-preview');
    expect(oauthText).toContain('Ein einzelnes Google-Konto');
    expect((oauth.el.querySelector('#google-redirect-uri') as HTMLInputElement).value).toBe(
      sampleGoogleStatus.redirectUri,
    );

    TestBed.resetTestingModule();
    const apiKey = await setup({
      google: {
        ...sampleGoogleStatus,
        authMode: 'api-key',
        email: undefined,
        displayName: undefined,
        gcpProjectId: undefined,
        gcpLocation: undefined,
      },
    });
    const apiKeyText =
      apiKey.el.querySelector('section[aria-labelledby="google-flow-heading"]')?.textContent ?? '';
    expect(apiKeyText).toContain('API-Key aktiv');
    expect(apiKeyText).not.toContain('Verbindung trennen');

    TestBed.resetTestingModule();
    const none = await setup({
      google: {
        connected: false,
        authMode: 'none',
        clientConfigured: false,
        redirectUri: 'https://cast.example.org/api/media/google/oauth/callback',
        models: { image: [], video: [] },
      },
    });
    const noneText =
      none.el.querySelector('section[aria-labelledby="google-flow-heading"]')?.textContent ?? '';
    expect(noneText).toContain('Nicht verbunden');
    expect(noneText).toContain('OAuth-Client fehlt');
    expect(findButton(none.el, 'Mit Google-Konto verbinden').disabled).toBe(true);
  });

  it('allows ADMIN to save Google OAuth client, start OAuth, and disconnect with confirmation', async () => {
    const { fixture, el, requests, dialog, toast } = await setup({
      routes: {
        'PUT /api/media/google/oauth/client': () =>
          jsonResponse({
            clientId: 'client-123.apps.googleusercontent.com',
            configured: true,
            redirectUri: sampleGoogleStatus.redirectUri,
          }),
        'POST /api/media/google/oauth/start': () =>
          jsonResponse({ authorizeUrl: 'https://accounts.google.com/o/oauth2/v2/auth?state=abc' }),
        'DELETE /api/media/google/oauth': () => emptyResponse(204),
      },
    });

    const navSpy = vi
      .spyOn(
        fixture.componentInstance as unknown as { navigateToGoogleAuth(url: string): void },
        'navigateToGoogleAuth',
      )
      .mockImplementation(() => {});

    const clientIdInput = el.querySelector('#google-client-id') as HTMLInputElement;
    const clientSecretInput = el.querySelector('#google-client-secret') as HTMLInputElement;
    const projectInput = el.querySelector('#google-gcp-project-id') as HTMLInputElement;
    const locationInput = el.querySelector('#google-gcp-location') as HTMLInputElement;

    expect(clientSecretInput.type).toBe('password');
    clientIdInput.value = 'client-123.apps.googleusercontent.com';
    clientIdInput.dispatchEvent(new Event('input'));
    clientSecretInput.value = 'super-google-secret';
    clientSecretInput.dispatchEvent(new Event('input'));
    projectInput.value = 'my-gcp-project';
    projectInput.dispatchEvent(new Event('input'));
    locationInput.value = 'europe-west4';
    locationInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'OAuth-Client speichern').click();
    await settle(fixture);

    const putReq = requests.find(
      (r) => r.method === 'PUT' && r.url === '/api/media/google/oauth/client',
    );
    expect(JSON.parse(String(putReq?.body))).toEqual({
      clientId: 'client-123.apps.googleusercontent.com',
      clientSecret: 'super-google-secret',
      gcpProjectId: 'my-gcp-project',
      gcpLocation: 'europe-west4',
    });
    expect(clientSecretInput.value).toBe('');
    expect(toast.success).toHaveBeenCalledWith('Google OAuth-Client gespeichert');

    findButton(el, 'Mit Google-Konto verbinden').click();
    await settle(fixture);
    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/media/google/oauth/start'),
    ).toBe(true);
    expect(navSpy).toHaveBeenCalledWith('https://accounts.google.com/o/oauth2/v2/auth?state=abc');

    findButton(el, 'Verbindung trennen').click();
    await settle(fixture);
    expect(dialog.confirm).toHaveBeenCalled();
    expect(requests.some((r) => r.method === 'DELETE' && r.url === '/api/media/google/oauth')).toBe(
      true,
    );
    expect(toast.success).toHaveBeenCalledWith('Google-Konto getrennt');
  });

  it('shows German toast on ?google=connected and ?google=error query params', async () => {
    const ok = await setup({ queryParams: { google: 'connected' } });
    expect(ok.toast.success).toHaveBeenCalledWith(
      'Google-Konto erfolgreich verbunden (Nano Banana & Veo aktiv).',
    );
    expect(ok.router.navigate).toHaveBeenCalled();

    TestBed.resetTestingModule();
    const err = await setup({ queryParams: { google: 'error' } });
    expect(err.toast.error).toHaveBeenCalledWith(
      'Google-Anmeldung fehlgeschlagen. Bitte prüfe die OAuth-Client-Konfiguration.',
    );
  });

  it('shows read-only Google Flow status for non-ADMIN users', async () => {
    const { el } = await setup({ user: editor });
    const section = el.querySelector('section[aria-labelledby="google-flow-heading"]');
    const text = section?.textContent ?? '';
    expect(text).toContain('Verbunden (OAuth)');
    expect(text).toContain('Zenit Flow (flow@example.org)');
    expect(el.querySelector('#google-client-id')).toBeNull();
    expect(el.querySelector('#google-client-secret')).toBeNull();
    expect(text).not.toContain('Mit Google-Konto verbinden');
    expect(text).not.toContain('Verbindung trennen');
    expect(text).not.toContain('OAuth-Client speichern');
  });

  it('renders live generation logs and empty state cleanly', async () => {
    const { el, requests } = await setup();
    const section = el.querySelector('section[aria-labelledby="media-logs-heading"]');
    expect(section).not.toBeNull();
    const text = section?.textContent ?? '';
    expect(text).toContain('Live-Status & Generierungs-Logs');
    expect(text).toContain('gpt-image-2.6-sunburst');
    expect(text).toContain('veo-3');
    expect(text).toContain('Provider-Timeout');
    expect(text).toContain('Fertiggestellt in 4.2 s');
    expect(requests.some((r) => r.method === 'GET' && r.url.startsWith('/api/media/logs'))).toBe(
      true,
    );

    TestBed.resetTestingModule();
    const empty = await setup({ logs: [] });
    expect(
      empty.el.querySelector('section[aria-labelledby="media-logs-heading"]')?.textContent ?? '',
    ).toContain('Noch keine Generierungen protokolliert');
  });

  it('copies Google redirect URI via clipboard button and shows toast', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const prevClipboard = navigator.clipboard;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });
    try {
      const { fixture, el, toast } = await setup();
      findButton(el, 'Kopieren').click();
      await settle(fixture);
      expect(writeText).toHaveBeenCalledWith(sampleGoogleStatus.redirectUri);
      expect(toast.success).toHaveBeenCalledWith('Redirect-URI kopiert');
    } finally {
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: prevClipboard,
      });
    }
  });

  it('supports Wave 2 mediaLogs filters, stream URL, and provider test API', async () => {
    const { requests } = await setup({
      routes: {
        'GET /api/media/logs': () => jsonResponse({ items: sampleLogs.slice(1) }),
        'POST /api/media/providers/openai/test': () =>
          jsonResponse({
            provider: 'openai',
            ok: true,
            authMode: 'api-key',
            latencyMs: 65,
            message: 'OpenAI erreichbar',
            models: ['gpt-image-2.6-sunburst'],
          }),
      },
    });
    const api = TestBed.inject(Api);
    expect(api.mediaLogsStreamUrl()).toBe('/api/media/logs/stream');

    const filtered = await api.mediaLogs({
      draftId: 'd1',
      status: 'failed',
      kind: 'video',
      limit: 10,
    });
    expect(filtered.items).toHaveLength(1);
    const logReq = requests.find((r) => r.url.includes('status=failed'));
    expect(logReq?.url).toBe('/api/media/logs?draftId=d1&status=failed&kind=video&limit=10');

    const probe = await api.testMediaProvider('openai');
    expect(probe).toMatchObject({
      provider: 'openai',
      ok: true,
      authMode: 'api-key',
      latencyMs: 65,
      message: 'OpenAI erreichbar',
    });
  });

  it('tests direct provider connection, filters live logs, copies all logs, and handles SSE fallback/close', async () => {
    const closeSpy = vi.fn();
    const instances: FakeEventSource[] = [];
    const prevES = globalThis.EventSource;
    class FakeEventSource {
      onopen: ((ev: Event) => void) | null = null;
      onerror: ((ev: Event) => void) | null = null;
      onmessage: ((ev: MessageEvent) => void) | null = null;
      addEventListener() {}
      removeEventListener() {}
      close = closeSpy;
      constructor(public url: string) {
        instances.push(this);
      }
    }
    Object.defineProperty(globalThis, 'EventSource', {
      configurable: true,
      value: FakeEventSource,
    });
    const writeText = vi.fn().mockResolvedValue(undefined);
    const prevClipboard = navigator.clipboard;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });
    const activeLog: MediaActivityEntry = {
      assetId: 'log-3',
      draftId: 'd1',
      kind: 'video',
      status: 'generating',
      source: 'ai',
      stage: 'video_generating',
      progressPct: 65,
      provider: 'gemini',
      model: 'veo-3.1',
      createdAt: NOW,
      updatedAt: NOW,
      events: [],
    };
    try {
      const { fixture, el, requests, toast } = await setup({
        logs: [...sampleLogs, activeLog],
        routes: {
          'POST /api/media/providers/openai/test': () =>
            jsonResponse({
              provider: 'openai',
              ok: true,
              authMode: 'api-key',
              latencyMs: 48,
              message: 'OpenAI Test OK',
              models: ['gpt-image-2.6-sunburst'],
            }),
        },
      });
      // SSE stream opened -> Live (SSE) badge
      expect(instances.length).toBeGreaterThan(0);
      const createdEs = instances[0];
      createdEs.onopen?.(new Event('open'));
      await settle(fixture);
      expect(el.textContent).toContain('Live (SSE)');

      // Trigger SSE error -> graceful fallback to polling
      createdEs.onerror?.(new Event('error'));
      await settle(fixture);
      expect(closeSpy).toHaveBeenCalled();
      expect(el.textContent).toContain('Polling (Fallback)');

      // Direct provider connection test result rendering
      findButton(el, 'Verbindung testen').click();
      await settle(fixture);
      expect(
        requests.some((r) => r.method === 'POST' && r.url === '/api/media/providers/openai/test'),
      ).toBe(true);
      expect(el.textContent).toContain('Verbindungstest: OK');
      expect(el.textContent).toContain('OpenAI Test OK');

      // Log status filter switching
      const logsSection = el.querySelector('section[aria-labelledby="media-logs-heading"]')!;
      const failedFilterBtn = [...logsSection.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === 'Fehler',
      )!;
      failedFilterBtn.click();
      await settle(fixture);
      expect(failedFilterBtn.getAttribute('aria-pressed')).toBe('true');
      expect(logsSection.textContent).toContain('Provider-Timeout');
      expect(logsSection.textContent).not.toContain('gpt-image-2.6-sunburst');

      // Copy visible logs button
      findButton(logsSection as HTMLElement, 'Alle Logs kopieren').click();
      await settle(fixture);
      expect(writeText).toHaveBeenCalled();
      expect(toast.success).toHaveBeenCalled();

      // Progress bar rendering on active log entry with progressPct
      const allFilterBtn = [...logsSection.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === 'Alle',
      )!;
      allFilterBtn.click();
      await settle(fixture);
      const bar = logsSection.querySelector('[role="progressbar"]');
      expect(bar).not.toBeNull();
      expect(bar?.getAttribute('aria-valuenow')).toBe('65');

      // Re-open live stream so destroy() assertion is non-vacuous.
      closeSpy.mockClear();
      (
        fixture.componentInstance as unknown as { connectLogsStream: () => void }
      ).connectLogsStream();
      const secondEs = instances.at(-1)!;
      expect(secondEs).not.toBe(createdEs);
      const secondCloseSpy = vi.spyOn(secondEs, 'close');
      fixture.destroy();
      expect(secondCloseSpy).toHaveBeenCalledTimes(1);
    } finally {
      Object.defineProperty(globalThis, 'EventSource', {
        configurable: true,
        value: prevES,
      });
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: prevClipboard,
      });
    }
  });

  it('shows inline validation and error alerts on MCP secret JSON errors and clears on edit', async () => {
    const { fixture, el, requests, toast } = await setup();
    const headersArea = el.querySelector('#mcp-headers-mcp-media') as HTMLTextAreaElement;
    headersArea.value = '{broken';
    headersArea.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Secret speichern').click();
    await settle(fixture);

    expect(requests.some((r) => r.method === 'PUT' && r.url.includes('/secret'))).toBe(false);
    expect(el.textContent).toContain('Header muss gültiges JSON sein.');
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Header muss gültiges JSON sein.',
    );
    expect(toast.error).toHaveBeenCalled();

    headersArea.value = '{"X-Ok":"1"}';
    headersArea.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).not.toContain('Header muss gültiges JSON sein.');
  });

  it('shows inline validation hint for partial S3 credentials and inline error on API failure', async () => {
    const { fixture, el } = await setup({
      routes: {
        'PUT /api/media/google/oauth/client': () =>
          jsonResponse({ error: { code: 'bad_request', message: 'Ungültige Client-ID' } }, 400),
      },
    });
    const accessKey = el.querySelector('#s3-access-key-id') as HTMLInputElement;
    accessKey.value = 'AKIAONLY';
    accessKey.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('Bitte gib auch den Secret Access Key ein.');

    const clientId = el.querySelector('#google-client-id') as HTMLInputElement;
    clientId.value = 'bad-id';
    clientId.dispatchEvent(new Event('input'));
    await settle(fixture);
    findButton(el, 'OAuth-Client speichern').click();
    await settle(fixture);
    expect(
      el.querySelector('section[aria-labelledby="google-flow-heading"] [role="alert"]')
        ?.textContent,
    ).toContain('Ungültige Client-ID');
  });

  it('announces filtered MCP tool count and log count via polite live regions', async () => {
    const { fixture, el } = await setup();
    expect(el.textContent).toContain('2 Tools entdeckt');
    const filter = el.querySelector('#mcp-tool-filter-mcp-media') as HTMLInputElement;
    filter.value = 'gen_img';
    filter.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('1 von 2 Tools');

    const logsSection = el.querySelector('section[aria-labelledby="media-logs-heading"]')!;
    expect(logsSection.querySelector('[role="status"]')?.textContent).toContain('2 Log-Einträge');
  });

  it('renders load error states when backend endpoints fail', async () => {
    const { el } = await setup({
      routes: {
        'GET /api/media/google/oauth/status': () =>
          jsonResponse({ error: { code: 'internal', message: 'Google down' } }, 500),
        'GET /api/media/capabilities': () =>
          jsonResponse({ error: { code: 'internal', message: 'Caps down' } }, 500),
        'GET /api/media/storage/status': () =>
          jsonResponse({ error: { code: 'internal', message: 'Storage down' } }, 500),
        'GET /api/mcp/servers': () =>
          jsonResponse({ error: { code: 'internal', message: 'MCP down' } }, 500),
        'GET /api/media/logs': () =>
          jsonResponse({ error: { code: 'internal', message: 'Logs down' } }, 500),
      },
    });
    expect(el.textContent).toContain('Google-Flow-Status konnte nicht geladen werden');
    expect(el.textContent).toContain('Direkt-Provider konnten nicht geladen werden');
    expect(el.textContent).toContain('Speicherstatus konnte nicht geladen werden');
    expect(el.textContent).toContain('MCP-Server konnten nicht geladen werden');
    expect(el.textContent).toContain('Generierungs-Logs konnten nicht geladen werden');
  });

  it('rejects non-http(s) Google OAuth authorize URLs without navigating', async () => {
    const { fixture, el, toast } = await setup({
      routes: {
        'POST /api/media/google/oauth/start': () =>
          jsonResponse({ authorizeUrl: 'javascript:alert(1)' }),
      },
    });
    const navSpy = vi
      .spyOn(
        fixture.componentInstance as unknown as { navigateToGoogleAuth: (url: string) => void },
        'navigateToGoogleAuth',
      )
      .mockImplementation(() => undefined);

    findButton(el, 'Mit Google-Konto verbinden').click();
    await settle(fixture);

    expect(navSpy).not.toHaveBeenCalled();
    expect(toast.error).toHaveBeenCalledWith(
      'Google-Anmeldung nicht gestartet: Ungültige Anmeldeadresse vom Server.',
    );
  });

  it('throws when navigateToGoogleAuth is called directly with a javascript URL', async () => {
    const { fixture } = await setup();
    const page = fixture.componentInstance as unknown as {
      navigateToGoogleAuth: (url: string) => void;
    };
    expect(() => page.navigateToGoogleAuth('javascript:alert(1)')).toThrow(
      'Ungültige Anmeldeadresse vom Server.',
    );
  });

  it('reschedules polling until active logs finish and stops cleanly on destroy', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    let pollCalls = 0;
    try {
      const { fixture, el } = await setup({
        routes: {
          'GET /api/media/logs': () => {
            pollCalls++;
            return jsonResponse({
              items: [
                {
                  ...sampleLogs[0],
                  status: pollCalls >= 3 ? 'ready' : 'generating',
                  updatedAt: `2026-12-07T10:0${pollCalls}:00Z`,
                },
              ],
            });
          },
        },
      });

      // Switch to failed filter while polling: unfiltered fetch keeps polling active.
      const logsSection = el.querySelector('section[aria-labelledby="media-logs-heading"]')!;
      const failedBtn = [...logsSection.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === 'Fehler',
      )!;
      failedBtn.click();
      fixture.detectChanges();

      expect(pollCalls).toBe(1);
      await vi.advanceTimersByTimeAsync(3000);
      await settle(fixture);
      expect(pollCalls).toBe(2);

      await vi.advanceTimersByTimeAsync(3000);
      await settle(fixture);
      expect(pollCalls).toBe(3);

      // No longer active -> polling stops.
      await vi.advanceTimersByTimeAsync(6000);
      await settle(fixture);
      expect(pollCalls).toBe(3);

      fixture.destroy();
    } finally {
      vi.useRealTimers();
    }
  });

  it('renders ready antigravity CLI provider with CLI bereit badge, /llm link, no API key disclosure, and tests connection with authMode cli', async () => {
    const { fixture, el, requests } = await setup({
      caps: {
        ffmpegAvailable: true,
        mcpServers: [],
        providers: [
          {
            id: 'antigravity',
            displayName: 'Antigravity CLI (Nano Banana)',
            enabled: true,
            configured: true,
            authType: 'cli',
            kinds: ['image'],
            models: ['nano-banana-pro'],
            aspectRatios: ['1:1', '16:9'],
            supportsImageToVideo: false,
            supportsVoices: false,
            allowPrivate: false,
          },
        ],
      },
      routes: {
        'POST /api/media/providers/antigravity/test': () =>
          jsonResponse({
            provider: 'antigravity',
            ok: true,
            authMode: 'cli',
            latencyMs: 120,
            message: 'agy CLI bereit',
            models: ['nano-banana-pro'],
          }),
      },
    });

    const section = el.querySelector('section[aria-labelledby="media-providers-heading"]')!;
    const text = section.textContent ?? '';
    expect(text).toContain('Antigravity CLI (Nano Banana)');
    expect(text).toContain('CLI bereit');
    expect(text).not.toContain('Kein Schlüssel');
    expect(text).not.toContain('API-Schlüssel verwalten');
    expect(text).toContain('agy');
    expect(text).toContain('/data/cli-home');
    expect(text).toContain('Anbieter aktiv');

    const llmLink = [...section.querySelectorAll('a')].find((a) =>
      a.textContent?.includes('CLI auf LLM-Seite verwalten'),
    );
    expect(llmLink).toBeTruthy();
    expect(llmLink?.getAttribute('href')).toBe('/llm');

    findButton(section as HTMLElement, 'Verbindung testen').click();
    await settle(fixture);

    expect(
      requests.some(
        (r) => r.method === 'POST' && r.url === '/api/media/providers/antigravity/test',
      ),
    ).toBe(true);
    expect(section.textContent).toContain('Verbindungstest: OK');
    expect(section.textContent).toContain('Auth-Modus: cli');
    expect(section.textContent).toContain('agy CLI bereit');
  });

  it('renders unready antigravity CLI provider with CLI nicht bereit badge and error hint', async () => {
    const { el } = await setup({
      caps: {
        ffmpegAvailable: true,
        mcpServers: [],
        providers: [
          {
            id: 'antigravity',
            displayName: 'Antigravity CLI (Nano Banana)',
            enabled: false,
            configured: false,
            authType: 'cli',
            kinds: ['image'],
            models: ['nano-banana-pro'],
            aspectRatios: ['1:1'],
            supportsImageToVideo: false,
            supportsVoices: false,
            allowPrivate: false,
            error: 'Keine aktive agy-Sitzung gefunden.',
          },
        ],
      },
    });

    const section = el.querySelector('section[aria-labelledby="media-providers-heading"]')!;
    const text = section.textContent ?? '';
    expect(text).toContain('CLI nicht bereit');
    expect(text).not.toContain('Kein Schlüssel');
    expect(text).not.toContain('API-Schlüssel verwalten');
    expect(text).toContain('Keine aktive agy-Sitzung gefunden.');

    const warningBadge = [...section.querySelectorAll('z-badge')].find((b) =>
      b.textContent?.includes('CLI nicht bereit'),
    );
    expect(warningBadge?.classList.contains('z-badge--warning')).toBe(true);

    const llmLink = [...section.querySelectorAll('a')].find((a) =>
      a.textContent?.includes('CLI auf LLM-Seite verwalten'),
    );
    expect(llmLink).toBeTruthy();
    expect(llmLink?.getAttribute('href')).toBe('/llm');
  });

  it('renders authType=none local provider without API-key disclosure or Kein Schlüssel badge', async () => {
    const { el } = await setup({
      caps: {
        ffmpegAvailable: true,
        mcpServers: [],
        providers: [
          {
            id: 'piper',
            displayName: 'Piper (Lokale KI-Stimme)',
            enabled: true,
            configured: true,
            authType: 'none',
            kinds: ['audio'],
            models: ['de_DE-thorsten-high'],
            supportsImageToVideo: false,
            supportsVoices: true,
            allowPrivate: false,
          },
        ],
      },
    });

    const section = el.querySelector('section[aria-labelledby="media-providers-heading"]')!;
    const text = section.textContent ?? '';
    expect(text).toContain('Piper (Lokale KI-Stimme)');
    expect(text).toContain('Lokal (kein API-Key nötig)');
    expect(text).not.toContain('Kein Schlüssel');
    expect(text).not.toContain('API-Schlüssel verwalten');
    expect(el.querySelector('#provider-key-piper')).toBeNull();
  });

  it('renders Piper TTS status, installs selected voice as ADMIN, and previews audio with URL cleanup', async () => {
    const createdUrls = ['blob:piper-preview-1', 'blob:piper-preview-2'];
    let urlIdx = 0;
    const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => {
      return createdUrls[urlIdx++] ?? 'blob:piper-preview-extra';
    });
    const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});

    try {
      const { fixture, el, requests, toast } = await setup({
        routes: {
          'POST /api/media/tts/piper/install': (req) => {
            const body = JSON.parse(String(req.body)) as { voiceId?: string };
            return jsonResponse({
              ...samplePiperStatus,
              installed: true,
              voices: samplePiperStatus.voices.map((v) =>
                v.id === body.voiceId ? { ...v, installed: true } : v,
              ),
            });
          },
          'POST /api/media/tts/piper/preview': () =>
            new Response(new Uint8Array([0x52, 0x49, 0x46, 0x46]), {
              status: 200,
              headers: { 'Content-Type': 'audio/wav' },
            }),
          'POST /api/media/asset-1/voiceover': () =>
            jsonResponse({
              id: 'asset-1',
              draftId: 'd1',
              kind: 'video',
              status: 'ready',
              source: 'mux',
              altText: 'Reel',
              sizeBytes: 1024,
              selected: true,
              sortOrder: 0,
              createdAt: NOW,
              updatedAt: NOW,
            }),
        },
      });
      TestBed.inject(ApiClient).csrfToken.set('csrf-piper-token');

      const section = el.querySelector('section[aria-labelledby="piper-tts-heading"]')!;
      expect(section).not.toBeNull();
      const text = section.textContent ?? '';
      expect(text).toContain('Lokale deutsche KI-Stimme (Piper TTS)');
      expect(text).toContain('Installiert');
      expect(text).toContain('linux/amd64');
      expect(text).toContain('Thorsten (Hoch)');

      // Preview installed voice twice and verify previous object URL is revoked
      findButton(section as HTMLElement, 'Hörprobe').click();
      await settle(fixture);

      const previewReq = requests.find(
        (r) => r.method === 'POST' && r.url === '/api/media/tts/piper/preview',
      );
      expect(previewReq).toBeTruthy();
      expect((previewReq?.headers as Record<string, string>)['X-CSRF-Token']).toBe(
        'csrf-piper-token',
      );
      expect(JSON.parse(String(previewReq?.body))).toMatchObject({
        voiceId: 'de_DE-thorsten-high',
      });

      const audio = section.querySelector('audio') as HTMLAudioElement | null;
      expect(audio).not.toBeNull();
      expect(audio?.controls).toBe(true);
      expect(audio?.getAttribute('playsinline')).not.toBeNull();
      expect(audio?.getAttribute('src')).toBe('blob:piper-preview-1');

      findButton(section as HTMLElement, 'Hörprobe').click();
      await settle(fixture);
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:piper-preview-1');
      expect(section.querySelector('audio')?.getAttribute('src')).toBe('blob:piper-preview-2');

      // Select second voice and install it
      const voiceSelect = section.querySelector('#piper-voice-select') as HTMLSelectElement;
      voiceSelect.value = 'de_DE-eva_k-x_low';
      voiceSelect.dispatchEvent(new Event('change'));
      await settle(fixture);

      findButton(section as HTMLElement, 'Stimme installieren').click();
      await settle(fixture);
      const installReq = requests.find(
        (r) => r.method === 'POST' && r.url === '/api/media/tts/piper/install',
      );
      expect(installReq).toBeTruthy();
      expect(JSON.parse(String(installReq?.body))).toEqual({ voiceId: 'de_DE-eva_k-x_low' });
      expect(toast.success).toHaveBeenCalled();

      // Verify addMediaVoiceover API helper
      const api = TestBed.inject(Api);
      const muxed = await api.addMediaVoiceover('asset-1', {
        script: 'Hallo Welt',
        voiceId: 'de_DE-thorsten-high',
        provider: 'piper',
      });
      expect(muxed.id).toBe('asset-1');

      // Unmount revokes active preview URL
      fixture.destroy();
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:piper-preview-2');
      expect(createObjectURL).toHaveBeenCalledTimes(2);
    } finally {
      createObjectURL.mockRestore();
      revokeObjectURL.mockRestore();
    }
  });

  it('enforces Piper role guards and displays installing / not-installed badges', async () => {
    const ed = await setup({
      user: editor,
      piper: { ...samplePiperStatus, installed: false, installing: true },
    });
    const edSection = ed.el.querySelector('section[aria-labelledby="piper-tts-heading"]')!;
    expect(edSection.textContent).toContain('Installation läuft …');
    expect(edSection.textContent).not.toContain('Stimme installieren');
    expect(findButton(edSection as HTMLElement, 'Hörprobe').disabled).toBe(true);

    TestBed.resetTestingModule();
    const rev = await setup({
      user: reviewer,
      piper: { ...samplePiperStatus, installed: false, installing: false },
    });
    const revSection = rev.el.querySelector('section[aria-labelledby="piper-tts-heading"]')!;
    expect(revSection.textContent).toContain('Nicht installiert');
    expect(revSection.textContent).not.toContain('Stimme installieren');
    expect(revSection.textContent).not.toContain('Hörprobe');
  });

  it('renders Reel-Audio & Studio-Polish selector with voiceover_bed option and saves via PUT /api/media/settings', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'PUT /api/media/settings': (req) => {
          const body = JSON.parse(String(req.body)) as {
            version: number;
            config: MediaSettingsResponse['config'];
          };
          return jsonResponse({ version: body.version + 1, config: body.config });
        },
      },
    });

    const section = el.querySelector('section[aria-labelledby="reel-audio-heading"]')!;
    expect(section).not.toBeNull();
    const text = section.textContent ?? '';
    expect(text).toContain('Reel-Audio & Studio-Polish');
    expect(text).toContain('sprecher-synchrones Timing');
    expect(text).toContain('-14 LUFS');
    expect(text).toContain('IG-Safe-Zone');
    expect(text).toContain('sanft abgeducktes Musikbett');

    const select = section.querySelector('#media-ai-reel-audio-mode') as HTMLSelectElement;
    expect(select).not.toBeNull();
    expect(select.value).toBe('voiceover');
    const optionValues = [...select.options].map((o) => o.value);
    expect(optionValues).toEqual(['voiceover', 'voiceover_bed', 'silence', 'ambient']);
    const bedOpt = [...select.options].find((o) => o.value === 'voiceover_bed');
    expect(bedOpt?.textContent?.trim()).toBe('Voiceover + Musikbett (Sidechain-Ducking)');

    select.value = 'voiceover_bed';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(section.textContent).toContain('Sidechain-Ducking aktiv');

    findButton(section as HTMLElement, 'Reel-Audio-Standard speichern').click();
    await settle(fixture);

    const putReq = requests.find((r) => r.method === 'PUT' && r.url === '/api/media/settings');
    expect(putReq).toBeTruthy();
    const putBody = JSON.parse(String(putReq?.body)) as {
      version: number;
      config: MediaSettingsResponse['config'];
    };
    expect(putBody.version).toBe(3);
    expect(putBody.config.defaults.reelAudioMode).toBe('voiceover_bed');
    expect(toast.success).toHaveBeenCalledWith('Reel-Audio-Standard gespeichert');
  });

  it('keeps Reel-Audio-Standard selector read-only for non-ADMIN users', async () => {
    const { el } = await setup({
      user: editor,
      mediaSettings: {
        ...sampleMediaSettings,
        config: {
          ...sampleMediaSettings.config,
          defaults: {
            ...sampleMediaSettings.config.defaults,
            reelAudioMode: 'voiceover_bed',
          },
        },
      },
    });
    const section = el.querySelector('section[aria-labelledby="reel-audio-heading"]')!;
    const select = section.querySelector('#media-ai-reel-audio-mode') as HTMLSelectElement;
    expect(select.disabled).toBe(true);
    expect(select.value).toBe('voiceover_bed');
    expect(section.textContent).not.toContain('Reel-Audio-Standard speichern');
  });
});
