import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import type {
  EvidenceItem,
  EvidencePayload,
  Event,
  RunTraceEntry,
} from "../generated/protocol";
import { Badge, date, json } from "../components/ui";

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
        throw new Error("Trace 归属与原运行/尝试不一致");
      // Each request reads one snapshot, but only the requested lane advances.
      // A concurrently returned input page cannot replace the event history.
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
        const error = cause instanceof Error ? cause.message : "Trace 读取失败";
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
        throw new Error("证据与此原生输入的来源不一致");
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
    <section className="panel run-trace" aria-label="运行 Trace">
      <h2>运行 Trace</h2>
      <p className="muted">
        事件历史保留写入时的原始数据；当前输入区显示读取时的最新结算事实，不能替代历史。
        画面和树只展示明确 afterInput 证据；网络请求不按时间推断因果。
      </p>
      {!online ? (
        <p role="status">
          执行引擎连接尚未就绪，当前事实暂不可读取；封存输入仍可在报告时间线查看。
        </p>
      ) : null}
      <section aria-label="持久事件历史" aria-busy={history.busy}>
        <div className="panel-heading">
          <h3>持久事件历史</h3>
          <button
            disabled={!online || history.busy}
            onClick={() => void load("history")}
          >
            刷新事件历史
          </button>
        </div>
        <p className="muted">
          按原始事件序号分页。每项 data 是该事件写入时的来源数据。
        </p>
        {online && (
          <p role="status">
            {history.busy
              ? "正在读取事件历史。"
              : `事件页读取水位：${history.asOf || "尚未读取"}`}
          </p>
        )}
        {history.error && <p role="alert">{history.error}</p>}
        <ol className="trace-timeline">
          {history.items.map((event) => (
            <li key={event.seq} data-trace-event={event.seq}>
              <strong>{event.kind}</strong>
              <p>
                seq：<code>{event.seq}</code> · at：
                <time dateTime={event.at}>{event.at}</time>
              </p>
              <p>
                subject：<code>{event.subjectId}</code> · workspace：
                <code>{event.workspaceId}</code>
              </p>
              <details>
                <summary>来源 payload（data）</summary>
                <pre>{json(event.data)}</pre>
              </details>
            </li>
          ))}
        </ol>
        {online && !history.busy && !history.error && !history.items.length && (
          <p>当前范围没有已持久化的事件。</p>
        )}
        {history.next && (
          <button
            disabled={!online || history.busy}
            onClick={() => void load("history", history.next)}
          >
            继续读取事件历史
          </button>
        )}
      </section>
      <section aria-label="当前输入事实" aria-busy={inputs.busy}>
        <div className="panel-heading">
          <h3>当前输入事实</h3>
          <button
            disabled={!online || inputs.busy}
            onClick={() => void load("inputs")}
          >
            刷新当前输入
          </button>
        </div>
        <p className="muted">
          按输入准入顺序独立分页；每条是当前文档中的结算结果，不表示事件发生时的状态。
        </p>
        {online && (
          <p role="status">
            {inputs.busy
              ? "正在读取当前输入。"
              : `输入页读取水位：${inputs.asOf || "尚未读取"}`}
          </p>
        )}
        {inputs.error && <p role="alert">{inputs.error}</p>}
        {error && <p role="alert">{error}</p>}
        <ol className="trace-timeline">
          {inputs.items.map(({ input, evidence }) => (
            <li key={input.inputId} data-trace-input={input.inputId}>
              <div className="panel-heading">
                <strong>{input.operation}</strong>
                <Badge state={input.settlement}>{input.settlement}</Badge>
              </div>
              <small>
                <code>{input.inputId}</code> · {input.deviceId} ·{" "}
                {input.attemptId || "运行级操作"}
              </small>
              {input.execution?.act && (
                <p>
                  effect：{input.execution.act.effect} · failure：
                  {input.execution.act.failure || "无"}
                </p>
              )}
              {input.errorCode && <p>{input.errorCode}</p>}
              <details>
                <summary>输入与确定性事实</summary>
                <pre>{json(input)}</pre>
              </details>
              <div className="trace-filmstrip">
                {evidence
                  .filter((item) => item.afterInput === input.inputId)
                  .map((item) => (
                    <button
                      key={item.evidenceId}
                      disabled={
                        !online ||
                        evidenceBusy ||
                        item.availability !== "available"
                      }
                      onClick={() => void open(item, input.inputId)}
                    >
                      {item.kind} · capture {item.captureSeq || "无"} ·{" "}
                      {item.truncated ? "截断 · " : ""}
                      {item.availability} · {date(item.createdAt)}
                    </button>
                  ))}
              </div>
              {!evidence.some((item) => item.afterInput === input.inputId) && (
                <p className="muted">没有明确链接到此输入的 after 证据。</p>
              )}
            </li>
          ))}
        </ol>
        {online && !inputs.busy && !inputs.error && !inputs.items.length && (
          <p>当前范围没有已登记的原生输入。</p>
        )}
        {inputs.next && (
          <button
            disabled={!online || inputs.busy}
            onClick={() => void load("inputs", inputs.next)}
          >
            继续读取当前输入
          </button>
        )}
        {payload && (
          <aside className="trace-evidence" aria-label="Trace 关联证据">
            <h3>
              {payload.item.kind} · {payload.item.captureSeq}
            </h3>
            <p>
              <code>{payload.item.afterInput}</code> · {payload.item.appContext}{" "}
              · {payload.item.truncated ? "证据被截断" : "证据未标截断"}
            </p>
            {payload.item.kind.includes("screenshot") ? (
              <img
                src={"data:image/png;base64," + payload.base64}
                alt={"输入 " + payload.item.afterInput + " 后真实截图"}
              />
            ) : (
              <pre>{content}</pre>
            )}
          </aside>
        )}
      </section>
      <p className="muted">
        设备日志流尚无正式读取接口，本页不会将 Engine 事件伪装为设备日志。
      </p>
    </section>
  );
}
