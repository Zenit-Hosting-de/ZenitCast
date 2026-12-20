import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { AdapterHealth, Role, User } from '../core/models';
import { Session } from '../core/session';
import {
  RecordedRequest,
  Responder,
  emptyResponse,
  fakeFetch,
  jsonResponse,
} from '../core/testing';
import { InstallDialog, LlmPage } from './llm';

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

describe('LlmPage actions', () => {
  async function render(
    role: Role,
    health: AdapterHealth,
    routes: Record<string, Responder> = {},
    dialog: { open?: unknown; confirm?: boolean } = {},
  ) {
    const fake = fakeFetch({
      'GET /api/llm/adapters': () =>
        jsonResponse([
          {
            id: 'claude',
            displayName: 'Claude Code',
            preset: 'claude',
            enabled: true,
            vendor: { name: 'Anthropic', termsUrl: 'https://example.invalid' },
            state: { adapter: 'claude', health, updatedAt: '2026-12-07T09:00:00Z' },
          },
        ]),
      'GET /api/llm/stats': () => jsonResponse([]),
      'GET /api/llm/calls': () => jsonResponse([]),
      'GET /api/llm/jobs': () =>
        jsonResponse([
          {
            id: 'j1',
            task: 'draft',
            status: 'FAILED',
            strategy: 'single',
            request: {},
            createdAt: '2026-12-07T09:00:00Z',
          },
        ]),
      ...routes,
    });
    const toast = { success: vi.fn(), error: vi.fn(), show: vi.fn() };
    const zDialog = {
      open: vi.fn(() => ({ closed: of(dialog.open) })),
      confirm: vi.fn(() => of(dialog.confirm ?? true)),
    };
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZToast, useValue: toast },
        { provide: ZDialog, useValue: zDialog },
      ],
    });
    TestBed.inject(Session).user.set({ ...editor, role });
    const fixture = TestBed.createComponent(LlmPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const button = (label: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.trim().startsWith(label));
    const click = async (label: string) => {
      button(label)!.click();
      await settle();
    };
    const sent = (method: string, url: string): RecordedRequest[] =>
      fake.requests.filter((r) => r.method === method && r.url.split('?')[0] === url);
    return { fixture, el, button, click, sent, settle, toast, zDialog };
  }

  it('shows adapter actions only to admins and job retries only to editors', async () => {
    const reviewer = await render('REVIEWER', 'UP');
    expect(reviewer.button('Prüfen')).toBeUndefined();
    expect(reviewer.button('Token hinterlegen')).toBeUndefined();
    expect(reviewer.button('Erneut versuchen')).toBeUndefined();
    expect(reviewer.el.textContent).not.toContain('Aufruf-Log');
    expect(reviewer.sent('GET', '/api/llm/calls')).toEqual([]);
    TestBed.resetTestingModule();

    const editorView = await render('EDITOR', 'UP');
    expect(editorView.button('Prüfen')).toBeUndefined();
    expect(editorView.button('Erneut versuchen')).toBeDefined();
  });

  it('offers only the installation while the CLI is missing', async () => {
    const { button } = await render('ADMIN', 'NOT_INSTALLED');
    expect(button('Installieren')).toBeDefined();
    expect(button('Anmelden')).toBeUndefined();
    expect(button('Entfernen')).toBeUndefined();
  });

  it('stores the token entered in the dialog', async () => {
    const { click, sent, toast } = await render(
      'ADMIN',
      'UP',
      { 'PUT /api/llm/adapters/claude/token': () => emptyResponse() },
      { open: 'sk-geheim' },
    );
    await click('Token hinterlegen');
    expect(JSON.parse(String(sent('PUT', '/api/llm/adapters/claude/token')[0].body))).toEqual({
      token: 'sk-geheim',
    });
    expect(toast.success).toHaveBeenCalledWith('Token gespeichert');
    expect(sent('GET', '/api/llm/adapters').length).toBe(2);
  });

  it('removes the CLI only after confirmation', async () => {
    const { click, sent, zDialog } = await render('ADMIN', 'UP', {}, { confirm: false });
    await click('Entfernen');
    expect(zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({ title: 'Claude Code entfernen?', danger: true }),
    );
    expect(sent('POST', '/api/llm/adapters/claude/uninstall')).toEqual([]);
  });

  it('reports the probe result as a warning when the adapter is not up', async () => {
    const { click, toast } = await render('ADMIN', 'UP', {
      'POST /api/llm/adapters/claude/probe': () =>
        jsonResponse({ adapter: 'claude', health: 'DOWN', updatedAt: '2026-12-07T09:00:00Z' }),
    });
    await click('Prüfen');
    expect(toast.show).toHaveBeenCalledWith(expect.stringMatching(/^Claude Code: /), {
      status: 'warning',
    });
  });

  it('shows why an adapter is not logged in and what to do', async () => {
    const { el } = await render('ADMIN', 'NOT_LOGGED_IN', {
      'GET /api/llm/adapters': () =>
        jsonResponse([
          {
            id: 'claude',
            displayName: 'Claude Code',
            preset: 'claude',
            enabled: true,
            vendor: { name: 'Anthropic', termsUrl: 'https://example.invalid' },
            state: {
              adapter: 'claude',
              health: 'NOT_LOGGED_IN',
              lastProbeMessage: 'Invalid API key · Please run /login',
              updatedAt: '2026-12-07T09:00:00Z',
            },
          },
        ]),
    });
    const facts = el.querySelector('dl.app-facts')?.textContent ?? '';
    expect(facts).toContain('Letzte Prüfung');
    expect(facts).toContain('Invalid API key · Please run /login');
    const text = el.textContent ?? '';
    expect(text).toContain('Klick auf Anmelden oder hinterlege ein Token.');
    const alert = el.querySelector('z-alert');
    expect(alert?.getAttribute('class')).toContain('z-alert--info');
    expect(alert?.textContent).toContain('Installieren');
    expect(alert?.textContent).toContain('Anmelden');
  });

  it('hides the probe reason and the order hint while the adapter is up', async () => {
    const { el } = await render('ADMIN', 'UP');
    expect(el.textContent).not.toContain('Letzte Prüfung');
    expect(el.querySelector('z-alert')).toBeNull();
  });

  it('includes the probe message in the toast', async () => {
    const { click, toast } = await render('ADMIN', 'UP', {
      'POST /api/llm/adapters/claude/probe': () =>
        jsonResponse({
          adapter: 'claude',
          health: 'UNREACHABLE',
          lastProbeMessage: 'exec: claude: not found',
          updatedAt: '2026-12-07T09:00:00Z',
        }),
    });
    await click('Prüfen');
    expect(toast.show).toHaveBeenCalledWith(
      'Claude Code: Nicht erreichbar – exec: claude: not found',
      { status: 'warning' },
    );
  });

  it('points admins to the settings when no adapter is configured', async () => {
    const admin = await render('ADMIN', 'UP', { 'GET /api/llm/adapters': () => jsonResponse([]) });
    expect(admin.el.querySelector('a[href="/settings"]')).toBeTruthy();
    TestBed.resetTestingModule();

    const other = await render('EDITOR', 'UP', { 'GET /api/llm/adapters': () => jsonResponse([]) });
    expect(other.el.querySelector('a[href="/settings"]')).toBeNull();
    expect(other.el.textContent).toContain('Bitte einen Admin,');
  });

  it('lifts a pause', async () => {
    const { click, sent, toast } = await render('ADMIN', 'PAUSED', {
      'POST /api/llm/adapters/claude/unpause': () => emptyResponse(),
    });
    await click('Pause aufheben');
    expect(sent('POST', '/api/llm/adapters/claude/unpause').length).toBe(1);
    expect(toast.success).toHaveBeenCalledWith('Pause von Claude Code aufgehoben');
  });

  it('uploads the chosen credentials archive for the adapter', async () => {
    const { el, click, settle, sent, toast } = await render('ADMIN', 'UP', {
      'POST /api/llm/adapters/claude/credentials': () => emptyResponse(),
    });
    const input = el.querySelector('input[type="file"]') as HTMLInputElement;
    const pick = vi.spyOn(input, 'click').mockImplementation(() => undefined);
    await click('Zugangsdaten hochladen');
    expect(pick).toHaveBeenCalled();
    Object.defineProperty(input, 'files', { value: [new File(['x'], 'claude.tar.gz')] });
    input.dispatchEvent(new Event('change'));
    await settle();
    const body = sent('POST', '/api/llm/adapters/claude/credentials')[0].body as FormData;
    expect((body.get('archive') as File).name).toBe('claude.tar.gz');
    expect(toast.success).toHaveBeenCalledWith('Zugangsdaten für Claude Code hochgeladen');
  });

  it('retries a failed job and reports errors', async () => {
    const { click, sent, toast } = await render('EDITOR', 'UP', {
      'POST /api/llm/jobs/j1/retry': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Job läuft schon.' } }, 409),
    });
    await click('Erneut versuchen');
    expect(sent('POST', '/api/llm/jobs/j1/retry').length).toBe(1);
    expect(toast.error).toHaveBeenCalledWith('Job läuft schon.');
  });

  it('shows readiness summary, non-admin alert when none ready, and single disabled badge', async () => {
    const disabled = await render('EDITOR', 'UP', {
      'GET /api/llm/adapters': () =>
        jsonResponse([
          {
            id: 'claude',
            displayName: 'Claude Code',
            preset: 'claude',
            enabled: false,
            vendor: { name: 'Anthropic', termsUrl: 'https://example.invalid' },
            state: { adapter: 'claude', health: 'UP', updatedAt: '2026-12-07T09:00:00Z' },
          },
        ]),
    });
    expect(disabled.el.textContent).toContain('0 von 1 Adaptern bereit (1 deaktiviert)');
    expect(disabled.el.querySelector('z-alert')?.textContent).toContain('Noch ist kein Adapter bereit.');
    expect(disabled.el.querySelector('z-alert')?.textContent).toContain('Bitte einen Admin');
    const cardBadges = [...disabled.el.querySelectorAll('z-panel .z-cluster z-badge')].map((b) =>
      b.textContent?.trim(),
    );
    expect(cardBadges).toEqual(['Deaktiviert']);
    expect(disabled.el.textContent).toContain('Letzter Prüfstatus');
  });

  it('resets call log filters with one click', async () => {
    const { el, settle, sent } = await render('ADMIN', 'UP');
    const statusSelect = el.querySelector('#calls-status') as HTMLSelectElement;
    statusSelect.value = 'ERROR';
    statusSelect.dispatchEvent(new Event('change'));
    await settle();

    const resetBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Filter zurücksetzen',
    );
    expect(resetBtn).toBeDefined();
    resetBtn!.click();
    await settle();

    expect(statusSelect.value).toBe('');
    expect(
      [...el.querySelectorAll('button')].some((b) => b.textContent?.trim() === 'Filter zurücksetzen'),
    ).toBe(false);
    expect(sent('GET', '/api/llm/calls').length).toBeGreaterThanOrEqual(2);
  });

  it('keeps loaded call log entries visible when loading older calls fails', async () => {
    const at = '2026-12-07T09:00:00.123456Z';
    const call = (i: number) => ({
      id: `c${String(i).padStart(3, '0')}`,
      jobId: 'j1',
      task: 'drafts',
      adapter: 'claude',
      attempt: 1,
      isCorrection: false,
      prompt: 'hi',
      status: 'SUCCESS',
      durationMs: 10,
      createdAt: at,
    });
    const { el, button, settle } = await render('ADMIN', 'UP', {
      'GET /api/llm/calls': (req) =>
        req.url.includes('before=')
          ? jsonResponse({ error: { code: 'internal', message: 'Fehler beim Laden' } }, 500)
          : jsonResponse(Array.from({ length: 50 }, (_, i) => call(i))),
    });
    expect(el.querySelectorAll('z-disclosure').length).toBe(50);

    button('Ältere Aufrufe laden')!.click();
    await settle();

    expect(el.querySelectorAll('z-disclosure').length).toBe(50);
    expect(el.textContent).toContain('Ältere Aufrufe konnten nicht geladen werden');
  });

  it('shows a load error when adapters fail to load', async () => {
    const { el } = await render('ADMIN', 'UP', {
      'GET /api/llm/adapters': () =>
        jsonResponse({ error: { code: 'internal', message: 'Adapter down' } }, 500),
    });
    expect(el.querySelector('app-load-error')?.textContent).toContain('Adapter down');
  });

  it('guards against duplicate retries while a job retry is running', async () => {
    let finish!: (res: Response) => void;
    const { button, sent, settle } = await render('EDITOR', 'UP', {
      'POST /api/llm/jobs/j1/retry': () => new Promise<Response>((r) => (finish = r)),
    });
    const retryBtn = button('Erneut versuchen')!;
    retryBtn.click();
    await Promise.resolve();
    retryBtn.click();
    expect(sent('POST', '/api/llm/jobs/j1/retry').length).toBe(1);
    finish(emptyResponse());
    await settle();
  });

  it('guards install and uninstall against duplicate clicks and disables conflicting buttons', async () => {
    let finishInstall!: (res: Response) => void;
    let finishUninstall!: (res: Response) => void;
    const { fixture, button, sent, settle } = await render(
      'ADMIN',
      'UP',
      {
        'POST /api/llm/adapters/claude/install': () =>
          new Promise<Response>((r) => (finishInstall = r)),
        'POST /api/llm/adapters/claude/uninstall': () =>
          new Promise<Response>((r) => (finishUninstall = r)),
      },
      { open: true, confirm: true },
    );

    const updateBtn = button('Aktualisieren')!;
    const removeBtn = button('Entfernen')!;
    updateBtn.click();
    fixture.detectChanges();
    expect(updateBtn.disabled).toBe(true);
    expect(removeBtn.disabled).toBe(true);
    updateBtn.click();
    expect(sent('POST', '/api/llm/adapters/claude/install').length).toBe(1);
    finishInstall(jsonResponse({ sessionId: 's-inst' }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(updateBtn.disabled).toBe(false);
    });
    expect(removeBtn.disabled).toBe(false);

    removeBtn.click();
    fixture.detectChanges();
    expect(removeBtn.disabled).toBe(true);
    expect(updateBtn.disabled).toBe(true);
    removeBtn.click();
    expect(sent('POST', '/api/llm/adapters/claude/uninstall').length).toBe(1);
    finishUninstall(jsonResponse({ sessionId: 's-uninst' }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(removeBtn.disabled).toBe(false);
    });
    await settle();
  });

  it('clears uploadFor immediately before the upload request finishes', async () => {
    let finishUpload!: (res: Response) => void;
    const { el, click, settle, sent } = await render('ADMIN', 'UP', {
      'POST /api/llm/adapters/claude/credentials': () =>
        new Promise<Response>((r) => (finishUpload = r)),
    });
    const input = el.querySelector('input[type="file"]') as HTMLInputElement;
    vi.spyOn(input, 'click').mockImplementation(() => undefined);
    await click('Zugangsdaten hochladen');
    Object.defineProperty(input, 'files', {
      configurable: true,
      value: [new File(['a'], 'a.tar.gz')],
    });
    input.dispatchEvent(new Event('change'));
    await Promise.resolve();

    // Dispatching another change event while first upload is still in flight must be ignored
    // because uploadFor was cleared immediately.
    input.dispatchEvent(new Event('change'));
    await Promise.resolve();
    expect(sent('POST', '/api/llm/adapters/claude/credentials').length).toBe(1);
    finishUpload(emptyResponse());
    await settle();
  });
});

describe('InstallDialog', () => {
  it('renders https vendor terms links and suppresses unsafe protocols', async () => {
    const adapter = (termsUrl: string) => ({
      id: 'claude',
      displayName: 'Claude Code',
      preset: 'claude',
      enabled: true,
      vendor: { name: 'Anthropic', termsUrl },
      state: { adapter: 'claude', health: 'NOT_INSTALLED' as AdapterHealth, updatedAt: '' },
    });
    const renderDialog = async (termsUrl: string) => {
      TestBed.resetTestingModule();
      TestBed.configureTestingModule({
        providers: [
          { provide: DIALOG_DATA, useValue: adapter(termsUrl) },
          { provide: DialogRef, useValue: { close: vi.fn() } },
        ],
      });
      const fixture = TestBed.createComponent(InstallDialog);
      fixture.detectChanges();
      await fixture.whenStable();
      return fixture.nativeElement as HTMLElement;
    };

    const safeEl = await renderDialog('https://example.invalid/terms');
    const link = safeEl.querySelector('a');
    expect(link?.getAttribute('href')).toBe('https://example.invalid/terms');
    expect(link?.getAttribute('rel')).toBe('noopener noreferrer');

    const unsafeEl = await renderDialog('javascript:alert(1)');
    expect(unsafeEl.querySelector('a')).toBeNull();
  });
});
