import { useEffect, useRef, useState } from "react";
import { call, StudioError } from "../bridge";
import { useCaseRunSubmission } from "../run-submission";
import { DraftRunPreparation, preparedDraftApps } from "./DraftRunPreparation";
import { Verification } from "./Verification";
import { WorkspaceFiles } from "./WorkspaceFiles";
import { CaseIterationDiff } from "./CaseIterationDiff";
import { BaselineAssets } from "./BaselineAssets";
import { CoverageAssets } from "./CoverageAssets";
import { appendPickedPaths, PathPicker } from "../native-picker";
import { parseEditorJSON } from "../editor-json";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Workspace,
  Run,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  EvidenceItem,
  CaseDraftBase,
  MethodParams,
  CollectedManifestTest,
  CollectedDefinition,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  date,
  json,
  names,
} from "../components/ui";
function parseMockScopes(source: string): NonNullable<Draft["mockScopes"]> {
  const value = parseEditorJSON(source);
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Mock scopes 必须是 JSON 对象；使用 {} 明确清空规则。");
  for (const [scope, rules] of Object.entries(value))
    if (!scope.trim() || !Array.isArray(rules) || rules.length === 0)
      throw new Error("每个 Mock scope 必须命名，并包含非空规则数组。");
  return value as NonNullable<Draft["mockScopes"]>;
}
type CaseReview = { draft: Draft; visit: number; edit: number; project: string } & (
  { action: "freeze" } | { action: "trial" | "qualify"; definition: CollectedDefinition; apps: Record<string, string> }
);
type CaseArchive = { archiveBase64: string; fileName: string; contentType: "application/zip" };
type DraftConflict = { expectedRevision: number; loading: boolean; current?: Draft; error?: string };
type CaseInvoke = (method: "case.get", workspace: string, params: {caseId: string}) => Promise<Draft>;
export type CaseDraftOpenRequest = CaseDraftBase & { workspaceId: string; request: number };
export async function readDraftReference(workspace: string, reference: CaseDraftBase, invoke: CaseInvoke = call): Promise<Draft | undefined> {
  if (!reference.caseId || !Number.isSafeInteger(reference.revision) || reference.revision < 1)
    throw new Error("来源草稿缺少精确身份与版本。");
  let draft: Draft;
  try { draft = await invoke("case.get", workspace, { caseId: reference.caseId }); }
  catch (error) { if (error && typeof error === "object" && "code" in error && error.code === "NOT_FOUND") return undefined; throw error; }
  if (!draft || draft.caseId !== reference.caseId || draft.workspaceId !== workspace || !Number.isSafeInteger(draft.revision) || draft.revision < 1)
    throw new Error("草稿身份与当前工作区不一致，未载入任何用例。");
  return draft;
}
export function caseSaveParams(edited: { caseId: string; revision?: number; title: string; source: string; sourceKind: "typescript" }, values: Pick<MethodParams<"case.save">, "mockScopes"> = {}): MethodParams<"case.save"> {
  const { caseId, revision, ...content } = edited;
  if (caseId && (!Number.isSafeInteger(revision) || revision! < 1)) throw new Error("请重新读取当前草稿版本；无法覆盖未知版本。");
  if (caseId) return { ...content, ...values, caseId, expectedRevision: revision! };
  return { ...content, ...values };
}
export function caseArchiveBlob(archive: CaseArchive): Blob {
  if (!archive || archive.contentType !== "application/zip" || typeof archive.fileName !== "string" ||
      !/^[^/\\\0]+\.zip$/.test(archive.fileName) || typeof archive.archiveBase64 !== "string" || !archive.archiveBase64)
    throw new Error("导出响应缺少 TypeScript 与 Mock 的 ZIP 包。");
  const bytes = Uint8Array.from(atob(archive.archiveBase64), (character) => character.charCodeAt(0));
  return new Blob([bytes], { type: archive.contentType });
}
export async function downloadCaseArchive(archive: CaseArchive) {
  const blob = caseArchiveBlob(archive);
  const anchor = document.createElement("a");
  const url = URL.createObjectURL(blob);
  try {
    anchor.href = url;
    anchor.download = archive.fileName;
    document.body.appendChild(anchor);
    anchor.click();
  } finally {
    anchor.remove();
    // Let the browser consume the click's download URL before releasing it.
    await new Promise<void>((resolve) => setTimeout(() => { URL.revokeObjectURL(url); resolve(); }, 0));
  }
}
const initialSource = `import { test, expect } from '@vilox/test';

test.beforeEach(async context => { await context.app.launch(); });
test.afterEach(async context => { await context.app.terminate(); });
test('登录后首页', { requires: { 首页姓名: 'ui' } }, async context => {
  await expect(context.ui.getByTestId('greeting'), '首页姓名').toHaveText('你好，林同学');
});
`;
export function CaseEditor({
  workspace,
  workspaceRoot = "",
  devices,
  drafts,
  sessions,
  versions,
  online,
  perform,
  asOf,
  openRun,
  openReport,
  openRequest,
}: {
  workspace: string;
  workspaceRoot?: string;
  devices: Device[];
  drafts: Draft[];
  sessions: import("../types").Session[];
  versions: CaseVersion[];
  online: boolean;
  perform: Perform;
  asOf: string;
  openRun: (run: Run) => void;
  openReport: (runId: string) => void;
  openRequest?: CaseDraftOpenRequest;
}) {
  const [id, setId] = useState("");
  const [revision, setRevision] = useState<number>();
  const [verificationBase, setVerificationBase] = useState<CaseDraftBase>();
  const editorVisit = useRef(0);
  const editSequence = useRef(0);
  const savePending = useRef(false);
  const [saving, setSaving] = useState(false);
  const [savedDraft, setSavedDraft] = useState<Draft>();
  const [dirty, setDirty] = useState(true);
  const [draftOpening, setDraftOpening] = useState<{ reference: CaseDraftBase; workspaceId: string; current?: Draft; message: string }>();
  const [conflict, setConflict] = useState<DraftConflict>();
  const draftOpenRequest = useRef(0);
  const editorContext = useRef({ workspace, online });
  editorContext.current = { workspace, online };
  const reviewPending = useRef(false);
  const [submittingReview, setSubmittingReview] = useState(false);
  const preparationPending = useRef(false);
  const [preparingReview, setPreparingReview] = useState(false);
  const [title, setTitle] = useState("登录后首页");
  const [source, setSource] = useState(initialSource);
  const [tab, setTab] = useState("source");
  const [project, setProject] = useState("");
  const [collection, setCollection] = useState("");
  const [collectionProject, setCollectionProject] = useState("");
  const [collecting, setCollecting] = useState(false);
  const collectionRequest = useRef(0);
  const [entries, setEntries] = useState("");
  const [matrix, setMatrix] = useState<
    Array<Pick<CollectedManifestTest, "testId" | "title" | "row">>
  >([]);
  const [review, setReview] = useState<CaseReview>();
  const submission = useCaseRunSubmission(workspace, perform, run => { setReview(undefined); openRun(run); });
  const [mockSource, setMockSource] = useState("{}");
  const [explanation, setExplanation] = useState("");
  function invalidateCollection() {
    collectionRequest.current++;
    setCollecting(false);
    setCollection("");
    setMatrix([]);
  }
  function markEdited() {
    editSequence.current++;
    draftOpenRequest.current++;
    setDirty(true);
    setReview(undefined);
    setDraftOpening(undefined);
    setVerificationBase(undefined);
    invalidateCollection();
  }
  useEffect(() => {
    editorVisit.current++;
    editSequence.current++;
    draftOpenRequest.current++;
    setId(""); setRevision(undefined); setVerificationBase(undefined);
    setTitle("登录后首页"); setSource(initialSource); setTab("source");
    setEntries(""); invalidateCollection(); setReview(undefined);
    setProject(""); setCollectionProject("");
    setMockSource("{}"); setExplanation("");
    setSavedDraft(undefined); setDirty(true); setDraftOpening(undefined); setConflict(undefined);
    return () => { editorVisit.current++; collectionRequest.current++; draftOpenRequest.current++; };
  }, [workspace]);
  function loadDraft(draft: Draft) {
    if (draft.workspaceId !== workspace) {
      setDraftOpening({ reference: draft, workspaceId: draft.workspaceId, message: "草稿所属工作区与当前工作区不一致，未载入内容。" });
      return;
    }
    editorVisit.current++;
    editSequence.current++;
    draftOpenRequest.current++;
    setId(draft.caseId);
    setRevision(draft.revision);
    setVerificationBase(undefined);
    setMockSource(JSON.stringify(draft.mockScopes ?? {}, null, 2));
    setExplanation(draft.publicExplanation ?? "");
    setTitle(draft.title);
    setSource(draft.source);
    setEntries("");
    setTab("source");
    setSavedDraft(draft); setDirty(false); setReview(undefined); setDraftOpening(undefined); setConflict(undefined);
    invalidateCollection();
  }
  async function openDraftReference(reference: CaseDraftBase, expectedWorkspace = workspace) {
    const request = ++draftOpenRequest.current, visit = editorVisit.current;
    const edit = editSequence.current;
    const current = () => request === draftOpenRequest.current && visit === editorVisit.current && edit === editSequence.current &&
      editorContext.current.workspace === expectedWorkspace && editorContext.current.online;
    if (expectedWorkspace !== workspace) {
      setDraftOpening({ reference, workspaceId: expectedWorkspace, message: "来源工作区与当前工作区不一致，未打开草稿。" });
      return;
    }
    if (!online) {
      setDraftOpening({ reference, workspaceId: expectedWorkspace, message: "执行引擎连接尚未就绪，无法核对当前草稿；未载入缓存或其他同名用例。" });
      return;
    }
    setDraftOpening({ reference, workspaceId: expectedWorkspace, message: "正在核对草稿的当前版本…" });
    try {
      const draft = await readDraftReference(workspace, reference);
      if (!current()) return;
      if (!draft) setDraftOpening({ reference, workspaceId: expectedWorkspace, message: "来源草稿已不存在或当前工作区不可读取；未打开其他用例。" });
      else if (draft.revision !== reference.revision)
        setDraftOpening({ reference, workspaceId: expectedWorkspace, current: draft, message: `来源记录为 r${reference.revision}，当前草稿已是 r${draft.revision}。原版本内容不会冒充当前草稿。` });
      else loadDraft(draft);
    } catch (error) {
      if (current()) setDraftOpening({ reference, workspaceId: expectedWorkspace, message: error instanceof Error ? error.message : "来源草稿读取失败。" });
    }
  }
  useEffect(() => {
    if (openRequest) void openDraftReference(openRequest, openRequest.workspaceId);
  }, [openRequest, workspace]);
  async function readConflict(expectedRevision: number) {
    const visit = editorVisit.current;
    setConflict({ expectedRevision, loading: true });
    try {
      const current = await readDraftReference(workspace, { caseId: id, revision: expectedRevision });
      if (visit !== editorVisit.current) return;
      setConflict({ expectedRevision, loading: false, current,
        ...(!current ? { error: "当前草稿已不存在；本地编辑仍保留。" } : {}) });
    } catch (error) {
      if (visit === editorVisit.current) setConflict({ expectedRevision, loading: false,
        error: error instanceof Error ? error.message : "当前版本读取失败；本地编辑未改变。" });
    }
  }
  async function saveCurrent() {
    if (savePending.current) throw new Error("草稿正在保存，请等待本次回执。");
    if (conflict) throw new Error("请先核对草稿冲突并选择后续编辑版本。");
    const visit = editorVisit.current, edit = editSequence.current;
    if (!dirty) {
      if (!savedDraft || savedDraft.workspaceId !== workspace || editorContext.current.workspace !== workspace ||
          savedDraft.caseId !== id || savedDraft.revision !== revision || !Number.isSafeInteger(revision) || revision! < 1)
        throw new Error("已保存草稿的身份或版本与编辑器不一致，请重新读取草稿后审阅。");
      // An unchanged draft already names the persisted revision to review.
      return { saved: savedDraft, current: true };
    }
    savePending.current = true; setSaving(true);
    try {
      const saved = await call("case.save", workspace, caseSaveParams({ caseId: id, revision, title,
        source, sourceKind: "typescript" }, {mockScopes: parseMockScopes(mockSource)}));
      if (saved.workspaceId !== workspace || !saved.caseId || (id && saved.caseId !== id) ||
          !Number.isSafeInteger(saved.revision) || saved.revision <= (revision ?? 0))
        throw new Error("保存回执的草稿身份或版本不一致，请重新核对服务端草稿；未覆盖本地编辑。");
      if (visit !== editorVisit.current) return { saved, current: false };
      setId(saved.caseId); setRevision(saved.revision); setSavedDraft(saved);
      if (edit !== editSequence.current) return { saved, current: false };
      setDirty(false);
      setConflict(undefined);
      setTitle(saved.title); setSource(saved.source);
      setMockSource(JSON.stringify(saved.mockScopes ?? {}, null, 2));
      setExplanation(saved.publicExplanation ?? "");
      return { saved, current: true };
    } catch (error) {
      if (error instanceof StudioError && error.code === "REVISION_CONFLICT" && visit === editorVisit.current)
        await readConflict(revision!);
      throw error;
    } finally {
      savePending.current = false;
      setSaving(false);
    }
  }
  async function reviewCurrent(action: "trial" | "freeze" | "qualify") {
    if (preparationPending.current) return;
    preparationPending.current = true; setPreparingReview(true); setReview(undefined);
    const visit = editorVisit.current, edit = editSequence.current;
    const current = () => visit === editorVisit.current && edit === editSequence.current &&
      editorContext.current.workspace === workspace && editorContext.current.online;
    try {
      const result = await saveCurrent();
      if (!result.current || !current())
        throw new Error("编辑器已有后续修改或已切换用例／项目，请重新核对保存版本并审阅。");
      if (action === "freeze") {
        setReview({ action, draft: result.saved, visit, edit, project });
        return;
      }
      const definition = await call("case.prepareDraft", workspace, {
        caseId: result.saved.caseId, expectedRevision: result.saved.revision,
        kind: action === "qualify" ? "qualification" : "draft", ...(project ? { project } : {}),
      });
      if (!current()) throw new Error("草稿定义已准备，但编辑器或项目已改变；原准备不能用于当前编辑，请重新保存并准备。");
      if (!definition || definition.workspaceId !== workspace || !definition.definitionHash || !Array.isArray(definition.manifest))
        throw new Error("草稿执行定义的工作区或不可变身份不一致，未进入执行准备。");
      setReview({ action, draft: result.saved, visit, edit, project, definition, apps: preparedDraftApps(definition) });
    } finally {
      preparationPending.current = false; setPreparingReview(false);
    }
  }
  function reviewIsCurrent(selected: CaseReview) {
    return selected.visit === editorVisit.current && selected.edit === editSequence.current && !dirty &&
      editorContext.current.workspace === workspace && editorContext.current.online && selected.project === project &&
      selected.draft.workspaceId === workspace && selected.draft.caseId === id && selected.draft.revision === revision;
  }
  const sourceReady = tab === "source";

  return (
    <div className="editor-layout">
      <section className="panel case-list">
        <h2>用例</h2>
        <BaselineAssets workspace={workspace} online={online} />
        <CoverageAssets workspace={workspace} workspaceRoot={workspaceRoot} online={online} openReport={openReport} />
        <label>vilox.config.ts 项目名（可选，精确名称）
          <input aria-label="Vilox 项目名" value={project} disabled={!online || submittingReview} placeholder="例如 android-debug；未配置 projects 时可留空"
            onChange={event => {
              setProject(event.target.value); editSequence.current++; setReview(undefined);
              collectionRequest.current++; setCollecting(false);
            }}/>
        </label>
        <p className="muted">仅作用于当前工作区的源码收集和草稿执行；不写入草稿，不选择默认项目。已收集或冻结的身份不会被此输入覆盖。</p>
        <button
          className="subtle"
          disabled={!online}
          onClick={() => {
            editorVisit.current++;
            editSequence.current++;
            draftOpenRequest.current++;
            setId("");
            setRevision(undefined);
            setVerificationBase(undefined);
            setMockSource("{}");
            setExplanation("");
            setTitle("新用例");
            setSource(initialSource);
            setTab("source");
            setEntries("");
            setSavedDraft(undefined); setDirty(true); setReview(undefined); setDraftOpening(undefined); setConflict(undefined);
            invalidateCollection();
          }}
        >
          ＋ 新草稿
        </button>
        {drafts.map((d) => (
          <button
            className={id === d.caseId ? "selected" : ""}
            key={d.caseId}
            onClick={() => loadDraft(d)}
          >
            <span className="case-name" title={d.title}>{d.title}</span>
            <small>草稿</small>
          </button>
        ))}
        <h3>已冻结版本</h3>
        {versions.map((v) => (
          <div className="version-row" key={v.caseId + v.version}>
            {v.title}
            <span>v{v.version}</span>
          </div>
        ))}
      </section>
      <section className="panel editor">
        {submission.pending && <div role="status" className="notice notice-block">
          <p>原运行提交尚未确认；只能读取原请求，不能再次启动运行。切换草稿不会清除此记录。</p>
          <p><code>{submission.pending.workspaceId} · {submission.pending.method} · {submission.pending.requestId}</code></p>
          <button type="button" disabled={!online || submission.busy} onClick={() => void submission.readback()}>读回原运行提交</button>
        </div>}
        {submission.error && <p role="alert">{submission.error}</p>}
        {preparingReview && <p role="status">正在保存并准备本次精确草稿版本，请等待准备回执。</p>}
        {conflict && <section className="notice notice-block" aria-label="草稿编辑冲突" role="alert">
          <h3>草稿已被其他入口修改</h3>
          <p>本地编辑基于 r{conflict.expectedRevision}，未覆盖当前草稿。本地标题、源码和 Mock 编辑均保留。</p>
          {conflict.loading && <p role="status">正在读取当前版本进行对比…</p>}
          {conflict.error && <p>{conflict.error}</p>}
          {conflict.current && <>
            <p>当前已保存 r{conflict.current.revision} · <code>{conflict.current.caseId}</code></p>
            <table aria-label="本地与当前标题对比"><thead><tr><th>字段</th><th>本地未保存</th><th>当前 r{conflict.current.revision}</th></tr></thead>
              <tbody><tr><th>标题{title === conflict.current.title ? "（相同）" : "（不同）"}</th><td>{title}</td><td>{conflict.current.title}</td></tr></tbody></table>
            {source === conflict.current.source ? <p>TypeScript 源码相同。</p> : <details><summary>TypeScript 源码不同：查看两份完整内容</summary>
              <h4>本地未保存源码</h4><pre>{source}</pre><h4>当前 r{conflict.current.revision} 源码</h4><pre>{conflict.current.source}</pre>
            </details>}
            {mockSource === JSON.stringify(conflict.current.mockScopes ?? {}, null, 2) ? <p>Mock scopes 相同。</p> : <details><summary>Mock scopes 文本不同：查看两份完整内容</summary>
              <h4>本地未保存 Mock scopes</h4><pre>{mockSource}</pre><h4>当前 r{conflict.current.revision} Mock scopes</h4><pre>{JSON.stringify(conflict.current.mockScopes ?? {}, null, 2)}</pre>
            </details>}
            <button type="button" disabled={!online || saving || conflict.loading} onClick={() => {
              setRevision(conflict.current!.revision); setSavedDraft(conflict.current); setConflict(undefined); markEdited();
            }}>已核对差异，保留本地内容继续编辑（基于 r{conflict.current.revision}）</button>
            <button type="button" disabled={!online || saving || conflict.loading} onClick={() => loadDraft(conflict.current!)}>放弃本地编辑，打开当前 r{conflict.current.revision}</button>
          </>}
          <button type="button" disabled={!online || saving || conflict.loading} onClick={() => void readConflict(conflict.expectedRevision)}>重新读取当前版本</button>
        </section>}
        {draftOpening && <div className="notice notice-block" role="status">
          <p>打开来源草稿 <code>{draftOpening.reference.caseId}</code> · 原 r{draftOpening.reference.revision}</p>
          <p>{draftOpening.message}</p>
          {draftOpening.current && <button disabled={!online} onClick={() => void openDraftReference({ caseId: draftOpening.current!.caseId, revision: draftOpening.current!.revision })}>
            明确打开当前 r{draftOpening.current.revision}
          </button>}
          <button disabled={!online || draftOpening.workspaceId !== workspace} onClick={() => void openDraftReference(draftOpening.reference, draftOpening.workspaceId)}>重新核对来源草稿</button>
          <button onClick={() => { draftOpenRequest.current++; setDraftOpening(undefined); }}>关闭提示</button>
        </div>}
        <div className="editor-header">
          <input
            aria-label="用例标题"
            value={title}
            onChange={(e) => { setTitle(e.target.value); markEdited(); }}
            disabled={!online}
          />
          <span className="draft-label">草稿{dirty ? " · 未保存" : ` · r${revision}`}</span>
        </div>
        {savedDraft?.workspaceId === workspace && savedDraft.caseId === id && savedDraft.revision === revision && savedDraft.goal && <section aria-label="原始需求目标">
          <h3>原始需求目标</h3>
          <pre>{savedDraft.goal}</pre>
          <p className="muted">已保存草稿 r{savedDraft.revision} 的只读需求溯源；标题和源码编辑不会改写此处原文。</p>
        </section>}
        <CaseIterationDiff draft={savedDraft} dirty={dirty} />
        {savedDraft?.explorationOrigin && <section aria-label="探索来源">
          <p>此用例由探索生成 · 原始 r{savedDraft.explorationOrigin.recordedRevision} · 当前已保存 r{savedDraft.revision}</p>
          <p>来源设备 <code>{savedDraft.explorationOrigin.deviceId}</code> · 尝试 <code>{savedDraft.explorationOrigin.attemptId}</code></p>
          <p className="muted">探索只记录当时的操作路径；后续编辑未因此获得验证通过证明。</p>
          <button onClick={() => openReport(savedDraft.explorationOrigin!.runId)}>查看来源探索报告</button>
        </section>}
        <div className="tabs">
          <button aria-selected={tab === "source"} onClick={() => setTab("source")}>
            TypeScript 草稿
          </button>
          <button aria-selected={tab === "code"} onClick={() => setTab("code")}>
            项目文件
          </button>
        </div>
        {tab === "source" ? (
          <textarea
            className="code-editor"
            aria-label="TypeScript 源码"
            spellCheck={false}
            value={source}
            onChange={(e) => {
              setSource(e.target.value);
                markEdited();
            }}
            disabled={!online}
          />
        ) : (
          <>
            <p className="muted">
              TS 作者文件保存在你的项目中。收集会冻结模块图、数据与
              runtime。文件收集与当前草稿源码分别冻结。
            </p>
            <WorkspaceFiles workspace={workspace} online={online} addEntry={path => { setEntries(current => Array.from(new Set([...current.split("\n").filter(Boolean), path])).join("\n")); markEdited(); }}
              loadDraft={file => {
                editorVisit.current++; markEdited(); setId(""); setRevision(undefined); setSavedDraft(undefined);
                setTitle(file.path.split("/").at(-1) ?? file.path); setSource(file.source); setMockSource("{}"); setExplanation(""); setEntries(""); setTab("source");
              }} />
            <form
              onSubmit={(e) => {
                e.preventDefault();
                const entryPoints = entries
                  .split("\n")
                  .map((s) => s.trim())
                  .filter(Boolean);
                const visit = editorVisit.current;
                const request = ++collectionRequest.current;
                setCollecting(true);
                setCollection("");
                setMatrix([]);
                void perform(async () => {
                  try {
                    const def = await call("case.collect", workspace, {
                      entryPoints,
                      config: {},
                      ...(project ? { project } : {}),
                    });
                    if (visit === editorVisit.current && request === collectionRequest.current) {
                      setCollection(def.definitionHash);
                      setCollectionProject(project);
                      setMatrix(def.manifest);

                    }
                  } finally {
                    if (visit === editorVisit.current && request === collectionRequest.current)
                      setCollecting(false);
                  }
                }, "源码与数据快照已收集；尚未冻结。");
              }}
            >
              <label>
                作者文件（相对项目路径，每行一个）
                <textarea
                  name="entries"
                  placeholder="tests/home.vilox.ts"
                  value={entries}
                  onChange={(event) => {
                    setEntries(event.target.value);
                    markEdited();
                  }}
                  required
                />
              </label>
              <PathPicker mode="author" root={workspaceRoot} scope={workspace} enabled={online} onPick={(paths) => {
                setEntries((current) => appendPickedPaths(current, paths));
                markEdited();
              }}>选择作者文件</PathPicker>
              <p className="muted">文件须已在 Engine 工作区内；选择只填写入口路径，不会自动收集或执行。</p>
              <button disabled={!online || collecting}>{collecting ? "正在收集 TypeScript 用例…" : "收集 TypeScript 用例"}</button>
            </form>
            {collection && <><code className="hash">{collection}</code><p>本次收集请求项目：<code>{collectionProject || "未指定"}</code>。冻结只使用此收集身份。</p><button disabled={!online || collecting} onClick={() => void perform(async () => {
              await call("case.freeze", workspace, { collectionId: collection });
            }, "已冻结收集时的项目源码与数据；当前草稿保持原内容。")}>冻结此项目收集</button></>}
            {matrix.length > 0 && (
              <div className="matrix-preview">
                <h3>收集矩阵 · {matrix.length} 个用例/数据行 × 所选设备</h3>
                <table>
                  <thead>
                    <tr>
                      <th>用例</th>
                      <th>冻结的数据行</th>
                    </tr>
                  </thead>
                  <tbody>
                    {matrix.map((test) => (
                      <tr key={test.testId}>
                        <td>{test.title}</td>
                        <td>
                          <code>{JSON.stringify(test.row ?? {})}</code>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </>
        )}
        {sourceReady && (
          <details>
            <summary>草稿 Mock scopes</summary>
            <p className="muted">
              规则是待验证提案。请核对接口、响应和 TypeScript 的 network.scope /
              network.rule 检查；保存不会应用到手工抓包会话。使用 {"{}"}{" "}
              明确清空。
            </p>
            {explanation && <p>{explanation}</p>}
            <textarea
              className="code-editor"
              aria-label="草稿 Mock scopes JSON"
              spellCheck={false}
              value={mockSource}
              onChange={(event) => {
                setMockSource(event.target.value);
                markEdited();
              }}
              disabled={!online}
            />
          </details>
        )}
        <div className="editor-footer">
          <button
            disabled={!online || saving || preparingReview || submission.blocked || !!conflict || !sourceReady || !id}
            onClick={() => void perform(() => reviewCurrent("trial"))}
          >
            在设备上试跑草稿
          </button>
          <button disabled={!online || saving || preparingReview || submission.blocked || !!conflict || !sourceReady || !id} onClick={() => void perform(() => reviewCurrent("qualify"))}>
            验证无需模型复跑
          </button>
          <button
            disabled={!online || saving || !!conflict || !sourceReady}
            onClick={() =>
              void perform(async () => {
                await saveCurrent();
              }, "草稿已保存。")
            }
          >
            保存草稿
          </button>
          {id && sourceReady && (
            <button
              disabled={!online || saving || !!conflict || !sourceReady}
              onClick={() =>
                void perform(async () => {
                  const { saved, current } = await saveCurrent();
                  if (!current) throw new Error("已保存版本与当前编辑不同，请重新保存后导出。");
                  const archive = await call("case.exportTS", workspace, { caseId: saved.caseId, expectedRevision: saved.revision });
                  await downloadCaseArchive(archive);
                }, "TypeScript 与 Mock 导出包已生成并开始下载。")
              }
            >
              导出 TypeScript 与 Mock
            </button>
          )}
          <button
            className="primary"
            disabled={!online || saving || preparingReview || collecting || !!conflict || !sourceReady}
            onClick={() => void perform(() => reviewCurrent("freeze"))}
          >
            冻结为新版本
          </button>
          <button disabled={!online || saving || !!conflict || !id || !sourceReady}
            title="先保存当前编辑，再以该精确版本继续生成待审草稿。"
            onClick={() => void perform(async () => {
              const { saved, current } = await saveCurrent();
              if (!current) throw new Error("该版本已保存，但编辑器已有后续修改或已切换用例；请重新保存后继续需求。");
              setVerificationBase({ caseId: saved.caseId, revision: saved.revision });
            }, "已选定本用例的精确草稿版本，请填写新增需求或修改目标。")}>基于此用例新增需求／修改</button>
        </div>
      </section>
      {review && (
        <Modal title={review.action === "trial" ? "审阅并试跑已保存版本" : review.action === "qualify" ? "审阅无需模型复跑验证" : "审阅并冻结已保存版本"} close={() => setReview(undefined)}>
          <CaseIterationDiff draft={review.draft} />
          <p>本次只{review.action === "trial" ? "试跑" : review.action === "qualify" ? "验证无需模型复跑" : "冻结"} <code>{review.draft.caseId}</code> · r{review.draft.revision}。修改编辑内容后须重新保存、审阅。</p>
          <p>本次源码项目：<code>{review.project || "未指定（由 Engine 校验配置）"}</code></p>
          <details><summary>审阅本次保存的源码与 Mock</summary><pre>{review.draft.source}</pre><pre>{json(review.draft.mockScopes)}</pre></details>
          <p className="muted">{review.action === "trial" ? "仍走同一输入准入、网络冲突和证据管线。" : review.action === "qualify" ? "每台设备执行两次完整新尝试，禁止模型调用；资格以报告为准，不自动修复、冻结或接受基线。源码依赖不透明或缺少前后置条件的用例不能授予资格。" : "冻结不会自动执行，也不代表设备验证通过。"}</p>
          {review.action === "freeze" ? <form onSubmit={event => {
            event.preventDefault();
            const selected = review;
            if (reviewPending.current) return;
            reviewPending.current = true; setSubmittingReview(true);
            void perform(async () => {
              try {
                if (!reviewIsCurrent(selected)) throw new Error("审阅后内容或项目已变化，请重新保存并查看差异。");
                await call("case.freeze", workspace, {
                  caseId: selected.draft.caseId, expectedRevision: selected.draft.revision,
                  ...(selected.project ? { project: selected.project } : {}),
                });
                if (selected.visit === editorVisit.current) setReview(undefined);
              } finally {
                reviewPending.current = false; setSubmittingReview(false);
              }
            }, "已冻结该版本；历史结果不会改变。");
          }}>
            <button className="primary" disabled={!online || submittingReview}>冻结 r{review.draft.revision}</button>
          </form> : <DraftRunPreparation key={JSON.stringify([workspace, review.draft.caseId, review.draft.revision, review.action, review.definition.definitionHash])}
            workspace={workspace} definition={review.definition} apps={review.apps} devices={devices} sessions={sessions}
            online={online} perform={perform} blocked={submission.blocked} action={review.action} revision={review.draft.revision}
            submit={(deviceIds, networkSessions) => {
              const selected = review;
              if (!reviewIsCurrent(selected)) {
                void perform(async () => { throw new Error("审阅后内容或项目已变化；原网络准备不能提交，请重新保存并准备。"); });
                return;
              }
              void submission.submit(selected.action === "qualify" ? "case.qualify" : "case.tryDraft", {
                caseId: selected.draft.caseId, expectedRevision: selected.draft.revision,
                definitionHash: selected.definition.definitionHash, ...(selected.project ? { project: selected.project } : {}),
                deviceIds, networkSessions,
              });
            }} />}

        </Modal>
      )}
      <aside className="panel inspector">
        <h2>检查项与准入</h2>
        <details>
          <summary>快速生成草稿（仅目标）</summary>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              const goal = String(new FormData(event.currentTarget).get("goal") ?? "");
              const visit = editorVisit.current, edit = editSequence.current;
              void perform(async () => {
                const draft = await call("case.planDraft", workspace, {
                  goal,
                });
                if (visit !== editorVisit.current || edit !== editSequence.current)
                  throw new Error("新草稿已生成，但编辑器已有后续修改或已切换用例；请从用例列表明确打开，当前输入已保留。");
                loadDraft(draft);
              }, "模型只生成草稿；请复核步骤与检查项后再冻结。");
            }}
          >
            <label>
              测试目标
              <textarea name="goal" required />
            </label>
            <button disabled={!online}>生成待复核草稿</button>
            <p className="muted">有给定 Mock、操作路径或明确需求/协议依据时，使用下方智能验证提交完整上下文。</p>
          </form>
        </details>
        <Verification sessions={sessions} workspace={workspace} workspaceRoot={workspaceRoot} devices={devices} online={online} asOf={asOf}
          project={project}
          baseCase={verificationBase} clearBase={() => setVerificationBase(undefined)}
          mockSource={mockSource} perform={perform} loadDraft={(draft) => void openDraftReference(draft, draft.workspaceId)} openRun={openRun} openReport={openReport} />
        <p>
          检查项在 <code>requires</code> 中声明来源，冻结后不可修改。
        </p>
        <ul className="plain-list">
          <li>✓ UI / 网络 / 视觉 / 后端分别保留证据</li>
          <li>◐ 纯值与模型复核不能独立形成业务通过</li>
          <li>○ 录制、探索只生成草稿</li>
          <li>! 重试需要输入已结算、清理闭合和 reset 回执</li>
        </ul>
        <p className="muted">
          零检查项的结果为“未决 · 未验证”。iOS 不支持 app-data
          reset，需要事先声明替代。
        </p>
      </aside>
    </div>
  );
}
