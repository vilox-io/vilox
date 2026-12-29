import { useMemo, useState, type Ref } from "react";
import { ImagePlus, Play, ShieldCheck } from "lucide-react";
import type { RunPreflight, RunPreflightSelection } from "../generated/protocol";
import { caseFileName, deviceName, formatSize } from "../run-submission";
import { Button, SegmentedControl, StatusDot } from "../ui";

const READINESS_ROW_LIMIT = 200;

const READINESS_STATUSES = ["ready", "authoring", "blocked", "unknown"] as const;
type ReadinessStatus = (typeof READINESS_STATUSES)[number];
const ALL_STATUSES = "all";

const STATUS_LABELS: Record<ReadinessStatus, string> = {
  ready: "就绪",
  authoring: "待建图",
  blocked: "阻塞",
  unknown: "未知",
};

const STATUS_TONES = {
  ready: "ok",
  authoring: "info",
  blocked: "err",
  unknown: "muted",
} as const;

function selectionEmpty(selection?: RunPreflightSelection) {
  return !selection || selection.cells.length === 0
    || selection.cases.length === 0 || selection.deviceIds.length === 0;
}

export function PreflightReport({
  preflight,
  deviceList,
  resultPanel,
  launching,
  authoringReady,
  authoringHint,
  onStartSelection,
}: {
  preflight: RunPreflight;
  deviceList: Parameters<typeof deviceName>[1];
  resultPanel?: Ref<HTMLDivElement>;
  launching?: boolean;
  authoringReady?: boolean;
  authoringHint?: string;
  onStartSelection?: (kind: "ready" | "authoring") => void;
}) {
  const [statusFilter, setStatusFilter] = useState<string>(ALL_STATUSES);
  const [expanded, setExpanded] = useState(false);
  const readiness = preflight.readiness;
  const { messages, shared } = useMemo(() => {
    const messages = new Map<string, string[]>();
    const shared = preflight.checks.filter(check => {
      if (!check.caseId || !readiness.length) return true;
      const key = JSON.stringify([check.caseId, check.deviceId ?? ""]);
      if (!messages.has(key)) messages.set(key, []);
      messages.get(key)!.push(check.message);
      return false;
    });
    return { messages, shared };
  }, [preflight, readiness]);
  const counts = useMemo(() => {
    const tally = new Map<ReadinessStatus, number>();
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
  const readyEmpty = selectionEmpty(preflight.ready);
  const authoringEmpty = selectionEmpty(preflight.authoring);
  const readyReason = readyEmpty ? "没有就绪格" : "";
  const authoringReason = authoringEmpty
    ? "没有待建图的格"
    : !authoringReady
      ? authoringHint || "先在高级选项指定参考设备"
      : "";

  return (
    <div ref={resultPanel} className="s4-preflight" role="region" aria-label="运行前检查结果" aria-live="polite">
      <div className="s4-preflight-head">
        <ShieldCheck size={14} strokeWidth={1.75} aria-hidden="true" />
        <strong>运行前检查</strong>
        <span className="s4-preflight-cells">{preflight.cells} 次计划执行</span>
      </div>

      {onStartSelection && (
        <div className="s4-preflight-actions">
          <Button
            variant="secondary"
            size="sm"
            icon={<Play size={13} strokeWidth={1.75} aria-hidden="true" />}
            disabled={launching}
            disabledReason={readyReason || undefined}
            onClick={() => onStartSelection("ready")}
          >
            仅运行就绪项{readyEmpty ? "" : `（${preflight.ready.cells.length}）`}
          </Button>
          {authoringReady !== undefined && (
            <Button
              variant="secondary"
              size="sm"
              icon={<ImagePlus size={13} strokeWidth={1.75} aria-hidden="true" />}
              disabled={launching}
              disabledReason={authoringReason || undefined}
              onClick={() => onStartSelection("authoring")}
            >
              批量建图{authoringEmpty ? "" : `（${preflight.authoring.cells.length}）`}
            </Button>
          )}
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
                          ...(messages.get(JSON.stringify([entry.caseId, ""])) ?? []),
                          ...(messages.get(JSON.stringify([entry.caseId, entry.deviceId])) ?? []),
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
