import type { UINode } from "./generated/protocol";

export type PortableSelector = { id?: string; text?: string };

export function nativeNodes(nodes: UINode[]): UINode[] {
  return nodes.flatMap((node) => [node, ...nativeNodes(node.children ?? [])]);
}

export function uniqueNativeTarget(nodes: UINode[], selector: PortableSelector): UINode | null {
  const predicates = Object.entries(selector);
  if (!predicates.length || !predicates.every((entry): entry is ["id" | "text", string] =>
    (entry[0] === "id" || entry[0] === "text") && typeof entry[1] === "string" && !!entry[1])) return null;
  let target: UINode | null = null;
  for (const item of nodes) {
    let unknown = false, excluded = false;
    for (const [key, value] of predicates) {
      if (item.unavailableFields?.includes(key)) unknown = true;
      else if (item[key] !== value) { excluded = true; break; }
    }
    // A known mismatch excludes a node even if another predicate is unknown.
    // Otherwise an unknown competitor prevents claiming a unique locator.
    if (excluded) continue;
    if (unknown || target) return null;
    target = item;
  }
  return target;
}
