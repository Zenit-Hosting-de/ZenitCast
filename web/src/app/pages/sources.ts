import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { CdkMenuTrigger } from '@angular/cdk/menu';
import {
  Component,
  Injector,
  afterNextRender,
  computed,
  inject,
  linkedSignal,
  resource,
  signal,
} from '@angular/core';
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
import { ApiError, errorMessage } from '../core/api-client';
import {
  SOURCE_SYNC_HEALTH,
  formatDateTime,
  formatDuration,
  formatNumber,
  platformName,
  splitList,
  statusOf,
} from '../core/format';
import {
  Campaign,
  Source,
  SourceInput,
  SourceItem,
  SourceSyncHealth,
  SourceType,
} from '../core/models';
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
/** Source types that accept a write-only access key (sent as Bearer token, https only). */
const KEY_TYPES = new Set(['context']);
/** Where the context feed format is documented. */
export const CONTEXT_FEED_DOC = 'docs/CONTEXT_FEED.md';
const MAX_KEY_LENGTH = 4096;
/** Same texts as the server (internal/web/handlers_sources.go). */
const KEY_HTTPS_ERROR =
  'Ein Zugangsschlüssel wird nur über HTTPS gesendet. Verwende eine https://-Adresse oder entferne den Schlüssel.';
const KEY_CHARS_ERROR =
  'Der Zugangsschlüssel darf nur sichtbare ASCII-Zeichen ohne Leerzeichen enthalten.';
const KEY_LENGTH_ERROR = 'Der Zugangsschlüssel ist zu lang (höchstens 4096 Zeichen).';

/** keep: leave the stored key as is; replace: send the typed key (if any); remove: delete it. */
type KeyMode = 'keep' | 'replace' | 'remove';

const FALLBACK_CONTEXT: JsonSchema = {
  title: 'Kontext-Feed (JSON)',
  description:
    'JSON-Endpunkt eines anderen Systems im Format „ZenitCast Kontext-Feed v1“ (siehe docs/CONTEXT_FEED.md).',
  type: 'object',
  required: ['url'],
  properties: {
    url: {
      type: 'string',
      title: 'URL des Kontext-Feeds',
      pattern: '^https?://\\S+$',
      maxLength: 2048,
    },
    fallbackRssUrl: {
      type: 'string',
      title: 'RSS-2.0-Fallback-URL',
      description: 'Optionaler RSS-2.0-Feed als Ausfall-Fallback.',
      pattern: '^https?://\\S+$',
      maxLength: 2048,
    },
    autoSuggestCampaigns: {
      type: 'boolean',
      title: 'Kampagnen automatisch vorschlagen',
      description: 'Erzeugt Kampagnen-Vorschläge aus passenden Feed-Einträgen.',
      default: false,
    },
    initialItems: {
      type: 'integer',
      title: 'Einträge beim ersten Abruf',
      minimum: 0,
      maximum: 100,
      default: 3,
    },
    maxItems: {
      type: 'integer',
      title: 'Höchstens neue Einträge pro Abruf',
      minimum: 1,
      maximum: 200,
      default: 20,
    },
    timeoutSeconds: {
      type: 'integer',
      title: 'Zeitlimit des Abrufs (Sekunden)',
      minimum: 1,
      maximum: 30,
      default: 30,
    },
  },
};

const FALLBACK_TYPES: SourceType[] = [
  { type: 'rss', schema: FALLBACK_RSS },
  { type: 'manual', schema: { title: 'Manuell', type: 'object' } },
  { type: 'context', schema: FALLBACK_CONTEXT },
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
    ZBadge,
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
        @if (!data.source) {
          <div class="app-row">
            <button zBtn="secondary" size="sm" type="button" (click)="applyZenitHostingPreset()">
              Vorlage: Zenit-Hosting Kontext-Feed
            </button>
          </div>
          @if (presetApplied()) {
            <z-alert status="info" title="Vorlage Zenit-Hosting Kontext-Feed aktiv">
              Typ, 15-Minuten-Intervall, Ideen-Erzeugung und automatische Kampagnen-Vorschläge
              sind vorkonfiguriert. Trage die JSON-Feed-URL und optional die RSS-2.0-Fallback-URL
              ein.
            </z-alert>
          }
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
              @for (t of types(); track t.type) {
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
                  [attr.placeholder]="placeholder(c)"
                  [invalid]="!!configErrors()[c.key]"
                  [value]="config()[c.key]"
                  (input)="setValue(c.key, $any($event.target).value)"
                />
              }
            </z-field>
          }
        }
        @if (supportsKey()) {
          <fieldset class="app-fieldset">
            <legend>Zugangsschlüssel (optional)</legend>
            <div class="app-form">
              @if (keyStored() && keyMode() === 'keep') {
                <div class="app-row">
                  <z-badge status="success" dot>Schlüssel hinterlegt</z-badge>
                  <button zBtn="secondary" size="sm" type="button" (click)="replaceKey()">
                    Schlüssel ersetzen
                  </button>
                  <button zBtn="ghost" size="sm" type="button" (click)="setKeyMode('remove')">
                    Schlüssel entfernen
                  </button>
                </div>
              } @else if (keyMode() === 'remove') {
                <div class="app-row">
                  <z-badge status="warning" dot>Wird beim Speichern entfernt</z-badge>
                  <button zBtn="ghost" size="sm" type="button" (click)="setKeyMode('keep')">
                    Schlüssel behalten
                  </button>
                </div>
              } @else {
                <z-field
                  label="Zugangsschlüssel"
                  for="src-key"
                  [hint]="
                    keyStored()
                      ? 'Ersetzt den hinterlegten Schlüssel. Leer lassen, um ihn zu behalten.'
                      : 'Leer lassen, wenn der Feed keinen Schlüssel braucht.'
                  "
                  [error]="keyError()"
                >
                  <input
                    zInput
                    mono
                    id="src-key"
                    type="password"
                    autocomplete="new-password"
                    spellcheck="false"
                    [invalid]="!!keyError()"
                    [value]="accessKey()"
                    (input)="setKey($any($event.target).value)"
                  />
                </z-field>
                @if (keyStored()) {
                  <div>
                    <button zBtn="ghost" size="sm" type="button" (click)="setKeyMode('keep')">
                      Schlüssel behalten
                    </button>
                  </div>
                }
              }
              @if (keyError() && keyMode() !== 'replace') {
                <span class="z-field__error" role="alert">{{ keyError() }}</span>
              }
              <p class="app-text z-muted" id="src-key-hint">
                ZenitCast sendet den Schlüssel als „Authorization: Bearer …“ und nur an
                https://-Adressen. Er wird verschlüsselt gespeichert und nie wieder angezeigt.
                Format und Beispiele: <span class="z-mono">{{ docRef }}</span>.
              </p>
            </div>
          </fieldset>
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
          <span>Auto-Freigabe (Entwürfe ohne Prüfung freigeben)</span>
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
  private readonly injector = inject(Injector);
  protected readonly err = fieldError;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly presetApplied = signal(false);
  protected readonly docRef = CONTEXT_FEED_DOC;

  /** Available types; a stored type the server no longer lists stays selectable. */
  protected readonly types = signal<SourceType[]>(
    withFallbacks(this.data.types, this.data.source?.type),
  );

  protected readonly type = signal(this.data.source?.type ?? this.types()[0]?.type ?? 'rss');
  protected readonly schema = computed(
    () => this.types().find((t) => t.type === this.type())?.schema,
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

  protected readonly supportsKey = computed(() => KEY_TYPES.has(this.type()));
  /** A key is stored on the server for the edited source. */
  protected readonly keyStored = computed(
    () => !!this.data.source?.accessKeySet && this.type() === this.data.source.type,
  );
  protected readonly keyMode = signal<KeyMode>(this.data.source?.accessKeySet ? 'keep' : 'replace');
  /** The typed key; never prefilled, the server does not return it. */
  protected readonly accessKey = signal('');
  protected readonly keyError = signal('');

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
    this.presetApplied.set(false);
    this.configErrors.set({});
    this.keyError.set('');
  }

  protected applyZenitHostingPreset(): void {
    if (!this.types().some((t) => t.type === 'context')) {
      this.types.update((list) => [...list, { type: 'context', schema: FALLBACK_CONTEXT }]);
    }
    this.type.set('context');
    this.presetApplied.set(true);
    this.model.update((m) => ({
      ...m,
      name: m.name.trim() ? m.name : 'Zenit-Hosting Kontext-Feed',
      minutes: 15,
      autoIdeas: true,
    }));
    if (this.fields().some((f) => f.key === 'autoSuggestCampaigns')) {
      this.config.update((c) => ({
        ...c,
        autoSuggestCampaigns: true,
      }));
    }
    this.configErrors.set({});
    this.keyError.set('');
  }

  protected placeholder(c: SchemaField): string | null {
    if (this.type() === 'context') {
      if (c.key === 'url') {
        return 'https://zenit-hosting.de/api/zenitcast/context.json';
      }
      if (c.key === 'fallbackRssUrl') {
        return 'https://zenit-hosting.de/feed.xml';
      }
    }
    return c.default !== undefined ? String(c.default) : null;
  }

  protected setKey(value: string): void {
    this.accessKey.set(value);
    this.keyError.set('');
  }

  protected setKeyMode(mode: KeyMode): void {
    this.keyMode.set(mode);
    this.accessKey.set('');
    this.keyError.set('');
  }

  /** Shows the key field and moves the focus there, since the clicked button goes away. */
  protected replaceKey(): void {
    this.setKeyMode('replace');
    afterNextRender(() => document.getElementById('src-key')?.focus(), {
      injector: this.injector,
    });
  }

  /**
   * The accessKey part of the request body: a key to set, null to remove the stored one,
   * or undefined to leave it as is. Sets keyError and returns false when the key is not valid.
   */
  private keyChange(): { ok: boolean; value?: string | null } {
    if (!this.supportsKey()) {
      return { ok: true };
    }
    const mode = this.keyMode();
    const key = mode === 'replace' ? this.accessKey().trim() : '';
    if (mode === 'remove') {
      return this.keyStored() ? { ok: true, value: null } : { ok: true };
    }
    // An empty field in replace mode keeps the stored key.
    const willHaveKey = key !== '' || this.keyStored();
    let error = '';
    if (key && key.length > MAX_KEY_LENGTH) {
      error = KEY_LENGTH_ERROR;
    } else if (key && !/^[\x21-\x7e]+$/.test(key)) {
      error = KEY_CHARS_ERROR;
    } else if (willHaveKey && /^http:\/\//i.test(String(this.config()['url'] ?? '').trim())) {
      error = KEY_HTTPS_ERROR;
    }
    this.keyError.set(error);
    if (error) {
      return { ok: false };
    }
    return key ? { ok: true, value: key } : { ok: true };
  }

  protected setValue(key: string, value: string | boolean): void {
    this.config.update((c) => ({ ...c, [key]: value }));
    if (key === 'url') {
      this.keyError.set('');
    }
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
    const key = this.keyChange();
    const configValid = Object.keys(errors).length === 0 && key.ok;
    await submit(this.f, async () => {
      if (!configValid) {
        return;
      }
      const m = this.model();
      const base =
        this.type() === this.data.source?.type
          ? this.data.source.config
          : this.presetApplied() && this.fields().some((f) => f.key === 'autoSuggestCampaigns')
            ? { autoSuggestCampaigns: true }
            : {};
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
      if (key.value !== undefined) {
        body.accessKey = key.value;
      }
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
        const keyDetail =
          e instanceof ApiError ? e.details.find((d) => d.path === 'accessKey') : undefined;
        if (keyDetail && this.supportsKey()) {
          this.keyError.set(keyDetail.message);
          this.error.set(e instanceof ApiError ? e.message : errorMessage(e));
        } else {
          this.error.set(errorMessage(e));
        }
      } finally {
        this.busy.set(false);
      }
    });
  }
}

/** The server's types, or the fallbacks; rss/context without schema get the built-in fields. */
function withFallbacks(types: SourceType[] | null, current?: string): SourceType[] {
  const list = (types?.length ? types : FALLBACK_TYPES).map((t) => {
    if (t.type === 'rss' && !t.schema?.properties) {
      return {
        ...t,
        schema: {
          ...FALLBACK_RSS,
          ...t.schema,
          properties: FALLBACK_RSS.properties,
          required: ['url'],
        },
      };
    }
    if (t.type === 'context' && !t.schema?.properties) {
      return {
        ...t,
        schema: {
          ...FALLBACK_CONTEXT,
          ...t.schema,
          properties: FALLBACK_CONTEXT.properties,
          required: ['url'],
        },
      };
    }
    return t;
  });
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
    ZAlert,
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
                      <button zBtn="ghost" size="sm" type="button" (click)="selectedId.set(s.id)">
                        {{ s.name }}
                      </button>
                    </td>
                    <td>
                      {{ typeLabel(s.type) }}
                      @if (s.contextCount !== undefined) {
                        <br /><span class="z-muted">{{ contextSummary(s) }}</span>
                      }
                    </td>
                    <td>
                      @if (s.syncHealth; as h) {
                        <div class="app-stack--tight">
                          <div class="app-tags">
                            <z-badge [status]="syncStatus(h).badge" dot>
                              {{ syncStatus(h).label }}
                              @if (h.status === 'error' && h.consecutiveFailures > 0) {
                                ({{ count(h.consecutiveFailures) }}×)
                              }
                            </z-badge>
                            @if (h.usingFallback && h.status !== 'degraded') {
                              <z-badge status="warning" dot>RSS-Fallback</z-badge>
                            }
                            @if (!s.enabled) {
                              <z-badge status="neutral" dot>Pausiert</z-badge>
                            }
                          </div>
                          @if (hasSyncMetrics(h)) {
                            <span class="z-muted">{{ syncSummary(h) }}</span>
                          }
                        </div>
                      } @else if (s.lastError) {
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
          <button zPanelActions zBtn="ghost" size="sm" type="button" (click)="selectedId.set(null)">
            Schließen
          </button>
          @if (s.lastError) {
            <p class="app-text z-muted app-panel-inset">
              Letzter Fehler: <span class="z-mono">{{ s.lastError }}</span>
            </p>
          }
          @if (s.syncHealth; as h) {
            <div class="app-panel-inset">
              <h3 class="app-subheading">Sync-Health</h3>
              <dl class="app-facts">
                <dt>Status</dt>
                <dd>
                  <z-badge [status]="syncStatus(h).badge" dot>{{ syncStatus(h).label }}</z-badge>
                  @if (h.usingFallback) {
                    <span class="z-muted"> (RSS-2.0-Fallback aktiv)</span>
                  }
                </dd>
                @if (h.consecutiveFailures > 0) {
                  <dt>Fehlversuche in Folge</dt>
                  <dd class="z-mono">{{ count(h.consecutiveFailures) }}</dd>
                }
                <dt>Kennzahlen</dt>
                <dd class="z-mono">{{ syncSummary(h) }}</dd>
                <dt>Letzter Erfolg</dt>
                <dd class="z-mono">{{ date(h.lastSuccessAt) }}</dd>
                @if (h.lastFallbackAt) {
                  <dt>Letzter Fallback</dt>
                  <dd class="z-mono">{{ date(h.lastFallbackAt) }}</dd>
                }
                @if (
                  h.lastDurationMs !== undefined &&
                  (h.lastDurationMs > 0 || h.totalSyncs > 0 || h.totalErrors > 0)
                ) {
                  <dt>Letzte Dauer</dt>
                  <dd class="z-mono">{{ duration(h.lastDurationMs) }}</dd>
                }
              </dl>
            </div>
          }
          @if (s.contextCount !== undefined) {
            <div class="app-panel-inset">
              <h3 class="app-subheading">Hintergrundwissen</h3>
              @if (s.lastError && s.contextUpdatedAt) {
                <z-alert status="warning" title="Hintergrundwissen nicht aktuell" icon="warning">
                  Der letzte Abruf ist fehlgeschlagen. Die Prompts verwenden weiter den Stand vom
                  {{ date(s.contextUpdatedAt) }}. Prüfe den Feed oder deaktiviere die Quelle.
                </z-alert>
              }
              <dl class="app-facts">
                <dt>Anzahl Hintergrund-Einträge</dt>
                <dd>{{ count(s.contextCount) }}</dd>
                <dt>Stand vom</dt>
                <dd class="z-mono">
                  {{ s.contextUpdatedAt ? date(s.contextUpdatedAt) : 'Noch nicht abgerufen' }}
                </dd>
              </dl>
              <p class="app-text z-muted">
                Aktive Einträge fließen als Hintergrundwissen in die Prompts für Ideen und Entwürfe.
                Format: <span class="z-mono">{{ docRef }}</span>.
              </p>
            </div>
            @if (context.error()) {
              <app-load-error [error]="context.error()" (retry)="context.reload()" />
            } @else if (context.isLoading()) {
              <app-loading label="Hintergrundwissen wird geladen" />
            } @else if ((context.value()?.entries ?? []).length > 0) {
              <z-table-container ariaLabel="Hintergrundwissen der Quelle">
                <table zTable>
                  <thead>
                    <tr>
                      <th>Titel</th>
                      <th>Gültig bis</th>
                      <th>Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (e of context.value()?.entries; track e.id) {
                      <tr>
                        <td>
                          @if (e.url) {
                            <a [href]="e.url" target="_blank" rel="noopener">{{ e.title }}</a>
                          } @else {
                            {{ e.title }}
                          }
                        </td>
                        <td class="z-mono">
                          {{ e.validUntil ? date(e.validUntil) : 'unbegrenzt' }}
                        </td>
                        <td>
                          @if (e.active) {
                            <z-badge status="success" dot>Aktiv</z-badge>
                          } @else {
                            <z-badge status="neutral" dot>Abgelaufen</z-badge>
                          }
                        </td>
                      </tr>
                    }
                  </tbody>
                </table>
              </z-table-container>
            }
            <h3 class="app-subheading app-panel-inset">Einträge</h3>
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
                    @if (session.hasRole('EDITOR')) {
                      <th><span class="z-visually-hidden">Aktionen</span></th>
                    }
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
                      @if (session.hasRole('EDITOR')) {
                        <td>
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [loading]="generating() === item.id"
                            (click)="generateIdeas(s, item)"
                          >
                            Ideen erzeugen<span class="z-visually-hidden"> {{ item.title }}</span>
                          </button>
                        </td>
                      }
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

  protected readonly polling = signal<string | null>(null);
  /** The item whose ideas are being requested. */
  protected readonly generating = signal<string | null>(null);

  protected readonly sources = resource({
    loader: ({ abortSignal }) => this.api.sources(abortSignal),
  });
  private readonly campaigns = resource({
    loader: ({ abortSignal }) => this.api.campaigns(abortSignal),
  });
  private readonly types = resource({
    loader: ({ abortSignal }) => this.api.sourceTypes(abortSignal),
  });
  protected readonly selectedId = signal<string | null>(null);
  /** The selected source as last loaded, so counts and errors follow a reload. */
  protected readonly selected = computed(
    () =>
      (this.sources.hasValue() ? this.sources.value() : []).find(
        (s) => s.id === this.selectedId(),
      ) ?? null,
  );
  protected readonly items = resource({
    params: () => this.selectedId() ?? undefined,
    loader: ({ params, abortSignal }) => this.api.sourceItems(params, 20, abortSignal),
  });

  /** Background knowledge of the selected source, for context feeds only. */
  protected readonly context = resource({
    params: () => {
      const s = this.selected();
      return s && s.contextCount !== undefined ? s.id : undefined;
    },
    loader: ({ params, abortSignal }) => this.api.sourceContext(params, abortSignal),
  });

  protected readonly date = formatDateTime;
  protected readonly count = formatNumber;
  protected readonly duration = formatDuration;
  protected readonly docRef = CONTEXT_FEED_DOC;
  protected readonly hasSources = computed(() => (this.sources.value() ?? []).length > 0);

  protected syncStatus(h: SourceSyncHealth) {
    return statusOf(SOURCE_SYNC_HEALTH, h.status);
  }

  protected hasSyncMetrics(h: SourceSyncHealth): boolean {
    return (
      h.totalSyncs > 0 ||
      h.totalFallbackSyncs > 0 ||
      h.totalDeduplicated > 0 ||
      h.totalErrors > 0 ||
      (h.lastDurationMs !== undefined && h.lastDurationMs > 0)
    );
  }

  protected syncSummary(h: SourceSyncHealth): string {
    const parts = [`${formatNumber(h.totalSyncs)} ${h.totalSyncs === 1 ? 'Sync' : 'Syncs'}`];
    if (h.totalFallbackSyncs > 0) {
      parts.push(`${formatNumber(h.totalFallbackSyncs)} Fallback`);
    }
    if (h.totalDeduplicated > 0) {
      parts.push(`${formatNumber(h.totalDeduplicated)} dedupliziert`);
    }
    if (h.totalErrors > 0) {
      parts.push(`${formatNumber(h.totalErrors)} Fehler`);
    }
    if (
      h.lastDurationMs !== undefined &&
      (h.lastDurationMs > 0 || h.totalSyncs > 0 || h.totalErrors > 0)
    ) {
      parts.push(formatDuration(h.lastDurationMs));
    }
    return parts.join(' · ');
  }

  protected typeLabel(type: string): string {
    return sourceTypeLabel(this.types.hasValue() ? this.types.value() : null, type);
  }

  /** Short summary of the background knowledge of a context feed for the list. */
  protected contextSummary(s: Source): string {
    const n = s.contextCount ?? 0;
    const entries = `${formatNumber(n)} Hintergrund-${n === 1 ? 'Eintrag' : 'Einträge'}`;
    if (!s.contextUpdatedAt) {
      return `${entries}, noch nicht abgerufen`;
    }
    // After a failed poll the old snapshot stays in use; show its age.
    return s.lastError ? `${entries}, Stand vom ${formatDateTime(s.contextUpdatedAt)}` : entries;
  }

  protected platforms(list: string[] | null | undefined): string {
    const items = list ?? [];
    return items.length ? items.map(platformName).join(', ') : '–';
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
      const n = result.newItems;
      this.toast.success(
        `${formatNumber(n)} ${n === 1 ? 'neuer Eintrag' : 'neue Einträge'} aus ${source.name}`,
      );
      this.sources.reload();
      if (this.selected()?.id === source.id) {
        this.items.reload();
        this.context.reload();
      }
    } catch (e) {
      this.toast.error(`Abruf fehlgeschlagen: ${errorMessage(e)}`);
    } finally {
      this.polling.set(null);
    }
  }

  /**
   * Requests ideas for one item, e.g. when the automatic job failed or never ran. The job runs
   * in the background; the result shows up under Ideen.
   */
  protected async generateIdeas(source: Source, item: SourceItem): Promise<void> {
    this.generating.set(item.id);
    try {
      await this.api.generateItemIdeas(source.id, item.id);
      this.toast.success(`Ideen für ${item.title} werden erzeugt`);
    } catch (e) {
      this.toast.error(`Ideen nicht angefordert: ${errorMessage(e)}`);
    } finally {
      this.generating.set(null);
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
            this.selectedId.set(null);
          }
          this.toast.success(`Quelle ${source.name} gelöscht`);
          this.sources.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
