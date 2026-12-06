import { useEffect, useRef, useState } from "react";
import {
  AppWindow,
  ArrowUp,
  Camera,
  FolderKanban,
  ListTree,
  LoaderCircle,
  ShieldQuestion,
  Smartphone,
  Sparkles,
  SquarePen,
  Wrench,
} from "lucide-react";
import { call } from "../bridge";
import { useStudio } from "../StudioContext";
import type { AppInventory, InstalledApp } from "../generated/protocol";
import type { DeviceView } from "../studio-state";
import { Badge, PageHeader, Select } from "../ui";
import { ConversationEntry, ConversationError } from "./home/Conversation";
import { ModelSwitcher } from "./home/ModelSwitcher";
import {
  type HomeConversationEntry,
  type HomeSessionSummary,
} from "./home/session";
import { homeSessionAdapter } from "./home/agentAdapter";
import "../styles/home.css";

type AppLoadState = "idle" | "loading" | "ready" | "error";

const EXAMPLES = [
  "验证登录页验证码错误提示",
  "在这台设备上跑一遍首页冒烟",
  "抓一次下单请求，生成 Mock",
];

function platformLabel(platform: string) {
  if (platform === "android") return "Android";
  if (platform === "ios") return "iOS";
  return "HarmonyOS";
}

function deviceLabel(device: DeviceView) {
  const state = device.state === "running"
    ? "占用中"
    : device.state === "needsPrepare"
      ? "需准备"
      : device.state === "error"
        ? "出错"
        : "空闲";
  return `${device.name} · ${platformLabel(device.platform)} · ${state}`;
}

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function relativeTime(iso: string) {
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

type SessionStatusTone = "active" | "waiting" | "done" | "failed";

function sessionStatusTone(session: HomeSessionSummary): SessionStatusTone {
  if (session.pending || session.status === "waiting_user") return "waiting";
  if (session.status === "failed" || session.status === "cancelled") return "failed";
  if (session.status === "done") return "done";
  return "active";
}

const SESSION_STATUS_LABEL: Record<SessionStatusTone, string> = {
  active: "进行中",
  waiting: "待确认",
  done: "已结束",
  failed: "失败",
};

export function Home() {
  const studio = useStudio();
  const { online, workspace, workspaces, workspaceInfo, devices, route } = studio;
  const [adapter] = useState(() => homeSessionAdapter({
    subscribeEngineEvents: studio.subscribeEngineEvents,
  }));
  const [deviceId, setDeviceId] = useState(route.deviceId);
  const [appId, setAppId] = useState("");
  const [apps, setApps] = useState<InstalledApp[]>([]);
  const [appState, setAppState] = useState<AppLoadState>("idle");
  const [appError, setAppError] = useState("");
  const [appRefresh, setAppRefresh] = useState(0);
  const [text, setText] = useState("");
  const [sessionId, setSessionId] = useState("");
  const [entries, setEntries] = useState<HomeConversationEntry[]>([]);
  const [sending, setSending] = useState(false);
  const [confirming, setConfirming] = useState("");
  const [error, setError] = useState("");
  const [sessionList, setSessionList] = useState<HomeSessionSummary[]>([]);
  const [listState, setListState] = useState<"idle" | "loading" | "ready" | "error">("idle");
  const [listEpoch, setListEpoch] = useState(0);
  const [opening, setOpening] = useState("");
  const composer = useRef<HTMLTextAreaElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const dispose = useRef<() => void>(() => {});
  const listRefreshTimer = useRef(0);

  const device = devices.find(item => item.deviceId === deviceId);
  const preferredApp = device ? workspaceInfo?.apps?.[device.platform] ?? "" : "";
  const canSend = adapter.available && online && Boolean(workspace) && Boolean(text.trim()) && !sending;

  function scheduleListRefresh() {
    window.clearTimeout(listRefreshTimer.current);
    listRefreshTimer.current = window.setTimeout(() => {
      setListEpoch(value => value + 1);
    }, 1200);
  }

  // The session list is workspace-scoped: entering the page, switching the
  // workspace and every send-triggered refresh reload it from agent.list.
  useEffect(() => {
    if (!adapter.available || !online || !workspace) {
      setSessionList([]);
      setListState("idle");
      return;
    }
    let active = true;
    setListState("loading");
    void adapter.list(workspace).then(values => {
      if (!active) return;
      setSessionList(values);
      setListState("ready");
    }).catch(() => {
      if (!active) return;
      setSessionList([]);
      setListState("error");
    });
    return () => { active = false; };
  }, [adapter, online, workspace, listEpoch]);

  // Sessions are scoped to a workspace, so switching workspaces drops the
  // current conversation: it is not part of the new workspace's session set.
  const workspaceRef = useRef(workspace);
  useEffect(() => {
    if (workspaceRef.current === workspace) return;
    workspaceRef.current = workspace;
    dispose.current();
    dispose.current = () => {};
    setSessionId("");
    setEntries([]);
    setText("");
    setError("");
  }, [workspace]);

  useEffect(() => {
    if (route.deviceId) setDeviceId(route.deviceId);
  }, [route.deviceId]);

  useEffect(() => {
    if (deviceId && !devices.some(item => item.deviceId === deviceId)) setDeviceId("");
  }, [devices, deviceId]);

  useEffect(() => {
    setApps([]);
    setAppId("");
    setAppError("");
    setAppState("idle");
    if (!online || !workspace || !deviceId) return;
    let active = true;
    setAppState("loading");
    void call("app.list", workspace, { deviceId }).then((value: AppInventory) => {
      if (!active) return;
      setApps(value.apps);
      setAppState("ready");
      if (preferredApp) setAppId(current => current || preferredApp);
    }).catch((reason: unknown) => {
      if (!active) return;
      setAppError(messageOf(reason));
      setAppState("error");
    });
    return () => { active = false; };
  }, [online, workspace, deviceId, preferredApp, appRefresh]);

  useEffect(() => {
    const element = scroller.current;
    if (element) element.scrollTop = element.scrollHeight;
  }, [entries, error]);

  useEffect(() => () => dispose.current(), []);

  useEffect(() => () => window.clearTimeout(listRefreshTimer.current), []);

  function subscribeTo(id: string) {
    dispose.current = adapter.subscribe(
      id,
      entry => setEntries(current => {
        // Tool cards change state as the loop advances (running -> done);
        // the adapter republishes them under the same id, so merge by id
        // instead of blindly appending. Order is stable: a replaced entry
        // keeps its original position in the conversation.
        const index = current.findIndex(existing => existing.id === entry.id);
        if (index < 0) return [...current, entry];
        const next = [...current];
        next[index] = entry;
        return next;
      }),
      message => setError(message),
    );
  }

  function startNew() {
    // Starting a new conversation never cancels the previous one: sessions
    // outlive navigation between them and keep their state server side.
    dispose.current();
    dispose.current = () => {};
    setSessionId("");
    setEntries([]);
    setText("");
    setError("");
    composer.current?.focus();
  }

  async function openSession(summary: HomeSessionSummary) {
    if (!adapter.available || !workspace || opening) return;
    if (summary.id === sessionId) return;
    setOpening(summary.id);
    setError("");
    try {
      await adapter.attach(summary.id, workspace);
      dispose.current();
      setEntries([]);
      setText("");
      setSessionId(summary.id);
      subscribeTo(summary.id);
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setOpening("");
    }
  }

  function fillExample(value: string) {
    setText(value);
    composer.current?.focus();
  }

  async function send() {
    const value = text.trim();
    if (!adapter.available || !value || !workspace || sending) return;
    setSending(true);
    setError("");
    try {
      let id = sessionId;
      if (!id) {
        const created = await adapter.create({
          workspaceId: workspace,
          ...(deviceId ? { deviceId } : {}),
          ...(appId ? { appId } : {}),
        });
        id = created.sessionId;
        setSessionId(id);
        subscribeTo(id);
      }
      setEntries(current => [...current, {
        kind: "text",
        id: crypto.randomUUID(),
        role: "user",
        text: value,
      }]);
      setText("");
      await adapter.send(id, value);
      // The send bumps updatedAt and may seed the title, so refresh the list
      // once the loop has had a moment to persist the turn.
      scheduleListRefresh();
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setSending(false);
    }
  }

  async function choose(entryId: string, optionId: string) {
    if (!adapter.available || !sessionId || confirming) return;
    setConfirming(entryId);
    setError("");
    try {
      await adapter.confirm(sessionId, entryId, optionId);
      setEntries(current => current.map(entry =>
        entry.kind === "confirm" && entry.id === entryId
          ? { ...entry, resolvedOptionId: optionId }
          : entry));
    } catch (reason) {
      setError(messageOf(reason));
    } finally {
      setConfirming("");
    }
  }

  const appOptions = apps.slice();
  if (appId && !appOptions.some(app => app.appId === appId)) {
    appOptions.unshift({ appId, name: appId });
  }

  return (
    <div className="home">
      <PageHeader
        title="首页"
        actions={
          <div className="home-header-actions">
            <Badge tone={adapter.available ? "ok" : "warn"}>
              {adapter.available ? "会话已接入" : "会话待接入"}
            </Badge>
          </div>
        }
      />

      <div className="home-body">
        <aside className="home-sessions" aria-label="会话列表">
          <button type="button" className="home-new-session" onClick={startNew}>
            <SquarePen size={15} strokeWidth={1.75} aria-hidden="true" />
            新会话
          </button>
          <div className="home-session-list">
            {listState === "loading" && sessionList.length === 0 ? (
              <p className="home-session-empty">读取会话…</p>
            ) : sessionList.length === 0 ? (
              <p className="home-session-empty">
                {listState === "error" ? "会话列表读取失败。" : "还没有会话。描述一个目标，开始第一次验证。"}
              </p>
            ) : (
              sessionList.map(session => {
                const tone = sessionStatusTone(session);
                const selected = session.id === sessionId;
                const deviceName = session.deviceId
                  ? devices.find(item => item.deviceId === session.deviceId)?.name ?? session.deviceId
                  : "";
                return (
                  <button
                    key={session.id}
                    type="button"
                    className={[
                      "home-session-item",
                      selected ? "is-active" : "",
                      opening === session.id ? "is-opening" : "",
                    ].filter(Boolean).join(" ")}
                    aria-current={selected ? "true" : undefined}
                    onClick={() => void openSession(session)}
                  >
                    <span className="home-session-item-head">
                      <span
                        className={`home-session-dot home-session-dot--${tone}`}
                        aria-hidden="true"
                      />
                      <span className="home-session-title">{session.title}</span>
                      {session.pending && (
                        <span className="home-session-pending" title="有待确认的操作">
                          <ShieldQuestion size={12} strokeWidth={2} aria-hidden="true" />
                        </span>
                      )}
                    </span>
                    <span className="home-session-item-meta">
                      <span>{SESSION_STATUS_LABEL[tone]}</span>
                      {deviceName && <span className="home-session-device">{deviceName}</span>}
                      <span className="home-session-time">{relativeTime(session.updatedAt)}</span>
                    </span>
                  </button>
                );
              })
            )}
          </div>
        </aside>

        <div className="home-chat">
        <div className="home-chat-scroll" ref={scroller}>
          {entries.length === 0 ? (
            <section className="home-welcome" aria-label="开始会话">
              <span className="home-welcome-mark" aria-hidden="true">
                <Sparkles size={18} strokeWidth={1.75} />
              </span>
              <h2>在设备上验证下一个问题</h2>
              <p>
                一句话描述目标，vilox 会读取设备、观察界面、运行用例并整理证据。
                遇到写入用例、安装 App、占用设备这类动作，会停下来等你确认。
              </p>
              <div className="home-welcome-tags">
                <span><Wrench size={13} strokeWidth={1.75} />工具调用</span>
                <span><ListTree size={13} strokeWidth={1.75} />界面树</span>
                <span><Camera size={13} strokeWidth={1.75} />截图</span>
                <span><ShieldQuestion size={13} strokeWidth={1.75} />待确认</span>
              </div>
              <div className="home-examples">
                <span>试着描述</span>
                {EXAMPLES.map(example => (
                  <button type="button" key={example} onClick={() => fillExample(example)}>
                    {example}
                  </button>
                ))}
              </div>
            </section>
          ) : (
            <div className="home-conversation">
              {entries.map(entry => (
                <ConversationEntry
                  key={entry.id}
                  entry={entry}
                  confirming={confirming === entry.id}
                  onConfirm={choose}
                  onOpenRun={studio.openRun}
                />
              ))}
            </div>
          )}
          {error && <ConversationError message={error} />}
        </div>

        <div className="home-composer">
          <div className="home-input-dock">
            <textarea
              ref={composer}
              className="home-composer-input"
              rows={2}
              value={text}
              placeholder="描述要验证的目标，例如：暂停页价格为 0 时购买按钮应隐藏"
              onChange={event => setText(event.target.value)}
              onKeyDown={event => {
                if (event.key === "Enter" && !event.shiftKey && canSend) {
                  event.preventDefault();
                  void send();
                }
              }}
            />
            <div className="home-composer-bar">
              <div className="home-context">
                <span className="home-context-chip">
                  <FolderKanban size={14} strokeWidth={1.75} aria-hidden="true" />
                  <Select
                    aria-label="工作区"
                    value={workspace}
                    disabled={!workspaces.length}
                    onChange={event => studio.chooseWorkspace(event.target.value)}
                  >
                    {!workspaces.length && <option value="">无工作区</option>}
                    {workspaces.map(item => (
                      <option key={item.workspaceId} value={item.workspaceId}>{item.name}</option>
                    ))}
                  </Select>
                </span>
                <ModelSwitcher />
                <span className="home-context-chip">
                  <Smartphone size={14} strokeWidth={1.75} aria-hidden="true" />
                  <Select
                    aria-label="设备"
                    value={deviceId}
                    disabled={!online}
                    onChange={event => setDeviceId(event.target.value)}
                  >
                    <option value="">选择设备</option>
                    {devices.map(item => (
                      <option key={item.deviceId} value={item.deviceId}>{deviceLabel(item)}</option>
                    ))}
                  </Select>
                </span>
                <span className="home-context-chip">
                  <AppWindow size={14} strokeWidth={1.75} aria-hidden="true" />
                  <Select
                    aria-label="App"
                    value={appId}
                    disabled={!deviceId || appState === "loading"}
                    onChange={event => setAppId(event.target.value)}
                  >
                    <option value="">{appState === "loading" ? "读取 App…" : "自动识别 App"}</option>
                    {appOptions.map(item => (
                      <option key={item.appId} value={item.appId}>{item.name ?? item.appId}</option>
                    ))}
                  </Select>
                </span>
                {appError && (
                  <button
                    type="button"
                    className="home-context-error"
                    onClick={() => setAppRefresh(value => value + 1)}
                    title={appError}
                  >
                    App 读取失败，重试
                  </button>
                )}
              </div>
              <div className="home-composer-actions">
                <span className="home-enter-hint">Enter 发送 · Shift+Enter 换行</span>
                <button
                  type="button"
                  className="home-send"
                  aria-label="发送"
                  disabled={!canSend}
                  title="发送"
                  onClick={() => void send()}
                >
                  {sending
                    ? <LoaderCircle className="home-send-spinner" size={16} strokeWidth={1.75} />
                    : <ArrowUp size={16} strokeWidth={2} />}
                </button>
              </div>
            </div>
          </div>
          {!online ? (
            <p className="home-loop-note">Engine 未连接，恢复连接后才能在这个会话里执行。</p>
          ) : (
            <p className="home-loop-note home-loop-note--quiet">
              上下文：{workspaceInfo?.name ?? "未选择工作区"} · {device?.name ?? "未选择设备"} · {appId || "自动识别 App"}
            </p>
          )}
        </div>
        </div>
      </div>
    </div>
  );
}
