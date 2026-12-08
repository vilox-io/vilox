import { call } from "../../bridge";
import type {
  CatalogEntryRef,
  CatalogPlan,
  ResourceBinding,
} from "../../generated/protocol";

export type ResourceDataMode = "mock" | "engine";
export type ResourceKind = "code" | "protocol" | "knowledge" | "protobuf-descriptor-set" | "mock-rules";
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

export async function loadResources(): Promise<ResourceSnapshot> {
  const [entries, sources] = await Promise.all([
    call("catalog.list", "", { kind: "resource" }),
    call("catalog.sources", "", {}),
  ]);
  return {
    generatedFrom: "catalog.list",
    resources: entries.map((entry) => {
      const metadata = entry.metadata ?? {};
      const first = entry.components[0];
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
        resolvedRevision: entry.revision,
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
    value === "mock-rules"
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
