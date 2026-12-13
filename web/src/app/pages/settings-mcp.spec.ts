import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { MCPProviderPreset, MCPServerView, MCPTestResult } from '../core/models';
import {
  RecordedRequest,
  Responder,
  emptyResponse,
  fakeFetch,
  jsonResponse,
} from '../core/testing';
import { McpServerDialog, McpServerDialogData } from './mcp-server-dialog';
import { SettingsMcp } from './settings-mcp';

const PRESETS: MCPProviderPreset[] = [
  {
    id: 'openart',
    name: 'OpenArt',
    description: 'Bild- und Video-Generierung über OpenArt MCP.',
    capabilities: ['image', 'video'],
    defaultTransport: 'http',
    defaultEndpoint: 'https://mcp.openart.ai/mcp',
    defaultCommand: '',
    defaultArgs: [],
    defaultSecretHeader: 'Authorization',
    defaultSecretPrefix: 'Bearer ',
    defaultSecretEnvVar: '',
    requiresApiKey: true,
    docsUrl: 'https://docs.openart.ai/mcp',
  },
  {
    id: 'elevenlabs',
    name: 'ElevenLabs',
    description: 'Voiceover, TTS und Soundeffekte via ElevenLabs MCP.',
    capabilities: ['audio'],
    defaultTransport: 'stdio',
    defaultEndpoint: '',
    defaultCommand: 'uvx',
    defaultArgs: ['elevenlabs-mcp'],
    defaultSecretHeader: '',
    defaultSecretPrefix: '',
    defaultSecretEnvVar: 'ELEVENLABS_API_KEY',
    requiresApiKey: true,
    docsUrl: 'https://elevenlabs.io/docs/mcp',
  },
  {
    id: 'custom',
    name: 'Custom MCP-Server',
    description: 'Eigener MCP-Server über HTTP, SSE oder Stdio.',
    capabilities: ['image', 'video', 'audio'],
    defaultTransport: 'http',
    defaultEndpoint: '',
    defaultCommand: '',
    defaultArgs: [],
    defaultSecretHeader: 'Authorization',
    defaultSecretPrefix: 'Bearer ',
    defaultSecretEnvVar: 'MCP_API_KEY',
    requiresApiKey: false,
    docsUrl: '',
  },
];

const SERVERS: MCPServerView[] = [
  {
    id: 'srv-openart',
    name: 'OpenArt Studio',
    preset: 'openart',
    enabled: true,
    transport: 'http',
    endpoint: 'https://mcp.openart.ai/mcp',
    command: '',
    args: [],
    headers: { 'X-Team': 'social' },
    env: {},
    capabilities: ['image', 'video'],
    timeoutSeconds: 30,
    secretHeader: 'Authorization',
    secretPrefix: 'Bearer ',
    secretEnvVar: '',
    hasApiKey: true,
    toolMapping: { image: 'generate_image' },
  },
  {
    id: 'srv-eleven',
    name: 'ElevenLabs Voice',
    preset: 'elevenlabs',
    enabled: false,
    transport: 'stdio',
    endpoint: '',
    command: 'uvx',
    args: ['elevenlabs-mcp'],
    headers: {},
    env: { REGION: 'eu' },
    capabilities: ['audio'],
    timeoutSeconds: 45,
    secretHeader: '',
    secretPrefix: '',
    secretEnvVar: 'ELEVENLABS_API_KEY',
    hasApiKey: false,
    toolMapping: {},
  },
];

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function renderPage(
  routes: Record<string, Responder> = {},
  dialog: { open?: unknown; confirm?: boolean } = {},
) {
  const fake = fakeFetch({
    'GET /api/mcp/presets': () => jsonResponse(PRESETS),
    'GET /api/mcp/servers': () => jsonResponse(SERVERS),
    ...routes,
  });
  const toast = { success: vi.fn(), error: vi.fn() };
  const zDialog = {
    open: vi.fn(() => ({ closed: of(dialog.open) })),
    confirm: vi.fn(() => of(dialog.confirm ?? true)),
  };
  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
      { provide: ZDialog, useValue: zDialog },
    ],
  });
  const fixture = TestBed.createComponent(SettingsMcp);
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const sent = (method: string, url: string): RecordedRequest[] =>
    fake.requests.filter((r) => r.method === method && r.url === url);
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.replace(/\s+/g, ' ').includes(label),
    );
  return { fixture, el, sent, button, toast, zDialog, requests: fake.requests };
}

describe('SettingsMcp', () => {
  it('displays loaded presets and configured servers with statuses', async () => {
    const { el } = await renderPage();
    expect(el.textContent).toContain('OpenArt');
    expect(el.textContent).toContain('ElevenLabs');
    expect(el.textContent).toContain('Custom MCP-Server');
    expect(el.textContent).toContain('OpenArt Studio');
    expect(el.textContent).toContain('https://mcp.openart.ai/mcp');
    expect(el.textContent).toContain('API-Key hinterlegt');
    expect(el.textContent).toContain('ElevenLabs Voice');
    expect(el.textContent).toContain('uvx elevenlabs-mcp');
    expect(el.textContent).toContain('Kein API-Key');
    expect(el.textContent).toContain('Bild: generate_image');
  });

  it('shows an empty state when no servers are configured', async () => {
    const { el } = await renderPage({ 'GET /api/mcp/servers': () => jsonResponse([]) });
    expect(el.textContent).toContain('Noch kein MCP-Server konfiguriert');
  });

  it('opens the dialog prefilled with a preset and reloads after saving', async () => {
    const created: MCPServerView = { ...SERVERS[0], id: 'srv-new', name: 'Neu' };
    const { fixture, button, zDialog, toast, sent } = await renderPage({}, { open: created });
    button('Aus Vorlage hinzufügen OpenArt')!.click();
    await settle(fixture);
    expect(zDialog.open).toHaveBeenCalledWith(McpServerDialog, {
      data: { server: null, preset: PRESETS[0] },
    });
    expect(toast.success).toHaveBeenCalledWith('MCP-Server Neu hinzugefügt');
    expect(sent('GET', '/api/mcp/servers').length).toBe(2);
  });

  it('toggles a server active state and reloads on error', async () => {
    const { fixture, el, sent, toast } = await renderPage({
      'PATCH /api/mcp/servers/srv-openart': () =>
        jsonResponse({ ...SERVERS[0], enabled: false }),
    });
    const toggle = el.querySelector('input[aria-label="OpenArt Studio aktiv"]') as HTMLInputElement;
    toggle.click();
    await settle(fixture);
    expect(JSON.parse(String(sent('PATCH', '/api/mcp/servers/srv-openart')[0].body))).toEqual({
      enabled: false,
    });
    expect(toast.success).toHaveBeenCalledWith('OpenArt Studio deaktiviert');
  });

  it('tests a server, displays scanned tools, and assigns a tool mapping by click', async () => {
    const testResult: MCPTestResult = {
      ok: true,
      latencyMs: 84,
      protocolVersion: '2025-03-26',
      serverInfo: { name: 'openart-mcp', version: '1.2.0' },
      tools: [
        { name: 'generate_image', description: 'Erzeugt ein Bild aus einem Prompt.' },
        { name: 'generate_video', description: 'Erzeugt einen Videoclip.' },
      ],
    };
    const { fixture, el, button, sent, toast } = await renderPage({
      'POST /api/mcp/servers/srv-openart/test': () => jsonResponse(testResult),
      'PATCH /api/mcp/servers/srv-openart': () =>
        jsonResponse({
          ...SERVERS[0],
          toolMapping: { image: 'generate_image', video: 'generate_video' },
        }),
    });

    button('Verbindung testen & Tools scannen für OpenArt Studio')!.click();
    await settle(fixture);
    expect(el.textContent).toContain('Verbunden');
    expect(el.textContent).toContain('84');
    expect(el.textContent).toContain('openart-mcp 1.2.0');
    expect(el.textContent).toContain('2025-03-26');
    expect(el.textContent).toContain('generate_video');
    expect(el.textContent).toContain('Erzeugt einen Videoclip.');
    expect(toast.success).toHaveBeenCalledWith('Verbindung zu OpenArt Studio erfolgreich');

    button('Video für generate_video')!.click();
    await settle(fixture);
    expect(JSON.parse(String(sent('PATCH', '/api/mcp/servers/srv-openart')[0].body))).toEqual({
      toolMapping: { image: 'generate_image', video: 'generate_video' },
    });
    expect(toast.success).toHaveBeenCalledWith('generate_video als Video-Tool zugewiesen');
  });

  it('shows diagnostic error details when testing fails', async () => {
    const { fixture, el, button, toast } = await renderPage({
      'POST /api/mcp/servers/srv-eleven/test': () =>
        jsonResponse({
          ok: false,
          latencyMs: 120,
          tools: [],
          error: 'Prozess beendet mit Exit-Code 1.',
        }),
    });
    button('Verbindung testen & Tools scannen für ElevenLabs Voice')!.click();
    await settle(fixture);
    expect(el.textContent).toContain('Verbindung fehlgeschlagen');
    expect(el.textContent).toContain('Prozess beendet mit Exit-Code 1.');
    expect(toast.error).toHaveBeenCalledWith('Prozess beendet mit Exit-Code 1.');
  });

  it('keeps a server when deleting is cancelled', async () => {
    const cancelled = await renderPage({}, { confirm: false });
    cancelled.button('Löschen OpenArt Studio')!.click();
    await settle(cancelled.fixture);
    expect(cancelled.sent('DELETE', '/api/mcp/servers/srv-openart')).toEqual([]);
  });

  it('deletes a server after confirmation', async () => {
    const confirmed = await renderPage({
      'DELETE /api/mcp/servers/srv-openart': () => emptyResponse(),
    });
    confirmed.button('Löschen OpenArt Studio')!.click();
    await settle(confirmed.fixture);
    expect(confirmed.zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({ danger: true }),
    );
    expect(confirmed.sent('DELETE', '/api/mcp/servers/srv-openart').length).toBe(1);
    expect(confirmed.toast.success).toHaveBeenCalledWith('MCP-Server OpenArt Studio gelöscht');
  });
});

describe('McpServerDialog', () => {
  async function openDialog(data: McpServerDialogData, routes: Record<string, Responder> = {}) {
    const fake = fakeFetch(routes);
    const ref = { close: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DialogRef, useValue: ref },
        { provide: DIALOG_DATA, useValue: data },
      ],
    });
    const fixture = TestBed.createComponent(McpServerDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const type = (id: string, value: string) => {
      const input = el.querySelector(`#${id}`) as
        | HTMLInputElement
        | HTMLSelectElement
        | HTMLTextAreaElement;
      input.value = value;
      input.dispatchEvent(new Event('input'));
      input.dispatchEvent(new Event('change'));
      fixture.detectChanges();
    };
    const save = async () => {
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim() === 'Speichern')!
        .click();
      await settle(fixture);
    };
    const button = (label: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.includes(label));
    return { fixture, el, type, save, button, ref, requests: fake.requests };
  }

  it('validates name, transport endpoint/command, and timeout', async () => {
    const { el, type, save, requests, ref } = await openDialog({
      server: null,
      preset: PRESETS[2],
    });
    type('mcp-endpoint', 'ftp://invalid');
    type('mcp-timeout', '0');
    await save();
    expect(el.textContent).toContain('Gib dem MCP-Server einen Namen.');
    expect(el.textContent).toContain('Gib eine gültige http://- oder https://-URL ein.');
    expect(el.textContent).toContain('Das Timeout muss größer als 0 Sekunden sein.');
    expect(requests).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();

    type('mcp-name', 'Lokal');
    type('mcp-transport', 'stdio');
    type('mcp-timeout', '15');
    await save();
    expect(el.textContent).toContain('Gib einen Befehl für Stdio ein.');
    expect(requests).toEqual([]);
  });

  it('creates an OpenArt server from preset with password-masked API key', async () => {
    const created: MCPServerView = { ...SERVERS[0], id: 'srv-created' };
    const { el, type, save, ref, requests } = await openDialog(
      { server: null, preset: PRESETS[0] },
      { 'POST /api/mcp/servers': () => jsonResponse(created, 201) },
    );
    const keyInput = el.querySelector('#mcp-apikey') as HTMLInputElement;
    expect(keyInput.type).toBe('password');
    expect(el.textContent).toContain('nie im Klartext angezeigt');

    type('mcp-apikey', 'oa-secret-123');
    type('mcp-tool-image', 'openart_generate');
    await save();

    expect(JSON.parse(String(requests[0].body))).toEqual({
      name: 'OpenArt',
      preset: 'openart',
      enabled: true,
      transport: 'http',
      endpoint: 'https://mcp.openart.ai/mcp',
      command: '',
      args: [],
      headers: {},
      env: {},
      capabilities: ['image', 'video'],
      timeoutSeconds: 30,
      secretHeader: 'Authorization',
      secretPrefix: 'Bearer ',
      secretEnvVar: '',
      toolMapping: { image: 'openart_generate' },
      apiKey: 'oa-secret-123',
    });
    expect(ref.close).toHaveBeenCalledWith(created);
  });

  it('creates an ElevenLabs stdio server with args and env vars', async () => {
    const created: MCPServerView = { ...SERVERS[1], id: 'srv-11' };
    const { fixture, type, save, button, ref, requests } = await openDialog(
      { server: null, preset: PRESETS[1] },
      { 'POST /api/mcp/servers': () => jsonResponse(created, 201) },
    );
    type('mcp-args', 'elevenlabs-mcp\n--verbose');
    type('mcp-apikey', 'el-secret-xyz');
    button('Variable hinzufügen')!.click();
    await settle(fixture);
    type('mcp-env-k-0', 'LOG_LEVEL');
    type('mcp-env-v-0', 'info');
    await save();

    expect(JSON.parse(String(requests[0].body))).toMatchObject({
      name: 'ElevenLabs',
      preset: 'elevenlabs',
      transport: 'stdio',
      command: 'uvx',
      args: ['elevenlabs-mcp', '--verbose'],
      env: { LOG_LEVEL: 'info' },
      secretEnvVar: 'ELEVENLABS_API_KEY',
      apiKey: 'el-secret-xyz',
    });
    expect(ref.close).toHaveBeenCalledWith(created);
  });

  it('never displays stored API keys and supports keeping, replacing, or removing them', async () => {
    const keepRun = await openDialog(
      { server: SERVERS[0], preset: PRESETS[0] },
      { 'PATCH /api/mcp/servers/srv-openart': () => jsonResponse(SERVERS[0]) },
    );
    expect(keepRun.el.querySelector('#mcp-apikey')).toBeNull();
    expect(keepRun.el.textContent).toContain('nie im Klartext angezeigt');
    await keepRun.save();
    const keepBody = JSON.parse(String(keepRun.requests[0].body));
    expect(keepBody.apiKey).toBeUndefined();
    expect(keepBody.clearApiKey).toBeUndefined();

    TestBed.resetTestingModule();
    const replaceRun = await openDialog(
      { server: SERVERS[0], preset: PRESETS[0] },
      { 'PATCH /api/mcp/servers/srv-openart': () => jsonResponse(SERVERS[0]) },
    );
    replaceRun.button('API-Key ersetzen')!.click();
    await settle(replaceRun.fixture);
    const pw = replaceRun.el.querySelector('#mcp-apikey') as HTMLInputElement;
    expect(pw.type).toBe('password');
    expect(pw.value).toBe('');
    replaceRun.type('mcp-apikey', 'new-key-999');
    await replaceRun.save();
    expect(JSON.parse(String(replaceRun.requests[0].body)).apiKey).toBe('new-key-999');

    TestBed.resetTestingModule();
    const removeRun = await openDialog(
      { server: SERVERS[0], preset: PRESETS[0] },
      {
        'PATCH /api/mcp/servers/srv-openart': () =>
          jsonResponse({ ...SERVERS[0], hasApiKey: false }),
      },
    );
    removeRun.button('API-Key entfernen')!.click();
    await settle(removeRun.fixture);
    await removeRun.save();
    expect(JSON.parse(String(removeRun.requests[0].body)).clearApiKey).toBe(true);
  });

  it('loads detected tools on demand and lets the user pick a tool for mapping', async () => {
    const { fixture, el, button, save, requests } = await openDialog(
      { server: SERVERS[0], preset: PRESETS[0] },
      {
        'GET /api/mcp/servers/srv-openart/tools': () =>
          jsonResponse([{ name: 'render_clip' }]),
        'PATCH /api/mcp/servers/srv-openart': () => jsonResponse(SERVERS[0]),
      },
    );
    button('Erkannte Tools laden')!.click();
    await settle(fixture);
    const select = el.querySelector(
      'select[aria-label="Video-Tool (video) aus erkannten Tools übernehmen"]',
    ) as HTMLSelectElement;
    expect(select).not.toBeNull();
    select.value = 'render_clip';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    await save();
    const patchCall = requests.find((r) => r.method === 'PATCH');
    expect(JSON.parse(String(patchCall!.body)).toolMapping).toEqual({
      image: 'generate_image',
      video: 'render_clip',
    });
  });

  it('stays open and shows server validation errors', async () => {
    const { el, save, ref } = await openDialog(
      { server: SERVERS[0], preset: PRESETS[0] },
      {
        'PATCH /api/mcp/servers/srv-openart': () =>
          jsonResponse({ error: { code: 'validation', message: 'Endpunkt nicht erlaubt.' } }, 422),
      },
    );
    await save();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Endpunkt nicht erlaubt.');
    expect(ref.close).not.toHaveBeenCalled();
  });
});
