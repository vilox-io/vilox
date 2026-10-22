import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const require = createRequire(import.meta.url);
let temporary, FlowEvidenceInspector, ProtoInspector, JSONPatchEditor, SavedMetadataInspector, GRPCMockTerminalEditor;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-network-ui-"));
  const output = join(temporary, "inspector.mjs");
  await build({ entryPoints: [resolve("src/features/NetworkInspection.tsx")], outfile: output,
    bundle: true, format: "esm", platform: "node", define: { "import.meta.env.DEV": "false" },
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }],
  });
  ({ FlowEvidenceInspector, ProtoInspector, JSONPatchEditor, SavedMetadataInspector, GRPCMockTerminalEditor } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const flow = { flowId: "flow", lifecycle: "interrupted", requestBodyRef: "req", responseBodyRef: "resp", responseDecodedBodyRef: "decoded", incomplete: true, truncated: true };
function payload(id, kind, text) {
  return { item: { workspaceId: "project", evidenceId: id, kind, availability: "available", encrypted: true }, base64: Buffer.from(text).toString("base64") };
}
test("network inspector exposes saved decoded content and websocket frames with explicit partial indicators", () => {
  const payloads = {
    decoded: payload("decoded", "decoded_response_body", '{"result":"decoded response"}'),
    ws: payload("ws", "websocket_frames", JSON.stringify({ version: 2, truncated: true, frames: [{ direction: "request", seq: 1, opcode: 1, fin: true, rsv1: false, rsv2: false, rsv3: false, masked: true, payloadBase64: Buffer.from("hello websocket").toString("base64") }] })),
  };
  const html = renderToStaticMarkup(createElement(FlowEvidenceInspector, { flow, workspace: "project", online: true, payloads, loading: null, read: async () => {} }));
  for (const label of ["读取原始请求体", "读取原始响应体", "读取HTTP 解压响应体", "decoded response", "流量证据已截断", "不代表完整请求", "不合并为完整消息"])
    assert.ok(html.includes(label), label);
  assert.doesNotMatch(html, /完整帧已保存/);
});
test("protobuf inspector requires explicit sources and disables decoding incomplete captures", () => {
  const html = renderToStaticMarkup(createElement(ProtoInspector, { flow: { ...flow, grpc: true }, workspace: "project", online: true }));
  for (const label of ["完整消息类型", ".proto 源码 JSON", "入口 .proto", "仅 unary", "按 descriptor 解析消息"])
    assert.ok(html.includes(label), label);
  assert.match(html, /<button disabled="">按 descriptor 解析消息<\/button>/);
});

test("JSON field editor exposes ordered six-operation drafting without automatically applying changes", () => {
  const html = renderToStaticMarkup(createElement(JSONPatchEditor, { flow: { flowId: "json", lifecycle: "closed", method: "POST" }, online: true, add: async () => {} }));
  for (const value of ["JSON 请求／响应字段编辑", "修改方向", "JSON Pointer", "JSON；字符串需双引号", "添加字段操作", "写入规则草稿（不应用）", "不自动保存或应用"])
    assert.ok(html.includes(value), value);
  for (const name of ["add", "remove", "replace", "test", "move", "copy"]) assert.ok(html.includes(`value="${name}"`), name);
  assert.match(html, /disabled=""[^>]*>写入规则草稿（不应用）/);
  const grpc = renderToStaticMarkup(createElement(JSONPatchEditor, { flow: { flowId: "grpc", grpc: true }, online: true, add: async () => {} }));
  assert.match(grpc, /不将 gRPC 或 WebSocket 消息按 JSON 字段改写/);
  assert.doesNotMatch(grpc, /添加字段操作/);
});

test("open Flow exposes captured headers while body completion and decoding remain unavailable", () => {
  const active = { flowId: "open-flow", lifecycle: "open", exchangeRef: "headers", incomplete: true };
  const html = renderToStaticMarkup(createElement(FlowEvidenceInspector, { flow: active, workspace: "project", online: true, payloads: {}, loading: null, read: async () => {} }));
  assert.match(html, /流量状态：进行中/);
  assert.match(html, /已落盘的数据/);
  assert.match(html, /实时已提交的数据批次/);
  assert.match(html, /读取原始地址、请求头与响应头/);
  const decoding = renderToStaticMarkup(createElement(ProtoInspector, { flow: { ...active, responseBodyRef: "not-yet-sealed" }, workspace: "project", online: true }));
  assert.match(decoding, /<button disabled="">按 descriptor 解析消息<\/button>/);
});

test("65 MiB complete metadata renders only bounded controls until a preview or download is explicitly requested", () => {
 const huge="x".repeat(65*1024*1024);
 const headers={large:huge};
 const full={flowId:"large-flow",responseHeaders:headers};
 const bytes=new TextEncoder().encode(JSON.stringify(full));
 full.toJSON=()=>{throw Error("must not stringify whole Flow during render")};
 headers.toJSON=()=>{throw Error("must not stringify headers while preview is closed")};
 const html=renderToStaticMarkup(createElement(SavedMetadataInspector,{metadata:{flow:full,bytes}}));
 assert.ok(html.length<4096);assert.doesNotMatch(html,/<pre>/);
 assert.match(html,/完整已存元数据/);assert.match(html,/有界预览/);assert.match(html,/前 16 KiB 预览/);
 assert.match(html,/准备下载完整已存元数据/);assert.doesNotMatch(html,/blob:/);
});


test("gRPC terminal editor keeps initial headers, message body and terminal metadata distinct and never applies", () => {
  const source = JSON.stringify([{id:"rpc",method:"POST",action:"mock",status:200,grpc:true,headers:{"content-type":["application/grpc+proto"]},trailers:{"grpc-status":["14"]},grpcTrailersOnly:true,body:""}]);
  const html = renderToStaticMarkup(createElement(GRPCMockTerminalEditor, { source, disabled: false, change() { assert.fail("render must not mutate the draft"); } }));
  for (const label of ["初始 HTTP headers", "Protobuf 消息正文", "终端 trailers", "grpc-status", "grpc-message", "原始百分号编码", "自定义终端 metadata", "清空消息正文与 descriptor", "写入终端字段草稿（不应用）"])
    assert.ok(html.includes(label), label);
  assert.doesNotMatch(html, /应用到勾选会话/);
  const offline = renderToStaticMarkup(createElement(GRPCMockTerminalEditor, { source, disabled: true, change() {} }));
  assert.match(offline, /<fieldset disabled="">/);
});
