import { call } from "../../bridge";
import type {
  CatalogEntryRef,
  CatalogPlan,
  ResourceBinding,
  Workspace,
} from "../../generated/protocol";

export type ResourceDataMode = "mock" | "engine";
export type ResourceKind = "code" | "protocol" | "knowledge" | "protobuf-descriptor-set" | "mock-rules" | "dataset";
export type ResourceVersionPolicy = ResourceBinding["versionPolicy"];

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
  source: ResourceSource;
  defaultVersionPolicy: ResourceVersionPolicy;
  resolvedRevision: string;
  binding?: ResourceBinding;
  references: ResourceReference[];
  entry: CatalogEntryRef;
}

export interface ResourceSnapshot {
  generatedFrom: string;
  resources: ResourceView[];
  problems: ResourceSourceProblem[];
}

export interface ResourceSourceProblem {
  sourceId: string;
  path?: string;
  problem: string;
}

export async function loadResources(workspace: string): Promise<ResourceSnapshot> {
  const [entries, sources, workspaces] = await Promise.all([
    call("catalog.list", "", { kind: "resource" }),
    call("catalog.sources", "", {}),
    workspace ? call("workspace.list", "", {}) : Promise.resolve([]),
  ]);
  const bindings = new Map(
    workspaceBindings(workspaces, workspace).map(binding => [
      `${binding.entryRef.sourceId}\u0000${binding.entryRef.entryId}`,
      binding,
    ]),
  );
  return {
    generatedFrom: "catalog.list",
    resources: entries.map((entry) => {
      const metadata = entry.metadata ?? {};
      const first = entry.components[0];
      const binding = bindings.get(`${entry.sourceId}\u0000${entry.entryId}`);
      const policy = resourcePolicy(
        typeof metadata.defaultVersionPolicy === "string"
          ? metadata.defaultVersionPolicy
          : entry.version,
      );
      return {
        id: entry.entryId,
        name: entry.displayName || entry.entryId,
        kind: resourceKind(first?.type),
        description: entry.description,
        source: {
          repository: typeof metadata.repository === "string" ? metadata.repository : "",
          directory: typeof metadata.directory === "string"
            ? metadata.directory
            : first ? first.path.split("/").slice(0, -1).join("/") : "",
          revision: entry.revision,
          branch: typeof metadata.branch === "string" ? metadata.branch : "",
          permission: "readable",
        },
        defaultVersionPolicy: policy,
        resolvedRevision: binding?.resolvedRevision || entry.revision,
        binding,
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
      .filter(source => source.kind === "resource")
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

// 已挂载资源写入工作区持久化的 extensionSelection 策略；workspace.list 是
// 读取它的现有接口。运行绑定也取自同一份数据，页面刷新后据此还原挂载状态。
function workspaceBindings(workspaces: Workspace[], workspaceId: string): ResourceBinding[] {
  if (!workspaceId) return [];
  const workspace = workspaces.find(item => item.workspaceId === workspaceId);
  const selection = workspace?.policy.extensionSelection;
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
    version: resource.defaultVersionPolicy,
  };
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
): ResourceBinding {
  return {
    input: resource.binding?.input || `resource:${resource.id}`,
    entryRef: resourceEntry(resource),
    versionPolicy: policy,
    resolvedRevision:
      policy === "fixed"
        ? fixedRevision
        : resource.resolvedRevision || undefined,
  };
}

export async function mountResource(
  workspace: string,
  resource: ResourceView,
  binding: ResourceBinding,
): Promise<ResourceBinding> {
  const plan: CatalogPlan = await call("catalog.plan", workspace, {
    items: [{ entry: resourceEntry(resource), action: "mount" }],
    bindings: [binding],
  });
  const blockers = plan.items.flatMap((item) => [
    ...item.conflicts.map((conflict) => conflict.message),
    ...item.missingPermissions,
  ]);
  if (blockers.length > 0) throw new Error(blockers.join("；"));
  const result = await call("catalog.apply", workspace, { plan });
  const mounted = result.plan.bindings.find(
    (candidate) => candidate.input === binding.input,
  );
  if (!mounted) throw new Error("catalog.apply 未返回资源绑定");
  return mounted;
}
