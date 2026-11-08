import { useEffect, useRef, useState } from "react";
import { call, readOriginalRequest, requestReference, requestResultUnconfirmed, type StudioRequestReference } from "../bridge";
import { Modal } from "../components/ui";
import type { BaselineContext, BaselineRecord, BaselineSource, EvidencePayload } from "../generated/protocol";

const contextFields = [
  ["appId", "App ID"], ["appVersion", "App 版本"], ["deviceId", "来源设备 ID"],
  ["locale", "语言与地区"], ["theme", "主题"], ["pageState", "页面状态"],
  ["sourceReference", "需求／设计／旧版本来源引用"], ["expectationSource", "预期依据"], ["approvalNote", "批准说明"],
] as const;
const approvalFields = [
  ["baselineId", "基线 ID"], ["workspaceId", "工作区 ID"], ["name", "名称"], ["evidenceId", "截图证据 ID"],
  ["hash", "截图 SHA-256"], ["acceptedBy", "批准人"], ["acceptedAt", "批准时间"],
] as const;
const sourceLabels = { requirement: "需求", design: "设计", old_version_reference: "旧版本参考" };
function message(error: unknown) { return error instanceof Error ? error.message : "操作失败"; }
async function sha256(bytes: Uint8Array) {
  return Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes as BufferSource)), value => value.toString(16).padStart(2, "0")).join("");
}
function object(value: unknown, label: string): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error(`${label}必须是对象。`);
  return value as Record<string, unknown>;
}
function approvalValue(value: unknown): BaselineSource["importedApproval"] {
  const approval = object(value, "批准身份");
  for (const [key, label] of approvalFields)
    if (typeof approval[key] !== "string" || !(approval[key] as string).trim()) throw new Error(`批准身份缺少${label}。`);
  return approval as unknown as BaselineSource["importedApproval"];
}
function contextValue(value: unknown): BaselineContext {
  const context = object(value, "声明上下文");
  for (const [key, label] of contextFields)
    if (typeof context[key] !== "string" || !(context[key] as string).trim()) throw new Error(`声明上下文缺少${label}。`);
  if (!["android", "ios", "harmony"].includes(context.platform as string) ||
      !["portrait", "landscape"].includes(context.orientation as string) ||
      !Object.hasOwn(sourceLabels, context.sourceType as string)) throw new Error("声明的平台、方向或来源类型无效。");
  for (const key of ["width", "height"])
    if (!Number.isSafeInteger(context[key]) || (context[key] as number) <= 0) throw new Error("声明截图宽高必须是正整数。");
  if (context.knownDefectsExcluded !== undefined && typeof context.knownDefectsExcluded !== "string") throw new Error("已知缺陷排除说明必须是文字。");
  if (context.sourceType === "old_version_reference" && !(context.knownDefectsExcluded as string)?.trim()) throw new Error("旧版本参考必须提供已知缺陷排除说明。");
  return context as unknown as BaselineContext;
}
// Validate the display boundary; Engine owns source integrity and approval admission.
function previewSource(text: string): BaselineSource {
  const source = object(JSON.parse(text), "基线来源");
  approvalValue(source.importedApproval); contextValue(source.declaredContext);
  const evidence = object(source.evidence, "截图证据");
  const item = object(evidence.item, "截图元数据");
  if (typeof evidence.base64 !== "string" || !evidence.base64 || item.kind !== "screenshot") throw new Error("来源文件缺少截图字节。");
  for (const key of ["evidenceId", "workspaceId", "hash", "size", "createdAt", "availability"])
    if (typeof item[key] !== "string") throw new Error(`截图元数据 ${key} 无效。`);
  if (typeof item.truncated !== "boolean") throw new Error("截图截断标记无效。");
  return source as unknown as BaselineSource;
}
function ContextFacts({ context }: { context: BaselineContext }) {
  return <dl className="baseline-context-grid">
    {contextFields.map(([key, label]) => <div key={key}><dt>{label}</dt><dd>{context[key]}</dd></div>)}
    <div><dt>平台</dt><dd>{context.platform}</dd></div>
    <div><dt>分辨率</dt><dd>{context.width} × {context.height}</dd></div>
    <div><dt>方向</dt><dd>{context.orientation === "portrait" ? "竖屏" : "横屏"}</dd></div>
    <div><dt>来源类型</dt><dd>{sourceLabels[context.sourceType]}</dd></div>
    {context.knownDefectsExcluded && <div><dt>已知缺陷排除说明</dt><dd>{context.knownDefectsExcluded}</dd></div>}
  </dl>;
}
function ApprovalFacts({ record }: { record: BaselineSource["importedApproval"] }) {
  return <dl className="baseline-context-grid">{approvalFields.map(([key, label]) => <div key={key}><dt>{label}</dt><dd>{record[key]}</dd></div>)}</dl>;
}
function Screenshot({ payload, ready }: { payload: EvidencePayload; ready?: (value: boolean) => void }) {
  const [preview, setPreview] = useState<{ payload: EvidencePayload; url?: string; error?: string }>();
  useEffect(() => {
    let url: string | undefined;
    try {
      const bytes = Uint8Array.from(atob(payload.base64), char => char.charCodeAt(0));
      const png = [137, 80, 78, 71, 13, 10, 26, 10].every((value, index) => bytes[index] === value);
      const jpeg = bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255;
      if (!png && !jpeg) throw new Error("只能预览 PNG 或 JPEG 截图，未批准此来源。");
      url = URL.createObjectURL(new Blob([bytes], { type: png ? "image/png" : "image/jpeg" }));
      setPreview({ payload, url });
    } catch (error) { setPreview({ payload, error: message(error) }); }
    return () => { if (url) URL.revokeObjectURL(url); };
  }, [payload]);
  if (preview?.payload !== payload) return <p role="status">正在准备截图预览…</p>;
  return <div className="baseline-preview">
    {preview.error && <p role="alert">{preview.error}</p>}
    {preview.url && <img src={preview.url} alt="视觉基线来源截图" onLoad={() => ready?.(true)} onError={() => { setPreview({ payload, error: "截图无法显示，不能据此批准。" }); ready?.(false); }} />}
    <p>证据 <code>{payload.item.evidenceId}</code> · SHA-256 <code>{payload.item.hash}</code> · {payload.item.size} bytes</p>
  </div>;
}
function contextFrom(form: FormData): BaselineContext {
  const value = (key: string) => String(form.get(key) ?? "").trim();
  const width = Number(value("width")), height = Number(value("height"));
  if (!Number.isSafeInteger(width) || width <= 0 || !Number.isSafeInteger(height) || height <= 0) throw new Error("截图宽高必须是正整数。");
  const platform = value("platform"), orientation = value("orientation"), sourceType = value("sourceType");
  if (platform !== "android" && platform !== "ios" && platform !== "harmony") throw new Error("请选择平台。");
  if (orientation !== "portrait" && orientation !== "landscape") throw new Error("请选择方向。");
  if (sourceType !== "requirement" && sourceType !== "design" && sourceType !== "old_version_reference") throw new Error("请选择来源类型。");
  for (const [key, label] of contextFields) if (!value(key)) throw new Error(`请填写${label}。`);
  if (sourceType === "old_version_reference" && !value("knownDefectsExcluded")) throw new Error("旧版本参考必须提供已知缺陷排除说明。");
  return {
    appId: value("appId"), appVersion: value("appVersion"), deviceId: value("deviceId"), platform, width, height, orientation,
    locale: value("locale"), theme: value("theme"), pageState: value("pageState"), sourceType,
    sourceReference: value("sourceReference"), expectationSource: value("expectationSource"), approvalNote: value("approvalNote"),
    ...(sourceType === "old_version_reference" ? { knownDefectsExcluded: value("knownDefectsExcluded") } : {}),
  };
}
function confirmedRecord(value: unknown, workspace: string, name?: string): BaselineRecord {
  const approval = approvalValue(value), record = object(value, "原基线批准回执");
  if (approval.workspaceId !== workspace || name !== undefined && approval.name !== name)
    throw new Error("原基线批准回执身份不一致，保留原请求定位符。");
  if (record.importSource !== undefined) {
    const source = object(record.importSource, "导入源回执");
    if (typeof source.sha256 !== "string" || typeof source.evidenceId !== "string" || !source.evidenceId.trim()) throw new Error("导入源回执不完整，保留原请求定位符。");
    approvalValue(source.importedApproval); contextValue(source.declaredContext);
  }
  return record as unknown as BaselineRecord;
}

const pendingKey = (workspace: string) => `vilox:baseline-request:${workspace}`;
function savedPending(workspace: string): StudioRequestReference | undefined {
  const text = localStorage.getItem(pendingKey(workspace));
  if (!text) return;
  const value = object(JSON.parse(text), "原基线请求");
  if (value.workspaceId !== workspace || !["baseline.accept", "baseline.import"].includes(value.method as string) || typeof value.requestId !== "string" || !value.requestId)
    throw new Error("原基线请求定位符无效；请保留记录并检查，未派发新批准。");
  return value as unknown as StudioRequestReference;
}

export function BaselineAssets({ workspace, online }: { workspace: string; online: boolean }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [evidenceId, setEvidenceId] = useState("");
  const [evidence, setEvidence] = useState<EvidencePayload>();
  const [evidenceReady, setEvidenceReady] = useState(false);
  const [acceptChecked, setAcceptChecked] = useState(false);
  const [sourceType, setSourceType] = useState<BaselineContext["sourceType"] | "">("");
  const [exported, setExported] = useState<{ source: BaselineSource; hash: string; url: string }>();
  const [imported, setImported] = useState<{ source: BaselineSource; text: string; hash: string; fileName: string }>();
  const [importName, setImportName] = useState("");
  const [importReady, setImportReady] = useState(false);
  const [importChecked, setImportChecked] = useState(false);
  const [receipt, setReceipt] = useState<BaselineRecord>();
  const [pending, setPending] = useState<StudioRequestReference>();
  const [pendingError, setPendingError] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const scope = useRef({ workspace, version: 0 });
  if (scope.current.workspace !== workspace) scope.current = { workspace, version: scope.current.version + 1 };
  const generation = useRef(0), mounted = useRef(true), inFlight = useRef(false);
  const current = (version: number, visit: number) => mounted.current && scope.current.version === version && generation.current === visit;
  useEffect(() => {
    mounted.current = true;
    setOpen(false); setName(""); setEvidenceId(""); setEvidence(undefined); setEvidenceReady(false); setAcceptChecked(false);
    setSourceType(""); setExported(undefined); setImported(undefined); setImportName(""); setImportReady(false); setImportChecked(false);
    setReceipt(undefined); setError(""); setBusy(""); setPending(undefined); setPendingError("");
    try { setPending(savedPending(workspace)); } catch (error) { setPendingError(message(error)); }
    return () => { mounted.current = false; generation.current++; };
  }, [workspace]);
  useEffect(() => () => { if (exported) URL.revokeObjectURL(exported.url); }, [exported]);
  function changed() { generation.current++; setError(""); }
  async function readEvidence() {
    if (!online || inFlight.current) return;
    changed(); const version = scope.current.version, visit = generation.current, id = evidenceId.trim();
    setEvidence(undefined); setEvidenceReady(false); setAcceptChecked(false); setBusy("read"); inFlight.current = true;
    try {
      const value = await call("evidence.read", workspace, { evidenceId: id });
      if (!current(version, visit)) return;
      if (value.item.workspaceId !== workspace || value.item.evidenceId !== id || value.item.kind !== "screenshot" || value.item.availability !== "available" || value.item.truncated)
        throw new Error("此证据不是当前工作区完整可用的截图，不能批准。");
      setEvidence(value);
    } catch (error) { if (current(version, visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  async function approve(method: "baseline.accept" | "baseline.import") {
    if (!online || inFlight.current || pending || pendingError) return;
    if (method === "baseline.accept" && (!evidence || !evidenceReady || !acceptChecked) || method === "baseline.import" && (!imported || !importReady || !importChecked)) return;
    const reference = requestReference(method, workspace), version = scope.current.version;
    changed(); const visit = generation.current;
    const chosenName = (method === "baseline.accept" ? name : importName).trim();
    inFlight.current = true; setBusy(method); setReceipt(undefined);
    try {
      // Only the locator is durable; unknown approval results are read back, never replayed.
      localStorage.setItem(pendingKey(workspace), JSON.stringify(reference)); setPending(reference);
      let record: BaselineRecord;
      try {
        record = method === "baseline.accept"
          ? await call("baseline.accept", workspace, { name: chosenName, evidenceId: evidence!.item.evidenceId }, reference.requestId)
          : await call("baseline.import", workspace, { name: chosenName, source: imported!.text }, reference.requestId);
      } catch (error) {
        if (!requestResultUnconfirmed(error)) { localStorage.removeItem(pendingKey(workspace)); if (mounted.current && scope.current.version === version) setPending(undefined); }
        throw error;
      }
      const confirmed = confirmedRecord(record, workspace, chosenName);
      if (method === "baseline.accept" && confirmed.evidenceId !== evidence!.item.evidenceId ||
          method === "baseline.import" && confirmed.importSource?.sha256 !== imported!.hash)
        throw new Error("基线批准回执与原截图或来源文件不一致，保留原请求定位符。");
      localStorage.removeItem(pendingKey(workspace));
      if (mounted.current && scope.current.version === version) setPending(undefined);
      if (current(version, visit)) { setReceipt(confirmed); setAcceptChecked(false); setImportChecked(false); }
    } catch (error) { if (current(version, visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  async function readback() {
    if (!online || !pending || inFlight.current) return;
    const reference = pending, version = scope.current.version;
    inFlight.current = true; setBusy("readback"); setError("");
    try {
      const response = await readOriginalRequest(reference);
      if (response.error) {
        localStorage.removeItem(pendingKey(reference.workspaceId));
        if (mounted.current && scope.current.version === version) setPending(undefined);
        throw new Error(response.error.message);
      }
      const result = confirmedRecord(response.result, reference.workspaceId);
      localStorage.removeItem(pendingKey(reference.workspaceId));
      if (mounted.current && scope.current.version === version) { setPending(undefined); setReceipt(result); }
    } catch (error) { if (mounted.current && scope.current.version === version) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  const blocked = !online || !!busy || !!pending || !!pendingError;
  return <>
    <button type="button" onClick={() => setOpen(true)}>视觉基线</button>
    {open && <Modal title="测试资产 · 视觉基线" close={() => setOpen(false)}><div className="baseline-assets">
      <p>当前工作区 <code>{workspace}</code>。视觉基线只表达人工批准的静态视觉预期，不证明业务逻辑或本次运行通过。本面板只读取已有截图证据，不操作设备。</p>
      {pendingError && <p role="alert">{pendingError}</p>}
      {pending && <div className="notice notice-block" role="status"><p>原批准请求尚未确认；保留原定位符，不能再次批准。</p><p><code>{pending.workspaceId} · {pending.method} · {pending.requestId}</code></p><button disabled={!online || !!busy} onClick={() => void readback()}>读回原基线批准请求</button></div>}
      {error && <p role="alert" className="warning-text">{error}</p>}
      {receipt && <section aria-label="本地人工批准回执"><h3>本地人工批准回执</h3><ApprovalFacts record={receipt} />
        {receipt.importSource && <><p>导入源文件证据 ID <code>{receipt.importSource.evidenceId}</code> · SHA-256 <code>{receipt.importSource.sha256}</code>。源文件的原批准身份仍是导入声明；以上批准人为本次本地回执。</p>
          <details><summary>保留的原批准与上下文（导入声明）</summary><ApprovalFacts record={receipt.importSource.importedApproval} /><ContextFacts context={receipt.importSource.declaredContext} /></details></>}
      </section>}
      <section><h3>批准已有截图</h3><p className="muted">填写当前工作区已存在的截图证据 ID，读取并核对后人工批准。相同名称会更新本地基线指向。</p>
        <label>基线名称<input value={name} disabled={!!busy} onChange={event => { setName(event.target.value); setAcceptChecked(false); }} /></label>
        <label>已有截图 evidenceId<input value={evidenceId} disabled={!!busy} onChange={event => { changed(); setEvidenceId(event.target.value); setEvidence(undefined); setEvidenceReady(false); setAcceptChecked(false); }} /></label>
        <button disabled={!online || !!busy || !evidenceId.trim()} onClick={() => void readEvidence()}>{busy === "read" ? "正在读取截图…" : "读取已有截图"}</button>
        {evidence && <Screenshot payload={evidence} ready={setEvidenceReady} />}
        <label className="check-label"><input type="checkbox" checked={acceptChecked} disabled={blocked || !evidenceReady} onChange={event => setAcceptChecked(event.target.checked)} />我已核对截图，明确批准它作为此名称的静态视觉预期。</label>
        <button disabled={blocked || !name.trim() || !evidenceReady || !acceptChecked} onClick={() => void approve("baseline.accept")}>人工批准此截图</button>
      </section>
      <section><h3>导出本地基线来源文件</h3><p className="muted">按已批准的本地名称导出。下方内容是你声明的适用上下文，不从当前设备或历史截图推断。导出导入过的基线会形成新的本地批准来源文件，不是原共享文件的逐字节重导出。</p>
        <form onChange={() => { changed(); setExported(undefined); }} onSubmit={event => {
          event.preventDefault(); if (blocked || inFlight.current) return;
          const form = new FormData(event.currentTarget), version = scope.current.version;
          changed(); const visit = generation.current;
          let context: BaselineContext;
          try { context = contextFrom(form); } catch (error) { setError(message(error)); return; }
          const exportName = String(form.get("name") ?? "").trim();
          inFlight.current = true; setBusy("export"); setExported(undefined);
          void (async () => {
            try {
              const source = await call("baseline.export", workspace, { name: exportName, declaredContext: context });
              const text = JSON.stringify(source, null, 2) + "\n", bytes = new TextEncoder().encode(text), hash = await sha256(bytes);
              if (!current(version, visit)) return;
              setExported({ source, hash, url: URL.createObjectURL(new Blob([text], { type: "application/json;charset=utf-8" })) });
            } catch (error) { if (current(version, visit)) setError(message(error)); }
            finally { inFlight.current = false; if (mounted.current) setBusy(""); }
          })();
        }}><fieldset disabled={blocked}>
          <label>已批准的本地基线名称<input name="name" required /></label>
          <div className="baseline-context-grid">{contextFields.map(([key, label]) => <label key={key}>{label}<input name={key} required /></label>)}
            <label>平台<select name="platform" required defaultValue=""><option value="" disabled>请选择</option><option value="android">Android</option><option value="ios">iOS</option><option value="harmony">HarmonyOS</option></select></label>
            <label>截图宽度（像素）<input name="width" type="number" required min="1" step="1" /></label><label>截图高度（像素）<input name="height" type="number" required min="1" step="1" /></label>
            <label>方向<select name="orientation" required defaultValue=""><option value="" disabled>请选择</option><option value="portrait">竖屏</option><option value="landscape">横屏</option></select></label>
            <label>来源类型<select name="sourceType" required value={sourceType} onChange={event => setSourceType(event.target.value as BaselineContext["sourceType"])}><option value="" disabled>请选择</option>{Object.entries(sourceLabels).map(([value, label]) => <option value={value} key={value}>{label}</option>)}</select></label>
          </div>
          {sourceType === "old_version_reference" && <label>已知缺陷排除说明<textarea name="knownDefectsExcluded" required placeholder="明确哪些已知缺陷未作为预期继承，以及排除依据。" /></label>}
          <button>{busy === "export" ? "正在导出…" : "生成基线来源文件"}</button>
        </fieldset></form>
        {exported && <><p>此导出文件的 UTF-8 字节 SHA-256：<code>{exported.hash}</code>。发布共享资产时应使用下载文件的实际字节。</p>
          <a href={exported.url} download={`${exported.source.importedApproval.name.replace(/[^\p{L}\p{N}_-]/gu, "_") || "baseline"}.baseline.json`}>保存此基线来源文件</a>
          <details><summary>核对本次导出的批准与声明上下文</summary><ApprovalFacts record={exported.source.importedApproval} /><ContextFacts context={exported.source.declaredContext} /><Screenshot payload={exported.source.evidence} /></details>
        </>}
      </section>
      <section><h3>从来源文件导入并人工批准</h3><p className="muted">选择导出的基线来源 JSON 文件。仅本地读取所选文件；不会自动接受视觉差异。原批准人、工作区及上下文属于导入声明，不是此工作区已验证的事实。</p>
        <label>基线来源文件<input type="file" accept=".json,application/json" disabled={!!busy && busy !== "file"} onChange={event => {
          changed(); const version = scope.current.version, visit = generation.current;
          const file = event.target.files?.[0]; setImported(undefined); setImportReady(false); setImportChecked(false); setImportName("");
          if (!file) return;
          setBusy("file");
          void (async () => {
            try {
              const bytes = new Uint8Array(await file.arrayBuffer());
              const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes), source = previewSource(text), hash = await sha256(bytes);
              if (current(version, visit)) setImported({ source, text, hash, fileName: file.name });
            } catch (error) { if (current(version, visit)) setError("来源文件无法预览：" + message(error)); }
            finally { if (current(version, visit)) setBusy(""); }
          })();
        }} /></label>
        {imported && <>
          <p>所选文件 <code>{imported.fileName}</code> · 原文件 SHA-256 <code>{imported.hash}</code>。批准时提交完整原文本，不改写文件内容。</p>
          <h4>原批准身份（导入声明）</h4><ApprovalFacts record={imported.source.importedApproval} />
          <h4>适用上下文（导入声明）</h4><ContextFacts context={imported.source.declaredContext} />
          <Screenshot key={imported.hash} payload={imported.source.evidence} ready={setImportReady} />
          <label>本地基线名称<input value={importName} disabled={!!busy} onChange={event => { setImportName(event.target.value); setImportChecked(false); }} /></label>
          <p className="muted">相同名称会更新本地基线指向；导入后仍需在用例中明确使用，不会自动应用到运行或替换差异结论。</p>
          <label className="check-label"><input type="checkbox" checked={importChecked} disabled={blocked || !importReady} onChange={event => setImportChecked(event.target.checked)} />我已核对截图、原批准声明、适用上下文及预期依据，明确以当前身份批准为本地静态视觉基线。</label>
          <button disabled={blocked || !importReady || !importName.trim() || !importChecked} onClick={() => void approve("baseline.import")}>{busy === "baseline.import" ? "正在导入并批准…" : "人工批准并导入原文件"}</button>
        </>}
      </section>
    </div></Modal>}
  </>;
}
