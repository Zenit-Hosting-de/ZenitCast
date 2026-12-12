import { Component, computed, inject, resource, signal } from '@angular/core';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZDisclosure,
  ZEmptyAction,
  ZEmptyState,
  ZPanel,
  ZPanelActions,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import {
  MCP_TRANSPORT_LABEL,
  MEDIA_CAPABILITIES,
  MEDIA_CAPABILITY_LABEL,
  formatDuration,
} from '../core/format';
import { MCPProviderPreset, MCPServerView, MCPTestResult, MediaCapability } from '../core/models';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { McpServerDialog, McpServerDialogData } from './mcp-server-dialog';

export { McpServerDialog } from './mcp-server-dialog';

/** MCP server & media provider management (OpenArt, ElevenLabs, custom MCP servers). */
@Component({
  selector: 'app-settings-mcp',
  imports: [
    LoadError,
    Loading,
    ZAlert,
    ZBadge,
    ZButton,
    ZDisclosure,
    ZEmptyAction,
    ZEmptyState,
    ZPanel,
    ZPanelActions,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  template: `
    <div class="app-content">
      <section class="app-content" aria-labelledby="mcp-presets-heading">
        <h2 id="mcp-presets-heading" class="app-subheading">Schnellstart mit Vorlagen</h2>

        @if (presets.error()) {
          <app-load-error [error]="presets.error()" (retry)="presets.reload()" />
        } @else if (presets.isLoading() && !presets.hasValue()) {
          <app-loading label="Provider-Vorlagen werden geladen" [rows]="2" />
        } @else {
          <div class="app-columns">
            @for (p of presets.value() ?? []; track p.id) {
              <z-panel [title]="p.name" headingLevel="3">
                <div class="app-content">
                  <div class="z-cluster">
                    <z-badge>{{ transportLabel[p.defaultTransport] }}</z-badge>
                    @for (cap of p.capabilities; track cap) {
                      <z-badge status="info">{{ capabilityLabel[cap] }}</z-badge>
                    }
                    @if (p.requiresApiKey) {
                      <z-badge status="warning">API-Key nötig</z-badge>
                    }
                  </div>
                  <p class="app-text">{{ p.description }}</p>
                  <div class="z-cluster">
                    <button
                      zBtn="secondary"
                      size="sm"
                      type="button"
                      (click)="createFromPreset(p)"
                    >
                      Aus Vorlage hinzufügen<span class="z-visually-hidden"> {{ p.name }}</span>
                    </button>
                    @if (safeUrl(p.docsUrl); as docs) {
                      <a zBtn="ghost" size="sm" [href]="docs" target="_blank" rel="noopener noreferrer">
                        Dokumentation<span class="z-visually-hidden"> für {{ p.name }}</span>
                      </a>
                    }
                  </div>
                </div>
              </z-panel>
            }
          </div>
        }
      </section>

      <section class="app-content" aria-labelledby="mcp-servers-heading">
        <div class="app-split">
          <h2 id="mcp-servers-heading" class="app-subheading">Konfigurierte MCP-Server</h2>
          <button zBtn="primary" size="sm" type="button" (click)="createCustom()">
            Server hinzufügen
          </button>
        </div>

        @if (servers.error()) {
          <app-load-error [error]="servers.error()" (retry)="servers.reload()" />
        } @else if (servers.isLoading() && !servers.hasValue()) {
          <app-loading label="MCP-Server werden geladen" />
        } @else if ((servers.value() ?? []).length === 0) {
          <z-panel title="Keine MCP-Server" headingLevel="3">
            <z-empty-state title="Noch kein MCP-Server konfiguriert">
              Wähle oben eine Vorlage wie OpenArt oder ElevenLabs oder lege einen eigenen
              MCP-Server an.
              <button zEmptyAction zBtn="secondary" type="button" (click)="createCustom()">
                Server hinzufügen
              </button>
            </z-empty-state>
          </z-panel>
        } @else {
          @for (s of servers.value() ?? []; track s.id) {
            <z-panel [title]="s.name" headingLevel="3">
              <div zPanelActions class="z-cluster">
                <z-toggle
                  [checked]="s.enabled"
                  [ariaLabel]="s.name + ' aktiv'"
                  (checkedChange)="setEnabled(s, $event)"
                />
                <z-badge [status]="s.enabled ? 'success' : 'neutral'" dot>{{
                  s.enabled ? 'Aktiv' : 'Inaktiv'
                }}</z-badge>
              </div>

              <div class="app-content">
                <div class="z-cluster">
                  <z-badge>{{ transportLabel[s.transport] }}</z-badge>
                  @if (s.preset) {
                    <z-badge>{{ presetLabel(s.preset) }}</z-badge>
                  }
                  @for (cap of s.capabilities; track cap) {
                    <z-badge status="info">{{ capabilityLabel[cap] }}</z-badge>
                  }
                  <z-badge [status]="s.hasApiKey ? 'success' : 'neutral'" dot>{{
                    s.hasApiKey ? 'API-Key hinterlegt' : 'Kein API-Key'
                  }}</z-badge>
                </div>

                <dl class="app-facts">
                  @if (s.transport === 'stdio') {
                    <dt>Befehl</dt>
                    <dd class="z-mono">{{ formatCommand(s) }}</dd>
                  } @else {
                    <dt>Endpunkt</dt>
                    <dd class="z-mono">{{ s.endpoint || '–' }}</dd>
                  }
                  <dt>Timeout</dt>
                  <dd class="z-mono">{{ formatTimeout(s.timeoutSeconds) }}</dd>
                  <dt>Tool-Mapping</dt>
                  <dd>{{ formatToolMapping(s) }}</dd>
                </dl>

                <div class="z-cluster">
                  <button
                    zBtn="primary"
                    size="sm"
                    type="button"
                    [loading]="testingId() === s.id"
                    (click)="testServer(s)"
                  >
                    Verbindung testen &amp; Tools scannen<span class="z-visually-hidden">
                      für {{ s.name }}</span
                    >
                  </button>
                  <button zBtn="secondary" size="sm" type="button" (click)="edit(s)">
                    Bearbeiten<span class="z-visually-hidden"> {{ s.name }}</span>
                  </button>
                  <button zBtn="ghost" size="sm" type="button" (click)="remove(s)">
                    Löschen<span class="z-visually-hidden"> {{ s.name }}</span>
                  </button>
                </div>

                @if (testResults()[s.id]; as res) {
                  @if (res.ok) {
                    <z-alert
                      role="status"
                      status="success"
                      [title]="'Verbunden · ' + formatLatency(res.latencyMs)"
                      icon="check_circle"
                    >
                      <div class="z-cluster">
                        @if (res.serverInfo?.name) {
                          <span>
                            Server:
                            <span class="z-mono"
                              >{{ res.serverInfo!.name
                              }}{{ res.serverInfo!.version ? ' ' + res.serverInfo!.version : '' }}</span
                            >
                          </span>
                        }
                        @if (res.protocolVersion) {
                          <span>
                            Protokoll: <span class="z-mono">{{ res.protocolVersion }}</span>
                          </span>
                        }
                        <span>
                          {{
                            res.tools.length === 1
                              ? '1 Tool erkannt.'
                              : res.tools.length + ' Tools erkannt.'
                          }}
                        </span>
                      </div>
                    </z-alert>
                  } @else {
                    <z-alert
                      role="alert"
                      status="danger"
                      [title]="'Verbindung fehlgeschlagen · ' + formatLatency(res.latencyMs)"
                      icon="error"
                    >
                      {{ res.error || 'Die Verbindung zum MCP-Server ist fehlgeschlagen.' }}
                    </z-alert>
                  }

                  @if (res.tools.length > 0) {
                    <z-disclosure
                      [title]="'Erkannte Tools (' + res.tools.length + ')'"
                      summary="Per Klick einer Medien-Capability zuweisen"
                      [open]="true"
                    >
                      <z-table-container [ariaLabel]="'Erkannte Tools von ' + s.name">
                        <table zTable>
                          <thead>
                            <tr>
                              <th>Tool</th>
                              <th>Beschreibung</th>
                              <th>Zuweisen als</th>
                            </tr>
                          </thead>
                          <tbody>
                            @for (tool of res.tools; track tool.name) {
                              <tr>
                                <td class="z-mono">{{ tool.name }}</td>
                                <td class="app-wrap">{{ tool.description || '–' }}</td>
                                <td>
                                  <div class="z-cluster">
                                    @for (cap of allCapabilities; track cap) {
                                      <button
                                        [zBtn]="
                                          s.toolMapping[cap] === tool.name ? 'secondary' : 'ghost'
                                        "
                                        size="sm"
                                        type="button"
                                        [disabled]="mappingId() === s.id"
                                        [attr.aria-pressed]="s.toolMapping[cap] === tool.name"
                                        (click)="assignTool(s, cap, tool.name)"
                                      >
                                        {{ capabilityLabel[cap]
                                        }}{{ s.toolMapping[cap] === tool.name ? ' ✓' : '' }}
                                        <span class="z-visually-hidden"> für {{ tool.name }}</span>
                                      </button>
                                    }
                                  </div>
                                </td>
                              </tr>
                            }
                          </tbody>
                        </table>
                      </z-table-container>
                    </z-disclosure>
                  }
                }
              </div>
            </z-panel>
          }
        }
      </section>
    </div>
  `,
})
export class SettingsMcp {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);

  protected readonly transportLabel = MCP_TRANSPORT_LABEL;
  protected readonly capabilityLabel = MEDIA_CAPABILITY_LABEL;
  protected readonly allCapabilities = MEDIA_CAPABILITIES;

  protected readonly presets = resource({
    loader: ({ abortSignal }) => this.api.mcpPresets(abortSignal),
  });
  protected readonly servers = resource({
    loader: ({ abortSignal }) => this.api.mcpServers(abortSignal),
  });

  protected readonly testingId = signal<string | null>(null);
  protected readonly mappingId = signal<string | null>(null);
  protected readonly testResults = signal<Record<string, MCPTestResult>>({});

  private readonly presetNames = computed(() => {
    const map: Record<string, string> = {};
    for (const p of this.presets.value() ?? []) {
      map[p.id] = p.name;
    }
    return map;
  });

  protected presetLabel(id: string): string {
    return this.presetNames()[id] ?? id;
  }

  protected safeUrl(url: string): string {
    return /^https?:\/\//i.test(url) ? url : '';
  }

  protected formatCommand(server: MCPServerView): string {
    return [server.command, ...server.args].filter(Boolean).join(' ') || '–';
  }

  protected formatTimeout(seconds: number): string {
    return `${seconds}\u00a0s`;
  }

  protected formatLatency(ms: number): string {
    return formatDuration(ms);
  }

  protected formatToolMapping(server: MCPServerView): string {
    const parts: string[] = [];
    for (const cap of this.allCapabilities) {
      const tool = server.toolMapping?.[cap];
      if (tool) {
        parts.push(`${this.capabilityLabel[cap]}: ${tool}`);
      }
    }
    return parts.length > 0 ? parts.join(' · ') : 'Noch kein Tool zugewiesen';
  }

  protected createFromPreset(preset: MCPProviderPreset): void {
    this.openDialog({ server: null, preset });
  }

  protected createCustom(): void {
    const customPreset = this.presets.value()?.find((p) => p.id === 'custom') ?? null;
    this.openDialog({ server: null, preset: customPreset });
  }

  protected edit(server: MCPServerView): void {
    const preset = this.presets.value()?.find((p) => p.id === server.preset) ?? null;
    const tools = this.testResults()[server.id]?.tools;
    this.openDialog({ server, preset, tools });
  }

  private openDialog(data: McpServerDialogData): void {
    this.dialog
      .open<MCPServerView, McpServerDialogData, McpServerDialog>(McpServerDialog, { data })
      .closed.subscribe((saved) => {
        if (!saved) {
          return;
        }
        if (data.server) {
          this.toast.success(`MCP-Server ${saved.name} gespeichert`);
        } else {
          this.toast.success(`MCP-Server ${saved.name} hinzugefügt`);
        }
        this.servers.reload();
      });
  }

  protected async setEnabled(server: MCPServerView, enabled: boolean): Promise<void> {
    this.servers.update((all) =>
      all?.map((item) => (item.id === server.id ? { ...item, enabled } : item)),
    );
    try {
      const updated = await this.api.updateMcpServer(server.id, { enabled });
      this.servers.update((all) =>
        all?.map((item) => (item.id === updated.id ? updated : item)),
      );
      this.toast.success(enabled ? `${server.name} aktiviert` : `${server.name} deaktiviert`);
    } catch (e) {
      this.toast.error(errorMessage(e));
      this.servers.reload();
    }
  }

  protected async testServer(server: MCPServerView): Promise<void> {
    if (this.testingId()) {
      return;
    }
    this.testingId.set(server.id);
    try {
      const result = await this.api.testMcpServer(server.id);
      this.testResults.update((prev) => ({ ...prev, [server.id]: result }));
      if (result.ok) {
        this.toast.success(`Verbindung zu ${server.name} erfolgreich`);
      } else {
        this.toast.error(result.error || `Verbindung zu ${server.name} fehlgeschlagen`);
      }
    } catch (e) {
      const message = errorMessage(e);
      this.testResults.update((prev) => ({
        ...prev,
        [server.id]: { ok: false, latencyMs: 0, tools: [], error: message },
      }));
      this.toast.error(message);
    } finally {
      this.testingId.set(null);
    }
  }

  protected async assignTool(
    server: MCPServerView,
    capability: MediaCapability,
    toolName: string,
  ): Promise<void> {
    if (this.mappingId()) {
      return;
    }
    const nextMapping = { ...server.toolMapping };
    const removing = nextMapping[capability] === toolName;
    if (removing) {
      delete nextMapping[capability];
    } else {
      nextMapping[capability] = toolName;
    }

    this.mappingId.set(server.id);
    try {
      const updated = await this.api.updateMcpServer(server.id, { toolMapping: nextMapping });
      this.servers.update((all) =>
        all?.map((item) => (item.id === updated.id ? updated : item)),
      );
      this.toast.success(
        removing
          ? `Tool-Mapping für ${this.capabilityLabel[capability]} entfernt`
          : `${toolName} als ${this.capabilityLabel[capability]}-Tool zugewiesen`,
      );
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.mappingId.set(null);
    }
  }

  protected remove(server: MCPServerView): void {
    this.dialog
      .confirm({
        title: `MCP-Server ${server.name} löschen?`,
        body: 'Die Konfiguration und ein hinterlegter API-Key werden dauerhaft entfernt.',
        confirmLabel: 'Server löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          await this.api.deleteMcpServer(server.id);
          this.testResults.update((prev) => {
            const copy = { ...prev };
            delete copy[server.id];
            return copy;
          });
          this.toast.success(`MCP-Server ${server.name} gelöscht`);
          this.servers.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        }
      });
  }
}
