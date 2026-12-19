import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { AuditEntry } from '../core/models';
import { RecordedRequest, fakeFetch, jsonResponse } from '../core/testing';
import { SettingsAudit } from './settings-audit';

function entry(n: number): AuditEntry {
  const minute = String(n % 60).padStart(2, '0');
  return {
    id: `e${n}`,
    actor: 'admin',
    action: `action.${n}`,
    targetType: 'draft',
    targetId: `d${n}`,
    createdAt: `2026-12-07T09:${minute}:00Z`,
  };
}

const range = (from: number, count: number) =>
  Array.from({ length: count }, (_, i) => entry(from + i));

async function settle(fixture: { whenStable(): Promise<unknown>; detectChanges(): void }) {
  for (let i = 0; i < 4; i++) {
    await fixture.whenStable();
    fixture.detectChanges();
  }
}

async function render(pages: (req: RecordedRequest) => AuditEntry[] | null) {
  const fake = fakeFetch({
    'GET /api/audit': (req) => {
      const page = pages(req);
      return page ? jsonResponse(page) : jsonResponse({ error: { message: 'kaputt' } }, 500);
    },
  });
  TestBed.configureTestingModule({ providers: [{ provide: FETCH, useValue: fake.fetch }] });
  const fixture = TestBed.createComponent(SettingsAudit);
  await settle(fixture);
  const el = fixture.nativeElement as HTMLElement;
  const older = () =>
    [...el.querySelectorAll('button')].find((b) => b.textContent?.includes('Ältere Einträge'));
  const rows = () => el.querySelectorAll('tbody tr').length;
  return { fixture, el, older, rows, requests: fake.requests };
}

describe('SettingsAudit', () => {
  it('shows an empty state without entries', async () => {
    const { el, older } = await render(() => []);
    expect(el.textContent).toContain('Keine Einträge');
    expect(older()).toBeUndefined();
  });

  it('offers older entries only after a full page', async () => {
    const { rows, older } = await render(() => range(0, 3));
    expect(rows()).toBe(3);
    expect(older()).toBeUndefined();
  });

  it('loads the next page before the last entry and keeps the earlier ones', async () => {
    const { fixture, rows, older, requests } = await render((req) =>
      req.url.includes('before') ? range(50, 2) : range(0, 50),
    );
    expect(rows()).toBe(50);
    older()!.click();
    await settle(fixture);
    const next = new URL(requests[1].url, 'http://x').searchParams;
    expect(Object.fromEntries(next)).toEqual({
      limit: '50',
      before: entry(49).createdAt,
      beforeId: 'e49',
    });
    expect(rows()).toBe(52);
    expect(older()).toBeUndefined();
  });

  it('offers a retry when loading fails', async () => {
    let fail = true;
    const { fixture, el, rows } = await render(() => (fail ? null : range(0, 1)));
    expect(el.querySelector('app-load-error')?.textContent).toContain('kaputt');
    fail = false;
    el.querySelector('app-load-error button')!.dispatchEvent(new Event('click'));
    await settle(fixture);
    expect(rows()).toBe(1);
  });

  it('filters loaded entries instantaneously and resets cleanly', async () => {
    const custom: AuditEntry[] = [
      {
        id: 'a1',
        actor: 'anna',
        action: 'user.create',
        targetType: 'user',
        targetId: 'eva',
        createdAt: '2026-12-07T09:01:00Z',
      },
      {
        id: 'a2',
        actor: 'bob',
        action: 'config.update',
        targetType: 'config',
        targetId: 'llm',
        createdAt: '2026-12-07T09:02:00Z',
      },
    ];
    const { fixture, el, rows } = await render(() => custom);
    expect(rows()).toBe(2);
    expect(el.textContent).toContain('2 Einträge geladen');

    const input = el.querySelector('#audit-filter') as HTMLInputElement;
    input.value = 'config.update';
    input.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(rows()).toBe(1);
    expect(el.textContent).toContain('1 von 2 Einträgen');
    expect(el.textContent).toContain('bob');
    expect(el.textContent).not.toContain('anna');

    input.value = 'nicht-vorhanden';
    input.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(rows()).toBe(0);
    expect(el.textContent).toContain('Keine Treffer');

    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Filter zurücksetzen')!
      .click();
    await settle(fixture);
    expect(rows()).toBe(2);
    expect(input.value).toBe('');
  });

  it('keeps loaded entries visible when loading older entries fails and allows refresh', async () => {
    let failOlder = true;
    const { fixture, el, rows, older, requests } = await render((req) => {
      if (req.url.includes('before')) {
        return failOlder ? null : range(50, 2);
      }
      return range(0, 50);
    });
    expect(rows()).toBe(50);

    older()!.click();
    await settle(fixture);

    expect(rows()).toBe(50);
    expect(el.querySelector('app-load-error')?.textContent).toContain(
      'Ältere Einträge konnten nicht geladen werden',
    );

    failOlder = false;
    el.querySelector('app-load-error button')!.dispatchEvent(new Event('click'));
    await settle(fixture);
    expect(rows()).toBe(52);

    const refreshBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Aktualisieren',
    )!;
    refreshBtn.click();
    await settle(fixture);
    expect(requests.at(-1)?.url).toBe('/api/audit?limit=50');
    expect(rows()).toBe(50);
  });

  it('renders a dash when targetType and targetId are empty', async () => {
    const { el } = await render(() => [
      {
        id: 'empty-target',
        actor: 'system',
        action: 'auth.login',
        targetType: '',
        targetId: '',
        createdAt: '2026-12-07T09:00:00Z',
      },
    ]);
    const cells = [...el.querySelectorAll('tbody tr td')].map((td) => td.textContent?.trim());
    expect(cells[3]).toBe('–');
    expect(el.querySelector('table caption')?.textContent?.trim()).toBe('Audit-Log-Einträge');
  });
});
