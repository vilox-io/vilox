import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { call } from "../../bridge";
import { useStudio, type StudioController } from "../../StudioContext";
import { homeSessionAdapter } from "./agentAdapter";
import type { HomeSessionSummary } from "./session";

export type SessionStatusTone = "active" | "waiting" | "done" | "failed";
export type SessionListState = "idle" | "loading" | "ready" | "error";
export type SessionStatusFilter = "all" | "attention" | "waiting" | "active" | "done" | "failed";

export const UNASSIGNED_DEVICE_FILTER = "__unassigned__";

const REMEMBERED_SESSIONS_KEY = "vilox.home.rememberedSessions";
const HISTORY_LIMIT = 100;
type HomeSessionRuntimeAdapter = ReturnType<typeof homeSessionAdapter>;

export interface HomeSessionListItem extends HomeSessionSummary {
  workspaceId: string;
  appName?: string;
}

export function homeSessionKey(session: Pick<HomeSessionListItem, "workspaceId" | "id">) {
  return `${session.workspaceId}\u0000${session.id}`;
}

export function sessionStatusTone(session: HomeSessionSummary): SessionStatusTone {
  if (session.pending || session.status === "waiting_user") return "waiting";
  if (session.status === "failed" || session.status === "cancelled") return "failed";
  if (session.status === "done") return "done";
  return "active";
}

export function sessionNeedsAttention(session: HomeSessionSummary) {
  return Boolean(session.pending) || session.status === "waiting_user" || session.status === "failed";
}

export function sessionListGroup(session: HomeSessionSummary): "attention" | "active" | "done" {
  if (sessionNeedsAttention(session)) return "attention";
  if (sessionStatusTone(session) === "active") return "active";
  return "done";
}

export function sessionMatchesStatus(session: HomeSessionSummary, filter: SessionStatusFilter) {
  switch (filter) {
    case "all":
      return true;
    case "attention":
      return sessionNeedsAttention(session);
    case "waiting":
      return Boolean(session.pending) || session.status === "waiting_user";
    case "active":
      return sessionListGroup(session) === "active";
    case "done":
      return session.status === "done" || session.status === "cancelled";
    case "failed":
      return sessionStatusTone(session) === "failed";
  }
}

export const SESSION_STATUS_LABEL: Record<SessionStatusTone, string> = {
  active: "进行中",
  waiting: "待确认",
  done: "已结束",
  failed: "失败",
};

export function relativeTime(iso: string) {
  const at = Date.parse(iso);
  if (Number.isNaN(at)) return "";
  const delta = Date.now() - at;
  if (delta < 30_000) return "刚刚";
  if (delta < 3_600_000) return `${Math.max(1, Math.floor(delta / 60_000))} 分钟前`;
  if (delta < 86_400_000) return `${Math.floor(delta / 3_600_000)} 小时前`;
  if (delta < 7 * 86_400_000) return `${Math.floor(delta / 86_400_000)} 天前`;
  const date = new Date(at);
  return `${date.getMonth() + 1}月${date.getDate()}日`;
}

interface RememberedSessions {
  [workspace: string]: string;
}

function readRememberedSessions(): RememberedSessions {
  try {
    const raw = window.localStorage.getItem(REMEMBERED_SESSIONS_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const remembered: RememberedSessions = {};
    for (const [workspace, sessionId] of Object.entries(parsed)) {
      if (workspace && typeof sessionId === "string" && sessionId.trim()) {
        remembered[workspace] = sessionId;
      }
    }
    return remembered;
  } catch {
    return {};
  }
}

function readRememberedSession(workspace: string) {
  if (!workspace) return "";
  return readRememberedSessions()[workspace] ?? "";
}

function rememberSession(workspace: string, sessionId: string) {
  if (!workspace || !sessionId) return;
  try {
    const remembered = readRememberedSessions();
    if (remembered[workspace] === sessionId) return;
    remembered[workspace] = sessionId;
    window.localStorage.setItem(REMEMBERED_SESSIONS_KEY, JSON.stringify(remembered));
  } catch {
    /* 存储不可用时只影响下次启动恢复，本次选择继续由内存状态保持。 */
  }
}

function forgetRememberedSession(workspace: string, expectedId?: string) {
  if (!workspace) return;
  try {
    const remembered = readRememberedSessions();
    if (!(workspace in remembered)) return;
    if (expectedId && remembered[workspace] !== expectedId) return;
    delete remembered[workspace];
    if (Object.keys(remembered).length) {
      window.localStorage.setItem(REMEMBERED_SESSIONS_KEY, JSON.stringify(remembered));
    } else {
      window.localStorage.removeItem(REMEMBERED_SESSIONS_KEY);
    }
  } catch {
    /* 忽略存储清理失败；下次列表读取仍会重新校验恢复目标。 */
  }
}

interface HistoryMatch extends HomeSessionListItem {
  snippet: string;
}

interface GlobalSessionState {
  adapter: HomeSessionRuntimeAdapter;
  sessions: HomeSessionListItem[];
  listState: SessionListState;
  listVersion: number;
  sessionId: string;
  sessionWorkspaceId: string;
  openingId: string;
  mainConnectionId: string;
  // False until agent.get reads the session's fixed main model. A loaded
  // empty value means the session was created without a per-session binding.
  mainConnectionLoaded: boolean;
  query: string;
  statusFilter: SessionStatusFilter;
  deviceFilter: string;
  showArchived: boolean;
  restoreWorkspace: string;
  restoreCandidate: string;
  searchQuery: string;
  searchState: SessionListState;
  historyMatches: HistoryMatch[];
  searchTotal: number;
  busySessionId: string;
  busySessionKey: string;
  sessionError: string;
}

export interface SessionDeviceOption {
  id: string;
  label: string;
}

export interface HomeSessionsController {
  adapter: HomeSessionRuntimeAdapter;
  sessions: HomeSessionListItem[];
  listState: SessionListState;
  resultState: SessionListState;
  sessionId: string;
  sessionWorkspaceId: string;
  openingId: string;
  mainConnectionId: string;
  mainConnectionLoaded: boolean;
  query: string;
  statusFilter: SessionStatusFilter;
  deviceFilter: string;
  showArchived: boolean;
  searchTotal: number;
  snippets: Record<string, string>;
  deviceOptions: SessionDeviceOption[];
  busySessionId: string;
  busySessionKey: string;
  sessionError: string;
  setSessionId: (id: string, selectedMainConnectionId?: string, workspaceId?: string) => void;
  setMainConnectionId: (id: string) => void;
  setSessionMainConnection: (sessionId: string, workspaceId: string, connectionId: string) => void;
  refreshList: () => void;
  startNew: () => void;
  setOpeningId: (id: string) => void;
  setQuery: (query: string) => void;
  setStatusFilter: (filter: SessionStatusFilter) => void;
  setDeviceFilter: (deviceId: string) => void;
  setShowArchived: (showArchived: boolean) => void;
  renameSession: (sessionId: string, title: string, workspaceId?: string) => Promise<boolean>;
  archiveSession: (sessionId: string, archived: boolean, workspaceId?: string) => Promise<boolean>;
}

function createSessionState({ workspace, subscribeEngineEvents }: StudioController): GlobalSessionState {
  return {
    adapter: homeSessionAdapter({ subscribeEngineEvents }),
    sessions: [],
    listState: "idle",
    listVersion: 0,
    sessionId: "",
    sessionWorkspaceId: "",
    openingId: "",
    mainConnectionId: "",
    mainConnectionLoaded: false,
    query: "",
    statusFilter: "all",
    deviceFilter: "",
    showArchived: false,
    restoreWorkspace: workspace,
    restoreCandidate: workspace ? readRememberedSession(workspace) : "",
    searchQuery: "",
    searchState: "idle",
    historyMatches: [],
    searchTotal: 0,
    busySessionId: "",
    busySessionKey: "",
    sessionError: "",
  };
}

function stringValue(value: unknown) {
  return typeof value === "string" ? value.trim() : "";
}

function normalizeSessionList(value: unknown) {
  if (!Array.isArray(value)) return [];
  const items: HomeSessionListItem[] = [];
  const seen = new Set<string>();
  for (const raw of value) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) continue;
    const row = raw as Record<string, unknown>;
    const id = stringValue(row.id);
    const workspaceId = stringValue(row.workspaceId);
    if (!id || !workspaceId) continue;
    const key = homeSessionKey({ id, workspaceId });
    if (seen.has(key)) continue;
    const target = row.target && typeof row.target === "object" && !Array.isArray(row.target)
      ? row.target as Record<string, unknown>
      : undefined;
    const pending = row.pending && typeof row.pending === "object" && !Array.isArray(row.pending)
      ? row.pending as Record<string, unknown>
      : undefined;
    const summary: HomeSessionListItem = {
      id,
      workspaceId,
      title: stringValue(row.title) || "未命名会话",
      status: stringValue(row.status),
      updatedAt: stringValue(row.updatedAt),
    };
    const appName = stringValue(row.appName);
    if (appName) summary.appName = appName;
    const deviceId = stringValue(target?.deviceId);
    if (deviceId) summary.deviceId = deviceId;
    if (stringValue(pending?.id)) summary.pending = true;
    seen.add(key);
    items.push(summary);
  }
  items.sort((left, right) => (
    right.updatedAt.localeCompare(left.updatedAt)
    || left.workspaceId.localeCompare(right.workspaceId)
    || left.id.localeCompare(right.id)
  ));
  return items;
}

function normalizeHistory(value: unknown, workspace: string) {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    return { items: [] as HistoryMatch[], total: 0 };
  }
  const response = value as Record<string, unknown>;
  const rows = Array.isArray(response.items) ? response.items : [];
  const items: HistoryMatch[] = [];
  const seen = new Set<string>();
  for (const raw of rows) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) continue;
    const row = raw as Record<string, unknown>;
    const id = stringValue(row.sessionId);
    const workspaceId = stringValue(row.workspaceId) || workspace;
    if (!id || !workspaceId) continue;
    const key = homeSessionKey({ id, workspaceId });
    if (seen.has(key)) continue;
    const match: HistoryMatch = {
      id,
      workspaceId,
      title: stringValue(row.title),
      status: stringValue(row.status),
      updatedAt: stringValue(row.updatedAt),
      snippet: stringValue(row.snippet),
    };
    const appName = stringValue(row.appName);
    if (appName) match.appName = appName;
    const deviceId = stringValue(row.deviceId);
    if (deviceId) match.deviceId = deviceId;
    seen.add(key);
    items.push(match);
  }
  items.sort((left, right) => (
    right.updatedAt.localeCompare(left.updatedAt)
    || left.workspaceId.localeCompare(right.workspaceId)
    || left.id.localeCompare(right.id)
  ));
  const total = typeof response.total === "number" && Number.isFinite(response.total) && response.total >= 0
    ? response.total
    : items.length;
  return { items, total };
}

function sessionMatchesDevice(session: HomeSessionSummary, filter: string) {
  if (!filter) return true;
  if (filter === UNASSIGNED_DEVICE_FILTER) return !session.deviceId;
  return session.deviceId === filter;
}

function sessionErrorText(reason: unknown, fallback: string) {
  const message = reason instanceof Error ? reason.message.trim() : "";
  if (!message || message === "Failed to fetch") return fallback;
  if (message === "AGENT_TITLE_REQUIRED") return "会话名称不能为空";
  return message;
}

function deviceDisplayLabel(device: { deviceId?: string; name?: string; platform?: string } | undefined) {
  const name = device?.name?.trim() ?? "";
  if (name && name !== device?.deviceId) return name;
  if (device?.platform === "android") return "Android 设备";
  if (device?.platform === "ios") return "iOS 设备";
  if (device?.platform === "harmony") return "HarmonyOS 设备";
  return "";
}

export function useHomeSessions(): HomeSessionsController {
  const studio = useStudio();
  const { online, workspace, workspaces, devices, subscribeEngineEvents } = studio;
  const [state, setState] = useState(() => createSessionState(studio));
  const {
    adapter,
    sessions,
    listState,
    listVersion,
    sessionId,
    sessionWorkspaceId,
    openingId,
    mainConnectionId,
    mainConnectionLoaded,
    query,
    statusFilter,
    deviceFilter,
    showArchived,
    searchQuery,
    searchState,
    historyMatches,
    searchTotal,
    busySessionId,
    busySessionKey,
    sessionError,
  } = state;
  const reload = useRef<{ adapter: HomeSessionRuntimeAdapter; trigger: () => void } | null>(null);
  const mutation = useRef<{ key: string; workspaceId: string; adapter: HomeSessionRuntimeAdapter } | null>(null);
  const selection = useRef({ workspaceId: sessionWorkspaceId, sessionId, adapter });
  const restoreInitialized = useRef(Boolean(workspace));

  const updateWith = useCallback((change: (previous: GlobalSessionState) => Partial<GlobalSessionState>) => {
    setState(previous => (
      previous.adapter === adapter
        ? { ...previous, ...change(previous) }
        : previous
    ));
  }, [adapter]);

  const update = useCallback((patch: Partial<GlobalSessionState>) => {
    updateWith(() => patch);
  }, [updateWith]);

  useLayoutEffect(() => {
    selection.current = { workspaceId: sessionWorkspaceId, sessionId, adapter };
  }, [sessionWorkspaceId, sessionId, adapter]);

  useLayoutEffect(() => {
    if (restoreInitialized.current || !workspace) return;
    restoreInitialized.current = true;
    const candidate = readRememberedSession(workspace);
    if (!candidate) return;
    setState(previous => (
      previous.adapter !== adapter || previous.sessionId || previous.restoreCandidate
        ? previous
        : { ...previous, restoreWorkspace: workspace, restoreCandidate: candidate }
    ));
  }, [workspace, adapter]);

  useLayoutEffect(() => () => {
    adapter.disconnect();
  }, [adapter]);

  useEffect(() => {
    if (!adapter.available || !online) {
      update({
        sessions: [],
        listState: "idle",
        searchQuery: "",
        searchState: "idle",
        historyMatches: [],
        searchTotal: 0,
      });
      return;
    }
    let active = true;
    let inflight = false;
    let dirty = false;
    let timer: number | undefined;

    function schedule() {
      if (!active) return;
      if (inflight) {
        dirty = true;
        return;
      }
      if (timer !== undefined) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        void load();
      }, 250);
    }

    async function load() {
      if (!active || inflight) return;
      inflight = true;
      setState(previous => (
        previous.adapter === adapter && previous.listState !== "ready"
          ? { ...previous, listState: "loading" }
          : previous
      ));
      try {
        const value = await call("agent.list", workspace, { summary: true, archived: showArchived });
        if (!active) return;
        const values = normalizeSessionList(value);
        setState(previous => (
          previous.adapter === adapter
            ? {
              ...previous,
              sessions: values,
              listState: "ready",
              listVersion: previous.listVersion + 1,
            }
            : previous
        ));
      } catch {
        if (!active) return;
        updateWith(previous => ({
          sessions: [],
          listState: "error",
          ...(previous.query.trim() ? {
            searchQuery: "",
            searchState: "error",
            historyMatches: [],
            searchTotal: 0,
          } : {}),
        }));
      } finally {
        inflight = false;
        if (active && dirty) {
          dirty = false;
          schedule();
        }
      }
    }

    const target = { adapter, trigger: schedule };
    reload.current = target;
    void load();
    const unsubscribe = subscribeEngineEvents(event => {
      if (!event.kind?.startsWith("agent.session.")) return;
      const owner = stringValue(event.workspaceId);
      if (!owner) return;
      if (workspaces.length && !workspaces.some(item => item.workspaceId === owner)) return;
      schedule();
    });
    return () => {
      active = false;
      if (timer !== undefined) window.clearTimeout(timer);
      if (reload.current === target) reload.current = null;
      unsubscribe();
    };
  }, [adapter, online, showArchived, workspaces, subscribeEngineEvents, update, updateWith]);

  useEffect(() => {
    if (!online || listState !== "ready" || !state.restoreCandidate || sessionId) return;
    if (query.trim() || statusFilter !== "all" || deviceFilter || showArchived) return;
    const candidate = state.restoreCandidate;
    const found = sessions.find(item => (
      item.workspaceId === state.restoreWorkspace && item.id === candidate
    ));
    if (found) {
      rememberSession(found.workspaceId, found.id);
      setState(previous => (
        previous.adapter === adapter && previous.restoreCandidate === candidate
          ? {
            ...previous,
            sessionId: found.id,
            sessionWorkspaceId: found.workspaceId,
            openingId: "",
            mainConnectionId: "",
            mainConnectionLoaded: false,
            restoreCandidate: "",
          }
          : previous
      ));
    } else {
      forgetRememberedSession(state.restoreWorkspace, candidate);
      setState(previous => (
        previous.adapter === adapter && previous.restoreCandidate === candidate
          ? { ...previous, restoreCandidate: "" }
          : previous
      ));
    }
  }, [
    online,
    listState,
    state.restoreCandidate,
    state.restoreWorkspace,
    sessionId,
    query,
    statusFilter,
    deviceFilter,
    showArchived,
    sessions,
    adapter,
  ]);

  const trimmedQuery = query.trim();
  const searching = trimmedQuery.length > 0;

  useEffect(() => {
    if (!searching || !adapter.available || !online || listState !== "ready") return;
    let active = true;
    const timer = window.setTimeout(() => {
      if (!active) return;
      void call("agent.history", workspace, { query: trimmedQuery, limit: HISTORY_LIMIT }).then(value => {
        if (!active) return;
        const result = normalizeHistory(value, workspace);
        setState(previous => {
          if (previous.adapter !== adapter) return previous;
          if (previous.query.trim() !== trimmedQuery) return previous;
          return {
            ...previous,
            searchQuery: trimmedQuery,
            searchState: "ready",
            historyMatches: result.items,
            searchTotal: result.total,
          };
        });
      }).catch(() => {
        if (!active) return;
        updateWith(previous => previous.query.trim() === trimmedQuery ? {
          searchQuery: trimmedQuery,
          searchState: "error",
          historyMatches: [],
          searchTotal: 0,
        } : {});
      });
    }, 180);
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [trimmedQuery, searching, adapter, online, listState, listVersion, showArchived, updateWith]);

  const refreshList = useCallback(() => {
    const target = reload.current;
    if (target?.adapter === adapter) target.trigger();
  }, [adapter]);

  const baseByKey = new Map(sessions.map(session => [homeSessionKey(session), session]));
  const historyReady = searching && searchState === "ready" && searchQuery === trimmedQuery;
  const source: HomeSessionListItem[] = [];
  const snippets: Record<string, string> = {};
  if (searching) {
    if (historyReady) {
      for (const match of historyMatches) {
        const key = homeSessionKey(match);
        const listed = baseByKey.get(key);
        if (!listed) continue;
        if (match.snippet) snippets[key] = match.snippet;
        const summary: HomeSessionListItem = {
          id: listed.id,
          workspaceId: listed.workspaceId,
          title: match.title || listed.title || "未命名会话",
          status: match.status || listed.status,
          updatedAt: match.updatedAt || listed.updatedAt,
        };
        const appName = listed.appName || match.appName;
        if (appName) summary.appName = appName;
        const deviceId = match.deviceId || listed.deviceId;
        if (deviceId) summary.deviceId = deviceId;
        if (listed.pending) summary.pending = true;
        source.push(summary);
      }
    }
  } else {
    source.push(...sessions);
  }
  const visibleSessions = source.filter(session => (
    sessionMatchesStatus(session, statusFilter) && sessionMatchesDevice(session, deviceFilter)
  ));

  const deviceOptions: SessionDeviceOption[] = [];
  const seenDevices = new Set<string>();
  let unknownDeviceCount = 0;
  const addDevice = (id?: string, label?: string) => {
    if (!id || id === UNASSIGNED_DEVICE_FILTER || seenDevices.has(id)) return;
    const device = devices.find(item => item.deviceId === id);
    let resolved = label?.trim() || deviceDisplayLabel(device);
    if (!resolved) {
      unknownDeviceCount++;
      resolved = unknownDeviceCount === 1 ? "离线设备" : `离线设备 ${unknownDeviceCount}`;
    }
    seenDevices.add(id);
    deviceOptions.push({ id, label: resolved });
  };
  for (const device of devices) addDevice(device.deviceId, deviceDisplayLabel(device));
  for (const session of sessions) addDevice(session.deviceId);
  if (historyReady) {
    for (const match of historyMatches) addDevice(match.deviceId);
  }
  if (deviceFilter && deviceFilter !== UNASSIGNED_DEVICE_FILTER) addDevice(deviceFilter);

  let resultState: SessionListState;
  if (!online || !adapter.available) {
    resultState = "idle";
  } else if (listState === "error" || (searching && searchState === "error")) {
    resultState = "error";
  } else if (searching) {
    resultState = historyReady ? "ready" : "loading";
  } else {
    resultState = listState === "idle" ? "loading" : listState;
  }

  function resolveSessionOwner(id: string, explicitWorkspaceId?: string) {
    const explicit = explicitWorkspaceId?.trim() ?? "";
    if (explicit) return explicit;
    const owners = new Set<string>();
    if (sessionId === id && sessionWorkspaceId) owners.add(sessionWorkspaceId);
    for (const session of sessions) {
      if (session.id === id) owners.add(session.workspaceId);
    }
    for (const match of historyMatches) {
      if (match.id === id) owners.add(match.workspaceId);
    }
    if (owners.size === 1) return [...owners][0];
    if (owners.size > 1) return "";
    return workspace;
  }

  async function renameSession(id: string, rawTitle: string, workspaceId?: string) {
    const title = rawTitle.trim();
    if (!title) {
      update({ sessionError: "会话名称不能为空" });
      return false;
    }
    const owner = resolveSessionOwner(id, workspaceId);
    if (!owner) {
      update({ sessionError: "无法确定会话所属应用，请从列表重新选择" });
      return false;
    }
    if (mutation.current) return false;
    const key = homeSessionKey({ id, workspaceId: owner });
    const target = { key, workspaceId: owner, adapter };
    mutation.current = target;
    update({ busySessionId: id, busySessionKey: key, sessionError: "" });
    try {
      await call("agent.update", owner, { sessionId: id, title });
      updateWith(previous => ({
        sessions: previous.sessions.map(session => (
          session.id === id && session.workspaceId === owner ? { ...session, title } : session
        )),
        historyMatches: previous.historyMatches.map(match => (
          match.id === id && match.workspaceId === owner ? { ...match, title } : match
        )),
        sessionError: "",
      }));
      return true;
    } catch (reason) {
      update({ sessionError: sessionErrorText(reason, "重命名会话失败") });
      return false;
    } finally {
      if (mutation.current === target) mutation.current = null;
      update({ busySessionId: "", busySessionKey: "" });
    }
  }

  async function archiveSession(id: string, archived: boolean, workspaceId?: string) {
    const owner = resolveSessionOwner(id, workspaceId);
    if (!owner) {
      update({ sessionError: "无法确定会话所属应用，请从列表重新选择" });
      return false;
    }
    if (mutation.current) return false;
    const key = homeSessionKey({ id, workspaceId: owner });
    const target = { key, workspaceId: owner, adapter };
    mutation.current = target;
    update({ busySessionId: id, busySessionKey: key, sessionError: "" });
    try {
      await call("agent.update", owner, { sessionId: id, archived });
      const active = selection.current;
      if (active.workspaceId === owner && active.sessionId === id && active.adapter === adapter) {
        if (archived) forgetRememberedSession(owner, id);
        else rememberSession(owner, id);
      }
      updateWith(previous => {
        const removedMatch = previous.historyMatches.some(match => (
          match.id === id && match.workspaceId === owner
        ));
        const next: Partial<GlobalSessionState> = {
          sessions: previous.sessions.filter(session => !(
            session.id === id && session.workspaceId === owner
          )),
          historyMatches: previous.historyMatches.filter(match => !(
            match.id === id && match.workspaceId === owner
          )),
          searchTotal: Math.max(0, previous.searchTotal - (removedMatch ? 1 : 0)),
          sessionError: "",
        };
        if (archived && previous.sessionId === id && previous.sessionWorkspaceId === owner) {
          next.sessionId = "";
          next.sessionWorkspaceId = "";
          next.openingId = "";
          next.mainConnectionId = "";
          next.mainConnectionLoaded = false;
        }
        return next;
      });
      return true;
    } catch (reason) {
      update({ sessionError: sessionErrorText(reason, archived ? "归档会话失败" : "恢复会话失败") });
      return false;
    } finally {
      if (mutation.current === target) mutation.current = null;
      update({ busySessionId: "", busySessionKey: "" });
    }
  }

  return {
    adapter,
    sessions: visibleSessions,
    listState,
    resultState,
    sessionId,
    sessionWorkspaceId,
    setSessionId: (id, selectedMainConnectionId, explicitWorkspaceId) => {
      const trimmedId = id.trim();
      let owner = explicitWorkspaceId?.trim() ?? "";
      if (!trimmedId) {
        owner = "";
      } else if (!owner) {
        const owners = new Set<string>();
        if (sessionId === trimmedId && sessionWorkspaceId) owners.add(sessionWorkspaceId);
        for (const session of sessions) {
          if (session.id === trimmedId) owners.add(session.workspaceId);
        }
        for (const match of historyMatches) {
          if (match.id === trimmedId) owners.add(match.workspaceId);
        }
        if (owners.size === 1) owner = [...owners][0];
        else if (owners.size > 1) {
          update({ sessionError: "无法区分同名会话，请从列表重新选择" });
          return;
        } else {
          owner = workspace;
        }
      }
      const archivedSelection = showArchived && sessions.some(session => (
        session.id === trimmedId && session.workspaceId === owner
      ));
      if (trimmedId && owner && !archivedSelection) rememberSession(owner, trimmedId);
      setState(previous => {
        if (previous.adapter !== adapter) return previous;
        if (
          previous.sessionId === trimmedId
          && previous.sessionWorkspaceId === owner
          && selectedMainConnectionId === undefined
          && !previous.restoreCandidate
        ) return previous;
        return {
          ...previous,
          sessionId: trimmedId,
          sessionWorkspaceId: owner,
          restoreCandidate: "",
          mainConnectionId: selectedMainConnectionId ?? "",
          mainConnectionLoaded: selectedMainConnectionId !== undefined,
        };
      });
    },
    mainConnectionId,
    mainConnectionLoaded,
    setMainConnectionId: id => setState(previous => {
      if (
        previous.adapter !== adapter
        || previous.sessionId !== ""
      ) return previous;
      if (previous.mainConnectionId === id && previous.mainConnectionLoaded) return previous;
      return { ...previous, mainConnectionId: id, mainConnectionLoaded: true };
    }),
    setSessionMainConnection: (targetSessionId, workspaceId, connectionId) => setState(previous => {
      if (
        previous.adapter !== adapter
        || previous.sessionWorkspaceId !== workspaceId
        || previous.sessionId !== targetSessionId
      ) return previous;
      if (previous.mainConnectionId === connectionId && previous.mainConnectionLoaded) return previous;
      return { ...previous, mainConnectionId: connectionId, mainConnectionLoaded: true };
    }),
    refreshList,
    startNew: () => {
      forgetRememberedSession(workspace);
      updateWith(previous => {
        const patch: Partial<GlobalSessionState> = {
          sessionId: "",
          sessionWorkspaceId: "",
          openingId: "",
          mainConnectionId: "",
          mainConnectionLoaded: false,
          restoreCandidate: "",
          sessionError: "",
        };
        if (previous.showArchived) {
          patch.showArchived = false;
          patch.sessions = [];
          patch.listState = "loading";
          patch.historyMatches = [];
          patch.searchQuery = "";
          patch.searchState = previous.query.trim() ? "loading" : "idle";
          patch.searchTotal = 0;
        }
        return patch;
      });
    },
    openingId,
    setOpeningId: id => update({ openingId: id }),
    query,
    statusFilter,
    deviceFilter,
    showArchived,
    searchTotal: historyReady ? searchTotal : 0,
    snippets,
    deviceOptions,
    busySessionId,
    busySessionKey,
    sessionError,
    setQuery: value => updateWith(previous => {
      const text = value.trim();
      if (text === previous.query.trim()) {
        return { query: value, sessionError: "" };
      }
      return {
        query: value,
        searchQuery: "",
        searchState: text ? "loading" : "idle",
        historyMatches: [],
        searchTotal: 0,
        sessionError: "",
        ...(text ? { restoreCandidate: "" } : {}),
      };
    }),
    setStatusFilter: filter => updateWith(() => ({
      statusFilter: filter,
      sessionError: "",
      ...(filter !== "all" ? { restoreCandidate: "" } : {}),
    })),
    setDeviceFilter: deviceId => updateWith(() => ({
      deviceFilter: deviceId,
      sessionError: "",
      ...(deviceId ? { restoreCandidate: "" } : {}),
    })),
    setShowArchived: next => {
      if (next === showArchived) return;
      updateWith(previous => {
        if (previous.showArchived === next) return {};
        return {
          showArchived: next,
          sessions: [],
          listState: "loading",
          historyMatches: [],
          searchQuery: "",
          searchState: previous.query.trim() ? "loading" : "idle",
          searchTotal: 0,
          sessionError: "",
        };
      });
    },
    renameSession,
    archiveSession,
  };
}
