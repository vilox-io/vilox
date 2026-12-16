import { CircleX, TriangleAlert } from "lucide-react";
import type {
  CatalogEntryRef,
  CatalogPlan,
  CatalogPlanItem,
} from "../../generated/protocol";
import {
  Badge,
  Button,
  Dialog,
  Skeleton,
} from "../../ui";
import {
  planBlockers,
  type MarketAction,
} from "./api";
import {
  displayRevision,
  sourceFor,
  type MarketPackageView,
  type MarketSource,
} from "./market";

export interface PlanDialogState {
  pkg: MarketPackageView;
  action: MarketAction;
  workspaceId: string;
  entry: CatalogEntryRef;
  loading: boolean;
  applying: boolean;
  plan?: CatalogPlan;
  error: string;
}

const PLAN_ACTION_LABEL: Record<CatalogPlanItem["action"], string> = {
  install: "安装",
  mount: "挂载",
  upgrade: "更新",
  remove: "移除",
  publish: "发布",
  keep: "保持",
  reuse: "复用",
};

const PLAN_ACTION_TONE: Record<
  CatalogPlanItem["action"],
  "err" | "info" | "muted"
> = {
  install: "info",
  mount: "info",
  upgrade: "info",
  remove: "err",
  publish: "info",
  keep: "muted",
  reuse: "muted",
};

function planRevisionLabel(item: CatalogPlanItem) {
  if (
    item.fromRevision
    && item.toRevision
    && item.fromRevision !== item.toRevision
  ) {
    return `${displayRevision(item.fromRevision)} → ${displayRevision(item.toRevision)}`;
  }
  return displayRevision(item.toRevision || item.entry.revision) || "未声明";
}

export function PluginPlanDialog({
  draft,
  sources,
  workspace,
  workspaceName,
  onClose,
  onRetry,
  onConfirm,
}: {
  draft: PlanDialogState | null;
  sources: MarketSource[];
  workspace: string;
  workspaceName?: string;
  onClose: () => void;
  onRetry: () => void;
  onConfirm: () => void;
}) {
  if (!draft) return null;
  const source = sourceFor(draft.pkg.sourceId, sources);
  const actionLabel =
    draft.action === "upgrade"
      ? "更新"
      : draft.action === "remove"
        ? "移除"
        : draft.pkg.installed ? "添加到工作区" : "安装";
  const title =
    draft.action === "remove"
      ? `从工作区移除 ${draft.pkg.name}`
      : draft.action === "install" && draft.pkg.installed
        ? `将 ${draft.pkg.name} 添加到工作区`
        : `${actionLabel} ${draft.pkg.name}`;
  const confirmLabel =
    draft.action === "remove" ? "确认从工作区移除" : `确认${actionLabel}`;
  const blockers = planBlockers(draft.plan);
  const hasItems = Boolean(draft.plan?.items.length);
  const installedVersion = draft.pkg.installedPlugin?.version ?? "";
  const workspaceVersion = draft.entry.version || "";
  const workspaceRevision = displayRevision(draft.entry.revision);
  const targetVersion = draft.pkg.version || "";
  const versionLabel = installedVersion
    ? targetVersion && targetVersion !== installedVersion
      ? `${installedVersion} → ${targetVersion}`
      : `${installedVersion}（内容更新）`
    : targetVersion || "最新版本";
  const canConfirm = Boolean(
    draft.plan
    && hasItems
    && blockers.length === 0
    && workspace
    && draft.workspaceId === workspace
    && !draft.loading
    && !draft.applying,
  );
  const confirmReason = draft.applying
    ? "正在处理，请稍候"
    : !workspace
      ? "先选择工作区"
      : draft.workspaceId !== workspace
        ? "工作区已切换，请重新打开移除计划"
      : !hasItems
        ? "计划中没有可应用的变更"
        : blockers.length > 0
          ? "存在阻断项，无法应用"
          : undefined;

  return (
    <Dialog
      open
      onClose={() => {
        if (!draft.applying) onClose();
      }}
      title={title}
      footer={
        <>
          <Button
            variant="secondary"
            disabled={draft.applying}
            onClick={onClose}
          >
            取消
          </Button>
          {!draft.loading && draft.error && !draft.plan && (
            <Button
              variant="secondary"
              disabled={draft.applying}
              onClick={onRetry}
            >
              重试
            </Button>
          )}
          {draft.plan && !draft.loading && (
            <Button
              variant={draft.action === "remove" ? "danger" : "primary"}
              disabled={!canConfirm}
              disabledReason={canConfirm ? undefined : confirmReason}
              onClick={onConfirm}
            >
              {draft.applying ? "正在处理…" : confirmLabel}
            </Button>
          )}
        </>
      }
    >
      <div className="catalog-detail plugin-plan">
        <p className="catalog-detail-description">
          {workspaceName || workspace || "未选择工作区"} · {source.name}
          {draft.action === "remove"
            ? ` · 工作区版本 ${workspaceVersion || "未声明"}`
              + (workspaceRevision ? ` · 修订 ${workspaceRevision}` : "")
            : draft.action === "upgrade" && installedVersion
              ? ` · ${versionLabel}`
              : targetVersion
                ? ` · ${targetVersion}`
                : ""}
        </p>
        {draft.loading ? (
          <div className="plugin-plan-loading">
            <p className="catalog-muted">
              正在由 Engine 生成变更计划并检查依赖与权限…
            </p>
            <Skeleton lines={4} />
          </div>
        ) : (
          <>
            {draft.error && (
              <div className="catalog-problem" role="alert">
                <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
                <span>{draft.error}</span>
              </div>
            )}
            {draft.plan && (
              <>
                {hasItems ? (
                  <ul className="plugin-plan-list">
                    {draft.plan.items.map((item, index) => {
                      const itemSource = sourceFor(item.entry.sourceId, sources);
                      return (
                        <li
                          key={
                            item.entry.sourceId
                            + ":"
                            + item.entry.entryId
                            + ":"
                            + index
                          }
                        >
                          <Badge tone={PLAN_ACTION_TONE[item.action]}>
                            {PLAN_ACTION_LABEL[item.action]}
                          </Badge>
                          <div className="plugin-plan-copy">
                            <strong>
                              {item.entry.displayName || item.entry.entryId}
                            </strong>
                            <p>
                              {itemSource.name} ·{" "}
                              {item.entry.version || "未声明版本"} ·{" "}
                              {planRevisionLabel(item)}
                            </p>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                ) : (
                  <p className="catalog-muted">计划中没有需要变更的条目。</p>
                )}
                {blockers.length > 0 && (
                  <div className="catalog-problem" role="alert">
                    <TriangleAlert
                      size={15}
                      strokeWidth={1.75}
                      aria-hidden="true"
                    />
                    <div className="plugin-problem-copy">
                      <strong>存在阻断项，无法应用</strong>
                      <ul className="plugin-blocker-list">
                        {blockers.map((blocker, index) => (
                          <li key={blocker + ":" + index}>{blocker}</li>
                        ))}
                      </ul>
                    </div>
                  </div>
                )}
                {blockers.length === 0 && hasItems && (
                  <p className="catalog-muted">
                    {draft.action === "remove"
                      ? "确认后仅从当前工作区移除该插件的选择，不删除本机插件包。"
                      : "确认后由 Engine 一次性应用变更；失败时工作区保持原有状态。"}
                  </p>
                )}
              </>
            )}
          </>
        )}
      </div>
    </Dialog>
  );
}
