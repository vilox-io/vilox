import { formatDuration } from "../../run-submission";
import { Activity, ChevronRight, CircleAlert, Clock3 } from "lucide-react";
import type { HomeModelCall, HomeModelCapability } from "./session";
import { parseRFC3339Milliseconds, summarizeModelCallTiming } from "./model-usage-timing";
import "./model-usage.css";

const ROLE_LABELS: Record<HomeModelCapability, string> = {
  generate: "主模型",
  decide: "决策模型",
  vision: "视觉模型",
};

const TOKEN_FORMAT = new Intl.NumberFormat("zh-CN");

function formatTokens(value: number) {
  return TOKEN_FORMAT.format(value);
}

function formatStartedAt(millis: number) {
  const date = new Date(millis);
  const pad = (part: number) => String(part).padStart(2, "0");
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}.${String(date.getMilliseconds()).padStart(3, "0")}`;
}

interface TokenAggregate {
  total: number;
  known: number;
}

function aggregateTokens(calls: HomeModelCall[], field: "inputTokens" | "outputTokens"): TokenAggregate {
  let total = 0;
  let known = 0;
  for (const call of calls) {
    const value = call[field];
    if (typeof value === "number" && Number.isFinite(value) && value >= 0) {
      total += value;
      known += 1;
    }
  }
  return { total, known };
}

function tokenAggregateLabel(label: string, aggregate: TokenAggregate, totalCalls: number) {
  if (aggregate.known === 0) return `${label}未提供`;
  const total = `${label} ${formatTokens(aggregate.total)}`;
  return aggregate.known < totalCalls
    ? `${total}（${aggregate.known}/${totalCalls} 次已知）`
    : total;
}

function callTokenLabel(value?: number) {
  return typeof value === "number" && Number.isFinite(value) && value >= 0
    ? formatTokens(value)
    : "未提供";
}

export function ModelUsage({ calls }: { calls: HomeModelCall[] }) {
  if (!calls.length) return null;

  const timing = summarizeModelCallTiming(calls);
  const cumulativeLabel = timing.cumulativeCount === 0
    ? "调用累计耗时 未提供"
    : `调用累计耗时 ${formatDuration(timing.cumulativeMs)}${timing.cumulativeCount < calls.length ? `（${timing.cumulativeCount}/${calls.length} 次有效）` : ""}`;
  const concurrentLabel = timing.concurrentCount === 0
    ? "模型并发占用 未提供"
    : `模型并发占用 ${formatDuration(timing.concurrentMs)}${timing.concurrentCount < calls.length ? `（${timing.concurrentCount}/${calls.length} 次有效区间）` : ""}`;
  const inputTokens = aggregateTokens(calls, "inputTokens");
  const outputTokens = aggregateTokens(calls, "outputTokens");
  const tokenSummary = inputTokens.known === 0 && outputTokens.known === 0
    ? "Token 未提供"
    : `${tokenAggregateLabel("输入", inputTokens, calls.length)} · ${tokenAggregateLabel("输出", outputTokens, calls.length)}`;
  const failureCount = calls.filter(call => Boolean(call.errorCode?.trim())).length;

  return (
    <details className="home-model-usage">
      <summary className="home-model-usage-summary">
        <ChevronRight className="home-model-usage-chevron" size={14} strokeWidth={2} aria-hidden="true" />
        <span className="home-model-usage-title">
          <Activity size={14} strokeWidth={1.75} aria-hidden="true" />
          模型用量
        </span>
        <span className="home-model-usage-stat">{calls.length} 次调用</span>
        <span className="home-model-usage-stat" title="各次已完成模型调用耗时之和，并发调用重复计入。">
          <Clock3 size={12} strokeWidth={1.75} aria-hidden="true" />
          {cumulativeLabel}
        </span>
        <span className="home-model-usage-stat" title="按 [startedAt, startedAt + durationMs] 区间并集计算，重叠的并发调用只计一次。">
          <Clock3 size={12} strokeWidth={1.75} aria-hidden="true" />
          {concurrentLabel}
        </span>
        <span className="home-model-usage-stat">{tokenSummary}</span>
        {failureCount > 0 && (
          <span className="home-model-usage-failed">
            <CircleAlert size={12} strokeWidth={1.75} aria-hidden="true" />
            {failureCount} 次失败
          </span>
        )}
      </summary>
      <ol className="home-model-usage-list">
        {calls.map((call, index) => {
          const errorCode = call.errorCode?.trim();
          const startedMillis = parseRFC3339Milliseconds(call.startedAt);
          const startedAt = startedMillis === undefined ? undefined : formatStartedAt(startedMillis);
          const durationValid = typeof call.durationMs === "number" && Number.isFinite(call.durationMs) && call.durationMs >= 0;
          const key = `${call.startedAt}-${call.capability}-${call.model}-${index}`;
          return (
            <li key={key} className={`home-model-call${errorCode ? " home-model-call--failed" : ""}`}>
              <div className="home-model-call-head">
                <span className="home-model-call-role">{ROLE_LABELS[call.capability] ?? call.capability}</span>
                <strong className="home-model-call-model" title={call.model || undefined}>
                  {call.model || "未知模型"}
                </strong>
                <span className="home-model-call-duration" title={durationValid ? undefined : "耗时无效"}>
                  {formatDuration(call.durationMs)}
                </span>
              </div>
              <div className="home-model-call-meta">
                {call.provider && <span>{call.provider}</span>}
                {call.connectionId && <span title={call.connectionId}>连接 {call.connectionId}</span>}
                <span>
                  输入 {callTokenLabel(call.inputTokens)} · 输出 {callTokenLabel(call.outputTokens)}
                </span>
                {startedAt ? (
                  <time dateTime={call.startedAt || undefined} title={call.startedAt || undefined}>
                    {startedAt}
                  </time>
                ) : call.startedAt ? (
                  <span title={call.startedAt}>开始时间无效</span>
                ) : (
                  <span>开始时间未记录</span>
                )}
              </div>
              {errorCode && (
                <div className="home-model-call-error">
                  <CircleAlert size={12} strokeWidth={1.75} aria-hidden="true" />
                  <span>失败</span>
                  <code>{errorCode}</code>
                </div>
              )}
            </li>
          );
        })}
      </ol>
    </details>
  );
}
