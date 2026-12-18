import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { DraftSummary } from '../core/models';
import { fakeFetch, jsonResponse } from '../core/testing';
import { ReviewListPage } from './review-list';

function row(over: Partial<DraftSummary>): DraftSummary {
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

async function setup(drafts: (url: string) => Response) {
  const fake = fakeFetch({ 'GET /api/drafts': (req) => drafts(req.url) });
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
});
