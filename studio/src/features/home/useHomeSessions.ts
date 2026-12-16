import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { call } from "../../bridge";
import { useStudio, type StudioController } from "../../StudioContext";
import { homeSessionAdapter } from "./agentAdapter";
import type { HomeSessionAdapter, HomeSessionSummary } from "./session";

export type SessionStatusTone = "active" | "waiting" | "done" | "failed";
export type SessionListState = "idle" | "loading" | "ready" | "error";
export type SessionStatusFilter = "all" | "attention" | "waiting" | "active" | "done" | "failed";

export const UNASSIGNED_DEVICE_FILTER = "__unassigned__";

const REMEMBERED_SESSIONS_KEY = "vilox.home.rememberedSessions";
const HISTORY_LIMIT = 100;
type HomeSessionRuntimeAdapter = ReturnType<typeof homeSessionAdapter>;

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

interface HistoryMatch {
  id: string;
  title: string;
  status: string;
  updatedAt: string;
  snippet: string;
  deviceId?: string;
}

interface WorkspaceSessionState {
  workspace: string;
  adapter: HomeSessionRuntimeAdapter;
  sessions: HomeSessionSummary[];
  listState: SessionListState;
  sessionId: string;
  openingId: string;
  mainConnectionId: string;
  // False until agent.get reads the session's fixed main model. A loaded
  // empty value means the session was created without a per-session binding.
  mainConnectionLoaded: boolean;
  query: string;
  statusFilter: SessionStatusFilter;
  deviceFilter: string;
  showArchived: boolean;
  restoreCandidate: string;
  searchQuery: string;
  searchState: SessionListState;
  historyMatches: HistoryMatch[];
  searchTotal: number;
  busySessionId: string;
  sessionError: string;
}

export interface SessionDeviceOption {
  id: string;
  label: string;
}

export interface HomeSessionsController {
  adapter: HomeSessionRuntimeAdapter;
  sessions: HomeSessionSummary[];
  listState: SessionListState;
  resultState: SessionListState;
  sessionId: string;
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
  sessionError: string;
  setSessionId: (id: string, selectedMainConnectionId?: string) => void;
  setMainConnectionId: (id: string) => void;
  setSessionMainConnection: (sessionId: string, workspaceId: string, connectionId: string) => void;
  refreshList: () => void;
  startNew: () => void;
  setOpeningId: (id: string) => void;
  setQuery: (query: string) => void;
  setStatusFilter: (filter: SessionStatusFilter) => void;
  setDeviceFilter: (deviceId: string) => void;
  setShowArchived: (showArchived: boolean) => void;
  renameSession: (sessionId: string, title: string) => Promise<boolean>;
  archiveSession: (sessionId: string, archived: boolean) => Promise<boolean>;
}

function workspaceSessions({ workspace, subscribeEngineEvents }: StudioController) {
  const state: WorkspaceSessionState = {
    workspace,
    adapter: homeSessionAdapter({ subscribeEngineEvents }),
    sessions: [],
    listState: "idle",
    sessionId: "",
    openingId: "",
    mainConnectionId: "",
    mainConnectionLoaded: false,
    query: "",
    statusFilter: "all",
    deviceFilter: "",
    showArchived: false,
    restoreCandidate: workspace ? readRememberedSession(workspace) : "",
    searchQuery: "",
    searchState: "idle",
    historyMatches: [],
    searchTotal: 0,
    busySessionId: "",
    sessionError: "",
  };
  return state;
}

function normalizeSessionList(value: unknown, workspace: string) {
  if (!Array.isArray(value)) return [];
  const items: HomeSessionSummary[] = [];
  const seen = new Set<string>();
  for (const raw of value) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) continue;
    const row = raw as Record<string, unknown>;
    const id = typeof row.id === "string" ? row.id : "";
    if (!id || seen.has(id)) continue;
    if (typeof row.workspaceId === "string" && row.workspaceId && row.workspaceId !== workspace) continue;
    const target = row.target && typeof row.target === "object" && !Array.isArray(row.target)
      ? row.target as Record<string, unknown>
      : undefined;
    const pending = row.pending && typeof row.pending === "object" && !Array.isArray(row.pending)
      ? row.pending as Record<string, unknown>
      : undefined;
    const summary: HomeSessionSummary = {
      id,
      title: typeof row.title === "string" && row.title.trim() ? row.title.trim() : "未命名会话",
      status: typeof row.status === "string" ? row.status : "",
      updatedAt: typeof row.updatedAt === "string" ? row.updatedAt : "",
    };
    if (typeof target?.deviceId === "string" && target.deviceId) {
      summary.deviceId = target.deviceId;
    }
    if (typeof pending?.id === "string" && pending.id) {
      summary.pending = true;
    }
    seen.add(id);
    items.push(summary);
  }
  items.sort((left, right) => right.updatedAt.localeCompare(left.updatedAt));
  return items;
}

function normalizeHistory(value: unknown) {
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
    const id = typeof row.sessionId === "string" ? row.sessionId : "";
    if (!id || seen.has(id)) continue;
    const match: HistoryMatch = {
      id,
      title: typeof row.title === "string" ? row.title.trim() : "",
      status: typeof row.status === "string" ? row.status : "",
      updatedAt: typeof row.updatedAt === "string" ? row.updatedAt : "",
      snippet: typeof row.snippet === "string" ? row.snippet.trim() : "",
    };
    if (typeof row.deviceId === "string" && row.deviceId) match.deviceId = row.deviceId;
    seen.add(id);
    items.push(match);
  }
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

export function useHomeSessions(): HomeSessionsController {
  const studio = useStudio();
  const { online, workspace, devices } = studio;
  const [state, setState] = useState(() => workspaceSessions(studio));
  const current = state.workspace === workspace ? state : workspaceSessions(studio);
  if (current !== state) setState(current);
  const {
    adapter,
    sessions,
    listState,
    sessionId,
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
    sessionError,
  } = current;
  const [listEpoch, setListEpoch] = useState(0);
  const refresh = useRef<{ adapter: HomeSessionAdapter; timer?: number } | null>(null);
  const mutation = useRef<{ id: string; workspace: string; adapter: HomeSessionRuntimeAdapter } | null>(null);
  const selection = useRef({ workspace, adapter, sessionId });

  const updateWith = useCallback((change: (previous: WorkspaceSessionState) => Partial<WorkspaceSessionState>) => {
    setState(previous => (
      previous.adapter === adapter && previous.workspace === workspace
        ? { ...previous, ...change(previous) }
        : previous
    ));
  }, [adapter, workspace]);

  const update = useCallback((patch: Partial<WorkspaceSessionState>) => {
    updateWith(() => patch);
  }, [updateWith]);

  useLayoutEffect(() => {
    selection.current = { workspace, adapter, sessionId };
  }, [workspace, adapter, sessionId]);

  useLayoutEffect(() => {
    refresh.current = { adapter };
    return () => {
      window.clearTimeout(refresh.current?.timer);
      refresh.current = null;
      adapter.disconnect();
    };
  }, [adapter]);

  useEffect(() => {
    if (!adapter.available || !online || !workspace) {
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
    update({ listState: "loading" });
    void call("agent.list", workspace, { summary: true, archived: showArchived }).then(value => {
      if (!active) return;
      const values = normalizeSessionList(value, workspace);
      setState(previous => {
        if (previous.adapter !== adapter || previous.workspace !== workspace) return previous;
        const next: WorkspaceSessionState = { ...previous, sessions: values, listState: "ready" };
        if (!showArchived && previous.restoreCandidate && !previous.sessionId) {
          const candidate = previous.restoreCandidate;
          if (values.some(item => item.id === candidate)) {
            next.sessionId = candidate;
            next.openingId = "";
            next.mainConnectionId = "";
            next.mainConnectionLoaded = false;
          } else {
            forgetRememberedSession(workspace, candidate);
          }
          next.restoreCandidate = "";
        } else if (!showArchived && previous.sessionId) {
          next.restoreCandidate = "";
        }
        return next;
      });
    }).catch(() => {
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
    });
    return () => { active = false; };
  }, [adapter, online, workspace, listEpoch, showArchived, update, updateWith]);

  useEffect(() => {
    const text = query.trim();
    if (!text || !adapter.available || !online || !workspace || listState !== "ready") return;
    let active = true;
    const timer = window.setTimeout(() => {
      if (!active) return;
      update({ searchQuery: text, searchState: "loading" });
      void call("agent.history", workspace, { query: text, limit: HISTORY_LIMIT }).then(value => {
        if (!active) return;
        const result = normalizeHistory(value);
        setState(previous => {
          if (previous.adapter !== adapter || previous.workspace !== workspace) return previous;
          if (previous.query.trim() !== text) return previous;
          return {
            ...previous,
            searchQuery: text,
            searchState: "ready",
            historyMatches: result.items,
            searchTotal: result.total,
          };
        });
      }).catch(() => {
        if (!active) return;
        updateWith(previous => previous.query.trim() === text ? {
          searchQuery: text,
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
  }, [query, adapter, online, workspace, listState, listEpoch, showArchived, update, updateWith]);

  const refreshList = useCallback(() => {
    const pending = refresh.current;
    if (pending?.adapter !== adapter) return;
    window.clearTimeout(pending.timer);
    pending.timer = window.setTimeout(() => {
      setListEpoch(value => value + 1);
    }, 1200);
  }, [adapter]);

  const baseById = new Map(sessions.map(session => [session.id, session]));
  const trimmedQuery = query.trim();
  const searching = trimmedQuery.length > 0;
  const historyReady = searching && searchState === "ready" && searchQuery === trimmedQuery;
  const source: HomeSessionSummary[] = [];
  const snippets: Record<string, string> = {};
  if (searching) {
    if (historyReady) {
      for (const match of historyMatches) {
        const listed = baseById.get(match.id);
        if (!listed) continue;
        if (match.snippet) snippets[match.id] = match.snippet;
        const summary: HomeSessionSummary = {
          id: listed.id,
          title: match.title || listed.title || "未命名会话",
          status: match.status || listed.status,
          updatedAt: match.updatedAt || listed.updatedAt,
        };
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
  const addDevice = (id?: string, label?: string) => {
    if (!id || id === UNASSIGNED_DEVICE_FILTER || seenDevices.has(id)) return;
    seenDevices.add(id);
    const resolved = label || devices.find(device => device.deviceId === id)?.name || id;
    deviceOptions.push({ id, label: resolved });
  };
  for (const device of devices) addDevice(device.deviceId, device.name);
  for (const session of sessions) addDevice(session.deviceId);
  if (historyReady) {
    for (const match of historyMatches) addDevice(match.deviceId);
  }
  if (deviceFilter && deviceFilter !== UNASSIGNED_DEVICE_FILTER) addDevice(deviceFilter);

  let resultState: SessionListState;
  if (!online || !workspace || !adapter.available) {
    resultState = "idle";
  } else if (listState === "error" || (searching && searchState === "error")) {
    resultState = "error";
  } else if (searching) {
    resultState = historyReady ? "ready" : "loading";
  } else {
    resultState = listState === "idle" ? "loading" : listState;
  }

  async function renameSession(id: string, rawTitle: string) {
    const title = rawTitle.trim();
    if (!title) {
      update({ sessionError: "会话名称不能为空" });
      return false;
    }
    if (mutation.current) return false;
    const target = { id, workspace, adapter };
    mutation.current = target;
    update({ busySessionId: id, sessionError: "" });
    try {
      await call("agent.update", workspace, { sessionId: id, title });
      updateWith(previous => ({
        sessions: previous.sessions.map(session => session.id === id ? { ...session, title } : session),
        historyMatches: previous.historyMatches.map(match => match.id === id ? { ...match, title } : match),
        sessionError: "",
      }));
      return true;
    } catch (reason) {
      update({ sessionError: sessionErrorText(reason, "重命名会话失败") });
      return false;
    } finally {
      if (mutation.current === target) mutation.current = null;
      update({ busySessionId: "" });
    }
  }

  async function archiveSession(id: string, archived: boolean) {
    if (mutation.current) return false;
    const target = { id, workspace, adapter };
    mutation.current = target;
    update({ busySessionId: id, sessionError: "" });
    try {
      await call("agent.update", workspace, { sessionId: id, archived });
      const active = selection.current;
      if (active.workspace === workspace && active.adapter === adapter && active.sessionId === id) {
        if (archived) forgetRememberedSession(workspace, id);
        else rememberSession(workspace, id);
      }
      updateWith(previous => {
        const removedMatch = previous.historyMatches.some(match => match.id === id);
        const next: Partial<WorkspaceSessionState> = {
          sessions: previous.sessions.filter(session => session.id !== id),
          historyMatches: previous.historyMatches.filter(match => match.id !== id),
          searchTotal: Math.max(0, previous.searchTotal - (removedMatch ? 1 : 0)),
          sessionError: "",
        };
        if (archived && previous.sessionId === id) {
          next.sessionId = "";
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
      update({ busySessionId: "" });
    }
  }

  return {
    adapter,
    sessions: visibleSessions,
    listState,
    resultState,
    sessionId,
    setSessionId: (id, selectedMainConnectionId) => {
      const archivedSelection = showArchived && sessions.some(session => session.id === id);
      if (id && !archivedSelection) rememberSession(workspace, id);
      setState(previous => {
        if (previous.adapter !== adapter || previous.workspace !== workspace) return previous;
        if (
          previous.sessionId === id
          && selectedMainConnectionId === undefined
          && !previous.restoreCandidate
        ) return previous;
        return {
          ...previous,
          sessionId: id,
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
        || previous.workspace !== workspace
        || previous.sessionId !== ""
      ) return previous;
      if (previous.mainConnectionId === id && previous.mainConnectionLoaded) return previous;
      return { ...previous, mainConnectionId: id, mainConnectionLoaded: true };
    }),
    setSessionMainConnection: (targetSessionId, workspaceId, connectionId) => setState(previous => {
      if (
        previous.adapter !== adapter
        || previous.workspace !== workspaceId
        || previous.sessionId !== targetSessionId
      ) return previous;
      if (previous.mainConnectionId === connectionId && previous.mainConnectionLoaded) return previous;
      return { ...previous, mainConnectionId: connectionId, mainConnectionLoaded: true };
    }),
    refreshList,
    startNew: () => {
      forgetRememberedSession(workspace);
      updateWith(previous => {
        const patch: Partial<WorkspaceSessionState> = {
          sessionId: "",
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
    sessionError,
    setQuery: value => updateWith(() => ({
      query: value,
      searchQuery: "",
      searchState: value.trim() ? "loading" : "idle",
      historyMatches: [],
      searchTotal: 0,
      sessionError: "",
    })),
    setStatusFilter: filter => updateWith(() => ({
      statusFilter: filter,
      sessionError: "",
    })),
    setDeviceFilter: deviceId => updateWith(() => ({
      deviceFilter: deviceId,
      sessionError: "",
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
