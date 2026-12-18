import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { ConfigDocument } from '../core/models';
import { fakeFetch, jsonResponse } from '../core/testing';
import { SettingsConfig } from './settings-config';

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
});
