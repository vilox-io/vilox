import { useEffect, useMemo, useRef, useState } from "react";
import { Braces, Check, Copy, X } from "lucide-react";
import { call } from "../../bridge";
import { toast } from "../../ui";
import type { Flow, MockLibrary, MockResponse, MockRule } from "../../generated/protocol";
import { readSavedFlowMetadata, savedFlowBodies, savedEvidenceBytes, type SavedFlowBody } from "../../network-inspection";
import { BodyPane, HeaderTable } from "../NetworkInspection";
import {
  activeScene,
  prettyBody,
  previewMockResponse,
  ruleForFullFlow,
  selectedResponse,
  type FlowSummaryWithTiming,
} from "./model";

function originalResponseBody(flow: Flow) {
  const bodies = savedFlowBodies(flow).filter((body) => body.direction === "response");
  return bodies.find((body) => body.decoded) ?? bodies.find((body) => body.kind === "response_body") ?? bodies[0];
}

function requestBody(flow: Flow) {
  const bodies = savedFlowBodies(flow).filter((body) => body.direction === "request");
  return bodies.find((body) => body.decoded) ?? bodies[0];
}

export function FlowInspector({
  summary,
  workspace,
  online,
  library,
  onPatchField,
}: {
  summary: FlowSummaryWithTiming;
  workspace: string;
  online: boolean;
  library: MockLibrary | null;
  onPatchField: (pointer: string, value: unknown) => Promise<void>;
}) {
  const [flow, setFlow] = useState<Flow | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [tab, setTab] = useState<"request" | "response">("response");
  const [bodies, setBodies] = useState<Record<string, string>>({});
  const [bodyError, setBodyError] = useState("");
  const [editField, setEditField] = useState<{ pointer: string; text: string } | null>(null);
  const [fieldError, setFieldError] = useState("");
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  useEffect(() => {
    setFlow(null);
    setError("");
    setBodies({});
    setBodyError("");
    setEditField(null);
    if (!online) return;
    let active = true;
    setLoading(true);
    void readSavedFlowMetadata(summary, workspace, "", () => active && mounted.current, call)
      .then((value) => {
        if (active && value) setFlow(value.flow);
      })
      .catch((reason) => {
        if (active) setError(reason instanceof Error ? reason.message : "请求详情读取失败");
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => { active = false; };
  }, [summary.flowId, workspace, online]);

  useEffect(() => {
    if (!flow || !online) return;
    let active = true;
    const wanted = [originalResponseBody(flow), requestBody(flow)].filter((body): body is SavedFlowBody => !!body);
    void Promise.all(wanted.map(async (body) => {
      const payload = await call("evidence.read", workspace, { evidenceId: body.reference });
      return [body.reference, savedEvidenceBytes(payload, workspace, body)] as const;
    })).then((items) => {
      if (!active || !mounted.current) return;
      const next: Record<string, string> = {};
      for (const [reference, bytes] of items) {
        try {
          const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
          next[reference] = /[\u0000-\u0008\u000b\u000c\u000e-\u001f]/.test(text)
            ? `[二进制 ${bytes.byteLength} bytes]\n${Array.from(bytes.slice(0, 256), (value) => value.toString(16).padStart(2, "0")).join(" ")}`
            : text;
        } catch {
          next[reference] = `[二进制 ${bytes.byteLength} bytes]`;
        }
      }
      setBodies((previous) => ({ ...previous, ...next }));
      setBodyError("");
    }).catch((reason) => {
      if (active && mounted.current) setBodyError(reason instanceof Error ? reason.message : "正文读取失败");
    });
    return () => { active = false; };
  }, [flow?.flowId, workspace, online]);

  const rule: MockRule | null = useMemo(() => {
    if (!flow || !library) return null;
    return ruleForFullFlow(library, flow);
  }, [flow, library]);
  const response: MockResponse | null = rule && library ? selectedResponse(activeScene(library), rule) : null;
  const original = flow ? originalResponseBody(flow) : undefined;
  const request = flow ? requestBody(flow) : undefined;
  const originalText = original ? prettyBody(bodies[original.reference] ?? "", flow?.responseContentType) : "";
  const requestText = request ? prettyBody(bodies[request.reference] ?? "", flow?.requestContentType) : "";
  const delivered = flow?.deliveredResponseBodyRef ? bodies[flow.deliveredResponseBodyRef] : undefined;
  const mockText = flow?.ruleId
    ? delivered ?? previewMockResponse(originalText, response)
    : "";
  const mockResponse = response;
  const matchedRule = rule?.name || rule?.match.path || "此规则";

  async function copyPointer(pointer: string, value: unknown) {
    setFieldError("");
    setEditField({ pointer, text: JSON.stringify(value, null, 2) });
    try {
      await navigator.clipboard.writeText(pointer);
      toast(`已复制 ${pointer}`, "ok");
    } catch {
      toast(`字段路径：${pointer}`, "info");
    }
  }

  async function saveField() {
    if (!editField || busy) return;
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

  return <div className="mock-flow-inspector">
    <header className="mock-inspector-head">
      <div className="mock-inspector-title">
        <div className="mock-inspector-badges">
          <span className={"mock-status " + ((summary.status ?? 0) >= 400 ? "is-error" : "")}>{summary.status ?? "—"}</span>
          <span className="mock-protocol">{summary.protocol ?? "HTTP"}</span>
          {flow?.ruleId && <span className="mock-badge"><Braces size={12} strokeWidth={1.75} />Mock · {matchedRule}</span>}
        </div>
        <div className="mock-request-line">
          <span className={"mock-method " + (flow?.method ?? summary.methodPreview).toLowerCase()}>{flow?.method ?? summary.methodPreview}</span>
          <code title={flow?.url ?? summary.urlPreview}>{flow?.url ?? summary.urlPreview}</code>
        </div>
      </div>
    </header>
    <div className="mock-inspector-tabs" role="tablist">
      <button type="button" role="tab" aria-selected={tab === "request"} className={tab === "request" ? "is-selected" : ""} onClick={() => setTab("request")}>请求</button>
      <button type="button" role="tab" aria-selected={tab === "response"} className={tab === "response" ? "is-selected" : ""} onClick={() => setTab("response")}>响应</button>
    </div>
    <div className="mock-inspector-body">
      {loading && <div className="mock-detail-skeleton"><span /><span /><span /></div>}
      {error && <p className="mock-inline-error">{error}</p>}
      {bodyError && <p className="mock-inline-error">{bodyError}</p>}
      {flow && !loading && tab === "request" && <div className="mock-request-pane">
        <dl className="mock-facts">
          <dt>方法</dt><dd>{flow.method}</dd>
          <dt>Host</dt><dd>{flow.url}</dd>
          <dt>请求大小</dt><dd>{flow.requestSize ? `${flow.requestSize} bytes` : "—"}</dd>
        </dl>
        <HeaderTable title="请求头" headers={flow.requestHeaders} open />
        <BodyPane title="请求正文" body={requestText || "（无请求正文）"} readOnly />
      </div>}
      {flow && !loading && tab === "response" && <div className="mock-response-pane">
        <div className="mock-response-facts">
          <span><strong>{flow.status ?? "—"}</strong><small>原始状态</small></span>
          <span><strong>{flow.responseSize ? `${flow.responseSize} B` : "—"}</strong><small>响应大小</small></span>
          {mockResponse && <span><strong>{mockResponse.status ?? flow.status ?? "—"}</strong><small>Mock 状态</small></span>}
          {mockResponse?.delayMs ? <span><strong>{mockResponse.delayMs} ms</strong><small>延迟</small></span> : null}
        </div>
        <BodyPane
          title="原始响应" body={originalText || "（无响应正文）"} readOnly
          hint="点击字段值复制路径并修改"
          onPointer={(pointer, value) => void copyPointer(pointer, value)}
        />
        {mockText && <BodyPane title="Mock 后响应" body={prettyBody(mockText)} readOnly hint={`来自 ${matchedRule}`} />}
        {!mockText && rule && !response && <p className="mock-hint">这条规则在当前场景中是“不改”，选择一份响应后即可对照。</p>}
        {editField && <div className="mock-field-editor" role="dialog" aria-label="修改字段">
          <header>
            <strong>修改字段</strong>
            <code title={editField.pointer}>{editField.pointer}</code>
            <button type="button" className="mock-icon-button" aria-label="取消修改" onClick={() => setEditField(null)}><X size={14} strokeWidth={1.75} /></button>
          </header>
          <p>值按 JSON 解析；要写入字符串请保留双引号。</p>
          <textarea value={editField.text} onChange={(event) => setEditField({ ...editField, text: event.target.value })} aria-label="字段值" />
          {fieldError && <p className="mock-inline-error" role="alert">{fieldError}</p>}
          <footer>
            <button type="button" className="mock-text-button" onClick={() => void navigator.clipboard.writeText(editField.pointer).then(() => toast("已复制路径", "ok"))}>
              <Copy size={14} strokeWidth={1.75} />复制路径
            </button>
            <button type="button" className="mock-primary-button" disabled={busy} onClick={() => void saveField()}>
              <Check size={14} strokeWidth={1.75} />{busy ? "保存中…" : "保存为改字段响应"}
            </button>
          </footer>
        </div>}
        <HeaderTable title="响应头" headers={flow.responseHeaders} />
      </div>}
    </div>
  </div>;
}
