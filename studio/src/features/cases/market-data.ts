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
  ResourceBinding,
  RunBindings,
} from "../../generated/protocol";

export type MarketKind = CatalogEntryRef["kind"];
export type PublishStatus = PublishResult["status"];
type CatalogPlanRequest = MethodParams<"catalog.plan">;

export interface MarketRequirement {
  entry: CatalogEntryRef;
  kind: CatalogEntryRef["kind"];
  sourceId: string;
  entryId: string;
  versionConstraint?: string;
  revision?: string;
  as?: string;
  policy?: ResourceBinding["versionPolicy"];
  actions: string[];
  optional: boolean;
  permissions: string[];
}

export interface MarketEntryDetail {
  entry: CatalogEntryRef;
  metadataAvailable: boolean;
  author: string;
  apps: string[];
  appName?: string;
  platforms: string[];
  businessDirectory?: string;
  packageDirectory?: string;
  description: string;
  files: string[];
  dependencies: CatalogEntryRef[];
  requirements: MarketRequirement[];
  environments: string[];
  latestRevision?: string;
  updateSummary?: string;
}

export interface MarketCheckResult {
  entry: CatalogEntryRef;
  status: "current" | "update" | "unreadable" | "removed";
  reason: string;
}

export interface WorkspaceCaseSelectionEntry {
  entry: CatalogEntryRef;
  dependencies: CatalogEntryRef[];
  enabled: boolean;
  installBaseline?: string;
}

export interface WorkspaceCaseState {
  cases: WorkspaceCaseSelectionEntry[];
  bindings: ResourceBinding[];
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
const catalogKindDirectories: Record<MarketKind, string> = {
  plugin: "plugins",
  case: "cases",
  resource: "assets",
};
const catalogManifestNames: Record<MarketKind, string> = {
  plugin: "plugin.json",
  case: "case.json",
  resource: "asset.json",
};

function catalogSourceSupportsKind(
  source: Pick<CatalogSourceInfo, "kind">,
  kind: MarketKind,
) {
  return source.kind === "repository" || source.kind === kind;
}

function joinCatalogPath(...parts: string[]) {
  return parts
    .flatMap(part => part.split("/"))
    .filter(segment => segment.length > 0 && segment !== ".")
    .join("/");
}

function workspaceKey(workspace: string) {
  return `${workspace.trim()}\u0000`;
}

function requireWorkspace(workspace: string) {
  const value = workspace.trim();
  if (!value) throw new Error("WORKSPACE_REQUIRED");
  return value;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function stringValue(value: unknown) {
  return typeof value === "string" ? value : "";
}

function stringList(value: unknown) {
  return Array.isArray(value)
    ? value.filter((item): item is string => typeof item === "string")
    : [];
}

function isCatalogKind(value: unknown): value is CatalogEntryRef["kind"] {
  return value === "plugin" || value === "resource" || value === "case";
}

function isVersionPolicy(value: unknown): value is ResourceBinding["versionPolicy"] {
  return value === "fixed" || value === "track-branch" || value === "follow-build";
}

function catalogEntryRef(value: unknown): CatalogEntryRef | undefined {
  if (!isRecord(value)) return undefined;
  if (
    typeof value.sourceId !== "string"
    || !isCatalogKind(value.kind)
    || typeof value.entryId !== "string"
    || typeof value.revision !== "string"
  ) {
    return undefined;
  }
  const entry: CatalogEntryRef = {
    sourceId: value.sourceId,
    kind: value.kind,
    entryId: value.entryId,
    revision: value.revision,
  };
  if (typeof value.packageDigest === "string") entry.packageDigest = value.packageDigest;
  if (typeof value.displayName === "string") entry.displayName = value.displayName;
  if (typeof value.version === "string") entry.version = value.version;
  return entry;
}

function resourceBinding(value: unknown): ResourceBinding | undefined {
  if (!isRecord(value) || typeof value.input !== "string" || !value.input) return undefined;
  if (!isVersionPolicy(value.versionPolicy)) return undefined;
  const entryRef = catalogEntryRef(value.entryRef);
  if (!entryRef || entryRef.kind !== "resource") return undefined;
  const binding: ResourceBinding = {
    input: value.input,
    entryRef,
    versionPolicy: value.versionPolicy,
  };
  if (typeof value.resolvedRevision === "string") {
    binding.resolvedRevision = value.resolvedRevision;
  }
  return binding;
}

function requirementFromCatalog(
  { entry, requirement, optional, permissions, versionConstraint }: CatalogEntryDetail["requires"][number],
): MarketRequirement | undefined {
  if (!entry) return undefined;
  return {
    entry,
    kind: entry.kind,
    sourceId: entry.sourceId,
    entryId: entry.entryId,
    versionConstraint: requirement?.version ?? versionConstraint,
    revision: requirement?.revision || entry.revision || undefined,
    as: requirement?.as,
    policy: requirement?.policy,
    actions: requirement?.actions ?? [],
    optional: optional === true,
    permissions: permissions ?? [],
  };
}

export function publishTargetSource(
  source: CatalogSourceInfo,
  kind: MarketKind,
  entryId: string,
): CatalogSource {
  const directory = source.kind === "repository"
    ? joinCatalogPath(source.directory || ".", catalogKindDirectories[kind])
    : joinCatalogPath(source.directory || catalogKindDirectories[kind]);
  return {
    sourceId: source.sourceId,
    kind,
    repository: source.repository,
    branch: source.ref,
    manifestPath: joinCatalogPath(directory, entryId, catalogManifestNames[kind]),
    enabled: true,
  };
}

export function entryKey(entry: Pick<CatalogEntryRef, "sourceId" | "kind" | "entryId">) {
  return `${entry.sourceId}\u0000${entry.kind}\u0000${entry.entryId}`;
}

export function entryDetail(entry: CatalogEntryRef, workspace = ""): MarketEntryDetail {
  const cached = workspace
    ? catalogDetails.get(workspaceKey(workspace) + entryKey(entry))
    : undefined;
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
    requirements: [],
    environments: [],
  };
}

function publishRequestPreview(targetSource: CatalogSource): PublishPreview {
  return {
    targetSource,
    files: [],
    branchRules: [],
    writer: {
      id: "target-source",
      name: "target-source",
    },
  };
}

function entryFromCatalog(workspace: string, detail: CatalogEntryDetail): MarketEntryDetail {
  const entry: CatalogEntryRef = {
    sourceId: detail.sourceId,
    kind: detail.kind,
    entryId: detail.entryId,
    revision: detail.revision,
    displayName: detail.displayName,
    version: detail.version || undefined,
  };
  const metadata = detail.metadata ?? {};
  const requirements = (detail.requires ?? [])
    .map(requirementFromCatalog)
    .filter((requirement): requirement is MarketRequirement => Boolean(requirement));
  const dependencies = requirements.map(requirement => requirement.entry);
  const files = [...new Set([
    ...detail.components.map(component => component.path),
    ...detail.variants.map(variant => variant.path),
  ])];
  const caseComponent = detail.components.find(component => component.type === "case");
  const packageDirectory = caseComponent?.path
    ? caseComponent.path.split("/").slice(0, -1).join("/")
    : "";
  const businessDirectory =
    stringValue(metadata.businessDirectory).trim()
    || stringValue(metadata.directory).trim()
    || undefined;
  const result: MarketEntryDetail = {
    entry,
    metadataAvailable: true,
    author: detail.author,
    apps: stringList(metadata.apps),
    appName: stringValue(metadata.appName).trim() || undefined,
    platforms: stringList(metadata.platforms),
    businessDirectory,
    packageDirectory: packageDirectory || undefined,
    description: detail.description || "目录尚未提供简介。",
    files,
    dependencies,
    requirements,
    environments: stringList(metadata.environments),
    latestRevision: detail.revision,
    updateSummary:
      typeof metadata.updateSummary === "string" ? metadata.updateSummary : undefined,
  };
  catalogDetails.set(workspaceKey(workspace) + entryKey(entry), result);
  return result;
}

async function latestDetail(workspace: string, entry: CatalogEntryRef) {
  const owner = requireWorkspace(workspace);
  const entries = await call("catalog.list", owner, {
    sourceId: entry.sourceId,
    kind: entry.kind,
  });
  const current = entries.find(candidate => candidate.entryId === entry.entryId);
  if (!current) throw new Error("CATALOG_ENTRY_NOT_FOUND");
  return entryFromCatalog(owner, current);
}

export function sourceLabel(sourceId: string, workspace = "") {
  const key = workspace ? workspaceKey(workspace) + sourceId : sourceId;
  return catalogSourceNames.get(key) ?? sourceId;
}

export async function listMarketEntries(
  kind: MarketKind,
  search = "",
  workspace = "",
  appId = "",
) {
  const owner = requireWorkspace(workspace);
  const entries = await call("catalog.list", owner, {
    kind,
    search,
    ...(appId.trim() ? { appId: appId.trim() } : {}),
  });
  return entries.map(entry => entryFromCatalog(owner, entry));
}

export async function planInstall(workspace: string, entry: CatalogEntryRef) {
  const owner = requireWorkspace(workspace);
  const items: CatalogPlanRequest["items"] = [{ entry, action: "install" }];
  return call("catalog.plan", owner, { items, bindings: [] });
}

export async function planUpgrade(workspace: string, entry: CatalogEntryRef, useDisplayedRevision = false) {
  const owner = requireWorkspace(workspace);
  const detail = useDisplayedRevision ? { entry } : await latestDetail(owner, entry);
  const items: CatalogPlanRequest["items"] = [{
    entry: detail.entry,
    action: "upgrade",
  }];
  return call("catalog.plan", owner, { items, bindings: [] });
}

export async function planRemove(workspace: string, entry: CatalogEntryRef) {
  const owner = requireWorkspace(workspace);
  const items: CatalogPlanRequest["items"] = [{ entry, action: "remove" }];
  return call("catalog.plan", owner, { items, bindings: [] });
}

export async function applyMarketPlan(workspace: string, value: CatalogPlan) {
  const owner = requireWorkspace(workspace);
  return call("catalog.apply", owner, { plan: value });
}

export async function checkMarketUpdates(workspace: string) {
  const owner = requireWorkspace(workspace);
  return call("catalog.check", owner, {});
}

export async function checkCasePackages(workspace: string) {
  const owner = requireWorkspace(workspace);
  return call("catalog.check", owner, { kind: "case" });
}

export async function getWorkspaceCaseState(workspaceId: string): Promise<WorkspaceCaseState> {
  if (!workspaceId) return { cases: [], bindings: [] };
  const workspaces = await call("workspace.list", "", {});
  const workspace = workspaces.find(item => item.workspaceId === workspaceId);
  const policy = workspace && isRecord(workspace.policy) ? workspace.policy : undefined;
  const selection = policy && isRecord(policy.extensionSelection)
    ? policy.extensionSelection
    : undefined;
  if (!selection) return { cases: [], bindings: [] };
  const selectionWorkspace = stringValue(selection.workspaceId);
  if (selectionWorkspace && selectionWorkspace !== workspaceId) {
    return { cases: [], bindings: [] };
  }
  const cases = (Array.isArray(selection.entries) ? selection.entries : [])
    .flatMap(value => {
      if (!isRecord(value)) return [];
      const entry = catalogEntryRef(value.entry);
      if (!entry || entry.kind !== "case") return [];
      const dependencies = (Array.isArray(value.dependencies) ? value.dependencies : [])
        .map(catalogEntryRef)
        .filter((dependency): dependency is CatalogEntryRef => Boolean(dependency));
      const selected: WorkspaceCaseSelectionEntry = {
        entry,
        dependencies,
        enabled: value.enabled !== false,
      };
      if (typeof value.installBaseline === "string") {
        selected.installBaseline = value.installBaseline;
      }
      return [selected];
    });
  const bindings = (Array.isArray(selection.bindings) ? selection.bindings : [])
    .map(resourceBinding)
    .filter((binding): binding is ResourceBinding => Boolean(binding));
  return { cases, bindings };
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
  const owner = requireWorkspace(workspace);
  const sources = await call("catalog.sources", owner, {}) as CatalogSourceInfo[];
  for (const source of sources) {
    if (source.name) {
      catalogSourceNames.set(source.sourceId, source.name);
      catalogSourceNames.set(workspaceKey(owner) + source.sourceId, source.name);
    }
  }
  return sources;
}

export async function getCaseSource(workspace: string) {
  const owner = requireWorkspace(workspace);
  const [sources, sourceId] = await Promise.all([
    listCatalogSources(owner),
    getBoundCaseSourceId(owner).catch(() => ""),
  ]);
  const caseSources = sources.filter(source =>
    catalogSourceSupportsKind(source, "case")
  );
  return {
    hasSources: caseSources.length > 0,
    sources: caseSources,
    allSources: sources,
    defaultSourceId: sourceId,
    defaultSource: caseSources.find(source => source.sourceId === sourceId),
  };
}

export async function getBoundCaseSourceId(workspace: string) {
  const owner = requireWorkspace(workspace);
  const binding = await call("catalog.caseSource.get", owner, {});
  return binding.sourceId;
}

export function publishSourcesForKind(sources: CatalogSourceInfo[], kind: MarketKind): CatalogSourceInfo[] {
  return sources.filter(source =>
    !source.error
    && catalogSourceSupportsKind(source, kind)
    && (source.publishes ?? []).includes(kind)
  );
}

export async function planPublish(
  workspace: string,
  entry: CatalogEntryRef,
  targetSource: CatalogSource,
) {
  const owner = requireWorkspace(workspace);
  const items: CatalogPlanRequest["items"] = [{ entry, action: "publish" }];
  const request: CatalogPlanRequest = { items, bindings: [] };
  // Engine reads the destination from targetSource and returns the real preview.
  request.publishPreview = publishRequestPreview(targetSource);
  return call("catalog.plan", owner, request);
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
