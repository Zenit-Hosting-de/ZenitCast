import { TestBed } from '@angular/core/testing';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { ConfigDocument } from '../core/models';
import { fakeFetch, jsonResponse } from '../core/testing';
import {
  SettingsConfig,
  computeLineDiff,
  configDocMeta,
  diffStats,
  parseJson,
} from './settings-config';

const NOW = '2026-12-07T09:00:00Z';

function doc(key: string, version: number, data: unknown): ConfigDocument {
  return { key, version, data, updatedBy: 'admin', updatedAt: NOW };
}

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

describe('SettingsConfig helpers', () => {
  it('computes accurate line diffs and summary stats', () => {
    const before = '{\n  "a": 1,\n  "b": true\n}';
    const after = '{\n  "a": 2,\n  "b": true,\n  "c": "neu"\n}';
    const lines = computeLineDiff(before, after);
    expect(diffStats(lines)).toEqual({ added: 3, removed: 2 });
    expect(lines.some((l) => l.kind === 'remove' && l.text.includes('"a": 1'))).toBe(true);
    expect(lines.some((l) => l.kind === 'add' && l.text.includes('"a": 2'))).toBe(true);
    expect(lines.some((l) => l.kind === 'add' && l.text.includes('"c": "neu"'))).toBe(true);
  });

  it('formats JSON.parse syntax errors in German', () => {
    expect(parseJson('{"a": }').error).toMatch(/^Kein gültiges JSON/);
    const origParse = JSON.parse;
    try {
      JSON.parse = () => {
        throw new SyntaxError('Unexpected token x at line 2 column 5');
      };
      expect(parseJson('x').error).toBe('Kein gültiges JSON (Zeile 2, Spalte 5).');
      JSON.parse = () => {
        throw new SyntaxError('Unexpected token x at position 12');
      };
      expect(parseJson('x').error).toBe('Kein gültiges JSON (Position 12).');
      JSON.parse = () => {
        throw new SyntaxError('bad');
      };
      expect(parseJson('x').error).toBe(
        'Kein gültiges JSON. Prüfe Kommas, Anführungszeichen und Klammern.',
      );
    } finally {
      JSON.parse = origParse;
    }
  });
});

describe('SettingsConfig', () => {
  it('keeps the saved version after switching documents', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('llm', 3, { a: 1 }), doc('platforms', 1, {})]),
      'GET /api/config/llm/history': () => jsonResponse([]),
      'GET /api/config/platforms/history': () => jsonResponse([]),
      'GET /api/config/llm/schema': () => jsonResponse({}),
      'GET /api/config/platforms/schema': () => jsonResponse({}),
      'PUT /api/config/llm': (req) => {
        const body = JSON.parse(String(req.body)) as { data: unknown; version: number };
        return jsonResponse(doc('llm', body.version + 1, body.data));
      },
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const edit = async (value: string) => {
      const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
      ta.value = value;
      ta.dispatchEvent(new Event('input'));
      fixture.detectChanges();
      [...el.querySelectorAll('button')]
        .find((b) => b.textContent?.trim() === 'Speichern')!
        .click();
      await settle(fixture);
    };
    const select = (key: string) => {
      const s = el.querySelector('#cfg-key') as HTMLSelectElement;
      s.value = key;
      s.dispatchEvent(new Event('change'));
      fixture.detectChanges();
    };

    await edit('{"a": 2}');
    select('platforms');
    await settle(fixture);
    select('llm');
    await settle(fixture);

    expect((el.querySelector('#cfg-json') as HTMLTextAreaElement).value).toContain('"a": 2');
    await edit('{"a": 3}');
    const puts = fake.requests.filter((r) => r.method === 'PUT');
    expect(puts.map((r) => (JSON.parse(String(r.body)) as { version: number }).version)).toEqual([
      3, 4,
    ]);
  });

  it('says when the schema could not be loaded', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('llm', 3, { a: 1 })]),
      'GET /api/config/llm/history': () => jsonResponse([]),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    expect(el.textContent).toContain('Das Schema ist nicht geladen');
  });

  it('does not drop unsaved edits by switching documents or restoring', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('llm', 3, { a: 1 }), doc('platforms', 1, {})]),
      'GET /api/config/llm/history': () =>
        jsonResponse([
          { key: 'llm', version: 3, changedBy: 'admin', changedAt: NOW },
          { key: 'llm', version: 2, changedBy: 'admin', changedAt: NOW },
        ]),
      'GET /api/config/llm/schema': () => jsonResponse({}),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const restore = () =>
      [...el.querySelectorAll('button')].find((b) =>
        b.textContent?.trim().startsWith('Wiederherstellen'),
      )!;
    expect((el.querySelector('#cfg-key') as HTMLSelectElement).disabled).toBe(false);
    expect(restore().disabled).toBe(false);

    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    ta.value = '{"a": 2}';
    ta.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect((el.querySelector('#cfg-key') as HTMLSelectElement).disabled).toBe(true);
    expect(restore().disabled).toBe(true);
  });

  it('clears syntax error when switching documents and ignores duplicate saves while saving', async () => {
    let resolvePut!: (res: Response) => void;
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('llm', 1, { a: 1 }), doc('platforms', 1, {})]),
      'GET /api/config/llm/history': () => jsonResponse([]),
      'GET /api/config/platforms/history': () => jsonResponse([]),
      'GET /api/config/llm/schema': () => jsonResponse({}),
      'GET /api/config/platforms/schema': () => jsonResponse({}),
      'PUT /api/config/llm': () => new Promise<Response>((r) => (resolvePut = r)),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    ta.value = '{invalid';
    ta.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const saveBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Speichern',
    )!;
    saveBtn.click();
    await settle(fixture);
    expect(el.textContent).toContain('Kein gültiges JSON');

    // Discard to re-enable selector and switch document; syntax error resets via linkedSignal.
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Verwerfen')!.click();
    await settle(fixture);
    expect(el.textContent).not.toContain('Kein gültiges JSON');

    // Double submit guard on save().
    ta.value = '{"a": 2}';
    ta.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    saveBtn.click();
    saveBtn.click();
    expect(fake.requests.filter((r) => r.method === 'PUT').length).toBe(1);
    resolvePut(jsonResponse(doc('llm', 2, { a: 2 })));
    await settle(fixture);
  });

  it('shows German document labels and descriptions with fallback for unknown docs', async () => {
    const keys = ['general', 'brand', 'llm', 'media', 'platforms', 'prompts'];
    for (const k of keys) {
      const meta = configDocMeta(k);
      expect(meta.label).not.toBe(k);
      expect(meta.description.length).toBeGreaterThan(0);
    }
    expect(configDocMeta('custom_doc')).toEqual({
      label: 'custom_doc',
      description: 'Benutzerdefiniertes Konfigurationsdokument.',
    });

    const fake = fakeFetch({
      'GET /api/config': () =>
        jsonResponse([doc('general', 1, { language: 'de' }), doc('custom_doc', 1, {})]),
      'GET /api/config/general/history': () => jsonResponse([]),
      'GET /api/config/custom_doc/history': () => jsonResponse([]),
      'GET /api/config/general/schema': () => jsonResponse({}),
      'GET /api/config/custom_doc/schema': () => jsonResponse({}),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const options = [...el.querySelectorAll('#cfg-key option')].map((o) =>
      o.textContent?.trim(),
    );
    expect(options).toEqual(['Allgemein (general)', 'custom_doc']);
    expect(el.textContent).toContain('Zeitzone, Sprache und Aufbewahrungsfristen für Logs.');
    expect(el.querySelector('h2')?.textContent?.trim()).toBe('Allgemein');

    const select = el.querySelector('#cfg-key') as HTMLSelectElement;
    select.value = 'custom_doc';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(el.querySelector('h2')?.textContent?.trim()).toBe('custom_doc');
    expect(el.textContent).toContain('Benutzerdefiniertes Konfigurationsdokument.');
  });

  it('shows the unsaved-changes badge while dirty and clears it on save or revert', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('general', 1, { llmLogRetentionDays: 90 })]),
      'GET /api/config/general/history': () => jsonResponse([]),
      'GET /api/config/general/schema': () => jsonResponse({}),
      'PUT /api/config/general': (req) => {
        const body = JSON.parse(String(req.body)) as { data: unknown; version: number };
        return jsonResponse(doc('general', body.version + 1, body.data));
      },
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const badge = () => el.querySelector('.cfg-status .z-badge--warning');
    const ta = () => el.querySelector('#cfg-json') as HTMLTextAreaElement;

    expect(badge()).toBeNull();

    ta().value = '{"llmLogRetentionDays": 120}';
    ta().dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(badge()?.textContent?.trim()).toBe('Ungespeicherte Änderungen');

    // Revert clears the badge.
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Verwerfen')!.click();
    await settle(fixture);
    expect(badge()).toBeNull();

    // Edit again and save clears the badge.
    ta().value = '{"llmLogRetentionDays": 60}';
    ta().dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(badge()?.textContent?.trim()).toBe('Ungespeicherte Änderungen');

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    expect(badge()).toBeNull();
  });

  it('toggles an accessible diff against the last saved state and closes on revert', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('general', 3, { llmLogRetentionDays: 90 })]),
      'GET /api/config/general/history': () => jsonResponse([]),
      'GET /api/config/general/schema': () => jsonResponse({}),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const btn = (label: string) =>
      [...el.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === label,
      ) as HTMLButtonElement;

    expect(btn('Diff zum letzten Stand').disabled).toBe(true);
    expect(btn('Diff zum letzten Stand').getAttribute('aria-expanded')).toBe('false');
    expect(el.querySelector('.cfg-diff')).toBeNull();

    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    ta.value = JSON.stringify({ llmLogRetentionDays: 120 }, null, 2);
    ta.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect(btn('Diff zum letzten Stand').disabled).toBe(false);
    btn('Diff zum letzten Stand').click();
    await settle(fixture);

    expect(btn('Diff zum letzten Stand').getAttribute('aria-expanded')).toBe('true');
    const diff = el.querySelector('.cfg-diff')!;
    expect(diff).not.toBeNull();
    expect(diff.textContent).toContain('Entfernt:');
    expect(diff.textContent).toContain('90');
    expect(diff.textContent).toContain('Hinzugefügt:');
    expect(diff.textContent).toContain('120');
    expect(el.querySelector('.cfg-action-status')?.textContent).toContain(
      'Diff zum letzten Stand geöffnet',
    );

    btn('Schließen').click();
    await settle(fixture);
    expect(el.querySelector('.cfg-diff')).toBeNull();

    // Reopen and verify discarding closes the diff automatically.
    btn('Diff zum letzten Stand').click();
    await settle(fixture);
    expect(el.querySelector('.cfg-diff')).not.toBeNull();
    btn('Verwerfen').click();
    await settle(fixture);
    expect(el.querySelector('.cfg-diff')).toBeNull();
    expect(btn('Diff zum letzten Stand').disabled).toBe(true);
  });

  it('copies config JSON with polite live-region feedback and handles clipboard errors', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('general', 1, { llmLogRetentionDays: 90 })]),
      'GET /api/config/general/history': () => jsonResponse([]),
      'GET /api/config/general/schema': () => jsonResponse({}),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const copyBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'JSON kopieren',
    )!;

    const prevClipboard = navigator.clipboard;
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    });

    try {
      copyBtn.click();
      await settle(fixture);
      expect(writeText).toHaveBeenCalledWith(JSON.stringify({ llmLogRetentionDays: 90 }, null, 2));
      expect(el.querySelector('.cfg-action-status')?.textContent).toContain(
        'JSON für Allgemein in die Zwischenablage kopiert.',
      );

      writeText.mockRejectedValueOnce(new Error('denied'));
      copyBtn.click();
      await settle(fixture);
      expect(el.querySelector('.cfg-action-status')?.textContent).toContain(
        'JSON konnte nicht kopiert werden.',
      );
    } finally {
      Object.defineProperty(navigator, 'clipboard', {
        configurable: true,
        value: prevClipboard,
      });
    }
  });

  it('switches view modes while defaulting to Formular + JSON and keeping form and JSON synced', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('general', 1, { llmLogRetentionDays: 90 })]),
      'GET /api/config/general/history': () => jsonResponse([]),
      'GET /api/config/general/schema': () => jsonResponse({}),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const modeBtn = (label: string) =>
      [...el.querySelectorAll('z-segment button')].find(
        (b) => b.textContent?.trim() === label,
      ) as HTMLButtonElement;

    // Default: Formular + JSON with #cfg-json and app-config-form both visible.
    expect(modeBtn('Formular + JSON').getAttribute('aria-pressed')).toBe('true');
    expect(modeBtn('Nur Formular').getAttribute('aria-pressed')).toBe('false');
    expect(modeBtn('Nur JSON').getAttribute('aria-pressed')).toBe('false');
    expect(el.querySelector('#cfg-json')).not.toBeNull();
    expect(el.querySelector('app-config-form')).not.toBeNull();

    // Live sync: visual form -> JSON.
    const numInput = el.querySelector('app-config-form input[type="number"]') as HTMLInputElement;
    numInput.value = '120';
    numInput.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect((el.querySelector('#cfg-json') as HTMLTextAreaElement).value).toContain(
      '"llmLogRetentionDays": 120',
    );

    // Live sync: JSON -> visual form.
    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    ta.value = '{"llmLogRetentionDays": 45}';
    ta.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(
      (el.querySelector('app-config-form input[type="number"]') as HTMLInputElement).value,
    ).toBe('45');

    // Switch to Nur Formular.
    modeBtn('Nur Formular').click();
    await settle(fixture);
    expect(modeBtn('Nur Formular').getAttribute('aria-pressed')).toBe('true');
    expect(el.querySelector('#cfg-json')).toBeNull();
    expect(el.querySelector('app-config-form')).not.toBeNull();
    expect(
      [...el.querySelectorAll('button')].some((b) => b.textContent?.trim() === 'Formatieren'),
    ).toBe(false);

    // Switch to Nur JSON.
    modeBtn('Nur JSON').click();
    await settle(fixture);
    expect(modeBtn('Nur JSON').getAttribute('aria-pressed')).toBe('true');
    expect(el.querySelector('#cfg-json')).not.toBeNull();
    expect(el.querySelector('app-config-form')).toBeNull();
    expect(
      [...el.querySelectorAll('button')].some((b) => b.textContent?.trim() === 'Formatieren'),
    ).toBe(true);

    // Invalid JSON shows warning when switching to Nur Formular, with quick button to JSON.
    const jsonTa = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    jsonTa.value = '{broken';
    jsonTa.dispatchEvent(new Event('input'));
    await settle(fixture);
    modeBtn('Nur Formular').click();
    await settle(fixture);
    expect(el.textContent).toContain('Formularansicht nicht verfügbar');
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'JSON öffnen')!.click();
    await settle(fixture);
    expect(el.querySelector('#cfg-json')).not.toBeNull();
    expect(modeBtn('Nur JSON').getAttribute('aria-pressed')).toBe('true');
  });

  it('provides quick document buttons and history filtering', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('llm', 3, { a: 1 }), doc('platforms', 1, {})]),
      'GET /api/config/llm/history': () =>
        jsonResponse([
          { key: 'llm', version: 3, changedBy: 'eva', changedAt: NOW, comment: 'Rate limit' },
          { key: 'llm', version: 2, changedBy: 'admin', changedAt: NOW, comment: 'Initial' },
        ]),
      'GET /api/config/platforms/history': () => jsonResponse([]),
      'GET /api/config/llm/schema': () => jsonResponse({}),
      'GET /api/config/platforms/schema': () => jsonResponse({}),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;

    const quickNav = el.querySelector('.cfg-quick-nav')!;
    const llmBtn = [...quickNav.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'LLM-Adapter',
    ) as HTMLButtonElement;
    const platformsBtn = [...quickNav.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Plattformen',
    ) as HTMLButtonElement;
    expect(llmBtn.getAttribute('aria-pressed')).toBe('true');
    expect(platformsBtn.getAttribute('aria-pressed')).toBe('false');

    // Filter history entries.
    const histFilter = el.querySelector('#cfg-history-filter') as HTMLInputElement;
    histFilter.value = 'Rate limit';
    histFilter.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.querySelectorAll('tbody tr').length).toBe(1);
    expect(el.textContent).toContain('1 von 2 Versionen');

    // Unsaved edits disable switching to another document via quick buttons.
    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    ta.value = '{"a": 99}';
    ta.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(platformsBtn.disabled).toBe(true);
    expect(llmBtn.disabled).toBe(false);

    // Discard and switch via quick button; history filter resets.
    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Verwerfen')!.click();
    await settle(fixture);
    platformsBtn.click();
    await settle(fixture);
    expect(platformsBtn.getAttribute('aria-pressed')).toBe('true');
    expect(el.querySelector('h2')?.textContent?.trim()).toBe('Plattformen');
  });

  it('disables editor controls while saving and announces saved status in the live region', async () => {
    let resolvePut!: (res: Response) => void;
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('general', 1, { llmLogRetentionDays: 90 })]),
      'GET /api/config/general/history': () => jsonResponse([]),
      'GET /api/config/general/schema': () => jsonResponse({}),
      'PUT /api/config/general': () => new Promise<Response>((r) => (resolvePut = r)),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    const comment = el.querySelector('#cfg-comment') as HTMLInputElement;
    const btn = (label: string) =>
      [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;

    ta.value = '{"llmLogRetentionDays": 120}';
    ta.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    btn('Speichern').click();
    fixture.detectChanges();

    expect(ta.disabled).toBe(true);
    expect(comment.disabled).toBe(true);
    expect(btn('Verwerfen').disabled).toBe(true);
    expect(btn('Formatieren').disabled).toBe(true);

    resolvePut(jsonResponse(doc('general', 2, { llmLogRetentionDays: 120 })));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(ta.disabled).toBe(false);
    });
    await settle(fixture);

    expect(el.querySelector('.cfg-status')?.textContent).toContain('Allgemein gespeichert, Version 2');
  });

  it('shows a conflict alert on 409 and reloads the latest document', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('general', 1, { llmLogRetentionDays: 90 })]),
      'GET /api/config/general': () => jsonResponse(doc('general', 2, { llmLogRetentionDays: 180 })),
      'GET /api/config/general/history': () => jsonResponse([]),
      'GET /api/config/general/schema': () => jsonResponse({}),
      'PUT /api/config/general': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Veraltet' } }, 409),
    });
    TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const ta = el.querySelector('#cfg-json') as HTMLTextAreaElement;
    ta.value = '{"llmLogRetentionDays": 120}';
    ta.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Speichern')!.click();
    await settle(fixture);
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'Das Dokument wurde inzwischen geändert',
    );

    [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Neu laden')!.click();
    await settle(fixture);
    expect(el.querySelector('[role="alert"]')).toBeNull();
    expect((el.querySelector('#cfg-json') as HTMLTextAreaElement).value).toContain(
      '"llmLogRetentionDays": 180',
    );
  });

  it('disables controls while reloading and clears conflict on reset and restore', async () => {
    let resolveReload!: (res: Response) => void;
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([doc('general', 2, { llmLogRetentionDays: 90 })]),
      'GET /api/config/general': () => new Promise<Response>((r) => (resolveReload = r)),
      'GET /api/config/general/history': () =>
        jsonResponse([
          { key: 'general', version: 2, changedBy: 'admin', changedAt: NOW },
          { key: 'general', version: 1, changedBy: 'admin', changedAt: NOW },
        ]),
      'GET /api/config/general/schema': () => jsonResponse({}),
      'PUT /api/config/general': () =>
        jsonResponse({ error: { code: 'conflict', message: 'Veraltet' } }, 409),
      'POST /api/config/general/restore/1': () =>
        jsonResponse(doc('general', 3, { llmLogRetentionDays: 60 })),
    });
    const toast = { success: vi.fn(), error: vi.fn() };
    const zDialog = { confirm: vi.fn(() => of(true)) };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZToast, useValue: toast },
        { provide: ZDialog, useValue: zDialog },
      ],
    });
    const fixture = TestBed.createComponent(SettingsConfig);
    await settle(fixture);
    const el = fixture.nativeElement as HTMLElement;
    const ta = () => el.querySelector('#cfg-json') as HTMLTextAreaElement;
    const btn = (label: string) =>
      [...el.querySelectorAll('button')].find((b) =>
        b.textContent?.trim().startsWith(label),
      ) as HTMLButtonElement;

    // Trigger conflict.
    ta().value = '{"llmLogRetentionDays": 120}';
    ta().dispatchEvent(new Event('input'));
    fixture.detectChanges();
    btn('Speichern').click();
    await settle(fixture);
    expect(el.textContent).toContain('Das Dokument wurde inzwischen geändert');

    // Start reload -> controls are disabled while reloading().
    btn('Neu laden').click();
    fixture.detectChanges();
    expect(ta().disabled).toBe(true);
    expect((el.querySelector('#cfg-comment') as HTMLInputElement).disabled).toBe(true);
    expect(btn('Speichern').disabled).toBe(true);
    expect(btn('Verwerfen').disabled).toBe(true);
    expect(btn('Wiederherstellen').disabled).toBe(true);

    resolveReload(jsonResponse(doc('general', 2, { llmLogRetentionDays: 95 })));
    await vi.waitFor(() => {
      fixture.detectChanges();
      expect(ta().disabled).toBe(false);
    });
    await settle(fixture);
    expect(el.textContent).not.toContain('Das Dokument wurde inzwischen geändert');

    // Trigger conflict again and verify Verwerfen clears conflict.
    ta().value = '{"llmLogRetentionDays": 125}';
    ta().dispatchEvent(new Event('input'));
    fixture.detectChanges();
    btn('Speichern').click();
    await settle(fixture);
    expect(el.textContent).toContain('Das Dokument wurde inzwischen geändert');
    btn('Verwerfen').click();
    await settle(fixture);
    expect(el.textContent).not.toContain('Das Dokument wurde inzwischen geändert');

    // Seed conflict/problems/syntaxError via component signals and verify restore clears them.
    const cmp = fixture.componentInstance as unknown as {
      conflict: { set(v: boolean): void };
      problems: { set(v: { path: string; message: string }[]): void };
      syntaxError: { set(v: string): void };
    };
    cmp.conflict.set(true);
    cmp.problems.set([{ path: 'a', message: 'bad' }]);
    cmp.syntaxError.set('Kein gültiges JSON');
    fixture.detectChanges();
    btn('Wiederherstellen').click();
    await settle(fixture);
    expect(el.textContent).not.toContain('Das Dokument wurde inzwischen geändert');
    expect(el.textContent).not.toContain('Das Dokument ist nicht gültig');
    expect(el.textContent).not.toContain('Kein gültiges JSON');
    expect(el.querySelector('.cfg-status')?.textContent).toContain('Version 1 wiederhergestellt');
  });
});
