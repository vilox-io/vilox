import { useEffect, useState } from "react";
import {
  Archive,
  Check,
  ChevronDown,
  LoaderCircle,
  Pencil,
  RotateCcw,
  Search,
  ShieldQuestion,
  SquarePen,
  X,
} from "lucide-react";
import { useStudio } from "../../StudioContext";
import { Button } from "../../ui";
import type {
  HomeSessionListItem,
  HomeSessionsController,
  SessionStatusFilter,
} from "./useHomeSessions";
import {
  SESSION_STATUS_LABEL,
  UNASSIGNED_DEVICE_FILTER,
  homeSessionKey,
  relativeTime,
  sessionListGroup,
  sessionStatusTone,
} from "./useHomeSessions";
import "./sidebar-sessions.css";

const STATUS_FILTERS: ReadonlyArray<{ value: SessionStatusFilter; label: string }> = [
  { value: "all", label: "全部状态" },
  { value: "attention", label: "需要处理" },
  { value: "waiting", label: "待确认或指示" },
  { value: "active", label: "进行中" },
  { value: "done", label: "已结束" },
  { value: "failed", label: "失败" },
  { value: "cancelled", label: "已取消" },
];

const GROUP_LABELS = {
  attention: "需要我处理",
  active: "进行中",
  done: "已结束",
  cancelled: "已取消",
} as const;

interface SessionGroup {
  key: keyof typeof GROUP_LABELS | "results";
  label?: string;
  items: HomeSessionListItem[];
}

/* 侧边栏的会话列表常驻在导航层：跑着会话时用户也会去看设备、运行、抓包，
   需要随时看到哪个会话在跑并跳回去。点击会话跳到首页并载入它；
   新会话按钮清空当前对话回到空态。 */
export function SidebarSessions({ controller, floating, onSelect }: {
  controller: HomeSessionsController;
  floating: boolean;
  onSelect: () => void;
}) {
  const studio = useStudio();
  const agentDisabled = studio.agentDisabled;
  const {
    sessions,
    resultState,
    sessionId,
    sessionWorkspaceId,
    openingId,
    busySessionKey,
    query,
    statusFilter,
    deviceFilter,
    showArchived,
    sessionError,
    deviceOptions,
  } = controller;
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [editing, setEditing] = useState<{
    key: string;
    id: string;
    workspaceId: string;
  } | null>(null);
  const [draftTitle, setDraftTitle] = useState("");

  useEffect(() => {
    if (!editing) return;
    if (!sessions.some(session => homeSessionKey(session) === editing.key)) {
      setEditing(null);
      setDraftTitle("");
    }
  }, [editing, sessions]);

  useEffect(() => {
    if (!agentDisabled || !editing) return;
    setEditing(null);
    setDraftTitle("");
  }, [agentDisabled, editing]);

  function openSession(session: HomeSessionListItem) {
    if (openingId) return;
    // Route to the session's owning storage scope so Home loads detail with
    // the same workspaceId the list row came from.
    studio.navigate("overview", { workspaceId: session.workspaceId });
    controller.setSessionId(session.id, undefined, session.workspaceId);
    onSelect();
  }

  function startNew() {
    if (agentDisabled) return;
    studio.navigate("overview");
    controller.clearSession();
    onSelect();
  }

  function beginRename(session: HomeSessionListItem) {
    if (agentDisabled || busySessionKey) return;
    setEditing({
      key: homeSessionKey(session),
      id: session.id,
      workspaceId: session.workspaceId,
    });
    setDraftTitle(session.title);
  }

  function cancelRename() {
    setEditing(null);
    setDraftTitle("");
  }

  async function submitRename() {
    if (agentDisabled || !editing || busySessionKey) return;
    const saved = await controller.renameSession(editing.id, draftTitle, editing.workspaceId);
    if (saved) cancelRename();
  }

  async function toggleArchive(session: HomeSessionListItem) {
    if (agentDisabled || busySessionKey) return;
    await controller.archiveSession(session.id, !showArchived, session.workspaceId);
  }

  const searching = query.trim().length > 0;
  const hasFilter = statusFilter !== "all" || Boolean(deviceFilter);
  let groups: SessionGroup[] = [];
  if (sessions.length) {
    if (filtersOpen && !showArchived && !searching && statusFilter === "all") {
      const buckets: Record<keyof typeof GROUP_LABELS, HomeSessionListItem[]> = {
        attention: [],
        active: [],
        done: [],
        cancelled: [],
      };
      for (const session of sessions) {
        buckets[sessionListGroup(session)].push(session);
      }
      groups = (["attention", "active", "done", "cancelled"] as const)
        .filter(key => buckets[key].length > 0)
        .map(key => ({ key, label: GROUP_LABELS[key], items: buckets[key] }));
    } else {
      groups = [{ key: "results", items: sessions }];
    }
  }

  let resultText = "";
  if (resultState === "ready") {
    if (searching) {
      resultText = !hasFilter && controller.searchTotal > sessions.length
        ? `显示 ${sessions.length} / ${controller.searchTotal} 条`
        : `${sessions.length} 条结果`;
    } else if (hasFilter) {
      resultText = `${sessions.length} 条结果`;
    } else if (showArchived) {
      resultText = `${sessions.length} 条已归档`;
    }
  }

  const emptyText = resultState === "error"
    ? searching ? "搜索会话失败" : "会话读取失败"
    : resultState === "loading"
      ? searching ? "搜索会话…" : "读取会话…"
      : resultState === "idle"
        ? "会话未连接"
        : searching
          ? "没有匹配的会话"
          : hasFilter
            ? "没有符合条件的会话"
            : showArchived
              ? "没有已归档的会话"
              : "还没有会话";

  function renderSession(session: HomeSessionListItem) {
    const key = homeSessionKey(session);
    const busy = busySessionKey === key;
    if (editing?.key === key && !agentDisabled) {
      return (
        <form
          key={key}
          className="sidebar-session-item is-editing"
          role="listitem"
          onSubmit={event => {
            event.preventDefault();
            void submitRename();
          }}
        >
          <div className="sidebar-session-rename">
            <input
              className="sidebar-session-rename-input"
              value={draftTitle}
              disabled={busy}
              autoFocus
              onFocus={event => event.currentTarget.select()}
              onChange={event => setDraftTitle(event.target.value)}
              onKeyDown={event => {
                if (event.key === "Escape") {
                  event.preventDefault();
                  event.stopPropagation();
                  cancelRename();
                }
              }}
              aria-label="会话名称"
            />
            <button
              type="submit"
              className="sidebar-session-icon is-confirm"
              disabled={busy || !draftTitle.trim()}
              title="保存名称"
              aria-label="保存名称"
            >
              {busy
                ? <LoaderCircle className="sidebar-session-spin" size={13} strokeWidth={1.75} aria-hidden="true" />
                : <Check size={13} strokeWidth={2} aria-hidden="true" />}
            </button>
            <button
              type="button"
              className="sidebar-session-icon"
              disabled={busy}
              title="取消重命名"
              aria-label="取消重命名"
              onClick={cancelRename}
            >
              <X size={13} strokeWidth={1.75} aria-hidden="true" />
            </button>
          </div>
        </form>
      );
    }

    const tone = sessionStatusTone(session);
    const selected = session.id === sessionId && session.workspaceId === sessionWorkspaceId;
    const deviceName = session.deviceId
      ? deviceOptions.find(item => item.id === session.deviceId)?.label ?? ""
      : "";
    const ownership = [session.appName, deviceName].filter(Boolean).join(" · ");
    const match = controller.snippets[key];
    const snippet = match === session.title ? "" : match;
    return (
      <div
        key={key}
        role="listitem"
        className={[
          "sidebar-session-item",
          selected ? "is-active" : "",
          openingId === session.id ? "is-opening" : "",
        ].filter(Boolean).join(" ")}
      >
        <button
          type="button"
          className="sidebar-session-main"
          title={ownership ? `${session.title} · ${ownership}` : session.title}
          aria-current={selected ? "true" : undefined}
          disabled={busy}
          onClick={() => openSession(session)}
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
            <span>{session.waitingForInput ? "等待指示" : SESSION_STATUS_LABEL[tone]}</span>
            {ownership && <span className="sidebar-session-device" title={ownership}>{ownership}</span>}
            <span className="sidebar-session-time">{relativeTime(session.updatedAt)}</span>
          </span>
          {snippet && <span className="sidebar-session-snippet">{snippet}</span>}
        </button>
        {!agentDisabled && (
          <div className="sidebar-session-actions">
            <button
              type="button"
              className="sidebar-session-icon"
              disabled={Boolean(busySessionKey)}
              title="重命名"
              aria-label={`重命名会话 ${session.title}${ownership ? `（${ownership}）` : ""}`}
              onClick={() => beginRename(session)}
            >
              <Pencil size={12} strokeWidth={1.75} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="sidebar-session-icon"
              disabled={Boolean(busySessionKey)}
              title={showArchived ? "恢复到当前会话" : "归档"}
              aria-label={`${showArchived ? "恢复" : "归档"}会话 ${session.title}${ownership ? `（${ownership}）` : ""}`}
              onClick={() => void toggleArchive(session)}
            >
              {busy
                ? <LoaderCircle className="sidebar-session-spin" size={12} strokeWidth={1.75} aria-hidden="true" />
                : showArchived
                  ? <RotateCcw size={12} strokeWidth={1.75} aria-hidden="true" />
                  : <Archive size={12} strokeWidth={1.75} aria-hidden="true" />}
            </button>
          </div>
        )}
      </div>
    );
  }

  return (
    <section aria-label="会话" className={"sidebar-sessions" + (floating ? " is-floating" : "")}>
      <div className="sidebar-sessions-head">
        <span className="sidebar-sessions-label">{showArchived ? "已归档会话" : "最近会话"}</span>
        <button type="button" className="sidebar-new-session" aria-label="搜索与筛选会话"
          title="搜索与筛选会话" aria-expanded={filtersOpen}
          onClick={() => {
            if (filtersOpen) {
              controller.setStatusFilter("all");
              controller.setDeviceFilter("");
              controller.setQuery("");
              controller.setShowArchived(false);
            }
            setFiltersOpen(!filtersOpen);
          }}>
          {filtersOpen ? <X size={14} /> : <Search size={14} />}
        </button>
        {!agentDisabled && (
          <button
            type="button"
            className="sidebar-new-session"
            onClick={startNew}
            title="新会话"
            aria-label="新会话"
          >
            <SquarePen size={14} strokeWidth={1.75} aria-hidden="true" />

          </button>
        )}
      </div>

      {filtersOpen && <div className="sidebar-session-tools">
        <div className="sidebar-session-search">
          <Search className="sidebar-session-search-icon" size={13} strokeWidth={1.75} aria-hidden="true" />
          <input
            type="search"
            className="sidebar-session-search-input"
            value={query}
            placeholder="搜索标题或内容"
            aria-label="搜索会话标题或内容"
            onChange={event => controller.setQuery(event.target.value)}
            onKeyDown={event => {
              if (event.key === "Escape" && query) {
                event.preventDefault();
                controller.setQuery("");
              }
            }}
          />
          {query && (
            <button
              type="button"
              className="sidebar-session-search-clear"
              title="清空搜索"
              aria-label="清空搜索"
              onClick={() => controller.setQuery("")}
            >
              <X size={12} strokeWidth={1.75} aria-hidden="true" />
            </button>
          )}
        </div>

        <div className="sidebar-session-filter-row">
          <div className="sidebar-session-select">
            <select
              value={statusFilter}
              aria-label="按状态筛选"
              onChange={event => controller.setStatusFilter(event.target.value as SessionStatusFilter)}
            >
              {STATUS_FILTERS.map(filter => (
                <option key={filter.value} value={filter.value}>{filter.label}</option>
              ))}
            </select>
            <ChevronDown size={11} strokeWidth={1.75} aria-hidden="true" />
          </div>
          <div className="sidebar-session-select">
            <select
              value={deviceFilter}
              aria-label="按设备筛选"
              onChange={event => controller.setDeviceFilter(event.target.value)}
            >
              <option value="">全部设备</option>
              {deviceOptions.map(device => (
                <option key={device.id} value={device.id}>{device.label}</option>
              ))}
              <option value={UNASSIGNED_DEVICE_FILTER}>未指定设备</option>
            </select>
            <ChevronDown size={11} strokeWidth={1.75} aria-hidden="true" />
          </div>
        </div>

        <div className="sidebar-session-views" role="group" aria-label="会话范围">
          <button
            type="button"
            className={!showArchived ? "is-active" : ""}
            aria-pressed={!showArchived}
            onClick={() => controller.setShowArchived(false)}
          >
            当前
          </button>
          <button
            type="button"
            className={showArchived ? "is-active" : ""}
            aria-pressed={showArchived}
            onClick={() => controller.setShowArchived(true)}
          >
            归档
          </button>
        </div>
      </div>}

      {sessionError && (
        <p className="sidebar-session-alert" role="alert">{sessionError}</p>
      )}

      {resultText && (
        <div className="sidebar-session-results" role="status">{resultText}</div>
      )}

      <div className="sidebar-session-list" role="list">
        {resultState === "error" ? (
          <div className="sidebar-session-alert" role="alert">
            <p className="sidebar-session-empty">{emptyText}</p>
            <Button size="sm" variant="secondary" onClick={controller.refreshList}>刷新会话</Button>
          </div>
        ) : sessions.length === 0 ? (
          <p className="sidebar-session-empty">{emptyText}</p>
        ) : (
          groups.map(group => (
            <div key={group.key} className="sidebar-session-group" role="group" aria-label={group.label}>
              {group.label && (
                <div className="sidebar-session-group-label">
                  <span>{group.label}</span>
                  <span>{group.items.length}</span>
                </div>
              )}
              {group.items.map(renderSession)}
            </div>
          ))
        )}
      </div>
    </section>
  );
}
