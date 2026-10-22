import type { EvidenceItem, Flow, NetworkExchange, NetworkRule, NetworkResponseMetadata } from "./generated/protocol";

export interface FlowEvidence {
  item: EvidenceItem;
  base64: string;
}
export type ReadFlowEvidence = (reference: string) => Promise<FlowEvidence>;

async function hash(bytes: Uint8Array): Promise<string> {
  return Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes as BufferSource)),
    (value) => value.toString(16).padStart(2, "0")).join("");
}
function stringHeaders(value: unknown): value is Record<string, string[]> {
  return !!value && typeof value === "object" && !Array.isArray(value) &&
    Object.entries(value).every(([name, values]) => !!name && !/[\r\n]/.test(name) &&
      Array.isArray(values) && values.every((item) => typeof item === "string" && !/[\r\n]/.test(item)));
}
function headerValues(headers: Record<string, string[]> | undefined, name: string): string[] {
  return Object.entries(headers ?? {}).filter(([key]) => key.toLowerCase() === name).flatMap(([, values]) => values);
}
function grpcMediaType(value: string): boolean {
  // ASCII MIME token and HTTP optional whitespace, matching Engine classification.
  const media = value.split(";", 1)[0].replace(/^[ \t]+|[ \t]+$/g, "");
  if (/[^\x21-\x7e]/.test(media)) return false;
  return /^application\/grpc(?:\+[!#$%&'*+.^_`|~{}a-z\d-]*)?$/i.test(media);
}
export function exchangeIsGRPC(exchange: NetworkExchange): boolean {
  return [exchange.request.headers, exchange.response?.headers, exchange.deliveredResponse?.headers]
    .some((headers) => headerValues(headers, "content-type").some(grpcMediaType));
}
export function exchangeIsWebSocket(exchange: NetworkExchange): boolean {
  return exchange.response?.status === 101 || exchange.deliveredResponse?.status === 101 ||
    headerValues(exchange.request.headers, "upgrade").some((value) => value.toLowerCase().split(",").some((token) => token.trim() === "websocket"));
}
async function evidenceBytes(payload: FlowEvidence, reference: string, workspace: string, kind: string): Promise<Uint8Array> {
  const item = payload.item;
  if (item.evidenceId !== reference || item.workspaceId !== workspace || item.kind !== kind ||
      item.availability !== "available" || item.truncated)
    throw new Error("原文证据不可用、已截断或不属于当前工作区。");
  if (item.expiresAt && (!Number.isFinite(Date.parse(item.expiresAt)) || Date.parse(item.expiresAt) <= Date.now()))
    throw new Error("原文证据已过期，不能生成规则。");
  const bytes = Uint8Array.from(atob(payload.base64), (value) => value.charCodeAt(0));
  // Encrypted item hash/size identify stored ciphertext. Engine authenticates
  // that ciphertext with AES-GCM; the browser does not invent a plaintext hash.
  if (!item.encrypted && (item.size !== String(bytes.byteLength) || item.hash !== await hash(bytes)))
    throw new Error("原文证据长度或哈希校验失败。");
  return bytes;
}

export async function readFlowExchange(flow: Flow, workspace: string, read: ReadFlowEvidence): Promise<NetworkExchange> {
  if (flow.lifecycle !== "closed") throw new Error("只有已结束（closed）的完整流量才能自动生成规则；进行中或中断的消息不能当作完整消息。");
  if (flow.incomplete || flow.truncated) throw new Error("此流量未完成或已截断，不能从片段自动生成规则。");
  if (!flow.exchangeRef) throw new Error("此流量缺少原始请求／响应元数据，不能从脱敏摘要生成规则。");
  const bytes = await evidenceBytes(await read(flow.exchangeRef), flow.exchangeRef, workspace, "network_exchange");
  let value: NetworkExchange;
  try { value = JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(bytes)) as NetworkExchange; }
  catch { throw new Error("原始流量元数据无法解析。"); }
  if (!value || value.version !== 1 || value.flowId !== flow.flowId ||
      !value.request || typeof value.request.method !== "string" || !value.request.method || value.request.method !== flow.method || typeof value.request.url !== "string" ||
      !stringHeaders(value.request.headers) || (value.request.trailers !== undefined && !stringHeaders(value.request.trailers))) throw new Error("原始流量元数据与此请求身份不一致。");
  for (const response of [value.response, value.deliveredResponse]) {
    if (response && (!Number.isInteger(response.status) || response.status < 100 || response.status > 599 ||
        !stringHeaders(response.headers) || (response.trailers !== undefined && !stringHeaders(response.trailers)) ||
        (response.grpcTrailersOnly !== undefined && typeof response.grpcTrailersOnly !== "boolean")))
      throw new Error("原始响应状态、响应头或 trailers 不符合当前合同。");
  }
  return value;
}

// Preserve the request target as captured. URL.pathname normalizes dot segments;
// Go's matcher compares the original decoded Path, so retain the raw path here.
export function flowRequestMatcher(flow: Flow, exchange: NetworkExchange): Pick<NetworkRule, "method" | "host" | "path" | "query"> {
  if (exchange.flowId !== flow.flowId || exchange.request.method !== flow.method)
    throw new Error("原始请求与所选流量不一致。");
  const raw = exchange.request.url;
  let url: URL;
  try { url = new URL(raw); } catch { throw new Error("原始请求地址无法解析，不能生成精确规则。"); }
  const parts = /^(https?):\/\/([^/?#]+)([^?#]*)(?:\?([^#]*))?(?:#.*)?$/i.exec(raw);
  if (!parts || !["http:", "https:"].includes(url.protocol) || url.hash)
    throw new Error("原始请求地址不是可精确匹配的 HTTP URL。");
  const authority = parts[2].slice(parts[2].lastIndexOf("@") + 1);
  const host = authority.startsWith("[") ? authority.slice(1, authority.indexOf("]")) : authority.replace(/:\d+$/, "");
  if (!host) throw new Error("原始请求缺少主机名。");
  const query: Record<string, string> = Object.create(null);
  for (const [key, value] of new URLSearchParams(parts[4] ?? "")) {
    if (Object.hasOwn(query, key) || !key || !value)
      throw new Error("此请求包含重复或空查询参数，当前规则无法精确表示，请显式编写匹配条件。");
    query[key] = value;
  }
  return { method: exchange.request.method, host, path: decodeURIComponent(parts[3] || "/"),
    ...(Object.keys(query).length ? { query } : {}) };
}
function mockHeaders(response: NetworkResponseMetadata): Record<string, string[]> {
  const omit = new Set(["content-length", "transfer-encoding", "connection", "keep-alive", "proxy-connection",
    "proxy-authenticate", "proxy-authorization", "te", "trailer", "upgrade"]);
  for (const [name, values] of Object.entries(response.headers))
    if (name.toLowerCase() === "connection")
      for (const value of values) for (const token of value.split(",")) omit.add(token.trim().toLowerCase());
  return Object.fromEntries(Object.entries(response.headers).filter(([name]) => !omit.has(name.toLowerCase())).map(([name, values]) => [name, [...values]]));
}

// Trailers-only has one ending block. HTTP envelope fields stay headers; all
// application metadata in that block belongs to the explicit terminal map.
const grpcEnvelope = new Set(["content-type", "content-length", "content-encoding", "date", "server", "grpc-encoding", "grpc-accept-encoding"]);
function grpcTerminal(response: NetworkResponseMetadata): Record<string, string[]> {
  if (typeof response.grpcTrailersOnly !== "boolean")
    throw new Error("缺少 gRPC 终端 block 的实际形状证据，不能根据空正文猜测 trailers-only。");
  if (response.grpcTrailersOnly && Object.values(response.trailers ?? {}).some((values) => values.length))
    throw new Error("gRPC trailers-only 与额外终端 block 冲突。");
  const source = response.grpcTrailersOnly ? Object.entries(mockHeaders(response)).filter(([name]) => !grpcEnvelope.has(name.toLowerCase())) : Object.entries(response.trailers ?? {});
  const terminal: Array<[string, string[]]> = [];
  const names = new Set<string>();
  for (const [name, values] of source) {
    const key = name.toLowerCase();
    if (names.has(key)) throw new Error("gRPC 终端 metadata 存在大小写重复字段，不能猜测合并顺序。");
    names.add(key);
    terminal.push([key, [...values]]);
  }
  return Object.fromEntries(terminal);
}

export async function flowMockRule(flow: Flow, workspace: string, read: ReadFlowEvidence): Promise<NetworkRule> {
  const exchange = await readFlowExchange(flow, workspace, read);
  if (flow.websocketFrameCount || flow.status === 101 || exchangeIsWebSocket(exchange)) throw new Error("WebSocket 流量不能转换为普通响应 Mock。");
  const grpc = exchangeIsGRPC(exchange);
  if (flow.grpc && !grpc) throw new Error("gRPC 摘要与原始流量协议不一致，不能生成规则。");
  const changed = [flow.deliveredResponseBodyRef, flow.deliveredResponseHash, flow.deliveredResponseSize].some((value) => value !== undefined);
  const response = changed ? exchange.deliveredResponse : exchange.deliveredResponse ?? exchange.response;
  if (!response || !Number.isInteger(flow.status) || response.status !== flow.status || response.status < 200)
    throw new Error("实际交付响应的原文状态缺失或与流量不一致。");
  const size = changed ? flow.deliveredResponseSize : flow.responseSize;
  const expectedHash = changed ? flow.deliveredResponseHash : flow.responseHash;
  const reference = changed ? flow.deliveredResponseBodyRef : flow.responseBodyRef;
  if (changed && !reference) throw new Error("修改后响应的证据引用、长度与哈希不完整，不能回退原响应。");
  if (!/^(0|[1-9]\d*)$/.test(size ?? "") || !/^[a-f0-9]{64}$/.test(expectedHash ?? ""))
    throw new Error("实际交付响应缺少完整长度或哈希，不能回退到修改前响应。");
  let bytes: Uint8Array = new Uint8Array();
  let bodyBase64 = "";
  if (reference) {
    const payload = await read(reference);
    bytes = await evidenceBytes(payload, reference, workspace, changed ? "delivered_response_body" : "response_body");
    bodyBase64 = payload.base64;
  }
  if (size !== String(bytes.byteLength) || expectedHash !== await hash(bytes))
    throw new Error("响应证据不是完整实际交付响应，不能生成空响应、片段或修改前 Mock。");
  let terminal: Record<string, string[]> | undefined;
  if (grpc) {
    terminal = grpcTerminal(response);
    const status = terminal["grpc-status"] ?? [];
    const length = bytes.byteLength >= 5 ? new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength).getUint32(1, false) : -1;
    if (response.status !== 200 || flow.method !== "POST" || status.length !== 1 || !/^(?:[0-9]|1[0-6])$/.test(status[0]))
      throw new Error("gRPC 缺少唯一有效的终端状态，不能补成成功或从初始头拼接状态。");
    if (!response.grpcTrailersOnly && ["grpc-status", "grpc-message", "grpc-status-details-bin"].some((name) => headerValues(response.headers, name).length))
      throw new Error("gRPC 初始头与终端 metadata 冲突，不能生成会改变实际协议的 Mock。");
    if (response.grpcTrailersOnly ? status[0] === "0" || bytes.byteLength !== 0 :
      bytes.byteLength === 0 ? status[0] === "0" : bytes.byteLength < 5 || bytes[0] > 1 || length !== bytes.byteLength - 5)
      throw new Error("gRPC unary Mock 仅支持一个完整消息或无消息的错误，不能从流式或不完整正文生成规则。");
    const encodings = headerValues(response.headers, "grpc-encoding");
    if (bytes[0] === 1 && (encodings.length !== 1 || encodings[0].toLowerCase() !== "gzip"))
      throw new Error("此压缩 gRPC unary 响应缺少受支持的单个 grpc-encoding: gzip。");
  }
  if (!grpc && Object.values(response.trailers ?? {}).some((values) => values.length))
    throw new Error("普通 HTTP trailers 尚不能生成响应 Mock；没有丢弃这些字段或改成初始响应头。");
  let headers = mockHeaders(response);
  if (response.grpcTrailersOnly) headers = Object.fromEntries(Object.entries(headers).filter(([name]) => grpcEnvelope.has(name.toLowerCase())));
  return { id: `flow-${flow.flowId}`, ...flowRequestMatcher(flow, exchange), action: "mock", status: response.status,
    headers, ...(grpc ? { grpc: true, trailers: terminal!, grpcTrailersOnly: response.grpcTrailersOnly! } : {}), ...(bodyBase64 ? { bodyBase64 } : { body: "" }) };
}
