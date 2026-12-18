import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { ErrorHandler } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
import { AcceptIdeaDialog, IdeasPage, NewIdeaDialog } from './ideas';

describe('AcceptIdeaDialog', () => {
  it('sends no platforms by default so the server applies the source or enabled platforms', async () => {
    const fake = fakeFetch({
      'POST /api/ideas/i1/accept': () => jsonResponse({ post: { id: 'p1' }, jobs: [] }),
    });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: {
            idea: { id: 'i1', title: 'Idee' },
            platforms: [
              { id: 'discord', displayName: 'Discord', capabilities: {}, auth: 'webhook' },
              { id: 'x', displayName: 'X', capabilities: {}, auth: 'oauth' },
            ],
          },
        },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(AcceptIdeaDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const btn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Entwürfe erzeugen'),
    )!;
    expect(btn.disabled).toBe(false);
    btn.click();
    await fixture.whenStable();
    const req = fake.requests.find((r) => r.method === 'POST')!;
    expect(JSON.parse(String(req.body))).toEqual({ platforms: [], variants: false });
  });

  it('disables close and ignores duplicate submits while accepting', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'POST /api/ideas/i1/accept': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: { idea: { id: 'i1', title: 'Idee' }, platforms: [] },
        },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(AcceptIdeaDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const form = el.querySelector('form')!;
    form.dispatchEvent(new Event('submit', { cancelable: true }));
    await vi.waitFor(() => expect(fake.requests.length).toBe(1));
    fixture.detectChanges();
    expect(ref.disableClose).toBe(true);
    const cancel = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Abbrechen',
    )!;
    expect(cancel.disabled).toBe(true);

    form.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(fake.requests.length).toBe(1);

    finish(jsonResponse({ postId: 'p1', jobIds: [] }));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
    expect(ref.disableClose).toBe(false);
  });
});

describe('NewIdeaDialog', () => {
  it('cannot be closed while the idea is being saved', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'POST /api/ideas': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { campaigns: [], platforms: [] } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(NewIdeaDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const title = el.querySelector('#idea-title') as HTMLInputElement;
    title.value = 'Eigene Idee';
    title.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const buttons = () => [...el.querySelectorAll('button')];
    buttons()
      .find((b) => b.textContent?.trim() === 'Idee anlegen')!
      .click();
    await vi.waitFor(() => expect(fake.requests.length).toBe(1));
    fixture.detectChanges();
    expect(ref.disableClose).toBe(true);
    const cancel = buttons().find((b) => b.textContent?.trim() === 'Abbrechen')!;
    expect(cancel.disabled).toBe(true);
    cancel.click();
    expect(ref.close).not.toHaveBeenCalled();

    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    expect(fake.requests.length).toBe(1);

    finish(jsonResponse({ id: 'i1', title: 'Eigene Idee' }));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
    expect(ref.disableClose).toBe(false);
  });
});

describe('IdeasPage', () => {
  it('still lists ideas and their actions when campaigns and platforms fail to load', async () => {
    const admin: User = {
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    };
    const fake = fakeFetch({
      'GET /api/ideas': () =>
        jsonResponse([
          {
            id: 'i1',
            title: 'Meine Idee',
            campaignId: 'c1',
            origin: 'MANUAL',
            status: 'NEW',
            createdAt: '2026-12-07T09:00:00Z',
          },
        ]),
      'GET /api/campaigns': () =>
        jsonResponse({ error: { code: 'internal', message: 'kaputt' } }, 500),
      'GET /api/platforms': () =>
        jsonResponse({ error: { code: 'internal', message: 'kaputt' } }, 500),
    });
    const errors: unknown[] = [];
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ErrorHandler, useValue: { handleError: (e: unknown) => errors.push(e) } },
      ],
    });
    TestBed.inject(Session).user.set(admin);
    const fixture = TestBed.createComponent(IdeasPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    const buttons = [...el.querySelectorAll('button')].map((b) => b.textContent?.trim());
    expect(buttons).toContain('Annehmen Meine Idee');
    expect(buttons).toContain('Verwerfen Meine Idee');
    expect(() =>
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim().startsWith('Annehmen'))!
        .click(),
    ).not.toThrow();
    expect(() =>
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim() === 'Idee anlegen')!
        .click(),
    ).not.toThrow();
    expect(errors).toEqual([]);
  });

  it('loads older ideas when the list is full', async () => {
    const admin: User = {
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    };
    const fake = fakeFetch({
      'GET /api/ideas': (req) => {
        const limit = Number(new URL(req.url, 'http://x').searchParams.get('limit'));
        return jsonResponse(
          Array.from({ length: Math.min(limit, 140) }, (_, i) => ({
            id: `i${i}`,
            title: `Idee ${i}`,
            origin: 'MANUAL',
            status: 'NEW',
            createdAt: '2026-12-07T09:00:00Z',
          })),
        );
      },
      'GET /api/campaigns': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(admin);
    const fixture = TestBed.createComponent(IdeasPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const rows = () => el.querySelectorAll('tbody tr').length;
    const more = () =>
      [...el.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === 'Ältere Ideen laden',
      );
    expect(rows()).toBe(100);
    more()!.click();
    await settle();
    expect(fake.requests.at(-1)!.url).toContain('limit=200');
    expect(rows()).toBe(140);
    expect(more()).toBeUndefined();
  });

  it('continues past 500 ideas with a cursor from the last idea', async () => {
    const all = Array.from({ length: 650 }, (_, i) => ({
      id: `i${String(i).padStart(3, '0')}`,
      title: `Idee ${i}`,
      origin: 'MANUAL',
      status: 'NEW',
      createdAt: '2026-12-07T09:00:00Z',
    }));
    const fake = fakeFetch({
      'GET /api/ideas': (req) => {
        const q = new URL(req.url, 'http://x').searchParams;
        const limit = Number(q.get('limit'));
        expect(limit).toBeLessThanOrEqual(500);
        const after = q.get('beforeId');
        const start = after ? all.findIndex((x) => x.id === after) + 1 : 0;
        return jsonResponse(all.slice(start, start + limit));
      },
      'GET /api/campaigns': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(IdeasPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const more = () =>
      [...el.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === 'Ältere Ideen laden',
      );
    for (let i = 0; i < 5; i++) {
      more()!.click();
      await settle();
    }
    expect(el.querySelectorAll('tbody tr').length).toBe(600);
    const last = new URL(fake.requests.at(-1)!.url, 'http://x').searchParams;
    expect(last.get('limit')).toBe('100');
    expect(last.get('beforeId')).toBe('i499');
    expect(last.get('before')).toBe('2026-12-07T09:00:00Z');
    more()!.click();
    await settle();
    expect(el.querySelectorAll('tbody tr').length).toBe(650);
    expect(more()).toBeUndefined();
  });

  it('announces the drafts per platform, not as a draft count', async () => {
    const admin: User = {
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    };
    const fake = fakeFetch({
      'GET /api/ideas': () =>
        jsonResponse([
          {
            id: 'i1',
            title: 'Idee',
            origin: 'MANUAL',
            status: 'NEW',
            createdAt: '2026-12-07T09:00:00Z',
          },
        ]),
      'GET /api/campaigns': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse([]),
    });
    const toast = { show: vi.fn(), success: vi.fn(), error: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZToast, useValue: toast },
        {
          provide: ZDialog,
          useValue: { open: () => ({ closed: of({ postId: 'p1', jobIds: ['j1', 'j2'] }) }) },
        },
      ],
    });
    TestBed.inject(Session).user.set(admin);
    const fixture = TestBed.createComponent(IdeasPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim().startsWith('Annehmen'))!
      .click();
    expect(toast.show).toHaveBeenCalledWith(
      'Entwürfe für 2 Plattformen werden erzeugt',
      expect.anything(),
    );
  });
});

describe('AcceptIdeaDialog actions', () => {
  const platforms = [
    { id: 'discord', displayName: 'Discord', capabilities: {}, auth: 'webhook' },
    { id: 'x', displayName: 'X', capabilities: {}, auth: 'oauth' },
  ];

  function render(responder: Parameters<typeof fakeFetch>[0][string]) {
    const fake = fakeFetch({ 'POST /api/ideas/i1/accept': responder });
    const ref = { close: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { idea: { id: 'i1', title: 'Idee' }, platforms } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(AcceptIdeaDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const accept = async () => {
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.includes('Entwürfe erzeugen'))!
        .click();
      await vi.waitFor(() => expect(fake.requests.length).toBe(1));
      await fixture.whenStable();
      fixture.detectChanges();
    };
    return { fixture, el, ref, fake, accept };
  }

  it('sends the chosen platforms and variants and closes with the result', async () => {
    const result = { postId: 'p1', jobIds: ['j1'] };
    const { fixture, el, ref, fake, accept } = render(() => jsonResponse(result));
    const x = [...el.querySelectorAll('z-checkbox')]
      .find((c) => c.textContent?.trim() === 'X')
      ?.querySelector('input') as HTMLInputElement | undefined;
    expect(x).toBeTruthy();
    x!.click();
    (el.querySelector('z-toggle button, z-toggle [role="switch"]') as HTMLElement).click();
    fixture.detectChanges();
    await accept();
    expect(JSON.parse(String(fake.requests[0].body))).toEqual({
      platforms: ['x'],
      variants: true,
    });
    expect(ref.close).toHaveBeenCalledWith(result);
  });

  it('shows the server error in the dialog and stays open', async () => {
    const { el, ref, accept } = render(() =>
      jsonResponse({ error: { code: 'conflict', message: 'Idee ist schon angenommen.' } }, 409),
    );
    await accept();
    expect(ref.close).not.toHaveBeenCalled();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('Idee ist schon angenommen.');
    const btn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Entwürfe erzeugen'),
    )!;
    expect(btn.disabled).toBe(false);
  });
});

describe('IdeasPage actions', () => {
  const user: User = {
    id: 'u1',
    username: 'ed',
    displayName: 'Ed',
    role: 'EDITOR',
    active: true,
    createdAt: '2026-12-07T09:00:00Z',
  };
  const idea = {
    id: 'i1',
    title: 'Meine Idee',
    origin: 'MANUAL',
    status: 'NEW',
    createdAt: '2026-12-07T09:00:00Z',
  };
  const platforms = [{ id: 'x', displayName: 'X', capabilities: {}, auth: 'oauth' }];

  async function render(
    role: User['role'],
    routes: Parameters<typeof fakeFetch>[0] = {},
    dialogResult?: unknown,
  ) {
    const fake = fakeFetch({
      'GET /api/ideas': () => jsonResponse([idea]),
      'GET /api/campaigns': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse(platforms),
      ...routes,
    });
    const toast = { show: vi.fn(), success: vi.fn(), error: vi.fn(), warning: vi.fn() };
    const zDialog = { open: vi.fn(() => ({ closed: of(dialogResult) })) };
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZToast, useValue: toast },
        { provide: ZDialog, useValue: zDialog },
      ],
    });
    TestBed.inject(Session).user.set({ ...user, role });
    const fixture = TestBed.createComponent(IdeasPage);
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
    const loads = () =>
      fake.requests.filter((r) => r.method === 'GET' && r.url.startsWith('/api/ideas?')).length;
    return { el, button, click, loads, toast, zDialog, requests: fake.requests };
  }

  it('offers no actions to reviewers', async () => {
    const { button } = await render('REVIEWER');
    expect(button('Annehmen')).toBeUndefined();
    expect(button('Verwerfen')).toBeUndefined();
    expect(button('Idee anlegen')).toBeUndefined();
  });

  it('offers accept, discard and own ideas to editors', async () => {
    const { button } = await render('EDITOR');
    expect(button('Annehmen')).toBeTruthy();
    expect(button('Verwerfen')).toBeTruthy();
    expect(button('Idee anlegen')).toBeTruthy();
  });

  it('opens the accept dialog with the idea and the platforms', async () => {
    const { click, zDialog } = await render('EDITOR');
    await click('Annehmen');
    expect(zDialog.open).toHaveBeenCalledWith(AcceptIdeaDialog, {
      data: { idea: expect.objectContaining({ id: 'i1' }), platforms },
    });
  });

  it('neither announces nor reloads when the accept dialog is cancelled', async () => {
    const { click, loads, toast } = await render('EDITOR');
    const before = loads();
    await click('Annehmen');
    expect(toast.show).not.toHaveBeenCalled();
    expect(loads()).toBe(before);
  });

  it('announces one platform in the singular and reloads', async () => {
    const { click, loads, toast } = await render('EDITOR', {}, { postId: 'p1', jobIds: ['j1'] });
    const before = loads();
    await click('Annehmen');
    expect(toast.show).toHaveBeenCalledWith(
      'Entwürfe für 1 Plattform werden erzeugt',
      expect.objectContaining({ status: 'success', actionLabel: 'Zur Freigabe' }),
    );
    expect(loads()).toBe(before + 1);
  });

  it('names disabled target platforms that got no draft', async () => {
    const { click, toast } = await render(
      'EDITOR',
      {},
      { postId: 'p1', jobIds: ['j1'], skippedPlatforms: ['bluesky'] },
    );
    await click('Annehmen');
    expect(toast.warning).toHaveBeenCalledWith('Kein Entwurf für Bluesky, weil deaktiviert');
  });

  it('discards an idea and reloads the list', async () => {
    const { click, loads, toast, requests } = await render('EDITOR', {
      'POST /api/ideas/i1/discard': () => jsonResponse({ ...idea, status: 'DISCARDED' }),
    });
    const before = loads();
    await click('Verwerfen');
    const sent = requests.filter((r) => r.method === 'POST' && r.url === '/api/ideas/i1/discard');
    expect(sent.length).toBe(1);
    expect(sent[0].body).toBeUndefined();
    expect(toast.success).toHaveBeenCalledWith('Idee Meine Idee verworfen');
    expect(loads()).toBe(before + 1);
  });

  it('shows the server error when discarding fails', async () => {
    const { click, loads, toast } = await render('EDITOR', {
      'POST /api/ideas/i1/discard': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Idee ist schon angenommen.' } }, 409),
    });
    const before = loads();
    await click('Verwerfen');
    expect(toast.error).toHaveBeenCalledWith('Idee ist schon angenommen.');
    expect(toast.success).not.toHaveBeenCalled();
    expect(loads()).toBe(before);
  });
});
