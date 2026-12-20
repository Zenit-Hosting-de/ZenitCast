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

describe('IdeasPage search, badges and accessibility', () => {
  const sampleIdeas = [
    {
      id: 'i1',
      title: 'Docker Backup Guide',
      angle: 'Schnelle Wiederherstellung',
      notes: 'Compose-Beispiele zeigen',
      campaignId: 'c1',
      origin: 'LLM',
      status: 'NEW',
      createdAt: '2026-12-07T09:00:00Z',
    },
    {
      id: 'i2',
      title: 'Wartungsfenster Ankündigung',
      angle: 'Sonntagmorgen',
      notes: 'Statusseite verlinken',
      origin: 'MANUAL',
      status: 'NEW',
      createdAt: '2026-12-07T10:00:00Z',
    },
  ];
  const campaigns = [{ id: 'c1', name: 'Winter-Launch', slug: 'winter-launch' }];

  async function setup(ideas = sampleIdeas) {
    const fake = fakeFetch({
      'GET /api/ideas': () => jsonResponse(ideas),
      'GET /api/campaigns': () => jsonResponse(campaigns),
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
    const search = () => el.querySelector('#ideas-search') as HTMLInputElement;
    const type = async (value: string) => {
      const input = search();
      input.value = value;
      input.dispatchEvent(new Event('input'));
      fixture.detectChanges();
    };
    return { fixture, el, search, type };
  }

  it('links the accept-dialog toggle via aria-labelledby to its visible label', () => {
    const fake = fakeFetch({});
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: { idea: { id: 'i1', title: 'Idee' }, platforms: [] },
        },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(AcceptIdeaDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const toggle = el.querySelector('z-toggle button, z-toggle [role="switch"]')!;
    const labelledBy = toggle.getAttribute('aria-labelledby');
    expect(labelledBy).toBeTruthy();
    const labelEl = el.querySelector(`#${labelledBy}`);
    expect(labelEl?.textContent).toContain('Zusätzlich Varianten von weiteren Adaptern erzeugen');
  });

  it('filters ideas instantly by title, angle, notes, campaign, and origin', async () => {
    const { el, type } = await setup();
    const rows = () => [...el.querySelectorAll('tbody tr')];
    const statusText = () => el.querySelector('[role="status"]')?.textContent?.trim();

    expect(rows().length).toBe(2);
    expect(el.querySelector('[role="search"]')).not.toBeNull();

    await type('winter');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Docker Backup Guide');
    expect(statusText()).toContain('1 von 2 Ideen');

    await type('statusseite');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Wartungsfenster Ankündigung');

    await type('manuell');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Wartungsfenster Ankündigung');

    await type('llm');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Docker Backup Guide');
  });

  it('shows a clear empty-filter state and restores focus when clearing the search', async () => {
    const { fixture, el, search, type } = await setup();
    await type('unauffindbar');
    expect(el.querySelector('tbody')).toBeNull();
    expect(el.textContent).toContain('Keine Treffer für diese Suche');
    expect(el.textContent).toContain('unauffindbar');

    const focusSpy = vi.spyOn(search(), 'focus');
    const reset = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Suche zurücksetzen',
    )!;
    reset.click();
    fixture.detectChanges();
    expect(search().value).toBe('');
    expect(el.querySelectorAll('tbody tr').length).toBe(2);
    expect(focusSpy).toHaveBeenCalledTimes(1);
  });

  it('clears a non-empty search on Escape inside the search field', async () => {
    const { fixture, el, search, type } = await setup();
    await type('docker');
    expect(el.querySelectorAll('tbody tr').length).toBe(1);

    const event = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true, bubbles: true });
    search().dispatchEvent(event);
    fixture.detectChanges();
    expect(event.defaultPrevented).toBe(true);
    expect(search().value).toBe('');
    expect(el.querySelectorAll('tbody tr').length).toBe(2);
  });

  it('renders origin badges, table accessibility markup, and unique review links', async () => {
    const { el } = await setup([
      { ...sampleIdeas[0], status: 'ACCEPTED' },
      { ...sampleIdeas[1], status: 'ACCEPTED' },
    ]);
    const caption = el.querySelector('table caption');
    expect(caption?.textContent).toContain('Ideen');
    const headers = [...el.querySelectorAll('thead th')];
    expect(headers.every((th) => th.getAttribute('scope') === 'col')).toBe(true);

    const badges = [...el.querySelectorAll('tbody z-badge')];
    expect(
      badges.some((b) => b.classList.contains('z-badge--info') && b.textContent?.trim() === 'LLM'),
    ).toBe(true);
    expect(
      badges.some(
        (b) =>
          b.classList.contains('z-badge') &&
          !b.classList.contains('z-badge--info') &&
          !b.classList.contains('z-badge--success') &&
          !b.classList.contains('z-badge--warning') &&
          !b.classList.contains('z-badge--danger') &&
          b.textContent?.trim() === 'Manuell',
      ),
    ).toBe(true);

    const links = [...el.querySelectorAll('tbody a')].map((a) => a.textContent?.replace(/\s+/g, ' ').trim());
    expect(links).toContain('Zur Freigabe für Docker Backup Guide');
    expect(links).toContain('Zur Freigabe für Wartungsfenster Ankündigung');
  });

  it('shows a loading live region while ideas load and retries after an error', async () => {
    let calls = 0;
    const fake = fakeFetch({
      'GET /api/ideas': () => {
        calls++;
        return calls === 1
          ? jsonResponse({ error: { code: 'internal', message: 'DB Fehler' } }, 500)
          : jsonResponse([sampleIdeas[0]]);
      },
      'GET /api/campaigns': () => jsonResponse(campaigns),
      'GET /api/platforms': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(IdeasPage);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[role="status"]')?.textContent).toContain('Ideen werden geladen');

    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    expect(el.querySelector('[role="alert"]')).toBeTruthy();
    const retry = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Erneut versuchen'),
    )!;
    retry.click();
    await settle();
    expect(calls).toBe(2);
    expect(el.querySelectorAll('tbody tr').length).toBe(1);
    expect(el.querySelector('[role="status"]')?.textContent).toContain('1 Idee im Status Neu');
  });

  it('offers actionable empty states for NEW, ACCEPTED, and DISCARDED tabs', async () => {
    const editor: User = {
      id: 'u1',
      username: 'ed',
      displayName: 'Ed',
      role: 'EDITOR',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    };
    const fake = fakeFetch({
      'GET /api/ideas': () => jsonResponse([]),
      'GET /api/campaigns': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(editor);
    const fixture = TestBed.createComponent(IdeasPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('z-empty-state button')?.textContent?.trim()).toBe('Idee anlegen');

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Angenommen')!
      .click();
    await settle();
    const backBtn = [...el.querySelectorAll<HTMLButtonElement>('z-empty-state button')].find(
      (b) => b.textContent?.trim() === 'Neue Ideen anzeigen',
    )!;
    expect(backBtn).toBeDefined();
    backBtn.click();
    await settle();
    expect(el.querySelector('z-empty-state button')?.textContent?.trim()).toBe('Idee anlegen');
  });

  it('prevents duplicate discard requests and disables row accept while discarding', async () => {
    let finish: (r: Response) => void = () => undefined;
    const editor: User = {
      id: 'u1',
      username: 'ed',
      displayName: 'Ed',
      role: 'EDITOR',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    };
    const fake = fakeFetch({
      'GET /api/ideas': () => jsonResponse([sampleIdeas[0]]),
      'GET /api/campaigns': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse([]),
      'POST /api/ideas/i1/discard': () => new Promise<Response>((r) => (finish = r)),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(editor);
    const fixture = TestBed.createComponent(IdeasPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const discardBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Verwerfen'),
    )!;
    const acceptBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Annehmen'),
    )!;

    discardBtn.click();
    await vi.waitFor(
      () => expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1),
    );
    fixture.detectChanges();
    expect(discardBtn.getAttribute('aria-disabled')).toBe('true');
    expect(acceptBtn.disabled).toBe(true);

    discardBtn.click();
    expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1);

    finish(jsonResponse({ ...sampleIdeas[0], status: 'DISCARDED' }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(discardBtn.getAttribute('aria-disabled')).toBeNull();
    });
    expect(acceptBtn.disabled).toBe(false);
  });

  it('refreshes ideas on demand via the header button', async () => {
    let calls = 0;
    let finishSecond: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'GET /api/ideas': () => {
        calls++;
        if (calls === 1) {
          return jsonResponse([sampleIdeas[0]]);
        }
        return new Promise<Response>((r) => (finishSecond = r));
      },
      'GET /api/campaigns': () => jsonResponse(campaigns),
      'GET /api/platforms': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(IdeasPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    const refreshBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Aktualisieren'),
    )!;
    expect(refreshBtn).toBeDefined();
    refreshBtn.click();
    await vi.waitFor(() => expect(calls).toBe(2));
    fixture.detectChanges();
    expect(refreshBtn.getAttribute('aria-disabled')).toBe('true');

    // Duplicate click while loading is ignored.
    refreshBtn.click();
    expect(calls).toBe(2);

    finishSecond(jsonResponse([...sampleIdeas]));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(refreshBtn.getAttribute('aria-disabled')).toBeNull();
    });
    expect(el.textContent).toContain('Wartungsfenster Ankündigung');
  });
});

describe('IdeasPage bulk discard', () => {
  const baseUser: User = {
    id: 'u1',
    username: 'ed',
    displayName: 'Ed',
    role: 'EDITOR',
    active: true,
    createdAt: '2026-12-07T09:00:00Z',
  };
  const sampleIdeas = [
    {
      id: 'i1',
      title: 'Docker Backup Guide',
      angle: 'Wiederherstellung',
      origin: 'LLM',
      status: 'NEW',
      createdAt: '2026-12-07T09:00:00Z',
    },
    {
      id: 'i2',
      title: 'Wartungsfenster Ankündigung',
      angle: 'Sonntagmorgen',
      origin: 'MANUAL',
      status: 'NEW',
      createdAt: '2026-12-07T10:00:00Z',
    },
    {
      id: 'i3',
      title: 'Release Notes Q4',
      angle: 'Highlights',
      origin: 'MANUAL',
      status: 'NEW',
      createdAt: '2026-12-07T11:00:00Z',
    },
  ];

  async function renderBulk(
    role: User['role'] = 'EDITOR',
    routes: Parameters<typeof fakeFetch>[0] = {},
    dialogResult?: unknown,
  ) {
    const fake = fakeFetch({
      'GET /api/ideas': (req) => {
        const status = new URL(req.url, 'http://x').searchParams.get('status') ?? 'NEW';
        return jsonResponse(sampleIdeas.map((idea) => ({ ...idea, status })));
      },
      'GET /api/campaigns': () => jsonResponse([]),
      'GET /api/platforms': () => jsonResponse([]),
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
    TestBed.inject(Session).user.set({ ...baseUser, role });
    const fixture = TestBed.createComponent(IdeasPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const headerCheckbox = () =>
      el.querySelector<HTMLInputElement>(
        'thead input[type="checkbox"][aria-label="Alle sichtbaren auswählen"]',
      );
    const rowCheckbox = (title: string) =>
      el.querySelector<HTMLInputElement>(
        `tbody input[type="checkbox"][aria-label="Idee auswählen: ${title}"]`,
      );
    const bulkBar = () => el.querySelector<HTMLElement>('.ideas-bulk-bar');
    const findButton = (label: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);
    const liveTexts = () =>
      [...el.querySelectorAll('[role="status"]')].map((n) => n.textContent?.trim() ?? '');
    const ideaLoads = () =>
      fake.requests.filter((r) => r.method === 'GET' && r.url.startsWith('/api/ideas?')).length;
    const searchInput = () => el.querySelector<HTMLInputElement>('#ideas-search')!;
    const typeSearch = (value: string) => {
      const input = searchInput();
      input.value = value;
      input.dispatchEvent(new Event('input'));
      fixture.detectChanges();
    };
    return {
      fixture,
      el,
      settle,
      headerCheckbox,
      rowCheckbox,
      bulkBar,
      findButton,
      liveTexts,
      ideaLoads,
      searchInput,
      typeSearch,
      toast,
      requests: fake.requests,
    };
  }

  it('hides selection checkboxes for REVIEWER and for non-NEW status tabs', async () => {
    const reviewer = await renderBulk('REVIEWER');
    expect(reviewer.headerCheckbox()).toBeNull();
    expect(reviewer.el.querySelectorAll('tbody input[type="checkbox"]').length).toBe(0);
    expect(reviewer.bulkBar()).toBeNull();
    TestBed.resetTestingModule();

    const editor = await renderBulk('EDITOR');
    expect(editor.headerCheckbox()).toBeTruthy();
    expect(editor.el.querySelectorAll('tbody input[type="checkbox"]').length).toBe(3);

    editor.findButton('Angenommen')!.click();
    await editor.settle();
    expect(editor.headerCheckbox()).toBeNull();
    expect(editor.el.querySelectorAll('tbody input[type="checkbox"]').length).toBe(0);

    editor.findButton('Verworfen')!.click();
    await editor.settle();
    expect(editor.headerCheckbox()).toBeNull();
    expect(editor.el.querySelectorAll('tbody input[type="checkbox"]').length).toBe(0);
  });

  it('supports indeterminate state and select-all toggle for visible rows', async () => {
    const ctx = await renderBulk('ADMIN');
    const first = ctx.rowCheckbox('Docker Backup Guide')!;
    expect(first).toBeTruthy();
    expect(ctx.headerCheckbox()!.checked).toBe(false);
    expect(ctx.headerCheckbox()!.indeterminate).toBe(false);
    expect(ctx.bulkBar()).toBeNull();

    first.click();
    ctx.fixture.detectChanges();
    expect(ctx.headerCheckbox()!.checked).toBe(false);
    expect(ctx.headerCheckbox()!.indeterminate).toBe(true);
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');

    ctx.headerCheckbox()!.click();
    ctx.fixture.detectChanges();
    expect(ctx.headerCheckbox()!.checked).toBe(true);
    expect(ctx.headerCheckbox()!.indeterminate).toBe(false);
    expect(ctx.bulkBar()?.textContent).toContain('3 ausgewählt');

    ctx.findButton('Auswahl aufheben')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.headerCheckbox()!.checked).toBe(false);
    expect(ctx.headerCheckbox()!.indeterminate).toBe(false);
    expect(ctx.bulkBar()).toBeNull();
  });

  it('bulk discards selected ideas, announces via live region, clears selection and reloads', async () => {
    const ctx = await renderBulk('EDITOR', {
      'POST /api/ideas/bulk-discard': () =>
        jsonResponse({ discarded: ['i1', 'i2'], failed: [] }),
    });
    const beforeLoads = ctx.ideaLoads();
    ctx.rowCheckbox('Docker Backup Guide')!.click();
    ctx.rowCheckbox('Wartungsfenster Ankündigung')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()?.textContent).toContain('2 ausgewählt');

    ctx.findButton('Ausgewählte verwerfen')!.click();
    await ctx.settle();

    const sent = ctx.requests.filter(
      (r) => r.method === 'POST' && r.url === '/api/ideas/bulk-discard',
    );
    expect(sent.length).toBe(1);
    expect(JSON.parse(String(sent[0].body))).toEqual({ ids: ['i1', 'i2'] });
    expect(ctx.bulkBar()).toBeNull();
    expect(ctx.toast.success).toHaveBeenCalledWith('2 Ideen verworfen');
    expect(ctx.liveTexts().some((t) => t.includes('2 Ideen verworfen'))).toBe(true);
    expect(ctx.ideaLoads()).toBe(beforeLoads + 1);
  });

  it('handles partial failures by alerting details, keeping failed items selected, and reloading', async () => {
    const ctx = await renderBulk('EDITOR', {
      'POST /api/ideas/bulk-discard': () =>
        jsonResponse({
          discarded: ['i1'],
          failed: [
            { id: 'i2', code: 'conflict', message: 'Idee ist bereits in Bearbeitung.' },
          ],
        }),
    });
    const beforeLoads = ctx.ideaLoads();
    ctx.rowCheckbox('Docker Backup Guide')!.click();
    ctx.rowCheckbox('Wartungsfenster Ankündigung')!.click();
    ctx.fixture.detectChanges();

    ctx.findButton('Ausgewählte verwerfen')!.click();
    await ctx.settle();

    const alert = ctx.el.querySelector('[role="alert"]');
    expect(alert).toBeTruthy();
    expect(alert?.classList.contains('z-alert--warning')).toBe(true);
    expect(alert?.textContent).toContain('1 Idee verworfen, 1 fehlgeschlagen');
    expect(alert?.textContent).toContain('Wartungsfenster Ankündigung');
    expect(alert?.textContent).toContain('Idee ist bereits in Bearbeitung.');
    expect(ctx.toast.warning).toHaveBeenCalledWith('1 Idee verworfen, 1 fehlgeschlagen');
    expect(ctx.liveTexts().some((t) => t.includes('1 Idee verworfen, 1 fehlgeschlagen'))).toBe(true);
    expect(ctx.ideaLoads()).toBe(beforeLoads + 1);
    expect(ctx.rowCheckbox('Docker Backup Guide')!.checked).toBe(false);
    expect(ctx.rowCheckbox('Wartungsfenster Ankündigung')!.checked).toBe(true);
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');

    ctx.findButton('Schließen')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.el.querySelector('[role="alert"]')).toBeNull();
  });

  it('guards against duplicate bulk discard requests and disables checkboxes while running', async () => {
    let finish: (r: Response) => void = () => undefined;
    const ctx = await renderBulk('EDITOR', {
      'POST /api/ideas/bulk-discard': () => new Promise<Response>((r) => (finish = r)),
    });
    ctx.rowCheckbox('Docker Backup Guide')!.click();
    ctx.rowCheckbox('Release Notes Q4')!.click();
    ctx.fixture.detectChanges();

    const bulkBtn = ctx.findButton('Ausgewählte verwerfen')!;
    bulkBtn.click();
    await vi.waitFor(
      () =>
        expect(
          ctx.requests.filter((r) => r.method === 'POST' && r.url === '/api/ideas/bulk-discard')
            .length,
        ).toBe(1),
    );
    ctx.fixture.detectChanges();

    expect(bulkBtn.getAttribute('aria-disabled')).toBe('true');
    expect(ctx.headerCheckbox()!.disabled).toBe(true);
    expect(ctx.rowCheckbox('Docker Backup Guide')!.disabled).toBe(true);

    bulkBtn.click();
    expect(
      ctx.requests.filter((r) => r.method === 'POST' && r.url === '/api/ideas/bulk-discard').length,
    ).toBe(1);

    finish(jsonResponse({ discarded: ['i1', 'i3'], failed: [] }));
    await vi.waitFor(() => {
      ctx.fixture.detectChanges();
      expect(ctx.bulkBar()).toBeNull();
    });
  });

  it('keeps selection and shows a danger alert when the bulk discard request fails', async () => {
    const ctx = await renderBulk('EDITOR', {
      'POST /api/ideas/bulk-discard': () =>
        jsonResponse({ error: { code: 'internal', message: 'Datenbank nicht erreichbar.' } }, 500),
    });
    const beforeLoads = ctx.ideaLoads();
    ctx.rowCheckbox('Docker Backup Guide')!.click();
    ctx.fixture.detectChanges();

    ctx.findButton('Ausgewählte verwerfen')!.click();
    await ctx.settle();

    const alert = ctx.el.querySelector('[role="alert"]');
    expect(alert?.classList.contains('z-alert--danger')).toBe(true);
    expect(alert?.textContent).toContain('Datenbank nicht erreichbar.');
    expect(ctx.toast.error).toHaveBeenCalledWith('Datenbank nicht erreichbar.');
    expect(ctx.liveTexts().some((t) => t.includes('Datenbank nicht erreichbar.'))).toBe(true);
    expect(ctx.rowCheckbox('Docker Backup Guide')!.checked).toBe(true);
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');
    expect(ctx.ideaLoads()).toBe(beforeLoads);
  });

  it('clears selection when switching status tabs or updating/clearing search', async () => {
    const ctx = await renderBulk('EDITOR');
    ctx.rowCheckbox('Docker Backup Guide')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');

    // Updating search clears selection so hidden rows cannot be discarded.
    ctx.typeSearch('wartung');
    expect(ctx.bulkBar()).toBeNull();
    ctx.rowCheckbox('Wartungsfenster Ankündigung')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');

    // Clearing search via Escape clears selection.
    ctx.searchInput().dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', cancelable: true, bubbles: true }),
    );
    ctx.fixture.detectChanges();
    expect(ctx.searchInput().value).toBe('');
    expect(ctx.bulkBar()).toBeNull();

    // Clearing search via Reset button clears selection.
    ctx.typeSearch('docker');
    ctx.rowCheckbox('Docker Backup Guide')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');
    ctx.findButton('Zurücksetzen')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()).toBeNull();

    // Switching status tab clears selection and returning to NEW keeps it empty.
    ctx.rowCheckbox('Release Notes Q4')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');
    ctx.findButton('Angenommen')!.click();
    await ctx.settle();
    ctx.findButton('Neu')!.click();
    await ctx.settle();
    expect(ctx.bulkBar()).toBeNull();
    expect(ctx.rowCheckbox('Release Notes Q4')!.checked).toBe(false);
  });

  it('removes an idea from selection after single discard or accept', async () => {
    const ctx = await renderBulk(
      'EDITOR',
      {
        'POST /api/ideas/i1/discard': () =>
          jsonResponse({ ...sampleIdeas[0], status: 'DISCARDED' }),
      },
      { postId: 'p1', jobIds: ['j1'] },
    );
    ctx.rowCheckbox('Docker Backup Guide')!.click();
    ctx.rowCheckbox('Wartungsfenster Ankündigung')!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()?.textContent).toContain('2 ausgewählt');

    [...ctx.el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Verwerfen Docker Backup Guide')!
      .click();
    await ctx.settle();
    expect(ctx.bulkBar()?.textContent).toContain('1 ausgewählt');

    [...ctx.el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Annehmen Wartungsfenster Ankündigung')!
      .click();
    await ctx.settle();
    expect(ctx.bulkBar()).toBeNull();
  });

  it('chunks bulk discard requests into slices of 50, sanitizes errors, and keeps remaining IDs on later failure', async () => {
    const many = Array.from({ length: 65 }, (_, idx) => ({
      ...sampleIdeas[0],
      id: `idea-${idx + 1}`,
      title: `Idee ${idx + 1}`,
    }));
    const batches: string[][] = [];
    const ctx = await renderBulk('EDITOR', {
      'GET /api/ideas': () => jsonResponse(many),
      'POST /api/ideas/bulk-discard': (req) => {
        const body = JSON.parse(String(req.body)) as { ids: string[] };
        batches.push(body.ids);
        if (batches.length === 1) {
          return jsonResponse({
            discarded: body.ids.slice(0, 49),
            failed: [
              {
                id: body.ids[49],
                code: 'conflict',
                message: 'Fehler Bearer supersecret123456',
              },
            ],
          });
        }
        return jsonResponse({ error: { code: 'internal', message: 'Chunk failed' } }, 500);
      },
    });
    ctx.headerCheckbox()!.click();
    ctx.fixture.detectChanges();
    expect(ctx.bulkBar()?.textContent).toContain('65 ausgewählt');

    ctx.findButton('Ausgewählte verwerfen')!.click();
    await ctx.settle();

    expect(batches.length).toBe(2);
    expect(batches[0].length).toBe(50);
    expect(batches[1].length).toBe(15);
    // 1 failed from first chunk + 15 remaining from second chunk = 16 kept selected.
    expect(ctx.bulkBar()?.textContent).toContain('16 ausgewählt');
    expect(ctx.el.textContent).not.toContain('supersecret123456');
  });
});
