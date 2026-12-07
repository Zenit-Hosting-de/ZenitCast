import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { fakeFetch, jsonResponse } from '../core/testing';
import { AcceptIdeaDialog, NewIdeaDialog } from './ideas';

describe('AcceptIdeaDialog', () => {
  it('sends no platforms by default so the server applies the source or enabled platforms', async () => {
    const fake = fakeFetch({
      'POST /api/ideas/i1/accept': () => jsonResponse({ post: { id: 'p1' }, jobs: [] }),
    });
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        {
          provide: DIALOG_DATA,
          useValue: {
            idea: { id: 'i1', title: 'Idee' },
            platforms: [
              { id: 'discord', displayName: 'Discord', capabilities: {}, auth: 'webhook' },
              { id: 'x', displayName: 'X', capabilities: {}, auth: 'oauth' },
            ],
          },
        },
        { provide: DialogRef, useValue: { close: () => undefined } },
      ],
    });
    const fixture = TestBed.createComponent(AcceptIdeaDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const btn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Entwürfe erzeugen'),
    )!;
    expect(btn.disabled).toBe(false);
    btn.click();
    await fixture.whenStable();
    const req = fake.requests.find((r) => r.method === 'POST')!;
    expect(JSON.parse(String(req.body))).toEqual({ platforms: [], variants: false });
  });
});

describe('NewIdeaDialog', () => {
  it('cannot be closed while the idea is being saved', async () => {
    let finish: (r: Response) => void = () => undefined;
    const fake = fakeFetch({
      'POST /api/ideas': () => new Promise<Response>((r) => (finish = r)),
    });
    const ref = { close: vi.fn(), disableClose: false };
    TestBed.configureTestingModule({
      providers: [
        { provide: FETCH, useValue: fake.fetch },
        { provide: DIALOG_DATA, useValue: { campaigns: [], platforms: [] } },
        { provide: DialogRef, useValue: ref },
      ],
    });
    const fixture = TestBed.createComponent(NewIdeaDialog);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const title = el.querySelector('#idea-title') as HTMLInputElement;
    title.value = 'Eigene Idee';
    title.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const buttons = () => [...el.querySelectorAll('button')];
    buttons()
      .find((b) => b.textContent?.trim() === 'Idee speichern')!
      .click();
    await vi.waitFor(() => expect(fake.requests.length).toBe(1));
    fixture.detectChanges();
    expect(ref.disableClose).toBe(true);
    const cancel = buttons().find((b) => b.textContent?.trim() === 'Abbrechen')!;
    expect(cancel.disabled).toBe(true);
    cancel.click();
    expect(ref.close).not.toHaveBeenCalled();

    finish(jsonResponse({ id: 'i1', title: 'Eigene Idee' }));
    await vi.waitFor(() => expect(ref.close).toHaveBeenCalled());
  });
});
