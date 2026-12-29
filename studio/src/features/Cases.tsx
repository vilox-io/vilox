import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CheckCircle2,
  Ellipsis,
  FileClock,
  FileText,
  Folder,
  Image,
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
  Select,
  Skeleton,
  toast,
} from "../ui";
import { useStudio } from "../StudioContext";
import { StudioError } from "../bridge";
import { routeHash, routeTarget } from "../navigation";
import { caseRunSelector } from "../run-submission";
import { caseApi, type CaseCheck, type CaseDetail, type CasePlatform, type CaseSummary, type DeviceLite } from "./cases/api";
import { platformLabel } from "../device-display";
import { runStatus } from "../studio-state";
import { AiTaskDrawer, type ExplorationDraft } from "./cases/AiTaskDrawer";
import { CaseCenter, type CasePlanAction } from "./cases/CaseCenter";
import { CodeView, type CodeViewHandle } from "./cases/CodeView";
import { RecordingDrawer } from "./cases/RecordingDrawer";
import { RunDrawer } from "./cases/RunDrawer";
import { VersionDrawer } from "./cases/VersionDrawer";
import { VisualChecksPanel, caseMissingPlatforms } from "./cases/VisualChecks";
import { PublishWizard } from "./publish/PublishWizard";
import type { Workspace } from "../generated/protocol";
import { ResizeHandle, usePanelResize } from "../resizable";
import "./cases/cases.css";

type Modal = "visual" | "run" | "qualify" | "authoring" | "record" | "ai" | "version" | "check" | "publish";

interface ScopedCase extends CaseSummary {
  workspaceId: string;
}

interface CaseIdentity {
  testId?: string;
  workspaceId: string;
  path: string;
}

interface CaseAskSnapshot {
  workspaceId: string;
  path: string;
  testId: string;
  title: string;
  appId: string;
  appName: string;
  selector: string;
}

interface WorkspaceApplication {
  id: string;
  name: string;
  targets?: Record<string, string>;
}

type WorkspaceWithApplications = {
  workspaceId: string;
  name: string;
  apps?: Record<string, string>;
  appId?: string;
  applications?: WorkspaceApplication[];
};

interface CaseAppOption {
  key: string;
  appId: string;
  name: string;
  label: string;
}

const ALL_APPS = "__all_apps__";
const ALL_PLATFORMS = "__all_platforms__";

function caseKey(item: CaseIdentity) {
  return `${item.workspaceId}\u0000${caseRunSelector(item)}`;
}

function caseAskPrompt(snapshot: CaseAskSnapshot) {
  return [
    "请结合当前工作区的用例源码，只针对我选中的测试解释并给出下一步建议。",
    `工作区 ID：${snapshot.workspaceId}`,
    `应用：${snapshot.appName}`,
    `应用 ID：${snapshot.appId}`,
    `用例文件：${snapshot.path}`,
    `测试标题：${snapshot.title}`,
    `测试 ID：${snapshot.testId}`,
    `运行选择器：${snapshot.selector}`,
  ].join("\n");
}

function caseReturnHash(workspaceId: string, casePath: string, caseTestId?: string) {
  return routeHash("cases", { workspaceId, casesTab: "mine", casePath, caseTestId });
}

function replaceCaseRouteSelection(workspaceId: string, path: string, testId?: string) {
  const route = routeTarget(window.location.hash);
  if (route.page !== "cases" || route.casesTab === "discover") return;
  if (route.workspaceId && route.workspaceId !== workspaceId) return;
  const next = caseReturnHash(workspaceId, path, testId);
  if (next !== window.location.hash) window.history.replaceState(null, "", next);
}

function workspaceAppId(workspace?: WorkspaceWithApplications) {
  return typeof workspace?.appId === "string" ? workspace.appId.trim() : "";
}

function logicalAppKey(
  item: Pick<CaseSummary, "appId" | "workspaceId">,
  workspace?: WorkspaceWithApplications,
) {
  return item.appId?.trim()
    || workspaceAppId(workspace)
    || item.workspaceId?.trim()
    || workspace?.workspaceId?.trim()
    || "";
}

function appDefinitions(workspace?: WorkspaceWithApplications) {
  const apps = new Map<string, { key: string; appId: string; name: string }>();
  if (!workspace) return apps;
  for (const app of workspace.applications ?? []) {
    const id = app?.id?.trim();
    if (!id) continue;
    apps.set(id, {
      key: id,
      appId: id,
      name: app?.name?.trim() || id,
    });
  }
  const defaultAppId = workspaceAppId(workspace);
  if (defaultAppId) {
    const existing = apps.get(defaultAppId);
    apps.set(defaultAppId, {
      key: defaultAppId,
      appId: defaultAppId,
      name: existing?.name || workspace.name?.trim() || defaultAppId,
    });
  } else if (!apps.size) {
    apps.set(workspace.workspaceId, {
      key: workspace.workspaceId,
      appId: "",
      name: workspace.name?.trim() || "未命名应用",
    });
  }
  return apps;
}

function scopedCases(items: CaseSummary[], workspaceId: string): ScopedCase[] {
  if (!workspaceId) return [];
  return items.flatMap(item => {
    const owner = item.workspaceId?.trim();
    if (owner && owner !== workspaceId) return [];
    return [{ ...item, workspaceId }];
  });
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

function platformList(platforms: string[]) {
  return platforms.map(platform => platformLabel(platform)).join(" · ");
}

function matchesPlatform(item: Pick<CaseSummary, "platforms">, filter: string) {
  if (filter === ALL_PLATFORMS) return true;
  const platforms = (item.platforms ?? []).map(platform => platform.trim()).filter(Boolean);
  return !platforms.length || platforms.includes(filter);
}

function draftCasePath(existing: ScopedCase[]) {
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

interface CasesProps {
  onOpenSession?: (id: string, workspaceId: string) => void;
}

export default function CasesPage({ onOpenSession }: CasesProps) {
  const studio = useStudio();
  const { workspace, online, refreshRuns } = studio;
  const currentWorkspace = studio.workspaceInfo as WorkspaceWithApplications | undefined;
  const devices = studio.devices as unknown as DeviceLite[];
  const casesTab = studio.route.casesTab ?? "mine";
  const routePackage = studio.route.casePackage;
  const route = routeTarget(window.location.hash);
  const caseRoutePath = route.casePath ?? "";
  const caseRouteTestId = route.caseTestId ?? "";

  async function selectTab(next: "mine" | "discover") {
    if (next === "discover" && (saveError || !(await saveCurrent()))) return;
    if (!alive.current || workspace !== editor.current.workspace) return;
    studio.navigate("cases", { casesTab: next });
  }

  const [cases, setCases] = useState<ScopedCase[]>([]);
  const [listLoading, setListLoading] = useState(false);
  const [listSettled, setListSettled] = useState("");
  const [listError, setListError] = useState("");
  const [routeNotice, setRouteNotice] = useState("");
  const [query, setQuery] = useState("");
  const [appFilter, setAppFilter] = useState(ALL_APPS);
  const [platformFilter, setPlatformFilter] = useState(ALL_PLATFORMS);
  const [missingOnly, setMissingOnly] = useState(false);
  const [selected, setSelected] = useState<CaseIdentity | null>(null);
  const [detailRecord, setDetailRecord] = useState<{ workspaceId: string; detail: CaseDetail }>();
  const [source, setSource] = useState("");
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState("");
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [modal, setModal] = useState<Modal | null>(null);
  const [check, setCheck] = useState<CaseCheck>();
  const [activeRunId, setActiveRunId] = useState("");
  const [actionError, setActionError] = useState("");
  const [importOpen, setImportOpen] = useState(false);
  const [importName, setImportName] = useState("");
  const [importPath, setImportPath] = useState("");
  const [importText, setImportText] = useState("");
  const [importWorkspace, setImportWorkspace] = useState("");
  const [importRequest, setImportRequest] = useState<ExplorationDraft["draftRequest"]>();
  const [importMode, setImportMode] = useState<"file" | "draft">("file");
  const [importError, setImportError] = useState("");
  const [importBusy, setImportBusy] = useState(false);
  const [importSavedPath, setImportSavedPath] = useState("");
  const [importCheck, setImportCheck] = useState<CaseCheck>();
  const [importCheckError, setImportCheckError] = useState("");
  const [importChecking, setImportChecking] = useState(false);

  const listVisit = useRef(0);
  const detailVisit = useRef(0);
  const checkVisit = useRef(0);
  const importVisit = useRef(0);
  const importBusyRef = useRef(false);
  const alive = useRef(true);
  const listErrorRef = useRef("");
  const handledPackageRoute = useRef("");
  const handledCaseRoute = useRef("");
  const selectionIntent = useRef("");
  const selectedRow = useRef<HTMLButtonElement>(null);
  const casesRef = useRef<ScopedCase[]>([]);
  const rememberedSelection = useRef<{
    workspaceId: string;
    path: string;
    testId?: string;
    index: number;
  } | null>(null);
  const workspaceCases = useMemo(
    () => cases.filter(item => item.workspaceId === workspace),
    [cases, workspace],
  );
  casesRef.current = workspaceCases;
  const currentSelected = selected && selected.workspaceId === workspace ? selected : null;
  const selectedWorkspace = currentSelected?.workspaceId ?? "";
  const selectedPath = currentSelected?.path ?? "";
  const selectedKey = currentSelected ? caseKey(currentSelected) : "";
  const selectedFileKey = selectedWorkspace && selectedPath
    ? `${selectedWorkspace}\u0000${selectedPath}`
    : "";
  const detail = currentSelected
    && detailRecord
    && detailRecord.workspaceId === selectedWorkspace
    && detailRecord.detail.path === selectedPath
    ? detailRecord.detail
    : undefined;
  const selectedFileCases = workspaceCases.filter(item =>
    item.workspaceId === selectedWorkspace && item.path === selectedPath
  );
  const selectedMatchIndex = selectedFileCases.findIndex(item => caseKey(item) === selectedKey);
  const remembered = rememberedSelection.current;
  const selectedFileIndex = selectedMatchIndex >= 0
    ? selectedMatchIndex
    : remembered?.workspaceId === selectedWorkspace && remembered?.path === selectedPath
      ? remembered.index
      : 0;
  const editor = useRef({
    workspace,
    selectedWorkspace,
    selectedPath,
    selectedTestId: currentSelected?.testId,
    selectedIndex: selectedFileIndex,
    detailPath: detail?.path ?? "",
    version: detail?.version ?? "",
    dirty,
    saving,
  });
  editor.current = {
    workspace,
    selectedWorkspace,
    selectedPath,
    selectedTestId: currentSelected?.testId,
    selectedIndex: selectedFileIndex,
    detailPath: detail?.path ?? "",
    version: detail?.version ?? "",
    dirty,
    saving,
  };
  const editorSource = useRef(source);
  editorSource.current = source;

  useEffect(() => {
    alive.current = true;
    return () => { alive.current = false; };
  }, []);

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
  const savePromise = useRef<{
    workspaceId: string;
    path: string;
    promise: Promise<boolean>;
  } | null>(null);
  const importFile = useRef<HTMLInputElement>(null);
  const codeEditor = useRef<CodeViewHandle>(null);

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
  const engineOffline = !online;
  const caseListCollapsed = leftPanel.collapsed && !engineOffline;
  const caseListWidth = engineOffline && leftPanel.collapsed
    ? 320
    : leftPanel.width;

  const appOptions = useMemo<CaseAppOption[]>(() => {
    const map = appDefinitions(currentWorkspace);
    const defaultAppId = workspaceAppId(currentWorkspace);
    for (const item of workspaceCases) {
      const key = logicalAppKey(item, currentWorkspace);
      if (!key) continue;
      if (!map.has(key)) {
        map.set(key, {
          key,
          appId: item.appId?.trim() || (defaultAppId && key === defaultAppId ? defaultAppId : ""),
          name: item.appName?.trim() || key,
        });
      } else if (!map.get(key)?.name) {
        map.set(key, {
          key,
          appId: item.appId?.trim() || defaultAppId,
          name: item.appName?.trim() || key,
        });
      }
    }
    if (
      currentWorkspace
      && !defaultAppId
      && workspaceCases.length > 0
      && !(currentWorkspace.applications ?? []).some(
        app => app?.id?.trim() === currentWorkspace.workspaceId
      )
      && !workspaceCases.some(item =>
        logicalAppKey(item, currentWorkspace) === currentWorkspace.workspaceId
      )
    ) {
      map.delete(currentWorkspace.workspaceId);
    }
    const items = [...map.values()].sort((left, right) =>
      left.name.localeCompare(right.name, "zh-CN") || left.key.localeCompare(right.key)
    );
    const nameCounts = new Map<string, number>();
    for (const item of items) {
      nameCounts.set(item.name, (nameCounts.get(item.name) ?? 0) + 1);
    }
    return items.map(item => ({
      ...item,
      label: (nameCounts.get(item.name) ?? 0) > 1 && item.appId
        ? `${item.name} · ${item.appId}`
        : item.name,
    }));
  }, [currentWorkspace, workspaceCases]);

  const appLabelByKey = useMemo(
    () => new Map(appOptions.map(item => [item.key, item.label])),
    [appOptions],
  );

  const platformOptions = useMemo(() => {
    const values = new Set<string>(["android", "ios", "harmony"]);
    for (const item of workspaceCases) {
      for (const platform of item.platforms ?? []) {
        const value = platform.trim();
        if (value) values.add(value);
      }
    }
    return [...values];
  }, [workspaceCases]);

  const appScopedCases = useMemo(() => {
    if (appFilter === ALL_APPS) return workspaceCases;
    return workspaceCases.filter(item => logicalAppKey(item, currentWorkspace) === appFilter);
  }, [appFilter, currentWorkspace, workspaceCases]);

  const platformScopedCases = useMemo(
    () => appScopedCases.filter(item => matchesPlatform(item, platformFilter)),
    [appScopedCases, platformFilter],
  );

  const imageScopedCases = useMemo(
    () => missingOnly
      ? platformScopedCases.filter(item => caseMissingPlatforms(item)
        .some(platform => platformFilter === ALL_PLATFORMS || platformFilter === platform))
      : platformScopedCases,
    [platformScopedCases, platformFilter, missingOnly],
  );

  const filtered = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return imageScopedCases;
    return imageScopedCases.filter(item => {
      const appKey = logicalAppKey(item, currentWorkspace);
      const haystack = [
        item.path,
        item.title,
        item.testId,
        ...(item.visualChecks ?? []).flatMap(check => [check.reference, check.obligationId]),
        item.appId,
        item.appName,
        appLabelByKey.get(appKey),
        directoryOf(item.path),
        groupLabel(directoryOf(item.path)),
        ...(item.platforms ?? []),
        ...(item.platforms ?? []).map(platformLabel),
      ].filter(Boolean).join(" ").toLowerCase();
      return haystack.includes(needle);
    });
  }, [appLabelByKey, currentWorkspace, imageScopedCases, query]);

  const groups = useMemo(() => {
    const byApp = new Map<string, Map<string, ScopedCase[]>>();
    for (const item of filtered) {
      const appKey = logicalAppKey(item, currentWorkspace);
      const directory = directoryOf(item.path);
      const directories = byApp.get(appKey) ?? new Map<string, ScopedCase[]>();
      if (!directories.has(directory)) directories.set(directory, []);
      directories.get(directory)!.push(item);
      byApp.set(appKey, directories);
    }
    return [...byApp.entries()]
      .map(([key, directories]) => ({
        key,
        label: appLabelByKey.get(key) || key || "未命名应用",
        total: [...directories.values()].reduce((sum, items) => sum + items.length, 0),
        directories: [...directories.entries()]
          .sort(([left], [right]) => left.localeCompare(right))
          .map(([directory, items]) => ({
            directory,
            label: groupLabel(directory),
            items: [...items].sort((left, right) =>
              left.title.localeCompare(right.title, "zh-CN") || left.path.localeCompare(right.path)
            ),
          })),
      }))
      .sort((left, right) =>
        left.label.localeCompare(right.label, "zh-CN") || left.key.localeCompare(right.key)
      );
  }, [appLabelByKey, currentWorkspace, filtered]);

  const loadCaseList = useCallback(async (quiet = false): Promise<ScopedCase[] | null> => {
    const owner = workspace;
    if (owner !== editor.current.workspace) return null;
    const visit = ++listVisit.current;
    if (!online || !owner) {
      setCases([]);
      casesRef.current = [];
      listErrorRef.current = "";
      setListError("");
      setListSettled("");
      setListLoading(false);
      return null;
    }
    const current = () => visit === listVisit.current && owner === editor.current.workspace;
    if (!quiet) setListLoading(true);
    listErrorRef.current = "";
    setListError("");
    try {
      let value: CaseSummary[];
      try {
        value = await caseApi.list(owner, true);
      } catch (reason) {
        if (!current()) return null;
        // A registration exception can abort the Worker before it returns any
        // entries. Keep the source editor available without executing it again.
        value = await caseApi.list(owner);
        if (!current()) return null;
        const message = "用例收集失败，当前仅显示源文件。"
          + (reason instanceof Error ? reason.message : "");
        listErrorRef.current = message;
        setListError(message);
      }
      if (!current()) return null;
      const items = scopedCases(value, owner);
      casesRef.current = items;
      setCases(items);
      setListSettled(owner);
      return items;
    } catch (cause) {
      if (!current()) return null;
      const message = cause instanceof Error ? cause.message : "读取用例失败";
      listErrorRef.current = message;
      setListError(message);
      if (!quiet) {
        casesRef.current = [];
        setCases([]);
      }
      setListSettled(owner);
      return null;
    } finally {
      if (visit === listVisit.current) setListLoading(false);
    }
  }, [online, workspace]);

  useEffect(() => {
    listVisit.current++;
    detailVisit.current++;
    checkVisit.current++;
    importVisit.current++;
    importBusyRef.current = false;
    handledCaseRoute.current = "";
    handledPackageRoute.current = "";
    selectionIntent.current = "";
    rememberedSelection.current = null;
    casesRef.current = [];
    setCases([]);
    listErrorRef.current = "";
    setListError("");
    setListSettled("");
    setRouteNotice("");
    setListLoading(false);
    setQuery("");
    setAppFilter(ALL_APPS);
    setPlatformFilter(ALL_PLATFORMS);
    setMissingOnly(false);
    setSelected(null);
    setDetailRecord(undefined);
    setSource("");
    setDirty(false);
    setDetailLoading(false);
    setDetailError("");
    setSaveError("");
    setActionError("");
    setCheck(undefined);
    setActiveRunId("");
    setModal(null);
    setImportOpen(false);
    setImportBusy(false);
    setImportMode("file");
    setImportRequest(undefined);
    setImportError("");
    setImportSavedPath("");
    setImportCheck(undefined);
    setImportCheckError("");
    setImportChecking(false);
  }, [workspace]);

  useEffect(() => {
    void loadCaseList(false);
    return () => { listVisit.current++; };
  }, [loadCaseList]);

  useEffect(() => {
    if (listLoading) return;
    if (appFilter !== ALL_APPS && !appOptions.some(item => item.key === appFilter)) {
      setAppFilter(ALL_APPS);
    }
    if (platformFilter !== ALL_PLATFORMS && !platformOptions.includes(platformFilter)) {
      setPlatformFilter(ALL_PLATFORMS);
    }
  }, [appFilter, appOptions, listLoading, platformFilter, platformOptions]);

  useEffect(() => {
    selectedRow.current?.scrollIntoView({ block: "nearest" });
  }, [casesTab, selectedKey]);

  useEffect(() => {
    if (!workspace || !online || listSettled !== workspace) return;
    const routeCaseKey = caseRoutePath
      ? `${workspace}\u0000${caseRoutePath}\u0000${caseRouteTestId}`
      : "";
    let skipPackage = false;
    if (routeCaseKey) {
      const exact = workspaceCases.find(item =>
        item.workspaceId === workspace
        && item.path === caseRoutePath
        && (!caseRouteTestId || item.testId === caseRouteTestId)
      );
      if (exact) {
        if (selectedKey === caseKey(exact)) {
          handledCaseRoute.current = routeCaseKey;
          setRouteNotice("");
          skipPackage = true;
        } else if (handledCaseRoute.current !== routeCaseKey) {
          if (dirty || saving) return;
          handledCaseRoute.current = routeCaseKey;
          setRouteNotice("");
          handledPackageRoute.current = "";
          rememberCase(exact);
          focusCase(exact, true);
          replaceCaseRouteSelection(exact.workspaceId, exact.path, exact.testId);
          setSelected({
            workspaceId: exact.workspaceId,
            path: exact.path,
            testId: exact.testId,
          });
          return;
        } else {
          skipPackage = true;
        }
      } else {
        if (dirty || saving) return;
        if (handledCaseRoute.current !== routeCaseKey) {
          handledCaseRoute.current = routeCaseKey;
          setRouteNotice(listError
            ? "用例收集失败，无法恢复链接中的测试，请在左侧重新选择用例。"
            : "链接中的测试已不存在，可能已被重命名或删除，请在左侧重新选择用例。");
          rememberedSelection.current = null;
          setSelected(null);
          setDetailRecord(undefined);
          setSource("");
          editorSource.current = "";
          editor.current.dirty = false;
          setDirty(false);
        }
        return;
      }
    } else {
      handledCaseRoute.current = "";
    }
    if (!skipPackage) {
      const routeKey = routePackage && workspace
        ? `${workspace}\u0000${routePackage}`
        : "";
      if (!routeKey) {
        handledPackageRoute.current = "";
      } else if (!dirty && !saving && handledPackageRoute.current !== routeKey) {
        const installed = workspaceCases.find(item =>
          item.workspaceId === workspace && item.packageId === routePackage
        );
        if (installed) {
          handledPackageRoute.current = routeKey;
          setRouteNotice("");
          rememberCase(installed);
          focusCase(installed, true);
          replaceCaseRouteSelection(installed.workspaceId, installed.path, installed.testId);
          setSelected({
            workspaceId: installed.workspaceId,
            path: installed.path,
            testId: installed.testId,
          });
          return;
        }
      }
    }
    if (!platformScopedCases.length) {
      if (!listLoading && !dirty && !saving) {
        rememberedSelection.current = null;
        setSelected(null);
        setDetailRecord(undefined);
        setSource("");
        editorSource.current = "";
        editor.current.dirty = false;
        setDirty(false);
      }
      return;
    }
    if (selected && platformScopedCases.some(item => caseKey(item) === selectedKey)) return;
    if (!selected && routeNotice) return;
    if (dirty || saving) return;
    const next = platformScopedCases[0];
    if (next) {
      setRouteNotice("");
      rememberCase(next);
      replaceCaseRouteSelection(next.workspaceId, next.path, next.testId);
      setSelected({ workspaceId: next.workspaceId, path: next.path, testId: next.testId });
    }
  }, [
    caseRoutePath,
    caseRouteTestId,
    dirty,
    listError,
    listLoading,
    listSettled,
    online,
    platformScopedCases,
    routePackage,
    routeNotice,
    saving,
    selected,
    selectedKey,
    workspace,
    workspaceCases,
  ]);

  useEffect(() => {
    if (casesTab !== "mine" || !workspace || !currentSelected) return;
    replaceCaseRouteSelection(workspace, currentSelected.path, currentSelected.testId);
  }, [casesTab, currentSelected, workspace]);

  const loadDetail = useCallback(async (workspaceId: string, path: string) => {
    if (!workspaceId || !online || !path) return;
    const current = () => editor.current.workspace === workspaceId
      && editor.current.selectedPath === path && !editor.current.dirty && !editor.current.saving;
    if (!current()) return;
    const visit = ++detailVisit.current;
    setDetailLoading(true);
    setDetailError("");
    setSaveError("");
    setActionError("");
    setCheck(undefined);
    try {
      const value = await caseApi.read(workspaceId, path);
      if (visit !== detailVisit.current || !current()) return;
      setDetailRecord({ workspaceId, detail: value });
      setSource(value.source);
      editorSource.current = value.source;
      editor.current.dirty = false;
      setDirty(false);
    } catch (cause) {
      if (visit !== detailVisit.current || !current()) return;
      setDetailError(cause instanceof Error ? cause.message : "读取用例失败");
      setDetailRecord(undefined);
    } finally {
      if (visit === detailVisit.current && workspaceId === editor.current.workspace) {
        setDetailLoading(false);
      }
    }
  }, [online]);

  useEffect(() => {
    if (selectedWorkspace && selectedPath) void loadDetail(selectedWorkspace, selectedPath);
  }, [selectedWorkspace, selectedPath, loadDetail]);

  useEffect(() => {
    setActiveRunId("");
    checkVisit.current++;
  }, [selectedKey]);

  function focusCase(
    item: Pick<CaseSummary, "workspaceId" | "appId" | "platforms">,
    clearQuery = false,
  ) {
    if (clearQuery) setQuery("");
    const appKey = logicalAppKey(item, currentWorkspace);
    if (appFilter !== ALL_APPS && appFilter !== appKey) setAppFilter(ALL_APPS);
    if (!matchesPlatform(item, platformFilter)) setPlatformFilter(ALL_PLATFORMS);
  }

  function rememberCase(
    item: Pick<CaseIdentity, "workspaceId" | "path" | "testId">,
    items: ScopedCase[] = casesRef.current,
  ) {
    if (!item.workspaceId || !item.path) return;
    if (!item.testId) {
      const previous = rememberedSelection.current;
      if (
        !previous
        || previous.workspaceId !== item.workspaceId
        || previous.path !== item.path
      ) {
        rememberedSelection.current = {
          workspaceId: item.workspaceId,
          path: item.path,
          index: 0,
        };
      }
      return;
    }
    const candidates = items.filter(candidate =>
      candidate.workspaceId === item.workspaceId && candidate.path === item.path
    );
    const index = Math.max(0, candidates.findIndex(candidate => candidate.testId === item.testId));
    rememberedSelection.current = {
      workspaceId: item.workspaceId,
      path: item.path,
      testId: item.testId,
      index,
    };
  }

  function reconcileSelection(
    items: ScopedCase[],
    workspaceId: string,
    path: string,
    previousTestId?: string,
    previousIndex = 0,
  ): CaseIdentity | null {
    const candidates = items.filter(item =>
      item.workspaceId === workspaceId && item.path === path
    );
    if (!candidates.length) {
      rememberedSelection.current = null;
      setSelected(null);
      setDetailRecord(undefined);
      setSource("");
      editorSource.current = "";
      editor.current.dirty = false;
      setDirty(false);
      return null;
    }
    const previous = rememberedSelection.current;
    const remembered = previous?.workspaceId === workspaceId && previous.path === path
      ? previous
      : null;
    const preferredTestId = previousTestId ?? remembered?.testId;
    const preferredIndex = previousTestId
      ? remembered?.testId === previousTestId ? remembered.index : previousIndex
      : remembered?.index ?? previousIndex;
    let index = preferredTestId
      ? candidates.findIndex(item => item.testId === preferredTestId)
      : candidates.findIndex(item => !item.testId);
    if (index < 0) {
      index = Math.min(Math.max(preferredIndex, 0), candidates.length - 1);
    }
    const item = candidates[index];
    const next: CaseIdentity = { workspaceId, path: item.path, testId: item.testId };
    rememberCase(item, items);
    if (alive.current) replaceCaseRouteSelection(next.workspaceId, next.path, next.testId);
    setSelected(next);
    editor.current.selectedTestId = next.testId;
    editor.current.selectedIndex = index;
    return next;
  }

  async function refreshCases(change?: { action: CasePlanAction; packageId: string } | { action: "record" }) {
    const owner = workspace;
    if (!alive.current || !owner || owner !== editor.current.workspace) return;
    if (!change && (!online || listLoading)) return;
    const target = editor.current;
    if (target.dirty || target.saving) {
      if (change) await loadCaseList(true);
      else await saveCurrent();
      return;
    }
    if (change) {
      // A successful file change at the same path invalidates the old editor.
      // Keep it out of reach while refreshing, including on a list failure.
      detailVisit.current++;
      setDetailRecord(undefined);
      setDetailLoading(false);
      setCheck(undefined);
      if (change.action === "install") {
        setQuery("");
        void selectTab("mine");
      }
    }
    const items = await loadCaseList(false);
    if (!items || !alive.current) return;
    if (
      editor.current.workspace !== owner ||
      editor.current.selectedWorkspace !== target.selectedWorkspace ||
      editor.current.selectedPath !== target.selectedPath ||
      editor.current.dirty ||
      editor.current.saving
    ) {
      return;
    }
    if (change?.action === "install") {
      const installed = items.find(item => item.packageId === change.packageId);
      if (installed) {
        focusCase(installed, true);
        if (installed.path !== target.selectedPath) {
          await chooseCase(installed);
          return;
        }
      }
    }
    if (!target.selectedWorkspace || !target.selectedPath) return;
    const next = reconcileSelection(
      items,
      target.selectedWorkspace,
      target.selectedPath,
      target.selectedTestId,
      target.selectedIndex,
    );
    if (!next && change && items.length) setRouteNotice("当前文件已移除，请在左侧重新选择用例。");
    if (
      next
      && !editor.current.dirty
      && !editor.current.saving
      && editor.current.workspace === owner
    ) {
      await loadDetail(target.selectedWorkspace, target.selectedPath);
    }
  }

  const summary = workspaceCases.find(item => caseKey(item) === selectedKey);
  const lastRunId = summary?.lastRunId;
  const runsForCase = selectedWorkspace && selectedPath
    ? studio.allRuns.filter(run =>
        run.workspaceId === selectedWorkspace && run.cases.includes(selectedPath)
      )
    : [];
  const latestRunId = (runsForCase.find(run => run.status !== "running" && run.status !== "queued") ?? runsForCase[0])?.runId ?? "";
  const visibleLastRunId = activeRunId || latestRunId || lastRunId || "";
  const runSummary = studio.allRuns.find(run =>
    run.workspaceId === selectedWorkspace && run.runId === visibleLastRunId
  );

  useEffect(() => {
    if (!activeRunId || runSummary?.runId !== activeRunId || !runSummary.finishedAt) return;
    setActiveRunId("");
    void loadCaseList(true);
  }, [activeRunId, runSummary?.runId, runSummary?.finishedAt, loadCaseList]);

  async function saveCurrent(): Promise<boolean> {
    const target = editor.current;
    const pending = savePromise.current;
    if (
      pending
      && pending.workspaceId === target.selectedWorkspace
      && pending.path === target.selectedPath
    ) {
      const saved = await pending.promise;
      if (!saved) return false;
      return editor.current.dirty ? saveCurrent() : true;
    }
    if (
      !target.selectedWorkspace ||
      !target.selectedPath ||
      target.detailPath !== target.selectedPath ||
      !target.dirty
    ) {
      return true;
    }
    const ownerWorkspace = target.workspace;
    const operation = (async () => {
      setSaving(true);
      setSaveError("");
      try {
        for (;;) {
          const current = editor.current;
          if (!current.dirty) return true;
          if (
            current.workspace !== ownerWorkspace ||
            !current.selectedWorkspace ||
            !current.selectedPath ||
            current.detailPath !== current.selectedPath
          ) {
            return false;
          }
          const workspaceId = current.selectedWorkspace;
          const path = current.selectedPath;
          const value = editorSource.current;
          const result = await caseApi.saveSource(workspaceId, path, value, { expectedVersion: current.version });
          if (
            editor.current.workspace !== ownerWorkspace ||
            editor.current.selectedWorkspace !== workspaceId ||
            editor.current.selectedPath !== path
          ) {
            return false;
          }
          setDetailRecord({ workspaceId, detail: result });
          editor.current.version = result.version;
          // A later edit may have arrived while the previous save was in flight.
          if (editorSource.current !== value) continue;
          editorSource.current = result.source;
          editor.current.dirty = false;
          setSource(result.source);
          setDirty(false);
          const items = await loadCaseList(true);
          if (
            editor.current.workspace !== ownerWorkspace ||
            editor.current.selectedWorkspace !== workspaceId ||
            editor.current.selectedPath !== path
          ) {
            return false;
          }
          if (editor.current.dirty) continue;
          if (items) {
            const next = reconcileSelection(
              items,
              workspaceId,
              path,
              editor.current.selectedTestId,
              editor.current.selectedIndex,
            );
            if (!next) return false;
          }
          return true;
        }
      } catch (cause) {
        if (editor.current.workspace === ownerWorkspace) {
          setSaveError(cause instanceof Error ? cause.message : "保存失败");
        }
        return false;
      }
    })();
    const record = {
      workspaceId: target.selectedWorkspace,
      path: target.selectedPath,
      promise: operation,
    };
    savePromise.current = record;
    try {
      return await operation;
    } finally {
      if (savePromise.current === record) {
        savePromise.current = null;
        setSaving(false);
      }
    }
  }
  saveRef.current = saveCurrent;

  async function configureCaseSource() {
    if ((dirty || saving) && !(await saveCurrent())) {
      selectTab("mine");
      return;
    }
    studio.navigate("extensions", {
      extensionTab: "sources",
      workspaceId: selectedWorkspace || workspace || undefined,
    });
  }

  async function askVilox() {
    if (
      !selectedWorkspace
      || !detail
      || detail.path !== selectedPath
      || !summary
      || !summary.testId
      || summary.path !== detail.path
    ) return;
    const workspaceId = selectedWorkspace;
    const path = detail.path;
    const testId = summary.testId;
    const appKey = logicalAppKey(summary, currentWorkspace);
    const snapshot: CaseAskSnapshot = {
      workspaceId,
      path,
      testId,
      title: summary.title?.trim() || path.split("/").pop()?.replace(/\.vilox\.ts$/, "") || path,
      appId: summary.appId?.trim() || workspaceAppId(currentWorkspace) || appKey,
      appName: summary.appName?.trim()
        || appLabelByKey.get(appKey)
        || currentWorkspace?.name?.trim()
        || appKey,
      selector: caseRunSelector({ path, testId }),
    };
    const snapshotKey = caseKey({ workspaceId, path, testId });
    if (selectionIntent.current && selectionIntent.current !== snapshotKey) {
      toast("正在切换用例，请稍后重试", "info");
      return;
    }
    if ((dirty || saving) && !(await saveCurrent())) return;
    if (
      !alive.current
      || (selectionIntent.current && selectionIntent.current !== snapshotKey)
      || editor.current.workspace !== workspaceId
      || editor.current.selectedWorkspace !== workspaceId
      || editor.current.selectedPath !== path
      || editor.current.selectedTestId !== testId
      || editor.current.detailPath !== path
    ) {
      if (alive.current) toast("当前选中的测试已变化，已取消提问，请确认后重试", "err");
      return;
    }
    if (listErrorRef.current) {
      if (alive.current) toast("刷新用例列表失败，无法确认所选测试", "err");
      return;
    }
    const refreshed = casesRef.current.find(item => caseKey(item) === snapshotKey);
    if (!refreshed || refreshed.path !== path || refreshed.testId !== testId) {
      if (alive.current) toast("当前选中的测试已变化，请确认后重试", "err");
      return;
    }
    const payload = {
      text: caseAskPrompt(snapshot),
      returnHash: caseReturnHash(workspaceId, path, testId),
    };
    if (!alive.current) return;
    try {
      window.sessionStorage.setItem(`vilox:ask:${workspaceId}`, JSON.stringify(payload));
    } catch {
      if (alive.current) toast("无法把当前用例带入首页会话", "err");
      return;
    }
    if (!alive.current) return;
    replaceCaseRouteSelection(workspaceId, path, testId);
    studio.navigate("overview", { workspaceId });
  }

  async function openModal(next: Modal) {
    const owner = editor.current.workspace;
    if ((dirty || saving) && !(await saveCurrent())) return;
    if (editor.current.workspace !== owner) return;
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

  async function chooseCase(item: ScopedCase) {
    if (!item.workspaceId || caseKey(item) === selectedKey) return;
    if (item.workspaceId !== workspace) return;
    const owner = item.workspaceId;
    const targetKey = caseKey(item);
    if (dirty || saving) {
      selectionIntent.current = targetKey;
      if (!(await saveCurrent())) {
        if (selectionIntent.current === targetKey) selectionIntent.current = "";
        return;
      }
      if (
        !alive.current
        || editor.current.workspace !== owner
        || selectionIntent.current !== targetKey
      ) {
        if (selectionIntent.current === targetKey) selectionIntent.current = "";
        return;
      }
    }
    if (!alive.current || editor.current.workspace !== owner) return;
    const refreshed = casesRef.current.filter(candidate =>
      candidate.workspaceId === owner && candidate.path === item.path
    );
    const resolved = item.testId
      ? refreshed.find(candidate => candidate.testId === item.testId)
      : refreshed.find(candidate => !candidate.testId);
    selectionIntent.current = "";
    if (!resolved) {
      setRouteNotice("目标测试已不存在，可能已被重命名或删除，请在左侧重新选择用例。");
      toast("目标测试已不存在，请重新选择", "err");
      return;
    }
    setRouteNotice("");
    rememberCase(resolved);
    focusCase(resolved);
    const next = {
      workspaceId: resolved.workspaceId,
      path: resolved.path,
      testId: resolved.testId,
    };
    replaceCaseRouteSelection(next.workspaceId, next.path, next.testId);
    setSelected(next);
    setActiveRunId("");
  }

  async function checkCase() {
    const owner = selectedWorkspace;
    const path = selectedPath;
    const ownerWorkspace = editor.current.workspace;
    if (!owner || !path || !online || owner !== ownerWorkspace) return;
    if ((dirty || saving) && !(await saveCurrent())) return;
    if (
      editor.current.workspace !== owner
      || editor.current.selectedWorkspace !== owner
      || editor.current.selectedPath !== path
    ) return;
    const visit = ++checkVisit.current;
    setModal("check");
    setCheck(undefined);
    setActionError("");
    try {
      const result = await caseApi.check(owner, path);
      if (
        visit !== checkVisit.current
        || editor.current.workspace !== owner
        || editor.current.selectedWorkspace !== owner
        || editor.current.selectedPath !== path
      ) return;
      setCheck(result);
    } catch (cause) {
      if (
        visit !== checkVisit.current
        || editor.current.workspace !== owner
        || editor.current.selectedWorkspace !== owner
        || editor.current.selectedPath !== path
      ) return;
      setActionError(cause instanceof Error ? cause.message : "检查用例失败");
    }
  }

  function openImport() {
    if (importBusyRef.current) return;
    importVisit.current++;
    setImportWorkspace(selectedWorkspace || workspace || "");
    setImportOpen(true);
    setImportMode("file");
    setImportRequest(undefined);
    setImportName("");
    setImportPath("");
    setImportText("");
    setImportError("");
    setImportSavedPath("");
    setImportCheck(undefined);
    setImportCheckError("");
    setImportChecking(false);
  }

  function closeImport() {
    if (importBusyRef.current) return;
    importVisit.current++;
    setImportOpen(false);
    setImportSavedPath("");
    setImportCheck(undefined);
    setImportCheckError("");
    setImportChecking(false);
  }

  function importDraft(draft: ExplorationDraft) {
    if (importBusyRef.current) return;
    importVisit.current++;
    const owner = editor.current.selectedWorkspace || editor.current.workspace;
    if (!owner || !online) return;
    const path = draftCasePath(casesRef.current.filter(item => item.workspaceId === owner));
    setImportWorkspace(owner);
    setImportOpen(true);
    setImportMode("draft");
    setImportRequest(draft.draftRequest);
    setImportName(path.split("/").pop() ?? "探索动作草稿.vilox.ts");
    setImportPath(path);
    setImportText(draft.source);
    setImportError("");
    setImportSavedPath("");
    setImportCheck(undefined);
    setImportCheckError("");
    setImportChecking(false);
    setModal(null);
  }

  async function chooseImportFile(file?: File) {
    if (!file || importBusyRef.current) return;
    const owner = editor.current.workspace;
    const visit = ++importVisit.current;
    setImportName("");
    setImportPath("");
    setImportText("");
    setImportSavedPath("");
    setImportCheck(undefined);
    setImportCheckError("");
    if (!file.name.endsWith(".vilox.ts")) {
      setImportError("请选择 .vilox.ts 文件");
      return;
    }
    let text: string;
    try {
      text = await file.text();
    } catch {
      if (visit === importVisit.current) setImportError("无法读取所选文件，请重新选择。");
      return;
    }
    if (visit !== importVisit.current || editor.current.workspace !== owner) return;
    setImportName(file.name);
    setImportPath(`cases/${file.name}`);
    setImportText(text);
    setImportError("");
  }

  async function submitImport() {
    const owner = workspace || importWorkspace || selectedWorkspace;
    if (
      !owner
      || !online
      || !importText
      || importBusyRef.current
      || owner !== editor.current.workspace
      || Boolean(importSavedPath)
    ) return;
    const path = importPath.trim();
    const segments = path.split("/");
    if (!path.endsWith(".vilox.ts") || path.startsWith("/") ||
        segments.some(segment => segment === "" || segment === "." || segment === "..")) {
      setImportError("路径需为应用内的 .vilox.ts 文件");
      return;
    }
    if (casesRef.current.some(item => item.workspaceId === owner && item.path === path)) {
      setImportError("目标文件已存在，换一个路径。");
      return;
    }
    const visit = ++importVisit.current;
    const draftImport = importMode === "draft";
    importBusyRef.current = true;
    setImportBusy(true);
    setImportError("");
    setImportSavedPath("");
    setImportCheck(undefined);
    setImportCheckError("");
    setImportChecking(false);
    try {
      if ((dirty || saving) && !(await saveCurrent())) {
        if (visit === importVisit.current && editor.current.workspace === owner) {
          setImportError("当前用例未保存，已取消导入。");
        }
        return;
      }
      if (visit !== importVisit.current || editor.current.workspace !== owner) return;
      try {
        await caseApi.saveSource(owner, path, importText, {
          createOnly: true,
          ...(draftImport ? { draftRequest: importRequest } : {}),
        });
      } catch (cause) {
        if (visit !== importVisit.current || editor.current.workspace !== owner) return;
        if (cause instanceof StudioError && cause.code === "CASE_ALREADY_EXISTS") {
          setImportError("目标文件已存在，请修改新用例路径后再保存。");
          return;
        }
        throw cause;
      }
      if (visit !== importVisit.current || editor.current.workspace !== owner) return;
      if (draftImport) setImportSavedPath(path);
      const items = await loadCaseList(true);
      if (visit !== importVisit.current || editor.current.workspace !== owner) return;
      if (!items) {
        if (draftImport) {
          setImportError("文件已保存，用例列表刷新失败，请稍后刷新用例列表。");
        } else {
          setImportOpen(false);
          toast("文件已保存，用例列表刷新失败", "err");
          return;
        }
      } else {
        const created = items.find(item => item.path === path && item.workspaceId === owner);
        if (created) focusCase(created, true);
        else setQuery("");
        const next = { workspaceId: owner, path, testId: created?.testId };
        rememberCase(next, items);
        if (alive.current) replaceCaseRouteSelection(next.workspaceId, next.path, next.testId);
        setSelected(next);
      }
      if (draftImport) {
        setImportChecking(true);
        try {
          const check = await caseApi.check(owner, path);
          if (visit !== importVisit.current || editor.current.workspace !== owner) return;
          setImportCheck(check);
        } catch (cause) {
          if (visit !== importVisit.current || editor.current.workspace !== owner) return;
          setImportCheckError(
            `${cause instanceof Error ? cause.message : "检查用例失败"}（文件已保存，可关闭后重新检查。）`,
          );
        } finally {
          if (visit === importVisit.current) setImportChecking(false);
        }
      } else {
        setImportOpen(false);
        toast("用例已导入", "ok");
      }
    } catch (cause) {
      if (visit === importVisit.current && editor.current.workspace === owner) {
        setImportError(cause instanceof Error ? cause.message : "导入用例失败");
      }
    } finally {
      if (visit === importVisit.current) {
        importBusyRef.current = false;
        setImportBusy(false);
      }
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

  const platforms = (summary?.platforms ?? []) as CasePlatform[];
  const selectedAppLabel = summary
    ? appLabelByKey.get(logicalAppKey(summary, currentWorkspace)) ?? "未命名应用"
    : "";
  const selectedDirectoryLabel = detail ? groupLabel(directoryOf(detail.path)) : "";
  const noCases = Boolean(workspace && online && !listLoading && !listError && !workspaceCases.length && !detail);
  const noScopedCases = Boolean(
    workspace && online && !listLoading && !listError
    && workspaceCases.length > 0 && !imageScopedCases.length && !detail
  );
  const filtersActive = appFilter !== ALL_APPS || platformFilter !== ALL_PLATFORMS
    || missingOnly || Boolean(query.trim());
  const clearFilters = () => {
    setQuery("");
    setAppFilter(ALL_APPS);
    setPlatformFilter(ALL_PLATFORMS);
    setMissingOnly(false);
  };
  const importTargetLabel = selectedAppLabel
    || currentWorkspace?.name?.trim()
    || "当前应用";
  const drawerScopes = modal === "qualify"
    ? selectedFileCases.map(item => ({
        platforms: item.platforms ?? [],
        runtimeKinds: item.runtimeKinds ?? [],
      }))
    : summary
      ? [{ platforms: summary.platforms ?? [], runtimeKinds: summary.runtimeKinds ?? [] }]
      : [];
  const canRun = Boolean(summary && online && detail && detail.path === selectedPath);
  const canAsk = Boolean(
    !listError
    && summary?.testId
    && summary.path === selectedPath
    && detail
    && detail.path === selectedPath
  );
  const askDisabledReason = canAsk
    ? undefined
    : !selectedPath
      ? "先选择一个用例"
      : listError
        ? "用例收集失败，无法确定所选测试"
        : !summary || summary.path !== selectedPath
          ? "正在刷新用例列表"
          : !summary.testId
            ? "无法确定所选测试，请重新选择"
            : "正在读取用例";
  const runDisabledReason = !online
    ? "引擎未连接"
    : !selectedPath
      ? "先选择一个用例"
      : !summary
        ? "正在刷新用例列表"
        : !detail
          ? "正在读取用例"
          : undefined;
  const recordingSteps = detail?.path === selectedPath && detail.editable ? detail.steps : undefined;
  const runStatusValue = runSummary ? runStatus(runSummary.status) : { tone: "muted" as const, label: "未运行" };
  const lastRunTime = runSummary ? runSummary.finishedAt ?? runSummary.startedAt ?? runSummary.createdAt ?? "" : "";

  function openRun(runId: string) {
    if (!runId) return;
    studio.navigate("runs", {
      workspaceId: selectedWorkspace || workspace || undefined,
      runId,
    });
  }

  const visualPanel = summary?.visualChecks?.length ? (
    <VisualChecksPanel
      key={selectedKey}
      summary={summary}
      online={online}
      workspace={currentWorkspace as Workspace | undefined}
      hasLatestRun={Boolean(visibleLastRunId)}
      onLocate={line => {
        if (modal === "visual") setModal(null);
        codeEditor.current?.revealLine(line);
      }}
      onAuthor={() => void openModal("authoring")}
      onPublish={() => void openModal("publish")}
      onOpenLatestRun={() => openRun(visibleLastRunId)}
    />
  ) : null;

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
              disabledReason={runDisabledReason}
              onClick={() => void openModal("run")}
            >运行</Button>
            <Button
              variant="secondary"
              size="sm"
              icon={<ShieldCheck size={15} strokeWidth={1.75} />}
              disabled={!canRun}
              disabledReason={runDisabledReason}
              onClick={() => void openModal("qualify")}
            >验证</Button>
            <Button
              variant="secondary"
              size="sm"
              icon={<Sparkles size={15} strokeWidth={1.75} />}
              disabled={!canAsk}
              disabledReason={askDisabledReason}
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
                { label: "用例包发布与图片变更", onSelect: () => void openModal("publish"), disabledReason: !online ? "引擎未连接" : !workspace ? "先选择工作区" : undefined },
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
          onChanged={(action, packageId) => void refreshCases({ action, packageId })}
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
              placeholder={appFilter === ALL_APPS ? "搜索应用、用例或目录" : "搜索用例或目录"}
              aria-label="搜索当前工作区的用例"
              onChange={event => setQuery(event.target.value)}
            />
          </div>
          <div className="case-filters">
            <Select
              aria-label="按应用筛选"
              value={appFilter}
              onChange={event => setAppFilter(event.target.value)}
            >
              <option value={ALL_APPS}>全部应用</option>
              {appOptions.map(item => (
                <option key={item.key} value={item.key}>{item.label}</option>
              ))}
            </Select>
            <Select
              aria-label="按平台筛选"
              value={platformFilter}
              onChange={event => setPlatformFilter(event.target.value)}
            >
              <option value={ALL_PLATFORMS}>全部平台</option>
              {platformOptions.map(platform => (
                <option key={platform} value={platform}>{platformLabel(platform)}</option>
              ))}
            </Select>
            <label className="case-filter-missing" title="只显示有视觉检查缺参考图的用例">
              <input
                type="checkbox"
                checked={missingOnly}
                onChange={event => setMissingOnly(event.target.checked)}
              />
              <span>缺参考图</span>
            </label>
          </div>
          <div className="case-tree-scroll">
            {!workspace && (
              <EmptyState
                icon={<Folder size={32} strokeWidth={1.75} />}
                title="还没有工作区"
                description="先选择或新建一个工作区，再查看其中的用例。"
              />
            )}
            {workspace && !online && (
              <EmptyState
                icon={<Folder size={32} strokeWidth={1.75} />}
                title="引擎未连接"
                description="连接后可浏览当前工作区内的用例。"
              />
            )}
            {workspace && online && listLoading && <Skeleton lines={8} />}
            {listError && <p className="case-error-text" role="alert">{listError}</p>}
            {workspace && online && !listLoading && !listError && !filtered.length && (
              <EmptyState
                icon={<FileText size={32} strokeWidth={1.75} />}
                title={query
                  ? "没有匹配的用例"
                  : workspaceCases.length
                    ? "当前筛选没有用例"
                    : "还没有用例"}
                description={query
                  ? "换一个关键词，或清空搜索。"
                  : workspaceCases.length
                    ? "切换应用或平台筛选。"
                    : "导入 .vilox.ts 用例，或从发现安装用例包。"}
                action={filtersActive && workspaceCases.length ? (
                  <Button size="sm" variant="secondary" onClick={clearFilters}>清除筛选</Button>
                ) : !query && online && workspace ? (
                  <Button size="sm" variant="secondary" icon={<Upload size={16} strokeWidth={1.75} />} onClick={openImport}>
                    导入用例
                  </Button>
                ) : undefined}
              />
            )}
            {groups.map(group => {
              const showAppHeading = appFilter === ALL_APPS && appOptions.length > 1;
              const directories = group.directories.map(({ directory, label, items }) => (
                <section className="case-tree-group" key={`${group.key}\u0000${directory}`}>
                  <h2 title={directory}>{label}</h2>
                  {items.map(item => {
                    const key = caseKey(item);
                    const missingPlatforms = caseMissingPlatforms(item);
                    return (
                      <button
                        type="button"
                        key={key}
                        ref={key === selectedKey ? selectedRow : undefined}
                        className={"case-tree-row" + (key === selectedKey ? " is-selected" : "")}
                        onClick={() => void chooseCase(item)}
                      >
                        <FileText size={16} strokeWidth={1.75} />
                        <span className="case-tree-copy">
                          <strong title={item.title || item.path}>{item.title || item.path.split("/").pop()}</strong>
                          <small title={platformList(item.platforms) || "通用"}>
                            {platformList(item.platforms) || "通用"}
                          </small>
                        </span>
                        {missingPlatforms.length > 0 && (
                          <Image
                            className="case-verified"
                            size={15}
                            strokeWidth={2}
                            color="var(--err)"
                            aria-label={`缺参考图：${missingPlatforms.map(platformLabel).join(" / ")}`}
                          />
                        )}
                        {item.verified && <CheckCircle2 className="case-verified" size={15} strokeWidth={2} aria-label="已验证" />}
                      </button>
                    );
                  })}
                </section>
              ));
              if (!showAppHeading) return directories;
              return (
                <section className="case-tree-app-group" key={group.key}>
                  <div className="case-tree-app-head">
                    <strong title={group.label}>{group.label}</strong>
                    <span>{group.total}</span>
                  </div>
                  {directories}
                </section>
              );
            })}
          </div>
          <footer className="case-tree-footer">
            <span>{filtersActive ? `${filtered.length} / ${workspaceCases.length} 个用例` : `${workspaceCases.length} 个用例`}</span>
            <button
              type="button"
              className="case-icon-button"
              aria-label="刷新用例"
              title="刷新用例"
              disabled={!online || listLoading}
              onClick={() => void refreshCases()}
            >
              <RefreshCw size={16} strokeWidth={1.75} />
            </button>
          </footer>
        </aside>
        {!engineOffline && (
          <ResizeHandle handleProps={leftPanel.handleProps} dragging={leftPanel.dragging} />
        )}

        <section className="case-main" aria-label="用例详情">
          {routeNotice && <p className="case-warning-text" role="alert" style={{ marginBottom: 12 }}>{routeNotice}</p>}
          {detailLoading && <Skeleton lines={12} />}
          {detailError && <p className="case-error-text" role="alert">{detailError}</p>}
          {noCases && (
            <EmptyState
              icon={<FileText size={32} strokeWidth={1.75} />}
              title="从目录源安装用例"
              description="在「发现」中浏览当前工作区可用的用例包，也可以导入已有用例。"
              action={<Button variant="primary" onClick={() => selectTab("discover")}>发现用例</Button>}
            />
          )}
          {noScopedCases && (
            <EmptyState
              icon={<Folder size={32} strokeWidth={1.75} />}
              title="当前筛选没有用例"
              description="切换应用或平台筛选，查看当前工作区中的其他用例。"
              action={<Button variant="secondary" onClick={clearFilters}>清除筛选</Button>}
            />
          )}
          {!noCases && !noScopedCases && !listLoading && !detailLoading && !detailError && !detail && (
            <EmptyState
              icon={<FileText size={32} strokeWidth={1.75} />}
              title={online ? "选择一个用例" : "连接后查看用例"}
              description={online ? "从左侧列表选择用例查看源码。" : "连接后可浏览当前工作区内的用例。"}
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
                    {selectedAppLabel && <Badge tone="info">{selectedAppLabel}</Badge>}
                    <Badge tone={summary?.verified ? "ok" : "muted"}>{summary?.verified ? "已验证" : "未验证"}</Badge>
                    {platforms.length ? platforms.map(platform => <Badge key={platform} tone="muted">{platformLabel(platform)}</Badge>) : <Badge tone="muted">通用</Badge>}
                    <Badge tone={runStatusValue.tone}>{runStatusValue.label}</Badge>
                    {visualPanel && (
                      <button className="case-link case-visual-compact" type="button" onClick={() => void openModal("visual")}>
                        视觉检查
                      </button>
                    )}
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
                  ref={codeEditor}
                  key={selectedFileKey}
                  value={source}
                  ariaLabel={`${detail.path} 源码`}
                  onChange={value => {
                    // Undoing back to the read snapshot lets a conflicted editor
                    // refresh. An in-flight save may still move that snapshot.
                    const changed = !!savePromise.current || value !== detail.source;
                    editorSource.current = value;
                    editor.current.dirty = changed;
                    setSource(value);
                    setDirty(changed);
                    if (!changed) setSaveError("");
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
                  <div><dt>应用</dt><dd>{selectedAppLabel || "未命名应用"}</dd></div>
                  <div><dt>平台</dt><dd>{platforms.length ? platformList(platforms) : "通用"}</dd></div>
                  <div><dt>目录</dt><dd>{selectedDirectoryLabel}</dd></div>
                  {detail.draftOrigin && onOpenSession && (
                    <div>
                      <dt>来源</dt>
                      <dd>
                        <button
                          type="button"
                          className="case-link"
                          onClick={() => onOpenSession(detail.draftOrigin!.provenance.sessionId, selectedWorkspace)}
                        >
                          {detail.draftOrigin.edited ? "探索会话（草稿已编辑）" : "探索会话"}
                        </button>
                      </dd>
                    </div>
                  )}
                  <div><dt>状态</dt><dd>{summary?.verified ? "已验证" : "未验证"}</dd></div>
                </dl>
              </section>
              <section className="case-property-section">
                <h3>最近运行</h3>
                {visibleLastRunId ? (
                  <div className="case-last-run">
                    <div>
                      <Badge tone={runStatusValue.tone}>{runStatusValue.label}</Badge>
                    {visualPanel && (
                      <button className="case-link case-visual-compact" type="button" onClick={() => void openModal("visual")}>
                        视觉检查
                      </button>
                    )}
                      <code>{visibleLastRunId}</code>
                    </div>
                    {lastRunTime && <small>{formatTime(lastRunTime)}</small>}
                    <button type="button" className="case-link" onClick={() => openRun(visibleLastRunId)}>查看运行</button>
                  </div>
                ) : (
                  <p className="case-muted-line">还没有运行记录。</p>
                )}
              </section>
              {summary?.diagnostic && (
                <button type="button" className="case-link" onClick={() => codeEditor.current?.revealLine(summary.diagnostic!.line)}>
                  第 {summary.diagnostic.line} 行 · {summary.diagnostic.message}
                </button>
              )}
              {visualPanel && modal !== "visual" && (
                <section className="case-property-section">
                  <h3>视觉检查</h3>
                  {visualPanel}
                </section>
              )}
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
            open={modal === "run" || modal === "qualify" || modal === "authoring"}
            onClose={() => setModal(null)}
            workspace={selectedWorkspace}
            path={detail.path}
            testId={currentSelected?.testId}
            platforms={platforms}
            runtimeKinds={summary?.runtimeKinds ?? []}
            scopes={drawerScopes}
            devices={devices}
            online={online}
            mode={modal === "authoring" ? "authoring" : modal === "qualify" ? "qualify" : "run"}
            onStarted={runId => {
              if (editor.current.workspace !== selectedWorkspace) return;
              setActiveRunId(runId);
              toast(
                modal === "qualify" ? "验证已开始" : modal === "authoring" ? "建图运行已开始" : "运行已开始",
                "ok",
              );
              void loadCaseList(true);
              void refreshRuns();
            }}
          />
          <AiTaskDrawer
            open={modal === "ai"}
            onClose={() => setModal(null)}
            workspace={selectedWorkspace}
            path={detail.path}
            source={source}
            online={online}
            onStarted={() => {
              if (editor.current.workspace !== selectedWorkspace) return;
              toast("修改任务已开始", "ok");
              void loadCaseList(true);
              void refreshRuns();
            }}
            onImportDraft={importDraft}
          />
          <VersionDrawer
            open={modal === "version"}
            onClose={() => setModal(null)}
            workspace={selectedWorkspace}
            path={detail.path}
            source={source}
            online={online}
          />
          {modal === "record" && <RecordingDrawer
            key={selectedFileKey + "\u0000" + detail.version}
            onClose={() => setModal(null)}
            workspace={selectedWorkspace}
            online={online}
            devices={devices}
            path={detail.path}
            version={detail.version}
            steps={recordingSteps ?? []}
            onFinished={() => {
              toast("录制已写入用例", "ok");
              void refreshCases({ action: "record" });
            }}
            subscribeEngineEvents={studio.subscribeEngineEvents}
          />}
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
                      <button type="button" className="case-link" onClick={() => {
                        setModal(null);
                        codeEditor.current?.revealLine(error.line);
                      }}>第 {error.line} 行</button>
                      <code>{error.message}</code>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </Dialog>
        </>
      )}

      {modal === "visual" && visualPanel && (
        <Dialog open title="视觉检查" onClose={() => setModal(null)}>{visualPanel}</Dialog>
      )}
      {modal === "publish" && workspace && (
        <PublishWizard
          key={workspace}
          initialPackage={summary?.packageId}
          workspace={workspace}
          online={online}
          onClose={() => setModal(null)}
          onPublished={receipt => {
            setModal(null);
            const reference = receipt.mergeRequest
              ? "MR !" + receipt.mergeRequest
              : receipt.commit?.slice(0, 10);
            toast("发布已提交 · " + reference, "ok");
          }}
        />
      )}

      <Dialog
        open={importOpen}
        onClose={closeImport}
        title={importMode === "draft" ? "导入动作草稿" : "导入用例"}
        closeDisabledReason={importBusy ? "正在保存或检查" : undefined}
        footer={
          importSavedPath ? (
            <Button
              variant="primary"
              disabled={importBusy}
              disabledReason={importBusy ? "正在保存或检查" : undefined}
              onClick={closeImport}
            >
              {importBusy ? (importChecking ? "检查中…" : "保存中…") : "关闭"}
            </Button>
          ) : (
            <>
              <Button variant="ghost" disabled={importBusy} onClick={closeImport}>取消</Button>
              <Button
                variant="primary"
                disabled={importBusy || !importText}
                disabledReason={!importText ? "先选择用例文件" : undefined}
                onClick={() => void submitImport()}
              >
                {importBusy ? "…" : importMode === "draft" ? "保存并检查" : "导入"}
              </Button>
            </>
          )
        }
      >
        <div className="case-dialog-stack">
          {importMode === "file" && (
            <>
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
                  disabled={importBusy}
                  onClick={() => importFile.current?.click()}
                >
                  选择文件
                </Button>
                <span>{importName || "未选择 .vilox.ts 文件"}</span>
              </div>
            </>
          )}
          {!importSavedPath ? (
            <Field
              label="目标路径"
              hint={`保存到「${importTargetLabel}」，例如 cases/login.vilox.ts。`}
            >
              <Input
                disabled={importBusy}
                value={importPath}
                placeholder="cases/example.vilox.ts"
                onChange={event => setImportPath(event.target.value)}
              />
            </Field>
          ) : (
            <div style={{ display: "grid", gap: 8 }}>
              <div className="case-plan-head">
                <Badge tone="info">已保存为新文件</Badge>
                <code style={{ overflowWrap: "anywhere" }}>{importSavedPath}</code>
              </div>
              {importChecking && <p className="case-muted-line">正在检查已保存用例…</p>}
              {importCheck?.ok && (
                <p className="case-ok-text">
                  <CheckCircle2 size={16} strokeWidth={1.75} />
                  用例检查通过。
                </p>
              )}
              {importCheck && !importCheck.ok && (
                <>
                  <p className="case-error-text" role="alert">用例检查未通过：</p>
                  <ul className="case-check-errors">
                    {importCheck.errors.map((error, index) => (
                      <li key={index}>
                        <span>第 {error.line} 行</span>
                        <code>{error.message}</code>
                      </li>
                    ))}
                  </ul>
                </>
              )}
              {importCheckError && <p className="case-error-text" role="alert">{importCheckError}</p>}
            </div>
          )}
          {importError && <p className="case-error-text" role="alert">{importError}</p>}
        </div>
      </Dialog>
    </div>
  );
}

export function Cases(props: CasesProps) {
  return <CasesPage {...props} />;
}
