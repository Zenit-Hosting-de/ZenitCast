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
    const toggle = el.querySelector(
      'input[aria-labelledby="src-auto-approve-label"]',
    ) as HTMLInputElement;
    expect(toggle).toBeTruthy();
    expect(el.querySelector('#src-auto-approve-label')?.textContent).toContain('Auto-Freigabe');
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
    const toggle = () =>
      el.querySelector('input[aria-labelledby="src-enabled-label"]') as HTMLInputElement;
    expect(el.querySelector('#src-enabled-label')?.textContent?.trim()).toBe('Aktiv');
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

  it('disables close and ignores duplicate submits while saving', async () => {
    let finish: (r: Response) => void = () => undefined;
    const source = contextSource();
    const fake = fakeFetch({
      'PATCH /api/sources/s2': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { source, campaigns: [], types: [CONTEXT_TYPE] } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(SourceDialog);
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

    finish(jsonResponse(source));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalledWith(source));
    expect(ref.disableClose).toBe(false);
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

  it('shows the error for an access key that exceeds MAX_KEY_LENGTH', async () => {
    const d = await contextDialog(null, () => jsonResponse(contextSource()));
    await d.type('#src-name', 'Zenit Hosting');
    await d.type('#src-cfg-url', 'https://hosting.example.com/context');
    await d.type('#src-key', 'a'.repeat(4097));
    await d.save();
    expect(d.sent()).toBeUndefined();
    expect(d.el.textContent).toContain(
      'Der Zugangsschlüssel ist zu lang (höchstens 4096 Zeichen).',
    );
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
    const selectBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Zenit Hosting',
    )!;
    expect(selectBtn.getAttribute('aria-pressed')).toBe('false');
    selectBtn.click();
    await settle(fixture);
    expect(selectBtn.getAttribute('aria-pressed')).toBe('true');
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

  it('shows inline poll feedback for zero new items and dismisses cleanly', async () => {
    const source = { ...contextSource({ type: 'rss' }), contextCount: undefined };
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([]),
      'POST /api/sources/s2/poll': () => jsonResponse({ newItems: 0 }),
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
    (el.querySelector('button[aria-label="Quelle Zenit Hosting jetzt abrufen"]') as HTMLButtonElement).click();
    await settle(fixture);
    expect(el.textContent).toContain('Abruf abgeschlossen');
    expect(el.textContent).toContain('Keine neuen Einträge in Zenit Hosting');
    expect(el.textContent).toContain('Noch nie');
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Schließen')!.click();
    await settle(fixture);
    expect(el.textContent).not.toContain('Abruf abgeschlossen');
  });

  it('shows poll error alert with retry and polls again on click', async () => {
    let calls = 0;
    const source = { ...contextSource({ type: 'rss' }), contextCount: undefined };
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([]),
      'POST /api/sources/s2/poll': () => {
        calls++;
        return calls === 1
          ? jsonResponse({ error: { code: 'upstream', message: 'Feed nicht erreichbar.' } }, 502)
          : jsonResponse({ newItems: 2 });
      },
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
    (el.querySelector('button[aria-label="Quelle Zenit Hosting jetzt abrufen"]') as HTMLButtonElement).click();
    await settle(fixture);
    expect(el.textContent).toContain('Abruf fehlgeschlagen: Zenit Hosting');
    expect(el.textContent).toContain('Feed nicht erreichbar.');
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Erneut abrufen')!
      .click();
    await settle(fixture);
    expect(calls).toBe(2);
    expect(el.textContent).toContain('2 neue Einträge aus Zenit Hosting');
  });

  it('shows empty states and detail poll action when source has no context or items', async () => {
    const source = contextSource({ contextCount: 0, lastError: 'Timeout beim Abruf.' });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'GET /api/sources/s2/items': () => jsonResponse([]),
      'GET /api/sources/s2/context': () => jsonResponse({ entries: [], updatedAt: '' }),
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
    expect(el.textContent).toContain('Letzter Abruf fehlgeschlagen');
    expect(el.textContent).toContain('Timeout beim Abruf.');
    expect(el.textContent).toContain('Noch kein Hintergrundwissen');
    expect(el.textContent).toContain('Keine Einträge');
    const pollButtons = [...el.querySelectorAll('button')].filter(
      (b) => b.textContent?.trim() === 'Jetzt abrufen',
    );
    expect(pollButtons.length).toBeGreaterThanOrEqual(2);
  });

  it('filters sources by search and status, updates live count, and resets cleanly', async () => {
    const s1 = contextSource({ id: 's1', name: 'Statuspage', enabled: true, lastError: '' });
    const s2 = contextSource({
      id: 's2',
      name: 'Release-Feed',
      type: 'rss',
      enabled: false,
      contextCount: undefined,
      targetPlatforms: ['discord'],
    });
    const s3 = contextSource({
      id: 's3',
      name: 'Defekter Feed',
      type: 'rss',
      enabled: true,
      contextCount: undefined,
      lastError: 'HTTP 500',
    });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([s1, s2, s3]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const status = el.querySelector('p[role="status"][aria-live="polite"]');
    expect(status?.textContent?.trim()).toBe('3 Quellen');

    const select = el.querySelector('#sources-status') as HTMLSelectElement;
    select.value = 'error';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(status?.textContent?.trim()).toBe('1 von 3 Quellen');
    expect(el.textContent).toContain('Defekter Feed');
    expect(el.textContent).not.toContain('Release-Feed');

    const search = el.querySelector('#sources-search') as HTMLInputElement;
    search.value = 'nichtvorhanden';
    search.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('Keine Quelle passt zum Filter');

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Filter zurücksetzen')!
      .click();
    await settle(fixture);
    expect(status?.textContent?.trim()).toBe('3 Quellen');
  });

  it('filters unsafe javascript URLs in context entries and source items', async () => {
    const source = contextSource({ contextCount: 1, contextUpdatedAt: '2026-12-07T09:00:00Z' });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'GET /api/sources/s2/context': () =>
        jsonResponse({
          entries: [
            { id: 'c1', title: 'Bad Context', url: 'javascript:alert(1)', active: true },
            { id: 'c2', title: 'Good Context', url: 'https://example.org/ctx', active: true },
          ],
          updatedAt: '2026-12-07T09:00:00Z',
        }),
      'GET /api/sources/s2/items': () =>
        jsonResponse([
          {
            id: 'i1',
            sourceId: 's2',
            externalId: 'e1',
            title: 'Bad Item',
            url: 'javascript:alert(2)',
            createdAt: '2026-12-07T09:00:00Z',
          },
          {
            id: 'i2',
            sourceId: 's2',
            externalId: 'e2',
            title: 'Good Item',
            url: 'https://example.org/item',
            createdAt: '2026-12-07T09:00:00Z',
          },
        ]),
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
    expect(el.querySelector('a[href^="javascript:"]')).toBeNull();
    expect(el.querySelector('a[href="https://example.org/ctx"]')?.textContent).toContain(
      '(öffnet in neuem Tab)',
    );
    expect(el.querySelector('a[href="https://example.org/item"]')?.textContent).toContain(
      '(öffnet in neuem Tab)',
    );
  });

  it('shows load error with retry when sources fail to load', async () => {
    let calls = 0;
    const fake = fakeFetch({
      'GET /api/sources': () => {
        calls++;
        return calls === 1
          ? jsonResponse({ error: { code: 'internal', message: 'Backend down.' } }, 500)
          : jsonResponse([contextSource()]);
      },
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    expect(el.textContent).toContain('Backend down.');
    (el.querySelector('app-load-error button') as HTMLButtonElement).click();
    await settle(fixture);
    expect(calls).toBe(2);
    expect(el.textContent).toContain('Zenit Hosting');
  });

  it('guards against duplicate poll calls while polling is in flight', async () => {
    let finish: (r: Response) => void = () => undefined;
    const source = { ...contextSource({ type: 'rss' }), contextCount: undefined };
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([source]),
      'GET /api/sources/types': () => jsonResponse([]),
      'POST /api/sources/s2/poll': () => new Promise<Response>((r) => (finish = r)),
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
    const pollBtn = el.querySelector(
      'button[aria-label="Quelle Zenit Hosting jetzt abrufen"]',
    ) as HTMLButtonElement;
    pollBtn.click();
    await vi.waitFor(() =>
      expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1),
    );
    fixture.detectChanges();
    expect(pollBtn.disabled).toBe(true);
    pollBtn.click();
    expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1);
    finish(jsonResponse({ newItems: 1 }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(pollBtn.disabled).toBe(false);
    });
    expect(el.textContent).toContain('1 neuer Eintrag');
  });

  it('shows health summary pills with live counts and toggles status filter with aria-pressed', async () => {
    const s1 = contextSource({ id: 's1', name: 'Statuspage', enabled: true, lastError: '' });
    const s2 = contextSource({
      id: 's2',
      name: 'Release-Feed',
      type: 'rss',
      enabled: false,
      contextCount: undefined,
    });
    const s3 = contextSource({
      id: 's3',
      name: 'Defekter Feed',
      type: 'rss',
      enabled: true,
      contextCount: undefined,
      lastError: 'HTTP 500',
    });
    const s4 = contextSource({
      id: 's4',
      name: 'Blog-Feed',
      type: 'rss',
      enabled: true,
      contextCount: undefined,
    });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([s1, s2, s3, s4]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const bar = el.querySelector('.src-health-bar')!;
    const pills = [...bar.querySelectorAll('button')];
    expect(pills.map((p) => p.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
      'Alle 4',
      'Aktiv 2',
      'Fehler 1',
      'Pausiert 1',
    ]);
    expect(pills.map((p) => p.getAttribute('aria-pressed'))).toEqual([
      'true',
      'false',
      'false',
      'false',
    ]);

    pills[2].click(); // Fehler
    await settle(fixture);
    expect(pills[2].getAttribute('aria-pressed')).toBe('true');
    expect(pills[0].getAttribute('aria-pressed')).toBe('false');
    expect((el.querySelector('#sources-status') as HTMLSelectElement).value).toBe('error');
    expect(el.textContent).toContain('Defekter Feed');
    expect(el.textContent).not.toContain('Blog-Feed');

    pills[2].click(); // Toggle active pill back to all
    await settle(fixture);
    expect(pills[0].getAttribute('aria-pressed')).toBe('true');
    expect(pills[2].getAttribute('aria-pressed')).toBe('false');
    expect((el.querySelector('#sources-status') as HTMLSelectElement).value).toBe('all');

    pills[1].click(); // Aktiv
    await settle(fixture);
    expect(pills[1].getAttribute('aria-pressed')).toBe('true');
    expect(el.textContent).toContain('Statuspage');
    expect(el.textContent).toContain('Blog-Feed');
    expect(el.textContent).not.toContain('Release-Feed');

    pills[3].click(); // Pausiert
    await settle(fixture);
    expect(pills[3].getAttribute('aria-pressed')).toBe('true');
    expect(el.textContent).toContain('Release-Feed');
    expect(el.textContent).not.toContain('Statuspage');
  });

  it('hides poll-all button for reviewers and disables it when no enabled sources exist', async () => {
    const paused = contextSource({ id: 's1', name: 'Pausiert', enabled: false });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([paused]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    const session = TestBed.inject(Session);
    session.user.set({
      id: 'u3',
      username: 'reva',
      displayName: 'Reva',
      role: 'REVIEWER',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const findPollAll = () =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Alle abrufen');
    expect(findPollAll()).toBeUndefined();

    session.user.set({
      id: 'u2',
      username: 'eddi',
      displayName: 'Eddi',
      role: 'EDITOR',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    });
    await settle(fixture);
    expect(findPollAll()?.disabled).toBe(true);
  });

  it('polls all sources, reloads list, and announces summary politely', async () => {
    let sourceLoads = 0;
    const active = contextSource({ id: 's1', name: 'Alpha', enabled: true, lastError: 'Alt' });
    const fake = fakeFetch({
      'GET /api/sources': () => {
        sourceLoads++;
        return jsonResponse([active]);
      },
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'POST /api/sources/poll-all': () =>
        jsonResponse({
          polled: 1,
          failed: 0,
          newItems: 3,
          results: [{ sourceId: 's1', name: 'Alpha', newItems: 3 }],
        }),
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
    const loadsBefore = sourceLoads;
    const btn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Alle abrufen',
    )!;
    // Enabled even though the source currently has lastError.
    expect(btn.disabled).toBe(false);
    btn.click();
    await settle(fixture);
    expect(
      fake.requests.some((r) => r.method === 'POST' && r.url.endsWith('/api/sources/poll-all')),
    ).toBe(true);
    expect(sourceLoads).toBeGreaterThan(loadsBefore);
    expect(el.textContent).toContain('Alle Quellen abgerufen');
    expect(el.textContent).toContain('1 Quelle abgerufen (3 neue Einträge).');
    expect(el.querySelector('[data-testid="sources-poll-status"]')?.textContent?.trim()).toBe(
      '1 Quelle abgerufen (3 neue Einträge).',
    );
  });

  it('shows per-source failure alert on partial poll-all failure, redacts secrets, and retries', async () => {
    let calls = 0;
    const s1 = contextSource({ id: 's1', name: 'OK-Feed', enabled: true });
    const s2 = contextSource({ id: 's2', name: 'Secret-Feed', enabled: true, type: 'rss' });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([s1, s2]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'POST /api/sources/poll-all': () => {
        calls++;
        if (calls === 1) {
          return jsonResponse({
            polled: 2,
            failed: 1,
            newItems: 1,
            results: [
              { sourceId: 's1', name: 'OK-Feed', newItems: 1 },
              {
                sourceId: 's2',
                name: 'Secret-Feed',
                newItems: 0,
                error:
                  'GET https://user:pass123@example.org/feed?api_key=supersecret99 failed: Bearer tok_1234567890',
              },
            ],
          });
        }
        return jsonResponse({
          polled: 2,
          failed: 0,
          newItems: 0,
          results: [
            { sourceId: 's1', name: 'OK-Feed', newItems: 0 },
            { sourceId: 's2', name: 'Secret-Feed', newItems: 0 },
          ],
        });
      },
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
      .find((b) => b.textContent?.trim() === 'Alle abrufen')!
      .click();
    await settle(fixture);
    const alert = el.querySelector('z-alert[role="alert"]')!;
    expect(alert).toBeTruthy();
    expect(alert.textContent).toContain('Abruf teilweise fehlgeschlagen');
    expect(alert.textContent).toContain('Secret-Feed:');
    expect(alert.textContent).not.toContain('pass123');
    expect(alert.textContent).not.toContain('supersecret99');
    expect(alert.textContent).not.toContain('tok_1234567890');
    expect(alert.textContent).toContain('[entfernt]');

    [...alert.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Erneut abrufen')!
      .click();
    await settle(fixture);
    expect(calls).toBe(2);
    expect(el.textContent).toContain('Alle Quellen abgerufen');
  });

  it('guards against duplicate poll-all requests and disables row poll buttons while running', async () => {
    let finish: (r: Response) => void = () => undefined;
    const s1 = contextSource({ id: 's1', name: 'Alpha', enabled: true });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([s1]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'POST /api/sources/poll-all': () => new Promise<Response>((r) => (finish = r)),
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
    const pollAllBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Alle abrufen',
    )!;
    const rowPollBtn = el.querySelector(
      'button[aria-label="Quelle Alpha jetzt abrufen"]',
    ) as HTMLButtonElement;
    pollAllBtn.click();
    await vi.waitFor(() =>
      expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1),
    );
    fixture.detectChanges();
    expect(pollAllBtn.disabled).toBe(true);
    expect(rowPollBtn.disabled).toBe(true);
    pollAllBtn.click();
    rowPollBtn.click();
    expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(1);
    finish(jsonResponse({ polled: 1, failed: 0, newItems: 0, results: [] }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(pollAllBtn.disabled).toBe(false);
    });
    expect(rowPollBtn.disabled).toBe(false);
  });

  it('shows error alert with retry when poll-all request fails', async () => {
    const s1 = contextSource({ id: 's1', name: 'Alpha', enabled: true });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([s1]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'POST /api/sources/poll-all': () =>
        jsonResponse(
          { error: { code: 'internal', message: 'Dienst nicht verfügbar. Bearer abcdef123456' } },
          503,
        ),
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
      .find((b) => b.textContent?.trim() === 'Alle abrufen')!
      .click();
    await settle(fixture);
    const alert = el.querySelector('z-alert[role="alert"]')!;
    expect(alert.textContent).toContain('Abruf aller Quellen fehlgeschlagen');
    expect(alert.textContent).toContain('Dienst nicht verfügbar.');
    expect(alert.textContent).not.toContain('abcdef123456');
  });

  it('tracks concurrent generateIdeas calls independently and sanitizes lastError in detail panel', async () => {
    const finishItem: Record<string, (r: Response) => void> = {};
    const src = contextSource({
      id: 's1',
      name: 'Feed',
      type: 'rss',
      contextCount: undefined,
      lastError: 'Fetch failed Bearer secret987654',
    });
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([src]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
      'GET /api/sources/s1/items': () =>
        jsonResponse([
          { id: 'it1', sourceId: 's1', title: 'Eintrag 1', createdAt: '2026-12-07T09:00:00Z' },
          { id: 'it2', sourceId: 's1', title: 'Eintrag 2', createdAt: '2026-12-07T09:05:00Z' },
        ]),
      'POST /api/sources/s1/items/it1/ideas': () =>
        new Promise<Response>((r) => (finishItem['it1'] = r)),
      'POST /api/sources/s1/items/it2/ideas': () =>
        new Promise<Response>((r) => (finishItem['it2'] = r)),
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
      .find((b) => b.textContent?.trim() === 'Feed')!
      .click();
    await settle(fixture);

    expect(el.textContent).toContain('Fetch failed Bearer [entfernt]');
    expect(el.textContent).not.toContain('secret987654');

    const genBtns = [...el.querySelectorAll('button')].filter((b) =>
      b.textContent?.includes('Ideen erzeugen'),
    ) as HTMLButtonElement[];
    expect(genBtns.length).toBe(2);
    genBtns[0].click();
    genBtns[1].click();
    await vi.waitFor(() =>
      expect(fake.requests.filter((r) => r.method === 'POST').length).toBe(2),
    );
    fixture.detectChanges();
    expect(genBtns[0].disabled).toBe(true);
    expect(genBtns[1].disabled).toBe(true);

    finishItem['it1'](jsonResponse({ jobId: 'j1' }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(genBtns[0].disabled).toBe(false);
    });
    // Second item must remain disabled until its own request settles.
    expect(genBtns[1].disabled).toBe(true);

    finishItem['it2'](jsonResponse({ jobId: 'j2' }));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(genBtns[1].disabled).toBe(false);
    });
  });

  it('validates pollInterval minutes is a positive safe integer', async () => {
    const fake = fakeFetch({
      'GET /api/sources': () => jsonResponse([]),
      'GET /api/sources/types': () => jsonResponse([CONTEXT_TYPE]),
    });
    TestBed.configureTestingModule({
      providers: [provideRouter([]), { provide: FETCH, useValue: fake.fetch }],
    });
    TestBed.inject(Session).user.set({
      id: 'u2',
      username: 'eddi',
      displayName: 'Eddi',
      role: 'ADMIN',
      active: true,
      createdAt: '2026-12-07T09:00:00Z',
    });
    const fixture = TestBed.createComponent(SourcesPage);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.includes('Quelle anlegen'))!
      .click();
    await settle(fixture);

    const intervalInput = document.querySelector('#src-interval') as HTMLInputElement;
    expect(intervalInput.getAttribute('min')).toBe('1');
    expect(intervalInput.getAttribute('step')).toBe('1');
    intervalInput.value = '1.5';
    intervalInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const saveBtn = [...document.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Speichern' || b.textContent?.trim() === 'Anlegen',
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(document.body.textContent).toContain('Gib eine ganze Zahl ab 1 Minute ein.');
    expect(fake.requests.some((r) => r.method === 'POST')).toBe(false);
  });
});
