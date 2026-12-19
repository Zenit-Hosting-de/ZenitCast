import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { Role, User } from '../core/models';
import { Session } from '../core/session';
import { Responder, emptyResponse, fakeFetch, jsonResponse } from '../core/testing';
import { CampaignDialog, CampaignsPage } from './campaigns';

const editor: User = {
  id: 'u1',
  username: 'eva',
  displayName: 'Eva',
  role: 'EDITOR',
  active: true,
  createdAt: '2026-01-01T00:00:00Z',
};

const campaign = { id: 'c1', slug: 'winter', name: 'Winter', description: '', active: true };

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function setup(report: unknown) {
  const fake = fakeFetch({
    'GET /api/campaigns': () => jsonResponse([campaign]),
    'GET /api/campaigns/c1/report': () => jsonResponse(report),
  });
  TestBed.configureTestingModule({
    providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
  });
  TestBed.inject(Session).user.set(editor);
  const fixture = TestBed.createComponent(CampaignsPage);
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const open = [...el.querySelectorAll('button')].find((b) =>
    b.textContent?.includes('Auswertung'),
  );
  open?.click();
  await settle(fixture);
  return el;
}

describe('CampaignsPage', () => {
  it('lists campaigns with phase and period as words', async () => {
    const el = await setup({ campaign, byPlatform: [], posts: [] });
    const text = el.textContent ?? '';
    expect(text).toContain('Läuft');
    expect(text).toContain('Ohne Zeitraum');
  });

  it('reports totals, rates per platform and posts with metrics', async () => {
    const hourAgo = new Date(Date.now() - 3_600_000).toISOString();
    const el = await setup({
      campaign,
      byPlatform: [
        {
          platform: 'mastodon',
          posts: 2,
          impressions: 1500,
          clicks: 30,
          likes: 5,
          shares: 2,
          comments: 1,
        },
        {
          platform: 'discord',
          posts: 1,
          impressions: 500,
          clicks: 0,
          likes: 0,
          shares: 0,
          comments: 0,
        },
      ],
      posts: [
        {
          publication: {
            id: 'p1',
            draftId: 'd1',
            platform: 'mastodon',
            status: 'PUBLISHED',
            publishedAt: hourAgo,
          },
          draftText: 'Winteraktion startet',
          ideaTitle: 'Winter',
          metrics: { fetchedAt: hourAgo, impressions: 1500, clicks: 30, likes: 5 },
        },
        {
          publication: {
            id: 'p2',
            draftId: 'd2',
            platform: 'discord',
            status: 'PUBLISHED',
            publishedAt: hourAgo,
          },
          draftText: 'Neu im Shop',
          ideaTitle: 'Shop',
        },
      ],
    });
    const text = el.textContent ?? '';
    expect(text).toContain('2.000'); // impressions total
    expect(text).toContain('Klickrate 1,5\u00a0%');
    expect(text).toContain('75\u00a0%'); // share of mastodon impressions
    expect(text).toContain('Winteraktion startet');
    expect(text).toContain('vor 1 Stunde');
    expect(text).toContain('Noch nicht abgerufen');
    expect(text).toContain('Discord-Kennzahlen');
    expect(text).toContain('Reaktionen & Threads');
    expect(text).toContain('/ Reaktionen');
    expect(text).toContain('/ Threads');
    const tables = el.querySelectorAll('table caption');
    expect([...tables].map((c) => c.textContent?.trim())).toEqual([
      'Alle Kampagnen',
      'Kennzahlen der Kampagne Winter pro Plattform',
      'Veröffentlichte Posts der Kampagne Winter',
    ]);
  });

  it('pages through the posts of a large report', async () => {
    const post = (i: number) => ({
      publication: {
        id: `p${i}`,
        draftId: `d${i}`,
        platform: 'mastodon',
        status: 'PUBLISHED',
        publishedAt: new Date(Date.now() - i * 3_600_000).toISOString(),
      },
      draftText: `Post ${i}`,
      ideaTitle: '',
    });
    const offsets: string[] = [];
    const fake = fakeFetch({
      'GET /api/campaigns': () => jsonResponse([campaign]),
      'GET /api/campaigns/c1/report': (req) => {
        const offset = Number(new URL(req.url, 'http://x').searchParams.get('offset') ?? 0);
        offsets.push(new URL(req.url, 'http://x').search);
        return jsonResponse({
          campaign,
          byPlatform: [
            {
              platform: 'mastodon',
              posts: 120,
              likes: 0,
              shares: 0,
              comments: 0,
              impressions: 0,
              clicks: 0,
            },
          ],
          posts: Array.from({ length: offset === 100 ? 20 : 50 }, (_, i) => post(offset + i)),
          totalPosts: 120,
          offset,
          limit: 50,
        });
      },
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(editor);
    const fixture = TestBed.createComponent(CampaignsPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const button = (label: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.includes(label));
    button('Auswertung')?.click();
    await settle(fixture);
    expect(el.textContent).toContain('Posts 1 bis 50 von 120');
    expect(button('Neuere Posts')?.disabled).toBe(true);
    button('Ältere Posts')?.click();
    await settle(fixture);
    button('Ältere Posts')?.click();
    await settle(fixture);
    expect(el.textContent).toContain('Posts 101 bis 120 von 120');
    expect(button('Ältere Posts')?.disabled).toBe(true);
    expect(offsets).toEqual(['?offset=0&limit=50', '?offset=50&limit=50', '?offset=100&limit=50']);
  });

  it('warns when Meta views and impressions are summed together', async () => {
    const el = await setup({
      campaign,
      byPlatform: [
        {
          platform: 'meta',
          posts: 2,
          likes: 0,
          shares: 0,
          comments: 0,
          impressions: 40,
          clicks: 0,
          impressionMetrics: ['impressions', 'views'],
        },
        {
          platform: 'mastodon',
          posts: 1,
          likes: 0,
          shares: 0,
          comments: 0,
          impressions: 5,
          clicks: 0,
          impressionMetrics: [],
        },
      ],
      posts: [],
      totalPosts: 3,
      offset: 0,
      limit: 50,
    });
    const text = el.textContent ?? '';
    expect(text).toContain('Aufrufe und Impressionen gemischt');
    expect(text).not.toContain('Discord-Kennzahlen');
    expect(text).toContain('Keine veröffentlichten Posts in dieser Ansicht');
    expect(text).not.toContain('Posts 1 bis');
  });

  it('explains when metrics are missing', async () => {
    const el = await setup({ campaign, byPlatform: [], posts: [] });
    expect(el.textContent).toContain('Noch keine Kennzahlen');
    expect(el.textContent).toContain('1 Stunde');
    expect(el.textContent).toContain('Bot-Konten');
  });

  it('saves a slug the server accepts, such as one with an underscore', async () => {
    const stored = { ...campaign, slug: 'black_friday-' };
    const fake = fakeFetch({ 'PATCH /api/campaigns/c1': () => jsonResponse(stored) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: stored },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(CampaignDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(JSON.parse(String(patch?.body))).toEqual(
      expect.objectContaining({ slug: 'black_friday-' }),
    );
  });

  it('clears the end date when the field is emptied', async () => {
    const fake = fakeFetch({ 'PATCH /api/campaigns/c1': () => jsonResponse(campaign) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { ...campaign, endsAt: '2026-12-31T22:00:00Z' } },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(CampaignDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const end = el.querySelector('#camp-end') as HTMLInputElement;
    expect(end.value).not.toBe('');
    end.value = '';
    end.dispatchEvent(new Event('input'));
    await settle(fixture);
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(JSON.parse(String(patch?.body))).toEqual(
      expect.objectContaining({ startsAt: null, endsAt: null }),
    );
  });

  it('shows German date previews and rejects an end date before the start date', async () => {
    const fake = fakeFetch({ 'POST /api/campaigns': () => jsonResponse(campaign) });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: null },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(CampaignDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const set = (id: string, value: string) => {
      const input = el.querySelector(`#${id}`) as HTMLInputElement;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    set('camp-name', 'Herbst');
    set('camp-slug', 'herbst');
    set('camp-start', '2026-10-10T12:00');
    set('camp-end', '2026-10-09T12:00');
    await settle(fixture);
    expect(el.querySelector('#camp-start-preview')?.textContent?.trim()).toContain('10.10.2026');
    expect(el.querySelector('#camp-end-preview')?.textContent?.trim()).toContain('09.10.2026');
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(fixture);
    expect(el.textContent).toContain('Das Ende darf nicht vor dem Beginn liegen.');
    expect(fake.requests).toEqual([]);
    expect(ref.close).not.toHaveBeenCalled();
  });

  it('disables close and ignores duplicate submits while saving', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'PATCH /api/campaigns/c1': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: campaign },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(CampaignDialog);
    await settle(fixture);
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

    finish(jsonResponse(campaign));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalledWith(campaign));
    expect(ref.disableClose).toBe(false);
  });

  it('links the active toggle via aria-labelledby to its visible label', async () => {
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fakeFetch({}).fetch },
        { provide: DIALOG_DATA, useValue: campaign },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(CampaignDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const toggle = el.querySelector('z-toggle input[role="switch"]');
    expect(toggle?.getAttribute('aria-labelledby')).toBe('camp-active-label');
    expect(el.querySelector('#camp-active-label')?.textContent?.trim()).toBe('Aktiv');
  });
});

describe('CampaignsPage actions', () => {
  async function render(
    role: Role,
    routes: Record<string, Responder> = {},
    dialog: { open?: unknown; confirm?: boolean } = {},
  ) {
    const fake = fakeFetch({
      'GET /api/campaigns': () => jsonResponse([campaign]),
      'GET /api/campaigns/c1/report': () => jsonResponse({ byPlatform: [], posts: [] }),
      ...routes,
    });
    const toast = { success: vi.fn(), error: vi.fn() };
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
    const fixture = TestBed.createComponent(CampaignsPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const button = (label: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.trim().startsWith(label));
    const click = async (label: string) => {
      button(label)!.click();
      await settle(fixture);
    };
    const count = (method: string, url: string) =>
      fake.requests.filter((r) => r.method === method && r.url === url).length;
    return { el, button, click, count, toast, zDialog };
  }

  it('lets reviewers open reports but not change campaigns', async () => {
    const { button } = await render('REVIEWER');
    expect(button('Auswertung')).toBeDefined();
    expect(button('Kampagne anlegen')).toBeUndefined();
    expect(button('Bearbeiten')).toBeUndefined();
    expect(button('Löschen')).toBeUndefined();
  });

  it('deletes a campaign after confirmation and closes its open report', async () => {
    const { el, click, count, toast } = await render('EDITOR', {
      'DELETE /api/campaigns/c1': () => emptyResponse(),
    });
    await click('Auswertung');
    expect(el.textContent).toContain('Auswertung: Winter');
    await click('Löschen');
    expect(count('DELETE', '/api/campaigns/c1')).toBe(1);
    expect(toast.success).toHaveBeenCalledWith('Kampagne Winter gelöscht');
    expect(el.textContent).not.toContain('Auswertung: Winter');
    expect(count('GET', '/api/campaigns')).toBe(2);
  });

  it('keeps the campaign when deleting is cancelled or fails', async () => {
    const cancelled = await render('EDITOR', {}, { confirm: false });
    await cancelled.click('Löschen');
    expect(cancelled.count('DELETE', '/api/campaigns/c1')).toBe(0);
    TestBed.resetTestingModule();

    const { click, toast } = await render('EDITOR', {
      'DELETE /api/campaigns/c1': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Wird noch verwendet.' } }, 409),
    });
    await click('Löschen');
    expect(toast.error).toHaveBeenCalledWith('Wird noch verwendet.');
  });

  it('reloads the list after a campaign was saved in the dialog', async () => {
    const { click, count, toast, zDialog } = await render(
      'EDITOR',
      {},
      { open: { ...campaign, name: 'Sommer' } },
    );
    await click('Bearbeiten');
    expect(zDialog.open).toHaveBeenCalledWith(CampaignDialog, { data: campaign });
    expect(toast.success).toHaveBeenCalledWith('Kampagne Sommer gespeichert');
    expect(count('GET', '/api/campaigns')).toBe(2);
  });

  it('filters campaigns by search query and status, shows live count, and resets cleanly', async () => {
    const paused = { id: 'c2', slug: 'fruehling', name: 'Frühling', description: '', active: false };
    const fake = fakeFetch({
      'GET /api/campaigns': () => jsonResponse([campaign, paused]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(editor);
    const fixture = TestBed.createComponent(CampaignsPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;

    const status = el.querySelector('p[role="status"][aria-live="polite"]');
    expect(status?.textContent?.trim()).toBe('2 Kampagnen');

    const search = el.querySelector('#campaigns-search') as HTMLInputElement;
    search.value = 'fruehling';
    search.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(status?.textContent?.trim()).toBe('1 von 2 Kampagnen');
    expect(el.textContent).toContain('Frühling');
    expect(el.textContent).not.toContain('Winter');

    const select = el.querySelector('#campaigns-status') as HTMLSelectElement;
    select.value = 'running';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(status?.textContent?.trim()).toBe('0 von 2 Kampagnen');
    expect(el.textContent).toContain('Keine Kampagne passt zum Filter');

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Filter zurücksetzen')!
      .click();
    await settle(fixture);
    expect(status?.textContent?.trim()).toBe('2 Kampagnen');
    expect(el.textContent).toContain('Winter');
    expect(el.textContent).toContain('Frühling');
  });

  it('formats zero, null, NaN, and Infinity report metrics safely', async () => {
    const el = await setup({
      campaign,
      byPlatform: [
        {
          platform: 'mastodon',
          posts: 0,
          impressions: 0,
          clicks: Number.NaN,
          likes: Number.POSITIVE_INFINITY,
          shares: 0,
          comments: 0,
        },
      ],
      posts: [
        {
          publication: {
            id: 'p1',
            draftId: 'd1',
            platform: 'mastodon',
            status: 'PUBLISHED',
            publishedAt: new Date().toISOString(),
          },
          draftText: 'Null Metrik Post',
          ideaTitle: '',
          metrics: {
            fetchedAt: new Date().toISOString(),
            impressions: Number.NaN,
            clicks: 0,
            likes: Number.POSITIVE_INFINITY,
          },
        },
      ],
    });
    const text = el.textContent ?? '';
    expect(text).not.toContain('NaN');
    expect(text).not.toContain('Infinity');
    expect(text).not.toContain('∞');
    expect(text).toContain('Klickrate –');
  });

  it('shows load error with retry when campaigns fail to load', async () => {
    let calls = 0;
    const fake = fakeFetch({
      'GET /api/campaigns': () => {
        calls++;
        return calls === 1
          ? jsonResponse({ error: { code: 'internal', message: 'API down.' } }, 500)
          : jsonResponse([campaign]);
      },
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set(editor);
    const fixture = TestBed.createComponent(CampaignsPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    expect(el.textContent).toContain('API down.');
    (el.querySelector('app-load-error button') as HTMLButtonElement).click();
    await settle(fixture);
    expect(calls).toBe(2);
    expect(el.textContent).toContain('Winter');
  });

  it('guards against duplicate delete requests while deletion is in flight', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'GET /api/campaigns': () => jsonResponse([campaign]),
      'DELETE /api/campaigns/c1': () => new Promise<Response>((r) => (finish = r)),
    });
    const zDialog = {
      open: vi.fn(),
      confirm: vi.fn(() => of(true)),
    };
    const toast = { success: vi.fn(), error: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZDialog, useValue: zDialog },
        { provide: ZToast, useValue: toast },
      ],
    });
    TestBed.inject(Session).user.set(editor);
    const fixture = TestBed.createComponent(CampaignsPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const delBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Löschen'),
    )!;
    delBtn.click();
    await vi.waitFor(() =>
      expect(fake.requests.filter((r) => r.method === 'DELETE').length).toBe(1),
    );
    fixture.detectChanges();
    expect(delBtn.disabled).toBe(true);
    delBtn.click();
    expect(fake.requests.filter((r) => r.method === 'DELETE').length).toBe(1);
    finish(emptyResponse());
    await settle(fixture);
    expect(toast.success).toHaveBeenCalledWith('Kampagne Winter gelöscht');
  });

  it('renders only valid http(s) publication links and drops unsafe or malformed URLs', async () => {
    const el = await setup({
      campaign,
      byPlatform: [
        {
          platform: 'mastodon',
          posts: 3,
          impressions: 100,
          clicks: 5,
          likes: 1,
          shares: 0,
          comments: 0,
        },
      ],
      posts: [
        {
          publication: {
            id: 'p1',
            draftId: 'd1',
            platform: 'mastodon',
            status: 'PUBLISHED',
            externalUrl: 'https://mastodon.example/@zenit/1',
            publishedAt: new Date().toISOString(),
          },
          draftText: 'Safe',
          ideaTitle: '',
        },
        {
          publication: {
            id: 'p2',
            draftId: 'd2',
            platform: 'mastodon',
            status: 'PUBLISHED',
            externalUrl: 'javascript:alert(1)',
            publishedAt: new Date().toISOString(),
          },
          draftText: 'Unsafe',
          ideaTitle: '',
        },
        {
          publication: {
            id: 'p3',
            draftId: 'd3',
            platform: 'mastodon',
            status: 'PUBLISHED',
            externalUrl: 'https://',
            publishedAt: new Date().toISOString(),
          },
          draftText: 'Malformed',
          ideaTitle: '',
        },
      ],
    });
    const externalLinks = [...el.querySelectorAll('a[target="_blank"]')];
    expect(externalLinks.length).toBe(1);
    expect(externalLinks[0].getAttribute('href')).toBe('https://mastodon.example/@zenit/1');
    expect(externalLinks[0].getAttribute('rel')).toBe('noopener noreferrer');
  });
});
