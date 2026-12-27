import { call } from "../../bridge";
import { workspaceExtensionState } from "../cases/market-data";
import type {
  CatalogEntryRef,
  CatalogPlan,
  CatalogSourceInfo,
  MethodResult,
  ResourceBinding,
  Workspace,
} from "../../generated/protocol";

export type ResourceDataMode = "mock" | "engine";
export type ResourceKind = "unknown" | "code" | "protocol" | "knowledge" | "protobuf-descriptor-set" | "mock-rules" | "dataset";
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
  installed?: CatalogEntryRef;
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
  const [entries, sources] = await Promise.all([
    call("catalog.list", workspaceId, { kind: "resource" }),
    call("catalog.sources", workspaceId, {}),
  ]);
  const sourcesById = new Map(sources.map(source => [source.sourceId, source]));
  const checksByEntry = new Map(
    checks.map(check => [
      entryKey(check.entry.sourceId, check.entry.entryId),
      check,
    ]),
  );
  return {
    workspaceId,
    generatedFrom: "catalog.check+catalog.list+catalog.sources",
    resources: entries.map((entry) => {
      const metadata = entry.metadata ?? {};
      const first = entry.components[0];
      const catalogSource = sourcesById.get(entry.sourceId);
      const check = checksByEntry.get(entryKey(entry.sourceId, entry.entryId));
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
          permission: !catalogSource || catalogSource.error || check?.status === "unreadable" || check?.status === "removed"
            ? "unreadable" : "readable",
        },
        defaultVersionPolicy: policy,
        bindings: [],
        check,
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

// Selection owns the installed revision. A catalog row may be newer or absent.
export function resourceViews(snapshot: ResourceSnapshot, workspace?: Workspace): ResourceView[] {
  if (workspace?.workspaceId !== snapshot.workspaceId) return [];
  const selection = workspaceExtensionState(workspace);
  const installed = new Map(selection.resources.map(ref => [entryKey(ref.sourceId, ref.entryId), ref]));
  const bindings = new Map<string, ResourceBinding[]>();
  for (const binding of selection.bindings) {
    const ref = binding.entryRef;
    const key = entryKey(ref.sourceId, ref.entryId);
    if (!installed.has(key)) installed.set(key, ref);
    const rows = bindings.get(key) ?? [];
    rows.push(binding);
    bindings.set(key, rows);
  }
  const rows = new Map(snapshot.resources.map(resource => [
    entryKey(resource.entry.sourceId, resource.id), resource,
  ]));
  for (const [key, entry] of installed) {
    const aliases = (bindings.get(key) ?? []).sort((a, b) => a.input.localeCompare(b.input));
    const catalog = rows.get(key);
    if (catalog) {
      rows.set(key, { ...catalog, installed: entry, bindings: aliases });
      continue;
    }
    rows.set(key, {
      id: entry.entryId,
      name: entry.displayName || entry.entryId,
      kind: "unknown",
      description: "目录中已无此条目，可从工作区移除已装版本。",
      source: { repository: "", directory: "", branch: "", revision: entry.revision, permission: "unreadable" },
      inline: aliases.some(binding => binding.resolvedRevision?.startsWith("sha256:")),
      defaultVersionPolicy: aliases[0]?.versionPolicy ?? "fixed",
      bindings: aliases,
      check: snapshot.checks.find(check => entryKey(check.entry.sourceId, check.entry.entryId) === key),
      references: [],
      entry,
      installed: entry,
    });
  }
  return [...rows.values()];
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
  return aliases.length > 0 || resource.installed ? aliases : [resource.id];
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

export async function planUnmountResource(
  workspace: string,
  resource: ResourceView,
): Promise<CatalogPlan> {
  const entry = resource.installed;
  if (!entry) throw new Error("当前工作区未选用该资源");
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
  if (resource.source.permission !== "readable") throw new Error("资源来源不可用");
  const changed = bindings.filter(binding => {
    const old = resource.bindings.find(item => item.input === binding.input);
    return !old || old.versionPolicy !== binding.versionPolicy
      || (binding.versionPolicy === "fixed" && old.resolvedRevision !== binding.resolvedRevision);
  });
  const plan: CatalogPlan = await call("catalog.plan", workspace, {
    items: [{
      entry: resourceEntry(resource),
      action: resource.installed ? "upgrade" : "mount",
    }],
    bindings: changed.length && resource.installed?.revision === resource.entry.revision
      ? changed : bindings,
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
