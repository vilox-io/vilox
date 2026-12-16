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
  Upload,
} from "lucide-react";
import {
  Badge,
  Button,
  Dialog,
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
import { caseApi, type CaseCheck, type CaseDetail, type CasePlatform, type CaseSummary, type DeviceLite } from "./cases/api";
import { platformLabel } from "../device-display";
import { runStatus } from "../studio-state";
import { AiTaskDrawer, type ExplorationDraft } from "./cases/AiTaskDrawer";
import { CaseCenter } from "./cases/CaseCenter";
import { BaselineDialog } from "./cases/BaselineDialog";
import { CodeView } from "./cases/CodeView";
import { RecordingDrawer } from "./cases/RecordingDrawer";
import { RunDrawer } from "./cases/RunDrawer";
import { VersionDrawer } from "./cases/VersionDrawer";
import { ResizeHandle, usePanelResize } from "../resizable";
import "./cases/cases.css";

type Modal = "run" | "qualify" | "record" | "ai" | "version" | "baseline" | "check";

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

function platformList(platforms: string[]) {
  return platforms.map(platform => platformLabel(platform)).join(" · ");
}

function draftCasePath(existing: CaseSummary[]) {
  const now = new Date();
  const pad = (value: number) => String(value).padStart(2, "0");
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
  const base = `cases/exploration-${stamp}`;
  let path = `${base}.vilox.ts`;
  for (let suffix = 2; existing.some(item => item.path === path); suffix += 1) {
    path = `${base}-${suffix}.vilox.ts`;
  }
  return path;
}

export default function CasesPage() {
  const studio = useStudio();
  const { workspace, online, openRun, refreshRuns } = studio;
  const devices = studio.devices as unknown as DeviceLite[];
  const casesTab = studio.route.casesTab ?? "mine";

  function selectTab(next: "mine" | "discover") {
    studio.navigate("cases", { casesTab: next });
  }

  const [cases, setCases] = useState<CaseSummary[]>([]);
  const [listLoading, setListLoading] = useState(false);
  const [listError, setListError] = useState("");
  const [query, setQuery] = useState("");
  const [selectedPath, setSelectedPath] = useState("");
  const [detail, setDetail] = useState<CaseDetail>();
  const [source, setSource] = useState("");
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [modal, setModal] = useState<Modal | null>(null);
  const [check, setCheck] = useState<CaseCheck>();
  const [baselineFile, setBaselineFile] = useState("");
  const [activeRunId, setActiveRunId] = useState("");
  const [actionError, setActionError] = useState("");
  const [importOpen, setImportOpen] = useState(false);
  const [importName, setImportName] = useState("");
  const [importPath, setImportPath] = useState("");
  const [importText, setImportText] = useState("");
  const [importError, setImportError] = useState("");
  const [importBusy, setImportBusy] = useState(false);

  const listVisit = useRef(0);
  const detailVisit = useRef(0);
  const selectedRow = useRef<HTMLButtonElement>(null);
  const editor = useRef({ workspace, dirty, saving });
  editor.current = { workspace, dirty, saving };
  const editorSource = useRef(source);
  editorSource.current = source;

  useEffect(() => {
    if (!dirty && !saving) return;
    function warnOnClose(event: BeforeUnloadEvent) {
      event.preventDefault();
      event.returnValue = true;
    }
    window.addEventListener("beforeunload", warnOnClose);
    return () => window.removeEventListener("beforeunload", warnOnClose);
  }, [dirty, saving]);

  const saveRef = useRef<() => Promise<boolean>>(async () => true);
  const savePromise = useRef<Promise<boolean> | null>(null);
  const importFile = useRef<HTMLInputElement>(null);

  // 三栏工作台:用例列表 / 编辑器 / 属性,左右栏宽都可拖拽记忆,左栏拖到
  // 阈值以下吸附成纯图标列。和设备页同一套手势,同一个 resizable。
  const leftPanel = usePanelResize({
    storageKey: "vilox:panel:cases:left",
    defaultWidth: 320,
    min: 220,
    max: 460,
    snapBelow: 170,
    collapsedWidth: 64,
  });
  const rightPanel = usePanelResize({
    storageKey: "vilox:panel:cases:right",
    defaultWidth: 272,
    min: 220,
    max: 420,
    side: "right",
  });
  const engineOffline = Boolean(workspace && !online);
  const caseListCollapsed = leftPanel.collapsed && !engineOffline;
  const caseListWidth = engineOffline && leftPanel.collapsed
    ? 320
    : leftPanel.width;

  const loadCaseList = useCallback(async (quiet = false, installedPackageId?: string) => {
    if (workspace !== editor.current.workspace) return;
    const visit = ++listVisit.current;
    if (!workspace || !online) {
      setCases([]);
      setListError("");
      setListLoading(false);
      return;
    }
    if (!quiet) setListLoading(true);
    setListError("");
    try {
      const value = await caseApi.list(workspace);
      if (visit !== listVisit.current) return;
      const items = Array.isArray(value) ? value : [];
      setCases(items);
      if (installedPackageId && !editor.current.dirty && !editor.current.saving) {
        const installed = items.find(item => item.packageId === installedPackageId);
        if (installed) setSelectedPath(installed.path);
      }
    } catch (cause) {
      if (visit !== listVisit.current) return;
      setListError(cause instanceof Error ? cause.message : "读取用例失败");
      if (!quiet && !installedPackageId) setCases([]);
    } finally {
      if (visit === listVisit.current) setListLoading(false);
    }
  }, [workspace, online]);

  useEffect(() => {
    void loadCaseList(false, studio.route.casePackage);
    return () => { listVisit.current++; };
  }, [loadCaseList, studio.route.casePackage]);

  function showInstalledCase(packageId: string) {
    if (workspace !== editor.current.workspace) return;
    setQuery("");
    void loadCaseList(false, packageId);
    selectTab("mine");
  }

  useEffect(() => {
    selectedRow.current?.scrollIntoView({ block: "nearest" });
  }, [casesTab, selectedPath]);

  useEffect(() => {
    if (!cases.length) {
      if (!listLoading) {
        setSelectedPath("");
        setDetail(undefined);
        setSource("");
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
      setDetail(value);
      setSource(value.source);
      setDirty(false);
      setBaselineFile("");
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
  }, [selectedPath, workspace]);

  const summary = cases.find(item => item.path === selectedPath);
  const lastRunId = summary?.lastRunId;
  const runsForCase = selectedPath
    ? studio.runs.filter(run => run.cases.includes(selectedPath))
    : [];
  const latestRunId = (runsForCase.find(run => run.status !== "running" && run.status !== "queued") ?? runsForCase[0])?.runId ?? "";
  const visibleLastRunId = activeRunId || latestRunId || lastRunId || "";
  const baselineRunId = latestRunId || lastRunId || "";
  const runSummary = studio.runs.find(run => run.runId === visibleLastRunId);

  async function saveCurrent(): Promise<boolean> {
    if (!workspace || !selectedPath || !detail || !dirty) return true;
    if (savePromise.current) return savePromise.current;
    const operation = (async () => {
      setSaving(true);
      setSaveError("");
      try {
        const result = await caseApi.saveSource(workspace, selectedPath, source);
        // A later edit may have arrived while the previous save was in flight.
        if (editorSource.current !== source) return false;
        setSource(result.source);
        setDetail(current => current ? result : current);
        setDirty(false);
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

  async function configureCaseSource() {
    if (dirty && !(await saveCurrent())) {
      selectTab("mine");
      return;
    }
    studio.navigate("extensions", { extensionTab: "sources" });
  }

  async function askVilox() {
    if (!workspace || !detail || detail.path !== selectedPath) return;
    const workspaceId = workspace;
    const path = detail.path;
    const returnHash = window.location.hash;
    if (dirty && !(await saveCurrent())) return;
    if (workspaceId !== editor.current.workspace) return;
    try {
      window.sessionStorage.setItem(`vilox:ask:${workspaceId}`, JSON.stringify({
        text: `帮我看看用例 ${path}`,
        returnHash,
      }));
    } catch {
      toast("无法把当前用例带入首页会话", "err");
      return;
    }
    studio.navigate("overview");
  }

  async function openModal(next: Modal) {
    if (dirty && !(await saveCurrent())) return;
    setModal(next);
  }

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

  async function recordingFinished(path: string) {
    setSelectedPath(path);
    await loadCaseList(true);
    await loadDetail(path);
    toast("录制已写入用例", "ok");
  }

  function openImport() {
    setImportOpen(true);
    setImportName("");
    setImportPath("");
    setImportText("");
    setImportError("");
  }

  function importDraft(draft: ExplorationDraft) {
    if (!workspace || !online || workspace !== editor.current.workspace) return;
    const path = draftCasePath(cases);
    setImportOpen(true);
    setImportName(path.split("/").pop() ?? "探索动作草稿.vilox.ts");
    setImportPath(path);
    setImportText(draft.source);
    setImportError("");
    setModal(null);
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
    if (!workspace || !online || !importText || importBusy) return;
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
      if (dirty && !(await saveCurrent())) {
        setImportError("当前用例未保存，已取消导入。");
        return;
      }
      if (workspace !== editor.current.workspace) return;
      await caseApi.saveSource(workspace, path, importText);
      if (workspace !== editor.current.workspace) return;
      setImportOpen(false);
      await loadCaseList(true);
      if (workspace !== editor.current.workspace) return;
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
  const emptyWorkspace = workspace && online && !listLoading && !listError && !cases.length;
  const canRun = Boolean(selectedPath && online && detail);
  const recordingSteps = detail?.path === selectedPath && detail.editable ? detail.steps : undefined;
  const runStatusValue = runSummary ? runStatus(runSummary.status) : { tone: "muted" as const, label: "未运行" };
  const lastRunTime = runSummary ? runSummary.finishedAt ?? runSummary.startedAt ?? runSummary.createdAt ?? "" : "";

  return (
    <div className="case-page">
      <PageHeader
        title="用例"
        actions={
          casesTab === "mine" && <>
            <Button
              variant="primary"
              size="sm"
              icon={<Play size={15} strokeWidth={1.75} />}
              disabled={!canRun}
              disabledReason={!online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined}
              onClick={() => void openModal("run")}
            >运行</Button>
            <Button
              variant="secondary"
              size="sm"
              icon={<ShieldCheck size={15} strokeWidth={1.75} />}
              disabled={!canRun}
              disabledReason={!online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined}
              onClick={() => void openModal("qualify")}
            >验证</Button>
            <Button
              variant="secondary"
              size="sm"
              icon={<Sparkles size={15} strokeWidth={1.75} />}
              disabled={!detail || detail.path !== selectedPath}
              disabledReason={!selectedPath ? "先选择一个用例" : detailLoading ? "正在读取用例" : undefined}
              onClick={() => void askVilox()}
            >问 Vilox</Button>
            <Menu
              ariaLabel="更多用例操作"
              trigger={<span className="case-more-trigger"><Ellipsis size={16} strokeWidth={1.75} />更多</span>}
              items={[
                { label: "版本对比", onSelect: () => void openModal("version"), disabledReason: !online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined },
                { label: "AI 修改", onSelect: () => void openModal("ai"), disabledReason: !online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined },
                { label: "检查用例", onSelect: () => void checkCase(), disabledReason: !online ? "引擎未连接" : !selectedPath ? "先选择一个用例" : undefined },
                {
                  label: "补录操作",
                  onSelect: () => void openModal("record"),
                  disabledReason: !online ? "引擎未连接" : !detail ? "先选择一个用例" : !recordingSteps?.length ? "用例没有可补录的线性操作" : undefined,
                },
                { label: "导入用例…", onSelect: openImport, disabledReason: !online ? "引擎未连接" : undefined },
                { label: "导出当前用例", onSelect: exportCurrent, disabledReason: !detail ? "先选择一个用例" : undefined },
              ]}
            />
          </>
        }
      />

      <div className="case-tabbar">
        <SegmentedControl
          items={[
            { id: "mine", label: "我的用例" },
            { id: "discover", label: "发现" },
          ]}
          value={casesTab}
          onChange={value => selectTab(value as "mine" | "discover")}
        />
      </div>

      {casesTab === "discover" && (
        <CaseCenter
          key={workspace}
          workspace={workspace}
          online={online}
          onConfigure={() => void configureCaseSource()}
          onInstalled={showInstalledCase}
        />
      )}

      {casesTab === "mine" && <div className="case-layout">
        <aside
          className={"case-tree-pane" + (caseListCollapsed ? " is-icon-collapsed" : "")}
          aria-label="用例列表"
          style={{ width: caseListWidth, flex: "0 0 auto" }}
        >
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
                    ref={item.path === selectedPath ? selectedRow : undefined}
                    className={"case-tree-row" + (item.path === selectedPath ? " is-selected" : "")}
                    onClick={() => void choosePath(item.path)}
                  >
                    <FileText size={16} strokeWidth={1.75} />
                    <span className="case-tree-copy">
                      <strong title={item.title}>{item.title}</strong>
                      <small title={platformList(item.platforms) || "通用"}>{platformList(item.platforms) || "通用"}</small>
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
        {!engineOffline && (
          <ResizeHandle handleProps={leftPanel.handleProps} dragging={leftPanel.dragging} />
        )}

        <section className="case-main" aria-label="用例详情">
          {detailLoading && <Skeleton lines={12} />}
          {detailError && <p className="case-error-text" role="alert">{detailError}</p>}
          {emptyWorkspace && (
            <EmptyState
              icon={<FileText size={32} strokeWidth={1.75} />}
              title="从目录源安装用例"
              description="在「发现」中浏览当前工作区可用的用例。"
              action={<Button variant="primary" onClick={() => selectTab("discover")}>发现用例</Button>}
            />
          )}
          {!emptyWorkspace && !listLoading && !detailLoading && !detailError && !detail && (
            <EmptyState
              icon={<FileText size={32} strokeWidth={1.75} />}
              title={online ? "选择一个用例" : "连接后查看用例"}
              description={online ? "从左侧列表选择用例查看源码。" : "连接后可浏览工作区里的用例。"}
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
                    {platforms.length ? platforms.map(platform => <Badge key={platform} tone="muted">{platformLabel(platform)}</Badge>) : <Badge tone="muted">通用</Badge>}
                    <Badge tone={runStatusValue.tone}>{runStatusValue.label}</Badge>
                  </div>
                </div>
                <span className={"case-save-state" + (saveError ? " is-error" : dirty ? " is-dirty" : "")} role="status">
                  {saveError ? "保存失败" : saving ? "保存中…" : dirty ? "未保存" : "已保存"}
                </span>
              </header>
              {saveError && <p className="case-error-text" role="alert">{saveError}</p>}
              {actionError && <p className="case-error-text" role="alert">{actionError}</p>}
              <div className="case-detail-body">
                <CodeView
                  key={detail.path}
                  value={source}
                  ariaLabel={`${detail.path} 源码`}
                  onChange={value => {
                    setSource(value);
                    setDirty(true);
                  }}
                  onBlur={() => { void saveRef.current(); }}
                  onSave={() => { void saveRef.current(); }}
                />
              </div>
            </>
          )}
        </section>

        <ResizeHandle handleProps={rightPanel.handleProps} dragging={rightPanel.dragging} />
        <aside
          className="case-properties"
          aria-label="用例属性"
          style={{ width: rightPanel.width, flex: "0 0 auto" }}
        >
          {detail ? (
            <>
              <section className="case-property-section">
                <h3>属性</h3>
                <dl className="case-property-list">
                  <div><dt>平台</dt><dd>{platforms.length ? platformList(platforms) : "通用"}</dd></div>
                  <div><dt>状态</dt><dd>{summary?.verified ? "已验证" : "未验证"}</dd></div>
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
      </div>}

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
            onImportDraft={importDraft}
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
          <RecordingDrawer
            open={modal === "record"}
            onClose={() => setModal(null)}
            workspace={workspace}
            online={online}
            devices={devices}
            path={detail.path}
            steps={recordingSteps ?? []}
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
