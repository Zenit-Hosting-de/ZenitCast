import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { FETCH } from '../core/api-client';
import { Session } from '../core/session';
import { Source } from '../core/models';
import { fakeFetch, jsonResponse } from '../core/testing';
import { SourceDialog, SourcesPage } from './sources';

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

describe('SourceDialog', () => {
  it('removes the default campaign when none is chosen', async () => {
    const source = {
      id: 's1',
      name: 'Blog',
      type: 'rss',
      config: { url: 'https://example.org/feed' },
      enabled: true,
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      defaultCampaignId: 'c1',
      targetPlatforms: [],
    } as unknown as Source;
    const fake = fakeFetch({ 'PATCH /api/sources/s1': () => jsonResponse(source) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: {
            source,
            campaigns: [{ id: 'c1', slug: 'winter', name: 'Winter', active: true }],
            types: null,
          },
        },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const select = el.querySelector('#src-campaign') as HTMLSelectElement;
    select.value = '';
    select.dispatchEvent(new Event('input'));
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(patch).toBeTruthy();
    expect(JSON.parse(String(patch!.body))).toHaveProperty('defaultCampaignId', '');
  });

  it('sends the auto-approval chosen in the dialog', async () => {
    const source = {
      id: 's1',
      name: 'Blog',
      type: 'rss',
      config: { url: 'https://example.org/feed' },
      enabled: true,
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      autoApprove: false,
      targetPlatforms: [],
    } as unknown as Source;
    const fake = fakeFetch({ 'PATCH /api/sources/s1': () => jsonResponse(source) });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { source, campaigns: [], types: null } },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const toggle = el.querySelector('input[aria-label="Auto-Freigabe"]') as HTMLInputElement;
    expect(toggle).toBeTruthy();
    expect(toggle.checked).toBe(false);
    toggle.click();
    await settle(fixture);
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    const patch = fake.requests.find((r) => r.method === 'PATCH');
    expect(patch).toBeTruthy();
    expect(JSON.parse(String(patch!.body))).toHaveProperty('autoApprove', true);
  });

  it('keeps a rejected enabled change in the open form so it can be sent again', async () => {
    const { el, save, closed, fixture } = await contextDialog(contextSource(), () =>
      jsonResponse({ error: { code: 'internal', message: 'Nicht gespeichert.' } }, 500),
    );
    const toggle = () => el.querySelector('input[aria-label="Aktiv"]') as HTMLInputElement;
    expect(toggle().checked).toBe(true);
    toggle().click();
    await settle(fixture);
    await save();
    // Nothing is saved: the dialog stays open, the list keeps the stored value.
    expect(closed).toEqual([]);
    expect(el.textContent).toContain('Nicht gespeichert.');
    // The form still holds the edit, so "Speichern" can send it again.
    expect(toggle().checked).toBe(false);
  });
});

const CONTEXT_TYPE = {
  type: 'context',
  schema: {
    title: 'Kontext-Feed (JSON)',
    type: 'object',
    required: ['url'],
    additionalProperties: false,
    properties: {
      url: { type: 'string', title: 'URL des Kontext-Feeds', pattern: '^https?://\\S+$' },
    },
  },
};

function contextSource(overrides: Partial<Source> = {}): Source {
  return {
    id: 's2',
    name: 'Zenit Hosting',
    type: 'context',
    config: { url: 'https://hosting.example.com/context' },
    enabled: true,
    pollInterval: 30 * 60 * 1e9,
    autoGenerateIdeas: true,
    autoApprove: false,
    targetPlatforms: [],
    accessKeySet: false,
    contextCount: 0,
    ...overrides,
  };
}

/** Opens the dialog for a context source (null: create) with the given PATCH/POST answer. */
async function contextDialog(source: Source | null, answer: () => Response) {
  const fake = fakeFetch({ 'PATCH /api/sources/s2': answer, 'POST /api/sources': answer });
  const closed: unknown[] = [];
  TestBed.configureTestingModule({
    providers: [
      { provide: FETCH, useValue: fake.fetch },
      { provide: DIALOG_DATA, useValue: { source, campaigns: [], types: [CONTEXT_TYPE] } },
      { provide: DialogRef, useValue: { close: (v: unknown) => closed.push(v) } },
    ],
  });
  const fixture = TestBed.createComponent(SourceDialog);
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const button = (text: string) =>
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === text);
  const type = async (selector: string, value: string) => {
    const input = el.querySelector(selector) as HTMLInputElement;
    input.value = value;
    input.dispatchEvent(new Event('input'));
    await settle(fixture);
  };
  const save = async () => {
    button('Speichern')!.click();
    await settle(fixture);
  };
  const sent = () => {
    const r = fake.requests.find((x) => x.method === 'PATCH' || x.method === 'POST');
    return r ? (JSON.parse(String(r.body)) as Record<string, unknown>) : undefined;
  };
  return { fixture, el, button, type, save, sent, closed };
}

describe('SourceDialog access key', () => {
  it('sends a new key on create in a password field that starts empty', async () => {
    const d = await contextDialog(null, () => jsonResponse(contextSource({ accessKeySet: true })));
    const key = d.el.querySelector('#src-key') as HTMLInputElement;
    expect(key.type).toBe('password');
    expect(key.value).toBe('');
    expect(d.el.textContent).toContain('docs/CONTEXT_FEED.md');
    await d.type('#src-name', 'Zenit Hosting');
    await d.type('#src-cfg-url', 'https://hosting.example.com/context');
    await d.type('#src-key', '  zh-schluessel  ');
    await d.save();
    expect(d.sent()).toMatchObject({ type: 'context', accessKey: 'zh-schluessel' });
    expect(d.closed.length).toBe(1);
  });

  it('omits the key when none is typed', async () => {
    const d = await contextDialog(null, () => jsonResponse(contextSource()));
    await d.type('#src-name', 'Zenit Hosting');
    await d.type('#src-cfg-url', 'http://hosting.example.com/context');
    await d.save();
    expect(d.sent()).not.toHaveProperty('accessKey');
  });

  it('refuses a key for an http URL before sending', async () => {
    const d = await contextDialog(null, () => jsonResponse(contextSource()));
    await d.type('#src-name', 'Zenit Hosting');
    await d.type('#src-cfg-url', 'http://hosting.example.com/context');
    await d.type('#src-key', 'zh-schluessel');
    await d.save();
    expect(d.sent()).toBeUndefined();
    expect(d.el.textContent).toContain('Ein Zugangsschlüssel wird nur über HTTPS gesendet.');
  });

  it('keeps a stored key unless it is replaced or removed', async () => {
    const d = await contextDialog(contextSource({ accessKeySet: true }), () =>
      jsonResponse(contextSource({ accessKeySet: true })),
    );
    expect(d.el.textContent).toContain('Schlüssel hinterlegt');
    expect(d.el.querySelector('#src-key')).toBeNull();
    await d.save();
    expect(d.sent()).not.toHaveProperty('accessKey');
  });

  it('refuses to switch the URL to http while a key is stored', async () => {
    const d = await contextDialog(contextSource({ accessKeySet: true }), () =>
      jsonResponse(contextSource()),
    );
    await d.type('#src-cfg-url', 'http://hosting.example.com/context');
    await d.save();
    expect(d.sent()).toBeUndefined();
    expect(d.el.textContent).toContain('Ein Zugangsschlüssel wird nur über HTTPS gesendet.');
  });

  it('replaces the stored key', async () => {
    const d = await contextDialog(contextSource({ accessKeySet: true }), () =>
      jsonResponse(contextSource({ accessKeySet: true })),
    );
    d.button('Schlüssel ersetzen')!.click();
    await settle(d.fixture);
    const key = d.el.querySelector('#src-key') as HTMLInputElement;
    expect(key.value).toBe('');
    await d.type('#src-key', 'zh-neu');
    await d.save();
    expect(d.sent()).toHaveProperty('accessKey', 'zh-neu');
  });

  it('removes the stored key with null', async () => {
    const d = await contextDialog(contextSource({ accessKeySet: true }), () =>
      jsonResponse(contextSource()),
    );
    d.button('Schlüssel entfernen')!.click();
    await settle(d.fixture);
    expect(d.el.textContent).toContain('Wird beim Speichern entfernt');
    await d.save();
    expect(d.sent()).toHaveProperty('accessKey', null);
  });

  it('shows a key error of the server at the key field', async () => {
    const d = await contextDialog(null, () =>
      jsonResponse(
        {
          error: {
            code: 'invalid',
            message: 'Prüfe deine Eingaben.',
            details: [{ path: 'accessKey', message: 'Der Schlüssel passt nicht.' }],
          },
        },
        422,
      ),
    );
    await d.type('#src-name', 'Zenit Hosting');
    await d.type('#src-cfg-url', 'https://hosting.example.com/context');
    await d.type('#src-key', 'zh-schluessel');
    await d.save();
    expect(d.closed.length).toBe(0);
    const field = d.el.querySelector('#src-key')!.closest('z-field') as HTMLElement;
    expect(field.textContent).toContain('Der Schlüssel passt nicht.');
  });

  it('offers no key field for other types', async () => {
    const fake = fakeFetch({});
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { source: null, campaigns: [], types: null } },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
    await settle(fixture);
    expect((fixture.nativeElement as HTMLElement).querySelector('#src-key')).toBeNull();
  });
});

describe('SourcesPage', () => {
  it('shows the background knowledge of a context feed', async () => {
    const source = contextSource({ contextCount: 1, contextUpdatedAt: '2026-12-07T09:00:00Z' });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'GET /api/sources/s2/items': () => jsonResponse([]),
      'GET /api/sources/s2/context': () =>
        jsonResponse({
          entries: [
            { id: 'a', title: 'Wartung', text: 'Am 14.12.', active: true },
            {
              id: 'b',
              title: 'Aktion',
              text: 'Vorbei',
              validUntil: '2026-01-01T00:00:00Z',
              active: false,
            },
          ],
          updatedAt: '2026-12-07T09:00:00Z',
        }),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('tbody')!.textContent).toContain('1 Hintergrund-Eintrag');
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Zenit Hosting')!
      .click();
    await settle(fixture);
    expect(el.textContent).toContain('Anzahl Hintergrund-Einträge');
    expect(el.textContent).toContain('Wartung');
    expect(el.textContent).toContain('Abgelaufen');
    expect(fake.requests.some((r) => r.url.endsWith('/api/sources/s2/context'))).toBe(true);
    expect(el.textContent).not.toContain('Hintergrundwissen nicht aktuell');
  });

  it('warns that an old snapshot stays in use after a failed poll', async () => {
    const source = contextSource({
      contextCount: 1,
      contextUpdatedAt: '2026-12-01T09:00:00Z',
      lastError: 'Der Kontext-Feed hat nicht rechtzeitig geantwortet.',
    });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'GET /api/sources/s2/items': () => jsonResponse([]),
      'GET /api/sources/s2/context': () =>
        jsonResponse({ entries: [], updatedAt: '2026-12-01T09:00:00Z' }),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('tbody')!.textContent).toContain('1 Hintergrund-Eintrag, Stand vom');
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Zenit Hosting')!
      .click();
    await settle(fixture);
    expect(el.textContent).toContain('Hintergrundwissen nicht aktuell');
    expect(el.textContent).toContain('verwenden weiter den Stand vom');
  });

  it('does not load background knowledge for other types', async () => {
    const source = { ...contextSource({ type: 'rss' }), contextCount: undefined };
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([]),
      'GET /api/sources/s2/items': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Zenit Hosting')!
      .click();
    await settle(fixture);
    expect(el.textContent).not.toContain('Hintergrundwissen');
    expect(fake.requests.some((r) => r.url.includes('/context'))).toBe(false);
  });

  it('requests ideas for an item on demand', async () => {
    const source = { ...contextSource({ type: 'rss' }), contextCount: undefined };
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([]),
      'GET /api/sources/s2/items': () =>
        jsonResponse([
          {
            id: 'i1',
            sourceId: 's2',
            externalId: 'a1',
            title: 'Neue Funktion',
            createdAt: '2026-12-07T09:00:00Z',
          },
        ]),
      'POST /api/sources/s2/items/i1/ideas': () => jsonResponse({ jobId: 'j1' }, 202),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set({
      id: 'u2',
      username: 'eddi',
      displayName: 'Eddi',
      role: 'EDITOR',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Zenit Hosting')!
      .click();
    await settle(fixture);
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Ideen erzeugen'))!
      .click();
    await settle(fixture);
    expect(
      fake.requests.some(
        (r) => r.method === 'POST' && r.url.endsWith('/api/sources/s2/items/i1/ideas'),
      ),
    ).toBe(true);
  });

  it('opens the source dialog when the campaigns fail to load', async () => {
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([]),
      'GET /api/sources/types': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set({
      id: 'u1',
      username: 'admin',
      displayName: 'Admin',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Quelle anlegen')!
      .click();
    await settle(fixture);
    expect(document.querySelector('app-source-dialog')).not.toBeNull();
  });

  it('shows syncHealth badges and metrics for healthy, degraded, error and idle sources', async () => {
    const sources: Source[] = [
      contextSource({
        id: 's-healthy',
        name: 'Feed Gesund',
        syncHealth: {
          status: 'healthy',
          usingFallback: false,
          consecutiveFailures: 0,
          totalSyncs: 12,
          totalErrors: 0,
          totalFallbackSyncs: 0,
          totalDeduplicated: 4,
          lastSuccessAt: '2026-12-07T09:00:00Z',
          lastDurationMs: 120,
        },
      }),
      contextSource({
        id: 's-degraded',
        name: 'Feed Fallback',
        syncHealth: {
          status: 'degraded',
          usingFallback: true,
          consecutiveFailures: 1,
          totalSyncs: 8,
          totalErrors: 1,
          totalFallbackSyncs: 2,
          totalDeduplicated: 3,
          lastSuccessAt: '2026-12-07T08:00:00Z',
          lastFallbackAt: '2026-12-07T09:00:00Z',
          lastDurationMs: 450,
        },
      }),
      contextSource({
        id: 's-error',
        name: 'Feed Fehler',
        syncHealth: {
          status: 'error',
          usingFallback: false,
          consecutiveFailures: 4,
          totalSyncs: 5,
          totalErrors: 4,
          totalFallbackSyncs: 0,
          totalDeduplicated: 0,
        },
      }),
      contextSource({
        id: 's-idle',
        name: 'Feed Wartet',
        syncHealth: {
          status: 'idle',
          usingFallback: false,
          consecutiveFailures: 0,
          totalSyncs: 0,
          totalErrors: 0,
          totalFallbackSyncs: 0,
          totalDeduplicated: 0,
        },
      }),
    ];
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse(sources),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'GET /api/sources/s-degraded/items': () => jsonResponse([]),
      'GET /api/sources/s-degraded/context': () =>
        jsonResponse({ entries: [], updatedAt: '2026-12-07T08:00:00Z' }),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const bodyText = el.querySelector('tbody')!.textContent ?? '';
    expect(bodyText).toContain('Gesund');
    expect(bodyText).toContain('12 Syncs · 4 dedupliziert');
    expect(bodyText).toContain('RSS-Fallback aktiv');
    expect(bodyText).toContain('8 Syncs · 2 Fallback · 3 dedupliziert · 1 Fehler');
    expect(bodyText).toContain('Fehler');
    expect(bodyText).toContain('(4×)');
    expect(bodyText).toContain('Wartet');

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Feed Fallback')!
      .click();
    await settle(fixture);
    expect(el.textContent).toContain('Sync-Health');
    expect(el.textContent).toContain('RSS-2.0-Fallback aktiv');
    expect(el.textContent).toContain('Fehlversuche in Folge');
    expect(el.textContent).toContain('Letzter Fallback');
  });

  it('handles singular sync count, zero idle duration, fallback flag on error, and null targetPlatforms', async () => {
    const sources: Source[] = [
      contextSource({
        id: 's-one',
        name: 'Einzel-Sync',
        targetPlatforms: null as unknown as string[],
        syncHealth: {
          status: 'healthy',
          usingFallback: false,
          consecutiveFailures: 0,
          totalSyncs: 1,
          totalErrors: 0,
          totalFallbackSyncs: 0,
          totalDeduplicated: 0,
          lastDurationMs: 85,
        },
      }),
      contextSource({
        id: 's-idle-zero',
        name: 'Leerlauf Null',
        syncHealth: {
          status: 'idle',
          usingFallback: false,
          consecutiveFailures: 0,
          totalSyncs: 0,
          totalErrors: 0,
          totalFallbackSyncs: 0,
          totalDeduplicated: 0,
          lastDurationMs: 0,
        },
      }),
      contextSource({
        id: 's-err-fb',
        name: 'Fehler Mit Fallback',
        syncHealth: {
          status: 'error',
          usingFallback: true,
          consecutiveFailures: 2,
          totalSyncs: 3,
          totalErrors: 2,
          totalFallbackSyncs: 1,
          totalDeduplicated: 0,
        },
      }),
    ];
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse(sources),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const rows = [...el.querySelectorAll('tbody tr')];
    expect(rows[0].textContent).toContain('1 Sync · 85\u00a0ms');
    expect(rows[0].textContent).not.toContain('1 Syncs');
    expect(rows[1].textContent).toContain('Wartet');
    expect(rows[1].textContent).not.toContain('0 Syncs');
    expect(rows[2].textContent).toContain('Fehler');
    expect(rows[2].textContent).toContain('(2×)');
    expect(rows[2].textContent).toContain('RSS-Fallback');
  });
});

describe('SourceDialog Zenit-Hosting preset', () => {
  const HOSTING_CONTEXT_TYPE = {
    type: 'context',
    schema: {
      title: 'Kontext-Feed (JSON)',
      type: 'object',
      required: ['url'],
      properties: {
        url: { type: 'string', title: 'URL des Kontext-Feeds', pattern: '^https?://\\S+$' },
        fallbackRssUrl: {
          type: 'string',
          title: 'RSS-2.0-Fallback-URL',
          pattern: '^https?://\\S+$',
        },
        autoSuggestCampaigns: {
          type: 'boolean',
          title: 'Kampagnen automatisch vorschlagen',
          default: false,
        },
      },
    },
  };

  it('applies Zenit-Hosting preset defaults and validates fallbackRssUrl', async () => {
    const fake = fakeFetch({ 'POST /api/sources': () => jsonResponse(contextSource(), 201) });
    const closed: unknown[] = [];
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: {
            source: null,
            campaigns: [],
            types: [{ type: 'rss' }, HOSTING_CONTEXT_TYPE],
          },
        },
        { provide: DialogRef, useValue: { close: (v: unknown) => closed.push(v) } },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;

    const presetBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Vorlage: Zenit-Hosting Kontext-Feed'),
    )!;
    presetBtn.click();
    await settle(fixture);

    expect(el.textContent).toContain('Vorlage Zenit-Hosting Kontext-Feed aktiv');
    expect((el.querySelector('#src-name') as HTMLInputElement).value).toBe(
      'Zenit-Hosting Kontext-Feed',
    );
    expect((el.querySelector('#src-interval') as HTMLInputElement).value).toBe('15');
    expect((el.querySelector('#src-cfg-url') as HTMLInputElement).placeholder).toContain(
      'context.json',
    );
    expect((el.querySelector('#src-cfg-fallbackRssUrl') as HTMLInputElement).placeholder).toContain(
      'feed.xml',
    );

    const urlInput = el.querySelector('#src-cfg-url') as HTMLInputElement;
    urlInput.value = 'https://zenit-hosting.de/api/zenitcast/context.json';
    urlInput.dispatchEvent(new Event('input'));
    const fallbackInput = el.querySelector('#src-cfg-fallbackRssUrl') as HTMLInputElement;
    fallbackInput.value = 'ftp://invalid';
    fallbackInput.dispatchEvent(new Event('input'));
    await settle(fixture);

    const saveBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Speichern',
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(el.textContent).toContain('Gib eine Adresse mit http:// oder https:// ein.');
    expect(fake.requests.length).toBe(0);

    fallbackInput.value = 'https://zenit-hosting.de/feed.xml';
    fallbackInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    saveBtn.click();
    await settle(fixture);

    expect(closed.length).toBe(1);
    const post = fake.requests.find((r) => r.method === 'POST');
    expect(JSON.parse(String(post?.body))).toMatchObject({
      type: 'context',
      name: 'Zenit-Hosting Kontext-Feed',
      pollInterval: 15 * 60 * 1e9,
      autoGenerateIdeas: true,
      config: {
        url: 'https://zenit-hosting.de/api/zenitcast/context.json',
        fallbackRssUrl: 'https://zenit-hosting.de/feed.xml',
        autoSuggestCampaigns: true,
      },
    });
  });

  it('adds fallback context schema reactively when context type was not initially listed', async () => {
    const fake = fakeFetch({});
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: {
            source: null,
            campaigns: [],
            types: [{ type: 'rss' }],
          },
        },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const presetBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Vorlage: Zenit-Hosting Kontext-Feed'),
    )!;
    presetBtn.click();
    await settle(fixture);

    expect(el.querySelector('#src-cfg-url')).not.toBeNull();
    expect(el.querySelector('#src-cfg-fallbackRssUrl')).not.toBeNull();
    const checkbox = el.querySelector('input[type="checkbox"]') as HTMLInputElement;
    expect(checkbox?.checked).toBe(true);
  });
});
