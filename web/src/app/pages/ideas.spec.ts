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
      .find((b) => b.textContent?.trim() === 'Idee speichern')!
      .click();
    await vi.waitFor(() => expect(fake.requests.length).toBe(1));
    fixture.detectChanges();
    expect(ref.disableClose).toBe(true);
    const cancel = buttons().find((b) => b.textContent?.trim() === 'Abbrechen')!;
    expect(cancel.disabled).toBe(true);
    cancel.click();
    expect(ref.close).not.toHaveBeenCalled();

    finish(jsonResponse({ id: 'i1', title: 'Eigene Idee' }));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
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
        .find((b) => b.textContent?.trim() === 'Eigene Idee')!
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
