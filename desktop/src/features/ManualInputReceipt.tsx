import { useState } from "react";
import type { StudioRequestReference } from "../bridge";
import type { DeviceOperation, NativeInput } from "../generated/protocol";

export interface ManualInputReceiptFacts {
  workspaceId: string;
  deviceId: string;
  holdId: string;
  method: "manual.input" | "recording.input";
  operation: string;
  submittedOperationId?: string;
  request?: StudioRequestReference;
  recordingId?: string;
  observationId: string;
  screenshotRef?: string;
  operationReceipt?: Pick<DeviceOperation, "operationId" | "state" | "code" | "startedAt" | "updatedAt">;
  input?: ReturnType<typeof publicInputReceipt>;
  rpcError?: { code?: string; settlement?: string; notAdmitted?: boolean; responseUnconfirmed: boolean };
}

// Copy public receipt facts explicitly; input payloads, target text, captures
// and arbitrary error.data never enter this view or its clipboard export.
export function publicInputReceipt(input: NativeInput) {
  return {
    inputId: input.inputId, deviceId: input.deviceId, holdId: input.holdId,
    sessionId: input.sessionId, operation: input.operation, settlement: input.settlement,
    certaintyMode: input.certaintyMode, partial: input.partial,
    createdAt: input.createdAt, finishedAt: input.finishedAt, errorCode: input.errorCode,
    diagnostic: input.diagnostic && { stage: input.diagnostic.stage, causes: [...input.diagnostic.causes] },
    releaseProofRef: input.releaseProofRef,
    execution: input.execution && {
      requestId: input.execution.requestId, sessionId: input.execution.sessionId,
      status: input.execution.status, code: input.execution.code, partial: input.execution.partial,
      act: input.execution.act && {
        actionId: input.execution.act.actionId, sessionId: input.execution.act.sessionId,
        effect: input.execution.act.effect, failure: input.execution.act.failure,
      },
    },
    receipt: input.receipt && {
      inputId: input.receipt.inputId, outcome: input.receipt.outcome, source: input.receipt.source,
      sessionId: input.receipt.sessionId, seq: input.receipt.seq, at: input.receipt.at,
      partial: input.receipt.partial, activeContact: input.receipt.activeContact,
    },
  };
}

export function ManualInputReceipt({ value }: { value: ManualInputReceiptFacts }) {
  const [notice, setNotice] = useState("");
  const input = value.input;
  const operationId = value.operationReceipt?.operationId;
  // RPC request IDs and native execution request IDs are separate namespaces.
  const queries = {
    input: input?.inputId ? { method: "input.get", workspaceId: value.workspaceId, params: { inputId: input.inputId } } : undefined,
    operation: operationId ? { method: "device.operation.get", workspaceId: value.workspaceId, params: { operationId } } : undefined,
    request: value.request ? { method: "request.status", workspaceId: value.request.workspaceId,
      params: { method: value.request.method, requestId: value.request.requestId } } : undefined,
  };
  const exported = JSON.stringify({ ...value, readOnlyQueries: queries }, null, 2);
  return <section className="diagnostic" aria-label="原手工输入回执" data-operation-id={operationId} data-input-id={input?.inputId}>
    <h3>原输入回执 · {value.operation}</h3>
    <p role={input?.settlement === "settled_ok" && !value.rpcError ? "status" : "alert"}>
      原生结算：<strong>{input?.settlement ?? value.rpcError?.settlement ?? "未返回结算回执"}</strong>
      {value.operationReceipt && <> · 操作状态：{value.operationReceipt.state}</>}
      {value.rpcError?.responseUnconfirmed && " · 原 RPC 响应未确认"}
    </p>
    <p>项目：<code>{value.workspaceId}</code> · 设备：<code>{value.deviceId}</code><br />
      原控制 hold：<code>{value.holdId}</code></p>
    {operationId && <p>Engine 操作 operationId：<code>{operationId}</code></p>}
    {value.submittedOperationId && <p>本次提交的 operationId：<code>{value.submittedOperationId}</code></p>}
    {input && <p>原生输入 inputId：<code>{input.inputId}</code> · 原生会话：<code>{input.sessionId}</code>
      {input.holdId && <> · 回执 hold：<code>{input.holdId}</code></>}</p>}
    {input?.execution && <p>原生执行 requestId：<code>{input.execution.requestId}</code> · {input.execution.status}</p>}
    {value.request && <p>Engine RPC：<code>{value.request.method}</code> · requestId：<code>{value.request.requestId}</code></p>}
    {value.rpcError?.code && <p>RPC／响应诊断码：<code>{value.rpcError.code}</code></p>}
    {value.operationReceipt?.code && <p>操作诊断码：<code>{value.operationReceipt.code}</code></p>}
    {input?.errorCode && <p>输入诊断码：<code>{input.errorCode}</code></p>}
    {input?.execution?.code && <p>原生执行诊断码：<code>{input.execution.code}</code></p>}
    {input?.diagnostic && <p>诊断阶段：{input.diagnostic.stage} · 原公开原因码：{input.diagnostic.causes.join("、") || "无"}</p>}
    {input?.receipt && <p>工具回执 inputId：<code>{input.receipt.inputId}</code> · {input.receipt.outcome} · {input.receipt.source}</p>}
    {input?.execution?.act && <p>原生 Act：<code>{input.execution.act.actionId}</code> · effect {input.execution.act.effect}
      {input.execution.act.failure && <> · {input.execution.act.failure}</>}</p>}
    {value.screenshotRef && <p>输入依据截图 evidenceRef：<code>{value.screenshotRef}</code></p>}
    {input?.releaseProofRef && <p>原输入释放证明：<code>{input.releaseProofRef}</code></p>}
    <p className="muted">更新画面或结束控制不会改变这份回执。下方定位只用于查询原记录，不会重放输入；原生 requestId 不用于 Engine RPC 查询。</p>
    <details><summary>复制公开回执与只读查询定位</summary>
      <textarea className="code-editor" aria-label="原输入公开回执 JSON" readOnly rows={10} value={exported} />
      <button type="button" onClick={() => {
        void navigator.clipboard.writeText(exported).then(() => setNotice("已复制原回执与只读查询定位。"),
          () => setNotice("剪贴板写入失败，请从上方只读文本手动复制。"));
      }}>复制原回执</button>
      {notice && <p role="status">{notice}</p>}
    </details>
  </section>;
}
