import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { call, runUpdatedCell, StudioError, subscribe, type EngineEvent } from "./bridge";
import { friendlyError } from "./features/workspace-management/app-management";
import { createNavigation, routeTarget, type NavigateParams, type Page, type RouteTarget } from "./navigation";
import type {
  ConnectionState,
  DeviceDiscoveryFailure,
  DeviceView,
  RunSummary,
  WorkspaceView,
} from "./studio-state";
import { toast } from "./ui";

export type ApplicationRun = RunSummary & { workspaceId: string; appName: string };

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
  chooseWorkspace: (workspaceId: string) => void;
  createWorkspace: (input: { name?: string; root?: string; example?: boolean }) => Promise<WorkspaceView | undefined>;
  refreshWorkspaces: () => Promise<void>;

  devices: DeviceView[];
  devicesStatus: "loading" | "ready" | "error";
  deviceFailures: DeviceDiscoveryFailure[];
  refreshDevices: () => Promise<void>;
  runs: RunSummary[];
  allRuns: ApplicationRun[];
  resolveApp: (text: string) => WorkspaceView | undefined;
  refreshRuns: () => Promise<void>;
  openRun: (runId: string) => void;
  subscribeEngineEvents: (listener: (event: EngineEvent) => void) => () => void;

  page: Page;
  route: RouteTarget;
  navigate: (page: Page, params?: NavigateParams) => void;
  setPage: (page: Page) => void;
}

export const StudioContext = createContext<StudioController | null>(null);

const WORKSPACE_PREFERENCE_KEY = "vilox.workspace";

function messageOf(reason: unknown) {
  if (reason instanceof StudioError) return reason.message;
  if (reason instanceof Error) return reason.message;
  return String(reason);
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
  const [runRows, setAllRuns] = useState<ApplicationRun[]>([]);
  const requestedWorkspace = route.workspaceId;

  const [connection, setConnection] = useState<ConnectionState>("connecting");
  const online = connection === "online";
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [workspaces, setWorkspaces] = useState<WorkspaceView[]>([]);
  // Resolve a deep link in the same render as its object ID. A delayed
  // state update could briefly read a different application's same-named case.
  const workspace = requestedWorkspace
    ? listedWorkspace(workspaces, requestedWorkspace)
    : preferredWorkspace(workspaces) || (workspaces.find(item => item.exampleCase) ?? workspaces[0])?.workspaceId || "";
  const workspaceInfo = workspaces.find(item => item.workspaceId === workspace);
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
  const allRuns = useMemo(() => runRows.filter(run => run.workspaceId === workspace), [runRows, workspace]);
  const runs = allRuns;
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
  workspacesRef.current = workspaces;
  const deviceRequest = useRef(0);
  const mount = useRef(0);
  const eventListeners = useRef(new Set<(event: EngineEvent) => void>());
  const eventCursor = useRef("0");

  const refreshWorkspaces = useCallback(async () => {
    const values = await call("workspace.list", "", {});
    workspacesRef.current = values;
    setWorkspaces(values);
  }, []);

  // A dropped event stream only re-checks reachability, so an Engine the user
  // stopped stays stopped until the user explicitly reconnects.
  const connect = useCallback(async () => {
    const visit = ++mount.current;
    setConnection("connecting");
    setError("");
    try {
      const values = await call("workspace.list", "", {}) as WorkspaceView[];
      if (visit !== mount.current) return;
      workspacesRef.current = values;
      setWorkspaces(values);
      setConnection("online");
    } catch (reason) {
      if (visit !== mount.current) return;
      setConnection("offline");
      workspacesRef.current = [];
      setWorkspaces([]);
      setDeviceFailures([]);
      setAllRuns([]);
      // 连接失败已经由统一的 Engine 离线条表达。只有 Engine 返回的结构化错误
      // 才值得在页面里重复展示；代理断开时的非 JSON 文本属于传输实现细节。
      setError(reason instanceof StudioError ? reason.message : "");
    }
  }, []);

  useEffect(() => {
    void connect();
    return () => {
      mount.current++;
    };
  }, [connect]);

  const loadDevices = useCallback(async (options?: { reportError?: boolean; foreground?: boolean }) => {
    const request = ++deviceRequest.current;
    const current = () => request === deviceRequest.current;
    if (options?.foreground) setDevicesStatus("loading");
    try {
      const value = await call("device.list", "", {});
      if (!current()) return;
      setDevices(value.devices);
      setDeviceFailures(value.failures ?? []);
      setDevicesStatus("ready");
    } catch (reason) {
      if (!current()) return;
      setDevicesStatus("error");
      if (options?.reportError) setError(messageOf(reason));
    }
  }, []);

  const refreshRuns = useCallback(async () => {
    if (!online || !workspace) return;
    const request = ++runRequest.current;
    try {
      const rows = await call("run.list", workspace, {});
      if (request === runRequest.current) {
        setAllRuns(rows.map(row => ({
          ...row, workspaceId: workspace, appName: row.appName || workspaceInfo?.name || "",
        })));
      }
    } catch (reason) {
      if (request === runRequest.current) setError(messageOf(reason));
    }
  }, [online, workspace, workspaceInfo]);

  useEffect(() => {
    if (!online) {
      deviceRequest.current++;
      runRequest.current++;
      setDevices([]);
      setDevicesStatus("loading");
      setDeviceFailures([]);
      setAllRuns([]);
      return;
    }
    void loadDevices({ reportError: true, foreground: true });
  }, [online, loadDevices]);

  useEffect(() => {
    void refreshRuns();
  }, [refreshRuns, workspaces]);

  useEffect(() => {
    if (!online) return;
    let dispose: (() => void) | undefined;
    let disposed = false;
    let timer = 0;
    const pending = { device: false, run: false };
    const refresh = (event: EngineEvent) => {
      if (event.workspaceId && event.workspaceId !== workspaceRef.current) return;
      for (const listener of eventListeners.current) listener(event);
      const kind = (event.kind ?? "").toLowerCase();
      const runCell = runUpdatedCell(event);
      // Accumulate what needs refreshing across events instead of restarting
      // the timer per event: a dense stream (capture.flow) must not starve the
      // flush, and a later event must not erase an earlier event's scope.
      if (!kind || kind.includes("device") || kind.includes("app")) pending.device = true;
      if (!kind || (kind.includes("run") && !runCell)) pending.run = true;
      if (!pending.device && !pending.run) return;
      if (timer) return;
      timer = window.setTimeout(() => {
        timer = 0;
        if (disposed) return;
        const scope = { device: pending.device, run: pending.run };
        pending.device = false;
        pending.run = false;
        if (scope.device) void loadDevices();
        if (scope.run) void refreshRuns();
      }, 200);
    };
    // A single operator event stream follows all applications across navigation.
    void subscribe("", refresh, lastEventId => {
      eventCursor.current = lastEventId;
      if (!disposed) {
        // The event stream ending proves only that the notification channel
        // stopped, not that Engine is unreachable. Re-check the RPC fact once.
        // connect() starts no subscription when this check fails, so a failed
        // reconnect cannot emit vilox:offline and loop back here.
        void connect();
      }
    }, eventCursor.current).then(value => {
      if (disposed) value();
      else dispose = value;
    }).catch(() => {
      if (!disposed) setConnection("offline");
    });
    return () => {
      disposed = true;
      window.clearTimeout(timer);
      dispose?.();
    };
  }, [online, connect, loadDevices, refreshRuns]);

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

  const createWorkspace = useCallback(async (input: { name?: string; root?: string; example?: boolean }) => {
    setBusy(true);
    setError("");
    try {
      const params: { name?: string; root?: string; example?: boolean } = {};
      if (input.name !== undefined) params.name = input.name;
      if (input.root !== undefined) params.root = input.root;
      if (input.example) params.example = true;
      const value = await call("workspace.create", "", params);
      const values = await call("workspace.list", "", {}) as WorkspaceView[];
      workspacesRef.current = values;
      setWorkspaces(values);
      const listed = listedWorkspace(values, value.workspaceId);
      if (!listed) {
        throw new Error("WORKSPACE_CREATE_UNLISTED");
      }
      navigation.selectWorkspace(listed);
      toast("工作区已创建", "ok");
      return value;
    } catch (reason) {
      setError(friendlyError(reason, "工作区创建失败，请检查目录。"));
      return undefined;
    } finally {
      setBusy(false);
    }
  }, [navigation]);

  const refreshDevices = useCallback(async () => {
    if (online) await loadDevices({ reportError: true, foreground: true });
  }, [online, loadDevices]);

  const openRun = useCallback((runId: string) => {
    navigation.navigate("runs", { workspaceId: workspaceRef.current || undefined, runId });
  }, [navigation]);

  const navigate = useCallback((next: Page, params?: NavigateParams) => {
    navigation.navigate(next, {
      workspaceId: workspaceRef.current || undefined,
      ...params,
    });
  }, [navigation]);

  const setPage = useCallback((next: Page) => {
    navigation.navigate(next, { workspaceId: workspaceRef.current || undefined });
  }, [navigation]);

  return (
    <StudioContext.Provider value={{
      connection,
      online,
      busy,
      error,
      setError,
      reconnect: () => { void connect(); },
      workspaces,
      workspace,
      workspaceInfo,
      chooseWorkspace,
      createWorkspace,
      refreshWorkspaces,
      devices,
      devicesStatus,
      deviceFailures,
      refreshDevices,
      runs,
      allRuns,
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
