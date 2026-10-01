import { z } from 'zod';
import { parseExactJSON, stringifyExactJSON, exactNumberLiteral } from './exact-json.js';
import { getField, patchValue, pointerParts } from './scenarios.js';
import { digest } from './store.js';

/** Each segment after the first crosses an explicit JSON-encoded string boundary. */
export const FieldAddress = z.array(z.string()).min(1).max(8).superRefine((parts, ctx) => {
  for (const value of parts) try { pointerParts(value); } catch { ctx.addIssue({ code: 'custom', message: '字段路径必须使用合法 JSON Pointer' }); }
});
export interface InputField { address: string[]; label: string; kind: string; value: unknown; }
const token = (key: string) => key.replaceAll('~', '~0').replaceAll('/', '~1');

export function inspectInput(input: unknown, query = '', limit = 200): { fields: InputField[]; truncated: boolean; visited: number } {
  if (!Number.isInteger(limit) || limit < 1 || limit > 1000) throw Error('Invalid field page');
  const fields: InputField[] = [], needle = query.toLowerCase();
  let visited = 0, truncated = false;
  const walk = (value: unknown, address: string[], depth: number) => {
    if (visited >= 30000 || fields.length >= limit) { truncated = true; return; }
    visited++;
    if (depth > 24) { truncated = true; return; }
    const literal = exactNumberLiteral(value);
    if (literal === undefined && value && typeof value === 'object') {
      for (const [k, v] of Object.entries(value)) {
        if (['__proto__', 'constructor', 'prototype'].includes(k)) continue;
        walk(v, [...address.slice(0, -1), address.at(-1) + '/' + token(k)], depth + 1);
        if (fields.length >= limit || visited >= 30000) { truncated = true; break; }
      }
      return;
    }
    if (typeof value === 'string' && /^[\s]*[\[{]/.test(value) && value.length < 2 * 1024 * 1024 && address.length < 8) {
      try { const nested = parseExactJSON(value, false); if (nested && typeof nested === 'object') { walk(nested, [...address, ''], depth + 1); return; } } catch { /* A plain text field may begin with a brace. */ }
    }
    const label = address.join(' → JSON ');
    if (!needle || (label + ' ' + String(value)).toLowerCase().includes(needle)) fields.push({ address, label, kind: literal !== undefined ? 'int64' : value === null ? 'null' : typeof value, value });
  };
  walk(input, [''], 0);
  return { fields, truncated, visited };
}

export function readInputField(input: unknown, address: string[]) {
  FieldAddress.parse(address);
  let current = input;
  for (const [i, p] of address.entries()) {
    const selected = getField(current, p);
    if (!selected.exists) return selected;
    if (i === address.length - 1) return selected;
    if (typeof selected.value !== 'string') throw Error('指定字段不是嵌套 JSON 字符串');
    current = parseExactJSON(selected.value, false);
  }
  return { exists: false };
}

export function editInputField(input: unknown, address: string[], value: unknown, remove = false): unknown {
  FieldAddress.parse(address);
  const field = address[0]!;
  if (address.length > 1) {
    const selected = getField(input, field);
    if (!selected.exists || typeof selected.value !== 'string') throw Error('指定字段不是嵌套 JSON 字符串');
    const next = editInputField(parseExactJSON(selected.value, false), address.slice(1), value, remove);
    return patchValue(input, [{ op: 'replace', path: field, value: stringifyExactJSON(next) }]);
  }
  if (remove && !getField(input, field).exists) throw Error('要删除的字段不存在');
  return patchValue(input, [{ op: remove ? 'remove' : getField(input, field).exists ? 'replace' : 'add', path: field, ...(remove ? {} : { value }) }]);
}

const Choice = z.object({ label: z.string().min(1), value: z.unknown().optional(), remove: z.boolean().default(false) }).strict().superRefine((c, ctx) => {
  if (!c.remove && c.value === undefined) ctx.addIssue({ code: 'custom', message: '变体需要字段值；缺省测试请显式选择删除' });
});
export const VariantDesign = z.object({
  axes: z.array(z.object({ address: FieldAddress, choices: z.array(Choice).min(1).max(20), basis: z.string().min(1) }).strict()).min(1).max(12),
  mode: z.enum(['individual', 'combinations']).default('individual'),
  limit: z.number().int().min(1).max(200).default(40),
  constraints: z.array(z.object({ address: FieldAddress, operator: z.enum(['equals', 'exists', 'absent']), value: z.unknown().optional(), reason: z.string().min(1) }).strict().superRefine((constraint, ctx) => {
    if (constraint.operator === 'equals' && constraint.value === undefined) ctx.addIssue({ code: 'custom', path: ['value'], message: '等值约束必须显式提供 value；测试空值请填写 null' });
  })).max(40).default([]),
}).strict();

/** Produces data candidates only. No generated input or schema check is a business pass. */
export function generateInputVariants(input: unknown, raw: unknown) {
  const design = VariantDesign.parse(raw);
  if (new Set(design.axes.map(a => JSON.stringify(a.address))).size !== design.axes.length) throw Error('同一字段不能重复定义变化轴');
  for (const axis of design.axes) if (!readInputField(input, axis.address).exists) throw Error('变化轴必须来自当前输入中的实际字段：' + axis.address.join(' → JSON '));
  const total = design.mode === 'individual' ? design.axes.reduce((n, a) => n + a.choices.length, 0) : design.axes.reduce((n, a) => n * a.choices.length, 1);
  if (total > design.limit) throw Error(`本次将产生 ${total} 个变体，超过明确预算 ${design.limit}；请缩小组合范围或提高预算，不会静默抽样`);
  const combinations: { axis: number; choice: number }[][] = [];
  if (design.mode === 'individual') design.axes.forEach((a, axis) => a.choices.forEach((_, choice) => combinations.push([{ axis, choice }])));
  else {
    const build = (axis: number, parts: { axis: number; choice: number }[]) => {
      if (axis === design.axes.length) { combinations.push(parts); return; }
      design.axes[axis]!.choices.forEach((_, choice) => build(axis + 1, [...parts, { axis, choice }]));
    };
    build(0, []);
  }
  const variants: { title: string; body: unknown; hash: string; changes: unknown[] }[] = [], excluded: { title: string; reasons: string[] }[] = [];
  for (const parts of combinations) {
    let body = structuredClone(input);
    const names: string[] = [], changes: unknown[] = [];
    for (const { axis, choice } of parts) {
      const a = design.axes[axis]!, c = a.choices[choice]!;
      body = editInputField(body, a.address, c.value, c.remove);
      names.push(c.label); changes.push({ address: a.address, ...c, basis: a.basis });
    }
    const title = names.join(' · ');
    const reasons = design.constraints.filter(c => {
      const field = readInputField(body, c.address);
      return c.operator === 'exists' ? !field.exists : c.operator === 'absent' ? field.exists : !field.exists || digest(field.value) !== digest(c.value);
    }).map(c => c.reason);
    if (reasons.length) excluded.push({ title, reasons });
    else variants.push({ title, body, hash: digest(body), changes });
  }
  return { total, variants, excluded, acceptance: 'data-candidates-not-device-verified' as const };
}
