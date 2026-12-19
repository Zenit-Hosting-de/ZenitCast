import { Component, computed, inject, resource, signal } from '@angular/core';
import {
  ZButton,
  ZEmptyState,
  ZField,
  ZInput,
  ZPanel,
  ZTable,
  ZTableContainer,
} from 'zenit-ui';
import { Api } from '../core/api';
import { formatDateTime } from '../core/format';
import { AuditEntry } from '../core/models';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

const PAGE = 50;

/** Audit log with instant quick filtering and "load older". */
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
    ZTable,
    ZTableContainer,
  ],
  styles: [
    `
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
    `,
  ],
  template: `
    <z-panel title="Audit-Log" headingLevel="2" flush>
      @if (page.error()) {
        <app-load-error [error]="page.error()" (retry)="page.reload()" />
      } @else if (page.isLoading() && entries().length === 0) {
        <app-loading label="Audit-Log wird geladen" />
      } @else if (entries().length === 0) {
        <z-empty-state title="Keine Einträge"
          >Anmeldungen und Änderungen erscheinen hier.</z-empty-state
        >
      } @else {
        <div class="app-panel-inset">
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
              @if (hasQuery()) {
                <button zBtn="ghost" size="sm" type="button" (click)="query.set('')">
                  Filter zurücksetzen
                </button>
              }
            </div>
          </div>
        </div>
        @if (filteredEntries().length === 0) {
          <z-empty-state [title]="'Keine Treffer für „' + query().trim() + '“'">
            In den geladenen Einträgen passt kein Eintrag zum Filter. Lade ältere Einträge oder
            setze den Filter zurück.
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Audit-Log">
            <table zTable>
              <thead>
                <tr>
                  <th scope="col">Zeit</th>
                  <th scope="col">Person</th>
                  <th scope="col">Aktion</th>
                  <th scope="col">Ziel</th>
                </tr>
              </thead>
              <tbody>
                @for (e of filteredEntries(); track e.id) {
                  <tr>
                    <td class="z-mono">{{ date(e.createdAt) }}</td>
                    <td>{{ e.actor }}</td>
                    <td class="z-mono">{{ e.action }}</td>
                    <td class="z-mono">{{ e.targetType }} {{ e.targetId }}</td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
        @if ((page.value() ?? []).length === pageSize) {
          <div class="app-panel-inset">
            <div class="app-actions">
              <button
                zBtn="secondary"
                size="sm"
                type="button"
                [loading]="page.isLoading()"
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
  protected readonly pageSize = PAGE;
  private readonly before = signal<{ createdAt: string; id: string } | undefined>(undefined);
  private readonly earlier = signal<AuditEntry[]>([]);
  protected readonly query = signal('');
  protected readonly hasQuery = computed(() => this.query().trim().length > 0);
  protected readonly page = resource({
    params: () => ({ before: this.before() }),
    loader: ({ params, abortSignal }) => this.api.audit(PAGE, params.before, abortSignal),
  });
  protected readonly entries = computed(() => [...this.earlier(), ...(this.page.value() ?? [])]);
  protected readonly filteredEntries = computed(() => {
    const q = this.query().trim().toLowerCase();
    if (!q) {
      return this.entries();
    }
    return this.entries().filter((e) => {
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
    if (this.hasQuery()) {
      return `${this.filteredEntries().length} von ${total} Einträgen`;
    }
    return total === 1 ? '1 Eintrag geladen' : `${total} Einträge geladen`;
  });
  protected readonly date = formatDateTime;

  protected older(): void {
    const current = this.page.value() ?? [];
    const last = current[current.length - 1];
    if (last) {
      this.earlier.update((old) => [...old, ...current]);
      this.before.set({ createdAt: last.createdAt, id: last.id });
    }
  }
}
