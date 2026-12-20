import { JsonSchema, schemaConfig, schemaErrors, schemaFields, schemaValues } from './schema-form';

const STATUS: JsonSchema = {
  title: 'Statusseite',
  type: 'object',
  required: ['url'],
  properties: {
    url: {
      type: 'string',
      title: 'Adresse der Statusseite',
      pattern: '^https?://\\S+$',
      maxLength: 2048,
    },
    minImpact: {
      type: 'string',
      title: 'Mindest-Schweregrad',
      enum: ['none', 'minor', 'major'],
      default: 'none',
    },
    includeResolved: { type: 'boolean', title: 'Behobene Störungen melden', default: true },
    initialItems: {
      type: 'integer',
      title: 'Einträge beim ersten Abruf',
      minimum: 0,
      maximum: 100,
      default: 3,
    },
    repository: {
      type: 'string',
      title: 'GitHub-Repository',
      pattern: '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$',
    },
    nested: { type: 'object', title: 'wird ausgelassen' },
  },
};

describe('schema-form', () => {
  it('derives fields with kinds, labels and required flags', () => {
    const fields = schemaFields(STATUS);
    expect(fields.map((f) => [f.key, f.kind, f.required])).toEqual([
      ['url', 'url', true],
      ['minImpact', 'enum', false],
      ['includeResolved', 'boolean', false],
      ['initialItems', 'integer', false],
      ['repository', 'string', false],
    ]);
    expect(fields[1].options.map((o) => o.value)).toEqual(['none', 'minor', 'major']);
    expect(schemaFields(undefined)).toEqual([]);
  });

  it('reads titled options from oneOf/const', () => {
    const [f] = schemaFields({
      properties: {
        mode: {
          type: 'string',
          oneOf: [
            { const: 'feed', title: 'Feed' },
            { const: 'github', title: 'GitHub' },
          ],
        },
      },
    });
    expect(f.kind).toBe('enum');
    expect(f.options).toEqual([
      { value: 'feed', label: 'Feed' },
      { value: 'github', label: 'GitHub' },
    ]);
  });

  it('fills values from the config and defaults', () => {
    const fields = schemaFields(STATUS);
    expect(schemaValues(fields, { url: 'https://status.example.com', initialItems: 5 })).toEqual({
      url: 'https://status.example.com',
      minImpact: 'none',
      includeResolved: true,
      initialItems: '5',
      repository: '',
    });
  });

  it('checks required, url, number range and pattern', () => {
    const fields = schemaFields(STATUS);
    const values = schemaValues(fields, {});
    expect(schemaErrors(fields, values)).toEqual({ url: 'Fülle „Adresse der Statusseite“ aus.' });
    expect(
      schemaErrors(fields, {
        ...values,
        url: 'ftp://x',
        initialItems: '101',
        repository: 'kein repo',
      }),
    ).toEqual({
      url: 'Gib eine Adresse mit http:// oder https:// ein.',
      initialItems: 'Höchstens 100.',
      repository: 'Das Format passt nicht.',
    });
    expect(schemaErrors(fields, { ...values, url: 'https://ok', initialItems: '1.5' })).toEqual({
      initialItems: 'Gib eine ganze Zahl ein.',
    });
    const numFields = schemaFields({ properties: { ratio: { type: 'number', title: 'Faktor' } } });
    expect(schemaErrors(numFields, { ratio: 'abc' })).toEqual({
      ratio: 'Gib eine Zahl ein.',
    });
    expect(schemaErrors(numFields, { ratio: '1.5' })).toEqual({});
  });

  it('builds the config: drops empty values, converts numbers, keeps unknown keys', () => {
    const fields = schemaFields(STATUS);
    const values = {
      ...schemaValues(fields, {}),
      url: ' https://status.example.com ',
      initialItems: '7',
    };
    expect(schemaConfig(fields, values, { extra: 1 })).toEqual({
      extra: 1,
      url: 'https://status.example.com',
      minImpact: 'none',
      initialItems: 7,
    });
    // A boolean that differs from its default, or was stored before, is written.
    expect(schemaConfig(fields, { ...values, includeResolved: false })['includeResolved']).toBe(
      false,
    );
    expect(schemaConfig(fields, values, { includeResolved: true })['includeResolved']).toBe(true);
    // Cleared fields are removed from the stored config.
    expect(
      schemaConfig(fields, { ...values, initialItems: '' }, { initialItems: 3 }),
    ).not.toHaveProperty('initialItems');
  });

  it('preserves primitive types for non-string enum/oneOf.const and checks url patterns', () => {
    const fields = schemaFields({
      properties: {
        retries: { type: 'integer', enum: [1, 2, 5], default: 2 },
        mode: {
          oneOf: [
            { const: 0, title: 'Aus' },
            { const: true, title: 'Auto' },
          ],
        },
        endpoint: { type: 'string', pattern: '^https?://example\\.com/\\S+$' },
      },
    });
    expect(schemaConfig(fields, { retries: '5', mode: 'true' })).toEqual({
      retries: 5,
      mode: true,
    });
    expect(schemaConfig(fields, { retries: '1', mode: '0' })).toEqual({
      retries: 1,
      mode: 0,
    });
    expect(schemaErrors(fields, { endpoint: 'https://other.org/a' })).toEqual({
      endpoint: 'Das Format passt nicht.',
    });
    expect(schemaErrors(fields, { endpoint: 'https://example.com/ok' })).toEqual({});
  });

  it('counts Unicode code points for maxLength checks', () => {
    const fields = schemaFields({
      properties: {
        title: { type: 'string', maxLength: 3 },
      },
    });
    expect(schemaErrors(fields, { title: '🚀🔥✨' })).toEqual({});
    expect(schemaErrors(fields, { title: '🚀🔥✨!' })).toEqual({
      title: 'Höchstens 3 Zeichen.',
    });
  });
});
