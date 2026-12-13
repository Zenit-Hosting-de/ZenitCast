import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { Role, User } from '../core/models';
import { Session } from '../core/session';
import { Responder, emptyResponse, fakeFetch, jsonResponse } from '../core/testing';
import {
  CampaignDialog,
  CampaignsPage,
  FALLBACK_CAMPAIGN_TEMPLATES,
  templateSlug,
} from './campaigns';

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
    const tables = el.querySelectorAll('table caption');
    expect([...tables].map((c) => c.textContent?.trim())).toEqual([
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
    expect(text).not.toContain('Posts 1 bis');
  });

  it('explains when metrics are missing', async () => {
    const el = await setup({ campaign, byPlatform: [], posts: [] });
    expect(el.textContent).toContain('Noch keine Kennzahlen');
    expect(el.textContent).toContain('1 Stunde');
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
});

describe('CampaignsPage templates and suggestions', () => {
  const suggestion = {
    id: 'sug-1',
    sourceId: 'src-1',
    sourceItemId: 'item-1',
    templateId: 'gameserver-launch',
    templateName: 'GameServer-Launch',
    suggestedName: 'Hytale Server Launch',
    suggestedSlug: 'gameserver-launch-hytale',
    description: 'Neue GameServer-Reihe',
    reason: 'Hosting-Feed meldet neues Spiel',
    tags: ['gameserver', 'launch'],
    status: 'PENDING' as const,
    createdAt: '2026-12-07T09:00:00Z',
  };

  async function renderPage(
    role: Role,
    routes: Record<string, Responder> = {},
    dialogResult?: unknown,
  ) {
    const fake = fakeFetch({
      'GET /api/campaigns': () => jsonResponse([campaign]),
      'GET /api/campaigns/templates': () => jsonResponse(FALLBACK_CAMPAIGN_TEMPLATES),
      'GET /api/campaigns/suggestions': () => jsonResponse([suggestion]),
      ...routes,
    });
    const toast = { success: vi.fn(), error: vi.fn() };
    const zDialog = {
      open: vi.fn(() => ({ closed: of(dialogResult) })),
      confirm: vi.fn(() => of(true)),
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
    return { el, fake, toast, zDialog, fixture };
  }

  it('shows all 5 Zenit-Hosting templates even when the templates endpoint fails', async () => {
    const { el } = await renderPage('EDITOR', {
      'GET /api/campaigns/templates': () =>
        jsonResponse({ error: { code: 'unavailable', message: 'Offline' } }, 503),
    });
    const text = el.textContent ?? '';
    for (const name of [
      'GameServer-Launch',
      'Promo/Rabatt',
      'Feature-Release',
      'Tech-Tipp',
      'Status/Uptime-Highlight',
    ]) {
      expect(text).toContain(name);
    }
  });

  it('opens the campaign dialog prefilled when an editor selects a template', async () => {
    const created = {
      id: 'c-tpl',
      slug: 'gameserver-launch-20261213',
      name: 'GameServer-Launch',
      description: 'Neues GameServer-Produkt',
      active: true,
    };
    const { el, fake, toast, zDialog, fixture } = await renderPage('EDITOR', {}, created);
    const btn = [...el.querySelectorAll('button')].find(
      (b) =>
        b.textContent?.includes('Template verwenden') &&
        b.textContent?.includes('GameServer-Launch'),
    )!;
    btn.click();
    await settle(fixture);
    expect(zDialog.open).toHaveBeenCalledWith(CampaignDialog, {
      data: { template: FALLBACK_CAMPAIGN_TEMPLATES[0] },
    });
    expect(toast.success).toHaveBeenCalledWith('Kampagne GameServer-Launch gespeichert');
    expect(fake.requests.filter((r) => r.url === '/api/campaigns').length).toBe(2);
  });

  it('hides template and suggestion action buttons from reviewers (RBAC)', async () => {
    const { el } = await renderPage('REVIEWER');
    expect(el.textContent).toContain('GameServer-Launch');
    expect(el.textContent).toContain('Hytale Server Launch');
    const buttons = [...el.querySelectorAll('button')].map((b) => b.textContent?.trim() ?? '');
    expect(buttons.some((t) => t.startsWith('Template verwenden'))).toBe(false);
    expect(buttons.some((t) => t.startsWith('Übernehmen'))).toBe(false);
    expect(buttons.some((t) => t.startsWith('Verwerfen'))).toBe(false);
  });

  it('accepts a pending campaign suggestion and reloads campaigns and suggestions', async () => {
    let accepted = false;
    const { el, fake, toast, fixture } = await renderPage('EDITOR', {
      'GET /api/campaigns/suggestions': () => jsonResponse(accepted ? [] : [suggestion]),
      'POST /api/campaigns/suggestions/sug-1/accept': () => {
        accepted = true;
        return jsonResponse({
          campaign: {
            id: 'c-sug',
            slug: suggestion.suggestedSlug,
            name: suggestion.suggestedName,
            description: suggestion.description,
            active: true,
          },
          suggestion: { ...suggestion, status: 'ACCEPTED', campaignId: 'c-sug' },
        });
      },
    });
    expect(el.textContent).toContain('Hytale Server Launch');
    expect(el.textContent).toContain('Hosting-Feed meldet neues Spiel');
    expect(el.textContent).toContain('gameserver');

    const acceptBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Übernehmen'),
    )!;
    acceptBtn.click();
    await settle(fixture);
    expect(
      fake.requests.some(
        (r) => r.method === 'POST' && r.url === '/api/campaigns/suggestions/sug-1/accept',
      ),
    ).toBe(true);
    expect(toast.success).toHaveBeenCalledWith(
      'Kampagne Hytale Server Launch aus Vorschlag übernommen',
    );
    expect(el.textContent).toContain('Keine offenen Vorschläge');
  });

  it('dismisses a pending campaign suggestion and surfaces errors', async () => {
    const { el, fake, toast, fixture } = await renderPage('EDITOR', {
      'POST /api/campaigns/suggestions/sug-1/dismiss': () =>
        jsonResponse({ ...suggestion, status: 'DISMISSED' }),
    });
    const dismissBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Verwerfen'),
    )!;
    dismissBtn.click();
    await settle(fixture);
    expect(
      fake.requests.some(
        (r) => r.method === 'POST' && r.url === '/api/campaigns/suggestions/sug-1/dismiss',
      ),
    ).toBe(true);
    expect(toast.success).toHaveBeenCalledWith('Vorschlag Hytale Server Launch verworfen');
    expect(el.textContent).toContain('Keine offenen Vorschläge');

    TestBed.resetTestingModule();
    const fail = await renderPage('EDITOR', {
      'POST /api/campaigns/suggestions/sug-1/accept': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Slug bereits vergeben.' } }, 409),
    });
    const acceptBtn = [...fail.el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Übernehmen'),
    )!;
    acceptBtn.click();
    await settle(fail.fixture);
    expect(fail.toast.error).toHaveBeenCalledWith('Slug bereits vergeben.');
  });

  it('creates a campaign from a template in CampaignDialog and shows slug conflict errors', async () => {
    let failConflict = true;
    const fake = fakeFetch({
      'POST /api/campaigns/from-template': () =>
        failConflict
          ? jsonResponse({ error: { code: 'conflict', message: 'Slug bereits vergeben.' } }, 409)
          : jsonResponse({
              id: 'c-new',
              slug: 'gameserver-launch-neu',
              name: 'GameServer-Launch',
              description: '',
              active: true,
            }),
    });
    const closed: unknown[] = [];
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { template: FALLBACK_CAMPAIGN_TEMPLATES[0] } },
        { provide: DialogRef, useValue: { close: (v: unknown) => closed.push(v) } },
      ],
    });
    const fixture = TestBed.createComponent(CampaignDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const nameInput = el.querySelector('#camp-name') as HTMLInputElement;
    const slugInput = el.querySelector('#camp-slug') as HTMLInputElement;
    const startInput = el.querySelector('#camp-start') as HTMLInputElement;
    const endInput = el.querySelector('#camp-end') as HTMLInputElement;
    expect(nameInput.value).toBe('GameServer-Launch');
    expect(slugInput.value).toMatch(/^gameserver-launch-\d{8}$/);
    expect(startInput.value).not.toBe('');
    expect(endInput.value).not.toBe('');

    const saveBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Speichern',
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(closed).toEqual([]);
    expect(el.textContent).toContain('Slug bereits vergeben.');

    failConflict = false;
    slugInput.value = 'gameserver-launch-neu';
    slugInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    saveBtn.click();
    await settle(fixture);
    expect(closed.length).toBe(1);
    const post = fake.requests.filter((r) => r.method === 'POST').at(-1);
    expect(JSON.parse(String(post?.body))).toMatchObject({
      templateId: 'gameserver-launch',
      slug: 'gameserver-launch-neu',
    });
  });

  it('handles null arrays from Go JSON responses safely for templates and suggestions', async () => {
    const { el } = await renderPage('EDITOR', {
      'GET /api/campaigns/templates': () =>
        jsonResponse([
          {
            id: 'minimal-tpl',
            name: 'Minimal Template',
            slugPrefix: 'minimal',
            category: 'Test',
            description: 'Kurzbeschreibung',
            defaultDurationDays: 1,
            recommendedPlatforms: null,
            hashtags: null,
            promptHints: '',
            matchTags: null,
          },
        ]),
      'GET /api/campaigns/suggestions': () =>
        jsonResponse([
          {
            ...suggestion,
            id: 'sug-null-tags',
            suggestedName: 'Ohne Tags Vorschlag',
            tags: null,
          },
        ]),
    });
    expect(el.textContent).toContain('Minimal Template');
    expect(el.textContent).toContain('1 Tag');
    expect(el.textContent).toContain('Ohne Tags Vorschlag');
  });

  it('handles duplicate tags/hashtags and tracks dismiss loading state on the dismiss button', async () => {
    let resolveDismiss!: (res: Response) => void;
    const dismissPending = new Promise<Response>((resolve) => {
      resolveDismiss = resolve;
    });
    const { el, toast, fixture } = await renderPage('EDITOR', {
      'GET /api/campaigns/templates': () =>
        jsonResponse([
          {
            ...FALLBACK_CAMPAIGN_TEMPLATES[0],
            hashtags: ['Gaming', 'Gaming'],
          },
        ]),
      'GET /api/campaigns/suggestions': () =>
        jsonResponse([
          {
            ...suggestion,
            tags: ['launch', 'launch'],
          },
        ]),
      'POST /api/campaigns/suggestions/sug-1/dismiss': () => dismissPending,
    });

    const dismissBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Verwerfen'),
    )!;
    const acceptBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim().startsWith('Übernehmen'),
    )!;

    dismissBtn.click();
    fixture.detectChanges();
    expect(dismissBtn.getAttribute('aria-busy')).toBe('true');
    expect(acceptBtn.getAttribute('aria-busy')).not.toBe('true');
    expect(acceptBtn.disabled).toBe(true);

    resolveDismiss(jsonResponse({ ...suggestion, status: 'DISMISSED' }));
    await new Promise((r) => setTimeout(r, 0));
    await settle(fixture);
    expect(toast.error).not.toHaveBeenCalled();
    expect(toast.success).toHaveBeenCalledWith('Vorschlag Hytale Server Launch verworfen');
    expect(el.textContent).toContain('Keine offenen Vorschläge');
  });

  it('shows a clear slug conflict fallback on plain 409 responses and normalizes long template slugs', async () => {
    const slug = templateSlug(`${'a'.repeat(54)}-extra`, new Date(2026, 11, 13));
    expect(slug).toMatch(/^[a-z0-9][a-z0-9_-]{0,63}$/);
    expect(slug).not.toContain('--');

    const fake = fakeFetch({
      'POST /api/campaigns/from-template': () => new Response('', { status: 409 }),
    });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { template: FALLBACK_CAMPAIGN_TEMPLATES[0] } },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(CampaignDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const saveBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Speichern',
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(el.textContent).toContain(
      'Dieser Slug wird bereits verwendet. Bitte wähle einen anderen Slug.',
    );
  });
});
