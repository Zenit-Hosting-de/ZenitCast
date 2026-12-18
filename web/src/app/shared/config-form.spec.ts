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

  it('filters fields live by key, label, or description and clears search', async () => {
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
    class SearchHostComponent {
      readonly val = signal<Record<string, unknown>>({
        providers: {
          gemini: {
            enabled: false,
            defaultImageModel: 'gemini-2.5-flash-image',
            timeoutSeconds: 300,
          },
          openai: {
            enabled: true,
            defaultAudioModel: 'gpt-4o-mini-tts',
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
                  defaultImageModel: {
                    type: 'string',
                    description: 'Bevorzugtes KI-Bildmodell',
                  },
                  timeoutSeconds: { type: 'integer', minimum: 10, maximum: 600 },
                },
              },
              openai: {
                type: 'object',
                properties: {
                  enabled: { type: 'boolean' },
                  defaultAudioModel: {
                    type: 'string',
                    description: 'Sprachsynthese-Engine',
                  },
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

    const fixture = TestBed.createComponent(SearchHostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const searchInput = el.querySelector('input[type="search"]') as HTMLInputElement;
    expect(searchInput).toBeTruthy();

    // Filter by field key (case-insensitive)
    searchInput.value = 'TIMEOUT';
    searchInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();

    expect(el.querySelectorAll('input[type="number"]').length).toBe(1);
    expect(el.querySelectorAll('input[type="checkbox"]').length).toBe(0);
    expect(el.textContent).not.toContain('openai');
    expect(el.textContent).not.toContain('Keine passenden Felder gefunden.');

    // Filter by description
    searchInput.value = 'sprachsynthese';
    searchInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.textContent).toContain('Standard-Audiomodell');
    expect(el.textContent).not.toContain('Timeout (s)');

    // Filter by section key shows all children inside matching section
    searchInput.value = 'gemini';
    searchInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.textContent).toContain('Standard-Bildmodell');
    expect(el.textContent).toContain('Timeout (s)');
    expect(el.textContent).toContain('Aktiviert');

    // Empty state when nothing matches
    searchInput.value = 'nicht-vorhandenes-feld-xyz';
    searchInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.textContent).toContain('Keine passenden Felder gefunden.');

    // Clear button restores all fields
    const clearBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.trim() === 'Leeren',
    )!;
    expect(clearBtn).toBeTruthy();
    clearBtn.click();
    fixture.detectChanges();

    expect(searchInput.value).toBe('');
    expect(el.textContent).not.toContain('Keine passenden Felder gefunden.');
    expect(el.textContent).toContain('openai');
    expect(el.textContent).toContain('gemini');

    // Escape clears search too
    searchInput.value = 'timeout';
    searchInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    searchInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    fixture.detectChanges();
    expect(searchInput.value).toBe('');
  });

  it('offers preset model suggestions as datalist and quick-select chips while keeping free-text input', async () => {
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
    class ModelHostComponent {
      readonly val = signal<Record<string, unknown>>({
        defaultImageModel: 'gemini-2.5-flash-image',
        defaultVideoModel: '',
        defaultAudioModel: '',
      });
      readonly schema: ConfigSchemaNode = {
        type: 'object',
        properties: {
          defaultImageModel: { type: 'string' },
          defaultVideoModel: { type: 'string' },
          defaultAudioModel: { type: 'string' },
        },
      };
    }

    const fixture = TestBed.createComponent(ModelHostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const datalistOptions = [...el.querySelectorAll('datalist option')].map((o) =>
      (o as HTMLOptionElement).value,
    );
    expect(datalistOptions).toContain('imagen-3.0-generate-002');
    expect(datalistOptions).toContain('veo-2.0-generate-001');
    expect(datalistOptions).toContain('gemini-2.5-flash-image');
    expect(datalistOptions).toContain('gpt-image-1');
    expect(datalistOptions).toContain('gpt-4o-mini-tts');
    expect(datalistOptions).toContain('eleven_multilingual_v2');
    expect(datalistOptions).toContain('eleven_flash_v2_5');

    const imagenChip = [...el.querySelectorAll('button.cf-preset-chip')].find((b) =>
      b.textContent?.trim() === 'imagen-3.0-generate-002',
    ) as HTMLButtonElement;
    expect(imagenChip).toBeTruthy();
    expect(imagenChip.getAttribute('aria-pressed')).toBe('false');
    imagenChip.click();
    fixture.detectChanges();

    expect(fixture.componentInstance.val()['defaultImageModel']).toBe('imagen-3.0-generate-002');
    expect(imagenChip.getAttribute('aria-pressed')).toBe('true');

    const audioChip = [...el.querySelectorAll('button.cf-preset-chip')].find((b) =>
      b.textContent?.trim() === 'eleven_flash_v2_5',
    ) as HTMLButtonElement;
    audioChip.click();
    fixture.detectChanges();
    expect(fixture.componentInstance.val()['defaultAudioModel']).toBe('eleven_flash_v2_5');

    // Custom free-text model ID still works
    const imageInput = [...el.querySelectorAll('input[list]')][0] as HTMLInputElement;
    imageInput.value = 'my-custom-image-model-v9';
    imageInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(fixture.componentInstance.val()['defaultImageModel']).toBe('my-custom-image-model-v9');
    expect(imagenChip.getAttribute('aria-pressed')).toBe('false');
  });

  it('shows live Aktiv / Deaktiviert status badges on provider and platform sections', async () => {
    const fixture = TestBed.createComponent(HostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const getGeminiBadge = () => {
      const summary = [...el.querySelectorAll('summary')].find((s) =>
        s.textContent?.includes('gemini'),
      )!;
      return summary.querySelector('z-badge')!;
    };

    const badgeBefore = getGeminiBadge();
    expect(badgeBefore).toBeTruthy();
    expect(badgeBefore.textContent?.trim()).toBe('Deaktiviert');
    expect(badgeBefore.classList.contains('z-badge--success')).toBe(false);

    const toggle = el.querySelector('input[type="checkbox"]') as HTMLInputElement;
    toggle.click();
    fixture.detectChanges();

    const badgeAfter = getGeminiBadge();
    expect(badgeAfter.textContent?.trim()).toBe('Aktiv');
    expect(badgeAfter.classList.contains('z-badge--success')).toBe(true);

    toggle.click();
    fixture.detectChanges();

    const badgeReverted = getGeminiBadge();
    expect(badgeReverted.textContent?.trim()).toBe('Deaktiviert');
    expect(badgeReverted.classList.contains('z-badge--success')).toBe(false);
  });
});
