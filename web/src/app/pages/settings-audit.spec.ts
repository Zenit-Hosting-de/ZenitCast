import { TestBed } from '@angular/core/testing';
import { FETCH } from '../core/api-client';
import { AuditEntry } from '../core/models';
import { RecordedRequest, fakeFetch, jsonResponse } from '../core/testing';
import {
  SettingsAudit,
  csvEscape,
  formatAuditCsv,
  formatAuditJson,
  matchesAuditCategory,
} from './settings-audit';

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

describe('SettingsAudit helpers', () => {
  it('escapes RFC-4180 CSV cells and neutralizes formula injection prefixes', () => {
    expect(csvEscape('plain')).toBe('plain');
    expect(csvEscape('')).toBe('');
    expect(csvEscape(null)).toBe('');
    expect(csvEscape('=SUM(A1:A2)')).toBe("'=SUM(A1:A2)");
    expect(csvEscape('+1+1')).toBe("'+1+1");
    expect(csvEscape('-2-2')).toBe("'-2-2");
    expect(csvEscape('@cmd|calc')).toBe("'@cmd|calc");
    expect(csvEscape('\tleading-tab')).toBe("'\tleading-tab");
    expect(csvEscape('\rleading-cr')).toBe('"\'\rleading-cr"');
    expect(csvEscape('a, "b"')).toBe('"a, ""b"""');
    expect(csvEscape('=HYPERLINK("http://x","click")')).toBe(
      '"\'=HYPERLINK(""http://x"",""click"")"',
    );
    expect(csvEscape('line1\nline2')).toBe('"line1\nline2"');
    expect(csvEscape('|cmd')).toBe("'|cmd");
    expect(csvEscape('  =SUM(A1:A2)')).toBe("'  =SUM(A1:A2)");
    expect(csvEscape(' +1')).toBe("' +1");
    expect(csvEscape(' -1')).toBe("' -1");
    expect(csvEscape(' @evil')).toBe("' @evil");
    expect(csvEscape(' |pipe')).toBe("' |pipe");
    expect(csvEscape('\nleading-lf')).toBe('"\'\nleading-lf"');
    expect(csvEscape(' \tleading-ws-tab')).toBe("' \tleading-ws-tab");
    expect(csvEscape(' \rleading-ws-cr')).toBe('"\' \rleading-ws-cr"');
  });

  it('formats CSV with UTF-8 BOM, CRLF line endings and safe details', () => {
    const csv = formatAuditCsv([
      {
        id: '1',
        actor: '=evil',
        action: 'discord.bot.config',
        targetType: 'discord_bot',
        targetId: 'bot,1',
        details: '+injected',
        createdAt: '2026-12-07T09:00:00Z',
      },
      {
        id: '2',
        actor: 'admin',
        action: 'config.update',
        targetType: 'config',
        targetId: 'llm',
        details: { version: 2 },
        createdAt: '2026-12-07T09:01:00Z',
      },
    ]);
    expect(csv.startsWith('\uFEFFid,createdAt,actor,action,targetType,targetId,details\r\n')).toBe(
      true,
    );
    const lines = csv.slice(1).split('\r\n');
    expect(lines).toHaveLength(3);
    expect(lines[1]).toBe(
      "1,2026-12-07T09:00:00Z,'=evil,discord.bot.config,discord_bot,\"bot,1\",'+injected",
    );
    expect(lines[2]).toBe(
      '2,2026-12-07T09:01:00Z,admin,config.update,config,llm,"{""version"":2}"',
    );
  });

  it('formats JSON pretty-printed and matches all category prefixes cleanly', () => {
    const sample: AuditEntry[] = [
      {
        id: 'j1',
        actor: 'admin',
        action: 'media.provider.test',
        targetType: 'media_provider',
        targetId: 'gemini',
        createdAt: '2026-12-07T09:00:00Z',
      },
    ];
    expect(JSON.parse(formatAuditJson(sample))).toEqual(sample);

    expect(matchesAuditCategory('discord.bot.config', 'all')).toBe(true);
    expect(matchesAuditCategory('discord.bot.config', 'discord')).toBe(true);
    expect(matchesAuditCategory('draft.approve', 'discord')).toBe(false);
    expect(matchesAuditCategory('draft.approve', 'drafts')).toBe(true);
    expect(matchesAuditCategory('MEDIA.style.update', 'media')).toBe(true);
    expect(matchesAuditCategory('account.create', 'accounts')).toBe(true);
    expect(matchesAuditCategory('oauth.client.update', 'accounts')).toBe(true);
    expect(matchesAuditCategory('config.restore', 'config')).toBe(true);
    expect(matchesAuditCategory('user.create', 'users')).toBe(true);
    expect(matchesAuditCategory('auth.login', 'users')).toBe(true);
    expect(matchesAuditCategory('setup.complete', 'users')).toBe(true);
    expect(matchesAuditCategory('user.create', 'config')).toBe(false);
  });
});

describe('SettingsAudit', () => {
  it('shows an empty state without entries and disables export buttons', async () => {
    const { el, older } = await render(() => []);
    expect(el.textContent).toContain('Keine Einträge');
    expect(older()).toBeUndefined();
    const csvBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'CSV exportieren',
    )!;
    const jsonBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'JSON exportieren',
    )!;
    expect(csvBtn.disabled).toBe(true);
    expect(jsonBtn.disabled).toBe(true);
  });

  it('offers older entries only after a full page', async () => {
    const { rows, older } = await render(() => range(0, 3));
    expect(rows()).toBe(3);
    expect(older()).toBeUndefined();
  });

  it('renders entry details safely as formatted text inside pre', async () => {
    const { el } = await render(() => [
      {
        ...entry(1),
        details: { note: '<img src=x onerror=alert(1)>', version: 3 },
      },
    ]);
    const pre = el.querySelector('tbody pre.audit-details');
    expect(pre).not.toBeNull();
    expect(pre?.querySelector('img')).toBeNull();
    expect(pre?.textContent).toContain('<img src=x onerror=alert(1)>');
    expect(pre?.textContent).toContain('"version": 3');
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

  it('filters by quick category chips with aria-pressed and resets category and query together', async () => {
    const custom: AuditEntry[] = [
      {
        id: 'c1',
        actor: 'admin',
        action: 'discord.bot.config',
        targetType: 'discord_bot',
        targetId: 'bot1',
        createdAt: '2026-12-07T09:01:00Z',
      },
      {
        id: 'c2',
        actor: 'editor',
        action: 'draft.approve',
        targetType: 'draft',
        targetId: 'd1',
        createdAt: '2026-12-07T09:02:00Z',
      },
      {
        id: 'c3',
        actor: 'admin',
        action: 'media.storage.test',
        targetType: 'media_storage',
        targetId: 's3',
        createdAt: '2026-12-07T09:03:00Z',
      },
      {
        id: 'c4',
        actor: 'admin',
        action: 'account.create',
        targetType: 'account',
        targetId: 'acc1',
        createdAt: '2026-12-07T09:04:00Z',
      },
      {
        id: 'c5',
        actor: 'admin',
        action: 'config.update',
        targetType: 'config',
        targetId: 'llm',
        createdAt: '2026-12-07T09:05:00Z',
      },
      {
        id: 'c6',
        actor: 'anna',
        action: 'auth.login',
        targetType: 'user',
        targetId: 'u1',
        createdAt: '2026-12-07T09:06:00Z',
      },
    ];
    const { fixture, el, rows } = await render(() => custom);
    const chip = (label: string) =>
      [...el.querySelectorAll('.audit-chips button')].find((b) =>
        b.textContent?.trim().startsWith(label),
      ) as HTMLButtonElement;

    for (const label of [
      'Alle',
      'Discord',
      'Entwürfe',
      'Medien',
      'Konten',
      'Konfiguration',
      'Benutzer',
    ]) {
      expect(chip(label)).toBeTruthy();
    }
    expect(chip('Alle').getAttribute('aria-pressed')).toBe('true');
    expect(chip('Discord').textContent).toContain('(1)');

    chip('Discord').click();
    await settle(fixture);
    expect(chip('Discord').getAttribute('aria-pressed')).toBe('true');
    expect(chip('Alle').getAttribute('aria-pressed')).toBe('false');
    expect(rows()).toBe(1);
    expect(el.textContent).toContain('discord.bot.config');
    expect(el.textContent).toContain('1 von 6 Einträgen');

    // Combine category chip + search yielding zero rows disables exports.
    const input = el.querySelector('#audit-filter') as HTMLInputElement;
    input.value = 'auth.login';
    input.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(rows()).toBe(0);
    expect(el.textContent).toContain('Keine Treffer für „auth.login“ in „Discord“');
    const csvBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'CSV exportieren',
    )!;
    expect(csvBtn.disabled).toBe(true);

    // Reset clears both search query and selected category.
    [...el.querySelectorAll('button')]
      .find((b) => b.textContent?.trim() === 'Filter zurücksetzen')!
      .click();
    await settle(fixture);
    expect(rows()).toBe(6);
    expect(input.value).toBe('');
    expect(chip('Alle').getAttribute('aria-pressed')).toBe('true');
  });

  it('exports filtered rows as formula-safe CSV and JSON with polite live-region announcements', async () => {
    const custom: AuditEntry[] = [
      {
        id: 'x1',
        actor: '=CMD()',
        action: 'discord.idea.create',
        targetType: 'idea',
        targetId: 'i1',
        createdAt: '2026-12-07T09:01:00Z',
      },
      {
        id: 'x2',
        actor: 'bob',
        action: 'config.update',
        targetType: 'config',
        targetId: 'llm',
        createdAt: '2026-12-07T09:02:00Z',
      },
    ];
    const blobs: Blob[] = [];
    const createUrl = vi.spyOn(URL, 'createObjectURL').mockImplementation((b) => {
      blobs.push(b as Blob);
      return `blob:audit-${blobs.length}`;
    });
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});

    try {
      const { fixture, el } = await render(() => custom);
      const btn = (label: string) =>
        [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;

      // Export all 2 rows as CSV.
      btn('CSV exportieren').click();
      await settle(fixture);
      expect(el.querySelector('.audit-export-status')?.textContent?.trim()).toBe(
        '2 Einträge als CSV exportiert.',
      );
      expect(createUrl).toHaveBeenCalledTimes(1);
      expect(clickSpy).toHaveBeenCalledTimes(1);
      const csvBytes = new Uint8Array(await blobs[0].arrayBuffer());
      expect([...csvBytes.slice(0, 3)]).toEqual([0xef, 0xbb, 0xbf]);
      const csvText = new TextDecoder('utf-8', { ignoreBOM: true }).decode(csvBytes);
      expect(csvText.startsWith('\uFEFF')).toBe(true);
      expect(csvText).toContain("'=CMD()");
      expect(csvText).toContain('config.update');

      // Filter to Discord only (1 row) and export JSON.
      const discordChip = [...el.querySelectorAll('.audit-chips button')].find((b) =>
        b.textContent?.trim().startsWith('Discord'),
      ) as HTMLButtonElement;
      discordChip.click();
      await settle(fixture);

      btn('JSON exportieren').click();
      await settle(fixture);
      expect(el.querySelector('.audit-export-status')?.textContent?.trim()).toBe(
        '1 Eintrag als JSON exportiert.',
      );
      const parsed = JSON.parse(await blobs[1].text()) as AuditEntry[];
      expect(parsed).toHaveLength(1);
      expect(parsed[0].id).toBe('x1');
    } finally {
      createUrl.mockRestore();
      revokeUrl.mockRestore();
      clickSpy.mockRestore();
    }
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

  it('cleans up the anchor and revokes the object URL even if click throws', async () => {
    const { fixture } = await render(() => [entry(1)]);
    vi.useFakeTimers();
    const createUrl = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:audit-fail');
    const revokeUrl = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {
      throw new Error('click blocked');
    });

    try {
      expect(() =>
        (fixture.componentInstance as unknown as { exportCsv(): void }).exportCsv(),
      ).toThrow('click blocked');
      expect(document.body.querySelector('a[download]')).toBeNull();
      vi.advanceTimersByTime(1000);
      expect(revokeUrl).toHaveBeenCalledWith('blob:audit-fail');
    } finally {
      vi.useRealTimers();
      createUrl.mockRestore();
      revokeUrl.mockRestore();
      clickSpy.mockRestore();
    }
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
