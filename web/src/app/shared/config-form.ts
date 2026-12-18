import { Component, computed, input, output, signal } from '@angular/core';
import {
  ZBadge,
  ZButton,
  ZDisclosure,
  ZField,
  ZInput,
  ZPanel,
  ZSelect,
  ZToggle,
} from 'zenit-ui';

export type ConfigSchemaNode = Record<string, unknown>;

interface ObjectFieldEntry {
  key: string;
  label: string;
  description: string;
  val: unknown;
  schema: ConfigSchemaNode | null;
  kind: 'boolean' | 'enum' | 'integer' | 'number' | 'string' | 'multiline' | 'string-array' | 'object-array' | 'object';
  options: { value: string; label: string }[];
  min?: number;
  max?: number;
  step?: string;
}

const KNOWN_LABELS: Record<string, string> = {
  // General
  timezone: 'Zeitzone',
  language: 'Sprache',
  llmLogRetentionDays: 'LLM-Log-Aufbewahrung (Tage)',
  auditLogRetentionDays: 'Audit-Log-Aufbewahrung (Tage)',
  // Brand
  name: 'Name',
  description: 'Beschreibung',
  tone: 'Tonalität',
  address: 'Ansprache',
  guidelines: 'Richtlinien',
  forbiddenPhrases: 'Verbotene Formulierungen',
  defaultHashtags: 'Standard-Hashtags',
  products: 'Produkte / Angebote',
  ctas: 'Call-to-Actions (CTAs)',
  examples: 'Beispielbeiträge',
  // LLM
  queue: 'Warteschlange',
  maxParallel: 'Max. parallele Jobs',
  retry: 'Wiederholungen',
  maxAttempts: 'Max. Versuche',
  initialBackoffSeconds: 'Erste Wartezeit (s)',
  multiplier: 'Backoff-Faktor',
  maxBackoffSeconds: 'Max. Wartezeit (s)',
  adapters: 'Adapter',
  preset: 'Preset',
  enabled: 'Aktiviert',
  model: 'Modell',
  timeoutSeconds: 'Timeout (s)',
  routing: 'Routing',
  default: 'Standard',
  strategy: 'Strategie',
  tasks: 'Aufgaben',
  // Platforms
  platforms: 'Plattformen',
  maxLength: 'Max. Länge (Zeichen)',
  hashtags: 'Hashtags',
  max: 'Maximal',
  position: 'Position',
  includeLink: 'Link einfügen',
  notes: 'Hinweise',
  defaultSlots: 'Standard-Zeitslots',
  weekday: 'Wochentag',
  time: 'Uhrzeit',
  // Media
  providers: 'Medien-Anbieter',
  baseUrl: 'Basis-URL',
  defaultImageModel: 'Standard-Bildmodell',
  defaultVideoModel: 'Standard-Videomodell',
  defaultAudioModel: 'Standard-Audiomodell',
  defaultVoiceId: 'Standard-Stimme',
  gcpProjectId: 'GCP-Projekt-ID (Vertex AI)',
  gcpLocation: 'GCP-Region / Location',
  allowPrivate: 'Private Adressen erlauben',
  mcpServers: 'MCP-Server',
  transport: 'Transport',
  url: 'URL',
  command: 'Befehl',
  args: 'Argumente',
  allowedTools: 'Freigegebene Tools (Allowlist)',
  toolMappings: 'Tool-Zuordnungen',
  kind: 'Typ',
  promptArg: 'Prompt-Argument',
  imageArg: 'Bild-Argument',
  modelArg: 'Modell-Argument',
  aspectRatioArg: 'Seitenverhältnis-Argument',
  durationArg: 'Dauer-Argument',
  voiceArg: 'Stimmen-Argument',
  extraArgs: 'Zusatz-Argumente',
  image: 'Bild',
  video: 'Video',
  imageToVideo: 'Image-to-Video',
  audioTts: 'Audio (TTS)',
  audioSfx: 'Audio (SFX)',
  audioMusic: 'Audio (Musik)',
  defaults: 'Standardwerte',
  aspectRatios: 'Seitenverhältnisse',
  audioEnabledByDefault: 'Audio standardmäßig aktiv',
  autoMuxAudioWithVideo: 'Audio automatisch mit Video muxen',
  maxImageMB: 'Max. Bildgröße (MB)',
  maxVideoMB: 'Max. Videogröße (MB)',
  maxAudioMB: 'Max. Audiogröße (MB)',
  maxAssetsPerDraft: 'Max. Medien pro Entwurf',
  retentionDays: 'Aufbewahrung (Tage)',
  brandVisualStyle: 'Marken-Bildstil',
  storage: 'Speicher',
  backend: 'Speicher-Backend',
  s3: 'S3-Einstellungen',
  endpoint: 'S3-Endpoint',
  region: 'Region',
  bucket: 'Bucket',
  prefix: 'Präfix',
  pathStyle: 'Path-Style-URLs',
  localMirror: 'Lokaler Spiegel (Cache)',
  autopilot: 'Autopilot',
  dailyTime: 'Tägliche Uhrzeit (HH:MM)',
  lookbackDays: 'Rückblick-Zeitraum (Tage)',
  maxPostsPerDay: 'Max. Posts pro Tag',
  targetPlatforms: 'Zielplattformen',
  preferredMediaKind: 'Bevorzugter Medientyp',
  useImportedStyle: 'Importierten Markenstil nutzen',
  includeAudio: 'Audio einschließen',
  autoApprove: 'Automatisch freigeben',
  autoSchedule: 'Automatisch einplanen',
  brandStyle: 'Importierter Markenstil',
  templates: 'Prompt-Vorlagen',
};

const MULTILINE_KEYS = new Set([
  'description',
  'notes',
  'brandVisualStyle',
  'visualStyle',
  'prompt',
  'systemPrompt',
  'template',
]);

let nextConfigFormUid = 0;

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function humanLabel(key: string, schema: ConfigSchemaNode | null): string {
  if (schema && typeof schema['title'] === 'string' && schema['title'].trim()) {
    return schema['title'].trim();
  }
  return KNOWN_LABELS[key] ?? key;
}

function schemaDescription(schema: ConfigSchemaNode | null): string {
  return schema && typeof schema['description'] === 'string' ? schema['description'].trim() : '';
}

function schemaOptions(schema: ConfigSchemaNode | null): { value: string; label: string }[] {
  if (!schema) {
    return [];
  }
  if (Array.isArray(schema['enum'])) {
    return schema['enum']
      .filter((v) => v !== null && v !== undefined)
      .map((v) => ({ value: String(v), label: String(v) }));
  }
  if (Array.isArray(schema['oneOf'])) {
    const opts = schema['oneOf']
      .filter((o): o is ConfigSchemaNode => isRecord(o) && o['const'] !== undefined)
      .map((o) => ({
        value: String(o['const']),
        label: typeof o['title'] === 'string' ? o['title'] : String(o['const']),
      }));
    if (opts.length > 0) {
      return opts;
    }
  }
  return [];
}

function schemaType(schema: ConfigSchemaNode | null): string {
  if (!schema) {
    return '';
  }
  const t = schema['type'];
  if (Array.isArray(t)) {
    return String(t.find((x) => x !== 'null') ?? '');
  }
  return typeof t === 'string' ? t : '';
}

function childSchema(parent: ConfigSchemaNode | null, key: string): ConfigSchemaNode | null {
  if (!parent) {
    return null;
  }
  const props = parent['properties'];
  if (isRecord(props) && isRecord(props[key])) {
    return props[key];
  }
  const addl = parent['additionalProperties'];
  if (isRecord(addl)) {
    return addl;
  }
  return null;
}

function itemSchema(parent: ConfigSchemaNode | null): ConfigSchemaNode | null {
  if (!parent) {
    return null;
  }
  return isRecord(parent['items']) ? parent['items'] : null;
}

function defaultForSchema(schema: ConfigSchemaNode | null): unknown {
  if (!schema) {
    return '';
  }
  if ('default' in schema) {
    return structuredClone(schema['default']);
  }
  const t = schemaType(schema);
  if (t === 'boolean') {
    return false;
  }
  if (t === 'integer' || t === 'number') {
    return typeof schema['minimum'] === 'number' ? schema['minimum'] : 0;
  }
  if (t === 'array') {
    return [];
  }
  if (t === 'object') {
    const out: Record<string, unknown> = {};
    if (isRecord(schema['properties'])) {
      for (const [k, s] of Object.entries(schema['properties'])) {
        if (isRecord(s)) {
          out[k] = defaultForSchema(s);
        }
      }
    }
    return out;
  }
  const opts = schemaOptions(schema);
  if (opts.length > 0) {
    return opts[0].value;
  }
  return '';
}

function allowsDynamicKeys(schema: ConfigSchemaNode | null): boolean {
  if (!schema) {
    return false;
  }
  return schema['additionalProperties'] === true || isRecord(schema['additionalProperties']);
}

function classifyField(
  key: string,
  val: unknown,
  schema: ConfigSchemaNode | null,
): ObjectFieldEntry['kind'] {
  const opts = schemaOptions(schema);
  if (opts.length > 0) {
    return 'enum';
  }
  const t = schemaType(schema);
  if (typeof val === 'boolean' || t === 'boolean') {
    return 'boolean';
  }
  if (typeof val === 'number' || t === 'integer' || t === 'number') {
    return t === 'integer' || Number.isInteger(val) ? 'integer' : 'number';
  }
  if (Array.isArray(val) || t === 'array') {
    const arr = Array.isArray(val) ? val : [];
    const iSchema = itemSchema(schema);
    if (arr.some((x) => isRecord(x)) || schemaType(iSchema) === 'object') {
      return 'object-array';
    }
    return 'string-array';
  }
  if (isRecord(val) || t === 'object') {
    return 'object';
  }
  const str = typeof val === 'string' ? val : '';
  if (MULTILINE_KEYS.has(key) || str.includes('\n') || str.length > 90) {
    return 'multiline';
  }
  return 'string';
}

/**
 * Recursive visual editor for ZenitCast JSON configuration documents
 * (general, brand, llm, media, platforms, prompts). Uses only zenit-ui
 * controls and semantic CSS tokens.
 */
@Component({
  selector: 'app-config-form',
  imports: [
    ZBadge,
    ZButton,
    ZDisclosure,
    ZField,
    ZInput,
    ZPanel,
    ZSelect,
    ZToggle,
  ],
  styles: [
    `
      .cf-root {
        display: grid;
        gap: var(--space-4);
        min-inline-size: 0;
      }

      .cf-grid {
        display: grid;
        gap: var(--space-3);
        grid-template-columns: repeat(auto-fit, minmax(min(100%, 26ch), 1fr));
        align-items: start;
      }

      .cf-wide {
        grid-column: 1 / -1;
      }

      .cf-toggle-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .cf-toggle-meta {
        display: grid;
        gap: var(--space-1);
      }

      .cf-list {
        display: grid;
        gap: var(--space-2);
      }

      .cf-list-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .cf-list-row > input {
        flex: 1 1 20ch;
        min-inline-size: 0;
      }

      .cf-add-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: end;
      }

      .cf-add-row > input {
        flex: 1 1 20ch;
        min-inline-size: 0;
      }

      .cf-nested {
        display: grid;
        gap: var(--space-3);
        min-inline-size: 0;
      }

      .cf-section-actions {
        display: flex;
        justify-content: flex-end;
      }
    `,
  ],
  template: `
    <div class="cf-root">
      @if (primitiveFields().length > 0) {
        <div class="cf-grid">
          @for (f of primitiveFields(); track f.key) {
            @switch (f.kind) {
              @case ('boolean') {
                <div class="cf-toggle-meta">
                  <div class="cf-toggle-row">
                    <z-toggle
                      [checked]="f.val === true"
                      [disabled]="disabled()"
                      [ariaLabelledby]="idFor(f.key) + '-lbl'"
                      (checkedChange)="setKey(f.key, $event)"
                    />
                    <span [id]="idFor(f.key) + '-lbl'">{{ f.label }}</span>
                  </div>
                  @if (f.description) {
                    <span class="z-field__hint">{{ f.description }}</span>
                  }
                </div>
              }
              @case ('enum') {
                <z-field [label]="f.label" [for]="idFor(f.key)" [hint]="f.description">
                  <z-select>
                    <select
                      [id]="idFor(f.key)"
                      [value]="stringVal(f.val)"
                      [disabled]="disabled()"
                      (change)="setKey(f.key, $any($event.target).value)"
                    >
                      @for (opt of f.options; track opt.value) {
                        <option [value]="opt.value" [selected]="opt.value === stringVal(f.val)">
                          {{ opt.label }}
                        </option>
                      }
                    </select>
                  </z-select>
                </z-field>
              }
              @case ('integer') {
                <z-field [label]="f.label" [for]="idFor(f.key)" [hint]="f.description">
                  <input
                    zInput
                    type="number"
                    step="1"
                    [id]="idFor(f.key)"
                    [min]="f.min ?? null"
                    [max]="f.max ?? null"
                    [value]="stringVal(f.val)"
                    [readOnly]="disabled()"
                    (input)="setNumber(f.key, $any($event.target).value, true)"
                  />
                </z-field>
              }
              @case ('number') {
                <z-field [label]="f.label" [for]="idFor(f.key)" [hint]="f.description">
                  <input
                    zInput
                    type="number"
                    step="any"
                    [id]="idFor(f.key)"
                    [min]="f.min ?? null"
                    [max]="f.max ?? null"
                    [value]="stringVal(f.val)"
                    [readOnly]="disabled()"
                    (input)="setNumber(f.key, $any($event.target).value, false)"
                  />
                </z-field>
              }
              @case ('multiline') {
                <z-field
                  class="cf-wide"
                  [label]="f.label"
                  [for]="idFor(f.key)"
                  [hint]="f.description"
                >
                  <textarea
                    zInput
                    rows="3"
                    [id]="idFor(f.key)"
                    [value]="stringVal(f.val)"
                    [readOnly]="disabled()"
                    (input)="setKey(f.key, $any($event.target).value)"
                  ></textarea>
                </z-field>
              }
              @default {
                <z-field [label]="f.label" [for]="idFor(f.key)" [hint]="f.description">
                  <input
                    zInput
                    [id]="idFor(f.key)"
                    [value]="stringVal(f.val)"
                    [readOnly]="disabled()"
                    (input)="setStringOrNull(f.key, $any($event.target).value, f.val)"
                  />
                </z-field>
              }
            }
          }
        </div>
      }

      @for (f of arrayFields(); track f.key) {
        <z-disclosure
          [title]="f.label"
          [summary]="arraySummary(f.val)"
          [open]="depth() === 0 && asArray(f.val).length > 0 && asArray(f.val).length <= 6"
        >
          <div class="cf-list">
            @if (f.description) {
              <p class="app-text z-subtle">{{ f.description }}</p>
            }
            @if (f.kind === 'string-array') {
              @for (item of asArray(f.val); track $index) {
                <div class="cf-list-row">
                  <input
                    zInput
                    [attr.aria-label]="f.label + ' Eintrag ' + ($index + 1)"
                    [value]="stringVal(item)"
                    [readOnly]="disabled()"
                    (input)="setArrayItem(f.key, $index, $any($event.target).value)"
                  />
                  @if (!disabled()) {
                    <button
                      zBtn="ghost"
                      size="sm"
                      type="button"
                      (click)="removeArrayItem(f.key, $index)"
                    >
                      Entfernen
                    </button>
                  }
                </div>
              } @empty {
                <p class="app-text z-subtle">Keine Einträge vorhanden.</p>
              }
              @if (!disabled()) {
                <div class="cf-add-row">
                  <input
                    zInput
                    [attr.aria-label]="'Neuer Eintrag für ' + f.label"
                    placeholder="Neuer Eintrag …"
                    [value]="draftListEntry(f.key)"
                    (input)="setDraftListEntry(f.key, $any($event.target).value)"
                    (keydown.enter)="$event.preventDefault(); addStringItem(f.key)"
                  />
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [disabled]="!draftListEntry(f.key).trim()"
                    (click)="addStringItem(f.key)"
                  >
                    + Hinzufügen
                  </button>
                </div>
              }
            } @else {
              @for (item of asArray(f.val); track $index) {
                <z-disclosure
                  [title]="f.label + ' #' + ($index + 1)"
                  [summary]="objectItemSummary(item)"
                >
                  <div class="cf-nested">
                    <app-config-form
                      [value]="item"
                      [schema]="arrayItemSchema(f.schema)"
                      [disabled]="disabled()"
                      [depth]="depth() + 1"
                      (valueChange)="setArrayItem(f.key, $index, $event)"
                    />
                    @if (!disabled()) {
                      <div class="cf-section-actions">
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          (click)="removeArrayItem(f.key, $index)"
                        >
                          Eintrag entfernen
                        </button>
                      </div>
                    }
                  </div>
                </z-disclosure>
              } @empty {
                <p class="app-text z-subtle">Keine Einträge vorhanden.</p>
              }
              @if (!disabled()) {
                <div>
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    (click)="addObjectItem(f.key, f.schema)"
                  >
                    + {{ f.label }} hinzufügen
                  </button>
                </div>
              }
            }
          </div>
        </z-disclosure>
      }

      @for (f of objectFields(); track f.key) {
        @if (depth() === 0) {
          <z-panel [title]="f.label" headingLevel="3">
            <div class="cf-nested">
              @if (f.description) {
                <p class="app-text z-subtle">{{ f.description }}</p>
              }
              <app-config-form
                [value]="f.val"
                [schema]="f.schema"
                [disabled]="disabled()"
                [depth]="depth() + 1"
                [removable]="false"
                (valueChange)="setKey(f.key, $event)"
              />
            </div>
          </z-panel>
        } @else {
          <z-disclosure
            [title]="f.label"
            [summary]="objectSummary(f.val)"
            [open]="isHighlightedSection(f.key, f.val)"
          >
            <div class="cf-nested">
              @if (f.description) {
                <p class="app-text z-subtle">{{ f.description }}</p>
              }
              <app-config-form
                [value]="f.val"
                [schema]="f.schema"
                [disabled]="disabled()"
                [depth]="depth() + 1"
                (valueChange)="setKey(f.key, $event)"
              />
              @if (removable() && !disabled()) {
                <div class="cf-section-actions">
                  <button
                    zBtn="ghost"
                    size="sm"
                    type="button"
                    (click)="removeKey(f.key)"
                  >
                    „{{ f.label }}“ entfernen
                  </button>
                </div>
              }
            </div>
          </z-disclosure>
        }
      }

      @if (canAddDynamicKey() && !disabled()) {
        <div class="cf-add-row">
          <input
            zInput
            mono
            [attr.aria-label]="'Neuer Schlüssel'"
            placeholder="Neuer Schlüssel …"
            [value]="newKeyDraft()"
            (input)="newKeyDraft.set($any($event.target).value)"
            (keydown.enter)="$event.preventDefault(); addDynamicKey()"
          />
          <button
            zBtn="secondary"
            size="sm"
            type="button"
            [disabled]="!newKeyDraft().trim()"
            (click)="addDynamicKey()"
          >
            + Schlüssel hinzufügen
          </button>
          <z-badge status="neutral">Erweiterbar</z-badge>
        </div>
      }
    </div>
  `,
})
export class ConfigForm {
  private readonly uid = `cf-${nextConfigFormUid++}`;

  readonly value = input<unknown>({});
  readonly schema = input<ConfigSchemaNode | null>(null);
  readonly disabled = input(false);
  readonly depth = input(0);
  readonly removable = input(false);

  readonly valueChange = output<unknown>();

  protected readonly newKeyDraft = signal('');
  private readonly listDrafts = signal<Record<string, string>>({});

  private readonly obj = computed<Record<string, unknown>>(() => {
    const v = this.value();
    return isRecord(v) ? v : {};
  });

  private readonly entries = computed<ObjectFieldEntry[]>(() => {
    const current = this.obj();
    const s = this.schema();
    const schemaProps = s && isRecord(s['properties']) ? s['properties'] : {};
    const keys: string[] = [];
    const seen = new Set<string>();
    for (const k of Object.keys(schemaProps)) {
      seen.add(k);
      keys.push(k);
    }
    for (const k of Object.keys(current)) {
      if (!seen.has(k)) {
        seen.add(k);
        keys.push(k);
      }
    }
    return keys.map((key) => {
      const fSchema = childSchema(s, key);
      const val = key in current ? current[key] : defaultForSchema(fSchema);
      const kind = classifyField(key, val, fSchema);
      const min = typeof fSchema?.['minimum'] === 'number' ? fSchema['minimum'] : undefined;
      const max = typeof fSchema?.['maximum'] === 'number' ? fSchema['maximum'] : undefined;
      return {
        key,
        label: humanLabel(key, fSchema),
        description: schemaDescription(fSchema),
        val,
        schema: fSchema,
        kind,
        options: schemaOptions(fSchema),
        min,
        max,
      };
    });
  });

  protected readonly primitiveFields = computed(() =>
    this.entries().filter(
      (f) =>
        f.kind === 'boolean' ||
        f.kind === 'enum' ||
        f.kind === 'integer' ||
        f.kind === 'number' ||
        f.kind === 'string' ||
        f.kind === 'multiline',
    ),
  );

  protected readonly arrayFields = computed(() =>
    this.entries().filter((f) => f.kind === 'string-array' || f.kind === 'object-array'),
  );

  protected readonly objectFields = computed(() =>
    this.entries().filter((f) => f.kind === 'object'),
  );

  protected readonly canAddDynamicKey = computed(() => allowsDynamicKeys(this.schema()));

  protected idFor(key: string): string {
    return `${this.uid}-${key.replace(/[^a-zA-Z0-9_-]/g, '_')}`;
  }

  protected stringVal(v: unknown): string {
    return v === null || v === undefined ? '' : String(v);
  }

  protected asArray(v: unknown): unknown[] {
    return Array.isArray(v) ? v : [];
  }

  protected arrayItemSchema(s: ConfigSchemaNode | null): ConfigSchemaNode | null {
    return itemSchema(s);
  }

  protected arraySummary(v: unknown): string {
    const n = this.asArray(v).length;
    return n === 1 ? '1 Eintrag' : `${n} Einträge`;
  }

  protected objectSummary(v: unknown): string {
    if (!isRecord(v)) {
      return '–';
    }
    if (typeof v['enabled'] === 'boolean') {
      return v['enabled'] ? 'Aktiv' : 'Deaktiviert';
    }
    const count = Object.keys(v).length;
    return count === 1 ? '1 Feld' : `${count} Felder`;
  }

  protected objectItemSummary(v: unknown): string {
    if (!isRecord(v)) {
      return '–';
    }
    if (typeof v['name'] === 'string' && v['name'].trim()) {
      return v['name'].trim();
    }
    if (typeof v['id'] === 'string' && v['id'].trim()) {
      return v['id'].trim();
    }
    if (typeof v['weekday'] === 'number' && typeof v['time'] === 'string') {
      return `Tag ${v['weekday']}, ${v['time']}`;
    }
    return this.objectSummary(v);
  }

  protected isHighlightedSection(key: string, v: unknown): boolean {
    if (key === 'gemini' || key === 's3') {
      return true;
    }
    return isRecord(v) && v['enabled'] === true && this.depth() <= 1;
  }

  protected draftListEntry(key: string): string {
    return this.listDrafts()[key] ?? '';
  }

  protected setDraftListEntry(key: string, value: string): void {
    this.listDrafts.update((m) => ({ ...m, [key]: value }));
  }

  private emitObj(next: Record<string, unknown>): void {
    this.valueChange.emit(next);
  }

  protected setKey(key: string, value: unknown): void {
    this.emitObj({ ...this.obj(), [key]: value });
  }

  protected removeKey(key: string): void {
    const next = { ...this.obj() };
    delete next[key];
    this.emitObj(next);
  }

  protected setStringOrNull(key: string, raw: string, prev: unknown): void {
    if (prev === null && raw === '') {
      this.setKey(key, null);
      return;
    }
    this.setKey(key, raw);
  }

  protected setNumber(key: string, raw: string, isInt: boolean): void {
    if (raw.trim() === '') {
      return;
    }
    const parsed = isInt ? parseInt(raw, 10) : parseFloat(raw);
    if (!Number.isFinite(parsed)) {
      return;
    }
    this.setKey(key, parsed);
  }

  protected setArrayItem(key: string, index: number, value: unknown): void {
    const arr = [...this.asArray(this.obj()[key])];
    arr[index] = value;
    this.setKey(key, arr);
  }

  protected removeArrayItem(key: string, index: number): void {
    const arr = [...this.asArray(this.obj()[key])];
    arr.splice(index, 1);
    this.setKey(key, arr);
  }

  protected addStringItem(key: string): void {
    const entry = this.draftListEntry(key).trim();
    if (!entry) {
      return;
    }
    const arr = [...this.asArray(this.obj()[key]), entry];
    this.setDraftListEntry(key, '');
    this.setKey(key, arr);
  }

  protected addObjectItem(key: string, fieldSchema: ConfigSchemaNode | null): void {
    const iSchema = itemSchema(fieldSchema);
    const created = defaultForSchema(iSchema);
    const nextItem = isRecord(created) ? created : {};
    const arr = [...this.asArray(this.obj()[key]), nextItem];
    this.setKey(key, arr);
  }

  protected addDynamicKey(): void {
    const k = this.newKeyDraft().trim();
    if (!k) {
      return;
    }
    const current = this.obj();
    if (k in current) {
      this.newKeyDraft.set('');
      return;
    }
    const fSchema = childSchema(this.schema(), k);
    this.newKeyDraft.set('');
    this.setKey(k, defaultForSchema(fSchema));
  }
}
