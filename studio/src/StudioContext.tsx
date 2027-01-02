import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { call, callWithCursor, removesRunArchives, runUpdatedCell, StudioError, subscribe, type EngineEvent } from "./bridge";
import { refreshPreparingRecordings } from "./recording-client";
import { friendlyError } from "./features/workspace-management/app-management";
import type { LabInstallResult } from "./generated/protocol";
import { createNavigation, routeTarget, type NavigateParams, type Page, type RouteTarget } from "./navigation";
import type {
  ConnectionState,
  DeviceDiscoveryFailure,
  DeviceView,
  Platform,
  RunSummary,
  WorkspaceView,
} from "./studio-state";
import { toast } from "./ui";

export type ApplicationRun = RunSummary & { workspaceId: string; appName: string };

// A sent command may outlive its drawer. Only outstanding UI messages
// need to survive navigation within this tab.
export type RunNotice = {
  workspace: string;
  target: string;
  submittedTarget?: string;
  state: "starting" | "unknown" | "rejected";
  message?: string;
};

export async function listRuns(workspace: string) {
  const value = await call("run.list", workspace, {});
  if (!Array.isArray(value)) throw new Error("运行列表格式无效");
  return value;
}

const emptyHistory = { workspace: "", rows: [] as ApplicationRun[], loading: false, error: "" };

export interface StudioController {
  connection: ConnectionState;
  online: boolean;
  busy: boolean;
  error: string;
  setError: (message: string) => void;
  reconnect: () => void;

  workspaces: WorkspaceView[];
  workspace: string;
  workspaceInfo?: WorkspaceView;
  agentDisabled: boolean;
  chooseWorkspace: (workspaceId: string) => void;
  createWorkspace: (input: { name?: string; root?: string }) => Promise<WorkspaceView | undefined>;
  installLab: (platforms: Platform[], workspaceId?: string) => Promise<LabInstallResult | undefined>;
  refreshWorkspaces: () => Promise<void>;

  devices: DeviceView[];
  devicesStatus: "loading" | "ready" | "error";
  deviceFailures: DeviceDiscoveryFailure[];
  refreshDevices: () => Promise<DeviceView[] | undefined>;
  runs: RunSummary[];
  allRuns: ApplicationRun[];
  runsLoading: boolean;
  runsError: string;
  runNotices: RunNotice[];
  showRunNotice: (item: RunNotice) => void;
  settleRunNotice: (item: RunNotice, replacement?: RunNotice) => void;
  resolveApp: (text: string) => WorkspaceView | undefined;
  refreshRuns: (removed?: readonly string[]) => Promise<RunSummary[] | undefined>;
  openRun: (runId: string) => void;
  subscribeEngineEvents: (listener: (event: EngineEvent) => void) => () => void;

  page: Page;
  route: RouteTarget;
  navigate: ReturnType<typeof createNavigation>["navigate"];
  setPage: (page: Page) => void;
}

export const StudioContext = createContext<StudioController | null>(null);

const WORKSPACE_PREFERENCE_KEY = "vilox.workspace";
// Pages that read the workspace run list: Home, Cases, and AskVilox's run deep link.
const RUN_DATA_PAGES: ReadonlySet<Page> = new Set(["overview", "cases", "runs"]);

function messageOf(reason: unknown) {
  if (reason instanceof StudioError) return reason.message;
  if (reason instanceof Error) return reason.message;
  return String(reason);
}

function labInstallErrorMessage(reason: unknown) {
  const code = reason && typeof reason === "object" && "code" in reason
    && typeof (reason as { code?: unknown }).code === "string"
    ? (reason as { code: string }).code
    : "";
  const raw = messageOf(reason).trim();
  if (code === "LAB_PLATFORMS_REQUIRED") return "请至少选择一个要安装的平台。";
  if (code === "LAB_PLATFORMS_INVALID") return "平台选择无效，请重新选择 Android、iOS 或 HarmonyOS。";
  if (code === "LAB_RELEASE_PLATFORM_UNAVAILABLE") return "当前 Lab 版本暂不提供所选平台，请更换平台或稍后重试。";
  if (code === "LAB_VERSION_INVALID") return "Lab 版本格式无效，请更新 Vilox 后重试。";
  if (code === "LAB_WORKSPACE_NOT_MANAGED") return "当前 Lab 工作区不是托管目录，无法原地添加平台，请新建托管的 Lab 工作区。";
  if (code === "LAB_WORKSPACE_NOT_EXAMPLE") return "当前工作区不是 Lab 示例工作区，请从工作区菜单打开或安装 Lab 示例。";
  if (code === "WORKSPACE_AMBIGUOUS") return "检测到多个 Lab 工作区，请先在工作区菜单选择一个，再添加平台。";
  if (code === "WORKSPACE_BUSY") return "Lab 工作区正在运行任务、抓包或录制，请结束后再添加平台。";
  if (code === "LAB_ARCHIVE_SIZE_MISMATCH") return "Lab 安装包大小不匹配，文件可能不完整，请重新下载。";
  if (code === "LAB_ARCHIVE_SHA256_MISMATCH") return "Lab 安装包校验失败，请重新下载。";
  if (code === "LAB_ARCHIVE_INVALID" || code === "LAB_WORKSPACE_INVALID" || code === "LAB_ARCHIVE_CASE_MISMATCH") {
    return "Lab 安装包内容无效，请稍后重试或检查当前 Lab 版本。";
  }
  if (code === "LAB_RELEASE_METADATA_INVALID" || code === "LAB_INSTALL_METADATA_INVALID" || code === "LAB_INSTALL_EMPTY") {
    return "Lab 发布信息无效，请稍后重试。";
  }
  if (code === "LAB_WORKSPACE_ROOT_INVALID") return "当前 Lab 工作区目录无效，请检查目录权限后重新安装 Lab。";
  if (code === "LAB_INSTALL_CHANGED") return "Lab 安装过程中已有其他更新，请刷新后重试。";
  if (code === "LAB_INSTALL_ROLLBACK_FAILED") return "Lab 更新失败且未能完整回滚，请检查工作区目录与权限。";
  if (code === "LAB_RELEASE_BASE_INVALID") return "Lab 下载地址配置无效，请检查网络代理或更新 Vilox 后重试。";
  if (code === "LAB_RELEASE_DOWNLOAD_FAILED") {
    return "无法下载 Lab 安装包，请检查网络连接或代理设置后重试。";
  }
  if (code === "WORKSPACE_ID_MISMATCH") return "工作区与 Lab 安装目标不一致，请刷新后重试。";
  if (/failed to fetch|networkerror|load failed|timeout|timed out/i.test(`${code} ${raw}`)) {
    return "无法下载 Lab 安装包，请检查网络连接或代理设置后重试。";
  }
  const message = friendlyError(reason, "Lab 安装失败，请稍后重试。").trim();
  if (!message || /^[A-Z][A-Z0-9_:-]+$/.test(message)) return "Lab 安装失败，请稍后重试。";
  return message;
}

function listedWorkspace(values: WorkspaceView[], workspaceId: string) {
  return workspaceId && values.some(item => item.workspaceId === workspaceId) ? workspaceId : "";
}

function readPreferredWorkspace() {
  try {
    return window.localStorage.getItem(WORKSPACE_PREFERENCE_KEY) ?? "";
  } catch {
    return "";
  }
}

function rememberWorkspace(workspaceId: string) {
  if (!workspaceId) return;
  try {
    window.localStorage.setItem(WORKSPACE_PREFERENCE_KEY, workspaceId);
  } catch {
    /* 存储不可用时只影响下次普通启动，本次选择仍由 URL 保持。 */
  }
}

function preferredWorkspace(values: WorkspaceView[]) {
  return listedWorkspace(values, readPreferredWorkspace());
}

export function matchApplication(apps: WorkspaceView[], text: string) {
  if (apps.length === 1) return apps[0];
  const normalized = text.normalize("NFKC").toLowerCase();
  const matches = apps.filter(app =>
    [app.appId ?? "", app.name, ...Object.values(app.apps ?? {})].some(value => {
      const token = value.trim().normalize("NFKC").toLowerCase();
      if (!token) return false;
      let at = normalized.indexOf(token);
      while (at >= 0) {
        const before = normalized[at - 1] ?? "";
        const after = normalized[at + token.length] ?? "";
        if (!/[a-z0-9_]/.test(before) && !/[a-z0-9_]/.test(after)) return true;
        at = normalized.indexOf(token, at + 1);
      }
      return false;
    }),
  );
  return matches.length === 1 ? matches[0] : undefined;
}

export function StudioProvider({ children }: { children: ReactNode }) {
  const [navigation] = useState(() => createNavigation(window));
  const hash = useSyncExternalStore(navigation.subscribe, () => window.location.hash);
  const route = routeTarget(hash);
  const page = route.page;
  const [runList, setRunList] = useState(emptyHistory);
  const [runNotices, setRunNotices] = useState<RunNotice[]>([]);
  const settleRunNotice = useCallback((item: RunNotice, replacement?: RunNotice) => {
    setRunNotices(rows => replacement
      ? rows.map(row => row === item ? replacement : row)
      : rows.filter(row => row !== item));
  }, []);
  const requestedWorkspace = route.workspaceId;

  const [connection, setConnection] = useState<ConnectionState>("connecting");
  const online = connection === "online";
  const [busy, setBusy] = useState(false);
  const [alert, setAlert] = useState<{ source: "connection" | "devices" | "action"; message: string }>();
  const setError = useCallback((message: string) => {
    setAlert(message ? { source: "action", message } : undefined);
  }, []);
  const [workspaces, setWorkspaces] = useState<WorkspaceView[]>([]);
  // Resolve a deep link in the same render as its object ID. A delayed
  // state update could briefly read a different application's same-named case.
  const workspace = requestedWorkspace
    ? listedWorkspace(workspaces, requestedWorkspace)
    : preferredWorkspace(workspaces)
      || (workspaces.find(item => item.managed === true && Boolean(item.exampleCase))
        ?? workspaces.find(item => Boolean(item.exampleCase))
        ?? workspaces[0])?.workspaceId
      || "";
  const workspaceInfo = workspaces.find(item => item.workspaceId === workspace);
  // Workspace-scoped switch: absent means enabled (default on).
  const agentDisabled = workspaceInfo?.agentDisabled === true;
  const runsInScope = RUN_DATA_PAGES.has(page);
  useEffect(() => {
    if (!workspace) {
      if (online && !workspaces.length) {
        try { window.localStorage.removeItem(WORKSPACE_PREFERENCE_KEY); } catch { /* Optional preference. */ }
      }
      return;
    }
    rememberWorkspace(workspace);
    if (!requestedWorkspace) navigation.syncWorkspace(workspace);
  }, [navigation, requestedWorkspace, workspace, online, workspaces.length]);
  const [devices, setDevices] = useState<DeviceView[]>([]);
  const [devicesStatus, setDevicesStatus] = useState<StudioController["devicesStatus"]>("loading");
  const [deviceFailures, setDeviceFailures] = useState<DeviceDiscoveryFailure[]>([]);
  const history = runList.workspace === workspace ? runList : emptyHistory;
  const resolveApp = useCallback((text: string) => {
    if (!workspaceInfo) return;
    const candidates = (workspaceInfo.applications ?? []).map(app => ({
      ...workspaceInfo, appId: app.id, name: app.name, apps: app.targets,
    }));
    if (workspaceInfo.appId || Object.keys(workspaceInfo.apps ?? {}).length) {
      candidates.unshift({ ...workspaceInfo, appId: workspaceInfo.appId ?? "" });
    }
    return matchApplication(candidates, text);
  }, [workspaceInfo]);
  const runRequest = useRef(0);
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const workspacesRef = useRef(workspaces);
  const workspaceRequest = useRef(0);
  const deviceRequest = useRef(0);
  const deviceLatest = useRef<{
    request: number;
    promise: Promise<DeviceView[] | undefined>;
  } | undefined>(undefined);
  const runLatest = useRef<{
    request: number;
    workspace: string;
    promise: Promise<RunSummary[] | undefined>;
  } | undefined>(undefined);
  const eventListeners = useRef(new Set<(event: EngineEvent) => void>());
  const eventCursor = useRef<string | undefined>(undefined);
  const runsInScopeRef = useRef(runsInScope);
  runsInScopeRef.current = runsInScope;

  const loadWorkspaces = useCallback(async () => {
    const request = ++workspaceRequest.current;
    const { result: values, asOf } = await callWithCursor(["workspace.list", "", {}]);
    if (request === workspaceRequest.current) {
      // Bootstrap at the first snapshot. Later refreshes and reconnects
      // must not leap over events that listeners have yet to consume.
      eventCursor.current ??= asOf;
      const current = workspaceRef.current;
      if (current && !listedWorkspace(values, current)) {
        // Discard object IDs belonging to the removed workspace as well.
        navigation.syncWorkspace(preferredWorkspace(values) || values[0]?.workspaceId || "");
      }
      workspacesRef.current = values;
      setWorkspaces(values);
    }
    return values;
  }, [navigation]);

  const refreshWorkspaces = useCallback(async () => {
    await loadWorkspaces();
  }, [loadWorkspaces]);

  // Initial connection and explicit reconnection share this path.
  useEffect(() => {
    if (connection !== "connecting") return;
    let active = true;
    void loadWorkspaces().then(() => {
      if (!active) return;
      setAlert(current => current?.source === "connection" ? undefined : current);
      setConnection("online");
    }).catch(reason => {
      if (!active) return;
      workspaceRequest.current++;
      setConnection("offline");
      workspacesRef.current = [];
      setWorkspaces([]);
      setDevices([]);
      setDeviceFailures([]);
      setRunList(emptyHistory);
      // 连接失败已经由统一的 Engine 离线条表达。只有 Engine 返回的结构化错误
      // 才值得在页面里重复展示；代理断开时的非 JSON 文本属于传输实现细节。
      setAlert(reason instanceof StudioError ? { source: "connection", message: reason.message } : undefined);
    });
    return () => { active = false; };
  }, [connection, loadWorkspaces]);

  const loadDevices = useCallback(async (foreground = false): Promise<DeviceView[] | undefined> => {
    const request = ++deviceRequest.current;
    if (foreground) setDevicesStatus("loading");
    const promise = (async () => {
      try {
        const value = await call("device.list", "", {});
        if (request === deviceRequest.current) {
          const list = value.devices as DeviceView[];
          setDevices(list);
          setDeviceFailures(value.failures ?? []);
          setDevicesStatus("ready");
          setAlert(current => current?.source === "devices" ? undefined : current);
          return list;
        }
      } catch (reason) {
        if (request === deviceRequest.current) {
          setDevicesStatus("error");
          if (foreground || navigation.read() === "devices") {
            const message = messageOf(reason);
            setAlert(current => !foreground && current?.source === "action" ? current : { source: "devices", message });
          }
          return undefined;
        }
      }
      const latest = deviceLatest.current;
      if (latest && latest.request > request && latest.request === deviceRequest.current) {
        return await latest.promise;
      }
      return undefined;
    })();
    deviceLatest.current = { request, promise };
    return await promise;
  }, [navigation]);

  const refreshRuns = useCallback(async (removed?: readonly string[]): Promise<RunSummary[] | undefined> => {
    const sourceWorkspace = workspaceRef.current;
    if (!online || !sourceWorkspace) return undefined;
    const request = ++runRequest.current;
    const deleted = removed?.length ? new Set(removed) : undefined;
    setRunList(current => {
      const rows = current.workspace === sourceWorkspace ? current.rows : emptyHistory.rows;
      return {
        workspace: sourceWorkspace, loading: true, error: "",
        rows: deleted ? rows.filter(row => !deleted.has(row.runId)) : rows,
      };
    });
    const promise = (async () => {
      try {
        const rows = await listRuns(sourceWorkspace);
        if (request === runRequest.current && sourceWorkspace === workspaceRef.current) {
          const scoped = rows.map(row => ({
            ...row, workspaceId: sourceWorkspace, appName: row.appName || "",
          }));
          setRunList({ workspace: sourceWorkspace, rows: scoped, loading: false, error: "" });
          return scoped;
        }
      } catch (reason) {
        if (request === runRequest.current && sourceWorkspace === workspaceRef.current) {
          const error = messageOf(reason);
          setRunList(current => ({ ...current, loading: false, error }));
          if (navigation.read() !== "runs") setError(error);
          return undefined;
        }
      }
      const latest = runLatest.current;
      if (latest
        && latest.request > request
        && latest.request === runRequest.current
        && latest.workspace === sourceWorkspace
        && latest.workspace === workspaceRef.current) {
        return await latest.promise;
      }
      return undefined;
    })();
    runLatest.current = { request, workspace: sourceWorkspace, promise };
    return await promise;
  }, [online, navigation, setError]);

  useEffect(() => {
    if (!online) {
      deviceRequest.current++;
      runRequest.current++;
      setDevices([]);
      setDevicesStatus("loading");
      setDeviceFailures([]);
      setRunList(emptyHistory);
      return;
    }
    void loadDevices(true);
  }, [online, loadDevices]);

  // RunsPage requests the same snapshot on entry and waits for it before
  // choosing an implicit run. Don't start a second read for that navigation.
  useEffect(() => {
    if (!online || !runsInScope || !workspace) {
      runRequest.current++;
      runLatest.current = undefined;
      setRunList(emptyHistory);
      return;
    }
    if (navigation.read() !== "runs") void refreshRuns();
  }, [online, refreshRuns, runsInScope, navigation, workspace, workspaceInfo?.root]);

  useEffect(() => {
    if (!online) return;
    let dispose: (() => void) | undefined;
    let disposed = false;
    let timer = 0;
    const pending: { device?: number; runWorkspace: string } = { runWorkspace: "" };
    let pendingWorkspace = false;
    const refresh = (event: EngineEvent) => {
      const kind = (event.kind ?? "").toLowerCase();
      const workspaceChange = !kind || kind === "workspace.updated" || kind === "workspace.extensions.updated" || kind === "workspace.removed";
      if (workspaceChange) pendingWorkspace = true;
      if (!event.workspaceId || event.workspaceId === workspaceRef.current) {
        if (!kind || kind.includes("device") || kind.includes("app")) pending.device = deviceRequest.current;
        for (const listener of eventListeners.current) listener(event);
        if (runsInScopeRef.current && (!kind || removesRunArchives(kind) || (kind.includes("run") && !runUpdatedCell(event)))) {
          pending.runWorkspace = workspaceRef.current;
        }
      } else if (!workspaceChange) {
        return;
      }
      // Accumulate what needs refreshing across events instead of restarting
      // the timer per event: a dense stream (capture.flow) must not starve the
      // flush, and a later event must not erase an earlier event's scope.
      if (pending.device === undefined && !pending.runWorkspace && !pendingWorkspace) return;
      if (timer) return;
      timer = window.setTimeout(() => {
        timer = 0;
        if (disposed) return;
        const { device, runWorkspace } = pending;
        pending.device = undefined;
        pending.runWorkspace = "";
        const reloadWorkspaces = pendingWorkspace;
        pendingWorkspace = false;
        // A list request started after the event already covered this change.
        // A stale background read could erase an intervening manual failure.
        if (device === deviceRequest.current) void loadDevices();
        if (runWorkspace && runWorkspace === workspaceRef.current && runsInScopeRef.current) {
          void refreshRuns();
        }
        if (reloadWorkspaces) void loadWorkspaces();
      }, 200);
    };
    // A transport error can affect only this stream. Keep the independent
    // capture lease alive until the workspace request confirms an outage.
    async function resnapshot(gap?: EngineEvent) {
      dispose?.();
      if (gap) {
        eventCursor.current = undefined;
        toast("实时事件已超出保留范围，正在重新读取当前状态", "info");
      }
      await loadWorkspaces();
      if (disposed) return;
      void loadDevices();
      if (runsInScopeRef.current) void refreshRuns();
      if (gap) {
        for (const listener of eventListeners.current) listener(gap);
      }
      await follow();
    }
    function offline() {
      if (!disposed) setConnection("offline");
    }
    async function follow() {
      refreshPreparingRecordings();
      const close = await subscribe("", (event, lastEventId) => {
        if (disposed) return;
        if (event.kind === "engine.events.gap") {
          void resnapshot(event).catch(offline);
          return;
        }
        refresh(event);
        if (lastEventId) eventCursor.current = lastEventId;
      }, () => {
        if (!disposed) void resnapshot().catch(offline);
      }, eventCursor.current);
      if (disposed) close();
      else dispose = close;
    }
    void follow().catch(offline);
    return () => {
      disposed = true;
      window.clearTimeout(timer);
      dispose?.();
    };
  }, [online, loadDevices, refreshRuns, loadWorkspaces]);

  const subscribeEngineEvents = useCallback((listener: (event: EngineEvent) => void) => {
    eventListeners.current.add(listener);
    return () => {
      eventListeners.current.delete(listener);
    };
  }, []);

  const chooseWorkspace = useCallback((workspaceId: string) => {
    if (!workspacesRef.current.some(item => item.workspaceId === workspaceId)) return;
    navigation.selectWorkspace(workspaceId);
  }, [navigation]);

  const createWorkspace = useCallback(async (input: { name?: string; root?: string }) => {
    setBusy(true);
    setError("");
    try {
      const value = await call("workspace.create", "", input);
      const values = await loadWorkspaces();
      if (!listedWorkspace(values, value.workspaceId)) {
        setError("工作区已创建，但列表尚未刷新。请在工作区列表中核对。");
        return undefined;
      }
      toast("工作区已创建", "ok");
      return value;
    } catch (reason) {
      setError(friendlyError(reason, "工作区创建失败，请检查目录。"));
      return undefined;
    } finally {
      setBusy(false);
    }
  }, [loadWorkspaces, setError]);

  const refreshDevices = useCallback(async () => {
    if (!online) return undefined;
    return await loadDevices(true);
  }, [online, loadDevices]);

  const installLab = useCallback(async (platforms: Platform[], workspaceId?: string) => {
    setBusy(true);
    setError("");
    let value: LabInstallResult;
    try {
      const params: { platforms: Platform[]; workspaceId?: string } = { platforms };
      if (workspaceId) params.workspaceId = workspaceId;
      value = await call("lab.install", workspaceId ?? "", params);
    } catch (reason) {
      setError(labInstallErrorMessage(reason));
      setBusy(false);
      return undefined;
    }
    try {
      const values = await loadWorkspaces();
      const installed = listedWorkspace(values, value.workspace.workspaceId);
      if (!installed) {
        setError("Lab 已安装，但工作区列表尚未刷新，请重新连接后打开 Lab 工作区。");
        return undefined;
      }
      await loadDevices();
      const version = value.version?.trim();
      toast(version ? `Lab ${version} 已安装` : "Lab 已安装", "ok");
      return value;
    } catch {
      setError("Lab 已安装，但工作区列表刷新失败，请重新连接后打开 Lab 工作区。");
      return undefined;
    } finally {
      setBusy(false);
    }
  }, [loadDevices, loadWorkspaces]);

  const openRun = useCallback((runId: string) => {
    navigation.navigate("runs", { workspaceId: workspaceRef.current || undefined, runId });
  }, [navigation]);

  const navigate = useCallback((next: Page, params?: NavigateParams, mode?: "push" | "replace") => {
    navigation.navigate(next, {
      workspaceId: workspaceRef.current || undefined,
      ...params,
    }, mode);
  }, [navigation]);

  const setPage = useCallback((next: Page) => {
    navigation.navigate(next, { workspaceId: workspaceRef.current || undefined });
  }, [navigation]);

  return (
    <StudioContext.Provider value={{
      connection,
      online,
      busy,
      error: alert?.message ?? "",
      setError,
      reconnect: () => setConnection("connecting"),
      workspaces,
      workspace,
      workspaceInfo,
      agentDisabled,
      chooseWorkspace,
      createWorkspace,
      installLab,
      refreshWorkspaces,
      devices,
      devicesStatus,
      deviceFailures,
      refreshDevices,
      runs: history.rows,
      allRuns: history.rows,
      runsLoading: history.loading,
      runsError: history.error,
      runNotices,
      showRunNotice: item => setRunNotices(rows => [...rows, item]),
      settleRunNotice,
      resolveApp,
      refreshRuns,
      openRun,
      subscribeEngineEvents,
      page,
      route,
      navigate,
      setPage,
    }}>
      {children}
    </StudioContext.Provider>
  );
}

export function useStudio() {
  const studio = useContext(StudioContext);
  if (!studio) throw new Error("Studio workspace context is missing");
  return studio;
}
