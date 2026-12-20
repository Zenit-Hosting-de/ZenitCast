import { Component, inject, signal } from '@angular/core';
import {
  FormField,
  ValidationError,
  form,
  minLength,
  pattern,
  required,
  submit,
  validate,
} from '@angular/forms/signals';
import { Router } from '@angular/router';
import {
  ZAlert,
  ZButton,
  ZDisclosure,
  ZField,
  ZInput,
  ZPageHeader,
  ZWizard,
  ZWizardActions,
  ZWizardStep,
  ZToast,
} from 'zenit-ui';
import { ApiError, errorMessage } from '../core/api-client';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';

/** Usernames the server accepts. */
const USERNAME = /^[a-z0-9][a-z0-9._-]{1,63}$/;

/** First setup: setup key from the server log, then the first admin account. */
@Component({
  selector: 'app-setup-page',
  imports: [
    FormField,
    ZAlert,
    ZButton,
    ZDisclosure,
    ZField,
    ZInput,
    ZPageHeader,
    ZWizard,
    ZWizardActions,
    ZWizardStep,
  ],
  template: `
    <main id="inhalt" tabindex="-1" class="z-container app-auth">
      <z-page-header
        title="Einrichtung"
        sub="Lege mit dem Setup-Key das erste Admin-Konto an. Danach ist die Einrichtung abgeschlossen."
      />
      @if (error()) {
        <z-alert
          role="alert"
          status="danger"
          title="Die Einrichtung ist nicht abgeschlossen"
          icon="error"
        >
          {{ error() }}
        </z-alert>
      }
      <z-wizard>
        <z-wizard-step
          headingLevel="2"
          title="Setup-Key"
          [summary]="step() > 1 ? 'Eingegeben' : ''"
          [state]="state(1)"
          (edit)="step.set(1)"
        >
          <form
            id="setup-step-1"
            class="app-form"
            novalidate
            (submit)="$event.preventDefault(); next()"
          >
            <z-field
              label="Setup-Key"
              for="setup-key"
              hint="Das Installationsskript zeigt ihn am Ende an. Bei Helm steht er im Secret (Schlüssel setup-key), bei Compose in ZENITCAST_SETUP_KEY in der .env oder einmalig im Log des App-Containers."
              [error]="err(f.setupKey())"
            >
              <input zInput mono id="setup-key" autocomplete="off" [formField]="f.setupKey" />
            </z-field>
            <z-disclosure
              title="Wo finde ich den Setup-Key?"
              summary="Befehle für Helm und Compose"
            >
              <p class="app-text">Helm (Namespace und Release-Name ggf. anpassen):</p>
              <pre class="app-pre">{{ helmCommand }}</pre>
              <p class="app-text">Compose, im Verzeichnis mit compose.json:</p>
              <pre class="app-pre">{{ composeCommand }}</pre>
              <p class="app-text">
                Ohne gesetzten Key erzeugt die App einen und schreibt ihn einmalig ins Log:
              </p>
              <pre class="app-pre">{{ logCommand }}</pre>
            </z-disclosure>
          </form>
          <button zWizardActions zBtn="secondary" type="submit" form="setup-step-1">
            Weiter zum Admin-Konto
          </button>
        </z-wizard-step>
        <z-wizard-step headingLevel="2" title="Admin-Konto" [state]="state(2)" (edit)="step.set(2)">
          <form class="app-form" novalidate (submit)="$event.preventDefault(); finish()">
            <z-field
              label="Benutzername"
              for="setup-user"
              hint="Kleinbuchstaben a–z, Ziffern, Punkt, Binde- und Unterstrich; 2–64 Zeichen."
              [error]="err(f.username())"
            >
              <input zInput id="setup-user" autocomplete="username" [formField]="f.username" />
            </z-field>
            <z-field label="Anzeigename" for="setup-name" [error]="err(f.displayName())">
              <input zInput id="setup-name" autocomplete="name" [formField]="f.displayName" />
            </z-field>
            <z-field
              label="Passwort"
              for="setup-pass"
              hint="Mindestens 12 Zeichen."
              [error]="err(f.password())"
            >
              <input
                zInput
                id="setup-pass"
                type="password"
                autocomplete="new-password"
                [formField]="f.password"
              />
            </z-field>
            <z-field label="Passwort wiederholen" for="setup-pass2" [error]="err(f.repeat())">
              <input
                zInput
                id="setup-pass2"
                type="password"
                autocomplete="new-password"
                [formField]="f.repeat"
              />
            </z-field>
            <button type="submit" hidden></button>
          </form>
          <button zWizardActions zBtn="ghost" type="button" (click)="step.set(1)">Zurück</button>
          <button zWizardActions zBtn="primary" type="button" [loading]="busy()" (click)="finish()">
            Einrichtung abschließen
          </button>
        </z-wizard-step>
      </z-wizard>
    </main>
  `,
})
export class SetupPage {
  private readonly session = inject(Session);
  private readonly router = inject(Router);
  private readonly toast = inject(ZToast);

  protected readonly helmCommand =
    "kubectl -n zenitcast get secret zenitcast -o jsonpath='{.data.setup-key}' | base64 -d; echo";
  protected readonly composeCommand = 'grep ZENITCAST_SETUP_KEY .env';
  protected readonly logCommand = 'docker compose -f compose.json logs app | grep -i "setup key"';

  protected readonly step = signal(1);
  protected readonly busy = signal(false);
  protected readonly error = signal('');
  protected readonly err = fieldError;

  protected readonly model = signal({
    setupKey: '',
    username: '',
    displayName: '',
    password: '',
    repeat: '',
  });

  protected readonly f = form(this.model, (p) => {
    required(p.setupKey, { message: 'Gib den Setup-Key ein.' });
    required(p.username, { message: 'Gib einen Benutzernamen ein.' });
    pattern(p.username, USERNAME, {
      message: 'Kleinbuchstaben a–z, Ziffern, Punkt, Binde- und Unterstrich; 2–64 Zeichen.',
    });
    required(p.displayName, { message: 'Gib einen Anzeigenamen ein.' });
    required(p.password, { message: 'Gib ein Passwort ein.' });
    minLength(p.password, 12, { message: 'Das Passwort braucht mindestens 12 Zeichen.' });
    validate(p.repeat, ({ value, valueOf }) =>
      value() === valueOf(p.password)
        ? undefined
        : { kind: 'mismatch', message: 'Die Passwörter stimmen nicht überein.' },
    );
  });

  protected state(n: number): 'done' | 'current' | 'locked' {
    if (n === this.step()) {
      return 'current';
    }
    return n < this.step() ? 'done' : 'locked';
  }

  protected next(): void {
    this.f.setupKey().markAsTouched();
    if (this.f.setupKey().valid()) {
      this.error.set('');
      this.step.set(2);
    }
  }

  protected async finish(): Promise<void> {
    if (this.busy()) {
      return;
    }
    this.error.set('');
    await submit(this.f, async () => {
      this.busy.set(true);
      try {
        const { setupKey, username, displayName, password } = this.model();
        await this.session.completeSetup({ setupKey, username, displayName, password });
        await this.router.navigate(['/']);
        return undefined;
      } catch (err) {
        return this.handleError(err);
      } finally {
        this.busy.set(false);
      }
    });
  }

  /**
   * Shows a failed setup on the step that can fix it: key errors and rate
   * limits on the key step, field errors on the account step. Returns the
   * field errors for Signal Forms.
   */
  private async handleError(err: unknown): Promise<ValidationError.WithOptionalFieldTree[]> {
    const code = err instanceof ApiError ? err.code : '';
    if (code === 'setup_completed' || this.session.setupRequired() === false) {
      if (code === 'setup_completed') {
        await this.session.checkSetup(true).catch(() => undefined);
      }
      this.toast.info('Die Einrichtung ist bereits abgeschlossen. Melde dich an.');
      await this.router.navigate(['/login']);
      return [];
    }
    switch (code) {
      case 'invalid':
      case 'conflict': {
        const { errors, unmapped, hasSetupKeyError } = this.fieldErrors(err as ApiError);
        const hasAccountErrors = errors.some((e) => e.fieldTree !== this.f.setupKey);
        this.step.set(hasSetupKeyError && !hasAccountErrors ? 1 : 2);
        const alertParts = [...unmapped];
        if (hasSetupKeyError && hasAccountErrors) {
          for (const e of errors) {
            if (e.fieldTree === this.f.setupKey && e.message) {
              alertParts.push(e.message);
            }
          }
        }
        // Without a visible field to show an error on, surface it in the alert.
        if (alertParts.length > 0) {
          this.error.set(alertParts.join(' '));
        } else {
          this.error.set(errors.length ? '' : errorMessage(err));
        }
        return errors;
      }
      default:
        // invalid_setup_key, rate_limited and anything unexpected: back to the key.
        this.error.set(errorMessage(err));
        this.step.set(1);
        return [];
    }
  }

  private fieldErrors(err: ApiError): {
    errors: ValidationError.WithOptionalFieldTree[];
    unmapped: string[];
    hasSetupKeyError: boolean;
  } {
    const fields = {
      setupKey: this.f.setupKey,
      username: this.f.username,
      password: this.f.password,
      displayName: this.f.displayName,
    } as const;
    const details =
      err.details.length || err.code !== 'conflict'
        ? err.details
        : [{ path: 'username', message: err.message }];
    const errors: ValidationError.WithOptionalFieldTree[] = [];
    const unmapped: string[] = [];
    let hasSetupKeyError = false;
    for (const d of details) {
      const field = fields[d.path as keyof typeof fields];
      if (field) {
        errors.push({ kind: 'server', message: d.message, fieldTree: field });
        if (d.path === 'setupKey') {
          hasSetupKeyError = true;
        }
      } else if (d.message) {
        unmapped.push(d.message);
      }
    }
    return { errors, unmapped, hasSetupKeyError };
  }
}
