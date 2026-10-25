import { useEffect, useRef, useState } from "react";
import { call } from "../bridge";
import { Verification } from "./Verification";
import { CaseIterationDiff } from "./CaseIterationDiff";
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
  Flow,
  EvidenceItem,
  CaseDraftBase,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  DeviceChoices,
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
export function parseInputs(source: string): Record<string, string> {
  const value: unknown = JSON.parse(source);
  if (!value || typeof value !== "object" || Array.isArray(value) ||
      Object.values(value).some((item) => typeof item !== "string"))
    throw new Error("Flow 输入参数必须是 JSON 字符串 map；空字符串有效，使用 {} 明确清空。");
  return value as Record<string, string>;
}
export function flowDraftValues(inputsSource: string, mockSource: string) {
  return { inputs: parseInputs(inputsSource), mockScopes: parseMockScopes(mockSource) };
}
type CaseArchive = { archiveBase64: string; fileName: string; contentType: "application/zip" };
type CaseInvoke = <T>(method: string, workspace: string, params: Record<string, unknown>) => Promise<T>;
export type CaseDraftOpenRequest = CaseDraftBase & { workspaceId: string; request: number };
export async function readDraftReference(workspace: string, reference: CaseDraftBase, invoke: CaseInvoke = call): Promise<Draft | undefined> {
  if (!reference.caseId || !Number.isSafeInteger(reference.revision) || reference.revision < 1)
    throw new Error("来源草稿缺少精确身份与版本。");
  let draft: Draft;
  try { draft = await invoke<Draft>("case.get", workspace, { caseId: reference.caseId }); }
  catch (error) { if (error && typeof error === "object" && "code" in error && error.code === "NOT_FOUND") return undefined; throw error; }
  if (!draft || draft.caseId !== reference.caseId || draft.workspaceId !== workspace || !Number.isSafeInteger(draft.revision) || draft.revision < 1)
    throw new Error("草稿身份与当前工作区不一致，未载入任何用例。");
  return draft;
}
export function caseSaveParams(edited: { caseId: string; revision?: number; title: string; source: string; sourceKind: "flow" | "typescript" }, values: Record<string, unknown> = {}) {
  const { caseId, revision, ...content } = edited;
  if (caseId && (!Number.isSafeInteger(revision) || revision! < 1)) throw new Error("请重新读取当前草稿版本；无法覆盖未知版本。");
  return { ...content, ...values, ...(caseId ? { caseId, expectedRevision: revision } : {}) };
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
export function FlowInputsEditor({ source, online, change }: { source: string; online: boolean; change: (source: string) => void }) {
  return <details>
    <summary>Flow 输入参数</summary>
    <p className="muted">按 Flow 声明的参数名填写字符串 map；空字符串会原样保留，使用 {"{}"} 明确清空。</p>
    <textarea className="code-editor" aria-label="Flow 输入参数 JSON" spellCheck={false} value={source}
      onChange={(event) => change(event.target.value)} disabled={!online} />
  </details>;
}
const initialFlow =
  'case: 登录后首页\nrequires:\n  首页姓名: ui\nsteps:\n  - launch\n  - check:\n      id: 首页姓名\n      ui: {id: greeting, text: {equals: "你好，林同学"}}\n';
export function CaseEditor({
  workspace,
  workspaceRoot = "",
  devices,
  drafts,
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
  const draftOpenRequest = useRef(0);
  const editorContext = useRef({ workspace, online });
  editorContext.current = { workspace, online };
  const reviewPending = useRef(false);
  const [submittingReview, setSubmittingReview] = useState(false);
  const [title, setTitle] = useState("登录后首页");
  const [source, setSource] = useState(initialFlow);
  const [kind, setKind] = useState<"flow" | "typescript">("flow");
  const [tab, setTab] = useState("flow");
  const [collection, setCollection] = useState("");
  const [collecting, setCollecting] = useState(false);
  const collectionRequest = useRef(0);
  const [entries, setEntries] = useState("");
  const [matrix, setMatrix] = useState<
    Array<{ testId: string; title: string; row?: Record<string, string> }>
  >([]);
  const [review, setReview] = useState<{ action: "trial" | "freeze" | "qualify"; draft: Draft; visit: number; edit: number; collectionId?: string }>();
  const [mockSource, setMockSource] = useState("{}");
  const [inputsSource, setInputsSource] = useState("{}");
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
    setTitle("登录后首页"); setSource(initialFlow); setKind("flow"); setTab("flow");
    setEntries(""); invalidateCollection(); setReview(undefined);
    setMockSource("{}"); setInputsSource("{}"); setExplanation("");
    setSavedDraft(undefined); setDirty(true); setDraftOpening(undefined);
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
    setInputsSource(JSON.stringify(draft.inputs ?? {}, null, 2));
    setExplanation(draft.publicExplanation ?? "");
    setTitle(draft.title);
    setSource(draft.source);
    setEntries(draft.sourceKind === "typescript" ? draft.source : "");
    setKind(draft.sourceKind);
    setTab(draft.sourceKind === "flow" ? "flow" : "code");
    setSavedDraft(draft); setDirty(false); setReview(undefined); setDraftOpening(undefined);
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
      setDraftOpening({ reference, workspaceId: expectedWorkspace, message: "执行引擎离线，无法核对当前草稿；未载入缓存或其他同名用例。" });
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
  async function saveCurrent() {
    if (savePending.current) throw new Error("草稿正在保存，请等待本次回执。");
    const visit = editorVisit.current, edit = editSequence.current;
    savePending.current = true; setSaving(true);
    try {
      const saved = await call<Draft>("case.save", workspace, caseSaveParams({ caseId: id, revision, title,
        source: kind === "flow" ? source : entries, sourceKind: kind }, kind === "flow" ? flowDraftValues(inputsSource, mockSource) : {}));
      if (saved.workspaceId !== workspace || !saved.caseId || (id && saved.caseId !== id) ||
          !Number.isSafeInteger(saved.revision) || saved.revision <= (revision ?? 0))
        throw new Error("保存回执的草稿身份或版本不一致，请重新核对服务端草稿；未覆盖本地编辑。");
      if (visit !== editorVisit.current) return { saved, current: false };
      setId(saved.caseId); setRevision(saved.revision); setSavedDraft(saved);
      if (edit !== editSequence.current) return { saved, current: false };
      setDirty(false);
      setTitle(saved.title); setSource(saved.source); setKind(saved.sourceKind);
      setEntries(saved.sourceKind === "typescript" ? saved.source : "");
      setInputsSource(JSON.stringify(saved.inputs ?? {}, null, 2));
      setMockSource(JSON.stringify(saved.mockScopes ?? {}, null, 2));
      setExplanation(saved.publicExplanation ?? "");
      return { saved, current: true };
    } finally {
      savePending.current = false;
      setSaving(false);
    }
  }
  async function reviewCurrent(action: "trial" | "freeze" | "qualify") {
    const result = await saveCurrent();
    if (!result.current) throw new Error("该版本已保存，但编辑器已有后续修改或已切换用例；请重新保存并审阅。");
    setReview({ action, draft: result.saved, visit: editorVisit.current, edit: editSequence.current,
      ...(kind === "typescript" ? { collectionId: collection } : {}) });
  }
  const flowReady = tab === "flow" && kind === "flow";
  const typescriptReady = tab === "code" && kind === "typescript" && !!collection;
  return (
    <div className="editor-layout">
      <section className="panel case-list">
        <h2>用例</h2>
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
            setInputsSource("{}");
            setExplanation("");
            setTitle("新用例");
            setSource(initialFlow);
            setKind("flow");
            setTab("flow");
            setEntries("");
            setSavedDraft(undefined); setDirty(true); setReview(undefined); setDraftOpening(undefined);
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
        <CaseIterationDiff draft={savedDraft} dirty={dirty} />
        {savedDraft?.explorationOrigin && <section aria-label="探索来源">
          <p>此用例由探索生成 · 原始 r{savedDraft.explorationOrigin.recordedRevision} · 当前已保存 r{savedDraft.revision}</p>
          <p>来源设备 <code>{savedDraft.explorationOrigin.deviceId}</code> · 尝试 <code>{savedDraft.explorationOrigin.attemptId}</code></p>
          <p className="muted">探索只记录当时的操作路径；后续编辑未因此获得验证通过证明。</p>
          <button onClick={() => openReport(savedDraft.explorationOrigin!.runId)}>查看来源探索报告</button>
        </section>}
        <div className="tabs">
          <button aria-selected={tab === "flow"} onClick={() => setTab("flow")}>
            Flow
          </button>
          <button aria-selected={tab === "code"} onClick={() => setTab("code")}>
            代码
          </button>
        </div>
        {tab === "flow" ? (
          <textarea
            className="code-editor"
            aria-label="Flow 源码"
            spellCheck={false}
            value={source}
            onChange={(e) => {
              setSource(e.target.value);
              setKind("flow");
              markEdited();
            }}
            disabled={!online}
          />
        ) : (
          <>
            <p className="muted">
              TS 作者文件保存在你的项目中。收集会冻结模块图、数据与
              runtime；任意 TS 不承诺反向转为 Flow。
            </p>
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
                    const def = await call<{
                      definitionHash: string;
                      manifest: Array<{
                        testId: string;
                        title: string;
                        row?: Record<string, string>;
                      }>;
                    }>("case.collect", workspace, {
                      entryPoints,
                      config: {},
                    });
                    if (visit === editorVisit.current && request === collectionRequest.current) {
                      setCollection(def.definitionHash);
                      setMatrix(def.manifest);
                      if (kind !== "typescript") {
                        editSequence.current++; setDirty(true); setReview(undefined); setVerificationBase(undefined);
                      }
                      setKind("typescript");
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
            {collection && <code className="hash">{collection}</code>}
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
        {flowReady && <FlowInputsEditor source={inputsSource} online={online} change={(value) => {
          setInputsSource(value); markEdited();
        }} />}
        {flowReady && (
          <details>
            <summary>草稿 Mock scopes</summary>
            <p className="muted">
              规则是待验证提案。请核对接口、响应和 Flow 的 network.scope /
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
            disabled={!online || saving || !flowReady || !id}
            onClick={() => void perform(() => reviewCurrent("trial"))}
          >
            在设备上试跑草稿
          </button>
          <button disabled={!online || saving || dirty || !flowReady || !id} onClick={() => void perform(() => reviewCurrent("qualify"))}>
            验证无需模型复跑
          </button>
          <button
            disabled={!online || saving || !flowReady}
            onClick={() =>
              void perform(async () => {
                await saveCurrent();
              }, "草稿已保存。")
            }
          >
            保存草稿
          </button>
          {kind === "flow" && id && (
            <button
              disabled={!online || saving || !flowReady}
              onClick={() =>
                void perform(async () => {
                  const { saved, current } = await saveCurrent();
                  if (!current) throw new Error("已保存版本与当前编辑不同，请重新保存后导出。");
                  const archive = await call<CaseArchive>("case.exportTS", workspace, { caseId: saved.caseId, expectedRevision: saved.revision });
                  await downloadCaseArchive(archive);
                }, "TypeScript 与 Mock 导出包已生成并开始下载。")
              }
            >
              导出 TypeScript 与 Mock
            </button>
          )}
          <button
            className="primary"
            disabled={!online || saving || collecting || ((!flowReady || !id) && !typescriptReady)}
            onClick={() => void perform(() => reviewCurrent("freeze"))}
          >
            冻结为新版本
          </button>
          <button disabled={!online || saving || !id || !flowReady}
            title={kind !== "flow" ? "TypeScript 底稿由作者源码迭代，不自动转换为 Flow。" : "先保存当前编辑，再以该精确版本继续生成待审草稿。"}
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
          <form
            onSubmit={(event) => {
              event.preventDefault();
              const form = new FormData(event.currentTarget);
              const visit = editorVisit.current;
              const selected = review;
              if (reviewPending.current) return;
              reviewPending.current = true; setSubmittingReview(true);
              void perform(async () => {
                try {
                  if (visit !== selected.visit || editSequence.current !== selected.edit || dirty)
                    throw new Error("审阅后内容已变化，请重新保存并查看差异。");
                  const params = { caseId: selected.draft.caseId, expectedRevision: selected.draft.revision };
                  if (selected.action === "freeze") {
                    await call("case.freeze", workspace, { ...params, ...(selected.collectionId ? { collectionId: selected.collectionId } : {}) });
                    if (visit === editorVisit.current) setReview(undefined);
                    return;
                  }
                  const run = await call<Run>(selected.action === "qualify" ? "case.qualify" : "case.tryDraft", workspace, { ...params, deviceIds: form.getAll("devices") });
                  if (visit === editorVisit.current) {
                    setReview(undefined);
                    openRun(run);
                  }
                } finally {
                  reviewPending.current = false; setSubmittingReview(false);
                }
              }, selected.action === "trial" ? "已提交该版本的草稿试验。" : "已冻结该版本；历史结果不会改变。");
            }}
          >
            {review.action !== "freeze" && <DeviceChoices devices={devices} />}
            <p className="muted">
              {review.action === "trial" ? "仍走同一输入准入、网络冲突和证据管线。" : review.action === "qualify" ? "每台设备执行两次完整新尝试，禁止模型调用；不自动修复或接受基线。源码依赖不透明或缺少前后置条件的用例不能授予资格。" : "冻结不会自动执行，也不代表设备验证通过。"}
            </p>
            <button className="primary" disabled={!online || submittingReview}>
              {review.action === "trial" ? `试跑 r${review.draft.revision}（所选设备）` : review.action === "qualify" ? `验证 r${review.draft.revision}（所选设备）` : `冻结 r${review.draft.revision}`}
            </button>
          </form>
        </Modal>
      )}
      <aside className="panel inspector">
        <h2>检查项与准入</h2>
        <details>
          <summary>快速生成草稿（仅目标）</summary>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              const goal = new FormData(event.currentTarget).get("goal");
              const visit = editorVisit.current, edit = editSequence.current;
              void perform(async () => {
                const draft = await call<Draft>("case.planDraft", workspace, {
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
        <Verification workspace={workspace} workspaceRoot={workspaceRoot} devices={devices} online={online} asOf={asOf}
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
