import { Component, computed, input, model } from '@angular/core';
import { ZCheckbox } from 'zenit-ui';
import { PlatformInfo } from '../core/models';

let nextPlatformPickerUid = 0;

/** Accessible checkbox group for target platforms. */
@Component({
  selector: 'app-platform-picker',
  imports: [ZCheckbox],
  styles: [
    `
      .pp-fieldset {
        min-inline-size: 0;
      }

      .pp-list {
        display: flex;
        flex-wrap: wrap;
        gap: var(--space-2) var(--space-4);
        min-inline-size: 0;
      }

      .pp-meta {
        margin: 0;
        color: var(--text-muted);
      }
    `,
  ],
  template: `
    <fieldset
      class="app-content app-fieldset pp-fieldset"
      [disabled]="disabled()"
      [attr.aria-describedby]="describedBy()"
    >
      <legend>{{ legend() }}</legend>
      @if (hint()) {
        <p class="app-text z-subtle pp-meta" [id]="uid + '-hint'">{{ hint() }}</p>
      }
      <div class="z-cluster pp-list">
        @for (p of platformList(); track p.id) {
          <z-checkbox
            [checked]="selectedIds().includes(p.id)"
            [disabled]="disabled()"
            (checkedChange)="toggle(p.id, $event)"
          >
            {{ displayName(p) }}
          </z-checkbox>
        } @empty {
          <span class="z-muted" [id]="uid + '-empty'" role="status">
            Keine Plattform verfügbar.
          </span>
        }
      </div>
      @if (platformList().length > 0) {
        <p
          class="app-text z-subtle pp-meta"
          [id]="uid + '-status'"
          role="status"
          aria-live="polite"
          aria-atomic="true"
        >
          {{ selectionSummary() }}
        </p>
      }
    </fieldset>
  `,
})
export class PlatformPicker {
  protected readonly uid = `pp-${nextPlatformPickerUid++}`;

  readonly platforms = input<PlatformInfo[]>([]);
  readonly legend = input('Plattformen');
  readonly hint = input('');
  readonly disabled = input(false);
  readonly value = model<string[]>([]);

  protected readonly platformList = computed<PlatformInfo[]>(() => {
    const raw = this.platforms();
    if (!Array.isArray(raw)) {
      return [];
    }
    const seen = new Set<string>();
    const out: PlatformInfo[] = [];
    for (const p of raw) {
      if (p && typeof p.id === 'string' && p.id.length > 0 && !seen.has(p.id)) {
        seen.add(p.id);
        out.push(p);
      }
    }
    return out;
  });

  protected readonly selectedIds = computed<string[]>(() => {
    const raw = this.value();
    return Array.isArray(raw) ? raw : [];
  });

  protected readonly selectionSummary = computed(() => {
    const availableIds = new Set(this.platformList().map((p) => p.id));
    const count = new Set(this.selectedIds().filter((id) => availableIds.has(id))).size;
    if (count === 0) {
      return 'Keine Plattform ausgewählt.';
    }
    return count === 1 ? '1 Plattform ausgewählt.' : `${count} Plattformen ausgewählt.`;
  });

  protected readonly describedBy = computed(() => {
    const ids: string[] = [];
    if (this.hint()) {
      ids.push(`${this.uid}-hint`);
    }
    ids.push(this.platformList().length > 0 ? `${this.uid}-status` : `${this.uid}-empty`);
    return ids.join(' ');
  });

  protected displayName(p: PlatformInfo): string {
    return typeof p.displayName === 'string' && p.displayName.trim()
      ? p.displayName.trim()
      : p.id;
  }

  protected toggle(id: string, on: boolean): void {
    if (this.disabled()) {
      return;
    }
    const rest = this.selectedIds().filter((v) => v !== id);
    this.value.set(on ? [...new Set([...rest, id])] : [...new Set(rest)]);
  }
}
