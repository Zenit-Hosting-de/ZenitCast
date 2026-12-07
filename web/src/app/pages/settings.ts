import { Component, inject, signal } from '@angular/core';
import {
  ZAlert,
  ZButton,
  ZDialog,
  ZPageHeader,
  ZPanel,
  ZTabGroup,
  ZTabPanel,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { ApiError, errorMessage } from '../core/api-client';
import { ConfigExport, ValidationDetail } from '../core/models';
import { SettingsAudit } from './settings-audit';
import { SettingsConfig, parseJson } from './settings-config';
import { SettingsUsers } from './settings-users';

/** Settings: configuration documents, export/import, users and audit log. */
@Component({
  selector: 'app-settings-page',
  imports: [
    SettingsAudit,
    SettingsConfig,
    SettingsUsers,
    ZAlert,
    ZButton,
    ZPageHeader,
    ZPanel,
    ZTabGroup,
    ZTabPanel,
  ],
  template: `
    <z-page-header title="Einstellungen" sub="Fachliche Konfiguration, Benutzer und Audit-Log." />
    <z-tab-group ariaLabel="Bereiche der Einstellungen" [(value)]="tab">
      <z-tab-panel value="config" label="Konfiguration">
        @if (tab() === 'config') {
          <app-settings-config />
        }
      </z-tab-panel>
      <z-tab-panel value="transfer" label="Export und Import">
        @if (tab() === 'transfer') {
          <div class="app-content">
            @if (importProblems().length) {
              <z-alert
                role="alert"
                status="danger"
                title="Der Import ist nicht gültig"
                icon="error"
              >
                Nichts wurde übernommen. Korrigiere die Datei und importiere sie erneut.
                <ul class="app-list">
                  @for (p of importProblems(); track $index) {
                    <li>
                      <span class="z-mono">{{ p.path || '/' }}</span>: {{ p.message }}
                    </li>
                  }
                </ul>
              </z-alert>
            }
            <z-panel title="Export" headingLevel="2">
              <div class="app-content">
                <p class="app-text">
                  Lädt alle Konfigurationsdokumente als eine JSON-Datei herunter. Geheimnisse sind
                  nicht enthalten.
                </p>
                <div>
                  <button zBtn="secondary" type="button" [loading]="exporting()" (click)="export()">
                    Konfiguration exportieren
                  </button>
                </div>
              </div>
            </z-panel>
            <z-panel title="Import" headingLevel="2">
              <div class="app-content">
                <p class="app-text">
                  Überschreibt alle Dokumente, die in der Datei stehen. Jedes geänderte Dokument
                  bekommt eine neue Version in der Historie, unveränderte bleiben, wie sie sind.
                </p>
                <div>
                  <button zBtn="secondary" type="button" (click)="file.click()">
                    Datei auswählen und importieren
                  </button>
                </div>
                <input
                  #file
                  type="file"
                  hidden
                  accept="application/json,.json"
                  (change)="pick($any($event.target))"
                />
              </div>
            </z-panel>
          </div>
        }
      </z-tab-panel>
      <z-tab-panel value="users" label="Benutzer">
        @if (tab() === 'users') {
          <app-settings-users />
        }
      </z-tab-panel>
      <z-tab-panel value="audit" label="Audit-Log">
        @if (tab() === 'audit') {
          <app-settings-audit />
        }
      </z-tab-panel>
    </z-tab-group>
  `,
})
export class SettingsPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);

  protected readonly tab = signal('config');
  protected readonly exporting = signal(false);
  protected readonly importProblems = signal<ValidationDetail[]>([]);

  protected async export(): Promise<void> {
    this.exporting.set(true);
    try {
      const data = await this.api.exportConfig();
      const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const link = document.createElement('a');
      link.href = url;
      link.download = `zenitcast-config-${new Date().toISOString().slice(0, 10)}.json`;
      link.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      this.toast.error(errorMessage(e));
    } finally {
      this.exporting.set(false);
    }
  }

  protected async pick(input: HTMLInputElement): Promise<void> {
    const file = input.files?.[0];
    input.value = '';
    if (!file) {
      return;
    }
    this.importProblems.set([]);
    const parsed = parseJson(await file.text());
    const data = parsed.value as ConfigExport | undefined;
    if (parsed.error || !data || typeof data.documents !== 'object' || data.documents === null) {
      this.importProblems.set([
        {
          path: '',
          message:
            parsed.error ??
            'Die Datei braucht ein Objekt "documents" mit einem Eintrag pro Dokument.',
        },
      ]);
      return;
    }
    const keys = Object.keys(data.documents);
    this.dialog
      .confirm({
        title:
          keys.length === 1 ? '1 Dokument importieren?' : `${keys.length} Dokumente importieren?`,
        body: `Überschrieben werden: ${keys.join(', ')}. Frühere Versionen bleiben in der Historie.`,
        confirmLabel: 'Importieren',
        cancelLabel: 'Abbrechen',
        danger: true,
      })
      .subscribe(async (ok) => {
        if (!ok) {
          return;
        }
        try {
          const { changed } = await this.api.importConfig(data);
          this.toast.success(
            changed.length === 0
              ? 'Keine Änderungen: Alle Dokumente entsprechen schon der Datei.'
              : `${changed.length} von ${keys.length} Dokumenten geändert: ${changed.join(', ')}`,
          );
        } catch (e) {
          if (e instanceof ApiError && e.status === 422) {
            this.importProblems.set(
              e.details.length ? e.details : [{ path: '', message: e.message }],
            );
          } else {
            this.toast.error(errorMessage(e));
          }
        }
      });
  }
}
