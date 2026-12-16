import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { useStudio, type StudioController } from "../../StudioContext";
import { homeSessionAdapter } from "./agentAdapter";
import type { HomeSessionAdapter, HomeSessionSummary } from "./session";

export type SessionStatusTone = "active" | "waiting" | "done" | "failed";
type HomeSessionRuntimeAdapter = ReturnType<typeof homeSessionAdapter>;

export function sessionStatusTone(session: HomeSessionSummary): SessionStatusTone {
  if (session.pending || session.status === "waiting_user") return "waiting";
  if (session.status === "failed" || session.status === "cancelled") return "failed";
  if (session.status === "done") return "done";
  return "active";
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

interface SessionView {
  sessions: HomeSessionSummary[];
  listState: "idle" | "loading" | "ready" | "error";
  sessionId: string;
  openingId: string;
  mainConnectionId: string;
  // False until agent.get reads the session's fixed main model. A loaded
  // empty value means the session was created without a per-session binding.
  mainConnectionLoaded: boolean;
}

export interface HomeSessionsController extends SessionView {
  adapter: HomeSessionRuntimeAdapter;
  setSessionId: (id: string, selectedMainConnectionId?: string) => void;
  setMainConnectionId: (id: string) => void;
  setSessionMainConnection: (sessionId: string, workspaceId: string, connectionId: string) => void;
  refreshList: () => void;
  startNew: () => void;
  setOpeningId: (id: string) => void;
}

function workspaceSessions({ workspace, subscribeEngineEvents }: StudioController) {
  const view: SessionView = {
    sessions: [],
    listState: "idle",
    sessionId: "",
    openingId: "",
    mainConnectionId: "",
    mainConnectionLoaded: false,
  };
  return { workspace, adapter: homeSessionAdapter({ subscribeEngineEvents }), ...view };
}

export function useHomeSessions(): HomeSessionsController {
  const studio = useStudio();
  const { online, workspace } = studio;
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
  } = current;
  const [listEpoch, setListEpoch] = useState(0);
  const refresh = useRef<{ adapter: HomeSessionAdapter; timer?: number } | null>(null);

  const update = useCallback((patch: Partial<SessionView>) => {
    setState(previous => (
      previous.adapter === adapter && previous.workspace === workspace
        ? { ...previous, ...patch }
        : previous
    ));
  }, [adapter, workspace]);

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
      update({ sessions: [], listState: "idle" });
      return;
    }
    let active = true;
    update({ listState: "loading" });
    void adapter.list(workspace).then(values => {
      if (active) update({ sessions: values, listState: "ready" });
    }).catch(() => {
      if (active) update({ sessions: [], listState: "error" });
    });
    return () => { active = false; };
  }, [adapter, online, workspace, listEpoch, update]);

  const refreshList = useCallback(() => {
    const pending = refresh.current;
    if (pending?.adapter !== adapter) return;
    window.clearTimeout(pending.timer);
    pending.timer = window.setTimeout(() => {
      setListEpoch(value => value + 1);
    }, 1200);
  }, [adapter]);

  return {
    adapter,
    sessions,
    listState,
    sessionId,
    setSessionId: (id, selectedMainConnectionId) => setState(previous => {
      if (previous.adapter !== adapter || previous.workspace !== workspace) return previous;
      if (previous.sessionId === id && selectedMainConnectionId === undefined) return previous;
      return {
        ...previous,
        sessionId: id,
        mainConnectionId: selectedMainConnectionId ?? "",
        mainConnectionLoaded: selectedMainConnectionId !== undefined,
      };
    }),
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
    setSessionMainConnection: (sessionId, workspaceId, connectionId) => setState(previous => {
      if (
        previous.adapter !== adapter
        || previous.workspace !== workspaceId
        || previous.sessionId !== sessionId
      ) return previous;
      if (previous.mainConnectionId === connectionId && previous.mainConnectionLoaded) return previous;
      return { ...previous, mainConnectionId: connectionId, mainConnectionLoaded: true };
    }),
    refreshList,
    startNew: () => update({
      sessionId: "",
      openingId: "",
      mainConnectionId: "",
      mainConnectionLoaded: false,
    }),
    openingId,
    setOpeningId: id => update({ openingId: id }),
  };
}
