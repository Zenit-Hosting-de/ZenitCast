import { DialogRef } from '@angular/cdk/dialog';
import { ChangeDetectorRef, Component, computed, inject, resource, signal } from '@angular/core';
import { FormField, form, minLength, required, submit, validate } from '@angular/forms/signals';
import {
  ZAlert,
  ZBadge,
  ZButton,
  ZDialog,
  ZDialogActions,
  ZDialogLayout,
  ZEmptyState,
  ZField,
  ZInput,
  ZPanel,
  ZPanelActions,
  ZSelect,
  ZTable,
  ZTableContainer,
  ZToast,
  ZToggle,
} from 'zenit-ui';
import { Api } from '../core/api';
import { errorMessage } from '../core/api-client';
import { ROLE_LABEL, formatDateTime } from '../core/format';
import { Role, User } from '../core/models';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';
import { LoadError } from '../shared/load-error';
import { Loading } from '../shared/loading';
import { TextDialog, TextDialogData } from '../shared/text-dialog';

const ROLES: Role[] = ['ADMIN', 'EDITOR', 'REVIEWER'];

/** New user. */
@Component({
  selector: 'app-user-dialog',
  imports: [FormField, ZAlert, ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput, ZSelect],
  template: `
    <z-dialog title="Benutzer anlegen">
      <form id="user-form" class="app-form" novalidate (submit)="$event.preventDefault(); save()">
        @if (error()) {
          <z-alert role="alert" status="danger" title="Nicht angelegt" icon="error">{{
            error()
          }}</z-alert>
        }
        <z-field label="Benutzername" for="user-name" [error]="err(f.username())">
          <input zInput id="user-name" autocomplete="off" [formField]="f.username" />
        </z-field>
        <z-field label="Anzeigename" for="user-display" [error]="err(f.displayName())">
          <input zInput id="user-display" autocomplete="name" [formField]="f.displayName" />
        </z-field>
        <z-field label="Rolle" for="user-role">
          <z-select>
            <select id="user-role" [formField]="f.role">
              @for (r of roles; track r) {
                <option [value]="r">{{ roleLabel[r] }}</option>
              }
            </select>
          </z-select>
        </z-field>
        <z-field
          label="Passwort"
          for="user-pass"
          hint="Mindestens 12 Zeichen."
          [error]="err(f.password())"
        >
          <input
            zInput
            id="user-pass"
            type="password"
            autocomplete="new-password"
            [formField]="f.password"
          />
        </z-field>
      </form>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" [disabled]="busy()" (click)="ref.close()">
          Abbrechen
        </button>
        <button zBtn="primary" type="submit" form="user-form" [loading]="busy()">
          Benutzer anlegen
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class UserDialog {
  protected readonly ref = inject<DialogRef<User>>(DialogRef);
  private readonly api = inject(Api);
  protected readonly err = fieldError;
  protected readonly roles = ROLES;
  protected readonly roleLabel = ROLE_LABEL;
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly model = signal({
    username: '',
    displayName: '',
    role: 'EDITOR' as string,
    password: '',
  });
  protected readonly f = form(this.model, (p) => {
    required(p.username, { message: 'Gib einen Benutzernamen ein.' });
    validate(p.username, ({ value }) =>
      value().trim().length > 0
        ? undefined
        : { kind: 'blank', message: 'Gib einen Benutzernamen ein.' },
    );
    required(p.displayName, { message: 'Gib einen Anzeigenamen ein.' });
    validate(p.displayName, ({ value }) =>
      value().trim().length > 0
        ? undefined
        : { kind: 'blank', message: 'Gib einen Anzeigenamen ein.' },
    );
    required(p.password, { message: 'Gib ein Passwort ein.' });
    minLength(p.password, 12, { message: 'Das Passwort braucht mindestens 12 Zeichen.' });
  });

  protected async save(): Promise<void> {
    if (this.busy()) {
      return;
    }
    await submit(this.f, async () => {
      this.busy.set(true);
      this.ref.disableClose = true;
      this.error.set('');
      try {
        const m = this.model();
        this.ref.close(
          await this.api.createUser({
            ...m,
            username: m.username.trim(),
            displayName: m.displayName.trim(),
            role: m.role as Role,
          }),
        );
      } catch (e) {
        this.error.set(errorMessage(e));
      } finally {
        this.busy.set(false);
        this.ref.disableClose = false;
      }
    });
  }
}

/** User management for admins. */
@Component({
  selector: 'app-settings-users',
  imports: [
    LoadError,
    Loading,
    ZBadge,
    ZButton,
    ZEmptyState,
    ZField,
    ZInput,
    ZPanel,
    ZPanelActions,
    ZSelect,
    ZTable,
    ZTableContainer,
    ZToggle,
  ],
  styles: [
    `
      .users-filter-bar {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-3);
        align-items: end;
        justify-content: space-between;
      }

      .users-filter-bar > z-field {
        flex: 1 1 24ch;
        min-inline-size: 0;
        max-inline-size: 40ch;
      }

      .user-name-cell {
        overflow-wrap: anywhere;
      }
    `,
  ],
  template: `
    <z-panel title="Benutzer" headingLevel="2" flush>
      <button zPanelActions zBtn="secondary" size="sm" type="button" (click)="create()">
        Benutzer anlegen
      </button>
      @if (users.error()) {
        <app-load-error [error]="users.error()" (retry)="users.reload()" />
      } @else if (users.isLoading() && !users.hasValue()) {
        <app-loading label="Benutzer werden geladen" />
      } @else {
        @if ((users.value() ?? []).length > 0) {
          <div class="app-panel-inset">
            <div class="users-filter-bar">
              <z-field label="Benutzer filtern" for="users-filter">
                <input
                  zInput
                  type="search"
                  id="users-filter"
                  placeholder="Name, Benutzername oder Rolle…"
                  [value]="query()"
                  (input)="query.set($any($event.target).value)"
                />
              </z-field>
              <div class="z-cluster">
                <span class="z-subtle" role="status" aria-live="polite">{{ countLabel() }}</span>
                @if (hasQuery()) {
                  <button zBtn="ghost" size="sm" type="button" (click)="query.set('')">
                    Filter zurücksetzen
                  </button>
                }
              </div>
            </div>
          </div>
        }
        @if ((users.value() ?? []).length === 0) {
          <z-empty-state title="Keine Benutzer">Lege den ersten Benutzer an.</z-empty-state>
        } @else if (filteredUsers().length === 0) {
          <z-empty-state [title]="'Keine Benutzer für „' + query().trim() + '“'">
            Passe den Suchbegriff an oder setze den Filter zurück.
          </z-empty-state>
        } @else {
          <z-table-container ariaLabel="Benutzer">
            <table zTable>
              <caption class="z-visually-hidden">
                Benutzerverwaltung
              </caption>
              <thead>
                <tr>
                  <th scope="col">Name</th>
                  <th scope="col">Rolle</th>
                  <th scope="col">Status</th>
                  <th scope="col">Letzte Anmeldung</th>
                  <th scope="col"><span class="z-visually-hidden">Aktionen</span></th>
                </tr>
              </thead>
              <tbody>
                @for (u of filteredUsers(); track u.id) {
                  <tr>
                    <td class="user-name-cell">
                      {{ u.displayName }}
                      <div class="z-mono z-subtle">{{ u.username }}</div>
                    </td>
                    <td>
                      <z-select size="sm">
                        <select
                          [attr.aria-label]="'Rolle von ' + u.displayName"
                          [value]="u.role"
                          [disabled]="isSelf(u) || isBusy(u.id)"
                          (change)="setRole(u, $any($event.target).value)"
                        >
                          @for (r of roles; track r) {
                            <option [value]="r" [selected]="r === u.role">{{ roleLabel[r] }}</option>
                          }
                        </select>
                      </z-select>
                    </td>
                    <td>
                      <div class="z-cluster">
                        <z-toggle
                          [checked]="u.active"
                          [disabled]="isSelf(u) || isBusy(u.id)"
                          [ariaLabelledby]="'user-active-label-' + u.id"
                          (checkedChange)="setActive(u, $event)"
                        />
                        <span [id]="'user-active-label-' + u.id" class="z-visually-hidden"
                          >{{ u.displayName }} aktiv</span
                        >
                        <z-badge [status]="u.active ? 'success' : 'neutral'">{{
                          u.active ? 'Aktiv' : 'Gesperrt'
                        }}</z-badge>
                      </div>
                    </td>
                    <td class="z-mono">{{ date(u.lastLoginAt) }}</td>
                    <td>
                      <div class="app-actions">
                        <button
                          zBtn="ghost"
                          size="sm"
                          type="button"
                          [disabled]="isBusy(u.id)"
                          (click)="password(u)"
                        >
                          Passwort setzen<span class="z-visually-hidden">
                            für {{ u.displayName }}</span
                          >
                        </button>
                        @if (!isSelf(u)) {
                          <button
                            zBtn="ghost"
                            size="sm"
                            type="button"
                            [disabled]="isBusy(u.id)"
                            (click)="remove(u)"
                          >
                            Löschen<span class="z-visually-hidden"> {{ u.displayName }}</span>
                          </button>
                        }
                      </div>
                    </td>
                  </tr>
                }
              </tbody>
            </table>
          </z-table-container>
        }
      }
    </z-panel>
  `,
})
export class SettingsUsers {
  private readonly api = inject(Api);
  private readonly cdr = inject(ChangeDetectorRef);
  private readonly dialog = inject(ZDialog);
  private readonly toast = inject(ZToast);
  private readonly session = inject(Session);

  protected readonly roles = ROLES;
  protected readonly roleLabel = ROLE_LABEL;
  protected readonly date = formatDateTime;
  protected readonly users = resource({ loader: ({ abortSignal }) => this.api.users(abortSignal) });
  private readonly busyIds = signal<ReadonlySet<string>>(new Set());
  protected readonly query = signal('');
  protected readonly hasQuery = computed(() => this.query().trim().length > 0);
  protected readonly filteredUsers = computed(() => {
    const all = this.users.value() ?? [];
    const q = this.query().trim().toLowerCase();
    if (!q) {
      return all;
    }
    return all.filter((u) => {
      const roleText = (this.roleLabel[u.role] ?? u.role).toLowerCase();
      const statusText = u.active ? 'aktiv' : 'gesperrt';
      return (
        u.displayName.toLowerCase().includes(q) ||
        u.username.toLowerCase().includes(q) ||
        u.role.toLowerCase().includes(q) ||
        roleText.includes(q) ||
        statusText.includes(q)
      );
    });
  });
  protected readonly countLabel = computed(() => {
    const total = (this.users.value() ?? []).length;
    if (this.hasQuery()) {
      return `${this.filteredUsers().length} von ${total} Benutzern`;
    }
    return total === 1 ? '1 Benutzer' : `${total} Benutzer`;
  });

  protected isSelf(user: User): boolean {
    return this.session.user()?.id === user.id;
  }

  protected isBusy(id: string): boolean {
    return this.busyIds().has(id);
  }

  private setBusy(id: string, busy: boolean): void {
    this.busyIds.update((cur) => {
      const next = new Set(cur);
      if (busy) {
        next.add(id);
      } else {
        next.delete(id);
      }
      return next;
    });
  }

  protected create(): void {
    this.dialog.open<User, unknown, UserDialog>(UserDialog).closed.subscribe((user) => {
      if (user) {
        this.toast.success(`Benutzer ${user.username} angelegt`);
        this.users.reload();
      }
    });
  }

  protected async setRole(user: User, role: Role): Promise<void> {
    if (this.isBusy(user.id)) {
      return;
    }
    const previous = this.users.value()?.find((u) => u.id === user.id) ?? user;
    this.show(user, { role });
    await this.patch(user, { role }, `Rolle von ${user.displayName} geändert`, previous);
  }

  protected async setActive(user: User, active: boolean): Promise<void> {
    if (this.isBusy(user.id)) {
      return;
    }
    const previous = this.users.value()?.find((u) => u.id === user.id) ?? user;
    this.show(user, { active });
    await this.patch(
      user,
      { active },
      active ? `${user.displayName} entsperrt` : `${user.displayName} gesperrt`,
      previous,
    );
  }

  protected password(user: User): void {
    if (this.isBusy(user.id)) {
      return;
    }
    this.dialog
      .open<string, TextDialogData, TextDialog>(TextDialog, {
        data: {
          title: `Passwort für ${user.displayName}`,
          label: 'Neues Passwort',
          hint: 'Mindestens 12 Zeichen.',
          confirmLabel: 'Passwort setzen',
          inputType: 'password',
          // The password is stored as entered, as on the other forms.
          trim: false,
          requiredMessage: 'Gib ein Passwort ein.',
          minLength: 12,
          minLengthMessage: 'Das Passwort muss mindestens 12 Zeichen lang sein.',
        },
      })
      .closed.subscribe(async (pw) => {
        if (pw && !this.isBusy(user.id)) {
          await this.patch(user, { password: pw }, 'Passwort gesetzt');
        }
      });
  }

  protected remove(user: User): void {
    if (this.isBusy(user.id)) {
      return;
    }
    this.dialog
      .confirm({
        title: `Benutzer ${user.username} löschen?`,
        body: 'Das Konto wird gelöscht. Im Verlauf bleibt der Name erhalten.',
        confirmLabel: 'Benutzer löschen',
        cancelLabel: 'Abbrechen',
        danger: true,
        requireText: user.username,
        requireLabel: 'Gib zur Bestätigung den Benutzernamen ein',
      })
      .subscribe(async (ok) => {
        if (!ok || this.isBusy(user.id)) {
          return;
        }
        this.setBusy(user.id, true);
        try {
          await this.api.deleteUser(user.id);
          this.toast.success(`Benutzer ${user.username} gelöscht`);
          this.users.reload();
        } catch (e) {
          this.toast.error(errorMessage(e));
        } finally {
          this.setBusy(user.id, false);
        }
      });
  }

  /**
   * Takes over what the control already shows, so the reload after a rejected
   * change sets select and toggle back to the stored value.
   */
  private show(user: User, change: Pick<Partial<User>, 'role' | 'active'>): void {
    this.users.update((all) => all?.map((u) => (u.id === user.id ? { ...u, ...change } : u)));
  }

  private async patch(
    user: User,
    body: Parameters<Api['updateUser']>[1],
    success: string,
    previous?: User,
  ): Promise<void> {
    this.setBusy(user.id, true);
    if (previous) {
      // Flush the optimistic value so Angular detects the revert even on a fast rejection.
      this.cdr.detectChanges();
    }
    try {
      await this.api.updateUser(user.id, body);
      this.toast.success(success);
    } catch (e) {
      if (previous) {
        this.users.update((all) => all?.map((u) => (u.id === previous.id ? previous : u)));
      }
      this.toast.error(errorMessage(e));
    } finally {
      this.setBusy(user.id, false);
    }
    this.users.reload();
  }
}
