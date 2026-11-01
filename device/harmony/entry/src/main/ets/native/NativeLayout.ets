import { UINode } from '../protocol/Generated';
import { nativeEditable } from './NativeSemantics';

interface LayoutNode { attributes: Record<string, string>; children: Array<LayoutNode>; }
export interface LayoutIdentity { accessibilityId: string; windowId: string; hashcode: string; }
export interface LayoutCapture { tree: Array<UINode>; nodes: Array<UINode>; identities: Array<LayoutIdentity>; accessibilityCounts: Record<string, number>; }

function stringAttribute(attributes: Record<string, string>, name: string): string {
  const value = attributes[name];
  if (typeof value !== 'string') { throw new Error('native layout string attribute unavailable'); }
  return value;
}
function booleanAttribute(attributes: Record<string, string>, name: string): boolean {
  const value = stringAttribute(attributes, name);
  if (value !== 'true' && value !== 'false') { throw new Error('native layout boolean attribute invalid'); }
  return value === 'true';
}
function role(type: string): string | undefined {
  switch (type) {
    case 'Button': return 'button';
    case 'TextInput': case 'TextArea': case 'Search': return 'textbox';
    case 'Checkbox': return 'checkbox';
    case 'Radio': return 'radio';
    case 'Slider': return 'slider';
    case 'Progress': return 'progressbar';
    case 'Image': return 'img';
    case 'List': case 'Grid': return 'list';
    case 'ListItem': case 'GridItem': return 'listitem';
    default: return type.length > 0 ? 'generic' : undefined;
  }
}
export function sameLayoutIdentity(first: LayoutIdentity, second: LayoutIdentity): boolean {
  return first.accessibilityId === second.accessibilityId && first.windowId === second.windowId && first.hashcode === second.hashcode;
}

// UiTest's dump contains a synthetic display root followed by real window roots.
// Only those explicit window bundle names select the application. Parent/child
// edges and native identities come directly from UiTest, never rectangles or ids.
export function parseNativeLayout(text: string, app: string, sequence: string, width: number, height: number, globalAccessibility: boolean = false): LayoutCapture {
  const root = JSON.parse(text) as LayoutNode;
  if (!root || !Array.isArray(root.children) || root.children.length > 1000) { throw new Error('native layout window roots invalid'); }
  const result: LayoutCapture = { tree: [], nodes: [], identities: [], accessibilityCounts: {} };
  const allNodes: Array<LayoutNode> = [];
  for (const window of root.children) {
    if (globalAccessibility) { countAccessibilityIds(window, result.accessibilityCounts, allNodes, 0); }
    if (!window || !window.attributes || typeof window.attributes.bundleName !== 'string') { throw new Error('native layout window identity unavailable'); }
    if (window.attributes.bundleName !== app) { continue; }
    result.tree.push(materialize(window, app, sequence, width, height, 0, result));
  }
  if (result.tree.length === 0) { throw new Error('focused application missing from native layout'); }
  return result;
}

function materialize(source: LayoutNode, app: string, sequence: string, width: number, height: number, depth: number, result: LayoutCapture): UINode {
  if (!source || !source.attributes || !Array.isArray(source.children) || depth >= 100 || result.nodes.length >= 10000) { throw new Error('native layout hierarchy invalid or exceeds budget'); }
  const attributes = source.attributes;
  const rawId = stringAttribute(attributes, 'accessibilityId');
  const windowId = stringAttribute(attributes, 'hostWindowId');
  const hashcode = stringAttribute(attributes, 'hashcode');
  // Capture contains wide Web accessibility IDs as well as native int32 IDs.
  // Retain their exact decimal form; selector representability belongs to the
  // eventual UiTest lookup, not to the completeness of a read-only capture.
  if (!/^(0|[1-9][0-9]{0,19})$/.test(rawId) || rawId.length === 20 && rawId > '18446744073709551615' || !/^[0-9]+$/.test(windowId) || hashcode.length === 0) { throw new Error('native layout identity invalid'); }
  const rawBounds = stringAttribute(attributes, 'bounds').match(/^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$/);
  if (!rawBounds) { throw new Error('native layout bounds invalid'); }
  const bounds = [Number(rawBounds[1]), Number(rawBounds[2]), Number(rawBounds[3]), Number(rawBounds[4])];
  if (!bounds.every((value: number) => Number.isSafeInteger(value)) || bounds[2] < bounds[0] || bounds[3] < bounds[1]) { throw new Error('native layout bounds invalid'); }
  const type = stringAttribute(attributes, 'type');
  const editable = nativeEditable(type);
  const children: Array<UINode> = [];
  const node: UINode = {
    nodeId: sequence + ':' + String(result.nodes.length), id: stringAttribute(attributes, 'id'),
    text: stringAttribute(attributes, 'text'), class: type, package: app,
    bounds: [Math.max(0, Math.min(width, bounds[0])), Math.max(0, Math.min(height, bounds[1])), Math.max(0, Math.min(width, bounds[2])), Math.max(0, Math.min(height, bounds[3]))],
    enabled: booleanAttribute(attributes, 'enabled'), clickable: booleanAttribute(attributes, 'clickable'),
    visible: booleanAttribute(attributes, 'visible'), focused: booleanAttribute(attributes, 'focused'),
    selected: booleanAttribute(attributes, 'selected'),
    scrollable: attributes['scrollable'] === undefined ? undefined : booleanAttribute(attributes, 'scrollable'),
    label: stringAttribute(attributes, 'description'), hint: stringAttribute(attributes, 'hint'),
    role: role(type), editable: editable, children: children
  };
  if (editable) { node.inputProtection = 'unknown'; }
  if (booleanAttribute(attributes, 'checkable')) { node.checked = booleanAttribute(attributes, 'checked'); }
  result.nodes.push(node);
  result.identities.push({ accessibilityId: rawId, windowId: windowId, hashcode: hashcode });
  for (const child of source.children) { children.push(materialize(child, app, sequence, width, height, depth + 1, result)); }
  return node;
}

// Numeric AX selectors search every window. Keep the complete dump's collision
// count even though the public App tree intentionally contains only its App.
function countAccessibilityIds(node: LayoutNode, counts: Record<string, number>, visited: Array<LayoutNode>, depth: number): void {
  if (!node || !node.attributes || !Array.isArray(node.children) || depth >= 100 || visited.length >= 10000) {
    throw new Error('native layout global identity inventory invalid');
  }
  visited.push(node);
  const id = stringAttribute(node.attributes, 'accessibilityId');
  if (!/^(0|[1-9][0-9]{0,19})$/.test(id) || id.length === 20 && id > '18446744073709551615') { throw new Error('native layout global accessibility identity invalid'); }
  counts[id] = (counts[id] || 0) + 1;
  for (const child of node.children) { countAccessibilityIds(child, counts, visited, depth + 1); }
}
