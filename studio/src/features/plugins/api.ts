import { call, subscribe, type EngineEvent } from "../../bridge";
import type {
  CatalogEntryDetail,
  CatalogEntryRef,
  InstalledPlugin,
} from "../../generated/protocol";
import { toast } from "../../ui";
import {
  type MarketData,
  type MarketComponentKind,
  type MarketSourceID,
} from "./market";

export interface MarketLoadResult {
  data: MarketData;
  plugins: InstalledPlugin[];
  checks: MarketCheckResult[];
  problems: MarketSourceProblem[];
}

export interface MarketSourceProblem {
  sourceId: string;
  path?: string;
  problem: string;
}

export interface MarketCheckResult {
  pluginId: string;
  status: string;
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

export async function loadMarket(workspace: string): Promise<MarketLoadResult> {
  const [entries, plugins, sources] = await Promise.all([
    call("catalog.list", "", { kind: "plugin" }),
    call("plugin.list", "", {}),
    call("catalog.sources", "", {}),
  ]);
  const catalogChecks = workspace
    ? await call("catalog.check", workspace, { kind: "plugin" })
    : [];
  return {
    data: catalogEntriesToMarketData(entries),
    plugins,
    checks: catalogChecks.map(item => ({
      pluginId: item.entry.entryId,
      status: item.status,
    })),
    problems: sources
      .filter(source => source.kind === "plugin")
      .flatMap(source => [
        ...(source.error
          ? [{ sourceId: source.sourceId, problem: source.error }]
          : []),
        ...(source.problems ?? []).map(problem => ({
          sourceId: source.sourceId,
          path: problem.path,
          problem: problem.problem,
        })),
      ]),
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
      });
    }
    const components = entry.components.flatMap(component => {
      const kind = marketComponentKind(component.type);
      return kind ? [{ kind, name: component.name, path: component.path }] : [];
    });
    return {
      id: entry.entryId,
      sourceId,
      name: entry.displayName || entry.entryId,
      description: entry.description ?? "",
      category: typeof entry.metadata?.category === "string" ? entry.metadata.category : "",
      version: entry.version ?? "",
      directory: entry.variants[0]?.path ?? "",
      manifests: entry.variants.map(variant => variant.path),
      revision: entry.revision,
      components,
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

function marketComponentKind(value: string): MarketComponentKind | undefined {
  if (value === "action" || value === "command" || value === "cli") {
    return value;
  }
  return undefined;
}

export async function installMarketPackage(
  entry: CatalogEntryRef,
  workspace: string,
) {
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
