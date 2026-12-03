export interface ObservedNode {
  id?: string;
  text?: string;
  testTag?: string;
  testID?: string;
  accessibilityId?: string;
  accessibilityIdentifier?: string;
  bounds?: number[];
  frame?: unknown;
  rect?: unknown;
  children?: ObservedNode[];
  [key: string]: unknown;
}

export function observedNodes(tree: unknown): ObservedNode[] {
  const roots = Array.isArray(tree) ? tree : tree && typeof tree === "object" ? [tree] : [];
  const result: ObservedNode[] = [];
  function visit(value: unknown) {
    if (!value || typeof value !== "object") return;
    const node = value as ObservedNode;
    if (
      typeof node.id === "string" ||
      typeof node.text === "string" ||
      typeof node.testTag === "string" ||
      typeof node.testID === "string" ||
      typeof node.accessibilityId === "string" ||
      typeof node.accessibilityIdentifier === "string" ||
      Array.isArray(node.bounds) ||
      node.frame !== undefined ||
      node.rect !== undefined
    ) result.push(node);
    if (Array.isArray(node.children)) node.children.forEach(visit);
  }
  roots.forEach(visit);
  return result;
}

export function nodeLabel(node: ObservedNode) {
  return node.testTag || node.testID || node.accessibilityId || node.accessibilityIdentifier || node.id || node.text || "";
}

export function selectorForNode(node: ObservedNode) {
  const selector: Record<string, string> = {};
  if (node.testTag) selector.testTag = node.testTag;
  else if (node.testID) selector.testTag = node.testID;
  else if (node.accessibilityId) selector.accessibilityId = node.accessibilityId;
  else if (node.accessibilityIdentifier) selector.accessibilityId = node.accessibilityIdentifier;
  else if (node.id) selector.id = node.id;
  if (node.text && Object.keys(selector).length === 0) selector.text = node.text;
  return Object.keys(selector).length ? selector : null;
}

export function selectorJSON(node: ObservedNode) {
  const selector = selectorForNode(node);
  return selector ? JSON.stringify(selector) : null;
}

export function boundsOf(node: ObservedNode): [number, number, number, number] | null {
  const raw = node.bounds ?? node.frame ?? node.rect;
  if (Array.isArray(raw) && raw.length === 4) {
    const [left, top, right, bottom] = raw;
    if (![left, top, right, bottom].every(value => typeof value === "number" && Number.isFinite(value))) return null;
    if (right <= left || bottom <= top) return null;
    return [left, top, right, bottom];
  }
  if (!raw || typeof raw !== "object") return null;
  const frame = raw as Record<string, unknown>;
  const left = frame.left ?? frame.x;
  const top = frame.top ?? frame.y;
  const right = frame.right ?? (typeof left === "number" && typeof frame.width === "number" ? left + frame.width : undefined);
  const bottom = frame.bottom ?? (typeof top === "number" && typeof frame.height === "number" ? top + frame.height : undefined);
  if (![left, top, right, bottom].every(value => typeof value === "number" && Number.isFinite(value))) return null;
  if ((right as number) <= (left as number) || (bottom as number) <= (top as number)) return null;
  return [left as number, top as number, right as number, bottom as number];
}
