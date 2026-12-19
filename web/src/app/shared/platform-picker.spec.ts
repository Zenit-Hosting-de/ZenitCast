import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { PlatformInfo } from '../core/models';
import { PlatformPicker } from './platform-picker';

function platform(id: string, displayName: string): PlatformInfo {
  return { id, displayName, capabilities: {}, auth: 'webhook' };
}

@Component({
  imports: [PlatformPicker],
  template: `
    <app-platform-picker
      [platforms]="platforms()"
      [hint]="hint()"
      [disabled]="disabled()"
      [(value)]="value"
    />
  `,
})
class Host {
  readonly platforms = signal([platform('x', 'X'), platform('discord', 'Discord')]);
  readonly hint = signal('');
  readonly disabled = signal(false);
  readonly value = signal<string[]>(['discord']);
}

function boxes(el: HTMLElement): HTMLInputElement[] {
  return [...el.querySelectorAll('input[type="checkbox"]')] as HTMLInputElement[];
}

describe('PlatformPicker', () => {
  it('checks the selected platforms, announces selection count, and toggles the value', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const fieldset = el.querySelector('fieldset') as HTMLFieldSetElement;
    const status = el.querySelector('[role="status"]') as HTMLElement;

    expect(boxes(el).map((b) => b.checked)).toEqual([false, true]);
    expect(status.textContent?.trim()).toBe('1 Plattform ausgewählt.');
    expect(fieldset.getAttribute('aria-describedby')).toContain(status.id);

    boxes(el)[0].click();
    fixture.detectChanges();
    expect(fixture.componentInstance.value()).toEqual(['discord', 'x']);
    expect(status.textContent?.trim()).toBe('2 Plattformen ausgewählt.');

    boxes(el)[1].click();
    fixture.detectChanges();
    expect(fixture.componentInstance.value()).toEqual(['x']);

    boxes(el)[0].click();
    fixture.detectChanges();
    expect(status.textContent?.trim()).toBe('Keine Plattform ausgewählt.');
  });

  it('links optional hint via aria-describedby and falls back to id when displayName is empty', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.hint.set('Wähle mindestens eine Zielplattform.');
    fixture.componentInstance.platforms.set([platform('mastodon', '   ')]);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    const fieldset = el.querySelector('fieldset') as HTMLFieldSetElement;
    const hint = el.querySelector('p') as HTMLElement;

    expect(hint.textContent?.trim()).toBe('Wähle mindestens eine Zielplattform.');
    expect(fieldset.getAttribute('aria-describedby')).toContain(hint.id);
    expect(el.textContent).toContain('mastodon');
  });

  it('disables all checkboxes when disabled is true', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.disabled.set(true);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;

    expect((el.querySelector('fieldset') as HTMLFieldSetElement).disabled).toBe(true);
    expect(boxes(el).every((b) => b.disabled)).toBe(true);
  });

  it('deduplicates platforms and ignores invalid entries', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.platforms.set([
      platform('discord', 'Discord'),
      platform('discord', 'Discord Duplicate'),
      platform('', 'Invalid'),
    ]);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(boxes(el).length).toBe(1);
    expect(el.textContent).toContain('Discord');
    expect(el.textContent).not.toContain('Discord Duplicate');
  });

  it('says so when no platform is available', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.platforms.set([]);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(boxes(el)).toEqual([]);
    expect(el.textContent).toContain('Keine Plattform verfügbar.');
    expect(el.querySelector('[role="status"]')?.textContent?.trim()).toBe(
      'Keine Plattform verfügbar.',
    );
  });
});
