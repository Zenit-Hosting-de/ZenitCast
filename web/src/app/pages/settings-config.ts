import { Component, computed, inject, linkedSignal, resource, signal } from '@angular/core';
import {
  ZAlert,
  ZAlertAction,
  ZBadge,
  ZButton,
  ZDialog,
  ZDisclosure,
  ZEmptyState,
  ZField,
  ZInput,
  ZPanel,
  ZPanelActions,
  ZSegment,
  ZSegmentOption,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { ApiError, errorMessage } from '../core/api-client';
import { formatDateTime } from '../core/format';
import { ConfigDocument, ConfigHistoryEntry, ValidationDetail } from '../core/models';
import { ConfigForm, ConfigSchemaNode } from '../shared/config-form';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { resourceValue } from '../shared/resource';

/** Human-readable German metadata for a configuration document. */
export interface ConfigDocMeta {
  label: string;
  description: string;
  icon?: string;
}

export type ConfigViewMode = 'both' | 'form' | 'json';

export type DiffLineKind = 'same' | 'add' | 'remove';

export interface DiffLine {
  kind: DiffLineKind;
  text: string;
}

const MAX_DIFF_CELLS = 250_000;

/** Computes a compact line diff between two config JSON snapshots. */
export function computeLineDiff(before: string, after: string): DiffLine[] {
  const a = before.split('\n');
  const b = after.split('\n');
  const m = a.length;
  const n = b.length;

  if (m * n > MAX_DIFF_CELLS) {
    const out: DiffLine[] = [];
    const max = Math.max(m, n);
    for (let i = 0; i < max; i++) {
      const hasA = i < m;
      const hasB = i < n;
      if (hasA && hasB && a[i] === b[i]) {
        out.push({ kind: 'same', text: a[i] });
      } else {
        if (hasA) {
          out.push({ kind: 'remove', text: a[i] });
        }
        if (hasB) {
          out.push({ kind: 'add', text: b[i] });
        }
      }
    }
    return out;
  }

  const cols = n + 1;
  const dp = new Uint32Array((m + 1) * cols);
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      if (a[i] === b[j]) {
        dp[i * cols + j] = dp[(i + 1) * cols + (j + 1)] + 1;
      } else {
        const down = dp[(i + 1) * cols + j];
        const right = dp[i * cols + (j + 1)];
        dp[i * cols + j] = down >= right ? down : right;
      }
    }
  }

  const lines: DiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      lines.push({ kind: 'same', text: a[i] });
      i++;
      j++;
    } else if (dp[(i + 1) * cols + j] >= dp[i * cols + (j + 1)]) {
      lines.push({ kind: 'remove', text: a[i] });
      i++;
    } else {
      lines.push({ kind: 'add', text: b[j] });
      j++;
    }
  }
  while (i < m) {
    lines.push({ kind: 'remove', text: a[i++] });
  }
  while (j < n) {
    lines.push({ kind: 'add', text: b[j++] });
  }
  return lines;
}

/** Counts added and removed lines in a computed diff. */
export function diffStats(lines: readonly DiffLine[]): { added: number; removed: number } {
  let added = 0;
  let removed = 0;
  for (const line of lines) {
    if (line.kind === 'add') {
      added++;
    } else if (line.kind === 'remove') {
      removed++;
    }
  }
  return { added, removed };
}

const CONFIG_DOC_META: Record<string, ConfigDocMeta> = {
  general: {
    label: 'Allgemein',
    description: 'Zeitzone, Sprache und Aufbewahrungsfristen für Logs.',
  },
  brand: {
    label: 'Marke',
    description: 'Tonalität, Ansprache, Richtlinien, Hashtags und Beispiele.',
  },
  llm: {
    label: 'LLM-Adapter',
    description: 'Warteschlange, Wiederholungen, Adapter und Aufgaben-Routing.',
  },
  media: {
    label: 'Medien',
    description: 'Medien-Anbieter, MCP-Server, Standards, Speicher und Autopilot.',
  },
  platforms: {
    label: 'Plattformen',
    description: 'Textlimits, Hashtag-Regeln und Standard-Zeitslots pro Plattform.',
  },
  prompts: {
    label: 'Prompts',
    description: 'Vorlagen und System-Prompts für die KI-Erstellung.',
  },
  community: {
    label: 'Community & Interaktion',
    description: 'Discord-Interaktionen, Gutscheine, FAQs, DM-Vorlagen, Instagram-Opt-in und Support.',
    icon: 'forum',
  },
};

const VIEW_MODE_OPTIONS: ZSegmentOption[] = [
  { value: 'both', label: 'Formular + JSON' },
  { value: 'form', label: 'Nur Formular' },
  { value: 'json', label: 'Nur JSON' },
];

/** Returns German label and concise description for a config document key. */
export function configDocMeta(key: string): ConfigDocMeta {
  return (
    CONFIG_DOC_META[key] ?? {
      label: key,
      description: 'Benutzerdefiniertes Konfigurationsdokument.',
    }
  );
}

/** Parses JSON and reports the position of a syntax error in German. */
export function parseJson(text: string): { value?: unknown; error?: string } {
  try {
    return { value: JSON.parse(text) };
  } catch (e) {
    const raw = e instanceof Error ? e.message : String(e);
    const lineCol = /line (\d+) column (\d+)/i.exec(raw);
    if (lineCol) {
      return {
        error: `Kein gültiges JSON (Zeile ${lineCol[1]}, Spalte ${lineCol[2]}).`,
      };
    }
    const pos = /position (\d+)/i.exec(raw);
    if (pos) {
      return { error: `Kein gültiges JSON (Position ${pos[1]}).` };
    }
    return { error: 'Kein gültiges JSON. Prüfe Kommas, Anführungszeichen und Klammern.' };
  }
}

/** Configuration documents as JSON with server-side validation, diff, copy, history and restore. */
@Component({
  selector: 'app-settings-config',
  imports: [
    ConfigForm,
    LoadError,
    Loading,
    ZAlert,
    ZAlertAction,
    ZBadge,
    ZButton,
    ZDisclosure,
    ZEmptyState,
    ZField,
    ZInput,
    ZPanel,
    ZPanelActions,
    ZSegment,
    ZSelect,
    ZTable,
    ZTableContainer,
  ],
  styles: [
    `
      .cfg-doc-row {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
        justify-content: space-between;
      }

      .cfg-doc-row > z-field {
        flex: 1 1 24ch;
        min-inline-size: 0;
      }

      .cfg-meta-row,
      .cfg-view-bar,
      .cfg-diff-head {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
        justify-content: space-between;
      }

      .cfg-status {
        min-inline-size: 0;
      }

      .cfg-quick-nav {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2);
        align-items: center;
      }

      .cfg-history-filter {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
        justify-content: space-between;
      }

      .cfg-history-filter > z-field {
        flex: 1 1 24ch;
        min-inline-size: 0;
        max-inline-size: 38ch;
      }

      .cfg-cell-wrap {
        overflow-wrap: anywhere;
      }

      .cfg-diff {
        display: grid;
        gap: var(--space-2);
        padding: var(--space-3);
        border: thin solid var(--border);
        border-radius: var(--radius-md);
        background: var(--surface-raised);
        min-inline-size: 0;
      }

      .cfg-diff-body {
        margin: 0;
        padding: var(--space-2);
        border: thin solid var(--border);
        border-radius: var(--radius-sm);
        background: var(--surface);
        font-family: var(--font-mono);
        font-variant-numeric: tabular-nums;
        overflow-x: auto;
        max-block-size: 24rem;
      }

      .cfg-diff-line {
        display: block;
        padding-inline: var(--space-2);
        white-space: pre;
        color: var(--text-muted);
      }

      .cfg-diff-line--add {
        background: var(--success-subtle);
        color: var(--success);
      }

      .cfg-diff-line--remove {
        background: var(--danger-subtle);
        color: var(--danger);
      }
    `,
  ],
  template: `
    @if (docs.error()) {
      <app-load-error [error]="docs.error()" (retry)="docs.reload()" />
    } @else if (docs.isLoading() && !docs.hasValue()) {
      <app-loading label="Konfiguration wird geladen" />
    } @else if ((resourceValue(docs) ?? []).length === 0) {
      <z-empty-state title="Keine Konfigurationsdokumente"
        >Der Server hat noch keine Dokumente angelegt.</z-empty-state
      >
    } @else {
      <div class="app-content">
        <div class="cfg-doc-row">
          <z-field label="Dokument" for="cfg-key" [hint]="docHint()">
            <z-select>
              <select
                id="cfg-key"
                [value]="key()"
                [disabled]="dirty()"
                (change)="key.set($any($event.target).value)"
              >
                @for (d of resourceValue(docs) ?? []; track d.key) {
                  <option [value]="d.key">{{ optionLabel(d.key) }}</option>
                }
              </select>
            </z-select>
          </z-field>
          <div class="cfg-status" role="status" aria-live="polite">
            @if (dirty()) {
              <z-badge status="warning" dot>Ungespeicherte Änderungen</z-badge>
            } @else if (saveAnnouncement()) {
              <span class="z-visually-hidden">{{ saveAnnouncement() }}</span>
            }
            @if (actionAnnouncement()) {
              <span class="z-visually-hidden cfg-action-status">{{ actionAnnouncement() }}</span>
            }
          </div>
        </div>

        @if ((resourceValue(docs) ?? []).length > 1) {
          <div class="cfg-quick-nav" role="group" aria-label="Dokument schnell wählen">
            @for (d of resourceValue(docs) ?? []; track d.key) {
              <button
                [zBtn]="d.key === key() ? 'primary' : 'secondary'"
                size="sm"
                type="button"
                [attr.aria-pressed]="d.key === key()"
                [disabled]="dirty() && d.key !== key()"
                (click)="key.set(d.key)"
              >
                {{ shortLabel(d.key) }}
              </button>
            }
          </div>
        }

        @if (conflict()) {
          <z-alert
            role="alert"
            status="warning"
            title="Das Dokument wurde inzwischen geändert"
            icon="warning"
          >
            Jemand hat eine neuere Version gespeichert. Lade sie und übernimm deine Änderungen
            erneut.
            <button
              zAlertAction
              zBtn="secondary"
              size="sm"
              type="button"
              [loading]="reloading()"
              [disabled]="reloading()"
              (click)="reloadCurrent()"
            >
              Neu laden
            </button>
          </z-alert>
        }
        @if (problems().length) {
          <z-alert role="alert" status="danger" title="Das Dokument ist nicht gültig" icon="error">
            Korrigiere diese Stellen und speichere erneut.
            <ul class="app-list">
              @for (p of problems(); track $index) {
                <li>
                  <span class="z-mono">{{ p.path || '/' }}</span>: {{ p.message }}
                </li>
              }
            </ul>
          </z-alert>
        }

        @if (current(); as doc) {
          <z-panel [title]="currentMeta().label" headingLevel="2">
            @if (showJson()) {
              <button
                zPanelActions
                zBtn="ghost"
                size="sm"
                type="button"
                [disabled]="saving() || reloading()"
                (click)="format()"
              >
                Formatieren
              </button>
            }
            <div class="app-content">
              <div class="cfg-meta-row">
                <p class="app-text z-subtle">
                  <span class="z-mono">{{ doc.key }}</span> · Version
                  <span class="z-mono">{{ doc.version }}</span> · geändert
                  {{ date(doc.updatedAt) }} von {{ doc.updatedBy || '–' }}
                </p>
              </div>
              <p class="app-text">{{ currentMeta().description }}</p>
              <div class="cfg-view-bar">
                <z-segment
                  [options]="viewModeOptions"
                  [value]="viewMode()"
                  (valueChange)="setViewMode($event)"
                  ariaLabel="Ansichtsmodus"
                />
                <span class="z-visually-hidden" role="status" aria-live="polite">{{
                  viewModeAnnouncement()
                }}</span>
              </div>
              @if (showForm()) {
                @if (parsedObject(); as obj) {
                  <app-config-form
                    [value]="obj"
                    [schema]="schemaNode()"
                    [disabled]="saving() || reloading()"
                    (valueChange)="applyVisualChange($event)"
                  />
                } @else if (viewMode() === 'form') {
                  <z-alert
                    role="alert"
                    status="warning"
                    title="Formularansicht nicht verfügbar"
                    icon="warning"
                  >
                    Der aktuelle Inhalt ist kein gültiges JSON-Objekt. Wechsle zur JSON-Ansicht, um
                    die Syntax zu korrigieren.
                    <button
                      zAlertAction
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      (click)="setViewMode('json')"
                    >
                      JSON öffnen
                    </button>
                  </z-alert>
                }
              }
              @if (showJson()) {
                <z-field label="JSON" for="cfg-json" [error]="syntaxError()">
                  <textarea
                    zInput
                    mono
                    id="cfg-json"
                    rows="16"
                    spellcheck="false"
                    [disabled]="saving() || reloading()"
                    [invalid]="!!syntaxError()"
                    [value]="text()"
                    (input)="onJsonInput($any($event.target).value)"
                  ></textarea>
                </z-field>
              }
              <z-field label="Kommentar" for="cfg-comment" hint="Erscheint in der Historie.">
                <input
                  zInput
                  id="cfg-comment"
                  [disabled]="saving() || reloading()"
                  [value]="comment()"
                  (input)="comment.set($any($event.target).value)"
                />
              </z-field>
              <div class="z-cluster">
                <button
                  zBtn="primary"
                  type="button"
                  [disabled]="!dirty() || saving() || reloading()"
                  [loading]="saving()"
                  (click)="save(doc)"
                >
                  Speichern
                </button>
                <button
                  zBtn="ghost"
                  type="button"
                  [disabled]="!dirty() || saving() || reloading()"
                  (click)="reset()"
                >
                  Verwerfen
                </button>
                <button
                  zBtn="secondary"
                  type="button"
                  [disabled]="!dirty() || saving() || reloading()"
                  [attr.aria-expanded]="showDiff()"
                  (click)="toggleDiff()"
                >
                  Diff zum letzten Stand
                </button>
                <button
                  zBtn="ghost"
                  type="button"
                  [disabled]="saving() || reloading()"
                  (click)="copyJson(doc)"
                >
                  JSON kopieren
                </button>
              </div>
              @if (showDiff() && dirty()) {
                <section class="cfg-diff" aria-label="Diff zum letzten Stand">
                  <div class="cfg-diff-head">
                    <div class="z-cluster">
                      <span class="title-sm">Diff zum letzten Stand (Version {{ doc.version }})</span>
                      <z-badge status="success">+{{ diffSummary().added }}</z-badge>
                      <z-badge status="danger">−{{ diffSummary().removed }}</z-badge>
                    </div>
                    <button zBtn="ghost" size="sm" type="button" (click)="closeDiff()">
                      Schließen
                    </button>
                  </div>
                  <pre
                    class="cfg-diff-body mono-sm"
                    tabindex="0"
                    role="region"
                    aria-label="Geänderte JSON-Zeilen"
                  >@for (line of diffLines(); track $index) {<span
                      class="cfg-diff-line"
                      [class.cfg-diff-line--add]="line.kind === 'add'"
                      [class.cfg-diff-line--remove]="line.kind === 'remove'"
                    >@if (line.kind === 'add') {<span class="z-visually-hidden">Hinzugefügt: </span>+ {{ line.text }}} @else if (line.kind === 'remove') {<span class="z-visually-hidden">Entfernt: </span>− {{ line.text }}} @else {  {{ line.text }}}</span>
}</pre>
                </section>
              }
              <z-disclosure title="JSON-Schema" summary="Regeln, gegen die der Server prüft">
                @if (schema.error()) {
                  <p class="app-text z-muted">
                    Das Schema ist nicht geladen: {{ message(schema.error()) }}
                  </p>
                } @else if (resourceValue(schema); as s) {
                  <pre class="app-pre">{{ pretty(s) }}</pre>
                } @else {
                  <app-loading label="Schema wird geladen" [rows]="1" />
                }
              </z-disclosure>
            </div>
          </z-panel>

          <z-panel title="Historie" headingLevel="2" flush>
            @if (history.error()) {
              <app-load-error [error]="history.error()" (retry)="history.reload()" />
            } @else if (history.isLoading() && !history.hasValue()) {
              <app-loading label="Historie wird geladen" [rows]="2" />
            } @else if ((resourceValue(history) ?? []).length === 0) {
              <z-empty-state title="Keine früheren Versionen"
                >Jede Änderung legt eine Version an.</z-empty-state
              >
            } @else {
              @if ((resourceValue(history) ?? []).length > 1) {
                <div class="app-panel-inset">
                  <div class="cfg-history-filter">
                    <z-field label="Historie filtern" for="cfg-history-filter">
                      <input
                        zInput
                        type="search"
                        id="cfg-history-filter"
                        placeholder="Version, Person oder Kommentar…"
                        [value]="historyQuery()"
                        (input)="historyQuery.set($any($event.target).value)"
                      />
                    </z-field>
                    <div class="z-cluster">
                      <span class="z-subtle" role="status" aria-live="polite">{{
                        historyCountLabel()
                      }}</span>
                      @if (hasHistoryQuery()) {
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          (click)="historyQuery.set('')"
                        >
                          Filter zurücksetzen
                        </button>
                      }
                    </div>
                  </div>
                </div>
              }
              @if (filteredHistory().length === 0) {
                <z-empty-state [title]="'Keine Versionen für „' + historyQuery().trim() + '“'">
                  Passe den Suchbegriff an oder setze den Filter zurück.
                </z-empty-state>
              } @else {
                <z-table-container ariaLabel="Historie">
                  <table zTable>
                    <caption class="z-visually-hidden">
                      Versionshistorie von {{ currentMeta().label }}
                    </caption>
                    <thead>
                      <tr>
                        <th scope="col">Version</th>
                        <th scope="col">Geändert</th>
                        <th scope="col">Von</th>
                        <th scope="col">Kommentar</th>
                        <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                      </tr>
                    </thead>
                    <tbody>
                      @for (h of filteredHistory(); track h.version) {
                        <tr>
                          <td class="z-mono">{{ h.version }}</td>
                          <td class="z-mono">{{ date(h.changedAt) }}</td>
                          <td>{{ h.changedBy }}</td>
                          <td class="cfg-cell-wrap">{{ h.comment || '–' }}</td>
                          <td>
                            @if (h.version !== doc.version) {
                              <div class="app-actions">
                                <button
                                  zBtn="ghost"
                                  size="sm"
                                  type="button"
                                  [loading]="restoring() === h.version"
                                  [disabled]="dirty() || reloading() || restoring() !== null"
                                  (click)="restore(doc, h)"
                                >
                                  Wiederherstellen<span class="z-visually-hidden">
                                    Version {{ h.version }}</span
                                  >
                                </button>
                              </div>
                            }
                          </td>
                        </tr>
                      }
                    </tbody>
                  </table>
                </z-table-container>
              }
            }
          </z-panel>
        }
      </div>
    }
  `,
})
export class SettingsConfig {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);

  protected readonly resourceValue = resourceValue;

  protected readonly docs = resource({
    loader: ({ abortSignal }) => this.api.configDocuments(abortSignal),
  });
  protected readonly key = linkedSignal(() => resourceValue(this.docs)?.[0]?.key ?? '');
  /** Documents saved, restored or reloaded since the list was loaded, by key. */
  private readonly latest = signal<Record<string, ConfigDocument>>({});
  /** Latest saved state of the selected document; updated after save and restore. */
  protected readonly current = computed<ConfigDocument | undefined>(
    () => this.latest()[this.key()] ?? resourceValue(this.docs)?.find((d) => d.key === this.key()),
  );
  protected readonly history = resource({
    params: () => {
      const doc = this.current();
      return doc ? { key: doc.key, version: doc.version } : undefined;
    },
    loader: ({ params, abortSignal }) => this.api.configHistory(params.key, abortSignal),
  });
  protected readonly schema = resource({
    params: () => this.key() || undefined,
    loader: ({ params, abortSignal }) => this.api.configSchema(params, abortSignal),
  });

  private readonly original = computed(() => this.pretty(this.current()?.data ?? {}));
  protected readonly text = linkedSignal(() => this.original());
  protected readonly comment = linkedSignal<string, string>({
    source: () => this.key(),
    computation: () => '',
  });
  protected readonly saving = signal(false);
  protected readonly reloading = signal(false);
  protected readonly restoring = signal<number | null>(null);
  protected readonly saveAnnouncement = linkedSignal<string, string>({
    source: () => this.key(),
    computation: () => '',
  });
  protected readonly actionAnnouncement = linkedSignal<string, string>({
    source: () => this.key(),
    computation: () => '',
  });
  // Reset validation and conflict messages whenever the selected document changes.
  protected readonly problems = linkedSignal<string, ValidationDetail[]>({
    source: () => this.key(),
    computation: () => [],
  });
  protected readonly conflict = linkedSignal<string, boolean>({
    source: () => this.key(),
    computation: () => false,
  });
  protected readonly syntaxError = linkedSignal<string, string>({
    source: () => this.key(),
    computation: () => '',
  });
  protected readonly historyQuery = linkedSignal<string, string>({
    source: () => this.key(),
    computation: () => '',
  });
  protected readonly hasHistoryQuery = computed(() => this.historyQuery().trim().length > 0);
  protected readonly filteredHistory = computed(() => {
    const all = resourceValue(this.history) ?? [];
    const q = this.historyQuery().trim().toLowerCase();
    if (!q) {
      return all;
    }
    return all.filter(
      (h) =>
        String(h.version).includes(q) ||
        h.changedBy.toLowerCase().includes(q) ||
        (h.comment ?? '').toLowerCase().includes(q) ||
        this.date(h.changedAt).toLowerCase().includes(q),
    );
  });
  protected readonly historyCountLabel = computed(() => {
    const total = (resourceValue(this.history) ?? []).length;
    if (this.hasHistoryQuery()) {
      return `${this.filteredHistory().length} von ${total} Versionen`;
    }
    return total === 1 ? '1 Version' : `${total} Versionen`;
  });
  protected readonly viewModeOptions = VIEW_MODE_OPTIONS;
  protected readonly viewMode = signal<ConfigViewMode>('both');
  protected readonly viewModeAnnouncement = signal('');
  protected readonly showForm = computed(() => this.viewMode() !== 'json');
  protected readonly showJson = computed(() => this.viewMode() !== 'form');
  protected readonly currentMeta = computed(() => configDocMeta(this.key()));
  protected readonly docHint = computed(() =>
    this.dirty()
      ? 'Speichere oder verwirf deine Änderungen, um ein anderes Dokument zu öffnen.'
      : this.currentMeta().description,
  );
  readonly dirty = computed(() => this.text() !== this.original());
  protected readonly showDiff = linkedSignal<string, boolean>({
    source: () => `${this.key()}:${this.dirty()}`,
    computation: () => false,
  });
  protected readonly diffLines = computed<DiffLine[]>(() =>
    this.showDiff() && this.dirty() ? computeLineDiff(this.original(), this.text()) : [],
  );
  protected readonly diffSummary = computed(() => diffStats(this.diffLines()));
  protected readonly parsedObject = computed<Record<string, unknown> | null>(() => {
    const res = parseJson(this.text());
    if (res.error || typeof res.value !== 'object' || res.value === null || Array.isArray(res.value)) {
      return null;
    }
    return res.value as Record<string, unknown>;
  });
  protected readonly schemaNode = computed<ConfigSchemaNode | null>(() => {
    const s = resourceValue(this.schema);
    if (typeof s !== 'object' || s === null || Array.isArray(s)) {
      return null;
    }
    return s as ConfigSchemaNode;
  });

  protected readonly date = formatDateTime;
  protected readonly message = errorMessage;

  protected optionLabel(key: string): string {
    const meta = configDocMeta(key);
    return meta.label === key ? key : `${meta.label} (${key})`;
  }

  protected shortLabel(key: string): string {
    return configDocMeta(key).label;
  }

  protected setViewMode(mode: string): void {
    if ((mode === 'both' || mode === 'form' || mode === 'json') && mode !== this.viewMode()) {
      this.viewMode.set(mode);
      const label = VIEW_MODE_OPTIONS.find((o) => o.value === mode)?.label ?? mode;
      this.viewModeAnnouncement.set(`Ansicht gewechselt: ${label}`);
    }
  }

  protected onJsonInput(value: string): void {
    this.text.set(value);
    if (this.syntaxError() && !parseJson(value).error) {
      this.syntaxError.set('');
    }
  }

  protected applyVisualChange(next: unknown): void {
    this.syntaxError.set('');
    this.text.set(this.pretty(next));
  }

  protected pretty(value: unknown): string {
    return JSON.stringify(value, null, 2);
  }

  protected format(): void {
    const parsed = parseJson(this.text());
    if (parsed.error) {
      this.syntaxError.set(parsed.error);
      return;
    }
    this.syntaxError.set('');
    this.text.set(this.pretty(parsed.value));
  }

  protected reset(): void {
    this.text.set(this.original());
    this.problems.set([]);
    this.conflict.set(false);
    this.syntaxError.set('');
  }

  protected toggleDiff(): void {
    if (!this.dirty()) {
      return;
    }
    const next = !this.showDiff();
    this.showDiff.set(next);
    if (next) {
      const stats = this.diffSummary();
      this.actionAnnouncement.set(
        `Diff zum letzten Stand geöffnet: ${stats.added} hinzugefügt, ${stats.removed} entfernt.`,
      );
    } else {
      this.actionAnnouncement.set('Diff zum letzten Stand geschlossen.');
    }
  }

  protected closeDiff(): void {
    this.showDiff.set(false);
    this.actionAnnouncement.set('Diff zum letzten Stand geschlossen.');
  }

  /** Copies only the currently displayed config document JSON (never hidden secrets). */
  protected async copyJson(doc: ConfigDocument): Promise<void> {
    const label = configDocMeta(doc.key).label;
    try {
      const clipboard = globalThis.navigator?.clipboard;
      if (!clipboard?.writeText) {
        throw new Error('Clipboard unavailable');
      }
      await clipboard.writeText(this.text());
      const msg = `JSON für ${label} in die Zwischenablage kopiert.`;
      this.actionAnnouncement.set(msg);
      this.toast.success('JSON kopiert');
    } catch {
      const msg = 'JSON konnte nicht kopiert werden.';
      this.actionAnnouncement.set(msg);
      this.toast.error(msg);
    }
  }

  private remember(doc: ConfigDocument): void {
    this.latest.update((m) => ({ ...m, [doc.key]: doc }));
  }

  protected async reloadCurrent(): Promise<void> {
    if (this.reloading()) {
      return;
    }
    const key = this.key();
    this.reloading.set(true);
    try {
      const doc = await this.api.configDocument(key);
      this.remember(doc);
      if (this.key() === key) {
        this.conflict.set(false);
      }
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.reloading.set(false);
    }
  }

  protected async save(doc: ConfigDocument): Promise<void> {
    if (this.saving() || this.reloading()) {
      return;
    }
    const parsed = parseJson(this.text());
    if (parsed.error) {
      this.syntaxError.set(parsed.error);
      return;
    }
    this.syntaxError.set('');
    this.problems.set([]);
    this.conflict.set(false);
    this.saveAnnouncement.set('');
    this.saving.set(true);
    try {
      const saved = await this.api.saveConfig(
        doc.key,
        parsed.value,
        doc.version,
        this.comment() || undefined,
      );
      this.remember(saved);
      this.comment.set('');
      const msg = `${configDocMeta(doc.key).label} gespeichert, Version ${saved.version}`;
      this.saveAnnouncement.set(msg);
      this.toast.success(msg);
    } catch (e) {
      if (e instanceof ApiError && e.status === 422) {
        this.problems.set(e.details.length ? e.details : [{ path: '', message: e.message }]);
      } else if (e instanceof ApiError && e.status === 409) {
        this.conflict.set(true);
      } else {
        this.toast.error(`Nicht gespeichert: ${errorMessage(e)}`);
      }
    } finally {
      this.saving.set(false);
    }
  }

  protected restore(doc: ConfigDocument, entry: ConfigHistoryEntry): void {
    if (this.reloading() || this.restoring() !== null) {
      return;
    }
    this.dialog
      .confirm({
        title: `Version ${entry.version} wiederherstellen?`,
        body: `Der Inhalt von Version ${entry.version} wird als neue Version von ${doc.key} gespeichert. Die aktuelle Version bleibt in der Historie.`,
        confirmLabel: 'Wiederherstellen',
        cancelLabel: 'Abbrechen',
      })
      .subscribe(async (ok) => {
        if (!ok || this.reloading() || this.restoring() !== null) {
          return;
        }
        this.restoring.set(entry.version);
        try {
          const restored = await this.api.restoreConfig(doc.key, entry.version);
          this.remember(restored);
          if (this.key() === doc.key) {
            this.conflict.set(false);
            this.problems.set([]);
            this.syntaxError.set('');
            const msg = `Version ${entry.version} wiederhergestellt`;
            this.saveAnnouncement.set(msg);
          }
          this.toast.success(`Version ${entry.version} wiederhergestellt`);
        } catch (e) {
          this.toast.error(errorMessage(e));
        } finally {
          this.restoring.set(null);
        }
      });
  }
}
