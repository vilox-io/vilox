import { ShieldQuestion, SquarePen } from "lucide-react";
import { useStudio } from "../../StudioContext";
import type { HomeSessionsController } from "./useHomeSessions";
import { SESSION_STATUS_LABEL, relativeTime, sessionStatusTone } from "./useHomeSessions";

/* 侧边栏的会话列表：常驻在导航层，因为工作会话是跨页面的——跑着会话
   时用户也会去看设备、运行、抓包，需要随时看到哪个会话在跑并跳回去。
   点击会话跳到首页并载入它；新会话按钮清空当前对话回到空态。 */
export function SidebarSessions({ controller }: { controller: HomeSessionsController }) {
  const studio = useStudio();
  const { sessions, listState, sessionId, openingId, setOpeningId } = controller;

  function openSession(id: string) {
    if (openingId) return;
    // navigate() first so a session opened from another page lands on home;
    // when already on home it is a no-op. The actual attach happens in Home
    // through the shared sessionId it watches.
    studio.navigate("overview");
    controller.setSessionId(id);
  }

  function startNew() {
    studio.navigate("overview");
    controller.startNew();
  }

  return (
    <div className="sidebar-sessions">
      <div className="sidebar-sessions-head">
        <span className="sidebar-sessions-label">会话</span>
        <button
          type="button"
          className="sidebar-new-session"
          onClick={startNew}
          title="新会话"
          aria-label="新会话"
        >
          <SquarePen size={14} strokeWidth={1.75} aria-hidden="true" />
          <span>新会话</span>
        </button>
      </div>
      <div className="sidebar-session-list" role="list">
        {listState !== "ready" && sessions.length === 0 ? (
          <p className="sidebar-session-empty">
            {listState === "error" ? "会话读取失败" : listState === "loading" ? "读取会话…" : "还没有会话"}
          </p>
        ) : sessions.length === 0 ? (
          <p className="sidebar-session-empty">还没有会话</p>
        ) : (
          sessions.map(session => {
            const tone = sessionStatusTone(session);
            const selected = session.id === sessionId;
            const deviceName = session.deviceId
              ? studio.devices.find(item => item.deviceId === session.deviceId)?.name ?? ""
              : "";
            return (
              <button
                key={session.id}
                type="button"
                role="listitem"
                className={[
                  "sidebar-session-item",
                  selected ? "is-active" : "",
                  openingId === session.id ? "is-opening" : "",
                ].filter(Boolean).join(" ")}
                aria-current={selected ? "true" : undefined}
                onClick={() => openSession(session.id)}
              >
                <span className="sidebar-session-item-head">
                  <span className={`sidebar-session-dot sidebar-session-dot--${tone}`} aria-hidden="true" />
                  <span className="sidebar-session-title">{session.title}</span>
                  {session.pending && (
                    <span className="sidebar-session-pending" title="有待确认的操作">
                      <ShieldQuestion size={11} strokeWidth={2} aria-hidden="true" />
                    </span>
                  )}
                </span>
                <span className="sidebar-session-item-meta">
                  <span>{SESSION_STATUS_LABEL[tone]}</span>
                  {deviceName && <span className="sidebar-session-device">{deviceName}</span>}
                  <span className="sidebar-session-time">{relativeTime(session.updatedAt)}</span>
                </span>
              </button>
            );
          })
        )}
      </div>
    </div>
  );
}
