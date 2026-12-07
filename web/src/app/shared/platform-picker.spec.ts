import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { PlatformInfo } from '../core/models';
import { PlatformPicker } from './platform-picker';

function platform(id: string, displayName: string): PlatformInfo {
  return { id, displayName, capabilities: {}, auth: 'webhook' };
}

@Component({
  imports: [PlatformPicker],
  template: `<app-platform-picker [platforms]="platforms()" [(value)]="value" />`,
})
class Host {
  readonly platforms = signal([platform('x', 'X'), platform('discord', 'Discord')]);
  readonly value = signal<string[]>(['discord']);
}

function boxes(el: HTMLElement): HTMLInputElement[] {
  return [...el.querySelectorAll('input[type="checkbox"]')] as HTMLInputElement[];
}

describe('PlatformPicker', () => {
  it('checks the selected platforms and toggles the value', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(boxes(el).map((b) => b.checked)).toEqual([false, true]);

    boxes(el)[0].click();
    fixture.detectChanges();
    expect(fixture.componentInstance.value()).toEqual(['discord', 'x']);

    boxes(el)[1].click();
    fixture.detectChanges();
    expect(fixture.componentInstance.value()).toEqual(['x']);
  });

  it('says so when no platform is available', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.platforms.set([]);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(boxes(el)).toEqual([]);
    expect(el.textContent).toContain('Keine Plattform verfügbar.');
  });
});
