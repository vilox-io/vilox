import { useCallback, useEffect, useRef, useState } from "react";
import { useStudio } from "../../StudioContext";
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

export interface HomeSessionsController {
  adapter: HomeSessionAdapter;
  sessions: HomeSessionSummary[];
  listState: "idle" | "loading" | "ready" | "error";
  sessionId: string;
  setSessionId: (id: string) => void;
  refreshList: () => void;
  startNew: () => void;
  openingId: string;
  setOpeningId: (id: string) => void;
}

/* 会话状态提升到 App 层：侧边栏的会话列表和首页的对话流共用一份。
   adapter 在这里只创建一次（依赖 subscribeEngineEvents），避免 Sidebar
   和 Home 各自实例化导致的重复订阅和状态分叉。sessionId 提升后，从
   侧边栏点历史会话、在首页发起新会话，两边看到的是同一个当前会话。 */
export function useHomeSessions(): HomeSessionsController {
  const studio = useStudio();
  const [adapter] = useState(() => homeSessionAdapter({
    subscribeEngineEvents: studio.subscribeEngineEvents,
  }));
  const [sessions, setSessions] = useState<HomeSessionSummary[]>([]);
  const [listState, setListState] = useState<"idle" | "loading" | "ready" | "error">("idle");
  const [listEpoch, setListEpoch] = useState(0);
  const [sessionId, setSessionId] = useState("");
  const [openingId, setOpeningId] = useState("");
  const { online, workspace } = studio;

  useEffect(() => {
    if (!adapter.available || !online || !workspace) {
      setSessions([]);
      setListState("idle");
      return;
    }
    let active = true;
    setListState("loading");
    void adapter.list(workspace).then(values => {
      if (!active) return;
      setSessions(values);
      setListState("ready");
    }).catch(() => {
      if (!active) return;
      setSessions([]);
      setListState("error");
    });
    return () => { active = false; };
  }, [adapter, online, workspace, listEpoch]);

  // Sessions are workspace-scoped: switching workspaces drops the current
  // conversation, which is not part of the new workspace's session set.
  const workspaceRef = useRef(workspace);
  useEffect(() => {
    if (workspaceRef.current === workspace) return;
    workspaceRef.current = workspace;
    setSessionId("");
  }, [workspace]);

  const refreshTimer = useRef(0);
  useEffect(() => () => window.clearTimeout(refreshTimer.current), []);
  const refreshList = useCallback(() => {
    window.clearTimeout(refreshTimer.current);
    refreshTimer.current = window.setTimeout(() => {
      setListEpoch(value => value + 1);
    }, 1200);
  }, []);

  const startNew = useCallback(() => {
    setSessionId("");
  }, []);

  return {
    adapter,
    sessions,
    listState,
    sessionId,
    setSessionId,
    refreshList,
    startNew,
    openingId,
    setOpeningId,
  };
}
