import type {
  CatalogEntryRef,
  InstalledPlugin,
  PluginStoreEntry,
} from "../../generated/protocol";
import marketMock from "./mock-market.json";

export type MarketSourceID =
  | "personal-skills"
  | "business-ad-skills"
  | "vilox-native";
export type MarketSourceFilter = "all" | MarketSourceID;
export type MarketHost = "claude-code" | "agents" | "codex" | "vilox-native";
export type MarketComponentKind = "skill" | "command" | "cli" | "hook" | "mcp";
export type DependencyState =
  | "pending-install"
  | "detected"
  | "ready"
  | "missing"
  | "pending-config"
  | "verified"
  | "not-required"
  | "unknown";

export interface MarketSource {
  id: MarketSourceID;
  name: string;
  repository: string;
  revision: string;
  cli: {
    name: string;
    command: string;
    state: DependencyState;
    installUrl: string;
  } | null;
}

export interface MarketComponent {
  kind: MarketComponentKind;
  name: string;
  path: string;
}

export interface MarketCLI {
  name: string;
  kind: "external" | "bundled";
  state: DependencyState;
  detail: string;
}

export interface MarketAccount {
  state: DependencyState;
  detail: string;
}

export interface MarketPackage {
  id: string;
  sourceId: MarketSourceID;
  name: string;
  description: string;
  category: string;
  version: string;
  directory: string;
  hosts: MarketHost[];
  manifests: string[];
  revision: string;
  components: MarketComponent[];
  clis: MarketCLI[];
  account: MarketAccount;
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

export type MarketDataMode = "mock" | "engine";

export const MARKET_DATA_MODE: MarketDataMode =
  import.meta.env.VITE_VILOX_MARKET_MODE === "real" ? "engine" : "mock";

export const mockMarket = marketMock as MarketData;

export function marketPackageKey(sourceId: MarketSourceID, id: string) {
  return sourceId + ":" + id;
}

export function sourceLabel(sourceId: MarketSourceID, sources: MarketSource[]) {
  return sources.find((source) => source.id === sourceId)?.name ?? sourceId;
}

export function hostLabel(host: MarketHost) {
  if (host === "claude-code") return "Claude Code";
  if (host === "agents" || host === "codex") return "Codex";
  if (host === "vilox-native") return "vilox 原生";
  return host;
}

export function hostBadges(hosts: MarketHost[]) {
  const labels = new Set(hosts.map(hostLabel));
  return Array.from(labels);
}

export function componentLabel(kind: MarketComponentKind) {
  if (kind === "skill") return "Skill";
  if (kind === "command") return "命令";
  if (kind === "cli") return "CLI";
  if (kind === "hook") return "Hook";
  return "MCP";
}

export function dependencyLabel(state: DependencyState) {
  if (state === "pending-install") return "CLI 待安装";
  if (state === "detected") return "CLI 已检测";
  if (state === "ready") return "随包 CLI 可用";
  if (state === "missing") return "随包 CLI 缺失";
  if (state === "pending-config") return "账号待配置";
  if (state === "verified") return "账号已验证";
  if (state === "not-required") return "无需额外账号";
  return "发布方未声明";
}

export function dependencyTone(state: DependencyState) {
  if (state === "detected" || state === "ready" || state === "verified")
    return "ok" as const;
  if (state === "pending-install" || state === "pending-config")
    return "warn" as const;
  if (state === "missing") return "err" as const;
  return "muted" as const;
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
    ...pkg.hosts.map(hostLabel),
    ...pkg.components.flatMap((component) => [
      component.name,
      component.path,
      componentLabel(component.kind),
    ]),
    ...pkg.clis.map((cli) => cli.name),
    pkg.account.detail,
  ].some((value) => value.toLowerCase().includes(query));
}

export function packageHosts(pkg: MarketPackage) {
  return hostBadges(pkg.hosts);
}

export function groupComponents(pkg: MarketPackage) {
  const order: MarketComponentKind[] = [
    "skill",
    "command",
    "cli",
    "hook",
    "mcp",
  ];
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
  store: PluginStoreEntry[],
): MarketPackageView {
  const plugin = plugins.find(
    (candidate) =>
      candidate.id === pkg.id ||
      candidate.name === pkg.name ||
      candidate.name === pkg.id,
  );
  const storeEntry = store.find(
    (candidate) => candidate.id === pkg.id || candidate.name === pkg.name,
  );
  return {
    ...pkg,
    installed: Boolean(plugin || storeEntry?.installed),
    installedPlugin: plugin,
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
