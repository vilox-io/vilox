import type { MethodParams } from "./generated/protocol";
import { RUNTIME_LIMITS, type EvidenceItem, type Flow, type WebSocketFrame, type NetworkStreamChunk, type NetworkStreamPage, type NetworkFlowSummary, type NetworkFlowRead } from "./generated/protocol.ts";

export interface FlowEvidence {
  item: EvidenceItem;
  base64: string;
}

export interface SavedFlowBody {
  reference: string;
  label: string;
  kind: string;
  direction?: "request" | "response";
  decoded?: boolean;
}
const lifecycleLabels: Record<NonNullable<Flow["lifecycle"]>, string> = { open: "进行中", closed: "已结束", interrupted: "已中断" };
export function flowLifecycleLabel(flow: Pick<Flow, "lifecycle">): string {
  return flow.lifecycle ? lifecycleLabels[flow.lifecycle] ?? "生命周期无效" : "生命周期未提供";
}
export function savedFlowBodies(flow: Flow): SavedFlowBody[] {
  return [
    { reference: flow.exchangeRef, label: "原始地址、请求头与响应头", kind: "network_exchange" },
    { reference: flow.requestBodyRef, label: "原始请求体", kind: "request_body", direction: "request" },
    { reference: flow.requestDecodedBodyRef, label: "HTTP 解压请求体", kind: "decoded_request_body", direction: "request", decoded: true },
    { reference: flow.forwardedRequestBodyRef, label: "发送给服务端的请求体", kind: "forwarded_request_body", direction: "request", decoded: true },
    { reference: flow.responseBodyRef, label: "原始响应体", kind: "response_body", direction: "response" },
    { reference: flow.responseDecodedBodyRef, label: "HTTP 解压响应体", kind: "decoded_response_body", direction: "response", decoded: true },
    { reference: flow.deliveredResponseBodyRef, label: "交付给设备的响应体", kind: "delivered_response_body", direction: "response", decoded: true },
  ].filter((body) => !!body.reference) as SavedFlowBody[];
}
export function savedEvidenceBytes(payload: FlowEvidence, workspace: string, body: SavedFlowBody): Uint8Array {
  if (payload.item.workspaceId !== workspace || payload.item.evidenceId !== body.reference ||
      payload.item.kind !== body.kind || payload.item.availability !== "available")
    throw new Error("保存的证据不可用，或与当前工作区、流量引用不一致。");
  return Uint8Array.from(atob(payload.base64), (char) => char.charCodeAt(0));
}
export function savedBytePreview(bytes: Uint8Array): { text: string; binary: boolean } {
  try {
    const limited = bytes.byteLength > 16 * 1024;
    const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes.subarray(0, 16 * 1024), { stream: limited });
    if (!/[\u0000-\u0008\u000b\u000c\u000e-\u001f]/.test(text)) return { text: limited ? `文本预览：前 16384 / ${bytes.byteLength} bytes；完整已保存内容请下载。\n${text}` : text, binary: false };
  } catch { /* Arbitrary saved wire bytes are displayed as binary. */ }
  return { binary: true, text: `二进制预览：前 ${Math.min(bytes.byteLength, 256)} / ${bytes.byteLength} bytes\n` +
    Array.from(bytes.slice(0, 256), (value) => value.toString(16).padStart(2, "0")).join(" ") };
}
export function protoDecodeParams(flow: Flow, evidenceId: string, sourceJSON: string, rootsText: string,
  messageType: string, encoding: string, framed: boolean) {
  if (flow.lifecycle !== "closed") throw new Error("只有已结束（closed）的完整流量才能解码；进行中或中断的消息不能当作完整消息。");
  if (flow.incomplete || flow.truncated) throw new Error("流量未完成或已截断；不能把片段解码为完整 Protobuf 消息。");
  const selected = savedFlowBodies(flow).find((body) => body.reference === evidenceId && body.direction);
  if (!selected) throw new Error("请选择此请求或响应实际保存的消息体。");
  const outerEncoding = selected.direction === "request" ? flow.requestContentEncoding : flow.responseContentEncoding;
  if (!selected.decoded && outerEncoding && outerEncoding.toLowerCase() !== "identity")
    throw new Error("原始消息体带 HTTP 压缩，请选择已保存的 HTTP 解压消息体。");
  const sources: unknown = JSON.parse(sourceJSON);
  if (!sources || typeof sources !== "object" || Array.isArray(sources) || !Object.keys(sources).length ||
      Object.entries(sources).some(([path, content]) => !path || typeof content !== "string" || !content.trim()))
    throw new Error("请提供 .proto 文件路径到完整源码字符串的 JSON 对象。");
  const schemaRoots = rootsText.split(/\r?\n/).map((root) => root.trim()).filter(Boolean);
  if (!schemaRoots.length || schemaRoots.some((root) => !Object.hasOwn(sources, root)))
    throw new Error("入口 .proto 必须逐行列出，并包含在提供的源码中。");
  if (!messageType.trim()) throw new Error("请输入完整 Protobuf 消息类型名。");
  if (encoding !== "" && encoding !== "identity" && encoding !== "gzip") throw new Error("不支持此消息压缩编码。");
  if (!framed && encoding === "gzip") throw new Error("消息压缩选项只用于带 gRPC 帧头的消息；普通 Protobuf 请选择 identity。");
  return { flowId: flow.flowId, evidenceId, messageType: messageType.trim(), schemaSources: sources as Record<string, string>,
    schemaRoots, encoding: encoding as "" | "identity" | "gzip", framed };
}

export function savedWebSocketFrames(bytes: Uint8Array): { frames: WebSocketFrame[]; truncated: boolean } {
  const value = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
  if (value.version !== 2 || !Array.isArray(value.frames) || value.frames.length > RUNTIME_LIMITS.maxWebSocketFrames || typeof value.truncated !== "boolean" ||
      value.frames.some((frame: WebSocketFrame) => !frame || !["request", "response"].includes(frame.direction) ||
        !Number.isSafeInteger(frame.seq) || frame.seq < 0 || !Number.isInteger(frame.opcode) || frame.opcode < 0 || frame.opcode > 15 ||
        typeof frame.masked !== "boolean" || typeof frame.payloadBase64 !== "string" ||
        [frame.fin, frame.rsv1, frame.rsv2, frame.rsv3].some((flag) => typeof flag !== "boolean")))
    throw new Error("保存的 WebSocket 帧结构不符合当前协议。");
  return value;
}

export async function savedStreamBytes(payload: FlowEvidence, workspace: string, flow: Flow, chunk: NetworkStreamChunk): Promise<Uint8Array> {
  if (chunk.flowId !== flow.flowId || chunk.bindingId !== flow.bindingId || chunk.sessionId !== flow.sessionId || chunk.deviceId !== flow.deviceId)
    throw new Error("数据批次与流量归属不一致。");
  const bytes = savedEvidenceBytes(payload, workspace, { reference: chunk.evidenceId, kind: chunk.kind === "websocket" ? "websocket_frames" : "network_stream_body", label: "数据批次" });
  const hash = Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes as BufferSource)), value => value.toString(16).padStart(2, "0")).join("");
  if (hash !== chunk.hash || String(bytes.byteLength) !== chunk.size) throw new Error("数据批次长度或内容哈希不一致。");
  return bytes;
}

export async function readCommittedStreamPage(flow: Flow, workspace: string, cursor: string, current: () => boolean,
  invoke: (method: "network.streamChunks", workspace: string, params: MethodParams<"network.streamChunks">) => Promise<NetworkStreamPage>, snapshotId = ""): Promise<NetworkStreamPage | null> {
  if (!current()) return null;
  const page = await invoke("network.streamChunks", workspace, { flowId: flow.flowId, cursor, limit: 50, ...(snapshotId ? { snapshotId } : {}) });
  if (!current()) return null;
  if (!page || !Array.isArray(page.chunks) || page.chunks.length > 100 || typeof page.nextCursor !== "string" ||
    typeof page.highWatermark !== "string" || !/^\d+$/.test(page.highWatermark) || typeof page.truncated !== "boolean" ||
    !["open", "closed", "interrupted"].includes(page.lifecycle) || new Set(page.chunks.map(chunk => chunk.chunkId)).size !== page.chunks.length ||
    page.chunks.some(chunk => chunk.flowId !== flow.flowId || chunk.sessionId !== flow.sessionId || chunk.bindingId !== flow.bindingId || chunk.deviceId !== flow.deviceId))
    throw new Error("已提交数据批次列表与当前流量归属不一致。");
  return page;
}

export interface SavedFlowMetadata { flow: Flow; bytes: Uint8Array }

// One explicit download owns at most one Blob URL. Clearing the read scope or
// preparing a replacement revokes the old URL; no bytes are retained here.
export function createSavedByteDownload() {
  let url = "";
  const clear = () => { if (url) URL.revokeObjectURL(url); url = ""; };
  return {
    clear,
    prepare(bytes: Uint8Array): string {
      clear();
      url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: "application/octet-stream" }));
      return url;
    },
  };
}

// The assembled original bytes are retained for exact download; JSON.stringify
// would create another large allocation and would not preserve saved bytes.
// An explicit raw-scope action; a summary is never a complete Flow.
export async function readSavedFlowMetadata(summary: NetworkFlowSummary, workspace: string, snapshotId: string,
  current: () => boolean, invoke: (method: "network.flowRead", workspace: string, params: MethodParams<"network.flowRead">) => Promise<NetworkFlowRead>,
  progress: (loaded: number, total: number) => void = () => {}, signal?: AbortSignal): Promise<SavedFlowMetadata | null> {
  let bytes: Uint8Array | null = null, offset = 0, total = 0, revision = "", cursor = "";
  const decimal = (value: unknown) => typeof value === "string" && /^(0|[1-9][0-9]*)$/.test(value) && value.length <= 16 && Number.isSafeInteger(Number(value));
  const readChunk = (params: MethodParams<"network.flowRead">): Promise<NetworkFlowRead | null> => {
    if (!signal) return invoke("network.flowRead", workspace, params);
    return new Promise((resolve, reject) => {
      // Release the potentially 128 MiB assembly immediately, even if the
      // current read-only RPC has not answered. It is not a server-side abort.
      const cancel = () => { bytes = null; signal.removeEventListener("abort", cancel); resolve(null); };
      if (signal.aborted) { cancel(); return; }
      signal.addEventListener("abort", cancel, { once: true });
      Promise.resolve().then(() => signal.aborted ? null : invoke("network.flowRead", workspace, params)).then(
        value => { signal.removeEventListener("abort", cancel); resolve(value); },
        error => { signal.removeEventListener("abort", cancel); reject(error); },
      );
    });
  };
  do {
    if (!current() || signal?.aborted) return null;
    const chunk = await readChunk({ flowId: summary.flowId, ...(snapshotId ? { snapshotId } : {}), ...(cursor ? { cursor } : {}) });
    if (!current() || signal?.aborted) return null;
    if (!chunk || chunk.workspaceId !== workspace || chunk.sourceKind !== (snapshotId ? "snapshot" : "flow") || chunk.sourceId !== (snapshotId || summary.flowId) ||
        ["flowId", "sessionId", "bindingId", "deviceId", "generation"].some(key => chunk[key as keyof NetworkFlowRead] !== summary[key as keyof NetworkFlowSummary]) ||
        !decimal(chunk.revision) || Number(chunk.revision) < 1 || !decimal(chunk.offset) || Number(chunk.offset) !== offset || !decimal(chunk.total) ||
        Number(chunk.total) < 1 || Number(chunk.total) > RUNTIME_LIMITS.maxNetworkMetadataBytes || typeof chunk.base64 !== "string" ||
        chunk.base64.length > Math.ceil(RUNTIME_LIMITS.networkMetadataChunkBytes / 3) * 4 || typeof chunk.nextCursor !== "string" || chunk.nextCursor.length > 4096)
      throw new Error("保存的元数据分块与当前来源、归属或读取边界不一致。");
    if (!bytes) { total = Number(chunk.total); revision = chunk.revision; bytes = new Uint8Array(total); }
    if (chunk.revision !== revision || Number(chunk.total) !== total) throw new Error("保存的元数据在读取中已变化，请重新明确读取；不会拼接不同版本。");
    const part = Uint8Array.from(atob(chunk.base64), char => char.charCodeAt(0));
    if (part.byteLength !== Math.min(RUNTIME_LIMITS.networkMetadataChunkBytes, total - offset) || !!chunk.nextCursor !== (offset + part.byteLength < total) || chunk.nextCursor && chunk.nextCursor === cursor)
      throw new Error("保存的元数据分块长度或后续游标无效。");
    bytes.set(part, offset); offset += part.byteLength; cursor = chunk.nextCursor; progress(offset, total);
  } while (cursor);
  if (!current() || !bytes) return null;
  const flow: Flow = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
  if (!flow || ["flowId", "sessionId", "bindingId", "deviceId", "generation"].some(key => flow[key as keyof Flow] !== summary[key as keyof NetworkFlowSummary]) ||
      typeof flow.method !== "string" || typeof flow.url !== "string" || typeof flow.sourceLevel !== "string" || typeof flow.at !== "string")
    throw new Error("保存的完整元数据与所选流量归属不一致。");
  return current() ? { flow, bytes } : null;
}

export function savedMetadataPreview(bytes: Uint8Array): { text: string; truncated: boolean } {
  const limit = 16 * 1024;
  const truncated = bytes.byteLength > limit;
  // stream=true leaves an incomplete final UTF-8 sequence out of the prefix.
  return { text: new TextDecoder("utf-8", { fatal: true }).decode(bytes.subarray(0, limit), { stream: truncated }), truncated };
}

// Traverse only a bounded prefix. In particular, never stringify a complete
// header map or a giant string before cutting its output down for the DOM.
export function savedMetadataValuePreview(value: unknown): { text: string; truncated: boolean } {
  const limit = 8192;
  let text = "", truncated = false, nodes = 0;
  const append = (part: string) => {
    const remaining = limit - text.length;
    text += part.slice(0, remaining);
    if (part.length > remaining) truncated = true;
  };
  const quoted = (value: string) => {
    const prefix = value.slice(0, Math.min(1024, limit - text.length));
    if (prefix.length < value.length) truncated = true;
    append(JSON.stringify(prefix));
  };
  function visit(item: unknown, depth: number) {
    if (++nodes > 256 || depth > 6 || text.length >= limit) { truncated = true; return; }
    if (typeof item === "string") { quoted(item); return; }
    if (item === null || typeof item !== "object") { append(String(item)); return; }
    const array = Array.isArray(item);
    append(array ? "[" : "{");
    let count = 0;
    for (const key in item) {
      if (!Object.hasOwn(item, key)) continue;
      if (nodes >= 256 || text.length >= limit) { truncated = true; break; }
      if (count++) append(",\n");
      if (!array) { quoted(key); append(": "); }
      visit((item as Record<string, unknown>)[key], depth + 1);
    }
    append(array ? "]" : "}");
  }
  visit(value, 0);
  return { text, truncated };
}

export function savedStreamEncoding(flow: Flow | null, direction: NetworkStreamChunk["direction"]): string {
  if (!flow) return "编码信息尚未读取；请明确读取完整已存元数据";
  const encoding = direction === "request" ? flow.requestContentEncoding : flow.responseContentEncoding;
  if (!encoding) return "已存元数据未记录 Content-Encoding；不推断编码";
  return `Content-Encoding: ${encoding.slice(0, 200)}${encoding.length > 200 ? "…（仅预览；完整值见元数据下载）" : ""}`;
}
