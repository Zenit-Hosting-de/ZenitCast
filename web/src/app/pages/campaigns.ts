import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, computed, inject, resource, signal } from '@angular/core';
import { FormField, form, pattern, required, submit } from '@angular/forms/signals';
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
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { ApiError, errorMessage } from '../core/api-client';
import { formatNumber, fromLocalInput, platformName, toLocalInput } from '../core/format';
import {
  Campaign,
  CampaignInput,
  CampaignSuggestion,
  CampaignTemplate,
} from '../core/models';
import { Session } from '../core/session';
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
  sortPosts,
} from '../shared/report';
import { Time } from '../shared/time';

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

/** Built-in fallback definitions for the 5 Zenit-Hosting campaign templates. */
export const FALLBACK_CAMPAIGN_TEMPLATES: CampaignTemplate[] = [
  {
    id: 'gameserver-launch',
    name: 'GameServer-Launch',
    slugPrefix: 'gameserver-launch',
    category: 'Launch',
    description: 'Neues GameServer-Produkt oder Spiel-Support ankündigen.',
    defaultDurationDays: 14,
    recommendedPlatforms: ['discord', 'mastodon', 'bluesky', 'x'],
    hashtags: ['GameServer', 'ZenitHosting', 'Gaming'],
    promptHints: 'Hebe Performance, DDoS-Schutz und sofortige Bereitstellung hervor.',
    matchTags: ['gameserver', 'launch', 'release'],
  },
  {
    id: 'promo-rabatt',
    name: 'Promo/Rabatt',
    slugPrefix: 'promo',
    category: 'Promo',
    description: 'Zeitlich begrenzte Rabattaktion oder Sonderangebot bewerben.',
    defaultDurationDays: 7,
    recommendedPlatforms: ['discord', 'mastodon', 'bluesky', 'x'],
    hashtags: ['Angebot', 'Rabatt', 'ZenitHosting'],
    promptHints: 'Nenne Rabattcode, Laufzeit und konkrete Ersparnis klar.',
    matchTags: ['promo', 'rabatt', 'discount', 'sale'],
  },
  {
    id: 'feature-release',
    name: 'Feature-Release',
    slugPrefix: 'feature',
    category: 'Produkt',
    description: 'Neue Funktion im Panel oder der Infrastruktur vorstellen.',
    defaultDurationDays: 10,
    recommendedPlatforms: ['mastodon', 'bluesky', 'linkedin', 'discord'],
    hashtags: ['Feature', 'Update', 'ZenitHosting'],
    promptHints: 'Erkläre den direkten Nutzen für Admins und Spieler.',
    matchTags: ['feature', 'update', 'changelog'],
  },
  {
    id: 'tech-tipp',
    name: 'Tech-Tipp',
    slugPrefix: 'tech-tipp',
    category: 'Wissen',
    description: 'Praxisnahen Technik-Tipp zu Server-Tuning, Mods oder Backups teilen.',
    defaultDurationDays: 30,
    recommendedPlatforms: ['mastodon', 'bluesky', 'linkedin'],
    hashtags: ['TechTipp', 'ServerAdmin', 'ZenitHosting'],
    promptHints: 'Gib einen konkreten, sofort umsetzbaren Tipp.',
    matchTags: ['tipp', 'guide', 'tutorial', 'tech'],
  },
  {
    id: 'status-uptime',
    name: 'Status/Uptime-Highlight',
    slugPrefix: 'uptime',
    category: 'Vertrauen',
    description: 'Verfügbarkeit, Wartungsabschluss oder Infrastruktur-Meilenstein teilen.',
    defaultDurationDays: 7,
    recommendedPlatforms: ['mastodon', 'bluesky', 'x'],
    hashtags: ['Uptime', 'Status', 'ZenitHosting'],
    promptHints: 'Betone Transparenz, Zuverlässigkeit und konkrete Messwerte.',
    matchTags: ['status', 'uptime', 'maintenance'],
  },
];

export type CampaignDialogData = Campaign | { template: CampaignTemplate } | null;

function isCampaign(data: CampaignDialogData): data is Campaign {
  return !!data && 'id' in data;
}

function isTemplateData(data: CampaignDialogData): data is { template: CampaignTemplate } {
  return !!data && 'template' in data;
}

export function templateSlug(prefix: string, now: Date = new Date()): string {
  const clean = slugify(prefix ?? '') || 'kampagne';
  const y = now.getFullYear();
  const m = String(now.getMonth() + 1).padStart(2, '0');
  const d = String(now.getDate()).padStart(2, '0');
  const suffix = `-${y}${m}${d}`;
  const head = clean.slice(0, 64 - suffix.length).replace(/-+$/, '') || 'kampagne';
  return `${head}${suffix}`;
}

export function templateDescription(t: CampaignTemplate): string {
  const parts = [(t.description ?? '').trim()];
  const promptHints = (t.promptHints ?? '').trim();
  if (promptHints) {
    parts.push(`Prompt-Hinweis: ${promptHints}`);
  }
  const hashtags = t.hashtags ?? [];
  if (hashtags.length > 0) {
    const tags = hashtags.map((h) => (h.startsWith('#') ? h : `#${h}`)).join(' ');
    parts.push(`Hashtags: ${tags}`);
  }
  return parts.filter(Boolean).join('\n\n');
}

/** Create or edit a campaign. */
@Component({
  selector: 'app-campaign-dialog',
  imports: [FormField, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput, ZToggle],
  template: `
    <z-dialog [title]="dialogTitle()">
      <div class="app-form">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{
            error()
          }}</z-alert>
        }
        @if (template; as t) {
          <z-alert status="info" [title]="'Vorlage: ' + t.name">
            Empfohlene Plattformen:
            {{ (t.recommendedPlatforms ?? []).map(platformLabel).join(', ') || 'Alle' }}.
          </z-alert>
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
  protected readonly data = inject<CampaignDialogData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<Campaign>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly err = fieldError;
  protected readonly platformLabel = platformName;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly existing = isCampaign(this.data) ? this.data : null;
  protected readonly template = isTemplateData(this.data) ? this.data.template : null;
  protected readonly model = signal(this.initialModel());
  protected readonly f = form(this.model, (p) => {
    required(p.name, { message: 'Gib der Kampagne einen Namen.' });
    required(p.slug, { message: 'Gib einen Slug ein.' });
    // Same rule as the server (slugRe in internal/web/handlers_accounts.go).
    pattern(p.slug, /^[a-z0-9][a-z0-9_-]{0,63}$/, {
      message: 'Nur Kleinbuchstaben, Ziffern, - und _ (höchstens 64 Zeichen).',
    });
  });

  protected dialogTitle(): string {
    if (this.existing) {
      return 'Kampagne bearbeiten';
    }
    return this.template ? 'Kampagne aus Template anlegen' : 'Kampagne anlegen';
  }

  private initialModel() {
    if (this.existing) {
      return {
        name: this.existing.name,
        slug: this.existing.slug,
        description: this.existing.description,
        startsAt: toLocalInput(this.existing.startsAt),
        endsAt: toLocalInput(this.existing.endsAt),
        active: this.existing.active,
      };
    }
    if (this.template) {
      const now = new Date();
      const end =
        this.template.defaultDurationDays > 0
          ? new Date(now.getTime() + this.template.defaultDurationDays * 86_400_000)
          : null;
      return {
        name: this.template.name,
        slug: templateSlug(this.template.slugPrefix, now),
        description: templateDescription(this.template),
        startsAt: toLocalInput(now.toISOString()),
        endsAt: end ? toLocalInput(end.toISOString()) : '',
        active: true,
      };
    }
    return {
      name: '',
      slug: '',
      description: '',
      startsAt: '',
      endsAt: '',
      active: true,
    };
  }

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
        startsAt: fromLocalInput(m.startsAt) || null,
        endsAt: fromLocalInput(m.endsAt) || null,
        active: m.active,
      };
      this.busy.set(true);
      this.error.set('');
      try {
        let saved: Campaign;
        if (this.existing) {
          saved = await this.api.updateCampaign(this.existing.id, body);
        } else if (this.template) {
          saved = await this.api.createCampaignFromTemplate({
            templateId: this.template.id,
            ...body,
          });
        } else {
          saved = await this.api.createCampaign(body);
        }
        this.ref.close(saved);
      } catch (e) {
        if (e instanceof ApiError && e.status === 409) {
          this.error.set(
            e.code === 'http_409'
              ? 'Dieser Slug wird bereits verwendet. Bitte wähle einen anderen Slug.'
              : errorMessage(e),
          );
        } else {
          this.error.set(errorMessage(e));
        }
      } finally {
        this.busy.set(false);
      }
    });
  }
}

/** Posts per page of the campaign report. */
export const REPORT_PAGE = 50;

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
      <z-panel title="Zenit-Hosting Kampagnen-Templates" headingLevel="2">
        <div class="app-card-grid">
          @for (t of templates(); track t.id) {
            <article class="app-card">
              <div class="app-stack">
                <div class="app-card__head">
                  <h3 class="app-card__title">{{ t.name }}</h3>
                  <z-badge status="info">{{ t.category }}</z-badge>
                </div>
                <p class="app-text z-muted">{{ t.description }}</p>
                <div class="app-stack--tight">
                  <span class="z-muted">
                    Laufzeit: {{ num(t.defaultDurationDays) }}
                    {{ t.defaultDurationDays === 1 ? 'Tag' : 'Tage' }}
                    @if ((t.recommendedPlatforms ?? []).length > 0) {
                      · {{ (t.recommendedPlatforms ?? []).map(platformLabel).join(', ') }}
                    }
                  </span>
                  @if ((t.hashtags ?? []).length > 0) {
                    <div class="app-tags">
                      @for (tag of t.hashtags ?? []; track $index) {
                        <z-badge status="neutral">#{{ tag.replace(/^#/, '') }}</z-badge>
                      }
                    </div>
                  }
                </div>
              </div>
              @if (canEdit()) {
                <div>
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    (click)="useTemplate(t)"
                  >
                    Template verwenden<span class="z-visually-hidden"> ({{ t.name }})</span>
                  </button>
                </div>
              }
            </article>
          }
        </div>
      </z-panel>

      <z-panel title="Kampagnen-Vorschläge aus dem Hosting-Feed" headingLevel="2">
        @if (suggestionsResource.error()) {
          <app-load-error
            [error]="suggestionsResource.error()"
            title="Vorschläge konnten nicht geladen werden"
            (retry)="suggestionsResource.reload()"
          />
        } @else if (suggestionsResource.isLoading() && !suggestionsResource.hasValue()) {
          <app-loading label="Vorschläge werden geladen" />
        } @else if (openSuggestions().length === 0) {
          <z-empty-state title="Keine offenen Vorschläge">
            Neue Kampagnen-Vorschläge entstehen automatisch, sobald der Hosting-Feed passende
            Einträge liefert.
          </z-empty-state>
        } @else {
          <div class="app-stack">
            @for (s of openSuggestions(); track s.id) {
              <article class="app-card">
                <div class="app-card__head">
                  <div class="app-tags">
                    <h3 class="app-card__title">{{ s.suggestedName }}</h3>
                    <z-badge status="info">{{ s.templateName }}</z-badge>
                  </div>
                  <span class="z-mono z-muted">{{ s.suggestedSlug }}</span>
                </div>
                <p class="app-text">{{ s.reason }}</p>
                @if (s.description && s.description !== s.reason) {
                  <p class="app-text z-muted">{{ s.description }}</p>
                }
                @if ((s.tags ?? []).length > 0) {
                  <div class="app-tags">
                    @for (tag of s.tags ?? []; track $index) {
                      <z-badge status="neutral">{{ tag }}</z-badge>
                    }
                  </div>
                }
                @if (canEdit()) {
                  <div class="app-actions">
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      [loading]="
                        busySuggestion()?.id === s.id && busySuggestion()?.action === 'dismiss'
                      "
                      [disabled]="busySuggestion() !== null"
                      (click)="dismissSuggestion(s)"
                    >
                      Verwerfen<span class="z-visually-hidden"> {{ s.suggestedName }}</span>
                    </button>
                    <button
                      zBtn="primary"
                      size="sm"
                      type="button"
                      [loading]="
                        busySuggestion()?.id === s.id && busySuggestion()?.action === 'accept'
                      "
                      [disabled]="busySuggestion() !== null"
                      (click)="acceptSuggestion(s)"
                    >
                      Übernehmen<span class="z-visually-hidden"> {{ s.suggestedName }}</span>
                    </button>
                  </div>
                }
              </article>
            }
          </div>
        }
      </z-panel>

      <z-panel title="Alle Kampagnen" headingLevel="2" flush>
        @if ((campaigns.value() ?? []).length === 0) {
          <z-empty-state title="Noch keine Kampagne">
            Kampagnen bündeln Posts und machen Klicks auswertbar.
            @if (canEdit()) {
              <button zEmptyAction zBtn="secondary" type="button" (click)="edit(null)">
                Kampagne anlegen
              </button>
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
                @for (c of campaigns.value() ?? []; track c.id) {
                  <tr>
                    <td>{{ c.name }}</td>
                    <td class="z-mono">{{ c.slug }}</td>
                    <td class="z-mono">{{ period(c) }}</td>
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
                          <button zBtn="ghost" size="sm" type="button" (click)="edit(c)">
                            Bearbeiten<span class="z-visually-hidden"> {{ c.name }}</span>
                          </button>
                          <button zBtn="ghost" size="sm" type="button" (click)="remove(c)">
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
        <z-panel [title]="'Auswertung: ' + c.name" headingLevel="2" flush>
          <button zPanelActions zBtn="ghost" size="sm" type="button" (click)="selected.set(null)">
            Schließen
          </button>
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
                sub="Likes, Shares, Kommentare"
              />
            </z-metrics>
            @if (r.byPlatform.length === 0) {
              <z-empty-state title="Noch keine Kennzahlen">
                Kennzahlen erscheinen, sobald Posts dieser Kampagne veröffentlicht sind. ZenitCast
                ruft sie 1 Stunde, 24 Stunden und 7 Tage nach der Veröffentlichung ab.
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
                      <th scope="col" zNum>Likes</th>
                      <th scope="col" zNum>Shares</th>
                      <th scope="col" zNum>Kommentare</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (p of r.byPlatform; track p.platform) {
                      <tr>
                        <th scope="row">{{ platformLabel(p.platform) }}</th>
                        <td class="z-mono" zNum>{{ num(p.posts) }}</td>
                        <td class="z-mono" zNum>{{ num(p.impressions) }}</td>
                        <td class="z-mono" zNum>
                          {{ percent(p.impressions, totals().impressions) }}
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
              @if (mixedImpressions().length > 0) {
                <z-alert status="info" title="Aufrufe und Impressionen gemischt">
                  Meta zählt Aufrufe statt Impressionen. Bei
                  {{ mixedImpressions().join(', ') }} enthält die Summe beide Werte. Sie sind nicht
                  direkt vergleichbar.
                </z-alert>
              }
            }
            @if (posts().length > 0) {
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
                          @if (p.publication.externalUrl) {
                            <a [href]="p.publication.externalUrl" target="_blank" rel="noopener">
                              {{ platformLabel(p.publication.platform) }}
                              <span class="z-visually-hidden">(öffnet den Post in neuem Tab)</span>
                            </a>
                          } @else {
                            {{ platformLabel(p.publication.platform) }}
                          }
                        </td>
                        <td>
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
                <div class="app-actions">
                  <span class="app-text">
                    Posts {{ num(r.offset + 1) }} bis {{ num(r.offset + r.posts.length) }} von
                    {{ num(r.totalPosts) }}
                  </span>
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [disabled]="r.offset === 0"
                    (click)="page(-1)"
                  >
                    Neuere Posts
                  </button>
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [disabled]="r.offset + r.posts.length >= r.totalPosts"
                    (click)="page(1)"
                  >
                    Ältere Posts
                  </button>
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
  /** First post of the report page; the server returns REPORT_PAGE posts per page. */
  private readonly offset = signal(0);
  protected readonly busySuggestion = signal<{ id: string; action: 'accept' | 'dismiss' } | null>(
    null,
  );
  private readonly resolvedSuggestionIds = signal<Set<string>>(new Set());
  protected readonly canEdit = computed(() => this.session.hasRole('EDITOR'));
  protected readonly campaigns = resource({
    loader: ({ abortSignal }) => this.api.campaigns(abortSignal),
  });
  protected readonly templatesResource = resource({
    loader: ({ abortSignal }) => this.api.campaignTemplates(abortSignal),
  });
  protected readonly templates = computed(() => {
    const server = this.templatesResource.hasValue() ? this.templatesResource.value() : null;
    return Array.isArray(server) && server.length > 0 ? server : FALLBACK_CAMPAIGN_TEMPLATES;
  });
  protected readonly suggestionsResource = resource({
    loader: ({ abortSignal }) => this.api.campaignSuggestions('PENDING', abortSignal),
  });
  protected readonly openSuggestions = computed(() => {
    const raw = this.suggestionsResource.hasValue() ? this.suggestionsResource.value() : [];
    const list = Array.isArray(raw) ? raw : [];
    const resolved = this.resolvedSuggestionIds();
    return list.filter((s) => s.status === 'PENDING' && !resolved.has(s.id));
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
  protected readonly totals = computed(() => reportTotals(this.reportValue()?.byPlatform ?? []));
  protected readonly posts = computed(() => sortPosts(this.reportValue()?.posts ?? []));
  /** Platforms whose impression sum mixes Meta views and impressions. */
  protected readonly mixedImpressions = computed(() =>
    (this.reportValue()?.byPlatform ?? [])
      .filter((p) => (p.impressionMetrics?.length ?? 0) > 1)
      .map((p) => platformName(p.platform)),
  );

  protected readonly num = formatNumber;
  protected readonly period = campaignPeriod;
  protected readonly platformLabel = platformName;
  protected readonly percent = formatPercent;
  protected readonly interactions = postInteractions;
  protected readonly short = (text: string) => excerpt(text, 60);
  protected select(c: Campaign): void {
    this.offset.set(0);
    this.selected.set(c);
  }

  protected page(step: number): void {
    this.offset.update((o) => Math.max(0, o + step * REPORT_PAGE));
  }

  protected phase(c: Campaign) {
    return campaignPhase(c);
  }

  protected edit(campaign: Campaign | null): void {
    this.dialog
      .open<Campaign, CampaignDialogData, CampaignDialog>(CampaignDialog, { data: campaign })
      .closed.subscribe((saved) => {
        if (saved) {
          this.toast.success(`Kampagne ${saved.name} gespeichert`);
          this.campaigns.reload();
        }
      });
  }

  protected useTemplate(template: CampaignTemplate): void {
    this.dialog
      .open<Campaign, CampaignDialogData, CampaignDialog>(CampaignDialog, {
        data: { template },
      })
      .closed.subscribe((saved) => {
        if (saved) {
          this.toast.success(`Kampagne ${saved.name} gespeichert`);
          this.campaigns.reload();
        }
      });
  }

  protected async acceptSuggestion(suggestion: CampaignSuggestion): Promise<void> {
    this.busySuggestion.set({ id: suggestion.id, action: 'accept' });
    try {
      const result = await this.api.acceptCampaignSuggestion(suggestion.id);
      this.resolvedSuggestionIds.update((prev) => new Set(prev).add(suggestion.id));
      const name = result.campaign?.name || suggestion.suggestedName;
      this.toast.success(`Kampagne ${name} aus Vorschlag übernommen`);
      this.campaigns.reload();
      this.suggestionsResource.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.busySuggestion.set(null);
    }
  }

  protected async dismissSuggestion(suggestion: CampaignSuggestion): Promise<void> {
    this.busySuggestion.set({ id: suggestion.id, action: 'dismiss' });
    try {
      await this.api.dismissCampaignSuggestion(suggestion.id);
      this.resolvedSuggestionIds.update((prev) => new Set(prev).add(suggestion.id));
      this.toast.success(`Vorschlag ${suggestion.suggestedName} verworfen`);
      this.suggestionsResource.reload();
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.busySuggestion.set(null);
    }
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
