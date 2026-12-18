import { Component, computed, input } from '@angular/core';
import { ZSkeleton } from 'zenit-ui';

/** Skeleton rows while a list loads, with a live region for screen readers. */
@Component({
  selector: 'app-loading',
  imports: [ZSkeleton],
  template: `
    <p class="z-visually-hidden" role="status">{{ label() }}</p>
    <div class="app-content" aria-hidden="true">
      @for (row of rowList(); track row) {
        <z-skeleton />
      }
    </div>
  `,
})
export class Loading {
  readonly label = input('Wird geladen');
  readonly rows = input(3);
  protected readonly rowList = computed(() => Array.from({ length: this.rows() }, (_, i) => i));
}
