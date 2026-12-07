import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { User } from '../core/models';
import { Session } from '../core/session';
import { fakeFetch, jsonResponse } from '../core/testing';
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
    const tables = el.querySelectorAll('table caption');
    expect([...tables].map((c) => c.textContent?.trim())).toEqual([
      'Kennzahlen der Kampagne Winter pro Plattform',
      'Veröffentlichte Posts der Kampagne Winter',
    ]);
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
