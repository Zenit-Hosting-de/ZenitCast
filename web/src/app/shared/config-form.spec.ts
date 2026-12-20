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

  it('pairs z-toggle aria-labelledby and aria-describedby with label and hint', async () => {
    @Component({
      imports: [ConfigForm],
      template: `<app-config-form [value]="val()" [schema]="schema" />`,
    })
    class ToggleHostComponent {
      readonly val = signal<Record<string, unknown>>({ enabled: true });
      readonly schema: ConfigSchemaNode = {
        type: 'object',
        properties: {
          enabled: { type: 'boolean', description: 'Aktiviert diese Funktion.' },
        },
      };
    }

    const fixture = TestBed.createComponent(ToggleHostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const toggle = el.querySelector('input[type="checkbox"][role="switch"]') as HTMLInputElement;
    expect(toggle).toBeTruthy();
    const labelledBy = toggle.getAttribute('aria-labelledby');
    const describedBy = toggle.getAttribute('aria-describedby');
    expect(labelledBy).toBeTruthy();
    expect(describedBy).toBeTruthy();
    expect(el.querySelector(`#${labelledBy}`)?.textContent?.trim()).toBe('Aktiviert');
    expect(el.querySelector(`#${describedBy}`)?.textContent?.trim()).toBe(
      'Aktiviert diese Funktion.',
    );
  });

  it('validates duplicate and forbidden dynamic keys with accessible error alerts', async () => {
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
    class DynamicHostComponent {
      readonly val = signal<Record<string, unknown>>({ existing: 'ok' });
      readonly schema: ConfigSchemaNode = {
        type: 'object',
        additionalProperties: { type: 'string' },
      };
    }

    const fixture = TestBed.createComponent(DynamicHostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const keyInput = el.querySelector('input[placeholder="Neuer Schlüssel …"]') as HTMLInputElement;
    const addBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('+ Schlüssel hinzufügen'),
    )!;

    // Duplicate key shows alert
    keyInput.value = 'existing';
    keyInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    addBtn.click();
    fixture.detectChanges();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('bereits vorhanden');
    expect(keyInput.getAttribute('aria-invalid')).toBe('true');

    // Forbidden key shows alert
    keyInput.value = '__proto__';
    keyInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.querySelector('[role="alert"]')).toBeNull();
    addBtn.click();
    fixture.detectChanges();
    expect(el.querySelector('[role="alert"]')?.textContent).toContain('nicht erlaubt');

    // Valid key adds cleanly and clears error
    keyInput.value = 'custom';
    keyInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    addBtn.click();
    fixture.detectChanges();
    expect(fixture.componentInstance.val()['custom']).toBe('');
    expect(el.querySelector('[role="alert"]')).toBeNull();

    // Prototype method name as own key does not crash or leak Object.prototype.toString
    keyInput.value = 'toString';
    keyInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    addBtn.click();
    fixture.detectChanges();
    expect(fixture.componentInstance.val()['toString']).toBe('');
    expect(el.querySelector('[role="alert"]')).toBeNull();
  });

  it('renders safe external links only for valid http/https URL fields and German weekday summaries', async () => {
    @Component({
      imports: [ConfigForm],
      template: `<app-config-form [value]="val()" [schema]="schema" />`,
    })
    class UrlAndSlotHostComponent {
      readonly val = signal<Record<string, unknown>>({
        baseUrl: 'https://api.example.com',
        endpoint: 'javascript:alert(1)',
        defaultSlots: [{ weekday: 1, time: '09:30' }],
      });
      readonly schema: ConfigSchemaNode = {
        type: 'object',
        properties: {
          baseUrl: { type: 'string' },
          endpoint: { type: 'string' },
          defaultSlots: {
            type: 'array',
            items: {
              type: 'object',
              properties: {
                weekday: { type: 'integer' },
                time: { type: 'string' },
              },
            },
          },
        },
      };
    }

    const fixture = TestBed.createComponent(UrlAndSlotHostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    const links = [...el.querySelectorAll('a.cf-external-link')] as HTMLAnchorElement[];
    expect(links.length).toBe(1);
    expect(links[0].getAttribute('href')).toBe('https://api.example.com/');
    expect(links[0].getAttribute('rel')).toBe('noopener noreferrer');
    expect(links[0].getAttribute('target')).toBe('_blank');
    expect(el.textContent).toContain('Montag, 09:30');
  });

  it('shows descriptive aria-labels on remove buttons and empty state for empty schema', async () => {
    @Component({
      imports: [ConfigForm],
      template: `<app-config-form [value]="val()" [schema]="schema" />`,
    })
    class EmptyHostComponent {
      readonly val = signal<Record<string, unknown>>({});
      readonly schema: ConfigSchemaNode = { type: 'object', properties: {} };
    }

    const emptyFixture = TestBed.createComponent(EmptyHostComponent);
    emptyFixture.detectChanges();
    await emptyFixture.whenStable();
    expect((emptyFixture.nativeElement as HTMLElement).textContent).toContain(
      'Keine Konfigurationsfelder vorhanden.',
    );

    const listFixture = TestBed.createComponent(HostComponent);
    listFixture.detectChanges();
    await listFixture.whenStable();
    const el = listFixture.nativeElement as HTMLElement;
    const summary = [...el.querySelectorAll('summary')].find((s) =>
      s.textContent?.includes('Bild'),
    );
    summary?.click();
    listFixture.detectChanges();
    const removeBtn = [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === 'Entfernen',
    )!;
    expect(removeBtn.getAttribute('aria-label')).toBe('Bild Eintrag 1 entfernen');
  });

  it('keeps single-line input past 90 chars, parses numbers strictly, stops Escape when filtering, and uses schema array defaults', async () => {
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
    class EdgeHostComponent {
      readonly val = signal<Record<string, unknown>>({
        shortField: 'hello',
        count: 5,
      });
      readonly schema: ConfigSchemaNode = {
        type: 'object',
        properties: {
          shortField: { type: 'string' },
          count: { type: 'integer' },
          tags: { type: 'array', items: { type: 'string' }, default: ['alpha'] },
        },
      };
    }

    const fixture = TestBed.createComponent(EdgeHostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    // Typing past 90 chars must NOT replace <input> with <textarea>.
    const shortInput = el.querySelector('input:not([type="search"]):not([type="number"])') as HTMLInputElement;
    shortInput.value = 'a'.repeat(120);
    shortInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(el.querySelector('textarea')).toBeNull();

    // Scientific integer works; empty deletes the key.
    const numInput = el.querySelector('input[type="number"]') as HTMLInputElement;
    numInput.value = '1e2';
    numInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect(fixture.componentInstance.val()['count']).toBe(100);
    numInput.value = '';
    numInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    expect('count' in fixture.componentInstance.val()).toBe(false);

    // Adding to an array missing from value keeps schema default ['alpha'].
    const addInput = el.querySelector('input[placeholder="Neuer Eintrag …"]') as HTMLInputElement;
    addInput.value = 'beta';
    addInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const addBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('+ Hinzufügen'),
    )!;
    addBtn.click();
    fixture.detectChanges();
    expect(fixture.componentInstance.val()['tags']).toEqual(['alpha', 'beta']);

    // Escape stops propagation when search query is non-empty.
    const searchInput = el.querySelector('input[type="search"]') as HTMLInputElement;
    searchInput.value = 'short';
    searchInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    let bubbled = false;
    const onParentEscape = () => {
      bubbled = true;
    };
    el.addEventListener('keydown', onParentEscape);
    try {
      searchInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
      fixture.detectChanges();
      expect(searchInput.value).toBe('');
      expect(bubbled).toBe(false);
    } finally {
      el.removeEventListener('keydown', onParentEscape);
    }
  });

  it('preserves raw enum types, encodes ids injectively, tracks object arrays stably, and rejects schema keys in addDynamicKey', async () => {
    @Component({
      imports: [ConfigForm],
      template: `<app-config-form [value]="val()" [schema]="schema" (valueChange)="val.set($any($event))" />`,
    })
    class HardeningHostComponent {
      readonly val = signal<Record<string, unknown>>({
        items: [{ name: 'Erster' }, { name: 'Zweiter' }],
      });
      readonly schema: ConfigSchemaNode = {
        type: 'object',
        additionalProperties: true,
        properties: {
          retries: { type: 'integer', enum: [1, 2, 5] },
          'a.b': { type: 'string' },
          a_b: { type: 'string' },
          items: {
            type: 'array',
            items: {
              type: 'object',
              properties: { name: { type: 'string' } },
            },
          },
        },
      };
    }

    const fixture = TestBed.createComponent(HardeningHostComponent);
    fixture.detectChanges();
    await fixture.whenStable();
    const el = fixture.nativeElement as HTMLElement;

    // Raw enum type preserved on change
    const select = el.querySelector('select') as HTMLSelectElement;
    select.value = '5';
    select.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    expect(fixture.componentInstance.val()['retries']).toBe(5);

    // Injective IDs for 'a.b' vs 'a_b'
    const inputs = [...el.querySelectorAll('input:not([type="search"])')].filter(
      (i) => i.getAttribute('placeholder') !== 'Neuer Schlüssel …',
    );
    const ids = inputs.map((i) => i.id).filter(Boolean);
    expect(new Set(ids).size).toBe(ids.length);

    // Stable tracking keeps second <details> open when first item is removed
    const details = [...el.querySelectorAll('.cf-list details.z-disclosure')];
    expect(details.length).toBe(2);
    (details[1] as HTMLDetailsElement).open = true;
    const removeFirst = [...details[0].querySelectorAll('button')].find((b) =>
      b.textContent?.includes('Eintrag entfernen'),
    )!;
    removeFirst.click();
    fixture.detectChanges();
    const afterDetails = [...el.querySelectorAll('.cf-list details.z-disclosure')];
    expect(afterDetails.length).toBe(1);
    expect((afterDetails[0] as HTMLDetailsElement).open).toBe(true);

    // Dynamic key rejects keys already declared in schema.properties (even if unset in value)
    const dynInput = el.querySelector('input[placeholder="Neuer Schlüssel …"]') as HTMLInputElement;
    expect(dynInput).toBeTruthy();
    dynInput.value = 'a.b';
    dynInput.dispatchEvent(new Event('input'));
    fixture.detectChanges();
    const addDynBtn = [...el.querySelectorAll('button')].find((b) =>
      b.textContent?.includes('+ Schlüssel hinzufügen'),
    )!;
    expect(addDynBtn).toBeTruthy();
    addDynBtn.click();
    fixture.detectChanges();
    expect(el.textContent).toContain('bereits im Schema definiert');
  });
});
