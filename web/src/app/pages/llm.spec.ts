import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { Responder, fakeFetch, jsonResponse } from '../core/testing';
import { LlmPage } from './llm';

const editor: User = {
  id: 'u1',
  username: 'eva',
  displayName: 'Eva',
  role: 'EDITOR',
  active: true,
  createdAt: '2026-01-01T00:00:00Z',
};

async function setup(stats: Responder) {
  const fake = fakeFetch({
    'GET /api/llm/adapters': () =>
      jsonResponse([
        {
          id: 'claude',
          displayName: 'Claude Code',
          preset: 'claude',
          enabled: true,
          vendor: { name: 'Anthropic', termsUrl: 'https://example.invalid' },
          state: { health: 'UP' },
        },
      ]),
    'GET /api/llm/stats': stats,
    'GET /api/llm/jobs': () =>
      jsonResponse([
        {
          id: 'j1',
          task: 'draft',
          status: 'FAILED',
          strategy: 'single',
          request: {},
          createdAt: new Date(Date.now() - 300_000).toISOString(),
        },
      ]),
  });
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  TestBed.inject(Session).user.set(editor);
  const fixture = TestBed.createComponent(LlmPage);
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
  return { el: fixture.nativeElement as HTMLElement, requests: fake.requests };
}

describe('LlmPage statistics', () => {
  it('shows totals and rates the error rate as a word', async () => {
    const { el, requests } = await setup(() =>
      jsonResponse([
        {
          adapter: 'claude',
          calls: 30,
          success: 27,
          errors: 3,
          limit: 1,
          timeouts: 1,
          avgDurationMs: 1200,
        },
        {
          adapter: 'codex',
          calls: 10,
          success: 10,
          errors: 0,
          limit: 0,
          timeouts: 0,
          avgDurationMs: 800,
        },
      ]),
    );
    const text = el.textContent ?? '';
    expect(requests.some((r) => r.url.includes('/api/llm/stats?days=7'))).toBe(true);
    expect(text).toContain('in den letzten 7 Tagen');
    expect(text).toContain('7,5\u00a0%'); // 3 of 40
    expect(text).toContain('Erhöht'); // claude 10 %
    expect(text).toContain('Unauffällig'); // codex 0 %
    expect(text).toContain('Claude Code'); // id resolved to display name
    expect(text).toContain('1,1\u00a0s'); // weighted mean
    expect(text).toContain('vor 5 Minuten');
  });

  it('shows an empty state without calls', async () => {
    const { el } = await setup(() => jsonResponse([]));
    expect(el.textContent).toContain('Keine Aufrufe im Zeitraum');
  });

  it('shows an error with retry when statistics fail', async () => {
    const { el } = await setup(() =>
      jsonResponse({ error: { code: 'internal', message: 'kaputt' } }, 500),
    );
    expect(el.textContent).toContain('Die Nutzung ist nicht geladen');
  });
});

describe('LlmPage calls', () => {
  it('pages older calls with createdAt and id, so equal timestamps are not skipped', async () => {
    const at = '2026-12-07T09:00:00.123456Z';
    const call = (i: number) => ({
      id: `c${String(i).padStart(3, '0')}`,
      jobId: 'j1',
      task: 'drafts',
      adapter: 'claude',
      attempt: 1,
      isCorrection: false,
      prompt: '',
      status: 'SUCCESS',
      durationMs: 10,
      createdAt: at,
    });
    const fake = fakeFetch({
      'GET /api/llm/adapters': () => jsonResponse([]),
      'GET /api/llm/stats': () => jsonResponse([]),
      'GET /api/llm/jobs': () => jsonResponse([]),
      'GET /api/llm/calls': () => jsonResponse(Array.from({ length: 50 }, (_, i) => call(i))),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set({ ...editor, role: 'ADMIN' });
    const fixture = TestBed.createComponent(LlmPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    const more = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Ältere Aufrufe laden'),
    );
    expect(more).toBeDefined();
    more!.click();
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const older = fake.requests.filter((r) => r.url.startsWith('/api/llm/calls?')).at(-1)!;
    const query = new URLSearchParams(older.url.split('?')[1]);
    expect(query.get('before')).toBe(at);
    expect(query.get('beforeId')).toBe('c049');
  });
});
