import { formatDuration } from "../../run-submission";
import { Activity, ChevronRight, CircleAlert, Clock3 } from "lucide-react";
import type { HomeModelCall, HomeModelCapability } from "./session";
import "./model-usage.css";

const ROLE_LABELS: Record<HomeModelCapability, string> = {
  generate: "主模型",
  decide: "操作模型",
  vision: "视觉模型",
};

const TOKEN_FORMAT = new Intl.NumberFormat("zh-CN");

function formatTokens(value: number) {
  return TOKEN_FORMAT.format(value);
}

function formatStartedAt(value: string) {
  const millis = Date.parse(value);
  if (Number.isNaN(millis)) return value;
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

  const totalDuration = calls.reduce(
    (total, call) => total + (Number.isFinite(call.durationMs) && call.durationMs > 0 ? call.durationMs : 0),
    0,
  );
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
        <span className="home-model-usage-stat">
          <Clock3 size={12} strokeWidth={1.75} aria-hidden="true" />
          调用合计 {formatDuration(totalDuration)}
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
          const startedAt = formatStartedAt(call.startedAt);
          const key = `${call.startedAt}-${call.capability}-${call.model}-${index}`;
          return (
            <li key={key} className={`home-model-call${errorCode ? " home-model-call--failed" : ""}`}>
              <div className="home-model-call-head">
                <span className="home-model-call-role">{ROLE_LABELS[call.capability] ?? call.capability}</span>
                <strong className="home-model-call-model" title={call.model || undefined}>
                  {call.model || "未知模型"}
                </strong>
                <span className="home-model-call-duration">{formatDuration(call.durationMs)}</span>
              </div>
              <div className="home-model-call-meta">
                {call.provider && <span>{call.provider}</span>}
                {call.connectionId && <span title={call.connectionId}>连接 {call.connectionId}</span>}
                <span>
                  输入 {callTokenLabel(call.inputTokens)} · 输出 {callTokenLabel(call.outputTokens)}
                </span>
                {startedAt && (
                  <time dateTime={call.startedAt || undefined} title={call.startedAt || undefined}>
                    {startedAt}
                  </time>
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
