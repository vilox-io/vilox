import { call } from "../../bridge";
import { readEngineText } from "../../report-download";
import type {
  CaseEntry,
  CatalogEntryDetail,
  CatalogEntryRef,
  CatalogPlan,
  CatalogSource,
  CatalogSourceInfo,
  MethodParams,
  PublishPreview,
  PublishResult,
  RunBindings,
} from "../../generated/protocol";
import sampleCheck from "../../../../work/market/t01/sample-check.json";
import samplePlan from "../../../../work/market/t01/sample-plan.json";
import samplePlanConflict from "../../../../work/market/t01/sample-plan-conflict.json";

export type MarketKind = CatalogEntryRef["kind"];
export type MarketMode = "mock" | "real";
export type PublishStatus = PublishResult["status"];
type CatalogPlanRequest = MethodParams<"catalog.plan">;

export interface MarketEntryDetail {
  entry: CatalogEntryRef;
  metadataAvailable: boolean;
  author: string;
  apps: string[];
  platforms: string[];
  description: string;
  files: string[];
  dependencies: CatalogEntryRef[];
  environments: string[];
  latestRevision?: string;
  updateSummary?: string;
}

export interface MarketCheckResult {
  entry: CatalogEntryRef;
  status: "current" | "update" | "unreadable" | "removed";
  reason: string;
}

export interface PublishRecord extends PublishResult {
  id: string;
  title: string;
  kind: MarketKind;
  entry: CatalogEntryRef;
  targetSource: CatalogSource;
  createdAt: string;
}

export const MARKET_MODE: MarketMode = import.meta.env.VITE_VILOX_MARKET_MODE === "real" ? "real" : "mock";

const plan = samplePlan as CatalogPlan;
const conflictPlan = samplePlanConflict as CatalogPlan;
const checks = sampleCheck as MarketCheckResult[];

const entryPool = new Map<string, CatalogEntryRef>();
for (const source of [
  ...plan.items.map(item => item.entry),
  ...conflictPlan.items.map(item => item.entry),
  ...checks.map(item => item.entry),
]) {
  entryPool.set(entryKey(source), source);
}

const sourceLabels: Record<string, string> = {
  "team-cases": "团队用例库",
  "team-plugins": "团队插件源",
  "team-resources": "协议资源库",
};

export const PUBLISH_SOURCES: CatalogSource[] = [
  {
    sourceId: "team-plugins",
    kind: "gitlab-skill",
    repository: "https://anthropic.com/vilox/market/plugins",
    branch: "main",
    manifestPath: ".claude-plugin/marketplace.json",
    enabled: true,
  },
  {
    sourceId: "team-resources",
    kind: "gitlab-resources",
    repository: "https://anthropic.com/vilox/market/resources",
    branch: "main",
    manifestPath: "resources.json",
    enabled: true,
  },
  {
    sourceId: "team-cases",
    kind: "gitlab-cases",
    repository: "https://anthropic.com/vilox/market/cases",
    branch: "main",
    manifestPath: "cases.json",
    enabled: true,
  },
];

const detailByKey: Record<string, Omit<MarketEntryDetail, "entry" | "metadataAvailable">> = {
  "team-cases\u0000case\u0000ad-feed-exposure": {
    author: "广告质量组",
    apps: ["哔哩哔哩", "KNTR"],
    platforms: ["Android", "iOS", "HarmonyOS"],
    description: "验证 Feed 广告首刷、翻页和曝光上报链路，覆盖广告卡展示与计费字段。",
    files: [
      "cases/ad-feed-exposure.vilox.ts",
      "mocks/feed.json",
      "fixtures/feed-expected.json",
      ".migration.json",
    ],
    dependencies: [],
    environments: ["Android 10+", "iOS 16+", "HarmonyOS NEXT"],
    latestRevision: "32728ac0e6d6b52a269760e488b1458a8d011b67",
    updateSummary: "新增推荐卡改写断言，补充 Feed 二刷曝光上报检查。",
  },
  "team-cases\u0000case\u0000feed-ad-v2": {
    author: "广告增长组",
    apps: ["哔哩哔哩"],
    platforms: ["Android", "iOS"],
    description: "Feed 广告 V2 曝光与推荐卡编排回归，要求广告插件 2.5.0。",
    files: ["cases/feed-ad-v2.vilox.ts", "mocks/feed-v2.json", "fixtures/ad-v2.json"],
    dependencies: [],
    environments: ["Android 11+", "iOS 16+"],
  },
  "team-cases\u0000case\u0000feed-ad-baseline": {
    author: "广告质量组",
    apps: ["哔哩哔哩"],
    platforms: ["Android"],
    description: "固定广告插件 2.4.1 的 Feed 曝光基线，用于版本兼容性对照。",
    files: ["cases/feed-ad-baseline.vilox.ts", "fixtures/baseline.json"],
    dependencies: [],
    environments: ["Android 10+"],
  },
  "team-cases\u0000case\u0000feed-wise-audit": {
    author: "数据质量组",
    apps: ["哔哩哔哩"],
    platforms: ["Android", "iOS"],
    description: "检查 Feed 曝光上报中的 Wise 字段、批次标识与事件顺序。",
    files: ["cases/feed-wise-audit.vilox.ts", "fixtures/wise.json"],
    dependencies: [],
    environments: ["Android 10+", "iOS 16+"],
  },
  "team-plugins\u0000plugin\u0000bilibili-protocol": {
    author: "客户端基础设施组",
    apps: ["哔哩哔哩", "KNTR"],
    platforms: ["Android", "iOS", "HarmonyOS"],
    description: "B 站 gRPC 协议解码与协议资源挂载插件，为广告用例提供结构化响应。",
    files: ["plugin.json", "bin/vilox-bilibili-protocol", "README.md"],
    dependencies: [],
    environments: ["Vilox Engine 1.1+", "bapis build-pinned"],
  },
  "team-plugins\u0000plugin\u0000bilibili-ad": {
    author: "广告客户端组",
    apps: ["哔哩哔哩"],
    platforms: ["Android", "iOS", "HarmonyOS"],
    description: "Feed、搜索、Story 与回复场景广告用例适配插件。",
    files: ["plugin.json", "bin/vilox-bilibili-ad", "README.md"],
    dependencies: [],
    environments: ["Vilox Engine 1.1+", "广告插件 2.4.1 或 2.5.0"],
  },
  "team-resources\u0000resource\u0000bapis": {
    author: "协议平台组",
    apps: ["哔哩哔哩", "KNTR"],
    platforms: ["Android", "iOS", "HarmonyOS"],
    description: "构建时固定的 B 站接口协议描述与响应 schema 资源。",
    files: ["resources/bapis.json", "resources/manifest.json"],
    dependencies: [],
    environments: ["follow-build 资源策略"],
  },
};

const catalogDetails = new Map<string, MarketEntryDetail>();

function refFor(sourceId: string, kind: MarketKind, entryId: string) {
  return [...entryPool.values()].find(entry =>
    entry.sourceId === sourceId && entry.kind === kind && entry.entryId === entryId
  );
}

const exposureCase = refFor("team-cases", "case", "ad-feed-exposure");
const v2Case = refFor("team-cases", "case", "feed-ad-v2");
const baselineCase = refFor("team-cases", "case", "feed-ad-baseline");
const wiseCase = refFor("team-cases", "case", "feed-wise-audit");
const protocolPlugin = refFor("team-plugins", "plugin", "bilibili-protocol");
const adPlugin = refFor("team-plugins", "plugin", "bilibili-ad");
const bapis = refFor("team-resources", "resource", "bapis");

if (exposureCase) detailByKey[entryKey(exposureCase)].dependencies = [protocolPlugin, bapis].filter(Boolean) as CatalogEntryRef[];
if (v2Case) detailByKey[entryKey(v2Case)].dependencies = [adPlugin].filter(Boolean) as CatalogEntryRef[];
if (baselineCase) detailByKey[entryKey(baselineCase)].dependencies = [adPlugin].filter(Boolean) as CatalogEntryRef[];
if (wiseCase) detailByKey[entryKey(wiseCase)].dependencies = [protocolPlugin].filter(Boolean) as CatalogEntryRef[];
if (protocolPlugin) detailByKey[entryKey(protocolPlugin)].dependencies = [bapis].filter(Boolean) as CatalogEntryRef[];

const runBindings: RunBindings = {
  plugins: [protocolPlugin, adPlugin].filter(Boolean) as CatalogEntryRef[],
  resources: [
    {
      input: "bilibili-protocol:grpc.decode/schema",
      entryRef: bapis!,
      versionPolicy: "follow-build",
      resolvedRevision: bapis!.revision,
    },
  ],
  cases: [exposureCase!],
};

const seedPublishes: PublishRecord[] = [
  {
    id: "publish-draft-feed",
    title: "Feed 广告曝光回归 1.3.0",
    kind: "case",
    entry: exposureCase!,
    targetSource: PUBLISH_SOURCES[2],
    createdAt: "2026-12-07T08:20:00Z",
    status: "draft",
  },
  {
    id: "publish-merged-protocol",
    title: "B 站协议解码 0.1.0",
    kind: "plugin",
    entry: protocolPlugin!,
    targetSource: PUBLISH_SOURCES[0],
    commit: "6cf7d3818a5c92e4f0d07b31f18c6a49d2b874e5",
    mergeRequest: "!184",
    createdAt: "2026-12-06T11:42:00Z",
    status: "merged",
  },
  {
    id: "publish-closed-bapis",
    title: "bapis 协议资源修订",
    kind: "resource",
    entry: bapis!,
    targetSource: PUBLISH_SOURCES[1],
    createdAt: "2026-12-05T15:08:00Z",
    status: "closed",
  },
];

export function entryKey(entry: Pick<CatalogEntryRef, "sourceId" | "kind" | "entryId">) {
  return `${entry.sourceId}\u0000${entry.kind}\u0000${entry.entryId}`;
}

export function entryDetail(entry: CatalogEntryRef): MarketEntryDetail {
  const real = MARKET_MODE === "real" ? catalogDetails.get(entryKey(entry)) : undefined;
  if (real) return real;
  const detail = detailByKey[entryKey(entry)];
  return {
    entry,
    metadataAvailable: Boolean(detail),
    author: detail?.author ?? "",
    apps: detail?.apps ?? [],
    platforms: detail?.platforms ?? [],
    description: detail?.description ?? "目录尚未提供简介。",
    files: detail?.files ?? [],
    dependencies: detail?.dependencies ?? [],
    environments: detail?.environments ?? [],
    latestRevision: detail?.latestRevision,
    updateSummary: detail?.updateSummary,
  };
}

function entryFromCatalog(detail: CatalogEntryDetail): MarketEntryDetail {
  const entry: CatalogEntryRef = {
    sourceId: detail.sourceId,
    kind: detail.kind,
    entryId: detail.entryId,
    revision: detail.revision,
    displayName: detail.displayName,
    version: detail.version || undefined,
  };
  const metadata = detail.metadata ?? {};
  const stringList = (value: unknown) =>
    Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [];
  const dependencies = detail.requires.flatMap(requirement =>
    requirement.entry ? [requirement.entry] : []
  );
  const files = [...new Set([
    ...detail.components.map(component => component.path),
    ...detail.variants.map(variant => variant.path),
  ])];
  const result: MarketEntryDetail = {
    entry,
    metadataAvailable: true,
    author: detail.author,
    apps: stringList(metadata.apps),
    platforms: stringList(metadata.platforms),
    description: detail.description || "目录尚未提供简介。",
    files,
    dependencies,
    environments: stringList(metadata.environments),
    latestRevision: detail.revision,
    updateSummary:
      typeof metadata.updateSummary === "string" ? metadata.updateSummary : undefined,
  };
  catalogDetails.set(entryKey(entry), result);
  return result;
}

async function planningDetail(entry: CatalogEntryRef) {
  if (MARKET_MODE === "mock") return entryDetail(entry);
  const cached = catalogDetails.get(entryKey(entry));
  if (cached) return cached;
  const detail = await call("catalog.get", "", {
    sourceId: entry.sourceId,
    kind: entry.kind,
    entryId: entry.entryId,
    revision: entry.revision,
  });
  return entryFromCatalog(detail);
}

export function sourceLabel(sourceId: string) {
  return sourceLabels[sourceId] ?? sourceId;
}

export async function listMarketEntries(kind: MarketKind, search = "") {
  if (MARKET_MODE === "real") {
    const entries = await call("catalog.list", "", { kind, search });
    return entries.map(entryFromCatalog);
  }
  const needle = search.trim().toLowerCase();
  return [...entryPool.values()]
    .filter(entry => entry.kind === kind)
    .filter(entry => {
      if (!needle) return true;
      const detail = entryDetail(entry);
      return [
        entry.displayName,
        entry.entryId,
        entry.version,
        detail.description,
        detail.author,
        ...detail.apps,
      ].filter(Boolean).join(" ").toLowerCase().includes(needle);
    })
    .map(entryDetail);
}

function dependencyPlan(detail: MarketEntryDetail): CatalogPlanRequest["items"] {
  const entry = detail.entry;
  return [
    { entry, action: entry.kind === "resource" ? "mount" as const : "install" as const },
    ...detail.dependencies.map(dependency => ({
      entry: dependency,
      action: dependency.kind === "resource" ? "mount" as const : "install" as const,
    })),
  ];
}

function bindingsFor(items: CatalogPlanRequest["items"]) {
  const keys = new Set(items.map(item => entryKey(item.entry)));
  return plan.bindings.filter(binding => keys.has(entryKey(binding.entryRef)));
}

export async function planInstall(workspace: string, entry: CatalogEntryRef) {
  const detail = await planningDetail(entry);
  const items = dependencyPlan(detail);
  if (MARKET_MODE === "real") {
    return call("catalog.plan", workspace, { items, bindings: bindingsFor(items) });
  }
  if (entryKey(entry) === entryKey(v2Case!)) return conflictPlan;
  if (entryKey(entry) === entryKey(exposureCase!)) return plan;
  if (entryKey(entry) === entryKey(baselineCase!)) {
    return {
      items: conflictPlan.items.filter(item => entryKey(item.entry) === entryKey(baselineCase!) || entryKey(item.entry) === entryKey(adPlugin!)),
      bindings: [],
    };
  }
  return {
    items: items.map(item => ({
      entry: item.entry,
      toRevision: item.entry.revision,
      action: item.action,
      conflicts: [],
      missingPermissions: [],
    })),
    bindings: bindingsFor(items),
  };
}

export async function planUpgrade(workspace: string, entry: CatalogEntryRef) {
  const detail = await planningDetail(entry);
  const target = {
    ...entry,
    revision: detail.latestRevision ?? entry.revision,
  };
  const items: CatalogPlanRequest["items"] = [{ entry: target, action: "upgrade" }];
  if (MARKET_MODE === "real") {
    return call("catalog.plan", workspace, { items, bindings: bindingsFor(items) });
  }
  return {
    items: [{
      entry: target,
      fromRevision: entry.revision,
      toRevision: target.revision,
      action: "upgrade" as const,
      conflicts: [],
      missingPermissions: [],
    }],
    bindings: bindingsFor(items),
  };
}

export async function applyMarketPlan(workspace: string, value: CatalogPlan) {
  if (MARKET_MODE === "real") return call("catalog.apply", workspace, { plan: value });
  const hasPublish = value.items.some(item => item.action === "publish");
  return {
    plan: value,
    publishResult: hasPublish ? { status: "draft" as const, mergeRequest: "!188" } : undefined,
  };
}

export async function checkMarketUpdates(workspace: string) {
  if (MARKET_MODE === "real") return call("catalog.check", workspace, {});
  return checks;
}

export function publishPreview(entry: CatalogEntryRef, targetSource: CatalogSource): PublishPreview {
  const detail = entryDetail(entry);
  return {
    targetSource,
    files: detail.files.map(path => ({
      path,
      change: path === ".migration.json" ? "add" : "modify",
    })),
    branchRules: [
      `从 ${targetSource.branch} 创建 feature/market-${entry.entryId}`,
      "推送后创建 Draft MR",
      "合并前必须通过目录清单与依赖检查",
    ],
    writer: {
      id: "local-studio-user",
      name: "当前 Vilox 用户",
    },
  };
}

export interface WorkspaceCasePackage {
  packageId: string;
  title: string;
  platforms: string[];
  files: CaseEntry[];
}

export async function listWorkspaceCasePackages(workspace: string): Promise<WorkspaceCasePackage[]> {
  const entries = await call("case.list", workspace, {}) as CaseEntry[];
  const groups = new Map<string, WorkspaceCasePackage>();
  for (const entry of entries) {
    if (!entry.publishable || !entry.packageId) continue;
    const group = groups.get(entry.packageId) ?? {
      packageId: entry.packageId,
      title: entry.packageId,
      platforms: [],
      files: [],
    };
    group.files.push(entry);
    if (entry.title && group.title === entry.packageId) group.title = entry.title;
    for (const platform of entry.platforms ?? []) {
      if (!group.platforms.includes(platform)) group.platforms.push(platform);
    }
    groups.set(entry.packageId, group);
  }
  return [...groups.values()].sort((a, b) => a.packageId.localeCompare(b.packageId));
}

export async function listCatalogSources(): Promise<CatalogSourceInfo[]> {
  return await call("catalog.sources", "", {}) as CatalogSourceInfo[];
}

export function publishSourcesForKind(sources: CatalogSourceInfo[], kind: MarketKind): CatalogSourceInfo[] {
  return sources.filter(source => !source.error && (source.publishes ?? []).includes(kind));
}

export async function planPublish(

  workspace: string,
  entry: CatalogEntryRef,
  preview: PublishPreview,
) {
  const items: CatalogPlanRequest["items"] = [{ entry, action: "publish" }];
  if (MARKET_MODE === "real") {
    return call("catalog.plan", workspace, { items, bindings: [], publishPreview: preview });
  }
  return {
    items: [{
      entry,
      action: "publish" as const,
      conflicts: [],
      missingPermissions: [],
    }],
    bindings: [],
    publishPreview: preview,
  };
}

const publishKey = "vilox.market.publishes";

export function loadPublishRecords() {
  const raw = localStorage.getItem(publishKey);
  return raw ? JSON.parse(raw) as PublishRecord[] : seedPublishes;
}

export function appendPublishRecord(record: PublishRecord) {
  const records = [record, ...loadPublishRecords()];
  localStorage.setItem(publishKey, JSON.stringify(records));
  return records;
}

export async function loadRunBindings(workspace: string, runId: string) {
  if (MARKET_MODE === "real") {
    return JSON.parse(await readEngineText(workspace, `runs/${runId}/bindings.json`)) as RunBindings;
  }
  return runBindings;
}
