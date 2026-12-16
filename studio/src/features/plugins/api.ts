import { StudioError, call, subscribe, type EngineEvent } from "../../bridge";
import type {
  CatalogEntryRef,
  CatalogPlan,
  CatalogSourceInfo,
  EnvVarStatus,
  InstalledPlugin,
  PluginSettingValue,
  Workspace,
} from "../../generated/protocol";
import { toast } from "../../ui";
import {
  catalogEntriesToMarketData,
  type MarketData,
  type WorkspacePluginSelection,
  workspacePluginSelections,
} from "./market";

export type MarketAction = "install" | "upgrade" | "remove";
export type MarketCheckStatus = "current" | "update" | "unreadable" | "removed";

export interface MarketLoadResult {
  data: MarketData;
  plugins: InstalledPlugin[];
  workspace?: Workspace;
  workspaceSelections: Map<string, WorkspacePluginSelection>;
  checks: MarketCheckResult[];
  problems: MarketSourceProblem[];
  workspacePluginError?: {
    code: string;
    message: string;
  };
  envStatus?: Record<string, EnvVarStatus>;
  settingsStatus: Record<string, PluginSettingValue[]>;
}

export interface MarketSourceProblem {
  sourceId: string;
  sourceName?: string;
  entryId?: string;
  path?: string;
  problem: string;
}

export interface MarketCheckResult {
  pluginId: string;
  entry: CatalogEntryRef;
  status: MarketCheckStatus;
  reason: string;
}

export interface CatalogInstallProgress {
  type: "catalog.install.progress";
  workspaceId: string;
  entryId: string;
  phase: "compile" | "install";
  detail: string;
}

export function isPluginCatalogSource(
  source: Pick<CatalogSourceInfo, "kind">,
) {
  return source.kind === "plugin" || source.kind === "repository";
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

export function loadPluginSettings(workspace: string, pluginId: string) {
  return call("plugin.settings.get", workspace, { pluginId });
}

function loaderError(reason: unknown) {
  return reason instanceof StudioError
    ? { code: reason.code, message: reason.message }
    : {
        code: "",
        message: reason instanceof Error ? reason.message : String(reason),
      };
}

function mergeWorkspacePlugins(
  globalPlugins: InstalledPlugin[],
  workspacePlugins: InstalledPlugin[],
) {
  const merged = new Map(globalPlugins.map((plugin) => [plugin.id, plugin]));
  for (const plugin of workspacePlugins) {
    merged.set(plugin.id, plugin);
  }
  return [...merged.values()].sort((left, right) => left.id.localeCompare(right.id));
}

async function loadInstalledPluginSettings(
  workspace: string,
  plugins: InstalledPlugin[],
  workspacePluginIds: ReadonlySet<string>,
): Promise<Record<string, PluginSettingValue[]>> {
  if (!workspace || workspacePluginIds.size === 0) return {};
  const results = await Promise.all(
    plugins
      .filter((plugin) =>
        workspacePluginIds.has(plugin.id)
        && (plugin.settings?.length ?? 0) > 0
      )
      .map(async (plugin) => {
        try {
          const settings = await loadPluginSettings(workspace, plugin.id);
          return [plugin.id, settings.values] as const;
        } catch {
          return undefined;
        }
      }),
  );
  const settingsStatus: Record<string, PluginSettingValue[]> = {};
  for (const result of results) {
    if (!result) continue;
    settingsStatus[result[0]] = result[1];
  }
  return settingsStatus;
}

export async function loadMarket(workspace: string): Promise<MarketLoadResult> {
  // catalog.check refreshes the cached Git catalog before entries and sources
  // are read, so a manual refresh cannot show the previous snapshot with
  // freshly computed update checks.
  const catalogChecks = workspace
    ? await call("catalog.check", workspace, { kind: "plugin" })
    : [];
  const [
    entries,
    globalPlugins,
    workspacePlugins,
    allSources,
    envStatus,
    workspaces,
  ] = await Promise.all([
    call("catalog.list", "", { kind: "plugin" }),
    call("plugin.list", "", {}),
    workspace
      ? call("plugin.list", workspace, {}).then(
          (plugins) => ({ plugins, error: undefined }),
          (reason) => ({
            plugins: [] as InstalledPlugin[],
            error: loaderError(reason),
          }),
        )
      : Promise.resolve({
          plugins: [] as InstalledPlugin[],
          error: undefined,
        }),
    call("catalog.sources", "", {}),
    workspace
      ? call("env.vars.get", workspace, {})
          .then((value) => value.values)
          .catch(() => undefined)
      : Promise.resolve(undefined),
    workspace
      ? call("workspace.list", "", {})
      : Promise.resolve<Workspace[]>([]),
  ]);
  const plugins = mergeWorkspacePlugins(globalPlugins, workspacePlugins.plugins);
  const workspaceRecord = workspace
    ? workspaces.find((item) => item.workspaceId === workspace)
    : undefined;
  const workspaceSelections = workspacePluginSelections(
    workspaceRecord,
    workspacePlugins.plugins,
  );
  const workspacePluginIds = new Set(
    workspacePlugins.plugins.map((plugin) => plugin.id),
  );
  const sources = allSources.filter(isPluginCatalogSource);
  const settingsStatus = await loadInstalledPluginSettings(
    workspace,
    plugins,
    workspacePluginIds,
  );
  return {
    data: catalogEntriesToMarketData(entries, sources),
    plugins,
    workspace: workspaceRecord,
    workspaceSelections,
    checks: catalogChecks.map((item) => ({
      pluginId: item.entry.entryId,
      entry: item.entry,
      status: item.status,
      reason: item.reason,
    })),
    problems: sources.flatMap((source) => [
      ...(source.error
        ? [{
            sourceId: source.sourceId,
            sourceName: source.name,
            problem: source.error,
          }]
        : []),
      ...(source.problems ?? []).map((problem) => ({
        sourceId: source.sourceId,
        sourceName: source.name,
        entryId: problem.entryId,
        path: problem.path,
        problem: problem.problem,
      })),
    ]),
    workspacePluginError: workspacePlugins.error,
    envStatus,
    settingsStatus,
  };
}

export function planMarketPackage(
  workspace: string,
  entry: CatalogEntryRef,
  action: MarketAction,
) {
  return call("catalog.plan", workspace, {
    items: [{ entry, action }],
    bindings: [],
  });
}

export function planBlockers(plan?: CatalogPlan) {
  if (!plan) return [];
  return [...new Set(plan.items.flatMap((item) => [
    ...item.conflicts.map((conflict) => conflict.message),
    ...item.missingPermissions.map((permission) => `缺少权限 ${permission}`),
  ]))];
}

export function uninstallLocalPlugin(pluginId: string) {
  return call("plugin.remove", "", { pluginId });
}

export async function applyMarketPlan(
  workspace: string,
  entryId: string,
  plan: CatalogPlan,
  action: MarketAction,
) {
  if (action === "remove") {
    return call("catalog.apply", workspace, { plan });
  }
  const dispose = await subscribe(
    workspace,
    (event) => {
      const progress = catalogInstallProgress(event, workspace, entryId);
      if (progress) {
        toast(progress.phase === "compile" ? "编译中…" : "安装中…");
      }
    },
    () => toast("目录操作进度连接中断", "err"),
  );
  try {
    return await call("catalog.apply", workspace, { plan });
  } finally {
    dispose();
  }
}
