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

export type MarketKind = CatalogEntryRef["kind"];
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

const catalogDetails = new Map<string, MarketEntryDetail>();
const catalogSourceNames = new Map<string, string>();

export function entryKey(entry: Pick<CatalogEntryRef, "sourceId" | "kind" | "entryId">) {
  return `${entry.sourceId}\u0000${entry.kind}\u0000${entry.entryId}`;
}

export function entryDetail(entry: CatalogEntryRef): MarketEntryDetail {
  const cached = catalogDetails.get(entryKey(entry));
  if (cached) return cached;
  return {
    entry,
    metadataAvailable: false,
    author: "",
    apps: [],
    platforms: [],
    description: "目录尚未提供简介。",
    files: [],
    dependencies: [],
    environments: [],
  };
}

export function publishPreview(entry: CatalogEntryRef, targetSource: CatalogSource): PublishPreview {
  const detail = catalogDetails.get(entryKey(entry));
  return {
    targetSource,
    files: (detail?.files ?? []).map(path => ({
      path,
      change: "modify" as const,
    })),
    branchRules: [],
    writer: {
      id: "local-studio-user",
      name: "当前用户",
    },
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
  return catalogSourceNames.get(sourceId) ?? sourceId;
}

export async function listMarketEntries(kind: MarketKind, search = "", workspace = "") {
  const entries = await call("catalog.list", workspace, { kind, search });
  return entries.map(entryFromCatalog);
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

export async function planInstall(workspace: string, entry: CatalogEntryRef) {
  const detail = await planningDetail(entry);
  const items = dependencyPlan(detail);
  return call("catalog.plan", workspace, { items, bindings: [] });
}

export async function planUpgrade(workspace: string, entry: CatalogEntryRef) {
  const detail = await planningDetail(entry);
  const target = {
    ...entry,
    revision: detail.latestRevision ?? entry.revision,
  };
  const items: CatalogPlanRequest["items"] = [{ entry: target, action: "upgrade" }];
  return call("catalog.plan", workspace, { items, bindings: [] });
}

export async function applyMarketPlan(workspace: string, value: CatalogPlan) {
  return call("catalog.apply", workspace, { plan: value });
}

export async function checkMarketUpdates(workspace: string) {
  return call("catalog.check", workspace, {});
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

export async function listCatalogSources(workspace: string): Promise<CatalogSourceInfo[]> {
  const sources = await call("catalog.sources", workspace, {}) as CatalogSourceInfo[];
  for (const source of sources) {
    if (source.name) catalogSourceNames.set(source.sourceId, source.name);
  }
  return sources;
}

export async function getCaseSource(workspace: string) {
  const [sources, binding] = await Promise.all([
    listCatalogSources(""),
    call("catalog.caseSource.get", workspace, {}),
  ]);
  const caseSources = sources.filter(source => source.kind === "case");
  return {
    hasSources: caseSources.length > 0,
    bound: caseSources.find(source => source.sourceId === binding.sourceId),
  };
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
  return call("catalog.plan", workspace, { items, bindings: [], publishPreview: preview });
}

const publishKey = "vilox.market.publishes";

export function loadPublishRecords() {
  const raw = localStorage.getItem(publishKey);
  return raw ? JSON.parse(raw) as PublishRecord[] : [];
}

export function appendPublishRecord(record: PublishRecord) {
  const records = [record, ...loadPublishRecords()];
  localStorage.setItem(publishKey, JSON.stringify(records));
  return records;
}

export async function loadRunBindings(workspace: string, runId: string) {
  return JSON.parse(await readEngineText(workspace, `runs/${runId}/bindings.json`)) as RunBindings;
}
