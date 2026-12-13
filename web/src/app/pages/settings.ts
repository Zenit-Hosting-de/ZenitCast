import { DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import { FormField, form, minLength, required, submit, validate } from '@angular/forms/signals';
import {
  ZAlert,
  ZButton,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZField,
  ZInput,
  ZPageHeader,
  ZPanel,
  ZTabGroup,
  ZTabPanel,
  ZToast,
} from 'zenit-ui';
import { Api } from '../core/api';
import { ApiError, errorMessage } from '../core/api-client';
import { ConfigExport, ValidationDetail } from '../core/models';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';
import { SettingsAudit } from './settings-audit';
import { SettingsConfig, parseJson } from './settings-config';
import { SettingsMcp } from './settings-mcp';
import { SettingsUsers } from './settings-users';

/** Changes the password of the logged-in user. Closes with `true` on success. */
@Component({
  selector: 'app-password-dialog',
  imports: [FormField, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput],
  template: `
    <z-dialog title="Passwort ändern">
      <div class="app-form">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht geändert" icon="error">{{
            error()
          }}</z-alert>
        }
        <p class="app-text">
          Danach bleibst du hier angemeldet. Alle anderen Sitzungen deines Kontos werden beendet.
        </p>
        <z-field label="Aktuelles Passwort" for="pw-current" [error]="err(f.currentPassword())">
          <input
            zInput
            id="pw-current"
            type="password"
            autocomplete="current-password"
            [formField]="f.currentPassword"
          />
        </z-field>
        <z-field
          label="Neues Passwort"
          for="pw-new"
          hint="Mindestens 12 Zeichen."
          [error]="err(f.newPassword())"
        >
          <input
            zInput
            id="pw-new"
            type="password"
            autocomplete="new-password"
            [formField]="f.newPassword"
          />
        </z-field>
        <z-field label="Neues Passwort wiederholen" for="pw-repeat" [error]="err(f.repeat())">
          <input
            zInput
            id="pw-repeat"
            type="password"
            autocomplete="new-password"
            [formField]="f.repeat"
          />
        </z-field>
      </div>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" (click)="ref.close()">Abbrechen</button>
        <button zBtn="primary" type="button" [loading]="busy()" (click)="save()">
          Passwort ändern
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class PasswordDialog {
  protected readonly ref = inject<DialogRef<boolean>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly err = fieldError;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly model = signal({ currentPassword: '', newPassword: '', repeat: '' });
  protected readonly f = form(this.model, (p) => {
    required(p.currentPassword, { message: 'Gib dein aktuelles Passwort ein.' });
    required(p.newPassword, { message: 'Gib ein neues Passwort ein.' });
    minLength(p.newPassword, 12, { message: 'Das Passwort braucht mindestens 12 Zeichen.' });
    validate(p.repeat, ({ value, valueOf }) =>
      value() === valueOf(p.newPassword)
        ? undefined
        : { kind: 'mismatch', message: 'Die Passwörter stimmen nicht überein.' },
    );
  });

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    await submit(this.f, async () => {
      this.busy.set(true);
      this.error.set('');
      try {
        const { currentPassword, newPassword } = this.model();
        await this.api.changePassword(currentPassword, newPassword);
        this.ref.close(true);
      } catch (e) {
        this.error.set(errorMessage(e));
      } finally {
        this.busy.set(false);
      }
    });
  }
}

/**
 * Settings: the own account for everybody; configuration documents,
 * export/import, users and audit log for admins.
 */
@Component({
  selector: 'app-settings-page',
  imports: [
    SettingsAudit,
    SettingsConfig,
    SettingsMcp,
    SettingsUsers,
    ZAlert,
    ZButton,
    ZPageHeader,
    ZPanel,
    ZTabGroup,
    ZTabPanel,
  ],
  template: `
    <z-page-header
      title="Einstellungen"
      [sub]="isAdmin() ? 'Fachliche Konfiguration, MCP-Server, Benutzer und Audit-Log.' : 'Dein Konto.'"
    />
    <z-tab-group ariaLabel="Bereiche der Einstellungen" [(value)]="tab">
      @if (isAdmin()) {
        <z-tab-panel value="config" label="Konfiguration">
          @if (tab() === 'config') {
            <app-settings-config />
          }
        </z-tab-panel>
        <z-tab-panel value="mcp" label="MCP & Medien">
          @if (tab() === 'mcp') {
            <app-settings-mcp />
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
                    <button
                      zBtn="secondary"
                      type="button"
                      [loading]="exporting()"
                      (click)="export()"
                    >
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
      }
      <z-tab-panel value="account" label="Mein Konto">
        @if (tab() === 'account') {
          <div class="app-content">
            <z-panel title="Passwort" headingLevel="2">
              <div class="app-content">
                <p class="app-text">
                  Ändere dein Passwort. Alle anderen Sitzungen deines Kontos werden dabei
                  abgemeldet.
                </p>
                <div>
                  <button zBtn="secondary" type="button" (click)="changePassword()">
                    Passwort ändern
                  </button>
                </div>
              </div>
            </z-panel>
          </div>
        }
      </z-tab-panel>
    </z-tab-group>
  `,
})
export class SettingsPage {
  private readonly api = inject(Api);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);

  protected readonly isAdmin = this.session.isAdmin;
  protected readonly tab = signal(this.isAdmin() ? 'config' : 'account');
  protected readonly exporting = signal(false);
  protected readonly importProblems = signal<ValidationDetail[]>([]);

  protected changePassword(): void {
    this.dialog
      .open<boolean, unknown, PasswordDialog>(PasswordDialog)
      .closed.subscribe((changed) => {
        if (changed) {
          this.toast.success('Passwort geändert. Andere Sitzungen wurden abgemeldet.');
        }
      });
  }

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
