import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, computed, inject, resource, signal } from '@angular/core';
import { FormField, form, required, submit, validate } from '@angular/forms/signals';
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
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { formatDateTime, formatNumber, platformName, splitList } from '../core/format';
import { Campaign, Source, SourceInput } from '../core/models';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

const MINUTE_NS = 60 * 1e9;

interface SourceDialogData {
  source: Source | null;
  campaigns: Campaign[];
}

/** Create or edit a source. Closes with the saved source. */
@Component({
  selector: 'app-source-dialog',
  imports: [FormField, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput, ZSelect, ZToggle],
  template: `
    <z-dialog [title]="data.source ? 'Quelle bearbeiten' : 'Quelle anlegen'">
      <div class="app-form">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{ error() }}</z-alert>
        }
        <z-field label="Name" for="src-name" [error]="err(f.name())">
          <input zInput id="src-name" [formField]="f.name" />
        </z-field>
        <z-field label="Typ" for="src-type">
          <z-select>
            <select id="src-type" [formField]="f.type">
              <option value="rss">RSS oder Atom</option>
              <option value="manual">Manuell</option>
            </select>
          </z-select>
        </z-field>
        @if (model().type === 'rss') {
          <z-field label="Feed-Adresse" for="src-url" [error]="err(f.url())">
            <input zInput mono id="src-url" type="url" [formField]="f.url" />
          </z-field>
        }
        <z-field label="Abrufintervall in Minuten" for="src-interval" [error]="err(f.minutes())">
          <input zInput mono id="src-interval" type="number" [formField]="f.minutes" />
        </z-field>
        <z-field
          label="Zielplattformen"
          for="src-platforms"
          hint="Kommagetrennt, zum Beispiel discord, mastodon."
        >
          <input zInput mono id="src-platforms" [formField]="f.platforms" />
        </z-field>
        <z-field label="Standard-Kampagne" for="src-campaign">
          <z-select>
            <select id="src-campaign" [formField]="f.campaignId">
              <option value="">Keine</option>
              @for (c of data.campaigns; track c.id) {
                <option [value]="c.id">{{ c.name }}</option>
              }
            </select>
          </z-select>
        </z-field>
        <div class="app-row">
          <z-toggle [formField]="f.enabled" ariaLabel="Aktiv" />
          <span>Aktiv</span>
        </div>
        <div class="app-row">
          <z-toggle [formField]="f.autoIdeas" ariaLabel="Ideen automatisch erzeugen" />
          <span>Ideen automatisch erzeugen</span>
        </div>
      </div>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" (click)="ref.close()">Abbrechen</button>
        <button zBtn="primary" type="button" [loading]="busy()" (click)="save()">Speichern</button>
      </ng-container>
    </z-dialog>
  `,
})
export class SourceDialog {
  protected readonly data = inject<SourceDialogData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<Source>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly err = fieldError;
  protected readonly busy = signal(false);
  protected readonly error = signal('');

  protected readonly model = signal({
    name: this.data.source?.name ?? '',
    type: this.data.source?.type ?? 'rss',
    url: String((this.data.source?.config as { url?: string } | null)?.url ?? ''),
    minutes: this.data.source ? Math.max(1, Math.round(this.data.source.pollInterval / MINUTE_NS)) : 30,
    platforms: (this.data.source?.targetPlatforms ?? []).join(', '),
    campaignId: this.data.source?.defaultCampaignId ?? '',
    enabled: this.data.source?.enabled ?? true,
    autoIdeas: this.data.source?.autoGenerateIdeas ?? true,
  });

  protected readonly f = form(this.model, (p) => {
    required(p.name, { message: 'Gib der Quelle einen Namen.' });
    validate(p.url, ({ value, valueOf }) =>
      valueOf(p.type) === 'rss' && !/^https?:\/\//.test(value())
        ? { kind: 'url', message: 'Gib eine Adresse mit http:// oder https:// ein.' }
        : undefined,
    );
    validate(p.minutes, ({ value }) =>
      value() >= 1 ? undefined : { kind: 'min', message: 'Mindestens 1 Minute.' },
    );
  });

  protected async save(): Promise<void> {
    await submit(this.f, async () => {
      const m = this.model();
      const body: SourceInput = {
        name: m.name,
        type: m.type,
        config: m.type === 'rss' ? { url: m.url } : {},
        enabled: m.enabled,
        pollInterval: m.minutes * MINUTE_NS,
        autoGenerateIdeas: m.autoIdeas,
        autoApprove: this.data.source?.autoApprove ?? false,
        defaultCampaignId: m.campaignId || undefined,
        targetPlatforms: splitList(m.platforms),
      };
      this.busy.set(true);
      this.error.set('');
      try {
        const saved = this.data.source
          ? await this.api.updateSource(this.data.source.id, body)
          : await this.api.createSource(body);
        this.ref.close(saved);
      } catch (e) {
        this.error.set(errorMessage(e));
      } finally {
        this.busy.set(false);
      }
    });
  }
}

/** Sources: list, settings, poll now, latest entries. */
@Component({
  selector: 'app-sources-page',
  imports: [
    LoadError,
    Loading,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZTable,
    ZTableContainer,
  ],
  template: `
    <z-page-header title="Quellen" sub="Feeds, aus denen Ideen entstehen.">
      @if (session.isAdmin()) {
        <button zBtn="primary" type="button" (click)="edit(null)">Quelle anlegen</button>
      }
    </z-page-header>
    @if (sources.error()) {
      <app-load-error [error]="sources.error()" (retry)="sources.reload()" />
    } @else if (sources.isLoading() && !sources.hasValue()) {
      <app-loading label="Quellen werden geladen" />
    } @else {
      <z-panel title="Alle Quellen" headingLevel="2" flush>
        @if ((sources.value() ?? []).length === 0) {
          <z-empty-state title="Noch keine Quelle">
            Lege einen RSS-Feed an, damit Ideen entstehen.
            @if (session.isAdmin()) {
              <button zEmptyAction zBtn="secondary" type="button" (click)="edit(null)">Quelle anlegen</button>
            }
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Quellen">
            <table zTable>
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Typ</th>
                  <th>Status</th>
                  <th>Zuletzt abgerufen</th>
                  <th>Plattformen</th>
                  <th><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (s of sources.value(); track s.id) {
                  <tr>
                    <td>
                      <button zBtn="ghost" size="sm" type="button" (click)="selected.set(s)">{{ s.name }}</button>
                    </td>
                    <td class="z-mono">{{ s.type }}</td>
                    <td>
                      @if (s.lastError) {
                        <z-badge status="danger" dot>Fehler</z-badge>
                      } @else if (s.enabled) {
                        <z-badge status="success" dot>Aktiv</z-badge>
                      } @else {
                        <z-badge status="neutral" dot>Pausiert</z-badge>
                      }
                    </td>
                    <td class="z-mono">{{ date(s.lastPolledAt) }}</td>
                    <td>{{ platforms(s.targetPlatforms) }}</td>
                    <td>
                      <div class="app-actions">
                        @if (session.hasRole('EDITOR')) {
                          <button zBtn="secondary" size="sm" type="button" [loading]="polling() === s.id" (click)="poll(s)">
                            Jetzt abrufen
                          </button>
                        }
                        @if (session.isAdmin()) {
                          <button zBtn="ghost" size="sm" type="button" (click)="edit(s)">Bearbeiten</button>
                          <button zBtn="ghost" size="sm" type="button" (click)="remove(s)">Löschen</button>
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

      @if (selected(); as s) {
        <z-panel [title]="'Letzte Einträge: ' + s.name" headingLevel="2" flush>
          <button zPanelActions zBtn="ghost" size="sm" type="button" (click)="selected.set(null)">Schließen</button>
          @if (s.lastError) {
            <p class="app-text z-muted">Letzter Fehler: <span class="z-mono">{{ s.lastError }}</span></p>
          }
          @if (items.error()) {
            <app-load-error [error]="items.error()" (retry)="items.reload()" />
          } @else if (items.isLoading()) {
            <app-loading label="Einträge werden geladen" />
          } @else if ((items.value() ?? []).length === 0) {
            <z-empty-state title="Keine Einträge">Rufe die Quelle ab, um Einträge zu laden.</z-empty-state>
          } @else {
            <z-table-container ariaLabel="Einträge der Quelle">
              <table zTable>
                <thead>
                  <tr>
                    <th>Titel</th>
                    <th>Veröffentlicht</th>
                  </tr>
                </thead>
                <tbody>
                  @for (item of items.value(); track item.id) {
                    <tr>
                      <td>
                        @if (item.url) {
                          <a [href]="item.url" target="_blank" rel="noopener">{{ item.title }}</a>
                        } @else {
                          {{ item.title }}
                        }
                      </td>
                      <td class="z-mono">{{ date(item.publishedAt ?? item.createdAt) }}</td>
                    </tr>
                  }
                </tbody>
              </table>
            </z-table-container>
          }
        </z-panel>
      }
    }
  `,
})
export class SourcesPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  protected readonly session = inject(Session);

  protected readonly selected = signal<Source | null>(null);
  protected readonly polling = signal<string | null>(null);

  protected readonly sources = resource({ loader: ({ abortSignal }) => this.api.sources(abortSignal) });
  private readonly campaigns = resource({ loader: ({ abortSignal }) => this.api.campaigns(abortSignal) });
  protected readonly items = resource({
    params: () => this.selected()?.id,
    loader: ({ params, abortSignal }) => this.api.sourceItems(params, 20, abortSignal),
  });

  protected readonly date = formatDateTime;
  protected readonly hasSources = computed(() => (this.sources.value() ?? []).length > 0);

  protected platforms(list: string[]): string {
    return list.length ? list.map(platformName).join(', ') : '–';
  }

  protected edit(source: Source | null): void {
    this.dialog
      .open<Source, SourceDialogData, SourceDialog>(SourceDialog, {
        data: { source, campaigns: this.campaigns.value() ?? [] },
      })
      .closed.subscribe((saved) => {
        if (saved) {
          this.toast.success(`Quelle ${saved.name} gespeichert`);
          this.sources.reload();
        }
      });
  }

  protected async poll(source: Source): Promise<void> {
    this.polling.set(source.id);
    try {
      const result = await this.api.pollSource(source.id);
      this.toast.success(`${formatNumber(result.newItems)} neue Einträge aus ${source.name}`);
      this.sources.reload();
      if (this.selected()?.id === source.id) {
        this.items.reload();
      }
    } catch (e) {
      this.toast.error(`Abruf fehlgeschlagen: ${errorMessage(e)}`);
    } finally {
      this.polling.set(null);
    }
  }

  protected remove(source: Source): void {
    this.dialog
      .confirm({
        title: `Quelle ${source.name} löschen?`,
        body: 'Die Quelle und ihre Einträge werden gelöscht. Bereits erzeugte Ideen bleiben erhalten.',
        confirmLabel: 'Quelle löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          await this.api.deleteSource(source.id);
          if (this.selected()?.id === source.id) {
            this.selected.set(null);
          }
          this.toast.success(`Quelle ${source.name} gelöscht`);
          this.sources.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
