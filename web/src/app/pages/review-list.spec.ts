import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { DraftSummary, Role, User } from '../core/models';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
import { ReviewListPage } from './review-list';

function row(over: Partial<DraftSummary> & Record<string, unknown>): DraftSummary {
  return {
    id: 'd1',
    postId: 'p1',
    platform: 'x',
    variantNo: 1,
    adapter: 'claude',
    status: 'IN_REVIEW',
    version: 1,
    selected: true,
    excerpt: 'Kurz.',
    warningCount: 0,
    overLimit: false,
    updatedAt: '2026-12-07T09:00:00Z',
    ideaId: 'i1',
    ideaTitle: 'Idee',
    ...over,
  };
}

function makeUser(role: Role): User {
  return {
    id: 'u1',
    username: role.toLowerCase(),
    displayName: role,
    role,
    active: true,
    createdAt: '2026-12-01T00:00:00Z',
  };
}

async function setup(
  drafts: (url: string) => Response,
  options?: {
    role?: Role;
    extraRoutes?: Record<string, (req: Request) => Response | Promise<Response>>;
  },
) {
  const fake = fakeFetch({
    'GET /api/drafts': (req) => drafts(req.url),
    ...(options?.extraRoutes ?? {}),
  });
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  if (options?.role) {
    TestBed.inject(Session).user.set(makeUser(options.role));
  }
  const fixture = TestBed.createComponent(ReviewListPage);
  const settle = async () => {
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
  };
  await settle();
  return { fixture, el: fixture.nativeElement as HTMLElement, requests: fake.requests, settle };
}

describe('ReviewListPage', () => {
  it('shows the drafts when the platforms fail to load', async () => {
    const { el, requests, fixture } = await setup(() =>
      jsonResponse({ items: [], hasMore: false }),
    );
    expect(el.querySelector('#review-platform')).not.toBeNull();
    expect(el.textContent).not.toContain('werden geladen');
    // The empty platform filter is explained, with a retry.
    expect(el.textContent).toContain('Die Plattformen sind nicht geladen');
    const retry = [...el.querySelectorAll('button')].find(
      (b) =>
        b.textContent?.trim() === 'Erneut versuchen' || b.textContent?.trim() === 'Erneut laden',
    );
    retry!.click();
    await fixture.whenStable();
    expect(requests.filter((r) => r.url === '/api/platforms').length).toBe(2);
  });

  it('loads short rows and shows the excerpt and the number of hints', async () => {
    const { el, requests } = await setup(() =>
      jsonResponse({
        items: [row({ excerpt: 'Anfang…', warningCount: 2, ideaTitle: 'Zeitslots' })],
        hasMore: false,
      }),
    );
    const list = requests.find((r) => r.url.startsWith('/api/drafts?'));
    expect(list?.url).toContain('view=summary');
    expect(list?.url).toContain('limit=100');
    expect(el.textContent).toContain('Zeitslots');
    expect(el.textContent).toContain('Anfang…');
    expect(el.textContent).toContain('2 Hinweise');
    expect(el.textContent).not.toContain('Weitere Entwürfe anzeigen');
  });

  it('says when the list is cut and loads more on request', async () => {
    const { el, requests, settle } = await setup((url) =>
      jsonResponse({ items: [row({})], hasMore: !url.includes('limit=500') }),
    );
    expect(el.textContent).toContain('zuletzt geänderten Entwürfe angezeigt');
    for (const limit of [200, 300, 400, 500]) {
      const more = [...el.querySelectorAll('button')].find((b) =>
        b.textContent?.includes('Weitere Entwürfe anzeigen'),
      );
      more!.click();
      await settle();
      expect(requests.some((r) => r.url.includes(`limit=${limit}`))).toBe(true);
    }
    expect(el.textContent).not.toContain('Weitere Entwürfe anzeigen');
  });

  it('points to the filters when even the largest page is not enough', async () => {
    const { el, settle } = await setup(() => jsonResponse({ items: [row({})], hasMore: true }));
    for (let i = 0; i < 4; i++) {
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.includes('Weitere Entwürfe anzeigen'))!
        .click();
      await settle();
    }
    expect(el.textContent).not.toContain('Weitere Entwürfe anzeigen');
    expect(el.textContent).toContain('Grenze die Liste mit Status oder Plattform ein');
  });

  it('marks the chosen variant and the alternatives that do not go out', async () => {
    const { el } = await setup(() =>
      jsonResponse({
        items: [
          row({ id: 'd1', variantNo: 1, selected: true }),
          row({ id: 'd2', variantNo: 2, selected: false }),
        ],
        hasMore: false,
      }),
    );
    const rows = [...el.querySelectorAll('tbody tr')];
    expect(rows.length).toBe(2);
    expect(rows[0].querySelector('z-badge[status="success"]')?.textContent).toContain('Gewählt');
    expect(rows[0].textContent).not.toContain('Alternative');
    expect(rows[1].textContent).toContain('Alternative – wird nicht veröffentlicht');
    expect(rows[1].textContent).not.toContain('Gewählt');
  });

  it('flags drafts that are too long for the platform', async () => {
    const { el } = await setup(() =>
      jsonResponse({
        items: [row({ id: 'd1', overLimit: true }), row({ id: 'd2', overLimit: false })],
        hasMore: false,
      }),
    );
    const rows = [...el.querySelectorAll('tbody tr')];
    const danger = rows[0].querySelector('z-badge[status="danger"]');
    expect(danger?.textContent).toContain('Zu lang');
    // The "keine" placeholder would contradict the badge.
    expect(rows[0].textContent).not.toContain('keine');
    expect(rows[1].textContent).not.toContain('Zu lang');
    expect(rows[1].textContent).toContain('keine');
  });

  it('offers a PUBLISHED filter and queries published drafts', async () => {
    const { el, requests, settle } = await setup(() =>
      jsonResponse({ items: [row({ status: 'PUBLISHED' })], hasMore: false }),
    );
    const btn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Veröffentlicht',
    );
    expect(btn).toBeDefined();
    btn!.click();
    await settle();
    expect(requests.some((r) => r.url.includes('status=PUBLISHED'))).toBe(true);
  });

  it('filters drafts instantly by title, excerpt, platform, adapter, and variant state', async () => {
    const { el, fixture } = await setup(() =>
      jsonResponse({
        items: [
          row({
            id: 'd1',
            platform: 'bluesky',
            adapter: 'claude',
            selected: true,
            ideaTitle: 'Docker Backup',
            excerpt: 'Kurz erklärt wie Backups laufen.',
          }),
          row({
            id: 'd2',
            platform: 'mastodon',
            adapter: 'codex',
            selected: false,
            ideaTitle: 'Wartungsfenster',
            excerpt: 'Sonntag von 03:00 bis 04:00 Uhr.',
          }),
        ],
        hasMore: false,
      }),
    );
    const search = el.querySelector('#review-search') as HTMLInputElement;
    const type = (value: string) => {
      search.value = value;
      search.dispatchEvent(new Event('input'));
      fixture.detectChanges();
    };
    const rows = () => [...el.querySelectorAll('tbody tr')];
    const statusText = () => el.querySelector('[role="status"]')?.textContent?.trim();

    expect(el.querySelector('[role="search"]')).not.toBeNull();
    expect(rows().length).toBe(2);

    type('bluesky');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Docker Backup');
    expect(statusText()).toContain('1 von 2 Entwürfen');

    type('codex');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Wartungsfenster');

    type('alternative');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Wartungsfenster');

    type('03:00');
    expect(rows().length).toBe(1);
    expect(rows()[0].textContent).toContain('Wartungsfenster');
  });

  it('shows an empty-filter state with reset focus restoration and Escape clear', async () => {
    const { el, fixture } = await setup(() =>
      jsonResponse({ items: [row({ ideaTitle: 'Release Notes' })], hasMore: false }),
    );
    const search = el.querySelector('#review-search') as HTMLInputElement;
    search.value = 'nichts';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    expect(el.querySelector('tbody')).toBeNull();
    expect(el.textContent).toContain('Keine Treffer für diese Suche');
    expect(el.textContent).toContain('nichts');

    const focusSpy = vi.spyOn(search, 'focus');
    const reset = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Suche zurücksetzen',
    )!;
    reset.click();
    fixture.detectChanges();
    expect(search.value).toBe('');
    expect(el.querySelectorAll('tbody tr').length).toBe(1);
    expect(focusSpy).toHaveBeenCalledTimes(1);

    search.value = 'release';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const esc = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true, bubbles: true });
    search.dispatchEvent(esc);
    fixture.detectChanges();
    expect(esc.defaultPrevented).toBe(true);
    expect(search.value).toBe('');
  });

  it('offers resetting the platform filter when no drafts match the chosen platform', async () => {
    const fake = fakeFetch({
      'GET /api/platforms': () =>
        jsonResponse([{ id: 'bluesky', displayName: 'Bluesky', capabilities: {}, auth: 'app' }]),
      'GET /api/drafts': (req) =>
        req.url.includes('platform=bluesky')
          ? jsonResponse({ items: [], hasMore: false })
          : jsonResponse({ items: [row({})], hasMore: false }),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(ReviewListPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;
    const select = el.querySelector('#review-platform') as HTMLSelectElement;
    select.value = 'bluesky';
    select.dispatchEvent(new Event('change'));
    await settle();

    const reset = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Alle Plattformen anzeigen',
    )!;
    expect(reset).toBeDefined();
    reset.click();
    await settle();
    expect(select.value).toBe('');
    expect(el.querySelectorAll('tbody tr').length).toBe(1);
  });

  it('renders platform badges, grouped warning badges, and accessible table semantics', async () => {
    const { el } = await setup(() =>
      jsonResponse({
        items: [
          row({
            id: 'd1',
            platform: 'mastodon',
            variantNo: 2,
            overLimit: true,
            warningCount: 1,
            ideaTitle: 'Update Post',
          }),
        ],
        hasMore: false,
      }),
    );
    expect(el.querySelector('table caption')?.textContent).toContain('Entwürfe');
    const headers = [...el.querySelectorAll('thead th')];
    expect(headers.every((th) => th.getAttribute('scope') === 'col')).toBe(true);

    const platformBadge = el.querySelector('tbody td:nth-child(2) z-badge[status="neutral"]');
    expect(platformBadge?.textContent?.trim()).toBe('Mastodon');

    const warningsCell = el.querySelector('tbody td:nth-child(5)');
    expect(warningsCell?.querySelector('z-badge[status="danger"]')?.textContent).toContain('Zu lang');
    expect(warningsCell?.querySelector('z-badge[status="warning"]')?.textContent).toContain('1 Hinweis');

    const linkText = el.querySelector('tbody a')?.textContent?.replace(/\s+/g, ' ').trim();
    expect(linkText).toBe('Update Post (Mastodon, Variante 2)');
  });

  it('shows a loading live region while drafts load and retries on error', async () => {
    let calls = 0;
    const fake = fakeFetch({
      'GET /api/platforms': () => jsonResponse([]),
      'GET /api/drafts': () => {
        calls++;
        return calls === 1
          ? jsonResponse({ error: { code: 'internal', message: 'Boom' } }, 500)
          : jsonResponse({ items: [row({})], hasMore: false });
      },
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(ReviewListPage);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[role="status"]')?.textContent).toContain(
      'Entwürfe werden geladen',
    );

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
    expect(el.querySelector('[role="status"]')?.textContent).toContain(
      '1 Entwurf im Status In Prüfung',
    );
  });

  it('offers actionable empty states and resets both platform and search filters together', async () => {
    const fake = fakeFetch({
      'GET /api/platforms': () =>
        jsonResponse([{ id: 'mastodon', displayName: 'Mastodon', capabilities: {}, auth: 'oauth' }]),
      'GET /api/drafts': (req) =>
        req.url.includes('status=APPROVED')
          ? jsonResponse({ items: [], hasMore: false })
          : jsonResponse({ items: [row({ platform: 'mastodon', ideaTitle: 'Alpha' })], hasMore: false }),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(ReviewListPage);
    const settle = async () => {
      for (let i = 0; i < 4; i++) {
        await fixture.whenStable();
        fixture.detectChanges();
      }
    };
    await settle();
    const el = fixture.nativeElement as HTMLElement;

    const select = el.querySelector('#review-platform') as HTMLSelectElement;
    select.value = 'mastodon';
    select.dispatchEvent(new Event('change'));
    await settle();
    expect(el.querySelector('table caption')?.textContent).toContain('Mastodon');

    const search = el.querySelector('#review-search') as HTMLInputElement;
    search.value = 'unauffindbar';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    const resetAll = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Alle Filter zurücksetzen',
    )!;
    expect(resetAll).toBeDefined();
    resetAll.click();
    await settle();
    expect(select.value).toBe('');
    expect(search.value).toBe('');
    expect(el.querySelectorAll('tbody tr').length).toBe(1);

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Freigegeben')!
      .click();
    await settle();
    expect(el.querySelector('z-empty-state a[href="/ideas"]')).toBeTruthy();
    const backBtn = [...el.querySelectorAll<HTMLButtonElement>('z-empty-state button')].find(
      (b) => b.textContent?.trim() === 'In Prüfung anzeigen',
    )!;
    expect(backBtn).toBeDefined();
    backBtn.click();
    await settle();
    expect(el.querySelectorAll('tbody tr').length).toBe(1);
  });

  it('guards showMore and refresh against duplicate requests while loading', async () => {
    let finishMore: (r: Response) => void = () => undefined;
    let draftCalls = 0;
    const fake = fakeFetch({
      'GET /api/platforms': () => jsonResponse([]),
      'GET /api/drafts': () => {
        draftCalls++;
        if (draftCalls === 1) {
          return jsonResponse({ items: [row({})], hasMore: true });
        }
        return new Promise<Response>((r) => (finishMore = r));
      },
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(ReviewListPage);
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    const el = fixture.nativeElement as HTMLElement;
    const moreBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Weitere Entwürfe anzeigen'),
    )!;
    const refreshBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Aktualisieren'),
    )!;
    moreBtn.click();
    await vi.waitFor(() => expect(draftCalls).toBe(2));
    fixture.detectChanges();
    expect(moreBtn.getAttribute('aria-disabled')).toBe('true');
    expect(refreshBtn.getAttribute('aria-disabled')).toBe('true');
    moreBtn.click();
    refreshBtn.click();
    expect(draftCalls).toBe(2);

    finishMore(jsonResponse({ items: [row({})], hasMore: false }));
    for (let i = 0; i < 4; i++) {
      await fixture.whenStable();
      fixture.detectChanges();
    }
    expect(refreshBtn.getAttribute('aria-disabled')).toBeNull();
  });

  it('hides bulk selection checkboxes for EDITOR and for non-IN_REVIEW statuses', async () => {
    const editor = await setup(
      () => jsonResponse({ items: [row({ id: 'd1' })], hasMore: false }),
      { role: 'EDITOR' },
    );
    expect(editor.el.querySelectorAll('input[type="checkbox"]').length).toBe(0);
    expect(editor.el.querySelector('[data-testid="bulk-bar"]')).toBeNull();
    TestBed.resetTestingModule();

    const reviewer = await setup(
      () => jsonResponse({ items: [row({ id: 'd1' })], hasMore: false }),
      { role: 'REVIEWER' },
    );
    expect(reviewer.el.querySelectorAll('input[type="checkbox"]').length).toBe(2);

    const approvedTab = [...reviewer.el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Freigegeben',
    )!;
    approvedTab.click();
    await reviewer.settle();
    expect(reviewer.el.querySelectorAll('input[type="checkbox"]').length).toBe(0);
    expect(reviewer.el.querySelector('[data-testid="bulk-bar"]')).toBeNull();
  });

  it('shows accessible checkboxes, indeterminate header state, and selects only visible rows', async () => {
    const { el, fixture } = await setup(
      () =>
        jsonResponse({
          items: [
            row({ id: 'd1', platform: 'mastodon', variantNo: 1, ideaTitle: 'Alpha' }),
            row({ id: 'd2', platform: 'bluesky', variantNo: 2, ideaTitle: 'Beta' }),
          ],
          hasMore: false,
        }),
      { role: 'ADMIN' },
    );

    const headerCheckbox = () =>
      el.querySelector('thead input[type="checkbox"]') as HTMLInputElement;
    const rowCheckboxes = () =>
      [...el.querySelectorAll('tbody input[type="checkbox"]')] as HTMLInputElement[];

    expect(headerCheckbox().getAttribute('aria-label')).toBe('Alle sichtbaren auswählen');
    expect(rowCheckboxes()[0].getAttribute('aria-label')).toBe(
      'Alpha (Mastodon, Variante 1) auswählen',
    );
    expect(rowCheckboxes()[1].getAttribute('aria-label')).toBe(
      'Beta (Bluesky, Variante 2) auswählen',
    );
    expect(el.querySelector('[data-testid="bulk-bar"]')).toBeNull();

    rowCheckboxes()[0].click();
    fixture.detectChanges();
    expect(headerCheckbox().indeterminate).toBe(true);
    expect(el.querySelector('[data-testid="bulk-bar"]')?.textContent).toContain('1 ausgewählt');

    // Filter to Beta only: visible count is 0 selected, header toggles only Beta.
    const search = el.querySelector('#review-search') as HTMLInputElement;
    search.value = 'Beta';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(headerCheckbox().checked).toBe(false);
    expect(headerCheckbox().indeterminate).toBe(false);
    expect(el.querySelector('[data-testid="bulk-bar"]')).toBeNull();

    headerCheckbox().click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="bulk-bar"]')?.textContent).toContain('1 ausgewählt');

    // Clearing the filter shows both drafts selected now.
    search.value = '';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(headerCheckbox().checked).toBe(true);
    expect(headerCheckbox().indeterminate).toBe(false);
    expect(el.querySelector('[data-testid="bulk-bar"]')?.textContent).toContain('2 ausgewählt');

    // Clicking the checked header checkbox clears visible selection.
    headerCheckbox().click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="bulk-bar"]')).toBeNull();
  });

  it('approves all selected drafts, reloads, and announces success politely', async () => {
    let draftCalls = 0;
    const { el, requests, settle } = await setup(
      () => {
        draftCalls++;
        return draftCalls === 1
          ? jsonResponse({
              items: [
                row({ id: 'd1', ideaTitle: 'Alpha' }),
                row({ id: 'd2', ideaTitle: 'Beta' }),
              ],
              hasMore: false,
            })
          : jsonResponse({ items: [], hasMore: false });
      },
      {
        role: 'REVIEWER',
        extraRoutes: {
          'POST /api/drafts/bulk-approve': () =>
            jsonResponse({ approved: ['d1', 'd2'], failed: [] }),
        },
      },
    );

    (el.querySelector('thead input[type="checkbox"]') as HTMLInputElement).click();
    await settle();
    const approveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Ausgewählte freigeben'),
    )!;
    approveBtn.click();
    await settle();

    const post = requests.find((r) => r.method === 'POST' && r.url === '/api/drafts/bulk-approve');
    expect(JSON.parse(typeof post?.body === 'string' ? post.body : '{}')).toEqual({
      ids: ['d1', 'd2'],
      versions: { d1: 1, d2: 1 },
    });
    expect(draftCalls).toBe(2);
    expect(el.querySelector('[data-testid="bulk-bar"]')).toBeNull();
    const alert = el.querySelector('[data-testid="bulk-approve-alert"]');
    expect(alert?.textContent).toContain('2 Entwürfe freigegeben.');
    expect(alert?.getAttribute('role')).toBeNull();
    const live = el.querySelector('[data-testid="bulk-status"]');
    expect(live?.getAttribute('role')).toBe('status');
    expect(live?.getAttribute('aria-live')).toBe('polite');
    expect(live?.textContent?.trim()).toBe('2 Entwürfe freigegeben.');
  });

  it('handles partial failures cleanly, keeps only failed drafts selected, and reloads', async () => {
    let draftCalls = 0;
    const { el, fixture, settle } = await setup(
      () => {
        draftCalls++;
        return jsonResponse({
          items:
            draftCalls === 1
              ? [
                  row({ id: 'd1', platform: 'mastodon', ideaTitle: 'Erfolg Post' }),
                  row({ id: 'd2', platform: 'x', variantNo: 2, ideaTitle: 'Zu Lang Post' }),
                ]
              : [row({ id: 'd2', platform: 'x', variantNo: 2, ideaTitle: 'Zu Lang Post' })],
          hasMore: false,
        });
      },
      {
        role: 'ADMIN',
        extraRoutes: {
          'POST /api/drafts/bulk-approve': () =>
            jsonResponse({
              approved: ['d1'],
              failed: [
                {
                  id: 'd2',
                  code: 'over_limit',
                  message: 'Text überschreitet das Zeichenlimit.',
                },
              ],
            }),
        },
      },
    );

    (el.querySelector('thead input[type="checkbox"]') as HTMLInputElement).click();
    fixture.detectChanges();
    const approveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Ausgewählte freigeben'),
    )!;
    approveBtn.click();
    await settle();

    expect(draftCalls).toBe(2);
    const alert = el.querySelector('[data-testid="bulk-approve-alert"]');
    expect(alert?.getAttribute('role')).toBe('alert');
    expect(alert?.textContent).toContain('1 Entwurf freigegeben');
    expect(alert?.textContent).toContain('1 Entwurf konnte nicht freigegeben werden');
    expect(alert?.textContent).toContain('Zu Lang Post (X, Variante 2)');
    expect(alert?.textContent).toContain('Text überschreitet das Zeichenlimit.');

    const live = el.querySelector('[data-testid="bulk-status"]');
    expect(live?.textContent?.trim()).toContain('1 Entwurf freigegeben');
    expect(live?.textContent?.trim()).toContain('1 Entwurf konnte nicht freigegeben werden');

    // Only the failed item stays selected for retry.
    const rowChecks = [...el.querySelectorAll('tbody input[type="checkbox"]')] as HTMLInputElement[];
    expect(rowChecks.length).toBe(1);
    expect(rowChecks[0].checked).toBe(true);
    expect(el.querySelector('[data-testid="bulk-bar"]')?.textContent).toContain('1 ausgewählt');

    const closeBtn = [...(alert?.querySelectorAll('button') ?? [])].find((b) =>
      b.textContent?.includes('Schließen'),
    )!;
    closeBtn.click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="bulk-approve-alert"]')).toBeNull();
  });

  it('guards against duplicate bulk approve submissions and disables checkboxes while in flight', async () => {
    let finishBulk: (r: Response) => void = () => undefined;
    let bulkCalls = 0;
    const { el, fixture } = await setup(
      () => jsonResponse({ items: [row({ id: 'd1' }), row({ id: 'd2' })], hasMore: false }),
      {
        role: 'REVIEWER',
        extraRoutes: {
          'POST /api/drafts/bulk-approve': () => {
            bulkCalls++;
            return new Promise<Response>((r) => (finishBulk = r));
          },
        },
      },
    );

    const headerCheck = el.querySelector('thead input[type="checkbox"]') as HTMLInputElement;
    headerCheck.click();
    fixture.detectChanges();

    const approveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Ausgewählte freigeben'),
    )!;
    approveBtn.click();
    await vi.waitFor(() => expect(bulkCalls).toBe(1));
    fixture.detectChanges();

    expect(
      (approveBtn as HTMLButtonElement).disabled ||
        approveBtn.getAttribute('aria-disabled') === 'true',
    ).toBe(true);
    expect(headerCheck.disabled).toBe(true);
    expect((el.querySelector('tbody input[type="checkbox"]') as HTMLInputElement).disabled).toBe(
      true,
    );

    approveBtn.click();
    expect(bulkCalls).toBe(1);

    finishBulk(jsonResponse({ approved: ['d1', 'd2'], failed: [] }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(el.querySelector('[data-testid="bulk-bar"]')).toBeNull();
    });
  });

  it('shows a readable alert and keeps selection intact when bulk approve throws', async () => {
    const { el, fixture, settle } = await setup(
      () => jsonResponse({ items: [row({ id: 'd1', ideaTitle: 'Retry Post' })], hasMore: false }),
      {
        role: 'REVIEWER',
        extraRoutes: {
          'POST /api/drafts/bulk-approve': () =>
            jsonResponse({ error: { code: 'internal', message: 'Boom' } }, 500),
        },
      },
    );

    (el.querySelector('tbody input[type="checkbox"]') as HTMLInputElement).click();
    fixture.detectChanges();
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Ausgewählte freigeben'))!
      .click();
    await settle();

    const alert = el.querySelector('[data-testid="bulk-approve-alert"]');
    expect(alert?.getAttribute('role')).toBe('alert');
    expect(alert?.textContent).toContain('Sammelfreigabe fehlgeschlagen');
    expect((el.querySelector('tbody input[type="checkbox"]') as HTMLInputElement).checked).toBe(
      true,
    );
  });

  it('disables bulk submit when more than 50 drafts are selected', async () => {
    const many = Array.from({ length: 51 }, (_, idx) =>
      row({ id: `d${idx + 1}`, ideaTitle: `Entwurf ${idx + 1}` }),
    );
    const { el, fixture, requests } = await setup(
      () => jsonResponse({ items: many, hasMore: false }),
      { role: 'ADMIN' },
    );

    (el.querySelector('thead input[type="checkbox"]') as HTMLInputElement).click();
    fixture.detectChanges();
    const bar = el.querySelector('[data-testid="bulk-bar"]');
    expect(bar?.textContent).toContain('51 ausgewählt');
    expect(bar?.textContent).toContain('Maximal 50 Entwürfe gleichzeitig freigeben.');
    const approveBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Ausgewählte freigeben'),
    ) as HTMLButtonElement;
    expect(approveBtn.disabled || approveBtn.getAttribute('aria-disabled') === 'true').toBe(true);
    approveBtn.click();
    expect(requests.some((r) => r.url === '/api/drafts/bulk-approve')).toBe(false);
  });

  it('renders media badges only when the draft payload includes media info', async () => {
    const { el, fixture } = await setup(() =>
      jsonResponse({
        items: [
          row({ id: 'd1', ideaTitle: 'Nur Text' }),
          row({ id: 'd2', ideaTitle: 'Ein Bild', mediaCount: 1 }),
          row({ id: 'd3', ideaTitle: 'Galerie', media: [{ id: 'm1' }, { id: 'm2' }, { id: 'm3' }] }),
          row({ id: 'd4', ideaTitle: 'Nur Flag', hasMedia: true }),
        ],
        hasMore: false,
      }),
    );

    const rows = [...el.querySelectorAll('tbody tr')];
    expect(rows[0].querySelector('[data-testid="media-badge"]')).toBeNull();
    expect(rows[0].textContent).toContain('keine');
    expect(rows[1].querySelector('[data-testid="media-badge"]')?.textContent?.trim()).toBe(
      '1 Medium',
    );
    expect(rows[1].textContent).not.toContain('keine');
    expect(rows[2].querySelector('[data-testid="media-badge"]')?.textContent?.trim()).toBe(
      '3 Medien',
    );
    expect(rows[3].querySelector('[data-testid="media-badge"]')?.textContent?.trim()).toBe(
      'Mit Medien',
    );

    const search = el.querySelector('#review-search') as HTMLInputElement;
    search.value = 'medien';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.querySelectorAll('tbody tr').length).toBe(3);
  });

  it('removes only submitted IDs on bulk approve without wiping hidden selections', async () => {
    const items = [
      row({ id: 'd1', ideaTitle: 'Alpha', status: 'IN_REVIEW' }),
      row({ id: 'd2', ideaTitle: 'Beta', status: 'IN_REVIEW' }),
    ];
    const { el, fixture, requests, settle } = await setup(
      () => jsonResponse({ items, hasMore: false }),
      {
        role: 'ADMIN',
        extraRoutes: {
          'POST /api/drafts/bulk-approve': () =>
            jsonResponse({ approved: ['d1'], failed: [] }),
        },
      },
    );
    const search = el.querySelector('#review-search') as HTMLInputElement;
    // Select both d1 and d2.
    (el.querySelector('thead input[type="checkbox"]') as HTMLInputElement).click();
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="bulk-bar"]')?.textContent).toContain('2 ausgewählt');

    // Filter down to Alpha only so Beta is hidden, then approve.
    search.value = 'Alpha';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Ausgewählte freigeben'))!
      .click();
    await settle();

    const approveReq = requests.find((r) => r.url === '/api/drafts/bulk-approve');
    expect(JSON.parse(String(approveReq?.body))).toEqual({
      ids: ['d1'],
      versions: { d1: 1 },
    });
    // Clear search -> Beta should still be selected.
    search.value = '';
    search.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.querySelector('[data-testid="bulk-bar"]')?.textContent).toContain('1 ausgewählt');
  });
});
