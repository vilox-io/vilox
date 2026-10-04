import { createHash } from 'node:crypto';

// Extracted verbatim from the asset authority. Fact/expectation hashes must use this
// algorithm on both sides of the port, not JSON.stringify or a second serializer.
export function canonicalJson(value: unknown): string {
  if (value === null || typeof value === 'string' || typeof value === 'boolean') return JSON.stringify(value);
  if (typeof value === 'number' && Number.isFinite(value)) return JSON.stringify(value);
  if (Array.isArray(value)) return '[' + value.map(canonicalJson).join(',') + ']';
  if (typeof value === 'object' && value && Object.getPrototypeOf(value) === Object.prototype) {
    return '{' + Object.keys(value).sort().map(key => JSON.stringify(key) + ':' + canonicalJson((value as Record<string, unknown>)[key])).join(',') + '}';
  }
  throw Error('Expected finite JSON data, not executable or non-JSON values');
}
export function bytesHash(bytes: Uint8Array): string { return createHash('sha256').update(bytes).digest('hex'); }
export function jsonHash(value: unknown): string { return bytesHash(Buffer.from(canonicalJson(value))); }
export function versionHash(value: { hash: string }): string { const { hash: _hash, ...content } = value; return jsonHash(content); }

/** Deterministic entity IDs, distinct from the content hash of a fact. */
export function executionId(kind: string, ...bindings: (string | number)[]): string {
  return `${kind}_${jsonHash(bindings)}`;
}
export function immutable<T>(value: T): T {
  if (value && typeof value === 'object') {
    for (const item of Object.values(value)) immutable(item);
    Object.freeze(value);
  }
  return value;
}
