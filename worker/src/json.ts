export class UnsafeJSONInteger extends Error {
  constructor() { super("UNSAFE_JSON_INTEGER"); this.name="UnsafeJSONInteger"; }
}
// Node 24 preserves the original numeric token in the reviver context. Never
// publish a rounded integer as an identity, counter or ProtoJSON field value.
export function checkedJSONValue(_key: string, value: unknown, context?: { source?: string }): unknown {
  const source = context?.source;
  const integer = source && /^-?\d+$/.test(source) ? source.replace(/^-/, "") : "";
  const unsafeLiteral = integer.length > 16 || (integer.length === 16 && integer > "9007199254740991");
  if (typeof value === "number" && (unsafeLiteral ||
      !Number.isFinite(value) || (Number.isInteger(value) && !Number.isSafeInteger(value)))) {
    throw new UnsafeJSONInteger();
  }
  return value;
}

export function parseJSON(text: string): unknown {
  return JSON.parse(text, checkedJSONValue);
}

/** A JSON numeric literal that cannot be represented by a JavaScript number
 * without changing its value or source. It remains a number in outputJSON. */
export class JSONNumber {
  readonly source: string;
  constructor(source: string) {
    if (!/^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/.test(source))
      throw new Error("INVALID_JSON_NUMBER_LITERAL");
    this.source = source;
    Object.freeze(this);
  }
  toString(): string { return this.source; }
  valueOf(): never { throw new Error("JSON_NUMBER_REQUIRES_EXPLICIT_LITERAL"); }
  toJSON(): never { throw new Error("LOSSLESS_JSON_REQUIRES_ORIGINAL_TEXT"); }
}

export type LosslessJSONValue = null | boolean | string | number | JSONNumber |
  LosslessJSONValue[] | { [key: string]: LosslessJSONValue };

/** Keep exact numeric literals alongside ordinary safe scalar values. The
 * original text is the serialization source; wrappers must never become JSON
 * strings, rounded numbers, or ordinary objects when an author attaches data. */
export function parseLosslessJSON(text: string): LosslessJSONValue {
  return JSON.parse(text, (_key: string, value: unknown, context?: {source?: string}) => {
    if (typeof value !== "number") return value;
    const source = context?.source;
    if (!source) throw new Error("LOSSLESS_JSON_SOURCE_UNAVAILABLE");
    if (!Number.isFinite(value) || Number.isInteger(value) && !Number.isSafeInteger(value) || JSON.stringify(value) !== source)
      return new JSONNumber(source);
    return value;
  }) as LosslessJSONValue;
}

/** Serialize a JSON document with exact numeric tokens. Ordinary stringify
 * remains strict so wrappers cannot be accidentally coerced elsewhere. */
export function stringifyLosslessJSON(value: unknown): string {
  const json = JSON as JSON & {rawJSON(source: string): unknown};
  function encode(item: unknown): unknown {
    if (item instanceof JSONNumber) return json.rawJSON(item.source);
    if (Array.isArray(item)) return item.map(encode);
    if (item && typeof item === "object") {
      const prototype = Object.getPrototypeOf(item);
      if (prototype === Object.prototype || prototype === null) {
        return Object.fromEntries(Object.entries(item).map(([key, child]) => [key, encode(child)]));
      }
    }
    return item;
  }
  return JSON.stringify(encode(value));
}

/** Engine operation results cross a JSON transport that never rounds a
 * number: Go encodes json.Number from its exact source literal. Decode them
 * with the same losslessness here instead of rejecting values JS cannot
 * represent exactly; the UnsafeJSONInteger guard covers author-supplied
 * configuration, where an oversized literal is an authoring mistake rather
 * than captured evidence. */
export function parseEngineResultJSON(text: string): unknown {
  return parseLosslessJSON(text);
}
