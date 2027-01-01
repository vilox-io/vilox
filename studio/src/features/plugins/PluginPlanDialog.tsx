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
import { planActionLabel, planActionTone, versionPolicyLabel } from "../catalog-plan";
import {
  planBlockers,
  type MarketAction,
} from "./api";
import {
  displayRevision,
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

function sameEntry(left: CatalogEntryRef, right: CatalogEntryRef) {
  return left.sourceId === right.sourceId
    && left.kind === right.kind
    && left.entryId === right.entryId;
}

function planRevisionValue(item: CatalogPlanItem) {
  const fromRevision = item.fromRevision?.trim() || "";
  const toRevision = item.toRevision?.trim() || item.entry.revision;
  return fromRevision && toRevision && fromRevision !== toRevision
    ? `${fromRevision} → ${toRevision}`
    : toRevision;
}

function planRevisionLabel(item: CatalogPlanItem) {
  const fromRevision = item.fromRevision?.trim() || "";
  const toRevision = item.toRevision?.trim() || item.entry.revision;
  if (fromRevision && toRevision && fromRevision !== toRevision) {
    return `${displayRevision(fromRevision)} → ${displayRevision(toRevision)}`;
  }
  return displayRevision(toRevision);
}

function planItemVersionLabel(
  item: CatalogPlanItem,
  isPrimary: boolean,
  installedVersion: string,
  targetVersion: string,
) {
  const itemVersion = item.entry.version?.trim() || "";
  if (isPrimary && item.action === "upgrade") {
    if (!installedVersion) return targetVersion || itemVersion;
    return targetVersion && targetVersion !== installedVersion
      ? `${installedVersion} → ${targetVersion}`
      : `${installedVersion}（内容更新）`;
  }
  return itemVersion;
}

export function PluginPlanDialog({
  draft,
  sources,
  workspaceName,
  onClose,
  onRetry,
  onConfirm,
}: {
  draft: PlanDialogState | null;
  sources: MarketSource[];
  workspaceName?: string;
  onClose: () => void;
  onRetry: () => void;
  onConfirm: () => void;
}) {
  if (!draft) return null;
  const primarySourceName =
    sources.find((source) => source.id === draft.entry.sourceId)?.name.trim()
    || "";
  const primaryPlanItem = draft.plan?.items.find((item) =>
    sameEntry(item.entry, draft.entry)
  );
  const planAction = primaryPlanItem?.action ?? draft.action;
  const addsToWorkspace = primaryPlanItem
    ? planAction === "mount"
    : draft.action === "install" && draft.pkg.installed;
  const actionLabel = addsToWorkspace
    ? "添加到工作区"
    : planActionLabel[planAction];
  const title = planAction === "remove"
    ? `从当前工作区移除 ${draft.pkg.name}`
    : addsToWorkspace
      ? `将 ${draft.pkg.name} 添加到当前工作区`
      : `${actionLabel} ${draft.pkg.name}`;
  const confirmLabel =
    planAction === "remove"
      ? "确认从当前工作区移除"
      : `确认${actionLabel}`;
  const blockers = planBlockers(draft.plan);
  const hasItems = Boolean(draft.plan?.items.length);
  const installedVersion = draft.pkg.installedPlugin?.version?.trim() ?? "";
  const targetVersion =
    primaryPlanItem?.entry.version?.trim() || draft.pkg.version.trim();
  const canConfirm = Boolean(
    draft.plan
    && hasItems
    && blockers.length === 0
    && draft.workspaceId
    && !draft.loading
    && !draft.applying,
  );
  const confirmReason = draft.applying
    ? "正在处理，请稍候"
    : !draft.workspaceId
      ? "请先选择工作区"
      : !hasItems
        ? "计划中没有可应用的变更"
        : blockers.length > 0
          ? "存在阻断项，无法应用"
          : undefined;

  return (
    <Dialog
      open
      onClose={onClose}
      closeDisabledReason={draft.applying ? "正在应用变更" : undefined}
      title={title}
      footer={
        <>
          <Button
            variant="secondary"
            disabled={draft.applying && draft.action === "remove"}
            onClick={onClose}
          >
            {draft.applying && draft.action !== "remove" ? "取消安装" : "取消"}
          </Button>
          {!draft.loading && !draft.applying && (blockers.length > 0 || (draft.error && !draft.plan)) && (
            <Button
              variant="secondary"
              disabled={draft.applying}
              onClick={onRetry}
            >
              {draft.plan ? "重新生成计划" : "重试"}
            </Button>
          )}
          {draft.plan && !draft.loading && (
            <Button
              variant={planAction === "remove" ? "danger" : "primary"}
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
          当前工作区：{workspaceName || "未命名工作区"}
          {primarySourceName ? ` · ${primarySourceName}` : ""}
        </p>
        {draft.loading ? (
          <div className="plugin-plan-loading">
            <p className="catalog-muted">
              正在由 Engine 为当前工作区生成变更计划并检查依赖与权限…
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
                      const isPrimary = sameEntry(item.entry, draft.entry);
                      const itemSourceName =
                        item.entry.sourceId !== draft.entry.sourceId
                          ? sources.find((source) => source.id === item.entry.sourceId)
                            ?.name.trim() || ""
                          : "";
                      const itemName = isPrimary
                        ? draft.pkg.name
                        : item.entry.displayName?.trim() || item.entry.entryId;
                      const itemVersion = planItemVersionLabel(
                        item,
                        isPrimary,
                        installedVersion,
                        targetVersion,
                      );
                      const revisionValue = planRevisionValue(item);
                      const revisionLabel = planRevisionLabel(item);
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
                          <Badge tone={planActionTone(item.action)}>
                            {planActionLabel[item.action]}
                          </Badge>
                          <div className="plugin-plan-copy">
                            <strong>{itemName}</strong>
                            <p>
                              {itemSourceName && <>{itemSourceName} · </>}
                              {itemVersion ? (
                                <span
                                  title={revisionValue || undefined}
                                  aria-label={revisionValue
                                    ? `${itemVersion} · ${revisionValue}`
                                    : undefined}
                                >
                                  {itemVersion}
                                </span>
                              ) : revisionLabel ? (
                                <code
                                  title={revisionValue}
                                  aria-label={revisionValue}
                                >
                                  {revisionLabel}
                                </code>
                              ) : "未声明版本"}
                            </p>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                ) : (
                  <p className="catalog-muted">计划中没有需要变更的条目。</p>
                )}
                {draft.plan.bindings.length > 0 && (
                  <ul className="plugin-plan-list" aria-label="资源绑定">
                    {draft.plan.bindings.map(({ input, entryRef, versionPolicy, resolvedRevision }) => (
                      <li key={`${input}:${entryRef.sourceId}/${entryRef.entryId}`}>
                        <Badge tone="muted">{versionPolicyLabel[versionPolicy]}</Badge>
                        <div className="plugin-plan-copy">
                          <strong><code>{input}</code> → {entryRef.displayName || entryRef.entryId}</strong>
                          <p>{entryRef.sourceId}/{entryRef.entryId} · {resolvedRevision
                            ? <code title={resolvedRevision}>{displayRevision(resolvedRevision)}</code>
                            : versionPolicy === "follow-build" ? "待构建解析" : "待应用时解析"}</p>
                        </div>
                      </li>
                    ))}
                  </ul>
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
                    {planAction === "remove"
                      ? "确认后仅从当前工作区移除该插件的选择，不删除共享插件包，也不影响其他工作区。"
                      : "确认后由 Engine 在当前工作区内应用变更；失败时该工作区保持原有状态。"}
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
