import type { UINode } from "./generated/protocol";

export type PortableSelector = { id?: string; text?: string; label?: string };

export function nativeNodes(nodes: UINode[]): UINode[] {
  return nodes.flatMap((node) => [node, ...nativeNodes(node.children ?? [])]);
}

// Match the same exact fields as the native selector interpreter. An
// absent label is unavailable, whereas an absent resource ID is known empty.
export function nativeMatches(
  nodes: UINode[],
  selector: PortableSelector,
  selected: UINode,
  treeComplete?: boolean,
) {
  const fields = Object.entries(selector) as [keyof PortableSelector, string][];
  let count = 0, unknown = 0;
  let match: UINode | undefined;
  for (const node of nodes) {
    let uncertain = false, excluded = false;
    for (const [key, value] of fields) {
      if (node.unavailableFields?.includes(key) || (key === "label" && node.label === undefined)) {
        uncertain = true;
      } else if (node[key] !== value) {
        excluded = true;
        break;
      }
    }
    if (excluded) continue;
    if (uncertain) unknown++;
    else {
      count++;
      match = node;
    }
  }
  return { count, unknown, unique: treeComplete === true && count === 1 && !unknown && match === selected };
}
