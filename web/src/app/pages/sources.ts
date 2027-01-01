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
import { FormField, form, min, required, submit, validate } from '@angular/forms/signals';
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
import { formatDateTime, formatNumber, platformName, splitList } from '../core/format';
import { Campaign, Source, SourceInput, SourceItem, SourceType } from '../core/models';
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

type SourceStatusFilter = 'all' | 'enabled' | 'paused' | 'error';

const SECRET_BEARER_RE = /\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]{8,}/gi;
const SECRET_URL_CRED_RE = /(https?:\/\/)[^/\s:@]+:[^/\s@]+@/gi;
const SECRET_PARAM_RE =
  /([?&;](?:token|access_?token|api_?key|apikey|secret|password|passwd|auth|key)=)[^&#\s]+/gi;
const SECRET_KV_RE =
  /\b((?:access[_-]?key|api[_-]?key|secret|password|token)\s*[:=]\s*["']?)[^\s"',;]{6,}/gi;
const MAX_ERROR_LEN = 240;

/** Redacts likely credentials and caps error length before displaying upstream failures. */
function sanitizePollError(raw: string | null | undefined): string {
  const cleaned = (raw ?? 'Unbekannter Fehler')
    .replace(SECRET_URL_CRED_RE, '$1[entfernt]@')
    .replace(SECRET_BEARER_RE, '$1 [entfernt]')
    .replace(SECRET_PARAM_RE, '$1[entfernt]')
    .replace(SECRET_KV_RE, '$1[entfernt]')
    .replace(/\s+/g, ' ')
    .trim();
  if (!cleaned) {
    return 'Unbekannter Fehler';
  }
  return cleaned.length > MAX_ERROR_LEN ? `${cleaned.slice(0, MAX_ERROR_LEN - 1)}…` : cleaned;
}

interface PollFeedback {
  sourceId: string;
  isAll?: boolean;
  kind: 'success' | 'error';
  title: string;
  message: string;
  failures?: { sourceId: string; name: string; error: string }[];
}

function safeNumber(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return '–';
  }
  return formatNumber(value);
}

const MINUTE_NS = 60 * 1e9;

/** Used when GET /api/sources/types fails or returns no schema for rss. */
const FALLBACK_RSS: JsonSchema = {
  title: 'RSS- oder Atom-Feed',
  type: 'object',
  required: ['url'],
  properties: { url: { type: 'string', title: 'Feed-Adresse', pattern: '^https?://\\S+$' } },
};
/** Used when GET /api/sources/types fails or returns no schema for sitemap. */
const FALLBACK_SITEMAP: JsonSchema = {
  title: 'XML-Sitemap',
  type: 'object',
  required: ['url'],
  properties: { url: { type: 'string', title: 'Sitemap-Adresse', pattern: '^https?://\\S+$' } },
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
const KEY_LENGTH_ERROR = `Der Zugangsschlüssel ist zu lang (höchstens ${MAX_KEY_LENGTH} Zeichen).`;

/** keep: leave the stored key as is; replace: send the typed key (if any); remove: delete it. */
type KeyMode = 'keep' | 'replace' | 'remove';

const FALLBACK_TYPES: SourceType[] = [
  { type: 'rss', schema: FALLBACK_RSS },
  { type: 'sitemap', schema: FALLBACK_SITEMAP },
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
  styles: [
    `
      .src-toggle-row {
        display: inline-flex;
        align-items: center;
        gap: var(--space-2);
      }
    `,
  ],
  template: `
    <z-dialog [title]="data.source ? 'Quelle bearbeiten' : 'Quelle anlegen'">
      <form id="source-form" class="app-form" novalidate (submit)="$event.preventDefault(); save()">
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
                    [attr.aria-describedby]="supportsKey() ? 'src-key-hint' : null"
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
          <input zInput mono id="src-interval" type="number" step="1" [formField]="f.minutes" />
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
        <div class="src-toggle-row">
          <z-toggle [formField]="f.enabled" ariaLabelledby="src-enabled-label" />
          <span id="src-enabled-label">Aktiv</span>
        </div>
        <div class="src-toggle-row">
          <z-toggle [formField]="f.autoIdeas" ariaLabelledby="src-auto-ideas-label" />
          <span id="src-auto-ideas-label">Ideen automatisch erzeugen</span>
        </div>
        <div class="src-toggle-row">
          <z-toggle [formField]="f.autoApprove" ariaLabelledby="src-auto-approve-label" />
          <span id="src-auto-approve-label">Auto-Freigabe (Entwürfe ohne Prüfung freigeben)</span>
        </div>
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="source-form" [loading]="busy()">
          Speichern
        </button>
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
  protected readonly docRef = CONTEXT_FEED_DOC;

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
    min(p.minutes, 1, { message: 'Gib eine ganze Zahl ab 1 Minute ein.' });
    validate(p.minutes, ({ value }) => {
      const v = value();
      if (!Number.isFinite(v) || !Number.isInteger(v) || v < 1) {
        return { kind: 'min', message: 'Gib eine ganze Zahl ab 1 Minute ein.' };
      }
      if (v * MINUTE_NS > Number.MAX_SAFE_INTEGER) {
        return { kind: 'max', message: 'Das Abrufintervall ist zu groß.' };
      }
      return undefined;
    });
  });

  protected setType(type: string): void {
    this.type.set(type);
    this.accessKey.set('');
    this.keyMode.set(this.data.source?.accessKeySet && type === this.data.source.type ? 'keep' : 'replace');
    this.configErrors.set({});
    this.keyError.set('');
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
    if (this.busy()) {
      return;
    }
    const errors = schemaErrors(this.fields(), this.config());
    this.configErrors.set(errors);
    const key = this.keyChange();
    const configValid = Object.keys(errors).length === 0 && key.ok;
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
      if (key.value !== undefined) {
        body.accessKey = key.value;
      }
      this.busy.set(true);
      this.ref.disableClose = true;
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
        this.ref.disableClose = false;
      }
    });
  }
}

/** The server's types, or the fallbacks; rss without schema gets the built-in fields. */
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
    if (t.type === 'sitemap' && !t.schema?.properties) {
      return {
        ...t,
        schema: {
          ...FALLBACK_SITEMAP,
          ...t.schema,
          properties: FALLBACK_SITEMAP.properties,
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
    ZField,
    ZIcon,
    ZInput,
    ZPageHeader,
    ZPanel,
    ZPanelActions,
    ZSelect,
    ZTable,
    ZTableContainer,
    ZTooltip,
    Z_MENU,
  ],
  styles: [
    `
      .src-toolbar {
        display: grid;
        gap: var(--space-3);
      }

      .src-health-bar {
        display: flex;
        flex-wrap: wrap;
        align-items: center;
        gap: var(--space-2);
      }

      .src-pill {
        display: inline-flex;
        align-items: center;
        gap: var(--space-2);
        min-block-size: var(--control-sm);
        padding-block: var(--space-1);
        padding-inline: var(--space-3);
        border: 0.0625rem solid var(--border-control);
        border-radius: var(--radius-full);
        background: var(--surface);
        color: var(--text);
        font: inherit;
        cursor: pointer;
        transition:
          background 0.15s ease,
          border-color 0.15s ease;
      }

      .src-pill:hover {
        background: var(--surface-hover);
      }

      .src-pill:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
      }

      .src-pill--active {
        background: var(--accent-subtle);
        border-color: var(--accent);
      }

      .src-pill--enabled.src-pill--active {
        background: var(--success-subtle);
        border-color: var(--success);
      }

      .src-pill--error.src-pill--active {
        background: var(--danger-subtle);
        border-color: var(--danger);
      }

      .src-pill--paused.src-pill--active {
        background: var(--surface-raised);
        border-color: var(--text-muted);
      }

      .src-pill__dot {
        inline-size: var(--space-2);
        block-size: var(--space-2);
        border-radius: var(--radius-full);
        background: var(--text-muted);
        flex: 0 0 auto;
      }

      .src-pill--enabled .src-pill__dot {
        background: var(--success);
      }

      .src-pill--error .src-pill__dot {
        background: var(--danger);
      }

      .src-pill__count {
        font-family: var(--font-mono);
        font-variant-numeric: tabular-nums;
        color: var(--text-muted);
      }

      .src-pill--active .src-pill__count {
        color: var(--text);
      }

      .src-failure-list {
        margin: var(--space-2) 0 0;
        padding-inline-start: var(--space-5);
        display: grid;
        gap: var(--space-1);
      }

      .src-filters {
        display: flex;
        flex-wrap: wrap;
        align-items: flex-end;
        gap: var(--space-3);
      }

      .src-search {
        flex: 1 1 24ch;
        min-inline-size: 0;
      }

      .src-status-filter {
        flex: 0 1 22ch;
        min-inline-size: 16ch;
      }

      .src-filter-status {
        margin: 0;
        color: var(--text-muted);
      }

      .src-name-btn {
        white-space: normal;
        text-align: start;
      }

      .src-row--selected {
        background: var(--surface-raised);
      }

      .src-detail-actions {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .src-alert-actions {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        margin-block-start: var(--space-2);
      }

      @media (width < 40rem) {
        .src-health-bar {
          gap: var(--space-1);
        }

        .src-pill {
          padding-inline: var(--space-2);
          gap: var(--space-1);
        }

        .src-search,
        .src-status-filter {
          flex-basis: 100%;
          inline-size: 100%;
        }

        .src-detail-actions {
          inline-size: 100%;
          justify-content: flex-start;
        }
      }
    `,
  ],
  template: `
    <z-page-header
      title="Quellen"
      sub="Feeds, Releases, Statusseiten und Angebote, aus denen Ideen entstehen."
    >
      <button
        zBtn="ghost"
        type="button"
        [loading]="sources.isLoading()"
        [disabled]="sources.isLoading()"
        (click)="refreshAll()"
      >
        Aktualisieren
      </button>
      @if (session.isAdmin()) {
        <button zBtn="primary" type="button" (click)="edit(null)">Quelle anlegen</button>
      }
    </z-page-header>
    @if (sources.error()) {
      <app-load-error [error]="sources.error()" (retry)="sources.reload()" />
    } @else if (sources.isLoading() && !sources.hasValue()) {
      <app-loading label="Quellen werden geladen" />
    } @else {
      @if (pollFeedback(); as fb) {
        <z-alert
          [attr.role]="fb.kind === 'error' ? 'alert' : 'status'"
          [status]="fb.kind === 'error' ? 'danger' : 'success'"
          [title]="fb.title"
          [icon]="fb.kind === 'error' ? 'error' : 'check_circle'"
        >
          {{ fb.message }}
          @if (fb.failures && fb.failures.length > 0) {
            <ul class="src-failure-list">
              @for (f of fb.failures; track f.sourceId) {
                <li>
                  <strong>{{ f.name }}:</strong> <span class="z-mono">{{ f.error }}</span>
                </li>
              }
            </ul>
          }
          <div class="src-alert-actions">
            @if (fb.kind === 'error' && session.hasRole('EDITOR')) {
              @if (fb.isAll) {
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="pollingAll()"
                  [disabled]="pollingAll() || hasActivePoll() || enabledSourceCount() === 0"
                  (click)="pollAll()"
                >
                  Erneut abrufen
                </button>
              } @else {
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="isPolling(fb.sourceId)"
                  [disabled]="isPolling(fb.sourceId) || pollingAll()"
                  (click)="retryPoll(fb.sourceId)"
                >
                  Erneut abrufen
                </button>
              }
            }
            <button zBtn="ghost" size="sm" type="button" (click)="pollFeedback.set(null)">
              Schließen
            </button>
          </div>
        </z-alert>
      }
      <div
        class="z-visually-hidden"
        role="status"
        aria-live="polite"
        data-testid="sources-poll-status"
      >
        {{ pollAnnouncement() }}
      </div>
      @if (allSources().length > 0) {
        <div class="src-toolbar">
          <div class="src-health-bar" role="group" aria-label="Status-Übersicht">
            <button
              type="button"
              class="src-pill"
              [class.src-pill--active]="statusFilter() === 'all'"
              [attr.aria-pressed]="statusFilter() === 'all'"
              (click)="toggleStatusFilter('all')"
            >
              <span>Alle</span>{{ ' ' }}<span class="src-pill__count">{{ count(healthCounts().all) }}</span>
            </button>
            <button
              type="button"
              class="src-pill src-pill--enabled"
              [class.src-pill--active]="statusFilter() === 'enabled'"
              [attr.aria-pressed]="statusFilter() === 'enabled'"
              (click)="toggleStatusFilter('enabled')"
            >
              <span class="src-pill__dot" aria-hidden="true"></span>
              <span>Aktiv</span>{{ ' ' }}<span class="src-pill__count">{{ count(healthCounts().enabled) }}</span>
            </button>
            <button
              type="button"
              class="src-pill src-pill--error"
              [class.src-pill--active]="statusFilter() === 'error'"
              [attr.aria-pressed]="statusFilter() === 'error'"
              (click)="toggleStatusFilter('error')"
            >
              <span class="src-pill__dot" aria-hidden="true"></span>
              <span>Fehler</span>{{ ' ' }}<span class="src-pill__count">{{ count(healthCounts().error) }}</span>
            </button>
            <button
              type="button"
              class="src-pill src-pill--paused"
              [class.src-pill--active]="statusFilter() === 'paused'"
              [attr.aria-pressed]="statusFilter() === 'paused'"
              (click)="toggleStatusFilter('paused')"
            >
              <span class="src-pill__dot" aria-hidden="true"></span>
              <span>Pausiert</span>{{ ' ' }}<span class="src-pill__count">{{ count(healthCounts().paused) }}</span>
            </button>
          </div>
          <div class="src-filters" role="group" aria-label="Quellen filtern">
            <z-field label="Suche" for="sources-search" class="src-search">
              <input
                zInput
                id="sources-search"
                type="search"
                [value]="query()"
                (input)="query.set($any($event.target).value)"
                placeholder="Name, Typ oder Plattform suchen"
              />
            </z-field>
            <z-field label="Status" for="sources-status" class="src-status-filter">
              <z-select size="sm">
                <select
                  id="sources-status"
                  [value]="statusFilter()"
                  (change)="statusFilter.set($any($event.target).value)"
                >
                  <option value="all">Alle Status</option>
                  <option value="enabled">Aktiv</option>
                  <option value="paused">Pausiert</option>
                  <option value="error">Fehler</option>
                </select>
              </z-select>
            </z-field>
            @if (hasFilters()) {
              <button zBtn="ghost" size="sm" type="button" (click)="resetFilters()">
                Filter zurücksetzen
              </button>
            }
          </div>
          <p class="app-text src-filter-status" role="status" aria-live="polite">
            {{ filterSummary() }}
          </p>
        </div>
      }
      <z-panel title="Alle Quellen" headingLevel="2" flush>
        @if (session.hasRole('EDITOR')) {
          <div zPanelActions class="src-detail-actions">
            <button
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="pollingAll()"
              [disabled]="
                pollingAll() ||
                hasActivePoll() ||
                enabledSourceCount() === 0 ||
                sources.isLoading()
              "
              (click)="pollAll()"
            >
              Alle abrufen
            </button>
          </div>
        }
        @if (allSources().length === 0) {
          <z-empty-state title="Noch keine Quelle">
            Lege einen Feed, eine Statusseite oder eine andere Quelle an, damit Ideen entstehen.
            @if (session.isAdmin()) {
              <button zEmptyAction zBtn="secondary" type="button" (click)="edit(null)">
                Quelle anlegen
              </button>
            }
          </z-empty-state>
        } @else if (filteredSources().length === 0) {
          <z-empty-state title="Keine Quelle passt zum Filter">
            Passe Suchbegriff oder Statusfilter an, um Quellen anzuzeigen.
            <button zEmptyAction zBtn="secondary" type="button" (click)="resetFilters()">
              Filter zurücksetzen
            </button>
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Quellen">
            <table zTable>
              <caption class="z-visually-hidden">
                Konfigurierte Quellen mit Status und letztem Abruf
              </caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Typ</th>
                  <th scope="col">Status</th>
                  <th scope="col">Zuletzt abgerufen</th>
                  <th scope="col">Plattformen</th>
                  <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (s of filteredSources(); track s.id) {
                  <tr [class.src-row--selected]="selectedId() === s.id">
                    <td>
                      <button
                        zBtn="ghost"
                        size="sm"
                        type="button"
                        class="src-name-btn"
                        [attr.aria-pressed]="selectedId() === s.id"
                        (click)="selectedId.set(s.id)"
                      >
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
                      @if (s.lastError) {
                        <z-badge status="danger" dot>Fehler</z-badge>
                      } @else if (s.enabled) {
                        <z-badge status="success" dot>Aktiv</z-badge>
                      } @else {
                        <z-badge status="neutral" dot>Pausiert</z-badge>
                      }
                    </td>
                    <td class="z-mono">{{ polledDate(s.lastPolledAt) }}</td>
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
                            [loading]="isPolling(s.id)"
                            [disabled]="isPolling(s.id) || pollingAll() || deletingId() === s.id"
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
                            [disabled]="deletingId() === s.id"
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
                              <button
                                zMenuItem
                                icon="delete"
                                danger
                                [disabled]="deletingId() !== null"
                                (triggered)="remove(s)"
                              >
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
          <div zPanelActions class="src-detail-actions">
            @if (session.hasRole('EDITOR')) {
              <button
                zBtn="secondary"
                size="sm"
                type="button"
                [loading]="isPolling(s.id)"
                [disabled]="isPolling(s.id) || pollingAll() || deletingId() === s.id"
                (click)="poll(s)"
              >
                Jetzt abrufen
              </button>
            }
            <button zBtn="ghost" size="sm" type="button" (click)="selectedId.set(null)">
              Schließen
            </button>
          </div>
          @if (s.lastError) {
            <div class="app-panel-inset">
              <z-alert role="alert" status="danger" title="Letzter Abruf fehlgeschlagen" icon="error">
                <span class="z-mono">{{ sanitizeError(s.lastError) }}</span>
              </z-alert>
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
            } @else if (context.isLoading() && !context.hasValue()) {
              <app-loading label="Hintergrundwissen wird geladen" />
            } @else if ((context.value()?.entries ?? []).length === 0) {
              <z-empty-state title="Noch kein Hintergrundwissen">
                Rufe den Kontext-Feed ab, um aktive Hintergrund-Einträge zu laden.
              </z-empty-state>
            } @else {
              <z-table-container ariaLabel="Hintergrundwissen der Quelle">
                <table zTable>
                  <caption class="z-visually-hidden">
                    Hintergrund-Einträge der Quelle {{ s.name }}
                  </caption>
                  <thead>
                    <tr>
                      <th scope="col">Titel</th>
                      <th scope="col">Gültig bis</th>
                      <th scope="col">Status</th>
                    </tr>
                  </thead>
                  <tbody>
                    @for (e of context.value()?.entries; track e.id) {
                      <tr>
                        <td>
                          @if (safeUrl(e.url); as url) {
                            <a [href]="url" target="_blank" rel="noopener noreferrer"
                              >{{ e.title
                              }}<span class="z-visually-hidden"> (öffnet in neuem Tab)</span></a
                            >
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
          } @else if (items.isLoading() && !items.hasValue()) {
            <app-loading label="Einträge werden geladen" />
          } @else if ((items.value() ?? []).length === 0) {
            <z-empty-state title="Keine Einträge">
              Rufe die Quelle ab, um Einträge zu laden.
              @if (session.hasRole('EDITOR')) {
                <button
                  zEmptyAction
                  zBtn="secondary"
                  type="button"
                  [loading]="isPolling(s.id)"
                  [disabled]="isPolling(s.id) || pollingAll() || deletingId() === s.id"
                  (click)="poll(s)"
                >
                  Jetzt abrufen
                </button>
              }
            </z-empty-state>
          } @else {
            <z-table-container ariaLabel="Einträge der Quelle">
              <table zTable>
                <caption class="z-visually-hidden">
                  Zuletzt abgerufene Einträge der Quelle {{ s.name }}
                </caption>
                <thead>
                  <tr>
                    <th scope="col">Titel</th>
                    <th scope="col">Veröffentlicht</th>
                    @if (session.hasRole('EDITOR')) {
                      <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                    }
                  </tr>
                </thead>
                <tbody>
                    @for (item of items.value(); track item.id) {
                      <tr>
                        <td>
                          @if (safeUrl(item.url); as url) {
                            <a [href]="url" target="_blank" rel="noopener noreferrer"
                              >{{ item.title
                              }}<span class="z-visually-hidden"> (öffnet in neuem Tab)</span></a
                            >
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
                            [loading]="isGenerating(item.id)"
                            [disabled]="isGenerating(item.id)"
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

  protected readonly pollingIds = signal<ReadonlySet<string>>(new Set());
  protected readonly hasActivePoll = computed(() => this.pollingIds().size > 0);
  protected readonly pollingAll = signal(false);

  protected isPolling(id: string): boolean {
    return this.pollingIds().has(id);
  }
  protected readonly deletingId = signal<string | null>(null);
  protected readonly query = signal('');
  protected readonly statusFilter = signal<SourceStatusFilter>('all');
  protected readonly pollFeedback = signal<PollFeedback | null>(null);
  protected readonly pollAnnouncement = signal('');
  protected readonly sanitizeError = sanitizePollError;
  /** The items whose ideas are currently being requested. */
  protected readonly generating = signal<ReadonlySet<string>>(new Set());

  protected isGenerating(id: string): boolean {
    return this.generating().has(id);
  }

  protected readonly sources = resource({
    loader: ({ abortSignal }) => this.api.sources(abortSignal),
  });
  protected readonly allSources = computed(() =>
    this.sources.hasValue() ? (this.sources.value() ?? []) : [],
  );
  protected readonly healthCounts = computed(() => {
    const list = this.allSources();
    let enabled = 0;
    let error = 0;
    let paused = 0;
    for (const s of list) {
      if (s.lastError) {
        error++;
      } else if (s.enabled) {
        enabled++;
      } else {
        paused++;
      }
    }
    return { all: list.length, enabled, error, paused };
  });
  protected readonly enabledSourceCount = computed(
    () => this.allSources().filter((s) => s.enabled).length,
  );
  protected readonly hasFilters = computed(
    () => this.query().trim() !== '' || this.statusFilter() !== 'all',
  );
  protected readonly filteredSources = computed(() => {
    const q = this.query().trim().toLowerCase();
    const status = this.statusFilter();
    return this.allSources().filter((s) => {
      if (status === 'error' && !s.lastError) {
        return false;
      }
      if (status === 'enabled' && (!!s.lastError || !s.enabled)) {
        return false;
      }
      if (status === 'paused' && (!!s.lastError || s.enabled)) {
        return false;
      }
      if (q) {
        const typeText = this.typeLabel(s.type).toLowerCase();
        const platText = (s.targetPlatforms ?? []).map(platformName).join(' ').toLowerCase();
        if (
          !s.name.toLowerCase().includes(q) &&
          !s.type.toLowerCase().includes(q) &&
          !typeText.includes(q) &&
          !platText.includes(q)
        ) {
          return false;
        }
      }
      return true;
    });
  });
  protected readonly filterSummary = computed(() => {
    const total = this.allSources().length;
    const shown = this.filteredSources().length;
    const noun = total === 1 ? 'Quelle' : 'Quellen';
    return this.hasFilters()
      ? `${safeNumber(shown)} von ${safeNumber(total)} ${noun}`
      : `${safeNumber(total)} ${noun}`;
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
    () => this.allSources().find((s) => s.id === this.selectedId()) ?? null,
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
  protected readonly count = safeNumber;
  protected readonly docRef = CONTEXT_FEED_DOC;

  protected safeUrl(url: string | null | undefined): string | null {
    if (!url) {
      return null;
    }
    try {
      const parsed = new URL(url);
      return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : null;
    } catch {
      return null;
    }
  }

  protected toggleStatusFilter(filter: SourceStatusFilter): void {
    if (filter === 'all') {
      this.statusFilter.set('all');
      return;
    }
    this.statusFilter.update((current) => (current === filter ? 'all' : filter));
  }

  protected resetFilters(): void {
    this.query.set('');
    this.statusFilter.set('all');
  }

  protected refreshAll(): void {
    this.sources.reload();
    if (this.campaigns.error()) {
      this.campaigns.reload();
    }
    if (this.types.error()) {
      this.types.reload();
    }
    if (this.selected()) {
      this.items.reload();
      if (this.selected()?.contextCount !== undefined) {
        this.context.reload();
      }
    }
  }

  protected polledDate(value: string | null | undefined): string {
    return value ? formatDateTime(value) : 'Noch nie';
  }

  protected typeLabel(type: string): string {
    return sourceTypeLabel(this.types.hasValue() ? this.types.value() : null, type);
  }

  /** Short summary of the background knowledge of a context feed for the list. */
  protected contextSummary(s: Source): string {
    const n = s.contextCount ?? 0;
    const entries = `${safeNumber(n)} Hintergrund-${n === 1 ? 'Eintrag' : 'Einträge'}`;
    if (!s.contextUpdatedAt) {
      return `${entries}, noch nicht abgerufen`;
    }
    // After a failed poll the old snapshot stays in use; show its age.
    return s.lastError ? `${entries}, Stand vom ${formatDateTime(s.contextUpdatedAt)}` : entries;
  }

  protected platforms(list: string[] | null | undefined): string {
    return list?.length ? list.map(platformName).join(', ') : '–';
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

  protected retryPoll(sourceId: string): void {
    const source = (this.sources.hasValue() ? this.sources.value() : []).find(
      (s) => s.id === sourceId,
    );
    if (source) {
      void this.poll(source);
    }
  }

  protected async pollAll(): Promise<void> {
    if (this.pollingAll() || this.hasActivePoll() || this.enabledSourceCount() === 0) {
      return;
    }
    this.pollingAll.set(true);
    this.pollFeedback.set(null);
    this.pollAnnouncement.set('Alle aktiven Quellen werden abgerufen …');
    try {
      const result = await this.api.pollAllSources();
      const polledText = `${safeNumber(result.polled)} ${result.polled === 1 ? 'Quelle' : 'Quellen'}`;
      const itemsText =
        result.newItems === 0
          ? 'keine neuen Einträge'
          : `${safeNumber(result.newItems)} ${result.newItems === 1 ? 'neuer Eintrag' : 'neue Einträge'}`;
      const failures = (result.results ?? [])
        .filter((item) => !!item.error)
        .map((item) => ({
          sourceId: item.sourceId,
          name: item.name,
          error: sanitizePollError(item.error),
        }));
      if (result.failed > 0) {
        const msg = `${polledText} abgerufen, ${safeNumber(result.failed)} fehlgeschlagen (${itemsText}).`;
        this.pollFeedback.set({
          sourceId: '',
          isAll: true,
          kind: 'error',
          title: 'Abruf teilweise fehlgeschlagen',
          message: msg,
          failures,
        });
        this.pollAnnouncement.set(msg);
        this.toast.error(msg);
      } else {
        const msg = `${polledText} abgerufen (${itemsText}).`;
        this.pollFeedback.set({
          sourceId: '',
          isAll: true,
          kind: 'success',
          title: 'Alle Quellen abgerufen',
          message: msg,
          failures: [],
        });
        this.pollAnnouncement.set(msg);
        this.toast.success(msg);
      }
      this.sources.reload();
      if (this.selected()) {
        this.items.reload();
        if (this.selected()?.contextCount !== undefined) {
          this.context.reload();
        }
      }
    } catch (e) {
      const msg = sanitizePollError(errorMessage(e));
      const full = `Abruf aller Quellen fehlgeschlagen: ${msg}`;
      this.pollFeedback.set({
        sourceId: '',
        isAll: true,
        kind: 'error',
        title: 'Abruf aller Quellen fehlgeschlagen',
        message: msg,
        failures: [],
      });
      this.pollAnnouncement.set(full);
      this.toast.error(full);
    } finally {
      this.pollingAll.set(false);
    }
  }

  protected async poll(source: Source): Promise<void> {
    if (this.isPolling(source.id) || this.pollingAll() || this.deletingId() === source.id) {
      return;
    }
    this.pollingIds.update((prev) => {
      const next = new Set(prev);
      next.add(source.id);
      return next;
    });
    this.pollFeedback.set(null);
    try {
      const result = await this.api.pollSource(source.id);
      const n = result.newItems;
      const msg =
        n === 0
          ? `Keine neuen Einträge in ${source.name} (Stand unverändert).`
          : `${safeNumber(n)} ${n === 1 ? 'neuer Eintrag' : 'neue Einträge'} aus ${source.name}`;
      this.pollFeedback.set({
        sourceId: source.id,
        kind: 'success',
        title: 'Abruf abgeschlossen',
        message: msg,
      });
      this.toast.success(msg);
      this.sources.reload();
      if (this.selected()?.id === source.id) {
        this.items.reload();
        this.context.reload();
      }
    } catch (e) {
      const msg = sanitizePollError(errorMessage(e));
      this.pollFeedback.set({
        sourceId: source.id,
        kind: 'error',
        title: `Abruf fehlgeschlagen: ${source.name}`,
        message: msg,
      });
      this.toast.error(`Abruf fehlgeschlagen: ${msg}`);
      this.sources.reload();
    } finally {
      this.pollingIds.update((prev) => {
        const next = new Set(prev);
        next.delete(source.id);
        return next;
      });
    }
  }

  /**
   * Requests ideas for one item, e.g. when the automatic job failed or never ran. The job runs
   * in the background; the result shows up under Ideen.
   */
  protected async generateIdeas(source: Source, item: SourceItem): Promise<void> {
    if (this.isGenerating(item.id)) {
      return;
    }
    this.generating.update((prev) => {
      const next = new Set(prev);
      next.add(item.id);
      return next;
    });
    try {
      await this.api.generateItemIdeas(source.id, item.id);
      this.toast.success(`Ideen für ${item.title} werden erzeugt`);
    } catch (e) {
      this.toast.error(`Ideen nicht angefordert: ${errorMessage(e)}`);
    } finally {
      this.generating.update((prev) => {
        const next = new Set(prev);
        next.delete(item.id);
        return next;
      });
    }
  }

  protected remove(source: Source): void {
    if (this.deletingId() !== null) {
      return;
    }
    this.dialog
      .confirm({
        title: `Quelle ${source.name} löschen?`,
        body: 'Die Quelle und ihre Einträge werden gelöscht. Bereits erzeugte Ideen bleiben erhalten.',
        confirmLabel: 'Quelle löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok || this.deletingId() !== null) {
          return;
        }
        this.deletingId.set(source.id);
        try {
          await this.api.deleteSource(source.id);
          if (this.selected()?.id === source.id) {
            this.selectedId.set(null);
          }
          if (this.pollFeedback()?.sourceId === source.id) {
            this.pollFeedback.set(null);
          }
          this.toast.success(`Quelle ${source.name} gelöscht`);
          this.sources.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        } finally {
          this.deletingId.set(null);
        }
      });
  }
}
