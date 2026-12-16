import { call } from "../../bridge";
import type {
  CatalogEntryRef,
  CatalogPlan,
  CatalogSourceInfo,
  MethodResult,
  ResourceBinding,
  Workspace,
} from "../../generated/protocol";

export type ResourceDataMode = "mock" | "engine";
export type ResourceKind = "code" | "protocol" | "knowledge" | "protobuf-descriptor-set" | "mock-rules" | "dataset";
export type ResourceVersionPolicy = ResourceBinding["versionPolicy"];
export type ResourceCheck = MethodResult<"catalog.check">[number];

export interface ResourceSource {
  repository: string;
  directory: string;
  revision: string;
  branch: string;
  permission: "readable" | "unreadable" | "unknown";
}

export interface ResourceReference {
  path: string;
  title: string;
}

export interface ResourceView {
  id: string;
  name: string;
  kind: ResourceKind;
  description: string;
  inline: boolean;
  source: ResourceSource;
  defaultVersionPolicy: ResourceVersionPolicy;
  bindings: ResourceBinding[];
  check?: ResourceCheck;
  references: ResourceReference[];
  entry: CatalogEntryRef;
}

export interface ResourceSnapshot {
  workspaceId: string;
  generatedFrom: string;
  resources: ResourceView[];
  problems: ResourceSourceProblem[];
  checks: ResourceCheck[];
}

export interface ResourceSourceProblem {
  sourceId: string;
  path?: string;
  problem: string;
}

function entryKey(sourceId: string, entryId: string) {
  return `${sourceId}\u0000${entryId}`;
}

function joinCatalogPath(...parts: string[]) {
  return parts
    .flatMap(part => part.split("/"))
    .filter(segment => segment.length > 0 && segment !== ".")
    .join("/");
}

function resourceSourceDirectory(source: CatalogSourceInfo) {
  if (source.kind === "repository") {
    return joinCatalogPath(source.directory || ".", "assets");
  }
  return joinCatalogPath(source.directory || "assets");
}

function textValue(value: unknown) {
  return typeof value === "string" ? value : "";
}

function resourceSourceProblems(source: CatalogSourceInfo) {
  if (source.kind !== "repository") return source.problems ?? [];
  const directory = resourceSourceDirectory(source);
  return (source.problems ?? []).filter(problem =>
    problem.path === directory || problem.path.startsWith(directory + "/")
  );
}

export async function loadResources(workspaceId: string): Promise<ResourceSnapshot> {
  if (!workspaceId) {
    return {
      workspaceId: "",
      generatedFrom: "",
      resources: [],
      problems: [],
      checks: [],
    };
  }
  // catalog.check refreshes cached Git catalogs before entries and sources are read.
  const checks = await call("catalog.check", workspaceId, { kind: "resource" });
  const [entries, sources, workspaces] = await Promise.all([
    call("catalog.list", workspaceId, { kind: "resource" }),
    call("catalog.sources", workspaceId, {}),
    call("workspace.list", "", {}) as Promise<Workspace[]>,
  ]);
  const workspace = workspaces.find(item => item.workspaceId === workspaceId);
  const sourcesById = new Map(sources.map(source => [source.sourceId, source]));
  const bindingsByEntry = new Map<string, ResourceBinding[]>();
  for (const binding of workspaceBindings(workspace)) {
    const key = entryKey(binding.entryRef.sourceId, binding.entryRef.entryId);
    const rows = bindingsByEntry.get(key) ?? [];
    rows.push(binding);
    bindingsByEntry.set(key, rows);
  }
  const checksByEntry = new Map(
    checks.map(check => [
      entryKey(check.entry.sourceId, check.entry.entryId),
      check,
    ]),
  );
  return {
    workspaceId,
    generatedFrom: "catalog.check+catalog.list+catalog.sources+workspace.list",
    resources: entries.map((entry) => {
      const metadata = entry.metadata ?? {};
      const first = entry.components[0];
      const catalogSource = sourcesById.get(entry.sourceId);
      const key = entryKey(entry.sourceId, entry.entryId);
      const inline = metadata.inline === true;
      const policy = inline
        ? "fixed"
        : resourcePolicy(textValue(metadata.defaultVersionPolicy));
      return {
        id: entry.entryId,
        name: entry.displayName || entry.entryId,
        kind: resourceKind(first?.type),
        description: entry.description,
        inline,
        source: {
          repository: textValue(metadata.repository) || catalogSource?.repository || "",
          directory: textValue(metadata.directory)
            || (first ? first.path.split("/").slice(0, -1).join("/") : "")
            || (catalogSource ? resourceSourceDirectory(catalogSource) : ""),
          revision: entry.revision,
          branch: textValue(metadata.branch) || (inline ? catalogSource?.ref ?? "" : ""),
          permission: "readable",
        },
        defaultVersionPolicy: policy,
        bindings: (bindingsByEntry.get(key) ?? [])
          .slice()
          .sort((left, right) => left.input.localeCompare(right.input)),
        check: checksByEntry.get(key),
        references: entry.components.map(component => ({
          path: component.path,
          title: component.name,
        })),
        entry: {
          sourceId: entry.sourceId,
          kind: "resource",
          entryId: entry.entryId,
          revision: entry.revision,
          displayName: entry.displayName,
          version: entry.version || undefined,
        },
      };
    }),
    problems: sources
      .filter(source => source.kind === "resource" || source.kind === "repository")
      .flatMap(source => [
        ...(source.error
          ? [{ sourceId: source.sourceId, problem: source.error }]
          : []),
        ...resourceSourceProblems(source).map(problem => ({
          sourceId: source.sourceId,
          path: problem.path,
          problem: problem.problem,
        })),
      ]),
    checks,
  };
}

// 已挂载资源写入当前工作区持久化的 extensionSelection 策略；
// workspace.list 是读取它的现有接口。运行绑定也取自同一份数据。
function workspaceBindings(workspace?: Workspace): ResourceBinding[] {
  const selection = workspace?.policy?.extensionSelection;
  if (!selection || typeof selection !== "object" || Array.isArray(selection)) return [];
  const bindings = (selection as { bindings?: unknown }).bindings;
  return Array.isArray(bindings) ? bindings.filter(isResourceBinding) : [];
}

function isResourceBinding(value: unknown): value is ResourceBinding {
  if (!value || typeof value !== "object") return false;
  const binding = value as Partial<ResourceBinding>;
  return typeof binding.input === "string"
    && binding.entryRef?.kind === "resource"
    && typeof binding.entryRef.entryId === "string"
    && (
      binding.versionPolicy === "fixed"
      || binding.versionPolicy === "track-branch"
      || binding.versionPolicy === "follow-build"
    );
}

export function resourceEntry(resource: ResourceView): CatalogEntryRef {
  return {
    ...resource.entry,
    displayName: resource.name,
  };
}

export function bindingAliases(bindings: ResourceBinding[]) {
  return [...new Set(bindings.map(binding => binding.input).filter(Boolean))];
}

export function resourceAliases(resource: ResourceView) {
  const aliases = bindingAliases(resource.bindings);
  return aliases.length > 0 ? aliases : [resource.id];
}

function resourceKind(value?: string): ResourceKind {
  if (
    value === "code" ||
    value === "protocol" ||
    value === "knowledge" ||
    value === "protobuf-descriptor-set" ||
    value === "mock-rules" ||
    value === "dataset"
  ) {
    return value;
  }
  return "code";
}

function resourcePolicy(value?: string): ResourceVersionPolicy {
  if (value === "fixed" || value === "track-branch" || value === "follow-build") {
    return value;
  }
  return "fixed";
}

export function bindingFor(
  resource: ResourceView,
  policy: ResourceVersionPolicy,
  fixedRevision: string,
  input = resource.id,
): ResourceBinding {
  if (resource.inline) {
    return {
      input,
      entryRef: resourceEntry(resource),
      versionPolicy: "fixed",
    };
  }
  const binding: ResourceBinding = {
    input,
    entryRef: resourceEntry(resource),
    versionPolicy: policy,
  };
  if (policy === "fixed") {
    binding.resolvedRevision = fixedRevision.trim().toLowerCase();
  }
  return binding;
}

export function resourcePlanBlockers(plan?: CatalogPlan) {
  if (!plan) return [];
  return [...new Set(plan.items.flatMap(item => [
    ...item.conflicts.map(conflict => conflict.message),
    ...item.missingPermissions.map(permission => `缺少权限 ${permission}`),
  ]))];
}

export function planUnmountResource(
  workspace: string,
  resource: ResourceView,
): Promise<CatalogPlan> {
  const installed = resource.bindings[0]?.entryRef;
  const entry: CatalogEntryRef = installed
    ? { ...installed, displayName: resource.name || installed.displayName }
    : resourceEntry(resource);
  return call("catalog.plan", workspace, {
    items: [{ entry, action: "remove" }],
    bindings: [],
  });
}

export async function applyResourcePlan(
  workspace: string,
  plan: CatalogPlan,
): Promise<CatalogPlan> {
  const result = await call("catalog.apply", workspace, { plan });
  return result.plan;
}

export async function mountResource(
  workspace: string,
  resource: ResourceView,
  bindings: ResourceBinding[],
): Promise<ResourceBinding[]> {
  const plan: CatalogPlan = await call("catalog.plan", workspace, {
    items: [{
      entry: resourceEntry(resource),
      action: resource.bindings.length > 0 ? "upgrade" : "mount",
    }],
    bindings,
  });
  const blockers = resourcePlanBlockers(plan);
  if (blockers.length > 0) throw new Error(blockers.join("；"));
  const applied = await applyResourcePlan(workspace, plan);
  const mounted = applied.bindings.filter(candidate =>
    bindings.some(binding => binding.input === candidate.input)
  );
  if (mounted.length === 0) throw new Error("catalog.apply 未返回资源绑定");
  return mounted;
}
