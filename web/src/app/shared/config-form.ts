import { Component, ElementRef, computed, input, output, signal, viewChild } from '@angular/core';
import {
  ZBadge,
  ZButton,
  ZDisclosure,
  ZField,
  ZInput,
  ZPanel,
  ZPanelActions,
  ZSelect,
  ZToggle,
} from 'zenit-ui';
import { WEEKDAYS } from '../core/format';
import { safeExternalUrl } from './report';

export type ConfigSchemaNode = Record<string, unknown>;

interface SchemaOption {
  value: string;
  label: string;
  raw: unknown;
}

interface ObjectFieldEntry {
  key: string;
  label: string;
  description: string;
  val: unknown;
  schema: ConfigSchemaNode | null;
  kind:
    | 'boolean'
    | 'enum'
    | 'integer'
    | 'number'
    | 'string'
    | 'multiline'
    | 'string-array'
    | 'object-array'
    | 'object';
  options: SchemaOption[];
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

const URL_KEYS = new Set(['url', 'baseUrl', 'endpoint']);

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

const MODEL_PRESETS: Record<string, readonly string[]> = {
  defaultImageModel: [
    'auto',
    'gemini-nano-banana-3',
    'gemini-3-pro-image',
    'gemini-3.1-flash-image',
    'gpt-image-2.6-sunburst',
    'flux-3-pro',
  ],
  defaultVideoModel: [
    'veo-3.1-generate-preview',
    'veo-3.1-fast-generate-preview',
    'gemini-omni-1.2-flash',
    'kling-4.5-preview',
  ],
  defaultAudioModel: ['eleven_v3', 'eleven_v4', 'eleven_flash_v2_5', 'gpt-realtime-2.1-mini'],
};

let nextConfigFormUid = 0;

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function hasOwn(obj: object, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(obj, key);
}

function humanLabel(key: string, schema: ConfigSchemaNode | null): string {
  if (schema && typeof schema['title'] === 'string' && schema['title'].trim()) {
    return schema['title'].trim();
  }
  return hasOwn(KNOWN_LABELS, key) ? KNOWN_LABELS[key] : key;
}

function schemaDescription(schema: ConfigSchemaNode | null): string {
  return schema && typeof schema['description'] === 'string' ? schema['description'].trim() : '';
}

function schemaOptions(schema: ConfigSchemaNode | null): SchemaOption[] {
  if (!schema) {
    return [];
  }
  const seen = new Set<string>();
  const dedupe = (items: SchemaOption[]) =>
    items.filter((item) => {
      if (seen.has(item.value)) {
        return false;
      }
      seen.add(item.value);
      return true;
    });
  if (Array.isArray(schema['enum'])) {
    return dedupe(
      schema['enum']
        .filter((v) => v !== null && v !== undefined)
        .map((v) => ({ value: String(v), label: String(v), raw: v })),
    );
  }
  if (Array.isArray(schema['oneOf'])) {
    const opts = dedupe(
      schema['oneOf']
        .filter((o): o is ConfigSchemaNode => isRecord(o) && o['const'] !== undefined)
        .map((o) => ({
          value: String(o['const']),
          label: typeof o['title'] === 'string' ? o['title'] : String(o['const']),
          raw: o['const'],
        })),
    );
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
  if (!parent || FORBIDDEN_KEYS.has(key)) {
    return null;
  }
  const props = parent['properties'];
  if (isRecord(props) && hasOwn(props, key) && isRecord(props[key])) {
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
    try {
      return structuredClone(schema['default']);
    } catch {
      return schema['default'];
    }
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
        if (!FORBIDDEN_KEYS.has(k) && isRecord(s)) {
          out[k] = defaultForSchema(s);
        }
      }
    }
    return out;
  }
  const opts = schemaOptions(schema);
  if (opts.length > 0) {
    return opts[0].raw;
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
  multilineSnapshot?: Map<string, boolean>,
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
  if (MULTILINE_KEYS.has(key) || schema?.['format'] === 'textarea') {
    return 'multiline';
  }
  const str = typeof val === 'string' ? val : '';
  if (multilineSnapshot) {
    if (!multilineSnapshot.has(key)) {
      multilineSnapshot.set(key, str.includes('\n') || str.length > 90);
    }
    return multilineSnapshot.get(key) ? 'multiline' : 'string';
  }
  if (str.includes('\n') || str.length > 90) {
    return 'multiline';
  }
  return 'string';
}

function collectObjectKeys(
  val: Record<string, unknown>,
  schema: ConfigSchemaNode | null,
): string[] {
  const schemaProps = schema && isRecord(schema['properties']) ? schema['properties'] : {};
  const keys: string[] = [];
  const seen = new Set<string>();
  for (const k of Object.keys(schemaProps)) {
    if (!FORBIDDEN_KEYS.has(k)) {
      seen.add(k);
      keys.push(k);
    }
  }
  for (const k of Object.keys(val)) {
    if (!seen.has(k) && !FORBIDDEN_KEYS.has(k)) {
      seen.add(k);
      keys.push(k);
    }
  }
  return keys;
}

function selfMatchesQuery(key: string, label: string, description: string, query: string): boolean {
  if (!query) {
    return true;
  }
  return (
    key.toLowerCase().includes(query) ||
    label.toLowerCase().includes(query) ||
    description.toLowerCase().includes(query)
  );
}

function nodeMatchesQuery(
  key: string,
  val: unknown,
  schema: ConfigSchemaNode | null,
  query: string,
  maxDepth = 12,
): boolean {
  if (!query) {
    return true;
  }
  if (selfMatchesQuery(key, humanLabel(key, schema), schemaDescription(schema), query)) {
    return true;
  }
  if (maxDepth <= 0) {
    return false;
  }
  if (isRecord(val) || (schema && isRecord(schema['properties']))) {
    const rec = isRecord(val) ? val : {};
    for (const childKey of collectObjectKeys(rec, schema)) {
      const fSchema = childSchema(schema, childKey);
      const childVal = hasOwn(rec, childKey) ? rec[childKey] : defaultForSchema(fSchema);
      if (nodeMatchesQuery(childKey, childVal, fSchema, query, maxDepth - 1)) {
        return true;
      }
    }
  }
  if (Array.isArray(val)) {
    const iSchema = itemSchema(schema);
    for (const item of val) {
      if (isRecord(item)) {
        for (const childKey of collectObjectKeys(item, iSchema)) {
          const fSchema = childSchema(iSchema, childKey);
          const childVal = hasOwn(item, childKey) ? item[childKey] : defaultForSchema(fSchema);
          if (nodeMatchesQuery(childKey, childVal, fSchema, query, maxDepth - 1)) {
            return true;
          }
        }
      }
    }
  }
  return false;
}

function countMatchingNodes(
  val: Record<string, unknown>,
  schema: ConfigSchemaNode | null,
  query: string,
  maxDepth = 12,
): number {
  if (!query || maxDepth <= 0) {
    return 0;
  }
  let count = 0;
  for (const key of collectObjectKeys(val, schema)) {
    const fSchema = childSchema(schema, key);
    const childVal = hasOwn(val, key) ? val[key] : defaultForSchema(fSchema);
    const label = humanLabel(key, fSchema);
    const description = schemaDescription(fSchema);
    if (selfMatchesQuery(key, label, description, query)) {
      count += 1;
      continue;
    }
    if (isRecord(childVal) || (fSchema && isRecord(fSchema['properties']))) {
      const rec = isRecord(childVal) ? childVal : {};
      count += countMatchingNodes(rec, fSchema, query, maxDepth - 1);
    } else if (Array.isArray(childVal)) {
      const iSchema = itemSchema(fSchema);
      for (const item of childVal) {
        if (isRecord(item)) {
          count += countMatchingNodes(item, iSchema, query, maxDepth - 1);
        }
      }
    }
  }
  return count;
}

/**
 * Recursive visual editor for ZenitCast JSON configuration documents
 * (general, brand, llm, media, platforms, prompts). Uses only zenit-ui
 * controls and semantic CSS tokens.
 */
@Component({
  selector: 'app-config-form',
  imports: [ZBadge, ZButton, ZDisclosure, ZField, ZInput, ZPanel, ZPanelActions, ZSelect, ZToggle],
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
        min-inline-size: 0;
      }

      .cf-wide {
        grid-column: 1 / -1;
      }

      .cf-toggle-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
        min-inline-size: 0;
      }

      .cf-toggle-meta {
        display: grid;
        gap: var(--space-1);
        min-inline-size: 0;
      }

      .cf-list {
        display: grid;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .cf-list-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
        min-inline-size: 0;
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
        min-inline-size: 0;
      }

      .cf-add-row > input {
        flex: 1 1 20ch;
        min-inline-size: 0;
      }

      .cf-add-group {
        display: grid;
        gap: var(--space-1);
        min-inline-size: 0;
      }

      .cf-add-error {
        margin: 0;
        font-size: 0.8125rem;
        color: var(--danger);
      }

      .cf-nested {
        display: grid;
        gap: var(--space-3);
        min-inline-size: 0;
      }

      .cf-section-actions {
        display: flex;
        flex-wrap: wrap;
        justify-content: flex-end;
        gap: var(--space-2);
      }

      .cf-search {
        display: grid;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .cf-search-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: end;
        min-inline-size: 0;
      }

      .cf-search-field {
        flex: 1 1 24ch;
        min-inline-size: 0;
        display: grid;
        gap: var(--space-1);
      }

      .cf-search-label {
        font-family: var(--font-body);
        font-size: 0.875rem;
        font-weight: 600;
        color: var(--text);
      }

      .cf-empty,
      .cf-search-status {
        margin: 0;
      }

      .cf-model-field {
        display: grid;
        gap: var(--space-2);
        min-inline-size: 0;
      }

      .cf-preset-chips {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-1);
      }

      .cf-preset-chip {
        appearance: none;
        display: inline-flex;
        align-items: center;
        max-inline-size: 100%;
        overflow-wrap: anywhere;
        padding: var(--space-1) var(--space-2);
        border: 0.0625rem solid var(--border);
        border-radius: var(--radius-full);
        background: var(--surface-raised);
        color: var(--text-muted);
        font-family: var(--font-mono);
        font-size: 0.75rem;
        line-height: 1.25;
        cursor: pointer;
        transition:
          border-color 0.15s ease,
          background-color 0.15s ease,
          color 0.15s ease;
      }

      .cf-preset-chip:hover:not(:disabled) {
        background: var(--surface-hover);
        color: var(--text);
        border-color: var(--border-control);
      }

      .cf-preset-chip:focus-visible,
      .cf-disclosure-summary:focus-visible,
      .cf-external-link:focus-visible {
        outline: 0.125rem solid var(--focus);
        outline-offset: 0.125rem;
      }

      .cf-disclosure-summary {
        overflow-wrap: anywhere;
      }

      .cf-external-link {
        justify-self: start;
        font-size: 0.8125rem;
        color: var(--accent-text);
        text-decoration: underline;
        text-underline-offset: 0.15em;
      }

      .cf-external-link:hover {
        color: var(--text);
      }

      .cf-sr-only {
        position: absolute;
        inline-size: 0.0625rem;
        block-size: 0.0625rem;
        padding: 0;
        margin: -0.0625rem;
        overflow: hidden;
        clip-path: inset(50%);
        white-space: nowrap;
        border: 0;
      }

      .cf-preset-chip--active {
        background: var(--accent-subtle);
        border-color: var(--accent);
        color: var(--accent-text);
        font-weight: 600;
      }

      .cf-preset-chip:disabled {
        cursor: not-allowed;
        opacity: 0.6;
      }
    `,
  ],
  template: `
    <div class="cf-root">
      <span class="cf-sr-only" role="status" aria-live="polite" aria-atomic="true">
        {{ announcement() }}
      </span>
      @if (depth() === 0) {
        <search class="cf-search" aria-label="Konfigurationsfelder durchsuchen">
          <div class="cf-search-row">
            <div class="cf-search-field">
              <label class="cf-search-label" [for]="uid + '-search'"> Felder durchsuchen </label>
              <input
                #searchInput
                zInput
                type="search"
                [id]="uid + '-search'"
                autocorrect="off"
                autocapitalize="none"
                spellcheck="false"
                placeholder="Nach Name, Schlüssel oder Beschreibung filtern …"
                [value]="searchQuery()"
                (input)="searchQuery.set($any($event.target).value)"
                (keydown.escape)="onSearchEscape($event)"
              />
            </div>
            @if (searchQuery().length > 0) {
              <button
                zBtn="ghost"
                size="sm"
                type="button"
                aria-label="Suche leeren"
                (click)="clearSearch(true)"
              >
                Leeren
              </button>
            }
          </div>
          @if (activeQuery() && !hasVisibleFields()) {
            <p
              class="cf-empty app-text z-subtle"
              role="status"
              aria-live="polite"
              aria-atomic="true"
            >
              Keine passenden Felder gefunden.
            </p>
          } @else if (activeQuery()) {
            <p
              class="cf-search-status app-text z-subtle"
              role="status"
              aria-live="polite"
              aria-atomic="true"
            >
              {{ matchCountLabel() }}
            </p>
          }
        </search>
        @if (!activeQuery() && !hasVisibleFields() && !canAddDynamicKey()) {
          <p class="cf-empty app-text z-subtle" role="status">
            Keine Konfigurationsfelder vorhanden.
          </p>
        }
      }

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
                      [ariaDescribedby]="f.description ? idFor(f.key) + '-hint' : ''"
                      (checkedChange)="setKey(f.key, $event)"
                    />
                    <span [id]="idFor(f.key) + '-lbl'">{{ f.label }}</span>
                  </div>
                  @if (f.description) {
                    <span class="z-field__hint" [id]="idFor(f.key) + '-hint'">
                      {{ f.description }}
                    </span>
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
                      (change)="setEnum(f.key, $any($event.target).value, f.options)"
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
                    inputmode="numeric"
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
                    inputmode="decimal"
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
                <div class="cf-model-field">
                  <z-field [label]="f.label" [for]="idFor(f.key)" [hint]="f.description">
                    <input
                      zInput
                      [id]="idFor(f.key)"
                      [attr.inputmode]="isUrlField(f.key) ? 'url' : null"
                      [attr.list]="
                        modelPresets(f.key).length > 0 ? idFor(f.key) + '-presets' : null
                      "
                      [attr.autocorrect]="
                        isUrlField(f.key) || modelPresets(f.key).length > 0 ? 'off' : null
                      "
                      [attr.autocapitalize]="
                        isUrlField(f.key) || modelPresets(f.key).length > 0 ? 'none' : null
                      "
                      [attr.spellcheck]="
                        isUrlField(f.key) || modelPresets(f.key).length > 0 ? 'false' : null
                      "
                      [value]="stringVal(f.val)"
                      [readOnly]="disabled()"
                      (input)="setStringOrNull(f.key, $any($event.target).value, f.val)"
                    />
                  </z-field>
                  @if (safeUrlFor(f.key, f.val); as href) {
                    <a
                      class="cf-external-link"
                      [href]="href"
                      target="_blank"
                      rel="noopener noreferrer"
                      [attr.aria-label]="'URL für ' + f.label + ' in neuem Tab öffnen'"
                    >
                      Link öffnen
                    </a>
                  }
                  @if (modelPresets(f.key).length > 0) {
                    <datalist [id]="idFor(f.key) + '-presets'">
                      @for (preset of modelPresets(f.key); track preset) {
                        <option [value]="preset"></option>
                      }
                    </datalist>
                    <div
                      class="cf-preset-chips"
                      role="group"
                      [attr.aria-label]="'Modell-Vorschläge für ' + f.label"
                    >
                      @for (preset of modelPresets(f.key); track preset) {
                        <button
                          type="button"
                          class="cf-preset-chip"
                          [class.cf-preset-chip--active]="stringVal(f.val) === preset"
                          [attr.aria-pressed]="stringVal(f.val) === preset"
                          [disabled]="disabled()"
                          (click)="setKey(f.key, preset)"
                        >
                          {{ preset }}
                        </button>
                      }
                    </div>
                  }
                </div>
              }
            }
          }
        </div>
      }

      @for (f of arrayFields(); track f.key) {
        <z-disclosure
          [title]="f.label"
          [summary]="arraySummary(f.val)"
          [open]="shouldOpenArray(f.key, f.val)"
          (openChange)="onArrayOpenChange(f.key, $event)"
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
                      [attr.aria-label]="f.label + ' Eintrag ' + ($index + 1) + ' entfernen'"
                      (click)="removeArrayItem(f.key, $index, f.label)"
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
                    (keydown.enter)="$event.preventDefault(); addStringItem(f.key, f.label)"
                  />
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    [disabled]="!draftListEntry(f.key).trim()"
                    (click)="addStringItem(f.key, f.label)"
                  >
                    + Hinzufügen
                  </button>
                </div>
              }
            } @else {
              @for (entry of trackedObjectItems(f.key, f.val); track entry.id) {
                @let item = entry.item;
                <details class="z-disclosure" [open]="!!childFilterQuery(f)">
                  <summary class="cf-disclosure-summary">
                    <span>{{ f.label + ' #' + ($index + 1) }}</span>
                    @if (hasEnabledFlag(item)) {
                      <z-badge [status]="enabledBadgeStatus(item)" dot>
                        {{ enabledBadgeLabel(item) }}
                      </z-badge>
                    } @else {
                      <small>{{ objectItemSummary(item) }}</small>
                    }
                  </summary>
                  <div class="z-disclosure__body">
                    <div class="cf-nested">
                      <app-config-form
                        [value]="item"
                        [schema]="arrayItemSchema(f.schema)"
                        [disabled]="disabled()"
                        [depth]="depth() + 1"
                        [filterQuery]="childFilterQuery(f)"
                        (valueChange)="setArrayItem(f.key, $index, $event)"
                      />
                      @if (!disabled()) {
                        <div class="cf-section-actions">
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [attr.aria-label]="f.label + ' #' + ($index + 1) + ' entfernen'"
                            (click)="removeArrayItem(f.key, $index, f.label)"
                          >
                            Eintrag entfernen
                          </button>
                        </div>
                      }
                    </div>
                  </div>
                </details>
              } @empty {
                <p class="app-text z-subtle">Keine Einträge vorhanden.</p>
              }
              @if (!disabled()) {
                <div>
                  <button
                    zBtn="secondary"
                    size="sm"
                    type="button"
                    (click)="addObjectItem(f.key, f.schema, f.label)"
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
            @if (hasEnabledFlag(f.val)) {
              <span zPanelActions>
                <z-badge [status]="enabledBadgeStatus(f.val)" dot>
                  {{ enabledBadgeLabel(f.val) }}
                </z-badge>
              </span>
            }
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
                [filterQuery]="childFilterQuery(f)"
                (valueChange)="setKey(f.key, $event)"
              />
            </div>
          </z-panel>
        } @else {
          <details
            class="z-disclosure"
            [open]="shouldOpenObject(f.key, f.val)"
            (toggle)="onObjectToggle(f.key, $event)"
          >
            <summary class="cf-disclosure-summary">
              <span>{{ f.label }}</span>
              @if (hasEnabledFlag(f.val)) {
                <z-badge [status]="enabledBadgeStatus(f.val)" dot>
                  {{ enabledBadgeLabel(f.val) }}
                </z-badge>
              } @else {
                <small>{{ objectSummary(f.val) }}</small>
              }
            </summary>
            <div class="z-disclosure__body">
              <div class="cf-nested">
                @if (f.description) {
                  <p class="app-text z-subtle">{{ f.description }}</p>
                }
                <app-config-form
                  [value]="f.val"
                  [schema]="f.schema"
                  [disabled]="disabled()"
                  [depth]="depth() + 1"
                  [filterQuery]="childFilterQuery(f)"
                  (valueChange)="setKey(f.key, $event)"
                />
                @if (removable() && !disabled()) {
                  <div class="cf-section-actions">
                    <button zBtn="ghost" size="sm" type="button" (click)="removeKey(f.key)">
                      „{{ f.label }}“ entfernen
                    </button>
                  </div>
                }
              </div>
            </div>
          </details>
        }
      }

      @if (canAddDynamicKey() && !disabled() && !activeQuery()) {
        <div class="cf-add-group">
          <div class="cf-add-row">
            <input
              zInput
              mono
              [attr.aria-label]="'Neuer Schlüssel'"
              [attr.aria-invalid]="dynamicKeyError() ? 'true' : null"
              [attr.aria-describedby]="dynamicKeyError() ? uid + '-key-err' : null"
              placeholder="Neuer Schlüssel …"
              [value]="newKeyDraft()"
              (input)="onNewKeyInput($any($event.target).value)"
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
          @if (dynamicKeyError()) {
            <p class="cf-add-error" [id]="uid + '-key-err'" role="alert">
              {{ dynamicKeyError() }}
            </p>
          }
        </div>
      }
    </div>
  `,
})
export class ConfigForm {
  protected readonly uid = `cf-${nextConfigFormUid++}`;

  readonly value = input<unknown>({});
  readonly schema = input<ConfigSchemaNode | null>(null);
  readonly disabled = input(false);
  readonly depth = input(0);
  readonly removable = input(false);
  readonly filterQuery = input('');

  readonly valueChange = output<unknown>();

  private readonly searchInput = viewChild<ElementRef<HTMLInputElement>>('searchInput');

  readonly searchQuery = signal('');
  protected readonly newKeyDraft = signal('');
  protected readonly dynamicKeyError = signal('');
  protected readonly announcement = signal('');
  private readonly listDrafts = signal<Record<string, string>>({});
  private readonly initialMultiline = new Map<string, boolean>();
  private readonly arrayOpenState = new Map<string, boolean>();
  private readonly objectOpenState = new Map<string, boolean>();
  private readonly objectArrayIds = new Map<string, number[]>();
  private nextArrayItemId = 0;

  protected readonly activeQuery = computed(() =>
    (this.depth() === 0 ? this.searchQuery() : this.filterQuery()).trim().toLowerCase(),
  );

  private readonly obj = computed<Record<string, unknown>>(() => {
    const v = this.value();
    return isRecord(v) ? v : {};
  });

  private readonly entries = computed<ObjectFieldEntry[]>(() => {
    const current = this.obj();
    const s = this.schema();
    const keys = collectObjectKeys(current, s);
    return keys.map((key) => {
      const fSchema = childSchema(s, key);
      const val = hasOwn(current, key) ? current[key] : defaultForSchema(fSchema);
      const kind = classifyField(key, val, fSchema, this.initialMultiline);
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

  private readonly visibleEntries = computed<ObjectFieldEntry[]>(() => {
    const q = this.activeQuery();
    if (!q) {
      return this.entries();
    }
    return this.entries().filter((f) => nodeMatchesQuery(f.key, f.val, f.schema, q));
  });

  protected readonly primitiveFields = computed(() =>
    this.visibleEntries().filter(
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
    this.visibleEntries().filter((f) => f.kind === 'string-array' || f.kind === 'object-array'),
  );

  protected readonly objectFields = computed(() =>
    this.visibleEntries().filter((f) => f.kind === 'object'),
  );

  protected readonly hasVisibleFields = computed(() => this.visibleEntries().length > 0);

  protected readonly matchCount = computed(() => {
    const q = this.activeQuery();
    if (!q) {
      return 0;
    }
    return countMatchingNodes(this.obj(), this.schema(), q);
  });

  protected readonly matchCountLabel = computed(() => {
    const n = this.matchCount();
    return n === 1 ? '1 passendes Feld' : `${n} passende Felder`;
  });

  protected readonly canAddDynamicKey = computed(() => allowsDynamicKeys(this.schema()));

  protected onSearchEscape(event: Event): void {
    if (this.searchQuery().length > 0) {
      event.stopPropagation();
      this.clearSearch(false);
    }
  }

  protected clearSearch(focusInput = false): void {
    this.searchQuery.set('');
    if (focusInput) {
      this.searchInput()?.nativeElement.focus();
    }
  }

  protected isUrlField(key: string): boolean {
    return URL_KEYS.has(key);
  }

  protected safeUrlFor(key: string, val: unknown): string | null {
    if (!this.isUrlField(key) || typeof val !== 'string') {
      return null;
    }
    return safeExternalUrl(val);
  }

  protected onNewKeyInput(value: string): void {
    this.newKeyDraft.set(value);
    if (this.dynamicKeyError()) {
      this.dynamicKeyError.set('');
    }
  }

  protected modelPresets(key: string): readonly string[] {
    return hasOwn(MODEL_PRESETS, key) ? MODEL_PRESETS[key] : [];
  }

  protected childFilterQuery(f: ObjectFieldEntry): string {
    const q = this.activeQuery();
    if (!q) {
      return '';
    }
    return selfMatchesQuery(f.key, f.label, f.description, q) ? '' : q;
  }

  protected shouldOpenArray(key: string, v: unknown): boolean {
    if (this.activeQuery()) {
      return true;
    }
    if (!this.arrayOpenState.has(key)) {
      this.arrayOpenState.set(
        key,
        this.depth() === 0 && this.asArray(v).length > 0 && this.asArray(v).length <= 6,
      );
    }
    return this.arrayOpenState.get(key) === true;
  }

  protected onArrayOpenChange(key: string, isOpen: boolean): void {
    if (this.activeQuery()) {
      return;
    }
    this.arrayOpenState.set(key, isOpen);
  }

  protected shouldOpenObject(key: string, v: unknown): boolean {
    if (this.activeQuery()) {
      return true;
    }
    if (!this.objectOpenState.has(key)) {
      this.objectOpenState.set(key, this.isHighlightedSection(key, v));
    }
    return this.objectOpenState.get(key) === true;
  }

  protected onObjectToggle(key: string, event: Event): void {
    if (this.activeQuery()) {
      return;
    }
    const details = event.target as HTMLDetailsElement | null;
    if (details) {
      this.objectOpenState.set(key, details.open);
    }
  }

  protected hasEnabledFlag(v: unknown): boolean {
    return isRecord(v) && typeof v['enabled'] === 'boolean';
  }

  protected enabledBadgeStatus(v: unknown): 'success' | 'neutral' {
    return isRecord(v) && v['enabled'] === true ? 'success' : 'neutral';
  }

  protected enabledBadgeLabel(v: unknown): string {
    return isRecord(v) && v['enabled'] === true ? 'Aktiv' : 'Deaktiviert';
  }

  protected idFor(key: string): string {
    const encoded = key.replace(/[^a-zA-Z0-9-]/g, (ch) => `_${ch.charCodeAt(0).toString(16)}_`);
    return `${this.uid}-${encoded}`;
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
      const dayLabel = WEEKDAYS[v['weekday']] ?? `Tag ${v['weekday']}`;
      return `${dayLabel}, ${v['time']}`;
    }
    return this.objectSummary(v);
  }

  protected isHighlightedSection(key: string, v: unknown): boolean {
    if (key === 'gemini' || key === 'antigravity' || key === 's3') {
      return true;
    }
    return isRecord(v) && v['enabled'] === true && this.depth() <= 1;
  }

  protected draftListEntry(key: string): string {
    const drafts = this.listDrafts();
    return hasOwn(drafts, key) ? drafts[key] : '';
  }

  protected setDraftListEntry(key: string, value: string): void {
    if (FORBIDDEN_KEYS.has(key)) {
      return;
    }
    this.listDrafts.update((m) => ({ ...m, [key]: value }));
  }

  private emitObj(next: Record<string, unknown>): void {
    this.valueChange.emit(next);
  }

  protected setKey(key: string, value: unknown): void {
    if (FORBIDDEN_KEYS.has(key)) {
      return;
    }
    this.emitObj({ ...this.obj(), [key]: value });
  }

  protected setEnum(key: string, selected: string, options: readonly SchemaOption[]): void {
    const match = options.find((opt) => opt.value === selected);
    this.setKey(key, match ? match.raw : selected);
  }

  protected removeKey(key: string): void {
    if (FORBIDDEN_KEYS.has(key) || !hasOwn(this.obj(), key)) {
      return;
    }
    const next = { ...this.obj() };
    delete next[key];
    this.announcement.set(`Schlüssel „${key}“ entfernt.`);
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
    const trimmed = raw.trim();
    if (trimmed === '') {
      if (hasOwn(this.obj(), key)) {
        const next = { ...this.obj() };
        delete next[key];
        this.emitObj(next);
      }
      return;
    }
    const parsed = Number(trimmed);
    if (!Number.isFinite(parsed) || (isInt && !Number.isInteger(parsed))) {
      return;
    }
    this.setKey(key, parsed);
  }

  private currentArray(key: string): unknown[] {
    const current = this.obj();
    const raw = hasOwn(current, key)
      ? current[key]
      : defaultForSchema(childSchema(this.schema(), key));
    return [...this.asArray(raw)];
  }

  protected setArrayItem(key: string, index: number, value: unknown): void {
    if (index < 0 || FORBIDDEN_KEYS.has(key)) {
      return;
    }
    const arr = this.currentArray(key);
    arr[index] = value;
    this.setKey(key, arr);
  }

  private ensureItemIds(key: string, length: number): number[] {
    let ids = this.objectArrayIds.get(key);
    if (!ids) {
      ids = [];
      this.objectArrayIds.set(key, ids);
    }
    while (ids.length < length) {
      ids.push(++this.nextArrayItemId);
    }
    if (ids.length > length) {
      ids.length = length;
    }
    return ids;
  }

  protected trackedObjectItems(key: string, v: unknown): { id: number; item: unknown }[] {
    const arr = this.asArray(v);
    const ids = this.ensureItemIds(key, arr.length);
    return arr.map((item, i) => ({ id: ids[i], item }));
  }

  protected removeArrayItem(key: string, index: number, label?: string): void {
    if (FORBIDDEN_KEYS.has(key)) {
      return;
    }
    const arr = this.currentArray(key);
    if (index < 0 || index >= arr.length) {
      return;
    }
    const ids = this.ensureItemIds(key, arr.length);
    ids.splice(index, 1);
    arr.splice(index, 1);
    this.announcement.set(label ? `Eintrag aus „${label}“ entfernt.` : 'Eintrag entfernt.');
    this.setKey(key, arr);
  }

  protected addStringItem(key: string, label?: string): void {
    if (FORBIDDEN_KEYS.has(key)) {
      return;
    }
    const entry = this.draftListEntry(key).trim();
    if (!entry) {
      return;
    }
    const arr = [...this.currentArray(key), entry];
    this.setDraftListEntry(key, '');
    this.announcement.set(label ? `Eintrag zu „${label}“ hinzugefügt.` : 'Eintrag hinzugefügt.');
    this.setKey(key, arr);
  }

  protected addObjectItem(key: string, fieldSchema: ConfigSchemaNode | null, label?: string): void {
    if (FORBIDDEN_KEYS.has(key)) {
      return;
    }
    const iSchema = itemSchema(fieldSchema);
    const created = defaultForSchema(iSchema);
    const nextItem = isRecord(created) ? created : {};
    const currentArr = this.currentArray(key);
    const ids = this.ensureItemIds(key, currentArr.length);
    ids.push(++this.nextArrayItemId);
    const arr = [...currentArr, nextItem];
    this.announcement.set(label ? `Eintrag zu „${label}“ hinzugefügt.` : 'Eintrag hinzugefügt.');
    this.setKey(key, arr);
  }

  protected addDynamicKey(): void {
    const k = this.newKeyDraft().trim();
    if (!k) {
      return;
    }
    if (FORBIDDEN_KEYS.has(k)) {
      this.dynamicKeyError.set('Dieser Schlüsselname ist nicht erlaubt.');
      return;
    }
    const current = this.obj();
    if (hasOwn(current, k)) {
      this.dynamicKeyError.set('Dieser Schlüssel ist bereits vorhanden.');
      return;
    }
    const s = this.schema();
    if (s && isRecord(s['properties']) && hasOwn(s['properties'], k)) {
      this.dynamicKeyError.set('Dieser Schlüssel ist bereits im Schema definiert.');
      return;
    }
    const fSchema = childSchema(this.schema(), k);
    this.dynamicKeyError.set('');
    this.newKeyDraft.set('');
    this.announcement.set(`Schlüssel „${k}“ hinzugefügt.`);
    this.setKey(k, defaultForSchema(fSchema));
  }
}
