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

  it('validates and serializes optional fallbackRssUrl and autoSuggestCampaigns', () => {
    const contextSchema: JsonSchema = {
      title: 'Kontext-Feed',
      type: 'object',
      required: ['url'],
      properties: {
        url: { type: 'string', title: 'Feed-URL', format: 'uri' },
        fallbackRssUrl: {
          type: ['string', 'null'],
          title: 'RSS-2.0-Fallback-URL',
          format: 'uri',
        },
        autoSuggestCampaigns: {
          type: 'boolean',
          title: 'Kampagnen vorschlagen',
          default: false,
        },
      },
    };
    const fields = schemaFields(contextSchema);
    expect(fields.map((f) => [f.key, f.kind, f.required])).toEqual([
      ['url', 'url', true],
      ['fallbackRssUrl', 'url', false],
      ['autoSuggestCampaigns', 'boolean', false],
    ]);

    const values = schemaValues(fields, { url: 'https://hosting.example.com/context.json' });
    expect(schemaErrors(fields, values)).toEqual({});
    expect(schemaErrors(fields, { ...values, fallbackRssUrl: 'ftp://ungueltig' })).toEqual({
      fallbackRssUrl: 'Gib eine Adresse mit http:// oder https:// ein.',
    });

    const cfg = schemaConfig(fields, {
      ...values,
      fallbackRssUrl: ' https://hosting.example.com/feed.xml ',
      autoSuggestCampaigns: true,
    });
    expect(cfg).toEqual({
      url: 'https://hosting.example.com/context.json',
      fallbackRssUrl: 'https://hosting.example.com/feed.xml',
      autoSuggestCampaigns: true,
    });
  });
});
