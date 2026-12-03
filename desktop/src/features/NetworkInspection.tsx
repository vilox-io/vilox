import { useEffect, useMemo, useRef, useState } from "react";
import { call, StudioError } from "../bridge";
import { json } from "../components/ui";
import { formatLosslessJSON, parseLosslessJSON } from "../lossless-json";
import type {
  Flow,
  FlowDecodeOutput,
  JSONPatchOperation,
  NetworkDecoder,
  NetworkDecoderContext,
  NetworkDecoderStreamCloseResult,
  NetworkDecoderStreamRecord,
  NetworkDecoderStreamSession,
  NetworkFlowDecodeResult,
  NetworkRule,
  NetworkStreamChunk,
  NetworkStreamPage,
  ProtoDecodeParams,
  ProtoPatch,
} from "../generated/protocol";
import { editGRPCMockTerminal, JSON_PATCH_OPERATIONS, makeJSONPatchOperation, makeProtoPatchOperation, parseNetworkRules } from "../network-rules";
import type { FlowEvidence } from "../network-flow-mock";
import { flowLifecycleLabel, protoDecodeParams, savedBytePreview, savedEvidenceBytes, savedFlowBodies, savedWebSocketFrames, savedStreamBytes, readCommittedStreamPage, savedMetadataPreview, savedMetadataValuePreview, savedStreamEncoding, createSavedByteDownload, type SavedFlowBody, type SavedFlowMetadata } from "../network-inspection";

function SavedDownload({ bytes, name, label = "全部已保存字节" }: { bytes: Uint8Array; name: string; label?: string }) {
  const [download, setDownload] = useState<{ bytes: Uint8Array; url: string } | null>(null);
  const [owner] = useState(createSavedByteDownload);
  useEffect(() => {
    setDownload(null);
    return owner.clear;
  }, [bytes, owner]);
  function prepare() {
    const url = owner.prepare(bytes);
    setDownload({ bytes, url });
  }
  return download?.bytes === bytes ? <a href={download.url} download={name}>下载{label}（{bytes.byteLength} bytes）</a>
    : <button onClick={prepare}>准备下载{label}（{bytes.byteLength} bytes）</button>;
}

function MetadataFieldPreview({ label, value }: { label: string; value: unknown }) {
  const [open, setOpen] = useState(false);
  const preview = useMemo(() => open ? savedMetadataValuePreview(value) : null, [open, value]);
  return <details onToggle={event => setOpen(event.currentTarget.open)}><summary>{label}（有界预览）</summary>
    {preview && <><p className="muted">{preview.truncated ? "预览已截断，不代表完整字段；完整值保留在元数据下载中。" : "此字段的已存值。"}</p><pre>{preview.text}</pre></>}
  </details>;
}

export function SavedMetadataInspector({ metadata }: { metadata: SavedFlowMetadata }) {
  const { flow, bytes } = metadata;
  const [open, setOpen] = useState(false);
  const preview = useMemo(() => open ? savedMetadataPreview(bytes) : null, [open, bytes]);
  return <section aria-label="完整已存元数据与有界预览">
    <p className="muted">完整已存元数据已读取。页面只按需显示有界预览；下载保留全部 {bytes.byteLength} 个已存字节，不重新序列化。原始交换与正文仍通过各自证据读取。</p>
    <SavedDownload bytes={bytes} name={`${flow.flowId}-saved-metadata.json`} label="完整已存元数据" />
    {flow.mockState && <dl aria-label="原始 Mock 状态决定"><dt>规则修订</dt><dd>{flow.mockState.ruleRevision}</dd><dt>代次 / 分配序号</dt><dd>{flow.mockState.generation} / {flow.mockState.ordinal}</dd><dt>原决定</dt><dd>{flow.mockState.outcome}{flow.mockState.responseIndex >= 0 ? ` · 响应段 ${flow.mockState.responseIndex + 1}` : ""}{flow.mockState.exhausted ? " · 已耗尽" : ""}</dd><dt>交付</dt><dd>{flowLifecycleLabel(flow)}；交付未知不返还已分配序号</dd></dl>}
    <MetadataFieldPreview label="请求头" value={flow.requestHeaders ?? {}} />
    <MetadataFieldPreview label="响应头" value={flow.responseHeaders ?? {}} />
    {flow.forwardedRequestHeaders && <MetadataFieldPreview label="转发请求头" value={flow.forwardedRequestHeaders} />}
    {flow.deliveredResponseHeaders && <MetadataFieldPreview label="交付响应头" value={flow.deliveredResponseHeaders} />}
    {flow.requestTrailers && <MetadataFieldPreview label="请求 trailers" value={flow.requestTrailers} />}
    {flow.responseTrailers && <MetadataFieldPreview label="响应 trailers" value={flow.responseTrailers} />}
    <details onToggle={event => setOpen(event.currentTarget.open)}><summary>元数据 JSON（前 16 KiB 预览）</summary>
      {preview && <><p className="muted">{preview.truncated ? "只显示已存 JSON 的前 16 KiB，可能在字段中间结束；完整内容请下载。" : "全部已存 JSON 均在此预览内。"}</p><pre>{preview.text}</pre></>}
    </details>
  </section>;
}
function SavedBody({ flow, workspace, body, payload }: {
  flow: Flow; workspace: string; body: SavedFlowBody; payload: FlowEvidence;
}) {
  const decoded = useMemo(() => {
    try {
      const bytes = savedEvidenceBytes(payload, workspace, body);
      return { bytes, preview: savedBytePreview(bytes), error: "" };
    } catch (error) {
      return { bytes: null, preview: null, error: error instanceof Error ? error.message : "证据读取失败" };
    }
  }, [payload, workspace, body.reference, body.kind]);
  const partial = !!(flow.lifecycle !== "closed" || flow.incomplete || flow.truncated || payload.item.truncated);
  let websocket: ReturnType<typeof savedWebSocketFrames> | null = null;
  let websocketError = "";
  if (body.kind === "websocket_frames" && decoded.bytes) {
    try { websocket = savedWebSocketFrames(decoded.bytes); }
    catch (error) { websocketError = error instanceof Error ? error.message : "帧记录读取失败"; }
  }
  return <details open>
    <summary>{body.label} · 已保存内容{partial ? "（流量不完整）" : ""}</summary>
    {decoded.error && <p className="warning-text" role="alert">{decoded.error}</p>}
    {decoded.bytes && decoded.preview && <>
      {partial && <p className="warning-text">此流量有截断或未完成；预览和下载仅包含已保存内容，不代表完整请求、响应或消息序列。</p>}
      <SavedDownload bytes={decoded.bytes} name={`${flow.flowId}-${body.kind}${partial ? ".partial" : ""}.bin`} />
      {websocketError && <p className="warning-text" role="alert">{websocketError}</p>}
      {websocket ? <>
        <p>{websocket.frames.length} 个已保存帧{websocket.truncated ? " · 帧记录已截断" : ""}；按原方向展示，不合并为完整消息。下方预览前 100 帧，下载包含全部已保存帧。</p>
        {websocket.frames.slice(0, 100).map((frame, index) => {
          let preview: string;
          try { preview = savedBytePreview(Uint8Array.from(atob(frame.payloadBase64), (char) => char.charCodeAt(0))).text; }
          catch { preview = "此帧的已保存 payload 无法读取。"; }
          return <details key={index}><summary>{frame.direction === "request" ? "请求" : "响应"} #{frame.seq} · opcode {frame.opcode} · FIN {Number(frame.fin)} · RSV {Number(frame.rsv1)}{Number(frame.rsv2)}{Number(frame.rsv3)}{frame.rsv1 ? " · 扩展编码载荷" : ""}</summary><pre>{preview}</pre></details>;
        })}
      </> : <pre>{decoded.preview.text}</pre>}
    </>}
  </details>;
}
export function StreamInspector({ flow, workspace, online, snapshotId = "" }: { flow: Flow; workspace: string; online: boolean; snapshotId?: string }) {
  const [page, setPage] = useState<NetworkStreamPage | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [selected, setSelected] = useState<{ chunk: NetworkStreamChunk; payload: FlowEvidence } | null>(null);
  const owner = useRef(0);
  const reading = useRef(0);
  const loadRequest = useRef(0);
  useEffect(() => {
    owner.current++; reading.current++; loadRequest.current++; setPage(null); setSelected(null); setError(""); setBusy(false);
    return () => { owner.current++; reading.current++; };
  }, [workspace, flow.flowId, online, snapshotId]);
  async function load(more = false) {
    if (!online || busy) return;
    const version = owner.current;
    const request = ++loadRequest.current;
    const current = () => version === owner.current && request === loadRequest.current;
    setBusy(true); setError("");
    try {
      const value = await readCommittedStreamPage(flow, workspace, more ? page?.nextCursor ?? "" : "", current, call, snapshotId);
      if (value && current()) setPage(previous => ({ ...value, chunks: more && previous ? [...previous.chunks, ...value.chunks] : value.chunks }));
    } catch (error) { if (current()) setError(error instanceof Error ? error.message : "数据批次读取失败"); }
    finally { if (current()) setBusy(false); }
  }
  async function readChunk(chunk: NetworkStreamChunk) {
    const version = owner.current;
    const request = ++reading.current;
    setSelected(null); setError("");
    try {
      const payload = await call("evidence.read", workspace, { evidenceId: chunk.evidenceId });
      if (version === owner.current && request === reading.current) {
        await savedStreamBytes(payload, workspace, flow, chunk);
        if (version !== owner.current || request !== reading.current) return;
        setSelected({ chunk, payload });
      }
    } catch (error) { if (version === owner.current && request === reading.current) setError(error instanceof Error ? error.message : "数据批次证据读取失败"); }
  }
  return <details open><summary>{snapshotId ? "快照中已提交的数据批次" : "实时已提交的数据批次"}</summary>
    <p className="muted">{snapshotId ? "只列出此快照冻结成员实际引用的已提交数据，不混入后续实时数据。" : "连接未关闭时也能读取已落盘的数据。"}HTTP / SSE / gRPC 显示原始字节片段；WebSocket 保留每帧方向、编码标记和分片，不合并为完整消息，不据此自动生成 Mock 或解码完整 Protobuf。列表分页固定本次已提交范围，刷新取得后续批次。</p>
    <button disabled={!online || busy} onClick={() => void load()}>刷新已提交数据</button>
    {page?.nextCursor && <button disabled={!online || busy} onClick={() => void load(true)}>加载更多数据批次</button>}
    {error && <p role="alert" className="warning-text">{error}</p>}
    {page && <p role="status">{page.chunks.length} 个已加载批次 · {page.lifecycle}{page.truncated ? " · 存在捕获缺口／截断" : ""}</p>}
    {page?.chunks.map(chunk => <button key={chunk.chunkId} disabled={!online} onClick={() => void readChunk(chunk)}>
      #{chunk.sequence} · {chunk.direction === "request" ? "请求" : "响应"} · {chunk.kind === "websocket" ? `帧 ${chunk.firstFrame}–${chunk.lastFrame}` : `字节偏移 ${chunk.offset}`} · {chunk.size} bytes · {savedStreamEncoding(flow, chunk.direction)}
    </button>)}
    {online && selected?.chunk.flowId === flow.flowId && <SavedBody flow={flow} workspace={workspace} body={{ reference: selected.chunk.evidenceId, kind: selected.chunk.kind === "websocket" ? "websocket_frames" : "network_stream_body", label: `数据批次 #${selected.chunk.sequence}（片段）` }} payload={selected.payload} />}
  </details>;
}
export function FlowEvidenceInspector({ flow, workspace, online, payloads, loading, read, snapshotId = "" }: {
  flow: Flow; workspace: string; online: boolean; payloads: Record<string, FlowEvidence>;
  loading: string | null; read: (reference: string) => Promise<void>; snapshotId?: string;
}) {
  return <section aria-label="保存的流量内容">
    <p className="muted" role="status">流量状态：{flowLifecycleLabel(flow)}{flow.lifecycle === "open" ? "。可读取下方已经提交的数据批次；完整正文等待传输结束后封存。" : ""}</p>
    {(flow.incomplete || flow.truncated) && <p className="warning-text" role="status">{flow.incomplete ? "流量尚未完整结束。" : ""}{flow.truncated ? "流量证据已截断。" : ""}完整长度和哈希见流量元数据，不能将已保存片段作为完整消息。</p>}
    <StreamInspector flow={flow} workspace={workspace} online={online} snapshotId={snapshotId} />
    {savedFlowBodies(flow).map((body) => <div key={body.reference}>
      <button disabled={!online || loading === body.reference} onClick={() => void read(body.reference)}>
        {loading === body.reference ? "正在读取…" : `读取${body.label}`}
      </button>
      {payloads[body.reference] && <SavedBody flow={flow} workspace={workspace} body={body} payload={payloads[body.reference]} />}
    </div>)}
  </section>;
}

export function JSONPatchEditor({ flow, online, add }: {
  flow: Flow; online: boolean; add: (direction: "request" | "response", patches: readonly JSONPatchOperation[]) => Promise<void>;
}) {
  const [direction, setDirection] = useState<"request" | "response">("response");
  const [op, setOp] = useState<JSONPatchOperation["op"]>("replace");
  const [path, setPath] = useState("");
  const [from, setFrom] = useState("");
  const [value, setValue] = useState("");
  const [patches, setPatches] = useState<JSONPatchOperation[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  const unsupported = !!(flow.grpc || flow.websocketFrameCount || flow.status === 101);
  return <details>
    <summary>JSON 请求／响应字段编辑</summary>
    {unsupported ? <p className="muted">此入口只处理 HTTP JSON，不将 gRPC 或 WebSocket 消息按 JSON 字段改写。</p> : <>
      <p className="muted">操作按列表顺序写入同一条规则。写入时读取此 Flow 的原始请求地址确定 method／host／path／query；这里只生成草稿，不自动保存或应用。</p>
      <label>修改方向<select value={direction} disabled={busy} onChange={(event) => { setDirection(event.target.value as "request" | "response"); setError(""); }}>
        <option value="request">发送给服务端的请求</option><option value="response">交付给设备的响应</option>
      </select></label>
      <form onSubmit={(event) => {
        event.preventDefault(); if (busy) return; setError("");
        try { const patch = makeJSONPatchOperation(op, path, from, value); setPatches((previous) => [...previous, patch]); }
        catch (error) { setError(error instanceof Error ? error.message : "字段操作无效"); }
      }}>
        <label>RFC 6902 操作<select value={op} onChange={(event) => { setOp(event.target.value as JSONPatchOperation["op"]); setError(""); }}>
          {JSON_PATCH_OPERATIONS.map((name) => <option value={name} key={name}>{name}</option>)}
        </select></label>
        <label>path（JSON Pointer；留空表示整个文档）<input value={path} maxLength={4096} placeholder="/data/items/0/title" onChange={(event) => { setPath(event.target.value); setError(""); }} /></label>
        {(op === "move" || op === "copy") && <label>from（JSON Pointer；留空表示整个文档）<input value={from} maxLength={4096} placeholder="/data/oldField" onChange={(event) => { setFrom(event.target.value); setError(""); }} /></label>}
        {(op === "add" || op === "replace" || op === "test") && <label>value（JSON；字符串需双引号）<textarea value={value} placeholder='"新标题"' onChange={(event) => { setValue(event.target.value); setError(""); }} /></label>}
        <button type="submit" disabled={busy}>添加字段操作</button>
      </form>
      {!!patches.length && <ol aria-label="按顺序执行的 JSON patch 草稿">
        {patches.map((patch, index) => <li key={index}><code>{JSON.stringify(patch)}</code><button type="button" disabled={busy} onClick={() => setPatches((previous) => previous.filter((_, candidate) => candidate !== index))}>删除第 {index + 1} 项</button></li>)}
      </ol>}
      <button type="button" className="primary" disabled={!online || busy || !patches.length || flow.lifecycle !== "closed" || !!flow.incomplete || !!flow.truncated} onClick={() => {
        setError(""); setBusy(true);
        void add(direction, patches).catch((error) => { if (mounted.current) setError(error instanceof Error ? error.message : "无法生成 JSON patch 草稿"); })
          .finally(() => { if (mounted.current) setBusy(false); });
      }}>{busy ? "正在读取原始请求…" : "写入规则草稿（不应用）"}</button>
      {(flow.incomplete || flow.truncated) && <p className="warning-text">此 Flow 未完成或有截断，不能据此自动生成精确规则。</p>}
      {flow.lifecycle !== "closed" && <p className="muted">此 Flow 尚未成为已结束的完整记录；现在只能准备字段操作，不能从片段生成规则。</p>}
    </>}
    {error && <p className="warning-text" role="alert">{error}</p>}
  </details>;
}

export function ProtoInspector({ flow, workspace, online, add }: {
  flow: Flow; workspace: string; online: boolean;
  add?: (params: ProtoDecodeParams, patches: readonly ProtoPatch[]) => Promise<void>;
}) {
  const choices = savedFlowBodies(flow).filter((body) => body.direction);
  const preferred = choices.find((body) => body.direction === "response" && body.decoded) ??
    choices.find((body) => body.direction === "response") ?? choices[0];
  const [chosenEvidenceId, setEvidenceId] = useState(preferred?.reference ?? "");
  const evidenceId = choices.some((body) => body.reference === chosenEvidenceId) ? chosenEvidenceId : preferred?.reference ?? "";
  const [sources, setSources] = useState("{}");
  const [roots, setRoots] = useState("");
  const [messageType, setMessageType] = useState("");
  const [encoding, setEncoding] = useState("identity");
  const [framed, setFramed] = useState(!!flow.grpc);
  const [decoded, setDecoded] = useState<{ key: string; params: ProtoDecodeParams; json: string } | null>(null);
  const [patches, setPatches] = useState<ProtoPatch[]>([]);
  const [op, setOp] = useState<ProtoPatch["op"]>("set");
  const [path, setPath] = useState("");
  const [value, setValue] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [adding, setAdding] = useState(false);
  const generation = useRef(0);
  const mounted = useRef(true);
  const selectionKey = JSON.stringify([workspace, flow.flowId, flow.lifecycle, flow.incomplete, flow.truncated,
    choices.map((body) => [body.reference, body.direction, body.decoded]), evidenceId, sources, roots, messageType, encoding, framed, !!add, online]);
  const selection = useRef(selectionKey);
  selection.current = selectionKey;
  const result = decoded?.key === selectionKey ? decoded : null;
  const complete = flow.lifecycle === "closed" && !flow.truncated && !flow.incomplete;
  function active(version: number, key: string) { return mounted.current && generation.current === version && selection.current === key; }
  function changed() {
    generation.current++;
    setDecoded(null); setPatches([]); setPath(""); setValue(""); setOp("set");
    setError(""); setNotice(""); setBusy(false); setAdding(false);
  }
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; generation.current++; };
  }, []);
  useEffect(() => { changed(); }, [selectionKey]);
  return <details>
    <summary>Protobuf / gRPC 消息解析与字段编辑</summary>
    <p className="muted">使用你明确提供的 .proto 源码和消息类型解析已保存消息；解析结果只读。字段操作可写入同一规则草稿，随后仍需保存、审查并明确应用。</p>
    {!add && <p className="muted">此视图只读，仅能解析和复制消息。</p>}
    <form onSubmit={(event) => {
      event.preventDefault();
      if (busy || adding || !online || !complete || !choices.length) return;
      const version = ++generation.current, key = selectionKey;
      setBusy(true); setError(""); setDecoded(null); setPatches([]); setNotice("");
      void (async () => {
        try {
          const params = protoDecodeParams(flow, evidenceId, sources, roots, messageType, encoding, framed);
          const value = await call("network.decodeProto", workspace, params);
          if (!active(version, key)) return;
          if (value.evidenceId !== params.evidenceId || value.messageType !== params.messageType || typeof value.json !== "string")
            throw new Error("解析结果与选择的消息体或类型不一致。");
          setDecoded({ key, params, json: value.json });
        } catch (error) {
          if (active(version, key)) setError(error instanceof Error ? error.message : "消息解析失败");
        } finally { if (active(version, key)) setBusy(false); }
      })();
    }}>
      <fieldset disabled={adding}>
        <label>已保存消息体<select value={evidenceId} onChange={(event) => { changed(); setEvidenceId(event.target.value); }}>
          {choices.map((body) => <option key={body.reference} value={body.reference}>{body.label}</option>)}
        </select></label>
        <label>完整消息类型<input value={messageType} placeholder="package.SearchResponse" required onChange={(event) => { changed(); setMessageType(event.target.value); }} /></label>
        <label>导入 .proto 文件（导入路径可在下方调整）<input type="file" accept=".proto" multiple onChange={(event) => {
          const files = Array.from(event.target.files ?? []);
          if (!files.length) return;
          changed();
          const version = generation.current, key = selectionKey;
          setBusy(true);
          void Promise.all(files.map(async (file) => [file.webkitRelativePath || file.name, await file.text()] as const)).then((entries) => {
            if (!active(version, key)) return;
            if (new Set(entries.map(([name]) => name)).size !== entries.length) throw new Error("导入文件名重复，请在源码 JSON 中明确各自的导入路径。");
            setSources(JSON.stringify(Object.fromEntries(entries), null, 2));
            setRoots(entries.map(([name]) => name).join("\n"));
          }).catch((error) => { if (active(version, key)) setError(error instanceof Error ? error.message : "文件导入失败"); })
            .finally(() => { if (active(version, key)) setBusy(false); });
        }} /></label>
        <label>.proto 源码 JSON（路径 → 完整源码）<textarea className="code-editor" value={sources} spellCheck={false} onChange={(event) => { changed(); setSources(event.target.value); }} /></label>
        <label>入口 .proto 路径（每行一个）<textarea value={roots} onChange={(event) => { changed(); setRoots(event.target.value); }} /></label>
        <label className="check-label"><input type="checkbox" checked={framed} onChange={(event) => { changed(); setFramed(event.target.checked); if (!event.target.checked) setEncoding("identity"); }} />消息体包含 gRPC 5 字节帧头（仅 unary）</label>
        <label>消息压缩（以实际 grpc-encoding 为准）<select value={encoding} disabled={!framed} onChange={(event) => { changed(); setEncoding(event.target.value); }}><option value="identity">identity</option><option value="gzip">gzip</option></select></label>
        <button disabled={!online || busy || !choices.length || !complete}>{busy ? "正在读取或解析…" : "按 descriptor 解析消息"}</button>
      </fieldset>
    </form>
    {adding && <p className="muted">正在读取原消息证据并写入草稿；完成前消息选择保持锁定。</p>}
    {!complete && <p className="muted">只能解析已结束且完整保存的消息；未完成或截断的 Flow 不能生成字段规则。</p>}
    {result && <>
      <p>成功解析的消息：<code>{result.params.evidenceId}</code> · <code>{result.params.messageType}</code></p>
      <label>解析结果 JSON<textarea readOnly className="code-editor" rows={14} value={result.json} /></label>
      <button onClick={() => {
        const version = generation.current, key = selectionKey;
        void navigator.clipboard.writeText(result.json).then(() => { if (active(version, key)) setNotice("解析结果已复制。"); })
          .catch((error) => { if (active(version, key)) setError(error instanceof Error ? error.message : "复制失败"); });
      }}>复制 JSON</button>
      {add && <>
        <p className="muted">按 .proto 原字段名填写点路径，例如 payload.title；不使用 JSON Pointer、camelCase 转换或数组索引。set 设置字段，clear 清除字段 presence（不填写 value），switchOneof 显式选择 oneof 成员字段。</p>
        <p className="muted">value 使用 ProtoJSON；字符串需双引号，int64／uint64 必须使用带双引号的十进制字符串。null 不代表 clear。操作按列表顺序执行；不将上方展示 JSON 整体重写为消息，未修改的 unknown 字段由 Engine 保留。</p>
        <form onSubmit={(event) => {
          event.preventDefault();
          if (busy || adding || !online || !complete) return;
          try {
            const patch = makeProtoPatchOperation(op, path, value);
            setPatches((previous) => [...previous, patch]); setError(""); setNotice("");
          } catch (error) { setError(error instanceof Error ? error.message : "字段操作无效"); }
        }}><fieldset disabled={busy || adding || !online || !complete}>
          <label>字段操作<select value={op} onChange={(event) => setOp(event.target.value as ProtoPatch["op"])}><option value="set">set · 设置字段</option><option value="clear">clear · 清除 presence</option><option value="switchOneof">switchOneof · 显式切换成员</option></select></label>
          <label>.proto 字段点路径<input required value={path} placeholder="payload.title" onChange={(event) => setPath(event.target.value)} /></label>
          {op !== "clear" && <label>ProtoJSON value<textarea required className="code-editor" value={value} spellCheck={false} placeholder={'"新的值"'} onChange={(event) => setValue(event.target.value)} /></label>}
          <button>添加字段操作</button>
        </fieldset></form>
        <ol aria-label="按顺序执行的 Protobuf 字段操作草稿">{patches.map((patch, index) => <li key={index}>
          <code>{patch.op} {patch.path.join(".")}{patch.op === "clear" ? "" : " = " + JSON.stringify(patch.value)}</code>
          <button disabled={adding || index === 0} onClick={() => setPatches((previous) => { const next = [...previous]; [next[index - 1], next[index]] = [next[index], next[index - 1]]; return next; })}>上移第 {index + 1} 项</button>
          <button disabled={adding || index === patches.length - 1} onClick={() => setPatches((previous) => { const next = [...previous]; [next[index], next[index + 1]] = [next[index + 1], next[index]]; return next; })}>下移第 {index + 1} 项</button>
          <button disabled={adding} onClick={() => setPatches((previous) => previous.filter((_, position) => position !== index))}>移除第 {index + 1} 项</button>
        </li>)}</ol>
        <button disabled={busy || adding || !online || !complete || !patches.length} onClick={() => {
          if (busy || adding || !online || !complete || !patches.length) return;
          const version = generation.current, key = selectionKey;
          setAdding(true); setError(""); setNotice("");
          void add(result.params, patches).then(() => { if (active(version, key)) setPatches([]); })
            .catch((error) => { if (active(version, key)) setError(error instanceof Error ? error.message : "无法写入规则草稿"); })
            .finally(() => { if (active(version, key)) setAdding(false); });
        }}>{adding ? "正在写入草稿…" : "将有序字段操作写入规则草稿（不应用）"}</button>
      </>}
    </>}
    {error && <p className="warning-text" role="alert">{error}</p>}
    {notice && <p role="status">{notice}</p>}
  </details>;
}

export function GRPCMockTerminalEditor({ source, disabled, change }: {
  source: string; disabled: boolean; change: (value: string) => void;
}) {
  const rules = useMemo(() => {
    try { return (parseNetworkRules(source) as NetworkRule[]).filter((rule) => rule && rule.grpc === true && rule.action === "mock" && typeof rule.id === "string"); }
    catch { return []; }
  }, [source]);
  const [chosen, setChosen] = useState("");
  const id = rules.some((rule) => rule.id === chosen) ? chosen : rules[0]?.id ?? "";
  const [status, setStatus] = useState("");
  const [message, setMessage] = useState("");
  const [metadata, setMetadata] = useState("{}");
  const [trailersOnly, setTrailersOnly] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const rule = rules.find((item) => item.id === id);
    setStatus(rule?.trailers?.["grpc-status"]?.[0] ?? "");
    setMessage(rule?.trailers?.["grpc-message"]?.[0] ?? "");
    setMetadata(JSON.stringify(Object.fromEntries(Object.entries(rule?.trailers ?? {}).filter(([name]) => name !== "grpc-status" && name !== "grpc-message")), null, 2));
    setTrailersOnly(rule?.grpcTrailersOnly === true);
    setError("");
  }, [source, id, rules]);
  return <details>
    <summary>gRPC Mock 终端状态与 metadata</summary>
    <p className="muted">初始 HTTP headers、Protobuf 消息正文、终端 trailers 分别保存。这里修改终端字段并写回同一份规则草稿；保存并明确应用后才生效。Protobuf 消息可在规则中的 descriptor／body／typed patch 字段编辑。</p>
    {!rules.length ? <p className="muted">先从完整 gRPC Flow 生成 Mock，或在 JSON 草稿中声明 gRPC Mock 规则。</p> : <form onSubmit={(event) => {
      event.preventDefault(); setError("");
      try { change(editGRPCMockTerminal(source, id, status, message, metadata, trailersOnly)); }
      catch (error) { setError(error instanceof Error ? error.message : "无法修改终端 metadata"); }
    }}>
      <fieldset disabled={disabled}>
        <legend>终端 metadata（不写入初始 headers）</legend>
        <label>gRPC Mock 规则<select value={id} onChange={(event) => setChosen(event.target.value)}>
          {rules.map((rule, index) => <option key={`${index}:${rule.id}`} value={rule.id}>{rule.id}</option>)}
        </select></label>
        <label>grpc-status<select value={status} onChange={(event) => setStatus(event.target.value)} required>
          <option value="" disabled>请选择显式状态</option>
          {Array.from({ length: 17 }, (_, index) => <option key={index} value={String(index)}>{index}{index === 0 ? " · OK" : " · 错误"}</option>)}
        </select></label>
        <label>grpc-message（原始百分号编码，不自动二次编码）<input value={message} placeholder="permission%20denied" onChange={(event) => setMessage(event.target.value)} /></label>
        <label>自定义终端 metadata（JSON；重复值使用数组，-bin 使用 Base64）<textarea aria-label="gRPC 自定义终端 metadata" value={metadata} onChange={(event) => setMetadata(event.target.value)} /></label>
        <label className="check-label"><input type="checkbox" checked={trailersOnly} onChange={(event) => setTrailersOnly(event.target.checked)} />
          仅结束 metadata（trailers-only，非零错误；写入时清空消息正文与 descriptor）</label>
        <button type="submit">写入终端字段草稿（不应用）</button>
      </fieldset>
    </form>}
    {error && <p className="warning-text" role="alert">{error}</p>}
  </details>;
}

const statusLabels = {
  decoded: "已解码",
  partial: "部分结果",
  unsupported: "暂不支持",
  error: "解析失败",
};
const choiceKey = (decoder: NetworkDecoder) =>
  `${decoder.pluginId}:${decoder.pluginVersion}:${decoder.decoderId}`;

export function NetworkDecoderResult({
  result,
  pluginName,
}: {
  result: NetworkFlowDecodeResult;
  pluginName: string;
}) {
  const output = parseLosslessJSON(result.outputJSON) as FlowDecodeOutput;
  return (
    <div className="notice notice-block" role="status">
      <h4>
        {pluginName} · {statusLabels[output.status]}
      </h4>
      <p>
        来源：<code>{result.pluginId}</code> · 版本{" "}
        <code>{result.pluginVersion}</code> · decoder{" "}
        <code>{result.decoderId}</code>
      </p>
      <p>
        流量 <code>{output.flowId}</code> · 结果证据{" "}
        <code>{result.evidenceId}</code>
      </p>
      {output.status !== "decoded" && (
        <p className="warning-text">
          业务详情未完整解码。原始流量与证据仍可在下方查看。
        </p>
      )}
      {!output.sections.length && <p>此解码器没有提供适用的详情。</p>}
      {output.sections.map((section) => (
        <details key={section.id} open={section.status !== "decoded"}>
          <summary>
            {section.title} · {statusLabels[section.status]}
          </summary>
          {section.error && (
            <p className="warning-text">
              <code>{section.error.code}</code> · {section.error.message}
            </p>
          )}
          {!!section.evidenceIds?.length && (
            <p>
              来源证据：
              {section.evidenceIds.map((id) => (
                <code key={id}>{id} </code>
              ))}
            </p>
          )}
          {section.data && <pre>{formatLosslessJSON(section.data)}</pre>}
        </details>
      ))}
    </div>
  );
}

export function NetworkDecoderPanel({
  workspace,
  flowId,
  online,
}: {
  workspace: string;
  flowId: string;
  online: boolean;
}) {
  const [catalog, setCatalog] = useState<NetworkDecoder[]>([]);
  const [choice, setChoice] = useState("");
  const [contexts, setContexts] = useState<NetworkDecoderContext[]>([]);
  const [contextId, setContextId] = useState("");
  const [configuration, setConfiguration] = useState("{}");
  const [contextError, setContextError] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<{
    value: NetworkFlowDecodeResult;
    name: string;
  } | null>(null);
  const generation = useRef(0);
  useEffect(() => {
    const version = ++generation.current;
    setCatalog([]);
    setContexts([]);
    setChoice("");
    setContextId("");
    setResult(null);
    setError("");
    setContextError("");
    setBusy(false);
    if (!online) {
      setLoading(false);
      return;
    }
    setLoading(true);
    void call("network.decoder.context.list", workspace, {})
      .then((values) => {
        if (generation.current === version) setContexts(values);
      })
      .catch((failure) => {
        if (generation.current === version)
          setContextError(
            failure instanceof Error ? failure.message : "上下文列表读取失败",
          );
      });
    void call("network.decoders", workspace)
      .then((decoders) => {
        if (generation.current === version) setCatalog(decoders);
      })
      .catch((failure) => {
        if (generation.current === version)
          setError(
            failure instanceof Error ? failure.message : "解码器目录读取失败",
          );
      })
      .finally(() => {
        if (generation.current === version) setLoading(false);
      });
    return () => {
      generation.current++;
    };
  }, [workspace, flowId, online, refresh]);
  const selected = catalog.find((decoder) => choiceKey(decoder) === choice);
  const compatible = contexts.filter(
    (item) =>
      item.workspaceId === workspace &&
      item.pluginId === selected?.pluginId &&
      item.pluginVersion === selected?.pluginVersion &&
      item.decoderId === selected?.decoderId,
  );
  const selectedContext = compatible.find(
    (item) => item.contextId === contextId,
  );
  function acceptContext(value: NetworkDecoderContext) {
    if (
      !selected ||
      value.workspaceId !== workspace ||
      value.pluginId !== selected.pluginId ||
      value.pluginVersion !== selected.pluginVersion ||
      value.decoderId !== selected.decoderId
    )
      throw new Error("上下文回执不属于当前工作区和解码器版本");
    setContexts((previous) => [
      ...previous.filter((item) => item.contextId !== value.contextId),
      value,
    ]);
    setContextId(value.contextId);
  }
  async function createContext() {
    if (!online || !selected || busy) return;
    let value: unknown;
    try {
      value = JSON.parse(configuration);
      if (!value || typeof value !== "object" || Array.isArray(value))
        throw new Error("上下文配置须为 JSON object");
    } catch (failure) {
      setContextError(failure instanceof Error ? failure.message : "JSON 无效");
      return;
    }
    const version = generation.current;
    setBusy(true);
    setContextError("");
    try {
      const created = await call(
        "network.decoder.context.create",
        workspace,
        {
          pluginId: selected.pluginId,
          pluginVersion: selected.pluginVersion,
          decoderId: selected.decoderId,
          configuration: value as Record<string, unknown>,
        },
      );
      if (generation.current === version) acceptContext(created);
    } catch (failure) {
      if (generation.current === version)
        setContextError(
          failure instanceof Error ? failure.message : "创建上下文失败",
        );
    } finally {
      if (generation.current === version) setBusy(false);
    }
  }
  async function decode() {
    if (
      !online ||
      !selected?.enabled ||
      selected.problem ||
      busy ||
      (contextId && !selectedContext)
    )
      return;
    const version = generation.current;
    setBusy(true);
    setError("");
    setResult(null);
    try {
      const value = await call("network.decodeFlow", workspace, {
        flowId,
        pluginId: selected.pluginId,
        pluginVersion: selected.pluginVersion,
        decoderId: selected.decoderId,
        ...(selectedContext ? { contextId: selectedContext.contextId } : {}),
      });
      if (generation.current === version)
        setResult({ value, name: selected.pluginName });
    } catch (failure) {
      if (generation.current === version)
        setError(failure instanceof Error ? failure.message : "插件解码失败");
    } finally {
      if (generation.current === version) setBusy(false);
    }
  }
  return (
    <section className="details-card" aria-label="插件业务详情">
      <h3>插件业务详情</h3>
      <p className="muted">
        选择已安装插件的解码器。它会读取此工作区内该请求的完整已存证据，结果附带插件来源。
      </p>
      <label>
        解码器
        <select
          aria-label="选择业务解码器"
          disabled={!online || loading || busy}
          value={choice}
          onChange={(event) => {
            setChoice(event.target.value);
            setContextId("");
            setResult(null);
            setError("");
          }}
        >
          <option value="">请选择解码器</option>
          {catalog.map((decoder) => (
            <option
              key={choiceKey(decoder)}
              value={choiceKey(decoder)}
              disabled={!decoder.enabled || !!decoder.problem}
            >
              {decoder.pluginName} {decoder.pluginVersion} · {decoder.title}
              {!decoder.enabled
                ? "（已禁用）"
                : decoder.problem
                  ? "（不可用）"
                  : ""}
            </option>
          ))}
        </select>
      </label>
      {selected && (
        <details>
          <summary>显式解码上下文</summary>
          <label>
            上下文
            <select
              aria-label="选择解码上下文"
              value={contextId}
              disabled={!online || busy}
              onChange={(event) => {
                setContextId(event.target.value);
                setResult(null);
              }}
            >
              <option value="">无配置上下文</option>
              {compatible.map((item) => (
                <option key={item.contextId} value={item.contextId}>
                  {item.contextId} · {item.hash.slice(0, 12)}
                </option>
              ))}
            </select>
          </label>
          {selectedContext && (
            <p>
              固定 hash：<code>{selectedContext.hash}</code> · 证据{" "}
              <code>{selectedContext.evidenceId}</code>
            </p>
          )}
          <p className="muted">
            只使用明确选定的不可变上下文；空选择不携带配置。配置须符合此插件当前版本的正式
            schema。
          </p>
          <textarea
            className="code-editor"
            aria-label="新解码上下文 JSON"
            value={configuration}
            disabled={busy}
            onChange={(event) => setConfiguration(event.target.value)}
          />
          <button
            disabled={!online || busy}
            onClick={() => void createContext()}
          >
            创建并选定不可变上下文
          </button>
          {contextError && <p role="alert">{contextError}</p>}
        </details>
      )}
      <button
        disabled={!online || loading || busy}
        onClick={() => setRefresh((value) => value + 1)}
      >
        刷新解码器
      </button>
      <button
        disabled={!online || !selected?.enabled || !!selected.problem || busy}
        onClick={() => void decode()}
      >
        {busy ? "正在解码…" : "解码此请求"}
      </button>
      {!loading && !catalog.length && (
        <p className="muted">尚无已安装并声明业务详情能力的解码器。</p>
      )}
      {error && (
        <p role="alert" className="warning-text">
          {error}。原始流量展示仍可使用。
        </p>
      )}
      {result && (
        <NetworkDecoderResult result={result.value} pluginName={result.name} />
      )}
      <StreamDecoder
        workspace={workspace}
        flowId={flowId}
        online={online}
        decoder={selected}
        context={selectedContext}
        contextValid={!contextId || !!selectedContext}
      />
    </section>
  );
}

type Scope = {
  workspace: string;
  flowId: string;
  pluginId: string;
  pluginVersion: string;
  decoderId: string;
  contextId?: string;
  contextHash?: string;
  contextEvidenceId?: string;
};
type View = {
  session?: NetworkDecoderStreamSession;
  stopRequested: boolean;
  processClosed: boolean;
  records: NetworkDecoderStreamRecord[];
  highWatermark: string;
  reading: boolean;
  working: boolean;
  error: string;
};
const scopeKey = (scope: Scope) =>
  JSON.stringify([
    scope.workspace,
    scope.flowId,
    scope.pluginId,
    scope.pluginVersion,
    scope.decoderId,
    scope.contextId ?? "",
    scope.contextHash ?? "",
    scope.contextEvidenceId ?? "",
  ]);
const emptyView = (): View => ({
  session: undefined,
  stopRequested: false,
  processClosed: false,
  records: [],
  highWatermark: "",
  reading: false,
  working: false,
  error: "",
});

function matches(session: NetworkDecoderStreamSession, scope: Scope) {
  return (
    !!session?.sessionId &&
    session.workspaceId === scope.workspace &&
    session.flowId === scope.flowId &&
    session.pluginId === scope.pluginId &&
    session.pluginVersion === scope.pluginVersion &&
    session.decoderId === scope.decoderId &&
    session.contextId === scope.contextId &&
    (!scope.contextId ||
      (session.contextHash === scope.contextHash &&
        session.contextEvidenceId === scope.contextEvidenceId))
  );
}

const owners = new Map<string, ReturnType<typeof createOwner>>();
function createOwner(scope: Scope) {
  const key = scopeKey(scope),
    listeners = new Set<(view: View) => void>();
  let view = emptyView(),
    connected = false,
    cursor = "",
    readEpoch = 0,
    inFlight = 0;
  function update(patch: Partial<View>) {
    view = { ...view, ...patch };
    for (const listener of listeners) listener(view);
  }
  function pause() {
    readEpoch++;
    update({ reading: false });
  }
  function release() {
    if (listeners.size || !view.processClosed || view.working || inFlight)
      return;
    cursor = "";
    update({ records: [], highWatermark: "", reading: false });
    if (owners.get(key) === owner) owners.delete(key);
  }
  function verify(session: NetworkDecoderStreamSession) {
    if (
      !matches(session, scope) ||
      (view.session &&
        (session.sessionId !== view.session.sessionId ||
          session.principalId !== view.session.principalId ||
          session.manifestHash !== view.session.manifestHash ||
          session.initEvidenceId !== view.session.initEvidenceId ||
          session.resourceId !== view.session.resourceId))
    )
      throw new Error("流式会话回执不属于原工作区、流量、插件版本或上下文");
  }
  async function read() {
    if (
      !connected ||
      !listeners.size ||
      !view.session ||
      view.reading
    )
      return;
    const epoch = ++readEpoch;
    inFlight++;
    update({ reading: true, error: "" });
    try {
      for (;;) {
        const page = await call("network.decodeStream.read", scope.workspace, {
          sessionId: view.session!.sessionId,
          ...(cursor ? { cursor } : {}),
          limit: 50,
          wait: !view.stopRequested && view.session!.state === "open",
        });
        if (epoch !== readEpoch || !connected || !listeners.size) return;
        verify(page.session);
        if (
          page.records.some((record) => record.output.flowId !== scope.flowId)
        )
          throw new Error("增量记录不属于原流量");
        cursor = page.nextCursor || page.resumeCursor;
        update({
          session: page.session,
          records: [...view.records, ...page.records],
          highWatermark: page.highWatermark,
          processClosed: view.processClosed || page.session.state === "closed",
        });
        if (
          !page.nextCursor &&
          (page.session.state !== "open" || view.stopRequested)
        )
          return;
      }
    } catch (cause) {
      if (epoch === readEpoch)
        update({
          error:
            cause instanceof StudioError ? `${cause.code}: ${cause.message}`
              : cause instanceof Error ? cause.message : "流式读取失败",
        });
    } finally {
      if (epoch === readEpoch) update({ reading: false });
      inFlight--;
      release();
    }
  }
  async function start() {
    if (
      !connected ||
      view.working ||
      (view.session && !view.processClosed)
    )
      return;
    pause();
    cursor = "";
    update({ ...emptyView(), working: true });
    inFlight++;
    try {
      const session = await call(
        "network.decodeStream.open",
        scope.workspace,
        {
          flowId: scope.flowId,
          pluginId: scope.pluginId,
          pluginVersion: scope.pluginVersion,
          decoderId: scope.decoderId,
          ...(scope.contextId ? { contextId: scope.contextId } : {}),
        },
      );
      verify(session);
      update({
        session,
        working: false,
        processClosed: session.state === "closed",
      });
      if (!listeners.size) await stop(true);
      else void read();
    } catch (cause) {
      update({
        error:
          cause instanceof StudioError ? `${cause.code}: ${cause.message}`
            : cause instanceof Error ? cause.message : "打开流式会话失败",
      });
    } finally {
      update({ working: false });
      inFlight--;
      release();
    }
  }
  async function stop(cleanup = false) {
    if (
      !view.session ||
      view.processClosed ||
      view.working
    )
      return;
    pause();
    update({ stopRequested: true });
    if (!connected) {
      update({ error: "执行引擎连接尚未就绪；会话未关闭。" });
      return;
    }
    const sessionId = view.session.sessionId;
    update({ working: true, error: "" });
    inFlight++;
    try {
      const result = await call(
        "network.decodeStream.close",
        scope.workspace,
        { sessionId },
      );
      const closed = result as NetworkDecoderStreamCloseResult;
      if (closed?.sessionId !== sessionId || !closed.closed)
        throw new Error("关闭回执与当前流式会话不一致");
      update({ processClosed: true });
      void read();
    } catch (cause) {
      update({
        error:
          (cleanup ? "旧范围清理：" : "") +
          (cause instanceof StudioError ? `${cause.code}: ${cause.message}`
            : cause instanceof Error ? cause.message : "关闭流式会话失败"),
      });
    } finally {
      update({ working: false });
      inFlight--;
      release();
    }
  }
  const owner = {
    current: () => view,
    start,
    stop,
    read,
    online(value: boolean) {
      connected = value;
      if (!value) pause();
      else if (!view.stopRequested || view.processClosed) void read();
    },
    attach(listener: (view: View) => void) {
      listeners.add(listener);
      listener(view);
      return () => {
        listeners.delete(listener);
        if (!listeners.size) {
          pause();
          void stop(true);
          release();
        }
      };
    },
  };
  return owner;
}

export function StreamDecoder({
  workspace,
  flowId,
  online,
  decoder,
  context,
  contextValid,
}: {
  workspace: string;
  flowId: string;
  online: boolean;
  decoder?: NetworkDecoder;
  context?: NetworkDecoderContext;
  contextValid: boolean;
}) {
  const scope: Scope | undefined =
    decoder?.streaming && contextValid
      ? {
          workspace,
          flowId,
          pluginId: decoder.pluginId,
          pluginVersion: decoder.pluginVersion,
          decoderId: decoder.decoderId,
          ...(context
            ? {
                contextId: context.contextId,
                contextHash: context.hash,
                contextEvidenceId: context.evidenceId,
              }
            : {}),
        }
      : undefined;
  const key = scope ? scopeKey(scope) : "";
  let owner = key ? owners.get(key) : undefined;
  if (scope && !owner) {
    owner = createOwner(scope);
    owners.set(key, owner);
  }
  const [shown, setShown] = useState<{ owner?: typeof owner; view: View }>(
    () => ({ view: emptyView() }),
  );
  useEffect(() => {
    setShown({ owner, view: emptyView() });
    return owner?.attach((view) => setShown({ owner, view }));
  }, [owner]);
  const view = shown.owner === owner ? shown.view : emptyView();
  useEffect(() => {
    owner?.online(online);
  }, [owner, online]);
  const enabled =
    online && !!decoder?.enabled && !decoder.problem && contextValid;
  return (
    <section className="details-card" aria-label="流式解码 Workbench">
      <h4>流式解码 Workbench</h4>
      {!decoder ? (
        <p>先明确选择已安装的解码器。</p>
      ) : !decoder.streaming ? (
        <p>此版本解码器未声明流式能力，不能开启增量会话。</p>
      ) : (
        <>
          <p>
            固定流量 <code>{flowId}</code> · {decoder.pluginId}{" "}
            {decoder.pluginVersion} · {decoder.decoderId} · 上下文{" "}
            <code>{context?.contextId || "无配置上下文"}</code>
          </p>
          <p className="muted">
            记录随真实来源前缀到达；不等待 EOF
            才展示。停止只关闭本会话进程，不证明来源或解码完整。
          </p>
          <div className="actions">
            <button
              disabled={
                !enabled ||
                view.working ||
                (!!view.session && !view.processClosed)
              }
              onClick={() => void owner?.start()}
            >
              开始流式解码
            </button>
            <button
              disabled={
                !online ||
                view.working ||
                !view.session ||
                view.processClosed
              }
              onClick={() => void owner?.stop()}
            >
              停止原流式会话
            </button>
            <button
              disabled={
                !online ||
                view.working ||
                !view.session ||
                view.reading
              }
              onClick={() => void owner?.read()}
            >
              只读继续原会话
            </button>
          </div>
          {view.session && (
            <div role="status">
              <p>
                原会话 <code>{view.session.sessionId}</code> · 所有者{" "}
                <code>{view.session.principalId}</code>
              </p>
              <p>
                进程状态：
                <strong>
                  {view.processClosed
                    ? "closed（关闭已确认）"
                    : view.session.state}
                </strong>{" "}
                · 解码状态：<strong>{view.session.status}</strong> · pending：
                {String(view.session.pending)} · complete：
                {String(view.session.complete)}
              </p>
              <p>
                固定 manifest{" "}
                <code>{view.session.manifestHash || "未提供"}</code> · context
                hash <code>{view.session.contextHash}</code> · 初始化证据{" "}
                <code>{view.session.initEvidenceId}</code>
              </p>
              <p>
                来源序号 <code>{view.session.sourceSequence}</code> · 记录水位{" "}
                <code>{view.highWatermark || "尚未读取"}</code> ·{" "}
                {view.reading ? "正在读取／等待真实增量" : "当前未订阅读取"}
              </p>
              {view.session.error && (
                <p>
                  {view.session.error.code} · {view.session.error.message}
                </p>
              )}
            </div>
          )}
          {view.error && <p role="alert">{view.error}</p>}
          {!online && <p>执行引擎连接尚未就绪，已停止显示读取结果。</p>}
          <ol className="trace-timeline">
            {view.records.map((record) => (
              <li key={record.sequence} data-stream-record={record.sequence}>
                <strong>
                  记录 {record.sequence} · {record.type}
                </strong>
                <p>
                  sourceSequence：<code>{record.sourceSequence}</code> ·
                  记录证据 <code>{record.evidenceId}</code>
                </p>
                <p>
                  来源证据：
                  {record.sourceEvidenceIds.map((id) => (
                    <code key={id}>{id} </code>
                  ))}
                </p>
                <p>
                  status：{record.output.status} · pending：
                  {String(record.pending)} · terminal：{String(record.terminal)}{" "}
                  · complete：{String(record.complete)}
                </p>
                {record.error && (
                  <p>
                    {record.error.code} · {record.error.message}
                  </p>
                )}
                <details open>
                  <summary>原始 output</summary>
                  <pre>{json(record.output)}</pre>
                </details>
              </li>
            ))}
          </ol>
        </>
      )}
    </section>
  );
}
