import { Component, input, model } from '@angular/core';
import { ZCheckbox } from 'zenit-ui';
import { PlatformInfo } from '../core/models';

/** Checkbox group for target platforms. */
@Component({
  selector: 'app-platform-picker',
  imports: [ZCheckbox],
  template: `
    <fieldset class="app-content app-fieldset">
      <legend>{{ legend() }}</legend>
      <div class="z-cluster">
        @for (p of platforms(); track p.id) {
          <z-checkbox [checked]="value().includes(p.id)" (checkedChange)="toggle(p.id, $event)">
            {{ p.displayName }}
          </z-checkbox>
        } @empty {
          <span class="z-muted">Keine Plattform verfügbar.</span>
        }
      </div>
    </fieldset>
  `,
})
export class PlatformPicker {
  readonly platforms = input<PlatformInfo[]>([]);
  readonly legend = input('Plattformen');
  readonly value = model<string[]>([]);

  protected toggle(id: string, on: boolean): void {
    const rest = this.value().filter((v) => v !== id);
    this.value.set(on ? [...rest, id] : rest);
  }
}
