import { useEffect, useRef, useState } from "react";
import { RefreshCw } from "lucide-react";
import { call } from "../bridge";
import type {
  EvidenceItem,
  EvidencePayload,
  Event,
  RunTraceEntry,
} from "../generated/protocol";
import { Badge, Button } from "../ui";
import { date, json } from "../components/ui";
import "../styles/runs.css";

function text(payload: EvidencePayload) {
  return new TextDecoder("utf-8", { fatal: true }).decode(
    Uint8Array.from(atob(payload.base64), (char) => char.charCodeAt(0)),
  );
}
type TracePage<T> = {
  items: T[];
  next?: string;
  asOf: string;
  busy: boolean;
  error: string;
};
function emptyPage<T>(): TracePage<T> {
  return { items: [], asOf: "", busy: false, error: "" };
}

function settlementTone(settlement: string): "ok" | "warn" | "err" | "info" | "muted" {
  if (settlement === "settled_ok") return "ok";
  if (settlement === "running") return "info";
  if (settlement === "settled_error" || settlement === "interrupted") return "err";
  if (settlement === "not_sent" || settlement === "rejected_before_effect") return "warn";
  return "muted";
}

export function RunTrace({
  workspace,
  runId,
  attemptId,
  online,
}: {
  workspace: string;
  runId: string;
  attemptId?: string;
  online: boolean;
}) {
  const [history, setHistory] = useState<TracePage<Event>>(emptyPage),
    [inputs, setInputs] = useState<TracePage<RunTraceEntry>>(emptyPage);
  const [error, setError] = useState("");
  const [payload, setPayload] = useState<EvidencePayload>(),
    [evidenceBusy, setEvidenceBusy] = useState(false);
  const scope = useRef(0),
    pending = useRef({ history: false, inputs: false }),
    reading = useRef(0);
  async function load(
    part: "history" | "inputs" | "both",
    cursor?: string,
    visit = scope.current,
  ) {
    const readHistory = part !== "inputs",
      readInputs = part !== "history";
    if (
      !online ||
      (readHistory && pending.current.history) ||
      (readInputs && pending.current.inputs)
    )
      return;
    if (readHistory) {
      pending.current.history = true;
      setHistory((previous) => ({ ...previous, busy: true, error: "" }));
    }
    if (readInputs) {
      pending.current.inputs = true;
      setInputs((previous) => ({ ...previous, busy: true, error: "" }));
      if (!cursor) {
        reading.current++;
        setPayload(undefined);
        setEvidenceBusy(false);
        setError("");
      }
    }
    try {
      const page = await call("run.trace", workspace, {
        runId,
        ...(attemptId ? { attemptId } : {}),
        ...(part === "history" && cursor ? { after: cursor } : {}),
        ...(part === "inputs" && cursor ? { inputAfter: cursor } : {}),
        limit: 30,
      });
      if (visit !== scope.current) return;
      if (page.runId !== runId || page.attemptId !== attemptId)
        throw new Error("运行记录与当前运行不一致");
      // Each request reads one snapshot, but only the requested lane advances.
      if (readHistory)
        setHistory((previous) => ({
          items: cursor ? [...previous.items, ...page.events] : page.events,
          next: page.next,
          asOf: page.asOf,
          busy: false,
          error: "",
        }));
      if (readInputs)
        setInputs((previous) => ({
          items: cursor ? [...previous.items, ...page.entries] : page.entries,
          next: page.inputNext,
          asOf: page.asOf,
          busy: false,
          error: "",
        }));
    } catch (cause) {
      if (visit === scope.current) {
        const error = cause instanceof Error ? cause.message : "运行记录读取失败";
        if (readHistory) setHistory((previous) => ({ ...previous, error }));
        if (readInputs) setInputs((previous) => ({ ...previous, error }));
      }
    } finally {
      if (visit === scope.current) {
        if (readHistory) {
          pending.current.history = false;
          setHistory((previous) => ({ ...previous, busy: false }));
        }
        if (readInputs) {
          pending.current.inputs = false;
          setInputs((previous) => ({ ...previous, busy: false }));
        }
      }
    }
  }
  useEffect(() => {
    const visit = ++scope.current;
    pending.current = { history: false, inputs: false };
    reading.current++;
    setHistory(emptyPage());
    setInputs(emptyPage());
    setError("");
    setPayload(undefined);
    setEvidenceBusy(false);
    if (online) void load("both", undefined, visit);
    return () => {
      scope.current++;
      reading.current++;
    };
  }, [workspace, runId, attemptId, online]);
  async function open(item: EvidenceItem, inputId: string) {
    if (
      !online ||
      item.availability !== "available" ||
      item.afterInput !== inputId
    )
      return;
    const visit = scope.current,
      request = ++reading.current;
    setEvidenceBusy(true);
    setPayload(undefined);
    setError("");
    try {
      const value = await call("evidence.read", workspace, {
        evidenceId: item.evidenceId,
      });
      if (visit !== scope.current || request !== reading.current) return;
      if (
        value.item.evidenceId !== item.evidenceId ||
        value.item.afterInput !== inputId ||
        value.item.hash !== item.hash
      )
        throw new Error("证据与此输入的来源不一致");
      setPayload(value);
    } catch (cause) {
      if (visit === scope.current && request === reading.current)
        setError(cause instanceof Error ? cause.message : "证据不可读");
    } finally {
      if (visit === scope.current && request === reading.current)
        setEvidenceBusy(false);
    }
  }
  let content = "";
  if (payload && !payload.item.kind.includes("screenshot")) {
    try {
      content = text(payload);
    } catch {
      content = "此证据为二进制，不能作为文本展示。";
    }
  }
  return (
    <section className="run-trace" aria-label="运行记录">
      <div className="run-trace-head">
        <div>
          <h2>运行记录</h2>
          <small>{history.busy || inputs.busy ? "读取中" : "按发生顺序"}</small>
        </div>
        <Button
          size="sm"
          variant="ghost"
          icon={<RefreshCw size={16} strokeWidth={1.75} />}
          disabled={!online || history.busy || inputs.busy}
          onClick={() => void load("both")}
        >刷新</Button>
      </div>
      {!online && <p className="run-muted">引擎未连接，运行记录暂不可读。</p>}
      {error && <p className="run-warning-text" role="alert">{error}</p>}
      <div className="run-trace-columns">
        <section className="run-trace-lane" aria-label="事件历史" aria-busy={history.busy}>
          <div className="run-lane-head">
            <h3>事件</h3>
            <small>{history.items.length} 条{history.busy ? " · 读取中" : ""}</small>
          </div>
          {history.error && <p className="run-warning-text" role="alert">{history.error}</p>}
          {history.items.length ? <ol className="run-trace-list">
            {history.items.map((event) => (
              <li key={event.seq} data-trace-event={event.seq}>
                <div className="run-trace-row">
                  <strong>{event.kind}</strong>
                  <time dateTime={event.at}>{date(event.at)}</time>
                </div>
                <small><code>#{event.seq}</code> · {event.subjectId}</small>
                <details>
                  <summary>原始内容</summary>
                  <pre>{json(event.data)}</pre>
                </details>
              </li>
            ))}
          </ol> : online && !history.busy && !history.error && <p className="run-empty-line">还没有事件。</p>}
          {history.next && <Button size="sm" variant="ghost" disabled={!online || history.busy} onClick={() => void load("history", history.next)}>继续读取</Button>}
        </section>
        <section className="run-trace-lane" aria-label="输入记录" aria-busy={inputs.busy}>
          <div className="run-lane-head">
            <h3>输入</h3>
            <small>{inputs.items.length} 条{inputs.busy ? " · 读取中" : ""}</small>
          </div>
          {inputs.error && <p className="run-warning-text" role="alert">{inputs.error}</p>}
          {inputs.items.length ? <ol className="run-trace-list">
            {inputs.items.map(({ input, evidence }) => (
              <li key={input.inputId} data-trace-input={input.inputId}>
                <div className="run-trace-row">
                  <strong>{input.operation}</strong>
                  <Badge tone={settlementTone(input.settlement)}>{input.settlement}</Badge>
                </div>
                <small><code>{input.inputId}</code> · {date(input.createdAt)}</small>
                {input.errorCode && <small className="run-warning-text">{input.errorCode}</small>}
                <details>
                  <summary>输入详情</summary>
                  <pre>{json(input)}</pre>
                </details>
                <div className="run-trace-evidence">
                  {evidence
                    .filter((item) => item.afterInput === input.inputId)
                    .map((item) => (
                      <Button
                        key={item.evidenceId}
                        size="sm"
                        variant="ghost"
                        disabled={!online || evidenceBusy || item.availability !== "available"}
                        onClick={() => void open(item, input.inputId)}
                      >{item.kind} · {item.captureSeq || "—"}</Button>
                    ))}
                  {!evidence.some((item) => item.afterInput === input.inputId) &&
                    <small className="run-muted">没有关联证据。</small>}
                </div>
              </li>
            ))}
          </ol> : online && !inputs.busy && !inputs.error && <p className="run-empty-line">还没有输入记录。</p>}
          {inputs.next && <Button size="sm" variant="ghost" disabled={!online || inputs.busy} onClick={() => void load("inputs", inputs.next)}>继续读取</Button>}
          {payload && (
            <aside className="run-trace-evidence-preview" aria-label="关联证据">
              <div className="run-lane-head">
                <h3>{payload.item.kind}</h3>
                <small>#{payload.item.captureSeq || "—"}</small>
              </div>
              <small>{payload.item.appContext}{payload.item.truncated ? " · 已截断" : ""}</small>
              {payload.item.kind.includes("screenshot") ? (
                <img
                  src={"data:image/png;base64," + payload.base64}
                  alt={"输入 " + payload.item.afterInput + " 后截图"}
                />
              ) : (
                <pre>{content}</pre>
              )}
            </aside>
          )}
        </section>
      </div>
    </section>
  );
}
