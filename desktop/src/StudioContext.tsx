import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { call, StudioError, subscribe, startEngine } from "./bridge";
import { cachedReports } from "./cache";
import { SCHEMA_HASH } from "./generated/protocol";
import type { CaseDraftBase } from "./generated/protocol";
import {
  retainDownloadFeedback,
  subscribeNativeDownloads,
} from "./native-download";
import {
  createSnapshotRefreshCoordinator,
  snapshotCollectionsForEvent,
  STUDIO_COLLECTIONS,
  type SnapshotRefreshCoordinator,
  type StudioCollection,
} from "./snapshot-refresh";
import { createNavigation, type Page } from "./navigation";
import {
  createStudioStore,
  openCurrentReport,
  type StudioState,
  type StudioSnapshot,
  type StudioHistoryPage,
  type HistoryState,
} from "./studio-state";

export function useStudioController(readOnlyReport = false) {
  const [store] = useState(() =>
    createStudioStore(
      localStorage.getItem("vilox:selected-workspace") ?? "",
      !("__TAURI_INTERNALS__" in window),
    ),
  );
  const state = useSyncExternalStore(store.subscribe, store.read);
  const binding = <K extends keyof StudioState>(key: K) =>
    [state[key], store.setter(key)] as const;
  const [navigation] = useState(() => createNavigation(window));
  const page = useSyncExternalStore(navigation.subscribe, navigation.read);
  const setPage = navigation.navigate;
  const [workspaces, setWorkspaces] = binding("workspaces");
  const [workspace, setWorkspace] = binding("workspace");
  const [devices, setDevices] = binding("devices");
  const [, setDeviceOccupancies] = binding("deviceOccupancies");
  const [candidates, setCandidates] = binding("candidates");
  const [manualHolds, setManualHolds] = binding("manualHolds");
  const [preparations, setPreparations] = binding("preparations");
  const [runs, setRuns] = binding("runs");
  const [drafts, setDrafts] = binding("drafts");
  const [draftOpenRequest, setDraftOpenRequest] = binding("draftOpenRequest");
  const draftOpenSequence = useRef(0);
  const [versions, setVersions] = binding("versions");
  const [sessions, setSessions] = binding("sessions");
  const [history, setHistory] = binding("history");
  const historyCurrent = useRef<HistoryState>({});
  const freshHistory = useRef<Set<StudioCollection> | null>(null);
  const [loadingPages, setLoadingPages] = binding("loadingPages");
  const [historyError, setHistoryError] = binding("historyError");
  const [connection, setConnection] = binding("connection");
  // Control is enabled only after a validated snapshot confirms the connection.
  const online = connection === "online";
  const connectionOnline = useRef(online);
  connectionOnline.current = online;
  const [snapshotAsOf, setSnapshotAsOf] = binding("snapshotAsOf");
  const deviceEventCursor = useRef("0");
  const [busy, setBusy] = binding("busy");
  const [error, setError] = binding("error");
  const [reportCacheWarning, setReportCacheWarning] =
    binding("reportCacheWarning");
  const [notice, setNotice] = binding("notice");
  const [downloads, setDownloads] = binding("downloads");
  useEffect(
    () =>
      subscribeNativeDownloads("__TAURI_INTERNALS__" in window, (feedback) => {
        setDownloads((current) => retainDownloadFeedback(current, feedback));
      }),
    [],
  );
  const [dialog, setDialog] = binding("dialog");
  const [report, setReport] = binding("report");
  useEffect(() => {
    if (page !== "runs") setReport(null);
  }, [page]);

  const [exploreDevices, setExploreDevices] = binding("exploreDevices");
  const [selectedRun, setSelectedRun] = binding("selectedRun");
  const [attention, setAttention] = binding("attention");

  useEffect(() => {
    if (!attention) return;
    const current = devices.find(
      (device) => device.deviceId === attention.device.deviceId,
    );
    if (current !== attention.device) {
      setAttention(current ? { ...attention, device: current } : null);
    }
  }, [devices, attention]);
  const [search, setSearch] = binding("search");
  const [connectionRevision, setConnectionRevision] =
    binding("connectionRevision");
  const [runActivity, setRunActivity] = binding("runActivity");
  const [startupComplete, setStartupComplete] = binding("startupComplete");
  useEffect(() => {
    if (!("__TAURI_INTERNALS__" in window)) return;
    let disposed = false;
    void startEngine(false)
      .catch((reason) => {
        if (!disposed)
          setError(
            reason instanceof Error ? reason.message : "执行引擎启动结果未确认",
          );
      })
      .finally(() => {
        if (!disposed) setStartupComplete(true);
      });
    return () => {
      disposed = true;
    };
  }, []);
  const selectedWorkspace = useRef(workspace);
  selectedWorkspace.current = workspace;
  const mounted = useRef(true);
  const workspaceVisit = useRef(0);
  const refreshOwner = useRef<{
    key: string;
    coordinator: SnapshotRefreshCoordinator;
  } | null>(null);
  const reportRequest = useRef(0);
  const visit = workspaceVisit.current;
  const operations = useRef(new Map<number, number>());
  function openDraft(sourceWorkspace: string, reference: CaseDraftBase) {
    if (
      !mounted.current ||
      selectedWorkspace.current !== workspace ||
      workspaceVisit.current !== visit
    )
      return;
    if (
      sourceWorkspace !== workspace ||
      !reference ||
      typeof reference.caseId !== "string" ||
      !reference.caseId ||
      !Number.isSafeInteger(reference.revision) ||
      reference.revision < 1
    ) {
      setError("草稿来源身份与当前工作区不一致，未打开草稿。");
      return;
    }
    if (!connectionOnline.current) {
      setError("执行引擎连接尚未就绪，暂时无法核对并打开当前草稿。");
      return;
    }
    setDraftOpenRequest({
      caseId: reference.caseId,
      revision: reference.revision,
      workspaceId: sourceWorkspace,
      request: ++draftOpenSequence.current,
    });
    setReport(null);
    setPage("cases");
  }
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      refreshOwner.current?.coordinator.dispose();
      refreshOwner.current = null;
    };
  }, []);
  const chooseWorkspace = useCallback(
    (next: string) =>
      store.transaction(() => {
        if (selectedWorkspace.current !== next) {
          workspaceVisit.current++;
          refreshOwner.current?.coordinator.dispose();
          refreshOwner.current = null;
        }
        selectedWorkspace.current = next;
        setWorkspace(next);
        store.set("selectedDeviceId", "");
        store.set("workbenchDefinition", "");
        store.set("workbenchDevices", []);
        store.set("workbenchNetworkSessions", {});
        setManualHolds([]);
        setDevices([]);
        setDeviceOccupancies([]);
        setPreparations([]);
        setCandidates([]);
        setReport(null);
        setSelectedRun(null);
        setAttention(null);
        setDialog(null);
        setExploreDevices([]);
        setDraftOpenRequest(undefined);
        historyCurrent.current = {};
        setHistory({});
        setLoadingPages([]);
        setHistoryError("");
        setRuns([]);
        setDrafts([]);
        setVersions([]);
        setSessions([]);
        setSnapshotAsOf("0");
        setError("");
        setNotice("");
        setReportCacheWarning("");
        setBusy((operations.current.get(workspaceVisit.current) ?? 0) > 0);
        if (next) localStorage.setItem("vilox:selected-workspace", next);
        else localStorage.removeItem("vilox:selected-workspace");
      }),
    [store],
  );
  const refresh = useCallback(
    (
      collections: StudioCollection[] = [...STUDIO_COLLECTIONS],
    ): Promise<boolean> => {
      const current = () =>
        mounted.current &&
        selectedWorkspace.current === workspace &&
        workspaceVisit.current === visit;
      if (!current()) return Promise.resolve(false);
      const key = visit + ":" + workspace;
      if (refreshOwner.current?.key !== key) {
        refreshOwner.current?.coordinator.dispose();
        historyCurrent.current = {};
        setHistory({});
        function publishPage(
          value: StudioHistoryPage,
          append: boolean,
          cursor?: string,
        ) {
          if (
            !value ||
            !STUDIO_COLLECTIONS.includes(value.collection) ||
            !/^(0|[1-9][0-9]*)$/.test(value.revision) ||
            typeof value.asOf !== "string" ||
            typeof value.unchanged !== "boolean"
          )
            throw new StudioError(
              "STUDIO_SNAPSHOT_INVALID",
              "历史列表响应无效。",
            );
          const previous = historyCurrent.current[value.collection];
          if (value.unchanged) {
            if (append || !previous || previous.revision !== value.revision)
              throw new StudioError(
                "STUDIO_SNAPSHOT_INVALID",
                "历史列表缺少可核对的版本。",
              );
            return;
          }
          if (
            !Array.isArray(value.items) || !Array.isArray(value.rejected) ||
            (value.nextCursor !== undefined &&
              (typeof value.nextCursor !== "string" || !value.nextCursor))
          )
            throw new StudioError(
              "STUDIO_SNAPSHOT_INVALID",
              "历史列表分页响应不完整。",
            );
          if (
            append &&
            (!previous ||
              previous.stale ||
              previous.revision !== value.revision ||
              previous.nextCursor !== cursor)
          )
            throw new StudioError(
              "STUDIO_PAGE_STALE",
              "列表已变化，请重新读取该列表。",
            );
          switch (value.collection) {
            case "runs": {
              const items = value.items;
              setRuns((before) => (append ? [...before, ...items] : items));
              break;
            }
            case "drafts": {
              const items = value.items;
              setDrafts((before) => (append ? [...before, ...items] : items));
              break;
            }
            case "versions": {
              const items = value.items;
              setVersions((before) => (append ? [...before, ...items] : items));
              break;
            }
            case "sessions": {
              const items = value.items;
              setSessions((before) => (append ? [...before, ...items] : items));
              break;
            }
          }
          historyCurrent.current = {
            ...historyCurrent.current,
            [value.collection]: {
              revision: value.revision,
              nextCursor: value.nextCursor,
              count: (append ? previous!.count : 0) + value.items.length,
              rejected: append ? [...previous!.rejected, ...value.rejected] : value.rejected,
              stale: false,
            },
          };
          setHistory(historyCurrent.current);
        }
        const coordinator = createSnapshotRefreshCoordinator<
          StudioSnapshot | StudioHistoryPage
        >({
          current,
          read: (job) => {
            if (job.kind === "page") {
              if (
                historyCurrent.current[job.collection]?.nextCursor !==
                job.cursor
              )
                return Promise.reject(
                  new StudioError(
                    "STUDIO_PAGE_SUPERSEDED",
                    "该列表已被较新的读取替换。",
                  ),
                );
              return call("studio.page", workspace, {
                collection: job.collection,
                cursor: job.cursor,
              });
            }
            return call("studio.snapshot", workspace, {
              collections: job.collections,
              knownRevisions: Object.fromEntries(
                Object.entries(historyCurrent.current).filter(([name]) => !freshHistory.current?.has(name as StudioCollection)).map(([name, state]) => [
                  name,
                  state!.revision,
                ]),
              ),
            });
          },
          publish(value, job) {
            return store.transaction(() => {
              if (job.kind === "page") {
                publishPage(value as StudioHistoryPage, true, job.cursor);
                setHistoryError("");
                return true;
              }
              const snapshot = value as StudioSnapshot;
              if (snapshot.schemaHash !== SCHEMA_HASH)
                throw new StudioError(
                  "PROTOCOL_SCHEMA_MISMATCH",
                  "执行引擎与客户端版本不一致，请启动与当前客户端匹配的执行引擎。",
                );
              if (
                typeof snapshot.asOf !== "string" ||
                !snapshot.pages ||
                !snapshot.revisions ||
                [
                  snapshot.workspaces,
                  snapshot.devices,
                  snapshot.deviceOccupancies,
                  snapshot.candidates,
                  snapshot.manualHolds,
                  snapshot.preparations,
                ].some((value) => !Array.isArray(value))
              )
                throw new StudioError(
                  "STUDIO_SNAPSHOT_INVALID",
                  "执行引擎的工作区事实不完整，请启动当前版本执行引擎。",
                );
              if (!workspace && snapshot.workspaces.length) {
                chooseWorkspace(snapshot.workspaces[0].workspaceId);
                return false;
              }
              // Validate every prerequisite before advancing the editor/verification boundary.
              for (const collection of job.collections) {
                const page = snapshot.pages[collection];
                if (
                  workspace &&
                  (!page ||
                    page.collection !== collection ||
                    page.asOf !== snapshot.asOf ||
                    page.revision !== snapshot.revisions[collection])
                )
                  throw new StudioError(
                    "STUDIO_SNAPSHOT_INVALID",
                    "执行引擎缺少请求的历史集合版本。",
                  );
                if (
                  page &&
                  (!/^(0|[1-9][0-9]*)$/.test(page.revision) ||
                    typeof page.unchanged !== "boolean" ||
                    (page.unchanged
                      ? historyCurrent.current[collection]?.revision !==
                        page.revision
                      : !Array.isArray(page.items) || !Array.isArray(page.rejected)) ||
                    (page.nextCursor !== undefined &&
                      (typeof page.nextCursor !== "string" ||
                        !page.nextCursor)))
                )
                  throw new StudioError(
                    "STUDIO_SNAPSHOT_INVALID",
                    "执行引擎的历史集合内容不完整。",
                  );
              }
              for (const collection of job.collections)
                if (snapshot.pages[collection])
                  publishPage(snapshot.pages[collection]!, false);
              setConnection("online");
              setWorkspaces(snapshot.workspaces);
              setDevices(snapshot.devices);
              setDeviceOccupancies(snapshot.deviceOccupancies);
              setCandidates(snapshot.candidates);
              setManualHolds(snapshot.manualHolds);
              setPreparations(snapshot.preparations);
              deviceEventCursor.current = snapshot.asOf;
              setHistoryError("");
              if (
                job.collections.includes("drafts") &&
                job.collections.includes("versions")
              )
                setSnapshotAsOf(snapshot.asOf);
              return true;
            });
          },
          async failed(e, job) {
            if (job.kind === "page") {
              const code = e instanceof StudioError ? e.code : "";
              if (code === "STUDIO_PAGE_SUPERSEDED") return;
              setHistoryError(
                code === "STUDIO_PAGE_ITEM_TOO_LARGE"
                  ? "单条历史记录无法放入 8 MiB 页面预算（含必要元数据），请缩小该用例或记录后重新载入；内容未截断。"
                  : e instanceof Error
                    ? e.message
                    : "加载更多失败。",
              );
              if (code === "STUDIO_PAGE_STALE") {
                const previous = historyCurrent.current[job.collection];
                if (previous) {
                  historyCurrent.current = {
                    ...historyCurrent.current,
                    [job.collection]: { ...previous, nextCursor: undefined, stale: true },
                  };
                  setHistory(historyCurrent.current);
                }
                // Keep the loaded facts, including rejected records, until a
                // successful read replaces this collection's old revision.
                coordinator.invalidate([job.collection]);
              }
              return;
            }
            if (
              e instanceof StudioError &&
              ["PROTOCOL_SCHEMA_MISMATCH", "STUDIO_SNAPSHOT_INVALID"].includes(
                e.code,
              )
            )
              setError(e.message);
            if (
              e instanceof StudioError &&
              e.code === "STUDIO_SNAPSHOT_LIVE_TOO_LARGE"
            )
              setError(
                "当前设备与工作区事实超过 8 MiB 预算，请缩小当前设备清单或工作区配置后重新连接；内容未截断。",
              );
            if (
              e instanceof StudioError &&
              e.code === "NOT_FOUND" &&
              workspace
            ) {
              chooseWorkspace("");
              setConnection("online");
              return;
            }
            if (
              e instanceof StudioError &&
              e.code === "STUDIO_PAGE_ITEM_TOO_LARGE"
            ) {
              setHistoryError(
                "单条历史记录无法放入 8 MiB 页面预算（含必要元数据），请缩小该用例或记录后重新载入；内容未截断。",
              );
              if (store.read().connection !== "online") setConnection("failed");
              return;
            }
            // A transport gap is recoverable. Keep the last confirmed snapshot
            // and loaded history on screen while the subscription loop retries.
            if (!(e instanceof StudioError) || e.code === "STUDIO_UNREACHABLE") {
              setConnection("connecting");
              return;
            }
            setConnection("failed");
            setDevices([]);
            setDeviceOccupancies([]);
            setManualHolds([]);
            setPreparations([]);
            setCandidates([]);
            if (!job.collections.length) return;
            const saved = await cachedReports(workspace || undefined).catch(
              () => [],
            );
            if (current() && refreshOwner.current?.coordinator === coordinator)
              setRuns(saved.map((r) => r.run).reverse());
          },
        });
        refreshOwner.current = { key, coordinator };
      }
      return refreshOwner.current.coordinator.request(collections);
    },
    [workspace, visit, chooseWorkspace],
  );
  async function refreshHistoryEligibility() {
    const collections = STUDIO_COLLECTIONS.filter(collection => historyCurrent.current[collection]?.rejected.length);
    const request = new Set(collections);
    freshHistory.current = request;
    try {
      return await refresh(collections);
    } finally {
      if (freshHistory.current === request) freshHistory.current = null;
    }
  }
  async function loadMore(collection: StudioCollection) {
    const cursor = historyCurrent.current[collection]?.nextCursor;
    const owner = refreshOwner.current;
    if (
      !cursor ||
      historyCurrent.current[collection]?.stale ||
      !owner ||
      !connectionOnline.current ||
      loadingPages.includes(collection)
    )
      return;
    const ownVisit = workspaceVisit.current;
    setLoadingPages((before) => [...before, collection]);
    try {
      await owner.coordinator.page(collection, cursor);
    } finally {
      if (ownVisit === workspaceVisit.current)
        setLoadingPages((before) =>
          before.filter((value) => value !== collection),
        );
    }
  }
  useEffect(() => {
    if (!startupComplete) return;
    setRunActivity({});
    let disposed = false;
    let reconnecting = false;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    let stableTimer: ReturnType<typeof setTimeout> | undefined;
    let retryDelay = 500;
    let stop: (() => void) | undefined;
    const current = () =>
      !disposed &&
      mounted.current &&
      selectedWorkspace.current === workspace &&
      workspaceVisit.current === visit;
    const clearTimers = () => {
      clearTimeout(retryTimer);
      clearTimeout(stableTimer);
      retryTimer = undefined;
      stableTimer = undefined;
    };
    const scheduleReconnect = () => {
      if (!current() || reconnecting) return;
      reconnecting = true;
      clearTimers();
      setConnection("connecting");
      retryTimer = setTimeout(() => {
        retryTimer = undefined;
        void connect();
      }, retryDelay);
      retryDelay = Math.min(retryDelay * 2, 8000);
    };
    function offline() {
      if (!current()) return;
      stop?.();
      stop = undefined;
      scheduleReconnect();
    }
    async function connect() {
      if (!current()) return;
      reconnecting = false;
      const ready = await refresh();
      if (!current()) return;
      if (!ready) {
        scheduleReconnect();
        return;
      }
      // Device rows are global, but preparation/session notifications can be
      // committed in a different workspace. Subscribe from this snapshot's
      // global watermark; only the current workspace owns history refreshes.
      const dispose = await subscribe(
        "",
        (event) => {
          if (!current() || reconnecting) return;
          deviceEventCursor.current = event.seq;
          const local = event.workspaceId === workspace;
          if (!local && !event.kind.startsWith("device.") &&
              !event.kind.startsWith("hold.") &&
              event.kind !== "discovery_candidate.updated") return;
          if (
            local && event.kind.startsWith("goal.") &&
            event.data &&
            typeof event.data === "object"
          ) {
            const runId = (event.data as Record<string, unknown>).runId;
            if (typeof runId === "string")
              setRunActivity((previous) =>
                previous[runId] === event.seq
                  ? previous
                  : { ...previous, [runId]: event.seq },
              );
          }
          // Every subscription starts after a bounded read establishes this owner.
          void refreshOwner.current?.coordinator.invalidate(
            local ? snapshotCollectionsForEvent(event.kind) : [],
          );
        },
        offline,
        deviceEventCursor.current,
      );
      if (!current()) {
        dispose();
        return;
      }
      stop = dispose;
      setError("");
      // A stream that repeatedly dies immediately must not hot-loop. Only a
      // stream that stayed up gets the fast retry budget back.
      stableTimer = setTimeout(() => {
        stableTimer = undefined;
        retryDelay = 500;
      }, 15000);
    }
    void connect().catch(offline);
    return () => {
      disposed = true;
      clearTimers();
      stop?.();
    };
  }, [refresh, workspace, visit, connectionRevision, startupComplete]);
  const perform = useCallback(
    async <T,>(
      fn: () => Promise<T>,
      message?: string,
    ): Promise<T | undefined> => {
      const current = () =>
        mounted.current &&
        selectedWorkspace.current === workspace &&
        workspaceVisit.current === visit;
      if (!current()) return undefined;
      operations.current.set(visit, (operations.current.get(visit) ?? 0) + 1);
      setBusy(true);
      setError("");
      try {
        const value = await fn();
        if (!current()) return undefined;
        const refreshed = await refresh();
        if (!current()) return undefined;
        // A confirmed write keeps its operation/run identity even if the
        // subsequent snapshot cannot be read. Refresh owns connection diagnostics.
        if (message && refreshed) setNotice(message);
        return value;
      } catch (error) {
        if (current()) {
          setError(error instanceof Error ? error.message : "操作失败");
          // A failed input can have changed durable fence/ownership facts.
          await refresh();
        }
        return undefined;
      } finally {
        const remaining = Math.max(0, (operations.current.get(visit) ?? 1) - 1);
        if (remaining) operations.current.set(visit, remaining);
        else operations.current.delete(visit);
        if (current()) setBusy(remaining > 0);
      }
    },
    [refresh, workspace, visit],
  );
  function reconnect() {
    store.transaction(() => {
      setConnection("connecting");
      setError("");
      setConnectionRevision((revision) => revision + 1);
    });
  }
  async function startLocalEngine() {
    if (!mounted.current) return;
    setConnection("connecting");
    setError("");
    try {
      await startEngine(true);
      if (mounted.current) setConnectionRevision((revision) => revision + 1);
    } catch (error) {
      if (mounted.current) {
        setConnection("failed");
        setError(error instanceof Error ? error.message : "执行引擎启动结果未确认");
      }
    }
  }
  async function openReport(id: string) {
    const request = ++reportRequest.current;
    await openCurrentReport({
      workspace,
      runId: id,
      online,
      current: () =>
        mounted.current &&
        selectedWorkspace.current === workspace &&
        workspaceVisit.current === visit &&
        reportRequest.current === request,
      opened: (value) => {
        setError("");
        setReportCacheWarning("");
        setReport(value);
        setPage("runs");
      },
      unavailable: setError,
      cacheUnavailable: setReportCacheWarning,
    });
  }
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      const stopRun = selectedRun
        ? (runs.find((run) => run.runId === selectedRun.runId) ?? selectedRun)
        : page === "overview"
          ? runs.find((run) => !run.sealedAt)
          : null;
      if (e.metaKey && e.key === "k") {
        e.preventDefault();
        setSearch(true);
      }
      if (e.metaKey && /^[1-5]$/.test(e.key)) {
        e.preventDefault();
        setPage(
          (["overview", "devices", "cases", "runs", "network"] as Page[])[
            Number(e.key) - 1
          ],
        );
      }
      if (e.key === "Escape") {
        setDialog(null);
        setAttention(null);
        setSearch(false);
      }
      if (
        e.metaKey &&
        e.key === "." &&
        !readOnlyReport &&
        stopRun &&
        !stopRun.sealedAt &&
        online
      ) {
        e.preventDefault();
        void perform(
          () => call("run.cancel", workspace, { runId: stopRun.runId }),
          "停止请求已登记；设备停止另行确认。",
        );
      }
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [selectedRun, runs, page, online, workspace, perform, readOnlyReport]);

  return {
    ...state,
    online,
    page,
    setPage,
    chooseWorkspace,
    refresh,
    loadMore,
    refreshHistoryEligibility,
    perform,
    openReport,
    openDraft,
    setError,
    setReportCacheWarning,
    setNotice,
    setDownloads,
    setDialog,
    setReport,
    setExploreDevices,
    setSelectedRun,
    setAttention,
    setSearch,
    reconnect,
    startLocalEngine,
    setSelectedDeviceId: store.setter("selectedDeviceId"),
    setWorkbenchDefinition: store.setter("workbenchDefinition"),
    setWorkbenchDevices: store.setter("workbenchDevices"),
    setWorkbenchNetworkSessions: store.setter("workbenchNetworkSessions"),
  };
}

export type StudioController = ReturnType<typeof useStudioController>;
export const StudioContext = createContext<StudioController | null>(null);
export function useStudio() {
  const studio = useContext(StudioContext);
  if (!studio) throw new Error("Studio workspace context is missing");
  return studio;
}
