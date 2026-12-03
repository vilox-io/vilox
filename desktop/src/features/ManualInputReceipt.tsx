import { Copy } from "lucide-react";
import type { DeviceOperation, NativeInput } from "../generated/protocol";
import { Button, StatusDot, toast } from "../ui";
import "../styles/runs.css";

export interface ManualInputReceiptFacts {
  workspaceId: string;
  deviceId: string;
  holdId: string;
  method: "manual.input" | "recording.input";
  operation: string;
  submittedOperationId?: string;
  recordingId?: string;
  observationId: string;
  screenshotRef?: string;
  operationReceipt?: Pick<DeviceOperation, "operationId" | "state" | "code" | "startedAt" | "updatedAt">;
  input?: ReturnType<typeof publicInputReceipt>;
  rpcError?: { code?: string; settlement?: string; notAdmitted?: boolean };
}

// Copy public input fields explicitly; input payloads, target text, captures
// and arbitrary error.data never enter this view or its clipboard export.
export function publicInputReceipt(input: NativeInput) {
  return {
    inputId: input.inputId, deviceId: input.deviceId, holdId: input.holdId,
    sessionId: input.sessionId, operation: input.operation, settlement: input.settlement,
    certaintyMode: input.certaintyMode, partial: input.partial,
    createdAt: input.createdAt, finishedAt: input.finishedAt, errorCode: input.errorCode,
    diagnostic: input.diagnostic && { stage: input.diagnostic.stage, causes: [...input.diagnostic.causes] },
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
  const input = value.input;
  const operationId = value.operationReceipt?.operationId;
  // RPC request IDs and native execution request IDs are separate namespaces.
  const queries = {
    input: input?.inputId ? { method: "input.get", workspaceId: value.workspaceId, params: { inputId: input.inputId } } : undefined,
    operation: operationId ? { method: "device.operation.get", workspaceId: value.workspaceId, params: { operationId } } : undefined,
  };
  const exported = JSON.stringify({ ...value, readOnlyQueries: queries }, null, 2);
  const ok = input?.settlement === "settled_ok" && !value.rpcError;
  return <section className="manual-receipt" aria-label="手工输入记录" data-operation-id={operationId} data-input-id={input?.inputId}>
    <div className="run-record-head">
      <div>
        <strong>{value.operation}</strong>
        <small>{value.method === "manual.input" ? "手工输入" : "录制输入"}</small>
      </div>
      <StatusDot tone={ok ? "ok" : "warn"} label={input?.settlement ?? value.rpcError?.settlement ?? "无结果"} />
    </div>
    <dl className="run-facts-list">
      <div><dt>项目</dt><dd><code>{value.workspaceId}</code></dd></div>
      <div><dt>设备</dt><dd><code>{value.deviceId}</code></dd></div>
      <div><dt>控制</dt><dd><code>{value.holdId}</code></dd></div>
      {operationId && <div><dt>操作</dt><dd><code>{operationId}</code></dd></div>}
      {value.operationReceipt && <div><dt>操作状态</dt><dd>{value.operationReceipt.state}</dd></div>}
      {value.submittedOperationId && <div><dt>提交操作</dt><dd><code>{value.submittedOperationId}</code></dd></div>}
      {input && <div><dt>输入</dt><dd><code>{input.inputId}</code></dd></div>}
      {input && <div><dt>会话</dt><dd><code>{input.sessionId}</code></dd></div>}
      {input?.execution && <div><dt>执行</dt><dd><code>{input.execution.requestId}</code> · {input.execution.status}</dd></div>}
      {value.rpcError?.code && <div><dt>错误</dt><dd><code>{value.rpcError.code}</code></dd></div>}
      {value.operationReceipt?.code && <div><dt>操作错误</dt><dd><code>{value.operationReceipt.code}</code></dd></div>}
      {input?.errorCode && <div><dt>输入错误</dt><dd><code>{input.errorCode}</code></dd></div>}
      {input?.execution?.code && <div><dt>执行错误</dt><dd><code>{input.execution.code}</code></dd></div>}
      {input?.receipt && <div><dt>工具记录</dt><dd><code>{input.receipt.inputId}</code> · {input.receipt.outcome} · {input.receipt.source}</dd></div>}
      {input?.diagnostic && <div><dt>诊断</dt><dd>{input.diagnostic.stage} · {input.diagnostic.causes.join("、") || "无"}</dd></div>}
      {input?.execution?.act && <div><dt>操作结果</dt><dd>{input.execution.act.effect}{input.execution.act.failure ? ` · ${input.execution.act.failure}` : ""}</dd></div>}
      {value.screenshotRef && <div><dt>截图</dt><dd><code>{value.screenshotRef}</code></dd></div>}
    </dl>
    <details>
      <summary>公开内容与只读查询</summary>
      <textarea className="code-editor" aria-label="公开输入记录 JSON" readOnly rows={10} value={exported} />
      <div className="run-inline-actions">
        <Button size="sm" variant="secondary" icon={<Copy size={16} strokeWidth={1.75} />} onClick={() => {
          void navigator.clipboard.writeText(exported).then(() => toast("已复制", "ok"),
            () => toast("剪贴板写入失败，请手动复制", "err"));
        }}>复制</Button>
      </div>
    </details>
  </section>;
}
