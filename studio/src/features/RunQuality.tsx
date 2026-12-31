import { useEffect, useMemo, useState } from "react";
import { call } from "../bridge";
import type {
  QualityAsset,
  QualityVersion,
  RunQuality as RunQualityReport,
} from "../generated/protocol";
import { platformLabel } from "../device-display";
import { relativeTime } from "../studio-state";
import {
  Badge,
  type BadgeTone,
  EmptyState,
  SegmentedControl,
  Skeleton,
} from "../ui";
import { RunStatusBadge } from "./LiveRun";
import "./RunQuality.css";

export interface QualityWorkspace {
  workspaceId: string;
  name?: string;
}

type QualityState =
  | { workspace: string; report: RunQualityReport }
  | { workspace: string; error: string };

type AssetState = QualityAsset["state"];

const assetStateLabel: Record<AssetState, string> = {
  current: "输入一致",
  changed: "已变化",
  unknown: "无法核实",
  unseen: "近期未覆盖",
  removed: "已移除",
};

const assetStateTone: Record<AssetState, BadgeTone> = {
  current: "ok",
  changed: "warn",
  unknown: "muted",
  unseen: "muted",
  removed: "err",
};

const assetStates = Object.keys(assetStateLabel) as AssetState[];

function versionIdentity(version: QualityVersion) {
  const parts = [
    version.build && `构建 ${version.build}`,
    version.commit && `提交 ${version.commit.slice(0, 8)}`,
  ].filter(Boolean);
  return parts.length ? parts.join(" · ") : "未声明构建或提交";
}

function VersionRow({
  workspaceId,
  version,
  onOpenRun,
}: {
  workspaceId: string;
  version: QualityVersion;
  onOpenRun?: (workspaceId: string, runId: string) => void;
}) {
  const providers = version.providers ?? [];
  return (
    <article className="rt-row">
      <div className="rt-row-head">
        <span className="rt-row-title">
          <strong>{version.appId || "未声明应用"}</strong>
          <small>
            {version.platform ? platformLabel(version.platform) : "平台未知"} · {versionIdentity(version)} ·
            最近 {relativeTime(version.latestAt)}
          </small>
        </span>
        <span className="rt-row-summary">
          <span>{version.runs} 次运行</span>
          <small>{version.total} 格</small>
          {version.passed > 0 && <Badge tone="ok">{version.passed} 通过</Badge>}
          {version.failed > 0 && (
            <Badge tone="err">{version.failed} 失败</Badge>
          )}
          {version.unstable > 0 && (
            <Badge tone="warn">{version.unstable} 不稳定</Badge>
          )}
          {version.unverified > 0 && (
            <Badge tone="warn">{version.unverified} 无法判定</Badge>
          )}
          {version.blocked > 0 && (
            <Badge tone="warn">{version.blocked} 阻塞或未完成</Badge>
          )}
          {version.incomplete > 0 && (
            <Badge tone="warn" title="证据不完整的结果格单独计数">
              {version.incomplete} 缺证
            </Badge>
          )}
          {version.skipped > 0 && (
            <Badge tone="muted">{version.skipped} 跳过</Badge>
          )}
          {onOpenRun && (
            <button
              type="button"
              className="rq-open"
              title={`打开运行 ${version.runId}`}
              onClick={() => onOpenRun(workspaceId, version.runId)}
            >
              打开运行
            </button>
          )}
        </span>
      </div>
      {(providers.length > 0 || version.unverifiedInputs) && (
        <div className="rt-diagnostics">
          {providers.length > 0 && (
            <span
              className="s4-preflight-context"
              title={providers.join("\n")}
              style={{ minWidth: 0, overflowWrap: "anywhere" }}
            >
              提供者：{providers.join("；")}
            </span>
          )}
          {version.unverifiedInputs && (
            <Badge tone="warn" title="无法从归档核实该版本使用的输入或提供者">
              输入无法核实
            </Badge>
          )}
        </div>
      )}
    </article>
  );
}

function AssetRow({
  workspaceId,
  asset,
  onOpenRun,
}: {
  workspaceId: string;
  asset: QualityAsset;
  onOpenRun?: (workspaceId: string, runId: string) => void;
}) {
  return (
    <article className="rt-row">
      <div className="rt-row-head">
        <span className="rt-row-title">
          <strong>
            <code className="rq-path">{asset.path}</code>
          </strong>
          <small>
            {[asset.appId || "应用归属未知", asset.runId && `最近覆盖 ${asset.cases} 个用例`].filter(Boolean).join(" · ")}
          </small>
        </span>
        <span className="rt-row-summary">
          <Badge tone={assetStateTone[asset.state]}>
            {assetStateLabel[asset.state]}
          </Badge>
          {asset.status && <RunStatusBadge status={asset.status} />}
          <Badge tone={asset.verified ? "ok" : "muted"}>
            {asset.verified ? "已认证" : "未认证"}
          </Badge>
          {onOpenRun && asset.runId && (
            <button
              type="button"
              className="rq-open"
              title={`打开最近记录该资产的运行 ${asset.runId}`}
              onClick={() => onOpenRun(workspaceId, asset.runId)}
            >
              打开运行
            </button>
          )}
        </span>
      </div>
    </article>
  );
}

export function RunQuality({
  workspaces,
  defaultWorkspaceId = "",
  onOpenRun,
}: {
  workspaces: readonly QualityWorkspace[];
  defaultWorkspaceId?: string;
  onOpenRun?: (workspaceId: string, runId: string) => void;
}) {
  const [state, setState] = useState<QualityState>();
  const [choice, setChoice] = useState("");
  const [stateFilter, setStateFilter] = useState("all");
  const options = useMemo(() => {
    const seen = new Set<string>();
    return workspaces.filter((item) => {
      if (!item.workspaceId || seen.has(item.workspaceId)) return false;
      seen.add(item.workspaceId);
      return true;
    });
  }, [workspaces]);
  const selected = useMemo(() => {
    if (choice && options.some((item) => item.workspaceId === choice))
      return choice;
    if (
      defaultWorkspaceId &&
      options.some((item) => item.workspaceId === defaultWorkspaceId)
    ) {
      return defaultWorkspaceId;
    }
    return options[0]?.workspaceId ?? choice;
  }, [choice, options, defaultWorkspaceId]);
  useEffect(() => {
    if (!selected) return;
    let active = true;
    call("run.quality", selected, { limit: 30 })
      .then((report) => {
        if (active) setState({ workspace: selected, report });
      })
      .catch((reason) => {
        if (!active) return;
        setState({
          workspace: selected,
          error:
            reason instanceof Error ? reason.message : "版本与资产记录读取失败",
        });
      });
    return () => {
      active = false;
    };
  }, [selected]);

  const current = state && state.workspace === selected ? state : undefined;
  const report = current && "report" in current ? current.report : undefined;
  const versions = useMemo(
    () =>
      [...(report?.versions ?? [])].sort(
        (left, right) => Date.parse(right.latestAt) - Date.parse(left.latestAt),
      ),
    [report],
  );
  const assets = report?.assets ?? [];
  const assetCounts = useMemo(() => {
    const counts = new Map<AssetState, number>();
    for (const asset of assets)
      counts.set(asset.state, (counts.get(asset.state) ?? 0) + 1);
    return counts;
  }, [assets]);
  const filteredAssets =
    stateFilter === "all"
      ? assets
      : assets.filter((asset) => asset.state === stateFilter);

  return (
    <>
      <div className="rt-toolbar">
        <select
          value={selected}
          aria-label="选择工作区"
          disabled={!options.length}
          onChange={(event) => {
            setChoice(event.target.value);
            setStateFilter("all");
          }}
        >
          {options.length ? (
            options.map((item) => (
              <option key={item.workspaceId} value={item.workspaceId}>
                {item.name || item.workspaceId}
              </option>
            ))
          ) : (
            <option value="">没有可选择的工作区</option>
          )}
        </select>
        {report && <small>最近 {report.runs} 次已结束的本地运行</small>}
      </div>
      {!selected ? (
        <EmptyState title="没有可选择的工作区" />
      ) : !current ? (
        <Skeleton lines={6} />
      ) : "error" in current ? (
        <p role="alert">{current.error}</p>
      ) : (
        report && (
          <>
            {report.unavailable.length > 0 && (
              <div className="rq-note" aria-label="无法读取的运行">
                <small>无法读取的运行</small>
                {report.unavailable.map((item) => (
                  <Badge tone="warn" key={item}>
                    {item}
                  </Badge>
                ))}
              </div>
            )}
            <section className="rq-section" aria-label="版本趋势">
              <div className="rq-section-head">
                <strong>版本</strong>
                <small>构建与提交为运行记录声明值，未与设备当前安装比对</small>
              </div>
              {versions.length ? (
                <div className="rt-list">
                  {versions.map((version, index) => (
                    <VersionRow
                      key={`${version.appId}\n${version.platform}\n${version.build}\n${version.commit}\n${version.latestAt}\n${index}`}
                      workspaceId={selected}
                      version={version}
                      onOpenRun={onOpenRun}
                    />
                  ))}
                </div>
              ) : (
                <small className="rq-empty-line">
                  近期没有可汇总的本地运行
                </small>
              )}
            </section>
            <section className="rq-section" aria-label="资产状态">
              <div className="rq-section-head">
                <strong>资产</strong>
                {assets.length > 0 && (
                  <SegmentedControl
                    ariaLabel="按状态筛选资产"
                    value={stateFilter}
                    onChange={setStateFilter}
                    items={[
                      { id: "all", label: "全部", count: assets.length },
                      ...assetStates
                        .filter((assetState) => assetCounts.has(assetState))
                        .map((assetState) => ({
                          id: assetState,
                          label: assetStateLabel[assetState],
                          count: assetCounts.get(assetState),
                        })),
                    ]}
                  />
                )}
              </div>
              {filteredAssets.length ? (
                <div className="rt-list">
                  {filteredAssets.map((asset) => (
                    <AssetRow
                      key={JSON.stringify([asset.appId, asset.path])}
                      workspaceId={selected}
                      asset={asset}
                      onOpenRun={onOpenRun}
                    />
                  ))}
                </div>
              ) : (
                <small className="rq-empty-line">
                  {assets.length ? "该状态下没有资产" : "未发现用例文件或历史记录"}
                </small>
              )}
            </section>
          </>
        )
      )}
    </>
  );
}
