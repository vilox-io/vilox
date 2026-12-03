import { useEffect, useRef, useState } from "react";
import { ChevronDown, FileJson, RefreshCw } from "lucide-react";
import { call, StudioError } from "../bridge";
import { Button, Drawer, Field, Menu, toast } from "../ui";
import { json } from "../components/ui";
import { PathPicker } from "../native-picker";
import type {
  CoverageAssetSummary, CoverageCell, CoverageCounts, CoverageDelta, CoverageDocument,
  CoverageManifest, CoverageMatrix, CoveragePreview, CoverageRevision, CoverageRowResult, Run, StudioRejectedDocument, StudioRunsPage,
} from "../generated/protocol";
import "../styles/runs.css";

const labels: Record<CoverageRowResult["verdict"], string> = {
  passed: "运行检查通过", failed: "运行检查失败", unknown: "结果未知", not_run: "未运行",
  pending: "待确认", conflict: "冲突", not_applicable: "不适用", static_recorded: "仅记录静态证据", retired: "已退役",
};
const countLabels: Record<keyof CoverageCounts, string> = {
  total: "全部", passed: "通过", failed: "失败", unknown: "未知", notRun: "未运行",
  pending: "待确认", conflict: "冲突", notApplicable: "不适用", staticRecorded: "静态", retired: "已退役",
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
type RunHistory = Pick<StudioRunsPage, "revision" | "asOf" | "nextCursor"> & {
  rejected: StudioRejectedDocument[];
  stale: boolean;
};
function message(error: unknown) { return error instanceof Error ? error.message : "操作失败"; }
function confirmedRevision(value: unknown, reviewed: Reviewed): CoverageRevision {
  const revision = value as CoverageRevision;
  if (!revision || revision.coverageId !== reviewed.coverageId ||
      revision.sourceHash !== reviewed.sourceHash || revision.sourcePath !== reviewed.sourcePath ||
      revision.previousRevision !== reviewed.baseRevision || revision.revision !== reviewed.baseRevision + 1)
    throw new Error("导入结果与预览不一致。");
  return revision;
}
function Delta({ delta }: { delta: CoverageDelta }) {
  return <details className="run-record">
    <summary>版本差异 <span className="run-muted">新增 {delta.added.length} · 变化 {delta.changed.length} · 退役 {delta.retired.length}</span></summary>
    <dl className="run-facts-list">{[["added", "新增"], ["changed", "变化"], ["retired", "退役"]].map(([key, label]) =>
      <div key={key}><dt>{label}</dt><dd>{delta[key as "added" | "changed" | "retired"].length ? delta[key as "added" | "changed" | "retired"].map(id => <div key={id}><code>{id}</code></div>) : "无"}</dd></div>)}</dl>
  </details>;
}
function Counts({ counts }: { counts: CoverageCounts }) {
  return <dl className="coverage-counts" aria-label="全部行统计">{(Object.keys(countLabels) as (keyof CoverageCounts)[]).map(key =>
    <div key={key}><dt>{countLabels[key]}</dt><dd>{counts[key]}</dd></div>)}</dl>;
}
function SourceDocuments({ documents }: { documents: CoverageDocument[] }) {
  return <details className="run-record"><summary>来源原文（{documents.length}）</summary>{documents.map(doc =>
    <details key={doc.path + ":" + doc.sha256}><summary>{doc.path} <span className="run-muted">{doc.sha256.slice(0, 12)}</span></summary><pre>{doc.text}</pre></details>)}</details>;
}
function CellDetails({ cell, documents }: { cell: CoverageCell; documents: CoverageDocument[] }) {
  const doc = documents.find(value => value.path === cell.source.path && value.sha256 === cell.source.sha256);
  return <>
    <dl className="run-facts-list">
      <div><dt>单元</dt><dd><code>{cell.cellId}</code></dd></div>
      <div><dt>需求 / 变体 / 平台</dt><dd>{cell.requirementId} / {cell.variantId} / {cell.platform}</dd></div>
      <div><dt>来源</dt><dd>{cell.source.id} · {cell.locator}</dd></div>
      <div><dt>原文</dt><dd><code>{cell.source.path}</code></dd></div>
      <div><dt>预期</dt><dd>{cell.expected || "尚未填写"}</dd></div>
      <div><dt>状态</dt><dd>{cell.readiness} · {cell.reason}</dd></div>
    </dl>
    <details><summary>参数</summary><pre>{json(cell.parameters)}</pre></details>
    <details><summary>原文快照</summary>{doc ? <pre>{doc.text}</pre> : <p className="run-muted">没有匹配的原文快照。</p>}</details>
    <h4>测试绑定（{cell.bindings.length}）</h4>
    {!cell.bindings.length && <p className="run-muted">没有测试绑定。</p>}
    {cell.bindings.map((binding, i) => <div key={i} className="run-record">
      <div className="run-record-head"><strong>{binding.testId}</strong><small>{binding.obligationIds.length} 个检查</small></div>
      <details><summary>版本与资产</summary><pre>{json({ definitionHash: binding.definitionHash, assets: binding.assets })}</pre></details>
    </div>)}
    <h4>静态证据（{cell.staticProofs.length}）</h4>
    {cell.staticProofs.map((proof, i) => <div key={i} className="run-record">
      <strong>{proof.summary}</strong>
      <small><code>{proof.path}</code> · {proof.sha256.slice(0, 12)}</small>
    </div>)}
    {!!cell.issues.length && <details className="run-warning-text"><summary>此行问题（{cell.issues.length}）</summary>
      {cell.issues.map((issue, i) => <p key={i}><code>{issue.code}</code> · {issue.message}</p>)}</details>}
  </>;
}
function Preview({ value }: { value: CoveragePreview }) {
  const readiness = (state: CoverageCell["readiness"]) => value.cells.filter(cell => !cell.retired && cell.readiness === state).length;
  return <section className="coverage-preview">
    <div className="run-record-head">
      <div><strong>{value.manifest.title}</strong><small>{value.coverageId} · 基于 r{value.baseRevision}</small></div>
      <small>{value.cells.length} 行</small>
    </div>
    <p className="run-muted">{value.manifest.sources.length} 个来源 · {value.manifest.requirements.length} 条需求 · 就绪 {readiness("ready")} · 待确认 {readiness("pending")} · 冲突 {readiness("conflict")}</p>
    <p className="run-muted"><code>{value.sourcePath}</code> · {value.sourceHash.slice(0, 16)}</p>
    <Delta delta={value.delta} />
    <details><summary>来源与需求</summary><pre>{json(value.manifest)}</pre></details>
    <SourceDocuments documents={value.documents} />
    <div className="coverage-rows">{value.cells.map(cell => <details className="run-record" key={cell.cellId}>
      <summary>{cell.requirementId} / {cell.variantId} / {cell.platform} · {cell.title}<span className="run-muted">{cell.retired ? "已退役" : labels[cell.readiness === "ready" ? "not_run" : cell.readiness]}</span></summary>
      <CellDetails cell={cell} documents={value.documents} />
    </details>)}</div>
  </section>;
}

export function CoverageAssets({ workspace, workspaceRoot, online, openReport, open, onOpenChange }: {
  workspace: string;
  workspaceRoot: string;
  online: boolean;
  openReport: (runId: string) => void;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  const [internal, setInternal] = useState(false);
  const shown = open ?? internal;
  const close = () => onOpenChange ? onOpenChange(false) : setInternal(false);
  return <>
    {open === undefined && <Button variant="secondary" onClick={() => setInternal(true)}>需求覆盖</Button>}
    <Drawer open={shown} onClose={close} title="需求覆盖" width={920}
      footer={<Button variant="secondary" onClick={close}>关闭</Button>}>
      <CoverageWorkspace key={workspace} workspace={workspace} workspaceRoot={workspaceRoot} online={online} openReport={openReport} />
    </Drawer>
  </>;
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
  const [receipt, setReceipt] = useState<CoverageRevision>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const mounted = useRef(true), generation = useRef(0), inFlight = useRef(false);
  const onlineRef = useRef(online); onlineRef.current = online;
  const current = (visit: number) => mounted.current && generation.current === visit && onlineRef.current;
  useEffect(() => {
    mounted.current = true;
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
      throw new StudioError("STUDIO_SNAPSHOT_INVALID", "运行列表不完整或不属于当前工作区。");
    if (cursor !== undefined && (!previous || previous.stale || previous.revision !== page.revision || previous.nextCursor !== cursor))
      throw new StudioError("STUDIO_PAGE_STALE", "运行列表已变化，请刷新后重新选择。");
    const items = page.items;
    setRuns(before => cursor === undefined ? items : [...before, ...items]);
    setRunHistory({ revision: page.revision, asOf: page.asOf, nextCursor: page.nextCursor,
      rejected: cursor === undefined ? page.rejected : [...previous!.rejected, ...page.rejected], stale: false });
    if (page.rejected.some(item => selectedRunIds.includes(item.documentId))) setMatrix(undefined);
  }
  function runListFailed(error: unknown) {
    const stale = error instanceof StudioError && error.code === "STUDIO_PAGE_STALE";
    setRunListError(stale ? "运行列表已变化，请刷新后重新载入。" : message(error));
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
  function acceptReceipt(result: CoverageRevision, visit: number) {
    if (mounted.current) {
      if (current(visit)) {
        setReceipt(result);
        toast(`已导入 r${result.revision}`, "ok");
      }
      setPreview(undefined); setReviewed(false); setMatrix(undefined); setListed(false);
    }
  }
  async function importFile() {
    if (!online || inFlight.current || !preview || !reviewed) return;
    const reviewedValue: Reviewed = {
      coverageId: preview.coverageId, sourcePath: preview.sourcePath, sourceHash: preview.sourceHash, baseRevision: preview.baseRevision,
    };
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("import"); setReceipt(undefined);
    try {
      const result = await call("coverage.import", workspace, { path: reviewedValue.sourcePath,
        sourceHash: reviewedValue.sourceHash, expectedRevision: reviewedValue.baseRevision });
      acceptReceipt(confirmedRevision(result, reviewedValue), visit);
    } catch (error) { if (current(visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  const selectedRunIds = [...new Set(runText.split(/[\s,]+/).filter(Boolean))];
  const selectedRejectedRuns = runHistory?.rejected.filter(item => selectedRunIds.includes(item.documentId)) ?? [];
  async function loadMatrix() {
    if (!online || inFlight.current || !listed || !assets.some(asset => asset.coverageId === assetId)) return;
    if (selectedRejectedRuns.length) { setError("所选运行包含被隔离记录，请移除后重试。"); return; }
    const number = revision ? Number(revision) : undefined;
    if (number !== undefined && (!Number.isSafeInteger(number) || number < 1)) { setError("版本必须是正整数。"); return; }
    changed(); const visit = generation.current;
    inFlight.current = true; setBusy("matrix"); setMatrix(undefined);
    try {
      const value = await call("coverage.get", workspace, { coverageId: assetId, ...(number === undefined ? {} : { revision: number }), runIds: selectedRunIds });
      if (!current(visit)) return;
      if (value.revision.workspaceId !== workspace || value.revision.coverageId !== assetId ||
          number !== undefined && value.revision.revision !== number ||
          value.selectedRunIds.length !== selectedRunIds.length || value.selectedRunIds.some(id => !selectedRunIds.includes(id)))
        throw new Error("矩阵结果与所选工作区、资产、版本或运行不一致。");
      setMatrix(value);
    } catch (error) { if (current(visit)) setError(message(error)); }
    finally { inFlight.current = false; if (mounted.current) setBusy(""); }
  }
  const blocked = !online || !!busy;
  const rows = matrix?.rows.filter(row => (!filter || row.verdict === filter) && (!platform || row.cell.platform === platform) &&
    (!search || [row.cell.requirementId, row.cell.variantId, row.cell.title, row.cell.expected, row.cell.locator, row.cell.cellId].join(" ").toLocaleLowerCase().includes(search.toLocaleLowerCase()))) ?? [];
  const asset = assets.find(item => item.coverageId === assetId);
  return <div className="coverage-workspace">
    <div className="coverage-toolbar">
      <Button
        variant="secondary"
        size="sm"
        icon={<RefreshCw size={16} strokeWidth={1.75} />}
        disabled={blocked}
        onClick={() => void refresh()}
      >{busy === "list" ? "读取中…" : "刷新"}</Button>
      <span className="run-muted">{listed ? `${assets.length} 个资产` : "尚未读取资产"}</span>
    </div>
    {error && <p className="run-warning-text" role="alert">{error}</p>}
    {receipt && <section className="coverage-receipt">
      <div className="run-record-head"><strong>已导入 r{receipt.revision}</strong><small>{receipt.coverageId}</small></div>
      <p className="run-muted"><code>{receipt.sourceHash.slice(0, 16)}</code> · 导入只记录需求与映射，不生成检查结果。</p>
      <div className="run-inline-actions">
        <Button size="sm" variant="secondary" disabled={blocked} onClick={() => { setAssetId(receipt.coverageId); setRevision(String(receipt.revision)); void refresh(); }}>选择此版本</Button>
      </div>
    </section>}
    <section className="coverage-section">
      <div className="run-section-heading"><h3>导入</h3><small className="run-muted">需求 JSON</small></div>
      <Field label="文件" hint="项目内相对路径">
        <input value={path} disabled={blocked} placeholder="requirements.coverage.json" onChange={event => changePath(event.target.value)} />
      </Field>
      <div className="run-inline-actions">
        <PathPicker mode="document" root={workspaceRoot} scope={workspace + ":coverage"} enabled={!blocked} onPick={paths => {
          if (paths.length !== 1) { setError("请只选择一份 JSON 文件。"); return; } changePath(paths[0]);
        }}>选择文件</PathPicker>
        <Button size="sm" variant="secondary" disabled={blocked || !path.trim()} onClick={() => void previewFile()}>{busy === "preview" ? "预览中…" : "预览"}</Button>
      </div>
      <details className="run-record">
        <summary>JSON 格式</summary>
        <p className="run-muted">先创建来源文档，再按下方结构填写预期、平台、变体和测试绑定。</p>
        <pre>{documentExample}</pre><pre>{json(example)}</pre>
      </details>
      {preview && <>
        <Preview value={preview} />
        <label className="coverage-check"><input type="checkbox" checked={reviewed} disabled={blocked} onChange={event => setReviewed(event.target.checked)} />我已核对来源、预期、绑定与差异。</label>
        <Button size="sm" variant="secondary" disabled={blocked || !reviewed} onClick={() => void importFile()}>{busy === "import" ? "导入中…" : `导入 r${preview.baseRevision + 1}`}</Button>
      </>}
    </section>
    <section className="coverage-section">
      <div className="run-section-heading"><h3>矩阵</h3><small className="run-muted">{asset ? `最新 r${asset.revision}` : "选择资产"}</small></div>
      <div className="coverage-form">
        <Field label="资产">
          <Menu
            ariaLabel="选择覆盖资产"
            trigger={<><span>{asset ? `${asset.title} · r${asset.revision}` : "选择资产"}</span><ChevronDown size={16} strokeWidth={1.75} /></>}
            items={assets.length ? assets.map(item => ({ label: `${item.title} · ${item.coverageId}`, onSelect: () => { changeMatrix(); setAssetId(item.coverageId); setRevision(""); } }))
              : [{ label: "没有资产", onSelect: () => {}, disabledReason: "尚未导入" }]}
          />
        </Field>
        <Field label="版本" hint="留空为最新">
          <input value={revision} disabled={blocked} inputMode="numeric" placeholder="最新" onChange={event => { changeMatrix(); setRevision(event.target.value); }} />
        </Field>
      </div>
      <Field label="运行" hint="每行一个，可留空">
        <textarea disabled={blocked} value={runText} onChange={event => { changeMatrix(); setRunText(event.target.value); }} placeholder="run-..."/>
      </Field>
      <p className="run-muted">{selectedRunIds.length ? `已选择 ${selectedRunIds.length} 个运行。` : "未选择运行时只显示需求和静态记录。"}</p>
      {runListError && <p className="run-warning-text" role="alert">{runListError}</p>}
      {runHistory && <details className="run-record">
        <summary>从历史选择（{runs.length}）</summary>
        {runHistory.rejected.length > 0 && <details><summary>已隔离记录（{runHistory.rejected.length}）</summary>
          <ul>{runHistory.rejected.map(item => <li key={item.documentId}><code>{item.documentId}</code> · {item.code}</li>)}</ul>
        </details>}
        {runs.map(run => <label className="coverage-check" key={run.runId}>
          <input type="checkbox" disabled={blocked || runHistory.stale} checked={selectedRunIds.includes(run.runId)} onChange={event => {
            changeMatrix(); setRunText((event.target.checked ? [...selectedRunIds, run.runId] : selectedRunIds.filter(id => id !== run.runId)).join("\n"));
          }} />
          <span><code>{run.runId}</code> · {run.kind} · {run.verdict?.headline ?? run.lifecycle}</span>
        </label>)}
        {runHistory.nextCursor && <Button size="sm" variant="ghost" disabled={blocked || runHistory.stale} onClick={() => void loadMoreRuns()}>{busy === "runs-page" ? "加载中…" : "加载更多"}</Button>}
      </details>}
      {!!selectedRejectedRuns.length && <p className="run-warning-text" role="alert">所选运行包含被隔离记录。</p>}
      <div className="run-inline-actions">
        <Button
          size="sm"
          variant="secondary"
          icon={<FileJson size={16} strokeWidth={1.75} />}
          disabled={blocked || !listed || !asset || !!selectedRejectedRuns.length}
          onClick={() => void loadMatrix()}
        >{busy === "matrix" ? "读取中…" : "查看矩阵"}</Button>
      </div>
      {matrix && <section className="coverage-matrix">
        <div className="run-record-head">
          <div><strong>{matrix.revision.manifest.title}</strong><small>r{matrix.revision.revision} · {matrix.revision.sourcePath}</small></div>
          <small>{matrix.selectedRunIds.length ? `${matrix.selectedRunIds.length} 个运行` : "未关联运行"}</small>
        </div>
        <Counts counts={matrix.counts} />
        <Delta delta={matrix.revision.delta} />
        <SourceDocuments documents={matrix.revision.documents} />
        <details><summary>完整需求</summary><pre>{json(matrix.revision.manifest)}</pre></details>
        <div className="coverage-filters">
          <Menu ariaLabel="筛选结果" trigger={<><span>{filter ? labels[filter as CoverageRowResult["verdict"]] : "全部结果"}</span><ChevronDown size={16} strokeWidth={1.75} /></>}
            items={[{ label: "全部结果", onSelect: () => setFilter("") }, ...Object.entries(labels).map(([value, label]) => ({ label, onSelect: () => setFilter(value) }))]} />
          <Menu ariaLabel="筛选平台" trigger={<><span>{platform || "全部平台"}</span><ChevronDown size={16} strokeWidth={1.75} /></>}
            items={[{ label: "全部平台", onSelect: () => setPlatform("") }, ...["android", "ios", "harmony"].map(value => ({ label: value, onSelect: () => setPlatform(value) }))]} />
          <input className="coverage-search" value={search} placeholder="搜索需求" onChange={event => setSearch(event.target.value)} />
        </div>
        <p className="run-muted">{rows.length} / {matrix.rows.length} 行</p>
        {!rows.length && <p className="run-empty-line">没有匹配行。</p>}
        <div className="coverage-rows">{rows.map(row => <details className="run-record" key={row.cell.cellId}>
          <summary>{row.cell.requirementId} / {row.cell.variantId} / {row.cell.platform} · {row.cell.title}<span className="run-muted">{labels[row.verdict]}</span></summary>
          <p className="run-muted">{row.reason}</p>
          <CellDetails cell={row.cell} documents={matrix.revision.documents} />
          <h4>运行结果（{row.results.length}）</h4>
          {!row.results.length && <p className="run-muted">所选运行没有关联检查。</p>}
          {row.results.map((result, index) => <div key={index} className="run-record">
            <div className="run-record-head"><strong>{labels[result.verdict]}</strong><small>{result.runId}</small></div>
            <p className="run-muted">{result.reason}</p>
            <small>{result.testId} · {result.obligationIds.join("、")}</small>
            <div className="run-inline-actions">
              <Button size="sm" variant="ghost" onClick={() => openReport(result.runId)}>查看报告</Button>
            </div>
          </div>)}
        </details>)}</div>
      </section>}
    </section>
  </div>;
}
