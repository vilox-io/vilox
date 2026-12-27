import type { CatalogPlanAction } from "../generated/protocol";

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
