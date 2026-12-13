import { Provider } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Observable, of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { PlatformDraft, User } from '../core/models';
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

  it('generates auto-subtitles with fallback notice, preview, copy, and download', async () => {
    const mocks = actionMocks();
    const writeText = vi.fn().mockResolvedValue(undefined);
    const createObjectURL = vi.fn(() => 'blob:sub-1');
    const revokeObjectURL = vi.fn();
    const anchorClick = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => undefined);
    const origCreateObjectURL = URL.createObjectURL;
    const origRevokeObjectURL = URL.revokeObjectURL;
    URL.createObjectURL = createObjectURL;
    URL.revokeObjectURL = revokeObjectURL;
    vi.stubGlobal('navigator', { ...globalThis.navigator, clipboard: { writeText } });
    try {
      const { fixture, el, requests } = await setup(
        draft({ platform: 'youtube', text: 'Kurzer Short-Text.' }),
        {
          providers: mocks.providers,
          routes: {
            'POST /api/drafts/d1/subtitles': () =>
              jsonResponse({
                srt: '1\n00:00:00,000 --> 00:00:03,000\nKurzer Short-Text.\n',
                vtt: 'WEBVTT\n\n00:00:00.000 --> 00:00:03.000\nKurzer Short-Text.\n',
                cueCount: 1,
                burnedIn: false,
                fallbackReason: 'ffmpeg_not_found',
                ffmpegAvailable: false,
                subtitleAttachment: {
                  format: 'srt',
                  filename: 'd1.srt',
                  content: '1\n00:00:00,000 --> 00:00:03,000\nKurzer Short-Text.\n',
                },
              }),
          },
        },
      );

      const toggle = el.querySelector(
        'app-draft-subtitles-panel z-toggle [role="switch"]',
      ) as HTMLElement;
      toggle.click();
      fixture.detectChanges();

      const duration = el.querySelector('#sub-duration') as HTMLInputElement;
      duration.value = '15';
      duration.dispatchEvent(new Event('input'));
      fixture.detectChanges();

      button(el, 'Untertitel erzeugen').click();
      await settle(fixture);

      const subReq = requests.find(
        (r) => r.method === 'POST' && r.url === '/api/drafts/d1/subtitles',
      );
      expect(subReq).toBeDefined();
      expect(JSON.parse(String(subReq!.body))).toEqual({
        script: 'Kurzer Short-Text.',
        durationSeconds: 15,
        format: 'srt',
        burnIn: true,
        style: { preset: 'shorts' },
      });

      const resultEl = el.querySelector('[data-testid="subtitle-result"]');
      expect(resultEl?.textContent).toContain('1 Cue');
      expect(resultEl?.textContent).toContain(
        'ffmpeg nicht verfügbar – SRT-Datei als Fallback erzeugt',
      );
      expect(el.querySelector('[data-testid="subtitle-preview"]')?.textContent).toContain(
        'Kurzer Short-Text.',
      );

      button(el, 'Kopieren').click();
      await Promise.resolve();
      expect(writeText).toHaveBeenCalledWith(
        '1\n00:00:00,000 --> 00:00:03,000\nKurzer Short-Text.\n',
      );
      expect(mocks.toast.success).toHaveBeenCalledWith('Untertitel kopiert');

      button(el, 'Herunterladen').click();
      expect(createObjectURL).toHaveBeenCalledTimes(1);
      expect(anchorClick).toHaveBeenCalledTimes(1);
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:sub-1');

      const formatSelect = el.querySelector('#sub-format') as HTMLSelectElement;
      formatSelect.value = 'vtt';
      formatSelect.dispatchEvent(new Event('change'));
      fixture.detectChanges();
      expect(el.querySelector('[data-testid="subtitle-preview"]')?.textContent).toContain(
        'WEBVTT',
      );
    } finally {
      anchorClick.mockRestore();
      URL.createObjectURL = origCreateObjectURL;
      URL.revokeObjectURL = origRevokeObjectURL;
      vi.unstubAllGlobals();
    }
  });

  it('shows the burned-in badge when ffmpeg burn-in succeeds', async () => {
    const mocks = actionMocks();
    const { fixture, el } = await setup(draft({ platform: 'youtube', text: 'Hallo' }), {
      providers: mocks.providers,
      routes: {
        'POST /api/drafts/d1/subtitles': () =>
          jsonResponse({
            srt: '1\n00:00:00,000 --> 00:00:02,000\nHallo\n',
            vtt: '',
            cueCount: 2,
            burnedIn: true,
            outputVideoPath: '/media/d1_sub.mp4',
            ffmpegAvailable: true,
            subtitleAttachment: {
              format: 'srt',
              filename: 'd1.srt',
              content: '1\n00:00:00,000 --> 00:00:02,000\nHallo\n',
            },
          }),
      },
    });
    button(el, 'Untertitel erzeugen').click();
    await settle(fixture);
    const resultEl = el.querySelector('[data-testid="subtitle-result"]');
    expect(resultEl?.textContent).toContain('2 Cues');
    expect(resultEl?.textContent).toContain('Eingebrannt');
    expect(resultEl?.textContent).toContain('/media/d1_sub.mp4');
  });
});

describe('ReviewEditorPage media integration', () => {
  it('shows media preview in the preview panel and disables media mutations while text is dirty', async () => {
    const withMedia = draft({
      platform: 'tiktok',
      media: {
        aspectRatio: '9:16',
        prompts: { imagePrompt: 'Studio', aspectRatio: '9:16' },
        assets: [
          {
            id: 'a1',
            kind: 'image',
            mimeType: 'image/png',
            url: '/api/media/assets/a1',
            altText: 'TikTok Bild',
            aspectRatio: '9:16',
          },
        ],
      },
    });
    const { fixture, el } = await setup(withMedia);
    const previewStrip = el.querySelector('[data-testid="preview-media"]');
    expect(previewStrip?.querySelector('img')?.getAttribute('src')).toBe('/api/media/assets/a1');
    expect(el.querySelector('app-draft-media-panel')).toBeTruthy();

    expect(button(el, 'Bild neu generieren').disabled).toBe(false);
    await type(fixture, 'Geänderter Text');
    expect(button(el, 'Bild neu generieren').disabled).toBe(true);
  });

  it('reloads the draft when media is updated and keeps reviewer read-only', async () => {
    const withMedia = draft({
      platform: 'instagram',
      media: {
        aspectRatio: '4:5',
        prompts: { imagePrompt: 'Reels Cover' },
        assets: [
          {
            id: 'a1',
            kind: 'image',
            mimeType: 'image/png',
            url: '/api/media/assets/a1',
          },
        ],
      },
    });
    const { fixture, el, requests } = await setup(withMedia, {
      routes: {
        'POST /api/drafts/d1/media/regenerate': () => jsonResponse({ ...withMedia, version: 2 }),
      },
    });
    button(el, 'Bild neu generieren').click();
    await settle(fixture);
    const loads = requests.filter((r) => r.method === 'GET' && r.url === '/api/drafts/d1');
    expect(loads.length).toBe(2);

    TestBed.resetTestingModule();
    const asReviewer = await setup(withMedia, { user: reviewer });
    expect(() => button(asReviewer.el, 'Bild neu generieren')).toThrow();
    expect(asReviewer.el.querySelector('app-draft-media-panel img')).toBeTruthy();
  });
});
