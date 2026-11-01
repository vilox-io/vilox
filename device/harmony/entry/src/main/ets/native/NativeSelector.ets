import { Selector, TextMatch, UINode } from '../protocol/Generated';

export class NativeSelectorUnavailable extends Error {
  constructor() { super('selector requires an unavailable native fact'); }
}
interface Expression {
  kind?: string; locators?: Array<Selector>; locator?: Selector; ancestor?: Selector; index?: number;
  has?: Selector; hasNot?: Selector; hasText?: TextMatch; hasNotText?: TextMatch;
}
interface Matcher { mode: string; value?: string; pattern?: string; flags?: string; }
enum Truth { No, Unknown, Yes }
function and(first: Truth, second: Truth): Truth {
  return first === Truth.No || second === Truth.No ? Truth.No : first === Truth.Unknown || second === Truth.Unknown ? Truth.Unknown : Truth.Yes;
}
function or(first: Truth, second: Truth): Truth {
  return first === Truth.Yes || second === Truth.Yes ? Truth.Yes : first === Truth.Unknown || second === Truth.Unknown ? Truth.Unknown : Truth.No;
}
function not(value: Truth): Truth { return value === Truth.Unknown ? value : value === Truth.Yes ? Truth.No : Truth.Yes; }
function nativeRegex(pattern: string, flags: string): RegExp {
  // RE2 is linear-time; Ark's RegExp is a backtracking engine. This backend
  // accepts a linear subset, never executes nested quantifiers or
  // alternation as an allegedly equivalent portable selector.
  // JS multiline anchors include CR and Unicode line separators; RE2 only
  // treats LF as a line break. Reject m rather than match another component.
  if (flags.includes('m')) { throw new NativeSelectorUnavailable(); }
  let translated = ''; let characterClass = false; let quantifiers = 0;
  for (let offset = 0; offset < pattern.length; offset++) {
    const char = pattern[offset];
    if (char === '\\') {
      const escaped = pattern[++offset];
      if (escaped === undefined || /[AzpPCQEbBwW0-9cu]/.test(escaped)) { throw new NativeSelectorUnavailable(); }
      if (escaped === 's') { translated += characterClass ? '\\t\\n\\f\\r ' : '[\\t\\n\\f\\r ]'; }
      else if (escaped === 'S') {
        if (characterClass) { throw new NativeSelectorUnavailable(); }
        translated += '[^\\t\\n\\f\\r ]';
      } else if (escaped === 'a') { translated += '\\x07'; }
      else { translated += '\\' + escaped; }
      continue;
    }
    if (char === '[') { if (characterClass) { throw new NativeSelectorUnavailable(); } characterClass = true; }
    else if (char === ']') { characterClass = false; }
    else if (!characterClass) {
      if ('()|{}'.includes(char)) { throw new NativeSelectorUnavailable(); }
      if ('*+?'.includes(char) && ++quantifiers > 1) { throw new NativeSelectorUnavailable(); }
      if (char === '.') { translated += flags.includes('s') ? '[\\s\\S]' : '[^\\n]'; continue; }
      // RE2's default $ is absolute end-of-text, unlike JS's final-newline
      // exception. The generated lookahead has no user-controlled repetition.
      if (char === '$') { translated += '$(?![\\s\\S])'; continue; }
    }
    translated += char;
  }
  if (quantifiers > 0 && !pattern.startsWith('^')) { throw new NativeSelectorUnavailable(); }
  try { return new RegExp(translated, flags + 'u'); }
  catch (error) { throw new NativeSelectorUnavailable(); }
}
function fact(node: UINode, field: string): Object | undefined {
  if (node.unavailableFields?.includes(field)) { return undefined; }
  switch (field) {
    case 'id': return node.id; case 'nodeId': return node.nodeId; case 'class': return node.class;
    case 'package': return node.package; case 'role': return node.role; case 'text': return node.text;
    case 'label': return node.label; case 'placeholder': return node.placeholder; case 'hint': return node.hint;
    case 'enabled': return node.enabled; case 'visible': return node.visible; case 'clickable': return node.clickable;
    case 'checked': return node.checked; case 'focused': return node.focused; case 'scrollable': return node.scrollable;
    case 'selected': return node.selected; case 'editable': return node.editable;
    default: throw new Error('unsupported selector field');
  }
}

// Mirrors the portable IR's three-valued set semantics: unknown facts cannot
// become absence, including through hasNot, or, or nth. Hierarchy and order are
// supplied by the actual UiTest dump, never inferred from bounds.
export function resolveNativeSelector(tree: Array<UINode>, selector: Selector, current: () => void): Array<UINode> {
  const nodes: Array<UINode> = []; const parents: Array<number> = [];
  const flatten = (children: Array<UINode>, parent: number): void => {
    for (const node of children) {
      current(); const index = nodes.length; nodes.push(node); parents.push(parent);
      flatten(node.children || [], index);
    }
  };
  flatten(tree, -1);
  const regexes: Map<string, RegExp> = new Map();
  const prepareText = (raw: TextMatch): void => {
    if (typeof raw === 'string') { return; }
    const matcher = raw as Matcher;
    if (matcher.mode === 'regex') {
      const flags = matcher.flags || ''; const pattern = matcher.pattern!;
      regexes.set(flags + ':' + pattern, nativeRegex(pattern, flags));
    }
  };
  const prepare = (raw: Selector): void => {
    current(); const expression = raw as Expression;
    if (expression.kind === undefined) {
      const predicates = raw as Record<string, Object>;
      for (const field of Object.keys(predicates)) {
        if (field === 'nodeId') { throw new NativeSelectorUnavailable(); }
        if (['text', 'label', 'placeholder', 'hint'].includes(field)) { prepareText(predicates[field] as TextMatch); }
      }
    } else {
      for (const child of expression.locators || []) { prepare(child); }
      for (const child of [expression.locator, expression.ancestor, expression.has, expression.hasNot]) { if (child !== undefined) { prepare(child); } }
      if (expression.hasText !== undefined) { prepareText(expression.hasText); }
      if (expression.hasNotText !== undefined) { prepareText(expression.hasNotText); }
    }
  };
  prepare(selector);
  const matchText = (text: string, raw: TextMatch, contains: boolean = false): Truth => {
    let matched: boolean;
    if (typeof raw === 'string') { matched = contains ? text.includes(raw) : text === raw; }
    else {
      const matcher = raw as Matcher;
      if (matcher.mode === 'contains') { matched = text.includes(matcher.value!); }
      else if (matcher.mode === 'regex') {
        const pattern = matcher.pattern!; const flags = matcher.flags || '';
        const key = flags + ':' + pattern;
        matched = regexes.get(key)!.test(text);
      } else { throw new Error('unsupported text matcher'); }
    }
    return matched ? Truth.Yes : Truth.No;
  };
  const descendants = (index: number, domain: Array<number>): Array<number> => domain.filter((candidate: number): boolean => {
    for (let parent = parents[candidate]; parent >= 0; parent = parents[parent]) { current(); if (parent === index) { return true; } }
    return false;
  });
  const evaluate = (raw: Selector, domain: Array<number>): Array<Truth> => {
    current(); const expression = raw as Expression;
    let values = nodes.map(() => Truth.No);
    switch (expression.kind) {
      case undefined: {
        const predicates = raw as Record<string, Object>;
        for (const index of domain) {
          let value = Truth.Yes;
          for (const field of Object.keys(predicates).sort()) {
            current(); const actual = fact(nodes[index], field); const expected = predicates[field];
            const matched = actual === undefined ? Truth.Unknown : typeof expected === 'boolean' ?
              (actual === expected ? Truth.Yes : Truth.No) : matchText(actual as string, expected as TextMatch);
            value = and(value, matched); if (value === Truth.No) { break; }
          }
          values[index] = value;
        }
        return values;
      }
      case 'and': case 'or':
        for (const index of domain) { values[index] = expression.kind === 'and' ? Truth.Yes : Truth.No; }
        for (const child of expression.locators!) {
          const selected = evaluate(child, domain);
          for (const index of domain) { values[index] = expression.kind === 'and' ? and(values[index], selected[index]) : or(values[index], selected[index]); }
        }
        return values;
      case 'nth': {
        const selected = evaluate(expression.locator!, domain);
        if (domain.some((index: number): boolean => selected[index] === Truth.Unknown)) {
          for (const index of domain) { values[index] = selected[index] === Truth.No ? Truth.No : Truth.Unknown; }
          return values;
        }
        const matches = domain.filter((index: number): boolean => selected[index] === Truth.Yes);
        const offset = expression.index! < 0 ? matches.length + expression.index! : expression.index!;
        if (offset >= 0 && offset < matches.length) { values[matches[offset]] = Truth.Yes; }
        return values;
      }
      case 'descendant': {
        const ancestors = evaluate(expression.ancestor!, domain); const selected = evaluate(expression.locator!, domain);
        for (const index of domain) {
          let ancestor = Truth.No;
          for (let parent = parents[index]; parent >= 0; parent = parents[parent]) { current(); ancestor = or(ancestor, ancestors[parent]); }
          values[index] = and(selected[index], ancestor);
        }
        return values;
      }
      case 'filter': {
        values = evaluate(expression.locator!, domain);
        for (const index of domain) {
          if (values[index] === Truth.No) { continue; }
          const children = descendants(index, domain);
          for (const negative of [false, true]) {
            const relation = negative ? expression.hasNot : expression.has;
            if (relation === undefined) { continue; }
            const selected = evaluate(relation, children); let exists = Truth.No;
            for (const child of children) { exists = or(exists, selected[child]); }
            values[index] = and(values[index], negative ? not(exists) : exists);
          }
          if (expression.hasText !== undefined || expression.hasNotText !== undefined) {
            let textKnown = Truth.Yes; const parts: Array<string> = [];
            for (const child of [index].concat(children)) {
              const text = fact(nodes[child], 'text');
              if (text === undefined) { textKnown = Truth.Unknown; } else { parts.push(text as string); }
            }
            if (textKnown === Truth.Yes) {
              const text = parts.join(' ');
              if (expression.hasText !== undefined) { textKnown = and(textKnown, matchText(text, expression.hasText, true)); }
              if (expression.hasNotText !== undefined) { textKnown = and(textKnown, not(matchText(text, expression.hasNotText, true))); }
            }
            values[index] = and(values[index], textKnown);
          }
        }
        return values;
      }
      default: throw new Error('unsupported selector expression');
    }
  };
  const values = evaluate(selector, nodes.map((_: UINode, index: number): number => index));
  if (values.includes(Truth.Unknown)) { throw new NativeSelectorUnavailable(); }
  return nodes.filter((_: UINode, index: number): boolean => values[index] === Truth.Yes);
}
