/**
 * Minimal JSON-Schema form model for source configs (GET /api/sources/types).
 *
 * Supports flat objects with string, boolean, integer and number fields,
 * enums (optionally titled via oneOf/const), title, description, default,
 * pattern, minimum/maximum and the top-level `required` list. Conditional
 * parts (if/then/else) are not interpreted: all fields are shown and the
 * server validates the complete config.
 */

export interface JsonSchema {
  title?: string;
  description?: string;
  type?: string | string[];
  properties?: Record<string, JsonSchema>;
  required?: string[];
  enum?: unknown[];
  oneOf?: JsonSchema[];
  const?: unknown;
  default?: unknown;
  pattern?: string;
  minimum?: number;
  maximum?: number;
  maxLength?: number;
}

export type SchemaFieldKind = 'string' | 'url' | 'boolean' | 'integer' | 'number' | 'enum';

export interface SchemaOption {
  value: string;
  label: string;
}

export interface SchemaField {
  key: string;
  kind: SchemaFieldKind;
  label: string;
  description: string;
  required: boolean;
  default?: unknown;
  options: SchemaOption[];
  /** Preserves original primitive values for non-string enum/oneOf.const options. */
  optionValues?: Record<string, unknown>;
  pattern?: string;
  minimum?: number;
  maximum?: number;
  maxLength?: number;
}

/** Form values: strings for text and number inputs, booleans for checkboxes. */
export type SchemaValues = Record<string, string | boolean>;

function typeOf(s: JsonSchema): string {
  return Array.isArray(s.type) ? (s.type.find((t) => t !== 'null') ?? '') : (s.type ?? '');
}

function extractOptions(s: JsonSchema): {
  options: SchemaOption[];
  optionValues?: Record<string, unknown>;
} {
  let raw: { value: unknown; label: string }[] = [];
  if (Array.isArray(s.enum)) {
    raw = s.enum.map((v) => ({ value: v, label: String(v) }));
  } else if (
    Array.isArray(s.oneOf) &&
    s.oneOf.length > 0 &&
    s.oneOf.every((o) => o.const !== undefined)
  ) {
    raw = s.oneOf.map((o) => ({ value: o.const, label: o.title ?? String(o.const) }));
  }
  if (raw.length === 0) {
    return { options: [] };
  }
  const options = raw.map((o) => ({ value: String(o.value), label: o.label }));
  if (raw.some((o) => typeof o.value !== 'string')) {
    const optionValues: Record<string, unknown> = Object.create(null);
    for (const o of raw) {
      optionValues[String(o.value)] = o.value;
    }
    return { options, optionValues };
  }
  return { options };
}

/** The renderable fields of an object schema, in declaration order. */
export function schemaFields(schema: JsonSchema | null | undefined): SchemaField[] {
  const props = schema?.properties ?? {};
  const required = new Set(schema?.required ?? []);
  return Object.entries(props).flatMap(([key, s]): SchemaField[] => {
    const { options: opts, optionValues } = extractOptions(s);
    const t = typeOf(s);
    let kind: SchemaFieldKind;
    if (opts.length > 0) {
      kind = 'enum';
    } else if (t === 'boolean' || t === 'integer' || t === 'number') {
      kind = t;
    } else if (t === 'string') {
      kind = s.pattern?.startsWith('^https?://') ? 'url' : 'string';
    } else {
      return [];
    }
    return [
      {
        key,
        kind,
        label: s.title || key,
        description: s.description ?? '',
        required: required.has(key),
        default: s.default,
        options: opts,
        ...(optionValues ? { optionValues } : {}),
        pattern: s.pattern,
        minimum: s.minimum,
        maximum: s.maximum,
        maxLength: s.maxLength,
      },
    ];
  });
}

/** Form values from a stored config; missing values use the schema default for booleans and enums. */
export function schemaValues(fields: SchemaField[], config: unknown): SchemaValues {
  const cfg = (config && typeof config === 'object' ? config : {}) as Record<string, unknown>;
  const out: SchemaValues = {};
  for (const f of fields) {
    const v = cfg[f.key];
    if (f.kind === 'boolean') {
      out[f.key] = typeof v === 'boolean' ? v : f.default === true;
    } else if (v !== undefined && v !== null) {
      out[f.key] = String(v);
    } else if (f.kind === 'enum' && f.default !== undefined) {
      out[f.key] = String(f.default);
    } else {
      out[f.key] = '';
    }
  }
  return out;
}

/** Per-field error messages (German); empty when the values pass the local checks. */
export function schemaErrors(fields: SchemaField[], values: SchemaValues): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const f of fields) {
    const v = values[f.key];
    if (f.kind === 'boolean' || typeof v !== 'string') {
      continue;
    }
    const s = v.trim();
    if (s === '') {
      if (f.required) {
        errors[f.key] = `Fülle „${f.label}“ aus.`;
      }
      continue;
    }
    if (f.kind === 'integer' || f.kind === 'number') {
      const n = Number(s);
      if (!Number.isFinite(n) || (f.kind === 'integer' && !Number.isInteger(n))) {
        errors[f.key] = f.kind === 'integer' ? 'Gib eine ganze Zahl ein.' : 'Gib eine Zahl ein.';
      } else if (f.minimum !== undefined && n < f.minimum) {
        errors[f.key] = `Mindestens ${f.minimum}.`;
      } else if (f.maximum !== undefined && n > f.maximum) {
        errors[f.key] = `Höchstens ${f.maximum}.`;
      }
      continue;
    }
    if (f.maxLength !== undefined && Array.from(s).length > f.maxLength) {
      errors[f.key] = `Höchstens ${f.maxLength} Zeichen.`;
    } else if (f.kind === 'url' && !/^https?:\/\/\S+$/.test(s)) {
      errors[f.key] = 'Gib eine Adresse mit http:// oder https:// ein.';
    } else if (f.kind === 'enum' && !f.options.some((o) => o.value === s)) {
      errors[f.key] = 'Wähle einen der angebotenen Werte.';
    } else if (f.pattern && (f.kind === 'string' || f.kind === 'url') && !safeTest(f.pattern, s)) {
      errors[f.key] = 'Das Format passt nicht.';
    }
  }
  return errors;
}

function safeTest(pattern: string, value: string): boolean {
  try {
    return new RegExp(pattern, 'u').test(value);
  } catch {
    return true; // Patterns JS cannot compile are left to the server.
  }
}

/**
 * The config to send: keys of `base` the schema does not know are kept,
 * empty text fields are left out (the server default applies), numbers are
 * converted, and booleans are only written when they differ from the default
 * or were set before.
 */
export function schemaConfig(
  fields: SchemaField[],
  values: SchemaValues,
  base: unknown = {},
): Record<string, unknown> {
  const prev = (base && typeof base === 'object' ? base : {}) as Record<string, unknown>;
  const out: Record<string, unknown> = { ...prev };
  for (const f of fields) {
    const v = values[f.key];
    delete out[f.key];
    if (f.kind === 'boolean') {
      const b = v === true;
      if (f.key in prev || b !== (f.default === true)) {
        out[f.key] = b;
      }
      continue;
    }
    const s = typeof v === 'string' ? v.trim() : '';
    if (s === '') {
      continue;
    }
    if (f.kind === 'enum') {
      out[f.key] =
        f.optionValues && Object.prototype.hasOwnProperty.call(f.optionValues, s)
          ? f.optionValues[s]
          : s;
    } else {
      out[f.key] = f.kind === 'integer' || f.kind === 'number' ? Number(s) : s;
    }
  }
  return out;
}
