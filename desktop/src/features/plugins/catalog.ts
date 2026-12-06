import type {
  EnvVarStatus,
  InstalledPlugin,
  PluginCheckResult,
  PluginOperation,
  PluginRequirementEnv,
  PluginSetting,
  PluginSource,
  PluginStoreEntry,
} from "../../generated/protocol";

export type SourceState = "latest" | "updateAvailable" | "sourceUnreachable" | "untracked";

export interface SourceInfo {
  state: SourceState;
  label: string;
  detail?: string;
}

export interface PluginCatalogCard {
  id: string;
  name: string;
  version: string;
  description: string;
  platform?: string;
  installed: boolean;
  enabled?: boolean;
  problem?: string;
  storeOnly: boolean;
  check?: PluginCheckResult;
  source: SourceInfo;
  upstream?: InstalledPlugin["upstream"];
  requiredEnv: PluginRequirementEnv[];
  missingEnv: string[];
  envKnown: boolean;
  requirementsKnown: boolean;
  settings: PluginSetting[];
  operations: PluginOperation[];
  sources: PluginSource[];
  plugin?: InstalledPlugin;
  store?: PluginStoreEntry;
}

export function shortCommit(value?: string) {
  return value ? value.slice(0, 8) : "";
}

function checkSource(result?: PluginCheckResult): SourceInfo {
  if (!result) {
    return { state: "sourceUnreachable", label: "未检查", detail: "尚未取得上游状态" };
  }
  if (result.status === "current") {
    return {
      state: "latest",
      label: "最新",
      detail: result.commit ? shortCommit(result.commit) : undefined,
    };
  }
  if (result.status === "update") {
    return {
      state: "updateAvailable",
      label: "可更新",
      detail: result.message || (result.commit ? shortCommit(result.commit) : "上游有新提交"),
    };
  }
  if (result.status === "gone") {
    return {
      state: "sourceUnreachable",
      label: "源中已移除",
      detail: "上游路径已不存在",
    };
  }
  return {
    state: "sourceUnreachable",
    label: "源不可达",
    detail: result.error || "检查未完成",
  };
}

function installedCard(
  plugin: InstalledPlugin,
  checks: PluginCheckResult[],
  env: Record<string, EnvVarStatus> | undefined,
): PluginCatalogCard {
  const check = checks.find(item => item.pluginId === plugin.id);
  const requiredEnv = plugin.requires?.env ?? [];
  const missingEnv = env
    ? requiredEnv
      .filter(item => item.required !== false && !env[item.key]?.set)
      .map(item => item.key)
    : [];
  return {
    id: plugin.id,
    name: plugin.name,
    version: plugin.version,
    description: plugin.description,
    platform: plugin.upstream?.repo,
    installed: true,
    enabled: plugin.enabled,
    problem: plugin.problem,
    storeOnly: false,
    check,
    source: plugin.upstream
      ? checkSource(check)
      : { state: "untracked", label: "本地导入", detail: "没有上游跟踪信息" },
    upstream: plugin.upstream,
    requiredEnv,
    missingEnv,
    envKnown: Boolean(env),
    requirementsKnown: true,
    settings: plugin.settings ?? [],
    operations: plugin.operations ?? [],
    sources: plugin.sources ?? [],
    plugin,
  };
}

function storeCard(entry: PluginStoreEntry): PluginCatalogCard {
  return {
    id: entry.id,
    name: entry.name,
    version: entry.version,
    description: entry.description,
    platform: entry.platform,
    installed: false,
    storeOnly: true,
    source: {
      state: "latest",
      label: "源已发布",
      detail: entry.commit ? shortCommit(entry.commit) : undefined,
    },
    requiredEnv: [],
    missingEnv: [],
    envKnown: false,
    requirementsKnown: false,
    settings: [],
    operations: [],
    sources: [],
    store: entry,
  };
}

export function buildPluginCatalog(
  plugins: InstalledPlugin[],
  store: PluginStoreEntry[],
  checks: PluginCheckResult[],
  env: Record<string, EnvVarStatus> | undefined,
) {
  const installed = new Set(plugins.map(plugin => plugin.id));
  const cards = plugins.map(plugin => installedCard(plugin, checks, env));
  for (const entry of store) {
    if (!installed.has(entry.id)) cards.push(storeCard(entry));
  }
  return cards;
}

export function sourceTone(state: SourceState) {
  if (state === "latest") return "ok" as const;
  if (state === "updateAvailable") return "warn" as const;
  if (state === "sourceUnreachable") return "err" as const;
  return "muted" as const;
}
