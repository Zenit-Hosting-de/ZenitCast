import { Component, inject, input, signal } from '@angular/core';
import { FormField, form, required, submit } from '@angular/forms/signals';
import { Router } from '@angular/router';
import { ZAlert, ZButton, ZField, ZInput, ZPageHeader, ZPanel } from 'zenit-ui';
import { ApiError, errorMessage } from '../core/api-client';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';

/** Login with username and password. */
@Component({
  selector: 'app-login-page',
  imports: [FormField, ZAlert, ZButton, ZField, ZInput, ZPageHeader, ZPanel],
  template: `
    <main id="inhalt" tabindex="-1" class="z-container app-auth">
      <z-page-header title="Anmelden" sub="Melde dich mit deinem ZenitCast-Konto an." />
      @if (error()) {
        <z-alert role="alert" status="danger" title="Die Anmeldung ist fehlgeschlagen" icon="error">
          {{ error() }}
        </z-alert>
      }
      <z-panel title="Zugangsdaten" headingLevel="2">
        <form class="app-form" novalidate (submit)="$event.preventDefault(); login()">
          <z-field label="Benutzername" for="login-user" [error]="err(f.username())">
            <input zInput id="login-user" autocomplete="username" [formField]="f.username" />
          </z-field>
          <z-field label="Passwort" for="login-pass" [error]="err(f.password())">
            <input
              zInput
              id="login-pass"
              type="password"
              autocomplete="current-password"
              [formField]="f.password"
            />
          </z-field>
          <div>
            <button zBtn="primary" type="submit" [loading]="busy()">Anmelden</button>
          </div>
        </form>
      </z-panel>
    </main>
  `,
})
export class LoginPage {
  private readonly session = inject(Session);
  private readonly router = inject(Router);

  /** Target after login, set by the auth guard. */
  readonly returnUrl = input<string>();

  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly err = fieldError;
  protected readonly model = signal({ username: '', password: '' });
  protected readonly f = form(this.model, (p) => {
    required(p.username, { message: 'Gib deinen Benutzernamen ein.' });
    required(p.password, { message: 'Gib dein Passwort ein.' });
  });

  protected async login(): Promise<void> {
    if (this.busy()) {
      return;
    }
    this.error.set('');
    await submit(this.f, async () => {
      this.busy.set(true);
      try {
        const { username, password } = this.model();
        await this.session.login(username, password);
        const target = this.returnUrl();
        await this.router.navigateByUrl(
          target && target.startsWith('/') && !target.startsWith('//') ? target : '/',
        );
      } catch (err) {
        this.error.set(
          err instanceof ApiError && err.status === 401
            ? 'Benutzername oder Passwort stimmen nicht. Prüfe die Eingabe und versuche es erneut.'
            : errorMessage(err),
        );
      } finally {
        this.busy.set(false);
      }
    });
  }
}
