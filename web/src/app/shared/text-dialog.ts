import { DIALOG_DATA, DialogRef } from '@angular/cdk/dialog';
import { Component, inject, signal } from '@angular/core';
import { ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput } from 'zenit-ui';

export interface TextDialogData {
  title: string;
  body?: string;
  label: string;
  hint?: string;
  confirmLabel: string;
  /** When set, an empty value shows this error and does not close. */
  requiredMessage?: string;
  danger?: boolean;
  multiline?: boolean;
  mono?: boolean;
  inputType?: string;
  /** Whether surrounding whitespace is removed; default true. Off for passwords. */
  trim?: boolean;
  /** Initial value of the field. */
  initial?: string;
}

/** Dialog with one text field. Closes with the entered text, or `undefined` on cancel. */
@Component({
  selector: 'app-text-dialog',
  imports: [ZButton, ZDialogActions, ZDialogLayout, ZField, ZInput],
  template: `
    <z-dialog [title]="data.title">
      <div class="app-form">
        @if (data.body) {
          <p class="app-text">{{ data.body }}</p>
        }
        <z-field
          [label]="data.label"
          for="text-dialog-input"
          [hint]="data.hint ?? ''"
          [error]="error()"
        >
          @if (data.multiline) {
            <textarea
              zInput
              id="text-dialog-input"
              rows="4"
              [mono]="!!data.mono"
              [invalid]="!!error()"
              [value]="value()"
              (input)="value.set($any($event.target).value)"
            ></textarea>
          } @else {
            <input
              zInput
              id="text-dialog-input"
              [type]="data.inputType ?? 'text'"
              [mono]="!!data.mono"
              [invalid]="!!error()"
              [value]="value()"
              (input)="value.set($any($event.target).value)"
            />
          }
        </z-field>
      </div>
      <ng-container zDialogActions>
        <button zBtn="ghost" type="button" (click)="ref.close()">Abbrechen</button>
        <button [zBtn]="data.danger ? 'danger' : 'primary'" type="button" (click)="confirm()">
          {{ data.confirmLabel }}
        </button>
      </ng-container>
    </z-dialog>
  `,
})
export class TextDialog {
  protected readonly data = inject<TextDialogData>(DIALOG_DATA);
  protected readonly ref = inject<DialogRef<string>>(DialogRef);
  protected readonly value = signal(this.data.initial ?? '');
  protected readonly error = signal('');

  protected confirm(): void {
    const text = this.data.trim === false ? this.value() : this.value().trim();
    if (!text.trim() && this.data.requiredMessage) {
      this.error.set(this.data.requiredMessage);
      return;
    }
    this.ref.close(text);
  }
}
