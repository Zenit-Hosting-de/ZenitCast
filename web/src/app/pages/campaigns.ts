import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, computed, inject, resource, signal } from '@angular/core';
import { FormField, form, pattern, required, submit, validate } from '@angular/forms/signals';
import { RouterLink } from '@angular/router';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZInput,
  ZMetric,
  ZMetrics,
  ZNum,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { formatNumber, fromLocalInput, platformName, toLocalInput } from '../core/format';
import {
  Campaign,
  CampaignInput,
  CampaignReport,
  PlatformReport,
  ReportMetrics,
} from '../core/models';
import { Session } from '../core/session';
import { DatePreview } from '../shared/date-preview';
import { fieldError } from '../shared/forms';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import {
  campaignPeriod,
  campaignPhase,
  excerpt,
  formatPercent,
  postInteractions,
  reportTotals,
  safeExternalUrl,
  share,
  sortPosts,
} from '../shared/report';
import { Time } from '../shared/time';

function safeNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '–';
  }
  return formatNumber(value);
}

function safePercent(part: number | null | undefined, total: number | null | undefined): string {
  if (
    part === null ||
    part === undefined ||
    total === null ||
    total === undefined ||
    !Number.isFinite(part) ||
    !Number.isFinite(total) ||
    total <= 0
  ) {
    return '–';
  }
  return formatPercent(part, total);
}

function finiteOrZero(value: number | null | undefined): number {
  return value !== null && value !== undefined && Number.isFinite(value) ? value : 0;
}

function sanitizePlatformRow(row: PlatformReport): PlatformReport {
  return {
    ...row,
    posts: finiteOrZero(row.posts),
    impressions: finiteOrZero(row.impressions),
    clicks: finiteOrZero(row.clicks),
    likes: finiteOrZero(row.likes),
    shares: finiteOrZero(row.shares),
    comments: finiteOrZero(row.comments),
  };
}

function safeInteractions(m: ReportMetrics | undefined): number | null {
  const val = postInteractions(m);
  return val !== null && Number.isFinite(val) ? val : null;
}

type CampaignPhaseFilter = 'all' | 'running' | 'planned' | 'paused' | 'ended';

const CSV_FORMULA_PREFIX = /^\s*[=+\-@|]|^\s*[\t\r\n]/;

/** Share of `part` in `total` clamped to 0…100; returns 0 for 0, null, NaN or Infinity. */
function safeShareValue(part: number | null | undefined, total: number | null | undefined): number {
  if (
    part === null ||
    part === undefined ||
    total === null ||
    total === undefined ||
    !Number.isFinite(part) ||
    !Number.isFinite(total) ||
    total <= 0
  ) {
    return 0;
  }
  return share(part, total) ?? 0;
}

function shareCsv(part: number | null | undefined, total: number | null | undefined): string {
  if (
    part === null ||
    part === undefined ||
    total === null ||
    total === undefined ||
    !Number.isFinite(part) ||
    !Number.isFinite(total) ||
    total <= 0
  ) {
    return '';
  }
  const value = share(part, total);
  return value === null ? '' : String(value);
}

/**
 * Formats one cell according to RFC-4180 and neutralizes spreadsheet formula
 * injection by prefixing values starting with =, +, -, @, tab or CR with `'`.
 */
export function csvCell(value: unknown): string {
  const raw =
    value === null || value === undefined
      ? ''
      : typeof value === 'number'
        ? Number.isFinite(value)
          ? String(value)
          : ''
        : String(value);
  const neutralized = CSV_FORMULA_PREFIX.test(raw) ? `'${raw}` : raw;
  return `"${neutralized.replace(/"/g, '""')}"`;
}

function safeCsvFilename(slug: string | null | undefined): string {
  const cleaned = slugify(slug ?? '') || 'kampagne';
  return `kampagne-${cleaned}-bericht.csv`;
}

/** Builds a UTF-8 BOM, RFC-4180 quoted, formula-safe CSV for a campaign report. */
export function buildCampaignReportCsv(campaign: Campaign, report: CampaignReport): string {
  const platformRows = (report.byPlatform ?? []).map(sanitizePlatformRow);
  const totals = reportTotals(platformRows);
  const header = [
    'Bereich',
    'Kampagne',
    'Plattform',
    'Posts',
    'Impressionen',
    'Anteil %',
    'Klicks',
    'Klickrate %',
    'Likes',
    'Shares',
    'Kommentare',
    'Interaktionen',
    'Veröffentlicht',
    'Post',
    'Link',
  ];
  const lines: string[] = [header.map(csvCell).join(',')];

  for (const p of platformRows) {
    const likes = finiteOrZero(p.likes);
    const shares = finiteOrZero(p.shares);
    const comments = finiteOrZero(p.comments);
    lines.push(
      [
        'Plattform',
        campaign.name,
        platformName(p.platform),
        finiteOrZero(p.posts),
        finiteOrZero(p.impressions),
        shareCsv(p.impressions, totals.impressions),
        finiteOrZero(p.clicks),
        shareCsv(p.clicks, p.impressions),
        likes,
        shares,
        comments,
        likes + shares + comments,
        '',
        '',
        '',
      ]
        .map(csvCell)
        .join(','),
    );
  }

  for (const post of sortPosts(report.posts ?? [])) {
    lines.push(
      [
        'Post',
        campaign.name,
        platformName(post.publication.platform),
        '',
        post.metrics?.impressions,
        '',
        post.metrics?.clicks,
        '',
        post.metrics?.likes,
        post.metrics?.shares,
        post.metrics?.comments,
        safeInteractions(post.metrics),
        post.publication.publishedAt ?? '',
        post.draftText ?? '',
        safeExternalUrl(post.publication.externalUrl) ?? '',
      ]
        .map(csvCell)
        .join(','),
    );
  }

  return `\uFEFF${lines.join('\r\n')}`;
}

/** Slug for utm_campaign: lower case, digits and hyphens. */
export function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/ä/g, 'ae')
    .replace(/ö/g, 'oe')
    .replace(/ü/g, 'ue')
    .replace(/ß/g, 'ss')
    .normalize('NFKD')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
}

/** Create or edit a campaign. */
@Component({
  selector: 'app-campaign-dialog',
  imports: [
    DatePreview,
    FormField,
    ZAlert,
    ZButton,
    ZDialogActions,
    ZDialogLayout,
    ZField,
    ZInput,
    ZToggle,
  ],
  styles: [
    `
      .campaigns-toggle-row {
        display: inline-flex;
        align-items: center;
        gap: var(--space-2);
      }
    `,
  ],
  template: `
    <z-dialog [title]="data ? 'Kampagne bearbeiten' : 'Kampagne anlegen'">
      <form id="camp-form" class="app-form" novalidate (submit)="$event.preventDefault(); save()">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{
            error()
          }}</z-alert>
        }
        <z-field label="Name" for="camp-name" [error]="err(f.name())">
          <input zInput id="camp-name" [formField]="f.name" (blur)="suggestSlug()" />
        </z-field>
        <z-field
          label="Slug"
          for="camp-slug"
          hint="Wird als utm_campaign verwendet. Sobald Entwürfe mit Link erstellt sind, lässt er sich nicht mehr ändern."
          [error]="err(f.slug())"
        >
          <input zInput mono id="camp-slug" [formField]="f.slug" />
        </z-field>
        <z-field label="Beschreibung" for="camp-desc">
          <textarea zInput id="camp-desc" rows="3" [formField]="f.description"></textarea>
        </z-field>
        <div class="app-row">
          <z-field label="Beginn" for="camp-start">
            <input
              zInput
              mono
              id="camp-start"
              type="datetime-local"
              aria-describedby="camp-start-preview"
              [formField]="f.startsAt"
            />
            <app-date-preview id="camp-start-preview" [value]="model().startsAt" />
          </z-field>
          <z-field label="Ende" for="camp-end" [error]="err(f.endsAt())">
            <input
              zInput
              mono
              id="camp-end"
              type="datetime-local"
              aria-describedby="camp-end-preview"
              [formField]="f.endsAt"
            />
            <app-date-preview id="camp-end-preview" [value]="model().endsAt" />
          </z-field>
        </div>
        <div class="campaigns-toggle-row">
          <z-toggle [formField]="f.active" ariaLabelledby="camp-active-label" />
          <span id="camp-active-label">Aktiv</span>
        </div>
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="camp-form" [loading]="busy()">Speichern</button>
      </ng-container>
    </z-dialog>
  `,
})
export class CampaignDialog {
  protected readonly data = inject<Campaign | null>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<Campaign>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly err = fieldError;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly model = signal({
    name: this.data?.name ?? '',
    slug: this.data?.slug ?? '',
    description: this.data?.description ?? '',
    startsAt: toLocalInput(this.data?.startsAt),
    endsAt: toLocalInput(this.data?.endsAt),
    active: this.data?.active ?? true,
  });
  protected readonly f = form(this.model, (p) => {
    required(p.name, { message: 'Gib der Kampagne einen Namen.' });
    required(p.slug, { message: 'Gib einen Slug ein.' });
    // Same rule as the server (slugRe in internal/web/handlers_accounts.go).
    pattern(p.slug, /^[a-z0-9][a-z0-9_-]{0,63}$/, {
      message: 'Nur Kleinbuchstaben, Ziffern, - und _ (höchstens 64 Zeichen).',
    });
    validate(p.endsAt, ({ value, valueOf }) => {
      const end = fromLocalInput(value());
      const start = fromLocalInput(valueOf(p.startsAt));
      if (start && end && new Date(end).getTime() < new Date(start).getTime()) {
        return { kind: 'range', message: 'Das Ende darf nicht vor dem Beginn liegen.' };
      }
      return undefined;
    });
  });

  protected suggestSlug(): void {
    if (!this.model().slug) {
      this.model.update((m) => ({ ...m, slug: slugify(m.name) }));
    }
  }

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    await submit(this.f, async () => {
      const m = this.model();
      const body: CampaignInput = {
        name: m.name,
        slug: m.slug,
        description: m.description,
        startsAt: fromLocalInput(m.startsAt) || null,
        endsAt: fromLocalInput(m.endsAt) || null,
        active: m.active,
      };
      this.busy.set(true);
      this.ref.disableClose = true;
      this.error.set('');
      try {
        this.ref.close(
          this.data
            ? await this.api.updateCampaign(this.data.id, body)
            : await this.api.createCampaign(body),
        );
      } catch (e) {
        this.error.set(errorMessage(e));
      } finally {
        this.busy.set(false);
        this.ref.disableClose = false;
      }
    });
  }
}

/** Posts per page of the campaign report. */
export const REPORT_PAGE = 50;

/** Page size used when paginating the full campaign CSV export (matches store.MaxReportPosts). */
export const REPORT_EXPORT_PAGE = 200;

/** Campaigns: list, create, report per platform (metric + table until zenit-ui has charts). */
@Component({
  selector: 'app-campaigns-page',
  imports: [
    LoadError,
    Loading,
    RouterLink,
    Time,
    ZAlert,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZField,
    ZInput,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  styles: [
    `
      .campaigns-filters {
        display: flex;
        flex-wrap: wrap;
        align-items: flex-end;
        gap: var(--space-3);
      }

      .campaigns-search {
        flex: 1 1 24ch;
        min-inline-size: 0;
      }

      .campaigns-phase-filter {
        display: grid;
        gap: var(--space-1);
        flex: 0 0 auto;
      }

      .campaigns-filter-label {
        color: var(--text-muted);
      }

      .campaigns-status-filter {
        flex: 0 1 22ch;
        min-inline-size: 16ch;
      }

      .campaigns-filter-status {
        margin: 0;
        color: var(--text-muted);
      }

      .campaigns-share {
        display: grid;
        justify-items: end;
        gap: var(--space-1);
        min-inline-size: 9ch;
      }

      .campaigns-share__track {
        inline-size: 100%;
        min-inline-size: 7ch;
        block-size: var(--space-1);
        border-radius: var(--radius-full);
        background: var(--surface-hover);
        overflow: hidden;
      }

      .campaigns-share__fill {
        block-size: 100%;
        border-radius: var(--radius-full);
        background: var(--accent);
      }

      .campaigns-name {
        white-space: normal;
        min-inline-size: 16ch;
        overflow-wrap: anywhere;
      }

      .campaigns-period {
        white-space: nowrap;
      }

      .campaigns-col-sub {
        display: block;
        font-weight: 400;
        color: var(--text-muted);
      }

      .campaigns-platform-note {
        margin-block-start: var(--space-1);
        color: var(--text-muted);
        white-space: normal;
      }

      .campaigns-alerts {
        display: grid;
        gap: var(--space-3);
      }

      .campaigns-post-snippet {
        white-space: normal;
        min-inline-size: 20ch;
        max-inline-size: 44ch;
        overflow-wrap: anywhere;
      }

      .campaigns-pagination {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        justify-content: space-between;
        gap: var(--space-3);
        padding: var(--space-3) var(--space-4);
        border-block-start: thin solid var(--border);
      }

      @media (width >= 40rem) {
        .campaigns-status-filter {
          display: none;
        }
      }

      @media (width < 40rem) {
        .campaigns-phase-filter {
          display: none;
        }

        .campaigns-search,
        .campaigns-status-filter {
          flex-basis: 100%;
          inline-size: 100%;
        }
      }
    `,
  ],
  template: `
    <z-page-header title="Kampagnen" sub="Der Slug einer Kampagne ist der Wert von utm_campaign.">
      <button
        zBtn="ghost"
        type="button"
        [loading]="campaigns.isLoading()"
        [disabled]="campaigns.isLoading()"
        (click)="refresh()"
      >
        Aktualisieren
      </button>
      @if (canEdit()) {
        <button zBtn="primary" type="button" (click)="edit(null)">Kampagne anlegen</button>
      }
    </z-page-header>
    @if (campaigns.error()) {
      <app-load-error [error]="campaigns.error()" (retry)="campaigns.reload()" />
    } @else if (campaigns.isLoading() && !campaigns.hasValue()) {
      <app-loading label="Kampagnen werden geladen" />
    } @else {
      @if (allCampaigns().length > 0) {
        <div class="campaigns-filters" role="group" aria-label="Kampagnen filtern">
          <z-field label="Suche" for="campaigns-search" class="campaigns-search">
            <input
              zInput
              id="campaigns-search"
              type="search"
              [value]="query()"
              (input)="query.set($any($event.target).value)"
              placeholder="Name oder Slug suchen"
            />
          </z-field>
          <div class="campaigns-phase-filter">
            <span class="caption campaigns-filter-label" aria-hidden="true">Kampagnen-Phase</span>
            <z-segment
              [options]="quickPhaseOptions"
              [value]="phaseFilter()"
              (valueChange)="setPhaseFilter($event)"
              ariaLabel="Kampagnen-Phase"
            />
          </div>
          <z-field label="Status" for="campaigns-status" class="campaigns-status-filter">
            <z-select size="sm">
              <select
                id="campaigns-status"
                [value]="phaseFilter()"
                (change)="setPhaseFilter($any($event.target).value)"
              >
                <option value="all">Alle Status</option>
                <option value="running">Läuft</option>
                <option value="planned">Geplant</option>
                <option value="paused">Pausiert</option>
                <option value="ended">Beendet</option>
              </select>
            </z-select>
          </z-field>
          @if (hasFilters()) {
            <button zBtn="ghost" size="sm" type="button" (click)="resetFilters()">
              Filter zurücksetzen
            </button>
          }
        </div>
        <p class="app-text campaigns-filter-status" role="status" aria-live="polite">
          {{ filterSummary() }}
        </p>
      }
      <z-panel title="Alle Kampagnen" headingLevel="2" flush>
        @if (allCampaigns().length === 0) {
          <z-empty-state title="Noch keine Kampagne">
            Kampagnen bündeln Posts und machen Klicks auswertbar.
            @if (canEdit()) {
              <button zEmptyAction zBtn="secondary" type="button" (click)="edit(null)">
                Kampagne anlegen
              </button>
            }
          </z-empty-state>
        } @else if (filteredCampaigns().length === 0) {
          <z-empty-state title="Keine Kampagne passt zum Filter">
            Passe Suchbegriff oder Statusfilter an, um Kampagnen anzuzeigen.
            <button zEmptyAction zBtn="secondary" type="button" (click)="resetFilters()">
              Filter zurücksetzen
            </button>
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Kampagnen">
            <table zTable>
              <caption class="z-visually-hidden">
                Alle Kampagnen
              </caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Slug</th>
                  <th scope="col">Zeitraum</th>
                  <th scope="col">Status</th>
                  <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (c of filteredCampaigns(); track c.id) {
                  <tr>
                    <th scope="row" class="campaigns-name">{{ c.name }}</th>
                    <td class="z-mono">{{ c.slug }}</td>
                    <td class="z-mono campaigns-period">{{ period(c) }}</td>
                    <td>
                      <z-badge [status]="phase(c).badge" dot>{{ phase(c).label }}</z-badge>
                    </td>
                    <td>
                      <div class="app-actions">
                        <button
                          zBtn="secondary"
                          size="sm"
                          type="button"
                          [attr.aria-pressed]="selected()?.id === c.id"
                          (click)="select(c)"
                        >
                          Auswertung<span class="z-visually-hidden"> für {{ c.name }}</span>
                        </button>
                        @if (canEdit()) {
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [disabled]="deletingId() === c.id"
                            (click)="edit(c)"
                          >
                            Bearbeiten<span class="z-visually-hidden"> {{ c.name }}</span>
                          </button>
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [loading]="deletingId() === c.id"
                            [disabled]="deletingId() !== null"
                            (click)="remove(c)"
                          >
                            Löschen<span class="z-visually-hidden"> {{ c.name }}</span>
                          </button>
                        }
                      </div>
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
      </z-panel>

      @if (selected(); as c) {
        <z-panel
          [title]="'Auswertung: ' + c.name"
          headingLevel="2"
          flush
          [attr.aria-busy]="report.isLoading()"
        >
          <div zPanelActions class="app-actions">
            <button
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="exportingCsv()"
              [disabled]="!canExportReport()"
              (click)="exportCsv()"
            >
              Bericht als CSV
            </button>
            <button zBtn="ghost" size="sm" type="button" (click)="closeReport()">Schließen</button>
          </div>
          <span class="z-visually-hidden" role="status" aria-live="polite">{{
            exportStatus()
          }}</span>
          @if (exportWarning()) {
            <div class="app-panel-inset">
              <z-alert role="alert" status="warning" icon="warning" title="CSV-Export unvollständig">
                {{ exportWarning() }}
              </z-alert>
            </div>
          }
          @if (report.error()) {
            <app-load-error
              [error]="report.error()"
              title="Die Auswertung ist nicht geladen"
              (retry)="report.reload()"
            />
          } @else if (report.isLoading() && !report.hasValue()) {
            <app-loading label="Auswertung wird geladen" />
          } @else if (report.value(); as r) {
            <z-metrics>
              <z-metric label="Posts" [value]="num(totals().posts)" sub="veröffentlicht" />
              <z-metric label="Impressionen" [value]="num(totals().impressions)" />
              <z-metric
                label="Klicks"
                [value]="num(totals().clicks)"
                [sub]="'Klickrate ' + percent(totals().clicks, totals().impressions)"
              />
              <z-metric
                label="Interaktionen"
                [value]="num(totals().interactions)"
                sub="Likes / Reaktionen, Shares, Kommentare / Threads"
              />
            </z-metrics>
            @if (r.byPlatform.length === 0) {
              <z-empty-state title="Noch keine Kennzahlen">
                Kennzahlen erscheinen, sobald Posts dieser Kampagne veröffentlicht sind. ZenitCast
                ruft sie 1 Stunde, 24 Stunden und 7 Tage nach der Veröffentlichung ab. Bei Discord
                werden Kennzahlen nur über Bot-Konten erfasst (Webhooks liefern keine Messwerte).
              </z-empty-state>
            } @else {
              <z-table-container ariaLabel="Kennzahlen pro Plattform">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Kennzahlen der Kampagne
                    {{
                      c.name
                    }}
                    pro Plattform
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Plattform</th>
                      <th scope="col" zNum>Posts</th>
                      <th scope="col" zNum>Impressionen</th>
                      <th scope="col" zNum>Anteil</th>
                      <th scope="col" zNum>Klicks</th>
                      <th scope="col" zNum>Klickrate</th>
                      <th scope="col" zNum>
                        Likes
                        <span class="campaigns-col-sub caption">/ Reaktionen</span>
                      </th>
                      <th scope="col" zNum>Shares</th>
                      <th scope="col" zNum>
                        Kommentare
                        <span class="campaigns-col-sub caption">/ Threads</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (p of r.byPlatform; track p.platform) {
                      <tr>
                        <th scope="row">
                          {{ platformLabel(p.platform) }}
                          @if (p.platform === 'discord') {
                            <div class="caption campaigns-platform-note">
                              Reaktionen &amp; Threads
                            </div>
                          }
                        </th>
                        <td class="z-mono" zNum>{{ num(p.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(p.impressions) }}</td>
                        <td class="z-mono" zNum>
                          <div class="campaigns-share">
                            <span>{{ percent(p.impressions, totals().impressions) }}</span>
                            <div
                              class="campaigns-share__track"
                              role="progressbar"
                              [attr.aria-label]="'Impressionen-Anteil ' + platformLabel(p.platform)"
                              aria-valuemin="0"
                              aria-valuemax="100"
                              [attr.aria-valuenow]="shareValue(p.impressions, totals().impressions)"
                              [attr.aria-valuetext]="percent(p.impressions, totals().impressions)"
                            >
                              <div
                                class="campaigns-share__fill"
                                [style.width.%]="shareValue(p.impressions, totals().impressions)"
                              ></div>
                            </div>
                          </div>
                        </td>
                        <td class="z-mono" zNum>{{ num(p.clicks) }}</td>
                        <td class="z-mono" zNum>{{ percent(p.clicks, p.impressions) }}</td>
                        <td class="z-mono" zNum>{{ num(p.likes) }}</td>
                        <td class="z-mono" zNum>{{ num(p.shares) }}</td>
                        <td class="z-mono" zNum>{{ num(p.comments) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
              @if (hasDiscord() || mixedImpressions().length > 0) {
                <div class="app-panel-inset campaigns-alerts">
                  @if (hasDiscord()) {
                    <z-alert status="info" icon="info" title="Discord-Kennzahlen">
                      Bei Discord zählen Reaktionen als Likes und Thread-Nachrichten als Kommentare.
                      Impressionen, Klicks und Shares liefert Discord nicht; Kennzahlen werden nur
                      für Bot-Konten abgerufen (nicht für Webhooks).
                    </z-alert>
                  }
                  @if (mixedImpressions().length > 0) {
                    <z-alert status="info" icon="info" title="Aufrufe und Impressionen gemischt">
                      Meta zählt Aufrufe statt Impressionen. Bei
                      {{ mixedImpressions().join(', ') }} enthält die Summe beide Werte. Sie sind
                      nicht direkt vergleichbar.
                    </z-alert>
                  }
                </div>
              }
            }
            @if (posts().length === 0 && r.byPlatform.length > 0) {
              <z-empty-state title="Keine veröffentlichten Posts in dieser Ansicht">
                Für diese Seite der Kampagnenauswertung liegen keine veröffentlichten Posts vor.
                @if (r.offset > 0) {
                  <button
                    zEmptyAction
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    (click)="resetReportOffset()"
                  >
                    Zur ersten Seite
                  </button>
                }
              </z-empty-state>
            } @else if (posts().length > 0) {
              <z-table-container ariaLabel="Veröffentlichte Posts der Kampagne">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Veröffentlichte Posts der Kampagne
                    {{
                      c.name
                    }}
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Veröffentlicht</th>
                      <th scope="col">Plattform</th>
                      <th scope="col">Post</th>
                      <th scope="col" zNum>Impressionen</th>
                      <th scope="col" zNum>Klicks</th>
                      <th scope="col" zNum>Interaktionen</th>
                      <th scope="col">Kennzahlen</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (p of posts(); track p.publication.id) {
                      <tr>
                        <td><app-time [value]="p.publication.publishedAt" /></td>
                        <td>
                          @if (safeUrl(p.publication.externalUrl); as url) {
                            <a [href]="url" target="_blank" rel="noopener noreferrer">
                              {{ platformLabel(p.publication.platform) }}
                              <span class="z-visually-hidden">(öffnet den Post in neuem Tab)</span>
                            </a>
                          } @else {
                            {{ platformLabel(p.publication.platform) }}
                          }
                        </td>
                        <td class="campaigns-post-snippet">
                          <a
                            [routerLink]="['/review', p.publication.draftId]"
                            [attr.title]="p.ideaTitle || null"
                            >{{ short(p.draftText) }}</a
                          >
                        </td>
                        <td class="z-mono" zNum>{{ num(p.metrics?.impressions) }}</td>
                        <td class="z-mono" zNum>{{ num(p.metrics?.clicks) }}</td>
                        <td class="z-mono" zNum>{{ num(interactions(p.metrics)) }}</td>
                        <td>
                          @if (p.metrics) {
                            Stand <app-time [value]="p.metrics.fetchedAt" />
                          } @else {
                            <z-badge status="neutral" dot>Noch nicht abgerufen</z-badge>
                          }
                        </td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
              @if (r.totalPosts > r.posts.length) {
                <div class="campaigns-pagination">
                  <span class="app-text">
                    Posts {{ num(r.offset + 1) }} bis {{ num(r.offset + r.posts.length) }} von
                    {{ num(r.totalPosts) }}
                  </span>
                  <div class="app-actions">
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [disabled]="r.offset === 0 || report.isLoading()"
                      (click)="page(-1)"
                    >
                      Neuere Posts
                    </button>
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      [disabled]="r.offset + r.posts.length >= r.totalPosts || report.isLoading()"
                      (click)="page(1)"
                    >
                      Ältere Posts
                    </button>
                  </div>
                </div>
              }
            }
          }
        </z-panel>
      }
    }
  `,
})
export class CampaignsPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);

  protected readonly selected = signal<Campaign | null>(null);
  protected readonly deletingId = signal<string | null>(null);
  protected readonly query = signal('');
  protected readonly phaseFilter = signal<CampaignPhaseFilter>('all');
  protected readonly exportStatus = signal('');
  protected readonly exportWarning = signal('');
  protected readonly exportingCsv = signal(false);
  protected readonly quickPhaseOptions: readonly ZSegmentOption[] = [
    { value: 'all', label: 'Alle' },
    { value: 'running', label: 'Läuft' },
    { value: 'planned', label: 'Geplant' },
    { value: 'paused', label: 'Pausiert' },
    { value: 'ended', label: 'Beendet' },
  ];
  /** First post of the report page; the server returns REPORT_PAGE posts per page. */
  private readonly offset = signal(0);
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  protected readonly campaigns = resource({
    loader: ({ abortSignal }) => this.api.campaigns(abortSignal),
  });
  protected readonly allCampaigns = computed(() =>
    this.campaigns.hasValue() ? (this.campaigns.value() ?? []) : [],
  );
  protected readonly hasFilters = computed(
    () => this.query().trim() !== '' || this.phaseFilter() !== 'all',
  );
  protected readonly filteredCampaigns = computed(() => {
    const q = this.query().trim().toLowerCase();
    const status = this.phaseFilter();
    return this.allCampaigns().filter((c) => {
      if (q && !c.name.toLowerCase().includes(q) && !c.slug.toLowerCase().includes(q)) {
        return false;
      }
      if (status !== 'all') {
        const label = campaignPhase(c).label;
        const map: Record<Exclude<CampaignPhaseFilter, 'all'>, string> = {
          running: 'Läuft',
          planned: 'Geplant',
          paused: 'Pausiert',
          ended: 'Beendet',
        };
        if (label !== map[status]) {
          return false;
        }
      }
      return true;
    });
  });
  protected readonly filterSummary = computed(() => {
    const total = this.allCampaigns().length;
    const shown = this.filteredCampaigns().length;
    const noun = total === 1 ? 'Kampagne' : 'Kampagnen';
    return this.hasFilters()
      ? `${safeNumber(shown)} von ${safeNumber(total)} ${noun}`
      : `${safeNumber(total)} ${noun}`;
  });
  protected readonly report = resource({
    params: () => {
      const id = this.selected()?.id;
      return id ? { id, offset: this.offset() } : undefined;
    },
    loader: ({ params, abortSignal }) =>
      this.api.campaignReport(
        params.id,
        { offset: params.offset, limit: REPORT_PAGE },
        abortSignal,
      ),
  });
  private readonly reportValue = computed(() =>
    this.report.hasValue() ? this.report.value() : undefined,
  );
  protected readonly totals = computed(() =>
    reportTotals((this.reportValue()?.byPlatform ?? []).map(sanitizePlatformRow)),
  );
  protected readonly posts = computed(() => sortPosts(this.reportValue()?.posts ?? []));
  /** Platforms whose impression sum mixes Meta views and impressions. */
  protected readonly mixedImpressions = computed(() =>
    (this.reportValue()?.byPlatform ?? [])
      .filter((p) => (p.impressionMetrics?.length ?? 0) > 1)
      .map((p) => platformName(p.platform)),
  );
  protected readonly hasDiscord = computed(() =>
    (this.reportValue()?.byPlatform ?? []).some((p) => p.platform === 'discord'),
  );
  protected readonly canExportReport = computed(
    () =>
      Boolean(this.selected()) &&
      Boolean(this.reportValue()) &&
      !this.report.isLoading() &&
      !this.report.error() &&
      !this.exportingCsv(),
  );

  protected readonly safeUrl = safeExternalUrl;
  protected readonly shareValue = safeShareValue;

  protected readonly num = safeNumber;
  protected readonly period = campaignPeriod;
  protected readonly platformLabel = platformName;
  protected readonly percent = safePercent;
  protected readonly interactions = safeInteractions;
  protected readonly short = (text: string) => excerpt(text, 60);

  protected refresh(): void {
    this.campaigns.reload();
    if (this.selected()) {
      this.report.reload();
    }
  }

  protected setPhaseFilter(value: string): void {
    if (
      value === 'all' ||
      value === 'running' ||
      value === 'planned' ||
      value === 'paused' ||
      value === 'ended'
    ) {
      this.phaseFilter.set(value);
    }
  }

  protected resetFilters(): void {
    this.query.set('');
    this.phaseFilter.set('all');
  }

  protected select(c: Campaign): void {
    this.offset.set(0);
    this.exportStatus.set('');
    this.exportWarning.set('');
    this.selected.set(c);
  }

  protected closeReport(): void {
    this.exportStatus.set('');
    this.exportWarning.set('');
    this.selected.set(null);
  }

  protected async exportCsv(): Promise<void> {
    const c = this.selected();
    const r = this.reportValue();
    if (!c || !r || this.report.isLoading() || this.report.error() || this.exportingCsv()) {
      return;
    }
    this.exportWarning.set('');
    this.exportStatus.set('');

    const expectedTotal = finiteOrZero(r.totalPosts);
    const loadedOffset = finiteOrZero(r.offset);
    let exportReport: CampaignReport = r;
    let truncated = false;
    let warning = '';

    if (loadedOffset > 0 || r.posts.length < expectedTotal) {
      this.exportingCsv.set(true);
      const collected: CampaignReport['posts'] = [];
      let nextOffset = 0;
      let total = expectedTotal;
      try {
        while (collected.length < total || nextOffset === 0) {
          const pageReport = await this.api.campaignReport(c.id, {
            offset: nextOffset,
            limit: REPORT_EXPORT_PAGE,
          });
          total = Math.max(total, finiteOrZero(pageReport.totalPosts));
          const pagePosts = pageReport.posts ?? [];
          if (pagePosts.length === 0) {
            if (collected.length < total) {
              truncated = true;
              warning = `Es konnten nur ${safeNumber(collected.length)} von ${safeNumber(total)} Posts geladen werden.`;
            }
            break;
          }
          collected.push(...pagePosts);
          nextOffset += pagePosts.length;
          if (collected.length >= total) {
            break;
          }
        }
        exportReport = {
          ...r,
          posts: collected,
          totalPosts: total,
          offset: 0,
          limit: collected.length,
        };
      } catch (e) {
        truncated = true;
        const msg = errorMessage(e);
        if (collected.length > 0) {
          warning = `Nach ${safeNumber(collected.length)} von ${safeNumber(total)} Posts abgebrochen (${msg}). Der Export enthält nur die bereits geladenen Posts.`;
          exportReport = {
            ...r,
            posts: collected,
            totalPosts: total,
            offset: 0,
            limit: collected.length,
          };
        } else {
          warning = `Der vollständige Export ist fehlgeschlagen (${msg}). Es wurden nur die ${safeNumber(r.posts.length)} von ${safeNumber(expectedTotal)} Posts aus der aktuellen Ansicht exportiert.`;
          exportReport = r;
        }
      } finally {
        this.exportingCsv.set(false);
      }
      if (this.selected()?.id !== c.id) {
        return;
      }
    }

    const csv = buildCampaignReportCsv(c, exportReport);
    const blob = new Blob([csv], { type: 'text/csv;charset=utf-8;' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = safeCsvFilename(c.slug);
    try {
      document.body.appendChild(link);
      link.click();
    } finally {
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    }
    if (truncated) {
      this.exportWarning.set(warning);
      this.exportStatus.set(
        `Bericht für ${c.name} unvollständig als CSV exportiert (${exportReport.posts.length} von ${Math.max(expectedTotal, exportReport.totalPosts)} Posts).`,
      );
    } else {
      this.exportStatus.set(`Bericht für ${c.name} als CSV exportiert.`);
    }
  }

  protected resetReportOffset(): void {
    this.offset.set(0);
  }

  protected page(step: number): void {
    if (this.report.isLoading()) {
      return;
    }
    this.offset.update((o) => Math.max(0, o + step * REPORT_PAGE));
  }

  protected phase(c: Campaign) {
    return campaignPhase(c);
  }

  protected edit(campaign: Campaign | null): void {
    this.dialog
      .open<Campaign, Campaign | null, CampaignDialog>(CampaignDialog, { data: campaign })
      .closed.subscribe((saved) => {
        if (saved) {
          this.toast.success(`Kampagne ${saved.name} gespeichert`);
          if (this.selected()?.id === saved.id) {
            this.selected.set(saved);
          }
          this.campaigns.reload();
        }
      });
  }

  protected remove(campaign: Campaign): void {
    if (this.deletingId() !== null) {
      return;
    }
    this.dialog
      .confirm({
        title: `Kampagne ${campaign.name} löschen?`,
        body: 'Posts behalten ihre Links, verlieren aber die Zuordnung zur Kampagne.',
        confirmLabel: 'Kampagne löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.deletingId() !== null) {
          return;
        }
        this.deletingId.set(campaign.id);
        try {
          await this.api.deleteCampaign(campaign.id);
          if (this.selected()?.id === campaign.id) {
            this.selected.set(null);
          }
          this.toast.success(`Kampagne ${campaign.name} gelöscht`);
          this.campaigns.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        } finally {
          this.deletingId.set(null);
        }
      });
  }
}
