import { call } from "../../bridge";
import type {
  CatalogEntryRef,
  CatalogPlan,
  ResourceBinding,
} from "../../generated/protocol";

export type ResourceDataMode = "mock" | "engine";
export type ResourceKind = "code" | "protocol" | "knowledge" | "mock" | "data";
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
  entry?: CatalogEntryRef;
}

export interface ResourceSnapshot {
  generatedFrom: string;
  resources: ResourceView[];
}

export const RESOURCE_DATA_MODE: ResourceDataMode =
  import.meta.env.VITE_VILOX_MARKET_MODE === "real" ? "engine" : "mock";

const sourceRefs = {
  kntr: {
    repository: "git@git.bilibili.co:app/kntr.git",
    directory: "",
    revision: "16dc11f7d5905abf6d1d6187ceebd6a14a8772f9",
    branch: "feature/gradair-migration",
    permission: "readable" as const,
  },
  bapis: {
    repository: "git@git.bilibili.co:bapis/bapis.git",
    directory: "bilibili",
    revision: "9dbe45c1b21e0e46cd47deec7890849b1ac61920",
    branch: "master",
    permission: "readable" as const,
  },
  gradair: {
    repository: "git@git.bilibili.co:qa/gradation_air.git",
    directory: "tests/ad",
    revision: "5f2c18b92e1d3dfc3f7c7d998a88f01e68e3f5d0",
    branch: "master",
    permission: "readable" as const,
  },
  knowledge: {
    repository: "git@git.bilibili.co:ad/knowledge.git",
    directory: "kntr",
    revision:
      "d1512dd1f529590f7a3136adb4ef5c6f548e94ffff4ae21f1a6a1886eae01078",
    branch: "main",
    permission: "unknown" as const,
  },
};

export const mockResources: ResourceSnapshot = {
  generatedFrom: "work/market/t06 + T03/T15 source snapshots",
  resources: [
    {
      id: "kntr",
      name: "KNTR 客户端代码",
      kind: "code",
      description:
        "被测 App 的源码定位与版本解析，供页面元素和广告链路查询使用。",
      source: sourceRefs.kntr,
      defaultVersionPolicy: "track-branch",
      resolvedRevision: sourceRefs.kntr.revision,
      references: [
        { path: "cases/ad/feed_exposure.vilox.ts", title: "Feed 广告曝光" },
        {
          path: "cases/ad/search_inline_click.vilox.ts",
          title: "搜索广告点击",
        },
        { path: "cases/ad/story_reward.vilox.ts", title: "Story 激励广告" },
      ],
    },
    {
      id: "bapis",
      name: "bapis 协议",
      kind: "protocol",
      description:
        "广告曝光、点击、计费与评论协议定义，按被测构建解析固定修订。",
      source: sourceRefs.bapis,
      defaultVersionPolicy: "follow-build",
      resolvedRevision: sourceRefs.bapis.revision,
      binding: {
        input: "bilibili-protocol:grpc.decode/schema",
        entryRef: {
          sourceId: "team-resources",
          kind: "resource",
          entryId: "bapis",
          revision: sourceRefs.bapis.revision,
          displayName: "bapis 协议",
          version: "build-pinned",
        },
        versionPolicy: "follow-build",
        resolvedRevision: sourceRefs.bapis.revision,
      },
      references: [
        { path: "cases/ad/feed_exposure.vilox.ts", title: "Feed 广告曝光" },
        { path: "cases/ad/billing_report.vilox.ts", title: "计费上报校验" },
      ],
    },
    {
      id: "gradair-tests",
      name: "Gradair 广告用例",
      kind: "code",
      description:
        "历史 pytest 广告用例与 mock 数据，迁移后作为 Vilox 用例的参考来源。",
      source: sourceRefs.gradair,
      defaultVersionPolicy: "fixed",
      resolvedRevision: sourceRefs.gradair.revision,
      references: [
        { path: "cases/ad/feed_exposure.vilox.ts", title: "Feed 广告曝光" },
      ],
    },
    {
      id: "ad-mocks",
      name: "广告 Mock 规则",
      kind: "mock",
      description: "Feed、搜索与 Story 的稳定响应和计费字段改写规则。",
      source: {
        ...sourceRefs.gradair,
        directory: "tests/ad/mocks",
      },
      defaultVersionPolicy: "fixed",
      resolvedRevision: sourceRefs.gradair.revision,
      references: [
        { path: "cases/ad/feed_exposure.vilox.ts", title: "Feed 广告曝光" },
        {
          path: "cases/ad/search_inline_click.vilox.ts",
          title: "搜索广告点击",
        },
      ],
    },
    {
      id: "ad-knowledge",
      name: "广告业务知识",
      kind: "knowledge",
      description: "广告字段口径、链路边界与历史故障经验。",
      source: sourceRefs.knowledge,
      defaultVersionPolicy: "track-branch",
      resolvedRevision: sourceRefs.knowledge.revision,
      references: [
        { path: "cases/ad/story_reward.vilox.ts", title: "Story 激励广告" },
      ],
    },
    {
      id: "gradair-feed-samples",
      name: "Feed 广告样本",
      kind: "data",
      description: "Feed 广告卡片、计费上报与曝光返回样本。",
      source: {
        ...sourceRefs.gradair,
        directory: "tests/ad/data",
      },
      defaultVersionPolicy: "follow-build",
      resolvedRevision: "",
      references: [],
    },
  ],
};

export async function loadResources(): Promise<ResourceSnapshot> {
  if (RESOURCE_DATA_MODE === "mock") return mockResources;
  const entries = await call("catalog.list", "", { kind: "resource" });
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
  };
}

export function resourceEntry(resource: ResourceView): CatalogEntryRef {
  if (resource.entry) {
    return {
      ...resource.entry,
      displayName: resource.name,
      version: resource.defaultVersionPolicy,
    };
  }
  return {
    sourceId: "team-resources",
    kind: "resource",
    entryId: resource.id,
    revision: resource.source.revision,
    displayName: resource.name,
    version: resource.defaultVersionPolicy,
  };
}

function resourceKind(value?: string): ResourceKind {
  if (value === "code" || value === "protocol" || value === "knowledge" || value === "mock" || value === "data") {
    return value;
  }
  return "data";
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
  if (RESOURCE_DATA_MODE === "mock") return binding;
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
