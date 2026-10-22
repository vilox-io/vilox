import test from "node:test";
import assert from "node:assert/strict";
import { protoDecodeParams, savedBytePreview, savedEvidenceBytes, savedFlowBodies, savedWebSocketFrames, savedStreamBytes, readCommittedStreamPage, readSavedFlowMetadata, savedMetadataPreview, savedMetadataValuePreview, savedStreamEncoding, createSavedByteDownload } from "../src/network-inspection.ts";

const flow = {
  flowId: "captured-flow", lifecycle: "closed", grpc: true,
  requestBodyRef: "request-wire", requestDecodedBodyRef: "request-http-decoded",
  responseBodyRef: "response-wire", responseDecodedBodyRef: "response-http-decoded",
  requestContentEncoding: "gzip", responseContentEncoding: "gzip",
};
const source = JSON.stringify({ "api.proto": 'syntax = "proto3"; package api; message Reply { uint64 id = 1; }' });
test("all complete raw and decoded bodies remain inspectable; websocket payloads use committed chunk pages", () => {
  assert.deepEqual(savedFlowBodies(flow).map((body) => body.reference), ["request-wire", "request-http-decoded", "response-wire", "response-http-decoded"]);
  const body = savedFlowBodies(flow)[0];
  const bytes = Buffer.from([0, 255, 1, 2]);
  const payload = { item: { workspaceId: "project", evidenceId: "request-wire", kind: "request_body", availability: "available", encrypted: true, hash: "ciphertext-hash", size: "32" }, base64: bytes.toString("base64") };
  assert.deepEqual(Buffer.from(savedEvidenceBytes(payload, "project", body)), bytes);
  assert.throws(() => savedEvidenceBytes(payload, "other-project", body), /工作区/);
  assert.throws(() => savedEvidenceBytes({ ...payload, item: { ...payload.item, availability: "expired" } }, "project", body), /不可用/);
  assert.throws(() => savedEvidenceBytes(payload, "project", { ...body, reference: "unrelated" }), /引用不一致/);
});
test("binary preview explicitly describes its prefix while full saved bytes remain intact", () => {
  const bytes = new Uint8Array(1024).fill(255);
  const preview = savedBytePreview(bytes);
  assert.equal(preview.binary, true);
  assert.match(preview.text, /前 256 \/ 1024 bytes/);
  assert.equal(bytes.byteLength, 1024);
  assert.deepEqual(savedBytePreview(new TextEncoder().encode("完整中文响应\n第二行")), { text: "完整中文响应\n第二行", binary: false });
  assert.equal(savedBytePreview(new Uint8Array([0, 1, 2])).binary, true);
});
test("Proto decode selects an actual Flow and HTTP-decoded body with explicit source/type identity", () => {
  const params = protoDecodeParams(flow, "response-http-decoded", source, "api.proto", " api.Reply ", "gzip", true);
  assert.deepEqual(params, { flowId: "captured-flow", evidenceId: "response-http-decoded", messageType: "api.Reply", schemaSources: JSON.parse(source), schemaRoots: ["api.proto"], encoding: "gzip", framed: true });
  assert.throws(() => protoDecodeParams(flow, "response-wire", source, "api.proto", "api.Reply", "identity", true), /HTTP 解压/);
  assert.throws(() => protoDecodeParams(flow, "unrelated", source, "api.proto", "api.Reply", "identity", true), /实际保存/);
  assert.throws(() => protoDecodeParams(flow, "ws", source, "api.proto", "api.Reply", "identity", true), /实际保存/);
  for (const state of ["incomplete", "truncated"])
    assert.throws(() => protoDecodeParams({ ...flow, [state]: true }, "response-http-decoded", source, "api.proto", "api.Reply", "identity", true), /片段/);
});
test("Proto decode rejects incomplete descriptors and incorrect compression semantics", () => {
  for (const value of ["null", "[]", "{}", '{"api.proto":123}', '{"api.proto":""}'])
    assert.throws(() => protoDecodeParams(flow, "response-http-decoded", value, "api.proto", "api.Reply", "identity", true), /源码字符串/);
  assert.throws(() => protoDecodeParams(flow, "response-http-decoded", source, "missing.proto", "api.Reply", "identity", true), /入口/);
  assert.throws(() => protoDecodeParams(flow, "response-http-decoded", source, "api.proto", "", "identity", true), /完整.*类型/);
  assert.throws(() => protoDecodeParams(flow, "response-http-decoded", source, "api.proto", "api.Reply", "gzip", false), /只用于.*gRPC/);
});

test("protobuf decoding rejects open/interrupted/missing lifecycle without treating prior fixtures as closed", () => {
  for (const lifecycle of ["open", "interrupted", undefined])
    assert.throws(() => protoDecodeParams({ ...flow, lifecycle }, "response-http-decoded", source, "api.proto", "api.Reply", "identity", true), /只有已结束/);
});
test("WebSocket records preserve individual direction/opcode/payload and truncation", () => {
  const value = { version: 2, truncated: true, frames: [
    { direction: "request", seq: 1, opcode: 1, fin: false, rsv1: true, rsv2: false, rsv3: false, masked: true, payloadBase64: Buffer.from("hello").toString("base64") },
    { direction: "response", seq: 1, opcode: 0, fin: true, rsv1: false, rsv2: false, rsv3: false, masked: false, payloadBase64: Buffer.from([0, 255]).toString("base64") },
  ] };
  const parsed = savedWebSocketFrames(Buffer.from(JSON.stringify(value)));
  assert.deepEqual(parsed, value);
  assert.throws(() => savedWebSocketFrames(Buffer.from(JSON.stringify({ ...value, version: 1 }))), /当前协议/);
  assert.throws(() => savedWebSocketFrames(Buffer.from(JSON.stringify({ ...value, frames: [{ ...value.frames[0], seq: 1e30 }] }))), /当前协议/);
});

test("stream chunks verify plaintext bytes and explicit lineage rather than encrypted object's metadata hash", async () => {
 const { createHash } = await import("node:crypto");
 const bytes=Buffer.from("live payload");const hash=createHash("sha256").update(bytes).digest("hex");
 const flow={flowId:"f",bindingId:"b",sessionId:"s",deviceId:"d",lifecycle:"open"};
 const chunk={chunkId:"c",flowId:"f",bindingId:"b",sessionId:"s",deviceId:"d",evidenceId:"ev_chunk",kind:"body",hash,size:String(bytes.length)};
 const payload={item:{workspaceId:"w",evidenceId:"ev_chunk",kind:"network_stream_body",availability:"available",encrypted:true,hash:"ciphertext-hash",size:String(bytes.length+28)},base64:bytes.toString("base64")};
 assert.deepEqual(Buffer.from(await savedStreamBytes(payload,"w",flow,chunk)),bytes);
 for(const field of ["flowId","bindingId","sessionId","deviceId"]) await assert.rejects(savedStreamBytes(payload,"w",flow,{...chunk,[field]:"foreign"}),/归属/);
 await assert.rejects(savedStreamBytes(payload,"w",flow,{...chunk,hash:"0".repeat(64)}),/哈希/);
 await assert.rejects(savedStreamBytes(payload,"w",flow,{...chunk,size:"0"}),/长度/);
 await assert.rejects(savedStreamBytes(payload,"foreign",flow,chunk),/工作区/);
 await assert.rejects(savedStreamBytes({...payload,item:{...payload.item,availability:"expired"}},"w",flow,chunk),/不可用/);
});

test("stream page reads discard switched-flow/workspace/ABA late responses and reject another binding", async () => {
 const flow={flowId:"f",sessionId:"s",bindingId:"b",deviceId:"d"};
 const page={chunks:[{chunkId:"c",...flow,evidenceId:"ev_c"}],nextCursor:"",highWatermark:"4",truncated:false,lifecycle:"open"};
 let version=1,finish;const pending=readCommittedStreamPage(flow,"w","",()=>version===1,async()=>new Promise(resolve=>finish=resolve));
 version=3;finish(page);assert.equal(await pending,null);
 assert.equal(await readCommittedStreamPage(flow,"w","",()=>false,async()=>{throw Error("must not call")}),null);
 const calls=[];assert.deepEqual(await readCommittedStreamPage(flow,"w","cursor",()=>true,async(...args)=>{calls.push(args);return page}),page);
 assert.deepEqual(calls,[["network.streamChunks","w",{flowId:"f",cursor:"cursor",limit:50}]]);
 for(const field of ["flowId","sessionId","bindingId","deviceId"]) await assert.rejects(readCommittedStreamPage(flow,"w","",()=>true,async()=>({...page,chunks:[{...page.chunks[0],[field]:"foreign"}]})),/归属/);
});

function metadataFixture(size = 350000) {
 const full = {flowId:"f",sessionId:"s",bindingId:"b",deviceId:"d",generation:"1",method:"GET",url:"http://example.invalid/full?exact=1",sourceLevel:"L2",at:"2026-10-20",lifecycle:"closed",responseHeaders:{large:"a".repeat(size)}};
 const bytes=Buffer.from(JSON.stringify(full));
 const summary={flowId:"f",sessionId:"s",bindingId:"b",deviceId:"d",generation:"1",methodPreview:"GET",urlPreview:"http://example.invalid/",urlTruncated:true};
 const chunk=(offset=0,revision="7",snapshot="")=>({workspaceId:"w",flowId:"f",sessionId:"s",bindingId:"b",deviceId:"d",generation:"1",sourceKind:snapshot?"snapshot":"flow",sourceId:snapshot||"f",revision,offset:String(offset),total:String(bytes.length),base64:bytes.subarray(offset,offset+262144).toString("base64"),nextCursor:offset+262144<bytes.length?"next-"+offset:""});
 return {full,bytes,summary,chunk};
}
test("explicit raw metadata reader assembles bounded source chunks before exposing complete exact Flow",async()=>{
 const {full,summary,chunk,bytes}=metadataFixture();const calls=[],progress=[];let index=0;
 const result=await readSavedFlowMetadata(summary,"w","snapshot",()=>true,async(...args)=>{calls.push(args);return chunk(index++*262144,"7","snapshot")},(...args)=>progress.push(args));
 assert.deepEqual(result.flow,full);assert.deepEqual(Buffer.from(result.bytes),bytes);assert.equal(calls.length,2);
 assert.deepEqual(calls[0],["network.flowRead","w",{flowId:"f",snapshotId:"snapshot"}]);
 assert.deepEqual(calls[1],["network.flowRead","w",{flowId:"f",snapshotId:"snapshot",cursor:"next-0"}]);
 assert.deepEqual(progress,[[262144,bytes.length],[bytes.length,bytes.length]]);
});
test("raw metadata rejects identity/source/offset/total/revision drift and oversized payloads",async()=>{
 const {summary,chunk}=metadataFixture();
 for(const [field,value] of Object.entries({workspaceId:"other",flowId:"other",sessionId:"other",bindingId:"other",deviceId:"other",generation:"other",sourceKind:"snapshot",sourceId:"other",offset:"1",total:"134217729",revision:"0",base64:"",nextCursor:""}))
  await assert.rejects(readSavedFlowMetadata(summary,"w","",()=>true,async()=>({...chunk(),[field]:value})),/分块|边界/);
 let index=0;await assert.rejects(readSavedFlowMetadata(summary,"w","",()=>true,async()=>chunk(index++*262144,index===1?"7":"8")),/已变化/);
 index=0;await assert.rejects(readSavedFlowMetadata(summary,"w","",()=>true,async()=>({...chunk(index++*262144),total:index===1?chunk().total:String(Number(chunk().total)+1)})),/已变化/);
});
test("cancel, workspace/flow switches and ABA scope return discard pending original bytes and stop subsequent requests",async()=>{
 const {summary,chunk}=metadataFixture();let generation=1,finish,calls=0;
 const pending=readSavedFlowMetadata(summary,"w","",()=>generation===1,async()=>{calls++;return new Promise(resolve=>finish=resolve)});
 generation=2;generation=3;finish(chunk());assert.equal(await pending,null);assert.equal(calls,1);
 assert.equal(await readSavedFlowMetadata(summary,"w","",()=>false,async()=>{throw Error("must not fetch")}),null);
 generation=1;calls=0;assert.equal(await readSavedFlowMetadata(summary,"w","",()=>generation===1,async()=>{calls++;return chunk()},()=>generation++),null);assert.equal(calls,1);
});
test("explicit metadata cancellation settles before the in-flight RPC returns and never retains its late result", async () => {
 const {summary,chunk}=metadataFixture(600000);const abort=new AbortController();let calls=0,late,entered;
 const waiting=new Promise(resolve=>entered=resolve);
 const pending=readSavedFlowMetadata(summary,"w","",()=>true,async()=>{
  if(calls++===0)return chunk();
  entered();return new Promise(resolve=>late=resolve);
 },()=>{},abort.signal);
 await waiting;abort.abort();assert.equal(await pending,null);assert.equal(calls,2);
 late(chunk(262144));await new Promise(resolve=>setTimeout(resolve,0));assert.equal(calls,2);
 const before=new AbortController();before.abort();
 assert.equal(await readSavedFlowMetadata(summary,"w","",()=>true,async()=>{throw Error("must not fetch")},()=>{},before.signal),null);
});
test("snapshot stream paging requests the frozen source explicitly",async()=>{
 const flow={flowId:"f",sessionId:"s",bindingId:"b",deviceId:"d"};const calls=[];const page={chunks:[],nextCursor:"",highWatermark:"0",lifecycle:"open",truncated:false};
 assert.deepEqual(await readCommittedStreamPage(flow,"w","",()=>true,async(...args)=>{calls.push(args);return page},"snapshot"),page);
 assert.deepEqual(calls,[["network.streamChunks","w",{flowId:"f",cursor:"",limit:50,snapshotId:"snapshot"}]]);
});

test("65 MiB saved metadata has bounded previews and an exact lazy download whose URLs are revoked", async () => {
 const {createHash}=await import("node:crypto");
 const {bytes,summary,chunk}=metadataFixture(65*1024*1024);let index=0;
 const result=await readSavedFlowMetadata(summary,"w","",()=>true,async()=>chunk(index++*262144));
 assert.ok(result);assert.equal(result.bytes.length,bytes.length);
 const hash=value=>createHash("sha256").update(value).digest("hex");
 assert.equal(hash(result.bytes),hash(bytes));
 const json=savedMetadataPreview(result.bytes);
 assert.ok(json.truncated);assert.ok(Buffer.byteLength(json.text)<=16384);
 const header=savedMetadataValuePreview(result.flow.responseHeaders);
 assert.ok(header.truncated);assert.ok(header.text.length<=8192);
 const body=savedBytePreview(result.bytes);assert.ok(body.text.length<17000);assert.match(body.text,/完整已保存内容请下载/);
 const download=createSavedByteDownload();const url=download.prepare(result.bytes);
 const downloaded=await (await fetch(url)).arrayBuffer();assert.equal(hash(new Uint8Array(downloaded)),hash(bytes));
 const next=download.prepare(new Uint8Array([1,2]));await assert.rejects(fetch(url));
 assert.deepEqual(new Uint8Array(await (await fetch(next)).arrayBuffer()),new Uint8Array([1,2]));
 download.clear();download.clear();await assert.rejects(fetch(next));
});

test("metadata preview bounds work before JSON serialization across huge strings, arrays, keys and nesting", () => {
 const huge="x".repeat(65*1024*1024);
 for(const value of [huge,{[huge]:huge},Array.from({length:10000},()=>huge),{nested:{nested:{nested:{nested:{nested:{nested:{nested:huge}}}}}}}]) {
  const preview=savedMetadataValuePreview(value);assert.ok(preview.truncated);assert.ok(preview.text.length<=8192);
 }
 assert.deepEqual(savedMetadataValuePreview({one:"完整中文",two:2}),{text:'{"one": "完整中文",\n"two": 2}',truncated:false});
 const boundary=new TextEncoder().encode("x".repeat(16383)+"世界");
 assert.equal(savedMetadataPreview(boundary).text,"x".repeat(16383));
});

test("chunk encoding comes from explicit complete directional Flow metadata and stays a bounded preview", () => {
 assert.match(savedStreamEncoding(null,"request"),/尚未读取/);
 assert.match(savedStreamEncoding({flowId:"f"},"response"),/未记录.*不推断/);
 assert.equal(savedStreamEncoding({requestContentEncoding:"gzip",responseContentEncoding:"br"},"request"),"Content-Encoding: gzip");
 assert.equal(savedStreamEncoding({requestContentEncoding:"gzip",responseContentEncoding:"br"},"response"),"Content-Encoding: br");
 const huge="e".repeat(3*1024*1024),flow={responseContentEncoding:huge};
 assert.ok(savedStreamEncoding(flow,"response").length<300);assert.match(savedStreamEncoding(flow,"response"),/完整值见元数据下载/);
 assert.equal(flow.responseContentEncoding,huge);
});
