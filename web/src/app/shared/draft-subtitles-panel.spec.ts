import { TestBed } from '@angular/core/testing';
import { ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { SubtitleResult } from '../core/models';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { DraftSubtitlesPanel } from './draft-subtitles-panel';

const RESULT: SubtitleResult = {
  srt: '1\n00:00:00,000 --> 00:00:02,500\nErster Satz.\n',
  vtt: 'WEBVTT\n\n00:00:00.000 --> 00:00:02.500\nErster Satz.\n',
  cueCount: 1,
  burnedIn: false,
  fallbackReason: 'ffmpeg_not_found',
  ffmpegAvailable: false,
  subtitleAttachment: {
    format: 'srt',
    filename: 'draft-1.srt',
    content: '1\n00:00:00,000 --> 00:00:02,500\nErster Satz.\n',
  },
};

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

function setup(
  inputs: { draftId?: string; script?: string; platform?: string } = {},
  routes: Record<string, Responder> = {},
) {
  const fake = fakeFetch({
    'POST /api/drafts/d1/subtitles': () => jsonResponse(RESULT),
    ...routes,
  });
  const toast = { success: vi.fn(), error: vi.fn() };
  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: ZToast, useValue: toast },
    ],
  });
  const fixture = TestBed.createComponent(DraftSubtitlesPanel);
  fixture.componentRef.setInput('draftId', inputs.draftId ?? 'd1');
  if (inputs.script !== undefined) {
    fixture.componentRef.setInput('script', inputs.script);
  }
  if (inputs.platform !== undefined) {
    fixture.componentRef.setInput('platform', inputs.platform);
  }
  fixture.detectChanges();
  const el = fixture.nativeElement as HTMLElement;
  const button = (label: string) =>
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
  return { fixture, el, button, toast, requests: fake.requests };
}

describe('DraftSubtitlesPanel', () => {
  it('picks platform-appropriate presets by default', () => {
    const yt = setup({ platform: 'youtube' });
    expect((yt.el.querySelector('#sub-preset') as HTMLSelectElement).value).toBe('shorts');
    TestBed.resetTestingModule();

    const ig = setup({ platform: 'instagram' });
    expect((ig.el.querySelector('#sub-preset') as HTMLSelectElement).value).toBe('reels');
    TestBed.resetTestingModule();

    const tt = setup({ platform: 'tiktok' });
    expect((tt.el.querySelector('#sub-preset') as HTMLSelectElement).value).toBe('tiktok');
  });

  it('rejects non-positive duration values without calling the API', async () => {
    const { fixture, el, button, requests } = setup({ script: 'Hallo Welt' });
    const duration = el.querySelector('#sub-duration') as HTMLInputElement;
    duration.value = '0';
    duration.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    button('Untertitel erzeugen')!.click();
    await settle(fixture);

    expect(requests).toEqual([]);
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('positive Zahl in Sekunden');
  });

  it('sends videoPath only when burn-in is enabled and shows generic fallback reasons', async () => {
    const { fixture, el, button, requests } = setup(
      { platform: 'meta', script: 'Reel Text' },
      {
        'POST /api/drafts/d1/subtitles': () =>
          jsonResponse({
            ...RESULT,
            fallbackReason: 'video_not_found',
            ffmpegAvailable: true,
          }),
      },
    );

    const toggle = el.querySelector('z-toggle [role="switch"]') as HTMLElement;
    toggle.click();
    fixture.detectChanges();

    const videoInput = el.querySelector('#sub-video-path') as HTMLInputElement;
    videoInput.value = '  /media/reel.mp4  ';
    videoInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    button('Untertitel erzeugen')!.click();
    await settle(fixture);

    expect(JSON.parse(String(requests[0].body))).toEqual({
      script: 'Reel Text',
      format: 'srt',
      burnIn: true,
      videoPath: '/media/reel.mp4',
      style: { preset: 'reels' },
    });
    expect(el.textContent).toContain('Burn-in nicht ausgeführt');
    expect(el.textContent).toContain('video_not_found');
  });

  it('switches filename and preview when toggling between SRT and VTT', async () => {
    const createObjectURL = vi.fn(() => 'blob:sub-vtt');
    const revokeObjectURL = vi.fn();
    let downloadedName = '';
    const anchorClick = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      downloadedName = this.download;
    });
    const origCreate = URL.createObjectURL;
    const origRevoke = URL.revokeObjectURL;
    URL.createObjectURL = createObjectURL;
    URL.revokeObjectURL = revokeObjectURL;
    try {
      const { fixture, el, button } = setup({ script: 'Erster Satz.' });
      button('Untertitel erzeugen')!.click();
      await settle(fixture);

      const formatSelect = el.querySelector('#sub-format') as HTMLSelectElement;
      formatSelect.value = 'vtt';
      formatSelect.dispatchEvent(new Event('change'));
      fixture.detectChanges();

      expect(el.querySelector('[data-testid="subtitle-preview"]')?.textContent).toContain('WEBVTT');
      button('Herunterladen')!.click();
      expect(downloadedName).toBe('subtitles-d1.vtt');
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:sub-vtt');
    } finally {
      anchorClick.mockRestore();
      URL.createObjectURL = origCreate;
      URL.revokeObjectURL = origRevoke;
    }
  });

  it('ignores stale subtitle responses when draftId changes mid-request', async () => {
    let resolvePending!: (res: Response) => void;
    const { fixture, el, button, toast } = setup(
      { draftId: 'd1', script: 'Alt' },
      {
        'POST /api/drafts/d1/subtitles': () =>
          new Promise<Response>((resolve) => {
            resolvePending = resolve;
          }),
      },
    );

    button('Untertitel erzeugen')!.click();
    fixture.detectChanges();

    fixture.componentRef.setInput('draftId', 'd2');
    fixture.detectChanges();

    resolvePending(jsonResponse(RESULT));
    await settle(fixture);

    expect(el.querySelector('[data-testid="subtitle-result"]')).toBeNull();
    expect(toast.success).not.toHaveBeenCalled();
  });

  it('reports server errors and missing clipboard support cleanly', async () => {
    const { fixture, el, button } = setup(
      { script: 'Text' },
      {
        'POST /api/drafts/d1/subtitles': () =>
          jsonResponse({ error: { code: 'invalid', message: 'Skript fehlt.' } }, 422),
      },
    );
    button('Untertitel erzeugen')!.click();
    await settle(fixture);
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Skript fehlt.');

    TestBed.resetTestingModule();
    vi.stubGlobal('navigator', { ...globalThis.navigator, clipboard: undefined });
    try {
      const ok = setup({ script: 'Text' });
      ok.button('Untertitel erzeugen')!.click();
      await settle(ok.fixture);
      ok.button('Kopieren')!.click();
      await Promise.resolve();
      expect(ok.toast.error).toHaveBeenCalledWith('Untertitel konnten nicht kopiert werden');
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
