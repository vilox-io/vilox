import {createHash, randomUUID} from 'node:crypto';
import {stringifyExactJSON} from './exact-json.js';

export function canonical(value: unknown): string {
  if (value === undefined) throw new Error('Undefined is not a JSON value');
  if (value === null || typeof value !== 'object') return stringifyExactJSON(value);
  if (Array.isArray(value)) return '[' + value.map(canonical).join(',') + ']';
  return '{' + Object.entries(value)
    .filter(([, item]) => item !== undefined)
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([key, item]) => JSON.stringify(key) + ':' + canonical(item))
    .join(',') + '}';
}

export const digest = (value: unknown) => createHash('sha256').update(canonical(value)).digest('hex');
export const bytesHash = (value: Uint8Array) => createHash('sha256').update(value).digest('hex');
export const id = (prefix: string) => `${prefix}_${randomUUID().replaceAll('-', '').slice(0, 16)}`;
