import type { CatalogPlanAction, ResourceBinding } from "../generated/protocol";

export const versionPolicyLabel: Record<ResourceBinding["versionPolicy"], string> = {
  fixed: "固定提交",
  "track-branch": "跟踪分支",
  "follow-build": "跟随构建",
};

export const planActionLabel: Record<CatalogPlanAction, string> = {
  install: "安装",
  mount: "挂载",
  upgrade: "更新",
  remove: "移除",
  publish: "发布",
};

export function planActionTone(action: CatalogPlanAction) {
  return action === "remove" ? "err" : "info";
}
