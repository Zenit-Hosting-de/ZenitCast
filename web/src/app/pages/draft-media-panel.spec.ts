import { Provider } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { MCPServerView, PlatformDraft } from '../core/models';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { DraftMediaPanel } from './draft-media-panel';

const NOW = '2026-12-07T09:00:00Z';

const SERVERS: MCPServerView[] = [
  {
    id: 'openart-1',
    name: 'OpenArt Studio',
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
    hasApiKey: true,
    toolMapping: {},
  },
  {
    id: 'eleven-1',
    name: 'ElevenLabs Voice',
    preset: 'elevenlabs',
    enabled: true,
    transport: 'stdio',
    endpoint: '',
    command: 'uvx',
    args: ['elevenlabs-mcp'],
    headers: {},
    env: {},
    capabilities: ['audio'],
    timeoutSeconds: 30,
    secretHeader: '',
    secretPrefix: '',
    secretEnvVar: 'ELEVENLABS_API_KEY',
    hasApiKey: true,
    toolMapping: {},
  },
  {
    id: 'disabled-srv',
    name: 'Inaktiver Provider',
    preset: 'custom',
    enabled: false,
    transport: 'http',
    endpoint: 'https://disabled.example/mcp',
    command: '',
    args: [],
    headers: {},
    env: {},
    capabilities: ['image'],
    timeoutSeconds: 30,
    secretHeader: '',
    secretPrefix: '',
    secretEnvVar: '',
    hasApiKey: false,
    toolMapping: {},
  },
];

function makeDraft(over: Partial<PlatformDraft> = {}): PlatformDraft {
  return {
    id: 'd1',
    postId: 'p1',
    platform: 'tiktok',
    variantNo: 1,
    adapter: 'claude',
    text: 'TikTok Post',
    hashtags: [],
    linkUrl: '',
    status: 'IN_REVIEW',
    version: 3,
    selected: true,
    warnings: [],
    createdAt: NOW,
    updatedAt: NOW,
    updatedBy: 'system',
    media: {
      aspectRatio: '9:16',
      prompts: {
        aspectRatio: '9:16',
        imagePrompt: 'Futuristisches Studio im Hochformat',
        videoPrompt: 'Kamerafahrt über das Studio, 9:16',
        voiceoverScript: 'Willkommen bei ZenitCast!',
      },
      assets: [
        {
          id: 'img-1',
          kind: 'image',
          mimeType: 'image/png',
          sizeBytes: 2048,
          url: '/api/media/assets/img-1',
          altText: 'Studio-Keyvisual',
          aspectRatio: '9:16',
          providerId: 'openart-1',
          status: 'ready',
        },
        {
          id: 'vid-1',
          kind: 'video',
          mimeType: 'video/mp4',
          sizeBytes: 3145728,
          url: '/api/media/assets/vid-1',
          altText: 'Kurzclip 9:16',
          aspectRatio: '9:16',
          providerId: 'openart-1',
          status: 'ready',
        },
        {
          id: 'aud-1',
          kind: 'audio',
          mimeType: 'audio/mpeg',
          sizeBytes: 524288,
          url: '/api/media/assets/aud-1',
          altText: 'Voiceover Deutsch',
          providerId: 'eleven-1',
          status: 'ready',
        },
      ],
      errors: [
        {
          kind: 'video',
          providerId: 'openart-1',
          message: 'Fallback verwendet: Timeout beim ersten Versuch',
          at: NOW,
        },
      ],
    },
    ...over,
  };
}

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function setup(
  draft = makeDraft(),
  options: {
    canEdit?: boolean;
    disabled?: boolean;
    routes?: Record<string, Responder>;
    confirm?: boolean;
    providers?: Provider[];
  } = {},
) {
  const toast = { show: vi.fn(), success: vi.fn(), error: vi.fn() };
  const zDialog = {
    open: vi.fn(() => ({ closed: of(undefined) })),
    confirm: vi.fn(() => of(options.confirm ?? true)),
  };
  const fake = fakeFetch({
    'GET /api/mcp/servers': () => jsonResponse(SERVERS),
    ...options.routes,
  });

  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
      { provide: ZDialog, useValue: zDialog },
      ...(options.providers ?? []),
    ],
  });

  const fixture = TestBed.createComponent(DraftMediaPanel);
  fixture.componentRef.setInput('draft', draft);
  fixture.componentRef.setInput('canEdit', options.canEdit ?? true);
  fixture.componentRef.setInput('disabled', options.disabled ?? false);

  const updated: PlatformDraft[] = [];
  fixture.componentInstance.draftUpdated.subscribe((d) => updated.push(d));

  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.replace(/\s+/g, ' ').trim().includes(label),
    );

  return { fixture, el, button, requests: fake.requests, toast, zDialog, updated };
}

describe('DraftMediaPanel', () => {
  it('renders image, 9:16 video, audio player, sizes and non-fatal media errors', async () => {
    const { el } = await setup();

    const img = el.querySelector('img') as HTMLImageElement;
    expect(img).toBeTruthy();
    expect(img.getAttribute('src')).toBe('/api/media/assets/img-1');
    expect(img.getAttribute('alt')).toBe('Studio-Keyvisual');

    const video = el.querySelector('video') as HTMLVideoElement;
    expect(video).toBeTruthy();
    expect(video.hasAttribute('controls')).toBe(true);
    expect(video.getAttribute('src')).toBe('/api/media/assets/vid-1');
    expect(video.closest('.app-media-frame')?.classList.contains('app-media-frame--9-16')).toBe(
      true,
    );

    const audio = el.querySelector('audio') as HTMLAudioElement;
    expect(audio).toBeTruthy();
    expect(audio.hasAttribute('controls')).toBe(true);
    expect(audio.getAttribute('src')).toBe('/api/media/assets/aud-1');

    expect(el.textContent).toContain('2\u00a0KB');
    expect(el.textContent).toContain('3\u00a0MB');
    expect(el.textContent).toContain('Fallback verwendet: Timeout beim ersten Versuch');
  });

  it('edits aspect ratio and prompts and saves them via PATCH', async () => {
    const returned = makeDraft({ version: 4 });
    const { fixture, el, button, requests, toast, updated } = await setup(makeDraft(), {
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse(returned) },
    });

    const ratioSelect = el.querySelector('#media-aspect-ratio') as HTMLSelectElement;
    ratioSelect.value = '16:9';
    ratioSelect.dispatchEvent(new Event('change'));

    const imgPrompt = el.querySelector('#media-image-prompt') as HTMLTextAreaElement;
    imgPrompt.value = 'Neuer Querformat-Prompt';
    imgPrompt.dispatchEvent(new Event('input'));

    await settle(fixture);
    const saveBtn = button('Medien-Prompts speichern')!;
    expect(saveBtn.disabled).toBe(false);
    saveBtn.click();
    await settle(fixture);

    const patch = requests.find((r) => r.method === 'PATCH' && r.url === '/api/drafts/d1');
    expect(patch).toBeTruthy();
    expect(JSON.parse(String(patch!.body))).toEqual({
      version: 3,
      media: expect.objectContaining({
        aspectRatio: '16:9',
        prompts: expect.objectContaining({
          aspectRatio: '16:9',
          imagePrompt: 'Neuer Querformat-Prompt',
        }),
      }),
    });
    expect(toast.success).toHaveBeenCalledWith('Medien-Prompts gespeichert');
    expect(updated).toEqual([returned]);
  });

  it('regenerates media with selected enabled MCP provider and edited prompt', async () => {
    const returned = makeDraft({ version: 4 });
    const { fixture, el, button, requests, toast, updated } = await setup(makeDraft(), {
      routes: { 'POST /api/drafts/d1/media/regenerate': () => jsonResponse(returned) },
    });

    const imageProviderSelect = el.querySelector('#media-provider-image') as HTMLSelectElement;
    expect(imageProviderSelect).toBeTruthy();
    // Disabled provider is not offered
    expect([...imageProviderSelect.options].some((o) => o.value === 'disabled-srv')).toBe(false);

    imageProviderSelect.value = 'openart-1';
    imageProviderSelect.dispatchEvent(new Event('change'));
    await settle(fixture);

    button('Bild neu generieren')!.click();
    await settle(fixture);

    const post = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/regenerate',
    );
    expect(JSON.parse(String(post!.body))).toEqual({
      kind: 'image',
      prompt: 'Futuristisches Studio im Hochformat',
      aspectRatio: '9:16',
      providerId: 'openart-1',
      version: 3,
    });
    expect(toast.success).toHaveBeenCalledWith('Bild wurde neu generiert');
    expect(updated).toEqual([returned]);
  });

  it('regenerates an existing asset by passing replaceAssetId', async () => {
    const returned = makeDraft({ version: 4 });
    const { fixture, el, requests } = await setup(makeDraft(), {
      routes: { 'POST /api/drafts/d1/media/regenerate': () => jsonResponse(returned) },
    });

    const card = el.querySelector('[data-testid="media-asset-vid-1"]')!;
    const regenBtn = [...card.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Neu generieren'),
    )!;
    regenBtn.click();
    await settle(fixture);

    const post = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/regenerate',
    );
    expect(JSON.parse(String(post!.body))).toEqual({
      kind: 'video',
      prompt: 'Kamerafahrt über das Studio, 9:16',
      aspectRatio: '9:16',
      replaceAssetId: 'vid-1',
      version: 3,
    });
  });

  it('uploads a new file and replaces an existing asset via multipart upload', async () => {
    const returned = makeDraft({ version: 4 });
    const { fixture, el, requests, toast, updated } = await setup(makeDraft(), {
      routes: { 'POST /api/drafts/d1/media/upload': () => jsonResponse(returned) },
    });

    const newFile = new File(['abc'], 'custom.png', { type: 'image/png' });
    const newInput = el.querySelector('input[aria-label="Mediendatei hochladen"]') as HTMLInputElement;
    Object.defineProperty(newInput, 'files', { value: [newFile], configurable: true });
    newInput.dispatchEvent(new Event('change'));
    await settle(fixture);

    const replaceFile = new File(['xyz'], 'replacement.mp4', { type: 'video/mp4' });
    const replaceInput = el.querySelector(
      'input[aria-label="Datei zum Austauschen für vid-1"]',
    ) as HTMLInputElement;
    Object.defineProperty(replaceInput, 'files', { value: [replaceFile], configurable: true });
    replaceInput.dispatchEvent(new Event('change'));
    await settle(fixture);

    const uploads = requests.filter(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/upload',
    );
    expect(uploads.length).toBe(2);
    expect((uploads[0].body as FormData).get('kind')).toBe('image');
    expect((uploads[0].body as FormData).get('replaceAssetId')).toBeNull();
    expect((uploads[1].body as FormData).get('kind')).toBe('video');
    expect((uploads[1].body as FormData).get('replaceAssetId')).toBe('vid-1');
    expect(toast.success).toHaveBeenCalledWith('Medium ausgetauscht');
    expect(updated.length).toBe(2);
  });

  it('asks confirmation before deleting an asset on an approved draft', async () => {
    const approved = makeDraft({ status: 'APPROVED', version: 5 });
    const { fixture, el, requests, zDialog } = await setup(approved, {
      confirm: false,
      routes: { 'DELETE /api/drafts/d1/media/img-1': () => jsonResponse(approved) },
    });

    const card = el.querySelector('[data-testid="media-asset-img-1"]')!;
    const delBtn = [...card.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Entfernen'),
    )!;
    delBtn.click();
    await settle(fixture);

    expect(zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({ title: 'Freigabe aufheben?', danger: true }),
    );
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false);
  });

  it('deletes an asset after confirmation and emits the updated draft', async () => {
    const approved = makeDraft({ status: 'SCHEDULED', version: 5 });
    const returned = makeDraft({ status: 'IN_REVIEW', version: 6 });
    const { fixture, el, requests, toast, updated, zDialog } = await setup(approved, {
      confirm: true,
      routes: { 'DELETE /api/drafts/d1/media/img-1': () => jsonResponse(returned) },
    });

    const card = el.querySelector('[data-testid="media-asset-img-1"]')!;
    const delBtn = [...card.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Entfernen'),
    )!;
    delBtn.click();
    await settle(fixture);

    expect(zDialog.confirm).toHaveBeenCalled();
    const del = requests.find(
      (r) => r.method === 'DELETE' && r.url === '/api/drafts/d1/media/img-1?version=5',
    );
    expect(del).toBeTruthy();
    expect(toast.success).toHaveBeenCalledWith('Medium entfernt');
    expect(updated).toEqual([returned]);
  });

  it('renders read-only without mutation buttons when canEdit is false', async () => {
    const { el, button } = await setup(makeDraft(), { canEdit: false });

    expect(el.querySelector('img')).toBeTruthy();
    expect(el.querySelector('video')).toBeTruthy();
    expect(el.querySelector('audio')).toBeTruthy();
    expect((el.querySelector('#media-aspect-ratio') as HTMLSelectElement).disabled).toBe(true);
    expect((el.querySelector('#media-image-prompt') as HTMLTextAreaElement).readOnly).toBe(true);
    expect(button('Medien-Prompts speichern')).toBeUndefined();
    expect(button('Bild neu generieren')).toBeUndefined();
    expect(button('Datei hochladen')).toBeUndefined();
    expect(button('Entfernen')).toBeUndefined();
  });

  it('disables mutations when disabled is true due to unsaved text changes', async () => {
    const { el, button } = await setup(makeDraft(), { disabled: true });

    expect(el.textContent).toContain('Textänderungen noch nicht gespeichert');
    expect(button('Bild neu generieren')!.disabled).toBe(true);
    expect(button('Datei hochladen')!.disabled).toBe(true);
  });

  it('reloads via draftUpdated on stale 409 error during media mutation', async () => {
    const d = makeDraft();
    const { fixture, button, toast, updated } = await setup(d, {
      routes: {
        'POST /api/drafts/d1/media/regenerate': () =>
          jsonResponse({ error: { code: 'version_conflict', message: 'Veraltet' } }, 409),
      },
    });

    button('Bild neu generieren')!.click();
    await settle(fixture);

    expect(toast.error).toHaveBeenCalledWith(
      expect.stringContaining('Der Entwurf wurde inzwischen geändert.'),
    );
    expect(updated).toEqual([d]);
  });
});
