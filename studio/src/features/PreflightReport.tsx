import { useMemo, useState, type Ref } from "react";
import { ShieldCheck } from "lucide-react";
import { useStudio, type RunNotice } from "../StudioContext";
import type { RunPreflight } from "../generated/protocol";
import { caseFileName, cellKey, deviceName, formatSize, type useRunSubmission } from "../run-submission";
import { Button, Field, Input, Select, SegmentedControl, StatusDot, Switch } from "../ui";
import "./PreflightReport.css";

const READINESS_ROW_LIMIT = 200;

const READINESS_STATUSES = ["ready", "blocked", "unknown"] as const;
type ReadinessStatus = (typeof READINESS_STATUSES)[number];
const ALL_STATUSES = "all";

const STATUS_LABELS: Record<ReadinessStatus, string> = {
  ready: "就绪",
  blocked: "阻塞",
  unknown: "未知",
};

const STATUS_TONES = {
  ready: "ok",
  blocked: "err",
  unknown: "muted",
} as const;

type Submission = ReturnType<typeof useRunSubmission>;

export function ReviewRunHistory({ notice, onClose }: { notice: RunNotice; onClose: () => void }) {
  const studio = useStudio();
  const { workspace } = notice;
  return (
    <Button variant="primary" onClick={() => {
      studio.setRunNotices(items => items.filter(item => item !== notice));
      onClose();
      if (studio.page === "runs" && studio.workspace === workspace) void studio.refreshRuns();
      studio.navigate("runs", { workspaceId: workspace });
    }}>查看运行记录</Button>
  );
}

export function PreflightReport({ submission, deviceList, resultPanel, allowDebug = false }: {
  submission: Submission;
  deviceList: Parameters<typeof deviceName>[1];
  resultPanel?: Ref<HTMLDivElement>;
  allowDebug?: boolean;
}) {
  const { build, changeBuild, preflight, choice, busy } = submission;
  return (
    <>
      {submission.planChanged && (
        <p className="s4-muted" role="status">选择已变化，之前的预检结果已失效，请重新运行前检查。</p>
      )}
      {build && (
        <div className="s4-advanced-grid">
          <Field label="构建依据">
            <Select value={build.by} disabled={busy}
              onChange={event => changeBuild(event.target.value === "commit" ? "commit" : "build", "")}>
              <option value="commit">源码提交</option>
              <option value="build">构建号</option>
            </Select>
          </Field>
          <Field label={build.by === "commit" ? "提交 SHA" : "构建号"}>
            <Input value={build.value} disabled={busy} placeholder={build.by === "commit" ? "完整提交 ID" : "应用构建号"}
              onChange={event => changeBuild(build.by, event.target.value)} />
          </Field>
        </div>
      )}
      {preflight && (
        <ReadinessRows preflight={preflight} deviceList={deviceList} resultPanel={resultPanel}
          caChoice={choice} debugOriginal={allowDebug ? submission.debugOriginal : undefined} />
      )}
    </>
  );
}

function ReadinessRows({
  preflight,
  deviceList,
  resultPanel,
  caChoice,
  debugOriginal,
}: {
  preflight: RunPreflight;
  deviceList: Parameters<typeof deviceName>[1];
  resultPanel?: Ref<HTMLDivElement>;
  caChoice: Submission["choice"];
  debugOriginal?: Submission["debugOriginal"];
}) {
  const [statusFilter, setStatusFilter] = useState<string>(ALL_STATUSES);
  const [expanded, setExpanded] = useState(false);
  const readiness = preflight.readiness;
  const { messages, shared } = useMemo(() => {
    const messages = new Map<string, string[]>();
    const providers = new Map(preflight.confirmation?.providers?.map(p => [p.id, p]));
    for (const cell of preflight.confirmation?.cells ?? []) {
      if (!cell.applicable) continue;
      const description = cell.packageId ? [cell.packageId] : [];
      for (const need of cell.capabilities ?? []) {
        const provider = providers.get(need.id);
        const version = provider?.entry?.version;
        const name = provider?.pluginId ?? "未选择";
        const label = [need.id, need.matchRange && "词框", need.dynamic && "按条件", version ? name + "@" + version : name, provider?.problem]
          .filter(Boolean).join(" ");
        if (!description.includes(label)) description.push(label);
      }
      messages.set(cellKey(cell.caseId, cell.deviceId), description);
    }
    const shared = preflight.checks.filter(check => {
      if (!check.caseId || !readiness.length || check.code === "PLATFORM_NOT_APPLICABLE") return true;
      const key = cellKey(check.caseId, check.deviceId ?? "");
      if (!messages.has(key)) messages.set(key, []);
      messages.get(key)!.push(check.message);
      return false;
    });
    return { messages, shared };
  }, [preflight, readiness]);
  const counts = useMemo(() => {
    const tally = new Map<RunPreflight["readiness"][number]["status"], number>();
    for (const status of READINESS_STATUSES) tally.set(status, 0);
    for (const entry of readiness) {
      tally.set(entry.status, (tally.get(entry.status) ?? 0) + 1);
    }
    return tally;
  }, [readiness]);
  const filtered = useMemo(
    () => statusFilter === ALL_STATUSES
      ? readiness
      : readiness.filter(entry => entry.status === statusFilter),
    [readiness, statusFilter],
  );
  const visible = expanded ? filtered : filtered.slice(0, READINESS_ROW_LIMIT);
  const overflow = filtered.length - visible.length;

  return (
    <div ref={resultPanel} className="s4-preflight" role="region" aria-label="运行前检查结果" aria-live="polite">
      <div className="s4-preflight-head">
        <ShieldCheck size={14} strokeWidth={1.75} aria-hidden="true" />
        <strong>运行前检查</strong>
        <span className="s4-preflight-cells">{preflight.cells} 次计划执行</span>
      </div>

      {caChoice.extra > 0 && (
        <div className="s4-ca-choice">
          <Switch label={`包含证书信任状态未知的 ${caChoice.extra} 格`} checked={caChoice.checked}
            disabled={caChoice.disabled} onChange={caChoice.onChange} />
        </div>
      )}

      {readiness.length > 0 && (
        <div className="s4-readiness">
          <div className="s4-readiness-head">
            <SegmentedControl
              ariaLabel="按状态筛选"
              value={statusFilter}
              onChange={setStatusFilter}
              items={[
                { id: ALL_STATUSES, label: "全部", count: readiness.length },
                ...READINESS_STATUSES.map(status => ({
                  id: status,
                  label: STATUS_LABELS[status],
                  count: counts.get(status) ?? 0,
                })),
              ]}
            />
          </div>
          <div className="s4-preflight-list">
            {visible.length ? (
              visible.map((entry, index) => {
                const status = READINESS_STATUSES.includes(entry.status as ReadinessStatus)
                  ? (entry.status as ReadinessStatus)
                  : "unknown";
                const path = entry.caseId.split("#", 1)[0];
                const detail = [
                  deviceName(entry.deviceId, deviceList),
                  caseFileName(path),
                ].join(" · ");
                return (
                  <div className="s4-preflight-row" key={`${entry.caseId}/${entry.deviceId}/${index}`}>
                    <StatusDot
                      tone={STATUS_TONES[status]}
                      label={STATUS_LABELS[status]}
                    />
                    <span className="s4-preflight-copy">
                      <span className="s4-preflight-message">{entry.title || caseFileName(path)}</span>
                      <small className="s4-preflight-context">
                        {[
                          detail,
                          ...(messages.get(cellKey(entry.caseId, "")) ?? []),
                          ...(messages.get(cellKey(entry.caseId, entry.deviceId)) ?? []),
                        ].filter(Boolean).join(" · ")}
                      </small>
                    </span>
                  </div>
                );
              })
            ) : (
              <p className="s4-preflight-ok">该状态下没有格。</p>
            )}
          </div>
          {overflow > 0 && (
            <button
              type="button"
              className="s4-readiness-more"
              onClick={() => setExpanded(true)}
            >
              显示其余 {overflow} 格
            </button>
          )}
        </div>
      )}

      {debugOriginal && (
        <div className="s4-launcher-heading">
          <span>原计划含 {debugOriginal.unknown} 格未知项，需在运行时确认。</span>
          <Button size="sm" variant="secondary" disabled={caChoice.disabled} onClick={debugOriginal.start}>
            仍按原计划运行（{preflight.readiness.length} 格）
          </Button>
        </div>
      )}

      {shared.length > 0 && (
        <div className="s4-preflight-list">
          {shared.slice(0, expanded ? undefined : READINESS_ROW_LIMIT).map((checkItem, index) => {
            const tone = ({ ok: "ok", warning: "warn", blocked: "err", unknown: "muted" } as const)[checkItem.level] ?? "muted";
            const context = [
              checkItem.deviceId ? deviceName(checkItem.deviceId, deviceList) : "",
              checkItem.caseId ? caseFileName(checkItem.caseId.split("#", 1)[0]) : "",
              checkItem.availableBytes !== undefined ? `可用 ${formatSize(checkItem.availableBytes)}` : "",
              checkItem.referenceBytes !== undefined ? `参考 ${formatSize(checkItem.referenceBytes)}` : "",
              checkItem.referenceRunId ? `参考 ${checkItem.referenceRunId}` : "",
            ].filter(Boolean).join(" · ");
            return (
              <div className="s4-preflight-row" key={index}>
                <StatusDot
                  tone={tone}
                  label={{ ok: "通过", warning: "注意", blocked: "阻塞", unknown: "未知" }[checkItem.level]}
                  title={checkItem.code}
                />
                <span className="s4-preflight-copy">
                  <span className="s4-preflight-message">{checkItem.message}</span>
                  {context && <small className="s4-preflight-context">{context}</small>}
                </span>
              </div>
            );
          })}
          {!expanded && shared.length > READINESS_ROW_LIMIT && (
            <button type="button" className="s4-readiness-more" onClick={() => setExpanded(true)}>查看其余检查结果</button>
          )}
        </div>
      )}
    </div>
  );
}
