import { Component, inject, signal } from '@angular/core';
import { FormField, form, minLength, required, submit, validate } from '@angular/forms/signals';
import { Router } from '@angular/router';
import {
  ZAlert,
  ZButton,
  ZField,
  ZInput,
  ZPageHeader,
  ZWizard,
  ZWizardActions,
  ZWizardStep,
} from 'zenit-ui';
import { errorMessage } from '../core/api-client';
import { Session } from '../core/session';
import { fieldError } from '../shared/forms';

/** First setup: setup key from the server log, then the first admin account. */
@Component({
  selector: 'app-setup-page',
  imports: [
    FormField,
    ZAlert,
    ZButton,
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
          <z-field
            label="Setup-Key"
            for="setup-key"
            hint="Steht in ZENITCAST_SETUP_KEY oder einmalig im Log des App-Containers."
            [error]="err(f.setupKey())"
          >
            <input zInput mono id="setup-key" autocomplete="off" [formField]="f.setupKey" />
          </z-field>
          <button zWizardActions zBtn="secondary" type="button" (click)="next()">
            Weiter zum Admin-Konto
          </button>
        </z-wizard-step>
        <z-wizard-step headingLevel="2" title="Admin-Konto" [state]="state(2)" (edit)="step.set(2)">
          <form class="app-form" novalidate (submit)="$event.preventDefault(); finish()">
            <z-field label="Benutzername" for="setup-user" [error]="err(f.username())">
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
      } catch (err) {
        this.error.set(errorMessage(err));
        this.step.set(1);
      } finally {
        this.busy.set(false);
      }
    });
  }
}
