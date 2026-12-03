import { useEffect, useRef, useState } from "react";
import {
  Check,
  ChevronRight,
  Ellipsis,
  FileText,
  Folder,
  History,
  Play,
  Plus,
  Search,
} from "lucide-react";
import { call, StudioError } from "../bridge";
import { useCaseRunSubmission } from "../run-submission";
import { useStudio } from "../StudioContext";
import { deviceLabel } from "../device-state";
import { DraftRunPreparation, preparedDraftApps } from "./DraftRunPreparation";
import { GoalExecution } from "./GoalExecution";
import { Verification } from "./Verification";
import { WorkspaceFiles } from "./WorkspaceFiles";
import { CaseIterationDiff } from "./CaseIterationDiff";
import { BaselineAssets } from "./BaselineAssets";
import { CoverageAssets } from "./CoverageAssets";
import { RunLauncher } from "./RunLauncher";
import { ReproImport } from "./settings/ReproImport";
import { appendPickedPaths, PathPicker } from "../native-picker";
import { parseEditorJSON } from "../editor-json";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Run,
  CaseVersion,
  CaseDraftBase,
  MethodParams,
  CollectedManifestTest,
  CollectedDefinition,
} from "../generated/protocol";
import {
  Badge,
  Banner,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Menu,
  PageHeader,
  Table,
  Tabs,
  type BadgeTone,
  type MenuItem,
} from "../ui";
import "../styles/cases.css";
function parseMockScopes(source: string): NonNullable<Draft["mockScopes"]> {
  const value = parseEditorJSON(source);
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Mock scopes 必须是 JSON 对象；使用 {} 明确清空规则。");
  for (const [scope, rules] of Object.entries(value))
    if (!scope.trim() || !Array.isArray(rules) || rules.length === 0)
      throw new Error("每个 Mock scope 必须命名，并包含非空规则数组。");
  return value as NonNullable<Draft["mockScopes"]>;
}
const platformNames = { android: "Android", ios: "iOS", harmony: "HarmonyOS" } as const;
type CasePlatform = keyof typeof platformNames;

function notifySaved(message: string) {
  window.dispatchEvent(new CustomEvent("vilox:toast", { detail: { message, tone: "ok" } }));
}

function casePlatforms(source: string, runs: Run[]): CasePlatform[] {
  const declared = [...source.matchAll(/platforms\s*:\s*\[([^\]]*)\]/g)]
    .flatMap(match => [...match[1].matchAll(/["'](android|ios|harmony)["']/g)].map(item => item[1] as CasePlatform));
  const fromRuns = runs.flatMap(run => run.coverageTargets.map(target => target.platform));
  return [...new Set([...declared, ...(declared.length ? [] : fromRuns)])];
}

function platformSummary(platforms: CasePlatform[]) {
  if (!platforms.length) return "通用";
  if (platforms.length === 3) return "三端";
  return platforms.map(platform => platformNames[platform]).join(" · ");
}

function runResult(run?: Run): { tone: BadgeTone; label: string } {
  if (!run) return { tone: "muted", label: "未运行" };
  if (run.lifecycle === "running") return { tone: "info", label: "运行中" };
  if (run.lifecycle === "passed") return { tone: "ok", label: "通过" };
  if (run.lifecycle === "failed") return { tone: "err", label: "失败" };
  return { tone: "muted", label: "已取消" };
}

function runTime(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function runDuration(run: Run) {
  const start = Date.parse(run.createdAt);
  if (!Number.isFinite(start)) return "—";
  if (!run.sealedAt) return "进行中";
  const end = Date.parse(run.sealedAt);
  if (!Number.isFinite(end) || end < start) return "—";
  const seconds = Math.max(1, Math.round((end - start) / 1000));
  return seconds < 60 ? `${seconds} 秒` : `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`;
}

function caseDevices(run: Run, devices: Device[]) {
  return run.deviceIds
    .map(deviceId => deviceLabel(devices.find(device => device.deviceId === deviceId), deviceId))
    .join(" · ") || "未分配设备";
}

function quotedArgument(source: string) {
  const match = /^['"`]([^'"`]*)['"`]/.exec(source.trim());
  return match?.[1] ?? "";
}

function caseOutline(source: string, draft?: Draft) {
  const steps = (draft?.userPath ?? "")
    .split(/\s*(?:→|->|›)\s*/)
    .map(step => step.trim())
    .filter(Boolean);
  if (!steps.length) {
    const tests = [...source.matchAll(/\btest(?:\.\w+)?\(\s*['"`]([^'"`]+)['"`]/g)]
      .map(match => match[1])
      .slice(0, 4);
    if (tests.length) steps.push(...tests);
    else if (source.trim()) steps.push(source.includes("app.launch") ? "启动应用并执行 TypeScript 步骤" : "执行 TypeScript 步骤");
  }
  const checks: string[] = [];
  const methods: Record<string, string> = {
    toHaveText: "文本",
    toContainText: "文本包含",
    toHaveCount: "数量",
    toBeVisible: "可见",
    toBeHidden: "不可见",
    toHaveValue: "输入值",
    toHaveURL: "页面地址",
    toEqual: "值",
    toContain: "包含",
    toMatch: "匹配",
  };
  for (const match of source.matchAll(/\.(toHaveText|toContainText|toHaveCount|toBeVisible|toBeHidden|toHaveValue|toHaveURL|toEqual|toContain|toMatch)\(([^)\n]*)\)/g)) {
    const value = quotedArgument(match[2]);
    checks.push(`${methods[match[1]] ?? match[1]}${value ? ` · ${value}` : ""}`);
  }
  for (const match of source.matchAll(/requires\s*:\s*\{([^}]*)\}/g))
    for (const key of match[1].matchAll(/([A-Za-z_\u4e00-\u9fa5][\w\u4e00-\u9fa5-]*)\s*:/g))
      checks.push(`输入 · ${key[1]}`);
  for (const key of Object.keys(draft?.expected ?? {}))
    checks.push(`预期 · ${key}`);
  return {
    steps: [...new Set(steps)].slice(0, 5),
    checks: [...new Set(checks)].slice(0, 8),
  };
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
  sessions: Session[];
  versions: CaseVersion[];
  online: boolean;
  perform: Perform;
  asOf: string;
  openRun: (run: Run) => void;
  openReport: (runId: string) => void;
  openRequest?: CaseDraftOpenRequest;
}) {
  const { runs } = useStudio();
  const [id, setId] = useState("");
  const [revision, setRevision] = useState<number>();
  const [verificationBase, setVerificationBase] = useState<CaseDraftBase>();
  const [selectedKey, setSelectedKey] = useState<string>();
  const [query, setQuery] = useState("");
  const [launcherOpen, setLauncherOpen] = useState(false);
  const [compareOpen, setCompareOpen] = useState(false);
  const [verificationOpen, setVerificationOpen] = useState(false);
  const [goalOpen, setGoalOpen] = useState(false);
  const [quickDraftOpen, setQuickDraftOpen] = useState(false);
  const [baselineOpen, setBaselineOpen] = useState(false);
  const initialSelectionDone = useRef(false);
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
  const [tab, setTab] = useState("overview");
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
    setSelectedKey(undefined); setQuery("");
    setLauncherOpen(false); setCompareOpen(false); setVerificationOpen(false);
    setGoalOpen(false); setQuickDraftOpen(false); setBaselineOpen(false);
    initialSelectionDone.current = false;
    setTitle("登录后首页"); setSource(initialSource); setTab("overview");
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
    setSelectedKey("draft:" + draft.caseId);
    setVerificationBase(undefined);
    setMockSource(JSON.stringify(draft.mockScopes ?? {}, null, 2));
    setExplanation(draft.publicExplanation ?? "");
    setTitle(draft.title);
    setSource(draft.source);
    setEntries("");
    setTab("overview");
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
  useEffect(() => {
    if (initialSelectionDone.current) return;
    if (openRequest) { initialSelectionDone.current = true; return; }
    if (!drafts.length && !versions.length) return;
    initialSelectionDone.current = true;
    if (drafts.length) loadDraft(drafts[0]);
    else if (versions.length) {
      setSelectedKey("version:" + versions[0].caseId + ":" + versions[0].version);
      setTab("overview");
    }
  }, [drafts, versions, openRequest]);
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
    if (savePending.current) throw new Error("草稿正在保存，请等待本次保存完成。");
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
        throw new Error("保存结果的草稿身份或版本不一致，请重新核对服务端草稿；未覆盖本地编辑。");
      if (visit !== editorVisit.current) return { saved, current: false };
      setId(saved.caseId); setRevision(saved.revision); setSavedDraft(saved);
      setSelectedKey("draft:" + saved.caseId);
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
  function startNewDraft() {
    editorVisit.current++;
    editSequence.current++;
    draftOpenRequest.current++;
    setSelectedKey("new");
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
  }
  const selectedDraft = selectedKey?.startsWith("draft:")
    ? drafts.find(draft => "draft:" + draft.caseId === selectedKey)
    : undefined;
  const selectedVersion = selectedKey?.startsWith("version:")
    ? versions.find(version => "version:" + version.caseId + ":" + version.version === selectedKey)
    : undefined;
  const isNewDraft = selectedKey === "new";
  const hasSelection = Boolean(selectedVersion || selectedDraft || isNewDraft || selectedKey?.startsWith("draft:"));
  const editingDraft = isNewDraft || Boolean(selectedKey?.startsWith("draft:"));
  const displayDraft = selectedDraft
    ? savedDraft?.workspaceId === workspace && savedDraft.caseId === selectedDraft.caseId
      ? savedDraft
      : selectedDraft
    : savedDraft?.workspaceId === workspace && selectedKey === "draft:" + savedDraft.caseId
      ? savedDraft
      : undefined;
  const currentDraft = displayDraft;
  const currentSource = selectedVersion ? selectedVersion.sourceDraft?.source ?? "" : source;
  const currentTitle = selectedVersion ? selectedVersion.title : title;
  const currentCaseId = selectedVersion ? selectedVersion.caseId : id;
  const caseVersions = currentCaseId ? versions.filter(version => version.caseId === currentCaseId) : [];
  const runVersions = selectedVersion ? [selectedVersion] : caseVersions;
  const definitionHashes = new Set(runVersions.map(version => version.definitionHash).filter(Boolean));
  const caseRuns = runs
    .filter(run => definitionHashes.has(run.definitionHash))
    .sort((left, right) => Date.parse(right.createdAt) - Date.parse(left.createdAt));
  const latestRun = caseRuns[0];
  const latestResult = runResult(latestRun);
  const platforms = casePlatforms(currentSource, caseRuns);
  const outline = caseOutline(currentSource, editingDraft ? currentDraft : undefined);
  const frozenVersions = caseVersions.filter(version => !version.draft);
  const runReason = !online
    ? "引擎未连接"
    : submission.blocked
      ? "正在提交运行"
      : !currentCaseId
        ? "先保存草稿"
        : !frozenVersions.length
          ? "先保存为版本"
          : "";
  const iterationLabel = currentDraft?.iteration
    ? ({ unchanged: "无变化", additive: "仅新增条件", review_required: "需审阅", unavailable: "差异不可用" } as const)[currentDraft.iteration.state]
    : "";
  const latestExploreRun = runs
    .filter(run => run.kind === "exploration")
    .sort((left, right) => Date.parse(right.createdAt) - Date.parse(left.createdAt))[0];
  const searchTerm = query.trim().toLowerCase();
  const filteredDrafts = drafts.filter(draft =>
    (draft.title + " " + draft.caseId).toLowerCase().includes(searchTerm));
  const sortedVersions = [...versions].sort((left, right) =>
    (right.frozenAt ?? "").localeCompare(left.frozenAt ?? "") || right.version - left.version);
  const filteredVersions = sortedVersions.filter(version =>
    (version.title + " " + version.caseId).toLowerCase().includes(searchTerm));
  const draftReason = !editingDraft
    ? "先选择一个草稿"
    : !online
      ? "引擎未连接"
      : saving
        ? "正在保存"
        : preparingReview
          ? "正在准备"
          : conflict
            ? "先处理冲突"
            : "";
  const versionActionReason = !editingDraft
    ? "先选择一个草稿"
    : !online
      ? "引擎未连接"
      : saving
        ? "正在保存"
        : preparingReview
          ? "正在准备"
          : conflict
            ? "先处理冲突"
            : !id
              ? "先保存草稿"
              : submission.blocked
                ? "正在提交运行"
                : "";
  const freezeReason = draftReason || (collecting ? "正在收集源码" : "");
  const moreItems: MenuItem[] = [
    {
      label: "保存草稿",
      disabledReason: draftReason || undefined,
      onSelect: () => void perform(async () => {
        await saveCurrent();
        notifySaved("草稿已保存");
      }, "草稿已保存。"),
    },
    {
      label: "比较版本",
      disabledReason: !editingDraft ? "先选择一个草稿" : undefined,
      onSelect: () => setCompareOpen(true),
    },
    {
      label: "试跑草稿",
      disabledReason: versionActionReason || undefined,
      onSelect: () => void perform(() => reviewCurrent("trial")),
    },
    {
      label: "智能验证",
      disabledReason: !online ? "引擎未连接" : undefined,
      onSelect: () => setVerificationOpen(true),
    },
    {
      label: "让 AI 探索",
      disabledReason: !online ? "引擎未连接" : undefined,
      onSelect: () => setGoalOpen(true),
    },
    {
      label: "目标执行过程",
      disabledReason: !latestExploreRun ? "还没有 AI 探索运行" : undefined,
      onSelect: () => latestExploreRun.sealedAt ? openReport(latestExploreRun.runId) : openRun(latestExploreRun),
    },
    {
      label: "快速生成草稿",
      disabledReason: !online ? "引擎未连接" : undefined,
      onSelect: () => setQuickDraftOpen(true),
    },
    {
      label: "视觉基线",
      onSelect: () => setBaselineOpen(true),
    },
    {
      label: "测试资产",
      onSelect: () => setTab("assets"),
    },
    {
      label: "导出 TypeScript 与 Mock",
      disabledReason: !id ? "先保存草稿" : !online ? "引擎未连接" : undefined,
      onSelect: () => void perform(async () => {
        const { saved, current } = await saveCurrent();
        if (!current) throw new Error("已保存版本与当前编辑不同，请重新保存后导出。");
        const archive = await call("case.exportTS", workspace, { caseId: saved.caseId, expectedRevision: saved.revision });
        await downloadCaseArchive(archive);
        notifySaved("导出包已生成");
      }, "TypeScript 与 Mock 导出包已生成并开始下载。"),
    },
    {
      label: "验证无需模型复跑",
      disabledReason: versionActionReason || undefined,
      onSelect: () => void perform(() => reviewCurrent("qualify")),
    },
    {
      label: "保存为版本",
      disabledReason: freezeReason || undefined,
      onSelect: () => void perform(() => reviewCurrent("freeze")),
    },
    {
      label: "基于此用例新增需求／修改",
      disabledReason: versionActionReason || undefined,
      onSelect: () => void perform(async () => {
        const { saved, current } = await saveCurrent();
        if (!current) throw new Error("该版本已保存，但编辑器已有后续修改或已切换用例；请重新保存后继续需求。");
        setVerificationBase({ caseId: saved.caseId, revision: saved.revision });
        setVerificationOpen(true);
      }, "已选定本用例的草稿版本，请填写新增需求或修改目标。"),
    },
  ];

  return (
    <div className="cases-page">
      <PageHeader
        title="用例"
        description="选择一个用例，查看检查项并运行。"
        actions={(<>
          <ReproImport workspace={workspace} online={online} />
          <Button variant="secondary" icon={<Plus size={16} strokeWidth={1.75} />} onClick={startNewDraft}>
            新建用例
          </Button>
        </>)}
      />

      <div className="cases-layout">
        <aside className="cases-rail">
          <div className="cases-search">
            <Search size={16} strokeWidth={1.75} aria-hidden="true" />
            <input
              aria-label="搜索用例"
              value={query}
              placeholder="搜索用例"
              onChange={event => setQuery(event.target.value)}
            />
          </div>
          <div className="cases-rail-scroll">
            {filteredDrafts.length > 0 && (
              <section className="cases-group" aria-label="草稿">
                <div className="cases-group-head">
                  <Folder size={16} strokeWidth={1.75} aria-hidden="true" />
                  <span>草稿</span>
                  <span className="cases-count">{filteredDrafts.length}</span>
                </div>
                {filteredDrafts.map(draft => {
                  const selected = selectedKey === "draft:" + draft.caseId;
                  const tags = casePlatforms(draft.source, []);
                  return (
                    <button
                      key={draft.caseId}
                      type="button"
                      className={"cases-item" + (selected ? " is-selected" : "")}
                      aria-current={selected ? "true" : undefined}
                      onClick={() => loadDraft(draft)}
                    >
                      <span className="cases-item-title" title={draft.title}>{draft.title}</span>
                      <span className="cases-platform" title={platformSummary(tags)}>{platformSummary(tags)}</span>
                    </button>
                  );
                })}
              </section>
            )}
            {filteredVersions.length > 0 && (
              <section className="cases-group" aria-label="版本">
                <div className="cases-group-head">
                  <History size={16} strokeWidth={1.75} aria-hidden="true" />
                  <span>版本</span>
                  <span className="cases-count">{filteredVersions.length}</span>
                </div>
                {filteredVersions.map(version => {
                  const key = "version:" + version.caseId + ":" + version.version;
                  const selected = selectedKey === key;
                  const tags = casePlatforms(version.sourceDraft?.source ?? "", []);
                  return (
                    <button
                      key={key}
                      type="button"
                      className={"cases-item" + (selected ? " is-selected" : "")}
                      aria-current={selected ? "true" : undefined}
                      onClick={() => {
                        setSelectedKey(key);
                        setTab("overview");
                      }}
                    >
                      <span className="cases-item-title" title={version.title}>{version.title}</span>
                      <span className="cases-platform" title={platformSummary(tags)}>
                        {platformSummary(tags)} · v{version.version}
                      </span>
                    </button>
                  );
                })}
              </section>
            )}
            {!filteredDrafts.length && !filteredVersions.length && (
              <p className="cases-rail-empty">
                {query.trim() ? "没有匹配的用例。" : "还没有用例。"}
              </p>
            )}
          </div>
          <div className="cases-rail-foot">
            <span>{drafts.length + versions.length} 项</span>
          </div>
        </aside>

        <section className="cases-detail">
          {!hasSelection ? (
            <div className="cases-detail-empty">
              <EmptyState
                icon={<FileText size={32} strokeWidth={1.75} />}
                title="还没有用例"
                description="新建一个用例，或让 AI 探索生成草稿。"
                action={<Button variant="primary" icon={<Plus size={16} strokeWidth={1.75} />} onClick={startNewDraft}>新建用例</Button>}
              />
            </div>
          ) : (
            <>
              <header className="cases-detail-head">
                <div className="cases-detail-copy">
                  <div className="cases-title-line">
                    <h2>{currentTitle || "未命名用例"}</h2>
                    {editingDraft && <Badge tone="info">草稿</Badge>}
                    {selectedVersion && <Badge tone="muted">v{selectedVersion.version}</Badge>}
                    {editingDraft && dirty && <Badge tone="warn">未保存</Badge>}
                  </div>
                  <div className="cases-meta-line">
                    {platforms.length
                      ? platforms.map(platform => <Badge key={platform} tone="muted">{platformNames[platform]}</Badge>)
                      : <Badge tone="muted">通用</Badge>}
                    <span className="cases-meta-label">最近一次结果</span>
                    <Badge tone={latestResult.tone}>{latestResult.label}</Badge>
                  </div>
                </div>
                <div className="cases-detail-actions">
                  <Button
                    variant="primary"
                    icon={<Play size={16} strokeWidth={1.75} />}
                    disabledReason={runReason || undefined}
                    onClick={() => setLauncherOpen(true)}
                  >
                    运行
                  </Button>
                  <Menu
                    ariaLabel="更多"
                    trigger={<Ellipsis size={16} strokeWidth={1.75} />}
                    items={moreItems}
                  />
                </div>
              </header>

              <div className="cases-alerts">
                {submission.error && <Banner tone="err">{submission.error}</Banner>}
                {preparingReview && <Banner tone="info">正在保存并准备本次试跑。</Banner>}
                {conflict && (
                  <section className="cases-alert" aria-label="草稿编辑冲突" role="alert">
                    <div className="cases-alert-head">
                      <h3>草稿已被其他入口修改</h3>
                      <Badge tone="warn">需要核对</Badge>
                    </div>
                    <p>本地编辑基于 r{conflict.expectedRevision}，未覆盖当前草稿。</p>
                    {conflict.loading && <p className="cases-muted" role="status">正在读取当前版本进行对比…</p>}
                    {conflict.error && <p className="cases-muted">{conflict.error}</p>}
                    {conflict.current && (
                      <>
                        <p className="cases-muted">当前已保存 r{conflict.current.revision} · <code>{conflict.current.caseId}</code></p>
                        <div className="cases-compare-line">
                          <span>标题</span>
                          <strong>{title}</strong>
                          <ChevronRight size={16} strokeWidth={1.75} aria-hidden="true" />
                          <strong>{conflict.current.title}</strong>
                        </div>
                        {source !== conflict.current.source && (
                          <details className="cases-disclosure">
                            <summary>查看两份 TypeScript 源码</summary>
                            <h4>本地未保存</h4>
                            <pre>{source}</pre>
                            <h4>当前 r{conflict.current.revision}</h4>
                            <pre>{conflict.current.source}</pre>
                          </details>
                        )}
                        {mockSource !== JSON.stringify(conflict.current.mockScopes ?? {}, null, 2) && (
                          <details className="cases-disclosure">
                            <summary>查看两份 Mock 规则</summary>
                            <pre>{mockSource}</pre>
                            <pre>{JSON.stringify(conflict.current.mockScopes ?? {}, null, 2)}</pre>
                          </details>
                        )}
                        <div className="cases-alert-actions">
                          <Button
                            size="sm"
                            disabled={!online || saving || conflict.loading}
                            onClick={() => {
                              setRevision(conflict.current!.revision);
                              setSavedDraft(conflict.current);
                              setSelectedKey("draft:" + conflict.current!.caseId);
                              setConflict(undefined);
                              markEdited();
                            }}
                          >
                            保留本地内容
                          </Button>
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={!online || saving || conflict.loading}
                            onClick={() => loadDraft(conflict.current!)}
                          >
                            打开当前版本
                          </Button>
                        </div>
                      </>
                    )}
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={!online || saving || conflict.loading}
                      onClick={() => void readConflict(conflict.expectedRevision)}
                    >
                      重新读取当前版本
                    </Button>
                  </section>
                )}
                {draftOpening && (
                  <section className="cases-alert" role="status">
                    <div className="cases-alert-head">
                      <h3>来源草稿</h3>
                      <Badge tone="muted">r{draftOpening.reference.revision}</Badge>
                    </div>
                    <p>{draftOpening.message}</p>
                    <div className="cases-alert-actions">
                      {draftOpening.current && (
                        <Button
                          size="sm"
                          disabled={!online}
                          onClick={() => void openDraftReference({ caseId: draftOpening.current!.caseId, revision: draftOpening.current!.revision })}
                        >
                          打开当前 r{draftOpening.current.revision}
                        </Button>
                      )}
                      <Button
                        size="sm"
                        variant="secondary"
                        disabled={!online || draftOpening.workspaceId !== workspace}
                        onClick={() => void openDraftReference(draftOpening.reference, draftOpening.workspaceId)}
                      >
                        重新核对
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => { draftOpenRequest.current++; setDraftOpening(undefined); }}>
                        关闭
                      </Button>
                    </div>
                  </section>
                )}
              </div>

              <Tabs
                value={tab}
                onChange={setTab}
                items={[
                  { id: "overview", label: "概览" },
                  { id: "source", label: "源码" },
                  { id: "files", label: "项目文件" },
                  { id: "assets", label: "资产" },
                ]}
              />

              <div className="cases-detail-body">
                {tab === "overview" && (
                  <div className="cases-overview">
                    <section className="cases-section">
                      <div className="cases-section-head">
                        <h3>步骤与检查项</h3>
                        <span className="cases-count">{outline.steps.length + outline.checks.length} 项</span>
                      </div>
                      {outline.steps.length > 0 && (
                        <>
                          <h4 className="cases-subhead">步骤</h4>
                          <ol className="cases-steps">
                            {outline.steps.map((step, index) => (
                              <li key={step + index}>
                                <span className="cases-step-index">{index + 1}</span>
                                <span>{step}</span>
                              </li>
                            ))}
                          </ol>
                        </>
                      )}
                      {outline.checks.length > 0 && (
                        <>
                          <h4 className="cases-subhead">检查项</h4>
                          <ul className="cases-checks">
                            {outline.checks.map((check, index) => (
                              <li key={check + index}>
                                <Check size={16} strokeWidth={1.75} aria-hidden="true" />
                                <span>{check}</span>
                              </li>
                            ))}
                          </ul>
                        </>
                      )}
                      {!outline.steps.length && !outline.checks.length && (
                        <p className="cases-empty-line">此版本由 TypeScript 源码驱动，暂未解析到检查项。</p>
                      )}
                      {currentDraft?.iteration && !dirty && (
                        <button type="button" className="cases-inline-link" onClick={() => setCompareOpen(true)}>
                          <span>条件差异 · {iterationLabel}</span>
                          <ChevronRight size={16} strokeWidth={1.75} aria-hidden="true" />
                        </button>
                      )}
                    </section>

                    {currentDraft?.explorationOrigin && (
                      <section className="cases-section cases-origin">
                        <div className="cases-section-head">
                          <h3>来源</h3>
                          <span className="cases-count">AI 探索</span>
                        </div>
                        <button
                          type="button"
                          className="cases-inline-link"
                          onClick={() => openReport(currentDraft.explorationOrigin!.runId)}
                        >
                          <span>查看 AI 探索报告</span>
                          <ChevronRight size={16} strokeWidth={1.75} aria-hidden="true" />
                        </button>
                        <p className="cases-muted">
                          原始 r{currentDraft.explorationOrigin.recordedRevision} · 当前 r{currentDraft.revision}
                        </p>
                      </section>
                    )}

                    <section className="cases-section">
                      <div className="cases-section-head">
                        <h3>最近运行</h3>
                        <span className="cases-count">最近 5 次</span>
                      </div>
                      {caseRuns.length > 0 ? (
                        <div className="cases-run-list">
                          {caseRuns.slice(0, 5).map(run => {
                            const result = runResult(run);
                            return (
                              <button
                                key={run.runId}
                                type="button"
                                className="cases-run-row"
                                onClick={() => run.sealedAt ? openReport(run.runId) : openRun(run)}
                              >
                                <Badge tone={result.tone}>{result.label}</Badge>
                                <span className="cases-run-device">{caseDevices(run, devices)}</span>
                                <span className="cases-run-time">{runTime(run.createdAt)} · {runDuration(run)}</span>
                                <ChevronRight size={16} strokeWidth={1.75} aria-hidden="true" />
                              </button>
                            );
                          })}
                        </div>
                      ) : (
                        <p className="cases-empty-line">还没有运行。</p>
                      )}
                    </section>
                  </div>
                )}

                {tab === "source" && (
                  <div className="cases-source">
                    {selectedVersion && (
                      <p className="cases-readonly-note">版本 v{selectedVersion.version} · 只读</p>
                    )}
                    {editingDraft ? (
                      <Field label="标题">
                        <input
                          className="cases-input"
                          aria-label="用例标题"
                          value={title}
                          disabled={!online}
                          onChange={event => { setTitle(event.target.value); markEdited(); }}
                        />
                      </Field>
                    ) : (
                      <h3 className="cases-source-title">{currentTitle}</h3>
                    )}
                    {currentDraft?.goal && (
                      <details className="cases-disclosure cases-goal">
                        <summary>需求原文</summary>
                        <pre>{currentDraft.goal}</pre>
                      </details>
                    )}
                    {editingDraft ? (
                      <textarea
                        className="cases-code-input"
                        aria-label="TypeScript 源码"
                        spellCheck={false}
                        value={source}
                        onChange={event => { setSource(event.target.value); markEdited(); }}
                        disabled={!online}
                      />
                    ) : (
                      <pre className="cases-code-input is-readonly">{currentSource || "此版本没有保存源码。"}</pre>
                    )}
                    {editingDraft && (
                      <details className="cases-disclosure cases-mock">
                        <summary>Mock 规则</summary>
                        <p className="cases-hint">保存只记录规则，不会应用到手工抓包。</p>
                        {explanation && <p className="cases-muted">{explanation}</p>}
                        <textarea
                          className="cases-code-input cases-code-small"
                          aria-label="草稿 Mock scopes JSON"
                          spellCheck={false}
                          value={mockSource}
                          onChange={event => { setMockSource(event.target.value); markEdited(); }}
                          disabled={!online}
                        />
                      </details>
                    )}
                  </div>
                )}

                {tab === "files" && (
                  <div className="cases-files">
                    <section className="cases-section">
                      <div className="cases-section-head">
                        <h3>项目文件</h3>
                        <span className="cases-count">源码收集</span>
                      </div>
                      <Field label="项目名（可选）" hint="只作用于源码收集和智能验证。">
                        <input
                          className="cases-input"
                          aria-label="Vilox 项目名"
                          value={project}
                          disabled={!online || submittingReview}
                          placeholder="例如 android-debug"
                          onChange={event => {
                            setProject(event.target.value);
                            editSequence.current++;
                            setReview(undefined);
                            collectionRequest.current++;
                            setCollecting(false);
                          }}
                        />
                      </Field>
                      <WorkspaceFiles
                        workspace={workspace}
                        online={online}
                        addEntry={path => {
                          setEntries(current => Array.from(new Set([...current.split("\n").filter(Boolean), path])).join("\n"));
                          markEdited();
                        }}
                        loadDraft={file => {
                          editorVisit.current++;
                          markEdited();
                          setId("");
                          setRevision(undefined);
                          setSavedDraft(undefined);
                          setSelectedKey("new");
                          setTitle(file.path.split("/").at(-1) ?? file.path);
                          setSource(file.source);
                          setMockSource("{}");
                          setExplanation("");
                          setEntries("");
                          setTab("source");
                        }}
                      />
                      <form
                        className="cases-collect-form"
                        onSubmit={event => {
                          event.preventDefault();
                          const entryPoints = entries.split("\n").map(item => item.trim()).filter(Boolean);
                          const visit = editorVisit.current;
                          const request = ++collectionRequest.current;
                          setCollecting(true);
                          setCollection("");
                          setMatrix([]);
                          void perform(async () => {
                            try {
                              const definition = await call("case.collect", workspace, {
                                entryPoints,
                                config: {},
                                ...(project ? { project } : {}),
                              });
                              if (visit === editorVisit.current && request === collectionRequest.current) {
                                setCollection(definition.definitionHash);
                                setCollectionProject(project);
                                setMatrix(definition.manifest);
                              }
                            } finally {
                              if (visit === editorVisit.current && request === collectionRequest.current)
                                setCollecting(false);
                            }
                          }, "源码与数据快照已收集。");
                        }}
                      >
                        <label className="cases-field">
                          <span>作者文件</span>
                          <textarea
                            className="cases-code-input cases-code-small"
                            name="entries"
                            placeholder="tests/home.vilox.ts"
                            value={entries}
                            onChange={event => { setEntries(event.target.value); markEdited(); }}
                            required
                          />
                          <small>每行一个相对项目路径。</small>
                        </label>
                        <div className="cases-form-actions">
                          <PathPicker
                            mode="author"
                            root={workspaceRoot}
                            scope={workspace}
                            enabled={online}
                            onPick={paths => {
                              setEntries(current => appendPickedPaths(current, paths));
                              markEdited();
                            }}
                          >
                            选择作者文件
                          </PathPicker>
                          <Button variant="secondary" type="submit" disabled={!online || collecting}>
                            {collecting ? "正在收集…" : "收集 TypeScript 用例"}
                          </Button>
                        </div>
                      </form>
                      {collection && (
                        <div className="cases-collection">
                          <div>
                            <strong>已收集 {matrix.length} 项</strong>
                            <span>项目 {collectionProject || "未指定"}</span>
                          </div>
                          <Button
                            variant="secondary"
                            size="sm"
                            disabled={!online || collecting}
                            onClick={() => void perform(async () => {
                              await call("case.freeze", workspace, { collectionId: collection });
                              notifySaved("已保存为新版本");
                            }, "已保存项目收集为新版本；当前草稿保持原内容。")}
                          >
                            保存为版本
                          </Button>
                        </div>
                      )}
                      {matrix.length > 0 && (
                        <div className="cases-matrix">
                          <h4 className="cases-subhead">收集矩阵 · {matrix.length} 项</h4>
                          <Table
                            rows={matrix}
                            columns={[
                              { key: "title", label: "用例" },
                              {
                                key: "row",
                                label: "数据",
                                render: test => <code>{JSON.stringify(test.row ?? {})}</code>,
                              },
                            ]}
                          />
                        </div>
                      )}
                    </section>
                  </div>
                )}

                {tab === "assets" && (
                  <div className="cases-assets">
                    <section className="cases-section">
                      <div className="cases-section-head">
                        <h3>测试资产</h3>
                        <span className="cases-count">当前工作区</span>
                      </div>
                      <div className="cases-asset-row">
                        <div>
                          <strong>视觉基线</strong>
                          <p>批准已有截图，作为静态视觉预期。</p>
                        </div>
                        <Button variant="secondary" onClick={() => setBaselineOpen(true)}>打开基线</Button>
                      </div>
                      <div className="cases-asset-row">
                        <div>
                          <strong>需求覆盖矩阵</strong>
                          <p>查看需求、变体与运行覆盖。</p>
                        </div>
                        <CoverageAssets
                          workspace={workspace}
                          workspaceRoot={workspaceRoot}
                          online={online}
                          openReport={openReport}
                        />
                      </div>
                    </section>
                  </div>
                )}
              </div>
            </>
          )}
        </section>
      </div>

      <RunLauncher
        open={launcherOpen}
        onClose={() => setLauncherOpen(false)}
        caseIds={currentCaseId ? [currentCaseId] : undefined}
      />

      <Drawer open={compareOpen} onClose={() => setCompareOpen(false)} title="版本比较" width={560}>
        <div className="cases-drawer">
          <CaseIterationDiff draft={currentDraft} dirty={dirty} />
        </div>
      </Drawer>

      <Drawer open={verificationOpen} onClose={() => setVerificationOpen(false)} title="智能验证" width={680}>
        <div className="cases-drawer">
          <Verification
            sessions={sessions}
            workspace={workspace}
            workspaceRoot={workspaceRoot}
            devices={devices}
            online={online}
            asOf={asOf}
            project={project}
            baseCase={verificationBase}
            clearBase={() => setVerificationBase(undefined)}
            mockSource={mockSource}
            perform={perform}
            loadDraft={draft => void openDraftReference(draft, draft.workspaceId)}
            openRun={openRun}
            openReport={openReport}
          />
        </div>
      </Drawer>

      <Drawer open={goalOpen} onClose={() => setGoalOpen(false)} title="让 AI 探索" width={640}>
        <div className="cases-drawer">
          <GoalExecution
            embedded
            workspace={workspace}
            devices={devices}
            online={online}
            perform={perform}
            openRun={openRun}
          />
        </div>
      </Drawer>

      <Drawer open={quickDraftOpen} onClose={() => setQuickDraftOpen(false)} title="快速生成草稿" width={480}>
        <div className="cases-drawer">
          <form
            className="cases-drawer-form"
            onSubmit={event => {
              event.preventDefault();
              const goal = String(new FormData(event.currentTarget).get("goal") ?? "");
              const visit = editorVisit.current, edit = editSequence.current;
              void perform(async () => {
                const draft = await call("case.planDraft", workspace, { goal });
                if (visit !== editorVisit.current || edit !== editSequence.current)
                  throw new Error("新草稿已生成，但编辑器已有后续修改或已切换用例；请从用例列表明确打开。");
                loadDraft(draft);
                setQuickDraftOpen(false);
                notifySaved("草稿已生成");
              }, "模型只生成草稿；请复核步骤与检查项后再保存为版本。");
            }}
          >
            <label className="cases-field">
              <span>目标</span>
              <textarea className="cases-code-input cases-code-small" name="goal" required />
            </label>
            <p className="cases-hint">只生成草稿，不会直接运行。</p>
            <Button variant="primary" type="submit" disabledReason={!online ? "引擎未连接" : undefined}>
              生成待复核草稿
            </Button>
          </form>
        </div>
      </Drawer>

      <BaselineAssets
        workspace={workspace}
        online={online}
        open={baselineOpen}
        onClose={() => setBaselineOpen(false)}
      />

      {review && (
        <Dialog
          open
          onClose={() => setReview(undefined)}
          title={review.action === "trial" ? "审阅并试跑" : review.action === "qualify" ? "审阅资格验证" : "审阅并保存为新版本"}
        >
          <div className="cases-review">
            <CaseIterationDiff draft={review.draft} />
            <p>
              本次只{review.action === "trial" ? "试跑" : review.action === "qualify" ? "验证无需模型复跑" : "保存为新版本"} r{review.draft.revision}。
              修改编辑内容后须重新保存。
            </p>
            <p className="cases-muted">源码项目：{review.project || "未指定"}</p>
            <details className="cases-disclosure">
              <summary>查看本次源码与 Mock</summary>
              <pre>{review.draft.source}</pre>
              <pre>{JSON.stringify(review.draft.mockScopes, null, 2)}</pre>
            </details>
            <p className="cases-hint">
              {review.action === "trial"
                ? "试跑仍走同一输入准入与证据流程。"
                : review.action === "qualify"
                  ? "每台设备执行两次完整尝试，禁止模型调用。"
                  : "保存版本不会自动执行。"}
            </p>
            {review.action === "freeze" ? (
              <form onSubmit={event => {
                event.preventDefault();
                const selected = review;
                if (reviewPending.current) return;
                reviewPending.current = true;
                setSubmittingReview(true);
                void perform(async () => {
                  try {
                    if (!reviewIsCurrent(selected)) throw new Error("审阅后内容或项目已变化，请重新保存。");
                    await call("case.freeze", workspace, {
                      caseId: selected.draft.caseId,
                      expectedRevision: selected.draft.revision,
                      ...(selected.project ? { project: selected.project } : {}),
                    });
                    notifySaved("已保存为新版本");
                    if (selected.visit === editorVisit.current) setReview(undefined);
                  } finally {
                    reviewPending.current = false;
                    setSubmittingReview(false);
                  }
                }, "已保存新版本；历史结果不会改变。");
              }}>
                <Button variant="primary" type="submit" disabled={!online || submittingReview}>
                  保存为新版本 r{review.draft.revision}
                </Button>
              </form>
            ) : (
              <DraftRunPreparation
                key={JSON.stringify([workspace, review.draft.caseId, review.draft.revision, review.action, review.definition.definitionHash])}
                definition={review.definition}
                apps={review.apps}
                devices={devices}
                online={online}
                blocked={submission.blocked}
                action={review.action}
                revision={review.draft.revision}
                submit={deviceIds => {
                  const selected = review;
                  if (!reviewIsCurrent(selected)) {
                    void perform(async () => { throw new Error("审阅后内容或项目已变化；请重新保存并准备。"); });
                    return;
                  }
                  void submission.submit(selected.action === "qualify" ? "case.qualify" : "case.tryDraft", {
                    caseId: selected.draft.caseId,
                    expectedRevision: selected.draft.revision,
                    definitionHash: selected.definition.definitionHash,
                    ...(selected.project ? { project: selected.project } : {}),
                    deviceIds,
                  });
                }}
              />
            )}
          </div>
        </Dialog>
      )}
    </div>
  );
}
