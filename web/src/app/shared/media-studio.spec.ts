import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { GoogleOAuthStatus, MediaAsset, MediaCapabilities, User } from '../core/models';
import { Session } from '../core/session';
import { Responder, emptyResponse, fakeFetch, jsonResponse } from '../core/testing';
import { MediaStudio, deriveAltFromPrompt, formatAspectRatio } from './media-studio';
import { countVoiceoverWords } from './media-voiceover-panel';

const NOW = '2026-12-18T12:00:00Z';

const editor: User = {
  id: 'u-editor',
  username: 'eva',
  displayName: 'Eva Editor',
  role: 'EDITOR',
  active: true,
  createdAt: NOW,
};

const reviewer: User = {
  id: 'u-rev',
  username: 'ron',
  displayName: 'Ron Reviewer',
  role: 'REVIEWER',
  active: true,
  createdAt: NOW,
};

const baseCaps: MediaCapabilities = {
  ffmpegAvailable: false,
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
      id: 'gemini',
      displayName: 'Google Veo',
      enabled: true,
      configured: true,
      kinds: ['image', 'video'],
      models: ['veo-3'],
      aspectRatios: ['16:9', '9:16'],
      maxDurationSeconds: 8,
      supportsImageToVideo: true,
      supportsVoices: false,
      allowPrivate: false,
    },
  ],
  mcpServers: [
    {
      id: 'mcp-art',
      name: 'Art MCP',
      enabled: true,
      transport: 'http',
      configured: true,
      healthy: true,
      message: 'OK',
      probedAt: NOW,
      tools: [
        {
          name: 'render_poster',
          description: 'Creates a poster',
          kind: 'image',
          allowed: true,
        },
      ],
      allowedTools: ['render_poster'],
      allowPrivate: false,
    },
  ],
};

function readyImage(over: Partial<MediaAsset> = {}): MediaAsset {
  return {
    id: 'img-1',
    draftId: 'd1',
    kind: 'image',
    status: 'ready',
    source: 'ai',
    provider: 'openai',
    model: 'gpt-image-2.6-sunburst',
    altText: 'Original Alt',
    sizeBytes: 2048,
    width: 1024,
    height: 1024,
    selected: true,
    sortOrder: 0,
    createdAt: NOW,
    updatedAt: NOW,
    ...over,
  };
}

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

const defaultGoogleStatus: GoogleOAuthStatus = {
  connected: true,
  email: 'flow@example.org',
  displayName: 'Zenit Flow',
  authMode: 'oauth',
  clientConfigured: true,
  redirectUri: 'https://cast.example.org/api/media/google/oauth/callback',
  models: {
    image: [
      'gemini-nano-banana-3',
      'gemini-3-pro-image',
      'gemini-3.1-flash-image',
      'gemini-nano-banana-2.1',
    ],
    video: [
      'veo-3.1-generate-preview',
      'veo-3.1-fast-generate-preview',
      'veo-3.1-lite-generate-preview',
      'gemini-omni-1.2-flash',
    ],
  },
};

async function setup(
  options: {
    caps?: MediaCapabilities;
    google?: GoogleOAuthStatus;
    items?: MediaAsset[];
    user?: User;
    routes?: Record<string, Responder>;
    confirm?: boolean;
  } = {},
) {
  const items = options.items ?? [readyImage()];
  const fake = fakeFetch({
    'GET /api/media/capabilities': () => jsonResponse(options.caps ?? baseCaps),
    'GET /api/media/google/oauth/status': () => jsonResponse(options.google ?? defaultGoogleStatus),
    'GET /api/drafts/d1/media': () => jsonResponse({ items }),
    'GET /api/media/providers/openai/voices': () =>
      jsonResponse({
        voices: [{ id: 'alloy', name: 'Alloy', language: 'de-DE' }],
      }),
    ...options.routes,
  });

  const dialog = { confirm: vi.fn(() => of(options.confirm ?? true)) };
  const toast = { success: vi.fn(), error: vi.fn(), info: vi.fn(), show: vi.fn() };

  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZDialog, useValue: dialog },
      { provide: ZToast, useValue: toast },
    ],
  });
  TestBed.inject(Session).user.set(options.user ?? editor);
  const fixture = TestBed.createComponent(MediaStudio);
  fixture.componentRef.setInput('draftId', 'd1');
  await settle(fixture);
  return {
    fixture,
    el: fixture.nativeElement as HTMLElement,
    requests: fake.requests,
    dialog,
    toast,
  };
}

function findButton(el: HTMLElement, text: string): HTMLButtonElement {
  const btn = [...el.querySelectorAll('button')].find((b) => b.textContent?.trim().includes(text));
  if (!btn) {
    throw new Error(`Button not found: ${text}`);
  }
  return btn;
}

describe('MediaStudio', () => {
  it('lists grouped direct providers and MCP tools and switches modes', async () => {
    const { fixture, el } = await setup();
    const targetSelect = el.querySelector('#ms-target') as HTMLSelectElement;
    const labels = [...targetSelect.querySelectorAll('optgroup')].map((g) => g.label);
    expect(labels).toContain('Direkt-Provider');
    expect(labels).toContain('MCP-Server-Tools');
    expect(targetSelect.textContent).toContain('OpenAI Media');
    expect(targetSelect.textContent).toContain('Art MCP: render_poster (MCP)');

    // Switch to Video tab
    const videoTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Video'),
    ) as HTMLButtonElement;
    videoTab.click();
    await settle(fixture);
    expect(targetSelect.textContent).toContain('Google Veo');
    expect(targetSelect.textContent).not.toContain('OpenAI Media');

    // Switch to optional Audio tab
    const audioTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Audio (optional)'),
    ) as HTMLButtonElement;
    audioTab.click();
    await settle(fixture);
    expect(el.textContent).toContain('Audio ist vollständig optional');
    expect(targetSelect.textContent).toContain('OpenAI Media');
  });

  it('requests prompt suggestions from draft and populates fields', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/drafts/d1/media/prompt': () =>
          jsonResponse({
            prompt: 'Minimalistisches Studiofoto eines Servers',
            negativePrompt: 'Wasserzeichen',
            altText: 'Helles Studiofoto eines Servers',
            aspectRatio: '16:9',
          }),
      },
    });
    findButton(el, 'Prompt & Alt-Text aus Entwurf vorschlagen').click();
    await settle(fixture);

    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/prompt'),
    ).toBe(true);
    expect((el.querySelector('#ms-prompt') as HTMLTextAreaElement).value).toBe(
      'Minimalistisches Studiofoto eines Servers',
    );
    expect((el.querySelector('#ms-negative') as HTMLInputElement).value).toBe('Wasserzeichen');
    expect((el.querySelector('#ms-alt') as HTMLInputElement).value).toBe(
      'Helles Studiofoto eines Servers',
    );
  });

  it('hands off a ready image to Video mode (Image-to-Video)', async () => {
    const { fixture, el } = await setup();
    findButton(el, 'Aus Bild animieren (Image-to-Video)').click();
    await settle(fixture);

    expect(el.textContent).toContain('Ausgangsbild:');
    expect(el.textContent).toContain('Original Alt');
    const sourceSelect = el.querySelector('#ms-source-asset') as HTMLSelectElement;
    expect(sourceSelect.value).toBe('img-1');
  });

  it('keeps optional audio collapsed by default and disables mux when ffmpeg is missing', async () => {
    const { fixture, el } = await setup({
      caps: { ...baseCaps, ffmpegAvailable: false },
    });
    // Switch to Video tab
    const videoTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Video'),
    ) as HTMLButtonElement;
    videoTab.click();
    await settle(fixture);

    const details = el.querySelector('details') as HTMLDetailsElement;
    expect(details.open).toBe(false);
    expect(details.textContent).toContain('Deaktiviert (optional)');

    // Open disclosure and enable audio
    details.querySelector('summary')?.click();
    await settle(fixture);
    const toggles = [
      ...details.querySelectorAll('z-toggle button, z-toggle input, button[role="switch"]'),
    ];
    (toggles[0] as HTMLElement).click();
    await settle(fixture);

    expect(el.textContent).toContain('ffmpeg ist auf dem Server nicht verfügbar');
    const muxSwitch = [
      ...details.querySelectorAll('button[role="switch"], input[type="checkbox"]'),
    ].at(-1) as HTMLButtonElement | HTMLInputElement;
    expect(muxSwitch.disabled).toBe(true);
  });

  it('saves inline alt-text changes and deletes with confirmation', async () => {
    const { fixture, el, requests, dialog } = await setup({
      routes: {
        'PATCH /api/media/img-1': () => jsonResponse(readyImage({ altText: 'Neuer Alt-Text' })),
        'DELETE /api/media/img-1': () => emptyResponse(204),
      },
    });
    const altInput = el.querySelector('#ms-alt-img-1') as HTMLInputElement;
    altInput.value = 'Neuer Alt-Text';
    altInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Alt-Text speichern').click();
    await settle(fixture);
    const patchReq = requests.find((r) => r.method === 'PATCH' && r.url === '/api/media/img-1');
    expect(JSON.parse(String(patchReq?.body))).toEqual({ altText: 'Neuer Alt-Text' });

    findButton(el, 'Löschen').click();
    await settle(fixture);
    expect(dialog.confirm).toHaveBeenCalled();
    expect(requests.some((r) => r.method === 'DELETE' && r.url === '/api/media/img-1')).toBe(true);
  });

  it('enforces REVIEWER read-only mode (no generate/upload/edit/delete controls)', async () => {
    const { el } = await setup({ user: reviewer });
    expect(el.textContent).toContain('Original Alt');
    expect(el.querySelector('#ms-prompt')).toBeNull();
    expect(el.querySelector('#ms-alt-img-1')).toBeNull();
    expect(el.textContent).not.toContain('Bild erzeugen');
    expect(el.textContent).not.toContain('Löschen');
  });

  it('prevents duplicate generate submissions while busy', async () => {
    let resolveGen!: (r: Response) => void;
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/drafts/d1/media/generate': () =>
          new Promise<Response>((resolve) => {
            resolveGen = resolve;
          }),
      },
    });
    const promptArea = el.querySelector('#ms-prompt') as HTMLTextAreaElement;
    promptArea.value = 'Eine ruhige Landschaft';
    promptArea.dispatchEvent(new Event('input'));
    await settle(fixture);

    const genBtn = findButton(el, 'Bild erzeugen');
    genBtn.click();
    genBtn.click();
    await settle(fixture);
    expect(
      requests.filter((r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate')
        .length,
    ).toBe(1);

    resolveGen(
      jsonResponse({ asset: readyImage({ id: 'img-2', status: 'queued' }), jobId: 'job-1' }, 202),
    );
    await settle(fixture);
  });

  it('supports drag-and-drop upload and rejects unsupported MIME types', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'POST /api/drafts/d1/media/upload': () =>
          jsonResponse(readyImage({ id: 'img-up', source: 'upload', altText: '' }), 201),
      },
    });
    const mediaChangedSpy = vi.fn();
    fixture.componentInstance.mediaChanged.subscribe(mediaChangedSpy);

    const dropzone = el.querySelector('.ms-dropzone') as HTMLElement;
    expect(dropzone).not.toBeNull();

    // Unsupported file shows German error toast and sends no upload request
    const badFile = new File(['hello'], 'notes.txt', { type: 'text/plain' });
    const badDrop = new Event('drop', { cancelable: true }) as DragEvent;
    Object.defineProperty(badDrop, 'dataTransfer', { value: { files: [badFile] } });
    dropzone.dispatchEvent(badDrop);
    await settle(fixture);
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('nicht unterstützt'));
    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/upload'),
    ).toBe(false);

    // Valid image file activates drag styling and uploads
    const dragOver = new Event('dragover', { cancelable: true }) as DragEvent;
    Object.defineProperty(dragOver, 'dataTransfer', { value: { dropEffect: '' } });
    dropzone.dispatchEvent(dragOver);
    fixture.detectChanges();
    expect(dropzone.classList.contains('ms-dropzone--active')).toBe(true);

    const goodFile = new File(['png-bytes'], 'hero.png', { type: 'image/png' });
    const goodDrop = new Event('drop', { cancelable: true }) as DragEvent;
    Object.defineProperty(goodDrop, 'dataTransfer', { value: { files: [goodFile] } });
    dropzone.dispatchEvent(goodDrop);
    await settle(fixture);
    expect(dropzone.classList.contains('ms-dropzone--active')).toBe(false);
    expect(
      requests.some((r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/upload'),
    ).toBe(true);
    expect(mediaChangedSpy).toHaveBeenCalledTimes(1);
  });

  it('reorders gallery assets with Nach oben / Nach unten and emits mediaChanged', async () => {
    const items = [
      readyImage({ id: 'img-a', altText: 'Erstes Bild', sortOrder: 0 }),
      readyImage({ id: 'img-b', altText: 'Zweites Bild', sortOrder: 1 }),
    ];
    const { fixture, el, requests } = await setup({
      items,
      routes: {
        'PATCH /api/media/img-a': () => jsonResponse({ ...items[0], sortOrder: 1 }),
        'PATCH /api/media/img-b': () => jsonResponse({ ...items[1], sortOrder: 0 }),
      },
    });
    const mediaChangedSpy = vi.fn();
    fixture.componentInstance.mediaChanged.subscribe(mediaChangedSpy);

    const cards = [...el.querySelectorAll('.ms-card')];
    expect(cards.length).toBe(2);
    const firstUp = [...cards[0].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Nach oben'),
    ) as HTMLButtonElement;
    const firstDown = [...cards[0].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Nach unten'),
    ) as HTMLButtonElement;
    const secondDown = [...cards[1].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Nach unten'),
    ) as HTMLButtonElement;

    expect(firstUp.disabled).toBe(true);
    expect(firstDown.disabled).toBe(false);
    expect(secondDown.disabled).toBe(true);

    firstDown.click();
    await settle(fixture);

    const patchA = requests.find((r) => r.method === 'PATCH' && r.url === '/api/media/img-a');
    const patchB = requests.find((r) => r.method === 'PATCH' && r.url === '/api/media/img-b');
    expect(JSON.parse(String(patchA?.body))).toEqual({ sortOrder: 1 });
    expect(JSON.parse(String(patchB?.body))).toEqual({ sortOrder: 0 });
    expect(mediaChangedSpy).toHaveBeenCalledTimes(1);
  });

  it('prefills generator form and focuses prompt on Erneut versuchen for failed assets', async () => {
    const failedVideo = readyImage({
      id: 'vid-fail',
      kind: 'video',
      status: 'failed',
      source: 'ai',
      provider: 'gemini',
      model: 'veo-3',
      prompt: 'Kamerafahrt durch das Studio',
      negativePrompt: 'unscharf',
      aspectRatio: '9:16',
      sourceAssetId: 'img-src',
      altText: 'Studiofahrt',
      error: 'Timeout beim Provider',
      selected: false,
      sortOrder: 1,
    });
    const sourceImg = readyImage({ id: 'img-src', altText: 'Quelle', sortOrder: 0 });
    const { fixture, el } = await setup({ items: [sourceImg, failedVideo] });

    findButton(el, 'Erneut versuchen').click();
    await settle(fixture);

    const promptArea = el.querySelector('#ms-prompt') as HTMLTextAreaElement;
    expect(promptArea.value).toBe('Kamerafahrt durch das Studio');
    expect((el.querySelector('#ms-negative') as HTMLInputElement).value).toBe('unscharf');
    expect((el.querySelector('#ms-aspect') as HTMLSelectElement).value).toBe('9:16');
    expect((el.querySelector('#ms-target') as HTMLSelectElement).value).toBe('provider:gemini');
    expect((el.querySelector('#ms-model') as HTMLSelectElement).value).toBe('veo-3');
    expect((el.querySelector('#ms-source-asset') as HTMLSelectElement).value).toBe('img-src');
    expect(document.activeElement).toBe(promptArea);
  });

  it('submits standalone mux-only payload via Mit Audio zusammenführen', async () => {
    const video = readyImage({
      id: 'vid-1',
      kind: 'video',
      altText: 'Produktvideo',
      sortOrder: 0,
    });
    const audio = readyImage({
      id: 'aud-1',
      kind: 'audio',
      altText: 'Voiceover Spur',
      sortOrder: 1,
    });
    const { fixture, el, requests } = await setup({
      caps: { ...baseCaps, ffmpegAvailable: true },
      items: [video, audio],
      routes: {
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse(
            { asset: readyImage({ id: 'vid-mux', kind: 'video', source: 'mux' }), jobId: 'mux-1' },
            202,
          ),
      },
    });
    const mediaChangedSpy = vi.fn();
    fixture.componentInstance.mediaChanged.subscribe(mediaChangedSpy);

    const muxSelect = el.querySelector('#ms-mux-audio-vid-1') as HTMLSelectElement;
    expect(muxSelect).not.toBeNull();
    expect(muxSelect.value).toBe('aud-1');

    findButton(el, 'Mit Audio zusammenführen').click();
    await settle(fixture);

    const genReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate',
    );
    expect(JSON.parse(String(genReq?.body))).toEqual({
      kind: 'video',
      prompt: '',
      sourceAssetId: 'vid-1',
      attachAudioAssetId: 'aud-1',
      muxWithVideo: true,
    });
    expect(mediaChangedSpy).toHaveBeenCalledTimes(1);
  });

  it('shows selected count badge and Alt-Text fehlt warning badge for selected image/video without alt text', async () => {
    const items = [
      readyImage({ id: 'img-no-alt', altText: '   ', selected: true, sortOrder: 0 }),
      readyImage({ id: 'aud-no-alt', kind: 'audio', altText: '', selected: true, sortOrder: 1 }),
    ];
    const { fixture, el } = await setup({ items });
    expect(el.textContent).toContain('2 ausgewählt für Post');
    const cards = [...el.querySelectorAll('.ms-card')];
    expect(cards[0].textContent).toContain('Alt-Text fehlt');
    expect(cards[1].textContent).not.toContain('Alt-Text fehlt');

    TestBed.resetTestingModule();
    const empty = await setup({
      items: [readyImage({ id: 'img-off', selected: false, altText: '' })],
    });
    expect(empty.el.textContent).toContain('0 ausgewählt');
    expect(empty.el.textContent).not.toContain('Alt-Text fehlt');
    expect(fixture).toBeTruthy();
  });

  it('emits mediaChanged on selection toggle, alt-text save, generate, and delete', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'PATCH /api/media/img-1': () =>
          jsonResponse(readyImage({ altText: 'Neu', selected: false })),
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse({ asset: readyImage({ id: 'img-2', status: 'ready' }), jobId: 'j1' }, 202),
        'DELETE /api/media/img-1': () => emptyResponse(204),
      },
    });
    const mediaChangedSpy = vi.fn();
    fixture.componentInstance.mediaChanged.subscribe(mediaChangedSpy);

    // Selection toggle
    const checkbox = el.querySelector(
      '.ms-card z-checkbox input[type="checkbox"]',
    ) as HTMLInputElement;
    checkbox.click();
    await settle(fixture);
    expect(mediaChangedSpy).toHaveBeenCalledTimes(1);

    // Alt-text save
    const altInput = el.querySelector('#ms-alt-img-1') as HTMLInputElement;
    altInput.value = 'Neu';
    altInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    findButton(el, 'Alt-Text speichern').click();
    await settle(fixture);
    expect(mediaChangedSpy).toHaveBeenCalledTimes(2);

    // Generate
    const promptArea = el.querySelector('#ms-prompt') as HTMLTextAreaElement;
    promptArea.value = 'Testmotiv';
    promptArea.dispatchEvent(new Event('input'));
    await settle(fixture);
    findButton(el, 'Bild erzeugen').click();
    await settle(fixture);
    expect(mediaChangedSpy).toHaveBeenCalledTimes(3);

    // Delete
    findButton(el, 'Löschen').click();
    await settle(fixture);
    expect(requests.some((r) => r.method === 'DELETE' && r.url === '/api/media/img-1')).toBe(true);
    expect(mediaChangedSpy).toHaveBeenCalledTimes(4);
  });

  it('supports Reel & Flow (2-Stufen) tab with defaults, audio toggle, 1-click submit and reload', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'POST /api/drafts/d1/media/google-flow': () =>
          jsonResponse(
            {
              keyframeAsset: readyImage({
                id: 'img-kf',
                status: 'queued',
                provider: 'gemini',
                model: 'gemini-3-pro-image',
              }),
              videoAsset: readyImage({
                id: 'vid-flow',
                kind: 'video',
                status: 'queued',
                provider: 'gemini',
                model: 'veo-3.1-generate-preview',
                sourceAssetId: 'img-kf',
              }),
              jobId: 'flow-job-1',
            },
            202,
          ),
      },
    });
    const mediaChangedSpy = vi.fn();
    fixture.componentInstance.mediaChanged.subscribe(mediaChangedSpy);

    const flowTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Reel & Flow (2-Stufen)'),
    ) as HTMLButtonElement;
    expect(flowTab).toBeTruthy();
    flowTab.click();
    await settle(fixture);

    expect(el.textContent).toContain('Google Flow bereit (Verbunden via OAuth)');
    expect(el.textContent).toContain('flow@example.org');

    const imgModelSelect = el.querySelector('#ms-flow-image-model') as HTMLSelectElement;
    const vidModelSelect = el.querySelector('#ms-flow-video-model') as HTMLSelectElement;
    const refSelect = el.querySelector('#ms-flow-reference-asset') as HTMLSelectElement;
    const reelSwitch = el.querySelector(
      'z-toggle [aria-labelledby="ms-flow-reel-mode-label"]',
    ) as HTMLElement;
    const audioSwitch = el.querySelector(
      'z-toggle [aria-labelledby="ms-flow-audio-label"]',
    ) as HTMLElement;

    expect([...imgModelSelect.options].map((o) => o.value)).toEqual([
      'gemini-nano-banana-3',
      'gemini-3-pro-image',
      'gemini-3.1-flash-image',
      'gemini-nano-banana-2.1',
    ]);
    expect([...vidModelSelect.options].map((o) => o.value)).toEqual([
      'veo-3.1-generate-preview',
      'veo-3.1-fast-generate-preview',
      'veo-3.1-lite-generate-preview',
      'gemini-omni-1.2-flash',
    ]);
    expect(reelSwitch).not.toBeNull();
    expect(
      reelSwitch.getAttribute('aria-checked') === 'true' ||
        (reelSwitch as HTMLInputElement).checked === true,
    ).toBe(true);
    expect(audioSwitch).not.toBeNull();
    expect(
      audioSwitch.getAttribute('aria-checked') === 'true' ||
        (audioSwitch as HTMLInputElement).checked === true,
    ).toBe(true);

    // Toggle audio off explicitly to verify generateAudio forwarding
    audioSwitch.click();
    await settle(fixture);

    const imgPrompt = el.querySelector('#ms-flow-image-prompt') as HTMLTextAreaElement;
    imgPrompt.value = 'Editorial Studio Keyframe';
    imgPrompt.dispatchEvent(new Event('input'));

    const vidPrompt = el.querySelector('#ms-flow-video-prompt') as HTMLTextAreaElement;
    vidPrompt.value = 'Sanfter Kameraschwenk nach rechts';
    vidPrompt.dispatchEvent(new Event('input'));

    const negInput = el.querySelector('#ms-flow-negative') as HTMLInputElement;
    negInput.value = 'Wasserzeichen';
    negInput.dispatchEvent(new Event('input'));

    const altInput = el.querySelector('#ms-flow-alt') as HTMLInputElement;
    altInput.value = 'Studio-Keyframe und Video';
    altInput.dispatchEvent(new Event('input'));

    imgModelSelect.value = 'gemini-3-pro-image';
    imgModelSelect.dispatchEvent(new Event('change'));

    vidModelSelect.value = 'veo-3.1-fast-generate-preview';
    vidModelSelect.dispatchEvent(new Event('change'));

    refSelect.value = 'img-1';
    refSelect.dispatchEvent(new Event('change'));

    const aspectSelect = el.querySelector('#ms-flow-aspect') as HTMLSelectElement;
    aspectSelect.value = '9:16';
    aspectSelect.dispatchEvent(new Event('change'));

    const durationInput = el.querySelector('#ms-flow-duration') as HTMLInputElement;
    durationInput.value = '6';
    durationInput.dispatchEvent(new Event('input'));

    await settle(fixture);

    const mediaLoadsBefore = requests.filter(
      (r) => r.method === 'GET' && r.url === '/api/drafts/d1/media',
    ).length;

    findButton(el, 'Google Flow starten (Nano Banana → Veo)').click();
    await settle(fixture);

    const flowReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/google-flow',
    );
    expect(JSON.parse(String(flowReq?.body))).toEqual({
      imagePrompt: 'Editorial Studio Keyframe',
      videoPrompt: 'Sanfter Kameraschwenk nach rechts',
      negativePrompt: 'Wasserzeichen',
      altText: 'Studio-Keyframe und Video',
      imageModel: 'gemini-3-pro-image',
      videoModel: 'veo-3.1-fast-generate-preview',
      keyframeProvider: 'gemini',
      videoProvider: 'gemini',
      visualPreset: 'reel-cinematic',
      reelMode: true,
      aspectRatio: '9:16',
      durationSeconds: 6,
      generateAudio: false,
      referenceAssetId: 'img-1',
    });
    expect(toast.success).toHaveBeenCalledWith(
      'Google Flow gestartet (Keyframe & Video werden erstellt)',
    );
    const mediaLoadsAfter = requests.filter(
      (r) => r.method === 'GET' && r.url === '/api/drafts/d1/media',
    ).length;
    expect(mediaLoadsAfter).toBeGreaterThan(mediaLoadsBefore);
    expect(mediaChangedSpy).toHaveBeenCalledTimes(1);
  });

  it('shows warning and disables Google Flow button when not connected', async () => {
    const { fixture, el } = await setup({
      google: {
        connected: false,
        authMode: 'none',
        clientConfigured: false,
        redirectUri: 'https://cast.example.org/api/media/google/oauth/callback',
        models: { image: [], video: [] },
      },
    });
    const flowTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Reel & Flow (2-Stufen)'),
    ) as HTMLButtonElement;
    flowTab.click();
    await settle(fixture);

    expect(el.textContent).toContain('Kein Google-Konto verbunden');
    // Explicitly select gemini to verify fallback modern Nano Banana models are offered
    const kfProviderSelect = el.querySelector('#ms-flow-keyframe-provider') as HTMLSelectElement;
    kfProviderSelect.value = 'gemini';
    kfProviderSelect.dispatchEvent(new Event('change'));
    await settle(fixture);

    const imgModelSelect = el.querySelector('#ms-flow-image-model') as HTMLSelectElement;
    expect([...imgModelSelect.options].map((o) => o.value)).toContain('gemini-nano-banana-3');

    const imgPrompt = el.querySelector('#ms-flow-image-prompt') as HTMLTextAreaElement;
    imgPrompt.value = 'Test';
    imgPrompt.dispatchEvent(new Event('input'));
    const vidPrompt = el.querySelector('#ms-flow-video-prompt') as HTMLTextAreaElement;
    vidPrompt.value = 'Test';
    vidPrompt.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect(findButton(el, 'Google Flow starten (Nano Banana → Veo)').disabled).toBe(true);
  });

  it('renders pending generation stage, latest event, and optional progress bar cleanly', async () => {
    const pendingAsset = readyImage({
      id: 'vid-pending',
      kind: 'video',
      status: 'generating',
      stage: 'video_generating',
      progressPct: 62,
      altText: 'Laufendes Video',
      createdAt: new Date(Date.now() - 4000).toISOString(),
      events: [
        {
          timestamp: NOW,
          stage: 'queued',
          level: 'info',
          progressPct: 5,
          message: 'In Warteschlange',
        },
        {
          timestamp: NOW,
          stage: 'video_generating',
          level: 'info',
          progressPct: 62,
          message: 'Veo rendert Frame 45',
        },
      ],
    });
    const { fixture, el } = await setup({ items: [pendingAsset] });
    expect(el.textContent).toContain('Stufe 2: Video (Veo)');
    expect(el.textContent).toContain('Veo rendert Frame 45');
    expect(el.textContent).toContain('Läuft seit');

    const progressBar = el.querySelector('[role="progressbar"]');
    expect(progressBar).not.toBeNull();
    expect(progressBar?.getAttribute('aria-valuenow')).toBe('62');

    // Ensure destroy cleans up polling and tick timers cleanly.
    expect(() => fixture.destroy()).not.toThrow();
  });

  it('triggers Schnelltest-Bild quick generation request in Image mode', async () => {
    const { fixture, el, requests, toast } = await setup({
      routes: {
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse(
            { asset: readyImage({ id: 'img-quick', status: 'queued' }), jobId: 'q1' },
            202,
          ),
      },
    });
    const mediaChangedSpy = vi.fn();
    fixture.componentInstance.mediaChanged.subscribe(mediaChangedSpy);

    findButton(el, 'Schnelltest-Bild').click();
    await settle(fixture);

    const genReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate',
    );
    expect(genReq).toBeTruthy();
    expect(JSON.parse(String(genReq?.body))).toMatchObject({
      kind: 'image',
      provider: 'openai',
      altText: 'Schnelltest-Bild',
      aspectRatio: '1:1',
    });
    expect(toast.success).toHaveBeenCalledWith('Schnelltest-Bild gestartet');
    expect(mediaChangedSpy).toHaveBeenCalledTimes(1);
  });

  it('closes EventSource on destroy when pending asset uses SSE live stream', async () => {
    const closeSpy = vi.fn();
    const prevES = globalThis.EventSource;
    class FakeEventSource {
      onerror: ((ev: Event) => void) | null = null;
      addEventListener() {}
      removeEventListener() {}
      close = closeSpy;
      constructor(public url: string) {}
    }
    Object.defineProperty(globalThis, 'EventSource', {
      configurable: true,
      value: FakeEventSource,
    });
    try {
      const { fixture } = await setup({
        items: [readyImage({ id: 'img-sse', status: 'generating', progressPct: 25 })],
      });
      fixture.destroy();
      expect(closeSpy).toHaveBeenCalled();
    } finally {
      Object.defineProperty(globalThis, 'EventSource', {
        configurable: true,
        value: prevES,
      });
    }
  });

  it('copies generation protocol to clipboard and handles clipboard errors', async () => {
    const failedAsset = readyImage({
      id: 'img-log',
      status: 'failed',
      error: 'Quota überschritten',
      events: [
        {
          timestamp: NOW,
          stage: 'failed',
          level: 'error',
          message: 'Quota überschritten',
        },
      ],
    });
    const writeText = vi.fn().mockResolvedValue(undefined);
    const prevClipboard = navigator.clipboard;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });
    try {
      const { fixture, el, toast } = await setup({ items: [failedAsset] });
      findButton(el, 'Protokoll kopieren').click();
      await settle(fixture);
      expect(writeText).toHaveBeenCalledWith(`[${NOW}] [error] failed: Quota überschritten`);
      expect(toast.success).toHaveBeenCalledWith('Protokoll kopiert');

      writeText.mockRejectedValueOnce(new Error('denied'));
      findButton(el, 'Protokoll kopieren').click();
      await settle(fixture);
      expect(toast.error).toHaveBeenCalledWith('Protokoll konnte nicht kopiert werden.');
    } finally {
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: prevClipboard,
      });
    }
  });

  it('falls back to copying error text when a failed asset has no events array', async () => {
    const failedNoEvents = readyImage({
      id: 'img-err-only',
      status: 'failed',
      error: 'Serverfehler 502',
      events: [],
    });
    const writeText = vi.fn().mockResolvedValue(undefined);
    const prevClipboard = navigator.clipboard;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });
    try {
      const { fixture, el } = await setup({ items: [failedNoEvents] });
      findButton(el, 'Protokoll kopieren').click();
      await settle(fixture);
      expect(writeText).toHaveBeenCalledWith('[error] Serverfehler 502');
    } finally {
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: prevClipboard,
      });
    }
  });

  it('shows Wird mitgesendet / Nicht ausgewählt badges on ready assets and auto-select hint', async () => {
    const items = [
      readyImage({ id: 'img-sel', altText: 'Ausgewählt', selected: true, sortOrder: 0 }),
      readyImage({ id: 'img-unsel', altText: 'Abgewählt', selected: false, sortOrder: 1 }),
      readyImage({
        id: 'img-pending',
        altText: 'Wartet',
        status: 'queued',
        selected: false,
        sortOrder: 2,
      }),
    ];
    const { el } = await setup({ items });
    expect(el.textContent).toContain(
      'Das erste fertige Medium wird für die Veröffentlichung automatisch ausgewählt',
    );
    const cards = [...el.querySelectorAll('.ms-card')];
    expect(cards.length).toBe(3);

    const selBadge = [...cards[0].querySelectorAll('z-badge')].find((b) =>
      b.textContent?.includes('Wird mitgesendet'),
    );
    expect(selBadge).toBeTruthy();
    expect(selBadge?.classList.contains('z-badge--success')).toBe(true);
    expect(cards[0].textContent).not.toContain('Nicht ausgewählt');

    const unselBadge = [...cards[1].querySelectorAll('z-badge')].find((b) =>
      b.textContent?.includes('Nicht ausgewählt'),
    );
    expect(unselBadge).toBeTruthy();
    expect(unselBadge?.classList.contains('z-badge')).toBe(true);
    expect(unselBadge?.classList.contains('z-badge--success')).toBe(false);
    expect(unselBadge?.classList.contains('z-badge--warning')).toBe(false);
    expect(unselBadge?.classList.contains('z-badge--danger')).toBe(false);
    expect(unselBadge?.classList.contains('z-badge--info')).toBe(false);
    expect(cards[1].textContent).not.toContain('Wird mitgesendet');

    expect(cards[2].textContent).not.toContain('Wird mitgesendet');
    expect(cards[2].textContent).not.toContain('Nicht ausgewählt');

    // Reviewer mode also shows the clear badges without duplicating "Für Post ausgewählt"
    TestBed.resetTestingModule();
    const rev = await setup({ items: [items[0], items[1]], user: reviewer });
    const revCards = [...rev.el.querySelectorAll('.ms-card')];
    expect(revCards[0].textContent).toContain('Wird mitgesendet');
    expect(revCards[0].textContent).not.toContain('Für Post ausgewählt');
    expect(revCards[1].textContent).toContain('Nicht ausgewählt');
  });

  it('replaces broken images with an accessible fallback and retries on Aktualisieren', async () => {
    const { fixture, el } = await setup({
      items: [readyImage({ id: 'img-broken', altText: 'Fehlendes Bild' })],
    });
    const img = el.querySelector('.ms-preview img') as HTMLImageElement;
    expect(img).not.toBeNull();

    img.dispatchEvent(new Event('error'));
    await settle(fixture);

    expect(el.querySelector('.ms-preview img')).toBeNull();
    const fallback = el.querySelector('.ms-broken-image') as HTMLElement;
    expect(fallback).not.toBeNull();
    expect(fallback.getAttribute('role')).toBe('img');
    expect(fallback.getAttribute('aria-label')).toBe('Bilddatei nicht mehr verfügbar');
    expect(fallback.textContent).toContain('Bilddatei nicht mehr verfügbar');

    // Switching to Image-to-Video reuses the fallback for the source thumbnail
    findButton(el, 'Aus Bild animieren (Image-to-Video)').click();
    await settle(fixture);
    expect(el.querySelector('img.ms-source-thumb')).toBeNull();
    const thumbFallback = el.querySelector('.ms-source-thumb-fallback') as HTMLElement;
    expect(thumbFallback).not.toBeNull();
    expect(thumbFallback.getAttribute('aria-label')).toBe('Bilddatei nicht mehr verfügbar');

    // Clicking Aktualisieren clears failed IDs and retries rendering the <img>
    findButton(el, 'Aktualisieren').click();
    await settle(fixture);
    expect(el.querySelector('.ms-preview img')).not.toBeNull();
    expect(el.querySelector('.ms-broken-image')).toBeNull();
  });

  it('announces drag-and-drop state, uploading busy state, and upload errors via aria-live', async () => {
    let resolveUpload!: (r: Response) => void;
    const { fixture, el, toast } = await setup({
      routes: {
        'POST /api/drafts/d1/media/upload': () =>
          new Promise<Response>((resolve) => {
            resolveUpload = resolve;
          }),
      },
    });

    const dropzone = el.querySelector('.ms-dropzone') as HTMLElement;
    const uploadBtn = findButton(el, 'Datei hochladen');
    const liveStatus = dropzone.querySelector('.ms-dropzone-status') as HTMLElement;
    expect(uploadBtn.getAttribute('aria-describedby')).toBe('ms-upload-hint');
    expect(liveStatus.getAttribute('role')).toBe('status');
    expect(liveStatus.getAttribute('aria-live')).toBe('polite');
    expect(liveStatus.getAttribute('aria-atomic')).toBe('true');
    expect(liveStatus.classList.contains('z-visually-hidden')).toBe(true);

    // Unsupported drop marks dropzone as error and announces politely
    const badFile = new File(['hello'], 'notes.txt', { type: 'text/plain' });
    const badDrop = new Event('drop', { cancelable: true }) as DragEvent;
    Object.defineProperty(badDrop, 'dataTransfer', { value: { files: [badFile] } });
    dropzone.dispatchEvent(badDrop);
    await settle(fixture);
    expect(dropzone.classList.contains('ms-dropzone--error')).toBe(true);
    expect(liveStatus.textContent).toContain('nicht unterstützt');
    expect(liveStatus.classList.contains('z-visually-hidden')).toBe(false);

    // Drag enter clears error state and activates drag feedback
    const dragEnter = new Event('dragenter', { cancelable: true }) as DragEvent;
    dropzone.dispatchEvent(dragEnter);
    fixture.detectChanges();
    expect(dropzone.classList.contains('ms-dropzone--error')).toBe(false);
    expect(dropzone.classList.contains('ms-dropzone--active')).toBe(true);
    expect(dropzone.getAttribute('data-drag-active')).toBe('true');
    expect(el.querySelector('#ms-upload-hint')?.textContent).toContain('Datei jetzt ablegen');
    expect(liveStatus.textContent).toContain('Ablegebereich aktiv');

    // Dropping a valid file enters uploading state and ignores subsequent dragover
    const goodFile = new File(['png-bytes'], 'hero.png', { type: 'image/png' });
    const goodDrop = new Event('drop', { cancelable: true }) as DragEvent;
    Object.defineProperty(goodDrop, 'dataTransfer', { value: { files: [goodFile] } });
    dropzone.dispatchEvent(goodDrop);
    fixture.detectChanges();
    expect(dropzone.classList.contains('ms-dropzone--uploading')).toBe(true);
    expect(dropzone.getAttribute('aria-busy')).toBe('true');
    expect(liveStatus.textContent).toContain('hero.png');

    const dt = { dropEffect: '' };
    const dragOverBusy = new Event('dragover', { cancelable: true }) as DragEvent;
    Object.defineProperty(dragOverBusy, 'dataTransfer', { value: dt });
    dropzone.dispatchEvent(dragOverBusy);
    fixture.detectChanges();
    expect(dt.dropEffect).toBe('none');
    expect(dropzone.classList.contains('ms-dropzone--active')).toBe(false);

    resolveUpload(jsonResponse(readyImage({ id: 'img-up', source: 'upload' }), 201));
    await new Promise((r) => setTimeout(r, 0));
    await settle(fixture);
    expect(dropzone.classList.contains('ms-dropzone--uploading')).toBe(false);
    expect(dropzone.getAttribute('aria-busy')).toBeNull();
    expect(liveStatus.textContent).toContain('wurde hochgeladen');
    expect(toast.success).toHaveBeenCalledWith('Datei „hero.png“ hochgeladen');

    // Server upload error sets error state & polite message
    TestBed.resetTestingModule();
    const fail = await setup({
      routes: {
        'POST /api/drafts/d1/media/upload': () =>
          jsonResponse({ error: { message: 'Speicher voll' } }, 500),
      },
    });
    const failZone = fail.el.querySelector('.ms-dropzone') as HTMLElement;
    const failDrop = new Event('drop', { cancelable: true }) as DragEvent;
    Object.defineProperty(failDrop, 'dataTransfer', { value: { files: [goodFile] } });
    failZone.dispatchEvent(failDrop);
    await settle(fail.fixture);
    expect(failZone.classList.contains('ms-dropzone--error')).toBe(true);
    expect(failZone.querySelector('.ms-dropzone-status')?.textContent).toContain(
      'Upload fehlgeschlagen',
    );
  });

  it('provides accessible progressbar labels and valuetext for determinate and indeterminate jobs', async () => {
    const det = readyImage({
      id: 'vid-det',
      kind: 'video',
      status: 'generating',
      stage: 'video_generating',
      progressPct: 62,
      altText: 'Produkttrailer',
      createdAt: new Date(Date.now() - 4000).toISOString(),
    });
    const ind = readyImage({
      id: 'img-ind',
      kind: 'image',
      status: 'queued',
      stage: 'queued',
      progressPct: undefined,
      altText: '',
      createdAt: new Date(Date.now() - 3000).toISOString(),
      sortOrder: 1,
    });
    const { fixture, el } = await setup({ items: [det, ind] });
    const bars = [...el.querySelectorAll('[role="progressbar"]')];
    expect(bars.length).toBe(2);

    expect(bars[0].getAttribute('aria-valuemin')).toBe('0');
    expect(bars[0].getAttribute('aria-valuemax')).toBe('100');
    expect(bars[0].getAttribute('aria-valuenow')).toBe('62');
    expect(bars[0].getAttribute('aria-valuetext')).toContain('62');
    expect(bars[0].getAttribute('aria-valuetext')).toContain('Stufe 2: Video (Veo)');
    expect(bars[0].getAttribute('aria-label')).toContain('Video');
    expect(bars[0].getAttribute('aria-label')).toContain('Produkttrailer');
    expect(bars[0].getAttribute('aria-label')).toContain('Stufe 2: Video (Veo)');

    expect(bars[1].getAttribute('aria-valuenow')).toBeNull();
    expect(bars[1].getAttribute('aria-valuetext')).toContain('In Warteschlange');
    expect(bars[1].getAttribute('aria-valuetext')).toContain('läuft seit');
    expect(bars[1].getAttribute('aria-label')).toContain('Bild');
    expect(bars[1].getAttribute('aria-label')).toContain('In Warteschlange');

    fixture.destroy();
  });

  it('announces selection toggle changes via aria-live polite even while another job is pending', async () => {
    let resolvePatch!: (r: Response) => void;
    let shouldFail = false;
    const ready = readyImage({ id: 'img-sel', altText: 'Titelbild', selected: true, sortOrder: 0 });
    const pending = readyImage({
      id: 'vid-run',
      kind: 'video',
      status: 'generating',
      selected: false,
      sortOrder: 1,
    });
    const { fixture, el, toast } = await setup({
      items: [ready, pending],
      routes: {
        'PATCH /api/media/img-sel': () => {
          if (shouldFail) {
            return jsonResponse({ error: { message: 'Konflikt' } }, 409);
          }
          return new Promise<Response>((resolve) => {
            resolvePatch = resolve;
          });
        },
      },
    });

    const cards = [...el.querySelectorAll('.ms-card')];
    expect(cards[0].classList.contains('ms-card--selected')).toBe(true);
    expect(cards[1].classList.contains('ms-card--selected')).toBe(false);

    const live = el.querySelector('.ms-selection-announcement') as HTMLElement;
    expect(live).not.toBeNull();
    expect(live.getAttribute('role')).toBe('status');
    expect(live.getAttribute('aria-live')).toBe('polite');
    expect(live.getAttribute('aria-atomic')).toBe('true');

    const checkbox = cards[0].querySelector(
      'z-checkbox input[type="checkbox"]',
    ) as HTMLInputElement;
    expect(checkbox.getAttribute('aria-label')).toBe('Für Post verwenden: Bild Titelbild');

    const toggleWrap = cards[0].querySelector('.ms-toggle-wrap') as HTMLElement;
    checkbox.click();
    fixture.detectChanges();
    expect(toggleWrap.getAttribute('aria-busy')).toBe('true');
    expect(toggleWrap.textContent).toContain('Wird aktualisiert');

    resolvePatch(jsonResponse({ ...ready, selected: false }));
    await new Promise((r) => setTimeout(r, 0));
    await settle(fixture);
    expect(toggleWrap.getAttribute('aria-busy')).toBeNull();
    expect(live.textContent).toContain('Bild „Titelbild“ für Post abgewählt.');

    // Re-selecting announces selection clearly (mock non-pending error path next)
    shouldFail = true;
    const checkboxAgain = el.querySelector(
      '.ms-card z-checkbox input[type="checkbox"]',
    ) as HTMLInputElement;
    checkboxAgain.click();
    await settle(fixture);
    expect(live.textContent).toContain('konnte nicht geändert werden');
    expect(toast.error).toHaveBeenCalledWith(expect.stringContaining('Auswahl nicht geändert'));

    fixture.destroy();
  });

  it('clears deleted Google Flow referenceAssetId and omits stale IDs on submit', async () => {
    let items = [readyImage({ id: 'img-ref', altText: 'Referenz' })];
    const { fixture, el, requests } = await setup({
      routes: {
        'GET /api/drafts/d1/media': () => jsonResponse({ items }),
        'DELETE /api/media/img-ref': () => {
          items = [];
          return emptyResponse(204);
        },
        'POST /api/drafts/d1/media/google-flow': () =>
          jsonResponse(
            {
              keyframeAsset: readyImage({ id: 'img-kf', status: 'queued' }),
              videoAsset: readyImage({ id: 'vid-kf', kind: 'video', status: 'queued' }),
              jobId: 'flow-2',
            },
            202,
          ),
      },
    });

    const flowTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Reel & Flow (2-Stufen)'),
    ) as HTMLButtonElement;
    flowTab.click();
    await settle(fixture);

    const refSelect = el.querySelector('#ms-flow-reference-asset') as HTMLSelectElement;
    refSelect.value = 'img-ref';
    refSelect.dispatchEvent(new Event('change'));
    await settle(fixture);

    findButton(el, 'Löschen').click();
    await settle(fixture);

    const imgPrompt = el.querySelector('#ms-flow-image-prompt') as HTMLTextAreaElement;
    imgPrompt.value = 'Studio Keyframe';
    imgPrompt.dispatchEvent(new Event('input'));
    const vidPrompt = el.querySelector('#ms-flow-video-prompt') as HTMLTextAreaElement;
    vidPrompt.value = 'Langsamer Schwenk';
    vidPrompt.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Google Flow starten (Nano Banana → Veo)').click();
    await settle(fixture);

    const flowReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/google-flow',
    );
    const payload = JSON.parse(String(flowReq?.body));
    expect(payload.referenceAssetId).toBeUndefined();
  });

  it('clamps suggested and submitted video duration to provider maxDurationSeconds', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/drafts/d1/media/prompt': () =>
          jsonResponse({ prompt: 'Drohnenflug über Stadt', durationSeconds: 25 }),
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse(
            { asset: readyImage({ id: 'vid-c', kind: 'video', status: 'queued' }), jobId: 'j-c' },
            202,
          ),
      },
    });

    const videoTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Video'),
    ) as HTMLButtonElement;
    videoTab.click();
    await settle(fixture);

    findButton(el, 'Prompt & Alt-Text aus Entwurf vorschlagen').click();
    await settle(fixture);

    const durationInput = el.querySelector('#ms-duration') as HTMLInputElement;
    expect(durationInput.value).toBe('8');

    findButton(el, 'Video erzeugen').click();
    await settle(fixture);

    const genReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate',
    );
    expect(JSON.parse(String(genReq?.body)).durationSeconds).toBe(8);
  });

  it('focuses prompt textarea when switching from Google Flow via Aus Bild animieren', async () => {
    const { fixture, el } = await setup();

    const flowTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Reel & Flow (2-Stufen)'),
    ) as HTMLButtonElement;
    flowTab.click();
    await settle(fixture);
    expect(el.querySelector('#ms-prompt')).toBeNull();

    findButton(el, 'Aus Bild animieren (Image-to-Video)').click();
    await settle(fixture);

    const promptArea = el.querySelector('#ms-prompt') as HTMLTextAreaElement;
    expect(promptArea).not.toBeNull();
    expect(document.activeElement).toBe(promptArea);
  });

  it('announces reorder result politely even while another job is pending', async () => {
    const items = [
      readyImage({ id: 'img-a', altText: 'Erstes', sortOrder: 0 }),
      readyImage({ id: 'img-b', altText: 'Zweites', sortOrder: 1 }),
      readyImage({
        id: 'vid-run',
        kind: 'video',
        status: 'generating',
        selected: false,
        sortOrder: 2,
      }),
    ];
    const { fixture, el } = await setup({
      items,
      routes: {
        'PATCH /api/media/img-a': () => jsonResponse({ ...items[0], sortOrder: 1 }),
        'PATCH /api/media/img-b': () => jsonResponse({ ...items[1], sortOrder: 0 }),
      },
    });

    const firstCard = el.querySelector('.ms-card') as HTMLElement;
    const downBtn = [...firstCard.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Nach unten'),
    ) as HTMLButtonElement;
    downBtn.click();
    await settle(fixture);

    const live = el.querySelector('.ms-selection-announcement') as HTMLElement;
    expect(live.textContent).toContain('Bild nach unten verschoben.');
    fixture.destroy();
  });

  it('disables alt-text save, selection toggle, and delete controls across cards during single-flight saves', async () => {
    let resolveAlt!: (r: Response) => void;
    const items = [
      readyImage({ id: 'img-a', altText: 'Alt A', sortOrder: 0 }),
      readyImage({ id: 'img-b', altText: 'Alt B', sortOrder: 1 }),
    ];
    const { fixture, el } = await setup({
      items,
      routes: {
        'PATCH /api/media/img-a': () =>
          new Promise<Response>((resolve) => {
            resolveAlt = resolve;
          }),
      },
    });

    const altA = el.querySelector('#ms-alt-img-a') as HTMLInputElement;
    altA.value = 'Alt A neu';
    altA.dispatchEvent(new Event('input'));
    const altB = el.querySelector('#ms-alt-img-b') as HTMLInputElement;
    altB.value = 'Alt B neu';
    altB.dispatchEvent(new Event('input'));
    await settle(fixture);

    const cards = [...el.querySelectorAll('.ms-card')];
    const saveA = [...cards[0].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alt-Text speichern'),
    ) as HTMLButtonElement;
    const saveB = [...cards[1].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alt-Text speichern'),
    ) as HTMLButtonElement;

    saveA.click();
    fixture.detectChanges();
    expect(saveA.disabled).toBe(true);
    expect(saveB.disabled).toBe(true);

    resolveAlt(jsonResponse({ ...items[0], altText: 'Alt A neu' }));
    await new Promise((r) => setTimeout(r, 0));
    await settle(fixture);
    expect(saveB.disabled).toBe(false);
  });

  it('computes known and simplified aspect ratios via formatAspectRatio', () => {
    expect(formatAspectRatio(1024, 1024)).toBe('1:1');
    expect(formatAspectRatio(1920, 1080)).toBe('16:9');
    expect(formatAspectRatio(1792, 1024)).toBe('16:9');
    expect(formatAspectRatio(1080, 1920)).toBe('9:16');
    expect(formatAspectRatio(1080, 1350)).toBe('4:5');
    expect(formatAspectRatio(1600, 1200)).toBe('4:3');
    expect(formatAspectRatio(1500, 1000)).toBe('3:2');
    expect(formatAspectRatio(1200, 630)).toBe('40:21');
    expect(formatAspectRatio(800, 400)).toBe('2:1');
    expect(formatAspectRatio(0, 1080)).toBeNull();
    expect(formatAspectRatio(1080, -10)).toBeNull();
    expect(formatAspectRatio(undefined, 1080)).toBeNull();
    expect(formatAspectRatio(Number.NaN, 100)).toBeNull();
  });

  it('derives alt-text cleanly from prompts and caps at 200 characters', () => {
    expect(deriveAltFromPrompt('')).toBe('');
    expect(deriveAltFromPrompt('   \n\t  ')).toBe('');
    expect(deriveAltFromPrompt('  Serverraum   im warmen   Licht  ')).toBe(
      'Serverraum im warmen Licht',
    );
    const longPrompt =
      'Minimalistisches Studiofoto eines modernen Serverschranks mit sanfter Beleuchtung, klaren Linien, ruhiger Farbpalette und viel Freifläche für Typografie im Editorial-Stil, ohne Wasserzeichen oder Logos, gestochen scharf.';
    const derived = deriveAltFromPrompt(longPrompt);
    expect(derived.length).toBeGreaterThan(0);
    expect(derived.length).toBeLessThanOrEqual(200);
    expect(derived.endsWith(',')).toBe(false);
    expect(longPrompt.startsWith(derived)).toBe(true);
  });

  it('renders aspect-ratio badges only on cards with valid dimensions', async () => {
    const items = [
      readyImage({ id: 'img-169', width: 1920, height: 1080, sortOrder: 0 }),
      readyImage({ id: 'img-no-dim', width: undefined, height: undefined, sortOrder: 1 }),
    ];
    const { el } = await setup({ items });
    const cards = [...el.querySelectorAll('.ms-card')];
    expect(cards[0].querySelector('[data-testid="ms-aspect-badge"]')?.textContent?.trim()).toBe(
      '16:9',
    );
    expect(cards[1].querySelector('[data-testid="ms-aspect-badge"]')).toBeNull();
  });

  it('applies prompt to alt-text draft in 1 click, hides when matching, and allows saving', async () => {
    const prompt = 'Ein ruhiger See bei Sonnenuntergang über den Alpen';
    const { fixture, el, requests } = await setup({
      items: [
        readyImage({
          id: 'img-prompt',
          prompt,
          altText: 'Original Alt',
          sortOrder: 0,
        }),
        readyImage({
          id: 'img-no-prompt',
          prompt: '',
          altText: 'Ohne Prompt',
          sortOrder: 1,
        }),
      ],
      routes: {
        'PATCH /api/media/img-prompt': () =>
          jsonResponse(readyImage({ id: 'img-prompt', prompt, altText: prompt })),
      },
    });
    const cards = [...el.querySelectorAll('.ms-card')];
    const applyBtn = [...cards[0].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alt-Text aus Prompt übernehmen'),
    ) as HTMLButtonElement;
    expect(applyBtn).toBeTruthy();
    expect(cards[1].textContent).not.toContain('Alt-Text aus Prompt übernehmen');

    applyBtn.click();
    await settle(fixture);

    const altInput = el.querySelector('#ms-alt-img-prompt') as HTMLInputElement;
    expect(altInput.value).toBe(prompt);
    // Button hides once draft matches derived prompt
    expect(cards[0].textContent).not.toContain('Alt-Text aus Prompt übernehmen');

    const saveBtn = [...cards[0].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Alt-Text speichern'),
    ) as HTMLButtonElement;
    expect(saveBtn.disabled).toBe(false);
    saveBtn.click();
    await settle(fixture);
    const patchReq = requests.find(
      (r) => r.method === 'PATCH' && r.url === '/api/media/img-prompt',
    );
    expect(JSON.parse(String(patchReq?.body))).toEqual({ altText: prompt });

    // Reviewer mode does not show Alt-Text aus Prompt übernehmen
    TestBed.resetTestingModule();
    const rev = await setup({
      user: reviewer,
      items: [readyImage({ id: 'img-r', prompt: 'Geheimer Prompt', altText: 'Alt' })],
    });
    expect(rev.el.textContent).not.toContain('Alt-Text aus Prompt übernehmen');
  });

  it('opens accessible lightbox with metadata, supports Escape/close/backdrop, restores focus, and handles broken image', async () => {
    const { fixture, el } = await setup({
      items: [
        readyImage({
          id: 'img-lb',
          altText: 'Hero Banner',
          width: 1920,
          height: 1080,
          mimeType: 'image/webp',
          sizeBytes: 4096,
        }),
      ],
    });
    const zoomBtn = findButton(el, 'Vergrößern');
    zoomBtn.focus();
    zoomBtn.click();
    await settle(fixture);

    const dialog = el.querySelector('[data-testid="ms-lightbox"]') as HTMLElement;
    expect(dialog).not.toBeNull();
    expect(dialog.getAttribute('role')).toBe('dialog');
    expect(dialog.getAttribute('aria-modal')).toBe('true');
    expect(dialog.querySelector('[data-testid="ms-lightbox-aspect"]')?.textContent?.trim()).toBe(
      '16:9',
    );
    expect(dialog.textContent).toContain('1920×1080 px');
    expect(dialog.textContent).toContain('image/webp');
    expect(dialog.textContent).toContain('4\u00a0KB');
    expect(dialog.textContent).toContain('Hero Banner');

    const closeBtn = [...dialog.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Schließen'),
    ) as HTMLButtonElement;
    expect(document.activeElement).toBe(closeBtn);

    // Tab stays trapped on close button
    const tabEv = new KeyboardEvent('keydown', { key: 'Tab', cancelable: true });
    document.dispatchEvent(tabEv);
    expect(tabEv.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(closeBtn);

    // Clicking inside dialog content does not close lightbox
    (dialog.querySelector('.ms-lightbox-dialog') as HTMLElement).click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="ms-lightbox"]')).not.toBeNull();

    // Pressing Escape closes and restores focus to trigger button
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }));
    await settle(fixture);
    expect(el.querySelector('[data-testid="ms-lightbox"]')).toBeNull();
    expect(document.activeElement).toBe(zoomBtn);

    // Reopen and simulate 404 broken image inside lightbox
    zoomBtn.click();
    await settle(fixture);
    const lbImg = el.querySelector('[data-testid="ms-lightbox"] img') as HTMLImageElement;
    expect(lbImg).not.toBeNull();
    lbImg.dispatchEvent(new Event('error'));
    await settle(fixture);
    expect(el.querySelector('[data-testid="ms-lightbox"] img')).toBeNull();
    const fallback = el.querySelector(
      '[data-testid="ms-lightbox"] .ms-broken-image',
    ) as HTMLElement;
    expect(fallback).not.toBeNull();
    expect(fallback.textContent).toContain('Bilddatei nicht mehr verfügbar');

    // Clicking backdrop closes lightbox and restores focus
    (el.querySelector('[data-testid="ms-lightbox"]') as HTMLElement).click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="ms-lightbox"]')).toBeNull();
    expect(document.activeElement).toBe(zoomBtn);

    // Reopen and close via close button
    zoomBtn.click();
    await settle(fixture);
    const reopenClose = [
      ...(el.querySelector('[data-testid="ms-lightbox"]') as HTMLElement).querySelectorAll(
        'button',
      ),
    ].find((b) => b.textContent?.includes('Schließen')) as HTMLButtonElement;
    reopenClose.click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="ms-lightbox"]')).toBeNull();
    expect(document.activeElement).toBe(zoomBtn);
  });

  it('closes lightbox and clears trigger when the open asset is deleted', async () => {
    let items = [readyImage({ id: 'img-del-lb', altText: 'Zu löschen' })];
    const { fixture, el } = await setup({
      routes: {
        'GET /api/drafts/d1/media': () => jsonResponse({ items }),
        'DELETE /api/media/img-del-lb': () => {
          items = [];
          return emptyResponse(204);
        },
      },
    });
    findButton(el, 'Vergrößern').click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="ms-lightbox"]')).not.toBeNull();

    findButton(el, 'Löschen').click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="ms-lightbox"]')).toBeNull();
    expect(document.activeElement).toBe(el.querySelector('#ms-gallery-heading'));
  });

  it('shows optional Referenzbild select in Image mode and sends sourceAssetId on generate', async () => {
    const { fixture, el, requests } = await setup({
      items: [readyImage({ id: 'img-ref-1', altText: 'Stilvorlage' })],
      routes: {
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse(
            { asset: readyImage({ id: 'img-gen', status: 'queued' }), jobId: 'j-ref' },
            202,
          ),
      },
    });

    const refSelect = el.querySelector('#ms-image-source-asset') as HTMLSelectElement;
    expect(refSelect).not.toBeNull();
    const label = el.querySelector('label[for="ms-image-source-asset"]');
    expect(label?.textContent).toContain('Referenzbild (optional)');

    refSelect.value = 'img-ref-1';
    refSelect.dispatchEvent(new Event('change'));
    const promptArea = el.querySelector('#ms-prompt') as HTMLTextAreaElement;
    promptArea.value = 'Produktfoto im gleichen Stil';
    promptArea.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Bild erzeugen').click();
    await settle(fixture);

    const genReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate',
    );
    expect(genReq).toBeTruthy();
    expect(JSON.parse(String(genReq?.body))).toMatchObject({
      kind: 'image',
      prompt: 'Produktfoto im gleichen Stil',
      sourceAssetId: 'img-ref-1',
    });

    // Verify select is hidden when no ready images exist
    TestBed.resetTestingModule();
    const empty = await setup({ items: [] });
    expect(empty.el.querySelector('#ms-image-source-asset')).toBeNull();
  });

  it('sends selected visualPreset in params on POST /api/drafts/d1/media/generate', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse(
            { asset: readyImage({ id: 'img-vp', status: 'queued' }), jobId: 'j-vp' },
            202,
          ),
      },
    });

    const presetSelect = el.querySelector('#ms-visual-preset') as HTMLSelectElement;
    expect(presetSelect).not.toBeNull();
    expect(presetSelect.value).toBe('photorealistic');

    presetSelect.value = 'editorial';
    presetSelect.dispatchEvent(new Event('change'));

    const promptArea = el.querySelector('#ms-prompt') as HTMLTextAreaElement;
    promptArea.value = 'Architekturaufnahme im Morgenlicht';
    promptArea.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Bild erzeugen').click();
    await settle(fixture);

    const genReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate',
    );
    expect(genReq).toBeTruthy();
    expect(JSON.parse(String(genReq?.body))).toMatchObject({
      kind: 'image',
      params: { visualPreset: 'editorial' },
    });
  });

  it('applies Video Reel (9:16, 6s) quick preset and sends reelMode in params', async () => {
    const { fixture, el, requests } = await setup({
      routes: {
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse(
            { asset: readyImage({ id: 'vid-reel', kind: 'video', status: 'queued' }), jobId: 'jr' },
            202,
          ),
      },
    });

    const videoTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Video'),
    ) as HTMLButtonElement;
    videoTab.click();
    await settle(fixture);

    findButton(el, 'Reel (9:16, 6s)').click();
    await settle(fixture);

    expect((el.querySelector('#ms-aspect') as HTMLSelectElement).value).toBe('9:16');
    expect((el.querySelector('#ms-duration') as HTMLInputElement).value).toBe('6');
    expect((el.querySelector('#ms-visual-preset') as HTMLSelectElement).value).toBe(
      'reel-cinematic',
    );

    const promptArea = el.querySelector('#ms-prompt') as HTMLTextAreaElement;
    promptArea.value = 'Kamerafahrt durch ein modernes Café';
    promptArea.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Video erzeugen').click();
    await settle(fixture);

    const genReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate',
    );
    expect(genReq).toBeTruthy();
    expect(JSON.parse(String(genReq?.body))).toMatchObject({
      kind: 'video',
      aspectRatio: '9:16',
      durationSeconds: 6,
      params: { visualPreset: 'reel-cinematic', reelMode: true },
    });
  });

  it('allows selecting antigravity as keyframeProvider in 2-stage Reel & Flow', async () => {
    const capsWithAgy: MediaCapabilities = {
      ...baseCaps,
      providers: [
        ...baseCaps.providers,
        {
          id: 'antigravity',
          displayName: 'Antigravity (agy CLI)',
          enabled: true,
          configured: true,
          authType: 'cli',
          kinds: ['image'],
          models: { image: ['auto', 'gemini-4-neon-high'] },
          aspectRatios: ['9:16', '1:1', '16:9'],
          maxDurationSeconds: 0,
          supportsImageToVideo: false,
          supportsVoices: false,
          allowPrivate: false,
        },
      ],
    };
    const { fixture, el, requests } = await setup({
      caps: capsWithAgy,
      routes: {
        'POST /api/drafts/d1/media/google-flow': () =>
          jsonResponse(
            {
              keyframeAsset: readyImage({
                id: 'img-agy-kf',
                status: 'queued',
                provider: 'antigravity',
                model: 'gemini-4-neon-high',
              }),
              videoAsset: readyImage({
                id: 'vid-agy-flow',
                kind: 'video',
                status: 'queued',
                provider: 'gemini',
                model: 'veo-3.1-generate-preview',
                sourceAssetId: 'img-agy-kf',
              }),
              jobId: 'flow-agy-1',
            },
            202,
          ),
      },
    });

    const flowTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Reel & Flow (2-Stufen)'),
    ) as HTMLButtonElement;
    flowTab.click();
    await settle(fixture);

    const kfSelect = el.querySelector('#ms-flow-keyframe-provider') as HTMLSelectElement;
    expect([...kfSelect.options].map((o) => o.value)).toContain('antigravity');

    kfSelect.value = 'antigravity';
    kfSelect.dispatchEvent(new Event('change'));
    await settle(fixture);

    const imgModelSelect = el.querySelector('#ms-flow-image-model') as HTMLSelectElement;
    expect([...imgModelSelect.options].map((o) => o.value)).toEqual(['auto', 'gemini-4-neon-high']);

    const imgPrompt = el.querySelector('#ms-flow-image-prompt') as HTMLTextAreaElement;
    imgPrompt.value = 'Photorealistic barista portrait';
    imgPrompt.dispatchEvent(new Event('input'));

    const vidPrompt = el.querySelector('#ms-flow-video-prompt') as HTMLTextAreaElement;
    vidPrompt.value = 'Slow dolly in';
    vidPrompt.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Google Flow starten (Nano Banana → Veo)').click();
    await settle(fixture);

    const flowReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/google-flow',
    );
    expect(flowReq).toBeTruthy();
    expect(JSON.parse(String(flowReq?.body))).toMatchObject({
      keyframeProvider: 'antigravity',
      reelMode: true,
      aspectRatio: '9:16',
      visualPreset: 'reel-cinematic',
    });
  });

  it('wires suggested voiceoverScript in Video mode and submits it on generate', async () => {
    const suggestedScript =
      'Starte deinen Server in Sekunden mit NVMe-Speicher und vollem DDoS-Schutz bei Zenit Hosting.';
    const { fixture, el, requests } = await setup({
      caps: { ...baseCaps, ffmpegAvailable: true },
      routes: {
        'POST /api/drafts/d1/media/prompt': () =>
          jsonResponse({
            prompt: 'Kamerafahrt über ein modernes Rechenzentrum',
            altText: 'Modernes Rechenzentrum',
            aspectRatio: '9:16',
            voiceoverScript: suggestedScript,
            durationSeconds: 6,
          }),
        'POST /api/drafts/d1/media/generate': () =>
          jsonResponse(
            { asset: readyImage({ id: 'vid-vo', kind: 'video', status: 'queued' }), jobId: 'j-vo' },
            202,
          ),
      },
    });

    const videoTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Video'),
    ) as HTMLButtonElement;
    videoTab.click();
    await settle(fixture);

    const includeVoCheckbox = el.querySelector(
      'z-checkbox input[type="checkbox"]',
    ) as HTMLInputElement;
    includeVoCheckbox.click();
    await settle(fixture);

    findButton(el, 'Prompt & Alt-Text aus Entwurf vorschlagen').click();
    await settle(fixture);

    const voTextarea = el.querySelector('#ms-voiceover-script') as HTMLTextAreaElement;
    expect(voTextarea).not.toBeNull();
    expect(voTextarea.value).toBe(suggestedScript);

    const editedScript = `${suggestedScript} Jetzt unverbindlich testen.`;
    voTextarea.value = editedScript;
    voTextarea.dispatchEvent(new Event('input'));
    await settle(fixture);

    findButton(el, 'Video erzeugen').click();
    await settle(fixture);

    const genReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/generate',
    );
    expect(genReq).toBeTruthy();
    expect(JSON.parse(String(genReq?.body))).toMatchObject({
      kind: 'video',
      audioMode: 'tts',
      voiceoverScript: editedScript,
    });
  });

  it('sends German voiceover script and voice in Reel & Flow tab when enabled', async () => {
    const capsWithPiper: MediaCapabilities = {
      ...baseCaps,
      ffmpegAvailable: true,
      providers: [
        ...baseCaps.providers,
        {
          id: 'piper',
          displayName: 'Piper (Lokale KI-Stimme DE)',
          enabled: true,
          configured: true,
          authType: 'none',
          kinds: ['audio'],
          models: { audio: ['de_DE-thorsten-high'] },
          aspectRatios: [],
          maxDurationSeconds: 120,
          supportsImageToVideo: false,
          supportsVoices: true,
          allowPrivate: false,
        },
      ],
    };
    const { fixture, el, requests } = await setup({
      caps: capsWithPiper,
      routes: {
        'GET /api/media/providers/piper/voices': () =>
          jsonResponse({
            voices: [
              { id: 'de_DE-thorsten-high', name: 'Thorsten — Studio-Qualität', language: 'de' },
              { id: 'de_DE-kerstin-low', name: 'Kerstin — Klar & kompakt', language: 'de' },
            ],
          }),
        'POST /api/drafts/d1/media/google-flow': () =>
          jsonResponse(
            {
              keyframeAsset: readyImage({ id: 'img-fvo', status: 'queued' }),
              videoAsset: readyImage({ id: 'vid-fvo', kind: 'video', status: 'queued' }),
              jobId: 'flow-vo-1',
            },
            202,
          ),
      },
    });

    // No Piper voices fetched on initial load (lazy only)
    expect(
      requests.some((r) => r.method === 'GET' && r.url === '/api/media/providers/piper/voices'),
    ).toBe(false);

    const flowTab = [...el.querySelectorAll('[role="tab"]')].find((t) =>
      t.textContent?.includes('Reel & Flow (2-Stufen)'),
    ) as HTMLButtonElement;
    flowTab.click();
    await settle(fixture);

    const voSwitch = el.querySelector(
      'z-toggle [aria-labelledby="ms-flow-voiceover-label"]',
    ) as HTMLElement;
    expect(voSwitch).not.toBeNull();
    voSwitch.click();
    await settle(fixture);

    expect(
      requests.some((r) => r.method === 'GET' && r.url === '/api/media/providers/piper/voices'),
    ).toBe(true);

    const imgPrompt = el.querySelector('#ms-flow-image-prompt') as HTMLTextAreaElement;
    imgPrompt.value = 'Helles Cloud-Dashboard';
    imgPrompt.dispatchEvent(new Event('input'));
    const vidPrompt = el.querySelector('#ms-flow-video-prompt') as HTMLTextAreaElement;
    vidPrompt.value = 'Sanfter Zoom auf Metriken';
    vidPrompt.dispatchEvent(new Event('input'));
    const voInput = el.querySelector('#ms-flow-voiceover-script') as HTMLTextAreaElement;
    voInput.value = 'Mehr Leistung für dein Hosting – ganz ohne Wartezeit.';
    voInput.dispatchEvent(new Event('input'));
    const voiceSelect = el.querySelector('#ms-flow-voice') as HTMLSelectElement;
    voiceSelect.value = 'de_DE-thorsten-high';
    voiceSelect.dispatchEvent(new Event('change'));
    await settle(fixture);

    findButton(el, 'Google Flow starten (Nano Banana → Veo)').click();
    await settle(fixture);

    const flowReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/media/google-flow',
    );
    expect(JSON.parse(String(flowReq?.body))).toMatchObject({
      voiceoverScript: 'Mehr Leistung für dein Hosting – ganz ohne Wartezeit.',
      voiceId: 'de_DE-thorsten-high',
    });
  });

  it('renders voiceover re-dub panel on ready video even with 0 audio assets and posts /api/media/:id/voiceover', async () => {
    const capsWithPiper: MediaCapabilities = {
      ...baseCaps,
      ffmpegAvailable: true,
      providers: [
        ...baseCaps.providers,
        {
          id: 'piper',
          displayName: 'Piper (Lokale KI-Stimme DE)',
          enabled: true,
          configured: true,
          authType: 'none',
          kinds: ['audio'],
          models: { audio: ['de_DE-thorsten-high'] },
          aspectRatios: [],
          maxDurationSeconds: 120,
          supportsImageToVideo: false,
          supportsVoices: true,
          allowPrivate: false,
        },
      ],
    };
    const items: MediaAsset[] = [
      readyImage({
        id: 'vid-reel-1',
        kind: 'video',
        altText: 'Fertiges Produkt-Reel',
        mimeType: 'video/mp4',
        width: 1080,
        height: 1920,
        durationMs: 12000,
      }),
    ];
    const { fixture, el, requests, toast } = await setup({
      caps: capsWithPiper,
      items,
      routes: {
        'GET /api/drafts/d1/media': () => jsonResponse({ items }),
        'GET /api/media/providers/piper/voices': () =>
          jsonResponse({
            voices: [
              { id: 'de_DE-thorsten-high', name: 'Thorsten — Studio-Qualität', language: 'de' },
              { id: 'de_DE-thorsten-medium', name: 'Thorsten — Schnell', language: 'de' },
            ],
          }),
        'POST /api/media/vid-reel-1/voiceover': () => {
          const voiced = readyImage({
            id: 'vid-reel-voiced',
            kind: 'video',
            source: 'mux',
            altText: 'Fertiges Produkt-Reel',
            transcript: 'Dein neuer Server startet in Sekunden mit NVMe-Speicher.',
            voiceId: 'de_DE-thorsten-high',
            sortOrder: 1,
          });
          items.push(voiced);
          return jsonResponse(voiced, 201);
        },
      },
    });
    const mediaChangedSpy = vi.fn();
    fixture.componentInstance.mediaChanged.subscribe(mediaChangedSpy);

    // No Piper voices fetched before opening re-dub panel
    expect(
      requests.some((r) => r.method === 'GET' && r.url === '/api/media/providers/piper/voices'),
    ).toBe(false);

    const panel = el.querySelector('app-media-voiceover-panel') as HTMLElement;
    expect(panel).not.toBeNull();
    expect(panel.textContent).toContain('Stimme hinzufügen / Neu vertonen');

    const details = panel.querySelector('details') as HTMLDetailsElement;
    details.open = true;
    details.dispatchEvent(new Event('toggle'));
    await settle(fixture);

    expect(
      requests.some((r) => r.method === 'GET' && r.url === '/api/media/providers/piper/voices'),
    ).toBe(true);

    const scriptArea = panel.querySelector('#mvp-script-vid-reel-1') as HTMLTextAreaElement;
    const optimalScript =
      'Dein neuer Server startet bei Zenit Hosting in wenigen Sekunden mit extrem schnellem NVMe-Speicher, automatischem DDoS-Schutz und persönlichem Support rund um die Uhr für dein nächstes Projekt.';
    expect(countVoiceoverWords(optimalScript)).toBeGreaterThanOrEqual(25);
    expect(countVoiceoverWords(optimalScript)).toBeLessThanOrEqual(38);

    scriptArea.value = optimalScript;
    scriptArea.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(panel.textContent).toContain('Optimal (12–15 s)');

    const voiceSelect = panel.querySelector('#mvp-voice-vid-reel-1') as HTMLSelectElement;
    expect(voiceSelect.value).toBe('de_DE-thorsten-high');

    const submitBtn = [...panel.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Stimme hinzufügen / Neu vertonen'),
    ) as HTMLButtonElement;
    submitBtn.click();
    await settle(fixture);

    const voReq = requests.find(
      (r) => r.method === 'POST' && r.url === '/api/media/vid-reel-1/voiceover',
    );
    expect(voReq).toBeTruthy();
    expect(JSON.parse(String(voReq?.body))).toEqual({
      script: optimalScript,
      voiceId: 'de_DE-thorsten-high',
    });
    expect(panel.textContent).toContain('Voiceover hinzugefügt');
    expect(toast.success).toHaveBeenCalledWith('Voiceover wurde zum Video hinzugefügt');
    expect(mediaChangedSpy).toHaveBeenCalledTimes(1);
    expect(el.querySelectorAll('.ms-card').length).toBe(2);
  });

  it('hides voiceover re-dub panel for REVIEWER and when ffmpeg is unavailable', async () => {
    const video = readyImage({ id: 'vid-ro', kind: 'video', altText: 'Reel' });
    const noFfmpeg = await setup({
      caps: { ...baseCaps, ffmpegAvailable: false },
      items: [video],
    });
    expect(noFfmpeg.el.querySelector('app-media-voiceover-panel')).toBeNull();

    TestBed.resetTestingModule();
    const rev = await setup({
      user: reviewer,
      caps: { ...baseCaps, ffmpegAvailable: true },
      items: [video],
    });
    expect(rev.el.querySelector('app-media-voiceover-panel')).toBeNull();
  });
});
