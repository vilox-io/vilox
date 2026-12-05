export interface ObservedNode {
  id?: string;
  text?: string;
  bounds?: number[];
  children?: ObservedNode[];
  unavailableFields?: string[];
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
      Array.isArray(node.bounds) ||
      Array.isArray(node.children)
    ) result.push(node);
    if (Array.isArray(node.children)) node.children.forEach(visit);
  }
  roots.forEach(visit);
  return result;
}

export function nodeLabel(node: ObservedNode) {
  return node.id || node.text || "";
}

export function selectorForNode(node: ObservedNode) {
  const selector: Record<string, string> = {};
  if (node.id && !node.unavailableFields?.includes("id")) selector.id = node.id;
  if (node.text && Object.keys(selector).length === 0) selector.text = node.text;
  return Object.keys(selector).length ? selector : null;
}

export function selectorJSON(node: ObservedNode) {
  const selector = selectorForNode(node);
  return selector ? JSON.stringify(selector) : null;
}

export function boundsOf(node: ObservedNode): [number, number, number, number] | null {
  const bounds = node.bounds;
  if (!Array.isArray(bounds) || bounds.length !== 4) return null;
  const [left, top, right, bottom] = bounds;
  if (![left, top, right, bottom].every(value => typeof value === "number" && Number.isFinite(value))) return null;
  if (right <= left || bottom <= top) return null;
  return [left, top, right, bottom];
}
