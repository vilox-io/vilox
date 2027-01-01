import { PreflightReport, ReviewRunHistory } from "./PreflightReport";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ShieldCheck } from "lucide-react";
import { call } from "../bridge";
import type {
  ImpactItem,
  InputDifference,
  MethodParamsByName,
  RunDeviceSnapshot,
  RunImpact,
} from "../generated/protocol";
import { deviceName, useRunSubmission } from "../run-submission";
import {
  Badge,
  type BadgeTone,
  Button,
  Dialog,
  EmptyState,
  Skeleton,
  Switch,
} from "../ui";
import "./RunImpact.css";

interface RunImpactDialogProps {
  workspaceId: string;
  runId: string;
  devices: readonly RunDeviceSnapshot[];
  onClose: () => void;
  onReview: () => void;
  onStarted: (workspaceId: string, runId: string) => void;
}

type ImpactReason = ImpactItem["reasons"][number];

const REASON_LABELS: Record<ImpactReason, string> = {
  source: "源码变更",
  dependency: "依赖变更",
  options: "生效配置变化",
  unverified: "无法判定",
  previousFailure: "上次待排查",
  added: "新增",
  removed: "已移除",
  notApplicable: "不适用",
  unchanged: "无变化",
};

const REASON_TONES: Record<ImpactReason, BadgeTone> = {
  source: "warn",
  dependency: "warn",
  options: "warn",
  unverified: "warn",
  previousFailure: "err",
  added: "info",
  removed: "muted",
  notApplicable: "muted",
  unchanged: "muted",
};

const DIFFERENCE_DIMENSION_LABELS: Record<string, string> = {
  requirement: "能力要求",
  matchRange: "子能力（词框）",
  provider: "提供者",
  version: "版本",
  artifact: "制品",
  action: "动作",
  model: "模型",
  parameters: "参数",
  availability: "可用性",
  unverified: "无法判定",
};

type ImpactRunParams = MethodParamsByName["run.preflight"] & Pick<RunImpact, "cells">;

function itemKey(item: Pick<ImpactItem, "caseId" | "deviceId">) {
  return JSON.stringify([item.caseId, item.deviceId]);
}

function capabilityLabel(id: string) {
  if (id === "vision.ocr") return "文字识别 vision.ocr";
  if (id === "vision.template") return "模板匹配 vision.template";
  return id || "运行输入";
}

function differenceDimensionLabel(dimension: string) {
  return DIFFERENCE_DIMENSION_LABELS[dimension] ?? (dimension || "其他");
}

function differenceValue(value: string) {
  return value.trim() ? value : "—";
}

function differenceDetail(difference: InputDifference) {
  return [
    capabilityLabel(difference.capabilityId),
    differenceDimensionLabel(difference.dimension),
    difference.conditional ? "按条件" : "",
  ].filter(Boolean).join(" · ")
    + "：" + differenceValue(difference.before) + " → " + differenceValue(difference.after);
}

function differenceSummary(differences: readonly InputDifference[]) {
  return differences.map(difference => [
    capabilityLabel(difference.capabilityId),
    differenceDimensionLabel(difference.dimension),
    difference.conditional ? "按条件" : "",
  ].filter(Boolean).join(" · ")).join("；");
}

function ImpactListItem({
  item,
  devices,
  checked,
  disabled = false,
  onChange,
}: {
  item: ImpactItem;
  devices: readonly RunDeviceSnapshot[];
  checked?: boolean;
  disabled?: boolean;
  onChange?: (checked: boolean) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const differences = item.differences ?? [];
  const hasDifferences = differences.length > 0;
  const detailTitle = differences.map(differenceDetail).join("\n");
  const copy = (
    <span className="s4-pick-copy">
      <strong>{item.title || item.caseId}</strong>
      <small>
        {item.caseId} · {deviceName(item.deviceId, devices)}
      </small>
      {item.paths.length > 0 && (
        <small className="s4-impact-paths" title={item.paths.join("\n")}>
          {item.paths.join(" · ")}
        </small>
      )}
      {hasDifferences && (
        <>
          <small className="s4-preflight-context" title={detailTitle}>
            输入差异：{differenceSummary(differences)}
          </small>
          {expanded && (
            <span
              className="s4-preflight-context"
              style={{ display: "grid", gap: 2, minWidth: 0, whiteSpace: "normal", overflowWrap: "anywhere" }}
              onClick={event => {
                event.preventDefault();
                event.stopPropagation();
              }}
            >
              {differences.map((difference, index) => (
                <span
                  key={`${difference.capabilityId}\u0000${difference.dimension}\u0000${index}`}
                  title={differenceDetail(difference)}
                  style={{ minWidth: 0 }}
                >
                  {capabilityLabel(difference.capabilityId)} · {differenceDimensionLabel(difference.dimension)}
                  {difference.conditional && (
                    <> <Badge tone="muted" title="仅在条件分支或动态能力需要时生效">按条件</Badge></>
                  )}
                  {"："}
                  <span title={difference.before}>{differenceValue(difference.before)}</span>
                  {" → "}
                  <span title={difference.after}>{differenceValue(difference.after)}</span>
                </span>
              ))}
            </span>
          )}
        </>
      )}
    </span>
  );
  const reasons = (
    <span className="s4-impact-reasons">
      {hasDifferences && (
        <button
          type="button"
          className="s4-readiness-more"
          aria-expanded={expanded}
          title={detailTitle}
          onClick={event => {
            event.preventDefault();
            event.stopPropagation();
            setExpanded(value => !value);
          }}
        >
          {expanded ? "收起差异" : `输入差异 ${differences.length} 项`}
        </button>
      )}
      {item.reasons.map(reason => (
        <Badge key={reason} tone={REASON_TONES[reason]}>{REASON_LABELS[reason]}</Badge>
      ))}
    </span>
  );
  if (onChange) {
    return (
      <label className="s4-pick-row">
        <input
          type="checkbox"
          checked={checked ?? false}
          disabled={disabled}
          onChange={event => onChange(event.target.checked)}
        />
        {copy}
        {reasons}
      </label>
    );
  }
  return (
    <div className="s4-pick-row is-disabled">
      {copy}
      {reasons}
    </div>
  );
}

function impactRunParams(impact: RunImpact, overrides: ReadonlyMap<string, boolean>): ImpactRunParams {
  const cells = impact.cells.filter(cell => overrides.get(itemKey(cell)) !== false);
  const cases = new Set(cells.map(cell => cell.caseId));
  const devices = new Set(cells.map(cell => cell.deviceId));
  return {
    cases: impact.cases.filter(id => cases.has(id)),
    deviceIds: impact.deviceIds.filter(id => devices.has(id)),
    cells,
    ...(impact.project ? { project: impact.project } : {}),
    ...(impact.appId ? { appId: impact.appId } : {}),
    ...(impact.scene ? { scene: impact.scene } : {}),
    ...(Object.values(impact.app).some(Boolean) ? { app: impact.app } : {}),
  };
}

export function RunImpactDialog({
  workspaceId,
  runId,
  devices,
  onClose,
  onReview,
  onStarted,
}: RunImpactDialogProps) {
  const [includeWorkspace, setIncludeWorkspace] = useState(false);
  const [impactState, setImpactState] = useState<{ scope: boolean; value: RunImpact } | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [startError, setStartError] = useState("");
  const [overrides, setOverrides] = useState<ReadonlyMap<string, boolean>>(new Map());
  const impactRequest = useRef(0);

  const refresh = useCallback((failure?: string) => {
    if (!workspaceId || !runId) return;
    const request = ++impactRequest.current;
    // The submission hook clears its error when the refreshed plan replaces its input.
    if (failure) setStartError(failure);
    setImpactState(null);
    setOverrides(new Map());
    setLoading(true);
    setLoadError("");
    call("run.impact", workspaceId, { runId, includeWorkspace })
      .then(value => {
        if (impactRequest.current !== request) return;
        setImpactState({ scope: includeWorkspace, value });
      })
      .catch(reason => {
        if (impactRequest.current !== request) return;
        setLoadError(reason instanceof Error ? reason.message : "分析运行影响失败");
      })
      .finally(() => {
        if (impactRequest.current === request) setLoading(false);
      });
  }, [includeWorkspace, workspaceId, runId]);

  useEffect(() => {
    setStartError("");
    refresh();
    return () => { impactRequest.current++; };
  }, [refresh]);

  const impact = impactState?.scope === includeWorkspace ? impactState.value : null;
  const params = useMemo(
    () => impact ? impactRunParams(impact, overrides) : null,
    [impact, overrides],
  );
  const submission = useRunSubmission(workspaceId, params, id => {
    onClose();
    onStarted(workspaceId, id);
  }, { onInputsChanged: refresh });
  const { preflight, planChanged, readyCount, submit, starting, checking } = submission;
  const error = submission.error || startError;
  const selectableItems = impact?.items.filter(item => item.selected) ?? [];
  const excludedItems = impact?.items.filter(item => !item.selected) ?? [];

  const startDisabledReason = starting
    ? "正在提交"
    : checking
      ? "正在检查"
      : loading || !impact
        ? "正在分析影响范围"
        : !params?.cells.length
          ? "没有选中的影响项"
          : planChanged
            ? "选择已变化，请重新运行前检查"
            : !preflight
              ? "先运行前检查"
              : readyCount === 0
                ? "没有就绪格"
                : "";

  return (
    <Dialog
      open
      onClose={onClose}
      closeDisabledReason={starting ? "正在提交精准回归" : undefined}
      title="精准回归"
      footer={
        <>
          <Button variant="ghost" disabled={starting} onClick={onClose}>取消</Button>
          <Button
            variant="secondary"
            icon={<ShieldCheck size={14} strokeWidth={1.75} aria-hidden="true" />}
            disabled={checking || starting || Boolean(submission.unconfirmed)}
            disabledReason={checking
              ? "正在检查"
              : loading || !params?.cells.length ? "没有可预检的选中项" : undefined}
            onClick={() => {
              setStartError("");
              void submit("check");
            }}
          >
            {checking ? "检查中…" : "运行前检查"}
          </Button>
          {submission.unconfirmed ? (
            <ReviewRunHistory notice={submission.unconfirmed} onClose={() => {
              onReview();
              onClose();
            }} />
          ) : <Button
            variant="primary"
            disabled={starting}
            disabledReason={startDisabledReason || undefined}
            onClick={() => void submit()}
          >
            {starting ? "提交中…" : `执行精准回归（${readyCount} 格）`}
          </Button>}
        </>
      }
    >
      <div className="s4-launcher">
        <section className="s4-launcher-section">
          <div className="s4-launcher-heading">
            <h3>收集范围</h3>
            <span>运行 {runId}{impact?.project && ` · 项目 ${impact.project}`}</span>
          </div>
          <Switch
            checked={includeWorkspace}
            onChange={setIncludeWorkspace}
            label="扩展到工作区同应用新增文件"
            disabled={starting || checking}
          />
          <p className="s4-muted">
            {includeWorkspace
              ? "会在工作区执行 TypeScript 收集同应用的新增文件，并重新生成影响计划。"
              : "当前只收集原运行的 TypeScript 用例文件。"}
          </p>
        </section>

        <section className="s4-launcher-section">
          <div className="s4-launcher-heading">
            <h3>影响项</h3>
            <span>
              {impact
                ? `选中 ${params?.cells.length ?? 0} / ${selectableItems.length} 格 · ${new Set(params?.deviceIds ?? []).size} 台设备`
                : "按原运行范围分析"}
            </span>
          </div>
          {loading && !impact ? (
            <Skeleton lines={5} />
          ) : loadError ? (
            <div className="s4-inline-error" role="alert">{loadError}</div>
          ) : impact ? (
            <>
              {selectableItems.length ? (
                <div className="s4-pick-list">
                  {selectableItems.map(item => {
                    const key = itemKey(item);
                    return (
                      <ImpactListItem
                        key={key}
                        item={item}
                        devices={devices}
                        checked={overrides.get(key) ?? item.selected}
                        disabled={starting}
                        onChange={checked => {
                          const next = new Map(overrides);
                          next.set(key, checked);
                          setOverrides(next);
                        }}
                      />
                    );
                  })}
                </div>
              ) : (
                <EmptyState
                  title="没有受影响的结果格"
                  description="当前收集范围内没有需要回归的用例。"
                />
              )}
              {excludedItems.length > 0 && (
                <>
                  <div className="s4-launcher-heading">
                    <h3>已排除</h3>
                    <span>{excludedItems.length} 格</span>
                  </div>
                  <div className="s4-pick-list">
                    {excludedItems.map(item => (
                      <ImpactListItem key={itemKey(item)} item={item} devices={devices} />
                    ))}
                  </div>
                </>
              )}
            </>
          ) : null}
        </section>

        <PreflightReport submission={submission} deviceList={devices} />

        {error && <div className="s4-inline-error" role="alert">{error}</div>}
      </div>
    </Dialog>
  );
}
