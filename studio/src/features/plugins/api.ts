import { StudioError, call, callWithCursor, subscribe, type EngineEvent } from "../../bridge";
import type {
  CatalogEntryRef,
  CatalogPlan,
  CatalogSourceInfo,
  EnvVarStatus,
  InstalledPlugin,
  PluginSettingValue,
} from "../../generated/protocol";
import { toast } from "../../ui";
import {
  catalogEntriesToMarketData,
  type MarketCheckResult,
  type MarketCheckStatus,
  type MarketData,
} from "./market";

export type { MarketCheckResult, MarketCheckStatus } from "./market";

export type MarketAction = "install" | "upgrade" | "remove";

export interface MarketSourceProblem {
  sourceId: string;
  sourceName?: string;
  entryId?: string;
  path?: string;
  problem: string;
}

export interface MarketLoadResult {
  data: MarketData;
  checks: MarketCheckResult[];
  problems: MarketSourceProblem[];
  envStatus?: Record<string, EnvVarStatus>;
  settingsStatus: Record<string, PluginSettingValue[]>;
  checkError?: string;
}

export interface CatalogInstallProgress {
  type: "catalog.install.progress";
  workspaceId: string;
  entryId: string;
  phase: "compile" | "install";
  detail: string;
}

function messageOf(reason: unknown) {
  if (reason instanceof StudioError) return reason.message || reason.code;
  if (reason instanceof Error) return reason.message;
  return String(reason);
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

async function loadInstalledPluginSettings(
  workspace: string,
  plugins: InstalledPlugin[],
): Promise<Record<string, PluginSettingValue[]>> {
  const candidates = plugins.filter(
    (plugin) => (plugin.settings?.length ?? 0) > 0,
  );
  if (!candidates.length) return {};
  const results = await Promise.all(
    candidates.map(async (plugin) => {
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
    if (result) settingsStatus[result[0]] = result[1];
  }
  return settingsStatus;
}

export async function loadMarket(workspace: string, plugins: InstalledPlugin[]): Promise<MarketLoadResult> {
  if (!workspace) throw new Error("请先选择工作区。");

  // catalog.check refreshes this workspace's cached catalog before entries and
  // sources are read, so a manual refresh cannot show the previous snapshot
  // together with freshly computed update checks.
  const checkResult = await call("catalog.check", workspace, { kind: "plugin" })
    .then((values) => ({
      checks: values.map((check): MarketCheckResult => ({
        entry: check.entry,
        status: check.status,
        reason: check.reason,
      })),
      error: "",
    }))
    .catch((reason) => ({
      checks: [] as MarketCheckResult[],
      error: messageOf(reason),
    }));

  const [entries, allSources, envResult] = await Promise.all([
    call("catalog.list", workspace, { kind: "plugin" }),
    call("catalog.sources", workspace, {}),
    call("env.vars.get", workspace, {})
      .then((value) => value.values as Record<string, EnvVarStatus>)
      .catch(() => undefined),
  ]);
  const settingsStatus = await loadInstalledPluginSettings(workspace, plugins);
  const sources = allSources.filter(isPluginCatalogSource);

  return {
    data: catalogEntriesToMarketData(entries, sources),
    checks: checkResult.checks,
    problems: sources.flatMap((source) => [
      ...(source.error
        ? [{
            sourceId: source.sourceId,
            sourceName: source.name,
            problem: `来源同步失败 · ${source.error}`,
          }]
        : []),
      ...(source.problems ?? []).map((problem) => ({
        sourceId: source.sourceId,
        sourceName: source.name,
        entryId: problem.entryId,
        path: problem.path,
        problem: `条目无法读取 · ${problem.problem}`,
      })),
    ]),
    envStatus: envResult,
    settingsStatus,
    checkError: checkResult.error || undefined,
  };
}

export function planMarketPackage(
  workspaceId: string,
  entry: CatalogEntryRef,
  action: MarketAction,
) {
  return call("catalog.plan", workspaceId, {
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

export function setPluginEnabled(
  workspaceId: string,
  pluginId: string,
  enabled: boolean,
) {
  return call("plugin.enable", workspaceId, { pluginId, enabled });
}

export function uninstallWorkspacePlugin(
  workspaceId: string,
  pluginId: string,
) {
  return call("plugin.remove", workspaceId, { pluginId });
}

export async function applyMarketPlan(
  workspaceId: string,
  entryId: string,
  plan: CatalogPlan,
  action: MarketAction,
  signal?: AbortSignal,
) {
  if (action === "remove") {
    return call("catalog.apply", workspaceId, { plan });
  }
  const dispose = await subscribe(
    workspaceId,
    (event) => {
      const progress = catalogInstallProgress(event, workspaceId, entryId);
      if (progress) {
        toast(progress.phase === "compile" ? "编译中…" : "安装中…");
      }
    },
    () => toast("目录操作进度连接中断", "err"),
  );
  try {
    return (await callWithCursor<"catalog.apply">(["catalog.apply", workspaceId, { plan }], signal)).result;
  } finally {
    dispose();
  }
}
