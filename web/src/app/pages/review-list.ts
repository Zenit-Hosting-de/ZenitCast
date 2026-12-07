import { Component, inject, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import {
  ZBadge,
  ZEmptyState,
  ZField,
  ZPageHeader,
  ZPanel,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZTable,
  ZTableContainer,
} from 'zenit-ui';
import { Api } from '../core/api';
import { DRAFT_STATUS, formatDateTime, platformName, statusOf } from '../core/format';
import { DraftStatus } from '../core/models';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

/** Review: drafts by status. */
@Component({
  selector: 'app-review-list-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    ZBadge,
    ZEmptyState,
    ZField,
    ZPageHeader,
    ZPanel,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header title="Freigabe" sub="Entwürfe prüfen, bearbeiten, freigeben und einplanen." />
    <div class="app-row">
      <z-segment [options]="filters" [(value)]="status" ariaLabel="Status der Entwürfe" />
      <z-field label="Plattform" for="review-platform">
        <z-select size="sm">
          <select
            id="review-platform"
            [value]="platform()"
            (change)="platform.set($any($event.target).value)"
          >
            <option value="">Alle Plattformen</option>
            @for (p of platforms.hasValue() ? platforms.value() : []; track p.id) {
              <option [value]="p.id">{{ p.displayName }}</option>
            }
          </select>
        </z-select>
      </z-field>
    </div>
    @if (platforms.error()) {
      <app-load-error
        title="Die Plattformen sind nicht geladen"
        [error]="platforms.error()"
        (retry)="platforms.reload()"
      />
    }
    @if (drafts.error()) {
      <app-load-error [error]="drafts.error()" (retry)="drafts.reload()" />
    } @else if (drafts.isLoading() && !drafts.hasValue()) {
      <app-loading label="Entwürfe werden geladen" />
    } @else {
      <z-panel title="Entwürfe" headingLevel="2" flush>
        @if ((drafts.value() ?? []).length === 0) {
          <z-empty-state title="Keine Entwürfe mit diesem Status">
            Nimm auf der Seite Ideen eine Idee an, damit Entwürfe entstehen.
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Entwürfe">
            <table zTable>
              <thead>
                <tr>
                  <th>Idee</th>
                  <th>Plattform</th>
                  <th>Variante</th>
                  <th>Status</th>
                  <th>Hinweise</th>
                  <th>Geändert</th>
                </tr>
              </thead>
              <tbody>
                @for (d of drafts.value(); track d.id) {
                  <tr>
                    <td>
                      <a [routerLink]="['/review', d.id]">{{ d.idea.title || '(ohne Titel)' }}</a>
                      <div class="z-muted">{{ excerpt(d.text) }}</div>
                    </td>
                    <td>{{ platformLabel(d.platform) }}</td>
                    <td class="z-mono">{{ d.variantNo }} · {{ d.adapter }}</td>
                    <td>
                      <z-badge [status]="statusLabel(d.status).badge" dot>{{
                        statusLabel(d.status).label
                      }}</z-badge>
                    </td>
                    <td>
                      @if (d.warnings.length) {
                        <z-badge status="warning"
                          >{{ d.warnings.length }}
                          {{ d.warnings.length === 1 ? 'Hinweis' : 'Hinweise' }}</z-badge
                        >
                      } @else {
                        <span class="z-subtle">keine</span>
                      }
                    </td>
                    <td class="z-mono">{{ date(d.updatedAt) }}</td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
      </z-panel>
    }
  `,
})
export class ReviewListPage {
  private readonly api = inject(Api);

  protected readonly filters: ZSegmentOption[] = [
    { value: 'IN_REVIEW', label: 'In Prüfung' },
    { value: 'DRAFT', label: 'Entwurf' },
    { value: 'APPROVED', label: 'Freigegeben' },
    { value: 'SCHEDULED', label: 'Geplant' },
    { value: 'REJECTED', label: 'Abgelehnt' },
    { value: 'FAILED', label: 'Fehlgeschlagen' },
  ];
  protected readonly status = signal<string>('IN_REVIEW');
  protected readonly platform = signal('');

  protected readonly platforms = resource({
    loader: ({ abortSignal }) => this.api.platforms(abortSignal),
  });
  protected readonly drafts = resource({
    params: () => ({
      status: this.status() as DraftStatus,
      platform: this.platform() || undefined,
    }),
    loader: ({ params, abortSignal }) => this.api.drafts({ ...params, limit: 200 }, abortSignal),
  });

  protected readonly date = formatDateTime;
  protected readonly platformLabel = platformName;
  protected statusLabel(s: string) {
    return statusOf(DRAFT_STATUS, s);
  }
  protected excerpt(text: string): string {
    return text.length > 100 ? text.slice(0, 100) + '…' : text;
  }
}
