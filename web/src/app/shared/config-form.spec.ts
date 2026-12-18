import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ConfigForm, ConfigSchemaNode } from './config-form';

@Component({
  imports: [ConfigForm],
  template: `
    <app-config-form
      [value]="val()"
      [schema]="schema"
      (valueChange)="val.set($any($event))"
    />
  `,
})
class HostComponent {
  readonly val = signal<Record<string, unknown>>({
    providers: {
      gemini: {
        enabled: false,
        defaultImageModel: 'gemini-2.5-flash-image',
        timeoutSeconds: 300,
      },
    },
    routing: {
      image: ['gemini'],
    },
  });
  readonly schema: ConfigSchemaNode = {
    type: 'object',
    properties: {
      providers: {
        type: 'object',
        properties: {
          gemini: {
            type: 'object',
            properties: {
              enabled: { type: 'boolean' },
              defaultImageModel: { type: 'string' },
              timeoutSeconds: { type: 'integer', minimum: 10, maximum: 600 },
            },
          },
        },
      },
      routing: {
        type: 'object',
        properties: {
          image: { type: 'array', items: { type: 'string' } },
        },
      },
    },
  };
}

describe('ConfigForm', () => {
  it('toggles nested boolean and edits strings/numbers visually', async () => {
    const fixture = TestBed.createComponent(HostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const toggle = el.querySelector('input[type="checkbox"]') as HTMLInputElement;
    expect(toggle).toBeTruthy();
    expect(toggle.checked).toBe(false);
    toggle.click();
    fixture.detectChanges();

    const gemini = (fixture.componentInstance.val()['providers'] as Record<string, Record<string, unknown>>)['gemini'];
    expect(gemini['enabled']).toBe(true);

    const numInput = el.querySelector('input[type="number"]') as HTMLInputElement;
    numInput.value = '180';
    numInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(
      (fixture.componentInstance.val()['providers'] as Record<string, Record<string, unknown>>)['gemini']['timeoutSeconds'],
    ).toBe(180);
  });

  it('adds and removes items in a string array', async () => {
    const fixture = TestBed.createComponent(HostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const summary = [...el.querySelectorAll('summary')].find((s) =>
      s.textContent?.includes('Bild'),
    );
    summary?.click();
    fixture.detectChanges();

    const addInput = el.querySelector('input[placeholder="Neuer Eintrag …"]') as HTMLInputElement;
    addInput.value = 'openai';
    addInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    const addBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('+ Hinzufügen'),
    )!;
    addBtn.click();
    fixture.detectChanges();

    expect((fixture.componentInstance.val()['routing'] as Record<string, string[]>)['image']).toEqual([
      'gemini',
      'openai',
    ]);

    const removeBtns = [...el.querySelectorAll('button')].filter(
      (b) => b.textContent?.trim() === 'Entfernen',
    );
    removeBtns[0].click();
    fixture.detectChanges();

    expect((fixture.componentInstance.val()['routing'] as Record<string, string[]>)['image']).toEqual([
      'openai',
    ]);
  });
});
