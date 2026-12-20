import { Component, computed, input, output } from '@angular/core';
import { ZAlert, ZAlertAction, ZButton } from 'zenit-ui';
import { actionErrorMessage } from './action-error';

/** Alert for a failed load, with a retry button. */
@Component({
  selector: 'app-load-error',
  imports: [ZAlert, ZAlertAction, ZButton],
  template: `
    <z-alert role="alert" status="danger" [title]="title()" icon="error">
      {{ message() }} Lade die Daten neu oder prüfe die Server-Logs.
      <button zAlertAction zBtn="secondary" size="sm" type="button" (click)="retry.emit()">
        Erneut versuchen
      </button>
    </z-alert>
  `,
})
export class LoadError {
  readonly error = input<unknown>();
  readonly title = input('Die Daten sind nicht geladen');
  readonly retry = output<void>();
  protected readonly message = computed(() => actionErrorMessage(this.error()));
}
