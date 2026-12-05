import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CheckCircle2,
  Ellipsis,
  FileClock,
  FileText,
  Folder,
  Image as ImageIcon,
  Play,
  RefreshCw,
  Search,
  ShieldCheck,
  Sparkles,
  SquareCode,
  StepForward,
  Upload,
} from "lucide-react";
import {
  Badge,
  Button,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Input,
  Menu,
  PageHeader,
  SegmentedControl,
  Skeleton,
  toast,
} from "../ui";
import { useStudio } from "../StudioContext";
import { Debug } from "./Debug";
import { caseApi, platformName, type CaseCheck, type CaseDetail, type CasePlatform, type CaseSummary, type DeviceLite, type RunDetail } from "./cases/api";
import { AiTaskDrawer } from "./cases/AiTaskDrawer";
import { BaselineDialog } from "./cases/BaselineDialog";
import { CodeView } from "./cases/CodeView";
import { RecordingDrawer } from "./cases/RecordingDrawer";
import { RunDrawer } from "./cases/RunDrawer";
import { SelectorPicker } from "./cases/SelectorPicker";
import { apiSteps, draftSteps, parseSelector, stepTarget, stepsIssue, type StepDraft } from "./cases/steps";
import { StepsView } from "./cases/StepsView";
import { VersionDrawer } from "./cases/VersionDrawer";
import "./cases/cases.css";

type Modal = "run" | "qualify" | "debug" | "ai" | "version" | "baseline" | "check";

function statusBadge(value: unknown): { tone: "ok" | "warn" | "err" | "info" | "muted"; label: string } {
  const status = typeof value === "string" ? value : "";
  if (status === "passed") return { tone: "ok", label: "通过" };
  if (status === "failed") return { tone: "err", label: "失败" };
  if (status === "running") return { tone: "info", label: "运行中" };
  if (status === "queued") return { tone: "muted", label: "等待中" };
  if (status === "skipped") return { tone: "muted", label: "跳过" };
  if (status === "cancelled") return { tone: "muted", label: "已取消" };
  return { tone: "muted", label: "未运行" };
}

function runStatus(detail?: RunDetail) {
  const run = detail?.run;
  const result = detail?.result;
  if (run && typeof run.status === "string") return statusBadge(run.status);
  if (result && typeof result === "object" && !Array.isArray(result)) {
    const status = (result as Record<string, unknown>).status;
    if (typeof status === "string") return statusBadge(status);
  }
  return statusBadge(undefined);
}

function directoryOf(path: string) {
  const parts = path.split("/").filter(Boolean);
  return parts.slice(0, -1).join("/") || "cases";
}

function groupLabel(directory: string) {
  const relative = directory.replace(/^cases\/?/, "");
  return relative || "根目录";
}

function formatTime(value?: string) {
  if (typeof value !== "string") return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

function runTime(run?: Record<string, unknown>) {
  const value = run?.finishedAt ?? run?.startedAt ?? run?.createdAt;
  return formatTime(typeof value === "string" ? value : undefined);
}

function platformList(platforms: string[]) {
  return platforms.map(platform => platformName(platform as "android" | "ios" | "harmony")).join(" · ");
}

export default function CasesPage() {
  const studio = useStudio();
  const { workspace, online, openRun, refreshRuns } = studio;
  const devices = studio.devices as unknown as DeviceLite[];

  const [cases, setCases] = useState<CaseSummary[]>([]);
  const [listLoading, setListLoading] = useState(false);
  const [listError, setListError] = useState("");
  const [query, setQuery] = useState("");
  const [selectedPath, setSelectedPath] = useState("");
  const [detail, setDetail] = useState<CaseDetail>();
  const [source, setSource] = useState("");
  const [steps, setSteps] = useState<StepDraft[]>([]);
  const [view, setView] = useState<"steps" | "code">("steps");
  const [dirty, setDirty] = useState<"source" | "steps" | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [modal, setModal] = useState<Modal | null>(null);
  const [selectorStep, setSelectorStep] = useState<number | null>(null);
  const [recordStep, setRecordStep] = useState<number | null>(null);
  const [check, setCheck] = useState<CaseCheck>();
  const [baselineFile, setBaselineFile] = useState("");
  const [lastRun, setLastRun] = useState<RunDetail>();
  const [latestRunId, setLatestRunId] = useState("");
  const [activeRunId, setActiveRunId] = useState("");
  const [actionError, setActionError] = useState("");
  const [importOpen, setImportOpen] = useState(false);
  const [importName, setImportName] = useState("");
  const [importPath, setImportPath] = useState("");
  const [importText, setImportText] = useState("");
  const [importError, setImportError] = useState("");
  const [importBusy, setImportBusy] = useState(false);

  const detailVisit = useRef(0);
  const loadedPath = useRef("");
  const saveRef = useRef<() => Promise<boolean>>(async () => true);
  const savePromise = useRef<Promise<boolean> | null>(null);
  const stepTimer = useRef(0);
  const importFile = useRef<HTMLInputElement>(null);

  const loadCaseList = useCallback(async (quiet = false) => {
    if (!workspace || !online) {
      setCases([]);
      setListError("");
      return;
    }
    if (!quiet) setListLoading(true);
    setListError("");
    try {
      const value = await caseApi.list(workspace);
      setCases(Array.isArray(value) ? value : []);
    } catch (cause) {
      setListError(cause instanceof Error ? cause.message : "读取用例失败");
      if (!quiet) setCases([]);
    } finally {
      if (!quiet) setListLoading(false);
    }
  }, [workspace, online]);

  useEffect(() => {
    void loadCaseList();
  }, [loadCaseList]);

  useEffect(() => {
    if (!cases.length) {
      if (!listLoading) {
        setSelectedPath("");
        setDetail(undefined);
        setSource("");
        setSteps([]);
      }
      return;
    }
    if (!cases.some(item => item.path === selectedPath)) {
      setSelectedPath(cases[0].path);
    }
  }, [cases, selectedPath, listLoading]);

  const loadDetail = useCallback(async (path: string) => {
    if (!workspace || !online || !path) return;
    const visit = ++detailVisit.current;
    setDetailLoading(true);
    setDetailError("");
    setSaveError("");
    setActionError("");
    setCheck(undefined);
    try {
      const value = await caseApi.read(workspace, path);
      if (visit !== detailVisit.current) return;
      const firstLoad = loadedPath.current === "";
      loadedPath.current = path;
      setDetail(value);
      setSource(value.source);
      setSteps(draftSteps(value.steps));
      setDirty(null);
      setBaselineFile("");
      if (firstLoad) {
        setView(value.steps ? "steps" : "code");
      }
    } catch (cause) {
      if (visit !== detailVisit.current) return;
      setDetailError(cause instanceof Error ? cause.message : "读取用例失败");
      setDetail(undefined);
    } finally {
      if (visit === detailVisit.current) setDetailLoading(false);
    }
  }, [workspace, online]);

  useEffect(() => {
    if (selectedPath) void loadDetail(selectedPath);
  }, [selectedPath, loadDetail]);

  useEffect(() => {
    setActiveRunId("");
    setLatestRunId("");
  }, [selectedPath, workspace]);

  const summary = cases.find(item => item.path === selectedPath);
  const lastRunId = summary?.lastRunId;
  const visibleLastRunId = activeRunId || latestRunId || lastRunId;
  const baselineRunId = latestRunId || lastRunId || "";
  const runSummary = studio.runs.find(run => run.runId === visibleLastRunId);
  const runStateKey = studio.runs.map(run => `${run.runId}:${run.status}`).join("|");

  useEffect(() => {
    let active = true;
    if (!workspace || !online || !selectedPath) return;
    void caseApi.runList(workspace)
      .then(list => {
        if (!active) return;
        const runs = (Array.isArray(list) ? list : [])
          .filter(run => Array.isArray(run.cases) && run.cases.includes(selectedPath));
        const match = runs.find(run => run.status !== "running" && run.status !== "queued") ?? runs[0];
        setLatestRunId(match?.runId ?? "");
      })
      .catch(() => {
        if (active) setLatestRunId("");
      });
    return () => { active = false; };
  }, [workspace, online, selectedPath, activeRunId, runStateKey]);

  useEffect(() => {
    setLastRun(undefined);
    if (!workspace || !online || !visibleLastRunId) return;
    let active = true;
    void caseApi.runGet(workspace, visibleLastRunId)
      .then(value => { if (active) setLastRun(value); })
      .catch(() => { if (active) setLastRun(undefined); });
    return () => { active = false; };
  }, [workspace, online, visibleLastRunId]);

  async function saveCurrent(): Promise<boolean> {
    if (!workspace || !selectedPath || !detail || !dirty) return true;
    if (savePromise.current) return savePromise.current;
    const operation = (async () => {
      if (dirty === "steps") {
        const issue = stepsIssue(steps);
        if (issue) {
          setSaveError(issue);
          return false;
        }
      }
      setSaving(true);
      setSaveError("");
      try {
        const result = dirty === "source"
          ? await caseApi.saveSource(workspace, selectedPath, source)
          : await caseApi.saveSteps(workspace, selectedPath, apiSteps(steps));
        setSource(result.source);
        setDetail(current => current ? { ...current, ...result, steps: result.steps } : current);
        if (dirty === "source") setSteps(draftSteps(result.steps));
        setDirty(null);
        void loadCaseList(true);
        return true;
      } catch (cause) {
        setSaveError(cause instanceof Error ? cause.message : "保存失败");
        return false;
      } finally {
        setSaving(false);
      }
    })();
    savePromise.current = operation;
    try {
      return await operation;
    } finally {
      if (savePromise.current === operation) savePromise.current = null;
    }
  }
  saveRef.current = saveCurrent;

  async function openModal(next: Modal) {
    if (dirty && !(await saveCurrent())) return;
    setModal(next);
  }

  useEffect(() => {
    window.clearTimeout(stepTimer.current);
    if (dirty !== "steps" || !detail || stepsIssue(steps)) return;
    stepTimer.current = window.setTimeout(() => {
      void saveRef.current();
    }, 800);
    return () => window.clearTimeout(stepTimer.current);
  }, [dirty, steps, detail]);

  useEffect(() => {
    const keydown = (event: KeyboardEvent) => {
      if (!event.metaKey || event.key.toLowerCase() !== "s") return;
      event.preventDefault();
      void saveRef.current();
    };
    window.addEventListener("keydown", keydown);
    return () => window.removeEventListener("keydown", keydown);
  }, []);

  async function choosePath(path: string) {
    if (path === selectedPath) return;
    if (dirty && !(await saveCurrent())) return;
    setSelectedPath(path);
  }

  async function switchView(next: "steps" | "code") {
    if (next === view) return;
    if (dirty && !(await saveCurrent())) return;
    setView(next);
  }

  async function checkCase() {
    if (!workspace || !selectedPath || !online) return;
    if (dirty && !(await saveCurrent())) return;
    setModal("check");
    setCheck(undefined);
    setActionError("");
    try {
      setCheck(await caseApi.check(workspace, selectedPath));
    } catch (cause) {
      setActionError(cause instanceof Error ? cause.message : "检查用例失败");
    }
  }

  function pickSelector(index: number) {
    setSelectorStep(index);
  }

  async function recordFrom(index: number) {
    if (dirty && !(await saveCurrent())) return;
    setRecordStep(steps[index]?.index ?? index);
  }

  function applySelector(target: string) {
    if (selectorStep === null) return;
    const selector = parseSelector(target);
    if (!selector) return;
    const next = steps.map((step, index) => index === selectorStep
      ? { ...step, target: stepTarget({ target: "", params: { ...step.params, selector } }), params: { ...step.params, selector } }
      : step);
    setSteps(next);
    setDirty("steps");
    setSelectorStep(null);
  }

  async function recordingFinished(path: string) {
    setRecordStep(null);
    setSelectedPath(path);
    await loadCaseList(true);
    await loadDetail(path);
    setView("steps");
    toast("录制已写入用例", "ok");
  }

  function openImport() {
    setImportOpen(true);
    setImportName("");
    setImportPath("");
    setImportText("");
    setImportError("");
  }

  async function chooseImportFile(file?: File) {
    if (!file) return;
    if (!file.name.endsWith(".vilox.ts")) {
      setImportError("请选择 .vilox.ts 文件");
      return;
    }
    setImportName(file.name);
    setImportPath(`cases/${file.name}`);
    setImportText(await file.text());
    setImportError("");
  }

  async function submitImport() {
    if (!workspace || !online || !importText) return;
    const path = importPath.trim();
    const segments = path.split("/");
    if (!path.endsWith(".vilox.ts") || path.startsWith("/") ||
        segments.some(segment => segment === "" || segment === "." || segment === "..")) {
      setImportError("路径需为工作区内的 .vilox.ts 文件");
      return;
    }
    if (cases.some(item => item.path === path)) {
      setImportError("目标文件已存在，换一个路径。");
      return;
    }
    setImportBusy(true);
    setImportError("");
    try {
      await caseApi.saveSource(workspace, path, importText);
      setImportOpen(false);
      await loadCaseList(true);
      setSelectedPath(path);
      toast("用例已导入", "ok");
    } catch (cause) {
      setImportError(cause instanceof Error ? cause.message : "导入用例失败");
    } finally {
      setImportBusy(false);
    }
  }

  function exportCurrent() {
    if (!detail) return;
    const blob = new Blob([source], { type: "text/typescript;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = detail.path.split("/").pop() || "case.vilox.ts";
    document.body.appendChild(anchor);
    anchor.click();
    anchor.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
    toast("用例已导出", "ok");
  }

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return cases;
    return cases.filter(item =>
      item.path.toLowerCase().includes(needle) ||
      item.title.toLowerCase().includes(needle)
    );
  }, [cases, query]);

  const groups = useMemo(() => {
    const map = new Map<string, CaseSummary[]>();
    for (const item of filtered) {
      const directory = directoryOf(item.path);
      map.set(directory, [...(map.get(directory) ?? []), item]);
    }
    return [...map.entries()].sort(([left], [right]) => left.localeCompare(right));
  }, [filtered]);

  const platforms = (summary?.platforms ?? []) as CasePlatform[];
  const canRun = Boolean(selectedPath && online && detail);
  const runStatusValue = runSummary ? statusBadge(runSummary.status) : runStatus(lastRun);
  const lastRunTime = runSummary
    ? runSummary.finishedAt ?? runSummary.startedAt ?? runSummary.createdAt ?? ""
    : lastRun?.run ? runTime(lastRun.run) : "";

  return (
    <div className="case-page">
      <PageHeader
        title="用例"
        description="按目录浏览用例，在步骤视图里修改线性用例。"
        actions={
          <>
            <Button
              variant="primary"
              icon={<Play size={16} strokeWidth={1.75} />}
              disabled={!canRun}
              disabledReason={!online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined}
              onClick={() => void openModal("run")}
            >运行</Button>
            <Button
              variant="secondary"
              icon={<ShieldCheck size={16} strokeWidth={1.75} />}
              disabled={!canRun}
              disabledReason={!online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined}
              onClick={() => void openModal("qualify")}
            >验证</Button>
            <Menu
              ariaLabel="更多用例操作"
              trigger={<span className="case-more-trigger"><Ellipsis size={16} strokeWidth={1.75} />更多</span>}
              items={[
                { label: "单步调试", onSelect: () => void openModal("debug"), disabledReason: !online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined },
                { label: "版本对比", onSelect: () => void openModal("version"), disabledReason: !online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined },
                { label: "AI 修改", onSelect: () => void openModal("ai"), disabledReason: !online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined },
                { label: "检查用例", onSelect: () => void checkCase(), disabledReason: !online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined },
                { label: "导入用例…", onSelect: openImport, disabledReason: !online ? "引擎未连接" : undefined },
                { label: "导出当前用例", onSelect: exportCurrent, disabledReason: !detail ? "先选择一个用例" : undefined },
              ]}
            />
          </>
        }
      />

      <div className="case-layout">
        <aside className="case-tree-pane" aria-label="用例列表">
          <div className="case-search">
            <Search size={16} strokeWidth={1.75} />
            <input
              type="search"
              value={query}
              placeholder="搜索用例"
              aria-label="搜索用例"
              onChange={event => setQuery(event.target.value)}
            />
          </div>
          <div className="case-tree-scroll">
            {!workspace && (
              <EmptyState
                icon={<Folder size={32} strokeWidth={1.75} />}
                title="还没有工作区"
                description="在左上角工作区菜单里新建一个工作区。"
              />
            )}
            {workspace && !online && (
              <EmptyState
                icon={<Folder size={32} strokeWidth={1.75} />}
                title="引擎未连接"
                description="连接后可浏览工作区里的用例。"
              />
            )}
            {workspace && online && listLoading && <Skeleton lines={8} />}
            {listError && <p className="case-error-text" role="alert">{listError}</p>}
            {workspace && online && !listLoading && !listError && !filtered.length && (
              <EmptyState
                icon={<FileText size={32} strokeWidth={1.75} />}
                title={query ? "没有匹配的用例" : "还没有用例"}
                description={query ? "换一个关键词。" : "在工作区里添加 .vilox.ts 文件。"}
                action={!query && online && workspace ? (
                  <Button size="sm" variant="secondary" icon={<Upload size={16} strokeWidth={1.75} />} onClick={openImport}>
                    导入用例
                  </Button>
                ) : undefined}
              />
            )}
            {groups.map(([directory, items]) => (
              <section className="case-tree-group" key={directory}>
                <h2>{groupLabel(directory)}</h2>
                {items.map(item => (
                  <button
                    type="button"
                    key={item.path}
                    className={"case-tree-row" + (item.path === selectedPath ? " is-selected" : "")}
                    onClick={() => void choosePath(item.path)}
                  >
                    <FileText size={16} strokeWidth={1.75} />
                    <span className="case-tree-copy">
                      <strong>{item.title}</strong>
                      <small>{platformList(item.platforms) || "通用"}</small>
                    </span>
                    {item.verified && <CheckCircle2 className="case-verified" size={15} strokeWidth={2} aria-label="已验证" />}
                  </button>
                ))}
              </section>
            ))}
          </div>
          <footer className="case-tree-footer">
            <span>{filtered.length} 个用例</span>
            <button
              type="button"
              className="case-icon-button"
              aria-label="刷新用例"
              title="刷新用例"
              disabled={!online || listLoading}
              onClick={() => void loadCaseList()}
            >
              <RefreshCw size={16} strokeWidth={1.75} />
            </button>
          </footer>
        </aside>

        <section className="case-main" aria-label="用例详情">
          {detailLoading && <Skeleton lines={12} />}
          {detailError && <p className="case-error-text" role="alert">{detailError}</p>}
          {!detailLoading && !detailError && !detail && (
            <EmptyState
              icon={<FileText size={32} strokeWidth={1.75} />}
              title="选择一个用例"
              description="左侧列表里选择用例查看步骤和源码。"
            />
          )}
          {!detailLoading && detail && (
            <>
              <header className="case-detail-head">
                <div className="case-detail-title">
                  <h2>{summary?.title ?? detail.path.split("/").pop()?.replace(/\.vilox\.ts$/, "") ?? "用例"}</h2>
                  <button
                    type="button"
                    className="case-path"
                    title="复制路径"
                    onClick={() => void navigator.clipboard.writeText(detail.path).then(() => toast("路径已复制", "ok"))}
                  >{detail.path}</button>
                  <div className="case-badges">
                    <Badge tone={summary?.verified ? "ok" : "muted"}>{summary?.verified ? "已验证" : "未验证"}</Badge>
                    {platforms.length ? platforms.map(platform => <Badge key={platform} tone="muted">{platformName(platform)}</Badge>) : <Badge tone="muted">通用</Badge>}
                    <Badge tone={runStatusValue.tone}>{runStatusValue.label}</Badge>
                  </div>
                </div>
                <div className="case-detail-actions">
                  <span className={"case-save-state" + (saveError ? " is-error" : dirty ? " is-dirty" : "")} role="status">
                    {saveError ? "保存失败" : saving ? "保存中…" : dirty ? "未保存" : "已保存"}
                  </span>
                  <SegmentedControl
                    ariaLabel="视图"
                    value={view}
                    onChange={value => void switchView(value as "steps" | "code")}
                    items={[
                      { id: "steps", label: "步骤" },
                      { id: "code", label: "代码" },
                    ]}
                  />
                </div>
              </header>
              {saveError && <p className="case-error-text" role="alert">{saveError}</p>}
              {actionError && <p className="case-error-text" role="alert">{actionError}</p>}
              {!detail.editable && view === "steps" && (
                <p className="case-readonly-note">这个用例包含循环、条件或公共函数，步骤视图只读。请切换到代码视图修改。</p>
              )}
              <div className="case-detail-body">
                {view === "code" ? (
                  <CodeView
                    key={detail.path}
                    value={source}
                    ariaLabel={`${detail.path} 源码`}
                    onChange={value => {
                      setSource(value);
                      setDirty("source");
                    }}
                    onBlur={() => { void saveRef.current(); }}
                    onSave={() => { void saveRef.current(); }}
                  />
                ) : detail.steps ? (
                  <StepsView
                    steps={steps}
                    editable={detail.editable}
                    onChange={value => {
                      setSteps(value);
                      setDirty("steps");
                    }}
                    onPickSelector={pickSelector}
                    onRecordFrom={index => void recordFrom(index)}
                  />
                ) : (
                  <EmptyState
                    icon={<SquareCode size={32} strokeWidth={1.75} />}
                    title="步骤视图不可用"
                    description="这个用例不是顶层线性调用，请切换到代码视图。"
                    action={<Button size="sm" variant="secondary" onClick={() => void switchView("code")}>打开代码视图</Button>}
                  />
                )}
              </div>
            </>
          )}
        </section>

        <aside className="case-properties" aria-label="用例属性">
          {detail ? (
            <>
              <section className="case-property-section">
                <h3>属性</h3>
                <dl className="case-property-list">
                  <div><dt>平台</dt><dd>{platforms.length ? platformList(platforms) : "通用"}</dd></div>
                  <div><dt>状态</dt><dd>{summary?.verified ? "已验证" : "未验证"}</dd></div>
                  <div><dt>步骤</dt><dd>{detail.steps ? `${detail.steps.length} 步` : "代码用例"}</dd></div>
                </dl>
              </section>
              <section className="case-property-section">
                <h3>最近运行</h3>
                {visibleLastRunId ? (
                  <div className="case-last-run">
                    <div>
                      <Badge tone={runStatusValue.tone}>{runStatusValue.label}</Badge>
                      <code>{visibleLastRunId}</code>
                    </div>
                    {lastRunTime && <small>{formatTime(lastRunTime)}</small>}
                    <button type="button" className="case-link" onClick={() => openRun(visibleLastRunId)}>查看运行</button>
                  </div>
                ) : (
                  <p className="case-muted-line">还没有运行记录。</p>
                )}
              </section>
              <section className="case-property-section">
                <h3>基线截图</h3>
                {baselineFile ? (
                  <p className="case-baseline-file"><ImageIcon size={14} strokeWidth={1.75} /><code>{baselineFile}</code></p>
                ) : (
                  <p className="case-muted-line">基线存放在用例同级目录。</p>
                )}
                <Button
                  size="sm"
                  variant="secondary"
                  icon={<ImageIcon size={16} strokeWidth={1.75} />}
                  disabled={!online || !baselineRunId}
                  disabledReason={!baselineRunId ? "这个用例还没有运行记录" : undefined}
                  onClick={() => setModal("baseline")}
                >从运行设置基线</Button>
              </section>
              <section className="case-property-section">
                <h3>操作</h3>
                <div className="case-property-actions">
                  <Button size="sm" variant="secondary" icon={<StepForward size={16} strokeWidth={1.75} />} disabled={!online} disabledReason={!online ? "引擎未连接" : undefined} onClick={() => void openModal("debug")}>单步调试</Button>
                  <Button size="sm" variant="secondary" icon={<FileClock size={16} strokeWidth={1.75} />} disabled={!online} disabledReason={!online ? "引擎未连接" : undefined} onClick={() => void openModal("version")}>版本对比</Button>
                  <Button size="sm" variant="secondary" icon={<Sparkles size={16} strokeWidth={1.75} />} disabled={!online} disabledReason={!online ? "引擎未连接" : undefined} onClick={() => void openModal("ai")}>AI 修改</Button>
                  <Button size="sm" variant="ghost" disabled={!online} disabledReason={!online ? "引擎未连接" : undefined} onClick={() => void checkCase()}>检查用例</Button>
                </div>
              </section>
              {activeRunId && (
                <section className="case-property-section case-active-run">
                  <h3>本次运行</h3>
                  <code>{activeRunId}</code>
                  <button type="button" className="case-link" onClick={() => openRun(activeRunId)}>打开运行页</button>
                </section>
              )}
            </>
          ) : (
            <p className="case-muted-line">选择用例后显示属性。</p>
          )}
        </aside>
      </div>

      {detail && (
        <>
          <RunDrawer
            open={modal === "run" || modal === "qualify"}
            onClose={() => setModal(null)}
            workspace={workspace}
            path={detail.path}
            platforms={platforms}
            devices={devices}
            online={online}
            mode={modal === "qualify" ? "qualify" : "run"}
            onStarted={runId => {
              setActiveRunId(runId);
              toast(modal === "qualify" ? "验证已开始" : "运行已开始", "ok");
              void loadCaseList(true);
              void refreshRuns();
            }}
          />
          <Drawer open={modal === "debug"} onClose={() => setModal(null)} title="单步调试" width={520}>
            <Debug path={detail.path} platforms={platforms} />
          </Drawer>
          <AiTaskDrawer
            open={modal === "ai"}
            onClose={() => setModal(null)}
            workspace={workspace}
            path={detail.path}
            source={source}
            online={online}
            onStarted={() => {
              toast("修改任务已开始", "ok");
              void loadCaseList(true);
              void refreshRuns();
            }}
          />
          <VersionDrawer
            open={modal === "version"}
            onClose={() => setModal(null)}
            workspace={workspace}
            path={detail.path}
            source={source}
            online={online}
          />
          <BaselineDialog
            open={modal === "baseline"}
            onClose={() => setModal(null)}
            workspace={workspace}
            path={detail.path}
            runId={baselineRunId}
            online={online}
            onSaved={file => {
              setBaselineFile(file);
              toast("已设为基线", "ok");
            }}
          />
          <SelectorPicker
            open={selectorStep !== null}
            onClose={() => setSelectorStep(null)}
            workspace={workspace}
            online={online}
            devices={devices}
            stepLabel={selectorStep === null ? "" : `第 ${selectorStep + 1} 步`}
            onSelect={applySelector}
          />
          <RecordingDrawer
            open={recordStep !== null}
            onClose={() => setRecordStep(null)}
            workspace={workspace}
            online={online}
            devices={devices}
            path={detail.path}
            fromStep={recordStep ?? undefined}
            onFinished={(path) => void recordingFinished(path)}
            subscribeEngineEvents={studio.subscribeEngineEvents}
          />
          <Dialog
            open={modal === "check"}
            onClose={() => setModal(null)}
            title="检查用例"
            footer={<Button variant="secondary" onClick={() => setModal(null)}>关闭</Button>}
          >
            <div className="case-dialog-stack">
              {!check && !actionError && <Skeleton lines={3} />}
              {actionError && <p className="case-error-text" role="alert">{actionError}</p>}
              {check?.ok && <p className="case-ok-text"><CheckCircle2 size={16} strokeWidth={1.75} /> 用例检查通过。</p>}
              {check && !check.ok && (
                <ul className="case-check-errors">
                  {check.errors.map((error, index) => (
                    <li key={index}>
                      <span>第 {error.line} 行</span>
                      <code>{error.message}</code>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </Dialog>
        </>
      )}

      <Dialog
        open={importOpen}
        onClose={() => setImportOpen(false)}
        title="导入用例"
        footer={
          <>
            <Button variant="ghost" onClick={() => setImportOpen(false)}>取消</Button>
            <Button
              variant="primary"
              disabled={importBusy || !importText}
              disabledReason={!importText ? "先选择用例文件" : undefined}
              onClick={() => void submitImport()}
            >
              {importBusy ? "…" : "导入"}
            </Button>
          </>
        }
      >
        <div className="case-dialog-stack">
          <input
            ref={importFile}
            type="file"
            accept=".ts"
            hidden
            onChange={event => void chooseImportFile(event.target.files?.[0])}
          />
          <div className="case-import-file">
            <Button
              size="sm"
              variant="secondary"
              icon={<Upload size={16} strokeWidth={1.75} />}
              onClick={() => importFile.current?.click()}
            >
              选择文件
            </Button>
            <span>{importName || "未选择 .vilox.ts 文件"}</span>
          </div>
          <Field
            label="目标路径"
            hint="保存到工作区，例如 cases/login.vilox.ts。"
          >
            <Input
              value={importPath}
              placeholder="cases/example.vilox.ts"
              onChange={event => setImportPath(event.target.value)}
            />
          </Field>
          {importError && <p className="case-error-text" role="alert">{importError}</p>}
        </div>
      </Dialog>
    </div>
  );
}

export function Cases() {
  return <CasesPage />;
}
