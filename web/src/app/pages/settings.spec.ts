import { TestBed } from '@angular/core/testing';
import { of } from 'rxjs';
import { ZDialog, ZToast } from 'zenit-ui';
import { FETCH } from '../core/api-client';
import { fakeFetch, jsonResponse } from '../core/testing';
import { SettingsPage } from './settings';

describe('SettingsPage', () => {
  it('reports only the documents the import actually changed', async () => {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([]),
      'POST /api/config/import': () => jsonResponse({ changed: ['general'] }),
    });
    const toast = { success: vi.fn(), error: vi.fn() };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZDialog, useValue: { confirm: () => of(true) } },
        { provide: ZToast, useValue: toast },
      ],
    });
    const fixture = TestBed.createComponent(SettingsPage);
    fixture.detectChanges();
    const file = new File(
      [JSON.stringify({ documents: { general: {}, llm: {}, publishing: {} } })],
      'config.json',
    );
    const input = { files: [file], value: 'config.json' } as unknown as HTMLInputElement;
    await (
      fixture.componentInstance as unknown as { pick(i: HTMLInputElement): Promise<void> }
    ).pick(input);
    await vi.waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(toast.success).toHaveBeenCalledWith('1 von 3 Dokumenten geändert: general');
  });
});

describe('SettingsPage import', () => {
  async function importFile(
    content: string,
    options: { confirm?: boolean; response?: () => Response } = {},
  ) {
    const fake = fakeFetch({
      'GET /api/config': () => jsonResponse([]),
      ...(options.response ? { 'POST /api/config/import': options.response } : {}),
    });
    const toast = { success: vi.fn(), error: vi.fn() };
    const confirm = vi.fn(() => of(options.confirm ?? true));
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: ZDialog, useValue: { confirm } },
        { provide: ZToast, useValue: toast },
      ],
    });
    const fixture = TestBed.createComponent(SettingsPage);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    [...el.querySelectorAll('[role="tab"]')]
      .find((t) => t.textContent?.includes('Export und Import'))!
      .dispatchEvent(new MouseEvent('click', { bubbles: true }));
    fixture.detectChanges();
    const input = el.querySelector('input[type="file"]') as HTMLInputElement;
    Object.defineProperty(input, 'files', { value: [new File([content], 'config.json')] });
    input.dispatchEvent(new Event('change'));
    for (let i = 0; i < 6; i++) {
      await fixture.whenStable();
      await new Promise((r) => setTimeout(r));
      fixture.detectChanges();
    }
    const problems = () =>
      [...el.querySelectorAll('[role="alert"] li')].map((li) => li.textContent?.trim());
    const imports = fake.requests.filter((r) => r.url === '/api/config/import');
    return { problems, imports, toast, confirm };
  }

  it('rejects a file that is not JSON without asking', async () => {
    const { problems, confirm, imports } = await importFile('{kaputt');
    expect(problems()[0]).toMatch(/^\/: Kein gültiges JSON: /);
    expect(confirm).not.toHaveBeenCalled();
    expect(imports).toEqual([]);
  });

  it('rejects JSON without documents', async () => {
    const { problems, confirm } = await importFile('{"documents": null}');
    expect(problems()).toEqual([
      '/: Die Datei braucht ein Objekt "documents" mit einem Eintrag pro Dokument.',
    ]);
    expect(confirm).not.toHaveBeenCalled();
  });

  it('names the documents in the confirmation and imports nothing on cancel', async () => {
    const { confirm, imports } = await importFile('{"documents": {"general": {}}}', {
      confirm: false,
    });
    expect(confirm).toHaveBeenCalledWith(
      expect.objectContaining({
        title: '1 Dokument importieren?',
        body: expect.stringContaining('Überschrieben werden: general.'),
      }),
    );
    expect(imports).toEqual([]);
  });

  it('sends the file content and reports when nothing changed', async () => {
    const documents = { general: { name: 'ZenitCast' } };
    const { imports, toast } = await importFile(JSON.stringify({ documents }), {
      response: () => jsonResponse({ changed: [] }),
    });
    expect(JSON.parse(String(imports[0].body))).toEqual({ documents });
    expect(toast.success).toHaveBeenCalledWith(
      'Keine Änderungen: Alle Dokumente entsprechen schon der Datei.',
    );
  });

  it('lists the validation problems of a rejected import', async () => {
    const { problems, toast } = await importFile('{"documents": {"llm": {}}}', {
      response: () =>
        jsonResponse(
          {
            error: {
              code: 'validation',
              message: 'Ungültig.',
              details: [{ path: '/llm/model', message: 'fehlt' }],
            },
          },
          422,
        ),
    });
    expect(problems()).toEqual(['/llm/model: fehlt']);
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('shows other import errors as a toast', async () => {
    const { problems, toast } = await importFile('{"documents": {"llm": {}}}', {
      response: () => jsonResponse({ error: { code: 'internal', message: 'Kaputt.' } }, 500),
    });
    expect(problems()).toEqual([]);
    expect(toast.error).toHaveBeenCalledWith('Kaputt.');
  });
});
