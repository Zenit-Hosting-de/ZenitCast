import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { formatDateTime } from '../core/format';
import { Time } from './time';

@Component({
  imports: [Time],
  template: `<app-time [value]="value()" [withDate]="withDate()" />`,
})
class Host {
  readonly value = signal<string | null>(null);
  readonly withDate = signal(false);
}

describe('Time', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] });
    vi.setSystemTime(new Date('2026-12-07T12:00:00Z'));
  });
  afterEach(() => vi.useRealTimers());

  it('shows a dash without a value or for an invalid date string', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('time')).toBeNull();
    expect(el.textContent?.trim()).toBe('–');

    fixture.componentInstance.value.set('kaputt');
    fixture.detectChanges();
    expect(el.querySelector('time')).toBeNull();
    expect(el.textContent?.trim()).toBe('–');
  });

  it('shows relative text with the exact time in datetime and tooltip', () => {
    const value = '2026-12-07T11:55:00Z';
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.value.set(value);
    fixture.detectChanges();
    const time = (fixture.nativeElement as HTMLElement).querySelector('time')!;
    expect(time.textContent?.trim()).toBe('vor 5 Minuten');
    expect(time.getAttribute('datetime')).toBe(value);
    expect(time.getAttribute('title')).toBe(formatDateTime(value));

    fixture.componentInstance.withDate.set(true);
    fixture.detectChanges();
    expect(time.textContent?.trim()).toBe(`vor 5 Minuten (${formatDateTime(value)})`);
  });

  it('moves on with the minute clock', () => {
    const fixture = TestBed.createComponent(Host);
    fixture.componentInstance.value.set('2026-12-07T11:55:00Z');
    fixture.detectChanges();
    vi.advanceTimersByTime(5 * 60_000);
    fixture.detectChanges();
    const time = (fixture.nativeElement as HTMLElement).querySelector('time')!;
    expect(time.textContent?.trim()).toBe('vor 10 Minuten');
  });
});
