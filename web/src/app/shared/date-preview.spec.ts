import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { DatePreview, formatInputPreview } from './date-preview';

describe('formatInputPreview', () => {
  it('writes a datetime-local value in German with weekday', () => {
    expect(formatInputPreview('2026-09-18T15:55')).toBe('Fr., 18.09.2026, 15:55 Uhr');
    expect(formatInputPreview('2026-12-31T23:59:30')).toBe('Do., 31.12.2026, 23:59 Uhr');
  });

  it('uses 24 hours, not AM/PM', () => {
    expect(formatInputPreview('2026-09-18T03:05')).toBe('Fr., 18.09.2026, 03:05 Uhr');
    expect(formatInputPreview('2026-09-18T00:00')).toBe('Fr., 18.09.2026, 00:00 Uhr');
  });

  it('writes a time value', () => {
    expect(formatInputPreview('18:00')).toBe('18:00 Uhr');
    expect(formatInputPreview('07:30:00')).toBe('07:30 Uhr');
  });

  it('is empty for empty or invalid values', () => {
    expect(formatInputPreview('')).toBe('');
    expect(formatInputPreview(null)).toBe('');
    expect(formatInputPreview('25:00')).toBe('');
    expect(formatInputPreview('12:30:60')).toBe('');
    expect(formatInputPreview('morgen')).toBe('');
    expect(formatInputPreview('2026-13-45T10:00')).toBe('');
    expect(formatInputPreview('2026-02-31T10:00')).toBe('');
    expect(formatInputPreview('2026-02-29T10:00')).toBe('');
    expect(formatInputPreview('2026-04-31T10:00')).toBe('');
  });
});

@Component({
  imports: [DatePreview],
  template: `<app-date-preview id="p" [value]="value()" />`,
})
class Host {
  readonly value = signal('2026-09-18T15:55');
}

describe('DatePreview', () => {
  it('renders the German text under its own id and follows the value', async () => {
    const fixture = TestBed.createComponent(Host);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelectorAll('#p').length).toBe(1);
    expect(el.querySelector('#p')?.textContent?.trim()).toBe('Fr., 18.09.2026, 15:55 Uhr');
    fixture.componentInstance.value.set('2026-12-07T09:00');
    fixture.detectChanges();
    expect(el.querySelector('#p')?.textContent?.trim()).toBe('Mo., 07.12.2026, 09:00 Uhr');
  });
});
