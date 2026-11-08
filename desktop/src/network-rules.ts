import type { Flow, JSONPatchOperation, NetworkRule, ProtoDecodeParams, ProtoPatch } from "./generated/protocol";
import { exchangeIsGRPC, exchangeIsWebSocket, flowRequestMatcher, readFlowExchange, type ReadFlowEvidence } from "./network-flow-mock.ts";
import { savedEvidenceBytes, savedFlowBodies } from "./network-inspection.ts";
import { NETWORK_RULE_STRUCTURE } from "./generated/network-rule-schema.ts";
import { matchesSchemaStructure } from "./schema-structure.ts";
import { parseEditorJSON } from "./editor-json.ts";
export const JSON_PATCH_OPERATIONS = ["add", "remove", "replace", "test", "move", "copy"] as const satisfies readonly JSONPatchOperation["op"][];

function exactJSON(source: string): unknown {
  return parseEditorJSON(source, "整数超出 JavaScript 精确范围，当前编辑器拒绝舍入；ProtoJSON int64／uint64 值请用十进制字符串填写。");
}
export function parseNetworkRules(source: string): NetworkRule[] {
  const rules = exactJSON(source);
  if (!Array.isArray(rules)) throw new Error("Mock 规则必须是数组。");
  for (const rule of rules) {
    if (!rule || typeof rule !== "object") continue;
    for (const field of ["headers", "trailers"] as const) {
      if (rule[field] === undefined) continue;
      if (!rule[field] || typeof rule[field] !== "object" || Array.isArray(rule[field]) ||
          Object.values(rule[field]).some((values) => !Array.isArray(values) || !values.length || values.some((value) => typeof value !== "string")))
        throw new Error(`响应 ${field} 的每个值必须是非空字符串数组，单值也必须写成 ["value"]；不接受 scalar metadata。`);
    }
  }
  if (!rules.every((rule): rule is NetworkRule => matchesSchemaStructure(rule, NETWORK_RULE_STRUCTURE.NetworkRule, NETWORK_RULE_STRUCTURE)))
    throw new Error("Mock 规则字段、类型或条件结构无效；请按规则合同填写，Engine 仍会校验执行语义。");
  return rules;
}

export function editGRPCMockTerminal(source: string, id: string, status: string, message: string, metadataJSON: string, trailersOnly: boolean): string {
  const rules = parseNetworkRules(source);
  const matches = rules.filter((rule) => rule.id === id);
  if (matches.length !== 1 || matches[0].action !== "mock" || matches[0].grpc !== true)
    throw new Error("请选择唯一的 gRPC Mock 规则。");
  if (!/^(?:[0-9]|1[0-6])$/.test(status) || trailersOnly && status === "0")
    throw new Error("请选择 0–16 的 gRPC 状态；trailers-only 只用于非零错误。");
  if (/[^\x20-\x7e]/.test(message) || /%(?![a-f\d]{2})/i.test(message))
    throw new Error("grpc-message 必须使用原始百分号编码的 ASCII 文本；不会自动二次编码。");
  const custom = exactJSON(metadataJSON);
  if (!custom || typeof custom !== "object" || Array.isArray(custom)) throw new Error("自定义终端 metadata 必须是 JSON 对象。");
  const fields: Array<[string, string[]]> = [["grpc-status", [status]], ...(message ? [["grpc-message", [message]]] as Array<[string, string[]]> : [])];
  for (const [name, values] of Object.entries(custom)) {
    if (!/^[0-9a-z_.-]+$/.test(name) || name === "grpc-status" || name === "grpc-message" ||
        !Array.isArray(values) || !values.length || values.some((value) => typeof value !== "string"))
      throw new Error("终端 metadata 使用小写字段和非空字符串数组；状态与消息请在单独字段编辑。");
    fields.push([name, [...values]]);
  }
  const trailers: Record<string, string[]> = Object.fromEntries(fields);
  const updated = { ...matches[0], trailers, grpcTrailersOnly: trailersOnly };
  if (trailersOnly) {
    // Clear the response payload while retaining a typed request predicate's
    // descriptor, which still selects the request receiving this terminal error.
    delete updated.bodyBase64; delete updated.messageType; delete updated.patches;
    if (!updated.requestBody?.messageType) {
      delete updated.schemaSources; delete updated.schemaRoots; delete updated.schemaDescriptorBase64;
    }
    updated.body = "";
  }
  return JSON.stringify(rules.map((rule) => rule.id === id ? updated : rule), null, 2);
}

function pointer(value: string, field: string): string {
  if (typeof value !== "string" || value.length > 4096 || (value !== "" && !value.startsWith("/")) || /~(?:[^01]|$)/.test(value))
    throw new Error(`${field} 必须是 JSON Pointer（以 / 开头或留空表示整个文档，~ 只能写作 ~0 或 ~1）。`);
  return value;
}
export function makeJSONPatchOperation(op: JSONPatchOperation["op"], path: string, from = "", valueJSON = ""): JSONPatchOperation {
  if (!JSON_PATCH_OPERATIONS.includes(op)) throw new Error("请选择 RFC 6902 的六种 JSON 操作之一。");
  const patch: JSONPatchOperation = { op, path: pointer(path, "path") };
  if (op === "move" || op === "copy") patch.from = pointer(from, "from");
  if (op === "add" || op === "replace" || op === "test") {
    if (!valueJSON.trim()) throw new Error("此操作必须提供 JSON value；字符串需要双引号，空值请填写 null。");
    try { patch.value = exactJSON(valueJSON); }
    catch (error) { throw new Error("JSON value 无效：" + (error instanceof Error ? error.message : "无法解析")); }
  }
  return patch;
}
export async function flowJSONPatchRule(flow: Flow, workspace: string, read: ReadFlowEvidence,
  direction: "request" | "response", patches: readonly JSONPatchOperation[]): Promise<NetworkRule> {
  if (flow.grpc || flow.websocketFrameCount || flow.status === 101)
    throw new Error("此字段编辑器只用于 HTTP JSON；gRPC／WebSocket 不能生成 JSON patch 规则。");
  if (direction !== "request" && direction !== "response") throw new Error("请选择请求或响应方向。");
  if (!patches.length) throw new Error("请先添加至少一个 JSON 字段操作。");
  for (const patch of patches) {
    pointer(patch.path, "path");
    if (!JSON_PATCH_OPERATIONS.includes(patch.op)) throw new Error("JSON patch 操作无效。");
    if (["add", "replace", "test"].includes(patch.op) && (!Object.hasOwn(patch, "value") || patch.value === undefined))
      throw new Error("JSON patch 缺少 value。");
    if (patch.op === "move" || patch.op === "copy") {
      if (!Object.hasOwn(patch, "from") || typeof patch.from !== "string") throw new Error("JSON patch 缺少 from。");
      pointer(patch.from, "from");
    }
  }
  const exchange = await readFlowExchange(flow, workspace, read);
  if (exchangeIsGRPC(exchange)) throw new Error("原始流量为 gRPC，不能使用 HTTP JSON patch 规则。");
  if (exchangeIsWebSocket(exchange)) throw new Error("原始流量为 WebSocket，不能使用 HTTP JSON patch 规则。");
  return { id: `json-${flow.flowId}-${direction}`, ...flowRequestMatcher(flow, exchange), action: "jsonPatch", direction,
    jsonPatches: [...patches], onError: "failClosed" };
}
const protoFieldName = /^[A-Za-z_][A-Za-z0-9_]*$/;
export function makeProtoPatchOperation(op: ProtoPatch["op"], path: string, valueJSON = ""): ProtoPatch {
  if (!["set", "clear", "switchOneof"].includes(op)) throw new Error("请选择 set、clear 或显式 switchOneof 操作。");
  const fields = path.split(".");
  if (fields.some((field) => !protoFieldName.test(field)))
    throw new Error("path 必须是 .proto 原字段名的点路径，每段使用字段标识符；不接受数组索引，也不转换 camelCase。");
  const patch: ProtoPatch = { op, path: fields };
  if (op !== "clear") {
    if (!valueJSON.trim()) throw new Error("此操作必须显式提供 ProtoJSON value；字符串需要双引号，int64／uint64 使用十进制字符串。");
    try { patch.value = exactJSON(valueJSON); }
    catch (error) { throw new Error("ProtoJSON value 无效：" + (error instanceof Error ? error.message : "无法解析")); }
    if (patch.value === null) throw new Error("请用 clear 清除字段 presence，set／switchOneof 不接受 null。");
  }
  return patch;
}
export async function flowProtoPatchRule(flow: Flow, workspace: string, read: ReadFlowEvidence,
  params: ProtoDecodeParams, patches: readonly ProtoPatch[]): Promise<NetworkRule> {
  if (params.flowId !== flow.flowId) throw new Error("成功解析的消息不属于当前 Flow，请重新解析当前消息。");
  const body = savedFlowBodies(flow).find((saved) => saved.reference === params.evidenceId && saved.direction);
  if (!body?.direction) throw new Error("成功解析的证据必须是当前 Flow 明确方向的已保存消息体。");
  if (!patches.length) throw new Error("请先添加至少一个 Protobuf 字段操作。");
  const operations = patches.map((patch) => {
    if (!patch.path.length || patch.path.some((field) => !protoFieldName.test(field)))
      throw new Error("Protobuf patch path 必须逐段使用 .proto 原字段标识符。");
    return makeProtoPatchOperation(patch.op, patch.path.join("."), patch.op === "clear" ? "" : JSON.stringify(patch.value));
  });
  const exchange = await readFlowExchange(flow, workspace, read);
  if (flow.websocketFrameCount || flow.status === 101 || exchangeIsWebSocket(exchange))
    throw new Error("WebSocket 流量不能生成普通 Protobuf patch 规则。");
  const grpc = exchangeIsGRPC(exchange);
  if (flow.grpc && !grpc || params.framed !== grpc)
    throw new Error("成功解析的 gRPC framing 选择与原始流量协议不一致，不能生成规则。");
  const payload = await read(body.reference);
  const bytes = savedEvidenceBytes(payload, workspace, body);
  if (payload.item.truncated || payload.item.expiresAt &&
      (!Number.isFinite(Date.parse(payload.item.expiresAt)) || Date.parse(payload.item.expiresAt) <= Date.now()))
    throw new Error("成功解析的消息体证据已截断或过期，不能从片段生成规则。");
  const hash = Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes as BufferSource)),
    (value) => value.toString(16).padStart(2, "0")).join("");
  if (payload.item.size !== String(bytes.byteLength) || payload.item.hash !== hash)
    throw new Error("成功解析的消息体证据长度或哈希校验失败。");
  const original = [
    { reference: flow.requestBodyRef, hash: flow.requestHash, size: flow.requestSize },
    { reference: flow.responseBodyRef, hash: flow.responseHash, size: flow.responseSize },
    { reference: flow.forwardedRequestBodyRef, hash: flow.forwardedRequestHash, size: flow.forwardedRequestSize },
    { reference: flow.deliveredResponseBodyRef, hash: flow.deliveredResponseHash, size: flow.deliveredResponseSize },
  ].find((saved) => saved.reference === body.reference);
  if (original && (original.hash !== hash || original.size !== payload.item.size))
    throw new Error("成功解析的消息体证据与当前 Flow 保存的正文长度或哈希不一致。");
  return { id: `proto-${flow.flowId}-${body.direction}`, ...flowRequestMatcher(flow, exchange), action: "patch",
    direction: body.direction, messageType: params.messageType,
    ...(params.schemaSources === undefined ? {} : { schemaSources: { ...params.schemaSources } }),
    ...(params.schemaRoots === undefined ? {} : { schemaRoots: [...params.schemaRoots] }),
    ...(params.schemaDescriptorBase64 === undefined ? {} : { schemaDescriptorBase64: params.schemaDescriptorBase64 }),
    patches: operations, grpc, onError: "failClosed" };
}
export function appendNetworkRuleDraft(source: string, rule: NetworkRule): string {
  const rules = parseNetworkRules(source);
  if (rules.some((existing) => existing && typeof existing === "object" && (existing as { id?: unknown }).id === rule.id))
    throw new Error("此请求已有同名规则草稿，请在规则编辑器中修改或删除后再生成，避免重复规则遮蔽生效顺序。");
  return JSON.stringify([...rules, rule], null, 2);
}
