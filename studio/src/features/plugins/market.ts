import type {
  CatalogEntryRef,
  InstalledPlugin,
} from "../../generated/protocol";

export type MarketSourceID = string;
export type MarketComponentKind = "action" | "command" | "cli";

export interface MarketSource {
  id: MarketSourceID;
  name: string;
  repository: string;
  revision: string;
}

export interface MarketComponent {
  kind: MarketComponentKind;
  name: string;
  path: string;
}

export interface MarketPackage {
  id: string;
  sourceId: MarketSourceID;
  name: string;
  description: string;
  category: string;
  version: string;
  directory: string;
  manifests: string[];
  revision: string;
  components: MarketComponent[];
  sourceUrl: string;
}

export interface MarketData {
  generatedFrom: string;
  sourceRevision: Record<string, string>;
  sources: MarketSource[];
  packages: MarketPackage[];
}

export interface MarketPackageView extends MarketPackage {
  installedPlugin?: InstalledPlugin;
  installed: boolean;
}

export function marketPackageKey(sourceId: MarketSourceID, id: string) {
  return sourceId + ":" + id;
}

export function sourceLabel(sourceId: MarketSourceID, sources: MarketSource[]) {
  return sources.find((source) => source.id === sourceId)?.name ?? sourceId;
}

export function componentLabel(kind: MarketComponentKind) {
  if (kind === "action") return "动作";
  if (kind === "command") return "命令";
  return "CLI";
}

export function packageMatches(
  pkg: MarketPackage,
  needle: string,
  sources: MarketSource[],
) {
  const query = needle.trim().toLowerCase();
  if (!query) return true;
  return [
    pkg.id,
    pkg.name,
    pkg.description,
    pkg.category,
    pkg.directory,
    sourceLabel(pkg.sourceId, sources),
    ...pkg.components.flatMap((component) => [
      component.name,
      component.path,
      componentLabel(component.kind),
    ]),
  ].some((value) => value.toLowerCase().includes(query));
}

export function groupComponents(pkg: MarketPackage) {
  const order: MarketComponentKind[] = ["action", "command", "cli"];
  return order
    .map((kind) => ({
      kind,
      label: componentLabel(kind),
      components: pkg.components.filter((component) => component.kind === kind),
    }))
    .filter((group) => group.components.length > 0);
}

export function installedPackageView(
  pkg: MarketPackage,
  plugins: InstalledPlugin[],
): MarketPackageView {
  const plugin = plugins.find(
    (candidate) =>
      candidate.id === pkg.id ||
      candidate.name === pkg.name ||
      candidate.name === pkg.id,
  );
  return {
    ...pkg,
    installed: Boolean(plugin),
    installedPlugin: plugin,
  };
}

export function installedPluginPackage(
  plugin: InstalledPlugin,
): MarketPackageView {
  const components: MarketComponent[] = [
    ...(plugin.actions ?? []).map((action) => ({
      kind: "action" as const,
      name: action.name,
      path: action.id,
    })),
    ...(plugin.commands ?? []).map((command) => ({
      kind: "command" as const,
      name: command.name,
      path: command.name,
    })),
    ...(plugin.kind === "cli" && plugin.command
      ? [{
          kind: "cli" as const,
          name: plugin.command,
          path: plugin.entrypoint || plugin.command,
        }]
      : []),
  ];
  return {
    id: plugin.id,
    sourceId: "local",
    name: plugin.name || plugin.id,
    description: plugin.description,
    category: plugin.family?.name ?? "",
    version: plugin.version,
    directory: plugin.directory,
    manifests: [],
    revision: "",
    components,
    sourceUrl: "",
    installedPlugin: plugin,
    installed: true,
  };
}

export function entryForPackage(pkg: MarketPackage): CatalogEntryRef {
  return {
    sourceId: pkg.sourceId,
    kind: "plugin",
    entryId: pkg.id,
    revision: pkg.revision,
    displayName: pkg.name,
    version: pkg.version || undefined,
  };
}
