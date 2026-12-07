import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, computed, inject, resource, signal } from '@angular/core';
import { FormField, form, pattern, required, submit } from '@angular/forms/signals';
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
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { formatDate, formatNumber, fromLocalInput, platformName, toLocalInput } from '../core/format';
import { Campaign, CampaignInput } from '../core/models';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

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
  imports: [FormField, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput, ZToggle],
  template: `
    <z-dialog [title]="data ? 'Kampagne bearbeiten' : 'Kampagne anlegen'">
      <div class="app-form">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{ error() }}</z-alert>
        }
        <z-field label="Name" for="camp-name" [error]="err(f.name())">
          <input zInput id="camp-name" [formField]="f.name" (blur)="suggestSlug()" />
        </z-field>
        <z-field label="Slug" for="camp-slug" hint="Wird als utm_campaign verwendet." [error]="err(f.slug())">
          <input zInput mono id="camp-slug" [formField]="f.slug" />
        </z-field>
        <z-field label="Beschreibung" for="camp-desc">
          <textarea zInput id="camp-desc" rows="3" [formField]="f.description"></textarea>
        </z-field>
        <div class="app-row">
          <z-field label="Beginn" for="camp-start">
            <input zInput mono id="camp-start" type="datetime-local" [formField]="f.startsAt" />
          </z-field>
          <z-field label="Ende" for="camp-end">
            <input zInput mono id="camp-end" type="datetime-local" [formField]="f.endsAt" />
          </z-field>
        </div>
        <div class="app-row">
          <z-toggle [formField]="f.active" ariaLabel="Aktiv" />
          <span>Aktiv</span>
        </div>
      </div>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" (click)="ref.close()">Abbrechen</button>
        <button zBtn="primary" type="button" [loading]="busy()" (click)="save()">Speichern</button>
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
    pattern(p.slug, /^[a-z0-9]+(-[a-z0-9]+)*$/, {
      message: 'Nur Kleinbuchstaben, Ziffern und Bindestriche.',
    });
  });

  protected suggestSlug(): void {
    if (!this.model().slug) {
      this.model.update((m) => ({ ...m, slug: slugify(m.name) }));
    }
  }

  protected async save(): Promise<void> {
    await submit(this.f, async () => {
      const m = this.model();
      const body: CampaignInput = {
        name: m.name,
        slug: m.slug,
        description: m.description,
        startsAt: fromLocalInput(m.startsAt) || undefined,
        endsAt: fromLocalInput(m.endsAt) || undefined,
        active: m.active,
      };
      this.busy.set(true);
      this.error.set('');
      try {
        this.ref.close(this.data ? await this.api.updateCampaign(this.data.id, body) : await this.api.createCampaign(body));
      } catch (e) {
        this.error.set(errorMessage(e));
      } finally {
        this.busy.set(false);
      }
    });
  }
}

/** Campaigns: list, create, report per platform (metric + table until zenit-ui has charts). */
@Component({
  selector: 'app-campaigns-page',
  imports: [
    LoadError,
    Loading,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZMetric,
    ZMetrics,
    ZNum,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header title="Kampagnen" sub="Der Slug einer Kampagne ist der Wert von utm_campaign.">
      @if (canEdit()) {
        <button zBtn="primary" type="button" (click)="edit(null)">Kampagne anlegen</button>
      }
    </z-page-header>
    @if (campaigns.error()) {
      <app-load-error [error]="campaigns.error()" (retry)="campaigns.reload()" />
    } @else if (campaigns.isLoading() && !campaigns.hasValue()) {
      <app-loading label="Kampagnen werden geladen" />
    } @else {
      <z-panel title="Alle Kampagnen" headingLevel="2" flush>
        @if ((campaigns.value() ?? []).length === 0) {
          <z-empty-state title="Noch keine Kampagne">
            Kampagnen bündeln Posts und machen Klicks auswertbar.
            @if (canEdit()) {
              <button zEmptyAction zBtn="secondary" type="button" (click)="edit(null)">Kampagne anlegen</button>
            }
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Kampagnen">
            <table zTable>
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Slug</th>
                  <th>Zeitraum</th>
                  <th>Status</th>
                  <th><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (c of campaigns.value(); track c.id) {
                  <tr>
                    <td>{{ c.name }}</td>
                    <td class="z-mono">{{ c.slug }}</td>
                    <td class="z-mono">{{ day(c.startsAt) }} bis {{ day(c.endsAt) }}</td>
                    <td>
                      <z-badge [status]="c.active ? 'success' : 'neutral'" dot>{{ c.active ? 'Aktiv' : 'Beendet' }}</z-badge>
                    </td>
                    <td>
                      <div class="app-actions">
                        <button zBtn="secondary" size="sm" type="button" (click)="selected.set(c)">Auswertung</button>
                        @if (canEdit()) {
                          <button zBtn="ghost" size="sm" type="button" (click)="edit(c)">Bearbeiten</button>
                          <button zBtn="ghost" size="sm" type="button" (click)="remove(c)">Löschen</button>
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
        <z-panel [title]="'Auswertung: ' + c.name" headingLevel="2" flush>
          <button zPanelActions zBtn="ghost" size="sm" type="button" (click)="selected.set(null)">Schließen</button>
          @if (report.error()) {
            <app-load-error [error]="report.error()" (retry)="report.reload()" />
          } @else if (report.isLoading()) {
            <app-loading label="Auswertung wird geladen" />
          } @else if (report.value(); as r) {
            <z-metrics>
              <z-metric label="Posts" [value]="num(totals().posts)" />
              <z-metric label="Impressionen" [value]="num(totals().impressions)" />
              <z-metric label="Klicks" [value]="num(totals().clicks)" />
              <z-metric label="Interaktionen" [value]="num(totals().likes + totals().shares + totals().comments)" sub="Likes, Shares, Kommentare" />
            </z-metrics>
            @if (r.byPlatform.length === 0) {
              <z-empty-state title="Noch keine Kennzahlen">Kennzahlen erscheinen, sobald Posts veröffentlicht sind.</z-empty-state>
            } @else {
              <z-table-container ariaLabel="Kennzahlen pro Plattform">
                <table zTable>
                  <thead>
                    <tr>
                      <th>Plattform</th>
                      <th zNum>Posts</th>
                      <th zNum>Impressionen</th>
                      <th zNum>Klicks</th>
                      <th zNum>Likes</th>
                      <th zNum>Shares</th>
                      <th zNum>Kommentare</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (p of r.byPlatform; track p.platform) {
                      <tr>
                        <td>{{ platformLabel(p.platform) }}</td>
                        <td class="z-mono" zNum>{{ num(p.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(p.impressions) }}</td>
                        <td class="z-mono" zNum>{{ num(p.clicks) }}</td>
                        <td class="z-mono" zNum>{{ num(p.likes) }}</td>
                        <td class="z-mono" zNum>{{ num(p.shares) }}</td>
                        <td class="z-mono" zNum>{{ num(p.comments) }}</td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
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
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  protected readonly campaigns = resource({ loader: ({ abortSignal }) => this.api.campaigns(abortSignal) });
  protected readonly report = resource({
    params: () => this.selected()?.id,
    loader: ({ params, abortSignal }) => this.api.campaignReport(params, abortSignal),
  });
  protected readonly totals = computed(() => {
    const sum = { posts: 0, impressions: 0, clicks: 0, likes: 0, shares: 0, comments: 0 };
    for (const p of this.report.value()?.byPlatform ?? []) {
      sum.posts += p.posts;
      sum.impressions += p.impressions;
      sum.clicks += p.clicks;
      sum.likes += p.likes;
      sum.shares += p.shares;
      sum.comments += p.comments;
    }
    return sum;
  });

  protected readonly num = formatNumber;
  protected readonly day = formatDate;
  protected readonly platformLabel = platformName;

  protected edit(campaign: Campaign | null): void {
    this.dialog
      .open<Campaign, Campaign | null, CampaignDialog>(CampaignDialog, { data: campaign })
      .closed.subscribe((saved) => {
        if (saved) {
          this.toast.success(`Kampagne ${saved.name} gespeichert`);
          this.campaigns.reload();
        }
      });
  }

  protected remove(campaign: Campaign): void {
    this.dialog
      .confirm({
        title: `Kampagne ${campaign.name} löschen?`,
        body: 'Posts behalten ihre Links, verlieren aber die Zuordnung zur Kampagne.',
        confirmLabel: 'Kampagne löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          await this.api.deleteCampaign(campaign.id);
          if (this.selected()?.id === campaign.id) {
            this.selected.set(null);
          }
          this.toast.success(`Kampagne ${campaign.name} gelöscht`);
          this.campaigns.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
