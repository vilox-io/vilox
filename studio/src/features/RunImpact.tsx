import { PreflightReport } from "./PreflightReport";
import { useEffect, useMemo, useRef, useState } from "react";
import { ShieldCheck } from "lucide-react";
import { call } from "../bridge";
import type {
  ImpactItem,
  MethodParamsByName,
  RunDeviceSnapshot,
  RunImpact,
  RunPreflight,
} from "../generated/protocol";
import { deviceName } from "../run-submission";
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

type ImpactRunParams = MethodParamsByName["run.preflight"] & Pick<RunImpact, "cells">;

function itemKey(item: Pick<ImpactItem, "caseId" | "deviceId">) {
  return JSON.stringify([item.caseId, item.deviceId]);
}

function impactRunParams(impact: RunImpact, overrides: ReadonlyMap<string, boolean>): ImpactRunParams {
  const cells = impact.cells.filter(cell => overrides.get(itemKey(cell)) !== false);
  return {
    cases: Array.from(new Set(cells.map(cell => cell.caseId))),
    deviceIds: Array.from(new Set(cells.map(cell => cell.deviceId))),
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
  onStarted,
}: RunImpactDialogProps) {
  const [includeWorkspace, setIncludeWorkspace] = useState(false);
  const [impactState, setImpactState] = useState<{ scope: boolean; value: RunImpact } | null>(null);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [overrides, setOverrides] = useState<ReadonlyMap<string, boolean>>(new Map());
  const [checking, setChecking] = useState(false);
  const [preflightState, setPreflightState] = useState<{ signature: string; value: RunPreflight } | null>(null);
  const [preflightError, setPreflightError] = useState("");
  const [starting, setStarting] = useState(false);
  const [startError, setStartError] = useState("");
  const impactRequest = useRef(0);
  const preflightRequest = useRef<Promise<unknown> | undefined>(undefined);

  const impact = impactState?.scope === includeWorkspace ? impactState.value : null;
  const params = useMemo(
    () => impact ? impactRunParams(impact, overrides) : null,
    [impact, overrides],
  );
  const signature = params ? JSON.stringify(params) : "";
  const preflight = preflightState?.signature === signature && signature ? preflightState.value : null;
  const planChanged = Boolean(preflightState && !preflight);
  const blocked = Boolean(preflight && (preflight.cells === 0 || preflight.checks.some(check => check.level === "blocked")));
  const selectableItems = impact?.items.filter(item => item.selected) ?? [];
  const excludedItems = impact?.items.filter(item => !item.selected) ?? [];

  useEffect(() => {
    if (!workspaceId || !runId) return;
    const request = ++impactRequest.current;
    preflightRequest.current = undefined;
    setChecking(false);
    setImpactState(null);
    setOverrides(new Map());
    setPreflightState(null);
    setPreflightError("");
    setStartError("");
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
    return () => { impactRequest.current++; };
  }, [includeWorkspace, workspaceId, runId]);

  async function check() {
    if (!params?.cells.length || checking || starting) return;
    setChecking(true);
    setPreflightState(null);
    setPreflightError("");
    const request = call("run.preflight", workspaceId, params);
    preflightRequest.current = request;
    try {
      const result = await request;
      if (preflightRequest.current === request) {
        setPreflightState({ signature, value: result });
      }
    } catch (reason) {
      if (preflightRequest.current === request) {
        setPreflightError(reason instanceof Error ? reason.message : "运行前检查失败");
      }
    } finally {
      if (preflightRequest.current === request) setChecking(false);
    }
  }

  async function start(readyOnly = false) {
    if (!params?.cells.length || starting || checking || !preflight) return;
    if (readyOnly ? !preflight.ready.cells.length : blocked) return;
    setStarting(true);
    setStartError("");
    try {
      const result = await call("run.start", workspaceId, readyOnly ? { ...params, ...preflight.ready } : params);
      onClose();
      onStarted(workspaceId, result.runId);
    } catch (reason) {
      setStartError(reason instanceof Error ? reason.message : "精准回归提交失败");
    } finally {
      setStarting(false);
    }
  }

  const startDisabledReason = starting
    ? "正在提交"
    : !params?.cells.length
      ? "没有选中的影响项"
      : loading || !impact
        ? "正在分析影响范围"
        : planChanged
          ? "选择已变化，请重新运行前检查"
          : !preflight
            ? "先运行前检查"
            : blocked
              ? "运行前检查有阻塞项"
              : "";

  return (
    <Dialog
      open
      onClose={() => {
        if (!starting) onClose();
      }}
      title="精准回归"
      footer={
        <>
          <Button variant="ghost" disabled={starting} onClick={onClose}>取消</Button>
          <Button
            variant="secondary"
            icon={<ShieldCheck size={14} strokeWidth={1.75} aria-hidden="true" />}
            disabled={checking}
            disabledReason={checking
              ? "正在检查"
              : loading || !params?.cells.length ? "没有可预检的选中项" : undefined}
            onClick={() => void check()}
          >
            {checking ? "检查中…" : "运行前检查"}
          </Button>
          <Button
            variant="primary"
            disabled={starting}
            disabledReason={startDisabledReason || undefined}
            onClick={() => void start()}
          >
            {starting ? "提交中…" : `执行精准回归（${params?.cells.length ?? 0} 格）`}
          </Button>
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
                    const checked = overrides.get(key) ?? item.selected;
                    return (
                      <label className="s4-pick-row" key={key}>
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={starting}
                          onChange={event => {
                            const next = new Map(overrides);
                            next.set(key, event.target.checked);
                            setOverrides(next);
                          }}
                        />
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
                        </span>
                        <span className="s4-impact-reasons">
                          {item.reasons.map(reason => (
                            <Badge key={reason} tone={REASON_TONES[reason]}>{REASON_LABELS[reason]}</Badge>
                          ))}
                        </span>
                      </label>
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
                      <div className="s4-pick-row is-disabled" key={itemKey(item)}>
                        <span className="s4-pick-copy">
                          <strong>{item.title || item.caseId}</strong>
                          <small>
                            {item.caseId} · {deviceName(item.deviceId, devices)}
                          </small>
                        </span>
                        <span className="s4-impact-reasons">
                          {item.reasons.map(reason => (
                            <Badge key={reason} tone={REASON_TONES[reason]}>{REASON_LABELS[reason]}</Badge>
                          ))}
                        </span>
                      </div>
                    ))}
                  </div>
                </>
              )}
            </>
          ) : null}
        </section>

        {preflightError && <div className="s4-inline-error" role="alert">{preflightError}</div>}
        {planChanged && (
          <p className="s4-muted" role="status">选择已变化，之前的预检结果已失效，请重新运行前检查。</p>
        )}

        {preflight && (
          <PreflightReport
            preflight={preflight}
            deviceList={devices}
            launching={starting || checking}
            onStartSelection={() => void start(true)}
          />
        )}

        {startError && <div className="s4-inline-error" role="alert">{startError}</div>}
      </div>
    </Dialog>
  );
}
