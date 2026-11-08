import { useEffect, useRef, useState } from "react";
import { call, readOriginalRequest, requestReference, requestResultUnconfirmed, StudioError, type StudioRequestReference } from "../bridge";
import { Modal, json } from "../components/ui";
import { PathPicker } from "../native-picker";
import type {
  CoverageAssetSummary, CoverageCell, CoverageCounts, CoverageDelta, CoverageDocument,
  CoverageManifest, CoverageMatrix, CoveragePreview, CoverageRevision, CoverageRowResult, Run, StudioRejectedDocument, StudioRunsPage,
} from "../generated/protocol";

const labels: Record<CoverageRowResult["verdict"], string> = {
  passed: "运行检查通过", failed: "运行检查失败", unknown: "结果未知", not_run: "未运行",
  pending: "需求待确认", conflict: "存在冲突", not_applicable: "不适用", static_recorded: "仅记录静态证据", retired: "已退役",
};
const countLabels: Record<keyof CoverageCounts, string> = {
  total: "全部行", passed: "运行检查通过", failed: "运行检查失败", unknown: "结果未知", notRun: "未运行",
  pending: "待确认", conflict: "冲突", notApplicable: "不适用", staticRecorded: "静态记录", retired: "已退役",
};
const documentExample = "待补充：在此记录经确认的需求原文与预期。\n";
const example: CoverageManifest = {
  format: "vilox.coverage/1", id: "requirements", title: "待确认需求",
  sources: [{ id: "requirements", path: "docs/requirements.md", sha256: "d52b9804243d3cadcadf238f6503565f127f7ed12c8be61d481e72a10348fffa" }],
  requirements: [{ id: "REQ-001", title: "待补充需求", sourceId: "requirements", locator: "第 1 行", expected: "",
    platforms: ["android", "ios", "harmony"], variants: [{ id: "default", title: "待确认变体", parameters: {},
      readiness: "pending", reason: "需求原文、预期及测试绑定尚待人工确认。", bindings: [], staticProofs: [] }] }],
};
type Reviewed = Pick<CoveragePreview, "coverageId" | "sourcePath" | "sourceHash" | "baseRevision">;
type Pending = { reference: StudioRequestReference; reviewed: Reviewed; failure?: string };
type RunHistory = Pick<StudioRunsPage, "revision" | "asOf" | "nextCursor"> & {
  rejected: StudioRejectedDocument[];
  stale: boolean;
};
const pendingKey = (workspace: string) => `vilox:coverage-import:${workspace}`;
function message(error: unknown) { return error instanceof Error ? error.message : "操作失败"; }
function savedPending(workspace: string): Pending | undefined {
  const text = localStorage.getItem(pendingKey(workspace));
  if (!text) return;
  const value = JSON.parse(text) as Pending;
  if (value?.reference?.workspaceId !== workspace || value.reference.method !== "coverage.import" ||
      typeof value.reference.requestId !== "string" || !value.reference.requestId ||
      typeof value.reviewed?.coverageId !== "string" || typeof value.reviewed.sourcePath !== "string" ||
      typeof value.reviewed.sourceHash !== "string" || !Number.isSafeInteger(value.reviewed.baseRevision) || value.reviewed.baseRevision < 0 ||
      value.failure !== undefined && typeof value.failure !== "string")
    throw new Error("原导入请求定位符无效；请保留此浏览器记录并检查，未再次派发导入。");
  return value;
}
function confirmedRevision(value: unknown, pending: Pending): CoverageRevision {
  const revision = value as CoverageRevision;
  const { reviewed, reference } = pending;
  if (!revision || revision.workspaceId !== reference.workspaceId || revision.coverageId !== reviewed.coverageId ||
      revision.sourceHash !== reviewed.sourceHash || revision.sourcePath !== reviewed.sourcePath ||
      revision.previousRevision !== reviewed.baseRevision || revision.revision !== reviewed.baseRevision + 1)
    throw new Error("原导入回执与预览身份不一致；保留原请求定位符。");
  return revision;
}
function Delta({ delta }: { delta: CoverageDelta }) {
  return <details open><summary>版本差异 · 新增 {delta.added.length} · 变化 {delta.changed.length} · 退役 {delta.retired.length}</summary>
    <dl className="baseline-context-grid">{([['added', '新增'], ['changed', '变化'], ['retired', '退役']] as const).map(([key, label]) =>
      <div key={key}><dt>{label} cell IDs</dt><dd>{delta[key].length ? delta[key].map(id => <div key={id}><code>{id}</code></div>) : "无"}</dd></div>)}</dl>
  </details>;
}
function Counts({ counts }: { counts: CoverageCounts }) {
  return <dl className="baseline-context-grid" aria-label="全部矩阵行统计">{(Object.keys(countLabels) as (keyof CoverageCounts)[]).map(key =>
    <div key={key}><dt>{countLabels[key]}</dt><dd>{counts[key]}</dd></div>)}</dl>;
}
function SourceDocuments({ documents }: { documents: CoverageDocument[] }) {
  return <details><summary>保留的提取原文快照（{documents.length}）</summary>{documents.map(doc =>
    <details key={doc.path + ":" + doc.sha256}><summary>{doc.path} · SHA-256 {doc.sha256}</summary><pre>{doc.text}</pre></details>)}</details>;
}
function CellDetails({ cell, documents }: { cell: CoverageCell; documents: CoverageDocument[] }) {
  const doc = documents.find(value => value.path === cell.source.path && value.sha256 === cell.source.sha256);
  return <>
    <dl className="baseline-context-grid">
      <div><dt>Cell ID / row digest</dt><dd><code>{cell.cellId}</code><br /><code>{cell.rowDigest}</code></dd></div>
      <div><dt>需求 / 变体 / 平台</dt><dd>{cell.requirementId} / {cell.variantId} / {cell.platform}</dd></div>
      <div><dt>来源 ID / 原文位置</dt><dd>{cell.source.id} · {cell.locator}</dd></div>
      <div><dt>此行原始来源（包括退役行）</dt><dd><code>{cell.source.path}</code><br />SHA-256 <code>{cell.source.sha256}</code></dd></div>
      <div><dt>预期</dt><dd>{cell.expected || "尚未填写预期"}</dd></div>
      <div><dt>参数</dt><dd><pre>{json(cell.parameters)}</pre></dd></div>
      <div><dt>就绪状态 / 原因</dt><dd>{labels[cell.readiness === "ready" ? "not_run" : cell.readiness]} · {cell.readiness}<br />{cell.reason}</dd></div>
    </dl>
    <details><summary>对应 SHA 的提取原文</summary>{doc ? <pre>{doc.text}</pre> : <p>此快照没有匹配此行 path + SHA 的提取原文。</p>}</details>
    <h4>冻结测试绑定（{cell.bindings.length}）</h4>
    {!cell.bindings.length && <p>没有测试绑定。</p>}
    {cell.bindings.map((binding, i) => <div key={i} className="notice notice-block">
      <p>definitionHash <code>{binding.definitionHash}</code> · testId <code>{binding.testId}</code></p>
      <p>检查／obligation IDs：{binding.obligationIds.map(id => <code key={id}>{id} </code>)}</p>
      {!!binding.assets?.length && <details><summary>绑定资产与 SHA</summary><pre>{json(binding.assets)}</pre></details>}
    </div>)}
    <h4>静态证据引用（{cell.staticProofs.length}，不计为设备通过）</h4>
    {cell.staticProofs.map((proof, i) => <p key={i}>{proof.summary}<br /><code>{proof.path}</code> · SHA-256 <code>{proof.sha256}</code></p>)}
    {!!cell.issues.length && <div role="note"><h4>此行问题</h4>{cell.issues.map((issue, i) => <p key={i}><code>{issue.code}</code> · {issue.message}</p>)}</div>}
  </>;
}
function Preview({ value }: { value: CoveragePreview }) {
  const readiness = (state: CoverageCell["readiness"]) => value.cells.filter(cell => !cell.retired && cell.readiness === state).length;
  return <section aria-label="待导入预览">
    <h3>导入前审阅 · {value.manifest.title}</h3>
    <p>资产 <code>{value.coverageId}</code> · 基于 r{value.baseRevision} · 文件 <code>{value.sourcePath}</code><br />源 JSON SHA-256 <code>{value.sourceHash}</code></p>
    <p>{value.manifest.sources.length} 个来源 · {value.manifest.requirements.length} 条需求 · {value.cells.length} 行（保留全部变体／平台）</p>
    <p>Ready {readiness("ready")} · 待确认 {readiness("pending")} · 冲突 {readiness("conflict")} · 不适用 {readiness("not_applicable")} · 退役 {value.cells.filter(cell => cell.retired).length} · 问题 {value.cells.reduce((sum, cell) => sum + cell.issues.length, 0)}</p>
    <Delta delta={value.delta} />
    <details><summary>完整来源、需求层级与变体定义（只读）</summary><pre>{json(value.manifest)}</pre></details>
    <SourceDocuments documents={value.documents} />
    {value.cells.map(cell => <details key={cell.cellId}><summary>{cell.requirementId} / {cell.variantId} / {cell.platform} · {cell.title} · {cell.retired ? "已退役" : cell.readiness} · {cell.issues.length} 个问题</summary>
      <CellDetails cell={cell} documents={value.documents} /></details>)}
  </section>;
}

export function CoverageAssets({ workspace, workspaceRoot, online, openReport }: {
  workspace: string; workspaceRoot: string; online: boolean; openReport: (runId: string) => void;
}) {
  const [open, setOpen] = useState(false);
  return <><button type="button" onClick={() => setOpen(true)}>需求覆盖矩阵</button>
    {open && <Modal title="测试资产 · 需求覆盖矩阵" close={() => setOpen(false)}>
      <CoverageWorkspace key={workspace} workspace={workspace} workspaceRoot={workspaceRoot} online={online} openReport={openReport} />
    </Modal>}</>;
}
function CoverageWorkspace({ workspace, workspaceRoot, online, openReport }: {
  workspace: string; workspaceRoot: string; online: boolean; openReport: (runId: string) => void;
}) {
  const [path, setPath] = useState("");
  const [preview, setPreview] = useState<CoveragePreview>();
  const [reviewed, setReviewed] = useState(false);
  const [assets, setAssets] = useState<CoverageAssetSummary[]>([]);
  const [runs, setRuns] = useState<Run[]>([]);
  const [runHistory, setRunHistory] = useState<RunHistory>();
  const [runListError, setRunListError] = useState("");
  const [listed, setListed] = useState(false);
  const [assetId, setAssetId] = useState("");
  const [revision, setRevision] = useState("");
  const [runText, setRunText] = useState("");
  const [matrix, setMatrix] = useState<CoverageMatrix>();
  const [filter, setFilter] = useState("");
  const [platform, setPlatform] = useState("");
  const [search, setSearch] = useState("");
  const [pending, setPending] = useState<Pending>();
  const [pendingError, setPendingError] = useState("");
  const [receipt, setReceipt] = useState<{ revision: CoverageRevision; reference: StudioRequestReference }>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const mounted = useRef(true), generation = useRef(0), inFlight = useRef(false);
  const onlineRef = useRef(online); onlineRef.current = online;
  const current = (visit: number) => mounted.current && generation.current === visit && onlineRef.current;
  useEffect(() => {
    mounted.current = true;
    try { setPending(savedPending(workspace)); } catch (error) { setPendingError(message(error)); }
    return () => { mounted.current = false; generation.current++; };
  }, [workspace]);
  useEffect(() => { generation.current++; setPreview(undefined); setReviewed(false); setMatrix(undefined); }, [online]);
  function changed() { generation.current++; setError(""); }
  function changePath(value: string) { changed(); setPath(value); setPreview(undefined); setReviewed(false); }
  function changeMatrix() { changed(); setMatrix(undefined); }
  function publishRuns(page: StudioRunsPage, previous?: RunHistory, cursor?: string) {
    if (!page || page.collection !== "runs" || !/^(0|[1-9][0-9]*)$/.test(page.revision) ||
        typeof page.asOf !== "string" || page.unchanged !== false ||
        !Array.isArray(page.items) || !Array.isArray(page.rejected) ||
        (page.nextCursor !== undefined && (typeof page.nextCursor !== "string" || !page.nextCursor)) ||
        page.items.some(run => run.workspaceId !== workspace))
      throw new StudioError("STUDIO_SNAPSHOT_INVALID", "运行历史分页响应不完整或不属于当前工作区。");
    if (cursor !== undefined && (!previous || previous.stale || previous.revision !== page.revision || previous.nextCursor !== cursor))
      throw new StudioError("STUDIO_PAGE_STALE", "运行列表已变化，请刷新后重新选择；未拼接不同版本的历史页。");
    const items = page.items;
    setRuns(before => cursor === undefined ? items : [...before, ...items]);
    setRunHistory({ revision: page.revision, asOf: page.asOf, nextCursor: page.nextCursor,
      rejected: cursor === undefined ? page.rejected : [...previous!.rejected, ...page.rejected], stale: false });
    if (page.rejected.some(item => selectedRunIds.includes(item.documentId))) setMatrix(undefined);
  }
  function runListFailed(error: unknown) {
    const stale = error instanceof StudioError && error.code === "STUDIO_PAGE_STALE";
    setRunListError(stale ? "运行列表已变化，不能继续当前分页链。请点击“刷新索引资产与运行列表”重新载入；已读取事实暂时保留。" : message(error));
    if (stale) setRunHistory(before => before && { ...before, stale: true });
  }
  async function refresh() {
    if (!online || inFlight.current) return;
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("list"); setMatrix(undefined); setPreview(undefined); setReviewed(false); setRunListError("");
    try {
      const values = await Promise.allSettled([call("coverage.list", workspace, {}), call("run.list", workspace, { limit: 100 })]);
      if (!current(visit)) return;
      const [assetResult, runResult] = values;
      if (assetResult.status === "fulfilled") { setAssets(assetResult.value); setListed(true); }
      else { setAssets([]); setListed(false); setError(message(assetResult.reason)); }
      if (runResult.status === "fulfilled") {
        try { publishRuns(runResult.value); } catch (error) { runListFailed(error); }
      } else runListFailed(runResult.reason);
    } finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  async function loadMoreRuns() {
    const previous = runHistory, cursor = previous?.nextCursor;
    if (!online || inFlight.current || !previous || previous.stale || !cursor) return;
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("runs-page"); setRunListError("");
    try {
      const page = await call("run.list", workspace, { cursor, limit: 100 });
      if (current(visit)) publishRuns(page, previous, cursor);
    } catch (error) { if (current(visit)) runListFailed(error); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  async function previewFile() {
    if (!online || inFlight.current || !path.trim()) return;
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("preview"); setPreview(undefined); setReviewed(false);
    try {
      const value = await call("coverage.preview", workspace, { path: path.trim() });
      if (current(visit)) setPreview(value);
    } catch (error) { if (current(visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  function savePending(value: Pending) {
    localStorage.setItem(pendingKey(workspace), JSON.stringify(value));
    if (mounted.current) setPending(value);
  }
  function acceptReceipt(value: unknown, original: Pending, visit: number) {
    const result = confirmedRevision(value, original);
    localStorage.removeItem(pendingKey(workspace));
    if (mounted.current) {
      setPending(undefined);
      if (current(visit)) setReceipt({ revision: result, reference: original.reference });
      setPreview(undefined); setReviewed(false); setMatrix(undefined); setListed(false);
    }
  }
  async function importFile() {
    if (!online || inFlight.current || pending || pendingError || !preview || !reviewed) return;
    const original: Pending = { reference: requestReference("coverage.import", workspace), reviewed: {
      coverageId: preview.coverageId, sourcePath: preview.sourcePath, sourceHash: preview.sourceHash, baseRevision: preview.baseRevision,
    } };
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("import"); setReceipt(undefined);
    try {
      // Persist the original locator before dispatch. An unknown result is never replayed.
      savePending(original);
      let result: CoverageRevision;
      try {
        result = await call("coverage.import", workspace, { path: original.reviewed.sourcePath,
          sourceHash: original.reviewed.sourceHash, expectedRevision: original.reviewed.baseRevision }, original.reference.requestId);
      } catch (error) {
        if (!requestResultUnconfirmed(error)) savePending({ ...original, failure: message(error) });
        throw error;
      }
      acceptReceipt(result, original, visit);
    } catch (error) { if (current(visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  async function readback() {
    if (!online || !pending || inFlight.current) return;
    const original = pending;
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("readback");
    try {
      const response = await readOriginalRequest(original.reference);
      if (response.error) { savePending({ ...original, failure: response.error.message }); throw new Error(response.error.message); }
      acceptReceipt(response.result, original, visit);
    } catch (error) { if (current(visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  const selectedRunIds = [...new Set(runText.split(/[\s,]+/).filter(Boolean))];
  const selectedRejectedRuns = runHistory?.rejected.filter(item => selectedRunIds.includes(item.documentId)) ?? [];
  async function loadMatrix() {
    if (!online || inFlight.current || !listed || !assets.some(asset => asset.coverageId === assetId)) return;
    if (selectedRejectedRuns.length) { setError("所选运行包含被隔离记录，不能作为运行覆盖结果。请移除这些 run IDs 并核查原记录。"); return; }
    const number = revision ? Number(revision) : undefined;
    if (number !== undefined && (!Number.isSafeInteger(number) || number < 1)) { setError("版本必须是正整数；留空读取最新版本。"); return; }
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("matrix"); setMatrix(undefined);
    try {
      const value = await call("coverage.get", workspace, { coverageId: assetId, ...(number === undefined ? {} : { revision: number }), runIds: selectedRunIds });
      if (!current(visit)) return;
      if (value.revision.workspaceId !== workspace || value.revision.coverageId !== assetId ||
          number !== undefined && value.revision.revision !== number ||
          value.selectedRunIds.length !== selectedRunIds.length || value.selectedRunIds.some(id => !selectedRunIds.includes(id)))
        throw new Error("矩阵回执与所选工作区、资产、版本或 run IDs 不一致。");
      setMatrix(value);
    } catch (error) { if (current(visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  const blocked = !online || !!busy;
  const rows = matrix?.rows.filter(row => (!filter || row.verdict === filter) && (!platform || row.cell.platform === platform) &&
    (!search || [row.cell.requirementId, row.cell.variantId, row.cell.title, row.cell.expected, row.cell.locator, row.cell.cellId].join(" ").toLocaleLowerCase().includes(search.toLocaleLowerCase()))) ?? [];
  return <div className="baseline-assets">
    <p>工作区 <code>{workspace}</code>。此面板索引明确选择的项目 JSON 文件并读取已有运行结果。源文件在项目中编辑；索引快照只读。导入不生成用例、不调用模型或设备，也不证明业务覆盖通过。</p>
    {error && <p role="alert" className="warning-text">{error}</p>}
    {pendingError && <p role="alert">{pendingError}</p>}
    {pending && <div className="notice notice-block" role="status">
      <p>{pending.failure ? "原导入已有失败回执；保留原定位符，重新预览后才能发起新的导入。" : "原导入结果尚未确认；只读回此请求，不重放导入。"}</p>
      <p><code>{pending.reference.workspaceId} · {pending.reference.method} · {pending.reference.requestId}</code></p>
      <p><code>{pending.reviewed.sourcePath}</code> · SHA-256 <code>{pending.reviewed.sourceHash}</code> · 基于 r{pending.reviewed.baseRevision}</p>
      {pending.failure && <p>{pending.failure}</p>}
      <button disabled={blocked} onClick={() => void readback()}>读回原导入请求</button>
      {pending.failure && <button disabled={blocked} onClick={() => {
        localStorage.removeItem(pendingKey(workspace)); setPending(undefined); setPreview(undefined); setReviewed(false); setError("");
      }}>已确认失败，关闭此原请求</button>}
    </div>}
    {receipt && <section aria-label="索引导入回执"><h3>已创建不可变索引 r{receipt.revision.revision}</h3>
      <p>资产 <code>{receipt.revision.coverageId}</code> · SHA-256 <code>{receipt.revision.sourceHash}</code> · {receipt.revision.createdAt}</p>
      <p>原请求 <code>{receipt.reference.requestId}</code>。导入仅记录需求及映射，尚未产生运行检查通过证明。</p>
      <button disabled={blocked} onClick={() => { setAssetId(receipt.revision.coverageId); setRevision(String(receipt.revision.revision)); void refresh(); }}>刷新资产列表并选择此版本</button>
    </section>}
    <section><h3>1 · 在项目中编写来源 JSON</h3>
      <p>将来源文档和 coverage JSON 放入当前项目。sources 声明每份文档的相对路径与实际 UTF-8 文件 SHA-256；requirements 指向 sourceId 和原文 locator，逐条填写经确认的 expected、平台、变体参数和 readiness。未确认预期应保持 pending；冲突与不适用分别说明原因。</p>
      <p>绑定已有冻结 definitionHash、testId 和真实 obligationIds；静态引用放在 staticProofs，不能代替运行检查。修改文件后必须重新预览。需求删除会退役原矩阵行。</p>
      <details><summary>展开可复制的最小 JSON 示例（无业务预期，全部待确认）</summary>
        <p>先创建 <code>docs/requirements.md</code>，内容如下（UTF-8，无 BOM，末尾一个换行）；示例 SHA 对应该完整文本。随后将下方 JSON 保存为 <code>requirements.coverage.json</code>。替换需求文档后同步更新 SHA；此示例没有运行绑定。</p>
        <pre>{documentExample}</pre><pre>{json(example)}</pre>
      </details>
      <label>Coverage JSON 项目路径<input value={path} disabled={blocked} placeholder="requirements.coverage.json" onChange={event => changePath(event.target.value)} /></label>
      <PathPicker mode="document" root={workspaceRoot} scope={workspace + ":coverage"} enabled={!blocked} onPick={paths => {
        if (paths.length !== 1) { setError("请只选择一份 coverage JSON 文件。"); return; } changePath(paths[0]);
      }}>选择项目 JSON</PathPicker>
      <button disabled={blocked || !path.trim()} onClick={() => void previewFile()}>{busy === "preview" ? "正在预览…" : "预览文件与版本差异"}</button>
      {preview && <><Preview value={preview} />
        <label className="check-label"><input type="checkbox" checked={reviewed} disabled={blocked || !!pending || !!pendingError} onChange={event => setReviewed(event.target.checked)} />我已核对以上来源、原文、预期、绑定、问题与差异，仅导入此 SHA 和基准版本的索引。</label>
        <button disabled={blocked || !reviewed || !!pending || !!pendingError} onClick={() => void importFile()}>{busy === "import" ? "正在导入索引…" : `导入已审阅索引（基于 r${preview.baseRevision}）`}</button>
      </>}
    </section>
    <section><h3>2 · 查看索引矩阵与明确选中的运行</h3>
      <button disabled={blocked} onClick={() => void refresh()}>{busy === "list" ? "正在读取…" : "刷新索引资产与运行列表"}</button>
      {!listed && <p>先刷新列表以选择已导入的资产。</p>}
      {listed && !assets.length && <p>此工作区尚无索引资产。先在项目中编写 JSON，预览并导入。</p>}
      <label>索引资产<select disabled={blocked} value={assetId} onChange={event => { changeMatrix(); setAssetId(event.target.value); setRevision(""); }}>
        <option value="">请选择资产</option>{assets.map(asset => <option key={asset.coverageId} value={asset.coverageId}>{asset.title} · {asset.coverageId} · 最新 r{asset.revision} · {asset.cells} 行</option>)}
      </select></label>
      <label>不可变版本（留空 = 最新）<input disabled={blocked} type="number" min="1" step="1" value={revision} onChange={event => { changeMatrix(); setRevision(event.target.value); }} /></label>
      <label>明确选择 run IDs（每行一个，也可用空格或逗号分隔）<textarea disabled={blocked} value={runText} onChange={event => { changeMatrix(); setRunText(event.target.value); }} placeholder="留空表示不关联任何运行" /></label>
      <p>已选择 {selectedRunIds.length} 个运行。未选择时只显示索引与静态记录；不会自动使用最近运行。</p>
      {runListError && <p role="alert" className="warning-text">{runListError}</p>}
      {!runHistory && <p>运行列表尚未成功载入；不能据此认定没有历史运行。请刷新列表，也可输入明确的 run IDs。</p>}
      {runHistory && <p>当前分页链已载入 {runs.length} 个符合当前协议的运行，隔离 {runHistory.rejected.length} 条原记录。版本 <code>{runHistory.revision}</code> · 截至 <code>{runHistory.asOf}</code>。{runHistory.nextCursor && "还有未载入的运行历史，当前列表尚未完整载入。"}</p>}
      <details><summary>从当前工作区运行列表明确勾选（已载入 {runs.length} · 隔离 {runHistory?.rejected.length ?? 0}）</summary>
        {runHistory && <>
          {!runs.length && <p>已载入页没有可选择的合法运行；隔离记录不代表成功或空覆盖。</p>}
          {!!runHistory.rejected.length && <details open><summary>被隔离的原运行记录（{runHistory.rejected.length}）</summary>
            <p>以下记录未参与运行选择或覆盖映射；原封存内容没有被填充或改写。</p>
            <ul>{runHistory.rejected.map(item => <li key={item.documentId}><code>{item.documentId}</code> · <code>{item.code}</code></li>)}</ul>
          </details>}
          {runHistory.nextCursor ? <>
            <button type="button" disabled={blocked || runHistory.stale} onClick={() => void loadMoreRuns()}>{busy === "runs-page" ? "正在加载更多运行…" : "加载更多运行供选择"}</button>
          </> : !runHistory.stale && <p>当前版本的运行历史分页已读取完成；被隔离记录仍不计作覆盖结果。</p>}
        </>}
        {runs.map(run => <label className="check-label" key={run.runId}><input type="checkbox" disabled={blocked || runHistory?.stale} checked={selectedRunIds.includes(run.runId)} onChange={event => {
          changeMatrix(); setRunText((event.target.checked ? [...selectedRunIds, run.runId] : selectedRunIds.filter(id => id !== run.runId)).join("\n"));
        }} /><span><code>{run.runId}</code> · {run.kind} · {run.lifecycle} · {run.verdict?.headline ?? "无结论"} · {run.createdAt}<br />definition <code>{run.definitionHash}</code></span></label>)}
      </details>
      {!!selectedRejectedRuns.length && <p role="alert">所选 run IDs 中有被隔离记录：{selectedRejectedRuns.map(item => item.documentId).join("、")}。请移除并核查原记录，不能将其映射为空覆盖。</p>}
      <button disabled={blocked || !listed || !assets.some(asset => asset.coverageId === assetId) || !!selectedRejectedRuns.length} onClick={() => void loadMatrix()}>{busy === "matrix" ? "正在读取矩阵…" : "读取此版本与所选运行"}</button>
      {matrix && <section aria-label="需求覆盖矩阵">
        <h3>{matrix.revision.manifest.title} · r{matrix.revision.revision}</h3>
        <p><code>{matrix.revision.sourcePath}</code> · 源 JSON SHA-256 <code>{matrix.revision.sourceHash}</code> · {matrix.revision.createdAt}</p>
        <p>本矩阵选中的 run IDs：{matrix.selectedRunIds.length ? matrix.selectedRunIds.join("、") : "无"}。结果只代表这些运行中精确绑定的检查。</p>
        <Counts counts={matrix.counts} />
        <Delta delta={matrix.revision.delta} />
        <SourceDocuments documents={matrix.revision.documents} />
        <details><summary>此版本完整来源、需求与变体定义</summary><pre>{json(matrix.revision.manifest)}</pre></details>
        <div className="baseline-context-grid">
          <label>结果筛选<select value={filter} onChange={event => setFilter(event.target.value)}><option value="">全部结果</option>{Object.entries(labels).map(([value, label]) => <option value={value} key={value}>{label}</option>)}</select></label>
          <label>平台筛选<select value={platform} onChange={event => setPlatform(event.target.value)}><option value="">全部平台</option>{["android", "ios", "harmony"].map(value => <option key={value}>{value}</option>)}</select></label>
          <label>搜索需求、变体、预期或位置<input value={search} onChange={event => setSearch(event.target.value)} /></label>
        </div>
        <p>当前显示 {rows.length} / {matrix.rows.length} 行；上方统计始终保留全部行，包含待确认、冲突、不适用和退役行。</p>
        {!rows.length && <p>当前筛选没有匹配行。</p>}
        {rows.map(row => <details key={row.cell.cellId}><summary>{row.cell.requirementId} / {row.cell.variantId} / {row.cell.platform} · {row.cell.title} · {labels[row.verdict]}</summary>
          <p>{row.reason}</p><CellDetails cell={row.cell} documents={matrix.revision.documents} />
          <h4>精确运行映射（{row.results.length}）</h4>
          {!row.results.length && <p>所选运行中没有可关联的检查结果。</p>}
          {row.results.map((result, index) => <div key={index} className="notice notice-block">
            <p>{labels[result.verdict]} · {result.reason}</p>
            <p>definition <code>{result.definitionHash}</code><br />test <code>{result.testId}</code><br />run <code>{result.runId}</code><br />attempt <code>{result.attemptId}</code></p>
            <p>检查／obligation IDs：{result.obligationIds.map(id => <code key={id}>{id} </code>)}</p>
            <p>证据引用：{result.evidenceRefs.length ? result.evidenceRefs.map(ref => <code key={ref}>{ref} </code>) : "无"}</p>
            <button onClick={() => openReport(result.runId)}>查看此运行报告</button>
          </div>)}
        </details>)}
      </section>}
    </section>
  </div>;
}
