import { useEffect, useMemo, useState } from "react";
import { Braces, Check, Copy, FileWarning, X } from "lucide-react";
import { Skeleton, toast } from "../../ui";
import { StudioError } from "../../bridge";
import type { MockRule } from "../../generated/protocol";
import {
  bodyByteLength,
  byteText,
  flowLocation,
  flowMockLabel,
  mockUnavailableReason,
  methodClass,
  originalResponseBody,
  requestBody,
  responseBody,
} from "../../network-inspection";
import { BodyPane, HeaderTable } from "../NetworkInspection";
import { captureFlow, type CaptureFlow, type CaptureFlowSummary, type MockList, type RunFlowCell } from "./rpc";
import { ruleForFlow } from "./model";
import "./FlowInspector.css";

export function FlowInspector({
  summary,
  workspace,
  runCell,
  online,
  library,
  mockingFlowId,
  onMock,
  onPatchField,
  readOnly = false,
}: {
  summary: CaptureFlowSummary;
  workspace: string;
  runCell?: RunFlowCell;
  online: boolean;
  library?: MockList | null;
  mockingFlowId?: string;
  onMock?: () => void;
  onPatchField?: (pointer: string, value: unknown) => Promise<void>;
  readOnly?: boolean;
}) {
  const [flow, setFlow] = useState<CaptureFlow | null>(null);
  const [error, setError] = useState("");
  const [summaryOnly, setSummaryOnly] = useState(false);
  const [loading, setLoading] = useState(false);
  const [tab, setTab] = useState<"request" | "response">("response");
  const [editField, setEditField] = useState<{ pointer: string; text: string; originalText: string } | null>(null);
  const [fieldError, setFieldError] = useState("");
  const [busy, setBusy] = useState(false);
  const { runId, caseId, deviceId, attempt } = runCell ?? {};

  useEffect(() => {
    setFlow(null);
    setError("");
    setSummaryOnly(false);
    setEditField(null);
    if (!online || !workspace) return;
    if (summary.lifecycle === "open") {
      setLoading(false);
      return;
    }
    let active = true;
    setLoading(true);
    void captureFlow(workspace, summary.flowId, runId && caseId && deviceId && attempt ? { runId, caseId, deviceId, attempt } : undefined)
      .then((value) => {
        if (active) setFlow(value);
      })
      .catch((reason) => {
        if (!active) return;
        if (reason instanceof StudioError && (reason.code === "RUN_FLOW_DETAIL_UNAVAILABLE" || reason.code === "NOT_FOUND")) {
          setSummaryOnly(true);
          return;
        }
        setError(reason instanceof Error ? reason.message : "请求详情读取失败");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [summary.flowId, summary.lifecycle, workspace, online, runId, caseId, deviceId, attempt]);

  const rule: MockRule | null = useMemo(() => {
    if (!library) return null;
    return ruleForFlow(library, flow ?? summary);
  }, [flow, library, summary]);

  const request = flow ? requestBody(flow) : "";
  const delivered = flow ? responseBody(flow) : "";
  const original = flow ? originalResponseBody(flow) : "";
  const modified = Boolean(flow?.patched && original && original !== delivered);
  const mockLabel = flow ? flowMockLabel(flow) : "";
  const location = flowLocation(flow?.url ?? summary.url);
  const protocol = flow?.protocol ?? summary.protocol;
  const mockReason = !online ? "引擎未连接" : mockingFlowId ? "正在创建 Mock"
    : flow ? mockUnavailableReason(flow) : loading ? "正在读取请求详情" : "请求详情不可用";
  const canMock = !readOnly && !mockReason;
  const allowPatch = canMock && onPatchField;

  function copyPointer(pointer: string) {
    void navigator.clipboard.writeText(pointer).then(
      () => toast("已复制字段路径", "ok"),
      () => undefined,
    );
  }

  function editPointer(pointer: string, value: unknown) {
    setFieldError("");
    const text = JSON.stringify(value, null, 2);
    setEditField({ pointer, text, originalText: text });
    copyPointer(pointer);
  }

  async function saveField() {
    if (!editField || busy || !onPatchField) return;
    let value: unknown;
    try {
      value = editField.text.trim() ? JSON.parse(editField.text) : "";
    } catch {
      value = editField.text;
    }
    setBusy(true);
    try {
      await onPatchField(editField.pointer, value);
      setEditField(null);
    } catch (reason) {
      setFieldError(reason instanceof Error ? reason.message : "字段修改保存失败");
    } finally {
      setBusy(false);
    }
  }

  const requestSize = request ? byteText(bodyByteLength(request)) : "—";
  const responseSize = delivered ? byteText(bodyByteLength(delivered)) : "—";

  return (
    <div className="mock-flow-inspector">
      <header className="mock-inspector-head">
        <div className="mock-inspector-title">
          <div className="mock-inspector-badges">
            <span className={"mock-status " + ((summary.status ?? 0) >= 400 ? "is-error" : "")}>
              {summary.status ?? "—"}
            </span>
            {protocol && <span className="mock-protocol">{protocol}</span>}
            {summary.lifecycle === "open" && <span className="mock-badge">请求进行中</span>}
            {(readOnly || runCell) && <span className="mock-badge">{runCell ? "归档只读" : "只读"}</span>}
            {mockLabel && (
              <span className="mock-badge">
                <Braces size={12} strokeWidth={1.75} />
                {mockLabel}
                {rule ? ` · ${rule.name || rule.match.path}` : ""}
              </span>
            )}
            <span className="mock-toolbar-spacer" />
            {!readOnly && onMock && (
              <button
                type="button"
                className="mock-mock-this"
                disabled={!canMock}
                title={mockReason || (runCell ? "从归档响应创建工作区规则" : undefined)}
                onClick={onMock}
              >
                {mockingFlowId === summary.flowId ? "创建中..." : runCell ? "从归档创建 Mock" : "Mock 这个"}
              </button>
            )}
          </div>
          <div className="mock-request-line">
            <span className={"mock-method " + methodClass(flow?.method ?? summary.method)}>
              {flow?.method ?? summary.method}
            </span>
            <code title={flow?.url ?? summary.url}>{flow?.url ?? summary.url}</code>
          </div>
        </div>
      </header>
      <div className="mock-inspector-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={tab === "request"}
          className={tab === "request" ? "is-selected" : ""}
          onClick={() => setTab("request")}
        >
          请求
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={tab === "response"}
          className={tab === "response" ? "is-selected" : ""}
          onClick={() => setTab("response")}
        >
          响应
        </button>
      </div>
      <div className="mock-inspector-body">
        {loading && (
          <div className="mock-detail-skeleton">
            <Skeleton lines={3} />
          </div>
        )}
        {summary.lifecycle === "open" && !loading && (
          <div className="mock-detail-skeleton" aria-label="请求进行中">
            <Skeleton lines={3} />
          </div>
        )}
        {summaryOnly && (
          <div className="mock-detail-error">
            <FileWarning size={24} strokeWidth={1.5} aria-hidden="true" />
            <strong>{runCell ? "此运行仅保存了流量摘要" : "仅有流量摘要"}</strong>
            <p>耗时 {summary.durationMs === undefined ? "—" : `${summary.durationMs} ms`} · 记录大小 {byteText(summary.sizeBytes)}</p>
            {summary.error && <p>{summary.error}</p>}
          </div>
        )}
        {error && (
          <div className="mock-detail-error" role="alert">
            <FileWarning size={24} strokeWidth={1.5} aria-hidden="true" />
            <strong>流量详情读取失败</strong>
            <p>{error}</p>
          </div>
        )}
        {flow?.error && <p className="mock-inline-error">{flow.error}</p>}
        {flow?.decodeError && <p className="mock-inline-error">{flow.decodeError}</p>}
        {flow && !loading && tab === "request" && (
          <div className="mock-request-pane">
            <dl className="mock-facts">
              <dt>方法</dt>
              <dd>{flow.method}</dd>
              <dt>Host</dt>
              <dd>{location.host}</dd>
              <dt>请求大小</dt>
              <dd>{requestSize}</dd>
              <dt>耗时</dt>
              <dd>{flow.durationMs === undefined ? "—" : `${Math.round(flow.durationMs)} ms`}</dd>
            </dl>
            <HeaderTable title="请求头" headers={flow.requestHeaders} open />
            <BodyPane
              title="请求正文"
              body={request || "(无请求正文)"}
              readOnly
              hint={readOnly ? "点击字段复制路径" : undefined}
              onPointer={readOnly ? copyPointer : undefined}
            />
          </div>
        )}
        {flow && !loading && tab === "response" && (
          <div className="mock-response-pane">
            <div className="mock-response-facts">
              <span>
                <strong>{flow.status ?? "—"}</strong>
                <small>状态</small>
              </span>
              <span>
                <strong>{responseSize}</strong>
                <small>响应大小</small>
              </span>
              <span>
                <strong>{flow.durationMs === undefined ? "—" : `${Math.round(flow.durationMs)} ms`}</strong>
                <small>耗时</small>
              </span>
            </div>
            {readOnly ? (
              <BodyPane
                title="响应正文"
                body={delivered || "(无响应正文)"}
                readOnly
                hint="点击字段复制路径"
                onPointer={copyPointer}
              />
            ) : modified ? (
              <>
                <BodyPane
                  title="原始响应"
                  body={original || "(无响应正文)"}
                  readOnly
                  hint={allowPatch ? "点击字段配置 Mock" : undefined}
                  onPointer={allowPatch ? editPointer : undefined}
                />
                <BodyPane title="修改后响应" body={delivered || "(无响应正文)"} readOnly />
              </>
            ) : (
              <BodyPane
                title={flow.mock ? "Mock 响应" : "响应正文"}
                body={delivered || "(无响应正文)"}
                readOnly
                hint={flow.mock ? "来自当前 Mock 场景" : allowPatch ? "点击字段配置 Mock" : undefined}
                onPointer={allowPatch ? editPointer : undefined}
              />
            )}
            {!readOnly && modified && <p className="mock-hint">原始响应用于生成“改字段”响应,修改后响应是本次实际返回内容。</p>}
            {flow.truncated && <p className="mock-hint">正文超过 1 MB,只显示已保存的部分。</p>}
            {!readOnly && editField && (
              <div className="mock-field-editor" role="dialog" aria-label="修改字段">
                <header>
                  <strong>修改字段</strong>
                  <code title={editField.pointer}>{editField.pointer}</code>
                  <button
                    type="button"
                    className="mock-icon-button"
                    aria-label="取消修改"
                    onClick={() => setEditField(null)}
                  >
                    <X size={14} strokeWidth={1.75} />
                  </button>
                </header>
                <p>值按 JSON 解析;要写入字符串请保留双引号。</p>
                <textarea
                  autoFocus
                  value={editField.text}
                  onChange={(event) => setEditField({ ...editField, text: event.target.value })}
                  onKeyDown={(event) => {
                    if (event.key !== "Escape") return;
                    if (editField.text !== editField.originalText) return;
                    event.preventDefault();
                    event.stopPropagation();
                    setEditField(null);
                  }}
                  aria-label="字段值"
                />
                {fieldError && (
                  <p className="mock-inline-error" role="alert">
                    {fieldError}
                  </p>
                )}
                <footer>
                  <button
                    type="button"
                    className="mock-text-button"
                    onClick={() =>
                      void navigator.clipboard
                        .writeText(editField.pointer)
                        .then(() => toast("已复制路径", "ok"))
                    }
                  >
                    <Copy size={14} strokeWidth={1.75} />
                    复制路径
                  </button>
                  <button
                    type="button"
                    className="mock-primary-button"
                    disabled={busy}
                    onClick={() => void saveField()}
                  >
                    <Check size={14} strokeWidth={1.75} />
                    {busy ? "保存中..." : "保存为改字段响应"}
                  </button>
                </footer>
              </div>
            )}
            <HeaderTable title="响应头" headers={flow.responseHeaders} />
          </div>
        )}
      </div>
    </div>
  );
}
