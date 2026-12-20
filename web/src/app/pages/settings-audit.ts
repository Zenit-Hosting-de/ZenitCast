import { Component, computed, inject, resource, signal } from '@angular/core';
import {
  ZButton,
  ZEmptyState,
  ZField,
  ZInput,
  ZPanel,
  ZPanelActions,
  ZTable,
  ZTableContainer,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { formatDateTime } from '../core/format';
import { AuditEntry } from '../core/models';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';

const PAGE = 50;

export type AuditCategoryId =
  | 'all'
  | 'discord'
  | 'drafts'
  | 'media'
  | 'accounts'
  | 'config'
  | 'users';

export interface AuditCategory {
  id: AuditCategoryId;
  label: string;
  prefixes: readonly string[];
}

export const AUDIT_CATEGORIES: readonly AuditCategory[] = [
  { id: 'all', label: 'Alle', prefixes: [] },
  { id: 'discord', label: 'Discord', prefixes: ['discord.'] },
  { id: 'drafts', label: 'Entwürfe', prefixes: ['draft.'] },
  { id: 'media', label: 'Medien', prefixes: ['media.'] },
  { id: 'accounts', label: 'Konten', prefixes: ['account.', 'oauth.'] },
  { id: 'config', label: 'Konfiguration', prefixes: ['config.'] },
  { id: 'users', label: 'Benutzer', prefixes: ['user.', 'auth.', 'setup.'] },
];

/** Matches an audit action name against a quick category's action prefixes. */
export function matchesAuditCategory(action: string, categoryId: AuditCategoryId): boolean {
  const cat = AUDIT_CATEGORIES.find((c) => c.id === categoryId);
  if (!cat || cat.prefixes.length === 0) {
    return true;
  }
  const normalized = (action ?? '').toLowerCase();
  return cat.prefixes.some((prefix) => normalized.startsWith(prefix));
}

/**
 * Escapes one CSV cell per RFC-4180 and neutralizes spreadsheet formula injection
 * by prefixing leading =, +, -, @, |, tab, CR, or LF characters (also after whitespace)
 * with a single quote.
 */
export function csvEscape(value: unknown): string {
  const raw = value === null || value === undefined ? '' : String(value);
  const safe = /^\s*[=+\-@|]|^\s*[\t\r\n]/.test(raw) ? `'${raw}` : raw;
  if (/[",\r\n]/.test(safe)) {
    return `"${safe.replace(/"/g, '""')}"`;
  }
  return safe;
}

/** Serializes audit rows as UTF-8-BOM RFC-4180 CSV with formula-injection protection. */
export function formatAuditCsv(entries: readonly AuditEntry[]): string {
  const header = ['id', 'createdAt', 'actor', 'action', 'targetType', 'targetId', 'details'].join(
    ',',
  );
  const lines = entries.map((e) => {
    const details =
      e.details === undefined
        ? ''
        : typeof e.details === 'string'
          ? e.details
          : JSON.stringify(e.details);
    return [e.id, e.createdAt, e.actor, e.action, e.targetType, e.targetId, details]
      .map(csvEscape)
      .join(',');
  });
  return `\uFEFF${[header, ...lines].join('\r\n')}`;
}

/** Serializes audit rows as pretty-printed JSON. */
export function formatAuditJson(entries: readonly AuditEntry[]): string {
  return JSON.stringify(entries, null, 2);
}

/** Audit log with instant search, category filter chips, export and "load older". */
@Component({
  selector: 'app-settings-audit',
  imports: [
    LoadError,
    Loading,
    ZButton,
    ZEmptyState,
    ZField,
    ZInput,
    ZPanel,
    ZPanelActions,
    ZTable,
    ZTableContainer,
  ],
  styles: [
    `
      .audit-controls {
        display: grid;
        gap: var(--space-3);
      }

      .audit-filter-bar {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
        justify-content: space-between;
      }

      .audit-filter-bar > z-field {
        flex: 1 1 24ch;
        min-inline-size: 0;
        max-inline-size: 40ch;
      }

      .audit-chips {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .audit-chip-count {
        margin-inline-start: var(--space-1);
        font-variant-numeric: tabular-nums;
      }

      .audit-wrap {
        overflow-wrap: anywhere;
      }
      .audit-details {
        margin: 0;
        white-space: pre-wrap;
        overflow-wrap: anywhere;
        font-size: 0.75rem;
        max-height: 12rem;
        overflow: auto;
      }
    `,
  ],
  template: `
    <z-panel title="Audit-Log" headingLevel="2" flush>
      <div zPanelActions class="app-actions">
        <button
          zBtn="ghost"
          size="sm"
          type="button"
          [disabled]="filteredEntries().length === 0"
          (click)="exportCsv()"
        >
          CSV exportieren
        </button>
        <button
          zBtn="ghost"
          size="sm"
          type="button"
          [disabled]="filteredEntries().length === 0"
          (click)="exportJson()"
        >
          JSON exportieren
        </button>
        <button
          zBtn="ghost"
          size="sm"
          type="button"
          [loading]="page.isLoading()"
          [disabled]="page.isLoading()"
          (click)="refresh()"
        >
          Aktualisieren
        </button>
      </div>
      <span class="z-visually-hidden audit-export-status" role="status" aria-live="polite">{{
        exportAnnouncement()
      }}</span>
      @if (page.error() && entries().length === 0) {
        <app-load-error [error]="page.error()" (retry)="page.reload()" />
      } @else if (page.isLoading() && entries().length === 0) {
        <app-loading label="Audit-Log wird geladen" />
      } @else if (entries().length === 0) {
        <z-empty-state title="Keine Einträge"
          >Anmeldungen und Änderungen erscheinen hier.</z-empty-state
        >
      } @else {
        <div class="app-panel-inset">
          <div class="audit-controls">
            <div class="audit-filter-bar">
              <z-field label="Einträge filtern" for="audit-filter">
                <input
                  zInput
                  type="search"
                  id="audit-filter"
                  placeholder="Person, Aktion oder Ziel…"
                  [value]="query()"
                  (input)="query.set($any($event.target).value)"
                />
              </z-field>
              <div class="z-cluster">
                <span class="z-subtle" role="status" aria-live="polite">{{ countLabel() }}</span>
                @if (hasActiveFilter()) {
                  <button zBtn="ghost" size="sm" type="button" (click)="resetFilters()">
                    Filter zurücksetzen
                  </button>
                }
              </div>
            </div>
            <div class="audit-chips" role="group" aria-label="Nach Kategorie filtern">
              @for (cat of categories; track cat.id) {
                <button
                  [zBtn]="category() === cat.id ? 'primary' : 'secondary'"
                  size="sm"
                  type="button"
                  [attr.aria-pressed]="category() === cat.id"
                  (click)="category.set(cat.id)"
                >
                  {{ cat.label }}
                  <span class="audit-chip-count">({{ categoryCounts()[cat.id] }})</span>
                </button>
              }
            </div>
          </div>
        </div>
        @if (filteredEntries().length === 0) {
          <z-empty-state [title]="emptyFilterTitle()">
            In den geladenen Einträgen passt kein Eintrag zum Filter. Lade ältere Einträge oder
            setze den Filter zurück.
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Audit-Log">
            <table zTable>
              <caption class="z-visually-hidden">
                Audit-Log-Einträge
              </caption>
              <thead>
                <tr>
                  <th scope="col">Zeit</th>
                  <th scope="col">Person</th>
                  <th scope="col">Aktion</th>
                  <th scope="col">Ziel</th>
                  <th scope="col">Details</th>
                </tr>
              </thead>
              <tbody>
                @for (e of filteredEntries(); track e.id) {
                  <tr>
                    <td class="z-mono">{{ date(e.createdAt) }}</td>
                    <td class="audit-wrap">{{ e.actor }}</td>
                    <td class="z-mono audit-wrap">{{ e.action }}</td>
                    <td class="z-mono audit-wrap">{{ formatTarget(e) }}</td>
                    <td>
                      @if (formatDetails(e.details); as details) {
                        <pre class="z-mono audit-details">{{ details }}</pre>
                      } @else {
                        <span class="z-subtle">–</span>
                      }
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
        @if (page.error()) {
          <app-load-error
            [error]="page.error()"
            title="Ältere Einträge konnten nicht geladen werden"
            (retry)="page.reload()"
          />
        } @else if (hasMore()) {
          <div class="app-panel-inset">
            <div class="app-actions">
              <button
                zBtn="secondary"
                size="sm"
                type="button"
                [loading]="page.isLoading()"
                [disabled]="page.isLoading()"
                (click)="older()"
              >
                Ältere Einträge laden
              </button>
            </div>
          </div>
        }
      }
    </z-panel>
  `,
})
export class SettingsAudit {
  private readonly api = inject(Api);
  private readonly toast = inject(ZToast);
  protected readonly pageSize = PAGE;
  protected readonly categories = AUDIT_CATEGORIES;
  private readonly before = signal<{ createdAt: string; id: string } | undefined>(undefined);
  private readonly earlier = signal<AuditEntry[]>([]);
  protected readonly query = signal('');
  protected readonly category = signal<AuditCategoryId>('all');
  protected readonly exportAnnouncement = signal('');
  protected readonly hasQuery = computed(() => this.query().trim().length > 0);
  protected readonly hasActiveFilter = computed(
    () => this.hasQuery() || this.category() !== 'all',
  );
  protected readonly page = resource({
    params: () => ({ before: this.before() }),
    loader: ({ params, abortSignal }) => this.api.audit(PAGE, params.before, abortSignal),
  });
  private readonly pageItems = computed(() => resourceValue(this.page) ?? []);
  protected readonly hasMore = computed(() => this.pageItems().length === PAGE);
  protected readonly entries = computed(() => [...this.earlier(), ...this.pageItems()]);
  protected readonly categoryCounts = computed<Record<AuditCategoryId, number>>(() => {
    const all = this.entries();
    const counts: Record<AuditCategoryId, number> = {
      all: all.length,
      discord: 0,
      drafts: 0,
      media: 0,
      accounts: 0,
      config: 0,
      users: 0,
    };
    for (const entry of all) {
      for (const cat of AUDIT_CATEGORIES) {
        if (cat.id !== 'all' && matchesAuditCategory(entry.action, cat.id)) {
          counts[cat.id] += 1;
        }
      }
    }
    return counts;
  });
  protected readonly filteredEntries = computed(() => {
    const cat = this.category();
    const q = this.query().trim().toLowerCase();
    return this.entries().filter((e) => {
      if (!matchesAuditCategory(e.action, cat)) {
        return false;
      }
      if (!q) {
        return true;
      }
      const target = `${e.targetType} ${e.targetId}`.toLowerCase();
      return (
        e.actor.toLowerCase().includes(q) ||
        e.action.toLowerCase().includes(q) ||
        target.includes(q) ||
        this.date(e.createdAt).toLowerCase().includes(q)
      );
    });
  });
  protected readonly countLabel = computed(() => {
    const total = this.entries().length;
    if (this.hasActiveFilter()) {
      return `${this.filteredEntries().length} von ${total} Einträgen`;
    }
    return total === 1 ? '1 Eintrag geladen' : `${total} Einträge geladen`;
  });
  protected readonly emptyFilterTitle = computed(() => {
    const q = this.query().trim();
    const cat = this.category();
    const catLabel = AUDIT_CATEGORIES.find((c) => c.id === cat)?.label ?? cat;
    if (q && cat !== 'all') {
      return `Keine Treffer für „${q}“ in „${catLabel}“`;
    }
    if (q) {
      return `Keine Treffer für „${q}“`;
    }
    return `Keine Einträge in „${catLabel}“`;
  });
  protected readonly date = formatDateTime;

  protected formatTarget(entry: AuditEntry): string {
    const text = `${entry.targetType ?? ''} ${entry.targetId ?? ''}`.trim();
    return text || '–';
  }

  protected resetFilters(): void {
    this.query.set('');
    this.category.set('all');
  }

  protected exportCsv(): void {
    const rows = this.filteredEntries();
    if (rows.length === 0) {
      return;
    }
    this.triggerDownload(
      formatAuditCsv(rows),
      'text/csv;charset=utf-8',
      `zenitcast-audit-${new Date().toISOString().slice(0, 10)}.csv`,
    );
    const msg =
      rows.length === 1
        ? '1 Eintrag als CSV exportiert.'
        : `${rows.length} Einträge als CSV exportiert.`;
    this.exportAnnouncement.set(msg);
    this.toast.success(msg);
  }

  protected exportJson(): void {
    const rows = this.filteredEntries();
    if (rows.length === 0) {
      return;
    }
    this.triggerDownload(
      formatAuditJson(rows),
      'application/json;charset=utf-8',
      `zenitcast-audit-${new Date().toISOString().slice(0, 10)}.json`,
    );
    const msg =
      rows.length === 1
        ? '1 Eintrag als JSON exportiert.'
        : `${rows.length} Einträge als JSON exportiert.`;
    this.exportAnnouncement.set(msg);
    this.toast.success(msg);
  }

  private triggerDownload(content: string, mimeType: string, filename: string): void {
    const blob = new Blob([content], { type: mimeType });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    try {
      link.href = url;
      link.download = filename;
      document.body.appendChild(link);
      link.click();
    } finally {
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    }
  }

  protected formatDetails(details: unknown): string {
    if (details === undefined || details === null) {
      return '';
    }
    if (typeof details === 'string') {
      return details;
    }
    if (typeof details === 'object' && !Array.isArray(details) && Object.keys(details).length === 0) {
      return '';
    }
    try {
      return JSON.stringify(details, null, 2);
    } catch {
      return String(details);
    }
  }

  protected refresh(): void {
    if (this.page.isLoading()) {
      return;
    }
    this.exportAnnouncement.set('');
    this.earlier.set([]);
    if (this.before() === undefined) {
      this.page.reload();
    } else {
      this.before.set(undefined);
    }
  }

  protected older(): void {
    if (this.page.isLoading()) {
      return;
    }
    const current = this.pageItems();
    const last = current[current.length - 1];
    if (last) {
      this.earlier.update((old) => [...old, ...current]);
      this.before.set({ createdAt: last.createdAt, id: last.id });
    }
  }
}
