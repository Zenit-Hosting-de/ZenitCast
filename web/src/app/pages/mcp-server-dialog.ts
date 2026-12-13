import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, Injector, afterNextRender, computed, inject, signal } from '@angular/core';
import { FormField, form, submit, validate } from '@angular/forms/signals';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZCheckbox,
  ZDialogActions,
  ZDialogLayout,
  ZDisclosure,
  ZField,
  ZInput,
  ZSelect,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import {
  MCP_TRANSPORTS,
  MCP_TRANSPORT_LABEL,
  MEDIA_CAPABILITIES,
  MEDIA_CAPABILITY_LABEL,
} from '../core/format';
import {
  MCPProviderPreset,
  MCPServerInput,
  MCPServerPatch,
  MCPServerView,
  MCPTool,
  MCPToolMapping,
  MCPTransport,
  MediaCapability,
} from '../core/models';
import { fieldError } from '../shared/forms';

export interface McpServerDialogData {
  server: MCPServerView | null;
  preset?: MCPProviderPreset | null;
  tools?: MCPTool[];
}

type KeyMode = 'keep' | 'replace' | 'remove';

interface KeyValueEntry {
  key: string;
  value: string;
}

function toEntries(record: Record<string, string> | undefined): KeyValueEntry[] {
  return Object.entries(record ?? {}).map(([key, value]) => ({ key, value }));
}

function fromEntries(entries: KeyValueEntry[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const entry of entries) {
    const key = entry.key.trim();
    if (key) {
      out[key] = entry.value;
    }
  }
  return out;
}

function parseArgs(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
}

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value);
    return url.protocol === 'http:' || url.protocol === 'https:';
  } catch {
    return false;
  }
}

/** Create or edit an MCP server configuration. Closes with the saved server view. */
@Component({
  selector: 'app-mcp-server-dialog',
  imports: [
    FormField,
    ZAlert,
    ZBadge,
    ZButton,
    ZCheckbox,
    ZDialogActions,
    ZDialogLayout,
    ZDisclosure,
    ZField,
    ZInput,
    ZSelect,
    ZToggle,
  ],
  template: `
    <z-dialog [title]="dialogTitle()">
      <div class="app-form">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht gespeichert" icon="error">{{
            error()
          }}</z-alert>
        }

        <z-field label="Name" for="mcp-name" [error]="err(f.name())">
          <input zInput id="mcp-name" [formField]="f.name" />
        </z-field>

        <div class="app-row app-row--top">
          <z-field label="Transport" for="mcp-transport">
            <z-select>
              <select id="mcp-transport" [formField]="f.transport">
                @for (t of transports; track t) {
                  <option [value]="t">{{ transportLabel[t] }}</option>
                }
              </select>
            </z-select>
          </z-field>

          <z-field
            label="Timeout (Sekunden)"
            for="mcp-timeout"
            [error]="err(f.timeoutSeconds())"
          >
            <input
              zInput
              mono
              id="mcp-timeout"
              type="number"
              [formField]="f.timeoutSeconds"
            />
          </z-field>
        </div>

        @if (isStdio()) {
          <z-field label="Befehl" for="mcp-command" [error]="err(f.command())">
            <input
              zInput
              mono
              id="mcp-command"
              placeholder="z. B. npx"
              [formField]="f.command"
            />
          </z-field>
          <z-field
            label="Argumente"
            for="mcp-args"
            hint="Ein Argument pro Zeile, z. B. -y in der ersten und das Paket in der zweiten Zeile."
          >
            <textarea
              zInput
              mono
              id="mcp-args"
              rows="3"
              spellcheck="false"
              [formField]="f.argsText"
            ></textarea>
          </z-field>
        } @else {
          <z-field label="Endpunkt-URL" for="mcp-endpoint" [error]="err(f.endpoint())">
            <input
              zInput
              mono
              id="mcp-endpoint"
              type="url"
              placeholder="https://example.com/mcp"
              [formField]="f.endpoint"
            />
          </z-field>
        }

        <fieldset class="app-fieldset">
          <legend>Unterstützte Medien-Capabilities</legend>
          <div class="z-cluster">
            @for (cap of allCapabilities; track cap) {
              <z-checkbox
                [checked]="capabilities().includes(cap)"
                (checkedChange)="toggleCapability(cap, $event)"
              >
                {{ capabilityLabel[cap] }}
              </z-checkbox>
            }
          </div>
        </fieldset>

        <fieldset class="app-fieldset">
          <legend>API-Key{{ apiKeyRequired() ? ' (erforderlich)' : ' (optional)' }}</legend>
          <div class="app-form">
            @if (keyStored() && keyMode() === 'keep') {
              <div class="z-cluster">
                <z-badge status="success" dot>API-Key hinterlegt</z-badge>
                <button zBtn="secondary" size="sm" type="button" (click)="replaceKey()">
                  API-Key ersetzen
                </button>
                <button zBtn="ghost" size="sm" type="button" (click)="setKeyMode('remove')">
                  API-Key entfernen
                </button>
              </div>
              <p class="app-text z-muted">
                Aus Sicherheitsgründen werden bestehende API-Keys nie im Klartext angezeigt.
              </p>
            } @else if (keyMode() === 'remove') {
              <div class="z-cluster">
                <z-badge status="warning" dot>API-Key wird beim Speichern entfernt</z-badge>
                <button zBtn="ghost" size="sm" type="button" (click)="setKeyMode('keep')">
                  API-Key behalten
                </button>
              </div>
            } @else {
              <z-field
                label="API-Key"
                for="mcp-apikey"
                [hint]="
                  keyStored()
                    ? 'Neuer API-Key ersetzt den gespeicherten Key. Bestehende Keys werden aus Sicherheitsgründen nie im Klartext angezeigt.'
                    : 'Wird verschlüsselt gespeichert und aus Sicherheitsgründen nie im Klartext angezeigt.'
                "
              >
                <input
                  zInput
                  mono
                  id="mcp-apikey"
                  type="password"
                  autocomplete="new-password"
                  spellcheck="false"
                  [value]="apiKey()"
                  (input)="apiKey.set($any($event.target).value)"
                />
              </z-field>
              @if (keyStored()) {
                <div>
                  <button zBtn="ghost" size="sm" type="button" (click)="setKeyMode('keep')">
                    API-Key behalten
                  </button>
                </div>
              }
            }
          </div>
        </fieldset>

        <fieldset class="app-fieldset">
          <legend>Tool-Mapping (optional)</legend>
          <div class="app-form">
            @if (data.server && availableTools().length === 0) {
              <div class="z-cluster">
                <button
                  zBtn="secondary"
                  size="sm"
                  type="button"
                  [loading]="loadingTools()"
                  (click)="loadTools()"
                >
                  Erkannte Tools laden
                </button>
                @if (toolsError()) {
                  <span class="z-muted">{{ toolsError() }}</span>
                }
              </div>
            }
            @for (row of toolRows; track row.cap) {
              <div class="app-form">
                <z-field [label]="row.label" [for]="row.id">
                  <input
                    zInput
                    mono
                    [id]="row.id"
                    placeholder="Tool-Name"
                    [formField]="toolField(row.cap)"
                  />
                </z-field>
                @if (availableTools().length > 0) {
                  <z-select size="sm">
                    <select
                      [attr.aria-label]="row.label + ' aus erkannten Tools übernehmen'"
                      [value]="toolValue(row.cap)"
                      (change)="setTool(row.cap, $any($event.target).value)"
                    >
                      <option value="">Aus erkannten Tools wählen…</option>
                      @for (t of availableTools(); track t.name) {
                        <option [value]="t.name" [selected]="t.name === toolValue(row.cap)">
                          {{ t.name }}
                        </option>
                      }
                    </select>
                  </z-select>
                }
              </div>
            }
          </div>
        </fieldset>

        <z-disclosure
          title="Erweiterte Einstellungen"
          summary="Secret-Header/Env, Custom-Header & Umgebungsvariablen"
        >
          <div class="app-form">
            @if (isStdio()) {
              <z-field
                label="API-Key Umgebungsvariable"
                for="mcp-secret-env"
                hint="Name der Umgebungsvariable für den API-Key (z. B. ELEVENLABS_API_KEY)."
              >
                <input zInput mono id="mcp-secret-env" [formField]="f.secretEnvVar" />
              </z-field>

              <fieldset class="app-fieldset">
                <legend>Umgebungsvariablen</legend>
                <div class="app-form">
                  @for (entry of env(); track $index) {
                    <div class="app-row">
                      <z-field label="Name" [for]="'mcp-env-k-' + $index">
                        <input
                          zInput
                          mono
                          [id]="'mcp-env-k-' + $index"
                          [value]="entry.key"
                          (input)="updateEntry('env', $index, 'key', $any($event.target).value)"
                        />
                      </z-field>
                      <z-field label="Wert" [for]="'mcp-env-v-' + $index">
                        <input
                          zInput
                          mono
                          [id]="'mcp-env-v-' + $index"
                          [value]="entry.value"
                          (input)="updateEntry('env', $index, 'value', $any($event.target).value)"
                        />
                      </z-field>
                      <button
                        zBtn="ghost"
                        size="sm"
                        type="button"
                        (click)="removeEntry('env', $index)"
                      >
                        Entfernen
                      </button>
                    </div>
                  }
                  <div>
                    <button zBtn="secondary" size="sm" type="button" (click)="addEntry('env')">
                      Variable hinzufügen
                    </button>
                  </div>
                </div>
              </fieldset>
            } @else {
              <div class="app-row app-row--top">
                <z-field
                  label="Secret-Header"
                  for="mcp-secret-header"
                  hint="z. B. Authorization"
                >
                  <input zInput mono id="mcp-secret-header" [formField]="f.secretHeader" />
                </z-field>
                <z-field label="Secret-Präfix" for="mcp-secret-prefix" hint="z. B. Bearer ">
                  <input zInput mono id="mcp-secret-prefix" [formField]="f.secretPrefix" />
                </z-field>
              </div>

              <fieldset class="app-fieldset">
                <legend>Custom-Header</legend>
                <div class="app-form">
                  @for (entry of headers(); track $index) {
                    <div class="app-row">
                      <z-field label="Header-Name" [for]="'mcp-hdr-k-' + $index">
                        <input
                          zInput
                          mono
                          [id]="'mcp-hdr-k-' + $index"
                          [value]="entry.key"
                          (input)="updateEntry('headers', $index, 'key', $any($event.target).value)"
                        />
                      </z-field>
                      <z-field label="Header-Wert" [for]="'mcp-hdr-v-' + $index">
                        <input
                          zInput
                          mono
                          [id]="'mcp-hdr-v-' + $index"
                          [value]="entry.value"
                          (input)="
                            updateEntry('headers', $index, 'value', $any($event.target).value)
                          "
                        />
                      </z-field>
                      <button
                        zBtn="ghost"
                        size="sm"
                        type="button"
                        (click)="removeEntry('headers', $index)"
                      >
                        Entfernen
                      </button>
                    </div>
                  }
                  <div>
                    <button zBtn="secondary" size="sm" type="button" (click)="addEntry('headers')">
                      Header hinzufügen
                    </button>
                  </div>
                </div>
              </fieldset>
            }
          </div>
        </z-disclosure>

        <div class="app-row">
          <z-toggle [formField]="f.enabled" ariaLabel="Server aktiv" />
          <span>Server aktiv</span>
        </div>
      </div>

      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" (click)="ref.close()">Abbrechen</button>
        <button zBtn="primary" type="button" [loading]="busy()" (click)="save()">Speichern</button>
      </ng-container>
    </z-dialog>
  `,
})
export class McpServerDialog {
  protected readonly data = inject<McpServerDialogData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<MCPServerView>>(DialogRef);
  private readonly api = inject(Api);
  private readonly injector = inject(Injector);
  protected readonly err = fieldError;

  protected readonly transports = MCP_TRANSPORTS;
  protected readonly transportLabel = MCP_TRANSPORT_LABEL;
  protected readonly allCapabilities = MEDIA_CAPABILITIES;
  protected readonly capabilityLabel = MEDIA_CAPABILITY_LABEL;
  protected readonly toolRows: { cap: MediaCapability; id: string; label: string }[] = [
    { cap: 'image', id: 'mcp-tool-image', label: 'Bild-Tool (image)' },
    { cap: 'video', id: 'mcp-tool-video', label: 'Video-Tool (video)' },
    { cap: 'audio', id: 'mcp-tool-audio', label: 'Audio-Tool (audio)' },
  ];

  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly keyStored = signal(!!this.data.server?.hasApiKey);
  protected readonly keyMode = signal<KeyMode>(this.data.server?.hasApiKey ? 'keep' : 'replace');
  protected readonly apiKey = signal('');
  protected readonly capabilities = signal<MediaCapability[]>(
    this.data.server?.capabilities
      ? [...this.data.server.capabilities]
      : [...(this.data.preset?.capabilities ?? [])],
  );
  protected readonly headers = signal<KeyValueEntry[]>(toEntries(this.data.server?.headers));
  protected readonly env = signal<KeyValueEntry[]>(toEntries(this.data.server?.env));
  protected readonly availableTools = signal<MCPTool[]>(this.data.tools ?? []);
  protected readonly loadingTools = signal(false);
  protected readonly toolsError = signal('');

  protected readonly dialogTitle = computed(() => {
    if (this.data.server) {
      return 'MCP-Server bearbeiten';
    }
    if (this.data.preset) {
      return `${this.data.preset.name} hinzufügen`;
    }
    return 'MCP-Server hinzufügen';
  });

  protected readonly apiKeyRequired = computed(() => !!this.data.preset?.requiresApiKey);

  protected readonly model = signal({
    name:
      this.data.server?.name ??
      (this.data.preset && this.data.preset.id !== 'custom' ? this.data.preset.name : ''),
    transport: (this.data.server?.transport ??
      this.data.preset?.defaultTransport ??
      'http') as MCPTransport,
    endpoint: this.data.server?.endpoint ?? this.data.preset?.defaultEndpoint ?? '',
    command: this.data.server?.command ?? this.data.preset?.defaultCommand ?? '',
    argsText: (this.data.server?.args ?? this.data.preset?.defaultArgs ?? []).join('\n'),
    timeoutSeconds: this.data.server?.timeoutSeconds ?? 30,
    secretHeader: this.data.server?.secretHeader ?? this.data.preset?.defaultSecretHeader ?? '',
    secretPrefix: this.data.server?.secretPrefix ?? this.data.preset?.defaultSecretPrefix ?? '',
    secretEnvVar: this.data.server?.secretEnvVar ?? this.data.preset?.defaultSecretEnvVar ?? '',
    toolImage: this.data.server?.toolMapping?.image ?? '',
    toolVideo: this.data.server?.toolMapping?.video ?? '',
    toolAudio: this.data.server?.toolMapping?.audio ?? '',
    enabled: this.data.server?.enabled ?? true,
  });

  protected readonly f = form(this.model, (p) => {
    validate(p.name, ({ value }) =>
      value().trim() ? undefined : { kind: 'required', message: 'Gib dem MCP-Server einen Namen.' },
    );
    validate(p.endpoint, ({ value, valueOf }) => {
      const transport = valueOf(p.transport);
      if (transport !== 'http' && transport !== 'sse') {
        return undefined;
      }
      const raw = value().trim();
      if (!raw || !isHttpUrl(raw)) {
        return { kind: 'url', message: 'Gib eine gültige http://- oder https://-URL ein.' };
      }
      return undefined;
    });
    validate(p.command, ({ value, valueOf }) => {
      if (valueOf(p.transport) !== 'stdio') {
        return undefined;
      }
      return value().trim()
        ? undefined
        : { kind: 'required', message: 'Gib einen Befehl für Stdio ein.' };
    });
    validate(p.timeoutSeconds, ({ value }) => {
      const n = Number(value());
      return Number.isFinite(n) && n > 0
        ? undefined
        : { kind: 'min', message: 'Das Timeout muss größer als 0 Sekunden sein.' };
    });
  });

  protected readonly isStdio = computed(() => this.model().transport === 'stdio');

  protected toggleCapability(cap: MediaCapability, on: boolean): void {
    const rest = this.capabilities().filter((c) => c !== cap);
    this.capabilities.set(on ? [...rest, cap] : rest);
  }

  protected setKeyMode(mode: KeyMode): void {
    this.keyMode.set(mode);
    this.apiKey.set('');
  }

  protected replaceKey(): void {
    this.setKeyMode('replace');
    afterNextRender(() => document.getElementById('mcp-apikey')?.focus(), {
      injector: this.injector,
    });
  }

  protected toolField(cap: MediaCapability) {
    switch (cap) {
      case 'image':
        return this.f.toolImage;
      case 'video':
        return this.f.toolVideo;
      case 'audio':
        return this.f.toolAudio;
    }
  }

  protected toolValue(cap: MediaCapability): string {
    const m = this.model();
    switch (cap) {
      case 'image':
        return m.toolImage;
      case 'video':
        return m.toolVideo;
      case 'audio':
        return m.toolAudio;
    }
  }

  protected setTool(cap: MediaCapability, value: string): void {
    const key = cap === 'image' ? 'toolImage' : cap === 'video' ? 'toolVideo' : 'toolAudio';
    this.model.update((m) => ({ ...m, [key]: value }));
  }

  protected addEntry(target: 'headers' | 'env'): void {
    const sig = target === 'headers' ? this.headers : this.env;
    sig.update((list) => [...list, { key: '', value: '' }]);
  }

  protected updateEntry(
    target: 'headers' | 'env',
    index: number,
    field: 'key' | 'value',
    value: string,
  ): void {
    const sig = target === 'headers' ? this.headers : this.env;
    sig.update((list) => list.map((item, i) => (i === index ? { ...item, [field]: value } : item)));
  }

  protected removeEntry(target: 'headers' | 'env', index: number): void {
    const sig = target === 'headers' ? this.headers : this.env;
    sig.update((list) => list.filter((_, i) => i !== index));
  }

  protected async loadTools(): Promise<void> {
    if (!this.data.server || this.loadingTools()) {
      return;
    }
    this.loadingTools.set(true);
    this.toolsError.set('');
    try {
      const tools = await this.api.mcpServerTools(this.data.server.id);
      this.availableTools.set(tools);
      if (tools.length === 0) {
        this.toolsError.set('Keine Tools gefunden. Starte ggf. zuerst den Verbindungstest.');
      }
    } catch (e) {
      this.toolsError.set(errorMessage(e));
    } finally {
      this.loadingTools.set(false);
    }
  }

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    await submit(this.f, async () => {
      const m = this.model();
      const toolMapping: MCPToolMapping = {};
      if (m.toolImage.trim()) {
        toolMapping.image = m.toolImage.trim();
      }
      if (m.toolVideo.trim()) {
        toolMapping.video = m.toolVideo.trim();
      }
      if (m.toolAudio.trim()) {
        toolMapping.audio = m.toolAudio.trim();
      }

      const stdio = m.transport === 'stdio';
      const base: MCPServerInput = {
        name: m.name.trim(),
        preset: this.data.server?.preset ?? this.data.preset?.id ?? 'custom',
        enabled: m.enabled,
        transport: m.transport,
        endpoint: stdio ? '' : m.endpoint.trim(),
        command: stdio ? m.command.trim() : '',
        args: stdio ? parseArgs(m.argsText) : [],
        headers: stdio ? {} : fromEntries(this.headers()),
        env: stdio ? fromEntries(this.env()) : {},
        capabilities: this.capabilities(),
        timeoutSeconds: Math.round(Number(m.timeoutSeconds)),
        secretHeader: stdio ? '' : m.secretHeader.trim(),
        secretPrefix: stdio ? '' : m.secretPrefix,
        secretEnvVar: stdio ? m.secretEnvVar.trim() : '',
        toolMapping,
      };

      this.busy.set(true);
      this.error.set('');
      try {
        let saved: MCPServerView;
        if (this.data.server) {
          const patch: MCPServerPatch = { ...base };
          const mode = this.keyMode();
          const trimmedKey = this.apiKey().trim();
          if (mode === 'remove' && this.keyStored()) {
            patch.clearApiKey = true;
          } else if (mode === 'replace' && trimmedKey) {
            patch.apiKey = trimmedKey;
          }
          saved = await this.api.updateMcpServer(this.data.server.id, patch);
        } else {
          const trimmedKey = this.apiKey().trim();
          if (trimmedKey) {
            base.apiKey = trimmedKey;
          }
          saved = await this.api.createMcpServer(base);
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
