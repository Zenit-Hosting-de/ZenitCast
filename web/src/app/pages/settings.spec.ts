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
