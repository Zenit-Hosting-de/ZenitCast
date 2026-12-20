import { Provider } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { By } from '@angular/platform-browser';
import { provideRouter } from '@angular/router';
import { Observable, Subject, of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { MediaAsset, PlatformDraft, User } from '../core/models';
import { Session } from '../core/session';
import { RecordedRequest, Responder, fakeFetch, jsonResponse } from '../core/testing';
import { ReviewEditorPage } from './review-editor';

const NOW = '2026-12-07T09:00:00Z';

const admin: User = {
  id: 'u1',
  username: 'admin',
  displayName: 'Admin',
  role: 'ADMIN',
  active: true,
  createdAt: NOW,
};

function draft(over: Partial<PlatformDraft>): PlatformDraft {
  return {
    id: 'd1',
    postId: 'p1',
    platform: 'x',
    variantNo: 1,
    adapter: 'claude',
    text: 'Kurz.',
    hashtags: [],
    linkUrl: '',
    status: 'IN_REVIEW',
    version: 1,
    selected: true,
    warnings: [],
    createdAt: NOW,
    updatedAt: NOW,
    updatedBy: 'system',
    ...over,
  } as PlatformDraft;
}

async function setup(
  main: PlatformDraft,
  options: {
    variants?: PlatformDraft[];
    validation?: unknown[];
    publishedUrl?: string;
    routes?: Record<string, Responder>;
    providers?: Provider[];
    user?: User;
  } = {},
) {
  const variants = options.variants ?? [main];
  const fake = fakeFetch({
    [`GET /api/drafts/${main.id}`]: () =>
      jsonResponse({
        draft: main,
        post: { id: 'p1', ideaId: 'i1', targetUrl: '', createdAt: NOW },
        idea: { id: 'i1', title: 'Idee' },
        variants,
        events: [],
        validation: options.validation ?? [],
        ...(options.publishedUrl !== undefined ? { publishedUrl: options.publishedUrl } : {}),
      }),
    'GET /api/drafts': () => jsonResponse(variants),
    'GET /api/platforms': () =>
      jsonResponse([
        {
          id: 'x',
          displayName: 'X',
          capabilities: { maxLength: 280, linkLength: 23 },
          auth: 'oauth',
        },
        {
          id: 'discord',
          displayName: 'Discord',
          capabilities: { maxLength: 2000 },
          auth: 'webhook',
        },
      ]),
    ...options.routes,
  });
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]),
      { provide: FETCH, useValue: fake.fetch },
      ...(options.providers ?? []),
    ],
  });
  TestBed.inject(Session).user.set(options.user ?? admin);
  const fixture = TestBed.createComponent(ReviewEditorPage);
  fixture.componentRef.setInput('id', main.id);
  await settle(fixture);
  return { fixture, el: fixture.nativeElement as HTMLElement, requests: fake.requests };
}

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

function counter(el: HTMLElement): string {
  return el.querySelector('[data-testid="draft-counter"]')?.textContent?.trim() ?? '';
}

function button(el: HTMLElement, name: string): HTMLButtonElement {
  const b = [...el.querySelectorAll('button')].find((x) => x.textContent?.trim() === name);
  if (!b) {
    throw new Error(`no button ${name}`);
  }
  return b;
}

async function type(fixture: Awaited<ReturnType<typeof setup>>['fixture'], text: string) {
  const area = (fixture.nativeElement as HTMLElement).querySelector(
    'textarea',
  ) as HTMLTextAreaElement;
  area.value = text;
  area.dispatchEvent(new Event('input'));
  await settle(fixture);
}

describe('ReviewEditorPage', () => {
  it('loads the sibling drafts filtered by the post on the server', async () => {
    const { requests } = await setup(draft({}));
    const list = requests.find((r) => r.method === 'GET' && r.url.startsWith('/api/drafts?'));
    expect(list?.url).toContain('postId=p1');
  });

  it('stays editable when the sibling drafts fail to load', async () => {
    const { fixture, el } = await setup(draft({}), {
      routes: { 'GET /api/drafts': () => jsonResponse({ error: 'kaputt' }, 500) },
    });
    expect(el.textContent).toContain('Idee');
    await type(fixture, 'Neuer Text');
    expect(button(el, 'Speichern').disabled).toBe(false);
  });

  it('shows the draft when the platforms fail to load', async () => {
    const { el } = await setup(draft({ text: 'Kurz.' }), {
      routes: { 'GET /api/platforms': () => jsonResponse({ error: 'kaputt' }, 500) },
    });
    expect(el.textContent).toContain('Idee');
    expect(el.querySelector('textarea')?.value).toBe('Kurz.');
  });

  it('counts the rendered post with links as 23 characters on X', async () => {
    const { el } = await setup(
      draft({ text: 'Neu', hashtags: ['zenit'], linkUrl: 'https://example.org/' + 'a'.repeat(60) }),
    );
    // "Neu" + 2 + 23 + 2 + "#zenit"
    expect(counter(el)).toBe('36 / 280');
    expect(el.textContent).toContain('Links zählen pauschal 23 Zeichen.');
  });

  it('warns from 90 % and blocks approval over the limit', async () => {
    const { fixture, el } = await setup(draft({}));
    expect(button(el, 'Freigeben').disabled).toBe(false);

    await type(fixture, 'a'.repeat(252));
    expect(counter(el)).toBe('252 / 280');
    expect(el.textContent).toContain('Fast am Limit');
    expect(el.textContent).toContain('noch 28 Zeichen frei');

    await type(fixture, 'a'.repeat(290));
    expect(counter(el)).toBe('290 / 280');
    expect(el.textContent).toContain('Dein Post ist 10 Zeichen zu lang.');
    expect(el.querySelector('textarea')?.getAttribute('aria-invalid')).toBe('true');
    expect(el.querySelector('[role="status"]')?.textContent).toContain('zu lang');
    expect(button(el, 'Freigeben').disabled).toBe(true);
  });

  it('counts against the limit of the draft account, as the server validates', async () => {
    const { el, requests } = await setup(
      draft({ platform: 'mastodon', accountId: 'acc-1', text: 'a'.repeat(600) }),
      {
        routes: {
          'GET /api/platforms': (req) =>
            jsonResponse([
              {
                id: 'mastodon',
                displayName: 'Mastodon',
                capabilities: { maxLength: req.url.includes('accountId=acc-1') ? 5000 : 500 },
                auth: 'oauth',
              },
            ]),
        },
      },
    );
    expect(requests.some((r) => r.url === '/api/platforms?accountId=acc-1')).toBe(true);
    expect(counter(el)).toBe('600 / 5.000');
    expect(button(el, 'Freigeben').disabled).toBe(false);
  });

  it('shows the validation messages of the server', async () => {
    const { el } = await setup(
      draft({ warnings: [{ code: 'TOO_LONG', message: 'Zu lang laut Server.' }] }),
      {
        validation: [
          { code: 'TOO_LONG', message: 'Zu lang laut Server.' },
          { code: 'LINK', message: 'Kein gültiger Link.' },
        ],
      },
    );
    expect(el.textContent).toContain('Prüfung für X');
    expect(el.textContent).toContain('Kein gültiger Link.');
    // The same finding is listed once, not again under the draft hints.
    expect(el.textContent?.split('Zu lang laut Server.').length).toBe(2);
    expect(el.textContent).not.toContain('Hinweise zum Entwurf');
  });

  it('keeps unsaved text when choosing another variant', async () => {
    const main = draft({ id: 'd1', variantNo: 1, selected: true, text: 'Erste Fassung' });
    const other = draft({ id: 'd2', variantNo: 2, selected: false, text: 'Zweite Fassung' });
    const { fixture, el } = await setup(main, {
      variants: [main, other],
      routes: { 'POST /api/drafts/d2/select': () => jsonResponse({ ...other, selected: true }) },
    });
    await type(fixture, 'Ungespeichert');
    const select = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Diese Variante wählen'),
    )!;
    expect(select.disabled).toBe(true);
    select.click();
    await settle(fixture);
    expect(el.querySelector('textarea')?.value).toBe('Ungespeichert');
  });

  it('does not regenerate over unsaved text', async () => {
    const { fixture, el } = await setup(draft({}));
    expect(button(el, 'Neu erzeugen').disabled).toBe(false);
    await type(fixture, 'Ungespeichert');
    expect(button(el, 'Neu erzeugen').disabled).toBe(true);
  });

  it('warns that regenerating replaces the text and revokes a plan', async () => {
    const { fixture, el } = await setup(
      draft({ status: 'SCHEDULED', approvedVersion: 1 } as Partial<PlatformDraft>),
    );
    button(el, 'Neu erzeugen').click();
    await settle(fixture);
    const dialog = document.querySelector('app-text-dialog')?.textContent ?? '';
    expect(dialog).toContain('Der bisherige Text wird nicht aufbewahrt.');
    expect(dialog).toContain('geplante Termine werden abgesagt');
    expect(dialog).not.toContain('bleibt im Verlauf');
  });

  it('confirms withdrawing the approval before regenerating a planned draft', async () => {
    const main = draft({
      status: 'SCHEDULED',
      approvedVersion: 2,
      version: 2,
    } as Partial<PlatformDraft>);
    const mocks = actionMocks({ open: '' });
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: { 'POST /api/drafts/d1/regenerate': () => jsonResponse({ jobId: 'j1' }) },
    });
    button(el, 'Neu erzeugen').click();
    await settle(fixture);
    const config = (mocks.zDialog.open.mock.calls[0] as unknown[])[1] as {
      data: Record<string, unknown>;
    };
    expect(config.data).toEqual(
      expect.objectContaining({ confirmLabel: 'Freigabe aufheben und neu erzeugen', danger: true }),
    );
    const sent = requests.filter(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/regenerate',
    );
    expect(JSON.parse(String(sent[0].body))).toEqual({ resetApproval: true, version: 2 });
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(2);
  });

  it('regenerates a draft in review without touching an approval', async () => {
    const mocks = actionMocks({ open: 'kürzer' });
    const { fixture, el, requests } = await setup(draft({}), {
      providers: mocks.providers,
      routes: { 'POST /api/drafts/d1/regenerate': () => jsonResponse({ jobId: 'j1' }) },
    });
    button(el, 'Neu erzeugen').click();
    await settle(fixture);
    const sent = requests.filter(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/regenerate',
    );
    expect(JSON.parse(String(sent[0].body))).toEqual({ hint: 'kürzer' });
  });

  it('approves only the selected variant', async () => {
    const main = draft({ id: 'd1', variantNo: 1, selected: false });
    const other = draft({ id: 'd2', variantNo: 2, selected: true });
    const { el } = await setup(main, { variants: [other] });
    expect(button(el, 'Freigeben').disabled).toBe(true);
    expect(el.textContent).toContain('Nicht die gewählte Variante');
  });

  it('compares variants side by side and selects one', async () => {
    const main = draft({ id: 'd1', variantNo: 1, selected: true, text: 'Erste Fassung' });
    const other = draft({
      id: 'd2',
      variantNo: 2,
      adapter: 'codex',
      selected: false,
      text: 'Zweite Fassung',
    });
    const { fixture, el, requests } = await setup(main, {
      variants: [other, main],
      routes: { 'POST /api/drafts/d2/select': () => jsonResponse({ ...other, selected: true }) },
    });
    const panels = [...el.querySelectorAll('.app-compare z-panel')];
    expect(panels.map((p) => p.querySelector('h3')?.textContent?.trim())).toEqual([
      'Variante 1',
      'Variante 2',
    ]);
    expect(panels[1].textContent).toContain('Zweite Fassung');
    expect(panels[1].textContent).toContain('14 / 280');

    const select = [...panels[1].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Diese Variante wählen'),
    );
    expect(select).toBeTruthy();
    expect(select!.getAttribute('aria-describedby')).toBe('variant-meta-d2');
    expect(panels[0].querySelector('button')).toBeNull();

    select!.click();
    await settle(fixture);
    expect(requests.some((r) => r.method === 'POST' && r.url === '/api/drafts/d2/select')).toBe(
      true,
    );
  });

  it('shows no comparison for a single variant', async () => {
    const { el } = await setup(draft({}));
    expect(el.querySelector('.app-compare')).toBeNull();
  });

  it('approves only the version the reviewer saw', async () => {
    const main = draft({ version: 3 });
    const { fixture, el, requests } = await setup(main, {
      routes: {
        'POST /api/drafts/d1/approve': () => jsonResponse({ ...main, status: 'APPROVED' }),
      },
    });
    button(el, 'Freigeben').click();
    await settle(fixture);
    const confirm = [...document.querySelectorAll('app-text-dialog button')].find(
      (b) => b.textContent?.trim() === 'Freigeben',
    ) as HTMLButtonElement;
    confirm.click();
    await settle(fixture);
    const approve = requests.find((r) => r.url === '/api/drafts/d1/approve');
    expect(JSON.parse(String(approve?.body))).toEqual({ version: 3 });
  });

  it('saves with the version that was edited', async () => {
    const main = draft({ version: 4 });
    const { fixture, el, requests } = await setup(main, {
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, version: 5 }) },
    });
    await type(fixture, 'Neuer Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    const patch = requests.find((r) => r.method === 'PATCH');
    expect(JSON.parse(String(patch?.body))).toEqual(
      expect.objectContaining({ text: 'Neuer Text', version: 4 }),
    );
  });

  it('reloads after planning a series with no entry in the horizon yet', async () => {
    const main = draft({ status: 'APPROVED', approvedVersion: 1 } as Partial<PlatformDraft>);
    const { fixture, el, requests } = await setup(main, {
      routes: {
        'GET /api/slots/next': () => jsonResponse({ plannedAt: '2027-01-20T18:00:00Z' }),
        'POST /api/drafts/d1/schedule': () => jsonResponse([]),
      },
    });
    button(el, 'Einplanen').click();
    await settle(fixture);
    const confirm = [...document.querySelectorAll('app-schedule-dialog button')].find(
      (b) => b.textContent?.trim() === 'Einplanen',
    ) as HTMLButtonElement;
    confirm.click();
    await settle(fixture);
    expect(requests.some((r) => r.url === '/api/drafts/d1/schedule')).toBe(true);
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(2);
  });
});

/** A scripted dialog and toast for the reject and unschedule actions. */
function actionMocks(dialog: { open?: string; confirm?: boolean } = {}) {
  const toast = { show: vi.fn(), success: vi.fn(), error: vi.fn() };
  const zDialog = {
    open: vi.fn(() => ({ closed: of(dialog.open) })),
    confirm: vi.fn(() => of(dialog.confirm ?? true)),
  };
  return {
    toast,
    zDialog,
    providers: [
      { provide: ZToast, useValue: toast },
      { provide: ZDialog, useValue: zDialog },
    ],
  };
}

const reviewer: User = { ...admin, id: 'u2', username: 'rev', role: 'REVIEWER' };
const editor: User = { ...admin, id: 'u3', username: 'ed', role: 'EDITOR' };

describe('ReviewEditorPage reject', () => {
  function posts(requests: RecordedRequest[], url: string) {
    return requests.filter((r) => r.method === 'POST' && r.url === url);
  }

  it('is offered to reviewers only, for drafts in review', async () => {
    const asEditor = await setup(draft({}), { user: editor });
    expect(() => button(asEditor.el, 'Ablehnen')).toThrow();
    TestBed.resetTestingModule();
    const asReviewer = await setup(draft({}), { user: reviewer });
    expect(button(asReviewer.el, 'Ablehnen').disabled).toBe(false);
    TestBed.resetTestingModule();
    const approved = await setup(draft({ status: 'APPROVED' } as Partial<PlatformDraft>), {
      user: reviewer,
    });
    expect(() => button(approved.el, 'Ablehnen')).toThrow();
  });

  it('asks for a required reason in a danger dialog', async () => {
    const mocks = actionMocks();
    const { fixture, el, requests } = await setup(draft({}), { providers: mocks.providers });
    button(el, 'Ablehnen').click();
    await settle(fixture);
    expect(mocks.zDialog.open).toHaveBeenCalledTimes(1);
    const config = (mocks.zDialog.open.mock.calls[0] as unknown[])[1] as {
      data: Record<string, unknown>;
    };
    expect(config.data).toEqual(
      expect.objectContaining({
        confirmLabel: 'Ablehnen',
        requiredMessage: 'Schreib kurz, was geändert werden soll.',
        danger: true,
      }),
    );
    // Cancelled: nothing is sent.
    expect(posts(requests, '/api/drafts/d1/reject')).toEqual([]);
    expect(mocks.toast.success).not.toHaveBeenCalled();
  });

  it('sends the reason and reloads the draft', async () => {
    const main = draft({ version: 3 });
    const mocks = actionMocks({ open: 'Bitte kürzen' });
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: {
        'POST /api/drafts/d1/reject': () => jsonResponse({ ...main, status: 'REJECTED' }),
      },
    });
    button(el, 'Ablehnen').click();
    await settle(fixture);
    const sent = posts(requests, '/api/drafts/d1/reject');
    expect(sent.length).toBe(1);
    // The version on screen: the server refuses the rejection if the draft changed meanwhile.
    expect(JSON.parse(String(sent[0].body))).toEqual({ comment: 'Bitte kürzen', version: 3 });
    expect(mocks.toast.success).toHaveBeenCalledWith('Entwurf abgelehnt');
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(2);
  });

  it('shows the server error and keeps the draft', async () => {
    const mocks = actionMocks({ open: 'Bitte kürzen' });
    const { fixture, el, requests } = await setup(draft({}), {
      providers: mocks.providers,
      routes: {
        'POST /api/drafts/d1/reject': () =>
          jsonResponse(
            { error: { code: 'conflict', message: 'Der Entwurf ist nicht mehr in Prüfung.' } },
            409,
          ),
      },
    });
    button(el, 'Ablehnen').click();
    await settle(fixture);
    expect(mocks.toast.error).toHaveBeenCalledWith('Der Entwurf ist nicht mehr in Prüfung.');
    expect(mocks.toast.success).not.toHaveBeenCalled();
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(1);
  });

  it('reloads the draft when it changed meanwhile', async () => {
    const mocks = actionMocks({ open: 'Bitte kürzen' });
    const { fixture, el, requests } = await setup(draft({}), {
      providers: mocks.providers,
      routes: {
        'POST /api/drafts/d1/reject': () =>
          jsonResponse({ error: { code: 'version_conflict', message: 'Geändert.' } }, 409),
      },
    });
    button(el, 'Ablehnen').click();
    await settle(fixture);
    expect(mocks.toast.error).toHaveBeenCalledWith(
      expect.stringContaining('Der Entwurf wurde inzwischen geändert.'),
    );
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(2);
  });

  it('cannot reject over unsaved text', async () => {
    const { fixture, el } = await setup(draft({}));
    await type(fixture, 'Ungespeichert');
    expect(button(el, 'Ablehnen').disabled).toBe(true);
  });
});

describe('ReviewEditorPage unschedule', () => {
  const scheduled = () =>
    draft({ status: 'SCHEDULED', approvedVersion: 2, version: 2 } as Partial<PlatformDraft>);

  it('is offered to reviewers only, for scheduled drafts', async () => {
    const asEditor = await setup(scheduled(), { user: editor });
    expect(() => button(asEditor.el, 'Planung aufheben')).toThrow();
    TestBed.resetTestingModule();
    const asReviewer = await setup(scheduled(), { user: reviewer });
    expect(button(asReviewer.el, 'Planung aufheben').disabled).toBe(false);
  });

  it('confirms in a danger dialog and sends nothing when declined', async () => {
    const mocks = actionMocks({ confirm: false });
    const { fixture, el, requests } = await setup(scheduled(), { providers: mocks.providers });
    button(el, 'Planung aufheben').click();
    await settle(fixture);
    expect(mocks.zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({
        title: 'Planung aufheben?',
        confirmLabel: 'Planung aufheben',
        danger: true,
      }),
    );
    expect(requests.some((r) => r.url === '/api/drafts/d1/unschedule')).toBe(false);
  });

  it('unschedules and reloads the draft', async () => {
    const main = scheduled();
    const mocks = actionMocks();
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: {
        'POST /api/drafts/d1/unschedule': () => jsonResponse({ ...main, status: 'DRAFT' }),
      },
    });
    button(el, 'Planung aufheben').click();
    await settle(fixture);
    const sent = requests.filter(
      (r) => r.method === 'POST' && r.url === '/api/drafts/d1/unschedule',
    );
    expect(sent.length).toBe(1);
    // The version on screen: the server refuses if the draft changed meanwhile.
    expect(JSON.parse(String(sent[0].body))).toEqual({ version: 2 });
    expect(mocks.toast.success).toHaveBeenCalledWith('Planung aufgehoben');
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(2);
  });

  it('shows the server error and does not reload', async () => {
    const mocks = actionMocks();
    const { fixture, el, requests } = await setup(scheduled(), {
      providers: mocks.providers,
      routes: {
        'POST /api/drafts/d1/unschedule': () =>
          jsonResponse({ error: { code: 'conflict', message: 'Schon veröffentlicht.' } }, 409),
      },
    });
    button(el, 'Planung aufheben').click();
    await settle(fixture);
    expect(mocks.toast.error).toHaveBeenCalledWith('Schon veröffentlicht.');
    expect(mocks.toast.success).not.toHaveBeenCalled();
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(1);
  });

  it('does not discard unsaved text by unscheduling', async () => {
    const main = scheduled();
    const mocks = actionMocks();
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: {
        'POST /api/drafts/d1/unschedule': () => jsonResponse({ ...main, status: 'DRAFT' }),
      },
    });
    await type(fixture, 'Ungespeichert');
    const unschedule = button(el, 'Planung aufheben');
    expect(unschedule.disabled).toBe(true);
    unschedule.click();
    await settle(fixture);
    expect(requests.some((r) => r.url === '/api/drafts/d1/unschedule')).toBe(false);
    expect(el.querySelector('textarea')?.value).toBe('Ungespeichert');
  });
});

describe('ReviewEditorPage leaving with unsaved text', () => {
  it('lets you leave without asking when nothing changed', async () => {
    const mocks = actionMocks();
    const { fixture } = await setup(draft({}), { providers: mocks.providers });
    expect(fixture.componentInstance.canLeave()).toBe(true);
    expect(mocks.zDialog.confirm).not.toHaveBeenCalled();
  });

  it('asks in a danger dialog and stays when you keep editing', async () => {
    const mocks = actionMocks({ confirm: false });
    const { fixture } = await setup(draft({}), { providers: mocks.providers });
    await type(fixture, 'Ungespeichert');
    const answer = fixture.componentInstance.canLeave();
    expect(answer).not.toBe(true);
    let leave: boolean | undefined;
    (answer as Observable<boolean>).subscribe((v) => (leave = v));
    expect(leave).toBe(false);
    expect(mocks.zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({
        title: 'Ungespeicherte Änderungen verwerfen?',
        confirmLabel: 'Verwerfen und verlassen',
        cancelLabel: 'Weiter bearbeiten',
        danger: true,
      }),
    );
  });

  it('leaves when you confirm discarding', async () => {
    const mocks = actionMocks({ confirm: true });
    const { fixture } = await setup(draft({}), { providers: mocks.providers });
    await type(fixture, 'Ungespeichert');
    let leave: boolean | undefined;
    (fixture.componentInstance.canLeave() as Observable<boolean>).subscribe((v) => (leave = v));
    expect(leave).toBe(true);
  });

  it('asks the browser to warn before a reload with unsaved text', async () => {
    const { fixture } = await setup(draft({}));
    const clean = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(clean);
    expect(clean.defaultPrevented).toBe(false);
    await type(fixture, 'Ungespeichert');
    const dirty = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(dirty);
    expect(dirty.defaultPrevented).toBe(true);
  });

  it('bypasses canLeave when the session expired', async () => {
    const mocks = actionMocks({ confirm: false });
    const { fixture } = await setup(draft({}), { providers: mocks.providers });
    await type(fixture, 'Ungespeichert');
    TestBed.inject(Session).sessionExpired.set(true);
    expect(fixture.componentInstance.canLeave()).toBe(true);
    expect(mocks.zDialog.confirm).not.toHaveBeenCalled();
  });
});

function detailOf(d: PlatformDraft) {
  return jsonResponse({
    draft: d,
    post: { id: 'p1', ideaId: 'i1', targetUrl: '', createdAt: NOW },
    idea: { id: 'i1', title: 'Idee' },
    variants: [d],
    events: [],
    validation: [],
  });
}

describe('ReviewEditorPage save', () => {
  function patches(requests: RecordedRequest[]) {
    return requests.filter((r) => r.method === 'PATCH' && r.url === '/api/drafts/d1');
  }

  it('warns while editing an approved draft and asks before withdrawing the approval', async () => {
    const mocks = actionMocks({ confirm: false });
    const main = draft({ status: 'APPROVED', approvedVersion: 1 } as Partial<PlatformDraft>);
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, status: 'IN_REVIEW' }) },
    });
    expect(el.querySelector('[data-testid="withdraw-warning"]')).toBeNull();
    await type(fixture, 'Geändert');
    expect(el.querySelector('[data-testid="withdraw-warning"]')?.textContent).toContain(
      'zurück in die Prüfung',
    );
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(mocks.zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({
        body: 'Freigabe aufheben und speichern? Der Text geht zurück in die Prüfung. Geplante Termine werden abgesagt.',
        confirmLabel: 'Speichern und Freigabe aufheben',
        danger: true,
      }),
    );
    expect(patches(requests).length).toBe(0);
    expect(el.querySelector('textarea')?.value).toBe('Geändert');
  });

  it('saves after the confirmation and says that the approval is withdrawn', async () => {
    const mocks = actionMocks({ confirm: true });
    const main = draft({ status: 'SCHEDULED', approvedVersion: 1 } as Partial<PlatformDraft>);
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, status: 'IN_REVIEW' }) },
    });
    await type(fixture, 'Geändert');
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(patches(requests).length).toBe(1);
    expect(mocks.toast.success).toHaveBeenCalledWith(
      'Gespeichert – Freigabe aufgehoben, Entwurf ist wieder in Prüfung',
    );
  });

  it('saves a draft in review without asking', async () => {
    const mocks = actionMocks({ confirm: false });
    const main = draft({});
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, version: 2 }) },
    });
    expect(el.querySelector('[data-testid="withdraw-warning"]')).toBeNull();
    await type(fixture, 'Geändert');
    expect(el.querySelector('[data-testid="withdraw-warning"]')).toBeNull();
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(mocks.zDialog.confirm).not.toHaveBeenCalled();
    expect(patches(requests).length).toBe(1);
    expect(mocks.toast.success).toHaveBeenCalledWith('Entwurf gespeichert');
  });

  it('saves with Ctrl+S only when there is unsaved text', async () => {
    const mocks = actionMocks();
    const main = draft({});
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, version: 2 }) },
    });
    expect(button(el, 'Speichern').getAttribute('aria-keyshortcuts')).toContain('Control+S');
    const clean = new KeyboardEvent('keydown', { key: 's', ctrlKey: true, cancelable: true });
    document.dispatchEvent(clean);
    await settle(fixture);
    expect(patches(requests).length).toBe(0);
    expect(clean.defaultPrevented).toBe(false);

    await type(fixture, 'Geändert');
    const dirty = new KeyboardEvent('keydown', { key: 's', metaKey: true, cancelable: true });
    document.dispatchEvent(dirty);
    await settle(fixture);
    expect(dirty.defaultPrevented).toBe(true);
    expect(patches(requests).length).toBe(1);
  });

  function conflictRoutes(main: PlatformDraft, current: PlatformDraft) {
    let loads = 0;
    let saves = 0;
    return {
      'GET /api/drafts/d1': () => detailOf(loads++ === 0 ? main : current),
      'PATCH /api/drafts/d1': () =>
        saves++ === 0
          ? jsonResponse({ error: { code: 'version_conflict', message: 'Geändert.' } }, 409)
          : jsonResponse({ ...current, version: current.version + 1 }),
    };
  }

  it('keeps your text on a version conflict and saves it over the new version', async () => {
    const mocks = actionMocks({ confirm: true });
    const main = draft({ version: 1 });
    const current = draft({ version: 2, text: 'Fremder Text' });
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: conflictRoutes(main, current),
    });
    await type(fixture, 'Mein Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(mocks.zDialog.confirm).toHaveBeenCalledWith(
      expect.objectContaining({
        confirmLabel: 'Meinen Text speichern',
        cancelLabel: 'Nicht speichern',
      }),
    );
    const sent = patches(requests).map((r) => JSON.parse(String(r.body)));
    expect(sent.length).toBe(2);
    expect(sent[1]).toEqual(expect.objectContaining({ text: 'Mein Text', version: 2 }));
    expect(mocks.toast.success).toHaveBeenCalledWith('Entwurf gespeichert');
  });

  it('keeps your text when the conflict dialog is dismissed', async () => {
    // Cancel, Escape and a click on the backdrop all close the dialog with false.
    const mocks = actionMocks({ confirm: false });
    const main = draft({ version: 1 });
    const current = draft({ version: 2, text: 'Fremder Text' });
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: conflictRoutes(main, current),
    });
    await type(fixture, 'Mein Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(patches(requests).length).toBe(1);
    expect(el.querySelector('textarea')?.value).toBe('Mein Text');
    expect(button(el, 'Speichern').disabled).toBe(false);
    expect(mocks.toast.error).not.toHaveBeenCalled();
    expect(mocks.toast.show).toHaveBeenCalledWith(
      'Nicht gespeichert – dein Text ist noch im Editor.',
      expect.objectContaining({ actionLabel: 'Aktuellen Stand übernehmen' }),
    );
  });

  it('takes the current state only through the explicit toast action', async () => {
    const mocks = actionMocks({ confirm: false });
    const main = draft({ version: 1 });
    const current = draft({ version: 2, text: 'Fremder Text' });
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: conflictRoutes(main, current),
    });
    await type(fixture, 'Mein Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    const options = mocks.toast.show.mock.calls[0][1] as { action: () => void };
    options.action();
    await settle(fixture);
    expect(patches(requests).length).toBe(1);
    expect(el.querySelector('textarea')?.value).toBe('Fremder Text');
    expect(button(el, 'Speichern').disabled).toBe(true);
  });

  it('ignores the conflict toast action after the component is destroyed', async () => {
    const mocks = actionMocks({ confirm: false });
    const main = draft({ version: 1 });
    const current = draft({ version: 2, text: 'Fremder Text' });
    const { fixture, el } = await setup(main, {
      providers: mocks.providers,
      routes: conflictRoutes(main, current),
    });
    await type(fixture, 'Mein Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    const options = mocks.toast.show.mock.calls[0][1] as { action: () => void };
    const discardSpy = vi.spyOn(
      fixture.componentInstance as unknown as { discard: () => void },
      'discard',
    );
    fixture.destroy();
    options.action();
    expect(discardSpy).not.toHaveBeenCalled();
  });

  it('asks again before withdrawing an approval given during the conflict', async () => {
    const mocks = actionMocks({ confirm: true });
    const main = draft({ version: 1 });
    const current = draft({
      version: 2,
      status: 'APPROVED',
      approvedVersion: 2,
    } as Partial<PlatformDraft>);
    const { fixture, el, requests } = await setup(main, {
      providers: mocks.providers,
      routes: conflictRoutes(main, current),
    });
    await type(fixture, 'Mein Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(mocks.zDialog.confirm).toHaveBeenCalledTimes(2);
    expect(mocks.zDialog.confirm).toHaveBeenLastCalledWith(
      expect.objectContaining({ confirmLabel: 'Speichern und Freigabe aufheben' }),
    );
    expect(patches(requests).length).toBe(2);
  });

  it('shows clearer texts for other save errors and keeps the text', async () => {
    const mocks = actionMocks();
    const { fixture, el } = await setup(draft({}), {
      providers: mocks.providers,
      routes: {
        'PATCH /api/drafts/d1': () =>
          jsonResponse({ error: { code: 'platform_disabled', message: 'aus' } }, 409),
      },
    });
    await type(fixture, 'Mein Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(mocks.toast.error).toHaveBeenCalledWith(
      expect.stringContaining('Die Plattform ist in den Einstellungen deaktiviert'),
    );
    expect(el.querySelector('textarea')?.value).toBe('Mein Text');
  });

  it('ignores stale conflict reload responses after navigating to another draft', async () => {
    let resolveReload!: (res: Response) => void;
    let loads = 0;
    const d1 = draft({ id: 'd1', version: 1 });
    const d2 = draft({ id: 'd2', version: 1, text: 'Anderer Entwurf' });
    const mocks = actionMocks({ confirm: true });
    const { fixture, el } = await setup(d1, {
      providers: mocks.providers,
      routes: {
        'GET /api/drafts/d1': () =>
          loads++ === 0
            ? detailOf(d1)
            : new Promise<Response>((resolve) => (resolveReload = resolve)),
        'GET /api/drafts/d2': () => detailOf(d2),
        'PATCH /api/drafts/d1': () =>
          jsonResponse({ error: { code: 'version_conflict', message: 'Geändert.' } }, 409),
      },
    });
    await type(fixture, 'Mein Text');
    button(el, 'Speichern').click();
    await settle(fixture);
    fixture.componentRef.setInput('id', 'd2');
    await settle(fixture);
    resolveReload(detailOf(draft({ id: 'd1', version: 2, text: 'Veraltet' })));
    await settle(fixture);
    expect(el.querySelector('textarea')?.value).toBe('Anderer Entwurf');
    expect(mocks.zDialog.confirm).not.toHaveBeenCalled();
  });

  it('guards submit against duplicate clicks while in flight', async () => {
    let resolveSubmit!: (res: Response) => void;
    const main = draft({ status: 'DRAFT' as PlatformDraft['status'] });
    const { fixture, el, requests } = await setup(main, {
      routes: {
        'POST /api/drafts/d1/submit': () => new Promise<Response>((r) => (resolveSubmit = r)),
      },
    });
    const submitBtn = button(el, 'Zur Prüfung einreichen');
    submitBtn.click();
    fixture.detectChanges();
    expect(submitBtn.disabled).toBe(true);
    submitBtn.click();
    expect(requests.filter((r) => r.url === '/api/drafts/d1/submit').length).toBe(1);
    resolveSubmit(jsonResponse({ ...main, status: 'IN_REVIEW' }));
    await settle(fixture);
  });

  it('reloads validation when MediaStudio emits mediaChanged and preserves unsaved edits', async () => {
    let loads = 0;
    const main = draft({ text: 'Ursprung' });
    const { fixture, el, requests } = await setup(main, {
      routes: {
        'GET /api/drafts/d1': () =>
          jsonResponse({
            draft: main,
            post: { id: 'p1', ideaId: 'i1', targetUrl: '', createdAt: NOW },
            idea: { id: 'i1', title: 'Idee' },
            variants: [main],
            events: [],
            validation:
              loads++ === 0
                ? []
                : [{ code: 'missing-alt-text', message: 'Alt-Text fehlt für ein ausgewähltes Bild.' }],
          }),
      },
    });
    expect(el.textContent).not.toContain('missing-alt-text');

    // Trigger mediaChanged while clean -> reloads draft detail
    const studioDe = fixture.debugElement.query(By.css('app-media-studio'));
    studioDe.triggerEventHandler('mediaChanged', undefined);
    await settle(fixture);
    expect(el.textContent).toContain('Alt-Text fehlt für ein ausgewähltes Bild.');
    expect(requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1').length).toBe(2);

    // Trigger mediaChanged while dirty -> refreshes validation without losing unsaved text
    await type(fixture, 'Ungespeicherter Text');
    studioDe.triggerEventHandler('mediaChanged', undefined);
    await settle(fixture);
    expect(el.querySelector('textarea')?.value).toBe('Ungespeicherter Text');
    expect(requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1').length).toBe(3);
  });

  it('shows a success alert with validated external link when publishedUrl is present', async () => {
    const { el } = await setup(draft({ status: 'PUBLISHED' }), {
      publishedUrl: 'https://discord.com/channels/123/456/789',
    });
    const alert = el.querySelector('[data-testid="published-alert"]');
    expect(alert).not.toBeNull();
    expect(alert?.getAttribute('status')).toBe('success');
    const link = alert?.querySelector('a') as HTMLAnchorElement | null;
    expect(link).not.toBeNull();
    expect(link?.textContent).toContain('Auf Plattform öffnen ↗');
    expect(link?.getAttribute('href')).toBe('https://discord.com/channels/123/456/789');
    expect(link?.getAttribute('target')).toBe('_blank');
    expect(link?.getAttribute('rel')).toBe('noopener noreferrer');
  });

  it('hides the published alert when publishedUrl uses an unsafe protocol', async () => {
    const { el } = await setup(draft({ status: 'PUBLISHED' }), {
      publishedUrl: 'javascript:alert(1)',
    });
    expect(el.querySelector('[data-testid="published-alert"]')).toBeNull();
  });

  it('normalizes safe publishedUrl whitespace and ignores unsafe data URLs', async () => {
    const { el } = await setup(draft({ status: 'PUBLISHED' }), {
      publishedUrl: '  https://discord.com/channels/123/456/789\n  ',
    });
    const link = el.querySelector('[data-testid="published-alert"] a') as HTMLAnchorElement | null;
    expect(link?.getAttribute('href')).toBe('https://discord.com/channels/123/456/789');

    TestBed.resetTestingModule();
    const dataRun = await setup(draft({ status: 'PUBLISHED' }), {
      publishedUrl: 'data:text/html,<script>alert(1)</script>',
    });
    expect(dataRun.el.querySelector('[data-testid="published-alert"]')).toBeNull();
  });

  it('saves dirty drafts on Ctrl+S and blocks reviewers from shortcut save', async () => {
    const mocks = actionMocks();
    const main = draft({});
    const { fixture, requests } = await setup(main, {
      providers: mocks.providers,
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, version: 2 }) },
    });
    await type(fixture, 'Per Shortcut');
    const ctrlS = new KeyboardEvent('keydown', { key: 's', ctrlKey: true, cancelable: true });
    document.dispatchEvent(ctrlS);
    await settle(fixture);
    expect(ctrlS.defaultPrevented).toBe(true);
    expect(patches(requests).length).toBe(1);

    TestBed.resetTestingModule();
    const reviewerRun = await setup(main, {
      user: reviewer,
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, version: 2 }) },
    });
    await type(reviewerRun.fixture, 'Reviewer Text');
    const blocked = new KeyboardEvent('keydown', { key: 's', ctrlKey: true, cancelable: true });
    document.dispatchEvent(blocked);
    await settle(reviewerRun.fixture);
    expect(blocked.defaultPrevented).toBe(false);
    expect(patches(reviewerRun.requests).length).toBe(0);
  });

  it('labels Discord bot accounts with channel and legacy webhooks distinctly and saves selection', async () => {
    const main = draft({ platform: 'discord', accountId: 'acc-hook', text: 'Hallo Discord' });
    const { fixture, el, requests } = await setup(main, {
      routes: {
        'GET /api/accounts': () =>
          jsonResponse([
            {
              id: 'acc-bot',
              platform: 'discord',
              displayName: 'Zenit Server',
              settings: { guildId: 'g1', channelId: 'c1', channelName: 'news', channelType: 'text' },
              status: 'connected',
              createdAt: NOW,
            },
            {
              id: 'acc-hook',
              platform: 'discord',
              displayName: 'Alter Kanal',
              settings: {},
              status: 'connected',
              createdAt: NOW,
            },
          ]),
        'GET /api/drafts/d1/media': () => jsonResponse({ items: [] }),
        'GET /api/discord/bot/status': () => jsonResponse({ configured: true, interactionsConfigured: false }),
        'PATCH /api/drafts/d1': () => jsonResponse({ ...main, accountId: 'acc-bot', version: 2 }),
      },
    });
    const select = el.querySelector('[data-testid="draft-account-select"]') as HTMLSelectElement;
    expect(select).not.toBeNull();
    const labels = [...select.options].map((o) => o.textContent?.trim());
    expect(labels).toEqual([
      'Zenit Server (Bot · #news)',
      'Alter Kanal (Webhook · Legacy)',
    ]);

    select.value = 'acc-bot';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    button(el, 'Speichern').click();
    await settle(fixture);
    const saved = patches(requests);
    expect(saved.length).toBe(1);
    expect(JSON.parse(String(saved[0].body))).toEqual(
      expect.objectContaining({ accountId: 'acc-bot', version: 1 }),
    );
  });

  it('refreshes Discord media when MediaStudio emits mediaChanged', async () => {
    const main = draft({ platform: 'discord', text: 'Hallo Discord' });
    const { fixture, requests } = await setup(main, {
      routes: {
        'GET /api/accounts': () => jsonResponse([]),
        'GET /api/drafts/d1/media': () => jsonResponse({ items: [] }),
        'GET /api/discord/bot/status': () => jsonResponse({ configured: false, interactionsConfigured: false }),
      },
    });
    const initialMediaCalls = requests.filter(
      (r) => r.method === 'GET' && r.url === '/api/drafts/d1/media',
    ).length;
    const studioDe = fixture.debugElement.query(By.css('app-media-studio'));
    studioDe.triggerEventHandler('mediaChanged', undefined);
    await settle(fixture);
    const afterMediaCalls = requests.filter(
      (r) => r.method === 'GET' && r.url === '/api/drafts/d1/media',
    ).length;
    expect(afterMediaCalls).toBe(initialMediaCalls + 1);
  });

  it('shows inline dirty indicator, navigation hint, and keeps tab links focusable', async () => {
    const d1 = draft({ id: 'd1', platform: 'x', selected: true });
    const d2 = draft({ id: 'd2', platform: 'discord', selected: true });
    const { fixture, el } = await setup(d1, { variants: [d1, d2] });

    expect(el.querySelector('[data-testid="unsaved-alert"]')).toBeNull();
    expect(el.querySelector('[data-testid="dirty-indicator"]')).toBeNull();
    const tabs = [...el.querySelectorAll('nav[zTabs] a')] as HTMLAnchorElement[];
    expect(tabs[0].getAttribute('aria-current')).toBe('page');
    expect(tabs[1].getAttribute('aria-current')).toBeNull();

    await type(fixture, 'Bearbeitet');
    const alert = el.querySelector('[data-testid="unsaved-alert"]');
    expect(alert?.textContent).toContain('Strg+S');
    expect(alert?.textContent).toContain('vorher gefragt');
    expect(el.querySelector('[data-testid="dirty-indicator"]')?.textContent).toContain(
      'Ungespeichert',
    );
    expect(el.querySelector('nav[zTabs]')?.getAttribute('aria-describedby')).toBe('unsaved-alert');
    expect(button(el, 'Freigeben').getAttribute('aria-describedby')).toContain('unsaved-alert');
    // Links are never trapped / removed from tab order.
    expect(tabs.every((t) => t.getAttribute('tabindex') !== '-1')).toBe(true);
  });

  it('renders only one published alert even when validation findings exist', async () => {
    const { el } = await setup(draft({ status: 'PUBLISHED' }), {
      publishedUrl: 'https://discord.com/channels/123/456/789',
      validation: [{ code: 'LINK', message: 'Hinweis.' }],
    });
    expect(el.querySelectorAll('[data-testid="published-alert"]').length).toBe(1);
  });

  it('returns focus to the editor and announces discard via live region', async () => {
    const { fixture, el } = await setup(draft({ text: 'Ursprung' }));
    await type(fixture, 'Geändert');
    const discardBtn = button(el, 'Verwerfen');
    discardBtn.focus();
    discardBtn.click();
    await settle(fixture);
    const textarea = el.querySelector('#draft-text') as HTMLTextAreaElement;
    expect(textarea.value).toBe('Ursprung');
    expect(document.activeElement).toBe(textarea);
    expect(el.querySelector('[data-testid="action-status"]')?.textContent?.trim()).toBe(
      'Änderungen verworfen.',
    );
  });

  it('announces save, approve, schedule and error feedback in live regions', async () => {
    const mocks = actionMocks();
    const main = draft({ version: 1, status: 'IN_REVIEW' });
    const { fixture, el } = await setup(main, {
      providers: mocks.providers,
      routes: {
        'PATCH /api/drafts/d1': () => jsonResponse({ ...main, version: 2 }),
        'POST /api/drafts/d1/approve': () => jsonResponse({ ...main, status: 'APPROVED' }),
      },
    });
    await type(fixture, 'Gespeichert');
    button(el, 'Speichern').click();
    await settle(fixture);
    expect(el.querySelector('[data-testid="action-status"]')?.textContent?.trim()).toBe(
      'Entwurf gespeichert',
    );
    expect(el.querySelector('[data-testid="action-error"]')?.textContent?.trim()).toBe('');

    TestBed.resetTestingModule();
    const failMocks = actionMocks();
    const failRun = await setup(main, {
      providers: failMocks.providers,
      routes: {
        'PATCH /api/drafts/d1': () =>
          jsonResponse({ error: { code: 'platform_disabled', message: 'aus' } }, 409),
      },
    });
    await type(failRun.fixture, 'Fehlgeschlagen');
    button(failRun.el, 'Speichern').click();
    await settle(failRun.fixture);
    expect(failRun.el.querySelector('[data-testid="action-error"]')?.textContent).toContain(
      'Nicht gespeichert:',
    );
    expect(failRun.el.querySelector('[data-testid="action-status"]')?.textContent?.trim()).toBe('');

    TestBed.resetTestingModule();
    const approveMocks = actionMocks({ open: 'ok' });
    const approveRun = await setup(draft({ version: 1, status: 'IN_REVIEW' }), {
      providers: approveMocks.providers,
      routes: {
        'POST /api/drafts/d1/approve': () => jsonResponse({ ...main, status: 'APPROVED' }),
      },
    });
    button(approveRun.el, 'Freigeben').click();
    await settle(approveRun.fixture);
    expect(approveRun.el.querySelector('[data-testid="action-status"]')?.textContent?.trim()).toBe(
      'Entwurf freigegeben',
    );

    TestBed.resetTestingModule();
    const schedToast = { show: vi.fn(), success: vi.fn(), error: vi.fn() };
    const schedDialog = {
      open: vi.fn(() => ({
        closed: of([{ id: 's1', draftId: 'd1', plannedAt: '2026-12-10T10:00:00Z', status: 'PLANNED' }]),
      })),
      confirm: vi.fn(() => of(true)),
    };
    const schedRun = await setup(draft({ version: 1, status: 'APPROVED' }), {
      providers: [
        { provide: ZToast, useValue: schedToast },
        { provide: ZDialog, useValue: schedDialog },
      ],
    });
    button(schedRun.el, 'Einplanen').click();
    await settle(schedRun.fixture);
    expect(schedRun.el.querySelector('[data-testid="action-status"]')?.textContent).toContain(
      'Eingeplant für',
    );
  });

  it('clears dirty immediately from the PATCH response without waiting for detail reload', async () => {
    let finishReload: (r: Response) => void = () => undefined;
    let getCalls = 0;
    const main = draft({ version: 1, text: 'Alt' });
    const mocks = actionMocks();
    const { fixture, el } = await setup(main, {
      providers: mocks.providers,
      routes: {
        'GET /api/drafts/d1': () => {
          getCalls++;
          if (getCalls === 1) {
            return jsonResponse({
              draft: main,
              post: { id: 'p1', ideaId: 'i1', targetUrl: '', createdAt: NOW },
              idea: { id: 'i1', title: 'Idee' },
              variants: [main],
              events: [],
              validation: [],
            });
          }
          return new Promise<Response>((r) => (finishReload = r));
        },
        'PATCH /api/drafts/d1': () => jsonResponse({ ...main, text: 'Neu gespeichert', version: 2 }),
      },
    });
    await type(fixture, 'Neu gespeichert');
    expect(el.querySelector('[data-testid="unsaved-alert"]')).not.toBeNull();
    button(el, 'Speichern').click();
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(el.querySelector('[data-testid="unsaved-alert"]')).toBeNull();
    });
    const updated = { ...main, text: 'Neu gespeichert', version: 2 };
    finishReload(
      jsonResponse({
        draft: updated,
        post: { id: 'p1', ideaId: 'i1', targetUrl: '', createdAt: NOW },
        idea: { id: 'i1', title: 'Idee' },
        variants: [updated],
        events: [],
        validation: [],
      }),
    );
    await settle(fixture);
  });

  it('ignores Ctrl+Shift+S and repeated keydown events for the save shortcut', async () => {
    const mocks = actionMocks();
    const main = draft({});
    const { fixture, requests } = await setup(main, {
      providers: mocks.providers,
      routes: { 'PATCH /api/drafts/d1': () => jsonResponse({ ...main, version: 2 }) },
    });
    await type(fixture, 'Shortcut-Test');
    const shiftS = new KeyboardEvent('keydown', {
      key: 's',
      ctrlKey: true,
      shiftKey: true,
      cancelable: true,
    });
    document.dispatchEvent(shiftS);
    const repeatS = new KeyboardEvent('keydown', {
      key: 's',
      ctrlKey: true,
      repeat: true,
      cancelable: true,
    });
    document.dispatchEvent(repeatS);
    await settle(fixture);
    expect(shiftS.defaultPrevented).toBe(false);
    expect(repeatS.defaultPrevented).toBe(false);
    expect(patches(requests).length).toBe(0);
  });

  it('keeps missing Discord accountId visible instead of falling back to another account', async () => {
    const main = draft({ platform: 'discord', accountId: 'acc-deleted', text: 'Hallo Discord' });
    const { el } = await setup(main, {
      routes: {
        'GET /api/accounts': () =>
          jsonResponse([
            {
              id: 'acc-bot',
              platform: 'discord',
              displayName: 'Zenit Server',
              settings: { guildId: 'g1', channelId: 'c1', channelName: 'news', channelType: 'text' },
              status: 'connected',
              createdAt: NOW,
            },
          ]),
        'GET /api/drafts/d1/media': () => jsonResponse({ items: [] }),
        'GET /api/discord/bot/status': () =>
          jsonResponse({ configured: true, interactionsConfigured: false }),
      },
    });
    const select = el.querySelector('[data-testid="draft-account-select"]') as HTMLSelectElement;
    expect(select.value).toBe('acc-deleted');
    expect(select.options[0].textContent).toContain('Unbekanntes Konto (acc-deleted)');
    expect(el.textContent).toContain('Das gewählte Konto wurde nicht gefunden.');
  });

  it('resets Discord preview state when switching drafts', async () => {
    const d1 = draft({ id: 'd1', platform: 'discord', accountId: 'acc-bot', text: 'Erster Post' });
    const d2 = draft({ id: 'd2', platform: 'discord', accountId: 'acc-bot', text: 'Zweiter Post' });
    const { fixture, el } = await setup(d1, {
      routes: {
        'GET /api/drafts/d2': () => detailOf(d2),
        'GET /api/drafts/d1/media': () => jsonResponse({ items: [] }),
        'GET /api/drafts/d2/media': () => jsonResponse({ items: [] }),
        'GET /api/accounts': () =>
          jsonResponse([
            {
              id: 'acc-bot',
              platform: 'discord',
              displayName: 'Zenit Server',
              settings: {
                guildId: 'g1',
                channelId: 'c1',
                channelName: 'news',
                channelType: 'text',
                autoThread: true,
              },
              status: 'connected',
              createdAt: NOW,
            },
          ]),
        'GET /api/discord/bot/status': () =>
          jsonResponse({ configured: true, interactionsConfigured: false }),
      },
    });
    const previewDe = fixture.debugElement.query(By.css('app-discord-preview'));
    previewDe.triggerEventHandler('threadTitleChange', 'Thread für D1');
    await settle(fixture);
    expect(previewDe.componentInstance.threadTitle()).toBe('Thread für D1');

    fixture.componentRef.setInput('id', 'd2');
    await settle(fixture);
    const nextPreviewDe = fixture.debugElement.query(By.css('app-discord-preview'));
    expect(nextPreviewDe.componentInstance.threadTitle()).toBe('');
    expect(el.querySelector('textarea')?.value).toBe('Zweiter Post');
  });

  it('ignores out-of-order mediaChanged detail refreshes and keeps mid-flight edits', async () => {
    const resolvers: ((res: Response) => void)[] = [];
    let loads = 0;
    const main = draft({ text: 'Ursprung' });
    const { fixture, el } = await setup(main, {
      routes: {
        'GET /api/drafts/d1': () =>
          loads++ === 0
            ? detailOf(main)
            : new Promise<Response>((resolve) => resolvers.push(resolve)),
      },
    });
    const studioDe = fixture.debugElement.query(By.css('app-media-studio'));
    studioDe.triggerEventHandler('mediaChanged', undefined);
    studioDe.triggerEventHandler('mediaChanged', undefined);
    await type(fixture, 'Tippen während Refresh');
    expect(resolvers.length).toBe(2);

    // Second (newer) response resolves first.
    resolvers[1](
      jsonResponse({
        draft: main,
        post: { id: 'p1', ideaId: 'i1', targetUrl: '', createdAt: NOW },
        idea: { id: 'i1', title: 'Idee' },
        variants: [main],
        events: [],
        validation: [{ code: 'FRESH', message: 'Aktuelle Prüfung' }],
      }),
    );
    await new Promise((r) => setTimeout(r, 0));
    await settle(fixture);
    expect(el.textContent).toContain('Aktuelle Prüfung');
    expect(el.querySelector('textarea')?.value).toBe('Tippen während Refresh');

    // First (stale) response resolves later and must be ignored.
    resolvers[0](
      jsonResponse({
        draft: main,
        post: { id: 'p1', ideaId: 'i1', targetUrl: '', createdAt: NOW },
        idea: { id: 'i1', title: 'Idee' },
        variants: [main],
        events: [],
        validation: [{ code: 'STALE', message: 'Veraltete Prüfung' }],
      }),
    );
    await new Promise((r) => setTimeout(r, 0));
    await settle(fixture);
    expect(el.textContent).toContain('Aktuelle Prüfung');
    expect(el.textContent).not.toContain('Veraltete Prüfung');
    expect(el.querySelector('textarea')?.value).toBe('Tippen während Refresh');
  });

  it('ignores dialog approval after navigating to another draft', async () => {
    const closed$ = new Subject<string | undefined>();
    const toast = { show: vi.fn(), success: vi.fn(), error: vi.fn() };
    const zDialog = {
      open: vi.fn(() => ({ closed: closed$.asObservable() })),
      confirm: vi.fn(() => of(true)),
    };
    const d1 = draft({ id: 'd1', version: 1 });
    const d2 = draft({ id: 'd2', version: 9, text: 'Anderer Entwurf' });
    const { fixture, el, requests } = await setup(d1, {
      providers: [
        { provide: ZToast, useValue: toast },
        { provide: ZDialog, useValue: zDialog },
      ],
      routes: {
        'GET /api/drafts/d2': () => detailOf(d2),
        'POST /api/drafts/d1/approve': () => jsonResponse({ ...d1, status: 'APPROVED' }),
        'POST /api/drafts/d2/approve': () => jsonResponse({ ...d2, status: 'APPROVED' }),
      },
    });
    button(el, 'Freigeben').click();
    await settle(fixture);
    fixture.componentRef.setInput('id', 'd2');
    await settle(fixture);
    closed$.next('LGTM');
    await settle(fixture);
    expect(requests.some((r) => r.url.endsWith('/approve'))).toBe(false);
    expect(toast.success).not.toHaveBeenCalled();
  });
});

function mediaAsset(over: Partial<MediaAsset>): MediaAsset {
  return {
    id: 'm1',
    draftId: 'd1',
    kind: 'image',
    status: 'ready',
    provider: 'imagen',
    mimeType: 'image/png',
    byteSize: 1024,
    width: 1200,
    height: 675,
    selected: false,
    sortOrder: 0,
    altText: 'Beispielbild',
    createdAt: NOW,
    updatedAt: NOW,
    ...over,
  } as MediaAsset;
}

describe('ReviewEditorPage multi-platform preview and copy', () => {
  const originalClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard');

  afterEach(() => {
    if (originalClipboard) {
      Object.defineProperty(navigator, 'clipboard', originalClipboard);
    } else {
      delete (navigator as { clipboard?: unknown }).clipboard;
    }
  });

  function mockClipboard(writeText: (text: string) => Promise<void>) {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });
  }

  it('renders app-platform-preview for Mastodon with live text, limit and loaded media', async () => {
    const asset = mediaAsset({ id: 'm1', selected: true, altText: 'Titelbild' });
    const main = draft({
      platform: 'mastodon',
      text: 'Hallo Mastodon',
      hashtags: ['zenit', 'fediverse'],
      linkUrl: 'https://example.org/post',
    });
    const { fixture, el, requests } = await setup(main, {
      routes: {
        'GET /api/platforms': () =>
          jsonResponse([
            {
              id: 'mastodon',
              displayName: 'Mastodon',
              capabilities: { maxLength: 500 },
              auth: 'oauth',
            },
          ]),
        'GET /api/drafts/d1/media': () => jsonResponse({ items: [asset] }),
      },
    });
    expect(el.querySelector('app-discord-preview')).toBeNull();
    const previewDe = fixture.debugElement.query(By.css('app-platform-preview'));
    expect(previewDe).not.toBeNull();
    const preview = previewDe.componentInstance;
    expect(preview.platform()).toBe('mastodon');
    expect(preview.text()).toBe('Hallo Mastodon');
    expect(preview.hashtags()).toEqual(['zenit', 'fediverse']);
    expect(preview.linkUrl()).toBe('https://example.org/post');
    expect(preview.maxChars()).toBe(500);
    expect(preview.media()).toEqual([asset]);
    expect(preview.hasUnselectedReadyMedia()).toBe(false);
    expect(requests.some((r) => r.method === 'GET' && r.url === '/api/drafts/d1/media')).toBe(true);
  });

  it('renders app-platform-preview for Bluesky and reloads media on mediaChanged', async () => {
    const main = draft({ platform: 'bluesky', text: 'Hallo Bluesky' });
    let mediaCalls = 0;
    const { fixture, el } = await setup(main, {
      routes: {
        'GET /api/platforms': () =>
          jsonResponse([
            {
              id: 'bluesky',
              displayName: 'Bluesky',
              capabilities: { maxLength: 300 },
              auth: 'app-password',
            },
          ]),
        'GET /api/drafts/d1/media': () =>
          jsonResponse({
            items:
              mediaCalls++ === 0
                ? []
                : [mediaAsset({ id: 'm-new', selected: false, status: 'ready' })],
          }),
      },
    });
    const previewDe = fixture.debugElement.query(By.css('app-platform-preview'));
    expect(previewDe).not.toBeNull();
    expect(previewDe.componentInstance.platform()).toBe('bluesky');
    expect(previewDe.componentInstance.maxChars()).toBe(300);
    expect(previewDe.componentInstance.hasUnselectedReadyMedia()).toBe(false);

    const studioDe = fixture.debugElement.query(By.css('app-media-studio'));
    studioDe.triggerEventHandler('mediaChanged', undefined);
    await settle(fixture);
    expect(previewDe.componentInstance.hasUnselectedReadyMedia()).toBe(true);
    expect(el.querySelector('[data-testid="platform-unselected-media-warning"]')).not.toBeNull();
  });

  it('propagates hasUnselectedReadyMedia only when ready media exists and none is selected', async () => {
    const main = draft({ platform: 'mastodon', text: 'Test' });
    const { fixture, el } = await setup(main, {
      routes: {
        'GET /api/drafts/d1/media': () =>
          jsonResponse({
            items: [
              mediaAsset({ id: 'm1', status: 'ready', selected: false }),
              mediaAsset({ id: 'm2', status: 'generating', selected: false }),
            ],
          }),
      },
    });
    const previewDe = fixture.debugElement.query(By.css('app-platform-preview'));
    expect(previewDe.componentInstance.hasUnselectedReadyMedia()).toBe(true);
    expect(el.querySelector('[data-testid="platform-unselected-media-warning"]')).not.toBeNull();

    TestBed.resetTestingModule();
    const pendingRun = await setup(main, {
      routes: {
        'GET /api/drafts/d1/media': () =>
          jsonResponse({
            items: [mediaAsset({ id: 'm2', status: 'generating', selected: false })],
          }),
      },
    });
    const pendingPreview = pendingRun.fixture.debugElement.query(By.css('app-platform-preview'));
    expect(pendingPreview.componentInstance.hasUnselectedReadyMedia()).toBe(false);
    expect(
      pendingRun.el.querySelector('[data-testid="platform-unselected-media-warning"]'),
    ).toBeNull();
  });

  it('keeps app-discord-preview for Discord drafts instead of app-platform-preview', async () => {
    const asset = mediaAsset({ id: 'm-discord', selected: true });
    const main = draft({ platform: 'discord', text: 'Hallo Discord' });
    const { fixture, el } = await setup(main, {
      routes: {
        'GET /api/accounts': () => jsonResponse([]),
        'GET /api/drafts/d1/media': () => jsonResponse({ items: [asset] }),
        'GET /api/discord/bot/status': () =>
          jsonResponse({ configured: false, interactionsConfigured: false }),
      },
    });
    expect(el.querySelector('app-platform-preview')).toBeNull();
    const discordPreview = fixture.debugElement.query(By.css('app-discord-preview'));
    expect(discordPreview).not.toBeNull();
    expect(discordPreview.componentInstance.media()).toEqual([asset]);
  });

  it('does not leak media from a previous draft when switching drafts', async () => {
    let resolveD1Media!: (res: Response) => void;
    const d1 = draft({ id: 'd1', platform: 'mastodon', text: 'Draft 1' });
    const d2 = draft({ id: 'd2', platform: 'bluesky', text: 'Draft 2' });
    const fake = fakeFetch({
      'GET /api/drafts/d1': () => detailOf(d1),
      'GET /api/drafts/d2': () => detailOf(d2),
      'GET /api/drafts': () => jsonResponse([d1, d2]),
      'GET /api/platforms': () => jsonResponse([]),
      'GET /api/drafts/d1/media': () =>
        new Promise<Response>((resolve) => (resolveD1Media = resolve)),
      'GET /api/drafts/d2/media': () => jsonResponse({ items: [] }),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(admin);
    const fixture = TestBed.createComponent(ReviewEditorPage);
    fixture.componentRef.setInput('id', 'd1');
    for (let i = 0; i < 4; i++) {
      fixture.detectChanges();
      await new Promise((r) => setTimeout(r, 0));
    }
    expect(resolveD1Media).toBeDefined();

    fixture.componentRef.setInput('id', 'd2');
    for (let i = 0; i < 4; i++) {
      fixture.detectChanges();
      await new Promise((r) => setTimeout(r, 0));
    }
    resolveD1Media(jsonResponse({ items: [mediaAsset({ id: 'm-stale', selected: false })] }));
    await settle(fixture);

    const previewDe = fixture.debugElement.query(By.css('app-platform-preview'));
    expect(previewDe.componentInstance.platform()).toBe('bluesky');
    expect(previewDe.componentInstance.media()).toEqual([]);
    expect(previewDe.componentInstance.hasUnselectedReadyMedia()).toBe(false);
  });

  it('copies draft text with normalized hashtags and announces success', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    mockClipboard(writeText);
    const mocks = actionMocks();
    const { fixture, el } = await setup(
      draft({ text: 'Hallo Welt', hashtags: ['zenit', '#cast'] }),
      { providers: mocks.providers },
    );

    const copyBtn = button(el, 'Text kopieren');
    expect(copyBtn.disabled).toBe(false);
    copyBtn.click();
    await settle(fixture);

    expect(writeText).toHaveBeenCalledWith('Hallo Welt\n\n#zenit #cast');
    expect(mocks.toast.success).toHaveBeenCalledWith('Text kopiert.');
    expect(el.querySelector('[data-testid="action-status"]')?.textContent?.trim()).toBe(
      'Text kopiert.',
    );
  });

  it('handles clipboard rejection and unavailable clipboard gracefully', async () => {
    const writeText = vi.fn().mockRejectedValue(new Error('denied'));
    mockClipboard(writeText);
    const mocks = actionMocks();
    const { fixture, el } = await setup(draft({ text: 'Hallo Welt' }), {
      providers: mocks.providers,
    });

    button(el, 'Text kopieren').click();
    await settle(fixture);

    expect(mocks.toast.error).toHaveBeenCalledWith('Text konnte nicht kopiert werden.');
    expect(el.querySelector('[data-testid="action-error"]')?.textContent?.trim()).toBe(
      'Text konnte nicht kopiert werden.',
    );

    TestBed.resetTestingModule();
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined });
    const unavailMocks = actionMocks();
    const unavailRun = await setup(draft({ text: 'Hallo Welt' }), {
      providers: unavailMocks.providers,
    });
    button(unavailRun.el, 'Text kopieren').click();
    await settle(unavailRun.fixture);
    expect(unavailMocks.toast.error).toHaveBeenCalledWith('Text konnte nicht kopiert werden.');
    expect(unavailRun.el.querySelector('[data-testid="action-error"]')?.textContent?.trim()).toBe(
      'Text konnte nicht kopiert werden.',
    );
  });

  it('keeps Text kopieren available for reviewers and disabled when empty', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    mockClipboard(writeText);
    const mocks = actionMocks();
    const asReviewer = await setup(draft({ text: 'Lesbar', hashtags: [] }), {
      user: reviewer,
      providers: mocks.providers,
    });
    const revBtn = button(asReviewer.el, 'Text kopieren');
    expect(revBtn.disabled).toBe(false);
    revBtn.click();
    await settle(asReviewer.fixture);
    expect(writeText).toHaveBeenCalledWith('Lesbar');

    TestBed.resetTestingModule();
    const emptyRun = await setup(draft({ text: '   ', hashtags: [] }));
    expect(button(emptyRun.el, 'Text kopieren').disabled).toBe(true);
  });
});
