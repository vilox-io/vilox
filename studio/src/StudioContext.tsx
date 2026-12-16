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
import { call, runUpdatedCell, StudioError, subscribe, type EngineEvent } from "./bridge";
import { createNavigation, routeTarget, type NavigateParams, type Page, type RouteTarget } from "./navigation";
import type {
  ConnectionState,
  DeviceDiscoveryFailure,
  DeviceView,
  RunSummary,
  WorkspaceView,
} from "./studio-state";
import { toast } from "./ui";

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
  createWorkspace: (name: string, root?: string) => Promise<WorkspaceView | undefined>;
  refreshWorkspaces: () => Promise<void>;

  devices: DeviceView[];
  devicesStatus: "loading" | "ready" | "error";
  deviceFailures: DeviceDiscoveryFailure[];
  refreshDevices: () => Promise<void>;
  runs: RunSummary[];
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

function selectWorkspace(values: WorkspaceView[], current: string) {
  const next = values.find(item => item.workspaceId === current)
    ?? values[0];
  return next?.workspaceId ?? "";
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

export function StudioProvider({ children }: { children: ReactNode }) {
  const [navigation] = useState(() => createNavigation(window));
  const hash = useSyncExternalStore(navigation.subscribe, () => window.location.hash);
  const route = routeTarget(hash);
  const page = route.page;
  const requestedWorkspace = route.workspaceId;

  const [connection, setConnection] = useState<ConnectionState>("connecting");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [workspaces, setWorkspaces] = useState<WorkspaceView[]>([]);
  const [workspace, setWorkspace] = useState("");
  const [devices, setDevices] = useState<DeviceView[]>([]);
  const [devicesStatus, setDevicesStatus] = useState<StudioController["devicesStatus"]>("loading");
  const [deviceFailures, setDeviceFailures] = useState<DeviceDiscoveryFailure[]>([]);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const workspacesRef = useRef(workspaces);
  workspacesRef.current = workspaces;
  const workspaceEpoch = useRef(0);
  const deviceRequest = useRef(0);
  const mount = useRef(0);
  const eventListeners = useRef(new Set<(event: EngineEvent) => void>());
  const eventCursor = useRef<{ workspace: string; cursor: string }>({ workspace: "", cursor: "0" });
  const online = connection === "online";

  const activateWorkspace = useCallback((workspaceId: string) => {
    if (workspaceRef.current === workspaceId) return;
    workspaceEpoch.current++;
    deviceRequest.current++;
    workspaceRef.current = workspaceId;
    setWorkspace(workspaceId);
    setDevices([]);
    setDevicesStatus("loading");
    setDeviceFailures([]);
    setRuns([]);
  }, []);

  const applyWorkspaceList = useCallback((values: WorkspaceView[], preferred: string) => {
    workspacesRef.current = values;
    setWorkspaces(values);
    const workspaceId = selectWorkspace(values, preferred);
    activateWorkspace(workspaceId);
  }, [activateWorkspace]);

  const refreshWorkspaces = useCallback(async () => {
    const values = await call("workspace.list", "", {}) as WorkspaceView[];
    workspacesRef.current = values;
    setWorkspaces(values);
    const requested = routeTarget(window.location.hash).workspaceId;
    if (requested) {
      activateWorkspace(listedWorkspace(values, requested));
      return;
    }
    const preferred = preferredWorkspace(values);
    if (!listedWorkspace(values, workspaceRef.current)) {
      activateWorkspace(selectWorkspace(values, preferred || workspaceRef.current));
    }
  }, [activateWorkspace]);

  useEffect(() => {
    if (!online || !workspaces.length) return;
    if (requestedWorkspace) {
      const listed = listedWorkspace(workspaces, requestedWorkspace);
      if (listed !== workspaceRef.current) {
        activateWorkspace(listed);
      }
      return;
    }
    if (!workspaceRef.current) {
      activateWorkspace(selectWorkspace(workspaces, preferredWorkspace(workspaces)));
      return;
    }
    navigation.syncWorkspace(workspaceRef.current);
  }, [online, workspaces, requestedWorkspace, activateWorkspace, navigation, workspace]);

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
      const requested = routeTarget(window.location.hash).workspaceId;
      if (requested) {
        activateWorkspace(listedWorkspace(values, requested));
      } else {
        applyWorkspaceList(
          values,
          listedWorkspace(values, workspaceRef.current) || preferredWorkspace(values),
        );
      }
      setConnection("online");
    } catch (reason) {
      if (visit !== mount.current) return;
      setConnection("offline");
      workspacesRef.current = [];
      setWorkspaces([]);
      setDeviceFailures([]);
      setRuns([]);
      // 连接失败已经由统一的 Engine 离线条表达。只有 Engine 返回的结构化错误
      // 才值得在页面里重复展示；代理断开时的非 JSON 文本属于传输实现细节。
      setError(reason instanceof StudioError ? reason.message : "");
    }
  }, [applyWorkspaceList]);

  useEffect(() => {
    void connect();
    return () => {
      mount.current++;
    };
  }, [connect]);

  const loadDevices = useCallback(async (workspaceId: string, epoch: number, options?: { reportError?: boolean; foreground?: boolean }) => {
    if (!workspaceId) return;
    const request = ++deviceRequest.current;
    const current = () => epoch === workspaceEpoch.current && request === deviceRequest.current && workspaceRef.current === workspaceId;
    if (options?.foreground) setDevicesStatus("loading");
    try {
      const value = await call("device.list", workspaceId, {});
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

  useEffect(() => {
    if (!online || !workspace) {
      deviceRequest.current++;
      setDevices([]);
      setDevicesStatus("loading");
      setDeviceFailures([]);
      setRuns([]);
      return;
    }
    const epoch = workspaceEpoch.current;
    let active = true;
    void loadDevices(workspace, epoch, { reportError: true, foreground: true });
    void (call("run.list", workspace, {}) as unknown as Promise<RunSummary[]>)
      .then(value => {
        if (!active || epoch !== workspaceEpoch.current) return;
        setRuns(value);
      })
      .catch(reason => {
        if (active && epoch === workspaceEpoch.current) setError(messageOf(reason));
      });
    return () => { active = false; };
  }, [online, workspace, loadDevices]);

  useEffect(() => {
    if (!online || !workspace) return;
    const epoch = workspaceEpoch.current;
    let dispose: (() => void) | undefined;
    let disposed = false;
    let timer = 0;
    const pending = { device: false, run: false };
    const refresh = (event: EngineEvent) => {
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
        if (scope.device) {
          void loadDevices(workspace, epoch);
        }
        if (scope.run) {
          void call("run.list", workspace, {})
            .then(value => {
              if (!disposed && epoch === workspaceEpoch.current) setRuns(value as unknown as RunSummary[]);
            })
            .catch(() => {});
        }
      }, 200);
    };
    // Resume from the last seq this workspace delivered rather than "0": the
    // store's seq survives an Engine restart, so a dropped stream that
    // re-subscribes at zero replays the workspace's entire event history and
    // turns every replayed frame into a redundant full device/run refetch. The
    // cursor is keyed by workspace so switching workspaces can never carry one
    // workspace's position into another's stream.
    const cursor = eventCursor.current.workspace === workspace ? eventCursor.current.cursor : "0";
    void subscribe(workspace, refresh, lastEventId => {
      eventCursor.current = { workspace, cursor: lastEventId };
      if (!disposed) {
        // The event stream ending proves only that the notification channel
        // stopped, not that Engine is unreachable. Re-check the RPC fact once.
        // connect() starts no subscription when this check fails, so a failed
        // reconnect cannot emit vilox:offline and loop back here.
        void connect();
      }
    }, cursor).then(value => {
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
  }, [online, workspace, connect, loadDevices]);

  const subscribeEngineEvents = useCallback((listener: (event: EngineEvent) => void) => {
    eventListeners.current.add(listener);
    return () => {
      eventListeners.current.delete(listener);
    };
  }, []);

  const chooseWorkspace = useCallback((workspaceId: string) => {
    if (!workspacesRef.current.some(item => item.workspaceId === workspaceId)) return;
    rememberWorkspace(workspaceId);
    if (workspaceRef.current === workspaceId) return;
    navigation.selectWorkspace(workspaceId);
  }, [navigation]);

  const createWorkspace = useCallback(async (name: string, root?: string) => {
    setBusy(true);
    setError("");
    try {
      const value = await call("workspace.create", "", { name, root });
      const values = await call("workspace.list", "", {}) as WorkspaceView[];
      workspacesRef.current = values;
      setWorkspaces(values);
      const listed = listedWorkspace(values, value.workspaceId);
      if (!listed) {
        throw new Error("WORKSPACE_CREATE_UNLISTED");
      }
      activateWorkspace(listed);
      rememberWorkspace(listed);
      navigation.selectWorkspace(listed);
      toast("工作区已创建", "ok");
      return value;
    } catch (reason) {
      setError(messageOf(reason));
      return undefined;
    } finally {
      setBusy(false);
    }
  }, [navigation]);

  const refreshDevices = useCallback(async () => {
    if (!online || !workspace) return;
    await loadDevices(workspace, workspaceEpoch.current, { reportError: true, foreground: true });
  }, [online, workspace, loadDevices]);

  const refreshRuns = useCallback(async () => {
    if (!online || !workspace) return;
    try {
      setRuns(await call("run.list", workspace, {}) as unknown as RunSummary[]);
    } catch (reason) {
      setError(messageOf(reason));
    }
  }, [online, workspace]);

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

  const workspaceInfo = workspaces.find(item => item.workspaceId === workspace);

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
