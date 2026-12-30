import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { DraftAICommentResponse, ReviewEvent } from '../core/models';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { DraftAIComment } from './draft-ai-comment';

describe('DraftAIComment', () => {
  afterEach(() => {
    TestBed.resetTestingModule();
  });

  async function setup(
    opts: {
      canEdit?: boolean;
      status?: 'DRAFT' | 'IN_REVIEW' | 'APPROVED' | 'SCHEDULED' | 'FAILED';
      events?: ReviewEvent[];
      responder?: Responder;
    } = {},
  ) {
    const responder: Responder =
      opts.responder ?? (() => jsonResponse({ target: 'image', comment: 'ok' }, 202));
    const mock = fakeFetch({
      'POST /api/drafts/d-1/ai-comment': responder,
    });

    await TestBed.configureTestingModule({
      imports: [DraftAIComment],
      providers: [{ provide: FETCH, useValue: mock.fetch }],
    }).compileComponents();

    const fixture = TestBed.createComponent(DraftAIComment);
    fixture.componentRef.setInput('draftId', 'd-1');
    fixture.componentRef.setInput('draftVersion', 3);
    fixture.componentRef.setInput('draftStatus', opts.status ?? 'IN_REVIEW');
    fixture.componentRef.setInput('canEdit', opts.canEdit ?? true);
    fixture.componentRef.setInput('events', opts.events ?? []);
    const emitted: DraftAICommentResponse[] = [];
    fixture.componentInstance.commentApplied.subscribe((res) => emitted.push(res));
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();

    return {
      fixture,
      el: fixture.nativeElement as HTMLElement,
      requests: mock.requests,
      emitted,
    };
  }

  it('shows read-only info for reviewers', async () => {
    const { el } = await setup({ canEdit: false });
    expect(el.textContent).toContain('nur lesen');
    expect(el.querySelector('#draft-ai-comment-input')).toBeNull();
  });

  it('fills comment from quick chip and submits image request with provider', async () => {
    const { fixture, el, requests, emitted } = await setup({
      responder: (req) => {
        const body = JSON.parse(String(req.body ?? '{}')) as { comment?: string };
        return jsonResponse(
          {
            target: 'image',
            comment: body.comment ?? '',
            promptUsed: 'Dark gaming server scene at night',
            asset: {
              id: 'asset-99',
              draftId: 'd-1',
              kind: 'image',
              status: 'QUEUED',
              source: 'ai',
              altText: 'Test',
              mimeType: 'image/png',
              sizeBytes: 0,
              selected: false,
              createdAt: '2026-12-30T21:00:00Z',
              updatedAt: '2026-12-30T21:00:00Z',
            },
          },
          202,
        );
      },
    });

    const buttons = [...el.querySelectorAll('button')];
    const chip = buttons.find((b) => b.textContent?.includes('Anderes Bild (Szene)'));
    expect(chip).toBeTruthy();
    chip?.click();
    fixture.detectChanges();

    const select = el.querySelector('#draft-ai-comment-provider') as HTMLSelectElement;
    select.value = 'gemini';
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();

    const genBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Neues Bild erstellen'),
    );
    expect(genBtn?.disabled).toBe(false);
    genBtn?.click();
    await fixture.whenStable();
    fixture.detectChanges();

    expect(requests).toHaveLength(1);
    expect(requests[0].method).toBe('POST');
    expect(requests[0].url).toBe('/api/drafts/d-1/ai-comment');
    const payload = JSON.parse(String(requests[0].body)) as Record<string, unknown>;
    expect(payload).toMatchObject({
      target: 'image',
      provider: 'gemini',
    });
    expect(String(payload['comment'])).toContain('Gaming-Server-Szene');

    expect(emitted).toHaveLength(1);
    expect(el.textContent).toContain('Neues Bild wird mit deinem KI-Kommentar erstellt');
  });

  it('submits video request with voiceover_bed audioMode and resetApproval on approved text rewrite', async () => {
    const { fixture, el, requests } = await setup({
      status: 'APPROVED',
      responder: (req) => {
        const body = JSON.parse(String(req.body ?? '{}')) as { target?: string; comment?: string };
        return jsonResponse(
          {
            target: body.target ?? 'video',
            comment: body.comment ?? '',
            ...(body.target === 'both' ? { textJobId: 'job-1' } : {}),
          },
          202,
        );
      },
    });

    const ta = el.querySelector('#draft-ai-comment-input') as HTMLTextAreaElement;
    ta.value = 'Bitte kürzer und als Reel mit Musikbett';
    ta.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    expect(el.textContent).toContain('Freigabe oder Planung zurückgesetzt');

    const reelBtn = [...el.querySelectorAll('.dac-actions button')].find((b) =>
      b.textContent?.includes('Neues Reel mit Stimme'),
    ) as HTMLButtonElement | undefined;
    reelBtn?.click();
    await fixture.whenStable();
    fixture.detectChanges();

    expect(requests).toHaveLength(1);
    expect(JSON.parse(String(requests[0].body))).toMatchObject({
      target: 'video',
      audioMode: 'voiceover_bed',
      includeVoiceover: true,
    });

    const bothBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Text & Bild neu'),
    );
    bothBtn?.click();
    await fixture.whenStable();
    fixture.detectChanges();

    expect(requests).toHaveLength(2);
    expect(JSON.parse(String(requests[1].body))).toMatchObject({
      target: 'both',
      resetApproval: true,
      version: 3,
    });
  });

  it('lists previous ai_comment events and allows reusing them', async () => {
    const { fixture, el } = await setup({
      events: [
        {
          id: 'ev-1',
          draftId: 'd-1',
          actor: 'alice',
          action: 'ai_comment',
          fromStatus: 'IN_REVIEW',
          toStatus: 'IN_REVIEW',
          comment: '[Bild] Bitte dunkleres Motiv mit Neon-Akzenten',
          draftVersion: 3,
          createdAt: '2026-12-30T20:00:00Z',
        },
      ],
    });

    expect(el.textContent).toContain('Letzte KI-Kommentare');
    expect(el.textContent).toContain('Bitte dunkleres Motiv mit Neon-Akzenten');

    const reuseBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Wiederverwenden'),
    );
    reuseBtn?.click();
    fixture.detectChanges();

    const ta = el.querySelector('#draft-ai-comment-input') as HTMLTextAreaElement;
    expect(ta.value).toBe('Bitte dunkleres Motiv mit Neon-Akzenten');
  });
});
