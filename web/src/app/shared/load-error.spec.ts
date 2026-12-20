import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ApiError } from '../core/api-client';
import { LoadError } from './load-error';

@Component({
  imports: [LoadError],
  template: `<app-load-error
    [error]="error()"
    [title]="title()"
    (retry)="retries = retries + 1"
  />`,
})
class Host {
  readonly error = signal<unknown>(new ApiError(500, 'internal', 'Interner Fehler.'));
  readonly title = signal('Die Konten sind nicht geladen');
  retries = 0;
}

describe('LoadError', () => {
  it('shows the API message under the given title and emits retry', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const alert = el.querySelector('[role="alert"]');
    expect(alert).not.toBeNull();
    expect(el.textContent).toContain('Die Konten sind nicht geladen');
    expect(el.textContent).toContain('Interner Fehler.');

    el.querySelector('button')!.click();
    expect(fixture.componentInstance.retries).toBe(1);
  });

  it('falls back to a safe generic text for unknown errors', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.error.set(new TypeError('Cannot read properties of undefined'));
    fixture.detectChanges();
    expect((fixture.nativeElement as HTMLElement).textContent).toContain(
      'Die Aktion konnte nicht ausgeführt werden.',
    );
  });
});
