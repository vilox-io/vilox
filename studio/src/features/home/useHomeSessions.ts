import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { useStudio, type StudioController } from "../../StudioContext";
import { homeSessionAdapter } from "./agentAdapter";
import type { HomeSessionAdapter, HomeSessionSummary } from "./session";

export type SessionStatusTone = "active" | "waiting" | "done" | "failed";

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
}

export interface HomeSessionsController extends SessionView {
  adapter: HomeSessionAdapter;
  setSessionId: (id: string) => void;
  refreshList: () => void;
  startNew: () => void;
  setOpeningId: (id: string) => void;
}

function workspaceSessions({ workspace, subscribeEngineEvents }: StudioController) {
  const view: SessionView = { sessions: [], listState: "idle", sessionId: "", openingId: "" };
  return { workspace, adapter: homeSessionAdapter({ subscribeEngineEvents }), ...view };
}

export function useHomeSessions(): HomeSessionsController {
  const studio = useStudio();
  const { online, workspace } = studio;
  const [state, setState] = useState(() => workspaceSessions(studio));
  const current = state.workspace === workspace ? state : workspaceSessions(studio);
  if (current !== state) setState(current);
  const { adapter, sessions, listState, sessionId, openingId } = current;
  const [listEpoch, setListEpoch] = useState(0);
  const refresh = useRef<{ adapter: HomeSessionAdapter; timer?: number } | null>(null);

  const update = useCallback((patch: Partial<SessionView>) => {
    setState(previous => previous.adapter === adapter ? { ...previous, ...patch } : previous);
  }, [adapter]);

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
    setSessionId: id => update({ sessionId: id }),
    refreshList,
    startNew: () => update({ sessionId: "", openingId: "" }),
    openingId,
    setOpeningId: id => update({ openingId: id }),
  };
}
