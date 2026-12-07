import { call, subscribe, type EngineEvent } from "../../bridge";
import type {
  CatalogEntryDetail,
  CatalogEntryRef,
  InstalledPlugin,
  PluginCheckResult,
  PluginStoreEntry,
} from "../../generated/protocol";
import { toast } from "../../ui";
import {
  MARKET_DATA_MODE,
  mockMarket,
  type MarketData,
  type MarketComponentKind,
  type MarketHost,
  type MarketSourceID,
} from "./market";

export interface MarketLoadResult {
  data: MarketData;
  plugins: InstalledPlugin[];
  store: PluginStoreEntry[];
  checks: PluginCheckResult[];
  engineError?: string;
}

export interface CatalogInstallProgress {
  type: "catalog.install.progress";
  workspaceId: string;
  entryId: string;
  phase: "compile" | "install";
  detail: string;
}

function catalogInstallProgress(
  event: EngineEvent,
  workspaceId: string,
  entryId: string,
): CatalogInstallProgress | undefined {
  if (event.kind !== "catalog.install.progress") return;
  const data = event.data as Partial<CatalogInstallProgress> | undefined;
  if (
    data?.type !== "catalog.install.progress"
    || data.workspaceId !== workspaceId
    || data.entryId !== entryId
    || (data.phase !== "compile" && data.phase !== "install")
    || typeof data.detail !== "string"
  ) {
    return;
  }
  return data as CatalogInstallProgress;
}

export async function loadMarket(): Promise<MarketLoadResult> {
  if (MARKET_DATA_MODE === "mock") {
    return {
      data: mockMarket,
      plugins: [],
      store: [],
      checks: [],
    };
  }
  const [entries, plugins, checks] = await Promise.all([
    call("catalog.list", "", { kind: "plugin" }),
    call("plugin.list", "", {}),
    call("plugin.check", "", {}),
  ]);
  let store: PluginStoreEntry[] = [];
  let engineError: string | undefined;
  try {
    store = await call("plugin.store.list", "", {});
  } catch (cause) {
    engineError = cause instanceof Error ? cause.message : String(cause);
  }
  return {
    data: catalogEntriesToMarketData(entries),
    plugins,
    store,
    checks,
    engineError,
  };
}

function catalogEntriesToMarketData(entries: CatalogEntryDetail[]): MarketData {
  const sourceRevision: Record<string, string> = {};
  const sources = new Map<MarketSourceID, MarketData["sources"][number]>();
  const packages: MarketData["packages"] = entries.map(entry => {
    const sourceId = entry.sourceId as MarketSourceID;
    sourceRevision[sourceId] = entry.revision;
    if (!sources.has(sourceId)) {
      sources.set(sourceId, {
        id: sourceId,
        name: entry.sourceId,
        repository: typeof entry.metadata?.repository === "string" ? entry.metadata.repository : "",
        revision: entry.revision,
        cli: null,
      });
    }
    const hosts = [...new Set(
      entry.variants
        .map(variant => marketHost(variant.host))
        .filter((host): host is MarketHost => Boolean(host)),
    )];
    const components = entry.components.flatMap(component => {
      const kind = marketComponentKind(component.type);
      return kind ? [{ kind, name: component.name, path: component.path }] : [];
    });
    const clis = entry.dependencies
      .filter(dependency => dependency.kind === "cli")
      .map(dependency => ({
        name: dependency.name,
        kind: "external" as const,
        state: "pending-install" as const,
        detail: dependency.hint ?? "目录声明了外部 CLI 依赖",
      }));
    const accountDependency = entry.dependencies.find(dependency => dependency.kind === "account");
    return {
      id: entry.entryId,
      sourceId,
      name: entry.displayName || entry.entryId,
      description: entry.description ?? "",
      category: typeof entry.metadata?.category === "string" ? entry.metadata.category : "",
      version: entry.version ?? "",
      directory: entry.variants[0]?.path ?? "",
      hosts,
      manifests: entry.variants.map(variant => variant.path),
      revision: entry.revision,
      components,
      clis,
      account: accountDependency
        ? { state: "pending-config", detail: accountDependency.hint ?? "目录声明了账号配置要求" }
        : { state: "unknown", detail: "目录未返回账号声明" },
      sourceUrl: typeof entry.metadata?.sourceUrl === "string" ? entry.metadata.sourceUrl : "",
    };
  });
  return {
    generatedFrom: "catalog.list",
    sourceRevision,
    sources: [...sources.values()],
    packages,
  };
}

function marketHost(value: string): MarketHost | undefined {
  if (value === "claude-code" || value === "agents" || value === "codex" || value === "vilox-native") {
    return value;
  }
  return undefined;
}

function marketComponentKind(value: string): MarketComponentKind | undefined {
  if (value === "skill" || value === "command" || value === "cli" || value === "hook" || value === "mcp") {
    return value;
  }
  return undefined;
}

export async function installMarketPackage(
  entry: CatalogEntryRef,
  workspace: string,
) {
  if (MARKET_DATA_MODE === "mock") {
    return { mocked: true };
  }
  const plan = await call("catalog.plan", workspace, {
    items: [{ entry, action: "install" }],
    bindings: [],
  });
  const blockers = plan.items.flatMap((item) => [
    ...item.conflicts.map((conflict) => conflict.message),
    ...item.missingPermissions,
  ]);
  if (blockers.length > 0) throw new Error(blockers.join("；"));
  const dispose = await subscribe(
    workspace,
    event => {
      const progress = catalogInstallProgress(event, workspace, entry.entryId);
      if (progress) {
        toast(progress.phase === "compile" ? "编译中…" : "安装中…");
      }
    },
    () => toast("安装进度连接中断", "err"),
  );
  try {
    await call("catalog.apply", workspace, { plan });
  } finally {
    dispose();
  }
  return { mocked: false };
}
