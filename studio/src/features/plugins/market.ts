import type {
  CatalogEntryDetail,
  CatalogEntryRef,
  CatalogSourceInfo,
  EnvVarStatus,
  InstalledPlugin,
  PluginAction,
  PluginSettingValue,
  Workspace,
} from "../../generated/protocol";

export type MarketSourceID = string;
export type MarketSourceKind =
  | "repository"
  | "plugin"
  | "case"
  | "resource"
  | "local";
export type MarketComponentKind =
  | "action"
  | "command"
  | "cli"
  | "decoder"
  | "source"
  | "environment";

export type MarketCheckStatus = "current" | "update" | "unreadable" | "removed";

export interface MarketCheckResult {
  pluginId: string;
  entry: CatalogEntryRef;
  status: MarketCheckStatus;
  reason: string;
}

export const MARKET_COMPONENT_KINDS: MarketComponentKind[] = [
  "action",
  "command",
  "cli",
  "decoder",
  "source",
  "environment",
];

export interface MarketSource {
  id: MarketSourceID;
  kind: MarketSourceKind;
  name: string;
  repository: string;
  ref: string;
  revision: string;
  error?: string;
  problemCount: number;
}

export interface MarketVariant {
  host: string;
  path: string;
  version?: string;
}

export interface MarketDependency {
  kind: "cli" | "account" | "runtime";
  name: string;
  hint?: string;
}

export interface MarketRequirement {
  entry?: CatalogEntryRef;
  versionConstraint?: string;
  permissions?: string[];
  optional?: boolean;
}

export interface MarketComponent {
  kind: MarketComponentKind;
  name: string;
  path: string;
  description?: string;
  effect?: PluginAction["effect"];
}

export interface MarketPackage {
  id: string;
  sourceId: MarketSourceID;
  name: string;
  description: string;
  category: string;
  author: string;
  version: string;
  directory: string;
  manifests: string[];
  variants: MarketVariant[];
  revision: string;
  components: MarketComponent[];
  dependencies: MarketDependency[];
  requires: MarketRequirement[];
  metadata: Record<string, unknown>;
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
  workspaceEnabled: boolean;
  workspaceSelection?: WorkspacePluginSelection;
  config?: PluginConfigStatus;
}

export interface PluginConfigStatus {
  env: Array<{
    key: string;
    required: boolean;
    secret: boolean;
    description?: string;
    set?: boolean;
  }>;
  settings: Array<{
    key: string;
    label: string;
    required: boolean;
    secret?: boolean;
    hint?: string;
    set?: boolean;
  }>;
  missingRequired: string[];
  unset: string[];
  missing: boolean;
  hasRequirements: boolean;
}

export interface MarketSourceGroup {
  source: MarketSource;
  packages: MarketPackageView[];
}

export interface WorkspacePluginSelection {
  pluginId: string;
  enabled: boolean;
  entry: CatalogEntryRef;
}

export function marketPackageKey(sourceId: MarketSourceID, id: string) {
  return sourceId + ":" + id;
}

export function workspaceLabel(workspace?: Workspace) {
  return workspace?.name?.trim() || "未命名工作区";
}

export function defaultMarketSource(sourceId: MarketSourceID): MarketSource {
  if (sourceId === "local") {
    return {
      id: "local",
      kind: "local",
      name: "本机安装",
      repository: "",
      ref: "",
      revision: "",
      problemCount: 0,
    };
  }
  return {
    id: sourceId,
    kind: "plugin",
    name: sourceId,
    repository: "",
    ref: "",
    revision: "",
    problemCount: 0,
  };
}

export function sourceFor(sourceId: MarketSourceID, sources: MarketSource[]) {
  return sources.find((source) => source.id === sourceId)
    ?? defaultMarketSource(sourceId);
}

export function sourceKindLabel(kind: MarketSourceKind) {
  if (kind === "repository") return "混合仓库";
  if (kind === "plugin") return "插件源";
  if (kind === "case") return "用例源";
  if (kind === "resource") return "资源源";
  if (kind === "local") return "本机安装";
  return "目录源";
}

export function componentLabel(kind: MarketComponentKind) {
  if (kind === "action") return "动作";
  if (kind === "command") return "命令";
  if (kind === "cli") return "CLI";
  if (kind === "decoder") return "解码器";
  if (kind === "source") return "数据来源";
  return "网络环境";
}

export function effectLabel(effect?: PluginAction["effect"]) {
  if (effect === "read") return "只读";
  if (effect === "write") return "写入";
  if (effect === "execute") return "执行";
  if (effect === "admin") return "管理";
  return "";
}

export function dependencyKindLabel(kind: MarketDependency["kind"]) {
  if (kind === "cli") return "CLI";
  if (kind === "account") return "账号";
  return "运行时";
}

export function pluginKindLabel(kind: InstalledPlugin["kind"]) {
  return kind === "cli" ? "CLI 插件" : "测试插件";
}

export function repositoryUrl(repository: string) {
  const value = repository.trim();
  if (!value) return "";
  if (/^https?:\/\//i.test(value)) {
    return value.replace(/\.git$/i, "");
  }
  const scp = /^git@([^:]+):(.+)$/.exec(value);
  if (scp) {
    return "https://" + scp[1] + "/" + scp[2].replace(/\.git$/i, "");
  }
  const ssh = /^ssh:\/\/(?:[^@/]+@)?([^/]+)\/(.+)$/.exec(value);
  if (ssh) {
    return "https://" + ssh[1] + "/" + ssh[2].replace(/\.git$/i, "");
  }
  return "";
}

function stringValue(value: unknown) {
  return typeof value === "string" ? value : "";
}

export function displayRevision(value: string, length = 8) {
  if (!value) return "";
  const prefix = /^sha256:/i.exec(value)?.[0] ?? "";
  const revision = value.slice(prefix.length);
  const shortened = revision.slice(0, length);
  const suffix = revision.length > length ? "…" : "";
  return `${prefix}${shortened}${suffix}`;
}

export function shortRepository(value: string) {
  return value
    .replace(/^https?:\/\//i, "")
    .replace(/^ssh:\/\//i, "")
    .replace(/^git@/i, "")
    .replace(/\.git$/i, "");
}

function marketComponentKind(value: string): MarketComponentKind | undefined {
  if (value === "action" || value === "command" || value === "cli") {
    return value;
  }
  return undefined;
}

export function marketSourceFromInfo(source: CatalogSourceInfo): MarketSource {
  return {
    id: source.sourceId,
    kind: source.kind,
    name: source.name || source.sourceId,
    repository: source.repository || "",
    ref: source.ref || "",
    revision: source.revision || "",
    error: source.error,
    problemCount: source.problems?.length ?? 0,
  };
}

export function catalogEntriesToMarketData(
  entries: CatalogEntryDetail[],
  catalogSources: CatalogSourceInfo[],
): MarketData {
  const sourceMap = new Map<MarketSourceID, MarketSource>();
  const sourceRevision: Record<string, string> = {};
  for (const source of catalogSources) {
    const mapped = marketSourceFromInfo(source);
    sourceMap.set(mapped.id, mapped);
    if (mapped.revision) sourceRevision[mapped.id] = mapped.revision;
  }

  const packages: MarketPackage[] = [];
  for (const entry of entries) {
    if (entry.kind !== "plugin") continue;
    const metadata = entry.metadata ?? {};
    let source = sourceMap.get(entry.sourceId);
    if (!source) {
      source = {
        ...defaultMarketSource(entry.sourceId),
        repository: stringValue(metadata.repository),
        revision: entry.revision,
      };
      sourceMap.set(source.id, source);
    }
    if (!sourceRevision[source.id]) {
      sourceRevision[source.id] = source.revision || entry.revision;
    }
    const components: MarketComponent[] = entry.components.flatMap((component) => {
      const kind = marketComponentKind(component.type);
      return kind
        ? [{ kind, name: component.name, path: component.path }]
        : [];
    });
    packages.push({
      id: entry.entryId,
      sourceId: entry.sourceId,
      name: entry.displayName || entry.entryId,
      description: entry.description ?? "",
      category: stringValue(metadata.category),
      author: entry.author ?? "",
      version: entry.version ?? "",
      directory: entry.variants[0]?.path ?? "",
      manifests: entry.variants.map((variant) => variant.path),
      variants: entry.variants,
      revision: entry.revision,
      components,
      dependencies: entry.dependencies ?? [],
      requires: entry.requires ?? [],
      metadata,
      sourceUrl:
        repositoryUrl(source.repository)
        || stringValue(metadata.sourceUrl),
    });
  }

  const sources = [...sourceMap.values()].sort(
    (left, right) =>
      left.name.localeCompare(right.name, "zh-CN")
      || left.id.localeCompare(right.id),
  );
  return {
    generatedFrom: "catalog.list",
    sourceRevision,
    sources,
    packages,
  };
}

function installedPluginComponents(plugin: InstalledPlugin): MarketComponent[] {
  const components: MarketComponent[] = [
    ...(plugin.actions ?? []).map((action) => ({
      kind: "action" as const,
      name: action.name,
      path: action.id,
      description: action.description,
      effect: action.effect,
    })),
    ...(plugin.commands ?? []).map((command) => ({
      kind: "command" as const,
      name: command.name,
      path: command.name,
      description: command.description,
    })),
  ];
  if (plugin.kind === "cli" && plugin.command) {
    components.push({
      kind: "cli",
      name: plugin.command,
      path: plugin.entrypoint || plugin.command,
    });
  }
  for (const decoder of plugin.decoders ?? []) {
    const detail = [
      decoder.schemaPath ? "schema " + decoder.schemaPath : "",
      decoder.streamCommand ? "流式 " + decoder.streamCommand : "",
    ].filter(Boolean).join(" · ");
    components.push({
      kind: "decoder",
      name: decoder.id,
      path: decoder.command,
      description: detail || undefined,
    });
  }
  for (const source of plugin.sources ?? []) {
    components.push({
      kind: "source",
      name: source.name || source.id,
      path: source.kind,
      description: [source.repository, source.description]
        .filter(Boolean)
        .join(" · ") || undefined,
    });
  }
  for (const option of plugin.environment?.options ?? []) {
    components.push({
      kind: "environment",
      name: option,
      path: plugin.environment?.command || "",
      description: "可选网络环境",
    });
  }
  return components;
}

function mergeComponents(base: MarketComponent[], extra: MarketComponent[]) {
  const merged = [...base];
  for (const component of extra) {
    const index = merged.findIndex(
      (item) => item.kind === component.kind && item.path === component.path,
    );
    if (index === -1) {
      merged.push(component);
      continue;
    }
    merged[index] = {
      ...merged[index],
      description: merged[index].description || component.description,
      effect: merged[index].effect || component.effect,
    };
  }
  return merged;
}

export function pluginEnabledInWorkspace(
  plugin?: InstalledPlugin,
  workspace?: Workspace,
  selection?: WorkspacePluginSelection,
) {
  if (!plugin) return false;
  const activeSelection =
    selection ?? workspacePluginSelections(workspace, [plugin]).get(plugin.id);
  return activeSelection?.enabled === true;
}

function selectionString(value: unknown) {
  return typeof value === "string" ? value : "";
}

export function workspacePluginSelections(
  workspace?: Workspace,
  workspacePlugins: InstalledPlugin[] = [],
) {
  const selections = new Map<string, WorkspacePluginSelection>();
  if (!workspace) return selections;
  const workspaceVersions = new Map(
    workspacePlugins.map((plugin) => [plugin.id, plugin.version]),
  );
  const selection = workspace.policy?.extensionSelection;
  if (selection && typeof selection === "object" && !Array.isArray(selection)) {
    const scope = selection as { workspaceId?: unknown; entries?: unknown };
    const selectionWorkspace = selectionString(scope.workspaceId);
    if (selectionWorkspace && selectionWorkspace !== workspace.workspaceId) {
      return selections;
    }
    const entries = scope.entries;
    if (Array.isArray(entries)) {
      for (const value of entries) {
        if (!value || typeof value !== "object") continue;
        const item = value as {
          pluginId?: unknown;
          enabled?: unknown;
          entry?: Record<string, unknown>;
        };
        const entry = item.entry;
        if (!entry || entry.kind !== "plugin") continue;
        const sourceId = selectionString(entry.sourceId);
        const entryId = selectionString(entry.entryId);
        const revision = selectionString(entry.revision);
        if (!sourceId || !entryId || !revision) continue;
        const pluginId = selectionString(item.pluginId) || entryId;
        const version =
          workspaceVersions.get(pluginId)
          || selectionString(entry.version)
          || undefined;
        selections.set(pluginId, {
          pluginId,
          enabled: item.enabled === true,
          entry: {
            sourceId,
            kind: "plugin",
            entryId,
            revision,
            packageDigest: selectionString(entry.packageDigest) || undefined,
            displayName: selectionString(entry.displayName) || undefined,
            version,
          },
        });
      }
    }
  }
  return selections;
}

export function pluginConfigStatus(
  plugin: InstalledPlugin | undefined,
  envStatus?: Record<string, EnvVarStatus>,
  settingsValues?: PluginSettingValue[],
): PluginConfigStatus {
  if (!plugin) {
    return {
      env: [],
      settings: [],
      missingRequired: [],
      unset: [],
      missing: false,
      hasRequirements: false,
    };
  }
  const settingMap = new Map(
    (settingsValues ?? []).map((item) => [item.key, item.set]),
  );
  const requiredSettings = new Map(
    (plugin.requires?.settings ?? []).map((item) => [item.key, Boolean(item.required)]),
  );
  const env = (plugin.requires?.env ?? []).map((item) => ({
    key: item.key,
    required: Boolean(item.required),
    secret: Boolean(item.secret),
    description: item.description,
    set: envStatus ? envStatus[item.key]?.set === true : undefined,
  }));
  const settings = (plugin.settings ?? []).map((item) => ({
    key: item.key,
    label: item.label,
    required: requiredSettings.get(item.key) ?? false,
    secret: item.secret,
    hint: item.hint,
    set: settingMap.has(item.key) ? settingMap.get(item.key) : undefined,
  }));
  for (const requirement of plugin.requires?.settings ?? []) {
    if (settings.some((item) => item.key === requirement.key)) continue;
    settings.push({
      key: requirement.key,
      label: requirement.description || requirement.key,
      required: Boolean(requirement.required),
      secret: requirement.secret,
      hint: requirement.description,
      set: settingMap.has(requirement.key) ? settingMap.get(requirement.key) : undefined,
    });
  }
  const missingRequired = [
    ...env
      .filter((item) => item.required && item.set === false)
      .map((item) => item.key),
    ...settings
      .filter((item) => item.required && item.set === false)
      .map((item) => item.key),
  ];
  const uniqueMissing = [...new Set(missingRequired)];
  const unset = [
    ...new Set(
      settings
        .filter((item) => item.set === false && !uniqueMissing.includes(item.key))
        .map((item) => item.key),
    ),
  ];
  return {
    env,
    settings,
    missingRequired: uniqueMissing,
    unset,
    missing: uniqueMissing.length > 0 || unset.length > 0,
    hasRequirements: env.length > 0 || settings.length > 0,
  };
}

export function packageSearchTerms(
  pkg: MarketPackageView,
  sources: MarketSource[],
) {
  const source = sourceFor(pkg.sourceId, sources);
  const plugin = pkg.installedPlugin;
  const terms: Array<string | undefined> = [
    pkg.id,
    pkg.name,
    pkg.description,
    pkg.category,
    pkg.author,
    pkg.version,
    pkg.revision,
    pkg.directory,
    source.name,
    source.repository,
    source.ref,
    sourceKindLabel(source.kind),
    ...pkg.components.flatMap((component) => [
      component.name,
      component.path,
      component.description,
      componentLabel(component.kind),
      effectLabel(component.effect),
    ]),
    ...pkg.dependencies.flatMap((dependency) => [
      dependency.name,
      dependency.hint,
      dependencyKindLabel(dependency.kind),
    ]),
    ...pkg.requires.flatMap((requirement) => [
      ...(requirement.permissions ?? []),
      requirement.versionConstraint,
      requirement.entry?.entryId,
      requirement.entry?.displayName,
      requirement.entry?.version,
      requirement.optional ? "可选" : "必需",
    ]),
    ...pkg.variants.flatMap((variant) => [
      variant.host,
      variant.path,
      variant.version,
    ]),
  ];
  if (plugin) {
    terms.push(
      plugin.id,
      plugin.name,
      plugin.description,
      plugin.version,
      plugin.directory,
      plugin.command,
      plugin.entrypoint,
      plugin.runtime,
      plugin.kind,
      plugin.family?.id,
      plugin.family?.name,
      "应用解析",
      plugin.resolveApp?.command,
      "协议描述符",
      plugin.descriptor?.command,
      "上下文",
      plugin.context?.search,
      plugin.context?.read,
      plugin.context?.publish,
      ...(plugin.actions ?? []).flatMap((action) => [
        action.id,
        action.name,
        action.description,
        action.command,
        action.effect,
        action.guard,
        action.cli?.namespace,
        action.cli?.action,
        ...(action.resourceInputs ?? []).flatMap((input) => [
          input.name,
          input.accepts,
          input.description,
        ]),
      ]),
      ...(plugin.commands ?? []).flatMap((command) => [
        command.name,
        command.description,
      ]),
      ...(plugin.decoders ?? []).flatMap((decoder) => [
        decoder.id,
        decoder.command,
        decoder.schemaPath,
        decoder.contextSchema,
        decoder.streamCommand,
      ]),
      ...(plugin.sources ?? []).flatMap((item) => [
        item.id,
        item.kind,
        item.name,
        item.repository,
        item.directory,
        item.description,
      ]),
      ...(plugin.environment?.options ?? []),
      plugin.environment?.command,
      ...(plugin.migrations ?? []).flatMap((migration) => [
        migration.id,
        migration.name,
        migration.command,
        "迁移",
      ]),
      ...(plugin.requires?.env ?? []).flatMap((item) => [
        item.key,
        item.description,
      ]),
      ...(plugin.requires?.settings ?? []).flatMap((item) => [
        item.key,
        item.description,
      ]),
      ...(plugin.settings ?? []).flatMap((item) => [
        item.key,
        item.label,
        item.hint,
      ]),
    );
  }
  return terms.filter(
    (value): value is string => typeof value === "string" && value.length > 0,
  );
}

export function packageMatches(
  pkg: MarketPackageView,
  needle: string,
  sources: MarketSource[],
) {
  const tokens = needle.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (!tokens.length) return true;
  const haystack = packageSearchTerms(pkg, sources).join("\n").toLowerCase();
  return tokens.every((token) => haystack.includes(token));
}

export function groupComponents(pkg: MarketPackage) {
  return MARKET_COMPONENT_KINDS
    .map((kind) => ({
      kind,
      label: componentLabel(kind),
      components: pkg.components.filter((component) => component.kind === kind),
    }))
    .filter((group) => group.components.length > 0);
}

export function capabilitySummary(pkg: MarketPackageView) {
  const groups = groupComponents(pkg);
  if (!groups.length) {
    return pkg.installedPlugin?.kind === "cli" ? "CLI" : "未声明能力";
  }
  return groups
    .map((group) =>
      group.kind === "cli"
        ? group.components.length > 1
          ? `${group.components.length} 个 CLI`
          : "CLI"
        : `${group.components.length} 个${group.label}`,
    )
    .join(" · ");
}

export function installedPackageView(
  pkg: MarketPackage,
  plugins: InstalledPlugin[],
  workspace?: Workspace,
  envStatus?: Record<string, EnvVarStatus>,
  settingsStatus: Record<string, PluginSettingValue[]> = {},
): MarketPackageView {
  const plugin = plugins.find((candidate) => candidate.id === pkg.id);
  const selections = workspacePluginSelections(workspace, plugins);
  const workspaceSelection =
    selections.get(pkg.id)
    ?? [...selections.values()].find(
      (candidate) => candidate.entry.entryId === pkg.id,
    );
  return {
    ...pkg,
    category: pkg.category || plugin?.family?.name || "",
    components: plugin
      ? mergeComponents(pkg.components, installedPluginComponents(plugin))
      : pkg.components,
    installed: Boolean(plugin),
    installedPlugin: plugin,
    workspaceEnabled: pluginEnabledInWorkspace(
      plugin,
      workspace,
      workspaceSelection,
    ),
    workspaceSelection,
    config: plugin
      ? pluginConfigStatus(plugin, envStatus, settingsStatus[plugin.id])
      : undefined,
  };
}

export function installedPluginPackage(
  plugin: InstalledPlugin,
  workspace?: Workspace,
  envStatus?: Record<string, EnvVarStatus>,
  settingsStatus: Record<string, PluginSettingValue[]> = {},
  origin?: Pick<CatalogEntryRef, "sourceId" | "revision">,
): MarketPackageView {
  const selection = workspacePluginSelections(workspace, [plugin]).get(plugin.id);
  return {
    id: plugin.id,
    sourceId: origin?.sourceId || "local",
    name: plugin.name || plugin.id,
    description: plugin.description,
    category: plugin.family?.name ?? "",
    author: "",
    version: plugin.version,
    directory: plugin.directory,
    manifests: [],
    variants: [],
    revision: origin?.revision ?? "",
    components: installedPluginComponents(plugin),
    dependencies: [],
    requires: [],
    metadata: {},
    sourceUrl: "",
    installedPlugin: plugin,
    installed: true,
    workspaceEnabled: pluginEnabledInWorkspace(plugin, workspace, selection),
    workspaceSelection: selection,
    config: pluginConfigStatus(plugin, envStatus, settingsStatus[plugin.id]),
  };
}

export function groupPackagesBySource(
  packages: MarketPackageView[],
  sources: MarketSource[],
  sourceIdOf?: (pkg: MarketPackageView) => string,
): MarketSourceGroup[] {
  const grouped = new Map<string, MarketPackageView[]>();
  for (const pkg of packages) {
    const sourceId = sourceIdOf ? sourceIdOf(pkg) : pkg.sourceId;
    const items = grouped.get(sourceId) ?? [];
    items.push(pkg);
    grouped.set(sourceId, items);
  }
  return [...grouped.entries()]
    .map(([sourceId, items]) => ({
      source: sourceFor(sourceId, sources),
      packages: items,
    }))
    .sort(
      (left, right) =>
        left.source.name.localeCompare(right.source.name, "zh-CN")
        || left.source.id.localeCompare(right.source.id),
    );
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
