import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { CdkMenuTrigger } from '@angular/cdk/menu';
import { Component, computed, inject, linkedSignal, resource, signal } from '@angular/core';
import { FormField, form, required, submit, validate } from '@angular/forms/signals';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZEmptyAction,
  ZEmptyState,
  ZField,
  ZIcon,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZPanelActions,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
  ZTooltip,
  Z_MENU,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { formatDateTime, formatNumber, platformName, splitList } from '../core/format';
import { Campaign, Source, SourceInput, SourceType } from '../core/models';
import {
  JsonSchema,
  SchemaField,
  SchemaValues,
  schemaConfig,
  schemaErrors,
  schemaFields,
  schemaValues,
} from '../core/schema-form';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';

const MINUTE_NS = 60 * 1e9;

/** Used when GET /api/sources/types fails or returns no schema for rss. */
const FALLBACK_RSS: JsonSchema = {
  title: 'RSS- oder Atom-Feed',
  type: 'object',
  required: ['url'],
  properties: { url: { type: 'string', title: 'Feed-Adresse', pattern: '^https?://\\S+$' } },
};
const FALLBACK_TYPES: SourceType[] = [
  { type: 'rss', schema: FALLBACK_RSS },
  { type: 'manual', schema: { title: 'Manuell', type: 'object' } },
];

interface SourceDialogData {
  source: Source | null;
  campaigns: Campaign[];
  /** From GET /api/sources/types; null when they could not be loaded. */
  types: SourceType[] | null;
}

/** Display name of a source type: the title of its schema, else the type id. */
export function sourceTypeLabel(types: SourceType[] | null | undefined, type: string): string {
  return types?.find((t) => t.type === type)?.schema?.title || type;
}

/** Create or edit a source. The config fields come from the JSON schema of the type. Closes with the saved source. */
@Component({
  selector: 'app-source-dialog',
  imports: [
    FormField,
    ZAlert,
    ZButton,
    ZCheckbox,
    ZDialogActions,
    ZDialogLayout,
    ZField,
    ZInput,
    ZSelect,
    ZToggle,
  ],
  template: `
    <z-dialog [title]="data.source ? 'Quelle bearbeiten' : 'Quelle anlegen'">
      <div class="app-form">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{
            error()
          }}</z-alert>
        }
        <z-field label="Name" for="src-name" [error]="err(f.name())">
          <input zInput id="src-name" [formField]="f.name" />
        </z-field>
        <z-field
          label="Typ"
          for="src-type"
          [hint]="
            data.source
              ? 'Den Typ einer bestehenden Quelle kannst du nicht ändern.'
              : typeDescription()
          "
        >
          <z-select>
            <select
              id="src-type"
              [disabled]="!!data.source"
              [value]="type()"
              (change)="setType($any($event.target).value)"
            >
              @for (t of types; track t.type) {
                <option [value]="t.type" [selected]="t.type === type()">
                  {{ t.schema?.title || t.type }}
                </option>
              }
            </select>
          </z-select>
        </z-field>
        @if (data.source && typeDescription()) {
          <p class="app-text z-muted">{{ typeDescription() }}</p>
        }
        @for (c of fields(); track c.key) {
          @if (c.kind === 'boolean') {
            <div>
              <z-checkbox
                [checked]="config()[c.key] === true"
                [ariaDescribedby]="c.description ? 'src-cfg-' + c.key + '-hint' : ''"
                (checkedChange)="setValue(c.key, $event)"
              >
                {{ c.label }}
              </z-checkbox>
              @if (c.description) {
                <p class="app-text z-muted" [id]="'src-cfg-' + c.key + '-hint'">
                  {{ c.description }}
                </p>
              }
            </div>
          } @else {
            <z-field
              [label]="c.required ? c.label : c.label + ' (optional)'"
              [for]="'src-cfg-' + c.key"
              [hint]="hint(c)"
              [error]="configErrors()[c.key] ?? ''"
            >
              @if (c.kind === 'enum') {
                <z-select>
                  <select
                    [id]="'src-cfg-' + c.key"
                    [value]="config()[c.key]"
                    (change)="setValue(c.key, $any($event.target).value)"
                  >
                    @if (!c.required && c.default === undefined) {
                      <option value="" [selected]="config()[c.key] === ''">Standard</option>
                    }
                    @for (o of c.options; track o.value) {
                      <option [value]="o.value" [selected]="o.value === config()[c.key]">
                        {{ o.label }}
                      </option>
                    }
                  </select>
                </z-select>
              } @else {
                <input
                  zInput
                  mono
                  [id]="'src-cfg-' + c.key"
                  [type]="c.kind === 'url' ? 'url' : c.kind === 'string' ? 'text' : 'number'"
                  [attr.min]="c.minimum ?? null"
                  [attr.max]="c.maximum ?? null"
                  [attr.placeholder]="c.default !== undefined ? c.default : null"
                  [invalid]="!!configErrors()[c.key]"
                  [value]="config()[c.key]"
                  (input)="setValue(c.key, $any($event.target).value)"
                />
              }
            </z-field>
          }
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
        <div class="app-row">
          <z-toggle [formField]="f.autoApprove" ariaLabel="Auto-Freigabe" />
          <span>Auto-Freigabe (Entwürfe ohne Review freigeben)</span>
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

  /** Available types; a stored type the server no longer lists stays selectable. */
  protected readonly types: SourceType[] = withFallbacks(this.data.types, this.data.source?.type);

  protected readonly type = signal(this.data.source?.type ?? this.types[0]?.type ?? 'rss');
  protected readonly schema = computed(
    () => this.types.find((t) => t.type === this.type())?.schema,
  );
  protected readonly typeDescription = computed(() => this.schema()?.description ?? '');
  protected readonly fields = computed(() => schemaFields(this.schema()));
  protected readonly config = linkedSignal<SchemaValues>(() =>
    schemaValues(
      this.fields(),
      this.type() === this.data.source?.type ? this.data.source.config : {},
    ),
  );
  protected readonly configErrors = signal<Record<string, string>>({});

  protected readonly model = signal({
    name: this.data.source?.name ?? '',
    minutes: this.data.source
      ? Math.max(1, Math.round(this.data.source.pollInterval / MINUTE_NS))
      : 30,
    platforms: (this.data.source?.targetPlatforms ?? []).join(', '),
    campaignId: this.data.source?.defaultCampaignId ?? '',
    enabled: this.data.source?.enabled ?? true,
    autoIdeas: this.data.source?.autoGenerateIdeas ?? true,
    autoApprove: this.data.source?.autoApprove ?? false,
  });

  protected readonly f = form(this.model, (p) => {
    required(p.name, { message: 'Gib der Quelle einen Namen.' });
    validate(p.minutes, ({ value }) =>
      value() >= 1 ? undefined : { kind: 'min', message: 'Mindestens 1 Minute.' },
    );
  });

  protected setType(type: string): void {
    this.type.set(type);
    this.configErrors.set({});
  }

  protected setValue(key: string, value: string | boolean): void {
    this.config.update((c) => ({ ...c, [key]: value }));
    if (this.configErrors()[key]) {
      this.configErrors.update((e) => {
        const rest = { ...e };
        delete rest[key];
        return rest;
      });
    }
  }

  protected hint(c: SchemaField): string {
    const range =
      c.minimum !== undefined && c.maximum !== undefined
        ? `Erlaubt: ${c.minimum} bis ${c.maximum}.`
        : '';
    return [c.description, range].filter(Boolean).join(' ');
  }

  protected async save(): Promise<void> {
    const errors = schemaErrors(this.fields(), this.config());
    this.configErrors.set(errors);
    const configValid = Object.keys(errors).length === 0;
    await submit(this.f, async () => {
      if (!configValid) {
        return;
      }
      const m = this.model();
      const base = this.type() === this.data.source?.type ? this.data.source.config : {};
      const body: SourceInput = {
        name: m.name,
        type: this.type(),
        config: schemaConfig(this.fields(), this.config(), base),
        enabled: m.enabled,
        pollInterval: m.minutes * MINUTE_NS,
        autoGenerateIdeas: m.autoIdeas,
        autoApprove: m.autoApprove,
        // An empty id is sent on purpose: it removes the default campaign.
        defaultCampaignId: m.campaignId,
        targetPlatforms: splitList(m.platforms),
      };
      this.busy.set(true);
      this.error.set('');
      try {
        let saved: Source;
        if (this.data.source) {
          const patch: Partial<SourceInput> = { ...body };
          delete patch.type;
          saved = await this.api.updateSource(this.data.source.id, patch);
        } else {
          saved = await this.api.createSource(body);
        }
        this.ref.close(saved);
      } catch (e) {
        this.error.set(errorMessage(e));
      } finally {
        this.busy.set(false);
      }
    });
  }
}

/** The server's types, or the fallbacks; rss without schema gets the built-in fields. */
function withFallbacks(types: SourceType[] | null, current?: string): SourceType[] {
  const list = (types?.length ? types : FALLBACK_TYPES).map((t) =>
    t.type === 'rss' && !t.schema?.properties
      ? {
          ...t,
          schema: {
            ...FALLBACK_RSS,
            ...t.schema,
            properties: FALLBACK_RSS.properties,
            required: ['url'],
          },
        }
      : t,
  );
  if (current && !list.some((t) => t.type === current)) {
    list.push({ type: current });
  }
  return list;
}

/** Sources: list, settings, poll now, latest entries. */
@Component({
  selector: 'app-sources-page',
  imports: [
    CdkMenuTrigger,
    LoadError,
    Loading,
    ZBadge,
    ZButton,
    ZEmptyAction,
    ZEmptyState,
    ZIcon,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZTable,
    ZTableContainer,
    ZTooltip,
    Z_MENU,
  ],
  template: `
    <z-page-header
      title="Quellen"
      sub="Feeds, Releases, Statusseiten und Angebote, aus denen Ideen entstehen."
    >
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
            Lege einen Feed, eine Statusseite oder eine andere Quelle an, damit Ideen entstehen.
            @if (session.isAdmin()) {
              <button zEmptyAction zBtn="secondary" type="button" (click)="edit(null)">
                Quelle anlegen
              </button>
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
                      <button zBtn="ghost" size="sm" type="button" (click)="selected.set(s)">
                        {{ s.name }}
                      </button>
                    </td>
                    <td>{{ typeLabel(s.type) }}</td>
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
                      <div class="app-actions app-actions--nowrap">
                        @if (session.hasRole('EDITOR')) {
                          <button
                            zBtn="ghost"
                            iconOnly
                            size="sm"
                            type="button"
                            [attr.aria-label]="'Quelle ' + s.name + ' jetzt abrufen'"
                            zTooltip="Jetzt abrufen"
                            [loading]="polling() === s.id"
                            (click)="poll(s)"
                          >
                            <z-icon name="refresh" />
                          </button>
                        }
                        @if (session.isAdmin()) {
                          <button
                            zBtn="ghost"
                            iconOnly
                            size="sm"
                            type="button"
                            [attr.aria-label]="'Weitere Aktionen für ' + s.name"
                            [cdkMenuTriggerFor]="more"
                          >
                            <z-icon name="more_vert" />
                          </button>
                          <ng-template #more>
                            <z-menu>
                              <button zMenuItem icon="edit" (triggered)="edit(s)">
                                Quelle bearbeiten
                              </button>
                              <z-menu-separator />
                              <button zMenuItem icon="delete" danger (triggered)="remove(s)">
                                Quelle löschen
                              </button>
                            </z-menu>
                          </ng-template>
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
          <button zPanelActions zBtn="ghost" size="sm" type="button" (click)="selected.set(null)">
            Schließen
          </button>
          @if (s.lastError) {
            <p class="app-text z-muted">
              Letzter Fehler: <span class="z-mono">{{ s.lastError }}</span>
            </p>
          }
          @if (items.error()) {
            <app-load-error [error]="items.error()" (retry)="items.reload()" />
          } @else if (items.isLoading()) {
            <app-loading label="Einträge werden geladen" />
          } @else if ((items.value() ?? []).length === 0) {
            <z-empty-state title="Keine Einträge"
              >Rufe die Quelle ab, um Einträge zu laden.</z-empty-state
            >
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

  protected readonly sources = resource({
    loader: ({ abortSignal }) => this.api.sources(abortSignal),
  });
  private readonly campaigns = resource({
    loader: ({ abortSignal }) => this.api.campaigns(abortSignal),
  });
  private readonly types = resource({
    loader: ({ abortSignal }) => this.api.sourceTypes(abortSignal),
  });
  protected readonly items = resource({
    params: () => this.selected()?.id,
    loader: ({ params, abortSignal }) => this.api.sourceItems(params, 20, abortSignal),
  });

  protected readonly date = formatDateTime;
  protected readonly hasSources = computed(() => (this.sources.value() ?? []).length > 0);

  protected typeLabel(type: string): string {
    return sourceTypeLabel(this.types.hasValue() ? this.types.value() : null, type);
  }

  protected platforms(list: string[]): string {
    return list.length ? list.map(platformName).join(', ') : '–';
  }

  protected edit(source: Source | null): void {
    this.dialog
      .open<Source, SourceDialogData, SourceDialog>(SourceDialog, {
        data: {
          source,
          campaigns: this.campaigns.hasValue() ? this.campaigns.value() : [],
          types: this.types.hasValue() ? this.types.value() : null,
        },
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
