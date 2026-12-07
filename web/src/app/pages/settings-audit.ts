import { Component, computed, inject, resource, signal } from '@angular/core';
import { ZButton, ZEmptyState, ZPanel, ZTable, ZTableContainer } from 'zenit-ui';
import { Api } from '../core/api';
import { formatDateTime } from '../core/format';
import { AuditEntry } from '../core/models';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

const PAGE = 50;

/** Audit log with "load older". */
@Component({
  selector: 'app-settings-audit',
  imports: [LoadError, Loading, ZButton, ZEmptyState, ZPanel, ZTable, ZTableContainer],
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
        <z-table-container ariaLabel="Audit-Log">
          <table zTable>
            <thead>
              <tr>
                <th>Zeit</th>
                <th>Person</th>
                <th>Aktion</th>
                <th>Ziel</th>
              </tr>
            </thead>
            <tbody>
              @for (e of entries(); track e.id) {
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
        @if ((page.value() ?? []).length === pageSize) {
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
  protected readonly page = resource({
    params: () => ({ before: this.before() }),
    loader: ({ params, abortSignal }) => this.api.audit(PAGE, params.before, abortSignal),
  });
  protected readonly entries = computed(() => [...this.earlier(), ...(this.page.value() ?? [])]);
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
