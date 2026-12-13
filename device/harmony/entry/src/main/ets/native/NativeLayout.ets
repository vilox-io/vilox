import { UINode } from '../protocol/Generated';
import { nativeEditable } from './NativeSemantics';
import { LayoutBasis, NativeLayoutRead, NativePoint } from './UiTestBackend';

interface LayoutNode { attributes: Record<string, string>; children: Array<LayoutNode>; }
export interface LayoutIdentity { accessibilityId: string; windowId: string; hashcode: string; }
export interface LayoutCapture { tree: Array<UINode>; nodes: Array<UINode>; identities: Array<LayoutIdentity>; accessibilityCounts: Record<string, number>; clipboardPoint?: NativePoint; occlusion: OcclusionCapture; }
export interface LayoutSnapshot extends LayoutCapture { basis: LayoutBasis; }

export interface OcclusionNode {
  bounds: Array<number>;
  windowId: string;
  accessibilityId: string;
  hashcode: string;
  hierarchy: string;
  hitTest?: string;
  zIndex?: number;
  visible?: boolean;
}

export interface OcclusionWindow {
  owner: string;
  windowId: string;
  focused: boolean;
  root: OcclusionNode;
  nodes: Array<OcclusionNode>;
}

export interface OcclusionCapture {
  windows: Array<OcclusionWindow>;
}

// Internal hit geometry for one tap point. The pipeline mirrors UiTest's own
// isReachable facts as closely as the public dump permits: ancestors of a
// covering node never occlude their own subtree; siblings drawn after the
// target's chain at the same nesting level do. The public dump does not
// expose the window manager's layer order, so overlapping foreign content is
// not classified as either clear or occluded. Missing window order or
// incomplete hit evidence stays a conservative unknown verdict: the caller
// falls back to the SDK component binding.
export interface OcclusionAnalysis {
  kind: 'clear' | 'occluded' | 'unknown';
  basis: string;
  blockerWindowId?: string;
  blockerOwner?: string;
  blockerType?: string;
}

const emptyOcclusion: OcclusionCapture = { windows: [] };

function stringAttribute(attributes: Record<string, string>, name: string): string {
  const value = attributes[name];
  if (typeof value !== 'string') { throw new Error('native layout string attribute unavailable'); }
  return value;
}
function optionalStringAttribute(attributes: Record<string, string>, name: string): string {
  // Foreign overlay windows may omit attributes the application inventory
  // requires. Occlusion evidence degrades to a conservative verdict instead
  // of invalidating the owning read.
  const value = attributes[name];
  return typeof value === 'string' ? value : '';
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

export function parseNativeLayoutRead(read: NativeLayoutRead, app: string, sequence: string, width: number, height: number,
  globalAccessibility: boolean, fields?: Array<string>, clipboardText?: string): LayoutSnapshot {
  const capture = parseNativeLayout(read.text, app, sequence, width, height, globalAccessibility, fields, clipboardText);
  return { tree: capture.tree, nodes: capture.nodes, identities: capture.identities,
    accessibilityCounts: capture.accessibilityCounts, basis: read.basis, clipboardPoint: capture.clipboardPoint,
    occlusion: capture.occlusion };
}

// A display dump can serialize while the target application window is still
// entering or leaving it. That torn frame is evidence of a screen transition,
// never of a corrupted read. Layout corruption is malformed JSON, a missing
// window identity, or invalid attribute values — those stay final failures.
export function layoutReadIsTransient(error: Object): boolean {
  return error instanceof Error && error.message === 'focused application missing from native layout';
}

// Keep the inventory's actual hierarchy/order. Only merged visibility can
// answer a portable visible predicate; a missing screen identity stays unknown.
export function editorSelectorTree(editor: LayoutCapture, screen: LayoutCapture): Array<UINode> {
  const key = (identity: LayoutIdentity): string => JSON.stringify([identity.windowId, identity.hashcode, identity.accessibilityId]);
  const visible: Map<string, Array<UINode>> = new Map();
  screen.nodes.forEach((node: UINode, index: number): void => {
    const ref = key(screen.identities[index]);
    const matches = visible.get(ref);
    if (matches === undefined) { visible.set(ref, [node]); } else { matches.push(node); }
  });
  const identities: Map<string, LayoutIdentity> = new Map();
  editor.nodes.forEach((node: UINode, index: number): void => { identities.set(node.nodeId, editor.identities[index]); });
  const tree = JSON.parse(JSON.stringify(editor.tree)) as Array<UINode>;
  const visit = (node: UINode): void => {
    const matches = visible.get(key(identities.get(node.nodeId)!));
    node.visible = matches?.length === 1 && !matches[0].unavailableFields?.includes('visible') ? matches[0].visible : undefined;
    (node.children || []).forEach(visit);
  };
  tree.forEach(visit);
  return tree;
}

// UiTest's dump contains a synthetic display root followed by real window roots.
// Only those explicit window bundle names select the application. Parent/child
// edges and native identities come directly from UiTest, never rectangles or ids.
export function parseNativeLayout(text: string, app: string, sequence: string, width: number, height: number, globalAccessibility: boolean = false,
  fields?: Array<string>, clipboardText?: string): LayoutCapture {
  const root = JSON.parse(text) as LayoutNode;
  if (!root || !Array.isArray(root.children) || root.children.length > 1000) { throw new Error('native layout window roots invalid'); }
  const result: LayoutCapture = { tree: [], nodes: [], identities: [], accessibilityCounts: {}, occlusion: emptyOcclusion };
  const allNodes: Array<LayoutNode> = [];
  const windows: Array<OcclusionWindow> = [];
  for (const window of root.children) {
    if (globalAccessibility) { countAccessibilityIds(window, result.accessibilityCounts, allNodes, 0); }
    if (!window || !window.attributes || typeof window.attributes.bundleName !== 'string') { throw new Error('native layout window identity unavailable'); }
    windows.push(occlusionWindow(window));
    if (window.attributes.bundleName !== app) { continue; }
    result.tree.push(materialize(window, app, sequence, width, height, 0, result, fields));
  }
  result.occlusion = { windows: windows };
  if (clipboardText !== undefined) {
    const keyboardWindows = root.children.filter((window: LayoutNode): boolean =>
      window.attributes.bundleName === 'com.huawei.hmos.inputmethod');
    if (keyboardWindows.length === 1) {
      result.clipboardPoint = findClipboardPoint(keyboardWindows[0], clipboardText, width, height);
    }
  }
  if (result.tree.length === 0) { throw new Error('focused application missing from native layout'); }
  return result;
}

function occlusionWindow(window: LayoutNode): OcclusionWindow {
  const nodes: Array<OcclusionNode> = [];
  const rootAttributes = window.attributes;
  const owner = stringAttribute(rootAttributes, 'bundleName');
  const windowId = optionalStringAttribute(rootAttributes, 'hostWindowId');
  const root = occlusionNode(window);
  const visit = (node: LayoutNode, depth: number): void => {
    if (!node || !node.attributes || !Array.isArray(node.children) || depth >= 100 || nodes.length >= 10000) {
      throw new Error('native layout occlusion hierarchy invalid');
    }
    nodes.push(occlusionNode(node));
    node.children.forEach((child: LayoutNode): void => visit(child, depth + 1));
  };
  visit(window, 0);
  return { owner: owner, windowId: windowId, focused: rootAttributes.focused === 'true', root: root, nodes: nodes };
}

function occlusionNode(node: LayoutNode): OcclusionNode {
  const attributes = node.attributes;
  const zIndexText = optionalStringAttribute(attributes, 'zIndex');
  const zIndex = zIndexText === '' ? 0 : Number(zIndexText);
  const visible = optionalStringAttribute(attributes, 'visible');
  const hitTest = optionalStringAttribute(attributes, 'hitTestBehavior');
  const result: OcclusionNode = {
    bounds: layoutBounds(attributes),
    windowId: optionalStringAttribute(attributes, 'hostWindowId'),
    accessibilityId: optionalStringAttribute(attributes, 'accessibilityId'),
    hashcode: optionalStringAttribute(attributes, 'hashcode'),
    hierarchy: optionalStringAttribute(attributes, 'hierarchy')
  };
  if (hitTest !== '') { result.hitTest = hitTest; }
  if (visible === 'true') { result.visible = true; }
  if (visible === 'false') { result.visible = false; }
  if (zIndexText !== '' && Number.isSafeInteger(zIndex)) { result.zIndex = zIndex; }
  return result;
}

function pointInside(bounds: Array<number>, point: Array<number>): boolean {
  return point[0] >= bounds[0] && point[0] <= bounds[2] && point[1] >= bounds[1] && point[1] <= bounds[3];
}

function hitPassthrough(hitTest: string): boolean {
  return hitTest === 'HitTestMode.Transparent' || hitTest === 'HitTestMode.None' || hitTest === 'HitTestMode.BLOCK_DESCENDANTS';
}

function hierarchyIsAncestor(ancestor: string, descendant: string): boolean {
  return ancestor.length < descendant.length && descendant.startsWith(ancestor) && descendant.charAt(ancestor.length) === ',';
}

function kinRelation(other: OcclusionNode, target: OcclusionNode): 'none' | 'other_ancestor' | 'target_ancestor' | 'unknown' {
  if (other.hierarchy === '' || target.hierarchy === '') { return 'unknown'; }
  if (hierarchyIsAncestor(other.hierarchy, target.hierarchy)) { return 'other_ancestor'; }
  if (hierarchyIsAncestor(target.hierarchy, other.hierarchy)) { return 'target_ancestor'; }
  return 'none';
}

function kinOccludes(other: OcclusionNode, target: OcclusionNode, point: Array<number>): boolean {
  if (!pointInside(other.bounds, point) || other.hitTest === undefined) { return false; }
  const relation = kinRelation(other, target);
  if (relation !== 'other_ancestor' && relation !== 'target_ancestor') { return false; }
  if (other.hitTest === 'HitTestMode.Block') { return true; }
  if (other.hitTest === 'HitTestMode.BLOCK_HIERARCHY') { return relation === 'target_ancestor'; }
  if (other.hitTest === 'HitTestMode.BLOCK_DESCENDANTS') { return relation === 'other_ancestor'; }
  return false;
}

function sameWindowOccludes(other: OcclusionNode, target: OcclusionNode, targetOrder: number, otherOrder: number, point: Array<number>): boolean {
  if (!pointInside(other.bounds, point) || other.hitTest === undefined || hitPassthrough(other.hitTest)) { return false; }
  if (other.zIndex === undefined || target.zIndex === undefined) { return false; }
  if (other.zIndex < target.zIndex) { return false; }
  if (other.zIndex === target.zIndex && otherOrder < targetOrder) { return false; }
  return true;
}

// The public dump has hierarchy, hit-test behavior, zIndex, bounds, visibility,
// owner and hostWindowId. It does not expose the window manager's numeric
// layer. The serialized dump order is not documented as hit-test z-order.
// Any overlapping foreign hit-enabled content therefore makes the point
// unknown; only a complete absence of foreign cover is clear evidence.
export function analyzeOcclusion(capture: LayoutCapture, identity: LayoutIdentity, point: Array<number>): OcclusionAnalysis {
  const windows = capture.occlusion.windows;
  if (windows.length === 0) {
    return { kind: 'unknown', basis: 'window_inventory_unavailable' };
  }
  let targetWindowIndex = -1;
  let targetIndex = -1;
  let targetNode: OcclusionNode | undefined;
  for (let windowIndex = 0; windowIndex < windows.length; windowIndex++) {
    const nodes = windows[windowIndex].nodes;
    for (let index = 0; index < nodes.length; index++) {
      const node = nodes[index];
      if (node.windowId === identity.windowId && node.accessibilityId === identity.accessibilityId && node.hashcode === identity.hashcode) {
        targetWindowIndex = windowIndex;
        targetIndex = index;
        targetNode = node;
        break;
      }
    }
    if (targetNode !== undefined) { break; }
  }
  if (targetNode === undefined || targetWindowIndex < 0 || targetIndex < 0) {
    return { kind: 'unknown', basis: 'target_hit_geometry_unavailable' };
  }
  const targetWindow = windows[targetWindowIndex];
  if (targetNode.visible !== true || targetNode.hitTest === undefined) {
    return { kind: 'unknown', basis: 'target_hit_geometry_incomplete', blockerWindowId: targetNode.windowId, blockerOwner: targetWindow.owner, blockerType: 'target' };
  }
  if (targetNode.hitTest === 'HitTestMode.None' || targetNode.hitTest === 'HitTestMode.BLOCK_DESCENDANTS' ||
      targetNode.bounds[2] <= targetNode.bounds[0] || targetNode.bounds[3] <= targetNode.bounds[1]) {
    return { kind: 'occluded', basis: 'target_not_hit_testable', blockerWindowId: targetNode.windowId, blockerOwner: targetWindow.owner, blockerType: 'target' };
  }
  for (let index = 0; index < targetWindow.nodes.length; index++) {
    if (index === targetIndex) { continue; }
    const other = targetWindow.nodes[index];
    if (!pointInside(other.bounds, point)) { continue; }
    if (other.visible === false) { continue; }
    if (other.visible === undefined || other.hitTest === undefined) {
      return { kind: 'unknown', basis: 'same_window_hit_geometry_incomplete', blockerWindowId: other.windowId, blockerOwner: targetWindow.owner, blockerType: 'node' };
    }
    const relation = kinRelation(other, targetNode);
    if (relation === 'unknown') {
      return { kind: 'unknown', basis: 'same_window_hit_geometry_incomplete', blockerWindowId: other.windowId, blockerOwner: targetWindow.owner, blockerType: 'node' };
    }
    if (kinOccludes(other, targetNode, point)) {
      return { kind: 'occluded', basis: 'same_window_node', blockerWindowId: other.windowId, blockerOwner: targetWindow.owner, blockerType: 'node' };
    }
    if (relation === 'none' && !hitPassthrough(other.hitTest) && (other.zIndex === undefined || targetNode.zIndex === undefined)) {
      return { kind: 'unknown', basis: 'same_window_hit_geometry_incomplete', blockerWindowId: other.windowId, blockerOwner: targetWindow.owner, blockerType: 'node' };
    }
    if (relation === 'none' && sameWindowOccludes(other, targetNode, targetIndex, index, point)) {
      return { kind: 'occluded', basis: 'same_window_node', blockerWindowId: other.windowId, blockerOwner: targetWindow.owner, blockerType: 'node' };
    }
  }
  for (let windowIndex = 0; windowIndex < windows.length; windowIndex++) {
    if (windowIndex === targetWindowIndex) { continue; }
    const candidate = windows[windowIndex];
    let covers = false;
    let incomplete = false;
    for (const other of candidate.nodes) {
      if (!pointInside(other.bounds, point)) { continue; }
      if (other.visible === false) { continue; }
      if (other.visible === undefined || other.hitTest === undefined) { incomplete = true; continue; }
      if (!hitPassthrough(other.hitTest)) { covers = true; break; }
    }
    if (!covers && !incomplete) { continue; }
    return { kind: 'unknown', basis: covers ? 'foreign_window_order_unproven' : 'foreign_window_hit_geometry_incomplete',
      blockerWindowId: candidate.windowId, blockerOwner: candidate.owner, blockerType: 'window' };
  }
  return { kind: 'clear', basis: 'hit_geometry_clear' };
}

function findClipboardPoint(window: LayoutNode, text: string, width: number, height: number): NativePoint | undefined {
  const points: Array<NativePoint> = [];
  const visit = (node: LayoutNode, viewport?: Array<number>): void => {
    const attributes = node.attributes;
    const isClipboardRow = attributes.type === 'Row' &&
      node.children.some((child: LayoutNode): boolean => child.attributes.id === 'clipboardSimpleLeftIcon' && child.attributes.visible === 'true') &&
      node.children.some((child: LayoutNode): boolean => child.attributes.id === 'clipboardSimpleCloseIcon' && child.attributes.visible === 'true');
    if (viewport !== undefined || isClipboardRow) {
      const bounds = layoutBounds(attributes);
      const clip = viewport ?? [0, 0, width, height];
      const left = Math.max(bounds[0], clip[0]); const top = Math.max(bounds[1], clip[1]);
      const right = Math.min(bounds[2], clip[2]); const bottom = Math.min(bounds[3], clip[3]);
      if (right <= left || bottom <= top) { return; }
      viewport = [left, top, right, bottom];
      if (attributes.type === 'Text' && attributes.text === text &&
          attributes.visible === 'true' && attributes.enabled === 'true' && attributes.clickable === 'true') {
        points.push({ x: Math.floor((left + right) / 2), y: Math.floor((top + bottom) / 2) });
      }
    }
    node.children.forEach((child: LayoutNode): void => visit(child, viewport));
  };
  visit(window);
  return points.length === 1 ? points[0] : undefined;
}

function layoutBounds(attributes: Record<string, string>): Array<number> {
  const rawBounds = stringAttribute(attributes, 'bounds').match(/^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$/);
  if (!rawBounds) { throw new Error('native layout bounds invalid'); }
  const bounds = [Number(rawBounds[1]), Number(rawBounds[2]), Number(rawBounds[3]), Number(rawBounds[4])];
  if (!bounds.every((value: number) => Number.isSafeInteger(value)) || bounds[2] < bounds[0] || bounds[3] < bounds[1]) { throw new Error('native layout bounds invalid'); }
  return bounds;
}

function materialize(source: LayoutNode, app: string, sequence: string, width: number, height: number, depth: number, result: LayoutCapture,
  fields: Array<string> | undefined): UINode {
  if (!source || !source.attributes || !Array.isArray(source.children) || depth >= 100 || result.nodes.length >= 10000) { throw new Error('native layout hierarchy invalid or exceeds budget'); }
  const attributes = source.attributes;
  const rawId = stringAttribute(attributes, 'accessibilityId');
  const windowId = stringAttribute(attributes, 'hostWindowId');
  const hashcode = stringAttribute(attributes, 'hashcode');
  // Capture contains wide Web accessibility IDs as well as native int32 IDs.
  // Retain their exact decimal form; selector representability belongs to the
  // eventual UiTest lookup, not to the completeness of a read-only capture.
  if (!/^(0|[1-9][0-9]{0,19})$/.test(rawId) || rawId.length === 20 && rawId > '18446744073709551615' || !/^[0-9]+$/.test(windowId) || hashcode.length === 0) { throw new Error('native layout identity invalid'); }
  const bounds = layoutBounds(attributes);
  const requested = (field: string): boolean => fields === undefined || fields.includes(field);
  const type = requested('class') || requested('role') || requested('editable') || requested('inputProtection') ? stringAttribute(attributes, 'type') : undefined;
  const editable = type === undefined ? undefined : nativeEditable(type);
  const children: Array<UINode> = [];
  const node: UINode = {
    // These four fields and actual child edges are required by UINode. Other
    // properties are projected only when the reader requested them; a missing
    // unrelated SDK attribute cannot invalidate a scalar text/ID read.
    nodeId: sequence + ':' + String(result.nodes.length),
    text: stringAttribute(attributes, 'text'),
    bounds: [Math.max(0, Math.min(width, bounds[0])), Math.max(0, Math.min(height, bounds[1])), Math.max(0, Math.min(width, bounds[2])), Math.max(0, Math.min(height, bounds[3]))],
    enabled: booleanAttribute(attributes, 'enabled'), children: children
  };
  if (requested('id')) { node.id = stringAttribute(attributes, 'id'); }
  if (requested('class')) { node.class = type; }
  if (requested('package')) { node.package = app; }
  if (requested('clickable')) { node.clickable = booleanAttribute(attributes, 'clickable'); }
  // Candidate validation consumes node visibility for keyboardVisible reads,
  // even when visible is absent from the scalar field projection.
  if (requested('visible') || requested('keyboardVisible')) { node.visible = booleanAttribute(attributes, 'visible'); }
  if (requested('focused')) { node.focused = booleanAttribute(attributes, 'focused'); }
  if (requested('selected')) { node.selected = booleanAttribute(attributes, 'selected'); }
  if (requested('scrollable') && attributes['scrollable'] !== undefined) { node.scrollable = booleanAttribute(attributes, 'scrollable'); }
  if (requested('label')) { node.label = stringAttribute(attributes, 'description'); }
  if (requested('hint')) { node.hint = stringAttribute(attributes, 'hint'); }
  if (requested('role')) { node.role = role(type!); }
  if (requested('editable')) { node.editable = editable; }
  if (requested('inputProtection') && editable) { node.inputProtection = 'unknown'; }
  if (requested('checked') && booleanAttribute(attributes, 'checkable')) { node.checked = booleanAttribute(attributes, 'checked'); }
  // These optional wire fields decode into scalar Go members. Preserve their
  // omitted status explicitly so projection never invents empty IDs or false
  // clickability at the selector/property consumer.
  const unavailable = ['id', 'class', 'package', 'clickable'].filter((field: string): boolean => !requested(field));
  if (unavailable.length > 0) { node.unavailableFields = unavailable; }
  result.nodes.push(node);
  result.identities.push({ accessibilityId: rawId, windowId: windowId, hashcode: hashcode });
  for (const child of source.children) { children.push(materialize(child, app, sequence, width, height, depth + 1, result, fields)); }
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
