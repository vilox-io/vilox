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
import { call, startEngine, StudioError, subscribe, type EngineEvent } from "./bridge";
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
  createWorkspace: (root: string, name: string) => Promise<WorkspaceView | undefined>;
  refreshWorkspaces: () => Promise<void>;

  devices: DeviceView[];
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

function messageOf(reason: unknown) {
  if (reason instanceof StudioError) return reason.message;
  if (reason instanceof Error) return reason.message;
  return String(reason);
}

function nativeStudio() {
  return "__TAURI_INTERNALS__" in window;
}

function selectWorkspace(values: WorkspaceView[], current: string) {
  const saved = localStorage.getItem("vilox:selected-workspace") ?? "";
  const next = values.find(item => item.workspaceId === current)
    ?? values.find(item => item.workspaceId === saved)
    ?? values[0];
  const workspaceId = next?.workspaceId ?? "";
  if (workspaceId) localStorage.setItem("vilox:selected-workspace", workspaceId);
  else localStorage.removeItem("vilox:selected-workspace");
  return workspaceId;
}

export function StudioProvider({ children }: { children: ReactNode }) {
  const [navigation] = useState(() => createNavigation(window));
  const hash = useSyncExternalStore(navigation.subscribe, () => window.location.hash);
  const route = routeTarget(hash);
  const page = route.page;

  const [connection, setConnection] = useState<ConnectionState>("connecting");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [workspaces, setWorkspaces] = useState<WorkspaceView[]>([]);
  const [workspace, setWorkspace] = useState(
    () => localStorage.getItem("vilox:selected-workspace") ?? "",
  );
  const [devices, setDevices] = useState<DeviceView[]>([]);
  const [deviceFailures, setDeviceFailures] = useState<DeviceDiscoveryFailure[]>([]);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const mount = useRef(0);
  const eventListeners = useRef(new Set<(event: EngineEvent) => void>());
  const online = connection === "online";
  const connectionRef = useRef(connection);
  connectionRef.current = connection;

  const refreshWorkspaces = useCallback(async () => {
    const values = await call("workspace.list", "", {}) as WorkspaceView[];
    setWorkspaces(values);
    const workspaceId = selectWorkspace(values, workspaceRef.current);
    setWorkspace(workspaceId);
    workspaceRef.current = workspaceId;
  }, []);

  // start=true only for the user's own intent to use Studio (opening it, the
  // reconnect button). A dropped event stream or a restored window only
  // re-checks reachability, so an Engine the user stopped stays stopped.
  const connect = useCallback(async (start: boolean) => {
    const visit = ++mount.current;
    setConnection("connecting");
    setError("");
    if (start && nativeStudio()) {
      try {
        await startEngine(true);
      } catch (reason) {
        if (visit !== mount.current) return;
        setError(messageOf(reason));
      }
    }
    try {
      const values = await call("workspace.list", "", {}) as WorkspaceView[];
      if (visit !== mount.current) return;
      setWorkspaces(values);
      const workspaceId = selectWorkspace(values, workspaceRef.current);
      setWorkspace(workspaceId);
      workspaceRef.current = workspaceId;
      setConnection("online");
    } catch (reason) {
      if (visit !== mount.current) return;
      setConnection("offline");
      setWorkspaces([]);
      setDeviceFailures([]);
      setRuns([]);
      setError(messageOf(reason));
    }
  }, []);

  useEffect(() => {
    void connect(true);
    return () => {
      mount.current++;
    };
  }, [connect]);

  useEffect(() => {
    if (!online || !workspace) {
      setDeviceFailures([]);
      setRuns([]);
      return;
    }
    let active = true;
    void Promise.all([
      call("device.list", workspace, {}),
      call("run.list", workspace, {}) as unknown as Promise<RunSummary[]>,
    ]).then(([nextDevices, nextRuns]) => {
      if (!active) return;
      setDevices(nextDevices.devices);
      setDeviceFailures(nextDevices.failures ?? []);
      setRuns(nextRuns);
    }).catch(reason => {
      if (active) setError(messageOf(reason));
    });
    return () => { active = false; };
  }, [online, workspace]);

  useEffect(() => {
    if (!online || !workspace) return;
    let dispose: (() => void) | undefined;
    let disposed = false;
    let timer = 0;
    const refresh = (event: EngineEvent) => {
      for (const listener of eventListeners.current) listener(event);
      const kind = (event.kind ?? "").toLowerCase();
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        if (disposed) return;
        if (!kind || kind.includes("device") || kind.includes("app")) {
          void call("device.list", workspace, {})
            .then(value => {
              if (!disposed) {
                setDevices(value.devices);
                setDeviceFailures(value.failures ?? []);
              }
            })
            .catch(() => {});
        }
        if (!kind || kind.includes("run")) {
          void call("run.list", workspace, {})
            .then(value => { if (!disposed) setRuns(value as unknown as RunSummary[]); })
            .catch(() => {});
        }
      }, 200);
    };
    void subscribe(workspace, refresh, () => {
      if (!disposed) {
        // The event stream ending proves only that the notification channel
        // stopped, not that Engine is unreachable. Re-check the RPC fact once.
        // connect() starts no subscription when this check fails, so a failed
        // reconnect cannot emit vilox:offline and loop back here.
        void connect(false);
      }
    }, "0").then(value => {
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
  }, [online, workspace, connect]);

  useEffect(() => {
    if (!nativeStudio()) return;
    let disposed = false;
    let unlisten: (() => void) | undefined;
    // Tray "open" and restoring the hidden window both end in a focus event.
    void import("@tauri-apps/api/window")
      .then(({ getCurrentWindow }) => getCurrentWindow().onFocusChanged(({ payload: focused }) => {
        if (focused && !disposed && connectionRef.current === "offline") void connect(false);
      }))
      .then(value => {
        if (disposed) value();
        else unlisten = value;
      })
      .catch(() => {});
    return () => {
      disposed = true;
      unlisten?.();
    };
  }, [connect]);

  const subscribeEngineEvents = useCallback((listener: (event: EngineEvent) => void) => {
    eventListeners.current.add(listener);
    return () => {
      eventListeners.current.delete(listener);
    };
  }, []);

  const chooseWorkspace = useCallback((workspaceId: string) => {
    if (workspaceRef.current === workspaceId) return;
    workspaceRef.current = workspaceId;
    setWorkspace(workspaceId);
    setDevices([]);
    setDeviceFailures([]);
    setRuns([]);
    if (workspaceId) localStorage.setItem("vilox:selected-workspace", workspaceId);
    else localStorage.removeItem("vilox:selected-workspace");
  }, []);

  const createWorkspace = useCallback(async (root: string, name: string) => {
    setBusy(true);
    setError("");
    try {
      const value = await call("workspace.create", "", { root, name }) as WorkspaceView;
      await refreshWorkspaces();
      chooseWorkspace(value.workspaceId);
      toast("工作区已创建", "ok");
      return value;
    } catch (reason) {
      setError(messageOf(reason));
      return undefined;
    } finally {
      setBusy(false);
    }
  }, [chooseWorkspace, refreshWorkspaces]);

  const refreshDevices = useCallback(async () => {
    if (!online || !workspace) return;
    try {
      const value = await call("device.list", workspace, {});
      setDevices(value.devices);
      setDeviceFailures(value.failures ?? []);
    } catch (reason) {
      setError(messageOf(reason));
    }
  }, [online, workspace]);

  const refreshRuns = useCallback(async () => {
    if (!online || !workspace) return;
    try {
      setRuns(await call("run.list", workspace, {}) as unknown as RunSummary[]);
    } catch (reason) {
      setError(messageOf(reason));
    }
  }, [online, workspace]);

  const openRun = useCallback((runId: string) => {
    navigation.navigate("runs", { runId });
  }, [navigation]);

  const navigate = useCallback((next: Page, params?: NavigateParams) => {
    navigation.navigate(next, params);
  }, [navigation]);

  const setPage = useCallback((next: Page) => {
    navigation.navigate(next);
  }, [navigation]);

  const workspaceInfo = workspaces.find(item => item.workspaceId === workspace);

  return (
    <StudioContext.Provider value={{
      connection,
      online,
      busy,
      error,
      setError,
      reconnect: () => { void connect(true); },
      workspaces,
      workspace,
      workspaceInfo,
      chooseWorkspace,
      createWorkspace,
      refreshWorkspaces,
      devices,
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
