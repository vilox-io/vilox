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
  notice: string;
  setNotice: (message: string) => void;
  perform: <T>(work: () => Promise<T>, success?: string) => Promise<T | undefined>;
  reconnect: () => void;
  startLocalEngine: () => Promise<void>;

  workspaces: WorkspaceView[];
  workspace: string;
  workspaceInfo?: WorkspaceView;
  chooseWorkspace: (workspaceId: string) => void;
  createWorkspace: (root: string, name: string) => Promise<WorkspaceView | undefined>;
  refreshWorkspaces: () => Promise<void>;
  refresh: () => Promise<void>;

  devices: DeviceView[];
  refreshDevices: () => Promise<void>;
  runs: RunSummary[];
  refreshRuns: () => Promise<void>;
  selectedRunId: string;
  openRun: (runId: string) => void;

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

export function StudioProvider({ children }: { children: ReactNode }) {
  const [navigation] = useState(() => createNavigation(window));
  const hash = useSyncExternalStore(navigation.subscribe, () => window.location.hash);
  const route = routeTarget(hash);
  const page = route.page;

  const [connection, setConnection] = useState<ConnectionState>("connecting");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [workspaces, setWorkspaces] = useState<WorkspaceView[]>([]);
  const [workspace, setWorkspace] = useState(
    () => localStorage.getItem("vilox:selected-workspace") ?? "",
  );
  const [devices, setDevices] = useState<DeviceView[]>([]);
  const [runs, setRuns] = useState<RunSummary[]>([]);
  const [selectedRunId, setSelectedRunId] = useState("");
  const [dataRevision, setDataRevision] = useState(0);
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const mount = useRef(0);
  const online = connection === "online";

  const refreshWorkspaces = useCallback(async () => {
    const values = await call("workspace.list", "", {}) as WorkspaceView[];
    setWorkspaces(values);
    const saved = localStorage.getItem("vilox:selected-workspace") ?? "";
    const next = values.find(item => item.workspaceId === workspaceRef.current)
      ?? values.find(item => item.workspaceId === saved)
      ?? values[0];
    const workspaceId = next?.workspaceId ?? "";
    setWorkspace(workspaceId);
    if (workspaceId) localStorage.setItem("vilox:selected-workspace", workspaceId);
    else localStorage.removeItem("vilox:selected-workspace");
  }, []);

  const connect = useCallback(async () => {
    const visit = ++mount.current;
    setConnection("connecting");
    setError("");
    if (nativeStudio()) {
      try {
        await startEngine(false);
      } catch (reason) {
        if (visit !== mount.current) return;
        setError(messageOf(reason));
      }
    }
    try {
      const values = await call("workspace.list", "", {}) as WorkspaceView[];
      if (visit !== mount.current) return;
      setWorkspaces(values);
      const saved = localStorage.getItem("vilox:selected-workspace") ?? "";
      const next = values.find(item => item.workspaceId === workspaceRef.current)
        ?? values.find(item => item.workspaceId === saved)
        ?? values[0];
      const workspaceId = next?.workspaceId ?? "";
      setWorkspace(workspaceId);
      workspaceRef.current = workspaceId;
      if (workspaceId) localStorage.setItem("vilox:selected-workspace", workspaceId);
      setConnection("online");
      setDataRevision(value => value + 1);
    } catch (reason) {
      if (visit !== mount.current) return;
      setConnection("offline");
      setWorkspaces([]);
      setDevices([]);
      setRuns([]);
      setError(messageOf(reason));
    }
  }, []);

  useEffect(() => {
    void connect();
    return () => {
      mount.current++;
    };
  }, [connect]);

  useEffect(() => {
    if (!online || !workspace) {
      setDevices([]);
      setRuns([]);
      return;
    }
    let active = true;
    void Promise.all([
      call("device.list", workspace, {}) as unknown as Promise<DeviceView[]>,
      call("run.list", workspace, {}) as unknown as Promise<RunSummary[]>,
    ]).then(([nextDevices, nextRuns]) => {
      if (!active) return;
      setDevices(nextDevices);
      setRuns(nextRuns);
    }).catch(reason => {
      if (active) setError(messageOf(reason));
    });
    return () => { active = false; };
  }, [online, workspace, dataRevision]);

  useEffect(() => {
    if (!online || !workspace) return;
    let dispose: (() => void) | undefined;
    let disposed = false;
    let timer = 0;
    const refresh = (event: EngineEvent) => {
      const kind = (event.kind ?? "").toLowerCase();
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        if (disposed) return;
        if (!kind || kind.includes("device") || kind.includes("app")) {
          void call("device.list", workspace, {})
            .then(value => { if (!disposed) setDevices(value as unknown as DeviceView[]); })
            .catch(() => {});
        }
        if (!kind || kind.includes("run")) {
          void call("run.list", workspace, {})
            .then(value => { if (!disposed) setRuns(value as unknown as RunSummary[]); })
            .catch(() => {});
        }
      }, 200);
    };
    void subscribe(workspace, refresh, () => {}, "0").then(value => {
      if (disposed) value();
      else dispose = value;
    }).catch(() => {});
    return () => {
      disposed = true;
      window.clearTimeout(timer);
      dispose?.();
    };
  }, [online, workspace]);

  const chooseWorkspace = useCallback((workspaceId: string) => {
    if (workspaceRef.current === workspaceId) return;
    workspaceRef.current = workspaceId;
    setWorkspace(workspaceId);
    setSelectedRunId("");
    setDevices([]);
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

  const refresh = useCallback(async () => {
    setDataRevision(value => value + 1);
  }, []);

  const refreshDevices = useCallback(async () => {
    if (!online || !workspace) return;
    try {
      setDevices(await call("device.list", workspace, {}) as unknown as DeviceView[]);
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

  const perform = useCallback(async <T,>(work: () => Promise<T>, success?: string) => {
    setBusy(true);
    setError("");
    try {
      const result = await work();
      if (success) toast(success, "ok");
      return result;
    } catch (reason) {
      setError(messageOf(reason));
      return undefined;
    } finally {
      setBusy(false);
    }
  }, []);

  const startLocalEngine = useCallback(async () => {
    setConnection("connecting");
    setError("");
    try {
      await startEngine(true);
      await refreshWorkspaces();
      setConnection("online");
      setDataRevision(value => value + 1);
    } catch (reason) {
      setConnection("offline");
      setError(messageOf(reason));
    }
  }, [refreshWorkspaces]);

  const openRun = useCallback((runId: string) => {
    setSelectedRunId(runId);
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
      notice,
      setNotice,
      perform,
      reconnect: () => { void connect(); },
      startLocalEngine,
      workspaces,
      workspace,
      workspaceInfo,
      chooseWorkspace,
      createWorkspace,
      refreshWorkspaces,
      refresh,
      devices,
      refreshDevices,
      runs,
      refreshRuns,
      selectedRunId,
      openRun,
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
